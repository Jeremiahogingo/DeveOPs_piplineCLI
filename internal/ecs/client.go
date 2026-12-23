// Package ecs manages digest-pinned deployments to Amazon Elastic Container Service.
package ecs

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	ecsapi "github.com/aws/aws-sdk-go-v2/service/ecs"
	ecstypes "github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

var digestImagePattern = regexp.MustCompile(`^.+@sha256:[a-fA-F0-9]{64}$`)

// API is the subset of the ECS API required for task-definition and service
// deployments. It is deliberately small so deployment tests need no AWS account.
type API interface {
	DescribeServices(context.Context, *ecsapi.DescribeServicesInput, ...func(*ecsapi.Options)) (*ecsapi.DescribeServicesOutput, error)
	DescribeTaskDefinition(context.Context, *ecsapi.DescribeTaskDefinitionInput, ...func(*ecsapi.Options)) (*ecsapi.DescribeTaskDefinitionOutput, error)
	RegisterTaskDefinition(context.Context, *ecsapi.RegisterTaskDefinitionInput, ...func(*ecsapi.Options)) (*ecsapi.RegisterTaskDefinitionOutput, error)
	UpdateService(context.Context, *ecsapi.UpdateServiceInput, ...func(*ecsapi.Options)) (*ecsapi.UpdateServiceOutput, error)
}

// Client deploys new task-definition revisions and waits for service stability.
type Client struct {
	api          API
	pollInterval time.Duration
}

// NewClient constructs an ECS deployment client backed by a replaceable API.
func NewClient(api API) *Client {
	return NewClientWithPollInterval(api, 5*time.Second)
}

// NewClientWithPollInterval constructs a client with an explicit service
// polling interval. It is useful for embedding the ECS client and deterministic
// tests; non-positive values fall back to the production default.
func NewClientWithPollInterval(api API, interval time.Duration) *Client {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	return &Client{api: api, pollInterval: interval}
}

// NewAWSClient loads AWS credentials through the standard SDK provider chain.
// Credentials are never accepted from or stored in project configuration.
func NewAWSClient(ctx context.Context, region, profile string) (*Client, error) {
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
	return NewClient(ecsapi.NewFromConfig(cfg)), nil
}

// DeployOptions identifies the ECS service and digest-pinned image to deploy.
type DeployOptions struct {
	Cluster   string
	Service   string
	Container string
	Image     string
}

// DeployResult describes the task-definition revision and service state after
// ECS reports that the updated service has reached a stable state.
type DeployResult struct {
	Cluster                string
	Service                string
	Container              string
	Image                  string
	PreviousTaskDefinition string
	TaskDefinition         string
	DesiredCount           int32
	RunningCount           int32
}

// Deploy registers a new task-definition revision, changing only the selected
// container image, updates the service, and monitors the rollout to stability.
func (c *Client) Deploy(ctx context.Context, options DeployOptions) (DeployResult, error) {
	if c == nil || c.api == nil {
		return DeployResult{}, errors.New("ECS API client is not initialized")
	}
	if ctx == nil {
		return DeployResult{}, errors.New("ECS deployment context must not be nil")
	}
	if strings.TrimSpace(options.Cluster) == "" || strings.TrimSpace(options.Service) == "" || strings.TrimSpace(options.Container) == "" {
		return DeployResult{}, errors.New("ECS cluster, service, and container are required")
	}
	if !digestImagePattern.MatchString(options.Image) {
		return DeployResult{}, fmt.Errorf("image %q is not digest-pinned; deploy an ECR reference ending in @sha256:<64 hexadecimal characters>", options.Image)
	}

	service, err := c.describeService(ctx, options.Cluster, options.Service)
	if err != nil {
		return DeployResult{}, err
	}
	if service.Status == nil || *service.Status != "ACTIVE" {
		return DeployResult{}, fmt.Errorf("ECS service %q is not ACTIVE", options.Service)
	}
	if service.DeploymentController == nil || string(service.DeploymentController.Type) != "ECS" {
		controller := "unspecified"
		if service.DeploymentController != nil {
			controller = string(service.DeploymentController.Type)
		}
		return DeployResult{}, fmt.Errorf("ECS service %q uses deployment controller %q; this command supports the ECS deployment controller only", options.Service, controller)
	}
	if string(service.SchedulingStrategy) == "DAEMON" {
		return DeployResult{}, fmt.Errorf("ECS service %q uses DAEMON scheduling; this deployment workflow currently supports REPLICA services only", options.Service)
	}
	if err := validateStableService(service, options.Service); err != nil {
		return DeployResult{}, err
	}
	if service.TaskDefinition == nil || strings.TrimSpace(*service.TaskDefinition) == "" {
		return DeployResult{}, fmt.Errorf("ECS service %q does not reference a task definition", options.Service)
	}

	previousTaskDefinition := *service.TaskDefinition
	described, err := c.api.DescribeTaskDefinition(ctx, &ecsapi.DescribeTaskDefinitionInput{
		TaskDefinition: &previousTaskDefinition,
		Include:        []ecstypes.TaskDefinitionField{ecstypes.TaskDefinitionField("TAGS")},
	})
	if err != nil {
		return DeployResult{}, fmt.Errorf("describe ECS task definition %q: %w", previousTaskDefinition, err)
	}
	if described == nil || described.TaskDefinition == nil {
		return DeployResult{}, fmt.Errorf("ECS did not return task definition %q", previousTaskDefinition)
	}

	currentImage, found := taskDefinitionContainerImage(described.TaskDefinition, options.Container)
	if !found {
		return DeployResult{}, fmt.Errorf("container %q was not found in task definition family %q", options.Container, value(described.TaskDefinition.Family))
	}
	if currentImage == options.Image {
		result := DeployResult{
			Cluster: options.Cluster, Service: options.Service, Container: options.Container,
			Image: options.Image, PreviousTaskDefinition: previousTaskDefinition,
			TaskDefinition: previousTaskDefinition,
		}
		stableService, err := c.waitForStable(ctx, result)
		if err != nil {
			return result, fmt.Errorf("ECS service %q did not reach a stable deployment: %w", options.Service, err)
		}
		result.DesiredCount = stableService.DesiredCount
		result.RunningCount = stableService.RunningCount
		return result, nil
	}

	if err := c.recheckService(ctx, options.Cluster, options.Service, previousTaskDefinition, "register a task definition"); err != nil {
		return DeployResult{}, err
	}

	registerInput, err := updatedTaskDefinitionInput(described.TaskDefinition, described.Tags, options.Container, options.Image)
	if err != nil {
		return DeployResult{}, err
	}
	registered, err := c.api.RegisterTaskDefinition(ctx, registerInput)
	if err != nil {
		return DeployResult{}, fmt.Errorf("register ECS task-definition revision for family %q: %w", value(registerInput.Family), err)
	}
	if registered == nil || registered.TaskDefinition == nil || registered.TaskDefinition.TaskDefinitionArn == nil {
		return DeployResult{}, errors.New("ECS registered the task definition but returned no task-definition ARN")
	}
	newTaskDefinition := *registered.TaskDefinition.TaskDefinitionArn

	if err := c.recheckService(ctx, options.Cluster, options.Service, previousTaskDefinition, "update the service"); err != nil {
		return DeployResult{
			Cluster: options.Cluster, Service: options.Service, Container: options.Container,
			Image: options.Image, PreviousTaskDefinition: previousTaskDefinition,
			TaskDefinition: newTaskDefinition,
		}, err
	}

	_, err = c.api.UpdateService(ctx, &ecsapi.UpdateServiceInput{
		Cluster:        &options.Cluster,
		Service:        &options.Service,
		TaskDefinition: &newTaskDefinition,
	})
	if err != nil {
		return DeployResult{
			Cluster: options.Cluster, Service: options.Service, Container: options.Container,
			Image: options.Image, PreviousTaskDefinition: previousTaskDefinition,
			TaskDefinition: newTaskDefinition,
		}, fmt.Errorf("update ECS service %q to task definition %q: %w", options.Service, newTaskDefinition, err)
	}

	result := DeployResult{
		Cluster: options.Cluster, Service: options.Service, Container: options.Container,
		Image: options.Image, PreviousTaskDefinition: previousTaskDefinition,
		TaskDefinition: newTaskDefinition,
	}
	stableService, err := c.waitForStable(ctx, result)
	if err != nil {
		return result, fmt.Errorf("ECS service %q did not reach a stable deployment: %w", options.Service, err)
	}
	result.DesiredCount = stableService.DesiredCount
	result.RunningCount = stableService.RunningCount
	return result, nil
}

func (c *Client) recheckService(ctx context.Context, cluster, serviceName, expectedTaskDefinition, operation string) error {
	service, err := c.describeService(ctx, cluster, serviceName)
	if err != nil {
		return fmt.Errorf("recheck ECS service before attempting to %s: %w", operation, err)
	}
	if err := validateMutableService(service, serviceName); err != nil {
		return err
	}
	if value(service.TaskDefinition) != expectedTaskDefinition {
		return fmt.Errorf("ECS service %q changed during deployment: current task definition is %q, expected %q; refusing to %s", serviceName, value(service.TaskDefinition), expectedTaskDefinition, operation)
	}
	return validateStableService(service, serviceName)
}

func validateStableService(service ecstypes.Service, serviceName string) error {
	if err := failedDeployment(service); err != nil {
		return fmt.Errorf("ECS service %q has a failed deployment; inspect ECS events before retrying: %w", serviceName, err)
	}
	if !serviceStable(service, value(service.TaskDefinition)) {
		return fmt.Errorf("ECS service %q is not stable; refusing to start or overwrite an in-progress deployment", serviceName)
	}
	return nil
}

func (c *Client) describeService(ctx context.Context, cluster, serviceName string) (ecstypes.Service, error) {
	output, err := c.api.DescribeServices(ctx, &ecsapi.DescribeServicesInput{
		Cluster:  &cluster,
		Services: []string{serviceName},
	})
	if err != nil {
		return ecstypes.Service{}, fmt.Errorf("describe ECS service %q in cluster %q: %w", serviceName, cluster, err)
	}
	if output == nil {
		return ecstypes.Service{}, fmt.Errorf("ECS returned an empty response describing service %q", serviceName)
	}
	if len(output.Failures) > 0 {
		return ecstypes.Service{}, fmt.Errorf("ECS could not describe service %q: %s", serviceName, describeFailures(output.Failures))
	}
	if len(output.Services) != 1 {
		return ecstypes.Service{}, fmt.Errorf("ECS returned %d services when describing %q; expected exactly one", len(output.Services), serviceName)
	}
	return output.Services[0], nil
}

func taskDefinitionContainerImage(task *ecstypes.TaskDefinition, containerName string) (string, bool) {
	for _, container := range task.ContainerDefinitions {
		if container.Name != nil && *container.Name == containerName {
			return value(container.Image), true
		}
	}
	return "", false
}

func updatedTaskDefinitionInput(task *ecstypes.TaskDefinition, tags []ecstypes.Tag, containerName, image string) (*ecsapi.RegisterTaskDefinitionInput, error) {
	if task.Family == nil || strings.TrimSpace(*task.Family) == "" {
		return nil, errors.New("the existing ECS task definition has no family name")
	}
	containers := append([]ecstypes.ContainerDefinition(nil), task.ContainerDefinitions...)
	found := false
	for i := range containers {
		if containers[i].Name != nil && *containers[i].Name == containerName {
			containers[i].Image = &image
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("container %q was not found in task definition family %q", containerName, *task.Family)
	}

	return &ecsapi.RegisterTaskDefinitionInput{
		Family:                        task.Family,
		TaskRoleArn:                   task.TaskRoleArn,
		ExecutionRoleArn:              task.ExecutionRoleArn,
		NetworkMode:                   task.NetworkMode,
		ContainerDefinitions:          containers,
		Volumes:                       append([]ecstypes.Volume(nil), task.Volumes...),
		PlacementConstraints:          append([]ecstypes.TaskDefinitionPlacementConstraint(nil), task.PlacementConstraints...),
		RequiresCompatibilities:       append([]ecstypes.Compatibility(nil), task.RequiresCompatibilities...),
		Cpu:                           task.Cpu,
		Memory:                        task.Memory,
		IpcMode:                       task.IpcMode,
		PidMode:                       task.PidMode,
		ProxyConfiguration:            task.ProxyConfiguration,
		InferenceAccelerators:         append([]ecstypes.InferenceAccelerator(nil), task.InferenceAccelerators...),
		EphemeralStorage:              task.EphemeralStorage,
		RuntimePlatform:               task.RuntimePlatform,
		EnableFaultInjection:          task.EnableFaultInjection,
		TrustedExecutionConfiguration: task.TrustedExecutionConfiguration,
		Tags:                          append([]ecstypes.Tag(nil), tags...),
	}, nil
}

func (c *Client) waitForStable(ctx context.Context, deployment DeployResult) (ecstypes.Service, error) {
	interval := c.pollInterval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	for {
		service, err := c.describeService(ctx, deployment.Cluster, deployment.Service)
		if err != nil {
			return ecstypes.Service{}, err
		}
		if service.Status == nil || *service.Status != "ACTIVE" {
			return ecstypes.Service{}, fmt.Errorf("service status changed to %q during deployment", value(service.Status))
		}
		if err := failedDeployment(service); err != nil {
			return ecstypes.Service{}, err
		}
		if serviceStable(service, deployment.TaskDefinition) {
			return service, nil
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return ecstypes.Service{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func serviceStable(service ecstypes.Service, taskDefinition string) bool {
	if value(service.TaskDefinition) != taskDefinition ||
		service.PendingCount != 0 ||
		service.RunningCount != service.DesiredCount ||
		len(service.Deployments) != 1 {
		return false
	}
	deployment := service.Deployments[0]
	if deployment.Status != nil && *deployment.Status != "PRIMARY" {
		return false
	}
	if value(deployment.TaskDefinition) != "" && value(deployment.TaskDefinition) != taskDefinition {
		return false
	}
	if state := string(deployment.RolloutState); state != "" && state != "COMPLETED" {
		return false
	}
	return true
}

func failedDeployment(service ecstypes.Service) error {
	for _, deployment := range service.Deployments {
		if deployment.Status != nil && *deployment.Status != "PRIMARY" {
			continue
		}
		if string(deployment.RolloutState) == "FAILED" {
			reason := value(deployment.RolloutStateReason)
			if reason == "" {
				reason = "ECS reported a failed deployment"
			}
			return fmt.Errorf("deployment %q failed: %s", value(deployment.Id), reason)
		}
	}
	return nil
}

func describeFailures(failures []ecstypes.Failure) string {
	messages := make([]string, 0, len(failures))
	for _, failure := range failures {
		reason := value(failure.Reason)
		detail := value(failure.Detail)
		if reason != "" && detail != "" {
			messages = append(messages, reason+": "+detail)
		} else if reason != "" {
			messages = append(messages, reason)
		} else if detail != "" {
			messages = append(messages, detail)
		}
	}
	if len(messages) == 0 {
		return "unknown ECS failure"
	}
	return strings.Join(messages, "; ")
}

func value(pointer *string) string {
	if pointer == nil {
		return ""
	}
	return *pointer
}
