COMPOSE := docker compose
DEMO := $(COMPOSE) -f compose.yaml -f compose.demo.yaml
CONCURRENCY ?= 4
DURATION ?= 60s
MAX_TOKENS ?= 128
SLO_TTFT ?=
SLO_LATENCY ?=
CONCURRENCIES ?= 1 2 4 8
HOST_LISTEN ?= 0.0.0.0:9465
GOOS ?= $(shell uname -s | tr '[:upper:]' '[:lower:]')
GOARCH ?= $(shell uname -m | sed -e 's/arm64/arm64/' -e 's/aarch64/arm64/' -e 's/x86_64/amd64/')
SLO_ARGS = $(if $(SLO_TTFT),--slo-ttft "$(SLO_TTFT)") $(if $(SLO_LATENCY),--slo-latency "$(SLO_LATENCY)")
BENCH_ARGS = --concurrency $(CONCURRENCY) --duration $(DURATION) --max-tokens $(MAX_TOKENS) $(SLO_ARGS)
TOOLS := $(COMPOSE) --profile tools run --rm --no-deps tooling
SHARE_ARGS ?=
RESULTS ?=

.PHONY: help init up demo smoke bench sweep results share host build test check fmt config status logs down clean

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*## "} /^[a-z-]+:.*## / {printf "  %-12s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

init: ## Create local configuration without overwriting an existing file
	@test -f .env || cp .env.example .env

up: init ## Start monitoring and benchmark agent for your configured local server
	$(COMPOSE) up -d --build --wait --remove-orphans agent prometheus grafana
	@echo "Grafana: http://$$($(COMPOSE) port grafana 3000)/d/llm-overview"
	@echo "Prometheus: http://$$($(COMPOSE) port prometheus 9090)"

demo: init ## Start a model-free simulation and run a benchmark
	$(DEMO) up -d --build --wait agent simulator prometheus grafana
	$(MAKE) bench

smoke: ## Assert the demo stack end to end: report, Prometheus, dashboard queries, Grafana (needs jq)
	./scripts/smoke-test.sh

bench: ## Benchmark the running agent (CONCURRENCY=4 DURATION=60s MAX_TOKENS=128)
	$(COMPOSE) exec -T agent inference-o11y-lab bench $(BENCH_ARGS)

sweep: ## Run sequential benchmarks (CONCURRENCIES="1 2 4 8")
	@set -e; for concurrency in $(CONCURRENCIES); do \
		echo "=== concurrency=$$concurrency ==="; \
		$(COMPOSE) exec -T agent inference-o11y-lab bench --concurrency "$$concurrency" --duration "$(DURATION)" --max-tokens "$(MAX_TOKENS)" $(SLO_ARGS); \
	done

results: ## Copy persistent JSON benchmark reports into ./results
	@mkdir -p results
	$(COMPOSE) cp agent:/results/. ./results/

share: ## Generate a Markdown summary from local results (RESULTS="..." SHARE_ARGS="...")
	$(COMPOSE) --profile tools run --rm --no-deps --user "$$(id -u):$$(id -g)" -e GOCACHE=/tmp/go-build -e GOPATH=/tmp/go tooling go run ./cmd/inference-o11y-lab share $(SHARE_ARGS) $(RESULTS)

build: ## Build a native binary using Docker's Go toolchain; no local Go needed
	$(TOOLS) env CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -o bin/inference-o11y-lab ./cmd/inference-o11y-lab

host: build ## Run the native CPU/RAM/swap exporter in the foreground (Ctrl-C to stop)
	./bin/inference-o11y-lab host --listen "$(HOST_LISTEN)"

test: ## Run Go tests, including SSE, concurrency, persistence and simulator integration
	$(TOOLS) go test ./...

check: ## Run formatting, vet and race tests (installs GCC only in the ephemeral tools container)
	$(TOOLS) sh -ec 'test -z "$$(gofmt -l cmd internal)"; go vet ./...; apk add --no-cache gcc musl-dev; CGO_ENABLED=1 go test -race ./...'

fmt: ## Format Go source files
	$(TOOLS) gofmt -w cmd internal

config: init ## Validate production and demo Compose configurations without printing secrets
	$(COMPOSE) config --quiet
	$(DEMO) config --quiet
	$(COMPOSE) run --rm --no-deps --entrypoint promtool prometheus check config /etc/prometheus/prometheus.yml

status: ## Show containers and their health
	$(COMPOSE) -f compose.yaml -f compose.demo.yaml ps

logs: ## Follow service logs
	$(COMPOSE) -f compose.yaml -f compose.demo.yaml logs -f --tail=100

down: ## Stop all services, preserving benchmark reports and monitoring history
	$(DEMO) down --remove-orphans

clean: ## Delete this stack's containers and volumes, after explicit confirmation
	@test "$(CONFIRM)" = "yes" || (echo "This deletes stored metrics, dashboards and benchmark reports. Use make clean CONFIRM=yes"; exit 1)
	$(DEMO) --profile tools down --volumes --remove-orphans
