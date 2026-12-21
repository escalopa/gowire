GOLANGCI_LINT_VERSION := v2.16.0
GOVULNCHECK_VERSION   := v1.11.0
TS_VERSION            := 7.1.2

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

.PHONY: schema
schema: ## Refresh the vendored protocol schema from the typescript npm package (TS_VERSION)
	curl -fsSL "$$(npm view typescript@$(TS_VERSION) dist.tarball)" \
		| tar -xzO package/schemas/contentmapper.schema.json \
		> internal/protocol/protocoltest/schema/contentmapper.schema.json
	@echo "Updated from typescript@$(TS_VERSION); update the version in internal/protocol/protocoltest/schema/README.md too."

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-12s %s\n", $$1, $$2}'
