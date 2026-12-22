# Amazon ECS deployments

The ECS integration deploys an existing immutable ECR image to a configured
Amazon ECS service. It uses the AWS SDK for Go v2 credential chain and deploys
a SHA-256 digest reference rather than a mutable image tag.

## Prerequisites

- The target ECS cluster and service already exist.
- The service is active, uses the ECS deployment controller, and uses replica
  scheduling.
- The task definition referenced by the service is active and contains the
  configured application container.
- The configured ECR repository exists and uses strict `IMMUTABLE` tag
  mutability.
- The selected image tag has already been published to ECR.
- AWS credentials are available through the standard SDK provider chain.

The CLI does not create clusters or services, change network configuration,
security groups, load balancers, autoscaling policies, task roles, or execution
roles. It only registers a task-definition revision and updates the configured
service to use that revision.

## Configuration

~~~yaml
aws:
  region: us-east-1
  profile: dev # optional shared AWS profile

ecr:
  repository: my-app

ecs:
  cluster: my-app-cluster
  service: my-app-service
  container: app

deployment:
  wait_timeout: 10m
  require_clean_git: true
~~~

The ECS cluster, service, and container fields are required. Environment
overrides can select different cluster/service values for staging and
production.

`deployment.wait_timeout` defaults to 10 minutes. Use `--timeout` to
override it for one run. The timeout covers ECR digest resolution, task
definition registration, the ECS service update, and rollout monitoring.

When `deployment.require_clean_git` is true, the command checks the Git
working tree before making AWS changes and rejects uncommitted or untracked
files. The default is false.

## Commands

Deploy the Git-derived image tag to the base environment:

~~~sh
devops deploy
~~~

Deploy an explicit image tag to staging:

~~~sh
devops deploy --env staging --tag release-001
~~~

Override the deployment wait timeout:

~~~sh
devops deploy --env production --tag release-001 --timeout 20m
~~~

When `--tag` is omitted, the command uses the current Git revision tag
(`git-<12-character-commit SHA>`), matching the tag produced by
`devops build` and `devops publish`.

## Deployment behavior

1. Resolve the selected tag through ECR and require the target repository to
   use strict immutable tags.
2. Obtain the image digest from ECR and construct a digest-pinned image
   reference in the form `repository-uri@sha256:<digest>`.
3. Describe the target ECS service. The command requires the service to be
   `ACTIVE`, use the `ECS` deployment controller, and use replica scheduling.
4. Describe the task definition currently associated with the service and
   locate the configured container by name.
5. Register a new task-definition revision. The existing family, task and
   execution roles, CPU and memory settings, networking mode, volumes,
   compatibility settings, runtime platform, container definitions, sidecars,
   environment variables, secrets, health checks, and task-definition tags are
   preserved. Only the selected container's image is changed.
6. Update the existing ECS service to use the new task-definition revision.
7. Poll ECS until the service points to that revision, has no pending tasks,
   has the desired number of tasks running, and has one primary deployment.
   When ECS returns a rollout state, it must be `COMPLETED`.

If the selected container already uses the exact requested image digest, the
command does not create another revision or trigger another deployment. It
waits for the existing service to become stable and reports the existing
revision.

A failed ECS rollout or an expired wait timeout returns an error. The command
does not claim success while the service is still deploying.

## IAM permissions

The deployment identity needs these actions:

- `ecs:DescribeServices`
- `ecs:DescribeTaskDefinition`
- `ecs:RegisterTaskDefinition`
- `ecs:UpdateService`

It also needs `iam:PassRole` for the task role and execution role referenced
by the existing task definition. Scope that permission to the exact role ARNs
used by the task definition.

To resolve the image digest, it needs:

- `ecr:DescribeRepositories`
- `ecr:DescribeImages`

The permissions used to publish images are described in [ecr.md](ecr.md).
The AWS SDK credential chain is used for all AWS calls. Do not put access keys,
secret keys, session tokens, or other credentials in `devops.yaml`.

## Scope and limitations

- ECS cluster and service provisioning are separate infrastructure tasks.
- Services using the `CODE_DEPLOY` or `EXTERNAL` deployment controllers are
  not supported by this command.
- DAEMON scheduling is not supported; this workflow targets replica services.
- The command does not modify service networking, load balancers, capacity
  providers, desired count, autoscaling, or deployment configuration.
- No automatic rollback command or deployment-history store is included in this
  phase. Use the ECS deployment circuit breaker and its configured rollback
  behavior as an additional AWS-side safeguard.
- A service update can be accepted by ECS even if a later rollout fails. Review
  the service events and task-definition revision in AWS after a failed
  deployment before retrying or making manual changes.

Deployment history, explicit rollback, dry-run planning, and production
confirmation safeguards are subsequent reliability work.
