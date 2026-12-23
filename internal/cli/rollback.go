package cli

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymenthistory"
	deployecs "github.com/jeremiahogingo/devops-pipeline-cli/internal/ecs"
	"github.com/spf13/cobra"
)

func newRollbackCmd(configPath *string, ecsFactory ECSClientFactory, lockFactory DeploymentLockFactory) *cobra.Command {
	var environment string
	var targetTaskDefinition string
	var timeoutOverride string
	var confirmed bool

	cmd := &cobra.Command{
		Use:   "rollback",
		Short: "Restore a previously recorded ECS task-definition revision",
		Long:  "Restore the previous successful task-definition revision from the local deployment history, or select another task definition already present in that service's history.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}
			if err := requireConfirmation(environment, cfg.Deployment.RequireConfirmation, confirmed, false, "rollback"); err != nil {
				return err
			}
			timeout, err := deploymentTimeout(cfg.Deployment.WaitTimeout, timeoutOverride)
			if err != nil {
				return err
			}
			rollbackContext, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()

			store, err := deploymenthistory.New(cfg.Deployment.HistoryFile)
			if err != nil {
				return fmt.Errorf("initialize deployment history: %w", err)
			}
			if err := store.EnsureReady(); err != nil {
				return fmt.Errorf("prepare deployment history before changing ECS: %w", err)
			}
			lockLeaseDuration, err := parseDeploymentLockLease(cfg.Deployment.LockLeaseDuration)
			if err != nil {
				return UsageError(err)
			}
			var result deployecs.RollbackResult
			var record deploymenthistory.Record
			var historyErr error
			lockErr := withDeploymentLock(
				rollbackContext, lockFactory, cfg.AWS.Region, cfg.AWS.Profile,
				cfg.Deployment.LockTable, lockLeaseDuration, cfg.ECS.Cluster, cfg.ECS.Service,
				func(lockContext context.Context) error {
					records, listErr := store.List()
					if listErr != nil {
						return fmt.Errorf("read deployment history: %w", listErr)
					}
					var scoped []deploymenthistory.Record
					for _, item := range records {
						if item.Environment == historyEnvironment(environment) &&
							item.Cluster == cfg.ECS.Cluster && item.Service == cfg.ECS.Service {
							scoped = append(scoped, item)
						}
					}
					if len(scoped) == 0 {
						return fmt.Errorf("no deployment history is available for environment %q, cluster %q, service %q",
							historyEnvironment(environment), cfg.ECS.Cluster, cfg.ECS.Service)
					}
					latest := scoped[len(scoped)-1]
					target := targetTaskDefinition
					if target == "" {
						transition, found := latestTaskDefinitionTransition(scoped)
						if !found {
							return fmt.Errorf("no task-definition transition is available to roll back for environment %q, cluster %q, service %q",
								historyEnvironment(environment), cfg.ECS.Cluster, cfg.ECS.Service)
						}
						target = transition.PreviousTaskDefinition
					} else {
						found := false
						for _, item := range scoped {
							if item.TaskDefinition == target || item.PreviousTaskDefinition == target {
								found = true
								break
							}
						}
						if !found {
							return fmt.Errorf("rollback target %q is not present in deployment history for the selected service", target)
						}
					}
					if target == "" {
						return fmt.Errorf("latest history record %q has no previous task definition to restore", latest.ID)
					}

					ecsClient, clientErr := ecsFactory(lockContext, cfg.AWS.Region, cfg.AWS.Profile)
					if clientErr != nil {
						return fmt.Errorf("initialize AWS ECS client: %w", clientErr)
					}
					slog.Info("starting ECS rollback",
						"environment", historyEnvironment(environment), "cluster", cfg.ECS.Cluster,
						"service", cfg.ECS.Service, "target_task_definition", target,
						"expected_current_task_definition", latest.TaskDefinition,
					)
					rolledBack, rollbackErr := ecsClient.Rollback(lockContext, deployecs.RollbackOptions{
						Cluster: cfg.ECS.Cluster, Service: cfg.ECS.Service, Container: cfg.ECS.Container,
						TaskDefinition: target, ExpectedCurrentTaskDefinition: latest.TaskDefinition,
					})
					if rollbackErr != nil {
						return fmt.Errorf("rollback ECS service: %w", rollbackErr)
					}
					result = rolledBack
					record, historyErr = store.Append(deploymenthistory.Record{
						Environment: historyEnvironment(environment), Action: "rollback",
						Cluster: result.Cluster, Service: result.Service, Container: result.Container,
						Image: result.Image, PreviousTaskDefinition: result.PreviousTaskDefinition,
						TaskDefinition: result.TaskDefinition, Status: "succeeded",
						NoOp: result.PreviousTaskDefinition == result.TaskDefinition,
					})
					if historyErr != nil {
						slog.Error("ECS rollback succeeded but deployment history could not be persisted", "error", historyErr, "task_definition", result.TaskDefinition)
					}
					return nil
				},
			)
			if lockErr != nil {
				return lockErr
			}

			if _, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Rollback completed successfully\nCluster: %s\nService: %s\nContainer: %s\nImage: %s\nRestored task definition: %s\nTasks: %d/%d running\n",
				result.Cluster, result.Service, result.Container, result.Image, result.TaskDefinition,
				result.RunningCount, result.DesiredCount,
			); err != nil {
				return fmt.Errorf("write ECS rollback result: %w", err)
			}
			if historyErr == nil {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "History record: %s\n", record.ID); err != nil {
					return fmt.Errorf("write rollback history reference: %w", err)
				}
			} else {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Warning: ECS rollback succeeded, but its history record was not saved: %v\n", historyErr); err != nil {
					return fmt.Errorf("write rollback history warning: %w", err)
				}
			}
			slog.Info("ECS rollback completed", "task_definition", result.TaskDefinition, "image", result.Image)
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose ECS service should be rolled back")
	cmd.Flags().StringVar(&targetTaskDefinition, "to", "", "Previously recorded task-definition ARN (defaults to the previous revision)")
	cmd.Flags().StringVar(&timeoutOverride, "timeout", "", "Override deployment.wait_timeout for this invocation (for example: 15m)")
	cmd.Flags().BoolVar(&confirmed, "confirm", false, "Acknowledge a rollback to an environment requiring explicit confirmation")
	return cmd
}

// latestTaskDefinitionTransition returns the newest record that changed the
// task-definition revision. No-op records are deliberately skipped so that a
// repeated deploy or rollback cannot overwrite the previous meaningful target.
func latestTaskDefinitionTransition(records []deploymenthistory.Record) (deploymenthistory.Record, bool) {
	for i := len(records) - 1; i >= 0; i-- {
		if !records[i].IsNoOp() {
			return records[i], true
		}
	}
	return deploymenthistory.Record{}, false
}
