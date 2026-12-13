package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteExampleCreatesValidConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFileName)
	if err := WriteExample(path, false); err != nil {
		t.Fatalf("WriteExample() error = %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load(created config) error = %v", err)
	}
	if cfg.Project.Name != "my-app" {
		t.Fatalf("Project.Name = %q, want my-app", cfg.Project.Name)
	}
	if _, ok := cfg.Environments["staging"]; !ok {
		t.Fatal("starter config is missing staging environment")
	}
}

func TestWriteExampleProtectsExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFileName)
	const original = "keep this file"
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteExample(path, false); err == nil {
		t.Fatal("WriteExample() expected an existing-file error")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != original {
		t.Fatalf("existing file was changed: %q", content)
	}
}

func TestWriteExampleRejectsEmptyPath(t *testing.T) {
	if err := WriteExample("  ", false); err == nil {
		t.Fatal("WriteExample() expected an empty-path error")
	}
}

func TestWriteExampleForceReplacesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), DefaultFileName)
	if err := os.WriteFile(path, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteExample(path, true); err != nil {
		t.Fatalf("WriteExample(force) error = %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "version: 1") {
		t.Fatalf("starter config was not written: %q", content)
	}
}
