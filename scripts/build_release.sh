#!/usr/bin/env bash
# Build one versioned release directory with every selected asset.
#
# Usage:
#   bash scripts/build_release.sh --all           # Go + Linux + Windows
#   bash scripts/build_release.sh --linux         # Go + Linux only
#   bash scripts/build_release.sh --windows       # Go + Windows only
#   bash scripts/build_release.sh --go            # Go binaries only
#   bash scripts/build_release.sh --collect-only  # assemble existing outputs
#
# Output:
#   dist/release/v<version>/  (override with --out DIR)
#     CLI binaries, Linux desktop/embed packages, Windows installer/embed zip,
#     evidence/, release.json, sha256sums.txt
#
# Linux packages must be built on Linux/WSL; Windows installers on Windows
# (or through powershell.exe from WSL). This script builds/stages packages only;
# run `python scripts/test.py install_smoke` (or `release`) for clean install
# smoke evidence. Use --collect-only on either host after both platform builds
# to assemble the complete directory.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MODE="all"
COLLECT_ONLY=0
OUT=""
ALLOW_PARTIAL=0

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --all) MODE="all"; shift ;;
    --linux) MODE="linux"; shift ;;
    --windows) MODE="windows"; shift ;;
    --go) MODE="go"; shift ;;
    --collect-only) COLLECT_ONLY=1; shift ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --allow-partial) ALLOW_PARTIAL=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

build_go=0
build_linux=0
build_windows=0
case "$MODE" in
  all) build_go=1; build_linux=1; build_windows=1 ;;
  linux) build_go=1; build_linux=1 ;;
  windows) build_go=1; build_windows=1 ;;
  go) build_go=1 ;;
  *) die "unknown mode: $MODE" ;;
esac

if [ "$COLLECT_ONLY" != "1" ]; then
  if [ "$build_go" = "1" ]; then
    bash "$ROOT/scripts/build_go.sh"
    bash "$ROOT/scripts/build_bundle_wheel.sh" "$ROOT/dist/go" >/dev/null
  fi
  if [ "$build_linux" = "1" ]; then
    if [ "$(uname -s)" = "Linux" ]; then
      # Build/package only; real install smoke is a separate disposable-env
      # stage (test.py install_smoke or scripts/test_install_smoke.ps1).
      bash "$ROOT/tests/release/linux_package.sh" --all --no-install-smoke
      case "$(uname -m)" in
        aarch64|arm64)
          echo "[i] arm64 host: skipped the amd64 Linux packages; build them on an amd64 host" >&2
          ;;
        *)
          bash "$ROOT/tests/release/linux_package.sh" --all --arch arm64 --no-install-smoke
          ;;
      esac
    else
      echo "[i] Linux packages are built on Linux/WSL; using existing dist/linux" >&2
    fi
  fi
  if [ "$build_windows" = "1" ]; then
    if command -v powershell.exe >/dev/null 2>&1; then
      win_root="$ROOT"
      if command -v wslpath >/dev/null 2>&1; then
        win_root="$(wslpath -w "$ROOT")"
      elif command -v cygpath >/dev/null 2>&1; then
        win_root="$(cygpath -w "$ROOT")"
      fi
      powershell.exe -ExecutionPolicy Bypass -File "${win_root}\\tests\\release\\windows_package.ps1" \
        || die "Windows UI package build failed"
    else
      echo "[i] Windows installers require Windows/PowerShell; using existing dist/windows*" >&2
    fi
  fi
fi

args=(--no-build --auto-assets)
case "$MODE" in
  linux) args+=(--linux-only) ;;
  windows) args+=(--windows-only) ;;
  go) args+=(--go-only) ;;
esac
if [ "$MODE" = "all" ] && [ "$ALLOW_PARTIAL" != "1" ]; then
  args+=(--verify-artifacts)
fi
[ -n "$OUT" ] && args+=(--stage "$OUT")
[ "$ALLOW_PARTIAL" = "1" ] && args+=(--allow-partial)
bash "$ROOT/scripts/release_go.sh" "${args[@]}"
