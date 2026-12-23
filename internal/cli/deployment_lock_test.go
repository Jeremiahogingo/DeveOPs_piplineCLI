package cli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
)

type testDeploymentLock struct {
	mu   sync.Mutex
	held bool
}

type testDeploymentLease struct {
	lock   *testDeploymentLock
	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once
}

func (l *testDeploymentLease) Context() context.Context { return l.ctx }

func (l *testDeploymentLease) Release() error {
	l.once.Do(func() {
		l.cancel()
		l.lock.mu.Lock()
		l.lock.held = false
		l.lock.mu.Unlock()
	})
	return nil
}

func (l *testDeploymentLock) Acquire(ctx context.Context, _ string) (deploymentlock.Lease, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held {
		return nil, deploymentlock.ErrLockHeld
	}
	l.held = true
	leaseContext, cancel := context.WithCancel(ctx)
	return &testDeploymentLease{lock: l, ctx: leaseContext, cancel: cancel}, nil
}

func testDeploymentLockFactory() DeploymentLockFactory {
	lock := &testDeploymentLock{}
	return func(context.Context, string, string, string, time.Duration) (deploymentlock.Acquirer, error) {
		return lock, nil
	}
}

func TestWithDeploymentLockSerializesAndReleasesLease(t *testing.T) {
	factory := testDeploymentLockFactory()
	var nestedErr error

	err := withDeploymentLock(
		context.Background(), factory, "us-east-1", "", "deployment-locks",
		2*time.Minute, "cluster", "service",
		func(context.Context) error {
			nestedErr = withDeploymentLock(
				context.Background(), factory, "us-east-1", "", "deployment-locks",
				2*time.Minute, "cluster", "service",
				func(context.Context) error {
					t.Fatal("nested operation must not run while the lease is held")
					return nil
				},
			)
			return nil
		},
	)
	if err != nil {
		t.Fatalf("outer operation error = %v", err)
	}
	if nestedErr == nil || !strings.Contains(nestedErr.Error(), "already active") {
		t.Fatalf("nested operation error = %v, want already-active message", nestedErr)
	}

	// The lease was released after the outer callback, so a new operation can
	// acquire it immediately.
	if err := withDeploymentLock(
		context.Background(), factory, "us-east-1", "", "deployment-locks",
		2*time.Minute, "cluster", "service",
		func(context.Context) error { return nil },
	); err != nil {
		t.Fatalf("operation after release error = %v", err)
	}
}

func TestWithDeploymentLockReleasesAfterOperationError(t *testing.T) {
	factory := testDeploymentLockFactory()
	operationErr := errors.New("simulated ECS failure")
	err := withDeploymentLock(
		context.Background(), factory, "us-east-1", "", "deployment-locks",
		2*time.Minute, "cluster", "service",
		func(context.Context) error { return operationErr },
	)
	if !errors.Is(err, operationErr) {
		t.Fatalf("withDeploymentLock() error = %v, want operation error", err)
	}
	if err := withDeploymentLock(
		context.Background(), factory, "us-east-1", "", "deployment-locks",
		2*time.Minute, "cluster", "service",
		func(context.Context) error { return nil },
	); err != nil {
		t.Fatalf("lock was not released after operation error: %v", err)
	}
}
