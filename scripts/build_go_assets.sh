#!/usr/bin/env bash
# Build the release Go binary set plus the versioned standalone bundle wheel.
#
# Usage: bash scripts/build_go_assets.sh [--platform all|linux|windows] [OUT_DIR]
#
# install_smoke uses this wrapper so the candidate run produces every asset
# that staging and upload require, including flashcli_bundle-*.whl.
# --platform linux builds only Linux targets and the wheel; it deliberately
# does not touch existing Windows binaries.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT=""
PLATFORM="all"
while [ $# -gt 0 ]; do
  case "$1" in
    --platform) PLATFORM="${2:-}"; shift 2 ;;
    --platform=*) PLATFORM="${1#--platform=}"; shift ;;
    -h|--help) sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) OUT="$1"; shift ;;
  esac
done
OUT="${OUT:-$ROOT/dist/go}"

# Full release composes the isolated Linux WSL producer before the Windows
# producer. In that mode the Windows build must preserve the Linux binaries
# already frozen for packaging instead of rebuilding them with another Go.
if [ "$PLATFORM" = "all" ] && [ "${FLASHCLI_RELEASE_PLATFORM_COMPONENT:-}" = "windows" ]; then
  PLATFORM="windows"
fi

bash "$ROOT/scripts/build_go.sh" --platform "$PLATFORM" "$OUT"
if [ "$PLATFORM" = "linux" ] && compgen -G "$OUT/flashcli_bundle-*.whl" >/dev/null; then
  echo "[i] keeping existing bundle wheel in $OUT (Linux build must not replace the smoke-tested wheel)"
else
  bash "$ROOT/scripts/build_bundle_wheel.sh" "$OUT"
fi
