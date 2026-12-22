package config

import (
	"strings"
	"testing"
)

func TestDeploymentReliabilityDefaultsAndEnvironmentOverrides(t *testing.T) {
	data := validYAML + `deployment:
  history_file: .devops/base.jsonl
  require_confirmation: true
environments:
  staging:
    deployment:
      history_file: .devops/staging.jsonl
      require_confirmation: false
  production:
    deployment:
      require_confirmation: true
`
	cfg, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Deployment.HistoryFile != ".devops/base.jsonl" || !cfg.Deployment.RequireConfirmation {
		t.Fatalf("base deployment policy = %+v", cfg.Deployment)
	}
	staging, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatalf("ResolveEnvironment(staging) error = %v", err)
	}
	if staging.Deployment.HistoryFile != ".devops/staging.jsonl" || staging.Deployment.RequireConfirmation {
		t.Fatalf("staging deployment override = %+v", staging.Deployment)
	}
	production, err := cfg.ResolveEnvironment("production")
	if err != nil {
		t.Fatalf("ResolveEnvironment(production) error = %v", err)
	}
	if !production.Deployment.RequireConfirmation {
		t.Fatalf("production confirmation policy = %+v", production.Deployment)
	}
}

func TestDeploymentHistoryFileDefaults(t *testing.T) {
	cfg, err := Parse(strings.NewReader(validYAML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Deployment.HistoryFile != DefaultHistoryFile {
		t.Fatalf("history_file = %q, want %q", cfg.Deployment.HistoryFile, DefaultHistoryFile)
	}
}

func TestExplicitEmptyHistoryPathUsesDefault(t *testing.T) {
	data := validYAML + "deployment:\n  history_file: \"\"\n"
	cfg, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Deployment.HistoryFile != DefaultHistoryFile {
		t.Fatalf("history_file = %q, want default %q", cfg.Deployment.HistoryFile, DefaultHistoryFile)
	}
}
