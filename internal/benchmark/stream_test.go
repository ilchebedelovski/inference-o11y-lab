package benchmark

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestReadStream(t *testing.T) {
	tests := []struct {
		name, stream string
		wantErr      string
		wantUsage    bool
	}{
		{"usage is not chunk count", "data: {\"choices\":[{\"delta\":{\"content\":\"many tokens in one chunk\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":7}}\n\ndata: [DONE]\n\n", "", true},
		{"missing usage stays unknown", ": heartbeat\r\n\r\ndata: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thinking\"}}]}\r\n\r\ndata: [DONE]", "", false},
		{"multiline SSE", "data: {\"choices\":\ndata: [{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n", "", false},
		{"truncated", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n", "missing [DONE]", false},
		{"role is not a token", "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\ndata: [DONE]\n\n", "without generated content", false},
		{"upstream error", "data: {\"error\":{\"message\":\"failed\"}}\n\n", "streaming error", false},
		{"bad JSON", "data: {invalid}\n\n", "invalid SSE JSON", false},
		{"negative usage", "data: {\"usage\":{\"prompt_tokens\":2,\"completion_tokens\":-1}}\n\n", "invalid or incomplete token usage", false},
		{"incomplete usage", "data: {\"usage\":{\"completion_tokens\":3}}\n\n", "invalid or incomplete token usage", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readStream(strings.NewReader(tt.stream), time.Now())
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v; want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if (got.Usage != nil) != tt.wantUsage {
				t.Fatalf("usage presence = %v", got.Usage != nil)
			}
			if tt.wantUsage && (got.Usage.CompletionTokens != 7 || got.Usage.PromptTokens != 12) {
				t.Fatalf("incorrect usage: %+v", got.Usage)
			}
			if got.TTFT < 0 || got.Duration < got.TTFT {
				t.Fatalf("invalid timings: %+v", got)
			}
		})
	}
}

func TestStreamTTFTIgnoresRoleAndUsage(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("incorrect request: %s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\"}}]}\n\n")
		flusher.Flush()
		time.Sleep(60 * time.Millisecond)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		flusher.Flush()
		time.Sleep(30 * time.Millisecond)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" world\"}}]}\n\ndata: {\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2}}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()
	got, err := Stream(context.Background(), upstream.Client(), Config{BaseURL: upstream.URL + "/api/v1/", APIKey: "test-key"})
	if err != nil {
		t.Fatal(err)
	}
	if got.TTFT < 55*time.Millisecond || got.Decode < 25*time.Millisecond {
		t.Fatalf("role event incorrectly counted or content timing lost: %+v", got)
	}
}

func TestStreamHTTPAndTimeoutErrors(t *testing.T) {
	t.Run("HTTP status", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "private response", http.StatusUnauthorized)
		}))
		defer server.Close()
		_, err := Stream(context.Background(), server.Client(), Config{BaseURL: server.URL})
		if err == nil || err.Error() != "upstream HTTP 401" {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("request deadline", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		defer server.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err := Stream(ctx, server.Client(), Config{BaseURL: server.URL})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v; want deadline exceeded", err)
		}
	})
}
