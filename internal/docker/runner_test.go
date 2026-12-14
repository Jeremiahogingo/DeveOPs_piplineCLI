package docker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestExecRunnerHelperProcess is launched as a child by ExecRunner tests.
func TestExecRunnerHelperProcess(t *testing.T) {
	for index, arg := range os.Args {
		if arg != "--runner-child" {
			continue
		}
		if index+1 >= len(os.Args) {
			t.Fatal("child mode is missing")
		}
		switch os.Args[index+1] {
		case "streams":
			_, _ = os.Stdout.WriteString("child stdout")
			_, _ = os.Stderr.WriteString("child stderr")
			os.Exit(0)
		case "stdin":
			data, _ := io.ReadAll(os.Stdin)
			_, _ = os.Stdout.Write(data)
			os.Exit(0)
		case "failure":
			_, _ = os.Stderr.WriteString("intentional failure")
			os.Exit(7)
		case "sleep":
			time.Sleep(2 * time.Second)
			os.Exit(0)
		default:
			_, _ = os.Stderr.WriteString("unknown child mode")
			os.Exit(2)
		}
		return
	}
}

func helperCommand(t *testing.T, mode string) (string, []string) {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() error = %v", err)
	}
	args := []string{"-test.run=TestExecRunnerHelperProcess", "--", "--runner-child", mode}
	return executable, args
}

func TestExecRunnerLookPath(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path, err := (ExecRunner{}).LookPath(executable)
	if err != nil {
		t.Fatalf("LookPath() error = %v", err)
	}
	if path == "" {
		t.Fatal("LookPath() returned an empty path")
	}
}

func TestExecRunnerCapturesStandardStreams(t *testing.T) {
	executable, args := helperCommand(t, "streams")
	var stdout, stderr bytes.Buffer
	if err := (ExecRunner{}).Run(context.Background(), executable, args, &stdout, &stderr); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stdout.String() != "child stdout" || stderr.String() != "child stderr" {
		t.Fatalf("stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
}

func TestExecRunnerPassesStandardInput(t *testing.T) {
	executable, args := helperCommand(t, "stdin")
	var stdout bytes.Buffer
	if err := (ExecRunner{}).RunWithInput(context.Background(), executable, args, strings.NewReader("stdin payload"), &stdout, nil); err != nil {
		t.Fatalf("RunWithInput() error = %v", err)
	}
	if stdout.String() != "stdin payload" {
		t.Fatalf("stdout = %q, want stdin payload", stdout.String())
	}
}

func TestExecRunnerDiscardsNilWriters(t *testing.T) {
	executable, args := helperCommand(t, "streams")
	if err := (ExecRunner{}).Run(context.Background(), executable, args, nil, nil); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
}

func TestExecRunnerReturnsInspectableCommandError(t *testing.T) {
	executable, args := helperCommand(t, "failure")
	var stderr bytes.Buffer
	err := (ExecRunner{}).Run(context.Background(), executable, args, nil, &stderr)
	if err == nil {
		t.Fatal("Run() expected a non-zero exit error")
	}
	var commandErr *CommandError
	if !errors.As(err, &commandErr) {
		t.Fatalf("Run() error type = %T, want CommandError", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("Run() error = %v, want exec.ExitError in error chain", err)
	}
	if !strings.Contains(stderr.String(), "intentional failure") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestExecRunnerHonorsContextCancellation(t *testing.T) {
	executable, args := helperCommand(t, "sleep")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := (ExecRunner{}).Run(ctx, executable, args, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run() error = %v, want context.DeadlineExceeded", err)
	}
}

func TestExecRunnerRejectsNilContext(t *testing.T) {
	executable, args := helperCommand(t, "streams")
	if err := (ExecRunner{}).Run(nil, executable, args, nil, nil); err == nil {
		t.Fatal("Run() expected nil context error")
	}
}
