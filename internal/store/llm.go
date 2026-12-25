package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/feytox/penguin-bot/internal/secrets"
)

const (
	DefaultPromptName = "По умолчанию"
	DefaultPromptBody = "Проанализируй скриншот и дай четкий, лаконичный ответ по сути увиденного на русском языке."
)

type Provider struct {
	ID        string
	OwnerTGID int64
	Kind      string
	Name      string
	BaseURL   string
	APIKey    secrets.Secret
	KeyHint   string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Model struct {
	ID           string
	ProviderID   string
	ProviderName string
	ProviderKind string
	OwnerTGID    int64
	Name         string
	DisplayName  string
	Temperature  *float64
	MaxTokens    int64
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

type Prompt struct {
	ID        string
	OwnerTGID int64
	Name      string
	Body      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (s *Store) CreateProvider(ctx context.Context, ownerTGID int64, kind, name, baseURL, apiKey string) (Provider, error) {
	if s.box == nil {
		return Provider{}, ErrNoMasterKey
	}

	trimmedName := strings.TrimSpace(name)
	trimmedURL := strings.TrimSpace(baseURL)
	trimmedKey := strings.TrimSpace(apiKey)

	if trimmedName == "" || trimmedKey == "" {
		return Provider{}, errors.New("provider name and api key are required")
	}

	id, err := randomHex(8)
	if err != nil {
		return Provider{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)
	sealed := s.box.Seal([]byte(trimmedKey))
	hint := secrets.KeyHint(trimmedKey)

	_, err = s.db.ExecContext(
		ctx,
		`INSERT INTO providers (id, owner_tg_id, kind, name, base_url, api_key_enc, api_key_hint, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, ownerTGID, kind, trimmedName, trimmedURL, sealed, hint, now.Unix(), now.Unix(),
	)
	if err != nil {
		return Provider{}, fmt.Errorf("insert provider: %w", err)
	}

	return Provider{
		ID:        id,
		OwnerTGID: ownerTGID,
		Kind:      kind,
		Name:      trimmedName,
		BaseURL:   trimmedURL,
		KeyHint:   hint,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

func (s *Store) UpdateProvider(ctx context.Context, ownerTGID int64, providerID, name, baseURL, apiKey string) (Provider, error) {
	if s.box == nil {
		return Provider{}, ErrNoMasterKey
	}

	trimmedName := strings.TrimSpace(name)
	trimmedURL := strings.TrimSpace(baseURL)
	trimmedKey := strings.TrimSpace(apiKey)

	if trimmedName == "" {
		return Provider{}, errors.New("provider name is required")
	}

	now := time.Now().UTC().Truncate(time.Second)

	var (
		res sql.Result
		err error
	)

	if trimmedKey != "" {
		sealed := s.box.Seal([]byte(trimmedKey))
		hint := secrets.KeyHint(trimmedKey)

		res, err = s.db.ExecContext(
			ctx,
			`UPDATE providers
			 SET name = ?, base_url = ?, api_key_enc = ?, api_key_hint = ?, updated_at = ?
			 WHERE id = ? AND owner_tg_id = ?`,
			trimmedName, trimmedURL, sealed, hint, now.Unix(), providerID, ownerTGID,
		)
	} else {
		res, err = s.db.ExecContext(
			ctx,
			`UPDATE providers
			 SET name = ?, base_url = ?, updated_at = ?
			 WHERE id = ? AND owner_tg_id = ?`,
			trimmedName, trimmedURL, now.Unix(), providerID, ownerTGID,
		)
	}

	if err != nil {
		return Provider{}, fmt.Errorf("update provider: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return Provider{}, fmt.Errorf("provider rows affected: %w", err)
	}

	if affected == 0 {
		return Provider{}, ErrNotFound
	}

	p, err := s.GetProvider(ctx, ownerTGID, providerID)
	if err != nil {
		return Provider{}, err
	}

	p.APIKey = ""

	return p, nil
}

func (s *Store) DeleteProvider(ctx context.Context, ownerTGID int64, providerID string) error {
	now := time.Now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete provider tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `DELETE FROM providers WHERE id = ? AND owner_tg_id = ?`, providerID, ownerTGID)
	if err != nil {
		return fmt.Errorf("delete provider: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete provider rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	if err := setFallbackActiveModelTx(ctx, tx, ownerTGID, now); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete provider: %w", err)
	}

	return nil
}

func (s *Store) ListProviders(ctx context.Context, ownerTGID int64) ([]Provider, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, owner_tg_id, kind, name, base_url, api_key_hint, created_at, updated_at
		 FROM providers
		 WHERE owner_tg_id = ?
		 ORDER BY created_at ASC, id ASC`,
		ownerTGID,
	)
	if err != nil {
		return nil, fmt.Errorf("list providers: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	var providers []Provider

	for rows.Next() {
		var (
			p         Provider
			createdAt int64
			updatedAt int64
		)

		if err := rows.Scan(&p.ID, &p.OwnerTGID, &p.Kind, &p.Name, &p.BaseURL, &p.KeyHint, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan provider: %w", err)
		}

		p.CreatedAt = time.Unix(createdAt, 0).UTC()
		p.UpdatedAt = time.Unix(updatedAt, 0).UTC()
		providers = append(providers, p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate providers: %w", err)
	}

	return providers, nil
}

func (s *Store) GetProvider(ctx context.Context, ownerTGID int64, providerID string) (Provider, error) {
	if s.box == nil {
		return Provider{}, ErrNoMasterKey
	}

	var (
		p         Provider
		encKey    []byte
		createdAt int64
		updatedAt int64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, owner_tg_id, kind, name, base_url, api_key_enc, api_key_hint, created_at, updated_at
		 FROM providers
		 WHERE id = ? AND owner_tg_id = ?`,
		providerID, ownerTGID,
	).Scan(&p.ID, &p.OwnerTGID, &p.Kind, &p.Name, &p.BaseURL, &encKey, &p.KeyHint, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, ErrNotFound
	}

	if err != nil {
		return Provider{}, fmt.Errorf("get provider: %w", err)
	}

	plainKey, err := s.box.Open(encKey)
	if err != nil {
		return Provider{}, fmt.Errorf("decrypt provider key: %w", err)
	}

	p.APIKey = secrets.Secret(plainKey)
	p.CreatedAt = time.Unix(createdAt, 0).UTC()
	p.UpdatedAt = time.Unix(updatedAt, 0).UTC()

	return p, nil
}

func (s *Store) CreateModel(ctx context.Context, ownerTGID int64, providerID, name, displayName string, temperature *float64, maxTokens int64) (Model, error) {
	trimmedName := strings.TrimSpace(name)
	trimmedDisplay := strings.TrimSpace(displayName)

	if trimmedDisplay == "" {
		trimmedDisplay = trimmedName
	}

	if trimmedName == "" {
		return Model{}, errors.New("model name is required")
	}

	id, err := randomHex(8)
	if err != nil {
		return Model{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Model{}, fmt.Errorf("begin create model tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	var (
		providerName string
		providerKind string
	)

	err = tx.QueryRowContext(
		ctx,
		`SELECT name, kind FROM providers WHERE id = ? AND owner_tg_id = ?`,
		providerID, ownerTGID,
	).Scan(&providerName, &providerKind)
	if errors.Is(err, sql.ErrNoRows) {
		return Model{}, ErrNotFound
	}

	if err != nil {
		return Model{}, fmt.Errorf("verify model provider: %w", err)
	}

	var tempVal sql.NullFloat64
	if temperature != nil {
		tempVal = sql.NullFloat64{Float64: *temperature, Valid: true}
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO models (id, provider_id, owner_tg_id, model_name, display_name, temperature, max_tokens, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, providerID, ownerTGID, trimmedName, trimmedDisplay, tempVal, maxTokens, now.Unix(), now.Unix(),
	)
	if err != nil {
		return Model{}, fmt.Errorf("insert model: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_model_id, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_model_id = COALESCE(user_settings.active_model_id, excluded.active_model_id),
			updated_at = CASE WHEN user_settings.active_model_id IS NULL THEN excluded.updated_at ELSE user_settings.updated_at END`,
		ownerTGID, id, now.Unix(),
	)
	if err != nil {
		return Model{}, fmt.Errorf("set initial active model: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Model{}, fmt.Errorf("commit create model: %w", err)
	}

	var tempCopy *float64

	if temperature != nil {
		v := *temperature
		tempCopy = &v
	}

	return Model{
		ID:           id,
		ProviderID:   providerID,
		ProviderName: providerName,
		ProviderKind: providerKind,
		OwnerTGID:    ownerTGID,
		Name:         trimmedName,
		DisplayName:  trimmedDisplay,
		Temperature:  tempCopy,
		MaxTokens:    maxTokens,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

func (s *Store) UpdateModel(ctx context.Context, ownerTGID int64, modelID, name, displayName string, temperature *float64, maxTokens int64) (Model, error) {
	trimmedName := strings.TrimSpace(name)
	trimmedDisplay := strings.TrimSpace(displayName)

	if trimmedDisplay == "" {
		trimmedDisplay = trimmedName
	}

	if trimmedName == "" {
		return Model{}, errors.New("model name is required")
	}

	var tempVal sql.NullFloat64
	if temperature != nil {
		tempVal = sql.NullFloat64{Float64: *temperature, Valid: true}
	}

	now := time.Now().UTC().Truncate(time.Second)

	res, err := s.db.ExecContext(
		ctx,
		`UPDATE models
		 SET model_name = ?, display_name = ?, temperature = ?, max_tokens = ?, updated_at = ?
		 WHERE id = ? AND owner_tg_id = ?`,
		trimmedName, trimmedDisplay, tempVal, maxTokens, now.Unix(), modelID, ownerTGID,
	)
	if err != nil {
		return Model{}, fmt.Errorf("update model: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return Model{}, fmt.Errorf("update model rows affected: %w", err)
	}

	if affected == 0 {
		return Model{}, ErrNotFound
	}

	return s.GetModel(ctx, ownerTGID, modelID)
}

func (s *Store) DeleteModel(ctx context.Context, ownerTGID int64, modelID string) error {
	now := time.Now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete model tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `DELETE FROM models WHERE id = ? AND owner_tg_id = ?`, modelID, ownerTGID)
	if err != nil {
		return fmt.Errorf("delete model: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete model rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	if err := setFallbackActiveModelTx(ctx, tx, ownerTGID, now); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete model: %w", err)
	}

	return nil
}

func (s *Store) ListModels(ctx context.Context, ownerTGID int64) ([]Model, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT m.id, m.provider_id, p.name, p.kind, m.owner_tg_id, m.model_name, m.display_name, m.temperature, m.max_tokens, m.created_at, m.updated_at
		 FROM models m
		 JOIN providers p ON p.id = m.provider_id
		 WHERE m.owner_tg_id = ?
		 ORDER BY m.created_at ASC, m.id ASC`,
		ownerTGID,
	)
	if err != nil {
		return nil, fmt.Errorf("list models: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	return scanModels(rows)
}

func (s *Store) ListModelsByProvider(ctx context.Context, ownerTGID int64, providerID string) ([]Model, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT m.id, m.provider_id, p.name, p.kind, m.owner_tg_id, m.model_name, m.display_name, m.temperature, m.max_tokens, m.created_at, m.updated_at
		 FROM models m
		 JOIN providers p ON p.id = m.provider_id
		 WHERE m.owner_tg_id = ? AND m.provider_id = ?
		 ORDER BY m.created_at ASC, m.id ASC`,
		ownerTGID, providerID,
	)
	if err != nil {
		return nil, fmt.Errorf("list models by provider: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	return scanModels(rows)
}

func (s *Store) GetModel(ctx context.Context, ownerTGID int64, modelID string) (Model, error) {
	var (
		m         Model
		temp      sql.NullFloat64
		createdAt int64
		updatedAt int64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT m.id, m.provider_id, p.name, p.kind, m.owner_tg_id, m.model_name, m.display_name, m.temperature, m.max_tokens, m.created_at, m.updated_at
		 FROM models m
		 JOIN providers p ON p.id = m.provider_id
		 WHERE m.id = ? AND m.owner_tg_id = ?`,
		modelID, ownerTGID,
	).Scan(
		&m.ID, &m.ProviderID, &m.ProviderName, &m.ProviderKind, &m.OwnerTGID,
		&m.Name, &m.DisplayName, &temp, &m.MaxTokens, &createdAt, &updatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Model{}, ErrNotFound
	}

	if err != nil {
		return Model{}, fmt.Errorf("get model: %w", err)
	}

	if temp.Valid {
		v := temp.Float64
		m.Temperature = &v
	}

	m.CreatedAt = time.Unix(createdAt, 0).UTC()
	m.UpdatedAt = time.Unix(updatedAt, 0).UTC()

	return m, nil
}

func (s *Store) GetModelWithProvider(ctx context.Context, ownerTGID int64, modelID string) (Model, Provider, error) {
	m, err := s.GetModel(ctx, ownerTGID, modelID)
	if err != nil {
		return Model{}, Provider{}, err
	}

	p, err := s.GetProvider(ctx, ownerTGID, m.ProviderID)
	if err != nil {
		return Model{}, Provider{}, err
	}

	return m, p, nil
}

func (s *Store) SetActiveModel(ctx context.Context, tgUserID int64, modelID string) error {
	if _, err := s.GetModel(ctx, tgUserID, modelID); err != nil {
		return err
	}

	now := time.Now().UTC().Unix()

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_model_id, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_model_id = excluded.active_model_id,
			updated_at = excluded.updated_at`,
		tgUserID, modelID, now,
	)
	if err != nil {
		return fmt.Errorf("set active model: %w", err)
	}

	return nil
}

func (s *Store) EnsureDefaultPrompt(ctx context.Context, ownerTGID int64) (Prompt, error) {
	prompts, err := s.ListPrompts(ctx, ownerTGID)
	if err != nil {
		return Prompt{}, err
	}

	if len(prompts) == 0 {
		return s.CreatePrompt(ctx, ownerTGID, DefaultPromptName, DefaultPromptBody)
	}

	settings, err := s.GetUserSettings(ctx, ownerTGID)
	if err != nil {
		return Prompt{}, err
	}

	for _, pr := range prompts {
		if pr.ID == settings.ActivePromptID {
			return pr, nil
		}
	}

	if err := s.SetActivePrompt(ctx, ownerTGID, prompts[0].ID); err != nil {
		return Prompt{}, err
	}

	return prompts[0], nil
}

func (s *Store) CreatePrompt(ctx context.Context, ownerTGID int64, name, body string) (Prompt, error) {
	trimmedName := strings.TrimSpace(name)
	trimmedBody := strings.TrimSpace(body)

	if trimmedName == "" || trimmedBody == "" {
		return Prompt{}, errors.New("prompt name and body are required")
	}

	id, err := randomHex(8)
	if err != nil {
		return Prompt{}, err
	}

	now := time.Now().UTC().Truncate(time.Second)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Prompt{}, fmt.Errorf("begin create prompt tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO prompts (id, owner_tg_id, name, body, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		id, ownerTGID, trimmedName, trimmedBody, now.Unix(), now.Unix(),
	)
	if err != nil {
		return Prompt{}, fmt.Errorf("insert prompt: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_prompt_id, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_prompt_id = COALESCE(user_settings.active_prompt_id, excluded.active_prompt_id),
			updated_at = CASE WHEN user_settings.active_prompt_id IS NULL THEN excluded.updated_at ELSE user_settings.updated_at END`,
		ownerTGID, id, now.Unix(),
	)
	if err != nil {
		return Prompt{}, fmt.Errorf("set initial active prompt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return Prompt{}, fmt.Errorf("commit create prompt: %w", err)
	}

	return Prompt{
		ID:        id,
		OwnerTGID: ownerTGID,
		Name:      trimmedName,
		Body:      trimmedBody,
		CreatedAt: now,
		UpdatedAt: now,
	}, nil
}

func (s *Store) UpdatePrompt(ctx context.Context, ownerTGID int64, promptID, name, body string) (Prompt, error) {
	trimmedName := strings.TrimSpace(name)
	trimmedBody := strings.TrimSpace(body)

	if trimmedName == "" || trimmedBody == "" {
		return Prompt{}, errors.New("prompt name and body are required")
	}

	now := time.Now().UTC().Truncate(time.Second)

	res, err := s.db.ExecContext(
		ctx,
		`UPDATE prompts
		 SET name = ?, body = ?, updated_at = ?
		 WHERE id = ? AND owner_tg_id = ?`,
		trimmedName, trimmedBody, now.Unix(), promptID, ownerTGID,
	)
	if err != nil {
		return Prompt{}, fmt.Errorf("update prompt: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return Prompt{}, fmt.Errorf("update prompt rows affected: %w", err)
	}

	if affected == 0 {
		return Prompt{}, ErrNotFound
	}

	return s.GetPrompt(ctx, ownerTGID, promptID)
}

func (s *Store) DeletePrompt(ctx context.Context, ownerTGID int64, promptID string) error {
	now := time.Now().UTC().Unix()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete prompt tx: %w", err)
	}

	defer func() {
		_ = tx.Rollback()
	}()

	res, err := tx.ExecContext(ctx, `DELETE FROM prompts WHERE id = ? AND owner_tg_id = ?`, promptID, ownerTGID)
	if err != nil {
		return fmt.Errorf("delete prompt: %w", err)
	}

	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete prompt rows affected: %w", err)
	}

	if affected == 0 {
		return ErrNotFound
	}

	var fallback sql.NullString

	err = tx.QueryRowContext(
		ctx,
		`SELECT id FROM prompts WHERE owner_tg_id = ? ORDER BY created_at ASC, id ASC LIMIT 1`,
		ownerTGID,
	).Scan(&fallback)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find fallback active prompt: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`UPDATE user_settings
		 SET active_prompt_id = ?, updated_at = ?
		 WHERE tg_user_id = ? AND active_prompt_id IS NULL`,
		fallback, now, ownerTGID,
	)
	if err != nil {
		return fmt.Errorf("update fallback active prompt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete prompt: %w", err)
	}

	return nil
}

func (s *Store) ListPrompts(ctx context.Context, ownerTGID int64) ([]Prompt, error) {
	rows, err := s.db.QueryContext(
		ctx,
		`SELECT id, owner_tg_id, name, body, created_at, updated_at
		 FROM prompts
		 WHERE owner_tg_id = ?
		 ORDER BY created_at ASC, id ASC`,
		ownerTGID,
	)
	if err != nil {
		return nil, fmt.Errorf("list prompts: %w", err)
	}

	defer func() {
		_ = rows.Close()
	}()

	var prompts []Prompt

	for rows.Next() {
		var (
			pr        Prompt
			createdAt int64
			updatedAt int64
		)

		if err := rows.Scan(&pr.ID, &pr.OwnerTGID, &pr.Name, &pr.Body, &createdAt, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan prompt: %w", err)
		}

		pr.CreatedAt = time.Unix(createdAt, 0).UTC()
		pr.UpdatedAt = time.Unix(updatedAt, 0).UTC()
		prompts = append(prompts, pr)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate prompts: %w", err)
	}

	return prompts, nil
}

func (s *Store) GetPrompt(ctx context.Context, ownerTGID int64, promptID string) (Prompt, error) {
	var (
		pr        Prompt
		createdAt int64
		updatedAt int64
	)

	err := s.db.QueryRowContext(
		ctx,
		`SELECT id, owner_tg_id, name, body, created_at, updated_at
		 FROM prompts
		 WHERE id = ? AND owner_tg_id = ?`,
		promptID, ownerTGID,
	).Scan(&pr.ID, &pr.OwnerTGID, &pr.Name, &pr.Body, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Prompt{}, ErrNotFound
	}

	if err != nil {
		return Prompt{}, fmt.Errorf("get prompt: %w", err)
	}

	pr.CreatedAt = time.Unix(createdAt, 0).UTC()
	pr.UpdatedAt = time.Unix(updatedAt, 0).UTC()

	return pr, nil
}

func (s *Store) SetActivePrompt(ctx context.Context, tgUserID int64, promptID string) error {
	if _, err := s.GetPrompt(ctx, tgUserID, promptID); err != nil {
		return err
	}

	now := time.Now().UTC().Unix()

	_, err := s.db.ExecContext(
		ctx,
		`INSERT INTO user_settings (tg_user_id, active_prompt_id, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(tg_user_id) DO UPDATE SET
			active_prompt_id = excluded.active_prompt_id,
			updated_at = excluded.updated_at`,
		tgUserID, promptID, now,
	)
	if err != nil {
		return fmt.Errorf("set active prompt: %w", err)
	}

	return nil
}

func setFallbackActiveModelTx(ctx context.Context, tx *sql.Tx, ownerTGID, now int64) error {
	var fallback sql.NullString

	err := tx.QueryRowContext(
		ctx,
		`SELECT id FROM models WHERE owner_tg_id = ? ORDER BY created_at ASC, id ASC LIMIT 1`,
		ownerTGID,
	).Scan(&fallback)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("find fallback active model: %w", err)
	}

	_, err = tx.ExecContext(
		ctx,
		`UPDATE user_settings
		 SET active_model_id = ?, updated_at = ?
		 WHERE tg_user_id = ? AND active_model_id IS NULL`,
		fallback, now, ownerTGID,
	)
	if err != nil {
		return fmt.Errorf("update fallback active model: %w", err)
	}

	return nil
}

func scanModels(rows *sql.Rows) ([]Model, error) {
	var models []Model

	for rows.Next() {
		var (
			m         Model
			temp      sql.NullFloat64
			createdAt int64
			updatedAt int64
		)

		if err := rows.Scan(
			&m.ID, &m.ProviderID, &m.ProviderName, &m.ProviderKind, &m.OwnerTGID,
			&m.Name, &m.DisplayName, &temp, &m.MaxTokens, &createdAt, &updatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan model: %w", err)
		}

		if temp.Valid {
			v := temp.Float64
			m.Temperature = &v
		}

		m.CreatedAt = time.Unix(createdAt, 0).UTC()
		m.UpdatedAt = time.Unix(updatedAt, 0).UTC()
		models = append(models, m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate models: %w", err)
	}

	return models, nil
}
