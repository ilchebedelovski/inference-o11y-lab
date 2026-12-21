package host

import (
	"context"
	"log/slog"
	"net/http"
	"runtime"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
)

type collector struct {
	mu    sync.Mutex
	cpu   *prometheus.Desc
	used  *prometheus.Desc
	total *prometheus.Desc
	swap  *prometheus.Desc
	up    *prometheus.Desc
	info  *prometheus.Desc
}

func Handler() http.Handler {
	c := &collector{
		cpu:   prometheus.NewDesc("llm_host_cpu_usage_ratio", "Native host CPU busy ratio averaged across logical CPUs.", nil, nil),
		used:  prometheus.NewDesc("llm_host_memory_used_bytes", "Native host used physical memory (OS-dependent accounting).", nil, nil),
		total: prometheus.NewDesc("llm_host_memory_total_bytes", "Native host total physical memory.", nil, nil),
		swap:  prometheus.NewDesc("llm_host_swap_used_bytes", "Native host used swap.", nil, nil),
		up:    prometheus.NewDesc("llm_host_collection_success", "Whether all host resource probes succeeded.", nil, nil),
		info:  prometheus.NewDesc("llm_host_info", "Native exporter operating system and architecture.", []string{"os", "arch"}, nil),
	}
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	return promhttp.HandlerFor(reg, promhttp.HandlerOpts{})
}

func (c *collector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.cpu, c.used, c.total, c.swap, c.up, c.info} {
		ch <- d
	}
}

func (c *collector) Collect(ch chan<- prometheus.Metric) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	success := 1.0
	percent, err := cpu.PercentWithContext(ctx, 200*time.Millisecond, false)
	if err != nil || len(percent) != 1 {
		slog.Error("host CPU collection failed", "error", err)
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.cpu, prometheus.GaugeValue, percent[0]/100)
	}
	memory, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		slog.Error("host memory collection failed", "error", err)
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.used, prometheus.GaugeValue, float64(memory.Used))
		ch <- prometheus.MustNewConstMetric(c.total, prometheus.GaugeValue, float64(memory.Total))
	}
	swap, err := mem.SwapMemoryWithContext(ctx)
	if err != nil {
		slog.Error("host swap collection failed", "error", err)
		success = 0
	} else {
		ch <- prometheus.MustNewConstMetric(c.swap, prometheus.GaugeValue, float64(swap.Used))
	}
	ch <- prometheus.MustNewConstMetric(c.up, prometheus.GaugeValue, success)
	ch <- prometheus.MustNewConstMetric(c.info, prometheus.GaugeValue, 1, runtime.GOOS, runtime.GOARCH)
}
