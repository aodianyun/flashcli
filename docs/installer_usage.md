# Installer usage

<p align="right"><strong>English</strong> · <a href="installer_usage.zh-CN.md">简体中文</a></p>

This page describes the user-facing installation scenarios for the shared
runtime, the desktop UI, and host-embedded packages.

## 1. Windows with UI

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

## 2. Windows without UI

```powershell
flashcli-server-setup-windows-amd64.exe
```

The wizard installs only the shared WSL runtime and control agent. It does not
install the desktop client. Control it through the Agent API or the WSL CLI:

```powershell
wsl -d flashserver_ubuntu -u root flashcli models
```

Silent:

```powershell
flashcli-server-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

## 3. Linux with UI

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# or download and install the latest release:
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

The package installs the desktop client and ensures the shared runtime. Open
**flashcli Desktop** from the application menu after installation.

## 4. Linux without UI

```bash
sudo apt install ./flashserver-linux-amd64.deb
# or:
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --headless
```

The package installs only the shared runtime and control agent:

```bash
systemctl status flashserver flashserver-agent
curl http://127.0.0.1:8790/health
```

The standalone installer remains available:

```bash
sudo ./flashserver-setup --backend native --agent
```

## 5. Host application embedding

Unpack the platform embed package and run its setup once:

```bash
sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent
```

```powershell
.\flashserver-setup.exe --backend wsl --bin-dir .\payload --agent
```

Read the control endpoint, then use the Agent API:

```text
/run/flashcli/control.json                    Linux
%LOCALAPPDATA%\flashcli-desktop\agent\control.json   Windows
```

The optional `ui/` directory is a client component. It does not install a
second runtime.

## 6. Control API

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
POST /v1/runtime/upgrade
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

Use the token from the control endpoint file. The endpoint binds loopback only.
An empty `version` upgrades to the latest release; set `allow_downgrade` only for
an intentional rollback.

## 7. Upgrade and uninstall

- Re-run the same installer/package to upgrade; runtime data is preserved.
- Unattended upgrade: `flashserver-setup upgrade --target-version <release>`
  (add `--allow-downgrade` only when intentionally rolling back).
- Repair without downloading: `flashserver-setup repair`.
- Update only the control agent: `flashserver-setup upgrade-agent`.
- A host can request the same runtime upgrade through
  `POST /v1/runtime/upgrade`; the Agent runs setup and reports progress.
- Linux: `apt remove` keeps models; `apt purge` deletes the configuration and
  `/var/lib/flashserver` (models and weights). Use `remove` to keep the shared
  cache; manual installs use `flashserver-setup --uninstall --purge-models` to
  delete data explicitly.
- Windows: the uninstaller offers model cache, CLI, settings, and WSL distro
  cleanup. Keep the shared models when other applications may still use them.
- The UI and headless variants are mutually exclusive; install one, not both.

## 8. Ready semantics

An installer reports ready only when the runtime is installed, the service is
running, and `/health` succeeds. Model bundles and weights are downloaded on
first use, so they are not part of installer readiness.
