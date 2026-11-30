SHELL := /bin/bash
.DEFAULT_GOAL := help

BIN        := wardrobe
PKG        := github.com/susaluj/wardrobe
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --verify -q HEAD 2>/dev/null || echo unknown)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w \
  -X $(PKG)/internal/version.Version=$(VERSION) \
  -X $(PKG)/internal/version.Commit=$(COMMIT) \
  -X $(PKG)/internal/version.BuildTime=$(BUILD_TIME)

IMAGE ?= wardrobe:$(VERSION)

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build the static binary into ./bin
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o bin/$(BIN) ./cmd/$(BIN)

.PHONY: run
run: ## Run locally on 127.0.0.1:8080 with ./data
	go run ./cmd/$(BIN)

.PHONY: fmt
fmt: ## gofmt all files
	gofmt -s -w .

.PHONY: vet
vet: ## go vet
	go vet ./...

.PHONY: lint
lint: vet i18n-check ## vet + i18n-check + golangci-lint (if installed)
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed on:"; gofmt -l .; exit 1; }
	@if command -v golangci-lint >/dev/null; then golangci-lint run ./...; else echo "golangci-lint not installed; skipping"; fi

.PHONY: test
test: ## Unit + integration tests with race detector and coverage profile
	go test -race -covermode=atomic -coverprofile=coverage.out ./...

.PHONY: cover
cover: test ## Print per-function coverage and total
	go tool cover -func=coverage.out | tail -25

.PHONY: cover-html
cover-html: test ## Open HTML coverage report
	go tool cover -html=coverage.out

.PHONY: fuzz
fuzz: ## Run the message parser fuzzer for 30s
	go test ./internal/i18n -run=^$$ -fuzz=FuzzParseMessage -fuzztime=30s

.PHONY: docker
docker: ## Build the container image
	docker build \
	  --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_TIME=$(BUILD_TIME) \
	  -t $(IMAGE) -t wardrobe:latest .

.PHONY: up
up: ## docker compose up (builds first)
	docker compose up --build -d

.PHONY: down
down: ## docker compose down (keeps the data volume)
	docker compose down

.PHONY: clean
clean: ## Remove build outputs
	rm -rf bin coverage.out
