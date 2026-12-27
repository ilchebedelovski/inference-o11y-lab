package share

import (
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
)

// Write generates a Markdown summary in dir.
func Write(dir string, results []benchmark.Result, context string) error {
	if len(results) == 0 {
		return fmt.Errorf("select at least one report")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("creating share directory: %w", err)
	}
	path := filepath.Join(dir, "summary.md")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("summary.md already exists in %s; choose a different output directory to preserve it", dir)
	}
	if err != nil {
		return fmt.Errorf("creating summary.md: %w", err)
	}
	_, writeErr := file.WriteString(markdown(results, context))
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("writing summary.md: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("closing summary.md: %w", closeErr)
	}
	return nil
}

func clean(s string) string {
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func escape(s string) string {
	s = html.EscapeString(clean(s))
	return strings.NewReplacer("\\", "\\\\", "|", "\\|", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]").Replace(s)
}

func distribution(d benchmark.Distribution) string {
	if d.Count == 0 {
		return "N/A (no samples)"
	}
	return fmt.Sprintf("%.3f / %.3f (%d)", d.P50, d.P95, d.Count)
}

func tokenValues(r benchmark.Result) (string, string) {
	if r.Succeeded == 0 || r.UsageMissing == r.Succeeded {
		return "N/A (no reported usage)", "N/A (no reported usage)"
	}
	counts := fmt.Sprintf("%d / %d", r.InputTokens, r.OutputTokens)
	rate := fmt.Sprintf("%.2f", r.OutputTokensRate)
	if r.UsageMissing > 0 {
		counts += " (partial)"
		rate += " (partial)"
	}
	return counts, rate
}

func sloSummary(r benchmark.Result) string {
	if r.SLO == nil {
		return "Not configured or not recorded"
	}
	var limits []string
	if r.SLO.TTFTSeconds > 0 {
		limits = append(limits, "TTFT <= "+strconv.FormatFloat(r.SLO.TTFTSeconds, 'g', -1, 64)+"s")
	}
	if r.SLO.LatencySeconds > 0 {
		limits = append(limits, "latency <= "+strconv.FormatFloat(r.SLO.LatencySeconds, 'g', -1, 64)+"s")
	}
	return fmt.Sprintf("%s; %d/%d met; %.2f good requests/s", strings.Join(limits, ", "), r.SLO.Met, r.Succeeded+r.Failed, r.SLO.Goodput)
}

func errorSummary(r benchmark.Result) string {
	if r.Failed == 0 && len(r.Errors) == 0 {
		return "No failures reported; other challenges not recorded"
	}
	var kinds []string
	for kind := range r.Errors {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	var details []string
	for _, kind := range kinds {
		details = append(details, fmt.Sprintf("%s: %d", kind, r.Errors[kind]))
	}
	if len(details) == 0 {
		details = append(details, "failure categories not recorded")
	}
	summary := fmt.Sprintf("%d failed; %s", r.Failed, strings.Join(details, ", "))
	if len(r.ErrorDetails) == 0 {
		return summary + "; underlying details and other challenges not recorded in JSON"
	}
	var messages []string
	for message := range r.ErrorDetails {
		messages = append(messages, message)
	}
	sort.Strings(messages)
	var failureDetails []string
	for _, message := range messages {
		failureDetails = append(failureDetails, fmt.Sprintf("%s: %d", message, r.ErrorDetails[message]))
	}
	return summary + "; details: " + strings.Join(failureDetails, ", ") + "; other challenges not recorded"
}

func markdown(results []benchmark.Result, context string) string {
	var b strings.Builder
	b.WriteString("# Inference benchmark results\n")
	for _, r := range results {
		fmt.Fprintf(&b, "\n## Run %s\n\n", escape(r.ID))
		b.WriteString("| Field | Value |\n| --- | --- |\n")
		row := func(field, value string) {
			fmt.Fprintf(&b, "| %s | %s |\n", field, escape(value))
		}
		notes := context
		if strings.TrimSpace(notes) == "" {
			notes = "Not recorded"
		}
		backend := r.Config.Backend
		if backend == "simulator" {
			backend += " (synthetic)"
		}
		counts, outputRate := tokenValues(r)
		span := "Not recorded or no measurable span"
		if r.ContentSpan != nil {
			span = distribution(*r.ContentSpan)
		}
		row("Round / status", "Not recorded; review required")
		row("Run / UTC", fmt.Sprintf("%s; %s to %s", r.ID, r.StartedAt.UTC().Format(time.RFC3339Nano), r.FinishedAt.UTC().Format(time.RFC3339Nano)))
		row("Evidence / context", notes)
		row("Hardware", "Not recorded")
		row("Model / artifact", r.Config.Model+"; artifact not recorded")
		row("Backend / version", backend+"; version not recorded")
		row("Configuration", fmt.Sprintf("Concurrency %d; max output tokens %d; engine settings not recorded", r.Config.Concurrency, r.Config.MaxTokens))
		row("Workload / cache state", "Prompt and cache state not recorded")
		row("Load / wall (s)", fmt.Sprintf("%.3f / %.3f", r.LoadSeconds, r.WallSeconds))
		row("Requests ok / failed / missing usage", fmt.Sprintf("%d / %d / %d", r.Succeeded, r.Failed, r.UsageMissing))
		row("Reported input / output tokens", counts)
		row("Output throughput (tokens/s)", outputRate)
		row("Client TTFT p50 / p95 (s; samples)", distribution(r.TTFT))
		row("Client latency p50 / p95 (s; samples)", distribution(r.Latency))
		row("Estimated TPOT p50 / p95 (s; samples)", distribution(r.TPOT))
		row("Content span p50 / p95 (s; samples)", span)
		row("SLO / goodput", sloSummary(r))
		row("Backend last-request speed / TTFT / cache", "Not recorded in benchmark JSON")
		row("Host RAM / swap", "Not recorded in benchmark JSON")
		row("Output quality", "Not recorded")
		row("Errors / challenges", errorSummary(r))
	}
	b.WriteString("\nToken throughput uses reported usage divided by wall time including drain; partial usage excludes missing reports. Latencies cover successful requests only and use nearest-rank percentiles. TPOT is an arrival-based estimate. Backend last-request gauges and host metrics are not benchmark distributions. Unknown or missing data is not zero. Retain the original JSON and inspect logs and Grafana for additional context.\n")
	return b.String()
}
