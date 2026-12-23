package config

import (
	"strings"
	"testing"
)

func TestDeploymentReliabilityDefaultsAndEnvironmentOverrides(t *testing.T) {
	data := validYAML + `deployment:
  history_file: .devops/base.jsonl
  require_confirmation: true
  lock_table: deployment-locks
  lock_lease_duration: 3m
environments:
  staging:
    deployment:
      history_file: .devops/staging.jsonl
      require_confirmation: false
      lock_table: staging-deployment-locks
      lock_lease_duration: 4m
  production:
    deployment:
      require_confirmation: true
`
	cfg, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if cfg.Deployment.HistoryFile != ".devops/base.jsonl" || !cfg.Deployment.RequireConfirmation ||
		cfg.Deployment.LockTable != "deployment-locks" || cfg.Deployment.LockLeaseDuration != "3m" {
		t.Fatalf("base deployment policy = %+v", cfg.Deployment)
	}
	staging, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatalf("ResolveEnvironment(staging) error = %v", err)
	}
	if staging.Deployment.HistoryFile != ".devops/staging.jsonl" || staging.Deployment.RequireConfirmation ||
		staging.Deployment.LockTable != "staging-deployment-locks" || staging.Deployment.LockLeaseDuration != "4m" {
		t.Fatalf("staging deployment override = %+v", staging.Deployment)
	}
	production, err := cfg.ResolveEnvironment("production")
	if err != nil {
		t.Fatalf("ResolveEnvironment(production) error = %v", err)
	}
	if !production.Deployment.RequireConfirmation ||
		production.Deployment.LockTable != "deployment-locks" || production.Deployment.LockLeaseDuration != "3m" {
		t.Fatalf("production deployment policy = %+v", production.Deployment)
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
	if cfg.Deployment.LockTable != DefaultDeploymentLockTable || cfg.Deployment.LockLeaseDuration != DefaultDeploymentLockLease {
		t.Fatalf("lock defaults = table %q lease %q", cfg.Deployment.LockTable, cfg.Deployment.LockLeaseDuration)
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

func TestDeploymentLockConfigurationRejectsUnsafeValues(t *testing.T) {
	for _, input := range []string{
		"deployment:\n  lock_table: bad/table\n",
		"deployment:\n  lock_lease_duration: 10s\n",
		"deployment:\n  lock_lease_duration: invalid\n",
	} {
		_, err := Parse(strings.NewReader(validYAML + input))
		if err == nil || !strings.Contains(err.Error(), "deployment.lock_") {
			t.Fatalf("Parse() error = %v, want lock config validation error for %q", err, input)
		}
	}
}
