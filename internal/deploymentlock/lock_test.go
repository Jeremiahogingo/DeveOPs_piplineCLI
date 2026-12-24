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
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/smithy-go"
)

type fakeDynamoAPI struct {
	mu    sync.Mutex
	items map[string]map[string]types.AttributeValue
}

func newFakeDynamoAPI() *fakeDynamoAPI {
	return &fakeDynamoAPI{items: make(map[string]map[string]types.AttributeValue)}
}

func (f *fakeDynamoAPI) PutItem(_ context.Context, input *dynamodb.PutItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.PutItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := input.Item["lock_key"].(*types.AttributeValueMemberS).Value
	now := numberValue(input.ExpressionAttributeValues[":now"])
	if existing, ok := f.items[key]; ok && numberValue(existing["expires_at"]) >= now {
		return nil, fakeAPIError{code: "ConditionalCheckFailedException"}
	}
	item := make(map[string]types.AttributeValue, len(input.Item))
	for name, value := range input.Item {
		item[name] = value
	}
	f.items[key] = item
	return &dynamodb.PutItemOutput{}, nil
}

func (f *fakeDynamoAPI) UpdateItem(_ context.Context, input *dynamodb.UpdateItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.UpdateItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := input.Key["lock_key"].(*types.AttributeValueMemberS).Value
	item, ok := f.items[key]
	if !ok {
		return nil, fakeAPIError{code: "ConditionalCheckFailedException"}
	}
	owner := input.ExpressionAttributeValues[":owner"].(*types.AttributeValueMemberS).Value
	now := numberValue(input.ExpressionAttributeValues[":now"])
	if item["owner_token"].(*types.AttributeValueMemberS).Value != owner || numberValue(item["expires_at"]) < now {
		return nil, fakeAPIError{code: "ConditionalCheckFailedException"}
	}
	item["expires_at"] = input.ExpressionAttributeValues[":expires_at"]
	item["renewed_at"] = input.ExpressionAttributeValues[":now"]
	return &dynamodb.UpdateItemOutput{}, nil
}

func (f *fakeDynamoAPI) DeleteItem(_ context.Context, input *dynamodb.DeleteItemInput, _ ...func(*dynamodb.Options)) (*dynamodb.DeleteItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := input.Key["lock_key"].(*types.AttributeValueMemberS).Value
	item, ok := f.items[key]
	if !ok {
		return nil, fakeAPIError{code: "ConditionalCheckFailedException"}
	}
	owner := input.ExpressionAttributeValues[":owner"].(*types.AttributeValueMemberS).Value
	if item["owner_token"].(*types.AttributeValueMemberS).Value != owner {
		return nil, fakeAPIError{code: "ConditionalCheckFailedException"}
	}
	delete(f.items, key)
	return &dynamodb.DeleteItemOutput{}, nil
}

func (f *fakeDynamoAPI) expire(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if item, ok := f.items[key]; ok {
		item["expires_at"] = &types.AttributeValueMemberN{Value: "1"}
	}
}

func (f *fakeDynamoAPI) has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.items[key]
	return ok
}

func numberValue(value types.AttributeValue) int64 {
	parsed, _ := strconv.ParseInt(value.(*types.AttributeValueMemberN).Value, 10, 64)
	return parsed
}

type fakeAPIError struct{ code string }

func (e fakeAPIError) Error() string        { return e.code }
func (e fakeAPIError) ErrorCode() string    { return e.code }
func (e fakeAPIError) ErrorMessage() string { return e.code }
func (e fakeAPIError) ErrorFault() smithy.Fault {
	return smithy.FaultClient
}

func TestAcquirePreventsASecondOwnerAndReleaseAllowsNextOwner(t *testing.T) {
	api := newFakeDynamoAPI()
	manager := NewClient(api, "locks")
	key := ResourceKey("us-east-1", "cluster-a", "service-a")

	first, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatalf("first Acquire() error = %v", err)
	}
	if _, err := manager.Acquire(context.Background(), key); !errors.Is(err, ErrHeld) {
		t.Fatalf("second Acquire() error = %v, want ErrHeld", err)
	}
	if err := first.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	second, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatalf("Acquire() after release error = %v", err)
	}
	if err := second.Release(context.Background()); err != nil {
		t.Fatalf("second Release() error = %v", err)
	}
	if api.has(key) {
		t.Fatal("lock item remains after the owner releases it")
	}
}

func TestAcquireCanReplaceAnExpiredLeaseWithoutDeletingReplacement(t *testing.T) {
	api := newFakeDynamoAPI()
	manager := NewClient(api, "locks")
	key := ResourceKey("us-east-1", "cluster-a", "service-a")

	first, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	api.expire(key)
	second, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatalf("Acquire() should replace an expired lease: %v", err)
	}
	if err := first.Release(context.Background()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("stale owner Release() error = %v, want ErrLeaseLost", err)
	}
	if !api.has(key) {
		t.Fatal("stale owner deleted the replacement lock")
	}
	if err := second.Release(context.Background()); err != nil {
		t.Fatalf("replacement owner Release() error = %v", err)
	}
}

func TestLeaseRenewalAndRelease(t *testing.T) {
	api := newFakeDynamoAPI()
	manager := NewClientWithLeaseDuration(api, "locks", 150*time.Millisecond)
	key := ResourceKey("us-east-1", "cluster-a", "service-a")
	lease, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(70 * time.Millisecond)
	if err := lease.Err(); err != nil {
		t.Fatalf("lease Err() = %v", err)
	}
	if err := lease.Release(context.Background()); err != nil {
		t.Fatalf("Release() error = %v", err)
	}
	if lease.Context().Err() == nil {
		t.Fatal("released lease context should be canceled")
	}
}

func TestLeaseStopsWorkWhenRenewalLosesOwnership(t *testing.T) {
	api := newFakeDynamoAPI()
	manager := NewClientWithLeaseDuration(api, "locks", 120*time.Millisecond)
	key := ResourceKey("us-east-1", "cluster-a", "service-a")
	lease, err := manager.Acquire(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	api.expire(key)
	select {
	case <-lease.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("lease context was not cancelled after renewal lost ownership")
	}
	if !errors.Is(lease.Err(), ErrLeaseLost) {
		t.Fatalf("lease Err() = %v, want ErrLeaseLost", lease.Err())
	}
	if err := lease.Release(context.Background()); !errors.Is(err, ErrLeaseLost) {
		t.Fatalf("Release() error = %v, want ErrLeaseLost", err)
	}
}

func TestAcquireRejectsInvalidArguments(t *testing.T) {
	tests := []struct {
		name    string
		client  *Client
		ctx     context.Context
		key     string
		wantErr string
	}{
		{name: "nil context", client: NewClient(newFakeDynamoAPI(), "locks"), key: "key", wantErr: "context must not be nil"},
		{name: "empty table", client: NewClient(newFakeDynamoAPI(), " "), ctx: context.Background(), key: "key", wantErr: "table is required"},
		{name: "empty key", client: NewClient(newFakeDynamoAPI(), "locks"), ctx: context.Background(), key: " ", wantErr: "lock key is required"},
		{name: "short lease", client: NewClientWithLeaseDuration(newFakeDynamoAPI(), "locks", time.Millisecond), ctx: context.Background(), key: "key", wantErr: "at least one second"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := test.client.Acquire(test.ctx, test.key)
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("Acquire() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestResourceKeySeparatesRegionClusterAndService(t *testing.T) {
	base := ResourceKey("us-east-1", "cluster-a", "service-a")
	for _, other := range []string{
		ResourceKey("eu-west-1", "cluster-a", "service-a"),
		ResourceKey("us-east-1", "cluster-b", "service-a"),
		ResourceKey("us-east-1", "cluster-a", "service-b"),
	} {
		if other == base {
			t.Fatalf("resource key collision: %q", base)
		}
	}
}

func TestConcurrentAcquisitionHasExactlyOneWinner(t *testing.T) {
	api := newFakeDynamoAPI()
	manager := NewClient(api, "locks")
	key := ResourceKey("us-east-1", "cluster-a", "service-a")

	const contenders = 16
	var group sync.WaitGroup
	leases := make(chan Lease, contenders)
	errs := make(chan error, contenders)
	for i := 0; i < contenders; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			lease, err := manager.Acquire(context.Background(), key)
			if err != nil {
				errs <- err
				return
			}
			leases <- lease
		}()
	}
	group.Wait()
	close(leases)
	close(errs)

	var winners int
	var winner Lease
	for lease := range leases {
		winners++
		winner = lease
	}
	if winners != 1 {
		t.Fatalf("concurrent lock winners = %d, want exactly one", winners)
	}
	for err := range errs {
		if !errors.Is(err, ErrHeld) {
			t.Fatalf("losing acquisition error = %v, want ErrHeld", err)
		}
	}
	if err := winner.Release(context.Background()); err != nil {
		t.Fatalf("release winning concurrent lease: %v", err)
	}
}
