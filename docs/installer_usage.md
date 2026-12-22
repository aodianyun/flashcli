# Installer usage

<p align="right"><strong>English</strong> · <a href="installer_usage.zh-CN.md">简体中文</a></p>

This page describes the user-facing installation scenarios for the shared
runtime, the desktop UI, and host-embedded packages.

## 1. Windows desktop

Two independent Windows installers are published:

| Installer | Runtime | Privileges |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` (default) | Native Windows runtime; no WSL dependency | Current user; no administrator required for the default `%LOCALAPPDATA%\Programs\flashcli-server` location |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL2 (`flashserver_ubuntu` distro, systemd) | Administrator (enables/prepares WSL2) |

Both install the desktop client, shared runtime, and control Agent. The native
installer runs `flashcli`/`flashserver` directly as Windows processes, loads
Windows Python bundles (`.pyd`), and registers a hidden `wscript.exe` wrapper in
the current user's `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` logon
entry. A scheduled `ONLOGON` task would require admin rights; the per-user Run
entry starts after the user logs on without elevation. `flashserver` autostart
is an independent setting, and the Agent starts it after logon only when that
setting is enabled. The native installer never probes, invokes, or requires
WSL. The desktop hides WSL-specific settings in native mode.

The two flavors use separate installer identities and cannot coexist. When one
flavor is already installed, the other installer offers to uninstall it first
and optionally delete its old data. The `flashserver-setup` CLI applies the same
install/repair guard when invoked directly. The other flavor's uninstaller is run at
its own privilege level: the native uninstaller stays unelevated when started
from the elevated WSL installer, and the WSL uninstaller is elevated when
started from the native installer. Uninstall always removes the runtime
binaries/config, Agent state and logon entry; model caches, CLI, remaining
client settings, WSL ownership/recovery state, and logs are kept unless the
corresponding cleanup option is selected. A silent uninstall keeps those user
data items. The native installer honors a user-chosen installation directory.

Silent:

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
flashcli-desktop-setup-windows-wsl-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

There is no UI-less Windows installer. Host applications that need only the
runtime use the `flashserver-embed-windows-amd64.zip` package (§3); its payload
contains both native Windows and Linux (WSL) binaries.

## 2. Linux desktop

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# or download and install the latest release:
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

The package installs the desktop client and ensures the shared runtime. Open
**flashcli Desktop** from the application menu after installation.

There is no UI-less `.deb`. Host applications use the
`flashserver-embed-linux-<arch>.tar.gz` package (§3).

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

Read the control endpoint, then use the Agent API:

```text
/run/flashcli/control.json                    Linux (0640, group flashcli)
%LOCALAPPDATA%\flashcli-desktop\agent\control.json   Windows
```

The endpoint file contains a bearer token; keep it group-readable rather than
world-readable. Group membership applies to new sessions.

The optional `ui/` directory is a client component. It does not install a
second runtime.

## 4. Control API

```text
GET  /health                        (unauthenticated liveness)
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

Use the token from the control endpoint file. The endpoint binds loopback only.
On Windows+WSL `POST /v1/runtime/stop` also accepts `{"close_wsl":true}` to
terminate the WSL distribution after the service is confirmed stopped; the
native Windows backend ignores it and never calls WSL.

## 5. Upgrade and uninstall

- Update the runtime by installing the new release package/installer; runtime
  data is preserved.
- Repair in place: `flashserver-setup repair` from the packaged payload
  (`--bin-dir`).
- The CLI self-updates with `flashcli upgrade`. `flashserver-setup` has no
  `upgrade`/`upgrade-agent` commands and the Agent has no upgrade endpoint.
- Linux: `apt remove` keeps models; `apt purge` deletes the configuration and
  `/var/lib/flashserver` (models and weights). Use `remove` to keep the shared
  cache; manual installs use `flashserver-setup --uninstall --purge-models` to
  delete data explicitly.
- Windows: the uninstaller offers model cache, CLI, and settings cleanup; the
  WSL flavor additionally offers distro cleanup. The native flavor removes its
  `HKCU\...\Run` logon entry, Agent state, config, and local autostart marker
  while preserving setup/Agent logs and WSL ownership/recovery state. Keep the
  shared models when other applications may still use them.

## 6. Ready semantics

An installer reports ready only when the runtime is installed, the service is
running, and `/health` succeeds. Model bundles and weights are downloaded on
first use, so they are not part of installer readiness.
