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

func TestDeployRejectsInProgressServiceBeforeRegistering(t *testing.T) {
	api := newFakeECSAPI()
	api.service.PendingCount = 1
	api.service.RunningCount = 1
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "not stable") {
		t.Fatalf("Deploy() error = %v, want in-progress service rejection", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("an in-progress service must not be mutated")
	}
}

func TestDeployRejectsServiceRevisionChangedBeforeRegistration(t *testing.T) {
	api := newFakeECSAPI()
	api.changeToTaskDefinitionAtCall = 2
	api.changeToTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:3"
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "changed during deployment") {
		t.Fatalf("Deploy() error = %v, want stale pre-registration rejection", err)
	}
	if api.registerInput != nil || api.updateInput != nil {
		t.Fatal("a changed service revision must be rejected before task registration")
	}
}

func TestDeployRejectsServiceRevisionChangedAfterRegistration(t *testing.T) {
	api := newFakeECSAPI()
	api.changeToTaskDefinitionAtCall = 3
	api.changeToTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:3"
	client := NewClient(api)

	_, err := client.Deploy(context.Background(), DeployOptions{
		Cluster: testCluster, Service: testService, Container: testContainer, Image: testImage,
	})
	if err == nil || !strings.Contains(err.Error(), "changed during deployment") {
		t.Fatalf("Deploy() error = %v, want stale pre-update rejection", err)
	}
	if api.registerInput == nil {
		t.Fatal("test did not reach task-definition registration")
	}
	if api.updateInput != nil {
		t.Fatal("service changed after registration; UpdateService must be skipped")
	}
}

func TestRollbackRejectsServiceRevisionChangedBeforeUpdate(t *testing.T) {
	api := newFakeECSAPI()
	api.changeToTaskDefinitionAtCall = 2
	api.changeToTaskDefinition = "arn:aws:ecs:us-east-1:123456789012:task-definition/sample-app:3"
	client := NewClient(api)

	_, err := client.Rollback(context.Background(), RollbackOptions{
		Cluster: testCluster, Service: testService, Container: testContainer,
		TaskDefinition: newTaskDefinition, ExpectedCurrentTaskDefinition: oldTaskDefinition,
	})
	if err == nil || !strings.Contains(err.Error(), "changed during deployment") {
		t.Fatalf("Rollback() error = %v, want stale pre-update rejection", err)
	}
	if api.updateInput != nil {
		t.Fatal("rollback must not overwrite a service changed by another actor")
	}
}
