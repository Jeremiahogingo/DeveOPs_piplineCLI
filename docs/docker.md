# Docker integration

The Docker phase adds local environment checks and image building. It does not
publish to a registry.

## Prerequisites

- Docker Engine or Docker Desktop is installed and available on `PATH`.
- The Docker daemon is running and accessible to the current user.
- Docker Buildx is installed and enabled.
- The project contains the configured build context and Dockerfile.
- Git is available when using the default Git-derived image tag.

Run the preflight command before building:

```sh
devops doctor
```

It checks the Docker client and daemon versions, Buildx availability, build
context, Dockerfile, and platform. It does not build or alter containers.

## Build an image

```sh
devops build
```

The command reads the project config, resolves the selected environment, checks
Docker/Buildx, and runs a single-platform Buildx build with `--load` so the
image is available in the local Docker image store.

By default, the image name is derived from `project.name` and normalized to a
lowercase Docker repository name. The default tag is
`git-<first-12-characters-of-HEAD>`. This makes local builds traceable to a
source revision. When the build context is not in a Git checkout, provide an
explicit tag:

```sh
devops build --tag local-test
```

Additional examples:

```sh
devops build --env staging
devops build --tag release-candidate --no-cache
devops build --timeout 45m
devops --config ./deploy/devops.yaml build --env production
```

The timeout defaults to `build.timeout` in `devops.yaml` (30 minutes when
omitted). The `--timeout` flag overrides it for one invocation. Interrupts and
termination signals are propagated to the Docker process through Go contexts.

## Scope and guarantees

- Buildx is invoked with `--load`, so this implementation builds one selected
  platform at a time.
- Build output streams directly to the CLI output streams; it is not buffered
  into memory.
- The command never constructs a shell command string. Arguments are passed
  directly to the process runner.
- The Docker runner is an interface, so tests can verify exact arguments and
  failure behavior without a Docker daemon.
- A Git-derived local image tag is not a guarantee that a future registry will
  reject tag overwrites. The separate ECR publish workflow verifies strict
  immutable tags and records the pushed image digest.
- Image publishing is handled separately by `devops publish`; it consumes the
  local image created by this command. See [ecr.md](ecr.md).
- Multi-platform registry publishing and ECS deployment remain outside this
  command.
