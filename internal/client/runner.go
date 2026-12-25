package client

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/feytox/penguin-bot/internal/capture"
	"github.com/feytox/penguin-bot/internal/protocol"
	"github.com/feytox/penguin-bot/internal/tlsutil"
)

const (
	defaultInitialBackoff = 1 * time.Second
	defaultMaxBackoff     = 30 * time.Second
	defaultCaptureTimeout = 15 * time.Second
	defaultWriteTimeout   = 15 * time.Second
	healthySessionWindow  = 10 * time.Second
)

type RunnerOption func(*Runner)

func WithBackoff(initial, maxDelay time.Duration) RunnerOption {
	return func(r *Runner) {
		if initial > 0 {
			r.initialBackoff = initial
		}

		if maxDelay > 0 {
			r.maxBackoff = maxDelay
		}
	}
}

func WithCaptureTimeout(timeout time.Duration) RunnerOption {
	return func(r *Runner) {
		if timeout > 0 {
			r.captureTimeout = timeout
		}
	}
}

type Runner struct {
	cfg            Config
	capturer       capture.Capturer
	logger         *slog.Logger
	initialBackoff time.Duration
	maxBackoff     time.Duration
	captureTimeout time.Duration
}

func NewRunner(cfg Config, capturer capture.Capturer, logger *slog.Logger, opts ...RunnerOption) (*Runner, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	if capturer == nil {
		return nil, errors.New("capturer is required")
	}

	if logger == nil {
		logger = slog.Default()
	}

	r := &Runner{
		cfg:            cfg,
		capturer:       capturer,
		logger:         logger,
		initialBackoff: defaultInitialBackoff,
		maxBackoff:     defaultMaxBackoff,
		captureTimeout: defaultCaptureTimeout,
	}

	for _, opt := range opts {
		opt(r)
	}

	return r, nil
}

func (r *Runner) Run(ctx context.Context) error {
	dialOpts, err := r.buildDialOptions()
	if err != nil {
		return err
	}

	backoff := r.initialBackoff

	for {
		if ctx.Err() != nil {
			return nil
		}

		connectedAt := time.Now()
		err := r.runSession(ctx, dialOpts)

		if ctx.Err() != nil {
			return nil
		}

		if time.Since(connectedAt) >= healthySessionWindow {
			backoff = r.initialBackoff
		}

		r.logger.Warn("connection ended, scheduling reconnect", "err", err, "backoff", backoff)

		timer := time.NewTimer(backoff)

		select {
		case <-ctx.Done():
			timer.Stop()

			return nil
		case <-timer.C:
		}

		backoff = min(backoff*2, r.maxBackoff)
	}
}

func (r *Runner) buildDialOptions() (*websocket.DialOptions, error) {
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+r.cfg.Token)

	opts := &websocket.DialOptions{
		HTTPHeader: headers,
	}

	u, err := url.Parse(r.cfg.ServerURL)
	if err != nil {
		return nil, fmt.Errorf("parse server url: %w", err)
	}

	if u.Scheme == "wss" && strings.TrimSpace(r.cfg.CertSHA256) != "" {
		tlsCfg, err := tlsutil.PinnedClientTLSConfig(r.cfg.CertSHA256)
		if err != nil {
			return nil, err
		}

		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = tlsCfg
		opts.HTTPClient = &http.Client{Transport: transport}
	}

	return opts, nil
}

func (r *Runner) runSession(ctx context.Context, dialOpts *websocket.DialOptions) error {
	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	conn, resp, err := websocket.Dial(dialCtx, r.cfg.ServerURL, dialOpts)

	cancel()

	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	if err != nil {
		return fmt.Errorf("dial server: %w", err)
	}

	conn.SetReadLimit(protocol.MaxFrameSize)
	r.logger.Info("connected to server", "url", r.cfg.ServerURL)

	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "closing")
	}()

	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			return fmt.Errorf("read frame: %w", err)
		}

		if msgType != websocket.MessageBinary {
			continue
		}

		frame, err := protocol.DecodeFrame(data)
		if err != nil {
			r.logger.Warn("decode incoming frame failed", "err", err)

			continue
		}

		if frame.Header.Type != protocol.TypeScreenshotRequest {
			r.logger.Warn("ignoring unknown request type", "type", frame.Header.Type)

			continue
		}

		if err := r.handleScreenshot(ctx, conn, frame.Header.ID); err != nil {
			return err
		}
	}
}

func (r *Runner) handleScreenshot(ctx context.Context, conn *websocket.Conn, reqID string) error {
	capCtx, cancel := context.WithTimeout(ctx, r.captureTimeout)
	imgBytes, capErr := r.capturer.CapturePrimary(capCtx)

	cancel()

	var respFrame protocol.Frame

	if capErr != nil {
		r.logger.Error("screenshot capture failed", "req_id", reqID, "err", capErr)
		respFrame = protocol.Frame{
			Header: protocol.Header{
				Type:  protocol.TypeError,
				ID:    reqID,
				Error: capErr.Error(),
			},
		}
	} else {
		respFrame = protocol.Frame{
			Header: protocol.Header{
				Type:     protocol.TypeScreenshotResponse,
				ID:       reqID,
				MimeType: "image/png",
			},
			Payload: imgBytes,
		}
	}

	raw, err := protocol.EncodeFrame(respFrame)
	if err != nil {
		return fmt.Errorf("encode response frame: %w", err)
	}

	writeCtx, writeCancel := context.WithTimeout(ctx, defaultWriteTimeout)
	err = conn.Write(writeCtx, websocket.MessageBinary, raw)

	writeCancel()

	if err != nil {
		return fmt.Errorf("write response frame: %w", err)
	}

	return nil
}
