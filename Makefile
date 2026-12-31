GOLANGCI_LINT = go tool -modfile tools/go.mod github.com/golangci/golangci-lint/v2/cmd/golangci-lint

.PHONY: lint
lint: golangci-lint

.PHONY: lint-fix
lint-fix: golangci-lint-fix

.PHONY: test
test: ## Run all tests except validation helper (due to known issues)
	go test ./... -shuffle on -v -race

.PHONY: test-short
test-short: ## Run tests, skipping the ones that spawn the Go toolchain
	go test ./... -short -shuffle on -race

.PHONY: golden-update
golden-update: ## Regenerate golden test files under testdata/
	go test ./internal/mutation ./internal/report ./internal/ci ./pkg/gomu -update
	go test ./internal/execution/overlayverdicts -run '^TestOverlay_' -update
	go test ./internal/schemata -run '^TestOwnBuild_' -update
	go test ./internal/schemata/internal/ownbuild -run '^TestOwnBuild_HeaderStatements$$' -update

.PHONY: golangci-lint
golangci-lint: ## Run golangci-lint over the codebase.
	${GOLANGCI_LINT} run ./... --timeout 5m -v ${GOLANGCI_LINT_EXTRA_ARGS}

.PHONY: golangci-lint-fix
golangci-lint-fix: GOLANGCI_LINT_EXTRA_ARGS := --fix
golangci-lint-fix: golangci-lint ## Run golangci-lint over the codebase and run auto-fixers if supported by the linter

.PHONY: scaffold-mutator
scaffold-mutator: ## Generate a new mutator (usage: make scaffold-mutator MUTATOR=bitwise)
	go run cmd/scaffold/main.go -mutator=$(MUTATOR)

.PHONY: generate-registry
generate-registry: ## Generate mutation registry from existing mutators
	cd internal/mutation && go generate

.PHONY: fmt
fmt: ## Format code with golangci-lint
	${GOLANGCI_LINT} fmt ./...

.PHONY: fmt-diff
fmt-diff: ## Show code formatting differences
	${GOLANGCI_LINT} fmt --diff ./...
