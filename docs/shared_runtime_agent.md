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
| `flashserver-setup` | One-shot install, upgrade, uninstall, and Agent registration. |
| `flashserver-agent` | Resident local control plane for lifecycle and status. |
| `flashcli-desktop` | Optional UI client. It never installs a second runtime. |

Installation is owned by `flashserver-setup`; the Agent is a separate resident
control plane. They share the service adapters and runtime layout but do not
duplicate install/upgrade ownership.

## 2. Install and lifecycle split

- First install: `flashserver-setup --agent` installs the runtime, registers the
  Agent service, starts it, and verifies `/health`.
- Runtime control: `flashserver-agent` serves `ensure`, `start`, `stop`,
  `restart`, `status`, `events`, and `logs`. Runtime installation and upgrades
  stay with `flashserver-setup`.
- Agent upgrade, repair, and uninstall: `flashserver-setup` (an Agent does not
  replace or uninstall itself).
- First-party Linux clients may use systemd D-Bus directly. Windows uses the
  Agent because the runtime lives in WSL.

## 3. Control API

The Agent writes a loopback endpoint file and serves JSON + SSE:

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`ensure` only starts an installed runtime. It returns `NOT_INSTALLED` instead of
installing; first install belongs to `flashserver-setup`.

Status states:

```text
absent / installing / starting / ready / stopping / stopped / upgrading
failed / reboot_required / incompatible
```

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
/usr/local/share/flashcli/            bundled flashcli-bundle source
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       shared FLASHCLI_HOME
/run/flashcli/control.json            Agent endpoint + token
```

Windows uses a shared WSL distribution (`flashserver_ubuntu`) and per-user state
under `%LOCALAPPDATA%\flashcli`.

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

- Bind the Agent to loopback only; never expose it on a network interface.
- Use a random token. The endpoint file must be readable by local host
  applications; protect it through the host account and file permissions.
- Accept only fixed operations, never arbitrary commands or paths.
- Linux shared scope is machine-wide; Windows shared scope is per-user because
  WSL distributions are registered per user.
- Private instances, remote UI, RPM/AppImage desktop packages, and macOS are not
  part of this baseline.
