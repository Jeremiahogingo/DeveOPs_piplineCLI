package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootCommandShowsHelp(t *testing.T) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd := NewRootCmd(Streams{Out: &stdout, Err: &stderr})
	cmd.SetArgs([]string{})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	for _, expected := range []string{
		"DevOps Pipeline CLI automates container image builds and deployments to Amazon ECS.",
		"version",
		"--log-level",
		"--log-format",
	} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("help output does not contain %q\noutput:\n%s", expected, stdout.String())
		}
	}
}

func TestVersionCommand(t *testing.T) {
	var stdout bytes.Buffer
	cmd := NewRootCmd(Streams{Out: &stdout})
	cmd.SetArgs([]string{"version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	if !strings.Contains(stdout.String(), "devops version 0.1.0-dev") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}
}

func TestVersionFlag(t *testing.T) {
	var stdout bytes.Buffer
	cmd := NewRootCmd(Streams{Out: &stdout})
	cmd.SetArgs([]string{"--version"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}

	if !strings.Contains(stdout.String(), "devops version 0.1.0-dev") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}
}

func TestInvalidFlagUsesUsageExitCode(t *testing.T) {
	cmd := NewRootCmd(Streams{})
	cmd.SetArgs([]string{"--not-a-real-flag"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected invalid flag to return an error")
	}
	if got := ExitCode(err); got != ExitCodeUsage {
		t.Fatalf("ExitCode() = %d, want %d", got, ExitCodeUsage)
	}
}

func TestInvalidLogLevelUsesUsageExitCode(t *testing.T) {
	cmd := NewRootCmd(Streams{})
	cmd.SetArgs([]string{"--log-level", "verbose", "version"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected invalid log level to return an error")
	}
	if got := ExitCode(err); got != ExitCodeUsage {
		t.Fatalf("ExitCode() = %d, want %d", got, ExitCodeUsage)
	}
}

func TestInvalidLogFormatUsesUsageExitCode(t *testing.T) {
	cmd := NewRootCmd(Streams{})
	cmd.SetArgs([]string{"--log-format", "xml", "version"})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected invalid log format to return an error")
	}
	if got := ExitCode(err); got != ExitCodeUsage {
		t.Fatalf("ExitCode() = %d, want %d", got, ExitCodeUsage)
	}
}
