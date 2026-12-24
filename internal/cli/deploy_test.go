package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ecsapi "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymenthistory"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/deploymentlock"
	"github.com/jeremiahogingo/devops-pipeline-cli/internal/ecr"
	deployecs "github.com/jeremiahogingo/devops-pipeline-cli/internal/ecs"
)

const (
	deployTestTaskDefinition    = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:1"
	deployTestNewTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:2"
)

type deployCommandECSAPI struct {
	serviceCalls          int
	updatedARN            string
	currentTaskDefinition string
	currentImage          string
	registerInput         *ecsapi.RegisterTaskDefinitionInput
	updateInput           *ecsapi.UpdateServiceInput
}

func (a *deployCommandECSAPI) DescribeServices(context.Context, *ecsapi.DescribeServicesInput, ...func(*ecsapi.Options)) (*ecsapi.DescribeServicesOutput, error) {
	a.serviceCalls++
	active := "ACTIVE"
	primary := "PRIMARY"
	taskDefinition := a.currentTaskDefinition
	if taskDefinition == "" {
		taskDefinition = deployTestTaskDefinition
	}
	deploymentTaskDefinition := taskDefinition
	if a.updatedARN != "" && a.serviceCalls > 1 {
		taskDefinition = a.updatedARN
		deploymentTaskDefinition = a.updatedARN
	}
	controller := ecstypes.DeploymentController{Type: ecstypes.DeploymentControllerType("ECS")}
	service := ecstypes.Service{
		Status:               &active,
		TaskDefinition:       &taskDefinition,
		DeploymentController: &controller,
		SchedulingStrategy:   ecstypes.SchedulingStrategy("REPLICA"),
		DesiredCount:         1,
		RunningCount:         1,
		Deployments: []ecstypes.Deployment{{
			Status:         &primary,
			TaskDefinition: &deploymentTaskDefinition,
			DesiredCount:   1,
			RunningCount:   1,
			RolloutState:   ecstypes.DeploymentRolloutState("COMPLETED"),
		}},
	}
	return &ecsapi.DescribeServicesOutput{Services: []ecstypes.Service{service}}, nil
}

func (a *deployCommandECSAPI) DescribeTaskDefinition(context.Context, *ecsapi.DescribeTaskDefinitionInput, ...func(*ecsapi.Options)) (*ecsapi.DescribeTaskDefinitionOutput, error) {
	image := a.currentImage
	if image == "" {
		image = "sample-app:old"
	}
	return &ecsapi.DescribeTaskDefinitionOutput{TaskDefinition: &ecstypes.TaskDefinition{
		Family: publishString("sample-app"),
		ContainerDefinitions: []ecstypes.ContainerDefinition{
			{Name: publishString("app"), Image: publishString(image)},
			{Name: publishString("sidecar"), Image: publishString("metrics:stable")},
		},
	}}, nil
}

func (a *deployCommandECSAPI) RegisterTaskDefinition(_ context.Context, input *ecsapi.RegisterTaskDefinitionInput, _ ...func(*ecsapi.Options)) (*ecsapi.RegisterTaskDefinitionOutput, error) {
	a.registerInput = input
	return &ecsapi.RegisterTaskDefinitionOutput{
		TaskDefinition: &ecstypes.TaskDefinition{TaskDefinitionArn: publishString(deployTestNewTaskDefinition)},
	}, nil
}

func (a *deployCommandECSAPI) UpdateService(_ context.Context, input *ecsapi.UpdateServiceInput, _ ...func(*ecsapi.Options)) (*ecsapi.UpdateServiceOutput, error) {
	a.updateInput = input
	if input.TaskDefinition != nil {
		a.updatedARN = *input.TaskDefinition
	}
	return &ecsapi.UpdateServiceOutput{}, nil
}

func TestDeployCommandResolvesECRDigestAndUpdatesECS(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "deployments.jsonl")
	setHistoryFile(t, configPath, historyPath)
	runner := &dockerCommandRunner{}
	ecrAPI := &publishTestAPI{tagExists: true}
	ecsAPI := &deployCommandECSAPI{}
	lockManager := newTestDeploymentLockManager()
	ecrFactory := func(_ context.Context, region, profile string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		if region != "us-east-1" || profile != "" {
			t.Fatalf("ECR factory received region=%q profile=%q", region, profile)
		}
		return ecr.NewClient(ecrAPI, processRunner), nil
	}
	ecsFactory := func(_ context.Context, region, profile string) (*deployecs.Client, error) {
		if region != "us-east-1" || profile != "" {
			t.Fatalf("ECS factory received region=%q profile=%q", region, profile)
		}
		return deployecs.NewClient(ecsAPI), nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{
			DockerRunner:     runner,
			ECRClientFactory: ecrFactory,
			ECSClientFactory: ecsFactory,
			DeploymentLockFactory: lockManager.Factory,
		},
	)
	cmd.SetArgs([]string{"--config", configPath, "deploy", "--tag", "release-001"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("deploy command error = %v; stderr=%s", err, stderr.String())
	}

	for _, expected := range []string{
		"Deployment completed successfully",
		publishTestRepositoryURI + "@" + publishTestDigest,
		deployTestNewTaskDefinition,
		"Tasks: 1/1 running",
	} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("deploy output %q does not contain %q", stdout.String(), expected)
		}
	}
	if ecsAPI.registerInput == nil || ecsAPI.updateInput == nil {
		t.Fatal("deploy command did not register a task definition and update the ECS service")
	}
	acquired, releases, factories, region, profile, table := lockManager.snapshot()
	if len(acquired) != 1 || acquired[0] != deploymentlock.ResourceKey("us-east-1", "sample-cluster", "sample-service") {
		t.Fatalf("deployment lock keys = %v", acquired)
	}
	if releases != 1 || factories != 1 || region != "us-east-1" || profile != "" || table != "devops-deployment-locks" {
		t.Fatalf("deployment lock factory/release state = releases:%d factories:%d region:%q profile:%q table:%q", releases, factories, region, profile, table)
	}
	if len(ecsAPI.registerInput.ContainerDefinitions) != 2 {
		t.Fatalf("registered container count = %d, want app and sidecar", len(ecsAPI.registerInput.ContainerDefinitions))
	}
	if got := *ecsAPI.registerInput.ContainerDefinitions[0].Image; got != publishTestRepositoryURI+"@"+publishTestDigest {
		t.Fatalf("registered application image = %q, want digest-pinned ECR image", got)
	}
	if got := *ecsAPI.registerInput.ContainerDefinitions[1].Image; got != "metrics:stable" {
		t.Fatalf("sidecar image was unexpectedly changed: %q", got)
	}
	store, err := deploymenthistory.New(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Action != "deploy" || records[0].TaskDefinition != deployTestNewTaskDefinition {
		t.Fatalf("deployment history records = %+v, want one successful deployment", records)
	}
}

func TestDeployNoOpIsRecordedWithoutCreatingAnotherTaskDefinitionRevision(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "deployments.jsonl")
	setHistoryFile(t, configPath, historyPath)

	store, err := deploymenthistory.New(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(deploymenthistory.Record{
		Environment: "default", Action: "deploy", Cluster: "sample-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:previous",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}

	currentImage := publishTestRepositoryURI + "@" + publishTestDigest
	ecrAPI := &publishTestAPI{tagExists: true}
	ecsAPI := &deployCommandECSAPI{
		currentTaskDefinition: deployTestNewTaskDefinition,
		currentImage:          currentImage,
	}
	lockManager := newTestDeploymentLockManager()
	ecrFactory := func(_ context.Context, _, _ string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		return ecr.NewClient(ecrAPI, processRunner), nil
	}
	ecsFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		return deployecs.NewClient(ecsAPI), nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: &dockerCommandRunner{}, ECRClientFactory: ecrFactory, ECSClientFactory: ecsFactory, DeploymentLockFactory: lockManager.Factory},
	)
	cmd.SetArgs([]string{"--config", configPath, "deploy", "--tag", "release-001"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("no-op deploy error = %v; stderr=%s", err, stderr.String())
	}
	if ecsAPI.registerInput != nil || ecsAPI.updateInput != nil {
		t.Fatal("no-op deployment must not register a task definition or update ECS")
	}
	acquired, releases, _, _, _, _ := lockManager.snapshot()
	if len(acquired) != 1 || releases != 1 {
		t.Fatalf("no-op deploy lock state: acquired=%v releases=%d", acquired, releases)
	}

	records, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("history contains %d records, want original transition and no-op event", len(records))
	}
	noOp := records[1]
	if !noOp.NoOp || !noOp.IsNoOp() ||
		noOp.PreviousTaskDefinition != deployTestNewTaskDefinition ||
		noOp.TaskDefinition != deployTestNewTaskDefinition {
		t.Fatalf("no-op deployment was not explicitly recorded: %+v", noOp)
	}
}

func TestDeployStopsBeforeECSWhenAnotherProcessHoldsTheLock(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "deployments.jsonl")
	setHistoryFile(t, configPath, historyPath)
	lockManager := newTestDeploymentLockManager()
	lockManager.acquireErr = deploymentlock.ErrHeld

	ecrFactory := func(_ context.Context, _ string, _ string, runner ecr.DockerRunner) (*ecr.Client, error) {
		return ecr.NewClient(&publishTestAPI{tagExists: true}, runner), nil
	}
	var ecsFactoryCalled bool
	ecsFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		ecsFactoryCalled = true
		return nil, errors.New("ECS factory must not be called when lock acquisition fails")
	}
	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{
			DockerRunner: &dockerCommandRunner{}, ECRClientFactory: ecrFactory,
			ECSClientFactory: ecsFactory, DeploymentLockFactory: lockManager.Factory,
		},
	)
	cmd.SetArgs([]string{"--config", configPath, "deploy", "--tag", "release-001"})
	err := cmd.Execute()
	if err == nil || !errors.Is(err, deploymentlock.ErrHeld) {
		t.Fatalf("deploy error = %v, want ErrHeld", err)
	}
	if ecsFactoryCalled {
		t.Fatal("ECS client must not be initialized after lock acquisition fails")
	}
	acquired, releases, _, _, _, _ := lockManager.snapshot()
	if len(acquired) != 1 || releases != 0 {
		t.Fatalf("lock state after failed acquisition: acquired=%v releases=%d", acquired, releases)
	}
	store, err := deploymenthistory.New(historyPath)
	if err != nil {
		t.Fatal(err)
	}
	records, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("history records = %+v, want no record when lock is held", records)
	}
}

func TestDeployCommandBlocksDirtyGitWhenConfigured(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	updated := string(data) + "\ndeployment:\n  require_clean_git: true\n"
	if err := os.WriteFile(configPath, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &dockerCommandRunner{gitRevision: " M README.md"}
	var ecrFactoryCalled bool
	ecrFactory := func(_ context.Context, _, _ string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		ecrFactoryCalled = true
		return ecr.NewClient(&publishTestAPI{tagExists: true}, processRunner), nil
	}
	ecsFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		t.Fatal("ECS factory should not be called for a dirty working tree")
		return nil, nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: runner, ECRClientFactory: ecrFactory, ECSClientFactory: ecsFactory, DeploymentLockFactory: newTestDeploymentLockManager().Factory},
	)
	cmd.SetArgs([]string{"--config", configPath, "deploy", "--tag", "release-001"})
	err = cmd.Execute()
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("deploy error = %v, want usage error for dirty working tree", err)
	}
	if ecrFactoryCalled {
		t.Fatal("ECR should not be contacted before the clean Git check passes")
	}
}
