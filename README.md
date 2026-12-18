# DevOps Pipeline CLI

A Go-based command-line tool for automating Docker image builds and deployments to Amazon ECS.

> **Current status: Phase 4 Amazon ECR integration.** The CLI includes the reusable Go foundation, strict versioned YAML configuration, environment validation, Docker/Buildx preflight, local image builds, and Amazon ECR publishing with immutable tags and digest resolution. ECS deployment remains the next phase.

## Features

- Cobra-based command structure.
- `devops` and `devops help` help output.
- `devops version` and `devops --version` build information.
- Global structured logging flags (`--log-level` and `--log-format`).
- Text and JSON logs using Go's standard `log/slog` package.
- Signal-aware process cancellation.
- Stable exit codes for success, runtime failures, usage errors, and cancellation.
- Amazon ECR publishing using the AWS SDK credential chain, isolated Docker authentication, immutable-tag preflight, and digest resolution.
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

See [docs/configuration.md](docs/configuration.md), [docs/docker.md](docs/docker.md), [docs/ecr.md](docs/ecr.md), and [examples/devops.yaml](examples/devops.yaml) for configuration, Docker, and registry usage details.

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
│   └── ecr.md
├── examples/devops.yaml
├── scripts/
│   ├── build.ps1
│   └── build.sh
├── internal/
│   ├── buildinfo/
│   ├── ecr/
│   │   ├── client.go
│   │   └── client_test.go
│   ├── docker/
│   │   ├── runner.go
│   │   ├── runner_test.go
│   │   ├── errors.go
│   │   ├── client.go
│   │   ├── client_test.go
│   │   └── build.go
│   ├── cli/
│   │   ├── config.go
│   │   ├── init.go
│   │   ├── build.go
│   │   ├── doctor.go
│   │   ├── publish.go
│   │   ├── publish_test.go
│   │   ├── exitcode.go
│   │   └── root.go
│   ├── config/
│   │   ├── errors.go
│   │   ├── example.go
│   │   ├── loader.go
│   │   ├── types.go
│   │   └── validate.go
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
4. **Amazon ECR (implemented on this branch):** AWS credential-chain integration, immutable repository checks, temporary registry authentication, image publishing, and digest resolution.
5. **Amazon ECS:** task definition updates, service deployment, and stabilization monitoring.
6. **Reliability:** deployment history, explicit rollback, dry-run support, and production safeguards.

## Security notes

- Do not commit AWS credentials, `.env` files, certificates, or private keys.
- Use the AWS SDK credential chain and least-privilege IAM policies for ECR access. Credentials are never stored in project configuration.
- Deployment automation must not print secret values.
- Production deployment confirmation and safe rollback behavior will be implemented before production use.

## License

This project is distributed under the MIT License. See [LICENSE](LICENSE).
