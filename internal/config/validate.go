package config

import (
	"fmt"
	"regexp"
	"sort"
	"time"
)

var projectNamePattern = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$")
var repositoryPattern = regexp.MustCompile("^[a-z0-9]+(?:[._/-][a-z0-9]+)*$")
var resourcePattern = regexp.MustCompile("^[A-Za-z0-9_-]+$")
var regionPattern = regexp.MustCompile("^[a-z]{2}(?:-[a-z0-9]+)+-[0-9]+$")
var profilePattern = regexp.MustCompile("^[A-Za-z0-9_.@-]+$")
var dynamodbTablePattern = regexp.MustCompile("^[A-Za-z0-9_.-]{3,255}$")
var platformPattern = regexp.MustCompile("^[a-z0-9]+/[a-z0-9_]+(?:/[a-z0-9_.-]+)?$")
var environmentPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")

// Validate checks the base configuration and every named environment after
// inheritance has been applied. It collects issues rather than failing fast.
func (c Config) Validate() error {
	c = c.WithDefaults()
	var issues []ValidationIssue

	if c.Version != CurrentVersion {
		issues = append(issues, ValidationIssue{
			Field: "version", Message: fmt.Sprintf("unsupported schema version %d (supported: %d)", c.Version, CurrentVersion),
		})
	}
	issues = append(issues, validateEffective(c, "")...)

	names := make([]string, 0, len(c.Environments))
	for name := range c.Environments {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !environmentPattern.MatchString(name) {
			issues = append(issues, ValidationIssue{
				Field:   "environments." + name,
				Message: "must start with a lowercase letter and contain only lowercase letters, digits, hyphens, or underscores",
			})
		}
		effective := applyEnvironment(c, c.Environments[name])
		issues = append(issues, validateEffective(effective, "environments."+name+".")...)
	}

	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func (c Config) validateEffective() error {
	issues := validateEffective(c, "")
	if len(issues) > 0 {
		return &ValidationError{Issues: issues}
	}
	return nil
}

func validateEffective(c Config, prefix string) []ValidationIssue {
	var issues []ValidationIssue
	add := func(field, message string) {
		issues = append(issues, ValidationIssue{Field: prefix + field, Message: message})
	}
	require := func(field, value string) {
		if value == "" {
			add(field, "is required")
		}
	}

	require("project.name", c.Project.Name)
	if c.Project.Name != "" && !projectNamePattern.MatchString(c.Project.Name) {
		add("project.name", "must start with a letter or number and contain only letters, numbers, dots, underscores, or hyphens (maximum 63 characters)")
	}

	require("build.context", c.Build.Context)
	require("build.dockerfile", c.Build.Dockerfile)
	if c.Build.Platform != "" && !platformPattern.MatchString(c.Build.Platform) {
		add("build.platform", "must use the os/architecture[/variant] format")
	}
	if c.Build.Timeout != "" {
		timeout, err := time.ParseDuration(c.Build.Timeout)
		if err != nil {
			add("build.timeout", "must be a valid Go duration such as 30s, 5m, or 30m")
		} else if timeout <= 0 {
			add("build.timeout", "must be greater than zero")
		}
	}

	require("aws.region", c.AWS.Region)
	if c.AWS.Region != "" && !regionPattern.MatchString(c.AWS.Region) {
		add("aws.region", "must use an AWS region format such as us-east-1 or eu-west-2")
	}
	if c.AWS.Profile != "" && !profilePattern.MatchString(c.AWS.Profile) {
		add("aws.profile", "may contain only letters, numbers, dots, underscores, @, and hyphens")
	}

	require("ecr.repository", c.ECR.Repository)
	if c.ECR.Repository != "" {
		if len(c.ECR.Repository) < 2 || len(c.ECR.Repository) > 256 || !repositoryPattern.MatchString(c.ECR.Repository) {
			add("ecr.repository", "must be 2-256 lowercase characters using alphanumerics and single separators (., _, -, /)")
		}
	}
	if c.ECR.PushTimeout != "" {
		timeout, err := time.ParseDuration(c.ECR.PushTimeout)
		if err != nil {
			add("ecr.push_timeout", "must be a valid Go duration such as 30s, 5m, or 30m")
		} else if timeout <= 0 {
			add("ecr.push_timeout", "must be greater than zero")
		}
	}

	require("ecs.cluster", c.ECS.Cluster)
	if c.ECS.Cluster != "" && (len(c.ECS.Cluster) > 255 || !resourcePattern.MatchString(c.ECS.Cluster)) {
		add("ecs.cluster", "must be at most 255 characters and contain only letters, numbers, hyphens, or underscores")
	}
	require("ecs.service", c.ECS.Service)
	if c.ECS.Service != "" && (len(c.ECS.Service) > 255 || !resourcePattern.MatchString(c.ECS.Service)) {
		add("ecs.service", "must be at most 255 characters and contain only letters, numbers, hyphens, or underscores")
	}
	require("ecs.container", c.ECS.Container)
	if c.ECS.Container != "" && (len(c.ECS.Container) > 255 || !resourcePattern.MatchString(c.ECS.Container)) {
		add("ecs.container", "must be at most 255 characters and contain only letters, numbers, hyphens, or underscores")
	}

	require("deployment.wait_timeout", c.Deployment.WaitTimeout)
	if c.Deployment.WaitTimeout != "" {
		timeout, err := time.ParseDuration(c.Deployment.WaitTimeout)
		if err != nil {
			add("deployment.wait_timeout", "must be a valid Go duration such as 30s, 5m, or 10m")
		} else if timeout <= 0 {
			add("deployment.wait_timeout", "must be greater than zero")
		}
	}
	require("deployment.history_file", c.Deployment.HistoryFile)
	require("deployment.lock_table", c.Deployment.LockTable)
	if c.Deployment.LockTable != "" && !dynamodbTablePattern.MatchString(c.Deployment.LockTable) {
		add("deployment.lock_table", "must be 3-255 characters and contain only letters, numbers, dots, underscores, or hyphens")
	}
	require("deployment.lock_lease_duration", c.Deployment.LockLeaseDuration)
	if c.Deployment.LockLeaseDuration != "" {
		lease, err := time.ParseDuration(c.Deployment.LockLeaseDuration)
		if err != nil {
			add("deployment.lock_lease_duration", "must be a valid Go duration such as 30s, 2m, or 5m")
		} else if lease < 30*time.Second {
			add("deployment.lock_lease_duration", "must be at least 30s for renewable cross-process service coordination")
		}
	}
	return issues
}

func applyEnvironment(base Config, override EnvironmentConfig) Config {
	applyString := func(dst *string, value string) {
		if value != "" {
			*dst = value
		}
	}
	applyString(&base.AWS.Region, override.AWS.Region)
	applyString(&base.AWS.Profile, override.AWS.Profile)
	applyString(&base.ECR.Repository, override.ECR.Repository)
	applyString(&base.ECR.PushTimeout, override.ECR.PushTimeout)
	applyString(&base.ECS.Cluster, override.ECS.Cluster)
	applyString(&base.ECS.Service, override.ECS.Service)
	applyString(&base.ECS.Container, override.ECS.Container)
	applyString(&base.Deployment.WaitTimeout, override.Deployment.WaitTimeout)
	applyString(&base.Deployment.HistoryFile, override.Deployment.HistoryFile)
	applyString(&base.Deployment.LockTable, override.Deployment.LockTable)
	applyString(&base.Deployment.LockLeaseDuration, override.Deployment.LockLeaseDuration)
	if override.Deployment.RequireCleanGit != nil {
		base.Deployment.RequireCleanGit = *override.Deployment.RequireCleanGit
	}
	if override.Deployment.RequireConfirmation != nil {
		base.Deployment.RequireConfirmation = *override.Deployment.RequireConfirmation
	}
	return base
}
