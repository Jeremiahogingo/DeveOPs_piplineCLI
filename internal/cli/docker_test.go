package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jeremiahogingo/devops-pipeline-cli/internal/docker"
)

type dockerCommandRunner struct {
	calls       [][]string
	lookups     []string
	gitRevision string
	lookPathErr error
	buildErr    error
	stdin       string
}

func (r *dockerCommandRunner) LookPath(file string) (string, error) {
	r.lookups = append(r.lookups, file)
	if r.lookPathErr != nil {
		return "", r.lookPathErr
	}
	switch file {
	case "docker":
		return "/usr/bin/docker", nil
	case "git":
		return "/usr/bin/git", nil
	default:
		return "", errors.New("not found")
	}
}

func (r *dockerCommandRunner) Run(ctx context.Context, executable string, args []string, stdout, stderr io.Writer) error {
	r.calls = append(r.calls, append([]string(nil), args...))
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "version" {
		_, _ = io.WriteString(stdout, "28.0.1|28.0.1")
		return nil
	}
	if len(args) > 1 && args[0] == "buildx" && args[1] == "version" {
		_, _ = io.WriteString(stdout, "github.com/docker/buildx v0.20.0")
		return nil
	}
	if len(args) > 1 && args[0] == "buildx" && args[1] == "build" {
		return r.buildErr
	}
	if len(args) > 0 && args[0] == "-C" {
		_, _ = io.WriteString(stdout, r.gitRevision)
		return nil
	}
	return nil
}

func (r *dockerCommandRunner) RunWithInput(ctx context.Context, executable string, args []string, input io.Reader, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	r.stdin = string(data)
	r.calls = append(r.calls, append([]string(nil), args...))
	return nil
}

func createDockerCLIConfig(t *testing.T) (string, string) {
	t.Helper()
	contextPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(contextPath, "Dockerfile"), []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "devops.yaml")
	data := fmt.Sprintf(`version: 1
project:
  name: Sample_App
build:
  context: %q
  dockerfile: Dockerfile
  platform: linux/amd64
  timeout: 2m
aws:
  region: us-east-1
ecr:
  repository: sample-app
ecs:
  cluster: sample-cluster
  service: sample-service
  container: app
environments:
  staging:
    ecs:
      cluster: staging-cluster
`, contextPath)
	if err := os.WriteFile(configPath, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return configPath, contextPath
}

func executeDockerCommand(t *testing.T, runner docker.CommandRunner, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: runner},
	)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestDoctorCommandReportsDockerEnvironment(t *testing.T) {
	configPath, contextPath := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{}
	output, err := executeDockerCommand(t, runner, "--config", configPath, "doctor")
	if err != nil {
		t.Fatalf("doctor error = %v", err)
	}
	for _, expected := range []string{
		"Docker client: 28.0.1",
		"Docker daemon: 28.0.1",
		"Docker Buildx: github.com/docker/buildx v0.20.0",
		"Platform: linux/amd64",
		contextPath,
	} {
		if !strings.Contains(output, expected) {
			t.Errorf("doctor output %q does not contain %q", output, expected)
		}
	}
}

func TestBuildCommandUsesExplicitTagAndConfiguredOptions(t *testing.T) {
	configPath, contextPath := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{}
	output, err := executeDockerCommand(t, runner, "--config", configPath, "build", "--tag", "manual-123", "--no-cache", "--timeout", "4m")
	if err != nil {
		t.Fatalf("build error = %v", err)
	}
	if !strings.Contains(output, "Built image: sample-app:manual-123") {
		t.Fatalf("unexpected build output: %q", output)
	}
	if len(runner.calls) != 3 {
		t.Fatalf("got %d calls, want version, buildx version, build", len(runner.calls))
	}
	buildArgs := strings.Join(runner.calls[2], " ")
	for _, expected := range []string{
		"--tag sample-app:manual-123",
		"--platform linux/amd64",
		"--no-cache",
		contextPath,
	} {
		if !strings.Contains(buildArgs, expected) {
			t.Errorf("build args %q do not contain %q", buildArgs, expected)
		}
	}
}

func TestBuildCommandDerivesRevisionTagByDefault(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{gitRevision: "abcdef0123456789abcdef0123456789abcdef01\n"}
	output, err := executeDockerCommand(t, runner, "--config", configPath, "build")
	if err != nil {
		t.Fatalf("build error = %v", err)
	}
	if !strings.Contains(output, "Built image: sample-app:git-abcdef012345") {
		t.Fatalf("unexpected build output: %q", output)
	}
}

func TestBuildCommandRejectsInvalidTimeout(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{}
	_, err := executeDockerCommand(t, runner, "--config", configPath, "build", "--tag", "manual", "--timeout", "later")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("build error = %v, want usage error", err)
	}
	if len(runner.calls) != 0 {
		t.Fatal("Docker should not be called when timeout is invalid")
	}
}

func TestBuildCommandClassifiesMissingDockerfileAsUsageError(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	updated := strings.Replace(string(data), "dockerfile: Dockerfile", "dockerfile: MissingDockerfile", 1)
	if err := os.WriteFile(configPath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &dockerCommandRunner{}
	_, err = executeDockerCommand(t, runner, "--config", configPath, "build", "--tag", "manual")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("build error = %v, want usage error", err)
	}
	if len(runner.calls) != 0 {
		t.Fatal("Docker should not be called when Dockerfile is missing")
	}
}

func TestBuildCommandPropagatesCancellation(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{buildErr: context.Canceled}
	_, err := executeDockerCommand(t, runner, "--config", configPath, "build", "--tag", "manual")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("build error = %v, want context.Canceled", err)
	}
}
