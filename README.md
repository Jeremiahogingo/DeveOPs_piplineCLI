# DevOps Pipeline CLI

A Go-based command-line tool for automating Docker image builds and deployments to Amazon ECS.

> **Current status: foundation release.** This folder contains the runnable Phase 1 foundation: Cobra CLI, build metadata, structured logging, process cancellation, exit-code conventions, tests, build tasks, and GitHub Actions CI. Docker, ECR, ECS, configuration management, and deployment commands are planned phases and are not implemented in this foundation yet.

## Foundation features

- Cobra-based command structure.
- `devops` and `devops help` help output.
- `devops version` and `devops --version` build information.
- Global structured logging flags (`--log-level` and `--log-format`).
- Text and JSON logs using Go's standard `log/slog` package.
- Signal-aware process cancellation.
- Stable exit codes for success, runtime failures, usage errors, and cancellation.
- Unit tests, Makefile tasks, and GitHub Actions CI.

## Requirements

- Go 1.23 or newer.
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
├── docs/architecture.md
├── scripts/
│   ├── build.ps1
│   └── build.sh
├── internal/
│   ├── buildinfo/buildinfo.go
│   ├── cli/
│   │   ├── exitcode.go
│   │   ├── exitcode_test.go
│   │   ├── root.go
│   │   └── root_test.go
│   └── logging/
│       ├── logger.go
│       └── logger_test.go
├── .gitignore
├── CONTRIBUTING.md
├── Makefile
├── go.mod
└── README.md
```

## Planned implementation sequence

1. **Foundation (included here):** CLI shell, logging, build information, errors, tests, and CI.
2. **Configuration:** YAML schema, environment selection, validation, and project initialization.
3. **Docker:** preflight checks, Buildx image builds, and immutable image tags.
4. **Amazon ECR:** AWS credential-chain integration, registry authentication, image push, and digest resolution.
5. **Amazon ECS:** task definition updates, service deployment, and stabilization monitoring.
6. **Reliability:** deployment history, explicit rollback, dry-run support, and production safeguards.

## Security notes

- Do not commit AWS credentials, `.env` files, certificates, or private keys.
- Use the AWS SDK credential chain and least-privilege IAM policies in the AWS integration phase.
- Deployment automation must not print secret values.
- Production deployment confirmation and safe rollback behavior will be implemented before production use.

## License

This project is distributed under the MIT License. See [LICENSE](LICENSE).
