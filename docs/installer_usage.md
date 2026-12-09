# Installer usage

<p align="right"><strong>English</strong> · <a href="installer_usage.zh-CN.md">简体中文</a></p>

This page describes the user-facing installation scenarios for the shared
runtime, the desktop UI, and host-embedded packages.

## 1. Windows desktop

```powershell
flashcli-desktop-setup-windows-amd64.exe
```

The wizard enables WSL2 when needed, installs the shared runtime and control
agent, installs the desktop client, and launches it after a successful health
check. If Windows must restart, finish the restart and run the installer again.

Silent:

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

There is no UI-less Windows installer. Host applications that need only the
runtime use the `flashserver-embed-windows-amd64.zip` package (§3).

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
On Windows `POST /v1/runtime/stop` also accepts `{"close_wsl":true}` to terminate
the WSL distribution after the service is confirmed stopped.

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
- Windows: the uninstaller offers model cache, CLI, settings, and WSL distro
  cleanup. Keep the shared models when other applications may still use them.

## 6. Ready semantics

An installer reports ready only when the runtime is installed, the service is
running, and `/health` succeeds. Model bundles and weights are downloaded on
first use, so they are not part of installer readiness.
