package benchmark

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Measurement struct {
	Duration time.Duration
	TTFT     time.Duration
	Decode   time.Duration
	Usage    *Usage
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

func Stream(ctx context.Context, client *http.Client, cfg Config) (Measurement, error) {
	body, err := json.Marshal(map[string]any{
		"model": cfg.Model, "messages": []map[string]string{{"role": "user", "content": cfg.Prompt}},
		"stream": true, "stream_options": map[string]bool{"include_usage": true},
		"max_tokens": cfg.MaxTokens, "temperature": 0,
	})
	if err != nil {
		return Measurement{}, err
	}
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(cfg.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Measurement{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return Measurement{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		// Do not log response bodies: upstream errors can echo prompts or credentials.
		return Measurement{}, fmt.Errorf("upstream HTTP %d", resp.StatusCode)
	}
	if !strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return Measurement{}, errors.New("upstream response is not text/event-stream")
	}
	return readStream(resp.Body, start)
}

func readStream(reader io.Reader, start time.Time) (Measurement, error) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 4<<20)
	var data []string
	var first, last time.Time
	var measurement Measurement
	dispatch := func() (bool, error) {
		if len(data) == 0 {
			return false, nil
		}
		payload := strings.Join(data, "\n")
		data = nil
		if payload == "[DONE]" {
			if first.IsZero() {
				return false, errors.New("stream ended without generated content")
			}
			measurement.Duration = time.Since(start)
			measurement.TTFT = first.Sub(start)
			measurement.Decode = last.Sub(first)
			return true, nil
		}
		var event struct {
			Error json.RawMessage `json:"error"`
			Usage *struct {
				Prompt     *int `json:"prompt_tokens"`
				Completion *int `json:"completion_tokens"`
			} `json:"usage"`
			Choices []struct {
				Delta struct {
					Content   string          `json:"content"`
					Reasoning string          `json:"reasoning_content"`
					Tools     json.RawMessage `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(payload), &event); err != nil {
			return false, fmt.Errorf("invalid SSE JSON: %w", err)
		}
		if len(event.Error) > 0 && string(event.Error) != "null" {
			return false, errors.New("upstream reported a streaming error")
		}
		if event.Usage != nil {
			if event.Usage.Prompt == nil || event.Usage.Completion == nil ||
				*event.Usage.Prompt < 0 || *event.Usage.Completion < 0 {
				return false, errors.New("invalid or incomplete token usage")
			}
			measurement.Usage = &Usage{*event.Usage.Prompt, *event.Usage.Completion}
		}
		for _, choice := range event.Choices {
			delta := choice.Delta
			if delta.Content != "" || delta.Reasoning != "" || (len(delta.Tools) > 0 && string(delta.Tools) != "null" && string(delta.Tools) != "[]") {
				now := time.Now()
				if first.IsZero() {
					first = now
				}
				last = now
			}
		}
		return false, nil
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			done, err := dispatch()
			if err != nil || done {
				return measurement, err
			}
		} else if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
	if err := scanner.Err(); err != nil {
		return measurement, fmt.Errorf("reading SSE: %w", err)
	}
	// Some servers close immediately after [DONE], without a final blank line.
	done, err := dispatch()
	if err != nil {
		return measurement, err
	}
	if !done {
		return measurement, errors.New("truncated stream: missing [DONE]")
	}
	return measurement, nil
}
