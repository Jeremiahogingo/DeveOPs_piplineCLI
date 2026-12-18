package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	"github.com/spf13/cobra"
)

func newPublishCmd(configPath *string, runner docker.CommandRunner, ecrFactory ECRClientFactory) *cobra.Command {
	var environment string
	var tag string
	var timeoutOverride string

	cmd := &cobra.Command{
		Use:     "publish",
		Aliases: []string{"push"},
		Short:   "Publish a locally built image to Amazon ECR",
		Long:    "Publish the local image created by devops build to an existing ECR repository with immutable image tags. The command authenticates using the AWS SDK credential chain and reports the pushed image digest.",
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}

			imageTag := tag
			if imageTag == "" {
				imageTag, err = docker.ResolveGitTag(cmd.Context(), runner, cfg.Build.Context)
				if err != nil {
					return fmt.Errorf("derive image tag from Git revision: %w", err)
				}
			}

			timeoutValue := cfg.WithDefaults().ECR.PushTimeout
			if timeoutOverride != "" {
				timeoutValue = timeoutOverride
			}
			timeout, err := time.ParseDuration(timeoutValue)
			if err != nil || timeout <= 0 {
				return UsageError(fmt.Errorf("invalid ECR push timeout %q: use a positive duration such as 30m or 1h", timeoutValue))
			}
			pushContext, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()

			processRunner, ok := runner.(ecr.DockerRunner)
			if !ok {
				return errors.New("Docker runner does not support secure standard-input authentication required by the ECR integration")
			}
			client, err := ecrFactory(pushContext, cfg.AWS.Region, cfg.AWS.Profile, processRunner)
			if err != nil {
				return fmt.Errorf("initialize AWS ECR client: %w", err)
			}

			localImage := docker.ImageName(cfg.Project.Name)
			slog.Info("publishing Docker image to ECR",
				"repository", cfg.ECR.Repository,
				"tag", imageTag,
				"region", cfg.AWS.Region,
				"timeout", timeout.String(),
			)
			result, err := client.Push(pushContext, ecr.PushOptions{
				Repository: cfg.ECR.Repository,
				LocalImage: localImage,
				Tag:        imageTag,
			}, cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				wrapped := fmt.Errorf("publish image: %w", err)
				if errors.Is(err, ecr.ErrInvalidTag) {
					return UsageError(wrapped)
				}
				return wrapped
			}

			if _, err := fmt.Fprintf(cmd.OutOrStdout(),
				"Published image: %s\nImage digest: %s\nDigest reference: %s@%s\n",
				result.ImageURI, result.Digest, result.RepositoryURI, result.Digest,
			); err != nil {
				return fmt.Errorf("write ECR publish result: %w", err)
			}
			slog.Info("Docker image published", "image", result.ImageURI, "digest", result.Digest)
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose AWS and ECR configuration should be used")
	cmd.Flags().StringVar(&tag, "tag", "", "Image tag (defaults to git-<12-character commit SHA>)")
	cmd.Flags().StringVar(&timeoutOverride, "timeout", "", "Override the configured ECR push timeout (for example: 45m)")
	return cmd
}
