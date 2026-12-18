package ecr

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	ecrapi "github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
)

const (
	testRepositoryURI = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sample-app"
	testRegistryHost  = "123456789012.dkr.ecr.us-east-1.amazonaws.com"
	testDigest        = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testPassword      = "test-ecr-password"
)

type fakeAPI struct {
	repository       ecrtypes.Repository
	imageExists      bool
	authorizationErr error
	imageCalls       int
}

func newFakeAPI() *fakeAPI {
	return &fakeAPI{
		repository: ecrtypes.Repository{
			RepositoryName:     stringPointer("sample-app"),
			RepositoryUri:      stringPointer(testRepositoryURI),
			RegistryId:         stringPointer("123456789012"),
			ImageTagMutability: ecrtypes.ImageTagMutability("IMMUTABLE"),
		},
	}
}

func (f *fakeAPI) DescribeRepositories(_ context.Context, _ *ecrapi.DescribeRepositoriesInput, _ ...func(*ecrapi.Options)) (*ecrapi.DescribeRepositoriesOutput, error) {
	return &ecrapi.DescribeRepositoriesOutput{Repositories: []ecrtypes.Repository{f.repository}}, nil
}

func (f *fakeAPI) DescribeImages(_ context.Context, _ *ecrapi.DescribeImagesInput, _ ...func(*ecrapi.Options)) (*ecrapi.DescribeImagesOutput, error) {
	f.imageCalls++
	if f.imageExists || f.imageCalls > 1 {
		return &ecrapi.DescribeImagesOutput{ImageDetails: []ecrtypes.ImageDetail{{ImageDigest: stringPointer(testDigest)}}}, nil
	}
	return nil, fakeAPIError{code: "ImageNotFoundException"}
}

func (f *fakeAPI) GetAuthorizationToken(_ context.Context, _ *ecrapi.GetAuthorizationTokenInput, _ ...func(*ecrapi.Options)) (*ecrapi.GetAuthorizationTokenOutput, error) {
	if f.authorizationErr != nil {
		return nil, f.authorizationErr
	}
	token := base64.StdEncoding.EncodeToString([]byte("AWS:" + testPassword))
	return &ecrapi.GetAuthorizationTokenOutput{
		AuthorizationData: []ecrtypes.AuthorizationData{{
			AuthorizationToken: stringPointer(token),
			ProxyEndpoint:      stringPointer("https://" + testRegistryHost),
		}},
	}, nil
}

type fakeAPIError struct{ code string }

func (e fakeAPIError) Error() string     { return e.code }
func (e fakeAPIError) ErrorCode() string { return e.code }

type fakeDockerRunner struct {
	calls       [][]string
	input       string
	configDir   string
	lookPathErr error
}

func (r *fakeDockerRunner) LookPath(file string) (string, error) {
	if file != "docker" {
		return "", errors.New("unexpected executable")
	}
	if r.lookPathErr != nil {
		return "", r.lookPathErr
	}
	return "/usr/bin/docker", nil
}

func (r *fakeDockerRunner) Run(_ context.Context, _ string, args []string, _ io.Writer, _ io.Writer) error {
	r.calls = append(r.calls, append([]string(nil), args...))
	return nil
}

func (r *fakeDockerRunner) RunWithInput(_ context.Context, _ string, args []string, input io.Reader, _ io.Writer, _ io.Writer) error {
	r.calls = append(r.calls, append([]string(nil), args...))
	if len(args) > 1 {
		r.configDir = args[1]
	}
	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	r.input = string(data)
	return nil
}

func TestPushPublishesImageAndResolvesDigest(t *testing.T) {
	api := newFakeAPI()
	runner := &fakeDockerRunner{}
	client := NewClient(api, runner)

	result, err := client.Push(context.Background(), PushOptions{
		Repository: "sample-app",
		LocalImage: "sample-app",
		Tag:        "git-0123456789ab",
	}, io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("Push() error = %v", err)
	}
	if result.ImageURI != testRepositoryURI+":git-0123456789ab" {
		t.Fatalf("ImageURI = %q", result.ImageURI)
	}
	if result.Digest != testDigest {
		t.Fatalf("Digest = %q, want %q", result.Digest, testDigest)
	}
	if runner.input != testPassword+"\n" {
		t.Fatalf("Docker login stdin = %q, want the ECR password and newline", runner.input)
	}
	if strings.Contains(strings.Join(flatten(runner.calls), " "), testPassword) {
		t.Fatal("ECR password leaked into Docker command arguments")
	}
	if len(runner.calls) != 4 {
		t.Fatalf("got %d Docker calls, want inspect, tag, login, and push: %#v", len(runner.calls), runner.calls)
	}
	if !reflect.DeepEqual(runner.calls[0][:2], []string{"image", "inspect"}) {
		t.Fatalf("first Docker call = %#v, want image inspect", runner.calls[0])
	}
	if !reflect.DeepEqual(runner.calls[1][:1], []string{"tag"}) {
		t.Fatalf("second Docker call = %#v, want docker tag", runner.calls[1])
	}
	if len(runner.calls[2]) < 6 || runner.calls[2][2] != "login" || runner.calls[2][5] != "--password-stdin" {
		t.Fatalf("Docker login args = %#v", runner.calls[2])
	}
	if len(runner.calls[3]) < 3 || runner.calls[3][2] != "push" {
		t.Fatalf("Docker push args = %#v", runner.calls[3])
	}
	if _, err := os.Stat(runner.configDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary Docker configuration still exists: stat err = %v", err)
	}
}

func TestPushRejectsExistingImmutableTagBeforeDocker(t *testing.T) {
	api := newFakeAPI()
	api.imageExists = true
	runner := &fakeDockerRunner{}
	client := NewClient(api, runner)

	_, err := client.Push(context.Background(), PushOptions{
		Repository: "sample-app", LocalImage: "sample-app", Tag: "release-1",
	}, io.Discard, io.Discard)
	if !errors.Is(err, ErrTagExists) {
		t.Fatalf("Push() error = %v, want ErrTagExists", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("Docker called before existing tag rejection: %#v", runner.calls)
	}
}

func TestCheckRepositoryRejectsMutableRepository(t *testing.T) {
	api := newFakeAPI()
	api.repository.ImageTagMutability = ecrtypes.ImageTagMutability("MUTABLE")
	client := NewClient(api, &fakeDockerRunner{})

	_, err := client.CheckRepository(context.Background(), "sample-app")
	if err == nil || !strings.Contains(err.Error(), "IMMUTABLE") {
		t.Fatalf("CheckRepository() error = %v, want immutable-tag guidance", err)
	}
}

func TestPushRejectsInvalidTagWithoutCallingAWS(t *testing.T) {
	api := newFakeAPI()
	runner := &fakeDockerRunner{}
	client := NewClient(api, runner)

	_, err := client.Push(context.Background(), PushOptions{
		Repository: "sample-app", LocalImage: "sample-app", Tag: "bad tag",
	}, io.Discard, io.Discard)
	if err == nil || api.imageCalls != 0 || len(runner.calls) != 0 {
		t.Fatalf("Push() error = %v, DescribeImages calls = %d, Docker calls = %d", err, api.imageCalls, len(runner.calls))
	}
}

func TestPushRejectsInvalidAuthorizationToken(t *testing.T) {
	api := newFakeAPI()
	api.authorizationErr = nil
	runner := &fakeDockerRunner{}
	client := NewClient(api, runner)
	api.imageCalls = 0
	// The invalid token is supplied by a small API wrapper below.
	client = NewClient(invalidTokenAPI{API: api}, runner)

	_, err := client.Push(context.Background(), PushOptions{
		Repository: "sample-app", LocalImage: "sample-app", Tag: "release-2",
	}, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "invalid Docker authorization token") {
		t.Fatalf("Push() error = %v, want invalid authorization token", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("Docker should only inspect the local image before auth validation; calls = %#v", runner.calls)
	}
}

type invalidTokenAPI struct{ API }

func (a invalidTokenAPI) GetAuthorizationToken(ctx context.Context, input *ecrapi.GetAuthorizationTokenInput, options ...func(*ecrapi.Options)) (*ecrapi.GetAuthorizationTokenOutput, error) {
	return &ecrapi.GetAuthorizationTokenOutput{
		AuthorizationData: []ecrtypes.AuthorizationData{{
			AuthorizationToken: stringPointer(base64.StdEncoding.EncodeToString([]byte("not-a-valid-token"))),
			ProxyEndpoint:      stringPointer("https://" + testRegistryHost),
		}},
	}, nil
}

func flatten(calls [][]string) []string {
	var all []string
	for _, call := range calls {
		all = append(all, call...)
	}
	return all
}

func stringPointer(value string) *string { return &value }


func TestResolveImageReturnsDigestPinnedReference(t *testing.T) {
	api := newFakeAPI()
	api.imageExists = true
	client := NewClient(api, &fakeDockerRunner{})

	image, err := client.ResolveImage(context.Background(), "sample-app", "release-42")
	if err != nil {
		t.Fatalf("ResolveImage() error = %v", err)
	}
	want := testRepositoryURI + "@" + testDigest
	if image != want {
		t.Fatalf("ResolveImage() = %q, want %q", image, want)
	}
	if api.imageCalls != 1 {
		t.Fatalf("DescribeImages calls = %d, want one digest lookup", api.imageCalls)
	}
}

func TestResolveImageRejectsMutableRepository(t *testing.T) {
	api := newFakeAPI()
	api.repository.ImageTagMutability = ecrtypes.ImageTagMutability("MUTABLE")
	client := NewClient(api, &fakeDockerRunner{})

	if _, err := client.ResolveImage(context.Background(), "sample-app", "release-42"); err == nil || !strings.Contains(err.Error(), "IMMUTABLE") {
		t.Fatalf("ResolveImage() error = %v, want immutable repository error", err)
	}
}
