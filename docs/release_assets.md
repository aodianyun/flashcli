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
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | Desktop UI + shared runtime (cross-built) |

The Windows UI and headless installers are mutually exclusive and the installer
blocks the other variant. The Linux UI and headless packages are mutually
exclusive through package Conflicts. Both variants use the same runtime state
and service names. The arm64 UI package is cross-built from the amd64 host.

## 2. Host-embed packages

| Asset | Platform | Contents |
|---|---|---|
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | setup, payload, bundle source, optional UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | setup, payload, bundle source, optional UI |
| `flashserver-embed-windows-amd64.zip` | Windows | setup, Linux payload, Windows agent, bundle source, optional UI |

A host installer runs the bundled `flashserver-setup` once, then uses the
`flashserver-agent` control API. The optional UI is a client component and does
not install a second runtime.

## 3. Control binaries

| Asset | Platform | Purpose |
|---|---|---|
| `flashserver-agent-linux-amd64` | Linux | Local control plane |
| `flashserver-agent-windows-amd64.exe` | Windows | Windows control plane |
| `flashserver-setup-linux-amd64` | Linux | One-shot installer |
| `flashserver-setup-windows-amd64.exe` | Windows | One-shot installer |

## 4. Build

```bash
# Linux (headless + UI + embed), built on Ubuntu 22.04
bash scripts/build_go.sh
bash scripts/build_linux_package.sh --all

# Linux arm64 UI + headless + embed (cross-built from an amd64 host)
bash scripts/build_linux_package.sh --all --arch arm64

# Windows (UI)
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1

# Windows (headless)
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1 -ServerOnly
```

Linux UI builds must use the Ubuntu 22.04 baseline. Windows installers bundle
the amd64 Linux payload and the Windows agent.

## 5. Evidence and upload

- Linux amd64: `dist/linux-package.json` from `tests/release/linux_package.sh`.
- Linux arm64: `dist/linux-package-arm64.json` from
  `tests/release/linux_package.sh --all --arch arm64`.
- Windows UI: `dist/windows-package.json` (includes the embed zip hash).
- Windows headless: `dist/windows-server-package.json`.

`release_go.sh` accepts the assets and rejects missing/stale evidence on upload:

```bash
FLASHCLI_LINUX_EVIDENCE=dist/linux-package.json:dist/linux-package-arm64.json \
bash scripts/release_go.sh --upload \
  --linux-package dist/linux/flashserver-linux-amd64.deb \
  --linux-package dist/linux/flashcli-desktop-linux-amd64.deb \
  --linux-package dist/linux/flashserver-linux-arm64.deb \
  --linux-package dist/linux/flashserver-embed-linux-amd64.tar.gz \
  --linux-package dist/linux/flashserver-embed-linux-arm64.tar.gz \
  --windows-installer dist/windows/flashcli-desktop-setup-windows-amd64.exe \
  --windows-server-installer dist/windows-server/flashcli-server-setup-windows-amd64.exe \
  --windows-embed dist/windows-embed/flashserver-embed-windows-amd64.zip
```

## 6. Verification

- Verify the SHA256 of every asset against `sha256sums.txt`.
- Install both variants on clean machines and confirm `/health` and the control
  endpoint.
- Confirm a host-embed package can reuse an existing shared runtime.
- Confirm the UI and headless variants cannot run two services side by side.
