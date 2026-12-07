# flashcli next

**A smaller release surface**: one desktop installer per platform, host-embed
packages for integrators, and runtime updates through the installer.

## Features

- **Release assets**: publish only the CLI binaries, the Linux desktop `.deb`
  packages, the Windows desktop installer, the `flashserver-embed-*` packages,
  and `sha256sums.txt`. Runtime binaries now travel inside the packages.
- **Packaging**: Linux builds produce the desktop `.deb` and embed package;
  Windows builds produce the desktop installer and embed zip. The redundant
  portable tarball and headless installers are gone.

## Fixes

- **Runtime updates**: `flashserver-setup upgrade`/`upgrade-agent` and the Agent
  `POST /v1/runtime/upgrade` endpoint were removed because runtime binaries are
  no longer published standalone. Install the new package/installer; only
  `flashcli upgrade` self-updates the CLI.
- **Installer payload**: setup no longer downloads runtime assets from a release,
  so a missing `--bin-dir` payload fails with an actionable error instead of a
  partial install.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.1.0.20261204...dev
