package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

const exampleYAML = "version: 1\n" +
	"\n" +
	"project:\n" +
	"  name: my-app\n" +
	"\n" +
	"build:\n" +
	"  context: .\n" +
	"  dockerfile: Dockerfile\n" +
	"  platform: linux/amd64\n" +
	"  timeout: 30m\n" +
	"\n" +
	"aws:\n" +
	"  region: us-east-1\n" +
	"  # profile: default # Optional; AWS environment credentials are also supported.\n" +
	"\n" +
	"ecr:\n" +
	"  repository: my-app\n" +
	"  push_timeout: 30m\n" +
	"\n" +
	"ecs:\n" +
	"  cluster: my-app-cluster\n" +
	"  service: my-app-service\n" +
	"  container: app\n" +
	"\n" +
	"deployment:\n" +
	"  wait_timeout: 10m\n" +
	"  require_clean_git: false\n" +
	"  history_file: .devops/deployments.jsonl\n" +
	"  require_confirmation: false\n" +
	"  lock_table: devops-deployment-locks\n" +
	"  lock_lease_duration: 2m\n" +
	"\n" +
	"environments:\n" +
	"  staging:\n" +
	"    ecs:\n" +
	"      cluster: my-app-staging\n" +
	"      service: my-app-staging\n" +
	"  production:\n" +
	"    ecs:\n" +
	"      cluster: my-app-production\n" +
	"      service: my-app-production\n"

// ExampleYAML returns the starter configuration created by devops init.
func ExampleYAML() string {
	return exampleYAML
}

// WriteExample creates a starter configuration. Existing files are protected
// unless force is explicitly requested.
func WriteExample(path string, force bool) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("configuration path must not be empty")
	}
	data := []byte(exampleYAML)
	if force {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return fmt.Errorf("write configuration %q: %w", path, err)
		}
		return nil
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("create configuration %q: %w", path, err)
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("write configuration %q: %w", path, writeErr)
	}
	if closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("close configuration %q: %w", path, closeErr)
	}
	return nil
}
