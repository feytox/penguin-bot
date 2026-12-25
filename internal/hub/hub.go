package hub

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/feytox/penguin-bot/internal/protocol"
	"github.com/feytox/penguin-bot/internal/store"
)

const (
	defaultPingInterval = 25 * time.Second
	defaultPingTimeout  = 10 * time.Second
	writeTimeout        = 15 * time.Second
)

var (
	ErrClientOffline      = errors.New("client is offline")
	ErrClientDisconnected = errors.New("client disconnected during request")
)

type Authenticator interface {
	AuthenticateClient(ctx context.Context, plainToken string) (store.Client, error)
	TouchClient(ctx context.Context, clientID string) error
}

type screenshotResult struct {
	data []byte
	err  error
}

type session struct {
	clientID  string
	conn      *websocket.Conn
	writeMu   sync.Mutex
	pendingMu sync.Mutex
	pending   map[string]chan screenshotResult
	done      chan struct{}
	closeOnce sync.Once
}

func newSession(clientID string, conn *websocket.Conn) *session {
	return &session{
		clientID: clientID,
		conn:     conn,
		pending:  make(map[string]chan screenshotResult),
		done:     make(chan struct{}),
	}
}

func (s *session) writeFrame(ctx context.Context, frame protocol.Frame) error {
	raw, err := protocol.EncodeFrame(frame)
	if err != nil {
		return err
	}

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	writeCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()

	if err := s.conn.Write(writeCtx, websocket.MessageBinary, raw); err != nil {
		return fmt.Errorf("write websocket frame: %w", err)
	}

	return nil
}

func (s *session) registerPending(reqID string) chan screenshotResult {
	ch := make(chan screenshotResult, 1)

	s.pendingMu.Lock()
	s.pending[reqID] = ch
	s.pendingMu.Unlock()

	return ch
}

func (s *session) removePending(reqID string) {
	s.pendingMu.Lock()
	delete(s.pending, reqID)
	s.pendingMu.Unlock()
}

func (s *session) deliver(reqID string, res screenshotResult) {
	s.pendingMu.Lock()

	ch, ok := s.pending[reqID]
	if ok {
		delete(s.pending, reqID)
	}

	s.pendingMu.Unlock()

	if ok {
		ch <- res
	}
}

func (s *session) close(code websocket.StatusCode, reason string) {
	s.closeOnce.Do(func() {
		close(s.done)
		_ = s.conn.Close(code, reason)

		s.pendingMu.Lock()
		for id, ch := range s.pending {
			ch <- screenshotResult{err: ErrClientDisconnected}

			delete(s.pending, id)
		}
		s.pendingMu.Unlock()
	})
}

type Option func(*Hub)

func WithPingTiming(interval, timeout time.Duration) Option {
	return func(h *Hub) {
		if interval > 0 {
			h.pingInterval = interval
		}

		if timeout > 0 {
			h.pingTimeout = timeout
		}
	}
}

type Hub struct {
	auth         Authenticator
	logger       *slog.Logger
	pingInterval time.Duration
	pingTimeout  time.Duration

	mu       sync.RWMutex
	sessions map[string]*session
}

func New(auth Authenticator, logger *slog.Logger, opts ...Option) *Hub {
	if logger == nil {
		logger = slog.Default()
	}

	h := &Hub{
		auth:         auth,
		logger:       logger,
		pingInterval: defaultPingInterval,
		pingTimeout:  defaultPingTimeout,
		sessions:     make(map[string]*session),
	}

	for _, opt := range opts {
		opt(h)
	}

	return h
}

func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, ok := bearerToken(r.Header.Get("Authorization"))
	if !ok {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)

		return
	}

	client, err := h.auth.AuthenticateClient(r.Context(), token)
	if err != nil {
		if errors.Is(err, store.ErrInvalidToken) {
			http.Error(w, "invalid token", http.StatusUnauthorized)

			return
		}

		h.logger.Error("authenticate client failed", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)

		return
	}

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		h.logger.Warn("accept websocket failed", "client_id", client.ID, "err", err)

		return
	}

	conn.SetReadLimit(protocol.MaxFrameSize)

	sess := newSession(client.ID, conn)
	h.registerSession(sess)
	h.logger.Info("client connected", "client_id", client.ID, "name", client.Name)

	defer func() {
		h.unregisterSession(sess)
		sess.close(websocket.StatusNormalClosure, "session ended")
		h.logger.Info("client disconnected", "client_id", client.ID, "name", client.Name)
	}()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go h.pingLoop(ctx, sess)

	h.readLoop(ctx, sess)
}

func (h *Hub) registerSession(sess *session) {
	h.mu.Lock()
	prev := h.sessions[sess.clientID]
	h.sessions[sess.clientID] = sess
	h.mu.Unlock()

	if prev != nil {
		prev.close(websocket.StatusGoingAway, "replaced by newer connection")
	}
}

func (h *Hub) unregisterSession(sess *session) {
	h.mu.Lock()
	if h.sessions[sess.clientID] == sess {
		delete(h.sessions, sess.clientID)
	}
	h.mu.Unlock()
}

func (h *Hub) pingLoop(ctx context.Context, sess *session) {
	ticker := time.NewTicker(h.pingInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.done:
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, h.pingTimeout)
			err := sess.conn.Ping(pingCtx)

			cancel()

			if err != nil {
				h.logger.Warn("client ping failed", "client_id", sess.clientID, "err", err)
				sess.close(websocket.StatusGoingAway, "ping timeout")

				return
			}

			if err := h.auth.TouchClient(ctx, sess.clientID); err != nil {
				h.logger.Warn("touch client failed", "client_id", sess.clientID, "err", err)
			}
		}
	}
}

func (h *Hub) readLoop(ctx context.Context, sess *session) {
	for {
		msgType, data, err := sess.conn.Read(ctx)
		if err != nil {
			return
		}

		if msgType != websocket.MessageBinary {
			h.logger.Warn("ignoring non-binary websocket frame", "client_id", sess.clientID)

			continue
		}

		frame, err := protocol.DecodeFrame(data)
		if err != nil {
			h.logger.Warn("decode frame failed", "client_id", sess.clientID, "err", err)

			continue
		}

		switch frame.Header.Type {
		case protocol.TypeScreenshotResponse:
			sess.deliver(frame.Header.ID, screenshotResult{data: frame.Payload})
		case protocol.TypeError:
			errMsg := frame.Header.Error
			if errMsg == "" {
				errMsg = "unknown client error"
			}

			sess.deliver(frame.Header.ID, screenshotResult{err: errors.New(errMsg)})
		default:
			h.logger.Warn("unexpected frame type from client", "client_id", sess.clientID, "type", frame.Header.Type)
		}
	}
}

func (h *Hub) RequestScreenshot(ctx context.Context, clientID string) ([]byte, error) {
	h.mu.RLock()
	sess, ok := h.sessions[clientID]
	h.mu.RUnlock()

	if !ok {
		return nil, ErrClientOffline
	}

	reqID, err := randomRequestID()
	if err != nil {
		return nil, err
	}

	resCh := sess.registerPending(reqID)
	defer sess.removePending(reqID)

	reqFrame := protocol.Frame{
		Header: protocol.Header{
			Type: protocol.TypeScreenshotRequest,
			ID:   reqID,
		},
	}

	if err := sess.writeFrame(ctx, reqFrame); err != nil {
		return nil, fmt.Errorf("send screenshot request: %w", err)
	}

	select {
	case res := <-resCh:
		if res.err != nil {
			return nil, res.err
		}

		return res.data, nil
	case <-sess.done:
		return nil, ErrClientDisconnected
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (h *Hub) IsOnline(clientID string) bool {
	h.mu.RLock()
	_, ok := h.sessions[clientID]
	h.mu.RUnlock()

	return ok
}

func (h *Hub) Disconnect(clientID string) {
	h.mu.Lock()

	sess, ok := h.sessions[clientID]
	if ok {
		delete(h.sessions, clientID)
	}

	h.mu.Unlock()

	if ok {
		sess.close(websocket.StatusPolicyViolation, "client revoked")
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	sessions := make([]*session, 0, len(h.sessions))

	for id, sess := range h.sessions {
		sessions = append(sessions, sess)
		delete(h.sessions, id)
	}
	h.mu.Unlock()

	for _, sess := range sessions {
		sess.close(websocket.StatusGoingAway, "server shutting down")
	}
}

func bearerToken(header string) (string, bool) {
	const prefix = "Bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}

	token := strings.TrimSpace(header[len(prefix):])
	if token == "" {
		return "", false
	}

	return token, true
}

func randomRequestID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate request id: %w", err)
	}

	return hex.EncodeToString(buf), nil
}
