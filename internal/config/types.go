// Package config defines, loads, and validates project deployment configuration.
package config

const (
	// CurrentVersion is the supported configuration schema version.
	CurrentVersion = 1
	// DefaultFileName is the configuration file created by devops init.
	DefaultFileName = "devops.yaml"
	// DefaultHistoryFile is the append-only deployment history location.
	DefaultHistoryFile = ".devops/deployments.jsonl"
	// DefaultDeploymentLockTable is shared by CLI users targeting one AWS account and region.
	DefaultDeploymentLockTable = "devops-deployment-locks"
	// DefaultDeploymentLockLease is renewed while an ECS mutation is active.
	DefaultDeploymentLockLease = "2m"
	// MaxFileSize limits configuration input to keep parsing bounded.
	MaxFileSize = 1 << 20
)

// Config is the complete, versioned project configuration.
type Config struct {
	Version      int                          `yaml:"version"`
	Project      ProjectConfig                `yaml:"project"`
	Build        BuildConfig                  `yaml:"build"`
	AWS          AWSConfig                    `yaml:"aws"`
	ECR          ECRConfig                    `yaml:"ecr"`
	ECS          ECSConfig                    `yaml:"ecs"`
	Deployment   DeploymentConfig             `yaml:"deployment"`
	Environments map[string]EnvironmentConfig `yaml:"environments,omitempty"`
}

// ProjectConfig identifies the application being built and deployed.
type ProjectConfig struct {
	Name string `yaml:"name"`
}

// BuildConfig describes local container build inputs.
type BuildConfig struct {
	Context    string `yaml:"context"`
	Dockerfile string `yaml:"dockerfile"`
	Target     string `yaml:"target,omitempty"`
	Platform   string `yaml:"platform"`
	Timeout    string `yaml:"timeout,omitempty"`
}

// AWSConfig selects the AWS region and optional shared-config profile.
// Credentials are intentionally not stored in this configuration.
type AWSConfig struct {
	Region  string `yaml:"region"`
	Profile string `yaml:"profile,omitempty"`
}

// ECRConfig identifies the destination image repository.
type ECRConfig struct {
	Repository  string `yaml:"repository"`
	PushTimeout string `yaml:"push_timeout,omitempty"`
}

// ECSConfig identifies the target ECS resources by name.
type ECSConfig struct {
	Cluster   string `yaml:"cluster"`
	Service   string `yaml:"service"`
	Container string `yaml:"container"`
}

// DeploymentConfig contains shared deployment policy and history settings.
type DeploymentConfig struct {
	WaitTimeout         string `yaml:"wait_timeout"`
	RequireCleanGit     bool   `yaml:"require_clean_git"`
	HistoryFile         string `yaml:"history_file"`
	LockTable           string `yaml:"lock_table"`
	LockLeaseDuration   string `yaml:"lock_lease_duration"`
	RequireConfirmation bool   `yaml:"require_confirmation"`
}

// EnvironmentConfig contains optional environment-specific overrides.
// Empty strings inherit values from the top-level configuration.
type EnvironmentConfig struct {
	AWS        AWSConfig                   `yaml:"aws,omitempty"`
	ECR        ECRConfig                   `yaml:"ecr,omitempty"`
	ECS        ECSConfig                   `yaml:"ecs,omitempty"`
	Deployment EnvironmentDeploymentConfig `yaml:"deployment,omitempty"`
}

// EnvironmentDeploymentConfig uses pointers for booleans so explicit false
// values can override true values inherited from the base configuration.
type EnvironmentDeploymentConfig struct {
	WaitTimeout         string `yaml:"wait_timeout,omitempty"`
	RequireCleanGit     *bool  `yaml:"require_clean_git,omitempty"`
	HistoryFile         string `yaml:"history_file,omitempty"`
	LockTable           string `yaml:"lock_table,omitempty"`
	LockLeaseDuration   string `yaml:"lock_lease_duration,omitempty"`
	RequireConfirmation *bool  `yaml:"require_confirmation,omitempty"`
}

// WithDefaults returns a copy with documented defaults applied. It never
// mutates the caller's Config value.
func (c Config) WithDefaults() Config {
	if c.Build.Context == "" {
		c.Build.Context = "."
	}
	if c.Build.Dockerfile == "" {
		c.Build.Dockerfile = "Dockerfile"
	}
	if c.Build.Platform == "" {
		c.Build.Platform = "linux/amd64"
	}
	if c.Build.Timeout == "" {
		c.Build.Timeout = "30m"
	}
	if c.ECR.PushTimeout == "" {
		c.ECR.PushTimeout = "30m"
	}
	if c.Deployment.WaitTimeout == "" {
		c.Deployment.WaitTimeout = "10m"
	}
	if c.Deployment.HistoryFile == "" {
		c.Deployment.HistoryFile = DefaultHistoryFile
	}
	if c.Deployment.LockTable == "" {
		c.Deployment.LockTable = DefaultDeploymentLockTable
	}
	if c.Deployment.LockLeaseDuration == "" {
		c.Deployment.LockLeaseDuration = DefaultDeploymentLockLease
	}
	return c
}

// ResolveEnvironment returns an effective configuration copy. Overrides are
// applied to a copy, leaving the original config reusable for other
// environments and safe for concurrent read-only use.
func (c Config) ResolveEnvironment(name string) (Config, error) {
	resolved := c.WithDefaults()
	if err := resolved.Validate(); err != nil {
		return Config{}, err
	}
	if name == "" {
		resolved.Environments = nil
		return resolved, nil
	}

	override, ok := resolved.Environments[name]
	if !ok {
		return Config{}, &ValidationError{Issues: []ValidationIssue{{
			Field:   "environment",
			Message: "unknown environment " + name,
		}}}
	}

	resolved = applyEnvironment(resolved, override)
	resolved.Environments = nil
	if err := resolved.validateEffective(); err != nil {
		return Config{}, err
	}
	return resolved, nil
}
