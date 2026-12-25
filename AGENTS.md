# Penguin Bot

- Screenshot capture on KDE Plasma 6 Wayland must stay silent (no GUI, notifications, clipboard writes, or temp files on disk) and must not interrupt an active KDE ScreenCast ("Share Laptop Screen"). Keep using `org.kde.KWin.ScreenShot2` over D-Bus pipe FD unless the user approves changing the backend.
- KWin 6 honors `X-KDE-DBUS-Restricted-Interfaces` only for root-owned `.desktop` files under `/usr/share/applications/` (installed via `make install-client-desktop`); `~/.local/share/applications/` is ignored. Keep `Exec` in `deploy/penguin-client.desktop.tmpl` aligned with the installed client binary path.
- The Telegram bot is used in phone landscape mode: keep the persistent Reply keyboard to a single compact row (`ResizeKeyboard: true`, `IsPersistent: true`) and place secondary controls in in-place edited Inline Settings messages.
