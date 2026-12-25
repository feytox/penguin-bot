package llm

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"syscall"
	"time"
)

type Error struct {
	Provider   string
	Status     int
	Message    string
	RetryAfter time.Duration
	Attempts   int
	Err        error
}

func (e *Error) Error() string {
	if e.Status == 0 {
		return fmt.Sprintf("%s: request failed: %v", e.Provider, e.Err)
	}

	return fmt.Sprintf("%s: HTTP %d: %s", e.Provider, e.Status, e.Message)
}

func (e *Error) Unwrap() error {
	return e.Err
}

func (e *Error) Temporary() bool {
	switch e.Status {
	case 0:
		if ne, ok := errors.AsType[net.Error](e.Err); ok && ne.Timeout() {
			return true
		}

		return errors.Is(e.Err, syscall.ECONNRESET) ||
			errors.Is(e.Err, syscall.ECONNREFUSED) ||
			errors.Is(e.Err, io.ErrUnexpectedEOF)
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}

	return e.Status >= 500
}

type RetryPolicy struct {
	Attempts      int
	BaseDelay     time.Duration
	MaxDelay      time.Duration
	MaxRetryAfter time.Duration
}

var DefaultRetryPolicy = RetryPolicy{
	Attempts:      4,
	BaseDelay:     2 * time.Second,
	MaxDelay:      20 * time.Second,
	MaxRetryAfter: time.Minute,
}

type Retrying struct {
	Client Client
	Policy RetryPolicy
}

func WithRetry(c Client) *Retrying {
	return &Retrying{
		Client: c,
		Policy: DefaultRetryPolicy,
	}
}

func (r *Retrying) Complete(ctx context.Context, req Request) (Response, error) {
	for attempt := 1; ; attempt++ {
		resp, err := r.Client.Complete(ctx, req)
		if err == nil || !r.wait(ctx, err, attempt) {
			return resp, err
		}
	}
}

func (r *Retrying) wait(ctx context.Context, err error, attempt int) bool {
	p := r.Policy

	perr, ok := errors.AsType[*Error](err)
	if !ok || !perr.Temporary() || ctx.Err() != nil {
		return false
	}

	perr.Attempts = attempt
	if attempt >= p.Attempts {
		return false
	}

	delay, ok := p.delay(attempt, perr.RetryAfter)
	if !ok {
		return false
	}

	if deadline, has := ctx.Deadline(); has && time.Until(deadline) < delay {
		return false
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (p RetryPolicy) delay(attempt int, retryAfter time.Duration) (time.Duration, bool) {
	if retryAfter > p.MaxRetryAfter {
		return 0, false
	}

	d := min(p.BaseDelay<<min(attempt-1, 16), p.MaxDelay)
	d += jitterDuration(d / 4)

	return max(d, retryAfter), true
}

func jitterDuration(maxJitter time.Duration) time.Duration {
	if maxJitter <= 0 {
		return 0
	}

	n, err := rand.Int(rand.Reader, big.NewInt(int64(maxJitter)+1))
	if err != nil {
		return 0
	}

	return time.Duration(n.Int64())
}

func ParseRetryAfter(h http.Header) time.Duration {
	if ms, err := strconv.ParseFloat(h.Get("Retry-After-Ms"), 64); err == nil && ms > 0 {
		return time.Duration(ms * float64(time.Millisecond))
	}

	v := h.Get("Retry-After")
	if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}

	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}

	return 0
}
