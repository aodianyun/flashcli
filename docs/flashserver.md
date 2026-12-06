# flashserver

<p align="right"><strong>English</strong> · <a href="flashserver.zh-CN.md">简体中文</a></p>

`flashserver` is a resident scheduler for running models on one PC: it prepares,
loads, starts, and stops models, admits them against GPU memory, and exposes a
local console and HTTP API. Inference runs in `flashcli serve` child processes.

```mermaid
flowchart LR
  UI["Desktop client / browser"] -- "HTTP + /api/v1/ws" --> SRV["flashserver :8790"]
  SRV -- "prepare + spawn" --> CLI["flashcli serve"]
  CLI --> MODEL[(loaded model)]
  SETUP["flashserver-setup"] -- "systemd unit / WSL2 distro" --> SRV
  HOST["host installer"] -- "control API" --> AGENT["flashserver-agent"]
  AGENT -- "drives setup" --> SETUP
  AGENT -- "start/stop/health" --> SRV
  SRV --- CACHE[(~/.flashcli)]
  CLI --- CACHE
```

## Overview

- **One service, many models** — loads and unloads cached bundles on demand;
  admission is bounded by free VRAM and an optional slot limit.
- **OpenAI/Anthropic gateway** — standard routes are capability-gated; bundles
  can also expose custom `/v1/*` routes through `register_routes`.
- **Local console + HTTP API** — embedded UI at `http://localhost:8790/`
  (overview, models, scheduler, chat test, logs, about), a Swagger UI API
  reference at `/docs` rendered from `/openapi.yaml`, live state over
  `/api/v1/ws`.
- **Desktop client** — Windows and Linux packages with overview, model
  management, logs, and settings.
- **Linux and Windows** — a systemd unit and shared control agent on Linux; a
  dedicated `flashserver_ubuntu` WSL2 distro, control agent, and logon task on
  Windows.
- **Local-first** — no remote mode; authentication is off by default and can be
  enabled with `--token`.

## Quick start

Windows: run `flashcli-desktop-setup-windows-amd64.exe` (admin) and use the
client it opens. For a headless runtime, run
`flashcli-server-setup-windows-amd64.exe`.

Linux desktop:

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
```

Linux headless:

```bash
sudo apt install ./flashserver-linux-amd64.deb
```

Check the service:

```bash
curl -s http://127.0.0.1:8790/health
```

Preload a model (desktop: Models → 预加载); the scheduler starts it on demand:

```bash
curl -H 'Content-Type: application/json' \
  -d '{"model":"<namespace>/<model>:<version>"}' \
  http://127.0.0.1:8790/api/v1/models/preload

curl -H 'Content-Type: application/json' \
  -d '{"model":"<namespace>/<model>:<version>","messages":[{"role":"user","content":"Hello"}]}' \
  http://127.0.0.1:8790/v1/chat/completions
```

## Documentation

| Topic | Doc |
|---|---|
| Install, config, ports, disk, lifecycle, uninstall, troubleshooting | [flashserver-install.md](flashserver-install.md) |
| Desktop client and per-model startup parameters | [flashserver-desktop.md](flashserver-desktop.md) |
| HTTP API index and examples | [flashserver-api.md](flashserver-api.md) · [openapi.yaml](../go/internal/server/openapi.yaml) |
| Internals (process model, shared host layer) | [architecture.md](architecture.md#local-service-stack-desktop-flashserver-flashserver-agent-flashserver-setup) |
| Installer acceptance on a clean VM | [installer/windows/README.md](../installer/windows/README.md) |
