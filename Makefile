# The checks themselves are in ci/run.sh; "make" lists the targets.
.DEFAULT_GOAL := help
.PHONY: help ci quick lint test adapter race fuzz linux amd64 fmt build install bench load

help: ## Show this list
	@awk -F ':.*## ' '/^[a-z0-9]+:.*## / { printf "  make %-9s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

ci: ## Run all checks, about 4 minutes, needs Docker
	@ci/run.sh

quick: ## Run lint, test and adapter, about 20 seconds
	@ci/run.sh quick

lint: ## Check formatting and run go vet, also for Linux and Windows
test: ## Run the tests
adapter: ## Run the tests of the adapters for thinking-core
race: ## Run the tests with the race detector
fuzz: ## Fuzz every target for 10 seconds
linux: ## Run the tests in a Linux container, needs Docker
amd64: ## Run the tests on an amd64 kernel in virtual machines, needs Docker
lint test adapter race fuzz linux amd64:
	@ci/run.sh $@

fmt: ## Format the code
	gofmt -w .

build: ## Build ./gpy
	go build -trimpath -o gpy ./cmd/gpy

install: ## Install the gpy command
	go install ./cmd/gpy

bench: ## Run the benchmarks
	go test -run '^$$' -bench . .

load: ## Run the load test for 30 seconds
	GPY_LOAD=30s go test -run '^TestLoad$$' -v .
