package cli

import (
	"fmt"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	"github.com/spf13/cobra"
)

func newDoctorCmd(configPath *string, runner docker.CommandRunner, ecrFactory ECRClientFactory) *cobra.Command {
	var environment string
	var checkAWS bool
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

			if checkAWS {
				processRunner, ok := runner.(ecr.DockerRunner)
				if !ok {
					return fmt.Errorf("Docker runner does not support secure standard-input authentication required by the ECR integration")
				}
				client, err := ecrFactory(cmd.Context(), cfg.AWS.Region, cfg.AWS.Profile, processRunner)
				if err != nil {
					return fmt.Errorf("initialize AWS ECR client: %w", err)
				}
				repository, err := client.CheckRepository(cmd.Context(), cfg.ECR.Repository)
				if err != nil {
					return fmt.Errorf("inspect ECR repository: %w", err)
				}
				if _, err := fmt.Fprintf(out,
					"AWS region: %s\nECR repository: %s\nECR tag mutability: %s\n",
					cfg.AWS.Region, repository.URI, repository.TagMutability,
				); err != nil {
					return fmt.Errorf("write AWS diagnostics: %w", err)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose configuration should be checked")
	cmd.Flags().BoolVar(&checkAWS, "aws", false, "Also verify AWS credentials and the configured immutable ECR repository")
	return cmd
}
