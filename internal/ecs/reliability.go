package ecs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	ecsapi "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

// DeploymentPlan is a read-only preview of an ECS deployment.
type DeploymentPlan struct {
	Cluster               string
	Service               string
	Container             string
	Image                 string
	CurrentImage          string
	CurrentTaskDefinition string
	DesiredCount          int32
	RunningCount          int32
	PendingCount          int32
	ChangeRequired        bool
}

// Plan inspects the service and task definition without registering a revision
// or updating the ECS service. It performs Describe calls only.
func (c *Client) Plan(ctx context.Context, options DeployOptions) (DeploymentPlan, error) {
	if c == nil || c.api == nil {
		return DeploymentPlan{}, errors.New("ECS API client is not initialized")
	}
	if ctx == nil {
		return DeploymentPlan{}, errors.New("ECS deployment context must not be nil")
	}
	if strings.TrimSpace(options.Cluster) == "" || strings.TrimSpace(options.Service) == "" || strings.TrimSpace(options.Container) == "" {
		return DeploymentPlan{}, errors.New("ECS cluster, service, and container are required")
	}
	if !digestImagePattern.MatchString(options.Image) {
		return DeploymentPlan{}, fmt.Errorf("image %q is not digest-pinned; deploy an ECR reference ending in @sha256:<64 hexadecimal characters>", options.Image)
	}

	service, _, currentImage, err := c.inspectDeployment(ctx, options.Cluster, options.Service, options.Container)
	if err != nil {
		return DeploymentPlan{}, err
	}
	return DeploymentPlan{
		Cluster: options.Cluster, Service: options.Service, Container: options.Container,
		Image: options.Image, CurrentImage: currentImage,
		CurrentTaskDefinition: value(service.TaskDefinition),
		DesiredCount:          service.DesiredCount, RunningCount: service.RunningCount,
		PendingCount: service.PendingCount, ChangeRequired: currentImage != options.Image,
	}, nil
}

// RollbackOptions identifies a previously recorded task-definition revision.
// ExpectedCurrentTaskDefinition prevents the command from overwriting a newer
// deployment that was not the source of the rollback decision.
type RollbackOptions struct {
	Cluster                       string
	Service                       string
	Container                     string
	TaskDefinition                string
	ExpectedCurrentTaskDefinition string
}

// RollbackResult describes the stable service after a rollback.
type RollbackResult struct {
	Cluster                string
	Service                string
	Container              string
	Image                  string
	PreviousTaskDefinition string
	TaskDefinition         string
	DesiredCount           int32
	RunningCount           int32
}

// Rollback updates the service to an existing active task-definition revision.
// It never registers a new revision or changes the task definition itself.
func (c *Client) Rollback(ctx context.Context, options RollbackOptions) (RollbackResult, error) {
	if c == nil || c.api == nil {
		return RollbackResult{}, errors.New("ECS API client is not initialized")
	}
	if ctx == nil {
		return RollbackResult{}, errors.New("ECS rollback context must not be nil")
	}
	if strings.TrimSpace(options.Cluster) == "" || strings.TrimSpace(options.Service) == "" || strings.TrimSpace(options.Container) == "" || strings.TrimSpace(options.TaskDefinition) == "" {
		return RollbackResult{}, errors.New("ECS cluster, service, container, and rollback task definition are required")
	}

	service, err := c.describeService(ctx, options.Cluster, options.Service)
	if err != nil {
		return RollbackResult{}, err
	}
	if err := validateMutableService(service, options.Service); err != nil {
		return RollbackResult{}, err
	}
	if err := validateStableService(service, options.Service); err != nil {
		return RollbackResult{}, err
	}
	currentTaskDefinition := value(service.TaskDefinition)
	if options.ExpectedCurrentTaskDefinition != "" && currentTaskDefinition != options.ExpectedCurrentTaskDefinition {
		return RollbackResult{}, fmt.Errorf(
			"ECS service %q changed since the rollback target was selected: current task definition is %q, expected %q; inspect deployment history before retrying",
			options.Service, currentTaskDefinition, options.ExpectedCurrentTaskDefinition,
		)
	}

	currentOutput, err := c.api.DescribeTaskDefinition(ctx, &ecsapi.DescribeTaskDefinitionInput{TaskDefinition: &currentTaskDefinition})
	if err != nil {
		return RollbackResult{}, fmt.Errorf("describe current ECS task definition %q: %w", currentTaskDefinition, err)
	}
	if currentOutput == nil || currentOutput.TaskDefinition == nil {
		return RollbackResult{}, fmt.Errorf("ECS did not return current task definition %q", currentTaskDefinition)
	}
	targetOutput, err := c.api.DescribeTaskDefinition(ctx, &ecsapi.DescribeTaskDefinitionInput{TaskDefinition: &options.TaskDefinition})
	if err != nil {
		return RollbackResult{}, fmt.Errorf("describe rollback task definition %q: %w", options.TaskDefinition, err)
	}
	if targetOutput == nil || targetOutput.TaskDefinition == nil {
		return RollbackResult{}, fmt.Errorf("ECS did not return rollback task definition %q", options.TaskDefinition)
	}
	target := targetOutput.TaskDefinition
	if string(target.Status) != "ACTIVE" {
		return RollbackResult{}, fmt.Errorf("rollback task definition %q has status %q; only ACTIVE revisions can be restored", options.TaskDefinition, target.Status)
	}
	if value(currentOutput.TaskDefinition.Family) == "" || value(currentOutput.TaskDefinition.Family) != value(target.Family) {
		return RollbackResult{}, fmt.Errorf("rollback task definition %q does not belong to the current service task-definition family", options.TaskDefinition)
	}
	image, found := taskDefinitionContainerImage(target, options.Container)
	if !found {
		return RollbackResult{}, fmt.Errorf("container %q was not found in rollback task definition family %q", options.Container, value(target.Family))
	}

	result := RollbackResult{
		Cluster: options.Cluster, Service: options.Service, Container: options.Container,
		Image: image, PreviousTaskDefinition: currentTaskDefinition, TaskDefinition: options.TaskDefinition,
	}
	if currentTaskDefinition != options.TaskDefinition {
		if err := c.recheckService(ctx, options.Cluster, options.Service, currentTaskDefinition, "apply rollback"); err != nil {
			return result, err
		}
		_, err := c.api.UpdateService(ctx, &ecsapi.UpdateServiceInput{
			Cluster: &options.Cluster, Service: &options.Service, TaskDefinition: &options.TaskDefinition,
		})
		if err != nil {
			return result, fmt.Errorf("update ECS service %q to rollback task definition %q: %w", options.Service, options.TaskDefinition, err)
		}
	}

	stableService, err := c.waitForStable(ctx, DeployResult{
		Cluster: options.Cluster, Service: options.Service,
		Container: options.Container, Image: image,
		PreviousTaskDefinition: currentTaskDefinition, TaskDefinition: options.TaskDefinition,
	})
	if err != nil {
		return result, fmt.Errorf("ECS service %q did not stabilize after rollback: %w", options.Service, err)
	}
	result.DesiredCount = stableService.DesiredCount
	result.RunningCount = stableService.RunningCount
	return result, nil
}

func (c *Client) inspectDeployment(ctx context.Context, cluster, serviceName, containerName string) (ecstypes.Service, *ecstypes.TaskDefinition, string, error) {
	service, err := c.describeService(ctx, cluster, serviceName)
	if err != nil {
		return ecstypes.Service{}, nil, "", err
	}
	if err := validateMutableService(service, serviceName); err != nil {
		return ecstypes.Service{}, nil, "", err
	}
	taskDefinitionARN := value(service.TaskDefinition)
	output, err := c.api.DescribeTaskDefinition(ctx, &ecsapi.DescribeTaskDefinitionInput{
		TaskDefinition: &taskDefinitionARN,
		Include:        []ecstypes.TaskDefinitionField{ecstypes.TaskDefinitionField("TAGS")},
	})
	if err != nil {
		return ecstypes.Service{}, nil, "", fmt.Errorf("describe ECS task definition %q: %w", taskDefinitionARN, err)
	}
	if output == nil || output.TaskDefinition == nil {
		return ecstypes.Service{}, nil, "", fmt.Errorf("ECS did not return task definition %q", taskDefinitionARN)
	}
	image, found := taskDefinitionContainerImage(output.TaskDefinition, containerName)
	if !found {
		return ecstypes.Service{}, nil, "", fmt.Errorf("container %q was not found in task definition family %q", containerName, value(output.TaskDefinition.Family))
	}
	return service, output.TaskDefinition, image, nil
}

func validateMutableService(service ecstypes.Service, serviceName string) error {
	if service.Status == nil || *service.Status != "ACTIVE" {
		return fmt.Errorf("ECS service %q is not ACTIVE", serviceName)
	}
	if service.DeploymentController == nil || string(service.DeploymentController.Type) != "ECS" {
		controller := "unspecified"
		if service.DeploymentController != nil {
			controller = string(service.DeploymentController.Type)
		}
		return fmt.Errorf("ECS service %q uses deployment controller %q; this command supports the ECS deployment controller only", serviceName, controller)
	}
	if string(service.SchedulingStrategy) == "DAEMON" {
		return fmt.Errorf("ECS service %q uses DAEMON scheduling; this workflow currently supports REPLICA services only", serviceName)
	}
	if strings.TrimSpace(value(service.TaskDefinition)) == "" {
		return fmt.Errorf("ECS service %q does not reference a task definition", serviceName)
	}
	return nil
}
