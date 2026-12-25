package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feytox/penguin-bot/internal/llm"
)

func TestCompleteMultimodalAndOpenRouterHeaders(t *testing.T) {
	t.Parallel()

	var (
		capturedBody    string
		capturedTitle   string
		capturedReferer string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)
		capturedTitle = r.Header.Get("X-Title")
		capturedReferer = r.Header.Get("HTTP-Referer")

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-1",
			"choices": []map[string]any{
				{
					"index": 0,
					"message": map[string]any{
						"role":    "assistant",
						"content": "looks like a terminal",
					},
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     20,
				"completion_tokens": 7,
			},
		})
	}))
	defer srv.Close()

	client := NewOpenRouter(Config{
		APIKey:     "sk-or-test",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})

	imgData := []byte("png-data")

	resp, err := client.Complete(context.Background(), llm.Request{
		Model:  "openai/gpt-4.1-mini",
		System: "Analyze screenshot.",
		Messages: []llm.Message{
			{
				Role:    llm.RoleUser,
				Content: "Describe this",
				Images: []llm.Image{
					{MIMEType: "image/png", Data: imgData},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	if resp.Text != "looks like a terminal" {
		t.Fatalf("resp.Text = %q", resp.Text)
	}

	if capturedTitle != "penguin-bot" || capturedReferer == "" {
		t.Fatalf("missing openrouter headers: title=%q referer=%q", capturedTitle, capturedReferer)
	}

	wantURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imgData)
	if !strings.Contains(capturedBody, wantURL) {
		t.Fatalf("request body missing data URL: %s", capturedBody)
	}
}

func TestCompleteWrapsHTTPStatusError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "5")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
	}))
	defer srv.Close()

	client := New(Config{
		APIKey:     "sk-test",
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
	})

	_, err := client.Complete(context.Background(), llm.Request{
		Model:    "gpt-4.1-mini",
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
	})
	if err == nil {
		t.Fatalf("expected error")
	}

	var perr *llm.Error
	if !errors.As(err, &perr) || perr.Status != http.StatusTooManyRequests || !perr.Temporary() {
		t.Fatalf("unexpected error = %v", err)
	}
}
