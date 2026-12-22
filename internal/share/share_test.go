package share

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
)

func sampleResult(id string, started time.Time) benchmark.Result {
	d := benchmark.Distribution{Count: 2, Mean: .2, P50: .1, P95: .3, P99: .3}
	return benchmark.Result{
		ID: id, Config: benchmark.Config{Model: "model", Backend: "backend", Concurrency: 2, MaxTokens: 32},
		StartedAt: started, FinishedAt: started.Add(time.Second), LoadSeconds: 1, WallSeconds: 1,
		Succeeded: 2, OutputTokens: 20, OutputTokensRate: 20, Latency: d, TTFT: d, TPOT: d,
	}
}

func saveResult(t *testing.T, dir, filename string, r benchmark.Result) string {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadSelection(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := saveResult(t, dir, "a.json", sampleResult("newer", start.Add(time.Hour)))
	older := saveResult(t, dir, "z.json", sampleResult("older", start))
	got, err := Load(dir, nil)
	if err != nil || len(got) != 1 || got[0].ID != "newer" {
		t.Fatalf("latest = %+v, %v", got, err)
	}
	got, err = Load(dir, []string{older, newer})
	if err != nil || len(got) != 2 || got[0].ID != "older" || got[1].ID != "newer" {
		t.Fatalf("explicit = %+v, %v", got, err)
	}
	if _, err := Load(dir, []string{newer, newer}); err == nil {
		t.Fatal("duplicate report accepted")
	}
	if _, err := Load(dir, []string{"1", "2", "3", "4", "5"}); err == nil {
		t.Fatal("too many reports accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte(`{"id":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, nil); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("malformed report error = %v", err)
	}
}

func TestWriteShareableResults(t *testing.T) {
	r := sampleResult("run", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	r.Config.Model = "<model>|test"
	r.Config.Backend = "simulator"
	r.UsageMissing = 1
	r.Failed = 1
	r.TPOT = benchmark.Distribution{}
	r.InputTokens = 12
	r.SLO = &benchmark.SLOResult{TTFTSeconds: .2, LatencySeconds: 1, Met: 1, Goodput: 1}
	r.ContentSpan = &benchmark.Distribution{Count: 1, P50: .1, P95: .1, P99: .1}
	path := saveResult(t, t.TempDir(), "with-slo.json", r)
	loaded, err := Load("", []string{path})
	if err != nil || len(loaded) != 1 || loaded[0].SLO == nil || loaded[0].ContentSpan == nil || loaded[0].SLO.Met != 1 {
		t.Fatalf("loading new report = %+v, %v", loaded, err)
	}
	missing := r
	missing.ID = "no-usage"
	missing.UsageMissing = missing.Succeeded
	missing.TTFT = benchmark.Distribution{}
	dir := filepath.Join(t.TempDir(), "share")
	if err := Write(dir, []benchmark.Result{r, missing}, "GPU | engine"); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "comparison.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	config, err := png.DecodeConfig(f)
	if err != nil || config.Width != 1600 || config.Height != 900 {
		t.Fatalf("PNG configuration = %+v, %v", config, err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"&lt;model&gt;\\|test", "simulator (synthetic)", "GPU \\| engine", "20.00 (partial)", "12.00 (partial)", "N/A", "2 / 1", "comparison.png", "SLO: 1/3 met", "TTFT <= 0.2s", "Content arrival span p95: 0.100 s (1 samples)", "12.0 / 20.0 (1 requests)"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("summary missing %q:\n%s", want, md)
		}
	}
}
