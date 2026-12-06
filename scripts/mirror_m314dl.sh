#!/usr/bin/env bash
# Mirror the pinned m314dl release assets to the dedicated Gitee tools repo
# (aodiansoft/flashcli-tools, under a tools-* tag). The flashcli host downloads
# the binary from there first (CN), then from upstream GitHub, and falls back to
# its built-in downloader when both are unavailable.
#
# Usage:
#   bash scripts/mirror_m314dl.sh                 # download + verify + index.json
#   bash scripts/mirror_m314dl.sh --upload        # also publish to Gitee
#   GITEE_TOKEN=... bash scripts/mirror_m314dl.sh --upload
#
# Options:
#   --version X       Upstream m314dl version (default: DefaultVersion in
#                     go/internal/m314dl/m314dl.go).
#   --tag TAG         Gitee tag (default: tools-m314dl-v<version>).
#   --repo OWNER/REPO Gitee repo (default: $GITEE_REPO or aodiansoft/flashcli-tools).
#   --ref REF         Commit/branch the tag points at (default: main).
#   --out DIR         Output directory (default: dist/tools/m314dl/<version>).
#   --platforms LIST  Comma list of GOOS/GOARCH to mirror
#                     (default: linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,
#                     windows/amd64,windows/arm64).
#   --reuse           Keep assets that already exist and match checksums (useful
#                     when another host downloaded them).
#
# The release also carries checksums.txt, LICENSE (MIT), and index.json.
# Uploading is idempotent: existing assets are skipped.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GITEE_REPO="${GITEE_REPO:-aodiansoft/flashcli-tools}"
VERSION=""
TAG=""
REF="${FLASHCLI_M314DL_REF:-main}"
OUT=""
PLATFORMS="linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64"
UPLOAD=0
REUSE=0

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,29p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) VERSION="${2:-}"; shift 2 ;;
    --tag) TAG="${2:-}"; shift 2 ;;
    --repo) GITEE_REPO="${2:-}"; shift 2 ;;
    --ref) REF="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --platforms) PLATFORMS="${2:-}"; shift 2 ;;
    --reuse) REUSE=1; shift ;;
    --upload) UPLOAD=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

for tool in curl sha256sum tar awk; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool not found: $tool"
done

if [ -z "$VERSION" ]; then
  VERSION="$(sed -n 's/^const DefaultVersion = "\([^"]*\)"/\1/p' "$ROOT/go/internal/m314dl/m314dl.go" | head -1)"
fi
[ -n "$VERSION" ] || die "cannot determine m314dl version"
TAG="${TAG:-tools-m314dl-v${VERSION}}"
OUT="${OUT:-$ROOT/dist/tools/m314dl/$VERSION}"
UPSTREAM="https://github.com/m314dev/m314dl/releases/download/v${VERSION}"
API="https://gitee.com/api/v5/repos/${GITEE_REPO}"

mkdir -p "$OUT"
echo "m314dl version: $VERSION"
echo "gitee tag:      $TAG ($GITEE_REPO)"
echo "output:         $OUT"

fetch() {
  local url="$1" dest="$2"
  curl -fsSL --retry 5 --retry-all-errors --max-time 180 -o "$dest" "$url"
}

if [ "$REUSE" = "1" ] && [ -s "$OUT/checksums.txt" ]; then
  echo "Reusing $OUT/checksums.txt"
else
  echo "Downloading upstream checksums.txt ..."
  fetch "$UPSTREAM/checksums.txt" "$OUT/checksums.txt" \
    || die "cannot download $UPSTREAM/checksums.txt"
fi

verify_asset() {
  local file="$1" name sum
  name="$(basename "$file")"
  sum="$(awk -v n="$name" '$2 == n || $2 == "*" n {print $1; exit}' "$OUT/checksums.txt")"
  [ -n "$sum" ] || die "no checksum for $name in checksums.txt"
  echo "$sum  $file" | sha256sum -c - >/dev/null \
    || die "checksum mismatch for $name"
}

assets=()
for platform in ${PLATFORMS//,/ }; do
  goos="${platform%/*}"
  goarch="${platform#*/}"
  ext="tar.gz"
  [ "$goos" = "windows" ] && ext="zip"
  [ "$goarch" = "arm" ] && goarch="armv7"
  name="m314dl_${VERSION}_${goos}_${goarch}.${ext}"
  if [ "$REUSE" = "1" ] && [ -s "$OUT/$name" ] && verify_asset "$OUT/$name" 2>/dev/null; then
    echo "Reusing $name"
  else
    echo "Downloading $name ..."
    fetch "$UPSTREAM/$name" "$OUT/$name" || die "cannot download $UPSTREAM/$name"
    verify_asset "$OUT/$name"
  fi
  assets+=("$OUT/$name")
done

if [ "$REUSE" = "1" ] && [ -s "$OUT/LICENSE" ]; then
  echo "Reusing LICENSE"
else
  echo "Downloading LICENSE ..."
  fetch "https://raw.githubusercontent.com/m314dev/m314dl/v${VERSION}/LICENSE" "$OUT/LICENSE" \
    || die "cannot download the upstream LICENSE"
fi

# Guard against drift between the mirror and the pinned hashes in the host.
echo "Checking pinned hashes in go/internal/m314dl/m314dl.go ..."
while read -r sum name; do
  [ -n "${name:-}" ] || continue
  name="${name#\*}"
  pinned="$(sed -n "s/.*\"${name}\": *\"\([0-9a-f]*\)\".*/\1/p" "$ROOT/go/internal/m314dl/m314dl.go" | head -1)"
  if [ -z "$pinned" ]; then
    echo "  [i] $name is not pinned (fine for a new platform)"
    continue
  fi
  [ "$pinned" = "$sum" ] || die "pinned sha256 for $name is $pinned, upstream is $sum"
done < "$OUT/checksums.txt"
echo "  [ok] pinned hashes match"

echo "Writing index.json ..."
{
  printf '{\n  "name": "m314dl",\n  "version": "%s",\n  "upstream": "%s",\n  "license": "MIT",\n  "files": [\n' \
    "$VERSION" "$UPSTREAM"
  first=1
  for f in "${assets[@]}"; do
    name="$(basename "$f")"
    sum="$(awk -v n="$name" '$2 == n || $2 == "*" n {print $1; exit}' "$OUT/checksums.txt")"
    size="$(wc -c <"$f" | tr -d ' ')"
    [ "$first" = "1" ] || printf ',\n'
    first=0
    printf '    {"name": "%s", "sha256": "%s", "size": %s}' "$name" "$sum" "$size"
  done
  printf '\n  ]\n}\n'
} > "$OUT/index.json"

BASE="https://gitee.com/${GITEE_REPO}/releases/download/${TAG}"
echo
echo "Mirror ready: $OUT"
echo "Base URL:     $BASE"
echo "Host env:     FLASHCLI_M314DL_BASE=$BASE"

if [ "$UPLOAD" != "1" ]; then
  echo
  echo "Not uploaded (pass --upload with GITEE_TOKEN to publish)."
  exit 0
fi

[ -n "${GITEE_TOKEN:-}" ] || die "GITEE_TOKEN is required for --upload"
case "${GITEE_TOKEN}" in
  ghp_*|github_pat_*)
    die "GITEE_TOKEN looks like a GitHub token; use a Gitee personal access token" ;;
esac

# Resolve the ref SHA on Gitee. The tag points at the release branch; the
# assets are independent of the code version.
ref_sha=""
for candidate in "$REF" main master; do
  ref_sha="$(curl -sS "${API}/branches/${candidate}?access_token=${GITEE_TOKEN}" \
    | sed -n 's/.*"commit":{[^}]*"sha":"\([0-9a-f]*\)".*/\1/p' | head -1)"
  [ -n "$ref_sha" ] && break
done
[ -n "$ref_sha" ] || die "cannot resolve a branch on ${GITEE_REPO} for the tools tag"

echo "Ensuring Gitee tag ${TAG} at ${ref_sha} ..."
resp="$(curl -sS -w $'\n%{http_code}' -X POST "${API}/tags" \
  -d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" -d "refs=${ref_sha}" \
  -d "message=m314dl ${VERSION} mirror")"
code="$(printf '%s' "$resp" | tail -n1)"
body="$(printf '%s' "$resp" | sed '$d')"
case "$code" in
  200|201) echo "  [ok] tag created" ;;
  *)
    if printf '%s' "$body" | grep -qiE 'already exists|已存在'; then
      echo "  [i] tag already exists"
    else
      die "Gitee create tag failed (HTTP ${code}): ${body}"
    fi
    ;;
esac

# A Gitee release without a real git tag has a 404 release page. Verify the tag
# is actually present before creating/updating the release object.
tags="$(curl -sS "${API}/tags?per_page=100&access_token=${GITEE_TOKEN}")"
printf '%s' "$tags" | grep -q "\"name\":\"${TAG}\"" \
  || die "Gitee tag ${TAG} is missing after creation; refusing to create an orphan release"

# Gitee JSON is compact and starts with the release object; take its first id.
json_id() {
  grep -oE '"id"[[:space:]]*:[[:space:]]*[0-9]+' | head -1 | grep -oE '[0-9]+$'
}
rid="$(curl -sS "${API}/releases/tags/${TAG}?access_token=${GITEE_TOKEN}" | json_id || true)"
if [ -z "$rid" ]; then
  echo "Creating Gitee release ${TAG} ..."
  resp="$(curl -sS -w $'\n%{http_code}' -X POST "${API}/releases" \
    -d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" \
    -d "name=m314dl ${VERSION} (mirror)" -d "target_commitish=${REF}" \
    --data-urlencode "body=m314dl ${VERSION} release assets mirrored for flashcli. Upstream: ${UPSTREAM}. MIT licensed; see LICENSE.")"
  code="$(printf '%s' "$resp" | tail -n1)"
  body="$(printf '%s' "$resp" | sed '$d')"
  rid="$(printf '%s' "$body" | json_id)"
  [ -n "$rid" ] || die "Gitee create release failed (HTTP ${code}): ${body}"
fi

existing="$(curl -sS "${API}/releases/${rid}/attach_files?access_token=${GITEE_TOKEN}" || true)"
upload_one() {
  local f="$1" name
  name="$(basename "$f")"
  if printf '%s' "$existing" | grep -q "\"name\":\"${name}\""; then
    echo "  [i] gitee has ${name}"
    return 0
  fi
  local r c
  r="$(curl -sS -w $'\n%{http_code}' -X POST "${API}/releases/${rid}/attach_files" \
    -F "access_token=${GITEE_TOKEN}" -F "file=@${f}")"
  c="$(printf '%s' "$r" | tail -n1)"
  case "$c" in
    200|201) echo "  [ok] gitee <= ${name}" ;;
    *) die "Gitee upload failed for ${name} (HTTP ${c}): $(printf '%s' "$r" | sed '$d')" ;;
  esac
}
for f in "${assets[@]}" "$OUT/checksums.txt" "$OUT/LICENSE" "$OUT/index.json"; do
  upload_one "$f"
done

echo
echo "[ok] m314dl ${VERSION} mirrored to ${BASE}"
curl -fsSIL --max-time 20 "${BASE}/$(basename "${assets[0]}")" >/dev/null \
  && echo "[ok] anonymous download works" \
  || echo "[!] anonymous download check failed (release may still be publishing)"
