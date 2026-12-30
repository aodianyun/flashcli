# Installer usage

**English** · [简体中文](installer_usage.zh-CN.md)

This page describes the user-facing installation scenarios for the shared runtime, the desktop UI, and host-embedded packages.

## 1. Windows desktop

Two independent Windows installers are published:

| Installer | Runtime | Privileges |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` (default) | Native Windows runtime; no WSL dependency | Current user; no administrator required for the default `%LOCALAPPDATA%\Programs\flashcli-server` location |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL2 (`flashserver_ubuntu` distro, systemd) | Administrator (enables/prepares WSL2) |

Both install the desktop client, shared runtime, and control Agent. They do not ship a `flashcli` command-line program: `flashserver` starts model children through its internal `flashserver modelserve` entry. The native installer runs `flashserver` directly as a Windows process, loads Windows Python bundles (`.pyd`), and registers a hidden `wscript.exe` wrapper in the current user's `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` logon entry. A scheduled `ONLOGON` task would require admin rights; the per-user Run entry starts after the user logs on without elevation. `flashserver` autostart is an independent setting, and the Agent starts it after logon only when that setting is enabled. The native installer never probes, invokes, or requires WSL. The desktop hides WSL-specific settings in native mode.

The two flavors use separate installer identities and cannot coexist. When one flavor is already installed, the other installer offers to uninstall it first and optionally delete its old data. The `flashserver-setup` CLI applies the same install/repair guard when invoked directly. The other flavor's uninstaller is run at its own privilege level: the native uninstaller stays unelevated when started from the elevated WSL installer, and the WSL uninstaller is elevated when started from the native installer. Uninstall always removes the runtime binaries/config, Agent state and logon entry; model caches, remaining client settings, WSL ownership/recovery state, and logs are kept unless the corresponding cleanup option is selected. A silent uninstall keeps those user data items. The native installer honors a user-chosen installation directory. When the Windows+WSL installer detects an Intel GPU on Windows, it provisions and verifies the Intel GPU compute and SYCL runtime inside the FlashServer-owned WSL distribution (requires network and a current Windows Intel graphics driver/WSL; never modifies a user's own WSL distribution).

Silent:

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
flashcli-desktop-setup-windows-wsl-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

There is no UI-less Windows installer. The fresh native runtime keeps its data in the program directory (`%LOCALAPPDATA%\Programs\flashcli-server`); upgrades from older native builds inherit the previous home (usually `%USERPROFILE%\.flashcli`) without migrating or deleting it. Host applications that need only the runtime use the `flashserver-embed-windows-amd64.zip` package (§3); its payload contains both native Windows and Linux (WSL) binaries.

## 2. Linux desktop

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# or download and install the latest release:
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

The package installs the desktop client and ensures the shared runtime under `/usr/bin`, `/usr/lib/flashserver`, and `/var/lib/flashserver/.flashcli` (service account `flashserver`). It does not install or expose a `flashcli` command; model children use `flashserver modelserve`. Open **flashcli Desktop** from the application menu after installation.

There is no UI-less `.deb`. Host applications use the `flashserver-embed-linux-<arch>.tar.gz` package (§3).

## 3. Host application embedding

Unpack the platform embed package and run its setup once:

```bash
sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent \
  --agent-control-file-mode 0640 --agent-control-file-group flashcli
```

```powershell
# Native Windows (default; no WSL)
.\flashserver-setup.exe --backend native --bin-dir .\payload --agent
# Windows + WSL flavor
.\flashserver-setup.exe --backend wsl --bin-dir .\payload --agent
```

The payload contains no `flashcli` binary. Read the control endpoint, then use the Agent API:

```text
/run/flashcli/control.json                    Linux (0640, group flashcli)
%LOCALAPPDATA%\flashcli-desktop\agent\control.json   Windows
```

The endpoint file contains a bearer token; keep it group-readable rather than world-readable. Group membership applies to new sessions.

The optional `ui/` directory is a client component. It does not install a second runtime.

## 4. Control API

```text
GET  /health                        (unauthenticated liveness)
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
GET  /v1/runtime/refresh-device-id   (preview: {"changed":bool}, read-only)
POST /v1/runtime/refresh-device-id   (apply derived id; skips everything when unchanged)
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

Use the token from the control endpoint file. The endpoint binds loopback only. `GET /v1/runtime/refresh-device-id` previews whether the id derived from the current environment differs from the stored id without changing state; `POST /v1/runtime/refresh-device-id` applies it through the platform setup binary. When the derived id matches, apply skips store/unit writes, alias-cache removal, and the runtime restart; when it differs, it restarts only the runtime (Windows+WSL rewrites the unit env and restarts `flashserver.service`, not the WSL distro). The desktop previews first, shows the confirmation notes only when the id would change, and calls apply after the user confirms. The former `/v1/runtime/reset-device-id` path has been removed and returns `404`. On Windows+WSL `POST /v1/runtime/stop` also accepts `{"close_wsl":true}` to terminate the WSL distribution after the service is confirmed stopped; the native Windows backend ignores it and never calls WSL.

## 5. Upgrade and uninstall

- Update the runtime by installing the new release package/installer; fresh Windows installs keep data in `%LOCALAPPDATA%\Programs\flashcli-server`, and upgrades from older native builds inherit the previous home (usually `%USERPROFILE%\.flashcli`) without moving it. Linux data stays under `/var/lib/flashserver/.flashcli`. Windows+WSL install/repair/upgrade reruns the idempotent Intel GPU guest runtime check/provisioning when an Intel GPU is present.
- Repair in place: `flashserver-setup repair` from the packaged payload (`--bin-dir`).
- Device identity is persistent across upgrades/repairs: `%LOCALAPPDATA%\flashcli-desktop\device-id` on Windows (shared with Windows-managed WSL injection) and `$FLASHCLI_HOME/flashserver/device-id` on Linux. Hardware/driver/runtime changes do not rotate it. Refresh explicitly with `flashserver-setup refresh-device-id --yes` (`--preview` computes the derived candidate without changes): when the current environment derives the stored id, refresh skips with no mutation or restart; when it differs, refresh updates the store/unit (Windows+WSL rewrites only the unit env and restarts `flashserver.service`; no WSL distro restart) and creates a new FlashHub device identity, making old model caches stale until re-preloaded/resynced. Model/data purge removes the store; non-purge uninstall keeps it.
- The standalone CLI self-updates with `flashcli upgrade`, which also replaces the bundled `flashcli_bundle` wheel in its own installation directory. `flashserver-setup` has no `upgrade`/`upgrade-agent` commands and the Agent has no upgrade endpoint.
- Linux: `apt remove` keeps models; `apt purge` deletes the configuration and `/var/lib/flashserver` (models and weights). Use `remove` to keep the shared cache; manual installs use `flashserver-setup --uninstall --purge-models` to delete data explicitly.
- Windows: the uninstaller offers model cache and settings cleanup; the WSL flavor additionally offers distro cleanup. The installer-managed runtime no longer contains a CLI. The native flavor removes its `HKCU\...\Run` logon entry, Agent state, config, and local autostart marker while preserving setup/Agent logs and WSL ownership/recovery state. Keep the shared models when other applications may still use them.

## 6. Standalone CLI (Windows and Linux)

The only user-facing `flashcli` product is installed from one URL:

```powershell
irm https://cli.flashhub.top/flashcli/install | iex
```

```sh
curl -fsSL https://cli.flashhub.top/flashcli/install | sh
```

For networks where GitHub is slow, use mirror mode. Linux accepts `--mirror` (or `FLASHCLI_USE_MIRROR=1`), and Windows `install.ps1` accepts `-Mirror` / `-Gitee` or `FLASHCLI_USE_MIRROR=1`/`true`/`yes`/`on`; `-Github` overrides the environment. Mirror mode downloads from Gitee, writes `mirror.env`, and enables the domestic pip/HF/Git mirrors for later bundle preparation.

```powershell
$env:FLASHCLI_USE_MIRROR='1'; irm https://cli.flashhub.top/flashcli/install | iex
```

```sh
curl -fsSL https://cli.flashhub.top/flashcli/install | sh -s -- --mirror
```

It is independent of flashserver/desktop: one root directory contains `bin/`(binary, bundle wheel, install marker) and its data, with optional `-InstallDir`/`-HomeDir` (Windows) or `--dir`/`--home` (Linux). The default Windows root is `%LOCALAPPDATA%\flashcli`; Linux is `~/.flashcli`. Only the standalone CLI is added to PATH. `flashcli uninstall` removes the program and keeps model data; `flashcli purge` removes both program and data. Both ask for an explicit `y` confirmation by default; non-interactive scripts must pass `-y`/`--yes`. The Linux standalone installer/compat code never deletes a legacy `/usr/bin/flashcli` left by an old desktop package. Releases without a `flashcli_bundle` wheel fall back to the previous `install.env` git source; a corrupted or missing listed wheel fails closed.

The Windows native and Linux desktop packages follow the Linux flashserver layout for WSL too (programs in `/usr/bin`, support files in `/usr/lib/flashserver`, fresh data in `/var/lib/flashserver/.flashcli`, running as root; older WSL installs inherit their old home).

## 7. Ready semantics

An installer reports ready only when the runtime is installed, the service is running, and `/health` succeeds. Model bundles and weights are downloaded on first use, so they are not part of installer readiness.
