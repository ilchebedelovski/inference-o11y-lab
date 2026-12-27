package share

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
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

func tableFields(table string) []string {
	var result []string
	for _, line := range strings.Split(table, "\n") {
		if !strings.HasPrefix(line, "| ") {
			break
		}
		result = append(result, strings.SplitN(line, " | ", 2)[0])
	}
	return result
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
	paths := []string{older, newer}
	for _, id := range []string{"third", "fourth", "fifth"} {
		paths = append(paths, saveResult(t, dir, id+".json", sampleResult(id, start)))
	}
	if got, err := Load(dir, paths); err != nil || len(got) != 5 {
		t.Fatalf("multiple reports = %d, %v", len(got), err)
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
	r.Errors = map[string]int{"stream": 1}
	r.ErrorDetails = map[string]int{"EOF": 1}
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
	missing.ErrorDetails = nil
	dir := filepath.Join(t.TempDir(), "share")
	if err := Write(dir, []benchmark.Result{r, missing}, "GPU | engine"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "comparison.png")); !os.IsNotExist(err) {
		t.Fatalf("unexpected PNG: %v", err)
	}
	md, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"&lt;model&gt;\\|test", "simulator (synthetic)", "GPU \\| engine", "20.00 (partial)", "12 / 20 (partial)", "N/A (no reported usage)", "2 / 1 / 1", "TTFT &lt;= 0.2s", "1/3 met", "0.100 / 0.100 (1)", "stream: 1", "EOF: 1", "underlying details and other challenges not recorded"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("summary missing %q:\n%s", want, md)
		}
	}
	if strings.Contains(string(md), "comparison.png") {
		t.Fatal("summary references a PNG")
	}
	if err := Write(dir, []benchmark.Result{missing}, "replacement"); err == nil {
		t.Fatal("overwriting an existing summary succeeded")
	}
	preserved, err := os.ReadFile(filepath.Join(dir, "summary.md"))
	if err != nil || string(preserved) != string(md) {
		t.Fatalf("existing summary changed: %v", err)
	}
	tables := strings.Split(string(md), "| Field | Value |\n| --- | --- |\n")
	if len(tables) != 3 {
		t.Fatalf("expected one table per run, got %d", len(tables)-1)
	}
	if !reflect.DeepEqual(tableFields(tables[1]), tableFields(tables[2])) {
		t.Fatal("run tables have different fields or field order")
	}
}

func TestSummaryMatchesResultInstructions(t *testing.T) {
	instructions, err := os.ReadFile(filepath.Join("..", "..", ".github", "copilot-instructions.md"))
	if err != nil {
		t.Fatal(err)
	}
	const header = "| Field | Value |\n| --- | --- |\n"
	parts := strings.Split(string(instructions), header)
	if len(parts) != 2 {
		t.Fatal("expected one result table template in the project instructions")
	}
	summary := markdown([]benchmark.Result{sampleResult("run", time.Now())}, "")
	tables := strings.Split(summary, header)
	if len(tables) != 2 {
		t.Fatal("expected one result table in the summary")
	}
	if got, want := tableFields(tables[1]), tableFields(parts[1]); !reflect.DeepEqual(got, want) {
		t.Fatalf("summary fields do not match instructions:\n got %v\nwant %v", got, want)
	}
}
