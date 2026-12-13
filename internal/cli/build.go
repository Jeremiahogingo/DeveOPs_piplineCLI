package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/spf13/cobra"
)

func newBuildCmd(configPath *string, runner docker.CommandRunner) *cobra.Command {
	var environment string
	var tag string
	var timeoutOverride string
	var noCache bool

	cmd := &cobra.Command{
		Use:   "build",
		Short: "Build the configured application image with Docker Buildx",
		Args:  noArgs,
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

			timeoutValue := cfg.Build.Timeout
			if timeoutOverride != "" {
				timeoutValue = timeoutOverride
			}
			timeout, err := time.ParseDuration(timeoutValue)
			if err != nil || timeout <= 0 {
				return UsageError(fmt.Errorf("invalid build timeout %q: use a positive duration such as 30m or 1h", timeoutValue))
			}

			buildContext, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()

			imageName := docker.ImageName(cfg.Project.Name)
			slog.Info("building Docker image",
				"image", imageName,
				"tag", imageTag,
				"platform", cfg.Build.Platform,
				"timeout", timeout.String(),
			)
			result, err := docker.NewClient(runner).Build(buildContext, docker.BuildOptions{
				Context:    cfg.Build.Context,
				Dockerfile: cfg.Build.Dockerfile,
				Platform:   cfg.Build.Platform,
				Target:     cfg.Build.Target,
				Image:      imageName,
				Tag:        imageTag,
				NoCache:    noCache,
			}, cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				var validationErr *docker.ValidationError
				if errors.As(err, &validationErr) {
					return dockerCommandError("build image", err)
				}
				if errors.Is(err, context.Canceled) {
					return err
				}
				return fmt.Errorf("build image: %w", err)
			}
			if err := docker.RunBuild(result, cmd.OutOrStdout()); err != nil {
				return err
			}
			slog.Info("Docker image build completed", "image", result.Reference)
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose configuration should be used")
	cmd.Flags().StringVar(&tag, "tag", "", "Image tag (defaults to git-<12-character commit SHA>)")
	cmd.Flags().StringVar(&timeoutOverride, "timeout", "", "Override the configured build timeout (for example: 45m)")
	cmd.Flags().BoolVar(&noCache, "no-cache", false, "Do not use cached layers when building")
	return cmd
}
