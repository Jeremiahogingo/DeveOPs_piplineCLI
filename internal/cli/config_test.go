package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/config"
)

const validCLIConfig = `version: 1
project:
  name: cli-test
aws:
  region: us-east-1
ecr:
  repository: cli-test
ecs:
  cluster: cli-cluster
  service: cli-service
  container: app
environments:
  staging:
    ecs:
      cluster: staging-cluster
`

func executeCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := NewRootCmd(Streams{Out: &stdout, Err: &stderr})
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestInitCommandCreatesStarterConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "custom.yaml")
	output, err := executeCommand(t, "--config", path, "init")
	if err != nil {
		t.Fatalf("init error = %v", err)
	}
	if !strings.Contains(output, path) {
		t.Fatalf("init output %q does not mention %q", output, path)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("created config is invalid: %v", err)
	}
}

func TestInitCommandDoesNotOverwriteWithoutForce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devops.yaml")
	const original = "preserve"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := executeCommand(t, "--config", path, "init")
	if err == nil {
		t.Fatal("init expected existing-file error")
	}
	if got := ExitCode(err); got != ExitCodeUsage {
		t.Fatalf("ExitCode() = %d, want %d", got, ExitCodeUsage)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != original {
		t.Fatalf("existing file changed: %q", content)
	}
}

func TestInitCommandForceOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devops.yaml")
	if err := os.WriteFile(path, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := executeCommand(t, "--config", path, "init", "--force"); err != nil {
		t.Fatalf("init --force error = %v", err)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("overwritten config is invalid: %v", err)
	}
}

func TestConfigValidateCommand(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devops.yaml")
	if err := os.WriteFile(path, []byte(validCLIConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	output, err := executeCommand(t, "--config", path, "config", "validate")
	if err != nil {
		t.Fatalf("config validate error = %v", err)
	}
	if !strings.Contains(output, "Configuration is valid") {
		t.Fatalf("unexpected output: %q", output)
	}

	output, err = executeCommand(t, "--config", path, "config", "validate", "--env", "staging")
	if err != nil {
		t.Fatalf("config validate --env staging error = %v", err)
	}
	if !strings.Contains(output, `environment "staging"`) {
		t.Fatalf("unexpected environment output: %q", output)
	}
}

func TestConfigValidateMissingFileIsRuntimeFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.yaml")
	_, err := executeCommand(t, "--config", path, "config", "validate")
	if err == nil {
		t.Fatal("config validate expected a missing-file error")
	}
	if got := ExitCode(err); got != ExitCodeFailure {
		t.Fatalf("ExitCode() = %d, want %d", got, ExitCodeFailure)
	}
}

func TestConfigValidateRejectsInvalidAndUnknownEnvironment(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devops.yaml")
	if err := os.WriteFile(path, []byte(strings.Replace(validCLIConfig, "us-east-1", "invalid-region", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := executeCommand(t, "--config", path, "config", "validate")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("invalid configuration error = %v, want usage error", err)
	}

	if err := os.WriteFile(path, []byte(validCLIConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = executeCommand(t, "--config", path, "config", "validate", "--env", "missing")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("unknown environment error = %v, want usage error", err)
	}
}
