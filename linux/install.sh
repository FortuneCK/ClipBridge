#!/bin/sh
# Installs ClipBridge for the current user (no root needed).
# Run again to update. Run with --uninstall to remove.
set -e
here=$(cd "$(dirname "$0")" && pwd)
bin="$HOME/.local/bin"
apps="${XDG_DATA_HOME:-$HOME/.local/share}/applications"
icons="${XDG_DATA_HOME:-$HOME/.local/share}/icons/hicolor/512x512/apps"

if [ "$1" = "--uninstall" ]; then
  pkill -x clipbridge 2>/dev/null || true
  rm -f "$bin/clipbridge" "$apps/clipbridge.desktop" "$icons/clipbridge.png" \
        "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/clipbridge.desktop"
  echo "ClipBridge removed. Your history and settings are in ~/.config/clipbridge (delete it too if you like)."
  exit 0
fi

mkdir -p "$bin" "$apps" "$icons"
install -m 755 "$here/clipbridge" "$bin/clipbridge"
install -m 644 "$here/clipbridge.png" "$icons/clipbridge.png"
sed "s|^Exec=clipbridge|Exec=$bin/clipbridge|" "$here/clipbridge.desktop" > "$apps/clipbridge.desktop"
command -v update-desktop-database >/dev/null && update-desktop-database "$apps" 2>/dev/null || true
command -v gtk-update-icon-cache >/dev/null && gtk-update-icon-cache -q "${icons%/512x512/apps}" 2>/dev/null || true
echo "ClipBridge installed. Open it from your app menu."

missing=""
command -v xclip >/dev/null || command -v wl-paste >/dev/null || missing="xclip (and wl-clipboard on KDE, Sway or Hyprland)"
if [ -n "$missing" ]; then
  echo
  echo "ClipBridge also needs: $missing"
  echo "  Ubuntu/Debian: sudo apt install xclip wl-clipboard libwebkit2gtk-4.1-0"
  echo "  Fedora:        sudo dnf install xclip wl-clipboard webkit2gtk4.1"
  echo "  Arch:          sudo pacman -S xclip wl-clipboard webkit2gtk-4.1"
fi
