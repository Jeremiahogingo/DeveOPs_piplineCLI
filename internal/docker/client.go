package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
)

// Environment describes the local Docker installation and Buildx availability.
type Environment struct {
	Executable    string
	ClientVersion string
	ServerVersion string
	BuildxVersion string
}

// Client coordinates Docker CLI preflight checks and image builds.
type Client struct {
	runner CommandRunner
}

// NewClient creates a Docker client. A nil runner selects the OS process runner.
func NewClient(runner CommandRunner) *Client {
	if runner == nil {
		runner = ExecRunner{}
	}
	return &Client{runner: runner}
}

// Inspect verifies that Docker is installed, its daemon is reachable, and
// Docker Buildx is available.
func (c *Client) Inspect(ctx context.Context) (Environment, error) {
	if c == nil || c.runner == nil {
		return Environment{}, &ToolError{Tool: "docker", Message: "client is not initialized"}
	}
	if ctx == nil {
		return Environment{}, &ToolError{Tool: "docker", Message: "context must not be nil"}
	}

	path, err := c.runner.LookPath("docker")
	if err != nil {
		return Environment{}, &ToolError{Tool: "docker", Message: "Docker CLI was not found; install Docker Desktop or the Docker Engine CLI and ensure it is on PATH", Err: err}
	}

	var versionOut, versionErr bytes.Buffer
	if err := c.runner.Run(ctx, path, []string{"version", "--format", "{{.Client.Version}}|{{.Server.Version}}"}, &versionOut, &versionErr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return Environment{}, contextErr
		}
		message := strings.TrimSpace(versionErr.String())
		if message == "" {
			message = "Docker daemon is unavailable; start Docker Desktop or the Docker Engine service"
		}
		return Environment{}, &ToolError{Tool: "docker", Message: "could not query client and daemon versions: " + message, Err: err}
	}

	versions := strings.Split(strings.TrimSpace(versionOut.String()), "|")
	if len(versions) != 2 || strings.TrimSpace(versions[0]) == "" || strings.TrimSpace(versions[1]) == "" {
		return Environment{}, &ToolError{Tool: "docker", Message: "Docker returned incomplete client/server version information"}
	}

	var buildxOut, buildxErr bytes.Buffer
	if err := c.runner.Run(ctx, path, []string{"buildx", "version"}, &buildxOut, &buildxErr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return Environment{}, contextErr
		}
		message := strings.TrimSpace(buildxErr.String())
		if message == "" {
			message = "install or enable the Docker Buildx plugin"
		}
		return Environment{}, &ToolError{Tool: "docker buildx", Message: "Buildx is unavailable: " + message, Err: err}
	}
	buildxVersion := strings.TrimSpace(buildxOut.String())
	if buildxVersion == "" {
		return Environment{}, &ToolError{Tool: "docker buildx", Message: "Buildx returned an empty version response"}
	}

	return Environment{
		Executable:    path,
		ClientVersion: strings.TrimSpace(versions[0]),
		ServerVersion: strings.TrimSpace(versions[1]),
		BuildxVersion: buildxVersion,
	}, nil
}

// Build validates its inputs, verifies Docker/Buildx, then loads the built
// single-platform image into the local Docker image store.
func (c *Client) Build(ctx context.Context, options BuildOptions, stdout, stderr io.Writer) (BuildResult, error) {
	paths, err := ResolveBuildPaths(options.Context, options.Dockerfile, options.Platform)
	if err != nil {
		return BuildResult{}, err
	}
	if err := validateImageReference(options.Image, options.Tag); err != nil {
		return BuildResult{}, err
	}
	environment, err := c.Inspect(ctx)
	if err != nil {
		return BuildResult{}, err
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	args := []string{
		"buildx", "build",
		"--load",
		"--progress=plain",
		"--file", paths.Dockerfile,
		"--platform", options.Platform,
		"--tag", options.Image + ":" + options.Tag,
	}
	if options.Target != "" {
		args = append(args, "--target", options.Target)
	}
	if options.NoCache {
		args = append(args, "--no-cache")
	}
	args = append(args, paths.Context)

	if err := c.runner.Run(ctx, environment.Executable, args, stdout, stderr); err != nil {
		return BuildResult{}, fmt.Errorf("build Docker image %s:%s: %w", options.Image, options.Tag, err)
	}

	return BuildResult{
		Image:        options.Image,
		Tag:          options.Tag,
		Reference:    options.Image + ":" + options.Tag,
		Context:      paths.Context,
		Dockerfile:   paths.Dockerfile,
		Platform:     options.Platform,
	}, nil
}
