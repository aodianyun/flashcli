# Shared runtime and control agent

<p align="right"><strong>English</strong> · <a href="shared_runtime_agent.zh-CN.md">简体中文</a></p>

A host application can use one shared `flashserver` instance instead of bundling
its own runtime. This page defines the shared runtime, the install/control split,
and the local control API.

## 1. Components

| Component | Responsibility |
|---|---|
| `flashserver` | Resident scheduler, gateway, management API. |
| `flashcli` | CLI for bundles, models, cache, and `run`/`serve`. |
| `flashserver-setup` | One-shot install, repair, upgrade, uninstall, and Agent registration. |
| `flashserver-agent` | Resident local control plane for lifecycle and status. |
| `flashcli-desktop` | Optional UI client. It never installs a second runtime. |

Installation is owned by `flashserver-setup`; the Agent is a separate resident
control plane. They share the service adapters and runtime layout but do not
duplicate install/upgrade ownership.

## 2. Install and lifecycle split

- First install: `flashserver-setup --agent` (or `flashserver-setup install`)
  installs the runtime, registers the Agent service, starts it, and verifies
  `/health`.
- Runtime control: `flashserver-agent` serves `ensure`, `start`, `stop`,
  `restart`, `status`, `events`, `logs`, and `upgrade`.
- `ensure` makes the runtime ready. When it is absent, the Agent runs the
  installed `flashserver-setup install` for the host; without a setup binary it
  returns `NOT_INSTALLED`. It never reimplements installation.
- `upgrade` asks the Agent to install a target runtime release. The Agent invokes
  `flashserver-setup upgrade` and reports progress; it does not replace itself.
- Setup commands: `install`, `repair`, `upgrade`, `upgrade-agent`, `uninstall`.
  `repair` rewrites binaries/service/config from the installed payload.
  `upgrade-agent` updates only the Agent binary/unit and restarts it.
- An Agent never uninstalls itself; uninstall is always `flashserver-setup`.
- The Agent's Linux adapter drives `systemctl`; first-party Linux clients use the
  same control API (the desktop shells out to `systemctl`). Windows uses the
  Agent because the runtime lives in WSL.
- On Windows the Agent is a per-user logon task, not a machine service: WSL
  distributions are registered per user, so a SYSTEM service cannot start the
  user's runtime. The wrapper restarts the Agent if it exits.

## 3. Control API

The Agent writes a loopback endpoint file and serves JSON + SSE:

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
POST /v1/runtime/upgrade   {"version":"<release|latest>","allow_downgrade":false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`ensure` installs an absent runtime through `flashserver-setup` when the Agent
was given a setup binary, then starts it and waits for `/health`. Without a setup
binary it returns `NOT_INSTALLED`; the host must run `flashserver-setup install`
once. `upgrade` requires an installed runtime, rejects `INVALID_VERSION`, and
returns `DOWNGRADE_BLOCKED` unless `allow_downgrade` is true. Downgrades below
`min_compatible` are always rejected. When setup exits **3** (Windows must
restart to finish enabling WSL2), the operation returns `REBOOT_REQUIRED` and
the status is `reboot_required` until the runtime becomes healthy; hosts should
ask the user to restart and retry instead of treating it as a failed install.

Status states:

```text
absent / installing / starting / ready / stopping / stopped / upgrading
failed / reboot_required / incompatible
```

`GET /v1/runtime/events` emits three SSE event types:

```text
event: status     data: {"type":"status","status":{...}}
event: progress   data: {"type":"progress","progress":{...}}
event: heartbeat  data: {"type":"heartbeat","status":{...}}
```

A progress tick is `{schema, phase, percent, message, version, seq, updated_at}`.
`percent` is 0-100. Stable phases: `preparing`, `downloading`, `verifying`,
`installing`, `starting`, `checking_health`, `compatible`, `repairing`,
`upgrading_agent`, `negotiating`, `done`, `failed`. Heartbeats are real events
(default every 15s), not SSE comments, so a client can distinguish a quiet
runtime from a dead Agent. The current snapshot is also available as
`status.progress`.

Version compatibility is explicit:

- `status.version` is the Agent build; `status.runtime_version` comes from the
  runtime `/health` response.
- `status.min_compatible` is the oldest runtime the Agent may pair with and
  `status.compatible` is the negotiated result. An older runtime is reported as
  state `incompatible`; hosts must refuse to use it.
- Upgrades below `min_compatible` are always rejected, even with
  `allow_downgrade`.
- Mutations take a cross-process lock under `FLASHCLI_HOME/runtime.lock` on
  Linux. On Windows the lock lives in the Windows host state directory
  (`%FLASHCLI_HOME%\runtime.lock`, default `%USERPROFILE%\.flashcli`), because
  setup's `--home` is a WSL path. A setup process and the Agent therefore cannot
  install/upgrade/start/stop concurrently. A second caller waits for the lock
  and returns `BUSY`/`TIMEOUT` if the holder does not finish before its deadline.

The first transport is loopback HTTP + SSE with a per-Agent token. A Unix socket
or Windows named pipe adapter can be added later without changing the contract.

## 4. Shared runtime layout

Linux:

```text
/usr/lib/flashserver/                 packaged payload
/usr/bin/flashcli                     installed by setup
/usr/bin/flashserver
/usr/bin/flashserver-agent
/usr/bin/flashserver-setup
/usr/local/share/flashcli/            packaged flashcli-bundle wheel
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       shared FLASHCLI_HOME
/run/flashcli/control.json            Agent endpoint + token
```

Windows uses a shared WSL distribution (`flashserver_ubuntu`, or a reused
`Ubuntu` with an existing `/etc/flashserver/config.json`) and per-user state
under `%LOCALAPPDATA%\flashcli-desktop` (the Agent endpoint is
`agent\control.json`).

## 5. Packages

End-user packages:

```text
flashserver-linux-<arch>.deb                 headless runtime
flashcli-desktop-linux-<arch>.deb            UI client + shared runtime
flashcli-desktop-setup-windows-amd64.exe     UI + shared runtime
flashcli-server-setup-windows-amd64.exe      headless runtime
```

Host-embed packages:

```text
flashserver-embed-linux-<arch>.tar.gz
flashserver-embed-windows-amd64.zip
```

A host installer runs the bundled `flashserver-setup` once, then uses the Agent
API. Optional UI is a client component; it does not install another service.

## 6. Security and scope

- Bind the Agent to loopback only. `--listen` rejects `0.0.0.0`, `[::]`, and
  non-loopback addresses at startup.
- Use a 256-bit random token regenerated on every Agent start (unless an
  explicit `--token` is supplied). Requests with a non-loopback `Origin` are
  rejected so a web page cannot drive the control plane.
- The endpoint file contains the URL and bearer token. Default mode is `0644`
  so local host applications can read it; use `--control-file-mode 0640` plus
  `--control-file-group <group>` to limit it to a host group, or `0600` for
  root-only control. Group/world-writable modes are rejected.
- On Windows the file inherits the per-user `%LOCALAPPDATA%` ACL.
- Accept only fixed operations, never arbitrary commands or paths.
- Linux shared scope is machine-wide; Windows shared scope is per-user because
  WSL distributions are registered per user.
- Private instances, remote UI, RPM/AppImage desktop packages, and macOS are not
  part of this baseline.
