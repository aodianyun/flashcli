#!/usr/bin/env bash
# Build only the Linux binaries used by local acceptance tests.
#
# This is the development counterpart of scripts/build_go.sh. Do not build
# release assets (both Linux arches, Windows setup) just to run tests: it wastes
# time and none of those binaries are used by pytest.
#
# The binaries must run on the host that runs pytest, so the target defaults to
# the host GOOS/GOARCH (`go env`); pass GOOS/GOARCH to cross-build deliberately.
#
# Usage:
#   bash scripts/build_dev_bins.sh [OUT_DIR]
#   GO=/path/to/go bash scripts/build_dev_bins.sh
#   GOARCH=amd64 bash scripts/build_dev_bins.sh          # cross-build
#
# Output: dist/go/flashcli-<os>-<arch> and dist/go/flashserver-<os>-<arch>.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT="${1:-$ROOT/dist/go}"
GO="${GO:-go}"
GO_PKG="github.com/aodianyun/flashcli/go/internal/version.Version"

VERSION="$(sed -n 's/^[[:space:]]*version[[:space:]]*=[[:space:]]*"\([^"]*\)".*/\1/p' \
  "$ROOT/pyproject.toml" | head -1)"
if [ -z "$VERSION" ]; then
  echo "error: empty version in pyproject.toml" >&2
  exit 1
fi

target_os="${GOOS:-$("$GO" env GOOS)}"
target_arch="${GOARCH:-$("$GO" env GOARCH)}"
echo "dev binaries target: ${target_os}/${target_arch}"

mkdir -p "$OUT"
for cmd in flashcli flashserver; do
  name="${cmd}-${target_os}-${target_arch}"
  echo "building $name ..."
  ( cd "$ROOT/go" && CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" \
      "$GO" build -trimpath -buildvcs=false \
      -ldflags "-X ${GO_PKG}=${VERSION}" \
      -o "$OUT/$name" "./cmd/$cmd" )
done

ls -l "$OUT/flashcli-${target_os}-${target_arch}" "$OUT/flashserver-${target_os}-${target_arch}"
