// Package deploymentlock coordinates mutating operations against one ECS service.
package deploymentlock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	dynamodbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

const (
	// DefaultLeaseDuration is the default duration for a renewable ECS service lease.
	DefaultLeaseDuration = 2 * time.Minute
	minimumLeaseDuration = 30 * time.Second
	releaseTimeout       = 5 * time.Second
)

var (
	ErrLockHeld  = errors.New("deployment lock is already held")
	ErrLeaseLost = errors.New("deployment lock lease was lost")
)

type API interface {
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
	DeleteItem(context.Context, *dynamodb.DeleteItemInput, ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
}

type Lease interface {
	Context() context.Context
	Release() error
}

type Acquirer interface {
	Acquire(context.Context, string) (Lease, error)
}

type Coordinator struct {
	api           API
	tableName     string
	leaseDuration time.Duration
	renewInterval time.Duration
	renewTimeout  time.Duration
}

func New(api API, tableName string, leaseDuration time.Duration) (*Coordinator, error) {
	if leaseDuration < minimumLeaseDuration {
		return nil, fmt.Errorf("deployment lock lease duration must be at least %s", minimumLeaseDuration)
	}
	return newCoordinator(api, tableName, leaseDuration, leaseDuration/3)
}

func newCoordinator(api API, tableName string, leaseDuration, renewInterval time.Duration) (*Coordinator, error) {
	if api == nil {
		return nil, errors.New("DynamoDB deployment lock API is not initialized")
	}
	tableName = strings.TrimSpace(tableName)
	if !validTableName(tableName) {
		return nil, errors.New("deployment lock table name must be 3-255 characters and contain only letters, numbers, dots, underscores, or hyphens")
	}
	if leaseDuration <= 0 || renewInterval <= 0 || renewInterval >= leaseDuration {
		return nil, errors.New("deployment lock lease and renewal intervals must be positive, with renewal shorter than the lease")
	}
	renewTimeout := renewInterval / 2
	if renewTimeout < time.Second {
		renewTimeout = time.Second
	}
	return &Coordinator{
		api: api, tableName: tableName, leaseDuration: leaseDuration,
		renewInterval: renewInterval, renewTimeout: renewTimeout,
	}, nil
}

func validTableName(name string) bool {
	if len(name) < 3 || len(name) > 255 {
		return false
	}
	for _, char := range name {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '_' || char == '-' || char == '.' {
			continue
		}
		return false
	}
	return true
}

// NewAWSCoordinator uses the standard AWS credential chain and the DynamoDB
// table configured for the target environment.
func NewAWSCoordinator(ctx context.Context, region, profile, tableName string, leaseDuration time.Duration) (Acquirer, error) {
	if ctx == nil {
		return nil, errors.New("deployment lock AWS context must not be nil")
	}
	if strings.TrimSpace(region) == "" {
		return nil, errors.New("deployment lock AWS region is required")
	}
	options := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(region)}
	if strings.TrimSpace(profile) != "" {
		options = append(options, awsconfig.WithSharedConfigProfile(profile))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("load AWS credentials for deployment lock: %w", err)
	}
	return New(dynamodb.NewFromConfig(cfg), tableName, leaseDuration)
}

// ServiceKey scopes the lease to one region, cluster, and service without
// exposing resource names in the coordination table.
func ServiceKey(region, cluster, service string) string {
	sum := sha256.Sum256([]byte(region + "\x00" + cluster + "\x00" + service))
	return "ecs-service#" + hex.EncodeToString(sum[:])
}

func (c *Coordinator) Acquire(ctx context.Context, key string) (Lease, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("DynamoDB deployment lock coordinator is not initialized")
	}
	if ctx == nil {
		return nil, errors.New("deployment lock context must not be nil")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return nil, errors.New("deployment lock key must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner, err := newOwnerToken()
	if err != nil {
		return nil, fmt.Errorf("generate deployment lock owner token: %w", err)
	}
	now := time.Now().UnixMilli()
	leaseUntil := time.Now().Add(c.leaseDuration).UnixMilli()
	_, err = c.api.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: aws.String(c.tableName),
		Item: map[string]dynamodbtypes.AttributeValue{
			"lock_key":       &dynamodbtypes.AttributeValueMemberS{Value: key},
			"owner_token":    &dynamodbtypes.AttributeValueMemberS{Value: owner},
			"lease_until_ms": &dynamodbtypes.AttributeValueMemberN{Value: strconv.FormatInt(leaseUntil, 10)},
		},
		ConditionExpression: aws.String("attribute_not_exists(#lock_key) OR #lease_until < :now"),
		ExpressionAttributeNames: map[string]string{
			"#lock_key": "lock_key", "#lease_until": "lease_until_ms",
		},
		ExpressionAttributeValues: map[string]dynamodbtypes.AttributeValue{
			":now": &dynamodbtypes.AttributeValueMemberN{Value: strconv.FormatInt(now, 10)},
		},
	})
	if err != nil {
		var conditional *dynamodbtypes.ConditionalCheckFailedException
		if errors.As(err, &conditional) {
			return nil, fmt.Errorf("%w for key %q", ErrLockHeld, key)
		}
		return nil, fmt.Errorf("acquire DynamoDB deployment lock for %q: %w", key, err)
	}

	leaseContext, cancel := context.WithCancelCause(ctx)
	lease := &ddbLease{
		coordinator: c, key: key, owner: owner,
		ctx: leaseContext, cancel: cancel, done: make(chan struct{}),
	}
	go lease.renew()
	return lease, nil
}

func newOwnerToken() (string, error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

type ddbLease struct {
	coordinator *Coordinator
	key         string
	owner       string
	ctx         context.Context
	cancel      context.CancelCauseFunc
	done        chan struct{}
	releaseOnce sync.Once
	releaseErr  error
}

func (l *ddbLease) Context() context.Context { return l.ctx }

func (l *ddbLease) renew() {
	defer close(l.done)
	ticker := time.NewTicker(l.coordinator.renewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			now := time.Now().UnixMilli()
			leaseUntil := time.Now().Add(l.coordinator.leaseDuration).UnixMilli()
			renewContext, cancel := context.WithTimeout(l.ctx, l.coordinator.renewTimeout)
			_, err := l.coordinator.api.UpdateItem(renewContext, &dynamodb.UpdateItemInput{
				TableName: aws.String(l.coordinator.tableName),
				Key: map[string]dynamodbtypes.AttributeValue{
					"lock_key": &dynamodbtypes.AttributeValueMemberS{Value: l.key},
				},
				UpdateExpression:    aws.String("SET #lease_until = :lease_until"),
				ConditionExpression: aws.String("#owner = :owner AND #lease_until >= :now"),
				ExpressionAttributeNames: map[string]string{
					"#owner": "owner_token", "#lease_until": "lease_until_ms",
				},
				ExpressionAttributeValues: map[string]dynamodbtypes.AttributeValue{
					":owner":       &dynamodbtypes.AttributeValueMemberS{Value: l.owner},
					":lease_until": &dynamodbtypes.AttributeValueMemberN{Value: strconv.FormatInt(leaseUntil, 10)},
					":now":         &dynamodbtypes.AttributeValueMemberN{Value: strconv.FormatInt(now, 10)},
				},
			})
			cancel()
			if err != nil {
				if l.ctx.Err() != nil {
					return
				}
				var conditional *dynamodbtypes.ConditionalCheckFailedException
				if errors.As(err, &conditional) {
					l.cancel(fmt.Errorf("%w: another process acquired the expired lease", ErrLeaseLost))
				} else {
					l.cancel(fmt.Errorf("%w: renew DynamoDB lease: %v", ErrLeaseLost, err))
				}
				return
			}
		}
	}
}

// Release removes only the lease still owned by this process. The lease has an
// expiry timestamp, so a crashed process cannot permanently block a service.
func (l *ddbLease) Release() error {
	l.releaseOnce.Do(func() {
		l.cancel(context.Canceled)
		<-l.done
		ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
		defer cancel()
		_, err := l.coordinator.api.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: aws.String(l.coordinator.tableName),
			Key: map[string]dynamodbtypes.AttributeValue{
				"lock_key": &dynamodbtypes.AttributeValueMemberS{Value: l.key},
			},
			ConditionExpression: aws.String("#owner = :owner"),
			ExpressionAttributeNames: map[string]string{
				"#owner": "owner_token",
			},
			ExpressionAttributeValues: map[string]dynamodbtypes.AttributeValue{
				":owner": &dynamodbtypes.AttributeValueMemberS{Value: l.owner},
			},
		})
		if err != nil {
			var conditional *dynamodbtypes.ConditionalCheckFailedException
			if errors.As(err, &conditional) {
				l.releaseErr = fmt.Errorf("%w: refusing to release a lease owned by another process", ErrLeaseLost)
				return
			}
			l.releaseErr = fmt.Errorf("release DynamoDB deployment lock: %w", err)
		}
	})
	return l.releaseErr
}
