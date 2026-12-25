package hub

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/feytox/penguin-bot/internal/protocol"
	"github.com/feytox/penguin-bot/internal/store"
)

func openHubTestEnv(t *testing.T) (*store.Store, *Hub, *httptest.Server) {
	t.Helper()

	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	h := New(s, nil, WithPingTiming(200*time.Millisecond, 100*time.Millisecond))
	srv := httptest.NewServer(h)

	t.Cleanup(func() {
		h.Close()
		srv.Close()
		_ = s.Close()
	})

	return s, h, srv
}

func wsURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http")
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}

		time.Sleep(15 * time.Millisecond)
	}

	t.Fatalf("condition not met within %s", timeout)
}

func TestHubAuthRejection(t *testing.T) {
	t.Parallel()

	_, _, srv := openHubTestEnv(t)

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET without auth failed: %v", err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status without auth = %d, want 401", resp.StatusCode)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest error = %v", err)
	}

	req.Header.Set("Authorization", "Bearer bogus-token")

	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET with invalid token failed: %v", err)
	}

	resp2.Body.Close()

	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status with invalid token = %d, want 401", resp2.StatusCode)
	}
}

func TestHubScreenshotFlowAndErrors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, h, srv := openHubTestEnv(t)

	c, token, err := s.CreateClient(ctx, 100, "desktop")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	if _, reqErr := h.RequestScreenshot(ctx, c.ID); !errors.Is(reqErr, ErrClientOffline) {
		t.Fatalf("offline RequestScreenshot() error = %v, want %v", reqErr, ErrClientOffline)
	}

	conn, resp, err := websocket.Dial(ctx, wsURL(srv.URL), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}

	if err != nil {
		t.Fatalf("websocket.Dial() error = %v", err)
	}

	defer conn.Close(websocket.StatusNormalClosure, "done")

	waitUntil(t, 2*time.Second, func() bool {
		return h.IsOnline(c.ID)
	})

	wantPayload := []byte("fake-png-bytes")

	go func() {
		_, data, readErr := conn.Read(ctx)
		if readErr != nil {
			return
		}

		reqFrame, decErr := protocol.DecodeFrame(data)
		if decErr != nil {
			return
		}

		resRaw, _ := protocol.EncodeFrame(protocol.Frame{
			Header: protocol.Header{
				Type:     protocol.TypeScreenshotResponse,
				ID:       reqFrame.Header.ID,
				MimeType: "image/png",
			},
			Payload: wantPayload,
		})
		_ = conn.Write(ctx, websocket.MessageBinary, resRaw)
	}()

	got, err := h.RequestScreenshot(ctx, c.ID)
	if err != nil {
		t.Fatalf("RequestScreenshot() error = %v", err)
	}

	if !bytes.Equal(got, wantPayload) {
		t.Fatalf("payload = %q, want %q", got, wantPayload)
	}

	go func() {
		_, data, readErr := conn.Read(ctx)
		if readErr != nil {
			return
		}

		reqFrame, decErr := protocol.DecodeFrame(data)
		if decErr != nil {
			return
		}

		resRaw, _ := protocol.EncodeFrame(protocol.Frame{
			Header: protocol.Header{
				Type:  protocol.TypeError,
				ID:    reqFrame.Header.ID,
				Error: "kwin unauthorized",
			},
		})
		_ = conn.Write(ctx, websocket.MessageBinary, resRaw)
	}()

	if _, reqErr := h.RequestScreenshot(ctx, c.ID); reqErr == nil || !strings.Contains(reqErr.Error(), "kwin unauthorized") {
		t.Fatalf("error response = %v, want kwin unauthorized", reqErr)
	}

	h.Disconnect(c.ID)

	waitUntil(t, 2*time.Second, func() bool {
		return !h.IsOnline(c.ID)
	})
}

func TestHubDisconnectUnblocksPendingRequest(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s, h, srv := openHubTestEnv(t)

	c, token, err := s.CreateClient(ctx, 200, "laptop")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	conn, resp, err := websocket.Dial(ctx, wsURL(srv.URL), &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}

	if err != nil {
		t.Fatalf("websocket.Dial() error = %v", err)
	}

	waitUntil(t, 2*time.Second, func() bool {
		return h.IsOnline(c.ID)
	})

	errCh := make(chan error, 1)

	go func() {
		_, reqErr := h.RequestScreenshot(ctx, c.ID)
		errCh <- reqErr
	}()

	time.Sleep(50 * time.Millisecond)

	_ = conn.Close(websocket.StatusGoingAway, "bye")

	select {
	case reqErr := <-errCh:
		if !errors.Is(reqErr, ErrClientDisconnected) {
			t.Fatalf("error = %v, want %v", reqErr, ErrClientDisconnected)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("RequestScreenshot did not unblock after disconnect")
	}
}
