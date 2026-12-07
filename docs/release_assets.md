# Release assets

<p align="right"><strong>English</strong> · <a href="release_assets.zh-CN.md">简体中文</a></p>

This page lists the published installer and runtime assets. The release gate,
versioning, and publish rules remain authoritative in
[release_verification_standard.md](release_verification_standard.md).

## 1. End-user installers

| Asset | Platform | Contents |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows | Desktop UI + shared WSL runtime + control agent |
| `flashcli-server-setup-windows-amd64.exe` | Windows | Headless shared WSL runtime + control agent |
| `flashcli-desktop-linux-amd64.deb` | Linux amd64 | Desktop UI + shared runtime + control agent |
| `flashserver-linux-amd64.deb` | Linux amd64 | Headless shared runtime + control agent |
| `flashserver-linux-arm64.deb` | Linux arm64 | Headless shared runtime + control agent |
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | Desktop UI + shared runtime + control agent (cross-built) |
| `flashcli-desktop-linux-amd64.tar.gz` | Linux amd64 | Portable UI binary + launcher + icon |
| `flashcli-desktop-linux-arm64.tar.gz` | Linux arm64 | Portable UI binary + launcher + icon (cross-built) |

The Windows UI and headless installers are mutually exclusive and the installer
blocks the other variant. The Linux UI and headless packages are mutually
exclusive through package Conflicts. Both variants use the same runtime state
and service names. The arm64 UI package is cross-built from the amd64 host.

## 2. Host-embed packages

| Asset | Platform | Contents |
|---|---|---|
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | setup, payload, bundle wheel, optional UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | setup, payload, bundle wheel, optional UI |
| `flashserver-embed-windows-amd64.zip` | Windows | setup, Linux payload, Windows agent, bundle wheel, optional UI |

A host installer runs the bundled `flashserver-setup` once, then uses the
`flashserver-agent` control API. The optional UI is a client component and does
not install a second runtime.

## 3. Control binaries

| Asset | Platform | Purpose |
|---|---|---|
| `flashserver-agent-linux-amd64` | Linux amd64 | Local control plane |
| `flashserver-agent-linux-arm64` | Linux arm64 | Local control plane |
| `flashserver-agent-windows-amd64.exe` | Windows | Windows control plane |
| `flashserver-setup-linux-amd64` | Linux amd64 | One-shot installer |
| `flashserver-setup-linux-arm64` | Linux arm64 | One-shot installer |
| `flashserver-setup-windows-amd64.exe` | Windows | One-shot installer (standalone; bundled inside the Windows UI/headless installer when one is published) |

## 4. Build

```bash
# One complete release directory: Go + Linux amd64/arm64 + Windows
bash scripts/build_release.sh --all

# Partial builds (only when intentionally shipping a subset)
bash scripts/build_release.sh --linux
bash scripts/build_release.sh --windows
bash scripts/build_release.sh --go

# Assemble the outputs already built on each host
bash scripts/build_release.sh --collect-only
```

The default output is `dist/release/v<version>/` and contains every selected
asset plus `evidence/`, `release.json`, and a `sha256sums.txt` covering all
root-level assets. `--all` fails if a required platform asset is missing; use a
partial selector or `--allow-partial` only when that is intentional.

Before publishing a complete release, run the unified install smoke (Windows
first, then Linux). It builds the test packages, installs both variants, and
only then assembles `dist/release/v<version>/`; any failure stops before the
final directory is produced:

```powershell
powershell -ExecutionPolicy Bypass -File scripts/test_install_smoke.ps1
```

It self-elevates for the Windows Inno installer and uses WSL (an Ubuntu-22.04
build distro for the package baseline, `flashserver_test_ubuntu24` for the
isolated Linux install smoke). The build distro must exist; create/import it or
pass `-BuildDistro`. Use `-SkipWindows` or
`-SkipLinux` only for an explicit partial release. The unified `release` targets
already pass `--install-smoke` / `-InstallSmoke` for the native packages; this
wrapper additionally verifies both variants in one sequence.

Linux UI builds must use the Ubuntu 22.04 baseline; Windows installers must be
built on Windows (or via `powershell.exe` from WSL). Windows installers bundle
the amd64 Linux payload and the Windows agent. The low-level builders
(`build_go.sh`, `build_linux_package.sh`, `build_windows_package.ps1`) remain
available for debugging; `build_release.sh` runs the matching `tests/release/*`
scripts (including native install smoke) so the evidence in §5 is produced too.

## 5. Evidence and upload

- Linux amd64: `dist/linux-package.json` from `tests/release/linux_package.sh`.
- Linux arm64: `dist/linux-package-arm64.json` from
  `tests/release/linux_package.sh --all --arch arm64`.
- Windows UI: `dist/windows-package.json` (includes the embed zip hash).
- Windows headless: `dist/windows-server-package.json`.

`release_go.sh` accepts the assets and rejects missing, mismatched, or
smoke-less evidence on upload. The unified directory can be uploaded directly:

```bash
bash scripts/release_go.sh --upload --auto-assets \
  --stage dist/release/v<version>
```

Explicit `--linux-package` / `--windows-*` arguments remain supported for
debugging or a one-off upload.

## 6. Verification

- Verify the SHA256 of every asset against `sha256sums.txt`.
- Install both variants on clean machines and confirm `/health` and the control
  endpoint.
- Confirm a host-embed package can reuse an existing shared runtime.
- Confirm the UI and headless variants cannot run two services side by side.
