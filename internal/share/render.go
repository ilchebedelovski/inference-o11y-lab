package share

import (
	"bytes"
	"fmt"
	"html"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/ilchebedelovski/inference-o11y-lab/internal/benchmark"
	"golang.org/x/image/font"
	"gonum.org/v1/plot"
	plotfont "gonum.org/v1/plot/font"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"
	"gonum.org/v1/plot/vg/vgimg"
)

// Write generates a social card and a Markdown summary in dir.
func Write(dir string, results []benchmark.Result, context string) error {
	if len(results) == 0 || len(results) > maxRuns {
		return fmt.Errorf("select between 1 and %d reports", maxRuns)
	}
	var png bytes.Buffer
	if err := card(&png, results, context); err != nil {
		return fmt.Errorf("rendering card: %w", err)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("creating share directory: %w", err)
	}
	for _, file := range []struct {
		name string
		data []byte
	}{
		{"comparison.png", png.Bytes()},
		{"summary.md", []byte(markdown(results, context))},
	} {
		if err := os.WriteFile(filepath.Join(dir, file.name), file.data, 0644); err != nil {
			return fmt.Errorf("writing %s: %w", file.name, err)
		}
	}
	return nil
}

var (
	background = color.RGBA{R: 12, G: 19, B: 36, A: 255}
	panel      = color.RGBA{R: 24, G: 35, B: 56, A: 255}
	track      = color.RGBA{R: 43, G: 56, B: 77, A: 255}
	white      = color.RGBA{R: 242, G: 247, B: 255, A: 255}
	muted      = color.RGBA{R: 169, G: 185, B: 206, A: 255}
	teal       = color.RGBA{R: 63, G: 214, B: 189, A: 255}
	blue       = color.RGBA{R: 113, G: 167, B: 255, A: 255}
)

func card(out *bytes.Buffer, results []benchmark.Result, context string) error {
	const width, height = 1600, 900
	img := vgimg.NewWith(vgimg.UseWH(width, height), vgimg.UseDPI(72), vgimg.UseBackgroundColor(background))
	c := draw.New(img)
	text := func(x, y, size float64, text string, clr color.Color, bold bool, maxWidth vg.Length) {
		f := plotfont.From(plot.DefaultFont, vg.Length(size))
		f.Variant = "Sans"
		if bold {
			f.Weight = font.WeightBold
		}
		style := draw.TextStyle{Color: clr, Font: f, Handler: plot.DefaultTextHandler}
		text = clean(text)
		if maxWidth > 0 {
			original := text
			for len(text) > 0 {
				display := text
				if text != original {
					display += "..."
				}
				w, _, _ := style.Handler.Box(display, f)
				if w <= maxWidth {
					text = display
					break
				}
				runes := []rune(text)
				if len(runes) <= 1 {
					text = ""
					break
				}
				text = string(runes[:len(runes)-1])
			}
		}
		c.FillText(style, vg.Point{X: vg.Length(x), Y: vg.Length(height - y)}, text)
	}
	rect := func(x, y, w, h float64, clr color.Color) {
		c.FillPolygon(clr, []vg.Point{
			{X: vg.Length(x), Y: vg.Length(height - y)},
			{X: vg.Length(x + w), Y: vg.Length(height - y)},
			{X: vg.Length(x + w), Y: vg.Length(height - y - h)},
			{X: vg.Length(x), Y: vg.Length(height - y - h)},
		})
	}
	text(70, 76, 22, "INFERENCE O11Y LAB  /  BENCHMARK RESULTS", teal, true, 1460)
	title := "Inference benchmark"
	if len(results) > 1 {
		title = "Inference benchmark comparison"
	}
	text(70, 140, 50, title, white, true, 1460)
	if context == "" {
		context = "Add hardware, engine, quantization and workload details when sharing."
	}
	text(70, 185, 23, context, muted, false, 1460)

	rect(55, 215, 1490, 560, panel)
	if len(results) == 1 {
		r := results[0]
		text(85, 270, 35, r.Config.Model, white, true, 1400)
		text(85, 308, 23, fmt.Sprintf("%s  |  concurrency %d  |  max %d tokens  |  %.1fs wall", backend(r.Config.Backend), r.Config.Concurrency, r.Config.MaxTokens, r.WallSeconds), muted, false, 1400)
		text(85, 340, 20, fmt.Sprintf("%d successful  /  %d failed  |  %d missing usage  |  %s UTC", r.Succeeded, r.Failed, r.UsageMissing, r.StartedAt.UTC().Format("2006-01-02 15:04")), muted, false, 1400)
		type metric struct {
			name, value, note string
			color             color.Color
		}
		ttft, latency, tpot := "N/A", "N/A", "N/A"
		if r.TTFT.Count > 0 {
			ttft = fmt.Sprintf("%.3f s", r.TTFT.P95)
		}
		if r.Latency.Count > 0 {
			latency = fmt.Sprintf("%.3f s", r.Latency.P95)
		}
		if r.TPOT.Count > 0 {
			tpot = fmt.Sprintf("%.3f s", r.TPOT.P95)
		}
		throughput := rate(r)
		if r.UsageMissing > 0 && r.UsageMissing < r.Succeeded {
			throughput = fmt.Sprintf("%.2f", r.OutputTokensRate)
		}
		throughputNote := "Reported tokens / wall time"
		if r.UsageMissing > 0 && r.UsageMissing < r.Succeeded {
			throughputNote = "PARTIAL: some usage is missing"
		}
		metrics := []metric{
			{"OUTPUT TOKENS / SEC", throughput, throughputNote, teal},
			{"P95 TIME TO FIRST TOKEN", ttft, fmt.Sprintf("%d successful samples", r.TTFT.Count), blue},
			{"P95 REQUEST LATENCY", latency, fmt.Sprintf("%d successful samples", r.Latency.Count), blue},
			{"P95 TIME PER OUTPUT TOKEN", tpot, fmt.Sprintf("%d samples / arrival estimate", r.TPOT.Count), blue},
		}
		for i, m := range metrics {
			x := float64(85 + (i%2)*715)
			y := float64(365 + (i/2)*180)
			rect(x, y, 685, 155, track)
			text(x+25, y+37, 20, m.name, m.color, true, 630)
			text(x+25, y+99, 48, m.value, white, true, 630)
			text(x+25, y+131, 18, m.note, muted, false, 630)
		}
	} else {
		text(85, 262, 19, "MODEL / BACKEND / WORKLOAD", muted, true, 540)
		text(675, 262, 20, "OUTPUT TOKENS / SEC", teal, true, 360)
		text(1115, 262, 20, "P95 TIME TO FIRST TOKEN", blue, true, 390)
		text(675, 291, 17, "higher is better  /  wall time", muted, false, 360)
		text(1115, 291, 17, "lower is better  /  seconds", muted, false, 390)
		var maxRate, maxTTFT float64
		for _, r := range results {
			if r.UsageMissing < r.Succeeded && r.OutputTokensRate > maxRate {
				maxRate = r.OutputTokensRate
			}
			if r.TTFT.Count > 0 && r.TTFT.P95 > maxTTFT {
				maxTTFT = r.TTFT.P95
			}
		}
		start, step, modelSize := 340, 105, 25.0
		if len(results) == 2 {
			start, step, modelSize = 370, 175, 30
		} else if len(results) == 3 {
			start, step, modelSize = 360, 145, 28
		}
		for i, r := range results {
			y := float64(start + i*step)
			text(85, y, modelSize, fmt.Sprintf("%d  %s", i+1, r.Config.Model), white, true, 530)
			text(85, y+31, 20, fmt.Sprintf("%s  |  concurrency %d  |  max %d tokens", backend(r.Config.Backend), r.Config.Concurrency, r.Config.MaxTokens), muted, false, 530)
			text(85, y+57, 18, fmt.Sprintf("%d ok / %d failed  |  %d missing usage  |  %.1fs wall", r.Succeeded, r.Failed, r.UsageMissing, r.WallSeconds), muted, false, 530)
			rect(675, y+21, 290, 12, track)
			if r.UsageMissing < r.Succeeded {
				if maxRate > 0 {
					rect(675, y+21, 290*r.OutputTokensRate/maxRate, 12, teal)
				}
				value := fmt.Sprintf("%.2f", r.OutputTokensRate)
				if r.UsageMissing > 0 {
					value += " (partial)"
				}
				text(675, y, 28, value, white, true, 360)
			} else {
				text(675, y, 24, "N/A", muted, true, 360)
			}
			rect(1115, y+21, 290, 12, track)
			if r.TTFT.Count > 0 {
				if maxTTFT > 0 {
					rect(1115, y+21, 290*r.TTFT.P95/maxTTFT, 12, blue)
				}
				text(1115, y, 28, fmt.Sprintf("%.3f s", r.TTFT.P95), white, true, 360)
			} else {
				text(1115, y, 24, "N/A", muted, true, 360)
			}
		}
	}
	text(70, 820, 19, "Reported tokens only; missing usage makes throughput partial. Failed requests excluded from latency.", muted, false, 1460)
	text(70, 854, 19, "Closed-loop workload  |  p95 is nearest-rank  |  See the accompanying summary for details", muted, false, 1460)
	_, err := (vgimg.PngCanvas{Canvas: img}).WriteTo(out)
	return err
}

func clean(s string) string {
	return strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
}

func backend(s string) string {
	if s == "simulator" {
		return "simulator (synthetic)"
	}
	return s
}

func escape(s string) string {
	s = html.EscapeString(clean(s))
	return strings.NewReplacer("\\", "\\\\", "|", "\\|", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]").Replace(s)
}

func duration(d benchmark.Distribution, value float64) string {
	if d.Count == 0 {
		return "N/A"
	}
	return fmt.Sprintf("%.3f", value)
}

func rate(r benchmark.Result) string {
	if r.Succeeded == 0 || r.UsageMissing == r.Succeeded {
		return "N/A"
	}
	if r.UsageMissing > 0 {
		return fmt.Sprintf("%.2f (partial)", r.OutputTokensRate)
	}
	return fmt.Sprintf("%.2f", r.OutputTokensRate)
}

func markdown(results []benchmark.Result, context string) string {
	var b strings.Builder
	b.WriteString("# Inference benchmark results\n\n![Benchmark comparison](comparison.png)\n\n")
	if strings.TrimSpace(context) != "" {
		fmt.Fprintf(&b, "**Context:** %s\n\n", escape(context))
	} else {
		b.WriteString("**Context:** Add hardware, engine/version, quantization, workload and cache state before sharing.\n\n")
	}
	b.WriteString("| # | Model | Backend / configuration | Concurrency | Max tokens | Load / wall (s) | OK / failed | Missing usage | Output tok/s | TTFT p50 / p95 (s) | Latency p95 (s) | TPOT p95 (s) |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |\n")
	for i, r := range results {
		fmt.Fprintf(&b, "| %d | %s | %s | %d | %d | %.1f / %.1f | %d / %d | %d | %s | %s / %s | %s | %s |\n",
			i+1, escape(r.Config.Model), escape(backend(r.Config.Backend)), r.Config.Concurrency, r.Config.MaxTokens,
			r.LoadSeconds, r.WallSeconds, r.Succeeded, r.Failed, r.UsageMissing, rate(r),
			duration(r.TTFT, r.TTFT.P50), duration(r.TTFT, r.TTFT.P95), duration(r.Latency, r.Latency.P95), duration(r.TPOT, r.TPOT.P95))
	}
	b.WriteString("\n## Runs\n\n")
	for i, r := range results {
		fmt.Fprintf(&b, "- **%d:** `%s`, %s; TTFT samples: %d, latency samples: %d, TPOT samples: %d.\n", i+1, escape(r.ID), r.StartedAt.UTC().Format(time.RFC3339), r.TTFT.Count, r.Latency.Count, r.TPOT.Count)
	}
	b.WriteString("\nOutput tok/s uses reported tokens divided by wall time including drain; partial usage excludes missing reports. Latencies cover successful requests only. Percentiles use nearest-rank; TPOT is an arrival-based estimate. Runs use closed-loop concurrency, and differing settings or workloads may not be directly comparable. See Grafana for time-series and host/backend metrics.\n")
	return b.String()
}
