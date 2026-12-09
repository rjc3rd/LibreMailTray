#!/bin/sh
# Removes Libre Mail Tray from the current user's home folder.
# Settings (~/.config/libre-mail-tray) and the saved passwords are kept unless
# --purge is given; with --purge both are removed too.
set -eu
DATA="${XDG_DATA_HOME:-$HOME/.local/share}"
CONF="${XDG_CONFIG_HOME:-$HOME/.config}"
# Stop a running copy and wait until it has finished, because it saves its
# state while stopping (up to about 10 seconds).
pkill -u "$(id -u)" -x libre-mail-tray 2>/dev/null || true
i=0
while pgrep -u "$(id -u)" -x libre-mail-tray >/dev/null 2>&1 && [ $i -lt 30 ]; do
  sleep 0.5
  i=$((i + 1))
done
rm -f "$HOME/.local/bin/libre-mail-tray" \
      "$DATA/applications/libre-mail-tray.desktop" \
      "$CONF/autostart/libre-mail-tray.desktop" \
      "$DATA/libre-mail-tray/installed-from"
rmdir "$DATA/libre-mail-tray" 2>/dev/null || true
for size in 48 64 128 256; do
  rm -f "$DATA/icons/hicolor/${size}x${size}/apps/libre-mail-tray.png"
done
if [ "${1:-}" = "--purge" ]; then
  rm -rf "$CONF/libre-mail-tray" "${XDG_STATE_HOME:-$HOME/.local/state}/libre-mail-tray"
  if command -v secret-tool >/dev/null 2>&1; then
    secret-tool clear service "Libre Mail Tray" 2>/dev/null || true
    echo "Removed the settings and the saved passwords."
  else
    echo "Removed the settings. The saved passwords are still in your password store under \"Libre Mail Tray\"; remove them with the Passwords and Keys app."
  fi
fi
echo "Libre Mail Tray has been removed."
