package client

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/feytox/penguin-bot/internal/hub"
	"github.com/feytox/penguin-bot/internal/store"
	"github.com/feytox/penguin-bot/internal/tlsutil"
)

type stubCapturer struct {
	data []byte
	err  error
}

func (s stubCapturer) CapturePrimary(_ context.Context) ([]byte, error) {
	if s.err != nil {
		return nil, s.err
	}

	return s.data, nil
}

func TestSaveLoadConfigPermissions(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.json")
	pin := strings.Repeat("a", 64)

	want := Config{
		ServerURL:  "wss://127.0.0.1:8443/ws",
		Token:      "secret-token",
		CertSHA256: "SHA256:" + strings.ToUpper(pin),
	}

	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("os.Stat() error = %v", err)
	}

	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config perm = %o, want 600", perm)
	}

	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}

	if got.ServerURL != want.ServerURL || got.Token != want.Token || got.CertSHA256 != pin {
		t.Fatalf("loaded config = %+v", got)
	}

	bad := Config{ServerURL: "https://example.com", Token: "t"}
	if err := SaveConfig(path, bad); err == nil {
		t.Fatalf("expected error for non-websocket scheme")
	}
}

func TestRunnerPinnedTLSAndReconnect(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	dir := t.TempDir()

	s, err := store.Open(ctx, filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	defer s.Close()

	cert, pin, err := tlsutil.EnsureSelfSigned(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		t.Fatalf("EnsureSelfSigned() error = %v", err)
	}

	h := hub.New(s, nil)
	defer h.Close()

	srv := httptest.NewUnstartedServer(h)
	srv.TLS = tlsutil.ServerTLSConfig(cert)

	srv.StartTLS()
	defer srv.Close()

	c, token, err := s.CreateClient(ctx, 42, "kde-laptop")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	wssURL := "wss" + strings.TrimPrefix(srv.URL, "https")
	wantPNG := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a}

	runner, err := NewRunner(
		Config{
			ServerURL:  wssURL,
			Token:      token,
			CertSHA256: pin,
		},
		stubCapturer{data: wantPNG},
		nil,
		WithBackoff(50*time.Millisecond, 200*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewRunner() error = %v", err)
	}

	doneCh := make(chan error, 1)

	go func() {
		doneCh <- runner.Run(ctx)
	}()

	waitForOnline(t, h, c.ID, 3*time.Second)

	got, err := h.RequestScreenshot(ctx, c.ID)
	if err != nil {
		t.Fatalf("RequestScreenshot() error = %v", err)
	}

	if !bytes.Equal(got, wantPNG) {
		t.Fatalf("screenshot bytes = %x, want %x", got, wantPNG)
	}

	h.Disconnect(c.ID)

	waitForOnline(t, h, c.ID, 3*time.Second)

	gotAfterReconnect, err := h.RequestScreenshot(ctx, c.ID)
	if err != nil {
		t.Fatalf("RequestScreenshot() after reconnect error = %v", err)
	}

	if !bytes.Equal(gotAfterReconnect, wantPNG) {
		t.Fatalf("screenshot after reconnect = %x, want %x", gotAfterReconnect, wantPNG)
	}

	cancel()

	select {
	case runErr := <-doneCh:
		if runErr != nil {
			t.Fatalf("Run() error = %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("runner did not shut down after cancel")
	}
}

func TestRunnerRejectsWrongPin(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()

	dir := t.TempDir()

	s, err := store.Open(ctx, filepath.Join(dir, "pin.db"))
	if err != nil {
		t.Fatalf("store.Open() error = %v", err)
	}

	defer s.Close()

	cert, pin, err := tlsutil.EnsureSelfSigned(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		t.Fatalf("EnsureSelfSigned() error = %v", err)
	}

	h := hub.New(s, nil)
	defer h.Close()

	srv := httptest.NewUnstartedServer(h)
	srv.TLS = tlsutil.ServerTLSConfig(cert)

	srv.StartTLS()
	defer srv.Close()

	c, token, err := s.CreateClient(ctx, 77, "bad-pin")
	if err != nil {
		t.Fatalf("CreateClient() error = %v", err)
	}

	wrongPin := strings.Repeat("0", 64)
	if wrongPin == pin {
		wrongPin = strings.Repeat("1", 64)
	}

	runner, err := NewRunner(
		Config{
			ServerURL:  "wss" + strings.TrimPrefix(srv.URL, "https"),
			Token:      token,
			CertSHA256: wrongPin,
		},
		stubCapturer{data: []byte("png")},
		nil,
		WithBackoff(50*time.Millisecond, 100*time.Millisecond),
	)
	if err != nil {
		t.Fatalf("NewRunner() error = %v", err)
	}

	_ = runner.Run(ctx)

	if h.IsOnline(c.ID) {
		t.Fatalf("client connected despite wrong TLS pin")
	}
}

func waitForOnline(t *testing.T, h *hub.Hub, clientID string, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if h.IsOnline(clientID) {
			return
		}

		time.Sleep(20 * time.Millisecond)
	}

	t.Fatalf("client %s did not come online within %s", clientID, timeout)
}
