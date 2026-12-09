#!/bin/sh
# Installs Libre Mail Tray for the current user only (no sudo):
#   ~/.local/bin/libre-mail-tray           the program
#   ~/.local/share/applications/...        the menu entry
#   ~/.local/share/icons/hicolor/...       the icon
#   ~/.local/share/libre-mail-tray/installed-from
#                                          this folder, for automatic updates
# Start at login is a checkbox in the app's Settings.
set -eu
cd "$(dirname "$0")/.."
if [ ! -x dist/libre-mail-tray ]; then
  echo "Build it first: packaging/build.sh" >&2
  exit 1
fi
BIN="$HOME/.local/bin"
DATA="${XDG_DATA_HOME:-$HOME/.local/share}"
mkdir -p "$BIN" "$DATA/applications"

# Stop a running copy so the file can be replaced; it is started again below
# only if it was running.
running=no
started=no
# If anything below fails after the running copy was stopped, start it again
# (the old or the new program, whichever is in place), so mail keeps being
# watched. This matters most for automatic updates, which run this script.
restart() {
  if [ "$running" = yes ] && [ "$started" = no ] && [ -x "$BIN/libre-mail-tray" ]; then
    started=yes
    setsid "$BIN/libre-mail-tray" --background >/dev/null 2>&1 < /dev/null &
  fi
}
trap restart EXIT
if pgrep -u "$(id -u)" -x libre-mail-tray >/dev/null 2>&1; then
  running=yes
  pkill -u "$(id -u)" -x libre-mail-tray || true
  # Wait until it has finished; it saves its state while stopping.
  i=0
  while pgrep -u "$(id -u)" -x libre-mail-tray >/dev/null 2>&1 && [ $i -lt 30 ]; do
    sleep 0.5
    i=$((i + 1))
  done
fi

install -m 755 dist/libre-mail-tray "$BIN/libre-mail-tray.new"
mv -f "$BIN/libre-mail-tray.new" "$BIN/libre-mail-tray"

for size in 48 64 128 256; do
  dir="$DATA/icons/hicolor/${size}x${size}/apps"
  mkdir -p "$dir"
  "$BIN/libre-mail-tray" --write-icon "$dir/libre-mail-tray.png" --icon-size "$size"
done
command -v gtk-update-icon-cache >/dev/null 2>&1 && gtk-update-icon-cache -q -t "$DATA/icons/hicolor" 2>/dev/null || true

cat > "$DATA/applications/libre-mail-tray.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=Libre Mail Tray
GenericName=Mail notifier
Comment=Shows new mail in the system tray
Exec="$BIN/libre-mail-tray"
Icon=libre-mail-tray
Terminal=false
Categories=Network;Utility;
Keywords=mail;email;imap;notification;tray;
DESKTOP
command -v update-desktop-database >/dev/null 2>&1 && update-desktop-database -q "$DATA/applications" 2>/dev/null || true

# If start at login is on, point it at this copy.
AUTO="${XDG_CONFIG_HOME:-$HOME/.config}/autostart/libre-mail-tray.desktop"
if [ -f "$AUTO" ]; then
  sed -i "s|^Exec=.*|Exec=\"$BIN/libre-mail-tray\" --background|" "$AUTO"
fi

# Remember this folder, so Libre Mail Tray can update itself from it.
mkdir -p "$DATA/libre-mail-tray"
pwd > "$DATA/libre-mail-tray/installed-from"

echo "Installed Libre Mail Tray $("$BIN/libre-mail-tray" --version | cut -d' ' -f4)."
if [ "$running" = yes ]; then
  restart
  echo "It was running, so it has been started again."
else
  echo "Start it from the applications menu: Libre Mail Tray."
fi
