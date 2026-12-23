package deploymentlock

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	dynamodbtypes "github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

type fakeDynamoAPI struct {
	mu        sync.Mutex
	item      map[string]dynamodbtypes.AttributeValue
	updateErr error
}

func (f *fakeDynamoAPI) PutItem(_ context.Context, input *dynamodb.PutItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	now, _ := strconv.ParseInt(input.ExpressionAttributeValues[":now"].(*dynamodbtypes.AttributeValueMemberN).Value, 10, 64)
	if f.item != nil {
		lease, _ := strconv.ParseInt(f.item["lease_until_ms"].(*dynamodbtypes.AttributeValueMemberN).Value, 10, 64)
		if lease >= now {
			return nil, &dynamodbtypes.ConditionalCheckFailedException{}
		}
	}
	f.item = cloneItem(input.Item)
	return &dynamodb.PutItemOutput{}, nil
}

func (f *fakeDynamoAPI) UpdateItem(_ context.Context, input *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.updateErr != nil {
		return nil, f.updateErr
	}
	if f.item == nil || stringAttribute(f.item, "owner_token") != stringAttribute(input.ExpressionAttributeValues, ":owner") {
		return nil, &dynamodbtypes.ConditionalCheckFailedException{}
	}
	now, _ := strconv.ParseInt(input.ExpressionAttributeValues[":now"].(*dynamodbtypes.AttributeValueMemberN).Value, 10, 64)
	lease, _ := strconv.ParseInt(f.item["lease_until_ms"].(*dynamodbtypes.AttributeValueMemberN).Value, 10, 64)
	if lease < now {
		return nil, &dynamodbtypes.ConditionalCheckFailedException{}
	}
	f.item["lease_until_ms"] = input.ExpressionAttributeValues[":lease_until"]
	return &dynamodb.UpdateItemOutput{}, nil
}

func (f *fakeDynamoAPI) DeleteItem(_ context.Context, input *dynamodb.DeleteItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.item == nil || stringAttribute(f.item, "owner_token") != stringAttribute(input.ExpressionAttributeValues, ":owner") {
		return nil, &dynamodbtypes.ConditionalCheckFailedException{}
	}
	f.item = nil
	return &dynamodb.DeleteItemOutput{}, nil
}

func cloneItem(item map[string]dynamodbtypes.AttributeValue) map[string]dynamodbtypes.AttributeValue {
	copy := make(map[string]dynamodbtypes.AttributeValue, len(item))
	for key, value := range item {
		copy[key] = value
	}
	return copy
}

func stringAttribute(item map[string]dynamodbtypes.AttributeValue, key string) string {
	value, ok := item[key].(*dynamodbtypes.AttributeValueMemberS)
	if !ok {
		return ""
	}
	return value.Value
}

func TestServiceKeyIsStableAndScopedToTarget(t *testing.T) {
	first := ServiceKey("us-east-1", "cluster-a", "service-a")
	if first != ServiceKey("us-east-1", "cluster-a", "service-a") {
		t.Fatal("identical service identity produced different lock keys")
	}
	for _, other := range []string{
		ServiceKey("eu-west-1", "cluster-a", "service-a"),
		ServiceKey("us-east-1", "cluster-b", "service-a"),
		ServiceKey("us-east-1", "cluster-a", "service-b"),
	} {
		if first == other {
			t.Fatalf("different service identity reused lock key %q", other)
		}
	}
}

func TestCoordinatorSerializesSeparateInstancesAndReleases(t *testing.T) {
	api := &fakeDynamoAPI{}
	first, err := New(api, "deployment-locks", DefaultLeaseDuration)
	if err != nil {
		t.Fatal(err)
	}
	second, err := New(api, "deployment-locks", DefaultLeaseDuration)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := first.Acquire(context.Background(), "service-key")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Acquire(context.Background(), "service-key"); !errors.Is(err, ErrLockHeld) {
		t.Fatalf("second Acquire() error = %v, want ErrLockHeld", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
	next, err := second.Acquire(context.Background(), "service-key")
	if err != nil {
		t.Fatalf("Acquire() after release error = %v", err)
	}
	if err := next.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestExpiredLeaseCanBeReclaimed(t *testing.T) {
	api := &fakeDynamoAPI{
		item: map[string]dynamodbtypes.AttributeValue{
			"lock_key":       &dynamodbtypes.AttributeValueMemberS{Value: "service-key"},
			"owner_token":    &dynamodbtypes.AttributeValueMemberS{Value: "dead-process"},
			"lease_until_ms": &dynamodbtypes.AttributeValueMemberN{Value: "1"},
		},
	}
	coordinator, err := New(api, "deployment-locks", DefaultLeaseDuration)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := coordinator.Acquire(context.Background(), "service-key")
	if err != nil {
		t.Fatalf("could not reclaim expired lease: %v", err)
	}
	if err := lease.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseCannotDeleteAnotherOwnerLease(t *testing.T) {
	api := &fakeDynamoAPI{}
	coordinator, err := newCoordinator(api, "deployment-locks", time.Second, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := coordinator.Acquire(context.Background(), "service-key")
	if err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	api.item["owner_token"] = &dynamodbtypes.AttributeValueMemberS{Value: "new-owner"}
	api.mu.Unlock()
	if err := lease.Release(); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("Release() error = %v, want ErrLeaseLost", err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if stringAttribute(api.item, "owner_token") != "new-owner" {
		t.Fatal("old lease deleted the new owner's lock")
	}
}

func TestRenewalFailureCancelsOperationContext(t *testing.T) {
	api := &fakeDynamoAPI{updateErr: errors.New("simulated DynamoDB outage")}
	coordinator, err := newCoordinator(api, "deployment-locks", time.Second, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	lease, err := coordinator.Acquire(context.Background(), "service-key")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	select {
	case <-lease.Context().Done():
		if !errors.Is(context.Cause(lease.Context()), ErrLeaseLost) {
			t.Fatalf("context cause = %v, want ErrLeaseLost", context.Cause(lease.Context()))
		}
	case <-time.After(time.Second):
		t.Fatal("operation context was not cancelled when lease renewal failed")
	}
}

func TestCoordinatorRejectsInvalidTableNames(t *testing.T) {
	api := &fakeDynamoAPI{}
	for _, table := range []string{"", "ab", "bad/table", "bad table", strings.Repeat("a", 256)} {
		_, err := New(api, table, DefaultLeaseDuration)
		if err == nil {
			t.Errorf("New() accepted invalid table name %q", table)
		}
	}
	if _, err := New(api, "valid.table-name_1", DefaultLeaseDuration); err != nil {
		t.Fatalf("New() rejected valid table name: %v", err)
	}
}
