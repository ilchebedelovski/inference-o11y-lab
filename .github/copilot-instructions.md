# Project goal

This project is an inference performance and tuning lab. Its purpose is to
find and explain measurable improvements, using Grafana and benchmark reports
to compare an unchanged baseline with tuned configurations.

- Use the already-running Lemonade server as the starting point for the
  current benchmarking workflow; a separately started llama-server is not
  required. Preserve compatibility with other backends for future experiments.
- Hardware, model, backend, workload and tuning options can all vary across
  experiments; the project is not limited to Apple Silicon or Qwen. Control
  variables within each comparison, and disclose any changes that prevent a
  clean like-for-like comparison.
- Proactively suggest prioritized, testable configuration, engine and backend
  changes that could improve inference performance. Explain the mechanism,
  expected effect, trade-offs, verification and rollback; never promise a win.
- For a tuning series, hold hardware, model artifact and workload fixed where
  possible. Record effective settings, versions, cache state and any
  unavoidable differences. Changing the model or quantization is a separate
  experiment, not an engine-only comparison.
- Establish and retain an unchanged baseline, then change one primary variable
  at a time and repeat measurements. Compare throughput, TTFT and end-to-end
  latency alongside errors, resource use and task quality; improvements must
  not be assumed from one number or a single run.
- Use Grafana to investigate client, backend and host behavior, and JSON
  reports for per-run statistics. Distinguish missing metrics from zeros,
  backend last-request gauges from benchmark distributions, and simulator
  results from real inference. State uncertainty and measurement limitations.
- Teach what each change and metric means. Present concrete baseline-versus-
  tuned results for possible social sharing only after they are measured and
  reviewed; do not invent improvements or publish without approval.
- The user reviews and makes inference tuning changes themselves. Do not apply
  those changes on their behalf. Provide step-by-step guidance, verification
  and a rollback plan; stop if the original configuration cannot be restored
  confidently. Benchmark load and model reloads can affect other users of the
  machine: do not run load, download models or install backends without
  permission.

## Result records

Keep raw JSON reports and local investigation records in Git-ignored `results/`.
For every round and run, use one Markdown table with the exact field names and
order below. Keep this schema consistent across rounds and generated summaries;
announce new measurements or configuration fields before changing it. Preserve
historical evidence, label unavailable or unrecorded values explicitly, and
include errors, exceptions, uncertainty and other challenges rather than
omitting failed work. Never substitute backend last-request gauges for benchmark
distributions. Do not generate PNG result cards.

| Field | Value |
| --- | --- |
| Round / status |  |
| Run / UTC |  |
| Evidence / context |  |
| Hardware |  |
| Model / artifact |  |
| Backend / version |  |
| Configuration |  |
| Workload / cache state |  |
| Load / wall (s) |  |
| Requests ok / failed / missing usage |  |
| Reported input / output tokens |  |
| Output throughput (tokens/s) |  |
| Client TTFT p50 / p95 (s; samples) |  |
| Client latency p50 / p95 (s; samples) |  |
| Estimated TPOT p50 / p95 (s; samples) |  |
| Content span p50 / p95 (s; samples) |  |
| SLO / goodput |  |
| Backend last-request speed / TTFT / cache |  |
| Host RAM / swap |  |
| Output quality |  |
| Errors / challenges |  |
