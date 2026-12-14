// Package docker provides a testable adapter around the Docker CLI and Buildx.
package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
)

// CommandRunner isolates process execution so Docker behavior can be tested
// without requiring a local Docker daemon.
type CommandRunner interface {
	LookPath(file string) (string, error)
	Run(ctx context.Context, executable string, args []string, stdout, stderr io.Writer) error
}

// ExecRunner executes external commands using context-aware process control.
type ExecRunner struct{}

func (ExecRunner) LookPath(file string) (string, error) {
	path, err := exec.LookPath(file)
	if err != nil {
		return "", fmt.Errorf("locate %s executable: %w", file, err)
	}
	return path, nil
}

func (r ExecRunner) Run(ctx context.Context, executable string, args []string, stdout, stderr io.Writer) error {
	return r.run(ctx, executable, args, nil, stdout, stderr)
}

// RunWithInput supplies standard input to a child process. It is used for
// password-stdin authentication so credentials never appear in process args.
func (r ExecRunner) RunWithInput(ctx context.Context, executable string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	return r.run(ctx, executable, args, stdin, stdout, stderr)
}

func (ExecRunner) run(ctx context.Context, executable string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if ctx == nil {
		return errors.New("command context must not be nil")
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return contextErr
		}
		return &CommandError{Executable: executable, Args: append([]string(nil), args...), Err: err}
	}
	return nil
}

// CommandError keeps the failed command and original process error inspectable.
type CommandError struct {
	Executable string
	Args       []string
	Err        error
}

func (e *CommandError) Error() string {
	if e == nil {
		return "external command failed"
	}
	return fmt.Sprintf("run %s %v: %v", e.Executable, e.Args, e.Err)
}

func (e *CommandError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}
