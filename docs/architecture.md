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

The next phase should add Amazon ECS deployment: task-definition image
updates must use the ECR digest (not a mutable tag), register revisions, update
services, monitor rollout stability, and report the deployed task definition.
ECS orchestration should remain independent of the Docker and ECR clients.
