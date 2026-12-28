# Contributing

Bug reports, backend compatibility fixes and measurement improvements are welcome.

1. Describe the behavior you want to change in an issue or pull request.
2. Keep changes focused and add tests for new behavior.
3. Run `make check` and `make config`.
4. For monitoring changes, run `make demo` then `make smoke` (requires `jq`),
   which checks the report, Prometheus targets, every dashboard query and
   Grafana provisioning. Stop it with `make down` afterward.

Go 1.25+ can run tests directly; Docker supplies the toolchain for Make targets.
CI runs formatting, `go mod tidy`, vet and race tests on Linux and macOS, and
cross-compiles release targets. It does not start the monitoring stack, so run
`make config`, `make demo` and `make smoke` locally for monitoring changes.

When reporting a problem, include OS/architecture, Docker/Compose versions,
inference engine/version, sanitized configuration, expected behavior, and relevant
logs. Remove API keys, private prompts, responses and personal data.

Measurements must name their source and units. Do not equate SSE events with
tokens, Docker Desktop resource usage with native macOS usage, or missing GPU
telemetry with zero utilization. Keep simulated results explicitly labeled.

Contributions are provided under this project's Apache-2.0 license.
