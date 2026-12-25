package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()

	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	t.Cleanup(func() {
		_ = s.Close()
	})

	return s
}

func TestClientLifecycleAndAuth(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := openTestStore(t)

	const owner int64 = 1001

	c1, token1, err := s.CreateClient(ctx, owner, "laptop")
	if err != nil {
		t.Fatalf("CreateClient(c1) error = %v", err)
	}

	if token1 == "" {
		t.Fatalf("expected non-empty token")
	}

	settings, err := s.GetUserSettings(ctx, owner)
	if err != nil {
		t.Fatalf("GetUserSettings() error = %v", err)
	}

	if settings.ActiveClientID != c1.ID {
		t.Fatalf("ActiveClientID = %q, want %q", settings.ActiveClientID, c1.ID)
	}

	authed, err := s.AuthenticateClient(ctx, token1)
	if err != nil {
		t.Fatalf("AuthenticateClient() error = %v", err)
	}

	if authed.ID != c1.ID || authed.LastSeenAt == nil {
		t.Fatalf("unexpected authed client: %+v", authed)
	}

	if _, authErr := s.AuthenticateClient(ctx, "wrong-token"); !errors.Is(authErr, ErrInvalidToken) {
		t.Fatalf("wrong token error = %v, want %v", authErr, ErrInvalidToken)
	}

	var storedHash string
	if queryErr := s.db.QueryRowContext(ctx, `SELECT token_hash FROM clients WHERE id = ?`, c1.ID).Scan(&storedHash); queryErr != nil {
		t.Fatalf("query token_hash: %v", queryErr)
	}

	if storedHash == token1 {
		t.Fatalf("plain token must not be stored in database")
	}

	c2, _, err := s.CreateClient(ctx, owner, "desktop")
	if err != nil {
		t.Fatalf("CreateClient(c2) error = %v", err)
	}

	clients, err := s.ListClients(ctx, owner)
	if err != nil {
		t.Fatalf("ListClients() error = %v", err)
	}

	if len(clients) != 2 {
		t.Fatalf("len(clients) = %d, want 2", len(clients))
	}

	if revokeErr := s.RevokeClient(ctx, owner, c1.ID); revokeErr != nil {
		t.Fatalf("RevokeClient(c1) error = %v", revokeErr)
	}

	if _, authErr := s.AuthenticateClient(ctx, token1); !errors.Is(authErr, ErrInvalidToken) {
		t.Fatalf("revoked token error = %v, want %v", authErr, ErrInvalidToken)
	}

	settings, err = s.GetUserSettings(ctx, owner)
	if err != nil {
		t.Fatalf("GetUserSettings() after revoke error = %v", err)
	}

	if settings.ActiveClientID != c2.ID {
		t.Fatalf("ActiveClientID after revoke = %q, want fallback %q", settings.ActiveClientID, c2.ID)
	}

	if revokeErr := s.RevokeClient(ctx, owner, c1.ID); !errors.Is(revokeErr, ErrNotFound) {
		t.Fatalf("double revoke error = %v, want %v", revokeErr, ErrNotFound)
	}
}

func TestUserSettingsPersistence(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "persist.db")

	s1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("first Open() error = %v", err)
	}

	const owner int64 = 2002

	c1, _, err := s1.CreateClient(ctx, owner, "pc-1")
	if err != nil {
		t.Fatalf("CreateClient(c1) error = %v", err)
	}

	c2, _, err := s1.CreateClient(ctx, owner, "pc-2")
	if err != nil {
		t.Fatalf("CreateClient(c2) error = %v", err)
	}

	if setErr := s1.SetActiveClient(ctx, owner, c2.ID); setErr != nil {
		t.Fatalf("SetActiveClient() error = %v", setErr)
	}

	if setErr := s1.SetSendAsDocument(ctx, owner, true); setErr != nil {
		t.Fatalf("SetSendAsDocument() error = %v", setErr)
	}

	if setErr := s1.SetActiveClient(ctx, 9999, c1.ID); !errors.Is(setErr, ErrNotFound) {
		t.Fatalf("cross-owner SetActiveClient() error = %v, want %v", setErr, ErrNotFound)
	}

	if closeErr := s1.Close(); closeErr != nil {
		t.Fatalf("s1.Close() error = %v", closeErr)
	}

	s2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("second Open() error = %v", err)
	}
	defer s2.Close()

	settings, err := s2.GetUserSettings(ctx, owner)
	if err != nil {
		t.Fatalf("GetUserSettings() after reopen error = %v", err)
	}

	if settings.ActiveClientID != c2.ID || !settings.SendAsDocument {
		t.Fatalf("unexpected settings after reopen: %+v", settings)
	}
}
