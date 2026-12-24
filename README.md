# DevOps Pipeline CLI

A Go-based command-line tool for automating Docker image builds and deployments to Amazon ECS.

> **Current status: deployment reliability and concurrency controls.** The CLI includes a reusable Go foundation, strict versioned YAML configuration, Docker/Buildx image builds, immutable Amazon ECR publishing, digest-pinned Amazon ECS deployments, renewable DynamoDB leases, and guarded rollback.

## Features

- Cobra-based command structure.
- `devops` and `devops help` help output.
- `devops version` and `devops --version` build information.
- Global structured logging flags (`--log-level` and `--log-format`).
- Text and JSON logs using Go's standard `log/slog` package.
- Signal-aware process cancellation.
- Stable exit codes for success, runtime failures, usage errors, and cancellation.
- Amazon ECR publishing using the AWS SDK credential chain, isolated Docker authentication, immutable-tag preflight, and digest resolution.
- Amazon ECS deployment using digest-pinned images, preserved task-definition settings, targeted container image updates, and rollout monitoring.
- Read-only deployment planning, append-only deployment history, guarded ECS rollback, cross-process DynamoDB deployment locks, and explicit production confirmation.
- Unit tests, Makefile tasks, and GitHub Actions CI.

## Requirements

- Go 1.24 or newer.
- Internet access for the first Go module download.

The CI workflow currently checks Go 1.26 and 1.27. For local development, use a current supported Go release.

## Run locally

From the repository root:

```bash
go mod tidy
go test ./...
go run ./cmd/devops --help
go run ./cmd/devops version
go run ./cmd/devops --version
go run ./cmd/devops init
go run ./cmd/devops config validate
go run ./cmd/devops config validate --env staging
go run ./cmd/devops doctor
go run ./cmd/devops build
go run ./cmd/devops publish --tag release-001
go run ./cmd/devops deploy --env staging
```

### Windows PowerShell

```powershell
go mod tidy
go test ./...
go run ./cmd/devops --help
go run ./cmd/devops version
go build -o devops.exe ./cmd/devops
.\devops.exe version
```

## Configuration examples

Create a starter file (existing files are protected):

```bash
go run ./cmd/devops init
```

Validate the base configuration and an environment overlay:

```bash
go run ./cmd/devops config validate
go run ./cmd/devops config validate --env staging
```

Select another path or explicitly replace the starter file:

```bash
go run ./cmd/devops --config ./deploy/devops.yaml init
go run ./cmd/devops --config ./deploy/devops.yaml init --force
```

See [docs/configuration.md](docs/configuration.md), [docs/docker.md](docs/docker.md), [docs/ecr.md](docs/ecr.md), [docs/ecs.md](docs/ecs.md), and [examples/devops.yaml](examples/devops.yaml) for configuration, Docker, registry, and deployment details.

## Docker build examples

Check Docker, the daemon, Buildx, and the configured build inputs:

```bash
go run ./cmd/devops doctor
```

Build and load the configured image into the local Docker image store. In a Git
checkout, the default tag is derived from the current commit:

```bash
go run ./cmd/devops build
```

Provide a tag explicitly when building outside Git, disable cached layers, or
override the configured build timeout:

```bash
go run ./cmd/devops build --tag local-test --no-cache --timeout 45m
```

The command uses the configured Dockerfile, context, target and platform. It
builds and loads the image locally; publishing is a separate explicit command.

## Publish an image to Amazon ECR

Create the configured private ECR repository in the selected AWS account and
region before publishing. Set its image tag mutability to `IMMUTABLE`. Configure
AWS credentials using the standard SDK credential chain (for example, an AWS
profile, environment credentials, or an attached IAM role).

Build the local image first, then publish the matching tag:

```bash
go run ./cmd/devops build --tag release-001
go run ./cmd/devops publish --tag release-001
```

The publish command defaults to the same Git-derived tag used by `build` when
`--tag` is omitted. It refuses an existing tag, uses a temporary Docker config
for ECR authentication, pushes the image, and prints the registry digest. The
command does not create repositories or change their settings. See
[docs/ecr.md](docs/ecr.md) for IAM permissions and operational details.

Check AWS/ECR readiness in addition to local Docker checks:

```bash
go run ./cmd/devops doctor --aws
```

## Deploy to Amazon ECS

The configured ECS cluster, service, and container are read from `devops.yaml`. The deployment command resolves the selected immutable ECR tag to a SHA-256 digest, copies the current task definition into a new revision, changes only the configured container image, updates the service, and waits for the service to become stable.

```bash
# Deploy the Git-derived image tag to the base environment
go run ./cmd/devops deploy

# Deploy a previously published release tag to staging
go run ./cmd/devops deploy --env staging --tag release-001

# Override the configured deployment wait timeout
go run ./cmd/devops deploy --env production --tag release-001 --timeout 20m --confirm

# Inspect a deployment without changing ECS resources
go run ./cmd/devops deploy --env staging --tag release-001 --dry-run

# Review recorded deployments and roll back the latest one
go run ./cmd/devops history --env staging
go run ./cmd/devops rollback --env staging

# Explicitly restore another task-definition revision already in history
go run ./cmd/devops rollback --env staging --to arn:aws:ecs:us-east-1:123456789012:task-definition/my-app:4
```

The command supports ECS services using the ECS deployment controller and replica scheduling. It does not create clusters or services, modify networking, or change task roles. Mutating deploy and rollback operations acquire a renewable DynamoDB lock scoped to the AWS region, ECS cluster, and service; configure `deployment.lock_table` (default `devops-deployment-locks`) and provision the table before use. `--dry-run` performs ECR/ECS inspection without acquiring a lock, registering a task definition, or updating the service. Successful deploys and rollbacks are written to the append-only local history file configured by `deployment.history_file` (default `.devops/deployments.jsonl`). No-op operations are retained and identified as such, but are skipped when selecting the default rollback target; the latest history event still anchors the stale-state check. `devops rollback` restores the previous revision from the latest real task-definition transition and refuses to overwrite a service whose current revision no longer matches the latest history entry. Production deployments and rollbacks require `--confirm`, and other environments can opt in with `deployment.require_confirmation`. See [docs/ecs.md](docs/ecs.md) for operational behavior and limitations.

## Logging examples

Text output is the default:

```bash
go run ./cmd/devops --log-level debug version
```

Choose JSON output for log processors:

```bash
go run ./cmd/devops --log-format json --log-level info version
```

The version command currently has no operational log events; the flags are wired into the command lifecycle and will be used by subsequent commands.

## Build metadata

Build metadata can be injected at link time:

```bash
go build -trimpath \
  -ldflags "-X github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo.Version=1.0.0 -X github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo.Commit=$(git rev-parse --short HEAD) -X github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo.BuildDate=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o devops ./cmd/devops
```

On Windows PowerShell, use the following (replace the version as needed):

```powershell
$commit = git rev-parse --short HEAD
go build -trimpath -ldflags "-X github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo.Version=1.0.0 -X github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo.Commit=$commit" -o devops.exe ./cmd/devops
```

## Build scripts

The repository includes a Windows PowerShell build script and a POSIX shell build script. Both inject version, Git commit, and UTC build-time metadata.

Windows PowerShell:

```powershell
.\scripts\build.ps1 -Version 1.0.0
.\devops.exe version
```

Linux/macOS/Git Bash:

```bash
VERSION=1.0.0 ./scripts/build.sh
./devops version
```

## Make targets

```bash
make build       # Build the CLI binary
make run         # Run the help screen
make test        # Run unit tests
make test-race   # Run tests with the race detector
make coverage    # Generate and display test coverage
make vet         # Run go vet
make fmt         # Format Go source
make tidy        # Tidy Go module dependencies
make check       # Format, vet, and test
make clean       # Clear Go build cache
```

`make` is optional. The Go commands above work without it. On Windows, use PowerShell commands directly if Make is not installed.

## Repository layout

```text
.
├── .github/workflows/ci.yml
├── cmd/devops/main.go
├── docs/
│   ├── architecture.md
│   ├── configuration.md
│   ├── docker.md
│   ├── ecr.md
│   └── ecs.md
├── examples/devops.yaml
├── scripts/
│   ├── build.ps1
│   └── build.sh
├── internal/
│   ├── buildinfo/
│   ├── cli/
│   │   ├── config.go
│   │   ├── init.go
│   │   ├── build.go
│   │   ├── doctor.go
│   │   ├── publish.go
│   │   ├── publish_test.go
│   │   ├── deploy.go
│   │   ├── deploy_test.go
│   │   ├── history.go
│   │   ├── rollback.go
│   │   ├── reliability_test.go
│   │   ├── deployment_lock.go
│   │   ├── deployment_lock_test.go
│   │   ├── exitcode.go
│   │   └── root.go
│   ├── config/
│   │   ├── errors.go
│   │   ├── example.go
│   │   ├── loader.go
│   │   ├── types.go
│   │   └── validate.go
│   ├── deploymenthistory/
│   │   ├── store.go
│   │   └── store_test.go
│   ├── deploymentlock/
│   │   ├── lock.go
│   │   └── lock_test.go
│   ├── docker/
│   │   ├── runner.go
│   │   ├── runner_test.go
│   │   ├── errors.go
│   │   ├── client.go
│   │   ├── client_test.go
│   │   └── build.go
│   ├── ecr/
│   │   ├── client.go
│   │   └── client_test.go
│   ├── ecs/
│   │   ├── client.go
│   │   └── client_test.go
│   └── logging/
├── .gitignore
├── CONTRIBUTING.md
├── Makefile
├── go.mod
├── go.sum
└── README.md
```

## Implementation sequence

1. **Foundation:** CLI shell, logging, build information, errors, tests, and CI.
2. **Configuration (implemented):** strict YAML schema, environment selection, aggregated validation, and project initialization.
3. **Docker (implemented):** Docker/Buildx preflight, local Buildx image builds, and Git-revision-based image tags.
4. **Amazon ECR (implemented):** AWS credential-chain integration, immutable repository checks, temporary registry authentication, image publishing, and digest resolution.
5. **Amazon ECS (implemented):** digest-pinned task definition revisions, targeted container image updates, service deployments, and stabilization monitoring.
6. **Reliability (implemented):** read-only dry-run planning, an append-only deployment ledger, history-scoped rollback with stale-state protection, cross-process ECS operation locks, and explicit production confirmation.

## Security notes

- Do not commit AWS credentials, `.env` files, certificates, or private keys.
- Use the AWS SDK credential chain and least-privilege IAM policies for ECR and ECS access. Credentials are never stored in project configuration.
- ECS task-definition registration requires `iam:PassRole` for the task and execution roles referenced by the existing task definition.
- Deployment automation must not print secret values.
- Production deployments and rollbacks require an explicit `--confirm` acknowledgement. Review the dry-run plan and deployment history before confirming high-impact changes.

## License

This project is distributed under the MIT License. See [LICENSE](LICENSE).
