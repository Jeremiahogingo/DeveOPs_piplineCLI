package ecs

import (
	"context"
	"strings"
	"testing"
	"time"

	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

func TestPlanInspectsWithoutMutatingECS(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)

	plan, err := client.Plan(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if !plan.ChangeRequired || plan.CurrentImage != "sample-app:old" || plan.Image != testImage {
		t.Fatalf("unexpected deployment plan: %+v", plan)
	}
	if plan.CurrentTaskDefinition != oldTaskDefinition {
		t.Fatalf("current task definition = %q, want %q", plan.CurrentTaskDefinition, oldTaskDefinition)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("Plan() must not register a task definition or update the service")
	}
}

func TestPlanMarksSameDigestAsNoOp(t *testing.T) {
	api := newFakeECSAPI()
	api.taskDefinition.ContainerDefinitions[0].Image = stringPointer(testImage)
	client := NewClient(api)

	plan, err := client.Plan(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err != nil {
		t.Fatalf("Plan() error = %v", err)
	}
	if plan.ChangeRequired {
		t.Fatalf("ChangeRequired = true for the image already deployed: %+v", plan)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("no-op planning must not mutate ECS")
	}
}

func TestRollbackRestoresExistingTaskDefinitionWithoutRegistering(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)
	client.pollInterval = time.Millisecond

	result, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: oldTaskDefinition,
	})
	if err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}
	if result.PreviousTaskDefinition != oldTaskDefinition || result.TaskDefinition != newTaskDefinition {
		t.Fatalf("unexpected rollback result: %+v", result)
	}
	if api.registerInput != nil {
		t.Fatal("rollback must reuse an existing revision, not register a task definition")
	}
	if api.updateInput == nil || value(api.updateInput.TaskDefinition) != newTaskDefinition {
		t.Fatalf("UpdateService task definition = %#v, want %q", api.updateInput, newTaskDefinition)
	}
}

func TestRollbackRejectsServiceChangedAfterHistorySelection(t *testing.T) {
	api := newFakeECSAPI()
	client := NewClient(api)

	_, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: newTaskDefinition,
	})
	if err == nil || !strings.Contains(err.Error(), "changed since the rollback target was selected") {
		t.Fatalf("Rollback() error = %v, want stale-history protection error", err)
	}
	if api.updateInput != nil {
		t.Fatal("rollback must not update a service whose current revision differs from history")
	}
}

func TestRollbackRejectsInactiveRevision(t *testing.T) {
	api := newFakeECSAPI()
	api.taskDefinition.Status = ecstypes.TaskDefinitionStatus("INACTIVE")
	client := NewClient(api)

	_, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: oldTaskDefinition,
	})
	if err == nil || !strings.Contains(err.Error(), "only ACTIVE revisions") {
		t.Fatalf("Rollback() error = %v, want inactive revision error", err)
	}
	if api.updateInput != nil {
		t.Fatal("inactive revision must not be applied to service")
	}
}

func TestRollbackIsIdempotentWhenTargetAlreadyActive(t *testing.T) {
	api := newFakeECSAPI()
	api.service.TaskDefinition = stringPointer(newTaskDefinition)
	api.service.Deployments[0].TaskDefinition = stringPointer(newTaskDefinition)
	client := NewClient(api)
	client.pollInterval = time.Millisecond

	result, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: newTaskDefinition,
	})
	if err != nil {
		t.Fatalf("Rollback() error = %v", err)
	}
	if result.TaskDefinition != newTaskDefinition {
		t.Fatalf("TaskDefinition = %q, want %q", result.TaskDefinition, newTaskDefinition)
	}
	if api.updateInput != nil || api.registerInput != nil {
		t.Fatal("rollback to the already active task definition must be a no-op")
	}
}

func TestPlanRejectsServiceWhileAnotherDeploymentIsActive(t *testing.T) {
	api := newFakeECSAPI()
	api.service.Deployments[0].RolloutState = ecstypes.DeploymentRolloutState("IN_PROGRESS")
	client := NewClient(api)

	_, err := client.Plan(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "already has a deployment in progress") {
		t.Fatalf("Plan() error = %v, want active-deployment rejection", err)
	}
}

func TestRollbackRechecksServiceAfterLoadingTargetRevision(t *testing.T) {
	api := newFakeECSAPI()
	api.changeTaskDefinitionOnCall = 2
	api.externallyChangedTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:99"
	client := NewClient(api)

	_, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: oldTaskDefinition,
	})
	if err == nil || !strings.Contains(err.Error(), "refuse to update ECS service with a stale rollback plan") {
		t.Fatalf("Rollback() error = %v, want stale pre-update rejection", err)
	}
	if api.updateInput != nil {
		t.Fatal("rollback must not overwrite a service changed while its target was being inspected")
	}
}
