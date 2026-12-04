#!/usr/bin/env bash
# Linux package acceptance: build and inspect the headless/UI/embed artifacts.
#
#   bash tests/release/linux_package.sh --all
#   bash tests/release/linux_package.sh --all --no-build
#   sudo FLASHCLI_LINUX_INSTALL_SMOKE=1 bash tests/release/linux_package.sh --headless
#
# The default run writes dist/linux-package.json with install_smoke=false.
# Setting FLASHCLI_LINUX_INSTALL_SMOKE=1 installs the headless package and
# marks the evidence install-smoke verified.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
MODE="all"
BUILD=1
TARGET_ARCH=""
while [ $# -gt 0 ]; do
  case "$1" in
    --headless|--ui|--all) MODE="${1#--}"; shift ;;
    --no-build) BUILD=0; shift ;;
    --arch) TARGET_ARCH="$2"; shift 2 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

version="$(sed -n 's/^version = "\(.*\)"$/\1/p' "$ROOT/pyproject.toml" | head -n1)"
[ -n "$version" ] || { echo "cannot read version" >&2; exit 1; }
host_arch="$(uname -m)"
case "$host_arch" in
  x86_64|amd64) host_arch="x86_64"; host_deb_arch="amd64" ;;
  aarch64|arm64) host_arch="arm64"; host_deb_arch="arm64" ;;
  *) echo "unsupported host architecture: $host_arch" >&2; exit 1 ;;
esac
if [ -n "$TARGET_ARCH" ]; then
  case "$TARGET_ARCH" in
    x86_64|amd64) arch="x86_64"; deb_arch="amd64" ;;
    aarch64|arm64) arch="arm64"; deb_arch="arm64" ;;
    *) echo "unsupported --arch: $TARGET_ARCH" >&2; exit 1 ;;
  esac
else
  arch="$host_arch"
  deb_arch="$host_deb_arch"
fi
out="$ROOT/dist/linux"
if [ "$BUILD" = "1" ]; then
  args=("--$MODE")
  [ -n "$TARGET_ARCH" ] && args+=("--arch" "$deb_arch")
  bash "$ROOT/scripts/build_linux_package.sh" "${args[@]}"
fi

headless_deb="$out/flashserver-linux-${deb_arch}.deb"
ui_deb="$out/flashcli-desktop-linux-${deb_arch}.deb"
embed_tar="$out/flashserver-embed-linux-${deb_arch}.tar.gz"

check_deb() {
  local deb="$1" pkg="$2" want_ui="$3"
  [ -f "$deb" ] || { echo "missing $deb" >&2; exit 1; }
  local got_pkg got_arch got_depends
  got_pkg="$(dpkg-deb -f "$deb" Package)"
  got_arch="$(dpkg-deb -f "$deb" Architecture)"
  got_depends="$(dpkg-deb -f "$deb" Depends)"
  [ "$got_pkg" = "$pkg" ] || { echo "$deb package=$got_pkg" >&2; exit 1; }
  [ "$got_arch" = "$deb_arch" ] || { echo "$deb arch=$got_arch" >&2; exit 1; }
  [ -n "$got_depends" ] || { echo "$deb has no Depends" >&2; exit 1; }
  local list
  list="$(mktemp)"
  dpkg-deb -c "$deb" >"$list"
  # Packages must ship the prebuilt wheel; a source tree would be built in place
  # under root-owned /usr/local/share and fail for the flashserver user.
  grep -q '/usr/lib/flashserver/flashcli_bundle-.*\.whl$' "$list" || { echo "$deb missing flashcli-bundle wheel" >&2; exit 1; }
  if grep -q '/usr/lib/flashserver/flashcli-bundle/' "$list"; then
    echo "$deb must not ship the flashcli-bundle source tree" >&2
    exit 1
  fi
  if [ "$want_ui" = "1" ]; then
    grep -q '/usr/bin/flashcli-desktop' "$list" || { echo "$deb missing UI binary" >&2; exit 1; }
    grep -q '/usr/share/applications/flashcli-desktop.desktop' "$list" || { echo "$deb missing desktop entry" >&2; exit 1; }
    echo "$got_depends" | grep -q 'libx11' || { echo "$deb missing libx11 dependency" >&2; exit 1; }
    for dep in systemd pkexec fonts-noto-cjk xdg-utils; do
      echo "$got_depends" | grep -q "$dep" || { echo "$deb missing $dep dependency" >&2; exit 1; }
    done
    if command -v desktop-file-validate >/dev/null 2>&1; then
      local tmp
      tmp="$(mktemp -d)"
      dpkg-deb --fsys-tarfile "$deb" | tar -x -C "$tmp" ./usr/share/applications/flashcli-desktop.desktop
      desktop-file-validate "$tmp/usr/share/applications/flashcli-desktop.desktop"
      rm -rf "$tmp"
    fi
  else
    ! grep -q '/usr/bin/flashcli-desktop' "$list"
    if echo "$got_depends" | grep -q 'libx11'; then
      echo "$deb must not depend on X11" >&2
      exit 1
    fi
  fi
  rm -f "$list"
  [ -f "$deb.sha256" ] || { echo "missing $deb.sha256" >&2; exit 1; }
  ( cd "$out" && sha256sum -c "$(basename "$deb").sha256" >/dev/null )
}

check_embed() {
  local tar="$1"
  [ -f "$tar" ] || { echo "missing $tar" >&2; exit 1; }
  local list
  list="$(mktemp)"
  tar -tzf "$tar" >"$list"
  grep -q '/flashserver-setup$' "$list" || { echo "$tar missing setup" >&2; exit 1; }
  grep -q '/payload/flashserver-agent$' "$list" || { echo "$tar missing agent" >&2; exit 1; }
  grep -q '/payload/flashcli_bundle-.*\.whl$' "$list" || { echo "$tar missing bundle wheel" >&2; exit 1; }
  rm -f "$list"
  [ -f "$tar.sha256" ] || { echo "missing $tar.sha256" >&2; exit 1; }
  ( cd "$out" && sha256sum -c "$(basename "$tar").sha256" >/dev/null )
}

if [ "$MODE" = "all" ] || [ "$MODE" = "headless" ]; then
  check_deb "$headless_deb" flashserver 0
  check_embed "$embed_tar"
fi
if [ "$MODE" = "all" ] || [ "$MODE" = "ui" ]; then
  check_deb "$ui_deb" flashcli-desktop 1
fi

smoke=0
if [ "${FLASHCLI_LINUX_INSTALL_SMOKE:-0}" = "1" ] && [ "$deb_arch" = "$host_deb_arch" ]; then
  [ "$(id -u)" = "0" ] || { echo "install smoke requires root" >&2; exit 1; }
  dpkg -i "$headless_deb"
  systemctl is-active flashserver || { echo "flashserver not active" >&2; exit 1; }
  curl -fsS http://127.0.0.1:8790/health >/dev/null
  if [ -f "$ui_deb" ]; then
    dpkg -r flashserver || true
    dpkg -i "$ui_deb"
    flashcli-desktop --version
    systemctl is-active flashserver || { echo "flashserver not active after UI install" >&2; exit 1; }
    curl -fsS http://127.0.0.1:8790/health >/dev/null
  fi
  smoke=1
fi

python3 - "$version" "$deb_arch" "$out" "$headless_deb" "$ui_deb" "$embed_tar" "$smoke" <<'PY'
import hashlib, json, os, sys
version, arch_deb, out, headless, ui, embed, smoke = sys.argv[1:]
packages = []
for kind, path in (("headless", headless), ("ui", ui), ("embed", embed)):
    if not os.path.isfile(path):
        continue
    packages.append({
        "kind": kind,
        "name": os.path.basename(path),
        "sha256": hashlib.sha256(open(path, "rb").read()).hexdigest(),
        "install_smoke": bool(int(smoke)) and kind in ("headless", "ui"),
    })
record = {"version": version, "arch": arch_deb, "packages": packages}
name = "linux-package.json" if arch_deb == "amd64" else f"linux-package-{arch_deb}.json"
target = os.path.join(os.path.dirname(out), name)
with open(target, "w", encoding="utf-8") as fh:
    json.dump(record, fh, indent=2)
    fh.write("\n")
print(json.dumps(record, indent=2))
PY
