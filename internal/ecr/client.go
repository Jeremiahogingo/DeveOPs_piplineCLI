// Package ecr integrates AWS Elastic Container Registry with local Docker images.
package ecr

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	ecrapi "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
)

var (
	// ErrTagExists indicates that the immutable destination tag is already in use.
	ErrTagExists          = errors.New("ECR image tag already exists")
	ErrInvalidTag         = errors.New("invalid ECR image tag")
	repositoryNamePattern = regexp.MustCompile("^[a-z0-9]+(?:[._/-][a-z0-9]+)*$")
	imageTagPattern       = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$")
	digestPattern         = regexp.MustCompile("^sha256:[a-fA-F0-9]{64}$")
)

// API is the subset of the AWS ECR API used by this package. It keeps the
// integration testable without AWS credentials or a live registry.
type API interface {
	DescribeRepositories(context.Context, *ecrapi.DescribeRepositoriesInput, ...func(*ecrapi.Options)) (*ecrapi.DescribeRepositoriesOutput, error)
	DescribeImages(context.Context, *ecrapi.DescribeImagesInput, ...func(*ecrapi.Options)) (*ecrapi.DescribeImagesOutput, error)
	GetAuthorizationToken(context.Context, *ecrapi.GetAuthorizationTokenInput, ...func(*ecrapi.Options)) (*ecrapi.GetAuthorizationTokenOutput, error)
}

// DockerRunner is the narrow process boundary needed for image tagging and
// publishing. RunWithInput ensures registry passwords never appear in argv.
type DockerRunner interface {
	LookPath(string) (string, error)
	Run(context.Context, string, []string, io.Writer, io.Writer) error
	RunWithInput(context.Context, string, []string, io.Reader, io.Writer, io.Writer) error
}

// Client coordinates ECR API requests and Docker CLI publishing.
type Client struct {
	api    API
	runner DockerRunner
}

// NewClient constructs an ECR client with replaceable AWS and Docker adapters.
func NewClient(api API, runner DockerRunner) *Client {
	return &Client{api: api, runner: runner}
}

// NewAWSClient loads AWS credentials using the standard SDK credential chain.
// Region is explicit and an optional shared-config profile can be selected.
// Credentials are never accepted from the project YAML configuration.
func NewAWSClient(ctx context.Context, region, profile string, runner DockerRunner) (*Client, error) {
	if ctx == nil {
		return nil, errors.New("AWS configuration context must not be nil")
	}
	if strings.TrimSpace(region) == "" {
		return nil, errors.New("AWS region is required")
	}
	options := []func(*awsconfig.LoadOptions) error{
		awsconfig.WithRegion(region),
	}
	if strings.TrimSpace(profile) != "" {
		options = append(options, awsconfig.WithSharedConfigProfile(profile))
	}
	cfg, err := awsconfig.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return nil, fmt.Errorf("load AWS credentials and configuration: %w", err)
	}
	return NewClient(ecrapi.NewFromConfig(cfg), runner), nil
}

// Repository describes the ECR destination and its safety settings.
type Repository struct {
	Name          string
	URI           string
	RegistryID    string
	TagMutability string
	RegistryHost  string
}

// PushOptions identifies a local image and the immutable ECR tag to publish.
type PushOptions struct {
	Repository string
	LocalImage string
	Tag        string
}

// PushResult records the registry reference and content-addressed digest.
type PushResult struct {
	RepositoryURI string
	ImageURI      string
	Tag           string
	Digest        string
}

// CheckRepository verifies that the configured repository exists and applies
// strict IMMUTABLE tag mutability. It does not create or modify AWS resources.
func (c *Client) CheckRepository(ctx context.Context, name string) (Repository, error) {
	if c == nil || c.api == nil {
		return Repository{}, errors.New("ECR API client is not initialized")
	}
	if ctx == nil {
		return Repository{}, errors.New("ECR context must not be nil")
	}
	if !repositoryNamePattern.MatchString(name) || len(name) < 2 || len(name) > 256 {
		return Repository{}, fmt.Errorf("invalid ECR repository name %q", name)
	}

	output, err := c.api.DescribeRepositories(ctx, &ecrapi.DescribeRepositoriesInput{
		RepositoryNames: []string{name},
	})
	if err != nil {
		if apiErrorCode(err) == "RepositoryNotFoundException" {
			return Repository{}, fmt.Errorf("ECR repository %q does not exist; create it with image tag mutability set to IMMUTABLE", name)
		}
		return Repository{}, fmt.Errorf("describe ECR repository %q: %w", name, err)
	}
	if output == nil || len(output.Repositories) != 1 {
		return Repository{}, fmt.Errorf("ECR did not return repository %q", name)
	}

	repository := output.Repositories[0]
	uri := stringValue(repository.RepositoryUri)
	parsed, err := url.Parse("https://" + uri)
	if err != nil || parsed.Host == "" || parsed.Path == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return Repository{}, fmt.Errorf("ECR returned an invalid repository URI for %q", name)
	}
	info := Repository{
		Name:          stringValue(repository.RepositoryName),
		URI:           uri,
		RegistryID:    stringValue(repository.RegistryId),
		TagMutability: string(repository.ImageTagMutability),
		RegistryHost:  parsed.Host,
	}
	if info.Name == "" {
		info.Name = name
	}
	if info.TagMutability != "IMMUTABLE" {
		return info, fmt.Errorf("ECR repository %q uses %q tag mutability; set it to IMMUTABLE before publishing", name, info.TagMutability)
	}
	return info, nil
}

// ResolveImage returns the digest-pinned registry reference for an existing
// immutable ECR tag. ECS deployments should use this reference instead of a tag.
func (c *Client) ResolveImage(ctx context.Context, name, tag string) (string, error) {
	if c == nil || c.api == nil {
		return "", errors.New("ECR API client is not initialized")
	}
	if ctx == nil {
		return "", errors.New("ECR context must not be nil")
	}
	if !imageTagPattern.MatchString(tag) {
		return "", fmt.Errorf("%w %q", ErrInvalidTag, tag)
	}
	repository, err := c.CheckRepository(ctx, name)
	if err != nil {
		return "", err
	}
	digest, err := c.resolveDigest(ctx, repository.Name, tag)
	if err != nil {
		return "", fmt.Errorf("resolve ECR image %q:%s: %w", repository.Name, tag, err)
	}
	return repository.URI + "@" + digest, nil
}

// Push tags a verified local image, authenticates to ECR using a temporary
// Docker configuration, pushes it, and resolves the digest from ECR.
func (c *Client) Push(ctx context.Context, options PushOptions, stdout, stderr io.Writer) (PushResult, error) {
	if c == nil || c.api == nil || c.runner == nil {
		return PushResult{}, errors.New("ECR client and Docker runner must be initialized")
	}
	if ctx == nil {
		return PushResult{}, errors.New("ECR push context must not be nil")
	}
	if strings.TrimSpace(options.LocalImage) == "" {
		return PushResult{}, errors.New("local Docker image is required")
	}
	if !imageTagPattern.MatchString(options.Tag) {
		return PushResult{}, fmt.Errorf("%w %q: use 1-128 letters, numbers, underscores, dots, or hyphens, starting with a letter, number, or underscore", ErrInvalidTag, options.Tag)
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}

	repository, err := c.CheckRepository(ctx, options.Repository)
	if err != nil {
		return PushResult{}, err
	}
	if err := c.ensureTagAvailable(ctx, repository.Name, options.Tag); err != nil {
		return PushResult{}, err
	}

	dockerPath, err := c.runner.LookPath("docker")
	if err != nil {
		return PushResult{}, fmt.Errorf("Docker CLI is required to publish to ECR: %w", err)
	}
	localReference := options.LocalImage + ":" + options.Tag
	remoteReference := repository.URI + ":" + options.Tag

	var inspectErr bytes.Buffer
	if err := c.runner.Run(ctx, dockerPath, []string{"image", "inspect", "--format", "{{.Id}}", localReference}, io.Discard, &inspectErr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return PushResult{}, contextErr
		}
		return PushResult{}, fmt.Errorf("local image %q is not available; run devops build with tag %q first", localReference, options.Tag)
	}

	credentials, err := c.authorization(ctx, repository)
	if err != nil {
		return PushResult{}, err
	}
	configDir, err := os.MkdirTemp("", "devops-ecr-docker-*")
	if err != nil {
		return PushResult{}, fmt.Errorf("create temporary Docker configuration: %w", err)
	}
	defer func() { _ = os.RemoveAll(configDir) }()
	if err := os.Chmod(configDir, 0o700); err != nil {
		return PushResult{}, fmt.Errorf("secure temporary Docker configuration: %w", err)
	}

	if err := c.runner.Run(ctx, dockerPath, []string{"tag", localReference, remoteReference}, stdout, stderr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return PushResult{}, contextErr
		}
		return PushResult{}, fmt.Errorf("tag local image for ECR: %w", err)
	}

	passwordInput := strings.NewReader(credentials.password + "\n")
	loginArgs := []string{"--config", configDir, "login", "--username", credentials.username, "--password-stdin", credentials.registryHost}
	if err := c.runner.RunWithInput(ctx, dockerPath, loginArgs, passwordInput, io.Discard, stderr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return PushResult{}, contextErr
		}
		return PushResult{}, fmt.Errorf("authenticate Docker to ECR registry %q: %w", credentials.registryHost, err)
	}

	pushArgs := []string{"--config", configDir, "push", remoteReference}
	if err := c.runner.Run(ctx, dockerPath, pushArgs, stdout, stderr); err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return PushResult{}, contextErr
		}
		return PushResult{}, fmt.Errorf("push image %q to ECR: %w", remoteReference, err)
	}

	digest, err := c.resolveDigest(ctx, repository.Name, options.Tag)
	if err != nil {
		return PushResult{}, fmt.Errorf("image was pushed but its ECR digest could not be confirmed: %w", err)
	}
	return PushResult{
		RepositoryURI: repository.URI,
		ImageURI:      remoteReference,
		Tag:           options.Tag,
		Digest:        digest,
	}, nil
}

type registryCredentials struct {
	username     string
	password     string
	registryHost string
}

func (c *Client) authorization(ctx context.Context, repository Repository) (registryCredentials, error) {
	input := &ecrapi.GetAuthorizationTokenInput{}
	if repository.RegistryID != "" {
		input.RegistryIds = []string{repository.RegistryID}
	}
	output, err := c.api.GetAuthorizationToken(ctx, input)
	if err != nil {
		return registryCredentials{}, fmt.Errorf("request ECR authorization token: %w", err)
	}
	if output == nil {
		return registryCredentials{}, errors.New("ECR returned an empty authorization response")
	}

	for _, data := range output.AuthorizationData {
		endpoint, err := url.Parse(stringValue(data.ProxyEndpoint))
		if err != nil || endpoint.Scheme != "https" || endpoint.Host != repository.RegistryHost {
			continue
		}
		encoded := stringValue(data.AuthorizationToken)
		if encoded == "" {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return registryCredentials{}, fmt.Errorf("decode ECR authorization response: %w", err)
		}
		username, password, ok := strings.Cut(string(decoded), ":")
		if !ok || username != "AWS" || password == "" {
			return registryCredentials{}, errors.New("ECR returned an invalid Docker authorization token")
		}
		return registryCredentials{
			username: username, password: password, registryHost: endpoint.Host,
		}, nil
	}
	return registryCredentials{}, errors.New("ECR did not return an authorization token for the repository registry")
}

func (c *Client) ensureTagAvailable(ctx context.Context, repository, tag string) error {
	output, err := c.api.DescribeImages(ctx, &ecrapi.DescribeImagesInput{
		RepositoryName: &repository,
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: &tag}},
	})
	if err != nil {
		if apiErrorCode(err) == "ImageNotFoundException" {
			return nil
		}
		return fmt.Errorf("check whether ECR tag %q is available: %w", tag, err)
	}
	if output != nil && len(output.ImageDetails) > 0 {
		return fmt.Errorf("%w: %s:%s; choose a new tag", ErrTagExists, repository, tag)
	}
	return nil
}

func (c *Client) resolveDigest(ctx context.Context, repository, tag string) (string, error) {
	output, err := c.api.DescribeImages(ctx, &ecrapi.DescribeImagesInput{
		RepositoryName: &repository,
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: &tag}},
	})
	if err != nil {
		return "", err
	}
	if output == nil || len(output.ImageDetails) == 0 {
		return "", errors.New("ECR returned no image details for the pushed tag")
	}
	digest := stringValue(output.ImageDetails[0].ImageDigest)
	if !digestPattern.MatchString(digest) {
		return "", fmt.Errorf("ECR returned an invalid image digest %q", digest)
	}
	return strings.ToLower(digest), nil
}

func apiErrorCode(err error) string {
	var apiErr interface{ ErrorCode() string }
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
