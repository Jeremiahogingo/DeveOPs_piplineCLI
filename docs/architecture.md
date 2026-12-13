# Application architecture

The repository is organized around small packages with explicit ownership.
Cobra handlers remain thin adapters: configuration loading, validation and
initialization live in `internal/config`, not in command callbacks.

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
              |      +--> Config.ResolveEnvironment (optional --env)
              |
              +--> version
```

## Package responsibilities

- `cmd/devops`: process entry point, signal handling and process exit.
- `internal/cli`: Cobra command tree, command streams and exit-code conventions.
- `internal/config`: versioned configuration types, strict YAML parsing,
  defaults, aggregated validation, environment resolution and starter-file
  generation.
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

No credentials or secret values belong in `devops.yaml`. AWS credentials will
be resolved by the SDK credential chain in the AWS integration phase.

## Command behavior

- `devops` displays help.
- `devops version` and `devops --version` display build information.
- `devops init` creates a starter `devops.yaml`; it refuses to overwrite by
  default, and `--force` explicitly permits replacement.
- `devops config validate` validates the selected configuration file.
- `devops config validate --env staging` validates and resolves a named
  environment.
- `--config path/to/file.yaml` selects a non-default configuration file.
- `--log-level` accepts `debug`, `info`, `warn` or `error`.
- `--log-format` accepts `text` or `json`.

## Exit codes

| Code | Meaning |
| ---: | --- |
| 0 | Success |
| 1 | Runtime or unexpected failure |
| 2 | Invalid command usage or invalid project configuration |
| 130 | Context cancellation / interrupt |

## Next implementation boundary

The next phase can add Docker preflight and Buildx integration. Docker-specific
filesystem checks (for example, whether the configured Dockerfile exists) belong
in that phase, not in the static YAML parser. ECR and ECS clients should remain
separate packages introduced only when their respective phases begin.
