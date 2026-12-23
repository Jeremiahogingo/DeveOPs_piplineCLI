package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
)

func withDeploymentLock(
	ctx context.Context,
	factory DeploymentLockFactory,
	region, profile, table string,
	leaseDuration time.Duration,
	cluster, service string,
	operation func(context.Context) error,
) error {
	if factory == nil {
		return errors.New("deployment lock factory is not configured")
	}
	coordinator, err := factory(ctx, region, profile, table, leaseDuration)
	if err != nil {
		return fmt.Errorf("initialize shared ECS deployment lock: %w", err)
	}
	lease, err := coordinator.Acquire(ctx, deploymentlock.ServiceKey(region, cluster, service))
	if err != nil {
		if errors.Is(err, deploymentlock.ErrLockHeld) {
			return fmt.Errorf("another deployment or rollback is already active for ECS service %q in cluster %q; wait for it to finish before retrying", service, cluster)
		}
		return fmt.Errorf("acquire shared ECS deployment lock: %w", err)
	}
	operationErr := operation(lease.Context())
	leaseContextErr := context.Cause(lease.Context())
	if leaseContextErr != nil {
		leaseContextErr = fmt.Errorf("deployment lock context ended before the operation completed: %w", leaseContextErr)
		operationErr = errors.Join(operationErr, leaseContextErr)
	}
	releaseErr := lease.Release()
	if releaseErr != nil {
		releaseErr = fmt.Errorf("release shared ECS deployment lock (the lease expires automatically): %w", releaseErr)
		if operationErr != nil {
			return errors.Join(operationErr, releaseErr)
		}
		return fmt.Errorf("the ECS operation may have completed, but %w", releaseErr)
	}
	return operationErr
}

func parseDeploymentLockLease(value string) (time.Duration, error) {
	lease, err := time.ParseDuration(value)
	if err != nil || lease < 30*time.Second {
		return 0, fmt.Errorf("invalid deployment lock lease duration %q: use at least 30s, for example 2m", value)
	}
	return lease, nil
}
