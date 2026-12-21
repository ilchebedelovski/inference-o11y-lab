package agent

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/simulator"
)

func TestBenchmarkPersistenceAndSimulatorIntegration(t *testing.T) {
	upstream := httptest.NewServer(simulator.Handler(2, 5*time.Millisecond, time.Millisecond))
	defer upstream.Close()
	results := t.TempDir()
	handler, err := Handler(Options{
		Benchmark:  benchmark.Config{BaseURL: upstream.URL + "/v1", Model: "sim-model", Backend: "simulator", APIKey: "secret-not-for-report", Prompt: "private-prompt", RequestTimeout: time.Second},
		MetricsURL: upstream.URL + "/metrics", ResultsDir: results,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	defer server.Close()
	resp, err := http.Post(server.URL+"/benchmark", "application/json", strings.NewReader(`{"concurrency":2,"duration":"1s","max_tokens":3}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var result benchmark.Result
	if resp.StatusCode != 200 || json.Unmarshal(body, &result) != nil || result.Succeeded == 0 || result.Failed != 0 {
		t.Fatalf("status = %d, response = %s", resp.StatusCode, body)
	}
	if result.OutputTokens != int64(result.Succeeded*3) {
		t.Fatalf("incorrect simulated usage: %+v", result)
	}
	report, err := os.ReadFile(filepath.Join(results, result.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(report), "secret-not-for-report") || strings.Contains(string(report), "private-prompt") {
		t.Fatal("report leaked API key or prompt")
	}
	scrape, err := http.Get(server.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer scrape.Body.Close()
	text, err := io.ReadAll(scrape.Body)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(text), fmt.Sprintf("llm_tokens_total{backend=\"simulator\",concurrency=\"2\",direction=\"output\",model=\"sim-model\"} %d", result.OutputTokens)) {
		t.Fatalf("report and scrape disagree: %s", text)
	}
}

func TestRejectsOverlappingBenchmarks(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-release
		http.Error(w, "done", 503)
	}))
	defer upstream.Close()
	handler, err := Handler(Options{Benchmark: benchmark.Config{BaseURL: upstream.URL, Model: "test", Backend: "test", Prompt: "test", RequestTimeout: 2 * time.Second}, MetricsURL: upstream.URL, ResultsDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/benchmark", strings.NewReader(`{"concurrency":1,"duration":"1s","max_tokens":1}`)))
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("benchmark did not start")
	}
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/benchmark", strings.NewReader(`{}`)))
	close(release)
	<-done
	if recorder.Code != http.StatusConflict {
		t.Fatalf("overlap returned %d, want 409", recorder.Code)
	}
}

func TestBackendProxyFailureAndAuthentication(t *testing.T) {
	for _, status := range []int{200, 401, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("API key not forwarded")
				}
				w.Header().Set("Content-Type", "text/plain; version=0.0.4")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "test_metric 1\n")
			}))
			defer upstream.Close()
			handler, err := Handler(Options{Benchmark: benchmark.Config{APIKey: "test-key"}, MetricsURL: upstream.URL, ResultsDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/backend-metrics", nil))
			want := http.StatusBadGateway
			if status == 200 {
				want = 200
				if recorder.Body.String() != "test_metric 1\n" {
					t.Fatal("proxy changed metrics")
				}
			}
			if recorder.Code != want {
				t.Fatalf("status = %d; want %d", recorder.Code, want)
			}
		})
	}
}
