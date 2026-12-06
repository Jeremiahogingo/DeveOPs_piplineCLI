# Foundation architecture

This document describes the initial repository foundation. It deliberately separates the CLI shell from the deployment capabilities that will be added in later phases.

## Current foundation

```text
cmd/devops/main.go
    |
    +--> signal-aware process lifecycle
    +--> default structured logger
    +--> internal/cli.NewRootCmd
              |
              +--> Cobra root command
              +--> global logging flags
              +--> version command
              +--> usage/runtime exit-code mapping
```

### Package responsibilities

- `cmd/devops`: process entry point, signal handling, and process exit.
- `internal/cli`: Cobra command tree, command streams, and CLI exit-code conventions.
- `internal/logging`: structured text/JSON logging based on Go's `log/slog`.
- `internal/buildinfo`: version, commit, and build-date metadata.

The `internal` directory prevents downstream Go modules from importing implementation packages as public APIs.

## Command behavior

- `devops` displays help.
- `devops help` displays Cobra-generated help.
- `devops version` displays build metadata.
- `devops --version` displays build metadata.
- `--log-level` accepts `debug`, `info`, `warn`, or `error`.
- `--log-format` accepts `text` or `json`.

## Exit codes

| Code | Meaning |
| ---: | --- |
| 0 | Success |
| 1 | Runtime or unexpected failure |
| 2 | Invalid command usage or configuration of CLI flags |
| 130 | Context cancellation / interrupt |

## Next implementation boundary

The next phase should add configuration types, YAML loading, validation, and `devops init` / `devops config validate`. Docker and AWS packages should be introduced only when their respective phases begin. This keeps the foundation buildable and avoids shipping empty placeholder packages that appear functional but are not.
