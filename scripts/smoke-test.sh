#!/usr/bin/env bash
# End-to-end checks for the simulated stack started by `make demo`.
# Requires docker compose, curl and jq. Validates the newest JSON report,
# Prometheus scraping, every Grafana dashboard query and Grafana provisioning.
set -euo pipefail

compose=(docker compose -f compose.yaml -f compose.demo.yaml)
# Metrics that the simulated stack cannot produce: the native host exporter,
# Lemonade-only gauges, and a counter that only exists after missing usage.
optional_metrics='llm_host_|lemonade_|llm_usage_missing_total'
results_dir=${SMOKE_RESULTS_DIR:-results}
failures=0

pass() { printf 'ok   %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*" >&2; failures=$((failures + 1)); }
endpoint() { "${compose[@]}" port "$1" "$2" | tail -n 1; }

prom="http://$(endpoint prometheus 9090)"
grafana="http://$(endpoint grafana 3000)"
password=$(sed -n 's/^GRAFANA_ADMIN_PASSWORD=//p' .env 2>/dev/null | tail -n 1)
grafana_auth="admin:${password:-local-admin-change-me}"

promql() { curl -fsS -G "$prom/api/v1/query" --data-urlencode "query=$1"; }

echo "== Benchmark report"
mkdir -p "$results_dir"
"${compose[@]}" cp agent:/results/. "$results_dir/" >/dev/null
report=$(find "$results_dir" -maxdepth 1 -name '*.json' | sort | tail -n 1)
if [[ -z "$report" ]]; then
	echo "FAIL no JSON report found in $results_dir/" >&2
	exit 1
fi
echo "report: $report"
check_report() {
	if jq -e "$2" "$report" >/dev/null; then pass "$1"; else fail "$1 ($(jq -c "$3" "$report"))"; fi
}
check_report "backend is the simulator" '.config.backend == "simulator"' '.config.backend'
check_report "requests succeeded without failures" '.succeeded > 0 and .failed == 0' '{succeeded, failed, errors}'
check_report "every success reported usage" '.usage_missing == 0 and .output_tokens > 0' '{usage_missing, output_tokens}'
check_report "throughput is positive" '.output_tokens_per_second > 0' '.output_tokens_per_second'
check_report "TTFT and latency cover every success" \
	'.ttft_seconds.count == .succeeded and .latency_seconds.count == .succeeded' \
	'{succeeded, ttft: .ttft_seconds.count, latency: .latency_seconds.count}'
check_report "percentiles are ordered (p50 <= p95 <= p99)" \
	'[.ttft_seconds, .latency_seconds, .tpot_seconds] | all(.p50 <= .p95 and .p95 <= .p99)' \
	'[.ttft_seconds, .latency_seconds, .tpot_seconds]'
succeeded=$(jq '.succeeded' "$report")

echo "== Prometheus"
scraped=0
for _ in $(seq 1 30); do
	scraped=$(promql 'sum(llm_requests_total{backend="simulator",status="success"})' | jq -r '.data.result[0].value[1] // 0')
	[[ "$scraped" -ge "$succeeded" ]] && break
	sleep 2
done
if [[ "$scraped" -ge "$succeeded" ]]; then
	pass "scraped llm_requests_total ($scraped) covers the report ($succeeded)"
else
	fail "scraped llm_requests_total ($scraped) is below the report ($succeeded)"
fi
for job in benchmark backend; do
	if [[ $(promql "up{job=\"$job\"}" | jq -r '.data.result[0].value[1] // "missing"') == 1 ]]; then
		pass "target $job is up"
	else
		fail "target $job is not up"
	fi
done

echo "== Dashboard queries"
dashboard=monitoring/grafana/dashboards/llm-overview.json
# Substitute Grafana variables with match-all values and a window that covers the run.
while IFS= read -r expr; do
	query=$(sed -e 's/\$__rate_interval/5m/g' -e 's/\$[a-z_]*/.*/g' <<<"$expr")
	if ! response=$(promql "$query" 2>&1) || [[ $(jq -r '.status' <<<"$response" 2>/dev/null) != success ]]; then
		fail "invalid PromQL: $expr"
	elif [[ $(jq '.data.result | length' <<<"$response") -gt 0 ]]; then
		pass "data: $expr"
	elif grep -Eq "$optional_metrics" <<<"$expr"; then
		echo "skip no simulator data: $expr"
	else
		fail "no data: $expr"
	fi
done < <(jq -r '[.. | objects | select(has("expr")) | .expr] | unique[]' "$dashboard")

echo "== Grafana"
if curl -fsS "$grafana/api/health" | jq -e '.database == "ok"' >/dev/null; then
	pass "Grafana is healthy"
else
	fail "Grafana health check failed"
fi
if curl -fsS -u "$grafana_auth" "$grafana/api/datasources/uid/prometheus/health" | jq -e '.status == "OK"' >/dev/null; then
	pass "Prometheus datasource is healthy"
else
	fail "Prometheus datasource health check failed"
fi
uid=$(jq -r '.uid' "$dashboard")
if curl -fsS -u "$grafana_auth" "$grafana/api/dashboards/uid/$uid" | jq -e '.dashboard.panels | length > 0' >/dev/null; then
	pass "dashboard $uid is provisioned"
else
	fail "dashboard $uid is not provisioned"
fi

if ((failures > 0)); then
	echo "$failures smoke check(s) failed" >&2
	exit 1
fi
echo "All smoke checks passed"
