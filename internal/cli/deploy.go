package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	deployecs "github.com/jeremiahogingo/devops-pipeline-cli/internal/ecs"
	"github.com/spf13/cobra"
)

func newDeployCmd(configPath *string, runner docker.CommandRunner, ecrFactory ECRClientFactory, ecsFactory ECSClientFactory) *cobra.Command {
	var environment string
	var tag string
	var timeoutOverride string

	cmd := &cobra.Command{
		Use:   "deploy",
		Short: "Deploy a digest-pinned ECR image to the configured Amazon ECS service",
		Long:  "Resolve an immutable ECR image tag to its SHA-256 digest, register a new revision of the existing ECS task definition, update the configured service, and wait for the service to stabilize.",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}

			timeoutValue := cfg.WithDefaults().Deployment.WaitTimeout
			if timeoutOverride != "" {
				timeoutValue = timeoutOverride
			}
			timeout, err := time.ParseDuration(timeoutValue)
			if err != nil || timeout <= 0 {
				return UsageError(fmt.Errorf("invalid deployment timeout %q: use a positive duration such as 10m or 1h", timeoutValue))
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

			slog.Info("starting ECS deployment",
				"cluster", cfg.ECS.Cluster,
				"service", cfg.ECS.Service,
				"container", cfg.ECS.Container,
				"image", imageReference,
				"environment", environment,
				"timeout", timeout.String(),
			)
			result, err := ecsClient.Deploy(deployContext, deployecs.DeployOptions{
				Cluster:   cfg.ECS.Cluster,
				Service:   cfg.ECS.Service,
				Container: cfg.ECS.Container,
				Image:     imageReference,
			})
			if err != nil {
				return fmt.Errorf("deploy ECS service: %w", err)
			}

			if _, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Deployment completed successfully\nCluster: %s\nService: %s\nContainer: %s\nImage: %s\nPrevious task definition: %s\nTask definition: %s\nTasks: %d/%d running\n",
				result.Cluster, result.Service, result.Container, result.Image,
				result.PreviousTaskDefinition, result.TaskDefinition,
				result.RunningCount, result.DesiredCount,
			); err != nil {
				return fmt.Errorf("write ECS deployment result: %w", err)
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
	return cmd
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
