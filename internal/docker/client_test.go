package docker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeRunner struct {
	path        string
	lookups     []string
	calls       [][]string
	runErr      error
	buildErr    error
	lookPathErr error
	versionOut  string
	buildxOut   string
	gitOut      string
	stderrOut   string
}

func (f *fakeRunner) LookPath(file string) (string, error) {
	f.lookups = append(f.lookups, file)
	if f.lookPathErr != nil {
		return "", f.lookPathErr
	}
	if file == "docker" || file == "git" {
		return f.path, nil
	}
	return "", errors.New("not found")
}

func (f *fakeRunner) Run(ctx context.Context, executable string, args []string, stdout, stderr io.Writer) error {
	f.calls = append(f.calls, append([]string(nil), args...))
	if err := ctx.Err(); err != nil {
		return err
	}
	if f.runErr != nil {
		return f.runErr
	}
	if len(args) > 0 && args[0] == "version" {
		_, _ = io.WriteString(stdout, f.versionOut)
		_, _ = io.WriteString(stderr, f.stderrOut)
		return nil
	}
	if len(args) > 1 && args[0] == "buildx" && args[1] == "version" {
		_, _ = io.WriteString(stdout, f.buildxOut)
		return nil
	}
	if len(args) > 1 && args[0] == "buildx" && args[1] == "build" {
		return f.buildErr
	}
	if len(args) > 0 && args[0] == "-C" {
		_, _ = io.WriteString(stdout, f.gitOut)
		return nil
	}
	return nil
}

func newTestRunner() *fakeRunner {
	return &fakeRunner{
		path:        "/usr/bin/docker",
		versionOut:  "28.0.1|28.0.1",
		buildxOut:   "github.com/docker/buildx v0.20.0",
		gitOut:      "abcdef0123456789abcdef0123456789abcdef01\n",
	}
}

func makeBuildContext(t *testing.T) (string, string) {
	t.Helper()
	contextPath := t.TempDir()
	dockerfile := filepath.Join(contextPath, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte("FROM scratch\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return contextPath, dockerfile
}

func TestInspectChecksDockerDaemonAndBuildx(t *testing.T) {
	runner := newTestRunner()
	got, err := NewClient(runner).Inspect(context.Background())
	if err != nil {
		t.Fatalf("Inspect() error = %v", err)
	}
	if got.ClientVersion != "28.0.1" || got.ServerVersion != "28.0.1" || got.BuildxVersion == "" {
		t.Fatalf("unexpected environment: %+v", got)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("got %d calls, want Docker version and Buildx version", len(runner.calls))
	}
}

func TestInspectReportsMissingDocker(t *testing.T) {
	runner := newTestRunner()
	runner.lookPathErr = errors.New("executable not found")
	_, err := NewClient(runner).Inspect(context.Background())
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("Inspect() error = %v, want missing Docker ToolError", err)
	}
}

func TestInspectReportsDaemonFailure(t *testing.T) {
	runner := newTestRunner()
	runner.runErr = errors.New("daemon not running")
	_, err := NewClient(runner).Inspect(context.Background())
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || !strings.Contains(err.Error(), "daemon") {
		t.Fatalf("Inspect() error = %v, want actionable ToolError", err)
	}
}

func TestInspectReportsMissingBuildx(t *testing.T) {
	runner := newTestRunner()
	override := &sequenceRunner{fakeRunner: runner, failAt: 2}
	_, err := NewClient(override).Inspect(context.Background())
	var toolErr *ToolError
	if !errors.As(err, &toolErr) || !strings.Contains(err.Error(), "Buildx") {
		t.Fatalf("Inspect() error = %v, want Buildx ToolError", err)
	}
}

type sequenceRunner struct {
	*fakeRunner
	failAt int
	count  int
}

func (s *sequenceRunner) Run(ctx context.Context, executable string, args []string, stdout, stderr io.Writer) error {
	s.count++
	if s.count == s.failAt {
		return errors.New("buildx plugin missing")
	}
	return s.fakeRunner.Run(ctx, executable, args, stdout, stderr)
}

func TestBuildConstructsExpectedBuildxArguments(t *testing.T) {
	contextPath, dockerfile := makeBuildContext(t)
	runner := newTestRunner()
	var stdout, stderr bytes.Buffer
	result, err := NewClient(runner).Build(context.Background(), BuildOptions{
		Context: contextPath, Dockerfile: dockerfile, Platform: "linux/amd64",
		Target: "runtime", Image: "sample-app", Tag: "git-abcdef012345", NoCache: true,
	}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if result.Reference != "sample-app:git-abcdef012345" {
		t.Fatalf("Reference = %q", result.Reference)
	}
	last := runner.calls[len(runner.calls)-1]
	joined := strings.Join(last, " ")
	for _, part := range []string{"buildx build", "--load", "--progress=plain", "--file", "--platform linux/amd64", "--tag sample-app:git-abcdef012345", "--target runtime", "--no-cache"} {
		if !strings.Contains(joined, part) {
			t.Errorf("build args %q do not contain %q", joined, part)
		}
	}
	if !strings.Contains(joined, contextPath) {
		t.Errorf("build args %q do not contain context %q", joined, contextPath)
	}
}

func TestBuildRejectsInvalidInputsBeforeRunningDocker(t *testing.T) {
	contextPath, dockerfile := makeBuildContext(t)
	tests := []struct {
		name string
		opts BuildOptions
	}{
		{name: "invalid tag", opts: BuildOptions{Context: contextPath, Dockerfile: dockerfile, Platform: "linux/amd64", Image: "sample-app", Tag: "bad tag"}},
		{name: "invalid image", opts: BuildOptions{Context: contextPath, Dockerfile: dockerfile, Platform: "linux/amd64", Image: "UPPER", Tag: "tag"}},
		{name: "invalid platform", opts: BuildOptions{Context: contextPath, Dockerfile: dockerfile, Platform: "bad-platform", Image: "sample-app", Tag: "tag"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := newTestRunner()
			_, err := NewClient(runner).Build(context.Background(), tt.opts, nil, nil)
			var validationErr *ValidationError
			if !errors.As(err, &validationErr) {
				t.Fatalf("Build() error = %v, want ValidationError", err)
			}
			if len(runner.calls) != 0 {
				t.Fatal("Docker command was run for invalid inputs")
			}
		})
	}
}

func TestBuildPropagatesCancellation(t *testing.T) {
	contextPath, dockerfile := makeBuildContext(t)
	runner := newTestRunner()
	runner.buildErr = context.Canceled
	_, err := NewClient(runner).Build(context.Background(), BuildOptions{
		Context: contextPath, Dockerfile: dockerfile, Platform: "linux/amd64",
		Image: "sample-app", Tag: "git-abcdef012345",
	}, nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Build() error = %v, want context.Canceled", err)
	}
}

func TestResolveBuildPathsRejectsMissingAndNonDirectoryPaths(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveBuildPaths(file, "Dockerfile", "linux/amd64"); err == nil {
		t.Fatal("expected non-directory context to fail")
	}
	if _, err := ResolveBuildPaths(t.TempDir(), "missing.Dockerfile", "linux/amd64"); err == nil {
		t.Fatal("expected missing Dockerfile to fail")
	}
}

func TestImageNameNormalizesProjectName(t *testing.T) {
	if got := ImageName("My_App.Release"); got != "my-app-release" {
		t.Fatalf("ImageName() = %q", got)
	}
}

func TestResolveGitTagUsesCommitRevision(t *testing.T) {
	runner := newTestRunner()
	tag, err := ResolveGitTag(context.Background(), runner, t.TempDir())
	if err != nil {
		t.Fatalf("ResolveGitTag() error = %v", err)
	}
	if tag != "git-abcdef012345" {
		t.Fatalf("tag = %q", tag)
	}
}

func TestResolveGitTagRejectsMalformedRevision(t *testing.T) {
	runner := newTestRunner()
	runner.gitOut = "not-a-commit"
	if _, err := ResolveGitTag(context.Background(), runner, t.TempDir()); err == nil {
		t.Fatal("expected malformed commit to fail")
	}
}

func TestRunBuildReportsReference(t *testing.T) {
	var output bytes.Buffer
	err := RunBuild(BuildResult{Reference: "sample-app:git-abcdef012345"}, &output)
	if err != nil || !strings.Contains(output.String(), "sample-app:git-abcdef012345") {
		t.Fatalf("RunBuild() output=%q err=%v", output.String(), err)
	}
}
