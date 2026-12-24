// Package cli defines the DevOps Pipeline CLI command tree.
package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/config"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	deployecs "github.com/jeremiahogingo/devops-pipeline-cli/internal/ecs"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/logging"
	"github.com/spf13/cobra"
)

// Streams makes command input and output replaceable in tests.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// ECRClientFactory constructs an ECR client with an injected Docker process
// runner, keeping AWS client creation replaceable in command tests.
type ECRClientFactory func(context.Context, string, string, ecr.DockerRunner) (*ecr.Client, error)

// ECSClientFactory constructs an ECS client with the selected AWS region/profile.
type ECSClientFactory func(context.Context, string, string) (*deployecs.Client, error)
// DeploymentLockFactory creates a shared lock manager for the configured AWS target.
type DeploymentLockFactory func(context.Context, string, string, string) (deploymentlock.Manager, error)

// Dependencies contains replaceable integrations used by command handlers.
type Dependencies struct {
	DockerRunner     docker.CommandRunner
	ECRClientFactory ECRClientFactory
	ECSClientFactory ECSClientFactory
	DeploymentLockFactory DeploymentLockFactory
}

// NewRootCmd constructs the root command and its global flags.
func NewRootCmd(streams Streams) *cobra.Command {
	return NewRootCmdWithDependencies(streams, Dependencies{})
}

// NewRootCmdWithDependencies supports deterministic tests and controlled
// integration wiring without changing the public command behavior.
func NewRootCmdWithDependencies(streams Streams, dependencies Dependencies) *cobra.Command {
	if dependencies.DockerRunner == nil {
		dependencies.DockerRunner = docker.ExecRunner{}
	}
	if dependencies.ECRClientFactory == nil {
		dependencies.ECRClientFactory = ecr.NewAWSClient
	}
	if dependencies.ECSClientFactory == nil {
		dependencies.ECSClientFactory = deployecs.NewAWSClient
	}
	if dependencies.DeploymentLockFactory == nil {
		dependencies.DeploymentLockFactory = func(ctx context.Context, region, profile, table string) (deploymentlock.Manager, error) {
			return deploymentlock.NewAWSClient(ctx, region, profile, table)
		}
	}
	if streams.In == nil {
		streams.In = os.Stdin
	}
	if streams.Out == nil {
		streams.Out = os.Stdout
	}
	if streams.Err == nil {
		streams.Err = os.Stderr
	}

	var logLevel string
	var logFormat string
	var configPath string

	rootCmd := &cobra.Command{
		Use:           buildinfo.Name,
		Short:         "Build and deploy containerized applications to AWS ECS",
		Long:          "DevOps Pipeline CLI automates container image builds and deployments to Amazon ECS.\n\nThe CLI includes strict YAML configuration, Docker and Buildx preflight, cancellable local image builds, immutable Amazon ECR publishing, and digest-pinned ECS deployments. Deployment reliability includes read-only planning, append-only local history, history-scoped rollback with stale-state checks, and explicit production confirmation.",
		Version:       buildinfo.Version,
		Args:          noArgs,
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			logger, err := logging.New(logging.Config{
				Level:  logLevel,
				Format: logFormat,
				Output: streams.Err,
			})
			if err != nil {
				return UsageError(err)
			}
			slog.SetDefault(logger)
			slog.Debug("command initialized", "command", cmd.CommandPath())
			return nil
		},
	}

	rootCmd.SetIn(streams.In)
	rootCmd.SetOut(streams.Out)
	rootCmd.SetErr(streams.Err)
	rootCmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return UsageError(err)
	})

	rootCmd.PersistentFlags().StringVar(&logLevel, "log-level", "info", "Log verbosity: debug, info, warn or error")
	rootCmd.PersistentFlags().StringVar(&logFormat, "log-format", "text", "Log output format: text or json")
	rootCmd.PersistentFlags().StringVar(&configPath, "config", config.DefaultFileName, "Path to the project configuration file")

	rootCmd.AddCommand(newVersionCmd())
	rootCmd.AddCommand(newInitCmd(&configPath))
	rootCmd.AddCommand(newConfigCmd(&configPath))
	rootCmd.AddCommand(newDoctorCmd(&configPath, dependencies.DockerRunner, dependencies.ECRClientFactory))
	rootCmd.AddCommand(newBuildCmd(&configPath, dependencies.DockerRunner))
	rootCmd.AddCommand(newPublishCmd(&configPath, dependencies.DockerRunner, dependencies.ECRClientFactory))
	rootCmd.AddCommand(newDeployCmd(&configPath, dependencies.DockerRunner, dependencies.ECRClientFactory, dependencies.ECSClientFactory, dependencies.DeploymentLockFactory))
	rootCmd.AddCommand(newRollbackCmd(&configPath, dependencies.ECSClientFactory, dependencies.DeploymentLockFactory))
	rootCmd.AddCommand(newHistoryCmd(&configPath))
	return rootCmd
}

func noArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return UsageError(err)
	}
	return nil
}

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version and build information",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := fmt.Fprintln(cmd.OutOrStdout(), buildinfo.String()); err != nil {
				return fmt.Errorf("write version information: %w", err)
			}
			return nil
		},
	}
}
