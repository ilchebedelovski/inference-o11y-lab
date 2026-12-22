package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

type Options struct {
	Benchmark  benchmark.Config
	MetricsURL string
	ResultsDir string
}

type Request struct {
	Concurrency int    `json:"concurrency"`
	Duration    string `json:"duration"`
	MaxTokens   int    `json:"max_tokens"`
	SLOTTFT     string `json:"slo_ttft,omitempty"`
	SLOLatency  string `json:"slo_latency,omitempty"`
}

func Handler(opts Options) (http.Handler, error) {
	u, err := url.Parse(opts.MetricsURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return nil, errors.New("METRICS_URL must be an HTTP(S) URL without embedded credentials")
	}
	if err := os.MkdirAll(opts.ResultsDir, 0700); err != nil {
		return nil, fmt.Errorf("creating results directory: %w", err)
	}
	reg := prometheus.NewRegistry()
	metrics := benchmark.NewMetrics(reg)
	reg.MustRegister(prometheus.NewGoCollector(), prometheus.NewProcessCollector(prometheus.ProcessCollectorOpts{}))
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	transport := http.DefaultTransport.(*http.Transport).Clone()
	client := &http.Client{Timeout: 4 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	mux.HandleFunc("GET /backend-metrics", func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, opts.MetricsURL, nil)
		if err != nil {
			slog.Error("creating backend metrics request", "error", err)
			http.Error(w, "invalid backend metrics request", http.StatusBadGateway)
			return
		}
		if opts.Benchmark.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+opts.Benchmark.APIKey)
		}
		resp, err := client.Do(req)
		if err != nil {
			slog.Warn("backend metrics unavailable", "error", err)
			http.Error(w, "backend metrics unavailable", http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			slog.Warn("backend metrics refused", "status", resp.StatusCode)
			http.Error(w, "backend metrics returned a non-200 status", http.StatusBadGateway)
			return
		}
		// Read before sending headers so a truncated upstream scrape cannot look healthy.
		const limit = 16 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(body) > limit {
			slog.Error("reading backend metrics", "error", err, "bytes", len(body))
			http.Error(w, "backend metrics incomplete or too large", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		if _, err := w.Write(body); err != nil {
			slog.Warn("writing backend metrics", "error", err)
		}
	})
	var running sync.Mutex
	mux.HandleFunc("POST /benchmark", func(w http.ResponseWriter, r *http.Request) {
		if !running.TryLock() {
			http.Error(w, "a benchmark is already running", http.StatusConflict)
			return
		}
		defer running.Unlock()
		var input Request
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&input); err != nil {
			http.Error(w, "invalid benchmark JSON: "+err.Error(), http.StatusBadRequest)
			return
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			http.Error(w, "expected exactly one JSON object", http.StatusBadRequest)
			return
		}
		cfg := opts.Benchmark
		cfg.Concurrency, cfg.MaxTokens = input.Concurrency, input.MaxTokens
		duration, err := time.ParseDuration(input.Duration)
		if err != nil {
			http.Error(w, "invalid duration", http.StatusBadRequest)
			return
		}
		cfg.Duration = duration
		for _, slo := range []struct {
			name  string
			value string
			dest  *time.Duration
		} {
			{"slo_ttft", input.SLOTTFT, &cfg.SLOTTFT},
			{"slo_latency", input.SLOLatency, &cfg.SLOLatency},
		} {
			*slo.dest = 0
			if slo.value == "" {
				continue
			}
			parsed, err := time.ParseDuration(slo.value)
			if err != nil || parsed <= 0 {
				http.Error(w, slo.name+" must be a positive duration", http.StatusBadRequest)
				return
			}
			*slo.dest = parsed
		}
		if err := cfg.Validate(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		result := benchmark.Run(r.Context(), cfg, metrics)
		if err := save(opts.ResultsDir, result); err != nil {
			slog.Error("persisting benchmark result", "error", err)
			http.Error(w, "benchmark finished but saving its result failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(result); err != nil {
			slog.Warn("writing benchmark result", "error", err)
		}
	})
	return mux, nil
}

func save(dir string, result benchmark.Result) error {
	body, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".result-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("removing temporary result", "error", err)
		}
	}()
	if _, err := tmp.Write(append(body, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, filepath.Join(dir, result.ID+".json"))
}

func Serve(ctx context.Context, address string, handler http.Handler) error {
	server := &http.Server{
		Addr: address, Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := server.Shutdown(shutdownCtx); err != nil {
				slog.Error("HTTP shutdown failed", "error", err)
			}
		case <-done:
		}
	}()
	slog.Info("listening", "address", address)
	err := server.ListenAndServe()
	close(done)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
