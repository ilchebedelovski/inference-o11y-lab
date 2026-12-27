package benchmark

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Config struct {
	BaseURL        string        `json:"-"`
	APIKey         string        `json:"-"`
	Model          string        `json:"model"`
	Backend        string        `json:"backend"`
	Prompt         string        `json:"-"`
	Concurrency    int           `json:"concurrency"`
	Duration       time.Duration `json:"-"`
	RequestTimeout time.Duration `json:"-"`
	MaxTokens      int           `json:"max_tokens"`
	SLOTTFT        time.Duration `json:"-"`
	SLOLatency     time.Duration `json:"-"`
}

func (c Config) Validate() error {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("API_BASE_URL must be an HTTP(S) base URL without credentials, query or fragment")
	}
	if strings.TrimSpace(c.Model) == "" || strings.TrimSpace(c.Backend) == "" || strings.TrimSpace(c.Prompt) == "" {
		return errors.New("MODEL, BACKEND_LABEL and PROMPT must not be empty")
	}
	if c.Concurrency < 1 || c.Concurrency > 256 {
		return errors.New("concurrency must be between 1 and 256")
	}
	if c.Duration < time.Second || c.Duration > 24*time.Hour {
		return errors.New("duration must be between 1s and 24h")
	}
	if c.RequestTimeout < time.Second || c.RequestTimeout > time.Hour {
		return errors.New("request timeout must be between 1s and 1h")
	}
	if c.MaxTokens < 1 || c.MaxTokens > 131072 {
		return errors.New("max tokens must be between 1 and 131072")
	}
	if c.SLOTTFT < 0 || c.SLOLatency < 0 {
		return errors.New("SLO thresholds must be positive when specified")
	}
	return nil
}

type Distribution struct {
	Count int     `json:"count"`
	Mean  float64 `json:"mean"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
}

type Result struct {
	ID               string         `json:"id"`
	Config           Config         `json:"config"`
	StartedAt        time.Time      `json:"started_at"`
	FinishedAt       time.Time      `json:"finished_at"`
	LoadSeconds      float64        `json:"load_seconds"`
	WallSeconds      float64        `json:"wall_seconds"`
	Succeeded        int            `json:"succeeded"`
	Failed           int            `json:"failed"`
	UsageMissing     int            `json:"usage_missing"`
	InputTokens      int64          `json:"input_tokens"`
	OutputTokens     int64          `json:"output_tokens"`
	RequestsRate     float64        `json:"successful_requests_per_second"`
	InputTokensRate  float64        `json:"input_tokens_per_second"`
	OutputTokensRate float64        `json:"output_tokens_per_second"`
	Latency          Distribution   `json:"latency_seconds"`
	TTFT             Distribution   `json:"ttft_seconds"`
	TPOT             Distribution   `json:"tpot_seconds"`
	ContentSpan      *Distribution  `json:"content_span_seconds,omitempty"`
	Errors           map[string]int `json:"errors"`
	ErrorDetails     map[string]int `json:"error_details,omitempty"`
	SLO              *SLOResult     `json:"slo,omitempty"`
}

type SLOResult struct {
	TTFTSeconds    float64 `json:"ttft_limit_seconds,omitempty"`
	LatencySeconds float64 `json:"latency_limit_seconds,omitempty"`
	Met            int     `json:"met"`
	Goodput        float64 `json:"goodput_requests_per_second"`
}

func meetsSLO(cfg Config, m Measurement) bool {
	return (cfg.SLOTTFT == 0 || m.TTFT <= cfg.SLOTTFT) &&
		(cfg.SLOLatency == 0 || m.Duration <= cfg.SLOLatency)
}

func summarize(values []float64) Distribution {
	d := Distribution{Count: len(values)}
	if len(values) == 0 {
		return d
	}
	sort.Float64s(values)
	for _, v := range values {
		d.Mean += v / float64(len(values))
	}
	quantile := func(q float64) float64 { return values[int(math.Ceil(q*float64(len(values))))-1] }
	d.P50, d.P95, d.P99 = quantile(.50), quantile(.95), quantile(.99)
	return d
}

func failureDetail(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "request timeout"
	case errors.Is(err, context.Canceled):
		return "request cancelled"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case errors.Is(err, io.EOF):
		return "EOF"
	}
	message := err.Error()
	if status, ok := strings.CutPrefix(message, "upstream HTTP "); ok {
		if code, parseErr := strconv.Atoi(status); parseErr == nil && code >= 100 && code <= 599 {
			return "upstream HTTP " + strconv.Itoa(code)
		}
	}
	switch message {
	case "upstream response is not text/event-stream", "stream ended without generated content",
		"upstream reported a streaming error", "invalid or incomplete token usage",
		"truncated stream: missing [DONE]":
		return message
	}
	if strings.HasPrefix(message, "invalid SSE JSON: ") {
		return "invalid SSE JSON"
	}
	return "unclassified error (details omitted; see agent logs)"
}

func Run(ctx context.Context, cfg Config, metrics *Metrics) Result {
	start := time.Now().UTC()
	result := Result{ID: start.Format("20060102T150405.000000000Z"), Config: cfg, StartedAt: start, LoadSeconds: cfg.Duration.Seconds(), Errors: map[string]int{}}
	if cfg.SLOTTFT > 0 || cfg.SLOLatency > 0 {
		result.SLO = &SLOResult{TTFTSeconds: cfg.SLOTTFT.Seconds(), LatencySeconds: cfg.SLOLatency.Seconds()}
	}
	labels := []string{cfg.Model, cfg.Backend, strconv.Itoa(cfg.Concurrency)}
	metrics.running.Set(1)
	defer metrics.running.Set(0)
	// Establish zero series before traffic, so short runs still have a rate baseline.
	for _, status := range []string{"success", "error"} {
		metrics.requests.WithLabelValues(append(append([]string{}, labels...), status)...).Add(0)
	}
	for _, direction := range []string{"input", "output"} {
		metrics.tokens.WithLabelValues(append(append([]string{}, labels...), direction)...).Add(0)
	}
	metrics.missing.WithLabelValues(labels...).Add(0)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConnsPerHost = cfg.Concurrency
	transport.MaxConnsPerHost = cfg.Concurrency
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	deadline := start.Add(cfg.Duration)
	var mu sync.Mutex
	var workers sync.WaitGroup
	var latencies, ttfts, tpots, contentSpans []float64
	for range cfg.Concurrency {
		workers.Go(func() {
			for ctx.Err() == nil && time.Now().Before(deadline) {
				requestCtx, cancel := context.WithTimeout(ctx, cfg.RequestTimeout)
				metrics.inflight.WithLabelValues(labels...).Inc()
				measurement, err := Stream(requestCtx, client, cfg)
				metrics.inflight.WithLabelValues(labels...).Dec()
				cancel()
				metrics.observe(labels, measurement, err)
				mu.Lock()
				if err != nil {
					result.Failed++
					kind := "stream"
					if errors.Is(err, context.DeadlineExceeded) {
						kind = "timeout"
					} else if errors.Is(err, context.Canceled) {
						kind = "cancelled"
					}
					result.Errors[kind]++
					if result.ErrorDetails == nil {
						result.ErrorDetails = make(map[string]int)
					}
					result.ErrorDetails[failureDetail(err)]++
					slog.Warn("benchmark request failed", "kind", kind, "error", err)
				} else {
					result.Succeeded++
					if result.SLO != nil && meetsSLO(cfg, measurement) {
						result.SLO.Met++
					}
					latencies = append(latencies, measurement.Duration.Seconds())
					ttfts = append(ttfts, measurement.TTFT.Seconds())
					if measurement.Decode > 0 {
						contentSpans = append(contentSpans, measurement.Decode.Seconds())
					}
					if measurement.Usage == nil {
						result.UsageMissing++
					} else {
						result.InputTokens += int64(measurement.Usage.PromptTokens)
						result.OutputTokens += int64(measurement.Usage.CompletionTokens)
						if measurement.Usage.CompletionTokens > 1 && measurement.Decode > 0 {
							tpots = append(tpots, measurement.Decode.Seconds()/float64(measurement.Usage.CompletionTokens-1))
						}
					}
				}
				mu.Unlock()
				if err != nil {
					// Bound retry traffic and logs when a backend is unavailable.
					select {
					case <-ctx.Done():
						return
					case <-time.After(100 * time.Millisecond):
					}
				}
			}
		})
	}
	workers.Wait()
	result.FinishedAt = time.Now().UTC()
	result.WallSeconds = time.Since(start).Seconds()
	result.RequestsRate = float64(result.Succeeded) / result.WallSeconds
	result.InputTokensRate = float64(result.InputTokens) / result.WallSeconds
	result.OutputTokensRate = float64(result.OutputTokens) / result.WallSeconds
	if result.SLO != nil {
		result.SLO.Goodput = float64(result.SLO.Met) / result.WallSeconds
	}
	result.Latency, result.TTFT, result.TPOT = summarize(latencies), summarize(ttfts), summarize(tpots)
	if len(contentSpans) > 0 {
		span := summarize(contentSpans)
		result.ContentSpan = &span
	}
	slog.Info("benchmark complete", "id", result.ID, "succeeded", result.Succeeded, "failed", result.Failed)
	return result
}

func (r Result) Err() error {
	if r.Failed > 0 || r.Succeeded == 0 {
		return fmt.Errorf("benchmark failed: %d successful, %d failed requests", r.Succeeded, r.Failed)
	}
	return nil
}
