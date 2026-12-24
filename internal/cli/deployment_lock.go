package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
)

func acquireDeploymentLock(
	ctx context.Context,
	factory DeploymentLockFactory,
	region, profile, table, cluster, service string,
) (deploymentlock.Lease, func(), error) {
	if factory == nil {
		return nil, nil, errors.New("deployment lock factory is not configured")
	}
	manager, err := factory(ctx, region, profile, table)
	if err != nil {
		return nil, nil, fmt.Errorf("initialize DynamoDB deployment lock: %w", err)
	}
	if manager == nil {
		return nil, nil, errors.New("deployment lock manager is not initialized")
	}
	key := deploymentlock.ResourceKey(region, cluster, service)
	lease, err := manager.Acquire(ctx, key)
	if err != nil {
		if errors.Is(err, deploymentlock.ErrHeld) {
			return nil, nil, fmt.Errorf("%w; wait for the current operation on cluster %q service %q to finish before retrying", err, cluster, service)
		}
		return nil, nil, fmt.Errorf("acquire deployment lock for cluster %q service %q: %w", cluster, service, err)
	}
	if lease == nil || lease.Context() == nil {
		if lease != nil {
			releaseCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = lease.Release(releaseCtx)
			cancel()
		}
		return nil, nil, errors.New("deployment lock manager returned an invalid lease")
	}

	release := func() {
		releaseCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := lease.Release(releaseCtx); err != nil {
			slog.Warn("could not release ECS deployment lock; it will remain unavailable until its lease expires",
				"cluster", cluster, "service", service, "error", err)
		}
	}
	return lease, release, nil
}

func deploymentOperationError(lease deploymentlock.Lease, action string, operationErr error) error {
	if lease != nil {
		if leaseErr := lease.Err(); leaseErr != nil {
			return fmt.Errorf("%s cancelled because exclusive deployment ownership was lost: %w", action, leaseErr)
		}
	}
	return fmt.Errorf("%s: %w", action, operationErr)
}
