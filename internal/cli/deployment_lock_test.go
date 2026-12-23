package cli

import (
	"context"
	"sync"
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
