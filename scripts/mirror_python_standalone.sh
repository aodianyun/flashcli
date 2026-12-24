#!/usr/bin/env bash
# Mirror python-build-standalone assets to the dedicated Gitee tools repo.
#
# Usage:
#   bash scripts/mirror_python_standalone.sh                 # download + verify + manifest
#   bash scripts/mirror_python_standalone.sh --upload        # also publish to Gitee
#   GITEE_TOKEN=... bash scripts/mirror_python_standalone.sh --upload
#
# Defaults: all Python ABIs 3.10-3.14 x {linux,windows}/{x86_64,aarch64}, using the
# install_only_stripped archives (Gitee's per-file limit is 100 MiB).
#
# Gitee rewrites `+` in attachment names to a space, so the tarballs are
# published as `cpython-<version>-<tag>-<triplet>-install_only_stripped.tar.gz`
# and python-standalone.json records those names. SHA-256 values still come
# from the upstream SHA256SUMS, so the mirrored bytes are verified.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GITEE_REPO="${GITEE_REPO:-aodiansoft/flashcli-tools}"
TAG_VERSION="${FLASHCLI_PYTHON_STANDALONE_TAG:-20260602}"
TAG=""
REF="${FLASHCLI_TOOLS_REF:-main}"
OUT=""
UPLOAD=0
REUSE=0

die() { echo "error: $*" >&2; exit 1; }

usage() {
  sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --tag) TAG="${2:-}"; shift 2 ;;
    --version) TAG_VERSION="${2:-}"; shift 2 ;;
    --repo) GITEE_REPO="${2:-}"; shift 2 ;;
    --ref) REF="${2:-}"; shift 2 ;;
    --out) OUT="${2:-}"; shift 2 ;;
    --reuse) REUSE=1; shift ;;
    --upload) UPLOAD=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) die "unknown option: $1" ;;
  esac
done

TAG="${TAG:-tools-python-standalone-v${TAG_VERSION}}"
OUT="${OUT:-$ROOT/dist/tools/python-standalone/$TAG_VERSION}"
UPSTREAM_API="https://api.github.com/repos/astral-sh/python-build-standalone/releases/tags/${TAG_VERSION}"
BASE="https://gitee.com/${GITEE_REPO}/releases/download/${TAG}"
API="https://gitee.com/api/v5/repos/${GITEE_REPO}"

for tool in curl sha256sum python3 base64; do
  command -v "$tool" >/dev/null 2>&1 || die "required tool not found: $tool"
done
mkdir -p "$OUT"

echo "python tag: $TAG_VERSION"
echo "gitee tag:  $TAG ($GITEE_REPO)"
echo "output:     $OUT"

if [ "$REUSE" = "1" ] && [ -s "$OUT/release.json" ]; then
  echo "Reusing $OUT/release.json"
else
  curl -fsSL --retry 5 --retry-all-errors --max-time 120 \
    -o "$OUT/release.json" "$UPSTREAM_API" \
    || die "cannot fetch $UPSTREAM_API"
fi

readarray -t META < <(python3 - "$OUT/release.json" "$TAG_VERSION" "$BASE" <<'PY'
import json, re, sys
release, tag, base = sys.argv[1:4]
d = json.load(open(release))
pat = re.compile(
    r"^cpython-(3\.(?:10|11|12|13|14)\.\d+)\+"
    + re.escape(tag)
    + r"-(x86_64|aarch64)-(unknown-linux-gnu|pc-windows-msvc)-install_only_stripped\.tar\.gz$"
)
assets = []
sums = ""
for a in d.get("assets", []):
    name = a["name"]
    if name == "SHA256SUMS":
        sums = a["browser_download_url"]
        continue
    m = pat.match(name)
    if not m:
        continue
    version, arch, platform = m.groups()
    triplet = arch + "-" + platform
    assets.append({
        "name": name,
        "py_minor": version.rsplit(".", 1)[0].replace(".", ""),
        "triplet": triplet,
        "url": a["browser_download_url"],
        "size": int(a["size"]),
    })
assets.sort(key=lambda x: (x["py_minor"], x["triplet"]))
abisin = ("310", "311", "312", "313", "314")
required = {
    (py, f"{arch}-{platform}")
    for py in abisin
    for arch in ("x86_64", "aarch64")
    for platform in ("unknown-linux-gnu",)
} | {
    (py, "x86_64-pc-windows-msvc") for py in abisin
}
found = {(a["py_minor"], a["triplet"]) for a in assets}
missing = sorted(required - found)
if missing:
    raise SystemExit(f"missing required assets: {missing}")
if not sums:
    raise SystemExit("SHA256SUMS asset not found")
print(sums)
for a in assets:
    print(f'{a["name"]}\t{a["py_minor"]}\t{a["triplet"]}\t{a["url"]}\t{a["size"]}')
PY
) || die "cannot parse upstream release"

SUMS_URL="${META[0]}"
[ -n "$SUMS_URL" ] || die "missing SHA256SUMS URL"
if [ "$REUSE" = "1" ] && [ -s "$OUT/SHA256SUMS" ]; then
  echo "Reusing SHA256SUMS"
else
  curl -fsSL --retry 5 --retry-all-errors --max-time 120 \
    -o "$OUT/SHA256SUMS" "$SUMS_URL" \
    || die "cannot fetch $SUMS_URL"
fi

download_one() {
  local name="$1" url="$2"
  local file="$OUT/$name"
  local want
  want="$(awk -v n="$name" '$2 == n || $2 == "*" n {print $1; exit}' "$OUT/SHA256SUMS")"
  [ -n "$want" ] || die "no checksum for $name"
  if [ "$REUSE" = "1" ] && [ -s "$file" ] && echo "$want  $file" | sha256sum -c - >/dev/null 2>&1; then
    echo "Reusing $name"
    return 0
  fi
  echo "Downloading $name ..."
  curl -fL --retry 5 --retry-all-errors --max-time 900 -o "$file" "$url" \
    || die "cannot download $url"
  echo "$want  $file" | sha256sum -c - >/dev/null || die "checksum mismatch for $name"
}

TAB=$'\t'
for line in "${META[@]:1}"; do
  IFS="$TAB" read -r name _ _ url _ <<<"$line"
  download_one "$name" "$url"
done

python3 - "$OUT" "$TAG_VERSION" "$BASE" "$GITEE_REPO" <<'PY'
import json, sys
from pathlib import Path
out, tag, base, repo = sys.argv[1:5]
out = Path(out)
sums = {}
for line in (out / "SHA256SUMS").read_text().splitlines():
    f = line.split()
    if len(f) >= 2:
        sums[f[1].lstrip("*")] = f[0]
files = []
for p in sorted(out.glob("cpython-*install_only_stripped.tar.gz")):
    name = p.name
    # cpython-3.12.13+20260602-x86_64-unknown-linux-gnu-install_only_stripped.tar.gz
    left, rest = name.split("+", 1)
    version = left[len("cpython-"):]
    triplet = rest.split("+", 1)[0]
    triplet = triplet.split(tag + "-", 1)[-1]
    triplet = triplet.replace("-install_only_stripped.tar.gz", "")
    py_minor = version.rsplit(".", 1)[0].replace(".", "")
    # Gitee rewrites `+` in attachment names to a space (`%20`), which makes the
    # upstream filename undownloadable. Publish the same bytes under a `+`-free
    # name; the manifest filename/url must match the uploaded name.
    gitee_name = name.replace("+", "-")
    files.append({
        "py_minor": py_minor,
        "triplet": triplet,
        "tag": tag,
        "filename": gitee_name,
        "url": f"{base}/{gitee_name}",
        "sha256": sums.get(name, ""),
        "size": p.stat().st_size,
    })
files.sort(key=lambda x: (x["py_minor"], x["triplet"]))
abisin = ("310", "311", "312", "313", "314")
required = {
    (py, f"{arch}-{platform}")
    for py in abisin
    for arch in ("x86_64", "aarch64")
    for platform in ("unknown-linux-gnu",)
} | {
    (py, "x86_64-pc-windows-msvc") for py in abisin
}
found = {(f["py_minor"], f["triplet"]) for f in files}
missing = sorted(required - found)
if missing:
    raise SystemExit(f"missing required mirrored files: {missing}")
for f in files:
    if "+" in f["filename"]:
        raise SystemExit(f"upload name still contains '+': {f['filename']}")
    if not f["sha256"]:
        raise SystemExit(f"no checksum for {f['filename']} in SHA256SUMS")
manifest = {
    "format": "flashcli-python-standalone",
    "format_version": 1,
    "standalone_tag": tag,
    "upstream": f"https://github.com/astral-sh/python-build-standalone/releases/tag/{tag}",
    "gitee_repo": repo,
    "files": files,
}
(out / "python-standalone.json").write_text(json.dumps(manifest, indent=2) + "\n")
print("manifest files:", len(files))
PY

echo
echo "Mirror ready: $OUT"
echo "Base URL:     $BASE"
echo "Manifest:     $BASE/python-standalone.json"
echo "Host env:     FLASHCLI_PYTHON_MIRROR_BASE=$BASE"

if [ "$UPLOAD" != "1" ]; then
  echo
  echo "Not uploaded (pass --upload with GITEE_TOKEN to publish)."
  exit 0
fi

[ -n "${GITEE_TOKEN:-}" ] || die "GITEE_TOKEN is required for --upload"

ref_sha="$(curl -sS "${API}/branches/${REF}?access_token=${GITEE_TOKEN}" \
  | sed -n 's/.*"commit":{[^}]*"sha":"\([0-9a-f]*\)".*/\1/p' | head -1)"
[ -n "$ref_sha" ] || die "cannot resolve ${GITEE_REPO}/${REF}; create an initial commit first"

echo "Ensuring Gitee tag ${TAG} at ${ref_sha} ..."
resp="$(curl -sS -w $'\n%{http_code}' -X POST "${API}/tags" \
  -d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" -d "refs=${ref_sha}" \
  -d "message=python-build-standalone ${TAG_VERSION} mirror")"
code="$(printf '%s' "$resp" | tail -n1)"
body="$(printf '%s' "$resp" | sed '$d')"
case "$code" in
  200|201) echo "  [ok] tag created" ;;
  *) printf '%s' "$body" | grep -qiE 'already exists|已存在' || die "Gitee create tag failed (HTTP ${code}): ${body}" ;;
esac

# Never create an orphan release: the Gitee release page requires a real tag.
tags="$(curl -sS "${API}/tags?per_page=100&access_token=${GITEE_TOKEN}")"
printf '%s' "$tags" | grep -q "\"name\":\"${TAG}\"" \
  || die "Gitee tag ${TAG} is missing after creation; refusing to create an orphan release"

json_id() {
  grep -oE '"id"[[:space:]]*:[[:space:]]*[0-9]+' | head -1 | grep -oE '[0-9]+$'
}
rid="$(curl -sS "${API}/releases/tags/${TAG}?access_token=${GITEE_TOKEN}" | json_id || true)"
if [ -z "$rid" ]; then
  echo "Creating Gitee release ${TAG} ..."
  resp="$(curl -sS -w $'\n%{http_code}' -X POST "${API}/releases" \
    -d "access_token=${GITEE_TOKEN}" -d "tag_name=${TAG}" \
    -d "name=python-build-standalone ${TAG_VERSION} (mirror)" -d "target_commitish=${REF}" \
    --data-urlencode "body=python-build-standalone ${TAG_VERSION} assets mirrored for flashcli. Upstream: https://github.com/astral-sh/python-build-standalone/releases/tag/${TAG_VERSION}.")"
  code="$(printf '%s' "$resp" | tail -n1)"
  body="$(printf '%s' "$resp" | sed '$d')"
  rid="$(printf '%s' "$body" | json_id)"
  [ -n "$rid" ] || die "Gitee create release failed (HTTP ${code}): ${body}"
fi

# The manifest always reflects the current naming/checksums, so replace the
# attachment instead of skipping it when it already exists.
manifest_id="$(curl -sS "${API}/releases/${rid}/attach_files?access_token=${GITEE_TOKEN}" \
  | python3 -c 'import json,sys
for a in json.load(sys.stdin):
    if a.get("name") == "python-standalone.json":
        print(a["id"])' 2>/dev/null | head -1)"
if [ -n "$manifest_id" ]; then
  curl -sS -o /dev/null -w '' -X DELETE \
    "${API}/releases/${rid}/attach_files/${manifest_id}?access_token=${GITEE_TOKEN}" \
    || die "cannot replace the existing python-standalone.json attachment"
  echo "  [i] replaced gitee python-standalone.json"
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

# Gitee stores `+` as a space in attachment names, so upload `+`-free copies
# (see the manifest above). Hardlink to avoid duplicating ~300 MiB.
STAGE="$OUT/upload"
rm -rf "$STAGE"
mkdir -p "$STAGE"
for f in "$OUT"/cpython-*install_only_stripped.tar.gz; do
  name="$(basename "$f")"
  gitee_name="${name//+/-}"
  ln "$f" "$STAGE/$gitee_name" 2>/dev/null || cp "$f" "$STAGE/$gitee_name"
done
cp "$OUT/SHA256SUMS" "$OUT/python-standalone.json" "$STAGE/"
for f in "$STAGE"/*; do
  upload_one "$f"
done

echo
echo "[ok] python-build-standalone ${TAG_VERSION} mirrored to ${BASE}"
