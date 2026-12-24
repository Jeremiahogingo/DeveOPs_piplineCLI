package config

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateCollectsMultipleIssues(t *testing.T) {
	_, err := Parse(strings.NewReader("version: 99\nproject: {}\naws: {}\necr: {}\necs: {}\n"))
	if err == nil {
		t.Fatal("Parse() expected validation error")
	}
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error type = %T, want ValidationError", err)
	}
	if len(validationErr.Issues) < 6 {
		t.Fatalf("got %d validation issues, want at least 6: %v", len(validationErr.Issues), err)
	}
}

func TestValidateRejectsInvalidValues(t *testing.T) {
	data := strings.Replace(validYAML, "us-east-1", "invalid-region", 1)
	data = strings.Replace(data, "sample-app", "UPPER CASE", 1)
	data = strings.Replace(data, "sample-cluster", "bad/cluster", 1)
	data += "deployment:\n  wait_timeout: 0s\n"
	_, err := Parse(strings.NewReader(data))
	if err == nil {
		t.Fatal("Parse() expected validation error")
	}
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error type = %T, want ValidationError", err)
	}
	if len(validationErr.Issues) < 4 {
		t.Fatalf("got %d issues, want at least 4: %v", len(validationErr.Issues), err)
	}
}

func TestResolveEnvironmentAppliesOverridesAndInheritance(t *testing.T) {
	data := validYAML + `deployment:
  wait_timeout: 10m
  require_clean_git: true
environments:
  staging:
    aws:
      region: eu-west-1
      profile: staging-profile
    ecr:
      repository: staging-repo
      push_timeout: 5m
    ecs:
      cluster: staging-cluster
      service: staging-service
      container: staging-app
    deployment:
      wait_timeout: 5m
      require_clean_git: false
`
	cfg, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}

	resolved, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatalf("ResolveEnvironment() error = %v", err)
	}
	if resolved.AWS.Region != "eu-west-1" || resolved.AWS.Profile != "staging-profile" {
		t.Fatalf("AWS override/inheritance incorrect: %+v", resolved.AWS)
	}
	if resolved.ECR.Repository != "staging-repo" || resolved.ECR.PushTimeout != "5m" {
		t.Fatalf("ECR override incorrect: %+v", resolved.ECR)
	}
	if resolved.ECS.Cluster != "staging-cluster" || resolved.ECS.Service != "staging-service" || resolved.ECS.Container != "staging-app" {
		t.Fatalf("ECS override/inheritance incorrect: %+v", resolved.ECS)
	}
	if resolved.Deployment.WaitTimeout != "5m" || resolved.Deployment.RequireCleanGit {
		t.Fatalf("deployment override incorrect: %+v", resolved.Deployment)
	}
	if len(resolved.Environments) != 0 {
		t.Fatal("resolved config must not retain environment overlays")
	}
	if cfg.AWS.Region != "us-east-1" || cfg.AWS.Profile != "" || cfg.ECR.Repository != "sample-app" || cfg.ECR.PushTimeout != "30m" || cfg.ECS.Container != "app" || cfg.Deployment.WaitTimeout != "10m" || !cfg.Deployment.RequireCleanGit {
		t.Fatal("ResolveEnvironment mutated the base configuration")
	}
}

func TestResolveEnvironmentRejectsUnknownEnvironment(t *testing.T) {
	cfg, err := Parse(strings.NewReader(validYAML))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	_, err = cfg.ResolveEnvironment("production")
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %v, want ValidationError", err)
	}
}

func TestValidateChecksEffectiveEnvironmentValues(t *testing.T) {
	data := validYAML + `environments:
  staging:
    ecr:
      repository: INVALID/Repo
`
	_, err := Parse(strings.NewReader(data))
	if err == nil {
		t.Fatal("Parse() expected environment validation error")
	}
	if !strings.Contains(err.Error(), "environments.staging.ecr.repository") {
		t.Fatalf("error does not identify environment field: %v", err)
	}
}

func TestEnvironmentNamesAreValidated(t *testing.T) {
	data := validYAML + `environments:
  Staging:
    ecs:
      service: staging-service
`
	_, err := Parse(strings.NewReader(data))
	if err == nil || !strings.Contains(err.Error(), "environments.Staging") {
		t.Fatalf("Parse() error = %v, want invalid environment name", err)
	}
}

func TestResolveEnvironmentOverridesDeploymentLockTable(t *testing.T) {
	data := validYAML + `deployment:
  lock_table: shared-locks
environments:
  staging:
    deployment:
      lock_table: staging-locks
`
	cfg, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	resolved, err := cfg.ResolveEnvironment("staging")
	if err != nil {
		t.Fatalf("ResolveEnvironment() error = %v", err)
	}
	if resolved.Deployment.LockTable != "staging-locks" {
		t.Fatalf("LockTable = %q, want staging-locks", resolved.Deployment.LockTable)
	}
}

func TestValidateRejectsInvalidDeploymentLockTable(t *testing.T) {
	data := validYAML + "deployment:\n  lock_table: bad/table\n"
	_, err := Parse(strings.NewReader(data))
	if err == nil || !strings.Contains(err.Error(), "deployment.lock_table") {
		t.Fatalf("Parse() error = %v, want deployment.lock_table validation error", err)
	}
}

func TestValidateRejectsInvalidBuildTimeout(t *testing.T) {
	data := validYAML + "build:\n  timeout: 0s\n"
	_, err := Parse(strings.NewReader(data))
	if err == nil {
		t.Fatal("Parse() expected invalid build timeout error")
	}
	if !strings.Contains(err.Error(), "build.timeout") {
		t.Fatalf("error does not identify build.timeout: %v", err)
	}
}
