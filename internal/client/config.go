package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/feytox/penguin-bot/internal/tlsutil"
)

type Config struct {
	ServerURL  string `json:"server_url"`
	Token      string `json:"token"`
	CertSHA256 string `json:"cert_sha256,omitempty"`
}

func DefaultConfigPath() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}

	return filepath.Join(base, "penguin-bot", "config.json"), nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.ServerURL) == "" {
		return errors.New("server_url is required")
	}

	u, err := url.Parse(c.ServerURL)
	if err != nil {
		return fmt.Errorf("parse server_url: %w", err)
	}

	if u.Scheme != "ws" && u.Scheme != "wss" {
		return fmt.Errorf("server_url scheme must be ws or wss, got %q", u.Scheme)
	}

	if u.Host == "" {
		return errors.New("server_url host is required")
	}

	if strings.TrimSpace(c.Token) == "" {
		return errors.New("token is required")
	}

	if strings.TrimSpace(c.CertSHA256) != "" {
		if _, err := tlsutil.NormalizePin(c.CertSHA256); err != nil {
			return err
		}
	}

	return nil
}

func SaveConfig(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}

	if strings.TrimSpace(cfg.CertSHA256) != "" {
		normalized, err := tlsutil.NormalizePin(cfg.CertSHA256)
		if err != nil {
			return err
		}

		cfg.CertSHA256 = normalized
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	data = append(data, '\n')

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open config dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	name := filepath.Base(path)

	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open config file: %w", err)
	}

	if _, err := f.Write(data); err != nil {
		_ = f.Close()

		return fmt.Errorf("write config file: %w", err)
	}

	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()

		return fmt.Errorf("chmod config file: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("close config file: %w", err)
	}

	return nil
}

func LoadConfig(path string) (Config, error) {
	dir := filepath.Dir(path)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return Config{}, fmt.Errorf("open config dir: %w", err)
	}

	defer func() {
		_ = root.Close()
	}()

	data, err := root.ReadFile(filepath.Base(path))
	if err != nil {
		return Config{}, fmt.Errorf("read config file: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config file: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}
