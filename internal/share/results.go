package share

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
)

const maxRuns = 4

// Load selects the latest report when paths is empty, otherwise preserving
// the order of explicitly selected reports.
func Load(dir string, paths []string) ([]benchmark.Result, error) {
	latest := len(paths) == 0
	if latest {
		var err error
		paths, err = filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			return nil, fmt.Errorf("no JSON reports in %s; run make results first", dir)
		}
	} else if len(paths) > maxRuns {
		return nil, fmt.Errorf("select at most %d reports for a readable card", maxRuns)
	}

	var results []benchmark.Result
	seen := make(map[string]bool)
	for _, path := range paths {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if seen[absolute] {
			return nil, fmt.Errorf("duplicate report: %s", path)
		}
		seen[absolute] = true
		result, err := readResult(path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if latest {
			if len(results) == 0 || result.StartedAt.After(results[0].StartedAt) {
				results = []benchmark.Result{result}
			}
		} else {
			results = append(results, result)
		}
	}
	return results, nil
}

func readResult(path string) (benchmark.Result, error) {
	var r benchmark.Result
	body, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return r, fmt.Errorf("invalid JSON: %w", err)
	}
	for _, key := range []string{"id", "config", "started_at", "finished_at", "load_seconds", "wall_seconds", "succeeded", "failed", "usage_missing", "input_tokens", "output_tokens", "output_tokens_per_second", "latency_seconds", "ttft_seconds", "tpot_seconds"} {
		if len(fields[key]) == 0 || string(fields[key]) == "null" {
			return r, fmt.Errorf("missing %s", key)
		}
	}
	for _, key := range []string{"latency_seconds", "ttft_seconds", "tpot_seconds"} {
		var dist map[string]json.RawMessage
		if err := json.Unmarshal(fields[key], &dist); err != nil {
			return r, fmt.Errorf("invalid %s: %w", key, err)
		}
		for _, field := range []string{"count", "p50", "p95", "p99"} {
			if len(dist[field]) == 0 || string(dist[field]) == "null" {
				return r, fmt.Errorf("missing %s.%s", key, field)
			}
		}
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return r, fmt.Errorf("invalid report: %w", err)
	}
	if strings.TrimSpace(r.ID) == "" || strings.TrimSpace(r.Config.Model) == "" || strings.TrimSpace(r.Config.Backend) == "" ||
		r.Config.Concurrency < 1 || r.Config.MaxTokens < 1 || r.StartedAt.IsZero() || r.FinishedAt.IsZero() ||
		r.FinishedAt.Before(r.StartedAt) || r.LoadSeconds <= 0 || r.WallSeconds <= 0 ||
		r.Succeeded < 0 || r.Failed < 0 || r.UsageMissing < 0 || r.UsageMissing > r.Succeeded ||
		r.InputTokens < 0 || r.OutputTokens < 0 || r.OutputTokensRate < 0 || math.IsInf(r.OutputTokensRate, 0) {
		return r, errors.New("invalid benchmark fields")
	}
	for _, d := range []benchmark.Distribution{r.Latency, r.TTFT, r.TPOT} {
		if d.Count < 0 || d.Count > r.Succeeded || d.P50 < 0 || d.P95 < d.P50 || d.P99 < d.P95 {
			return r, errors.New("invalid distribution")
		}
		if r.ContentSpan != nil {
			var spanFields map[string]json.RawMessage
			if err := json.Unmarshal(fields["content_span_seconds"], &spanFields); err != nil {
				return r, fmt.Errorf("invalid content span: %w", err)
			}
			for _, field := range []string{"count", "p50", "p95", "p99"} {
				if len(spanFields[field]) == 0 || string(spanFields[field]) == "null" {
					return r, fmt.Errorf("missing content_span_seconds.%s", field)
				}
			}
			d := r.ContentSpan
			if d.Count <= 0 || d.Count > r.Succeeded || d.P50 < 0 || d.P95 < d.P50 || d.P99 < d.P95 {
				return r, errors.New("invalid content span distribution")
			}
		}
		if r.SLO != nil {
			var sloFields map[string]json.RawMessage
			if err := json.Unmarshal(fields["slo"], &sloFields); err != nil {
				return r, fmt.Errorf("invalid slo: %w", err)
			}
			for _, key := range []string{"met", "goodput_requests_per_second"} {
				if len(sloFields[key]) == 0 || string(sloFields[key]) == "null" {
					return r, fmt.Errorf("missing slo.%s", key)
				}
			}
			if r.SLO.TTFTSeconds < 0 || r.SLO.LatencySeconds < 0 ||
				(r.SLO.TTFTSeconds == 0 && r.SLO.LatencySeconds == 0) ||
				r.SLO.Met < 0 || r.SLO.Met > r.Succeeded || r.SLO.Goodput < 0 {
				return r, errors.New("invalid SLO result")
			}
		}
	}
	return r, nil
}
