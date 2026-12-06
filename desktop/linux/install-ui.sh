#!/bin/sh
# Install the optional desktop client from a host-embed package.
# Usage: ./install-ui.sh [prefix]   (default: /usr; use ~/.local for a user install)
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
prefix=${1:-/usr}
if [ "$prefix" = "/usr" ] && [ "$(id -u)" != 0 ]; then
  echo "installing to /usr requires root; pass a writable prefix (for example $HOME/.local)" >&2
  exit 1
fi

install -Dm755 "$here/ui/flashcli-desktop" "$prefix/bin/flashcli-desktop"
install -Dm644 "$here/ui/flashcli-desktop.png" "$prefix/share/icons/hicolor/256x256/apps/flashcli-desktop.png"
install -Dm644 "$here/ui/flashcli-desktop.desktop" "$prefix/share/applications/flashcli-desktop.desktop"
echo "installed flashcli-desktop into $prefix"
