#!/usr/bin/env bash
# Build the native Linux (Ubuntu) desktop client and assemble packages.
#
#   bash scripts/build_linux_package.sh [OUT_DIR]
#
# Produces:
#   flashcli-desktop_<version>_<arch>.deb   (installs the binary, icon, launcher)
#   flashcli-desktop-<version>-linux-<arch>.tar.gz   (portable archive)
#
# The server itself is installed separately with `sudo flashserver-setup`.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/linux}"
DESKTOP="$ROOT/desktop"

version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/pyproject.toml" | head -n1)"
if [[ -z "$version" ]]; then
  echo "cannot read version from pyproject.toml" >&2
  exit 1
fi
cargo_version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$DESKTOP/Cargo.toml" | head -n1)"
prefix="$(cut -d. -f1-3 <<<"$version")"
if [[ "$cargo_version" != "$prefix" ]]; then
  echo "desktop/Cargo.toml version $cargo_version != pyproject prefix $prefix; bump both" >&2
  exit 1
fi

arch="$(uname -m)"
case "$arch" in
  x86_64|amd64) arch="x86_64"; deb_arch="amd64" ;;
  aarch64|arm64) arch="arm64"; deb_arch="arm64" ;;
  *) echo "unsupported architecture: $arch" >&2; exit 1 ;;
esac

echo "flashcli Linux desktop package $version ($arch)"
( cd "$DESKTOP" && cargo build --release )

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT

# ---------- portable tarball ----------
name="flashcli-desktop-${version}-linux-${arch}"
pkg="$stage/$name"
mkdir -p "$pkg"
cp "$DESKTOP/target/release/flashcli-desktop" "$pkg/"
cp "$DESKTOP/ui/icon.png" "$pkg/flashcli-desktop.png"
cp "$DESKTOP/linux/flashcli-desktop.desktop" "$pkg/"

cat >"$pkg/README.txt" <<EOF
flashcli Desktop $version (Linux $arch)

1. Install the server once:   sudo flashserver-setup
2. Run the client:            ./flashcli-desktop
3. Optional launcher (current user, no icon cache update needed):
   install -Dm755 flashcli-desktop ~/.local/bin/flashcli-desktop
   install -Dm644 flashcli-desktop.png ~/.local/share/icons/hicolor/256x256/apps/flashcli-desktop.png
   install -Dm644 flashcli-desktop.desktop ~/.local/share/applications/flashcli-desktop.desktop

The client starts/stops the systemd unit (via pkexec when not root) and has no
WSL dependency.
EOF

mkdir -p "$OUT"
archive="$OUT/$name.tar.gz"
tar -C "$stage" -czf "$archive" "$name"
( cd "$OUT" && sha256sum "$name.tar.gz" >"$name.tar.gz.sha256" )

# ---------- Debian package ----------
deb_root="$stage/debroot"
install -Dm755 "$DESKTOP/target/release/flashcli-desktop" "$deb_root/usr/bin/flashcli-desktop"
install -Dm644 "$DESKTOP/ui/icon.png" "$deb_root/usr/share/icons/hicolor/256x256/apps/flashcli-desktop.png"
install -Dm644 "$DESKTOP/linux/flashcli-desktop.desktop" "$deb_root/usr/share/applications/flashcli-desktop.desktop"
mkdir -p "$deb_root/DEBIAN"
installed_size="$(du -sk "$deb_root" | cut -f1)"

cat >"$deb_root/DEBIAN/control" <<EOF
Package: flashcli-desktop
Version: $version
Section: utils
Priority: optional
Architecture: $deb_arch
Installed-Size: $installed_size
Maintainer: Flashcli <xiezhuolin@aodiansoft.com>
Recommends: libgtk-3-0 | libgtk-3-0t64, libxkbcommon0, libgl1, libfontconfig1
Description: flashcli desktop client
 Native egui desktop client for flashserver.
 Manages models, applications, logs and the local systemd service.
EOF

for script in postinst postrm; do
  cat >"$deb_root/DEBIAN/$script" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
exit 0
EOF
  chmod 755 "$deb_root/DEBIAN/$script"
done

deb="$OUT/flashcli-desktop_${version}_${deb_arch}.deb"
dpkg-deb --build --root-owner-group "$deb_root" "$deb" >/dev/null
( cd "$OUT" && sha256sum "$(basename "$deb")" >"$(basename "$deb").sha256" )

echo "Debian: $deb"
echo "Tarball: $archive"
echo "SHA256:  $(cut -d' ' -f1 "$deb.sha256")"
