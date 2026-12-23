package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymenthistory"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	deployecs "github.com/jeremiahogingo/devops-pipeline-cli/internal/ecs"
	"github.com/spf13/cobra"
)

func newDeployCmd(configPath *string, runner docker.CommandRunner, ecrFactory ECRClientFactory, ecsFactory ECSClientFactory, lockFactory DeploymentLockFactory) *cobra.Command {
	var environment string
	var tag string
	var timeoutOverride string
	var dryRun bool
	var confirmed bool

	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy a digest-pinned ECR image to the configured Amazon ECS service",
		Long:  "Resolve an immutable ECR image tag to its SHA-256 digest, inspect the configured ECS service, optionally print a read-only deployment plan, or register and monitor a new task-definition revision.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}
			if err := requireConfirmation(environment, cfg.Deployment.RequireConfirmation, confirmed, dryRun, "deploy"); err != nil {
				return err
			}

			timeout, err := deploymentTimeout(cfg.Deployment.WaitTimeout, timeoutOverride)
			if err != nil {
				return err
			}
			deployContext, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()

			if cfg.Deployment.RequireCleanGit {
				if err := requireCleanGit(deployContext, runner, cfg.Build.Context); err != nil {
					return err
				}
			}

			imageTag := tag
			if imageTag == "" {
				imageTag, err = docker.ResolveGitTag(deployContext, runner, cfg.Build.Context)
				if err != nil {
					return fmt.Errorf("derive image tag from Git revision: %w", err)
				}
			}

			processRunner, ok := runner.(ecr.DockerRunner)
			if !ok {
				return errors.New("Docker runner does not support the ECR client integration")
			}
			ecrClient, err := ecrFactory(deployContext, cfg.AWS.Region, cfg.AWS.Profile, processRunner)
			if err != nil {
				return fmt.Errorf("initialize AWS ECR client: %w", err)
			}
			imageReference, err := ecrClient.ResolveImage(deployContext, cfg.ECR.Repository, imageTag)
			if err != nil {
				wrapped := fmt.Errorf("resolve ECR image for deployment: %w", err)
				if errors.Is(err, ecr.ErrInvalidTag) {
					return UsageError(wrapped)
				}
				return wrapped
			}

			ecsClient, err := ecsFactory(deployContext, cfg.AWS.Region, cfg.AWS.Profile)
			if err != nil {
				return fmt.Errorf("initialize AWS ECS client: %w", err)
			}
			options := deployecs.DeployOptions{
				Cluster: cfg.ECS.Cluster, Service: cfg.ECS.Service,
				Container: cfg.ECS.Container, Image: imageReference,
			}

			if dryRun {
				plan, err := ecsClient.Plan(deployContext, options)
				if err != nil {
					return fmt.Errorf("plan ECS deployment: %w", err)
				}
				change := "no"
				if plan.ChangeRequired {
					change = "yes"
				}
				if _, err := fmt.Fprintf(cmd.OutOrStdout(),
					"Deployment plan (dry run)\nEnvironment: %s\nCluster: %s\nService: %s\nContainer: %s\nCurrent task definition: %s\nCurrent image: %s\nRequested image: %s\nChange required: %s\nTasks: %d running, %d pending, %d desired\nNo ECS task definition was registered and no service was updated.\n",
					historyEnvironment(environment), plan.Cluster, plan.Service, plan.Container,
					plan.CurrentTaskDefinition, plan.CurrentImage, plan.Image, change,
					plan.RunningCount, plan.PendingCount, plan.DesiredCount,
				); err != nil {
					return fmt.Errorf("write ECS deployment plan: %w", err)
				}
				return nil
			}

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
			var result deployecs.DeployResult
			var record deploymenthistory.Record
			var historyErr error
			lockErr := withDeploymentLock(
				deployContext, lockFactory, cfg.AWS.Region, cfg.AWS.Profile,
				cfg.Deployment.LockTable, lockLeaseDuration, cfg.ECS.Cluster, cfg.ECS.Service,
				func(lockContext context.Context) error {
					slog.Info("starting ECS deployment",
						"cluster", cfg.ECS.Cluster, "service", cfg.ECS.Service,
						"container", cfg.ECS.Container, "image", imageReference,
						"environment", historyEnvironment(environment), "timeout", timeout.String(),
					)
					deployed, deployErr := ecsClient.Deploy(lockContext, options)
					if deployErr != nil {
						return fmt.Errorf("deploy ECS service: %w", deployErr)
					}
					result = deployed
					record, historyErr = store.Append(deploymenthistory.Record{
						Environment: historyEnvironment(environment), Action: "deploy",
						Cluster: result.Cluster, Service: result.Service, Container: result.Container,
						Image: result.Image, PreviousTaskDefinition: result.PreviousTaskDefinition,
						TaskDefinition: result.TaskDefinition, Status: "succeeded",
						NoOp: result.PreviousTaskDefinition == result.TaskDefinition,
					})
					if historyErr != nil {
						slog.Error("ECS deployment succeeded but deployment history could not be persisted", "error", historyErr, "task_definition", result.TaskDefinition)
					}
					return nil
				},
			)
			if lockErr != nil {
				return fmt.Errorf("deploy ECS service: %w", lockErr)
			}

			if _, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Deployment completed successfully\nCluster: %s\nService: %s\nContainer: %s\nImage: %s\nPrevious task definition: %s\nTask definition: %s\nTasks: %d/%d running\n",
				result.Cluster, result.Service, result.Container, result.Image,
				result.PreviousTaskDefinition, result.TaskDefinition,
				result.RunningCount, result.DesiredCount,
			); err != nil {
				return fmt.Errorf("write ECS deployment result: %w", err)
			}
			if historyErr == nil {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "History record: %s\nHistory file: %s\n", record.ID, store.Path()); err != nil {
					return fmt.Errorf("write deployment history reference: %w", err)
				}
			} else {
				if _, err := fmt.Fprintf(cmd.ErrOrStderr(), "Warning: ECS deployment succeeded, but its history record was not saved: %v\n", historyErr); err != nil {
					return fmt.Errorf("write deployment history warning: %w", err)
				}
			}
			slog.Info("ECS deployment completed",
				"cluster", result.Cluster,
				"service", result.Service,
				"task_definition", result.TaskDefinition,
				"image", result.Image,
				"running", result.RunningCount,
				"desired", result.DesiredCount,
			)
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose AWS and ECS configuration should be used")
	cmd.Flags().StringVar(&tag, "tag", "", "Existing immutable ECR image tag (defaults to git-<12-character commit SHA>)")
	cmd.Flags().StringVar(&timeoutOverride, "timeout", "", "Override deployment.wait_timeout for this invocation (for example: 15m)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Resolve and inspect the deployment without changing ECS resources")
	cmd.Flags().BoolVar(&confirmed, "confirm", false, "Acknowledge a deployment to an environment requiring explicit confirmation")
	return cmd
}

func deploymentTimeout(configured, override string) (time.Duration, error) {
	value := configured
	if override != "" {
		value = override
	}
	timeout, err := time.ParseDuration(value)
	if err != nil || timeout <= 0 {
		return 0, UsageError(fmt.Errorf("invalid deployment timeout %q: use a positive duration such as 10m or 1h", value))
	}
	return timeout, nil
}

func requireConfirmation(environment string, configured, confirmed, dryRun bool, action string) error {
	if dryRun {
		return nil
	}
	production := strings.EqualFold(environment, "production")
	if (production || configured) && !confirmed {
		return UsageError(fmt.Errorf("%s requires explicit confirmation for this environment; rerun with --confirm after reviewing the target and image", action))
	}
	return nil
}

func historyEnvironment(environment string) string {
	if strings.TrimSpace(environment) == "" {
		return "default"
	}
	return environment
}

func requireCleanGit(ctx context.Context, runner docker.CommandRunner, directory string) error {
	gitPath, err := runner.LookPath("git")
	if err != nil {
		return fmt.Errorf("deployment requires Git because deployment.require_clean_git is enabled: %w", err)
	}
	var stdout, stderr bytes.Buffer
	if err := runner.Run(ctx, gitPath, []string{"-C", directory, "status", "--porcelain"}, &stdout, &stderr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		return fmt.Errorf("check Git working tree before deployment: %w", err)
	}
	if strings.TrimSpace(stdout.String()) != "" {
		return UsageError(errors.New("Git working tree is not clean; commit or stash changes before deploying, or disable deployment.require_clean_git for this environment"))
	}
	return nil
}
