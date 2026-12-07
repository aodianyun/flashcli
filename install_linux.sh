#!/bin/sh
# Install the flashcli Linux desktop package.
#
#   curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
#     | sudo sh
#
# Options:
#   --desktop               install flashcli-desktop-linux-<arch>.deb (default)
#   --version V             release tag without the leading v
#   --base URL              asset base URL (wins over --version; default: latest GitHub release)
#   --package FILE          install a local .deb instead of downloading
#   --print-url             print the resolved package URL and exit (no install)
#
# Headless runtimes are shipped as the flashserver-embed packages for
# third-party hosts; this script only installs the desktop application.
set -eu

VERSION=""
BASE="${FLASHCLI_RELEASE_BASE:-https://github.com/aodianyun/flashcli/releases/latest/download}"
BASE_EXPLICIT=""
[ -n "${FLASHCLI_RELEASE_BASE:-}" ] && BASE_EXPLICIT=1
PACKAGE=""
PRINT_URL=""

while [ $# -gt 0 ]; do
  case "$1" in
    --desktop|--ui) shift ;;
    --headless)
      echo "error: --headless was removed; use the flashserver-embed-linux-<arch>.tar.gz package" >&2
      exit 2
      ;;
    --version) VERSION="$2"; shift 2 ;;
    --base) BASE="$2"; BASE_EXPLICIT=1; shift 2 ;;
    --package) PACKAGE="$2"; shift 2 ;;
    --print-url) PRINT_URL=1; shift ;;
    -h|--help)
      sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
done

if [ -n "$VERSION" ] && [ -z "$BASE_EXPLICIT" ]; then
  BASE="https://github.com/aodianyun/flashcli/releases/download/v${VERSION}"
fi

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

NAME="flashcli-desktop-linux-${ARCH}.deb"
if [ -n "$PRINT_URL" ]; then
  echo "$BASE/$NAME"
  exit 0
fi

if [ "$(id -u)" != "0" ]; then
  echo "error: run as root (for example: sudo sh install_linux.sh)" >&2
  exit 1
fi

if ! command -v apt-get >/dev/null 2>&1; then
  echo "error: this script supports Debian/Ubuntu (apt-get) only" >&2
  exit 1
fi

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

if [ -z "$PACKAGE" ]; then
  PACKAGE="$work/$NAME"
  echo "Downloading $BASE/$NAME"
  curl -fsSL "$BASE/$NAME" -o "$PACKAGE"
  curl -fsSL "$BASE/sha256sums.txt" -o "$work/sha256sums.txt"
  ( cd "$work" && awk -v a="$NAME" '$2==a || $2=="*"a {print}' sha256sums.txt >"$NAME.sha256" )
  if command -v sha256sum >/dev/null 2>&1; then
    ( cd "$work" && sha256sum -c "$NAME.sha256" )
  else
    ( cd "$work" && shasum -a 256 -c "$NAME.sha256" )
  fi
fi

echo "Installing $PACKAGE"
apt-get install -y "$PACKAGE"
echo "Installed flashcli Desktop. Open it from the application menu."
