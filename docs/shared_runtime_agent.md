# Shared runtime and control agent

**English** · [简体中文](shared_runtime_agent.zh-CN.md)

A host application can use one shared `flashserver` instance instead of bundling its own runtime. This page defines the shared runtime, the install/control split, and the local control API.

## 1. Components

| Component | Responsibility |
|---|---|
| `flashserver` | Resident scheduler, gateway, management API. |
| `flashcli` | CLI for bundles, models, cache, and `run`/`serve`. |
| `flashserver-setup` | One-shot install, repair, upgrade, uninstall, and Agent registration. |
| `flashserver-agent` | Resident local control plane for lifecycle and status. |
| `flashcli-desktop` | Optional UI client. It never installs a second runtime. |

Installation is owned by `flashserver-setup`; the Agent is a separate resident control plane. They share the service adapters and runtime layout but do not duplicate install/upgrade ownership.

## 2. Install and lifecycle split

- First install: the platform package/installer runs `flashserver-setup install --bin-dir <payload> --agent`; setup installs the runtime, registers the Agent service, starts it, and verifies `/health`.
- Runtime control: `flashserver-agent` serves `ensure`, `start`, `stop`, `restart`, `autostart`, `status`, `events`, and `logs`.
- `ensure` makes the runtime ready. When it is absent, the Agent runs the installed `flashserver-setup install` for the host; without a setup binary it returns `NOT_INSTALLED`. It never reimplements installation.
- Setup commands: `install`, `repair`, `uninstall`. `repair` rewrites binaries/service/config from the installed payload. Updating the runtime means installing the new release package/installer; only the CLI self-updates (`flashcli upgrade`).
- An Agent never uninstalls itself; uninstall is always `flashserver-setup`.
- The Agent's Linux adapter drives `systemctl`; the desktop uses this control API first (no polkit prompt) and falls back to `systemctl`/`pkexec` only when the Agent is unavailable. Windows uses the Agent for both native and WSL runtimes.
- On Windows the Agent is a per-user logon wrapper (HKCU Run entry for native Windows, ONLOGON task for WSL), not a machine service: WSL distributions are registered per user, so a SYSTEM service cannot start the user's runtime. The wrapper supervises the Agent and restarts it after an exit or a failed `/health` probe.

## 3. Control API

The Agent writes a loopback endpoint file and serves JSON + SSE:

```text
GET  /health                        (unauthenticated liveness, no state)
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop           body optional: {"close_wsl":true|false}
POST /v1/runtime/restart
GET  /v1/runtime/refresh-device-id   (preview: {"changed":bool}, read-only)
POST /v1/runtime/refresh-device-id   (apply derived id; skip restart when unchanged)
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`/health` returns only `{status, schema, version, pid}` and never touches systemd; it exists so a desktop or a systemd watchdog can detect a wedged Agent without holding the control token. `autostart` toggles boot auto-start without starting or stopping a running service; `status.autostart` is omitted when the adapter cannot report it. `GET /v1/runtime/refresh-device-id` delegates the read-only preview to setup (`refresh-device-id --preview`) and returns whether the derived id differs. `POST /v1/runtime/refresh-device-id` delegates the explicit refresh to the installed setup binary (`refresh-device-id --yes`, agent-managed); when setup reports no change the Agent skips the runtime restart, otherwise it restarts only the runtime adapter. On Windows+WSL a changed refresh rewrites the unit env and reloads systemd, then the adapter restarts `flashserver.service` without restarting the WSL distro. The former `/v1/runtime/reset-device-id` path has been removed and returns `404`.

On Windows `stop` always stops the systemd unit and ends the `sleep infinity` keepalive; `{"close_wsl":true}` additionally terminates the WSL distribution after the stopped state is confirmed (a systemctl probe would otherwise start the distro again). On Linux `close_wsl` is a no-op.

`ensure` installs an absent runtime through `flashserver-setup` when the Agent was given a setup binary, then starts it and waits for `/health`. Without a setup binary it returns `NOT_INSTALLED`; the host must run the platform installer once. When setup exits **3** (Windows must restart to finish enabling WSL2), the operation returns `REBOOT_REQUIRED` and the status is `reboot_required` until the runtime becomes healthy; hosts should ask the user to restart and retry instead of treating it as a failed install.

On native Windows the Agent invokes setup with `--agent-managed`: setup installs or updates the runtime and returns without installing or replacing the running Agent wrapper, and the Agent then starts the daemon and waits for `/health`. Before reusing or terminating a process recorded in a Windows PID file, the native adapter and setup verify that its executable path still matches the expected flashserver/Agent binary; a reused PID is cleared as stale and is not killed.

Status states:

```text
absent / installing / starting / ready / stopping / stopped
failed / reboot_required / incompatible
```

`status` includes `service_installed`, `service_active`, `health`, `autostart` (when known), `runtime_version`, `min_compatible`, `compatible`, and the optional `progress` snapshot.

On Linux the Agent unit is `Type=notify` with `WatchdogSec=30` and `Restart=always`: it sends `READY=1` after the control file and listener are up, then `WATCHDOG=1` every ten seconds. A hung Agent stops heartbeating, so systemd kills and restarts it instead of leaving a half-dead control plane. On Windows the logon wrapper probes `/health` every ten seconds and restarts the Agent after six consecutive failures (about one minute); it still restarts immediately when the process exits. One Agent per control endpoint is enforced by a process lock; a second Agent exits instead of overwriting `control.json`.

`GET /v1/runtime/events` emits three SSE event types:

```text
event: status     data: {"type":"status","status":{...}}
event: progress   data: {"type":"progress","progress":{...}}
event: heartbeat  data: {"type":"heartbeat","status":{...}}
```

A progress tick is `{schema, phase, percent, message, version, seq, updated_at}`. `percent` is 0-100. Stable phases: `preparing`, `downloading`, `verifying`, `installing`, `starting`, `checking_health`, `compatible`, `repairing`, `upgrading_agent`, `negotiating`, `done`, `failed`. Heartbeats are real events (default every 15s), not SSE comments, so a client can distinguish a quiet runtime from a dead Agent. The current snapshot is also available as `status.progress`.

Version compatibility is explicit:

- `status.version` is the Agent build; `status.runtime_version` comes from the runtime `/health` response.
- `status.min_compatible` is the oldest runtime the Agent may pair with and `status.compatible` is the negotiated result. An older runtime is reported as state `incompatible`; hosts must refuse to use it.
- Upgrades below `min_compatible` are always rejected, even with `allow_downgrade`.
- Mutations take a cross-process lock under `FLASHCLI_HOME/runtime.lock` on Linux. On Windows the lock lives in the Windows host state directory (`%FLASHCLI_HOME%\runtime.lock`, default `%USERPROFILE%\.flashcli`), because setup's `--home` is a WSL path. A setup process and the Agent therefore cannot install/upgrade/start/stop concurrently. A second caller waits for the lock and returns `BUSY`/`TIMEOUT` if the holder does not finish before its deadline.

The first transport is loopback HTTP + SSE with a per-Agent token. A Unix socket or Windows named pipe adapter can be added later without changing the contract.

## 4. Shared runtime layout

Linux:

```text
/usr/lib/flashserver/                 packaged payload
/usr/bin/flashserver
/usr/bin/flashserver-agent
/usr/bin/flashserver-setup
/usr/local/share/flashcli/            packaged flashcli-bundle wheel
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       shared FLASHCLI_HOME
/run/flashcli/control.json            Agent endpoint + token
```

Windows native (default, current user):

```text
%LOCALAPPDATA%\Programs\flashcli-server\  flashserver.exe, payload\, fresh-install data (models\, runtimes\, lib\, logs\)
%LOCALAPPDATA%\flashcli-desktop\          config.json, api-url.txt, settings.json, agent\
%LOCALAPPDATA%\flashcli-desktop\agent\    flashserver-agent.exe, control.json, logs\, scripts
%USERPROFILE%\.flashcli\                  legacy native server home inherited by upgrades (no migration)
HKCU\Software\Microsoft\Windows\CurrentVersion\Run\flashserver-agent
                                         hidden wscript.exe logon wrapper for the Agent
```

The native Agent owns a single per-user `flashserver.exe` inside a kill-on-close Job Object and reads its separate autostart marker at logon. The Windows + WSL flavor instead uses a shared WSL distribution (`flashserver_ubuntu`, or a reused `Ubuntu` with an existing `/etc/flashserver/config.json`), a `flashserver-wsl` logon task, and per-user state under `%LOCALAPPDATA%\flashcli-desktop` (the Agent endpoint is `agent\control.json`).

## 5. Packages

End-user packages:

```text
flashcli-desktop-linux-<arch>.deb            desktop client + shared runtime
flashcli-desktop-setup-windows-amd64.exe     desktop client + native Windows runtime (default)
flashcli-desktop-setup-windows-wsl-amd64.exe desktop client + Windows + WSL runtime
flashcli-linux-<arch>                        CLI binary
flashcli-windows-amd64.exe                   standalone CLI binary
flashcli_bundle-<version>-py3-none-any.whl   standalone CLI bundle wheel
```

Host-embed packages:

```text
flashserver-embed-linux-<arch>.tar.gz
flashserver-embed-windows-amd64.zip
```

A host installer runs the bundled `flashserver-setup` once, then uses the Agent API. Optional UI is a client component; it does not install another service.

## 6. Security and scope

- Bind the Agent to loopback only. `--listen` rejects `0.0.0.0`, `[::]`, and non-loopback addresses at startup.
- Use a 256-bit random token regenerated on every Agent start (unless an explicit `--token` is supplied). Requests with a non-loopback `Origin` are rejected so a web page cannot drive the control plane.
- The endpoint file contains the URL and bearer token. The default mode is `0640`; the Linux package creates the `flashcli` group and adds admin users so a desktop can read the token without world access. Use `0600` for root-only control, or `0644` only on a trusted single-user host. Group/world-writable modes are rejected. Group membership applies to new sessions, so a fresh install asks the user to log out and back in once.
- On Windows the file inherits the per-user `%LOCALAPPDATA%` ACL.
- A desktop must treat the file as a cache: read it for every operation, retry briefly after a connection failure or `401` (the Agent restarts with a new random port and token), and fall back to the platform service command when the Agent stays unavailable.
- Accept only fixed operations, never arbitrary commands or paths.
- Data access is owner-driven: on the local Linux desktop the client grants the `flashserver` account POSIX ACL access as the signed-in user (`setfacl`); the daemon never changes permissions and only reports effective access through the loopback-only `/api/v1/access/*` routes. The Agent accepts no grant operation; a remote client uploads files instead.
- Linux shared scope is machine-wide; Windows shared scope is per-user (one native daemon for the current user, or WSL distributions registered per user).
- Private instances, remote UI, RPM/AppImage desktop packages, and macOS are not part of this baseline.
