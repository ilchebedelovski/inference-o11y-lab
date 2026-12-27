package benchmark

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestRunDrainsRequestsAndRespectsConcurrency(t *testing.T) {
	var active, maxActive atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		current := active.Add(1)
		defer active.Add(-1)
		for old := maxActive.Load(); current > old && !maxActive.CompareAndSwap(old, current); old = maxActive.Load() {
		}
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(120 * time.Millisecond)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":9}}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	cfg := Config{BaseURL: server.URL, Model: "test", Backend: "test", Prompt: "hello", Concurrency: 3, Duration: time.Second, RequestTimeout: 2 * time.Second, MaxTokens: 10, SLOTTFT: time.Second, SLOLatency: time.Second}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	result := Run(context.Background(), cfg, metrics)
	if result.Failed != 0 || result.Succeeded < 3 || maxActive.Load() != 3 || active.Load() != 0 {
		t.Fatalf("result = %+v, max active = %d, active = %d", result, maxActive.Load(), active.Load())
	}
	if result.OutputTokens != int64(result.Succeeded*9) || result.WallSeconds < 1 || result.WallSeconds > 3 {
		t.Fatalf("incorrect accounting or drain: %+v", result)
	}
	if result.SLO == nil || result.SLO.Met != result.Succeeded || result.SLO.Goodput != float64(result.Succeeded)/result.WallSeconds {
		t.Fatalf("incorrect goodput: %+v", result.SLO)
	}
	if got := testutil.ToFloat64(metrics.tokens.WithLabelValues("test", "test", "3", "output")); got != float64(result.OutputTokens) {
		t.Fatalf("exported tokens = %v, want %d", got, result.OutputTokens)
	}
}

func TestMissingUsageIsNotEstimated(t *testing.T) {
	metrics := NewMetrics(prometheus.NewRegistry())
	labels := []string{"test", "test", "1"}
	metrics.observe(labels, Measurement{Duration: time.Second, TTFT: time.Millisecond}, nil)
	if got := testutil.ToFloat64(metrics.missing.WithLabelValues(labels...)); got != 1 {
		t.Fatalf("missing usage count = %v", got)
	}
	if got := testutil.ToFloat64(metrics.tokens.WithLabelValues("test", "test", "1", "output")); got != 0 {
		t.Fatalf("invented tokens: %v", got)
	}
	metrics.observe(labels, Measurement{Duration: time.Second, TTFT: time.Millisecond, Decode: 100 * time.Millisecond}, nil)
	if got := testutil.CollectAndCount(metrics.span); got != 1 {
		t.Fatalf("content span should not require token usage; got %d series", got)
	}
	metrics.observe(labels, Measurement{}, fmt.Errorf("broken"))
	if got := testutil.ToFloat64(metrics.requests.WithLabelValues("test", "test", "1", "error")); got != 1 {
		t.Fatalf("failed request count = %v", got)
	}
}

func TestCoalescedContentDoesNotInventTPOT(t *testing.T) {
	reg := prometheus.NewRegistry()
	metrics := NewMetrics(reg)
	metrics.observe([]string{"test", "test", "1"}, Measurement{
		Duration: time.Second, TTFT: time.Second, Usage: &Usage{PromptTokens: 4, CompletionTokens: 10},
	}, nil)
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() == "llm_tpot_seconds" {
			t.Fatal("single coalesced content event produced a TPOT measurement")
		}
	}
}

func TestConfigRejectsInvalidInputs(t *testing.T) {
	valid := Config{BaseURL: "http://localhost:13305/v1", Model: "test", Backend: "test", Prompt: "test", Concurrency: 1, Duration: time.Second, RequestTimeout: time.Second, MaxTokens: 1}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.BaseURL = "file:///etc/passwd" },
		func(c *Config) { c.BaseURL = "http://user:pass@localhost" },
		func(c *Config) { c.Concurrency = 0 },
		func(c *Config) { c.Concurrency = 257 },
		func(c *Config) { c.Duration = -time.Second },
		func(c *Config) { c.RequestTimeout = 0 },
		func(c *Config) { c.MaxTokens = -1 },
		func(c *Config) { c.Model = "" },
		func(c *Config) { c.SLOTTFT = -time.Second },
		func(c *Config) { c.SLOLatency = -time.Second },
	} {
		candidate := valid
		mutate(&candidate)
		if candidate.Validate() == nil {
			t.Fatalf("accepted invalid config: %+v", candidate)
		}
	}
}

func TestMeetsSLO(t *testing.T) {
	m := Measurement{TTFT: 200 * time.Millisecond, Duration: time.Second}
	for _, tc := range []struct {
		name string
		cfg  Config
		want bool
	}{
		{"both equal limits", Config{SLOTTFT: m.TTFT, SLOLatency: m.Duration}, true},
		{"TTFT alone met", Config{SLOTTFT: m.TTFT}, true},
		{"latency alone met", Config{SLOLatency: m.Duration}, true},
		{"TTFT exceeded", Config{SLOTTFT: m.TTFT - 1}, false},
		{"latency exceeded", Config{SLOTTFT: m.TTFT, SLOLatency: m.Duration - 1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := meetsSLO(tc.cfg, m); got != tc.want {
				t.Fatalf("meetsSLO = %v; want %v", got, tc.want)
			}
		})
	}
}

func TestGoodputExcludesFailedRequests(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1)%2 == 0 {
			http.Error(w, "failed", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	cfg := Config{BaseURL: server.URL, Model: "test", Backend: "test", Prompt: "test", Concurrency: 1, Duration: time.Second, RequestTimeout: time.Second, MaxTokens: 10, SLOLatency: time.Second}
	result := Run(context.Background(), cfg, NewMetrics(prometheus.NewRegistry()))
	if result.Succeeded == 0 || result.Failed == 0 || result.SLO == nil ||
		result.SLO.Met != result.Succeeded || result.SLO.Goodput != float64(result.Succeeded)/result.WallSeconds {
		t.Fatalf("incorrect goodput with failures: %+v", result)
	}
	if got := result.ErrorDetails["upstream HTTP 503"]; got != result.Failed {
		t.Fatalf("recorded HTTP errors = %d, want %d", got, result.Failed)
	}
}

func TestFailureDetailDoesNotExposeRawErrors(t *testing.T) {
	tests := []struct {
		err  error
		want string
	}{
		{&url.Error{Op: "Post", URL: "http://secret-host/private", Err: io.EOF}, "EOF"},
		{fmt.Errorf("wrapped: %w", io.ErrUnexpectedEOF), "unexpected EOF"},
		{errors.New("invalid SSE JSON: private payload"), "invalid SSE JSON"},
		{errors.New("unrecognized private payload"), "unclassified error (details omitted; see agent logs)"},
	}
	for _, tt := range tests {
		if got := failureDetail(tt.err); got != tt.want {
			t.Errorf("failureDetail = %q, want %q", got, tt.want)
		}
	}
}
