package cli

import (
	"fmt"
	"sort"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymenthistory"
	"github.com/spf13/cobra"
)

func newHistoryCmd(configPath *string) *cobra.Command {
	var environment string
	var limit int
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List recorded deployments and rollbacks for the selected ECS service",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfigForCommand(*configPath, environment)
			if err != nil {
				return err
			}
			if limit <= 0 {
				return UsageError(fmt.Errorf("--limit must be greater than zero"))
			}
			store, err := deploymenthistory.New(cfg.Deployment.HistoryFile)
			if err != nil {
				return fmt.Errorf("initialize deployment history: %w", err)
			}
			records, err := store.List()
			if err != nil {
				return fmt.Errorf("read deployment history: %w", err)
			}
			selected := make([]deploymenthistory.Record, 0, len(records))
			for _, record := range records {
				if record.Environment == historyEnvironment(environment) &&
					record.Cluster == cfg.ECS.Cluster && record.Service == cfg.ECS.Service {
					selected = append(selected, record)
				}
			}
			sort.SliceStable(selected, func(i, j int) bool {
				return selected[i].Timestamp.After(selected[j].Timestamp)
			})
			if len(selected) > limit {
				selected = selected[:limit]
			}
			if len(selected) == 0 {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "No deployment history for environment %q, cluster %q, service %q.\n",
					historyEnvironment(environment), cfg.ECS.Cluster, cfg.ECS.Service); err != nil {
					return fmt.Errorf("write empty deployment history result: %w", err)
				}
				return nil
			}
			out := cmd.OutOrStdout()
			if _, err := fmt.Fprintf(out, "Deployment history for environment %q (%s / %s)\n", historyEnvironment(environment), cfg.ECS.Cluster, cfg.ECS.Service); err != nil {
				return fmt.Errorf("write deployment history heading: %w", err)
			}
			for _, record := range selected {
				action := record.Action
				if record.IsNoOp() {
					action += " (no-op)"
				}
				if _, err := fmt.Fprintf(out, "%s  %s  %s  %s  %s\n",
					record.Timestamp.Format("2006-01-02 15:04:05 UTC"),
					action, record.ID, record.TaskDefinition, record.Image); err != nil {
					return fmt.Errorf("write deployment history record: %w", err)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&environment, "env", "", "Environment whose deployment history should be listed")
	cmd.Flags().IntVar(&limit, "limit", 10, "Maximum number of records to display")
	return cmd
}
