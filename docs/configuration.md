# Project configuration

The CLI reads a versioned YAML file named `devops.yaml` by default. Use
`--config path/to/file.yaml` to select another file.

## Create and validate

```sh
devops init
devops config validate
devops config validate --env staging
```

Use `devops init --force` only when you intend to replace an existing file.
The initializer refuses to overwrite an existing configuration by default.

## Schema

```yaml
version: 1

project:
  name: my-app

build:
  context: .
  dockerfile: Dockerfile
  target: runtime
  platform: linux/amd64
  timeout: 30m

aws:
  region: us-east-1
  profile: default # optional

ecr:
  repository: my-app
  push_timeout: 30m

ecs:
  cluster: my-app-cluster
  service: my-app-service
  container: app

deployment:
  wait_timeout: 10m
  require_clean_git: false
  history_file: .devops/deployments.jsonl
  require_confirmation: false
  lock_table: devops-deployment-locks
  lock_lease_duration: 2m

environments:
  staging:
    aws:
      region: eu-west-1
    ecs:
      cluster: my-app-staging
      service: my-app-staging
```

The top-level values form the base configuration. Environment entries override
only the fields they specify; blank or omitted values inherit from the base.
Boolean overrides are explicit, so `require_clean_git: false` can override a
base value of `true`.

## Validation behavior

- The schema version must match the CLI's supported version.
- Unknown YAML fields, duplicate keys, malformed YAML, and multiple YAML
  documents are rejected.
- Configuration input is limited to 1 MiB.
- All required base fields and all effective environments are validated.
- Build context and Dockerfile paths are configuration values; their filesystem
  existence is checked by the Docker build phase, not by static config parsing.
- The build timeout defaults to 30 minutes and can be overridden per invocation with `devops build --timeout`.
- The AWS profile is optional. Credentials and secrets must come from the AWS
  SDK credential chain, never from this YAML file.
- The ECR push timeout defaults to 30 minutes and can be overridden with
  `ecr.push_timeout` or the one-run `devops publish --timeout` flag.
- The ECS deployment wait timeout defaults to 10 minutes and can be overridden
  with `deployment.wait_timeout` or the one-run `devops deploy --timeout` flag.
- When `deployment.require_clean_git` is true, `devops deploy` requires a clean
  Git working tree before making AWS changes. The default is false.
- `deployment.history_file` selects the append-only JSON Lines ledger. The default
  is `.devops/deployments.jsonl`, created with owner-only permissions. Relative
  paths are resolved from the process working directory. Environment overrides
  may use separate files when operators need isolated histories.
- `deployment.require_confirmation` requires `--confirm` before a mutating
  deploy or rollback. The `production` environment always requires `--confirm`,
  even when this setting is false. Read-only `deploy --dry-run` does not require it.
- `deployment.lock_table` selects the DynamoDB table used to coordinate ECS
  mutations across CLI processes. It defaults to `devops-deployment-locks`.
  `deployment.lock_lease_duration` sets the renewable lease duration (default
  `2m`, minimum `30s`). Both settings can be overridden per environment.
  The table must be provisioned in the target AWS account and region; see
  [ecs.md](ecs.md#cross-process-deployment-lock).
- Publishing requires an existing ECR repository configured with `IMMUTABLE`
  image tag mutability; the CLI will not silently change repository settings.

See [examples/devops.yaml](../examples/devops.yaml) for a complete starter file.
