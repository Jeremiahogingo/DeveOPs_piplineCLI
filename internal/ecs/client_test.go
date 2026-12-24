package ecs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	ecsapi "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

const (
	testCluster       = "sample-cluster"
	testService       = "sample-service"
	testContainer     = "app"
	testImage         = "123456789012.dkr.ecr.us-east-1.amazonaws.com/sample-app@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	oldTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:1"
	newTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:2"
)

type fakeECSAPI struct {
	serviceCalls   int
	service        ecstypes.Service
	taskDefinition ecstypes.TaskDefinition
	tags           []ecstypes.Tag
	registerInput  *ecsapi.RegisterTaskDefinitionInput
	updateInput    *ecsapi.UpdateServiceInput
	updatedARN     string
	failRollout    bool
	keepPending    bool
	changeTaskDefinitionOnCall int
	externallyChangedTaskDefinition string
}

func newFakeECSAPI() *fakeECSAPI {
	active := "ACTIVE"
	primary := "PRIMARY"
	old := oldTaskDefinition
	controller := ecstypes.DeploymentController{Type: ecstypes.DeploymentControllerType("ECS")}
	return &fakeECSAPI{
		service: ecstypes.Service{
			Status:               &active,
			TaskDefinition:       &old,
			DeploymentController: &controller,
			SchedulingStrategy:   ecstypes.SchedulingStrategy("REPLICA"),
			DesiredCount:         2,
			RunningCount:         2,
			Deployments: []ecstypes.Deployment{{
				Status:         &primary,
				TaskDefinition: &old,
				DesiredCount:   2,
				RunningCount:   2,
				RolloutState:   ecstypes.DeploymentRolloutState("COMPLETED"),
			}},
		},
		taskDefinition: ecstypes.TaskDefinition{
			Family:                  stringPointer("sample-app"),
			Status:                  ecstypes.TaskDefinitionStatus("ACTIVE"),
			Cpu:                     stringPointer("512"),
			Memory:                  stringPointer("1024"),
			NetworkMode:             ecstypes.NetworkMode("awsvpc"),
			TaskRoleArn:             stringPointer("arn:aws:iam::123456789012:role/app-task"),
			ExecutionRoleArn:        stringPointer("arn:aws:iam::123456789012:role/app-execution"),
			RequiresCompatibilities: []ecstypes.Compatibility{ecstypes.Compatibility("FARGATE")},
			ContainerDefinitions: []ecstypes.ContainerDefinition{
				{Name: stringPointer("app"), Image: stringPointer("sample-app:old"), Essential: boolPointer(true)},
				{Name: stringPointer("sidecar"), Image: stringPointer("logging-agent:stable"), Essential: boolPointer(false)},
			},
			Volumes: []ecstypes.Volume{{Name: stringPointer("shared-data")}},
		},
		tags: []ecstypes.Tag{{Key: stringPointer("owner"), Value: stringPointer("platform")}},
	}
}

func (f *fakeECSAPI) DescribeServices(_ context.Context, _ *ecsapi.DescribeServicesInput, _ ...func(*ecsapi.Options)) (*ecsapi.DescribeServicesOutput, error) {
	f.serviceCalls++
	service := f.service
	if f.updatedARN != "" && f.serviceCalls > 1 {
		primary := "PRIMARY"
		service.TaskDefinition = &f.updatedARN
		service.Deployments = []ecstypes.Deployment{{
			Status:         &primary,
			TaskDefinition: &f.updatedARN,
			DesiredCount:   2,
			RunningCount:   2,
			RolloutState:   ecstypes.DeploymentRolloutState("COMPLETED"),
		}}
		if f.failRollout {
			service.Deployments[0].RolloutState = ecstypes.DeploymentRolloutState("FAILED")
			service.Deployments[0].RolloutStateReason = stringPointer("circuit breaker detected unhealthy tasks")
		}
		if f.keepPending {
			service.PendingCount = 1
			service.RunningCount = 1
		}
	}
	if f.changeTaskDefinitionOnCall == f.serviceCalls && f.externallyChangedTaskDefinition != "" {
		service.TaskDefinition = stringPointer(f.externallyChangedTaskDefinition)
		if len(service.Deployments) > 0 {
			service.Deployments[0].TaskDefinition = stringPointer(f.externallyChangedTaskDefinition)
		}
	}
	return &ecsapi.DescribeServicesOutput{Services: []ecstypes.Service{service}}, nil
}

func (f *fakeECSAPI) DescribeTaskDefinition(_ context.Context, _ *ecsapi.DescribeTaskDefinitionInput, _ ...func(*ecsapi.Options)) (*ecsapi.DescribeTaskDefinitionOutput, error) {
	taskDefinition := f.taskDefinition
	return &ecsapi.DescribeTaskDefinitionOutput{
		TaskDefinition: &taskDefinition,
		Tags:           append([]ecstypes.Tag(nil), f.tags...),
	}, nil
}

func (f *fakeECSAPI) RegisterTaskDefinition(_ context.Context, input *ecsapi.RegisterTaskDefinitionInput, _ ...func(*ecsapi.Options)) (*ecsapi.RegisterTaskDefinitionOutput, error) {
	f.registerInput = input
	taskDefinition := ecstypes.TaskDefinition{TaskDefinitionArn: stringPointer(newTaskDefinition)}
	return &ecsapi.RegisterTaskDefinitionOutput{TaskDefinition: &taskDefinition}, nil
}

func (f *fakeECSAPI) UpdateService(_ context.Context, input *ecsapi.UpdateServiceInput, _ ...func(*ecsapi.Options)) (*ecsapi.UpdateServiceOutput, error) {
	f.updateInput = input
	if input.TaskDefinition != nil {
		f.updatedARN = *input.TaskDefinition
	}
	service := f.service
	service.TaskDefinition = input.TaskDefinition
	return &ecsapi.UpdateServiceOutput{Service: &service}, nil
}

func TestDeployRegistersRevisionPreservingExistingTaskSettings(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)
	client.pollInterval = time.Millisecond

	result, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	if result.PreviousTaskDefinition != oldTaskDefinition || result.TaskDefinition != newTaskDefinition {
		t.Fatalf("unexpected task definition references: %#v", result)
	}
	if result.DesiredCount != 2 || result.RunningCount != 2 {
		t.Fatalf("result counts = desired %d, running %d, want 2/2", result.DesiredCount, result.RunningCount)
	}
	if api.registerInput == nil {
		t.Fatal("RegisterTaskDefinition was not called")
	}
	if got := *api.registerInput.Family; got != "sample-app" {
		t.Fatalf("registered family = %q", got)
	}
	if got := *api.registerInput.Cpu; got != "512" {
		t.Fatalf("registered CPU = %q", got)
	}
	if got := *api.registerInput.Memory; got != "1024" {
		t.Fatalf("registered memory = %q", got)
	}
	if got := *api.registerInput.TaskRoleArn; got != "arn:aws:iam::123456789012:role/app-task" {
		t.Fatalf("registered task role = %q", got)
	}
	if len(api.registerInput.Volumes) != 1 || value(api.registerInput.Volumes[0].Name) != "shared-data" {
		t.Fatalf("registered volumes were not preserved: %#v", api.registerInput.Volumes)
	}
	if len(api.registerInput.Tags) != 1 || value(api.registerInput.Tags[0].Key) != "owner" {
		t.Fatalf("task definition tags were not preserved: %#v", api.registerInput.Tags)
	}
	containers := api.registerInput.ContainerDefinitions
	if len(containers) != 2 {
		t.Fatalf("registered container count = %d, want both app and sidecar", len(containers))
	}
	if value(containers[0].Image) != testImage {
		t.Fatalf("application image = %q, want digest-pinned reference", value(containers[0].Image))
	}
	if value(containers[1].Image) != "logging-agent:stable" {
		t.Fatalf("sidecar image changed unexpectedly: %q", value(containers[1].Image))
	}
	if api.updateInput == nil || value(api.updateInput.TaskDefinition) != newTaskDefinition {
		t.Fatalf("UpdateService did not receive the new task definition: %#v", api.updateInput)
	}
}

func TestDeployRejectsTagOnlyImageBeforeCallingAWS(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		Image: "123456789012.dkr.ecr.us-east-1.amazonaws.com/sample-app:release-42",
	})
	if err == nil || !strings.Contains(err.Error(), "digest-pinned") {
		t.Fatalf("Deploy() error = %v, want digest-pinned image error", err)
	}
	if api.serviceCalls != 0 {
		t.Fatalf("AWS was called %d times for a tag-only image", api.serviceCalls)
	}
}

func TestDeployRejectsUnsupportedDeploymentController(t *testing.T) {
	api := newFakeECSAPI()
	api.service.DeploymentController = &ecstypes.DeploymentController{Type: ecstypes.DeploymentControllerType("CODE_DEPLOY")}
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "ECS deployment controller only") {
		t.Fatalf("Deploy() error = %v, want unsupported controller error", err)
	}
	if api.registerInput != nil {
		t.Fatal("task definition should not be registered for unsupported controller")
	}
}

func TestDeployRejectsMissingContainerWithoutRegistering(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: "missing", Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "container") {
		t.Fatalf("Deploy() error = %v, want missing container error", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("task definition or service update should not occur when the target container is missing")
	}
}

func TestDeployReturnsFailedRolloutReason(t *testing.T) {
	api := newFakeECSAPI()
	api.failRollout = true
	client := NewClient(api)
	client.pollInterval = time.Millisecond

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "circuit breaker detected unhealthy tasks") {
		t.Fatalf("Deploy() error = %v, want ECS rollout failure reason", err)
	}
}

func TestDeployHonorsWaitContextDeadline(t *testing.T) {
	api := newFakeECSAPI()
	api.keepPending = true
	client := NewClient(api)
	client.pollInterval = time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	_, err := client.Deploy(ctx, DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Deploy() error = %v, want context deadline exceeded", err)
	}
}

func stringPointer(value string) *string { return &value }
func boolPointer(value bool) *bool       { return &value }

func TestDeployDoesNotRegisterDuplicateTaskDefinitionForSameImage(t *testing.T) {
	api := newFakeECSAPI()
	api.taskDefinition.ContainerDefinitions[0].Image = stringPointer(testImage)
	client := NewClient(api)
	client.pollInterval = time.Millisecond

	result, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err != nil {
		t.Fatalf("Deploy() error = %v", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("same image digest should not create a duplicate task-definition revision or service deployment")
	}
	if result.TaskDefinition != oldTaskDefinition {
		t.Fatalf("TaskDefinition = %q, want existing revision %q", result.TaskDefinition, oldTaskDefinition)
	}
	if result.DesiredCount != 2 || result.RunningCount != 2 {
		t.Fatalf("result counts = desired %d, running %d, want 2/2", result.DesiredCount, result.RunningCount)
	}
}

func TestDeployRejectsServiceWithActiveDeploymentBeforeRegistering(t *testing.T) {
	api := newFakeECSAPI()
	api.service.Deployments[0].RolloutState = ecstypes.DeploymentRolloutState("IN_PROGRESS")
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "already has a deployment in progress") {
		t.Fatalf("Deploy() error = %v, want active-deployment rejection", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("active ECS deployment must prevent task-definition registration and service update")
	}
}

func TestDeployRejectsMultipleDeploymentRecordsBeforeRegistering(t *testing.T) {
	api := newFakeECSAPI()
	api.service.Deployments = append(api.service.Deployments, api.service.Deployments[0])
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "has 2 deployment records") {
		t.Fatalf("Deploy() error = %v, want multiple-deployment rejection", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("overlapping ECS deployments must prevent all mutations")
	}
}

func TestDeployRechecksServiceBeforeRegisteringTaskDefinition(t *testing.T) {
	api := newFakeECSAPI()
	api.changeTaskDefinitionOnCall = 2
	api.externallyChangedTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:99"
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "refuse to register a task definition for a stale ECS service") {
		t.Fatalf("Deploy() error = %v, want stale pre-registration rejection", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("stale service state must be rejected before registering or updating ECS")
	}
}

func TestDeployRechecksServiceAfterRegistrationBeforeUpdating(t *testing.T) {
	api := newFakeECSAPI()
	api.changeTaskDefinitionOnCall = 3
	api.externallyChangedTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:99"
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "refuse to update a stale ECS service") {
		t.Fatalf("Deploy() error = %v, want stale pre-update rejection", err)
	}
	if api.registerInput == nil {
		t.Fatal("task definition should have been registered before the final stale-state check")
	}
	if api.updateInput != nil {
		t.Fatal("stale service state must prevent UpdateService")
	}
}
