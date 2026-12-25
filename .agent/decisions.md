# Decisions

## 26-12-25: Single Go server binary (modular monolith)

- Decision: Run the Telegram bot and WebSocket hub in one Go binary (`cmd/server`) with separate internal packages (`bot`, `hub`, `store`).
- Reason: One Docker container, no inter-service RPC/auth overhead, single-process SQLite access without cross-process locking.
- Rejected alternative: Separate bot and relay-server containers.

## 26-12-25: Built-in TLS with certificate SHA-256 pinning

- Decision: Auto-generate a self-signed ECDSA TLS certificate in the server data volume and verify its SHA-256 fingerprint on the client (`TLS_MODE=auto`, with `off` option if a reverse proxy is added later).
- Reason: The VM runs a personal VPN without a reverse proxy, so ports 80/443 and a domain may be unavailable for Let's Encrypt; pinning gives TLS 1.3 encryption and MITM protection on any custom port in a single container.
- Rejected alternative: Bundling Caddy in a second container (cannot obtain Let's Encrypt certs without free 80/443 or DNS-01 credentials) or plain unencrypted WebSocket.

## 26-12-25: KWin ScreenShot2 over D-Bus pipe FD for KDE Wayland capture

- Decision: Capture the primary screen directly via `org.kde.KWin.ScreenShot2` (`CaptureActiveScreen`) streaming raw pixels over an anonymous pipe FD into Go memory and encoding PNG in-process. Requires a one-time `/usr/share/applications/penguin-client.desktop` file with `X-KDE-DBUS-Restricted-Interfaces=org.kde.KWin.ScreenShot2`.
- Reason: Zero temporary files on disk, zero UI/notifications/clipboard side effects, no external binary dependency, and no interference with active KDE ScreenCast sessions.
- Rejected alternatives: `spectacle -b -n -m -o` subprocess (external binary + temp file), `xdg-desktop-portal` Screenshot (portal writes files to disk and may prompt).

## 26-12-25: Single-row Telegram Reply keyboard + in-place Inline Settings

- Decision: Pin one compact row Reply keyboard (`[Скриншот] [Настройки]`) and render Settings as a single inline-button message edited in place.
- Reason: Bot is used in landscape orientation on a phone where two rows cut too much viewport height; one row keeps 1-tap capture while Settings stay out of chat history.
- Rejected alternatives: Two-row Reply keyboard; inline-only buttons under every screenshot.

## 26-12-25: On-demand client CLI lifecycle

- Decision: Single client binary with `setup`, `start`, `stop`, `status`, `run` subcommands, storing credentials in `~/.config/penguin-bot/config.json` (`0600`) and PID in `$XDG_RUNTIME_DIR/penguin-bot/client.pid`.
- Reason: User launches the client manually when needed and wants the terminal released immediately without auto-start daemons. `run` remains available for `systemd --user` later.
- Rejected alternative: Installing a `systemd --user` autostart unit by default.

## 26-12-25: Pure-Go SQLite (`modernc.org/sqlite`) and `golangci-lint` v2 with `wsl_v5`

- Decision: Use `modernc.org/sqlite` (no CGO) and configure `golangci-lint` v2 with `wsl_v5` (replacement for deprecated `wsl`).
- Reason: Static Go builds in Docker stay fast and simple without a C toolchain; `golangci-lint` 2.16.0 is installed locally and deprecates `wsl` in favor of `wsl_v5`.
- Rejected alternative: CGO `mattn/go-sqlite3`.

## 26-12-25: Encrypted provider API keys via `MASTER_KEY` without SSRF `netguard`

- Decision: Encrypt LLM provider API keys in SQLite with AES-256-GCM using a required 32-byte base64 `MASTER_KEY` env var, and do not restrict provider URLs to public IPs.
- Reason: Keeping `MASTER_KEY` in `.env` outside the SQLite volume protects keys if the DB file leaks. Skipping `netguard` lets whitelisted owners connect local/VPN OpenAI-compatible servers (Ollama/vLLM/LM Studio).
- Rejected alternatives: Auto-generating a key file next to `penguin.db` in `/data`; blocking private IPs with `netguard`.

## 26-12-25: RAM-only generation cache and single-message non-streaming LLM replies

- Decision: Keep screenshot + prompt snapshots for regeneration in a bounded in-memory cache (`genCache`), render each LLM answer as a single edited Telegram message (<= 4096 chars, HTML with plain-text fallback), and do not implement streaming.
- Reason: User prefers no DB overhead for regeneration history and finds Telegram streaming inconvenient; a single edited message guarantees reliable in-place regeneration even after later messages appear in the chat.
- Rejected alternatives: Persisting generation images in SQLite; splitting long answers across multiple messages; streaming edits.
