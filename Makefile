.PHONY: all build run test test-race coverage fmt vet tidy check clean

BINARY := devops
PKG := ./cmd/devops

all: check build

build:
	go build -trimpath -o $(BINARY) $(PKG)

run:
	go run $(PKG) --help

test:
	go test ./...

test-race:
	go test -race ./...

coverage:
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

fmt:
	gofmt -w ./cmd ./internal

vet:
	go vet ./...

tidy:
	go mod tidy

check: fmt vet test

clean:
	go clean
