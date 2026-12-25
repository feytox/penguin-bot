package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/feytox/penguin-bot/internal/secrets"
)

const currentSchemaVersion = 2

var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidToken = errors.New("invalid client token")
	ErrNoMasterKey  = errors.New("encryption box is not configured")
)

type Client struct {
	ID         string
	Name       string
	OwnerTGID  int64
	CreatedAt  time.Time
	LastSeenAt *time.Time
	RevokedAt  *time.Time
}

type UserSettings struct {
	TGUserID       int64
	ActiveClientID string
	SendAsDocument bool
	ActiveModelID  string
	ActivePromptID string
	UpdatedAt      time.Time
}

type Option func(*Store)

func WithEncryptionBox(box *secrets.Box) Option {
	return func(s *Store) {
		s.box = box
	}
}

type Store struct {
	db  *sql.DB
	box *secrets.Box
}

func Open(ctx context.Context, path string, opts ...Option) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create db directory: %w", err)
		}
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("ping sqlite: %w", err)
	}

	pragmas := []string{
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA journal_mode = WAL",
		"PRAGMA synchronous = NORMAL",
	}

	for _, stmt := range pragmas {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			_ = db.Close()

			return nil, fmt.Errorf("apply %q: %w", stmt, err)
		}
	}

	s := &Store{db: db}

	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}

	if err := s.migrate(ctx); err != nil {
		_ = db.Close()

		return nil, err
	}

	return s, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	if version == currentSchemaVersion {
		return nil
	}

	if version > currentSchemaVersion {
		return fmt.Errorf("unsupported schema version %d (max %d)", version, currentSchemaVersion)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin migration tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	if version < 1 {
		const schemaV1 = `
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
PRAGMA user_version = 1;`

		if _, err := tx.ExecContext(ctx, schemaV1); err != nil {
			return fmt.Errorf("apply schema v1: %w", err)
		}
	}

	if version < 2 {
		const schemaV2 = `
CREATE TABLE providers (
	id TEXT PRIMARY KEY,
	owner_tg_id INTEGER NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('openai', 'openrouter', 'gemini')),
	name TEXT NOT NULL,
	base_url TEXT NOT NULL DEFAULT '',
	api_key_enc BLOB NOT NULL,
	api_key_hint TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_providers_owner ON providers(owner_tg_id);
CREATE TABLE models (
	id TEXT PRIMARY KEY,
	provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
	owner_tg_id INTEGER NOT NULL,
	model_name TEXT NOT NULL,
	display_name TEXT NOT NULL,
	temperature REAL,
	max_tokens INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_models_provider ON models(provider_id);
CREATE INDEX idx_models_owner ON models(owner_tg_id);
CREATE TABLE prompts (
	id TEXT PRIMARY KEY,
	owner_tg_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	body TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX idx_prompts_owner ON prompts(owner_tg_id);
ALTER TABLE user_settings ADD COLUMN active_model_id TEXT REFERENCES models(id) ON DELETE SET NULL;
ALTER TABLE user_settings ADD COLUMN active_prompt_id TEXT REFERENCES prompts(id) ON DELETE SET NULL;
PRAGMA user_version = 2;`

		if _, err := tx.ExecContext(ctx, schemaV2); err != nil {
			return fmt.Errorf("apply schema v2: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}

	return nil
}

func (s *Store) CreateClient(ctx context.Context, ownerTGID int64, name string) (Client, string, error) {
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" {
		return Client{}, "", errors.New("client name cannot be empty")
	}

	clientID, err := randomHex(16)
	if err != nil {
		return Client{}, "", err
	}

	plainToken, err := randomToken(32)
	if err != nil {
		return Client{}, "", err
	}

	tokenHash := hashToken(plainToken)
	now := time.Now().UTC().Truncate(time.Second)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Client{}, "", fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO clients (id, name, token_hash, owner_tg_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		clientID, trimmedName, tokenHash, ownerTGID, now.Unix(),
	)
	if err != nil {
		return Client{}, "", fmt.Errorf("insert client: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_client_id, send_as_document, updated_at)
		 VALUES (?, ?, 0, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_client_id = COALESCE(user_settings.active_client_id, excluded.active_client_id),
			updated_at = CASE WHEN user_settings.active_client_id IS NULL THEN excluded.updated_at ELSE user_settings.updated_at END`,
		ownerTGID, clientID, now.Unix(),
	)
	if err != nil {
		return Client{}, "", fmt.Errorf("upsert user settings: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Client{}, "", fmt.Errorf("commit client creation: %w", err)
	}

	return Client{
		ID:        clientID,
		Name:      trimmedName,
		OwnerTGID: ownerTGID,
		CreatedAt: now,
	}, plainToken, nil
}

func (s *Store) AuthenticateClient(ctx context.Context, plainToken string) (Client, error) {
	if strings.TrimSpace(plainToken) == "" {
		return Client{}, ErrInvalidToken
	}

	tokenHash := hashToken(plainToken)

	var (
		c          Client
		createdAt  int64
		lastSeenAt sql.NullInt64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, name, owner_tg_id, created_at, last_seen_at
		 FROM clients
		 WHERE token_hash = ? AND revoked_at IS NULL`,
		tokenHash,
	).Scan(&c.ID, &c.Name, &c.OwnerTGID, &createdAt, &lastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, ErrInvalidToken
	}

	if err != nil {
		return Client{}, fmt.Errorf("query client by token: %w", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	if _, err := s.db.ExecContext(ctx, `UPDATE clients SET last_seen_at = ? WHERE id = ?`, now.Unix(), c.ID); err != nil {
		return Client{}, fmt.Errorf("update last_seen_at: %w", err)
	}

	c.CreatedAt = time.Unix(createdAt, 0).UTC()
	c.LastSeenAt = &now

	return c, nil
}

func (s *Store) TouchClient(ctx context.Context, clientID string) error {
	now := time.Now().UTC().Unix()
	if _, err := s.db.ExecContext(ctx, `UPDATE clients SET last_seen_at = ? WHERE id = ?`, now, clientID); err != nil {
		return fmt.Errorf("touch client: %w", err)
	}

	return nil
}

func (s *Store) ListClients(ctx context.Context, ownerTGID int64) ([]Client, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, name, owner_tg_id, created_at, last_seen_at
		 FROM clients
		 WHERE owner_tg_id = ? AND revoked_at IS NULL
		 ORDER BY created_at ASC, id ASC`,
		ownerTGID,
	)
	if err != nil {
		return nil, fmt.Errorf("list clients: %w", err)
	}
	defer func() {
		_ = rows.Close()
	}()

	var clients []Client

	for rows.Next() {
		var (
			c          Client
			createdAt  int64
			lastSeenAt sql.NullInt64
		)

		if err := rows.Scan(&c.ID, &c.Name, &c.OwnerTGID, &createdAt, &lastSeenAt); err != nil {
			return nil, fmt.Errorf("scan client: %w", err)
		}

		c.CreatedAt = time.Unix(createdAt, 0).UTC()
		if lastSeenAt.Valid {
			ts := time.Unix(lastSeenAt.Int64, 0).UTC()
			c.LastSeenAt = &ts
		}

		clients = append(clients, c)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate clients: %w", err)
	}

	return clients, nil
}

func (s *Store) GetClient(ctx context.Context, ownerTGID int64, clientID string) (Client, error) {
	var (
		c          Client
		createdAt  int64
		lastSeenAt sql.NullInt64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, name, owner_tg_id, created_at, last_seen_at
		 FROM clients
		 WHERE id = ? AND owner_tg_id = ? AND revoked_at IS NULL`,
		clientID, ownerTGID,
	).Scan(&c.ID, &c.Name, &c.OwnerTGID, &createdAt, &lastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, ErrNotFound
	}

	if err != nil {
		return Client{}, fmt.Errorf("get client: %w", err)
	}

	c.CreatedAt = time.Unix(createdAt, 0).UTC()
	if lastSeenAt.Valid {
		ts := time.Unix(lastSeenAt.Int64, 0).UTC()
		c.LastSeenAt = &ts
	}

	return c, nil
}

func (s *Store) RevokeClient(ctx context.Context, ownerTGID int64, clientID string) error {
	now := time.Now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin revoke tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(
		ctx,
		`UPDATE clients SET revoked_at = ? WHERE id = ? AND owner_tg_id = ? AND revoked_at IS NULL`,
		now, clientID, ownerTGID,
	)
	if err != nil {
		return fmt.Errorf("revoke client: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	var fallback sql.NullString

	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM clients WHERE owner_tg_id = ? AND revoked_at IS NULL ORDER BY created_at ASC, id ASC LIMIT 1`,
		ownerTGID,
	).Scan(&fallback)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find fallback active client: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`UPDATE user_settings
		 SET active_client_id = ?, updated_at = ?
		 WHERE tg_user_id = ? AND active_client_id = ?`,
		fallback, now, ownerTGID, clientID,
	)
	if err != nil {
		return fmt.Errorf("update active client after revoke: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit revoke: %w", err)
	}

	return nil
}

func (s *Store) GetUserSettings(ctx context.Context, tgUserID int64) (UserSettings, error) {
	var (
		activeClientID sql.NullString
		sendAsDocument int
		activeModelID  sql.NullString
		activePromptID sql.NullString
		updatedAt      int64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT active_client_id, send_as_document, active_model_id, active_prompt_id, updated_at
		 FROM user_settings
		 WHERE tg_user_id = ?`,
		tgUserID,
	).Scan(&activeClientID, &sendAsDocument, &activeModelID, &activePromptID, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return UserSettings{TGUserID: tgUserID}, nil
	}

	if err != nil {
		return UserSettings{}, fmt.Errorf("get user settings: %w", err)
	}

	return UserSettings{
		TGUserID:       tgUserID,
		ActiveClientID: activeClientID.String,
		SendAsDocument: sendAsDocument != 0,
		ActiveModelID:  activeModelID.String,
		ActivePromptID: activePromptID.String,
		UpdatedAt:      time.Unix(updatedAt, 0).UTC(),
	}, nil
}

func (s *Store) SetActiveClient(ctx context.Context, tgUserID int64, clientID string) error {
	if _, err := s.GetClient(ctx, tgUserID, clientID); err != nil {
		return err
	}

	now := time.Now().UTC().Unix()

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_client_id, send_as_document, updated_at)
		 VALUES (?, ?, 0, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_client_id = excluded.active_client_id,
			updated_at = excluded.updated_at`,
		tgUserID, clientID, now,
	)
	if err != nil {
		return fmt.Errorf("set active client: %w", err)
	}

	return nil
}

func (s *Store) SetSendAsDocument(ctx context.Context, tgUserID int64, asDocument bool) error {
	flag := 0
	if asDocument {
		flag = 1
	}

	now := time.Now().UTC().Unix()

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_client_id, send_as_document, updated_at)
		 VALUES (?, NULL, ?, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			send_as_document = excluded.send_as_document,
			updated_at = excluded.updated_at`,
		tgUserID, flag, now,
	)
	if err != nil {
		return fmt.Errorf("set send_as_document: %w", err)
	}

	return nil
}

func hashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))

	return hex.EncodeToString(sum[:])
}

func randomHex(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

func randomToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("read random bytes: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(buf), nil
}
