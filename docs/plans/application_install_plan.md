# FlashHub application install plan

<p align="right"><strong>English</strong> · <a href="application_install_plan.zh-CN.md">简体中文</a></p>

> **Status: implemented (v1).** The manifest schema is specified in
> [app_manifest_standard.md](../app_manifest_standard.md) (v1, matching FlashHub).
>
> **The `flashcli app` command surface was removed.** App management is a
> flashserver/desktop feature: `/api/v1/apps*` plus the desktop 应用页. The shared
> `internal/apps` state machine, registry, and setup rules below still apply. In
> the historical diagrams, `CLI` means the desktop/HTTP client that exists today.

## Goals

One action installs an application, prepares its models, and leaves them ready
(desktop 安装 dialog or `POST /api/v1/apps/{org}/{name}/install`):

```http
POST /api/v1/apps/xym/workbuddy/install
```

flashserver owns app management; the desktop talks to it over HTTP only. The
CLI has no app commands.

## Terminology

| Term | Meaning |
|---|---|
| **Application** | An external app published on FlashHub (`xym/workbuddy`) |
| **App key** | `[namespace/]name[:version]` |
| **Manifest** | `flashcli-application` document (see the manifest standard) |
| **Model bundle** | Existing `flashcli-bundle/<name>:<version>` runtime |
| **Resident daemon** | `flashserver` (unchanged: scheduler, console, API) |

## Responsibilities

| Component | Owns |
|---|---|
| FlashHub | App registry, versions, manifest validation, metadata |
| `internal/apps` (shared) | Manifest use, install policy, app state, model preparation and lifecycle |
| `internal/modelrun` (shared) | Supervising `flashcli serve` children (ports, health, logs, stop) |
| `flashserver` | HTTP API used by the desktop; calls the same shared package |
| `flashcli-desktop` | UI only; HTTP/WS to `flashserver` |

## App key

`xym/workbuddy` resolves the latest version; `xym/workbuddy:1.0.0` pins it.
The install API records the resolved version.

## Manifest

`GET /api/v1/apps/{namespace}/{name}[:version]` returns the manifest. The host
validates `format`, `app_format_version`, `protocol_version`, required fields,
and that `name`/`version` match the key. See
[app_manifest_standard.md](../app_manifest_standard.md).

## Install flow

Install and activation are **separate operations**. Install resolves and
validates the manifest, installs the application itself, and prepares the model
bundles. It never starts a model and never runs setup scripts. Activation is an
explicit action (desktop 应用配置 / `POST /api/v1/apps/.../setup`) that runs the
confirmed setup scripts against the flashserver gateway.

```text
RESOLVE → VALIDATE → PLATFORM → PREFLIGHT → PLAN
  → CONFIRM_INSTALL (shell command or installer download; page URL: manual)
  → INSTALL_APP (script: run | installer URL: download + run | page: open/copy)
  → PREPARE_MODELS (every default bundle, serial)
  → PREPARED (cached; gateway connection recorded; nothing running)
```

```mermaid
sequenceDiagram
  autonumber
  participant U as User
  participant CLI as CLI / desktop
  participant A as internal/apps
  participant FH as FlashHub
  participant H as internal/host
  participant REG as apps.json (locked)

  U->>CLI: app install xym/workbuddy [--yes] [--dry-run]
  CLI->>A: Install(ref, opts)
  A->>FH: GET /api/v1/apps/xym/workbuddy
  FH-->>A: manifest v1
  A->>A: validate + platform (client OS) + preflight
  alt unsupported or invalid
    A-->>CLI: error (nothing changed)
  end
  alt install command is a page URL
    CLI-->>U: show link (manual install)
    A->>REG: install=skipped(manual)
  else installer URL (.exe/.msi/.dmg/.pkg)
    CLI->>U: show link, ask to download + run
    U-->>CLI: confirmed
    CLI->>CLI: download, run the installer (client OS)
    CLI->>A: install_command=client
    A->>REG: install=executed
  else shell command
    CLI->>U: show command, ask [y/N]
    Note over CLI: non-interactive without -y: skip and record
    U-->>CLI: yes
    CLI->>CLI: execute (powershell -Command / sh -c)
    CLI->>A: install_command=client
    A->>REG: install=executed
  end
  Note over A,H: the application install must finish before this point
  loop every default bundle (serial)
    A->>H: prepare = pull tree + venv + weights
    H-->>A: progress
    A->>REG: bundle=prepared
  end
  A->>REG: state=PREPARED (gateway connection, no pid/endpoint)
  A-->>CLI: prepared models / state dir
```

### Activation flow (separate action)

```text
PREPARED → CONFIGURING + gateway connection → SETUP_SCRIPTS (confirmed, manifest order) → READY
```

Setup does **not** start a model. It writes the gateway connection
(`http://<host>:<port>/v1`), marks the app `CONFIGURING`, and runs the confirmed
setup scripts with `{base_url}` bound to that gateway; it then marks the app
`READY`. A setup failure leaves the app `READY` with `setup_error`. There is no
stopped state or deactivate action: models belong to the flashserver scheduler
and the app is removed by uninstalling. Reinstalling keeps caches and returns the
app to `PREPARED`.

### State machine

```mermaid
stateDiagram-v2
  [*] --> RESOLVING
  RESOLVING --> PLANNED: manifest valid, platform supported
  RESOLVING --> FAILED: invalid manifest or unsupported platform
  PLANNED --> INSTALLING: confirmed script or installer download
  PLANNED --> PREPARING: skipped script or manual page URL
  INSTALLING --> PREPARING: command succeeded
  INSTALLING --> FAILED: command failed (abort)
  INSTALLING --> CANCELED: user canceled
  PREPARING --> PREPARED: all default models prepared
  PREPARING --> FAILED: a bundle failed (abort)
  PREPARING --> CANCELED: user canceled
  PREPARED --> CONFIGURING: run configuration (setup scripts)
  READY --> CONFIGURING: re-run configuration
  CONFIGURING --> READY: scripts finished
  CONFIGURING --> PREPARED: configuration interrupted (retry configuration)
  READY --> [*]: uninstall
```

`status` reports the stored state. Configuration is serialized per application.
The application lifecycle is **install package -> prepare models -> run
configuration (setup scripts)**; there is no app-level start/stop step. Apps never
store a model PID or child endpoint; the gateway connection is stable and
inference starts on demand. A setup-script failure is recorded in `setup_error`
and the app stays `ready`.

An explicit cancellation is not a failure: the job ends in `canceled`, the app
state becomes `canceled` (no error text), and a later install may proceed. When
an already installed app was only being refreshed, canceling keeps its previous
`prepared`/`ready` state because its models remain usable. On daemon start, an
interrupted `installing`/`preparing` still becomes `failed` (a crash or lost
process, not a user cancellation) with a reinstall hint; an interrupted
`configuring` returns to `prepared` with a setup-error hint so the user can
re-run configuration without reinstalling. `starting`/`stopping` are no longer
used for app models.

### Setup scripts (optional)

On setup the host runs the manifest's `setup.scripts` in manifest order for
the keys the user confirmed **for this run**. The desktop dialog (one
confirmation per script) is the confirmation point. Each script is downloaded,
verified against `sha256`, and executed with the explicit argv template
(`{base_url}` = flashserver gateway, `{model}` = app-facing model id,
`{api_key}`). A failure is
written to the app job log and stops the remaining scripts; the app stays
`READY`. Apps without `setup.scripts` skip this step. The confirmed selection is
persisted for the next setup.

### Failure and rollback

- **Install-command failure** aborts immediately; no model preparation runs.
- **Prepare failure** aborts; prepared bundles stay cached (a re-run resumes).
- **Setup-script failure** is written to the app log, stops the remaining
  scripts, and leaves the app `ready` (no model is started or rolled back).
- Re-running `app install` is idempotent: it fills missing prepare steps and
  only re-runs the install script with `--force`; it never starts models.

## Surfaces

The historical `flashcli app ...` commands were removed. Use the flashserver
API or the desktop:

```text
GET  /api/v1/apps                          list
GET  /api/v1/apps/{org}/{name}             manifest
POST /api/v1/apps/{org}/{name}/install     install / reinstall
POST /api/v1/apps/{org}/{name}/setup       configure
GET  /api/v1/apps/{org}/{name}/status      state
POST /api/v1/apps/{org}/{name}/uninstall   uninstall
GET  /api/v1/logs                          model logs
```

Rules:

- Any shell execution requires explicit confirmation; `--yes` runs it without a
  prompt; non-interactive runs without `--yes` skip it and record `skipped`.
- URLs are handled by the client: the desktop shows the link and never downloads it
  automatically;
  the desktop, after confirmation, downloads and runs installers
  (.exe/.msi on Windows, .dmg/.pkg on macOS) and opens plain pages in a browser.
- Bundles are prepared only after the application install succeeded; a failed
  install (script or installer) aborts the whole run.
- Model preparation is the same `host.Pull` pipeline as `flashcli pull`, and it
  runs on every install/prepare (app state is not a cache-readiness proof). Pull
  validates the bundle marker and weights and only succeeds when the model is
  visible in the local cache served by `/api/v1/models`.
- Installs are serialized per application; the desktop additionally allows one
  install at a time and disables the other apps while an install job runs (its
  card and the page banner show the progress). Setup is serialized per
  application too.
- Inference starts on demand through the flashserver gateway; the app has no
  allocated model port and no model start/stop command.
- `uninstall` removes the app state; model caches are kept unless
  `--purge-models` is given.

## Entry points

The daemon and the desktop all drive the same `internal/apps` service; only the
way the install-script decision is obtained differs:

| Entry point | Install-script decision |
|---|---|
| `flashserver` `POST /api/v1/apps/{org}/{name}/install` | body must carry `install_command: "run" \| "skip" \| "client"` (400 otherwise); runs as job `app-install`, prepares models, never starts them |
| `flashserver` `POST /api/v1/apps/{org}/{name}/setup` | writes the gateway connection and runs `setup_scripts` + `client_home` (job `app-setup`); never starts a model |
| `flashcli-desktop` 应用页 | 安装 dialog shows the command; 运行脚本并安装 runs it **on the client OS** and then sends `client`, 跳过脚本安装 sends `skip`, 取消 does nothing; 应用配置 asks which setup scripts to run; job progress is polled into the detail pane |

### Platform ownership

The application and its models live on different platforms: the app is
installed where the user works (for example a Windows exe), while the models
run in WSL/the daemon host. Therefore:

- The manifest platform check and command selection use the **client** platform
  (`client_os`/`client_arch` on the API, the desktop's own OS/arch). Without
  them the daemon falls back to its own platform.
- The desktop executes the install command itself (`powershell -Command` on
  Windows, `sh -c` elsewhere) and reports `install_command: "client"`; the
  daemon records the command as executed and never runs a client-side exe.
- Preparing bundles stays with the daemon and is unaffected by the client
  platform. Inference starts on demand through the gateway; activation never
  starts an app-owned model process.

Uninstall is exposed on both fronts (`DELETE /api/v1/apps/{org}/{name}`,
desktop 卸载 with an optional `purge_models`); it never removes the app's own
installed files.

## Local state

Shared by app install and the daemon at `$FLASHCLI_HOME/flashserver/apps.json`
(cross-process file lock; atomic rename on write):

```json
{
  "apps": {
    "xym/workbuddy:1.0.0": {
      "version": "1.0.0",
      "state": "prepared",
      "installed_at": "2026-11-17T08:00:00Z",
      "install": {"command": "irm … | iex", "executed": true},
      "models": [
        {"model": "google/gemma-4-E2B-it:1.0.1",
         "ref": "xym/gemma4_e2b_it:1.0.1", "id": "gemma4_e2b_it",
         "prepared": true}
      ],
      "setup_scripts": ["workbuddy"],
      "setup_plan": [{"key": "workbuddy", "url": "…", "sha256": "…"}],
      "setup_client_home": "C:\\Users\\…",
      "last_log": ["activating …", "setup workbuddy: done"],
      "connection": {"base_url": "http://127.0.0.1:8790/v1", "api_key": "local",
                     "models": ["google/gemma-4-E2B-it:1.0.1"]}
    }
  }
}
```

Install leaves `state=prepared` with the gateway connection and no
`pid`/`endpoint`. Setup transitions through `configuring` and sets `state=ready`.
`connection.models` and `models[].model` contain app-facing model ids only;
`models[].ref` is the internal bundle ref used by the registry and is never
serialized by the HTTP API. Apps never own a model process or a child endpoint
and have no stopped state.

## Model lifecycle

- `internal/apps` prepares bundles via `internal/host` (the same preload path as
  `flashserver`). It does not start models or allocate ports.
- Inference is demand-driven through the flashserver gateway; the scheduler
  applies `max_loaded`, `resources.min_vram_mib`/placement, leases, and idle
  stop. Apps simply call `http://<host>:8790/v1` with the external model id.
- Applications that declare the same bundle share the same gateway model; there
  are no per-app owners, child endpoints, or recorded PIDs.
- On daemon start, only model-page residents saved in
  `~/.flashcli/flashserver/models.json` are restored. Applications keep their
  activation state and never start a model on behalf of the daemon.

## Configuration

v1 manifests publish `config: []`; the host does not interpret it. Client
configuration is done by `setup.scripts` (see
[app_manifest_standard.md](../app_manifest_standard.md)): after the models are
ready, the confirmed scripts write the application's own config using the
connection. There is no `connection.json` writer.

## Security

- Remote shell installers are shown first and require confirmation; `--yes` is
  the only way to run them unattended.
- URLs are never fetched by the daemon. The desktop downloads an installer only
  after the user confirms it in the dialog (the host is shown), and page links
  open in the browser.
- The local API stays single-user (no remote mode).
- The desktop never guesses about an install script or installer. 安装 opens a
  dialog that shows the command or URL; a script runs and an installer downloads
  only after 运行脚本并安装 / 下载并安装 (跳过 prepares the models without it). The
  daemon enforces this: `POST /api/v1/apps/{org}/{name}/install` requires
  `install_command: "run" | "skip" | "client"` and rejects a missing value, since
  a daemon has no terminal to ask.

## Testing

| Tier | Coverage |
|---|---|
| T1 | manifest parse/validate, platform command precedence, default bundle selection, state lock/round-trip, shared lifecycle with fakes, install endpoint run/skip/decision-required; install leaves `prepared` (no model started); desktop helper unit tests (request body decision, URL vs script, log dedupe/cap, WSL config, `last_log`) |
| T2 | local fake FlashHub (httptest) + real `flashserver`: install → prepared → setup → status; install job with `install_command: run`/`skip`/missing (400); `--dry-run`; shell prompt/decline; URL never executed; setup script order/failure/sha256 retry and verified cache; gateway connection and no model start; interrupted install recovery; per-app serialization; service log persistence and WebSocket log stream |
| T3 | `bash scripts/test.sh flashhub`: live app list/manifest shape contract |

## Milestones

The app pipeline is complete: `internal/modelrun`, `internal/apps`, the
`/api/v1/apps*` handlers and the desktop 应用 page are implemented and covered by
T1/T2 plus the release gate. The `flashcli app` commands were removed.
