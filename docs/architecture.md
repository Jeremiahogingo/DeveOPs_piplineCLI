# Application architecture

The repository is organized around small packages with explicit ownership.
Cobra handlers remain thin adapters: configuration loading, validation and
initialization live in `internal/config`; Docker process execution lives in
`internal/docker`.

## Current command flow

```text
cmd/devops/main.go
    |
    +--> signal-aware process lifecycle
    +--> default structured logger
    +--> internal/cli.NewRootCmd
              |
              +--> Cobra root command
              |      +--> global --config flag
              |      +--> global logging flags
              |
              +--> init
              |      +--> config.WriteExample
              |
              +--> config validate
              |      +--> config.Load
              |      +--> Config.ResolveEnvironment
              |
              +--> doctor
              |      +--> docker.ResolveBuildPaths / docker.Client.Inspect
              |      +--> optional ecr.NewAWSClient / ecr.Client.CheckRepository
              |
              +--> build
              |      +--> config.Load / environment resolution
              |      +--> docker.ResolveGitTag
              |      +--> docker.Client.Build
              |
              +--> publish (push alias)
              |      +--> config.Load / environment resolution
              |      +--> ecr.NewAWSClient (AWS SDK credential chain)
              |      +--> immutable repository and tag preflight
              |      +--> temporary Docker config / password-stdin login
              |      +--> docker tag / push / ECR digest lookup
              |
              +--> deploy
              |      +--> config.Load / environment resolution and production acknowledgement
              |      +--> optional clean Git working-tree check
              |      +--> ECR tag-to-digest resolution
              |      +--> read-only ECS plan (when --dry-run)
              |      +--> acquire renewable DynamoDB service lease
              |      +--> re-check stable ECS baseline before mutation
              |      +--> register copied task-definition revision / update service
              |      +--> monitor rollout, append history, release lease
              |
              +--> history
              |      +--> read and filter the append-only deployment ledger
              |
              +--> rollback
              |      +--> acquire renewable DynamoDB service lease
              |      +--> select a historical task-definition revision under the lease
              |      +--> re-check current stable revision before update
              |      +--> update service and monitor restored rollout
              |      +--> append rollback history entry and release lease
              |
              +--> version
```

## Package responsibilities

- `cmd/devops`: process entry point, signal handling and process exit.
- `internal/cli`: Cobra command tree, command streams, dependency wiring and exit-code conventions.
- `internal/config`: versioned configuration types, strict YAML parsing,
  defaults, aggregated validation, environment resolution and starter-file
  generation.
- `internal/docker`: replaceable command runner, Docker/daemon/Buildx
  inspection, build path validation, revision tag resolution and Buildx builds.
- `internal/ecr`: AWS SDK credential loading, ECR repository/tag checks, secure
  Docker registry authentication, local image publishing and digest resolution.
- `internal/ecs`: AWS SDK credential loading, ECS service/task-definition
  inspection, targeted task-definition revision registration, read-only plans,
  historical revision rollback, service updates, and rollout monitoring.
- `internal/deploymenthistory`: validated append-only JSON Lines records for
  successful deployments and rollbacks, including durable writes and corruption
  detection.
- `internal/deploymentlock`: DynamoDB conditional-write leases with automatic
  renewal, owner-checked release, expiry takeover, and cancellation on lost
  ownership; the same lease serializes CLI deploy and rollback operations.
- `internal/logging`: structured text/JSON logging based on Go's `log/slog`.
- `internal/buildinfo`: version, commit and build-date metadata.

The `internal` directory prevents downstream Go modules from importing
implementation packages as public APIs.

## Configuration design

The base `Config` is immutable by convention after parsing. Defaults are
applied by `WithDefaults`, and each environment is resolved into a separate
copy. This keeps one parsed configuration reusable across staging and
production without shared mutable state.

The YAML decoder rejects unknown fields, duplicate keys, malformed documents
and multiple documents. Parsing is size-limited to 1 MiB. Validation aggregates
field-level issues instead of forcing the user to fix one field per run.

Environment overrides are sparse: empty strings inherit base values, while
pointer-backed boolean overrides distinguish an omitted value from explicit
`false`. All configured environments are validated when the file is loaded.

No credentials or secret values belong in `devops.yaml`. AWS credentials are
resolved by the SDK credential chain at runtime; an optional named profile can
be selected with `aws.profile`.

## Docker integration design

Docker commands are executed through the `CommandRunner` interface. The
production implementation uses `exec.CommandContext`; tests substitute a
fake runner to assert command arguments, outputs, errors and cancellation
without requiring Docker to be installed or a daemon to be running.

The preflight checks Docker client and daemon versions and verifies Buildx.
Build context and Dockerfile paths are normalized and checked before launching
Buildx. Image names are derived from project names and normalized to lowercase.
By default, tags use `git-<12-character-commit>`; an explicit `--tag` supports
builds outside a Git checkout.

Builds use `docker buildx build --load` for the configured single platform and
a dedicated build timeout. This loads the resulting image into the local
Docker image store. It does not publish to a registry.

A Git-derived local tag is traceable but is not an immutability guarantee.
The ECR publishing workflow verifies strict immutable repository settings and
captures the resulting image digest. Multi-platform publishing remains a later
registry extension.

## ECS deployment design

The deployment path first resolves an existing immutable ECR tag to a validated
SHA-256 digest reference. It inspects the configured ECS service and requires
an active service using the ECS deployment controller and replica scheduling.
It describes the service's current task definition, preserves the supported
registration fields and task-definition tags, replaces only the named container
image, registers a new revision, and updates the service to that revision.

The service monitor waits until the service points to the new task-definition
revision, has no pending tasks, has the desired number running, and has one
primary deployment with a completed rollout state when ECS returns that state.
A failed rollout or an expired deployment timeout returns an error. The same
digest already present in the selected container is treated as a no-op after
the existing service is confirmed stable.

The command does not create clusters or services, change networking, or
reconfigure task roles. Mutating deploy and rollback operations acquire the same
renewable DynamoDB lease scoped to region, cluster and service. An active,
failed, pending, or multiply-deployed ECS baseline is rejected before the CLI
registers or applies a revision. The service is re-described immediately before
registration and update to detect changes that occurred during planning. ECS task-definition registration requires
`iam:PassRole` for the task and execution roles already present in the task
definition. The `deploy --dry-run` path calls only ECS/ECR inspection APIs. Successful
mutations are appended to a local JSON Lines ledger. Rollback reuses a revision
from that ledger, verifies the service still matches the latest recorded revision,
and waits for ECS stability. Production mutations require `--confirm`; the local
ledger is an operational aid rather than a shared or tamper-evident audit store.

## Command behavior

- `devops` displays help.
- `devops version` and `devops --version` display build information.
- `devops init` creates a starter `devops.yaml`; it refuses to overwrite by
  default, and `--force` explicitly permits replacement.
- `devops config validate` validates the selected configuration file.
- `devops config validate --env staging` validates and resolves a named
  environment.
- `devops doctor` verifies Docker, Buildx, and configured local build inputs.
- `devops build` builds a local image using the configured Buildx options.
- `devops publish` (alias `devops push`) publishes a local image to an existing immutable ECR repository and reports its digest.
- `devops doctor --aws` additionally checks AWS credentials, the configured ECR repository, and tag immutability.
- `devops deploy` deploys an immutable ECR image to the configured ECS service and waits for a stable rollout; `--dry-run` inspects without mutation.
- `devops history` lists recorded deploy and rollback operations for the selected service.
- `devops rollback` restores a task-definition revision found in history and refuses stale service state.
- `--config path/to/file.yaml` selects a non-default configuration file.
- `--log-level` accepts `debug`, `info`, `warn` or `error`.
- `--log-format` accepts `text` or `json`.

## Exit codes

| Code | Meaning |
| ---: | --- |
| 0 | Success |
| 1 | Runtime or unexpected failure |
| 2 | Invalid command usage or project configuration |
| 130 | Context cancellation / interrupt |

## Next implementation boundary

The lock is cooperative: other automation and manual operators must use the
same DynamoDB protocol to participate in serialization. ECS `UpdateService` has
no native compare-and-swap precondition, so the final recheck narrows but cannot
eliminate a race with a non-cooperating writer. See [ecs.md](ecs.md#cross-process-deployment-locking)
for table setup and required IAM permissions.

The next implementation boundary is broader operational integration: centralized audit retention, deployment notifications, and optionally multi-account or multi-region orchestration. The local reliability primitives should remain replaceable and should not weaken the digest-pinned ECS boundary.
