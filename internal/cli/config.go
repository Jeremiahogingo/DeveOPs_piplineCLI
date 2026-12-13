package cli

import (
	"errors"
	"fmt"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/config"
	"github.com/spf13/cobra"
)

func newConfigCmd(configPath *string) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and validate project configuration",
		Args:  noArgs,
	}
	cmd.AddCommand(newConfigValidateCmd(configPath))
	return cmd
}

func newConfigValidateCmd(configPath *string) *cobra.Command {
	var environment string
	cmd := &cobra.Command{
		Use:   "validate",
		Short: "Validate the configuration file and an optional environment",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(*configPath)
			if err != nil {
				return configurationCommandError("validate configuration", err)
			}
			if environment != "" {
				if _, err := cfg.ResolveEnvironment(environment); err != nil {
					return configurationCommandError(fmt.Sprintf("validate environment %q", environment), err)
				}
			}
			if environment == "" {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Configuration is valid: %s\n", *configPath)
			} else {
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Configuration is valid for environment %q: %s\n", environment, *configPath)
			}
			if err != nil {
				return fmt.Errorf("write validation result: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment to validate (for example: staging or production)")
	return cmd
}

// configurationCommandError keeps user-correctable YAML and schema issues in
// the usage exit-code class while preserving filesystem and unexpected errors
// as runtime failures.
func configurationCommandError(action string, err error) error {
	var syntaxErr *config.SyntaxError
	var validationErr *config.ValidationError
	wrapped := fmt.Errorf("%s: %w", action, err)
	if errors.As(err, &syntaxErr) || errors.As(err, &validationErr) {
		return UsageError(wrapped)
	}
	return wrapped
}
