package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/agent"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
)

func TestBenchForwardsSLOFlags(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request agent.Request
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		if r.URL.Path != "/benchmark" || request.SLOTTFT != "500ms" || request.SLOLatency != "5s" {
			t.Errorf("unexpected benchmark request: %+v", request)
		}
		if err := json.NewEncoder(w).Encode(benchmark.Result{Succeeded: 1}); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	if err := run(context.Background(), []string{"bench", "--agent", server.URL, "--slo-ttft", "500ms", "--slo-latency", "5s"}); err != nil {
		t.Fatal(err)
	}
}
