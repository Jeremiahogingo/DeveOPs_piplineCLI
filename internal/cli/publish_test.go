package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	ecrapi "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
)

const (
	publishTestRepositoryURI = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sample-app"
	publishTestRegistryHost  = "123456789012.dkr.ecr.us-east-1.amazonaws.com"
	publishTestDigest        = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	publishTestPassword      = "unit-test-ecr-password"
)

type publishTestAPI struct {
	describeImagesCalls int
	tagExists           bool
}

func (a *publishTestAPI) DescribeRepositories(context.Context, *ecrapi.DescribeRepositoriesInput, ...func(*ecrapi.Options)) (*ecrapi.DescribeRepositoriesOutput, error) {
	return &ecrapi.DescribeRepositoriesOutput{Repositories: []ecrtypes.Repository{{
		RepositoryName:     publishString("sample-app"),
		RepositoryUri:      publishString(publishTestRepositoryURI),
		RegistryId:         publishString("123456789012"),
		ImageTagMutability: ecrtypes.ImageTagMutability("IMMUTABLE"),
	}}}, nil
}

func (a *publishTestAPI) DescribeImages(context.Context, *ecrapi.DescribeImagesInput, ...func(*ecrapi.Options)) (*ecrapi.DescribeImagesOutput, error) {
	a.describeImagesCalls++
	if a.tagExists || a.describeImagesCalls > 1 {
		return &ecrapi.DescribeImagesOutput{ImageDetails: []ecrtypes.ImageDetail{{
			ImageDigest: publishString(publishTestDigest),
		}}}, nil
	}
	return nil, publishTestAPIError{}
}

func (a *publishTestAPI) GetAuthorizationToken(context.Context, *ecrapi.GetAuthorizationTokenInput, ...func(*ecrapi.Options)) (*ecrapi.GetAuthorizationTokenOutput, error) {
	token := base64.StdEncoding.EncodeToString([]byte("AWS:" + publishTestPassword))
	return &ecrapi.GetAuthorizationTokenOutput{AuthorizationData: []ecrtypes.AuthorizationData{{
		AuthorizationToken: publishString(token),
		ProxyEndpoint:      publishString("https://" + publishTestRegistryHost),
	}}}, nil
}

type publishTestAPIError struct{}

func (publishTestAPIError) Error() string     { return "image not found" }
func (publishTestAPIError) ErrorCode() string { return "ImageNotFoundException" }

func publishString(value string) *string { return &value }

func TestPublishCommandPushesAndPrintsDigest(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{}
	api := &publishTestAPI{}
	factory := func(_ context.Context, region, profile string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		if region != "us-east-1" || profile != "" {
			t.Fatalf("ECR factory received region=%q profile=%q", region, profile)
		}
		return ecr.NewClient(api, processRunner), nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: runner, ECRClientFactory: factory},
	)
	cmd.SetArgs([]string{"--config", configPath, "publish", "--tag", "release-001"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("publish command error = %v; stderr=%s", err, stderr.String())
	}

	for _, expected := range []string{
		"Published image: " + publishTestRepositoryURI + ":release-001",
		"Image digest: " + publishTestDigest,
		publishTestRepositoryURI + "@" + publishTestDigest,
	} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("publish output %q does not contain %q", stdout.String(), expected)
		}
	}
	if runner.stdin != publishTestPassword+"\n" {
		t.Fatalf("Docker login stdin = %q, want password on stdin", runner.stdin)
	}
	allArgs := strings.Join(flattenPublishCalls(runner.calls), " ")
	if strings.Contains(allArgs, publishTestPassword) || strings.Contains(stderr.String(), publishTestPassword) {
		t.Fatal("ECR password leaked into Docker arguments or stderr")
	}
	if api.describeImagesCalls != 2 {
		t.Fatalf("DescribeImages calls = %d, want tag preflight and digest lookup", api.describeImagesCalls)
	}
}

func TestPublishCommandRejectsExistingTagBeforeDocker(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	runner := &dockerCommandRunner{}
	api := &publishTestAPI{tagExists: true}
	factory := func(_ context.Context, _, _ string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		return ecr.NewClient(api, processRunner), nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: runner, ECRClientFactory: factory},
	)
	cmd.SetArgs([]string{"--config", configPath, "publish", "--tag", "release-001"})
	err := cmd.Execute()
	if err == nil || !errors.Is(err, ecr.ErrTagExists) {
		t.Fatalf("publish error = %v, want ecr.ErrTagExists", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("Docker should not be called for an existing immutable tag: %#v", runner.calls)
	}
}

func flattenPublishCalls(calls [][]string) []string {
	var all []string
	for _, call := range calls {
		all = append(all, call...)
	}
	return all
}

