package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/feytox/penguin-bot/internal/secrets"
)

func openTestStoreWithBox(t *testing.T) *Store {
	t.Helper()

	box, err := secrets.New(bytes.Repeat([]byte{0x7a}, secrets.KeySize))
	if err != nil {
		t.Fatalf("secrets.New() error = %v", err)
	}

	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "llm.db"), WithEncryptionBox(box))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}

	t.Cleanup(func() {
		_ = s.Close()
	})

	return s
}

func TestMigrateV1ToV2PreservesExistingData(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "v1.db")

	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}

	const legacyV1 = `
CREATE TABLE clients (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	owner_tg_id INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	last_seen_at INTEGER,
	revoked_at INTEGER
);
CREATE INDEX idx_clients_owner ON clients(owner_tg_id);
CREATE TABLE user_settings (
	tg_user_id INTEGER PRIMARY KEY,
	active_client_id TEXT REFERENCES clients(id) ON DELETE SET NULL,
	send_as_document INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL
);
INSERT INTO clients (id, name, token_hash, owner_tg_id, created_at) VALUES ('c1', 'laptop', 'hash1', 42, 1000);
INSERT INTO user_settings (tg_user_id, active_client_id, send_as_document, updated_at) VALUES (42, 'c1', 1, 1000);
PRAGMA user_version = 1;`

	if _, execErr := rawDB.ExecContext(ctx, legacyV1); execErr != nil {
		t.Fatalf("seed v1 db: %v", execErr)
	}

	if closeErr := rawDB.Close(); closeErr != nil {
		t.Fatalf("close v1 db: %v", closeErr)
	}

	box, err := secrets.New(bytes.Repeat([]byte{0x33}, secrets.KeySize))
	if err != nil {
		t.Fatalf("secrets.New() error = %v", err)
	}

	s, err := Open(ctx, dbPath, WithEncryptionBox(box))
	if err != nil {
		t.Fatalf("Open(v2) error = %v", err)
	}
	defer s.Close()

	settings, err := s.GetUserSettings(ctx, 42)
	if err != nil {
		t.Fatalf("GetUserSettings() error = %v", err)
	}

	if settings.ActiveClientID != "c1" || !settings.SendAsDocument {
		t.Fatalf("lost v1 user_settings after migration: %+v", settings)
	}

	p, err := s.CreateProvider(ctx, 42, "openrouter", "OR", "", "sk-or-secret-1234")
	if err != nil {
		t.Fatalf("CreateProvider() after migration error = %v", err)
	}

	m, err := s.CreateModel(ctx, 42, p.ID, "google/gemini-2.5-flash", "Gemini", nil, 0)
	if err != nil {
		t.Fatalf("CreateModel() error = %v", err)
	}

	settings, err = s.GetUserSettings(ctx, 42)
	if err != nil {
		t.Fatalf("GetUserSettings() after CreateModel error = %v", err)
	}

	if settings.ActiveModelID != m.ID || settings.ActiveClientID != "c1" {
		t.Fatalf("unexpected settings: %+v", settings)
	}
}

func TestProviderModelLifecycleAndEncryption(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := openTestStoreWithBox(t)

	const owner int64 = 1001

	p, err := s.CreateProvider(ctx, owner, "gemini", "My Gemini", "", "AIza-super-secret-9876")
	if err != nil {
		t.Fatalf("CreateProvider() error = %v", err)
	}

	if p.KeyHint != "9876" || p.APIKey.Reveal() != "" {
		t.Fatalf("unexpected created provider: %+v", p)
	}

	var storedCipher []byte
	if queryErr := s.db.QueryRowContext(ctx, `SELECT api_key_enc FROM providers WHERE id = ?`, p.ID).Scan(&storedCipher); queryErr != nil {
		t.Fatalf("query api_key_enc: %v", queryErr)
	}

	if bytes.Contains(storedCipher, []byte("AIza-super-secret-9876")) {
		t.Fatalf("plaintext api key stored in sqlite")
	}

	loaded, err := s.GetProvider(ctx, owner, p.ID)
	if err != nil {
		t.Fatalf("GetProvider() error = %v", err)
	}

	if loaded.APIKey.Reveal() != "AIza-super-secret-9876" {
		t.Fatalf("decrypted key = %q", loaded.APIKey.Reveal())
	}

	if _, crossErr := s.GetProvider(ctx, 9999, p.ID); !errors.Is(crossErr, ErrNotFound) {
		t.Fatalf("cross-owner GetProvider() = %v, want ErrNotFound", crossErr)
	}

	temp := 0.4

	m1, err := s.CreateModel(ctx, owner, p.ID, "gemini-2.5-flash", "Flash", &temp, 1024)
	if err != nil {
		t.Fatalf("CreateModel(m1) error = %v", err)
	}

	m2, err := s.CreateModel(ctx, owner, p.ID, "gemini-2.5-pro", "Pro", nil, 0)
	if err != nil {
		t.Fatalf("CreateModel(m2) error = %v", err)
	}

	settings, err := s.GetUserSettings(ctx, owner)
	if err != nil || settings.ActiveModelID != m1.ID {
		t.Fatalf("initial ActiveModelID = %q, err = %v, want %q", settings.ActiveModelID, err, m1.ID)
	}

	if delErr := s.DeleteModel(ctx, owner, m1.ID); delErr != nil {
		t.Fatalf("DeleteModel(m1) error = %v", delErr)
	}

	settings, err = s.GetUserSettings(ctx, owner)
	if err != nil || settings.ActiveModelID != m2.ID {
		t.Fatalf("fallback ActiveModelID = %q, err = %v, want %q", settings.ActiveModelID, err, m2.ID)
	}

	if delErr := s.DeleteProvider(ctx, owner, p.ID); delErr != nil {
		t.Fatalf("DeleteProvider() error = %v", delErr)
	}

	settings, err = s.GetUserSettings(ctx, owner)
	if err != nil || settings.ActiveModelID != "" {
		t.Fatalf("ActiveModelID after provider delete = %q, err = %v, want empty", settings.ActiveModelID, err)
	}
}

func TestPromptLifecycleAndDefault(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	s := openTestStoreWithBox(t)

	const owner int64 = 2002

	def, err := s.EnsureDefaultPrompt(ctx, owner)
	if err != nil {
		t.Fatalf("EnsureDefaultPrompt() error = %v", err)
	}

	if def.Name != DefaultPromptName {
		t.Fatalf("default prompt name = %q", def.Name)
	}

	p2, err := s.CreatePrompt(ctx, owner, "Code Review", "Find bugs in code on screen.")
	if err != nil {
		t.Fatalf("CreatePrompt() error = %v", err)
	}

	if setErr := s.SetActivePrompt(ctx, owner, p2.ID); setErr != nil {
		t.Fatalf("SetActivePrompt() error = %v", setErr)
	}

	active, err := s.EnsureDefaultPrompt(ctx, owner)
	if err != nil || active.ID != p2.ID {
		t.Fatalf("EnsureDefaultPrompt() = %+v, %v, want %q", active, err, p2.ID)
	}

	if delErr := s.DeletePrompt(ctx, owner, p2.ID); delErr != nil {
		t.Fatalf("DeletePrompt() error = %v", delErr)
	}

	settings, err := s.GetUserSettings(ctx, owner)
	if err != nil || settings.ActivePromptID != def.ID {
		t.Fatalf("fallback ActivePromptID = %q, err = %v, want %q", settings.ActivePromptID, err, def.ID)
	}
}
