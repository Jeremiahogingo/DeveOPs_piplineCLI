// Command devops is the entry point for the DevOps Pipeline CLI.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/cli"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/logging"
)

func main() {
	os.Exit(run())
}

func run() int {
	// Install a safe default logger before Cobra parses flags. The root command
	// replaces it after parsing --log-level and --log-format.
	defaultLogger, err := logging.New(logging.Config{
		Level:  "info",
		Format: "text",
		Output: os.Stderr,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "initialize logger: %v\n", err)
		return 1
	}
	slog.SetDefault(defaultLogger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root := cli.NewRootCmd(cli.Streams{
		In:  os.Stdin,
		Out: os.Stdout,
		Err: os.Stderr,
	})

	if err := root.ExecuteContext(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Warn("command cancelled")
		} else {
			slog.Error("command failed", "error", err)
		}
		return cli.ExitCode(err)
	}

	return 0
}
