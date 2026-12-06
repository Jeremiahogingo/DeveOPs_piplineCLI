#!/usr/bin/env sh
set -eu

VERSION="${VERSION:-0.1.0-dev}"
OUTPUT="${OUTPUT:-devops}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || printf 'unknown')"
BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
MODULE="github.com/jeremiahogingo/devops-pipeline-cli/internal/buildinfo"

printf 'Building DevOps Pipeline CLI %s (%s)\n' "$VERSION" "$COMMIT"
go build -trimpath \
  -ldflags "-X ${MODULE}.Version=${VERSION} -X ${MODULE}.Commit=${COMMIT} -X ${MODULE}.BuildDate=${BUILD_DATE}" \
  -o "$OUTPUT" ./cmd/devops
printf 'Build complete: %s\n' "$OUTPUT"
