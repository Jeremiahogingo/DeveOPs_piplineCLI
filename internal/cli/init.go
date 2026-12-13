package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/config"
	"github.com/spf13/cobra"
)

func newInitCmd(configPath *string) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a starter devops.yaml configuration",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := config.WriteExample(*configPath, force); err != nil {
				wrapped := fmt.Errorf("initialize project configuration: %w", err)
				if errors.Is(err, os.ErrExist) || strings.TrimSpace(*configPath) == "" {
					return UsageError(wrapped)
				}
				return wrapped
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Created configuration: %s\n", *configPath); err != nil {
				return fmt.Errorf("write initialization result: %w", err)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite an existing configuration file")
	return cmd
}
