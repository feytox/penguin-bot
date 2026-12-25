package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/feytox/penguin-bot/internal/llm"
)

func TestCompleteMultimodalAndSkipsThoughts(t *testing.T) {
	t.Parallel()

	var capturedBody string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		capturedBody = string(body)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{
				{
					"content": map[string]any{
						"role": "model",
						"parts": []map[string]any{
							{"text": "hidden thought", "thought": true},
							{"text": "visible answer"},
						},
					},
				},
			},
			"usageMetadata": map[string]any{
				"promptTokenCount":     12,
				"candidatesTokenCount": 5,
			},
		})
	}))
	defer srv.Close()

	client, err := New(context.Background(), "test-key", srv.URL, srv.Client())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	imgData := []byte("fake-png-bytes")
	temp := 0.3

	resp, err := client.Complete(context.Background(), llm.Request{
		Model:       "gemini-2.5-flash",
		System:      "Be brief.",
		Temperature: &temp,
		MaxTokens:   256,
		Messages: []llm.Message{
			{
				Role:    llm.RoleUser,
				Content: "What is on screen?",
				Images: []llm.Image{
					{MIMEType: "image/png", Data: imgData},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	if resp.Text != "visible answer" {
		t.Fatalf("resp.Text = %q, want %q", resp.Text, "visible answer")
	}

	if resp.Usage.InputTokens != 12 || resp.Usage.OutputTokens != 5 {
		t.Fatalf("unexpected usage = %+v", resp.Usage)
	}

	wantB64 := base64.StdEncoding.EncodeToString(imgData)
	if !strings.Contains(capturedBody, wantB64) || !strings.Contains(capturedBody, "image/png") {
		t.Fatalf("request body missing inline image: %s", capturedBody)
	}
}
