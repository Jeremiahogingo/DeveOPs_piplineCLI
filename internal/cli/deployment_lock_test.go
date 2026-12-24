package cli

import (
	"context"
	"sync"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
)

type testDeploymentLockManager struct {
	mu             sync.Mutex
	active         map[string]bool
	acquireErr     error
	acquired       []string
	releaseCount   int
	factoryCount   int
	region         string
	profile        string
	table          string
}

func newTestDeploymentLockManager() *testDeploymentLockManager {
	return &testDeploymentLockManager{active: make(map[string]bool)}
}

func (m *testDeploymentLockManager) Factory(_ context.Context, region, profile, table string) (deploymentlock.Manager, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.factoryCount++
	m.region, m.profile, m.table = region, profile, table
	return m, nil
}

func (m *testDeploymentLockManager) Acquire(ctx context.Context, key string) (deploymentlock.Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.acquired = append(m.acquired, key)
	if m.acquireErr != nil {
		return nil, m.acquireErr
	}
	if m.active[key] {
		return nil, deploymentlock.ErrHeld
	}
	m.active[key] = true
	leaseCtx, cancel := context.WithCancel(ctx)
	return &testDeploymentLease{manager: m, key: key, ctx: leaseCtx, cancel: cancel}, nil
}

type testDeploymentLease struct {
	manager *testDeploymentLockManager
	key     string
	ctx     context.Context
	cancel  context.CancelFunc
	once    sync.Once
}

func (l *testDeploymentLease) Context() context.Context { return l.ctx }
func (l *testDeploymentLease) Err() error                { return nil }

func (l *testDeploymentLease) Release(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	l.once.Do(func() {
		l.cancel()
		l.manager.mu.Lock()
		delete(l.manager.active, l.key)
		l.manager.releaseCount++
		l.manager.mu.Unlock()
	})
	return nil
}

func (m *testDeploymentLockManager) snapshot() (acquired []string, releases, factories int, region, profile, table string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.acquired...), m.releaseCount, m.factoryCount, m.region, m.profile, m.table
}
