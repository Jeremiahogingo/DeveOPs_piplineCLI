package cli

import (
	"fmt"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/spf13/cobra"
)

func newDoctorCmd(configPath *string, runner docker.CommandRunner) *cobra.Command {
	var environment string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check Docker, Buildx, and configured build inputs",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}

			paths, err := docker.ResolveBuildPaths(cfg.Build.Context, cfg.Build.Dockerfile, cfg.Build.Platform)
			if err != nil {
				return dockerCommandError("validate Docker build inputs", err)
			}
			environmentInfo, err := docker.NewClient(runner).Inspect(cmd.Context())
			if err != nil {
				return fmt.Errorf("inspect Docker environment: %w", err)
			}

			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out,
				"Docker CLI: %s\nDocker client: %s\nDocker daemon: %s\nDocker Buildx: %s\nBuild context: %s\nDockerfile: %s\nPlatform: %s\n",
				environmentInfo.Executable,
				environmentInfo.ClientVersion,
				environmentInfo.ServerVersion,
				environmentInfo.BuildxVersion,
				paths.Context,
				paths.Dockerfile,
				cfg.Build.Platform,
			); err != nil {
				return fmt.Errorf("write Docker diagnostics: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose configuration should be checked")
	return cmd
}
