package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"github.com/feytox/penguin-bot/internal/secrets"
)

const (
	tlsModeAuto = "auto"
	tlsModeOff  = "off"
)

type serverConfig struct {
	TelegramToken  string
	AllowedUserIDs []int64
	MasterKey      []byte
	ListenAddr     string
	PublicHost     string
	PublicPort     string
	DataDir        string
	TLSMode        string
}

func loadConfig(getenv func(string) string) (serverConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}

	token := strings.TrimSpace(getenv("TELEGRAM_BOT_TOKEN"))
	if token == "" {
		return serverConfig{}, errors.New("TELEGRAM_BOT_TOKEN is required")
	}

	allowed, err := parseAllowedIDs(getenv("ALLOWED_USER_IDS"))
	if err != nil {
		return serverConfig{}, err
	}

	masterKey, err := parseMasterKey(getenv("MASTER_KEY"))
	if err != nil {
		return serverConfig{}, err
	}

	listenAddr := strings.TrimSpace(getenv("LISTEN_ADDR"))
	if listenAddr == "" {
		listenAddr = ":8443"
	}

	publicHost := strings.TrimSpace(getenv("PUBLIC_HOST"))
	if publicHost == "" {
		return serverConfig{}, errors.New("PUBLIC_HOST is required")
	}

	publicPort := strings.TrimSpace(getenv("PUBLIC_PORT"))
	if publicPort == "" {
		_, port, splitErr := net.SplitHostPort(listenAddr)
		if splitErr != nil || port == "" {
			return serverConfig{}, fmt.Errorf("cannot derive PUBLIC_PORT from LISTEN_ADDR %q", listenAddr)
		}

		publicPort = port
	}

	dataDir := strings.TrimSpace(getenv("DATA_DIR"))
	if dataDir == "" {
		dataDir = "/data"
	}

	tlsMode := strings.ToLower(strings.TrimSpace(getenv("TLS_MODE")))
	if tlsMode == "" {
		tlsMode = tlsModeAuto
	}

	if tlsMode != tlsModeAuto && tlsMode != tlsModeOff {
		return serverConfig{}, fmt.Errorf("TLS_MODE must be %q or %q, got %q", tlsModeAuto, tlsModeOff, tlsMode)
	}

	return serverConfig{
		TelegramToken:  token,
		AllowedUserIDs: allowed,
		MasterKey:      masterKey,
		ListenAddr:     listenAddr,
		PublicHost:     publicHost,
		PublicPort:     publicPort,
		DataDir:        dataDir,
		TLSMode:        tlsMode,
	}, nil
}

func parseMasterKey(raw string) ([]byte, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("MASTER_KEY is required")
	}

	key, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return nil, fmt.Errorf("MASTER_KEY must be base64: %w", err)
	}

	if len(key) != secrets.KeySize {
		return nil, fmt.Errorf("MASTER_KEY must decode to %d bytes, got %d", secrets.KeySize, len(key))
	}

	return key, nil
}

func (c serverConfig) PublicWSURL() string {
	scheme := "wss"
	if c.TLSMode == tlsModeOff {
		scheme = "ws"
	}

	return fmt.Sprintf("%s://%s/ws", scheme, net.JoinHostPort(c.PublicHost, c.PublicPort))
}

func parseAllowedIDs(raw string) ([]int64, error) {
	parts := strings.Split(raw, ",")
	seen := make(map[int64]struct{}, len(parts))
	ids := make([]int64, 0, len(parts))

	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}

		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid telegram user id %q in ALLOWED_USER_IDS", trimmed)
		}

		if _, exists := seen[id]; exists {
			continue
		}

		seen[id] = struct{}{}
		ids = append(ids, id)
	}

	if len(ids) == 0 {
		return nil, errors.New("ALLOWED_USER_IDS must contain at least one positive user id")
	}

	return ids, nil
}
