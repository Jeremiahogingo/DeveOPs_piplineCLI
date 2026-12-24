package config

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const validYAML = `version: 1
project:
  name: sample-app
aws:
  region: us-east-1
ecr:
  repository: sample-app
ecs:
  cluster: sample-cluster
  service: sample-service
  container: app
`

func TestParseAppliesDefaults(t *testing.T) {
	cfg, err := Parse(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Build.Context != "." || cfg.Build.Dockerfile != "Dockerfile" || cfg.Build.Platform != "linux/amd64" || cfg.Build.Timeout != "30m" {
		t.Fatalf("unexpected build defaults: %+v", cfg.Build)
	}
	if cfg.ECR.PushTimeout != "30m" {
		t.Fatalf("PushTimeout = %q, want 30m", cfg.ECR.PushTimeout)
	}
	if cfg.Deployment.WaitTimeout != "10m" {
		t.Fatalf("WaitTimeout = %q, want 10m", cfg.Deployment.WaitTimeout)
	}
	if cfg.Deployment.LockTable != DefaultLockTable {
		t.Fatalf("LockTable = %q, want %q", cfg.Deployment.LockTable, DefaultLockTable)
	}
}

func TestParseRejectsInvalidDocuments(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{name: "empty", data: ""},
		{name: "malformed YAML", data: "version: [broken"},
		{name: "unknown field", data: strings.Replace(validYAML, "project:", "projects:", 1)},
		{name: "multiple documents", data: validYAML + "---\nversion: 1\n"},
		{name: "duplicate field", data: strings.Replace(validYAML, "  name: sample-app", "  name: sample-app\n  name: duplicate", 1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(tt.data))
			if err == nil {
				t.Fatal("Parse() expected an error")
			}
			var syntaxErr *SyntaxError
			var validationErr *ValidationError
			if !errors.As(err, &syntaxErr) && !errors.As(err, &validationErr) {
				t.Fatalf("expected typed configuration error, got %T: %v", err, err)
			}
		})
	}
}

func TestParseRejectsOversizedInput(t *testing.T) {
	data := validYAML + strings.Repeat("#", MaxFileSize)
	_, err := Parse(strings.NewReader(data))
	var syntaxErr *SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("Parse() error = %v, want SyntaxError", err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated read failure")
}

func TestParseReturnsReaderError(t *testing.T) {
	_, err := Parse(failingReader{})
	if err == nil || !strings.Contains(err.Error(), "simulated read failure") {
		t.Fatalf("Parse() error = %v, want reader error", err)
	}
}

func TestLoadRejectsMissingFile(t *testing.T) {
	_, err := Load(t.TempDir() + string(os.PathSeparator) + "missing.yaml")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load() error = %v, want os.ErrNotExist", err)
	}
}

func TestParseRejectsNilReader(t *testing.T) {
	_, err := Parse(nil)
	var syntaxErr *SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Fatalf("Parse() error = %v, want SyntaxError", err)
	}
}
