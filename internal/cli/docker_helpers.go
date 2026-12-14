package cli

import (
	"errors"
	"fmt"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/config"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
)

// loadConfigForCommand loads the base configuration and resolves an optional
// environment once, keeping command handlers free of overlay logic.
func loadConfigForCommand(path, environment string) (config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, configurationCommandError("load project configuration", err)
	}
	if environment == "" {
		return cfg, nil
	}
	resolved, err := cfg.ResolveEnvironment(environment)
	if err != nil {
		return config.Config{}, configurationCommandError(fmt.Sprintf("resolve environment %q", environment), err)
	}
	return resolved, nil
}

func dockerCommandError(action string, err error) error {
	var validationErr *docker.ValidationError
	wrapped := fmt.Errorf("%s: %w", action, err)
	if errors.As(err, &validationErr) {
		return UsageError(wrapped)
	}
	return wrapped
}
