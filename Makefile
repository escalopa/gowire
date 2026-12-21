GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION   := v1.11.0

GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

.DEFAULT_GOAL := check

.PHONY: check
check: tidy-check lint test ## Run everything CI runs (except the OS matrix)

.PHONY: build
build: ## Build the gowire binary into ./bin
	go build -trimpath -o bin/gowire ./cmd/gowire

.PHONY: test
test: ## Run tests with the race detector and coverage
	go test -race -shuffle=on -coverprofile=coverage.out ./...

.PHONY: lint
lint: ## Run golangci-lint
	$(GOLANGCI_LINT) run ./...

.PHONY: fmt
fmt: ## Format code
	$(GOLANGCI_LINT) fmt ./...

.PHONY: tidy-check
tidy-check: ## Fail if go.mod or go.sum are not tidy
	go mod tidy -diff

.PHONY: vuln
vuln: ## Scan for known vulnerabilities
	$(GOVULNCHECK) ./...

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'
