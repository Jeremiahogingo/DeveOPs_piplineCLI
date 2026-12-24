// Package deploymentlock provides a DynamoDB-backed lease for coordinating
// mutating ECS operations across CLI processes and operator workstations.
package deploymentlock

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
)

const (
	// DefaultTableName is the DynamoDB table used when deployment.lock_table is omitted.
	DefaultTableName = "devops-deployment-locks"
	DefaultLeaseDuration = 2 * time.Minute
	renewalTimeout = 10 * time.Second
)

var (
	// ErrHeld indicates that another CLI process currently owns the service lock.
	ErrHeld = errors.New("deployment lock is already held")
	// ErrLeaseLost indicates that this process can no longer prove it owns the lock.
	ErrLeaseLost = errors.New("deployment lock lease was lost")
)

// API is the small DynamoDB surface needed to acquire, renew, and release a lease.
type API interface {
	PutItem(context.Context, *dynamodb.PutItemInput, ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error)
	UpdateItem(context.Context, *dynamodb.UpdateItemInput, ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error)
	DeleteItem(context.Context, *dynamodb.DeleteItemInput, ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error)
}

// Lease represents exclusive ownership of one ECS service operation.
type Lease interface {
	Context() context.Context
	Err() error
	Release(context.Context) error
}

// Manager acquires leases for ECS resources.
type Manager interface {
	Acquire(context.Context, string) (Lease, error)
}

// Client coordinates ECS operations through conditional DynamoDB writes.
type Client struct {
	api           API
	table         string
	region        string
	leaseDuration time.Duration
}

// NewClient creates a lock client using the production lease duration.
func NewClient(api API, table string) *Client {
	return NewClientWithLeaseDuration(api, table, DefaultLeaseDuration)
}

// NewClientWithLeaseDuration creates a client with a custom lease duration.
// The custom duration is primarily useful for deterministic tests.
func NewClientWithLeaseDuration(api API, table string, leaseDuration time.Duration) *Client {
	return &Client{api: api, table: strings.TrimSpace(table), leaseDuration: leaseDuration}
}

// NewAWSClient creates a DynamoDB lock client using the standard AWS SDK
// credential chain, optional shared profile, and selected region.
func NewAWSClient(ctx context.Context, region, profile, table string) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("deployment lock context must not be nil")
	}
	region = strings.TrimSpace(region)
	table = strings.TrimSpace(table)
	if region == "" {
		return nil, errors.New("AWS region is required for deployment locking")
	}
	if table == "" {
		return nil, errors.New("DynamoDB deployment lock table is required")
	}
	options := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(region)}
	if strings.TrimSpace(profile) != "" {
		options = append(options, awsconfig.WithSharedConfigProfile(profile))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("load AWS credentials for DynamoDB deployment locking: %w", err)
	}
	client := NewClient(dynamodb.NewFromConfig(cfg), table)
	client.region = region
	return client, nil
}

// ResourceKey identifies one ECS service in one AWS region. The DynamoDB table
// is account-scoped, so identical resource names in another account do not
// share the lock item.
func ResourceKey(region, cluster, service string) string {
	return fmt.Sprintf("ecs|%s|%s|%s", strings.TrimSpace(region), strings.TrimSpace(cluster), strings.TrimSpace(service))
}

// Acquire atomically creates a lock item, or replaces an expired item. It fails
// immediately when another owner still holds the lease.
func (c *Client) Acquire(ctx context.Context, key string) (Lease, error) {
	if c == nil || c.api == nil {
		return nil, errors.New("DynamoDB deployment lock client is not initialized")
	}
	if ctx == nil {
		return nil, errors.New("deployment lock context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if c.table == "" {
		return nil, errors.New("DynamoDB deployment lock table is required")
	}
	if strings.TrimSpace(key) == "" {
		return nil, errors.New("deployment lock key is required")
	}
	if c.leaseDuration < time.Second {
		return nil, errors.New("deployment lock lease duration must be at least one second")
	}

	token, err := newOwnerToken()
	if err != nil {
		return nil, fmt.Errorf("generate deployment lock owner token: %w", err)
	}
	now := time.Now().Unix()
	expires := time.Now().Add(c.leaseDuration).Unix()
	if expires <= now {
		expires = now + 1
	}
	_, err = c.api.PutItem(ctx, &dynamodb.PutItemInput{
		TableName: &c.table,
		Item: map[string]types.AttributeValue{
			"lock_key":    &types.AttributeValueMemberS{Value: key},
			"owner_token": &types.AttributeValueMemberS{Value: token},
			"acquired_at": &types.AttributeValueMemberN{Value: fmt.Sprint(now)},
			"expires_at": &types.AttributeValueMemberN{Value: fmt.Sprint(expires)},
		},
		ConditionExpression: awsString("attribute_not_exists(#lock_key) OR #expires_at < :now"),
		ExpressionAttributeNames: map[string]string{
			"#lock_key":   "lock_key",
			"#expires_at": "expires_at",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":now": &types.AttributeValueMemberN{Value: fmt.Sprint(now)},
		},
	})
	if err != nil {
		switch apiErrorCode(err) {
		case "ConditionalCheckFailedException":
			return nil, fmt.Errorf("%w for ECS resource %q; another deploy or rollback may be running", ErrHeld, key)
		case "ResourceNotFoundException":
			return nil, fmt.Errorf("DynamoDB deployment lock table %q was not found in AWS region %q; create the table before deploying: %w", c.table, c.region, err)
		default:
			return nil, fmt.Errorf("acquire DynamoDB deployment lock for %q: %w", key, err)
		}
	}

	interval := c.leaseDuration / 3
	if interval < 10*time.Millisecond {
		interval = 10 * time.Millisecond
	}
	leaseCtx, cancel := context.WithCancelCause(ctx)
	lease := &dynamoLease{
		api: c.api, table: c.table, key: key, token: token,
		duration: c.leaseDuration, interval: interval,
		ctx: leaseCtx, cancel: cancel, done: make(chan struct{}),
	}
	go lease.renewLoop()
	return lease, nil
}

type dynamoLease struct {
	api      API
	table    string
	key      string
	token    string
	duration time.Duration
	interval time.Duration
	ctx      context.Context
	cancel   context.CancelCauseFunc
	done     chan struct{}

	stopOnce    sync.Once
	releaseOnce sync.Once
	releaseErr  error
}

func (l *dynamoLease) Context() context.Context { return l.ctx }

// Err reports whether a renewal failed and ownership can no longer be proven.
func (l *dynamoLease) Err() error {
	cause := context.Cause(l.ctx)
	if errors.Is(cause, ErrLeaseLost) {
		return cause
	}
	return nil
}

func (l *dynamoLease) renewLoop() {
	defer close(l.done)
	ticker := time.NewTicker(l.interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-ticker.C:
			if l.ctx.Err() != nil {
				return
			}
			if err := l.renew(); err != nil {
				l.cancel(fmt.Errorf("%w: renew DynamoDB lease for %q: %v", ErrLeaseLost, l.key, err))
				return
			}
		}
	}
}

func (l *dynamoLease) renew() error {
	now := time.Now().Unix()
	expires := time.Now().Add(l.duration).Unix()
	if expires <= now {
		expires = now + 1
	}
	timeout := l.interval
	if timeout > renewalTimeout || timeout <= 0 {
		timeout = renewalTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, err := l.api.UpdateItem(ctx, &dynamodb.UpdateItemInput{
		TableName: &l.table,
		Key: map[string]types.AttributeValue{
			"lock_key": &types.AttributeValueMemberS{Value: l.key},
		},
		UpdateExpression:    awsString("SET #expires_at = :expires_at, #renewed_at = :now"),
		ConditionExpression: awsString("#owner_token = :owner AND #expires_at >= :now"),
		ExpressionAttributeNames: map[string]string{
			"#expires_at":  "expires_at",
			"#renewed_at":  "renewed_at",
			"#owner_token": "owner_token",
		},
		ExpressionAttributeValues: map[string]types.AttributeValue{
			":owner":      &types.AttributeValueMemberS{Value: l.token},
			":now":        &types.AttributeValueMemberN{Value: fmt.Sprint(now)},
			":expires_at": &types.AttributeValueMemberN{Value: fmt.Sprint(expires)},
		},
	})
	return err
}

// Release stops renewal and deletes only the item still owned by this lease.
// An expired owner cannot delete a lock acquired by another process.
func (l *dynamoLease) Release(ctx context.Context) error {
	if l == nil {
		return nil
	}
	if ctx == nil {
		return errors.New("deployment lock release context must not be nil")
	}
	l.stopOnce.Do(func() {
		l.cancel(context.Canceled)
		<-l.done
	})
	l.releaseOnce.Do(func() {
		if leaseErr := l.Err(); leaseErr != nil {
			l.releaseErr = leaseErr
			return
		}
		_, err := l.api.DeleteItem(ctx, &dynamodb.DeleteItemInput{
			TableName: &l.table,
			Key: map[string]types.AttributeValue{
				"lock_key": &types.AttributeValueMemberS{Value: l.key},
			},
			ConditionExpression: awsString("#owner_token = :owner"),
			ExpressionAttributeNames: map[string]string{"#owner_token": "owner_token"},
			ExpressionAttributeValues: map[string]types.AttributeValue{
				":owner": &types.AttributeValueMemberS{Value: l.token},
			},
		})
		if err != nil {
			if apiErrorCode(err) == "ConditionalCheckFailedException" {
				l.releaseErr = fmt.Errorf("%w: ownership changed before release for %q", ErrLeaseLost, l.key)
			} else {
				l.releaseErr = fmt.Errorf("release DynamoDB deployment lock for %q: %w", l.key, err)
			}
		}
	})
	return l.releaseErr
}

func newOwnerToken() (string, error) {
	var bytes [24]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes[:]), nil
}

func apiErrorCode(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func awsString(value string) *string { return &value }
