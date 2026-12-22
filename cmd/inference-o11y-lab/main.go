package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/agent"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/host"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/share"
	"github.com/ilchebedelovski/inference-o11y-lab/internal/simulator"
)

func env(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		slog.Error("command failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: inference-o11y-lab {agent|bench|host|simulate|healthcheck|share}")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "agent":
		address := flags.String("listen", ":9464", "HTTP listen address")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		timeout, err := time.ParseDuration(env("REQUEST_TIMEOUT", "120s"))
		if err != nil || timeout < time.Second || timeout > time.Hour {
			return errors.New("REQUEST_TIMEOUT must be between 1s and 1h")
		}
		handler, err := agent.Handler(agent.Options{
			Benchmark: benchmark.Config{
				BaseURL: env("API_BASE_URL", "http://host.docker.internal:8000/api/v1"),
				APIKey:  env("API_KEY", ""), Model: env("MODEL", ""), Backend: env("BACKEND_LABEL", "lemonade"),
				Prompt:         env("PROMPT", "Explain how continuous batching and KV caching affect local LLM inference performance."),
				RequestTimeout: timeout,
			},
			MetricsURL: env("METRICS_URL", "http://host.docker.internal:8000/metrics"),
			ResultsDir: env("RESULTS_DIR", "./results"),
		})
		if err != nil {
			return err
		}
		return agent.Serve(ctx, *address, handler)
	case "bench":
		address := flags.String("agent", "http://localhost:9464", "Benchmark agent URL")
		concurrency := flags.Int("concurrency", 4, "Concurrent streaming requests (1-256)")
		duration := flags.String("duration", "60s", "Time to schedule new requests; active requests drain")
		tokens := flags.Int("max-tokens", 128, "Maximum output tokens per request")
		sloTTFT := flags.String("slo-ttft", "", "Optional maximum time to first content (e.g. 500ms)")
		sloLatency := flags.String("slo-latency", "", "Optional maximum end-to-end request latency (e.g. 5s)")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		body, err := json.Marshal(agent.Request{Concurrency: *concurrency, Duration: *duration, MaxTokens: *tokens, SLOTTFT: *sloTTFT, SLOLatency: *sloLatency})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, *address+"/benchmark", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
			if err != nil {
				return err
			}
			return fmt.Errorf("agent HTTP %d: %s", resp.StatusCode, body)
		}
		var result benchmark.Result
		if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(result); err != nil {
			return err
		}
		return result.Err()
	case "share":
		dir := flags.String("results", "./results", "Directory containing reports when no paths are supplied")
		output := flags.String("output", "./results/share", "Output directory for PNG and Markdown")
		context := flags.String("context", "", "Shareable hardware, engine and workload notes")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		results, err := share.Load(*dir, flags.Args())
		if err != nil {
			return err
		}
		if err := share.Write(*output, results, *context); err != nil {
			return err
		}
		fmt.Printf("Wrote %s/comparison.png and %s/summary.md\n", *output, *output)
		return nil
	case "host":
		address := flags.String("listen", "127.0.0.1:9465", "Native host exporter listen address")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", host.Handler())
		return agent.Serve(ctx, *address, mux)
	case "simulate":
		address := flags.String("listen", ":8080", "Simulator listen address")
		slots := flags.Int("slots", 2, "Simulated inference slots")
		prefill := flags.Duration("prefill", 150*time.Millisecond, "Simulated prefill time")
		delay := flags.Duration("token-delay", 20*time.Millisecond, "Simulated per-token delay")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *slots < 1 || *slots > 256 || *prefill < 0 || *delay <= 0 {
			return errors.New("slots must be 1-256, prefill nonnegative and token-delay positive")
		}
		return agent.Serve(ctx, *address, simulator.Handler(*slots, *prefill, *delay))
	case "healthcheck":
		address := flags.String("address", "localhost:9464", "HTTP endpoint host:port")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if _, _, err := net.SplitHostPort(*address); err != nil {
			return err
		}
		client := &http.Client{Timeout: 2 * time.Second}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+*address+"/healthz", nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return errors.New("unhealthy HTTP status " + strconv.Itoa(resp.StatusCode))
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
