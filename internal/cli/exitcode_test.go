package cli

import (
	"context"
	"errors"
	"testing"
)

func TestExitCode(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want int
	}{
		{name: "success", err: nil, want: ExitCodeSuccess},
		{name: "runtime error", err: errors.New("failed"), want: ExitCodeFailure},
		{name: "usage error", err: UsageError(errors.New("bad arguments")), want: ExitCodeUsage},
		{name: "cancelled", err: context.Canceled, want: ExitCodeCancelled},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ExitCode(tt.err); got != tt.want {
				t.Fatalf("ExitCode() = %d, want %d", got, tt.want)
			}
		})
	}
}
