package secrets

import (
	"bytes"
	"fmt"
	"testing"
)

func TestBoxRoundTrip(t *testing.T) {
	t.Parallel()

	key := bytes.Repeat([]byte{0x42}, KeySize)

	box, err := New(key)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	plain := []byte("sk-live-secret-token-123456")
	sealed := box.Seal(plain)

	if bytes.Equal(sealed, plain) {
		t.Fatalf("sealed bytes equal plaintext")
	}

	got, err := box.Open(sealed)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	if !bytes.Equal(got, plain) {
		t.Fatalf("Open() = %q, want %q", got, plain)
	}

	sealed[len(sealed)-1] ^= 0xff

	if _, err := box.Open(sealed); err == nil {
		t.Fatalf("expected error on tampered ciphertext")
	}
}

func TestBoxInvalidInputs(t *testing.T) {
	t.Parallel()

	if _, err := New([]byte("short")); err == nil {
		t.Fatalf("expected error for short key")
	}

	box, err := New(bytes.Repeat([]byte{0x11}, KeySize))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if _, err := box.Open([]byte("tiny")); err == nil {
		t.Fatalf("expected error for short ciphertext")
	}
}

func TestSecretRedactionAndKeyHint(t *testing.T) {
	t.Parallel()

	s := Secret("sk-1234567890abcd")

	if got := fmt.Sprint(s); got != "[REDACTED]" {
		t.Fatalf("String() = %q", got)
	}

	if got := fmt.Sprintf("%#v", s); got != "[REDACTED]" {
		t.Fatalf("GoString() = %q", got)
	}

	if got := s.LogValue().String(); got != "[REDACTED]" {
		t.Fatalf("LogValue() = %q", got)
	}

	if got := s.Reveal(); got != "sk-1234567890abcd" {
		t.Fatalf("Reveal() = %q", got)
	}

	if got := KeyHint("short"); got != "" {
		t.Fatalf("KeyHint(short) = %q, want empty", got)
	}

	if got := KeyHint("sk-1234567890abcd"); got != "abcd" {
		t.Fatalf("KeyHint() = %q, want abcd", got)
	}
}
