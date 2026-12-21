package simulator

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func Handler(slots int, prefill, tokenDelay time.Duration) http.Handler {
	reg := prometheus.NewRegistry()
	active := prometheus.NewGauge(prometheus.GaugeOpts{Name: "simulator_requests_processing", Help: "Synthetic requests occupying a simulated slot."})
	queued := prometheus.NewGauge(prometheus.GaugeOpts{Name: "simulator_requests_queued", Help: "Synthetic requests waiting for a simulated slot."})
	tokens := prometheus.NewCounter(prometheus.CounterOpts{Name: "simulator_output_tokens_total", Help: "Synthetic output tokens; not real model measurements."})
	reg.MustRegister(active, queued, tokens)
	semaphore := make(chan struct{}, slots)
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /v1/models", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"sim-model","object":"model","owned_by":"inference-o11y-lab-simulator"}]}`)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Model     string `json:"model"`
			Stream    bool   `json:"stream"`
			MaxTokens int    `json:"max_tokens"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&input); err != nil || !input.Stream || input.MaxTokens < 1 || input.Model != "sim-model" {
			http.Error(w, "expected sim-model, stream=true and positive max_tokens", http.StatusBadRequest)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unavailable", http.StatusInternalServerError)
			return
		}
		queued.Inc()
		select {
		case semaphore <- struct{}{}:
			queued.Dec()
		case <-r.Context().Done():
			queued.Dec()
			return
		}
		active.Inc()
		defer func() { <-semaphore; active.Dec() }()
		wait := func(delay time.Duration) bool {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-timer.C:
				return true
			case <-r.Context().Done():
				return false
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		emit := func(value any) bool {
			body, err := json.Marshal(value)
			if err != nil {
				slog.Error("encoding simulator event", "error", err)
				return false
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", body); err != nil {
				slog.Warn("writing simulator event", "error", err)
				return false
			}
			flusher.Flush()
			return true
		}
		if !emit(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"role": "assistant"}}}}) || !wait(prefill) {
			return
		}
		count := min(input.MaxTokens, 128)
		for i := range count {
			if i > 0 && !wait(tokenDelay) {
				return
			}
			if !emit(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": " simulated"}}}}) {
				return
			}
			tokens.Inc()
		}
		if !emit(map[string]any{"choices": []any{}, "usage": map[string]int{"prompt_tokens": 24, "completion_tokens": count}}) {
			return
		}
		if _, err := fmt.Fprint(w, "data: [DONE]\n\n"); err != nil {
			slog.Warn("finishing simulator stream", "error", err)
		}
		flusher.Flush()
	})
	return mux
}
