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
  history_file: .devops/deployments.jsonl
  require_confirmation: false
  lock_table: devops-deployment-locks
  lock_lease_duration: 2m
~~~

The ECS cluster, service, and container fields are required. Environment
overrides can select different cluster/service values for staging and
production. The lock table and lease duration can also be overridden per
environment when separate AWS accounts or regions use different coordination
tables.

`deployment.wait_timeout` defaults to 10 minutes. Use `--timeout` to
override it for one run. The timeout covers ECR digest resolution, task
definition registration, the ECS service update, and rollout monitoring.

When `deployment.require_clean_git` is true, the command checks the Git
working tree before making AWS changes and rejects uncommitted or untracked
files. The default is false.

## Cross-process deployment lock

Mutating `devops deploy` and `devops rollback` operations acquire a
renewable DynamoDB lease for the target AWS region, ECS cluster, and service.
All CLI operators targeting the same account/region must use the same table
name and region. The lock is held through ECS rollout monitoring and the
deployment-history append. A competing CLI operation fails with a clear
"already active" error instead of starting another service mutation.
Read-only `deploy --dry-run` does not acquire a lock.

Create the table once in the target AWS account and region. Its partition key
must be a String named `lock_key`:

~~~sh
aws dynamodb create-table \
  --table-name devops-deployment-locks \
  --attribute-definitions AttributeName=lock_key,AttributeType=S \
  --key-schema AttributeName=lock_key,KeyType=HASH \
  --billing-mode PAY_PER_REQUEST \
  --region us-east-1
~~~

The CLI stores a lease expiry timestamp in each item and uses conditional
writes to acquire, renew, and release it. DynamoDB TTL is not required; expired
leases are reclaimed by the next conditional acquire. A crashed process
therefore cannot permanently hold a service lock. The default lease is two
minutes, is renewed while the operation is active, and can be changed with
`deployment.lock_lease_duration` (minimum 30 seconds). If lease renewal fails,
the operation context is cancelled and the CLI stops issuing further ECS
requests where cancellation is still possible.

Add these actions to the deployment identity and scope the resource to the
configured lock table ARN:

- `dynamodb:PutItem`
- `dynamodb:UpdateItem`
- `dynamodb:DeleteItem`

The same table must be used by every participating CLI process. A different
table, account, or region creates an independent coordination domain. The
DynamoDB lease coordinates CLI clients that follow this protocol; it does not
block direct AWS Console changes or other automation that bypasses the lock.
To reduce that remaining race window, the CLI rejects services with active or
failed rollouts and re-describes the service before registering a revision and
again immediately before `UpdateService`. Rollback also rechecks the current
revision and stability before applying the update. ECS does not expose a
compare-and-swap condition for `UpdateService`, so an external writer can
still change the service after the last read and before the update request.
Use the same coordination protocol for other automated writers where possible.

If the service changes after a new task definition is registered but before
the update, the CLI refuses to update the service; the unused task-definition
revision may remain registered for manual cleanup.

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

## Dry-run planning

Use a dry run to resolve the immutable ECR digest and inspect the current ECS
service/task definition without creating a task-definition revision or updating
the service:

~~~sh
devops deploy --env staging --tag release-001 --dry-run
~~~

The plan reports the current task definition and image, requested digest,
service task counts, and whether an image change is required. ECR and ECS
Describe APIs are still called, so AWS credentials and read permissions are
required. A dry run does not append a deployment-history record.

## Deployment history and rollback

Successful deploys and rollbacks are recorded as JSON Lines entries in
`.devops/deployments.jsonl` by default. The file is append-only, created with
owner-only permissions, and excluded from Git. Records include the environment,
cluster, service, container, image reference, timestamp, operation, and both
task-definition revisions. They do not include AWS credentials or secret values.

~~~sh
devops history --env staging
devops rollback --env staging
~~~

Every completed deploy and rollback is retained for auditing. A no-op operation
is marked with `no_op: true` and appears as `(no-op)` in `devops history`.
Older records without that field are also recognized as no-ops when their
previous and resulting task-definition ARNs are identical.

By default, rollback searches backward for the newest history entry that
actually changed the task-definition revision and restores that entry's previous
revision. No-op deploys and idempotent rollbacks remain visible in the audit
history but do not replace the last meaningful rollback point. The rollback
stale-state guard still uses the task-definition revision from the newest
history event, including a no-op, so it checks against the latest known result.

An explicit `--to <task-definition-arn>` may select another revision already
represented in that service's history. Arbitrary task definitions are rejected.
Before updating ECS, the command verifies that the service still points to the
task-definition revision captured by the latest history event; a mismatch
requires the operator to inspect history and reconcile external changes.
Rollback reuses an existing ACTIVE revision and does not register a new one.
It waits for the restored service to stabilize and appends a rollback record,
so the operation itself can be reversed by another rollback.

History is local to the configured file; it is not a centralized multi-user
ledger. Back up the file and use a shared external audit store for teams that
need cross-machine history or tamper-evident retention. If the ECS operation
succeeds but the history append fails (for example, due to disk exhaustion), the
CLI reports a warning because the cloud-side change has already completed.

## Production safeguards

The `production` environment always requires explicit acknowledgement:

~~~sh
devops deploy --env production --tag release-001 --confirm
devops rollback --env production --confirm
~~~

Other environments can opt in with `deployment.require_confirmation: true`.
The `--confirm` flag is an acknowledgement, not an interactive approval
workflow. Review the target environment, digest, dry-run plan, and history
before using it. Read-only `deploy --dry-run` does not require confirmation.

## IAM permissions

The deployment identity needs these actions:

- `ecs:DescribeServices`
- `ecs:DescribeTaskDefinition`
- `ecs:RegisterTaskDefinition`
- `ecs:UpdateService`
- `dynamodb:PutItem`, `dynamodb:UpdateItem`, and `dynamodb:DeleteItem` on the
  configured deployment lock table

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
- Rollback restores a task-definition revision already represented in the local
  history file. It does not implement cross-account recovery, service recreation,
  or rollback of database/schema changes. Use the ECS deployment circuit breaker
  as an additional AWS-side safeguard.
- A service update can be accepted by ECS even if a later rollout fails. Review
  the service events and task-definition revision in AWS after a failed
  deployment before retrying or making manual changes.
- The DynamoDB lease coordinates only CLI or automation clients configured to
  use the same account, region, and lock table. ECS has no atomic conditional
  service update, so out-of-band changes can still race the final recheck.

The local history ledger is not tamper-evident or shared between operators. A
failed rollout is not automatically written as a successful history record; inspect
ECS events and the active service revision before retrying.
