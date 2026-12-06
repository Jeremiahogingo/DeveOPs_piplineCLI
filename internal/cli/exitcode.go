package cli

import (
	"context"
	"errors"
)

const (
	// ExitCodeSuccess is returned when a command completes successfully.
	ExitCodeSuccess = 0
	// ExitCodeFailure is returned for an unexpected runtime failure.
	ExitCodeFailure = 1
	// ExitCodeUsage is returned when the command line is invalid.
	ExitCodeUsage = 2
	// ExitCodeCancelled follows the conventional 128 + SIGINT value.
	ExitCodeCancelled = 130
)

// ExitError attaches a process exit code to an underlying error.
type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string {
	if e == nil || e.Err == nil {
		return "command failed"
	}
	return e.Err.Error()
}

// Unwrap allows errors.Is and errors.As to inspect the underlying error.
func (e *ExitError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// UsageError marks an error as invalid command usage.
func UsageError(err error) error {
	if err == nil {
		return nil
	}
	return &ExitError{Code: ExitCodeUsage, Err: err}
}

// ExitCode maps an execution error to a stable process exit code.
func ExitCode(err error) int {
	if err == nil {
		return ExitCodeSuccess
	}

	if errors.Is(err, context.Canceled) {
		return ExitCodeCancelled
	}

	var coded *ExitError
	if errors.As(err, &coded) {
		return coded.Code
	}

	return ExitCodeFailure
}
