# Inference observability lab

A local inference lab using **Lemonade** as its starting point. Generate
concurrent load with Go, measure user-visible performance with Prometheus, and
compare configurations in Grafana. Other compatible servers remain supported.

The goal is to **improve inference performance through measurement**: establish
an unchanged baseline, test targeted configuration or backend changes, and
compare the results and trade-offs on the same hardware and model where
possible. Grafana makes the evidence visible.

The inference server runs **natively** so it can use Metal, CUDA, ROCm, or your
chosen backend. Docker Compose runs only the monitoring and benchmarking stack.
No model downloads, paid API, Python, or local Go installation are required for
the demo.

```mermaid
flowchart TD
    Go[Go streaming load generator] --> API[Native Lemonade server]
    API --> Engine[Scheduler / batching / KV cache / inference engine]
    Engine --> Hardware[Local CPU / GPU / unified memory]
    Go --> P[Prometheus]
    API -->|optional native metrics via agent| P
    Host[Native Go CPU / RAM / swap exporter] --> P
    P --> G[Grafana]
```

## Requirements

- Docker Engine + Compose v2.20 or newer, or Docker Desktop on macOS/Windows.
- Make and a POSIX shell. On Windows, use WSL2 for the Makefile.
- For the primary real-inference workflow: a running Lemonade server and an
  installed model. This project does not install or tune the inference engine.

## 1. Try it without a model

```sh
make demo
```

This builds the Go app, starts Grafana, Prometheus, a benchmark agent, and a
**synthetic SSE simulator**, waits for healthy services, then runs a 60-second
benchmark at concurrency 4. The simulator has two inference slots, a 150 ms
prefill delay, a 20 ms inter-token delay, and at most 128 synthetic output tokens.
Its fixed prompt usage (24 tokens) and generated content are **not real model
measurements**.

- **Grafana:** <http://localhost:3000/d/llm-overview>
- **Login:** `admin` / `local-admin-change-me`
- **Prometheus:** <http://localhost:9090>

The dashboard is provisioned automatically. Give Prometheus a few scrapes to
populate rate panels. The `host` scrape target is expected to be down until you
start the native exporter.

```sh
make demo DURATION=20s MAX_TOKENS=32  # shorter smoke test
make sweep CONCURRENCIES="1 2 4 8" DURATION=60s
make results                       # copy JSON reports into ./results/
make down                          # preserves reports and monitoring history
```

Run `make help` for all commands. Containers restart unless stopped; `make down`
stops them. To delete this stack's stored data, explicitly run
`make clean CONFIRM=yes`. Export reports first.

## 2. Connect your local Lemonade server

The benchmark sends streaming chat-completion requests to your running
Lemonade API and collects its available metrics. It does **not** start or
configure the inference server. Lemonade can use llama.cpp as a backend;
running a separate `llama-server` is not required.

```sh
make init
# Edit .env to match your running server and model.
make up
make bench CONCURRENCY=1 DURATION=60s MAX_TOKENS=128
make results
```

`make bench` generates real inference traffic. Start with an unchanged
configuration and an available machine; record the effective settings and
repeat measurements before comparing a tuning change.

`make up` replaces the demo agent configuration and removes the simulator.
`make bench` always uses the **currently running agent's** configuration; after
editing `.env`, run `make up` again. `make demo` intentionally overrides your
server, model, backend label and API key for the agent, but never changes `.env`.

Example configuration:

```dotenv
API_BASE_URL=http://host.docker.internal:13305/v1
METRICS_URL=http://host.docker.internal:13305/metrics
MODEL=your-installed-model-id
BACKEND_LABEL=lemonade-metal-q4
REQUEST_TIMEOUT=120s
API_KEY=
```

Use the **full API prefix**, without `/chat/completions`. Verify the endpoint
against your installation:

```sh
curl --fail --silent --show-error http://localhost:13305/v1/models
```

Copy an exact installed model ID into `MODEL`. `API_KEY`, if set, is sent as a
Bearer token for both inference and backend metrics. The backend metrics URL is
independent of the API prefix; it may include a `?model=...` query for llama.cpp
router deployments.

### Container-to-host networking

`localhost` inside the agent is the **container**, not your machine. Use
`host.docker.internal` for a native inference server.

Docker Desktop normally forwards this name to the host. On Linux, Compose adds
the `host-gateway` mapping, but the inference server must listen on an address
reachable from the Docker bridge, not only `127.0.0.1`. Some Docker Desktop
configurations require this too. Bind to a specific reachable host interface
where possible, or use `0.0.0.0` with firewall restrictions and authentication.
Do not expose an unauthenticated inference server to an untrusted network.

## 3. Monitor the actual local machine

In another terminal:

```sh
make host
```

This cross-compiles a native Go binary using Docker and runs it **outside**
Docker. It exports CPU utilization, physical memory and swap on port `9465`.
On macOS this measures macOS, **not Docker Desktop's Linux VM**. Stop with Ctrl-C.
The host exporter is intentionally a separate foreground process, not a hidden
daemon, and is not stopped by `make down`.

The Make target binds `0.0.0.0:9465` so containers can reach it. It is an
unauthenticated, read-only resource endpoint: restrict access with your firewall.
Use `make host HOST_LISTEN=127.0.0.1:9465` if your Docker Desktop can reach
loopback-bound services. When invoked directly, `./bin/inference-o11y-lab host` defaults to
loopback. Prometheus expects this exporter on port `9465`; update its
configuration if you change the port.

Apple Silicon uses **unified memory**. Used RAM is OS-dependent accounting, not
dedicated GPU VRAM or macOS memory pressure. The generic exporter does **not**
claim to measure Metal GPU utilization, power, thermals or per-process GPU memory.
The dashboard displays genuine Lemonade GPU metrics only when the installed
server/hardware provides them. Privileged tools such as `powermetrics` are not
run automatically.

## What is measured

| Metric | Meaning |
| --- | --- |
| `llm_requests_total` | Completed requests, labeled by `model`, `backend`, `concurrency`, `status` |
| `llm_requests_in_flight` | Active streaming requests |
| `llm_request_duration_seconds` | Successful request latency, before HTTP dispatch through `[DONE]` |
| `llm_ttft_seconds` | Time to first nonempty generated content/reasoning/tool delta; role-only events do not count |
| `llm_content_span_seconds` | Time between first and last content arrival, when a measurable span exists |
| `llm_tpot_seconds` | Estimated per-request time per output token: content arrival span / (`completion_tokens` - 1), only for >1 reported tokens and a measurable content span |
| `llm_tokens_total` | Actual server-reported input/output usage for successful requests |
| `llm_usage_missing_total` | Successful streams without usage; token rates exclude these |
| `llm_benchmark_running` | Whether the agent is running a benchmark |
| `llm_host_*` | Native CPU, memory, swap and probe health |

JSON reports also include successful requests/sec and input/output tokens/sec.
Optionally set per-request TTFT and/or end-to-end limits to measure goodput:

```sh
make bench SLO_TTFT=500ms SLO_LATENCY=5s
```

Goodput is successful requests meeting all configured limits per wall second;
limits and counts are saved in the report. SLOs are disabled by default.

Key details:

- Token counts come from server-reported usage, not SSE chunks. Missing usage
  makes token rates partial. Reported rates include request drain time.
- TPOT is an arrival-based estimate, not exact inter-token latency. It uses
  first-to-last content arrival; end-to-end latency includes time until `[DONE]`.
  Streams with only one content event have no measurable content span or TPOT.
- The workload uses fixed, closed-loop concurrency; active requests drain after
  scheduling stops. Failed requests are excluded from latency and token totals.
- Report percentiles use nearest-rank; Grafana uses histogram estimates.
  An empty distribution is not a zero-latency measurement.

## Comparing backend configurations

Use a representative prompt and consistent workload. Set a descriptive
`BACKEND_LABEL`, run `make up` and `make sweep`, then change one engine setting
and repeat. Compare throughput, latency, errors and resource usage; record the
hardware, engine version, quantization and cache state. The repeated prompt can
benefit from prefix caching, so compare cold and warm runs separately.

For more guidance, see Modular's [inference metrics](https://handbook.modular.com/llm-inference-basics/llm-inference-metrics/)
and [benchmarking](https://handbook.modular.com/inference-optimization/llm-performance-benchmarks/) handbook.

## Development

```sh
make test     # Go tests, no local Go needed
make check    # gofmt check, go vet, race tests
make config   # Compose validation + promtool
make smoke    # after make demo: assert report, Prometheus, dashboard queries, Grafana (needs jq)
make build    # native binary in ./bin/
make fmt
```

`make check` installs GCC only inside an ephemeral tooling container for Go's
race detector. The standard library implements HTTP streaming and worker
coordination; Prometheus's Go client and gopsutil provide telemetry.

With Go 1.25+ installed, native development also works:

```sh
go test -race ./...
go build -o bin/inference-o11y-lab ./cmd/inference-o11y-lab
API_BASE_URL=http://localhost:13305/v1 \
METRICS_URL=http://localhost:13305/metrics \
MODEL=your-model BACKEND_LABEL=metal ./bin/inference-o11y-lab agent --listen 127.0.0.1:9464
# Another terminal:
./bin/inference-o11y-lab bench --concurrency 4 --duration 60s --max-tokens 128
```

The binary reads process environment variables; **only Compose reads `.env`**.
The agent exposes `/metrics`, `/backend-metrics`, `/healthz`, and a synchronous
`POST /benchmark` controller. Only one benchmark is allowed at a time (HTTP 409
otherwise). Do not expose the control port to an untrusted network.

## Operational notes

- Grafana, Prometheus and the agent's published ports bind to `127.0.0.1`.
  `.env` can override ports. Grafana credentials apply when its data volume is
  first initialized; changing the variable does not reset an existing password.
- `.env`, native binaries and exported results are ignored by Git. Never commit
  credentials or private prompts. Container administrators can inspect environment
  variables; this setup is for a trusted local machine, not a multi-tenant host.
- Prometheus retains up to seven days / 2 GB of time-series data. JSON reports
  accumulate until you remove them or explicitly clean the stack.
- `make logs` shows service errors; Prometheus **Status → Target health** shows
  scrape failures. No token panels: check `llm_usage_missing_total`. No backend
  panels: verify `METRICS_URL`, metrics availability, authentication and version.
- Pinned container and Go module versions make the baseline reproducible.
  Review and update them regularly; this is not a hardened production deployment.

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md). Licensed under [Apache-2.0](LICENSE).
Lemonade, llama.cpp, Grafana and Prometheus are independent upstream projects;
their names describe compatibility, not affiliation.

API references: [Lemonade](https://lemonade-server.ai/docs/api/lemonade/) and
[llama-server](https://github.com/ggml-org/llama.cpp/tree/master/tools/server).
