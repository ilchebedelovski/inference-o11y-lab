# inference-o11y-lab

A local inference lab for **Lemonade**, **llama-server**, and other
OpenAI-compatible streaming servers. Generate concurrent load with Go, measure
user-visible performance with Prometheus, and compare configurations in Grafana.

The inference server runs **natively** so it can use Metal, CUDA, ROCm, or your
chosen backend. Docker Compose runs only the monitoring and benchmarking stack.
No model downloads, paid API, Python, or local Go installation are required for
the demo.

```mermaid
flowchart TD
    Go[Go streaming load generator] --> API[Native Lemonade / llama-server]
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
- For real measurements: a running OpenAI-compatible inference server and an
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
- **Login:** `admin` / `local-admin-change-me` (change in `.env` before first start).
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

```sh
make init
# Edit .env to match your running server and model.
make up
make bench CONCURRENCY=4 DURATION=60s MAX_TOKENS=128
```

`make up` replaces the demo agent configuration and removes the simulator.
`make bench` always uses the **currently running agent's** configuration; after
editing `.env`, run `make up` again. `make demo` intentionally overrides your
server, model, backend label and API key for the agent, but never changes `.env`.

Example configuration:

```dotenv
API_BASE_URL=http://host.docker.internal:8000/api/v1
METRICS_URL=http://host.docker.internal:8000/metrics
MODEL=your-installed-model-id
BACKEND_LABEL=lemonade-metal-q4
REQUEST_TIMEOUT=120s
API_KEY=
```

Use the **full API prefix**, without `/chat/completions`. Defaults vary by
Lemonade release: older deployments commonly use port `8000` and `/api/v1`;
newer releases document port `13305` and `/v1`. Verify against your installation:

```sh
curl http://localhost:8000/api/v1/models
# Or: curl http://localhost:13305/v1/models
```

Copy an exact installed model ID into `MODEL`. `API_KEY`, if set, is sent as a
Bearer token for both inference and backend metrics. The backend metrics URL is
independent of the API prefix; it may include a `?model=...` query for llama.cpp
router deployments.

### Direct llama-server

Start your own native server, for example:

```sh
llama-server -m /path/to/model.gguf --alias local-model --metrics --port 8080
```

Then set:

```dotenv
API_BASE_URL=http://host.docker.internal:8080/v1
METRICS_URL=http://host.docker.internal:8080/metrics
MODEL=local-model
BACKEND_LABEL=llamacpp-metal-q4
```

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
| `llm_tpot_seconds` | Estimated per-request time per output token: content arrival span / (`completion_tokens` - 1), only for >1 reported tokens and a measurable content span |
| `llm_tokens_total` | Actual server-reported input/output usage for successful requests |
| `llm_usage_missing_total` | Successful streams without usage; token rates exclude these |
| `llm_benchmark_running` | Whether the agent is running a benchmark |
| `llm_host_*` | Native CPU, memory, swap and probe health |

Important semantics:

- **An SSE chunk is not a token.** The client requests
  `stream_options.include_usage=true`. Missing usage is never approximated with
  chunks, words or characters. A compatible server can omit usage and still
  provide latency measurements. A server that rejects `stream_options` needs a
  compatible version; HTTP errors are surfaced, not silently retried with
  different request semantics.
- Token throughput in Grafana is `rate()` over **completed-request** counters;
  it can be bursty for long generations. JSON reports use reported output tokens
  divided by total wall time, **including drain time**. Neither is the backend's
  internal per-sequence decode speed.
- TPOT is an **arrival-based estimate**, not exact inter-token latency.
  Coalesced chunks, buffering and hidden reasoning tokens affect it.
  Streams delivered in a single content event have no measurable content span
  and are excluded from TPOT, rather than reporting zero time per token.
- The generator uses a **closed-loop**, fixed-concurrency workload. Duration
  stops scheduling new requests; active requests finish or hit `REQUEST_TIMEOUT`.
  This is not a fixed arrival-rate test and does not remove coordinated omission.
- Streams must contain generated content and `[DONE]`; malformed JSON, truncated
  streams, HTTP failures, upstream stream errors and timeouts count as failures.
  Failed requests do not enter successful latency histograms or usage totals.
  JSON reports include failure categories; CLI benchmarks exit nonzero if any
  request failed. Reports are saved even for failed runs.
- JSON percentiles are exact nearest-rank percentiles of successful samples.
  Grafana percentiles are histogram estimates over the selected rate window.
  Empty report distributions have `count: 0`; their zero values are **not**
  measurements. No dashboard zero-fill hides missing telemetry.
- Model, backend and concurrency labels allow comparisons across runs.
  Metrics reset when the agent restarts; Prometheus keeps historical samples.
  Run IDs are stored in JSON only, avoiding unbounded per-run metric labels.
- Native backend metrics are proxied unchanged at `/backend-metrics`. Their
  scrape can fail independently of benchmark execution. Older Lemonade versions
  may not expose Prometheus metrics; client and host measurements still work.
  Cache reuse is not KV-cache memory occupancy, and unsupported scheduler/cache
  internals are not fabricated.

## Comparing backend configurations

1. Pick a model/quantization, fixed prompt, context size and output limit.
2. Warm the model with a separate run. Cold runs include model load and prefill.
3. Use a descriptive `BACKEND_LABEL`, e.g. `metal-q4-batch512-flash`.
4. Run `make up`, then a concurrency sweep. Export results.
5. Change **one** native engine setting, update the label, and repeat.
6. Compare sustained token throughput against p95 TTFT/latency, errors, RAM and
   swap. Increasing concurrency is not a win if interactive latency collapses.

Keep the machine on the same power mode and close unrelated workloads.
Monitoring, Docker and the load generator consume some resources too.
The default prompt is deliberately repeated, so prefix caching can improve warm
runs. Set `PROMPT` to a representative workload and control cache state when
comparing configurations. This project does not automatically change batching,
thread counts, KV-cache sizes or backend settings.

Reports are stored in a named volume and contain timestamps, model/backend,
concurrency, output limit, counts, latency summaries and token throughput.
They exclude prompts, API keys, response content and server URLs. Record hardware,
engine version, quantization, prompt identity, context settings and cache state
alongside your exported results when publishing comparisons.

## Share benchmark results

```sh
make results                        # copy reports from the running agent, if needed
make share                          # latest local report by start time
make share RESULTS="results/run1.json results/run2.json" \
  SHARE_ARGS='--context "M2 Max; llama.cpp; Q4; warm cache"'
```

`make share` creates `results/share/comparison.png` (1600 x 900, suitable for
social posts) and `results/share/summary.md` (a GitHub-ready table referencing
the PNG). It overwrites these two files on subsequent runs. Copy them elsewhere
to keep or publish them; `results/` is Git-ignored. Attach the PNG on X or
include both files in a GitHub issue, discussion, or repository. Sharing is
manual; nothing is uploaded. You can compare up to four explicitly selected
reports, in the order provided. Use real report filenames from `results/`; the
example names are placeholders. Local reports can be shared without a running
agent. The tooling container needs network access to download Go dependencies.

The card compares reported output throughput and p95 time to first token; the
Markdown includes workload settings, failures, missing usage and latency
summaries. Missing measurements appear as N/A, and throughput is partial when
some successful requests lack usage. Results do not automatically include
hardware, engine version, quantization, prompt identity, context length, or
cache state. Include those details using `--context` or edit the Markdown; never
put secrets or private prompts in shareable context. Keep workloads comparable
and review the generated files before publishing. Grafana remains the source
for time-series, host and backend metrics.

For static rendering this project uses [Gonum Plot](https://github.com/gonum/plot)
(BSD-3-Clause). [go-echarts](https://github.com/go-echarts/go-echarts) (MIT)
focuses on interactive HTML, while [go-chart](https://github.com/wcharczuk/go-chart)
(MIT) is archived. Gonum supports headless PNG generation without a browser.

## Development

```sh
make test     # Go tests, no local Go needed
make check    # gofmt check, go vet, race tests
make config   # Compose validation + promtool
make build    # native binary in ./bin/
make fmt
```

`make check` installs GCC only inside an ephemeral tooling container for Go's
race detector. The standard library implements HTTP streaming and worker
coordination; Prometheus's Go client and gopsutil provide telemetry, and Gonum
Plot renders shareable cards.

With Go 1.25+ installed, native development also works:

```sh
go test -race ./...
go build -o bin/inference-o11y-lab ./cmd/inference-o11y-lab
API_BASE_URL=http://localhost:8000/api/v1 \
METRICS_URL=http://localhost:8000/metrics \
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
  panels: verify `METRICS_URL`, native `--metrics`, authentication and version.
- Pinned container and Go module versions make the baseline reproducible.
  Review and update them regularly; this is not a hardened production deployment.

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md). Licensed under [Apache-2.0](LICENSE).
Lemonade, llama.cpp, Grafana and Prometheus are independent upstream projects;
their names describe compatibility, not affiliation.

API references: [Lemonade](https://lemonade-server.ai/docs/api/lemonade/) and
[llama-server](https://github.com/ggml-org/llama.cpp/tree/master/tools/server).
