# Penguin Bot

## Purpose

Personal lightweight remote control: a silent background desktop client paired with a Telegram bot + relay server running on a separate VM.

- User: single owner (private whitelist of Telegram user IDs), long-term personal use.
- Stage 1: silent primary-monitor screenshot capture on demand, client pairing/management in Telegram, Docker Compose deployment on a VM.
- Stage 2 (deferred): screenshot + LLM prompt analysis, model and prompt management in Telegram (reusing LLM code from another user bot).

## Constraints

- Target client platform (Stage 1): Linux + Wayland + KDE Plasma 6.
- Screenshot capture must be silent: no GUI/cropping overlay, no notifications, no clipboard changes, no extra files saved to disk, and zero interference with an already running KDE ScreenCast ("Share Laptop Screen").
- Client runs in the background on demand via CLI (`start`/`stop`/`status`/`run`) without holding the terminal or showing visible UI.
- Server runs in Docker Compose on a VM that also hosts a personal VPN (ports 80/443 may be occupied, no external reverse proxy). Custom port and Telegram user ID whitelist come from `.env`.
- Lightweight stack: Go + SQLite (`modernc.org/sqlite`, no CGO).

## Quality Bar

- Clean modular packages (`internal/protocol`, `internal/tlsutil`, `internal/store`, `internal/hub`, `internal/capture`, `internal/client`, `internal/bot`) with interfaces at boundaries and no package-level mutable state.
- Explicit `context.Context` propagation, timeouts on network/capture operations, and graceful shutdown on `SIGINT`/`SIGTERM`.
- Unit tests for critical logic: Telegram whitelist and settings flow, bearer auth and hub request/response routing, TLS cert pinning, SQLite store, protocol framing, and KWin pixel format conversion.
- Passing `go vet ./...`, `go test -race -count=1 ./...`, and `golangci-lint run ./...` (v2 with `wsl_v5`).
- Reproducible `docker compose build`; no hardcoded secrets, tokens, or ports.
- No comments in code or config files.
