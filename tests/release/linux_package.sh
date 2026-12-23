#!/usr/bin/env bash
# Linux package acceptance: build and inspect the desktop/embed artifacts.
#
#   bash tests/release/linux_package.sh --all
#   bash tests/release/linux_package.sh --all --no-build
#   sudo bash tests/release/linux_package.sh --all --install-smoke
#
# The release profile passes --install-smoke for the native-arch package target.
# That installs the desktop package, checks both systemd units, the runtime and
# Agent /health endpoints, and the 0640 root:flashcli control file, then marks
# the evidence install-smoke verified. A cross-arch package (arm64 on amd64)
# cannot install-smoke locally; its release target passes --no-install-smoke
# explicitly.
# The legacy FLASHCLI_LINUX_INSTALL_SMOKE=1 environment variable still selects
# smoke when no flag is given.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
MODE="ui"
BUILD=1
TARGET_ARCH=""
SMOKE="${FLASHCLI_LINUX_INSTALL_SMOKE:-0}"
while [ $# -gt 0 ]; do
  case "$1" in
    --ui|--all) MODE="ui"; shift ;;
    --headless) echo "error: --headless was removed; Linux ships the desktop .deb and the host-embed package" >&2; exit 2 ;;
    --no-build) BUILD=0; shift ;;
    --install-smoke) SMOKE=1; shift ;;
    --no-install-smoke) SMOKE=0; shift ;;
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
TMP_PATHS=()
PROBE_DIR=""
SMOKE_INSTALLED=0
cleanup_failed=0
cleanup_smoke() {
  set +e
  if [ -n "$PROBE_DIR" ]; then
    rm -rf "$PROBE_DIR"
    PROBE_DIR=""
  fi
  if [ "$SMOKE_INSTALLED" = "1" ]; then
    systemctl stop flashserver-agent flashserver >/dev/null 2>&1 || true
    dpkg --purge flashcli-desktop flashserver >/dev/null 2>&1 || true
    rm -rf /etc/flashserver /var/lib/flashserver /run/flashcli
    systemctl daemon-reload >/dev/null 2>&1 || true
    if id -u flashserver >/dev/null 2>&1; then
      userdel -r flashserver >/dev/null 2>&1 || true
    fi
    if getent group flashcli >/dev/null 2>&1; then
      groupdel flashcli >/dev/null 2>&1 || true
    fi
    if dpkg -s flashcli-desktop >/dev/null 2>&1 || dpkg -s flashserver >/dev/null 2>&1; then
      echo "cleanup failed: flashcli package still installed" >&2
      cleanup_failed=1
    fi
    if [ -e /etc/flashserver ] || [ -e /run/flashcli/control.json ]; then
      echo "cleanup failed: flashcli runtime state still present" >&2
      cleanup_failed=1
    fi
    if [ "${CLEAN_APT_DEPS:-0}" = "1" ]; then
      apt-get purge -y xdg-utils fonts-noto-cjk acl >/dev/null 2>&1 || true
    fi
    SMOKE_INSTALLED=0
  fi
  set -e
}
cleanup() {
  local rc=$?
  set +e
  cleanup_smoke
  for path in "${TMP_PATHS[@]:-}"; do
    [ -n "$path" ] && rm -rf "$path"
  done
  if [ "$rc" -eq 0 ] && [ "$cleanup_failed" != "0" ]; then
    rc=1
  fi
  exit "$rc"
}
trap cleanup EXIT
if [ "$BUILD" = "1" ]; then
  args=("--$MODE")
  [ -n "$TARGET_ARCH" ] && args+=("--arch" "$deb_arch")
  bash "$ROOT/scripts/build_linux_package.sh" "${args[@]}"
fi

ui_deb="$out/flashcli-desktop-linux-${deb_arch}.deb"
embed_tar="$out/flashserver-embed-linux-${deb_arch}.tar.gz"

check_deb() {
  local deb="$1" pkg="$2"
  [ -f "$deb" ] || { echo "missing $deb" >&2; exit 1; }
  local got_pkg got_arch got_depends got_version got_conflicts
  got_pkg="$(dpkg-deb -f "$deb" Package)"
  got_arch="$(dpkg-deb -f "$deb" Architecture)"
  got_depends="$(dpkg-deb -f "$deb" Depends)"
  got_version="$(dpkg-deb -f "$deb" Version)"
  got_conflicts="$(dpkg-deb -f "$deb" Conflicts)"
  [ "$got_pkg" = "$pkg" ] || { echo "$deb package=$got_pkg" >&2; exit 1; }
  [ "$got_arch" = "$deb_arch" ] || { echo "$deb arch=$got_arch" >&2; exit 1; }
  # --no-build reuses existing packages; never record a stale build as evidence
  # for the current release.
  [ "$got_version" = "$version" ] || { echo "$deb version=$got_version, expected $version (rebuild it)" >&2; exit 1; }
  [ -n "$got_depends" ] || { echo "$deb has no Depends" >&2; exit 1; }
  # A legacy headless package must be replaced, not left running alongside.
  echo "$got_conflicts" | grep -q 'flashserver' || { echo "$deb does not conflict with flashserver" >&2; exit 1; }
  local list
  list="$(mktemp)"
  TMP_PATHS+=("$list")
  dpkg-deb -c "$deb" >"$list"
  # Packages must ship the prebuilt wheel; a source tree would be built in place
  # under root-owned /usr/local/share and fail for the flashserver user.
  grep -q '/usr/lib/flashserver/flashcli_bundle-.*\.whl$' "$list" || { echo "$deb missing flashcli-bundle wheel" >&2; exit 1; }
  if grep -q '/usr/lib/flashserver/flashcli-bundle/' "$list"; then
    echo "$deb must not ship the flashcli-bundle source tree" >&2
    exit 1
  fi
  grep -q '/usr/bin/flashcli-desktop' "$list" || { echo "$deb missing UI binary" >&2; exit 1; }
  if grep -q '/usr/bin/flashcli$' "$list"; then
    echo "$deb must not ship a bundled flashcli CLI" >&2
    exit 1
  fi
  grep -q '/usr/share/applications/flashcli-desktop.desktop' "$list" || { echo "$deb missing desktop entry" >&2; exit 1; }
  echo "$got_depends" | grep -q 'libx11' || { echo "$deb missing libx11 dependency" >&2; exit 1; }
  for dep in systemd acl pkexec fonts-noto-cjk xdg-utils; do
    echo "$got_depends" | grep -q "$dep" || { echo "$deb missing $dep dependency" >&2; exit 1; }
  done
  if command -v desktop-file-validate >/dev/null 2>&1; then
    local tmp
    tmp="$(mktemp -d)"
    TMP_PATHS+=("$tmp")
    dpkg-deb --fsys-tarfile "$deb" | tar -x -C "$tmp" ./usr/share/applications/flashcli-desktop.desktop
    desktop-file-validate "$tmp/usr/share/applications/flashcli-desktop.desktop"
    rm -rf "$tmp"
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
  TMP_PATHS+=("$list")
  tar -tzf "$tar" >"$list"
  grep -q '/flashserver-setup$' "$list" || { echo "$tar missing setup" >&2; exit 1; }
  # The documented --bin-dir ./payload command must find setup in the payload
  # so the embed stays self-contained.
  grep -q '/payload/flashserver-setup$' "$list" || { echo "$tar missing payload setup" >&2; exit 1; }
  grep -q '/payload/flashserver-agent$' "$list" || { echo "$tar missing agent" >&2; exit 1; }
  if grep -q '/payload/flashcli$' "$list"; then
    echo "$tar must not ship a bundled flashcli CLI" >&2
    exit 1
  fi
  grep -q '/payload/flashcli_bundle-.*\.whl$' "$list" || { echo "$tar missing bundle wheel" >&2; exit 1; }
  grep -q '/ui/flashcli-desktop$' "$list" || { echo "$tar missing optional UI binary" >&2; exit 1; }
  grep -q '/install-ui.sh$' "$list" || { echo "$tar missing install-ui.sh" >&2; exit 1; }
  rm -f "$list"
  [ -f "$tar.sha256" ] || { echo "missing $tar.sha256" >&2; exit 1; }
  ( cd "$out" && sha256sum -c "$(basename "$tar").sha256" >/dev/null )
}

check_deb "$ui_deb" flashcli-desktop
check_embed "$embed_tar"

health_url() {
  local api_url=""
  if [ -f /etc/flashserver/api-url ]; then
    api_url="$(tr -d '[:space:]' </etc/flashserver/api-url)"
  fi
  [ -n "$api_url" ] || api_url="http://127.0.0.1:8790"
  printf '%s/health\n' "${api_url%/}"
}

api_url() {
  local url=""
  if [ -f /etc/flashserver/api-url ]; then
    url="$(tr -d '[:space:]' </etc/flashserver/api-url)"
  fi
  [ -n "$url" ] || url="http://127.0.0.1:8790"
  printf '%s\n' "${url%/}"
}

# access_readable prints true/false: can the daemon account read *path*?
access_readable() {
  local path="$1" base
  base="$(api_url)"
  curl --noproxy '*' -fsS -X POST -H 'Content-Type: application/json' \
    -d "{\"path\":\"$path\"}" "$base/api/v1/access/check" |
    python3 -c 'import json,sys; print(str(json.load(sys.stdin).get("readable", False)).lower())'
}

smoke=0
ui_smoke=0
host_override=0
if [ "$SMOKE" = "1" ] && [ "$deb_arch" != "$host_deb_arch" ]; then
  echo "install smoke requires the native architecture ($host_deb_arch); pass --no-install-smoke for a cross build" >&2
  exit 1
fi
# Package install smoke mutates the whole machine (.deb, systemd, users, config).
# It is only valid in a dedicated disposable Ubuntu 22.04 WSL test distro,
# disposable VM/snapshot, or a host explicitly marked disposable.
if [ "$SMOKE" = "1" ]; then
  disposable=0
  host_override=0
  case "${WSL_DISTRO_NAME:-}" in
    flashserver_test_*) disposable=1 ;;
    flashserver_ubuntu)
      if [ "${FLASHCLI_ALLOW_HOST_WSL:-0}" = "1" ]; then disposable=1; host_override=1; fi ;;
    *)
      if [ "${FLASHCLI_DISPOSABLE_HOST:-0}" = "1" ]; then
        disposable=1
      fi
      if [ "${FLASHCLI_ALLOW_HOST_WSL:-0}" = "1" ]; then
        disposable=1
        host_override=1
      fi ;;
  esac
  if [ "$disposable" != "1" ]; then
    echo "refusing Linux install smoke outside a disposable environment:" >&2
    echo "  current WSL_DISTRO_NAME='${WSL_DISTRO_NAME:-}'; use a dedicated flashserver_test_* distro," >&2
    echo "  a disposable VM/snapshot, or set FLASHCLI_DISPOSABLE_HOST=1 on a disposable host" >&2
    echo "  (FLASHCLI_ALLOW_HOST_WSL=1 is an explicit audited override, not clean release evidence)." >&2
    exit 1
  fi
  if [ "${FLASHCLI_ALLOW_HOST_WSL:-0}" = "1" ]; then
    echo "[warn] FLASHCLI_ALLOW_HOST_WSL=1: running install smoke in non-dedicated distro '${WSL_DISTRO_NAME:-}'" >&2
  fi
fi
if [ "$SMOKE" = "1" ]; then
  [ "$(id -u)" = "0" ] || { echo "install smoke requires root" >&2; exit 1; }
  # A previous run leaves the package installed; clear it first so this run
  # proves a clean install. A legacy headless package is replaced by Conflicts.
  dpkg -r flashcli-desktop >/dev/null 2>&1 || true
  dpkg -r flashserver >/dev/null 2>&1 || true
  # The package declares desktop-integration dependencies. A minimal WSL/container
  # image may not have them; install them so the release gate does not depend on
  # a pre-provisioned host.
  installed_deps=0
  if ! dpkg -s xdg-utils fonts-noto-cjk acl >/dev/null 2>&1; then
    apt-get update -qq
    apt-get install -y --no-install-recommends xdg-utils fonts-noto-cjk acl
    installed_deps=1
  fi
  if [ "$installed_deps" = "1" ]; then
    # Track that cleanup should remove smoke-only packages; keep it in TMP_PATHS
    # as a marker handled after the package purge below.
    CLEAN_APT_DEPS=1
  else
    CLEAN_APT_DEPS=0
  fi
  SMOKE_INSTALLED=1
  dpkg -i "$ui_deb"
  flashcli-desktop --version
  systemctl is-active flashserver || { echo "flashserver not active after install" >&2; exit 1; }
  systemctl is-active flashserver-agent || { echo "flashserver-agent not active after install" >&2; exit 1; }
  control=/run/flashcli/control.json
  [ -f "$control" ] || { echo "missing agent control file: $control" >&2; exit 1; }
  [ "$(stat -c '%a' "$control")" = "640" ] || { echo "agent control mode is not 0640: $(stat -c '%a' "$control")" >&2; exit 1; }
  [ "$(stat -c '%G' "$control")" = "flashcli" ] || { echo "agent control group is not flashcli: $(stat -c '%G' "$control")" >&2; exit 1; }
  agent_health="$(python3 -c 'import json; print(json.load(open("/run/flashcli/control.json"))["control_url"] + "/health")')"
  curl --noproxy '*' -fsS "$agent_health" >/dev/null
  curl --noproxy '*' -fsS "$(health_url)" >/dev/null
  # Data access: the desktop grants the service account ACL read access as the
  # signed-in user; the service must not read an ungranted 0600 file.
  probe="$(mktemp -d /var/tmp/flashcli-access-XXXXXX)"
  PROBE_DIR="$probe"
  printf 'probe\n' >"$probe/secret"
  chmod 600 "$probe/secret"
  if setpriv --reuid=flashserver --regid=flashserver --init-groups test -r "$probe/secret"; then
    echo "flashserver can read an ungranted 0600 file" >&2
    exit 1
  fi
  [ "$(access_readable "$probe/secret")" = "false" ] \
    || { echo "access check reports an ungranted file as readable" >&2; exit 1; }
  setfacl -R -m u:flashserver:rX "$probe"
  setfacl -R -d -m u:flashserver:rX "$probe"
  setpriv --reuid=flashserver --regid=flashserver --init-groups test -r "$probe/secret" \
    || { echo "flashserver cannot read the granted file" >&2; exit 1; }
  [ "$(access_readable "$probe/secret")" = "true" ] \
    || { echo "access check does not report the granted file as readable" >&2; exit 1; }
  setfacl -R -x u:flashserver "$probe"
  setfacl -R -d -x u:flashserver "$probe"
  if setpriv --reuid=flashserver --regid=flashserver --init-groups test -r "$probe/secret"; then
    echo "flashserver can still read after revoke" >&2
    exit 1
  fi
  [ "$(access_readable "$probe/secret")" = "false" ] \
    || { echo "access check still reports the revoked file as readable" >&2; exit 1; }
  rm -rf "$probe"
  PROBE_DIR=""
  ui_smoke=1
  smoke=1
  # Tear down the disposable smoke install before writing evidence; a cleanup
  # failure fails this step instead of producing a clean-looking record.
  cleanup_smoke
  if [ "$cleanup_failed" != "0" ]; then
    echo "install smoke cleanup failed" >&2
    exit 1
  fi
fi

python3 - "$version" "$deb_arch" "$out" "$ui_deb" "$embed_tar" "$smoke" "$ui_smoke" "$host_override" <<'PY'
import hashlib, json, os, sys
version, arch_deb, out, ui, embed, smoke, ui_smoke, host_override = sys.argv[1:]
packages = []
for kind, path in (("ui", ui), ("embed", embed)):
    if not os.path.isfile(path):
        continue
    packages.append({
        "kind": kind,
        "name": os.path.basename(path),
        "sha256": hashlib.sha256(open(path, "rb").read()).hexdigest(),
        "install_smoke": bool(int(smoke) and kind == "ui" and int(ui_smoke)),
    })
record = {
    "version": version,
    "arch": arch_deb,
    "packages": packages,
    "cleanup_ok": True,
    "host_install_override": bool(int(host_override)),
}
name = "linux-package.json" if arch_deb == "amd64" else f"linux-package-{arch_deb}.json"
target = os.path.join(os.path.dirname(out), name)
with open(target, "w", encoding="utf-8") as fh:
    json.dump(record, fh, indent=2)
    fh.write("\n")
print(json.dumps(record, indent=2))
PY
