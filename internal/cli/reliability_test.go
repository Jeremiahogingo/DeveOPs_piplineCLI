package cli

import (
	"bytes"
	"errors"
	"context"
	"fmt"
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

type reliabilityECSAPI struct {
	currentARN string
	taskDefs   map[string]ecstypes.TaskDefinition
	update     *ecsapi.UpdateServiceInput
}

func newReliabilityECSAPI(current string) *reliabilityECSAPI {
	return &reliabilityECSAPI{
		currentARN: current,
		taskDefs: map[string]ecstypes.TaskDefinition{
			deployTestTaskDefinition: {
				Family: publishString("sample-app"), Status: ecstypes.TaskDefinitionStatus("ACTIVE"),
				ContainerDefinitions: []ecstypes.ContainerDefinition{
					{Name: publishString("app"), Image: publishString("sample-app:old")},
				},
			},
			deployTestNewTaskDefinition: {
				Family: publishString("sample-app"), Status: ecstypes.TaskDefinitionStatus("ACTIVE"),
				ContainerDefinitions: []ecstypes.ContainerDefinition{
					{Name: publishString("app"), Image: publishString("sample-app:new")},
				},
			},
		},
	}
}

func (a *reliabilityECSAPI) DescribeServices(context.Context, *ecsapi.DescribeServicesInput, ...func(*ecsapi.Options)) (*ecsapi.DescribeServicesOutput, error) {
	active := "ACTIVE"
	primary := "PRIMARY"
	controller := ecstypes.DeploymentController{Type: ecstypes.DeploymentControllerType("ECS")}
	return &ecsapi.DescribeServicesOutput{Services: []ecstypes.Service{{
		Status: &active, TaskDefinition: &a.currentARN, DeploymentController: &controller,
		SchedulingStrategy: ecstypes.SchedulingStrategy("REPLICA"),
		DesiredCount:       1, RunningCount: 1,
		Deployments: []ecstypes.Deployment{{
			Status: &primary, TaskDefinition: &a.currentARN,
			DesiredCount: 1, RunningCount: 1,
			RolloutState: ecstypes.DeploymentRolloutState("COMPLETED"),
		}},
	}}}, nil
}

func (a *reliabilityECSAPI) DescribeTaskDefinition(_ context.Context, input *ecsapi.DescribeTaskDefinitionInput, _ ...func(*ecsapi.Options)) (*ecsapi.DescribeTaskDefinitionOutput, error) {
	task, ok := a.taskDefs[*input.TaskDefinition]
	if !ok {
		return &ecsapi.DescribeTaskDefinitionOutput{}, nil
	}
	return &ecsapi.DescribeTaskDefinitionOutput{TaskDefinition: &task}, nil
}

func (a *reliabilityECSAPI) RegisterTaskDefinition(context.Context, *ecsapi.RegisterTaskDefinitionInput, ...func(*ecsapi.Options)) (*ecsapi.RegisterTaskDefinitionOutput, error) {
	return nil, fmt.Errorf("RegisterTaskDefinition must not be called by rollback")
}

func (a *reliabilityECSAPI) UpdateService(_ context.Context, input *ecsapi.UpdateServiceInput, _ ...func(*ecsapi.Options)) (*ecsapi.UpdateServiceOutput, error) {
	a.update = input
	a.currentARN = *input.TaskDefinition
	return &ecsapi.UpdateServiceOutput{}, nil
}

func setHistoryFile(t *testing.T, configPath, historyPath string) {
	t.Helper()
	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte(fmt.Sprintf("\ndeployment:\n  history_file: %q\n", historyPath))...)
	if err := os.WriteFile(configPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendProductionEnvironment(t *testing.T, configPath string) {
	t.Helper()
	file, err := os.OpenFile(configPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := file.WriteString("  production:\n    ecs:\n      cluster: production-cluster\n")
	closeErr := file.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}

func TestDeployDryRunDoesNotMutateECSOrCreateHistory(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	runner := &dockerCommandRunner{}
	lockManager := newTestDeploymentLockManager()
	ecrAPI := &publishTestAPI{tagExists: true}
	ecsAPI := &deployCommandECSAPI{}
	ecrFactory := func(_ context.Context, _, _ string, processRunner ecr.DockerRunner) (*ecr.Client, error) {
		return ecr.NewClient(ecrAPI, processRunner), nil
	}
	ecsFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		client := deployecs.NewClient(ecsAPI)
		return client, nil
	}

	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{DockerRunner: runner, ECRClientFactory: ecrFactory, ECSClientFactory: ecsFactory, DeploymentLockFactory: lockManager.Factory},
	)
	cmd.SetArgs([]string{"--config", configPath, "deploy", "--env", "staging", "--tag", "release-001", "--dry-run"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("dry-run error = %v; stderr=%s", err, stderr.String())
	}
	for _, expected := range []string{"Deployment plan (dry run)", "Change required: yes", "No ECS task definition was registered"} {
		if !strings.Contains(stdout.String(), expected) {
			t.Errorf("dry-run output %q does not contain %q", stdout.String(), expected)
		}
	}
	if ecsAPI.registerInput != nil || ecsAPI.updateInput != nil {
		t.Fatal("dry-run must not register a task definition or update ECS")
	}
	if _, err := os.Stat(historyPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run history file stat error = %v; file should not be created", err)
	}
	acquired, releases, factories, _, _, _ := lockManager.snapshot()
	if len(acquired) != 0 || releases != 0 || factories != 0 {
		t.Fatalf("dry-run must not initialize or acquire a deployment lock: acquired=%v releases=%d factories=%d", acquired, releases, factories)
	}
}

func TestProductionDeployRequiresConfirmationBeforeAWSCalls(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	appendProductionEnvironment(t, configPath)
	runner := &dockerCommandRunner{}
	var ecrCalled bool
	ecrFactory := func(context.Context, string, string, ecr.DockerRunner) (*ecr.Client, error) {
		ecrCalled = true
		return nil, fmt.Errorf("unexpected ECR call")
	}
	var ecsCalled bool
	ecsFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		ecsCalled = true
		return nil, fmt.Errorf("unexpected ECS call")
	}
	_, err := executeReliabilityCommand(t, runner, ecrFactory, ecsFactory, "--config", configPath, "deploy", "--env", "production", "--tag", "release-001")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("deploy error = %v, want production confirmation usage error", err)
	}
	if ecrCalled || ecsCalled {
		t.Fatal("production confirmation must be checked before AWS clients are initialized")
	}
}

func TestHistoryListsOnlySelectedEnvironmentAndService(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:old",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(deploymenthistory.Record{
		Environment: "production", Action: "deploy", Cluster: "production-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:prod",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	output, err := executeReliabilityCommand(t, &dockerCommandRunner{}, nil, nil, "--config", configPath, "history", "--env", "staging")
	if err != nil {
		t.Fatalf("history error = %v", err)
	}
	if !strings.Contains(output, "staging") || !strings.Contains(output, deployTestNewTaskDefinition) {
		t.Fatalf("history output missing staging record: %q", output)
	}
	if strings.Contains(output, "production") {
		t.Fatalf("history output leaked another environment: %q", output)
	}
}

func TestRollbackRestoresLatestPreviousRevisionAndRecordsOperation(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	api := newReliabilityECSAPI(deployTestNewTaskDefinition)
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		client := deployecs.NewClient(api)
		return client, nil
	}

	output, err := executeReliabilityCommand(t, &dockerCommandRunner{}, nil, factory, "--config", configPath, "rollback", "--env", "staging")
	if err != nil {
		t.Fatalf("rollback error = %v", err)
	}
	if api.update == nil || api.update.TaskDefinition == nil || *api.update.TaskDefinition != deployTestTaskDefinition {
		t.Fatalf("rollback UpdateService input = %#v, want previous task definition", api.update)
	}
	if !strings.Contains(output, "Rollback completed successfully") || !strings.Contains(output, deployTestTaskDefinition) {
		t.Fatalf("rollback output = %q", output)
	}
	records, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[1].Action != "rollback" ||
		records[1].PreviousTaskDefinition != deployTestNewTaskDefinition ||
		records[1].TaskDefinition != deployTestTaskDefinition {
		t.Fatalf("rollback history record = %+v", records)
	}
}

func TestRollbackSkipsNoOpDeployWhenChoosingDefaultTarget(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)

	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestNewTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
		NoOp: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	api := newReliabilityECSAPI(deployTestNewTaskDefinition)
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		return deployecs.NewClient(api), nil
	}
	_, err = executeReliabilityCommand(t, &dockerCommandRunner{}, nil, factory,
		"--config", configPath, "rollback", "--env", "staging")
	if err != nil {
		t.Fatalf("rollback error = %v", err)
	}
	if api.update == nil || api.update.TaskDefinition == nil || *api.update.TaskDefinition != deployTestTaskDefinition {
		t.Fatalf("rollback target = %#v, want last meaningful predecessor %q", api.update, deployTestTaskDefinition)
	}
}

func TestNoOpRollbackDoesNotReplaceNextDefaultRollbackTarget(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Explicitly selecting the already-active revision succeeds as a no-op.
	firstAPI := newReliabilityECSAPI(deployTestNewTaskDefinition)
	firstFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		return deployecs.NewClient(firstAPI), nil
	}
	_, err = executeReliabilityCommand(t, &dockerCommandRunner{}, nil, firstFactory,
		"--config", configPath, "rollback", "--env", "staging", "--to", deployTestNewTaskDefinition)
	if err != nil {
		t.Fatalf("idempotent rollback error = %v", err)
	}
	if firstAPI.update != nil {
		t.Fatal("rollback to the already-active task definition must not update ECS")
	}

	records, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || !records[1].NoOp || !records[1].IsNoOp() {
		t.Fatalf("idempotent rollback was not recorded as a no-op: %+v", records)
	}

	// The following default rollback must still use the predecessor from the
	// original transition, while its stale-state guard uses the latest event.
	secondAPI := newReliabilityECSAPI(deployTestNewTaskDefinition)
	secondFactory := func(context.Context, string, string) (*deployecs.Client, error) {
		return deployecs.NewClient(secondAPI), nil
	}
	_, err = executeReliabilityCommand(t, &dockerCommandRunner{}, nil, secondFactory,
		"--config", configPath, "rollback", "--env", "staging")
	if err != nil {
		t.Fatalf("default rollback after no-op rollback error = %v", err)
	}
	if secondAPI.update == nil || secondAPI.update.TaskDefinition == nil || *secondAPI.update.TaskDefinition != deployTestTaskDefinition {
		t.Fatalf("default rollback target = %#v, want %q", secondAPI.update, deployTestTaskDefinition)
	}
}

func TestHistoryMarksNoOpOperationsInOutput(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:same",
		PreviousTaskDefinition: deployTestNewTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
		NoOp: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	output, err := executeReliabilityCommand(t, &dockerCommandRunner{}, nil, nil,
		"--config", configPath, "history", "--env", "staging")
	if err != nil {
		t.Fatalf("history error = %v", err)
	}
	if !strings.Contains(output, "deploy (no-op)") {
		t.Fatalf("history output does not identify no-op event: %q", output)
	}
}

func TestRollbackRejectsTargetNotPresentInHistory(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	var ecsCalled bool
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		ecsCalled = true
		return nil, fmt.Errorf("unexpected ECS call")
	}
	_, err = executeReliabilityCommand(t, &dockerCommandRunner{}, nil, factory,
		"--config", configPath, "rollback", "--env", "staging", "--to", "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:99")
	if err == nil || !strings.Contains(err.Error(), "not present in deployment history") {
		t.Fatalf("rollback error = %v, want history-scoped target error", err)
	}
	if ecsCalled {
		t.Fatal("ECS must not be called for an unrecorded rollback target")
	}
}

func TestProductionRollbackRequiresConfirmationBeforeECS(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	appendProductionEnvironment(t, configPath)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "production", Action: "deploy", Cluster: "production-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	var ecsCalled bool
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		ecsCalled = true
		return nil, fmt.Errorf("unexpected ECS call")
	}
	_, err = executeReliabilityCommand(t, &dockerCommandRunner{}, nil, factory,
		"--config", configPath, "rollback", "--env", "production")
	if err == nil || ExitCode(err) != ExitCodeUsage {
		t.Fatalf("rollback error = %v, want production confirmation usage error", err)
	}
	if ecsCalled {
		t.Fatal("production confirmation must be checked before ECS client initialization")
	}
}

func executeReliabilityCommand(t *testing.T, runner *dockerCommandRunner, ecrFactory ECRClientFactory, ecsFactory ECSClientFactory, args ...string) (string, error) {
	return executeReliabilityCommandWithLockManager(t, runner, ecrFactory, ecsFactory, newTestDeploymentLockManager(), args...)
}

func executeReliabilityCommandWithLockManager(t *testing.T, runner *dockerCommandRunner, ecrFactory ECRClientFactory, ecsFactory ECSClientFactory, lockManager *testDeploymentLockManager, args ...string) (string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := NewRootCmdWithDependencies(
		Streams{Out: &stdout, Err: &stderr},
		Dependencies{
			DockerRunner: runner, ECRClientFactory: ecrFactory,
			ECSClientFactory: ecsFactory, DeploymentLockFactory: lockManager.Factory,
		},
	)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return stdout.String(), err
}

func TestRollbackStopsWhenAnotherProcessHoldsTheLock(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	lockManager := newTestDeploymentLockManager()
	lockManager.acquireErr = deploymentlock.ErrHeld
	var ecsCalled bool
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		ecsCalled = true
		return nil, fmt.Errorf("ECS must not be initialized while another deployment owns the lock")
	}

	_, err = executeReliabilityCommandWithLockManager(
		t, &dockerCommandRunner{}, nil, factory, lockManager,
		"--config", configPath, "rollback", "--env", "staging",
	)
	if err == nil || !errors.Is(err, deploymentlock.ErrHeld) {
		t.Fatalf("rollback error = %v, want ErrHeld", err)
	}
	if ecsCalled {
		t.Fatal("rollback must not initialize ECS when lock acquisition fails")
	}
	acquired, releases, _, _, _, _ := lockManager.snapshot()
	if len(acquired) != 1 || releases != 0 {
		t.Fatalf("lock state after rejected rollback: acquired=%v releases=%d", acquired, releases)
	}
}

func TestRollbackAcquiresAndReleasesTheSharedServiceLock(t *testing.T) {
	configPath, _ := createDockerCLIConfig(t)
	historyPath := filepath.Join(t.TempDir(), "history.jsonl")
	setHistoryFile(t, configPath, historyPath)
	store, _ := deploymenthistory.New(historyPath)
	_, err := store.Append(deploymenthistory.Record{
		Environment: "staging", Action: "deploy", Cluster: "staging-cluster", Service: "sample-service",
		Container: "app", Image: "sample-app@sha256:new",
		PreviousTaskDefinition: deployTestTaskDefinition, TaskDefinition: deployTestNewTaskDefinition,
	})
	if err != nil {
		t.Fatal(err)
	}
	lockManager := newTestDeploymentLockManager()
	api := newReliabilityECSAPI(deployTestNewTaskDefinition)
	factory := func(context.Context, string, string) (*deployecs.Client, error) {
		return deployecs.NewClient(api), nil
	}

	_, err = executeReliabilityCommandWithLockManager(
		t, &dockerCommandRunner{}, nil, factory, lockManager,
		"--config", configPath, "rollback", "--env", "staging",
	)
	if err != nil {
		t.Fatalf("rollback error = %v", err)
	}
	acquired, releases, factories, region, profile, table := lockManager.snapshot()
	if len(acquired) != 1 || acquired[0] != deploymentlock.ResourceKey("us-east-1", "staging-cluster", "sample-service") {
		t.Fatalf("rollback acquired unexpected lock keys: %v", acquired)
	}
	if releases != 1 || factories != 1 || region != "us-east-1" || profile != "" || table != "devops-deployment-locks" {
		t.Fatalf("rollback lock lifecycle = releases:%d factories:%d region:%q profile:%q table:%q", releases, factories, region, profile, table)
	}
}
