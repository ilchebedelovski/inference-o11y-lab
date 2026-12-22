package benchmark

import "github.com/prometheus/client_golang/prometheus"

type Metrics struct {
	requests *prometheus.CounterVec
	inflight *prometheus.GaugeVec
	duration *prometheus.HistogramVec
	ttft     *prometheus.HistogramVec
	span     *prometheus.HistogramVec
	tpot     *prometheus.HistogramVec
	tokens   *prometheus.CounterVec
	missing  *prometheus.CounterVec
	running  prometheus.Gauge
}

func NewMetrics(reg prometheus.Registerer) *Metrics {
	labels := []string{"model", "backend", "concurrency"}
	m := &Metrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "llm_requests_total", Help: "Completed requests by outcome."}, append(append([]string{}, labels...), "status")),
		inflight: prometheus.NewGaugeVec(prometheus.GaugeOpts{Name: "llm_requests_in_flight", Help: "Active streaming requests."}, labels),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "llm_request_duration_seconds", Help: "Successful end-to-end request latency.", Buckets: []float64{.1, .25, .5, 1, 2, 5, 10, 20, 30, 60, 120, 300, 600}}, labels),
		ttft:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "llm_ttft_seconds", Help: "Time to first generated content, including queueing and prefill.", Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 30, 60, 120, 300}}, labels),
		span:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "llm_content_span_seconds", Help: "First-to-last content arrival span for successful streams with multiple content events.", Buckets: []float64{.01, .025, .05, .1, .25, .5, 1, 2, 5, 10, 20, 30, 60, 120, 300, 600}}, labels),
		tpot:     prometheus.NewHistogramVec(prometheus.HistogramOpts{Name: "llm_tpot_seconds", Help: "Estimated time per output token from content arrival span and reported completion usage.", Buckets: []float64{.001, .005, .01, .02, .04, .08, .16, .32, .64, 1, 2, 5}}, labels),
		tokens:   prometheus.NewCounterVec(prometheus.CounterOpts{Name: "llm_tokens_total", Help: "Server-reported tokens from successful requests; never estimated from SSE events."}, append(append([]string{}, labels...), "direction")),
		missing:  prometheus.NewCounterVec(prometheus.CounterOpts{Name: "llm_usage_missing_total", Help: "Successful streams without token usage; token throughput excludes these requests."}, labels),
		running:  prometheus.NewGauge(prometheus.GaugeOpts{Name: "llm_benchmark_running", Help: "Whether a benchmark is running."}),
	}
	reg.MustRegister(m.requests, m.inflight, m.duration, m.ttft, m.span, m.tpot, m.tokens, m.missing, m.running)
	return m
}

func (m *Metrics) observe(labels []string, result Measurement, err error) {
	status := "success"
	if err != nil {
		status = "error"
	}
	m.requests.WithLabelValues(append(append([]string{}, labels...), status)...).Inc()
	if err != nil {
		return
	}
	m.duration.WithLabelValues(labels...).Observe(result.Duration.Seconds())
	m.ttft.WithLabelValues(labels...).Observe(result.TTFT.Seconds())
	if result.Decode > 0 {
		m.span.WithLabelValues(labels...).Observe(result.Decode.Seconds())
	}
	if result.Usage == nil {
		m.missing.WithLabelValues(labels...).Inc()
		return
	}
	m.tokens.WithLabelValues(append(append([]string{}, labels...), "input")...).Add(float64(result.Usage.PromptTokens))
	m.tokens.WithLabelValues(append(append([]string{}, labels...), "output")...).Add(float64(result.Usage.CompletionTokens))
	if result.Usage.CompletionTokens > 1 && result.Decode > 0 {
		m.tpot.WithLabelValues(labels...).Observe(result.Decode.Seconds() / float64(result.Usage.CompletionTokens-1))
	}
}
