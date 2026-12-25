package main

import (
	"testing"
)

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:abc",
		"ALLOWED_USER_IDS":   "111, 222, 111",
		"LISTEN_ADDR":        ":9443",
		"PUBLIC_HOST":        "203.0.113.10",
		"PUBLIC_PORT":        "19443",
		"DATA_DIR":           "/tmp/penguin",
		"TLS_MODE":           "auto",
	}

	cfg, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig() error = %v", err)
	}

	if len(cfg.AllowedUserIDs) != 2 || cfg.AllowedUserIDs[0] != 111 || cfg.AllowedUserIDs[1] != 222 {
		t.Fatalf("AllowedUserIDs = %v, want [111 222]", cfg.AllowedUserIDs)
	}

	if got := cfg.PublicWSURL(); got != "wss://203.0.113.10:19443/ws" {
		t.Fatalf("PublicWSURL() = %q", got)
	}

	env["TLS_MODE"] = "off"
	env["PUBLIC_PORT"] = ""

	cfgOff, err := loadConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("loadConfig(off) error = %v", err)
	}

	if got := cfgOff.PublicWSURL(); got != "ws://203.0.113.10:9443/ws" {
		t.Fatalf("PublicWSURL(off) = %q", got)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	t.Parallel()

	if _, err := loadConfig(func(string) string { return "" }); err == nil {
		t.Fatalf("expected error on empty env")
	}

	badAllowed := map[string]string{
		"TELEGRAM_BOT_TOKEN": "123:abc",
		"ALLOWED_USER_IDS":   "not-a-number",
		"PUBLIC_HOST":        "127.0.0.1",
	}

	if _, err := loadConfig(func(k string) string { return badAllowed[k] }); err == nil {
		t.Fatalf("expected error on invalid ALLOWED_USER_IDS")
	}
}
