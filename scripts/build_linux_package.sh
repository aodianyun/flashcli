#!/usr/bin/env bash
# Build Linux runtime and desktop packages.
#
# Usage:
#   bash scripts/build_linux_package.sh [--headless|--ui|--all] [--arch ARCH] [--out DIR]
#
# --arch amd64|arm64 selects the target. arm64 UI builds cross-compile with
# gcc-aarch64-linux-gnu, the Rust aarch64 target, and arm64 development libs.
#
# Inputs:
#   dist/go/flashcli-linux-<arch>
#   dist/go/flashserver-linux-<arch>
#   dist/go/flashserver-agent-linux-<arch>
#   dist/go/flashserver-setup-linux-<arch>
#
# Outputs (dist/linux by default):
#   flashserver-linux-<arch>.deb                 headless runtime
#   flashcli-desktop-linux-<arch>.deb            UI + shared runtime
#   flashserver-embed-linux-<arch>.tar.gz        payload + optional UI
#   flashcli-desktop-linux-<arch>.tar.gz
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="$ROOT/dist/linux"
GO_DIST="${FLASHCLI_GO_DIST:-$ROOT/dist/go}"
MODE="all"
TARGET_ARCH=""

while [ $# -gt 0 ]; do
  case "$1" in
    --headless) MODE="headless"; shift ;;
    --ui) MODE="ui"; shift ;;
    --all) MODE="all"; shift ;;
    --arch) TARGET_ARCH="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    -h|--help)
      sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

die() { echo "error: $*" >&2; exit 1; }

version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/pyproject.toml" | head -n1)"
[ -n "$version" ] || die "cannot read version from pyproject.toml"

cargo_version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/desktop/Cargo.toml" | head -n1)"
prefix="$(cut -d. -f1-3 <<<"$version")"
[ "$cargo_version" = "$prefix" ] || die "desktop/Cargo.toml version $cargo_version != pyproject prefix $prefix"

host_arch="$(uname -m)"
case "$host_arch" in
  x86_64|amd64) host_arch="x86_64"; host_deb_arch="amd64" ;;
  aarch64|arm64) host_arch="arm64"; host_deb_arch="arm64" ;;
  *) die "unsupported host architecture: $host_arch" ;;
esac
if [ -n "$TARGET_ARCH" ]; then
  case "$TARGET_ARCH" in
    x86_64|amd64) arch="x86_64"; deb_arch="amd64" ;;
    aarch64|arm64) arch="arm64"; deb_arch="arm64" ;;
    *) die "unsupported --arch: $TARGET_ARCH" ;;
  esac
else
  arch="$host_arch"
  deb_arch="$host_deb_arch"
fi
cross_ui=0
rust_target=""
desktop_bin="$ROOT/desktop/target/release/flashcli-desktop"
if [ "$deb_arch" != "$host_deb_arch" ]; then
  cross_ui=1
  case "$deb_arch" in
    arm64) rust_target="aarch64-unknown-linux-gnu" ;;
    amd64) rust_target="x86_64-unknown-linux-gnu" ;;
    *) die "no Rust target for $deb_arch" ;;
  esac
  desktop_bin="$ROOT/desktop/target/$rust_target/release/flashcli-desktop"
fi

require_go() {
  local name="$1"
  [ -f "$GO_DIST/$name" ] || die "missing $GO_DIST/$name; run scripts/build_go.sh first"
}

require_go "flashcli-linux-$deb_arch"
require_go "flashserver-linux-$deb_arch"
require_go "flashserver-agent-linux-$deb_arch"
require_go "flashserver-setup-linux-$deb_arch"

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
mkdir -p "$OUT"

# create_bundle_wheel builds the flashcli-bundle wheel into *dest* dir.
#
# A wheel instead of a source tarball matters at runtime: pip/uv build a local
# source directory in place, and /usr/local/share/flashcli is root-owned, so the
# flashserver user failed with "could not create 'src/flashcli_bundle.egg-info':
# Permission denied". A wheel needs no build step and stays read-only.
create_bundle_wheel() {
  local dest="$1"
  local src="$ROOT/flashcli-bundle"
  local build_dir="$stage/wheel"
  [ -f "$src/pyproject.toml" ] || die "missing $src/pyproject.toml"
  rm -rf "$build_dir"
  mkdir -p "$build_dir" "$dest"
  if command -v uv >/dev/null 2>&1; then
    uv build --wheel --out-dir "$build_dir" "$src" >/dev/null
  elif python3 -c 'import build' >/dev/null 2>&1; then
    python3 -m build --wheel --outdir "$build_dir" "$src" >/dev/null
  else
    python3 -m pip wheel --no-deps --wheel-dir "$build_dir" "$src" >/dev/null
  fi
  local wheel
  wheel="$(ls "$build_dir"/flashcli_bundle-*.whl 2>/dev/null | tail -n1)"
  [ -n "$wheel" ] || die "failed to build the flashcli-bundle wheel"
  cp "$wheel" "$dest/"
}

common_payload() {
  local dest="$1"
  mkdir -p "$dest"
  cp "$GO_DIST/flashcli-linux-$deb_arch" "$dest/flashcli"
  cp "$GO_DIST/flashserver-linux-$deb_arch" "$dest/flashserver"
  cp "$GO_DIST/flashserver-agent-linux-$deb_arch" "$dest/flashserver-agent"
  cp "$GO_DIST/flashserver-setup-linux-$deb_arch" "$dest/flashserver-setup"
  chmod 755 "$dest"/*
  create_bundle_wheel "$dest"
}

write_runtime_scripts() {
  local root="$1"
  local debian="$root/DEBIAN"
  mkdir -p "$debian"

  cat >"$debian/postinst" <<'EOF'
#!/bin/sh
set -e
if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database -q /usr/share/applications || true
fi
if command -v gtk-update-icon-cache >/dev/null 2>&1; then
  gtk-update-icon-cache -q -t -f /usr/share/icons/hicolor || true
fi
if ! id -u flashserver >/dev/null 2>&1; then
  adduser --system --group --home /var/lib/flashserver \
    --shell /usr/sbin/nologin flashserver
fi
install -d -o flashserver -g flashserver /var/lib/flashserver/.flashcli
for group in video render; do
  if getent group "$group" >/dev/null 2>&1; then
    usermod -aG "$group" flashserver || true
  fi
done
if [ -d /run/systemd/system ]; then
  /usr/lib/flashserver/flashserver-setup --backend native \
    --bin-dir /usr/lib/flashserver --prefix /usr --agent \
    --user flashserver --home /var/lib/flashserver/.flashcli \
    --agent-control-file /run/flashcli/control.json
else
  echo "WARNING: systemd is not running; installing flashcli without a service."
  echo "WARNING: use a systemd host/VM for automatic startup, or start manually:"
  echo "  FLASHCLI_HOME=/var/lib/flashserver/.flashcli /usr/bin/flashserver --config /etc/flashserver/config.json"
  echo "  /usr/bin/flashserver-agent --listen 127.0.0.1:0 --control-file /run/flashcli/control.json --service flashserver --api-url http://127.0.0.1:8790"
  /usr/lib/flashserver/flashserver-setup --backend native \
    --bin-dir /usr/lib/flashserver --prefix /usr --agent --no-service \
    --user flashserver --home /var/lib/flashserver/.flashcli
fi
chown -R flashserver:flashserver /var/lib/flashserver
if [ ! -d /run/systemd/system ]; then
  cat <<'WARN'

============================================================
  IMPORTANT: systemd is NOT available on this host.
  flashcli was installed WITHOUT a service and will NOT start at boot.
  Start manually:
    FLASHCLI_HOME=/var/lib/flashserver/.flashcli /usr/bin/flashserver \
      --config /etc/flashserver/config.json
    /usr/bin/flashserver-agent --listen 127.0.0.1:0 \
      --control-file /run/flashcli/control.json --service flashserver \
      --api-url http://127.0.0.1:8790
  For automatic startup use a systemd VM/WSL, or a container with systemd
  as PID 1.
============================================================

WARN
fi
exit 0
EOF

  cat >"$debian/prerm" <<'EOF'
#!/bin/sh
set -e
case "$1" in
  remove)
    if [ -x /usr/lib/flashserver/flashserver-setup ]; then
      /usr/lib/flashserver/flashserver-setup --uninstall --prefix /usr \
        --remove-cli --agent-service-name flashserver-agent \
        --user flashserver --home /var/lib/flashserver/.flashcli || true
    fi
    ;;
  upgrade)
    # Stop the old processes before the postinst probes for a free port;
    # otherwise the install-time check sees its own (still running) service and
    # moves to the next port on every reinstall.
    if command -v systemctl >/dev/null 2>&1; then
      systemctl stop flashserver flashserver-agent >/dev/null 2>&1 || true
    fi
    ;;
esac
exit 0
EOF

  cat >"$debian/postrm" <<'EOF'
#!/bin/sh
set -e
if [ "$1" = purge ]; then
  rm -rf /etc/flashserver /run/flashcli /var/lib/flashserver
  if id -u flashserver >/dev/null 2>&1; then
    deluser --system flashserver >/dev/null 2>&1 || true
  fi
fi
exit 0
EOF
  chmod 755 "$debian"/postinst "$debian"/prerm "$debian"/postrm
}

ui_depends() {
  local binary="$1"
  if [ "$cross_ui" = "1" ]; then
    # Ubuntu 22.04 baseline glibc 2.35. Building the host package on 24.04
    # would require libc6 >= 2.39 and drop 22.04 compatibility; keep this in
    # sync with the release standard if the minimum supported Ubuntu changes.
    echo "libc6 (>= 2.35), libgcc-s1 (>= 4.2)"
    return 0
  fi
  if command -v dpkg-shlibdeps >/dev/null 2>&1; then
    local work="$stage/shlibdeps"
    mkdir -p "$work/debian"
    printf '%s\n' 'Source: flashcli-desktop' '' 'Package: flashcli-desktop' 'Architecture: any' >"$work/debian/control"
    local out
    out="$(cd "$work" && dpkg-shlibdeps -O -e"$binary" 2>/dev/null | sed -n 's/^shlibs:Depends=//p' || true)"
    if [ -n "$out" ]; then
      echo "$out"
      return 0
    fi
  fi
  echo "libc6, libx11-6, libxkbcommon0, libgl1, libfontconfig1"
}

build_deb() {
  local pkg="$1" with_ui="$2"
  local root="$stage/debroot-$pkg"
  local debroot="$root"
  common_payload "$debroot/usr/lib/flashserver"

  local depends="adduser, ca-certificates"
  local recommends="systemd"
  local conflicts=""
  local replaces=""
  local description="flashserver shared runtime
 The flashserver scheduler and CLI with the local control agent."

  if [ "$with_ui" = "1" ]; then
    install -Dm755 "$desktop_bin" "$debroot/usr/bin/flashcli-desktop"
    install -Dm644 "$ROOT/desktop/ui/icon.png" "$debroot/usr/share/icons/hicolor/256x256/apps/flashcli-desktop.png"
    install -Dm644 "$ROOT/desktop/linux/flashcli-desktop.desktop" "$debroot/usr/share/applications/flashcli-desktop.desktop"
    # pkexec is a separate package on Ubuntu 24.04; policykit-1 provides it on
    # 22.04. CJK fonts are required because the UI renders Chinese labels.
    depends="adduser, ca-certificates, systemd, pkexec | policykit-1, xdg-utils, fonts-noto-cjk, $(ui_depends "$debroot/usr/bin/flashcli-desktop"), libx11-6, libxkbcommon0, libwayland-client0, libgl1, libfontconfig1"
    recommends="polkitd, desktop-file-utils, xdg-desktop-portal, xdg-desktop-portal-gtk"
    conflicts="flashserver"
    replaces="flashserver"
    description="flashcli desktop client and shared runtime
 The flashcli desktop UI plus the shared flashserver runtime and control agent."
  else
    conflicts="flashcli-desktop"
    replaces="flashcli-desktop"
  fi

  local installed_size
  installed_size="$(du -sk "$debroot" | cut -f1)"
  mkdir -p "$debroot/DEBIAN"
  cat >"$debroot/DEBIAN/control" <<EOF
Package: $pkg
Version: $version
Section: utils
Priority: optional
Architecture: $deb_arch
Depends: $depends
Recommends: $recommends
Conflicts: $conflicts
Replaces: $replaces
Installed-Size: $installed_size
Maintainer: Flashcli <xiezhuolin@aodiansoft.com>
Homepage: https://github.com/aodianyun/flashcli
Description: $description
EOF
  write_runtime_scripts "$debroot"
  local deb="$OUT/${pkg}-linux-${deb_arch}.deb"
  dpkg-deb --build --root-owner-group "$debroot" "$deb" >/dev/null
  ( cd "$OUT" && sha256sum "$(basename "$deb")" >"$(basename "$deb").sha256" )
  echo "Debian: $deb"
}

build_embed_tar() {
  # Include the UI whenever a desktop binary was built. Tying this to the mode
  # made a later `--headless` run overwrite the same archive with a UI-less
  # variant, so the released embed silently lost the optional UI.
  local with_ui=0
  [ -x "$desktop_bin" ] && with_ui=1
  local name="flashserver-embed-linux-${deb_arch}"
  local root="$stage/$name"
  mkdir -p "$root/payload"
  cp "$GO_DIST/flashserver-setup-linux-$deb_arch" "$root/flashserver-setup"
  # The documented `--bin-dir ./payload` command looks for setup there too;
  # without this the setup downloads release assets instead of staying self-contained.
  cp "$GO_DIST/flashserver-setup-linux-$deb_arch" "$root/payload/flashserver-setup"
  cp "$GO_DIST/flashcli-linux-$deb_arch" "$root/payload/flashcli"
  cp "$GO_DIST/flashserver-linux-$deb_arch" "$root/payload/flashserver"
  cp "$GO_DIST/flashserver-agent-linux-$deb_arch" "$root/payload/flashserver-agent"
  create_bundle_wheel "$root/payload"
  chmod 755 "$root/flashserver-setup" "$root/payload"/*
  if [ "$with_ui" = "1" ]; then
    mkdir -p "$root/ui"
    cp "$desktop_bin" "$root/ui/"
    cp "$ROOT/desktop/ui/icon.png" "$root/ui/flashcli-desktop.png"
    cp "$ROOT/desktop/linux/flashcli-desktop.desktop" "$root/ui/"
    cp "$ROOT/desktop/linux/install-ui.sh" "$root/"
    chmod 755 "$root/install-ui.sh"
  fi
  cat >"$root/README.txt" <<EOF
flashserver embed ${version} (Linux ${arch})

1. Run: sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent
2. Read /run/flashcli/control.json for the control endpoint and token.
3. Optional UI is under ui/ when present (run ./install-ui.sh).
EOF
  local archive="$OUT/$name.tar.gz"
  tar -C "$stage" -czf "$archive" "$name"
  ( cd "$OUT" && sha256sum "$(basename "$archive")" >"$(basename "$archive").sha256" )
  echo "Embed:  $archive"
}

build_portable_ui_tar() {
  local name="flashcli-desktop-linux-${deb_arch}"
  local root="$stage/$name"
  mkdir -p "$root"
  cp "$desktop_bin" "$root/"
  cp "$ROOT/desktop/ui/icon.png" "$root/flashcli-desktop.png"
  cp "$ROOT/desktop/linux/flashcli-desktop.desktop" "$root/"
  cat >"$root/README.txt" <<EOF
flashcli Desktop ${version} (Linux ${arch})

The shared runtime is installed separately with flashserver-setup.
Run ./flashcli-desktop, or install the .desktop/icon for the current user.
EOF
  local archive="$OUT/$name.tar.gz"
  tar -C "$stage" -czf "$archive" "$name"
  ( cd "$OUT" && sha256sum "$(basename "$archive")" >"$(basename "$archive").sha256" )
  echo "UI tar: $archive"
}

echo "flashcli Linux packages $version ($arch)"
if [ "$MODE" = "ui" ] || [ "$MODE" = "all" ]; then
  if [ "$cross_ui" = "1" ]; then
    ( cd "$ROOT/desktop" && cargo build --release --locked --target "$rust_target" )
  else
    ( cd "$ROOT/desktop" && cargo build --release --locked )
  fi
fi
if [ "$MODE" = "all" ] || [ "$MODE" = "ui" ]; then
  build_deb "flashcli-desktop" 1
  build_portable_ui_tar
  build_embed_tar
fi
if [ "$MODE" = "all" ] || [ "$MODE" = "headless" ]; then
  build_deb "flashserver" 0
fi
if [ "$MODE" = "headless" ]; then
  build_embed_tar
fi

echo "artifacts in $OUT"
ls -1 "$OUT"
