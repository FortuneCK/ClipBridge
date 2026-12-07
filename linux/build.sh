#!/bin/sh
# Builds dist/clipbridge-<ver>-linux-amd64.tar.gz and dist/clipbridge_<ver>_amd64.deb.
# Needs Go, gcc, pkg-config and the GTK 3 / WebKitGTK 4.1 development files
# (Ubuntu: sudo apt install golang gcc pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev).
set -e
cd "$(dirname "$0")"
root=$(pwd)/..
ver=$(grep -o 'version = "[^"]*"' "$root/pc/"*.go | head -1 | cut -d'"' -f2)
out="$root/dist"; mkdir -p "$out"
work=$(mktemp -d)

(cd "$root/pc" && CGO_ENABLED=1 go build -trimpath -ldflags "-s -w" -o "$work/clipbridge" .)

# tar.gz with a per-user installer
t="$work/clipbridge-$ver"
mkdir -p "$t"
cp "$work/clipbridge" install.sh clipbridge.desktop "$t/"
cp "$root/pc/icon.png" "$t/clipbridge.png"
tar -C "$work" -czf "$out/clipbridge-$ver-linux-amd64.tar.gz" "clipbridge-$ver"

# .deb
d="$work/deb"
install -Dm755 "$work/clipbridge" "$d/usr/bin/clipbridge"
install -Dm644 clipbridge.desktop "$d/usr/share/applications/clipbridge.desktop"
install -Dm644 "$root/pc/icon.png" "$d/usr/share/icons/hicolor/512x512/apps/clipbridge.png"
mkdir -p "$d/DEBIAN"
cat > "$d/DEBIAN/control" <<CTRL
Package: clipbridge
Version: $ver
Architecture: amd64
Maintainer: ClipBridge <clipbridge@localhost>
Depends: libc6 (>= 2.34), libgtk-3-0, libwebkit2gtk-4.1-0, xclip | wl-clipboard
Recommends: xclip, wl-clipboard, bluez
Section: utils
Priority: optional
Description: Clipboard sync between your PC and your phones
 Copy on your PC and paste on your phone, or the other way round.
 Text and images, over Wi-Fi or Bluetooth, straight between your
 devices with no cloud server. Works with the ClipBridge Android app.
CTRL
dpkg-deb --root-owner-group --build "$d" "$out/clipbridge_${ver}_amd64.deb" >/dev/null
rm -rf "$work"
ls -l "$out"
