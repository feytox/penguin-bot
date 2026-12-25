package llm

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

type stubClient struct {
	calls int
	fn    func(call int) (Response, error)
}

func (s *stubClient) Complete(_ context.Context, _ Request) (Response, error) {
	s.calls++

	return s.fn(s.calls)
}

func TestRetryingRetriesTemporaryErrors(t *testing.T) {
	t.Parallel()

	stub := &stubClient{
		fn: func(call int) (Response, error) {
			if call < 3 {
				return Response{}, &Error{Provider: "Test", Status: http.StatusTooManyRequests, Message: "slow down"}
			}

			return Response{Text: "ok"}, nil
		},
	}

	client := &Retrying{
		Client: stub,
		Policy: RetryPolicy{
			Attempts:      4,
			BaseDelay:     time.Millisecond,
			MaxDelay:      5 * time.Millisecond,
			MaxRetryAfter: time.Second,
		},
	}

	resp, err := client.Complete(context.Background(), Request{})
	if err != nil {
		t.Fatalf("Complete() error = %v", err)
	}

	if resp.Text != "ok" || stub.calls != 3 {
		t.Fatalf("resp = %q, calls = %d, want ok and 3", resp.Text, stub.calls)
	}
}

func TestRetryingDoesNotRetryPermanentErrors(t *testing.T) {
	t.Parallel()

	stub := &stubClient{
		fn: func(int) (Response, error) {
			return Response{}, &Error{Provider: "Test", Status: http.StatusUnauthorized, Message: "bad key"}
		},
	}

	client := &Retrying{
		Client: stub,
		Policy: RetryPolicy{
			Attempts:      4,
			BaseDelay:     time.Millisecond,
			MaxDelay:      5 * time.Millisecond,
			MaxRetryAfter: time.Second,
		},
	}

	_, err := client.Complete(context.Background(), Request{})
	if err == nil {
		t.Fatalf("expected error")
	}

	if stub.calls != 1 {
		t.Fatalf("calls = %d, want 1", stub.calls)
	}

	var perr *Error
	if !errors.As(err, &perr) || perr.Status != http.StatusUnauthorized {
		t.Fatalf("unexpected error = %v", err)
	}
}

func TestParseRetryAfter(t *testing.T) {
	t.Parallel()

	h := http.Header{}
	h.Set("Retry-After-Ms", "250")

	if got := ParseRetryAfter(h); got != 250*time.Millisecond {
		t.Fatalf("ParseRetryAfter(ms) = %v", got)
	}

	h = http.Header{}
	h.Set("Retry-After", "3")

	if got := ParseRetryAfter(h); got != 3*time.Second {
		t.Fatalf("ParseRetryAfter(sec) = %v", got)
	}
}
