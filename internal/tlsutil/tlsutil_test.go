package tlsutil

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureSelfSignedPersistsAcrossCalls(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")

	cert1, pin1, err := EnsureSelfSigned(certPath, keyPath)
	if err != nil {
		t.Fatalf("first EnsureSelfSigned() error = %v", err)
	}

	if len(pin1) != 64 {
		t.Fatalf("pin length = %d, want 64", len(pin1))
	}

	cert2, pin2, err := EnsureSelfSigned(certPath, keyPath)
	if err != nil {
		t.Fatalf("second EnsureSelfSigned() error = %v", err)
	}

	if pin1 != pin2 {
		t.Fatalf("pins differ across reload: %s vs %s", pin1, pin2)
	}

	if cert1.Leaf.SerialNumber.Cmp(cert2.Leaf.SerialNumber) != 0 {
		t.Fatalf("serial numbers differ across reload")
	}
}

func TestPinnedClientTLSConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	cert, pin, err := EnsureSelfSigned(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		t.Fatalf("EnsureSelfSigned() error = %v", err)
	}

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	srv.TLS = ServerTLSConfig(cert)

	srv.StartTLS()
	defer srv.Close()

	clientTLS, err := PinnedClientTLSConfig("SHA256:" + strings.ToUpper(pin))
	if err != nil {
		t.Fatalf("PinnedClientTLSConfig() error = %v", err)
	}

	httpClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: clientTLS},
	}

	resp, err := httpClient.Get(srv.URL)
	if err != nil {
		t.Fatalf("GET with matching pin failed: %v", err)
	}

	resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}

	wrongPin := strings.Repeat("0", 64)
	if wrongPin == pin {
		wrongPin = strings.Repeat("1", 64)
	}

	badTLS, err := PinnedClientTLSConfig(wrongPin)
	if err != nil {
		t.Fatalf("PinnedClientTLSConfig(wrongPin) error = %v", err)
	}

	badClient := &http.Client{
		Transport: &http.Transport{TLSClientConfig: badTLS},
	}

	badResp, err := badClient.Get(srv.URL)
	if err == nil {
		badResp.Body.Close()
		t.Fatalf("GET with wrong pin unexpectedly succeeded")
	}

	if !errors.Is(err, ErrPinMismatch) {
		t.Fatalf("error = %v, want %v", err, ErrPinMismatch)
	}
}

func TestNormalizePinErrors(t *testing.T) {
	t.Parallel()

	if _, err := NormalizePin("not-hex"); !errors.Is(err, ErrInvalidPin) {
		t.Fatalf("NormalizePin(not-hex) error = %v, want %v", err, ErrInvalidPin)
	}

	if _, err := PinnedClientTLSConfig("abcd"); !errors.Is(err, ErrInvalidPin) {
		t.Fatalf("PinnedClientTLSConfig(abcd) error = %v, want %v", err, ErrInvalidPin)
	}
}

func TestEnsureSelfSignedIncompletePair(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls.crt")
	keyPath := filepath.Join(dir, "tls.key")

	_, _, err := EnsureSelfSigned(certPath, keyPath)
	if err != nil {
		t.Fatalf("initial EnsureSelfSigned() error = %v", err)
	}

	if _, _, err := EnsureSelfSigned(certPath, filepath.Join(dir, "missing.key")); err == nil {
		t.Fatalf("expected error for incomplete key pair")
	}

	cfg := ServerTLSConfig(tls.Certificate{})
	if cfg.MinVersion != tls.VersionTLS13 {
		t.Fatalf("MinVersion = %d, want TLS 1.3", cfg.MinVersion)
	}
}
