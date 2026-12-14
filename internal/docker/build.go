package docker

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	platformPattern = regexp.MustCompile("^[a-z0-9]+/[a-z0-9_]+(?:/[a-z0-9_.-]+)?$")
	imagePattern    = regexp.MustCompile("^[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$")
	tagPattern      = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$")
)

// BuildOptions describes a local, single-platform Buildx image build.
type BuildOptions struct {
	Context    string
	Dockerfile string
	Platform   string
	Target     string
	Image      string
	Tag        string
	NoCache    bool
}

// BuildPaths contains the normalized, absolute paths used by Docker.
type BuildPaths struct {
	Context    string
	Dockerfile string
}

// BuildResult describes the local image created by Build.
type BuildResult struct {
	Image      string
	Tag        string
	Reference  string
	Context    string
	Dockerfile string
	Platform   string
}

// ResolveBuildPaths validates and normalizes the Docker build context and
// Dockerfile paths. It deliberately does not mutate configuration values.
func ResolveBuildPaths(contextPath, dockerfile, platform string) (BuildPaths, error) {
	if strings.TrimSpace(contextPath) == "" {
		contextPath = "."
	}
	if strings.TrimSpace(dockerfile) == "" {
		dockerfile = "Dockerfile"
	}
	if strings.TrimSpace(platform) == "" {
		platform = "linux/amd64"
	}
	if !platformPattern.MatchString(platform) {
		return BuildPaths{}, &ValidationError{Field: "build.platform", Message: "must use os/architecture[/variant] format"}
	}

	absoluteContext, err := filepath.Abs(contextPath)
	if err != nil {
		return BuildPaths{}, fmt.Errorf("resolve Docker build context: %w", err)
	}
	info, err := os.Stat(absoluteContext)
	if err != nil {
		return BuildPaths{}, &ValidationError{Field: "build.context", Message: fmt.Sprintf("cannot access %q: %v", absoluteContext, err)}
	}
	if !info.IsDir() {
		return BuildPaths{}, &ValidationError{Field: "build.context", Message: "must point to a directory"}
	}

	absoluteDockerfile := dockerfile
	if !filepath.IsAbs(absoluteDockerfile) {
		absoluteDockerfile = filepath.Join(absoluteContext, dockerfile)
	}
	absoluteDockerfile, err = filepath.Abs(absoluteDockerfile)
	if err != nil {
		return BuildPaths{}, fmt.Errorf("resolve Dockerfile path: %w", err)
	}
	dockerfileInfo, err := os.Stat(absoluteDockerfile)
	if err != nil {
		return BuildPaths{}, &ValidationError{Field: "build.dockerfile", Message: fmt.Sprintf("cannot access %q: %v", absoluteDockerfile, err)}
	}
	if !dockerfileInfo.Mode().IsRegular() {
		return BuildPaths{}, &ValidationError{Field: "build.dockerfile", Message: "must point to a regular file"}
	}

	return BuildPaths{Context: absoluteContext, Dockerfile: absoluteDockerfile}, nil
}

// ImageName converts a project name into a lowercase Docker repository name.
// It only transforms characters already permitted by the project schema.
func ImageName(projectName string) string {
	name := strings.ToLower(strings.TrimSpace(projectName))
	name = strings.NewReplacer("_", "-", ".", "-").Replace(name)
	for strings.Contains(name, "--") {
		name = strings.ReplaceAll(name, "--", "-")
	}
	return strings.Trim(name, "-")
}

func validateImageReference(image, tag string) error {
	if !imagePattern.MatchString(image) {
		return &ValidationError{Field: "image", Message: "must be a lowercase Docker repository name"}
	}
	if !tagPattern.MatchString(tag) {
		return &ValidationError{Field: "tag", Message: "must be 1-128 characters and start with a letter, number, or underscore"}
	}
	return nil
}

// ResolveGitTag creates a deterministic image tag from the current Git commit.
// The short commit identifier is suitable for traceable development builds;
// registries should enforce immutable tags when publishing in the ECR phase.
func ResolveGitTag(ctx context.Context, runner CommandRunner, contextPath string) (string, error) {
	if runner == nil {
		return "", &ToolError{Tool: "git", Message: "command runner is not initialized"}
	}
	if ctx == nil {
		return "", &ToolError{Tool: "git", Message: "context must not be nil"}
	}
	if strings.TrimSpace(contextPath) == "" {
		contextPath = "."
	}
	absoluteContext, err := filepath.Abs(contextPath)
	if err != nil {
		return "", fmt.Errorf("resolve Git working directory: %w", err)
	}
	gitPath, err := runner.LookPath("git")
	if err != nil {
		return "", &ToolError{Tool: "git", Message: "Git was not found; install Git or provide an explicit --tag", Err: err}
	}

	var stdout, stderr strings.Builder
	if err := runner.Run(ctx, gitPath, []string{"-C", absoluteContext, "rev-parse", "--verify", "HEAD"}, &stdout, &stderr); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = "the build context is not inside a Git repository; provide an explicit --tag"
		}
		return "", &ToolError{Tool: "git", Message: message, Err: err}
	}
	revision := strings.TrimSpace(stdout.String())
	if len(revision) < 12 || len(revision) > 64 {
		return "", &ToolError{Tool: "git", Message: "Git returned an invalid commit identifier; provide an explicit --tag"}
	}
	for _, char := range revision {
		if !(char >= '0' && char <= '9') && !(char >= 'a' && char <= 'f') && !(char >= 'A' && char <= 'F') {
			return "", &ToolError{Tool: "git", Message: "Git returned a non-hexadecimal commit identifier"}
		}
	}
	return "git-" + strings.ToLower(revision[:12]), nil
}

// RunBuild writes a concise description after the client has completed a build.
func RunBuild(result BuildResult, output io.Writer) error {
	if output == nil {
		output = io.Discard
	}
	_, err := fmt.Fprintf(output, "Built image: %s\n", result.Reference)
	if err != nil {
		return fmt.Errorf("write Docker build result: %w", err)
	}
	return nil
}
