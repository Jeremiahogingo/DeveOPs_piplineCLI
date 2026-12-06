# Contributing

## Local checks

Run these commands before opening a pull request:

```bash
gofmt -w ./cmd ./internal
go vet ./...
go test ./...
go build ./cmd/devops
```

## Engineering conventions

- Keep `cmd/devops` limited to process startup and shutdown.
- Put application implementation under `internal/` until a stable public Go API is intentionally designed.
- Pass readers and writers to commands so output can be tested without a terminal.
- Wrap errors with context using `%w` when the original error should remain inspectable.
- Never log credentials, tokens, secret values, or full environment dumps.
- Add tests for new command behavior and error paths.
- Keep commands focused; orchestration belongs in services, not Cobra command callbacks.
