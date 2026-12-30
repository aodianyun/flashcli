# flashserver: desktop client

**English** · [简体中文](flashserver_desktop.zh-CN.md)

The Windows and Linux packages ship `flashcli-desktop`, a Rust + egui/eframe client (no WebView, no console window). It streams live state over `/api/v1/ws` and uses HTTP for commands. One instance runs per user session; launching the executable again focuses the existing window when the desktop environment allows it and exits. Linux uses the shared `flashserver` runtime and systemd service; the client can target a non-default endpoint with `--api-url` or `FLASHCLI_DESKTOP_API_URL`. Install/build details are in [../desktop/README.md](../desktop/README.md).

## Features

Sidebar order: **应用 → 模型 → 状态 → 日志 → 设置**.

- **Status** — GPU/VRAM/CPU/RAM cards and 5-minute charts, service and disk cards, current API URL.
- **Models** — local cache plus FlashHub search; per-model Bundle / runtime /weights / derived runtime-cache sizes (with over-capacity warning); disk **preload/unload**; disk preload state and scheduler resident state (`starting`, `ready`, `busy`, `draining`, `stopping`) with the active request count; multi-select cache cleanup. Local rows show the normalized external model id (`namespace/model:version`) and the API's display-only `bundle_ref` as secondary text; 详情 shows the model id, bundle ref, upstream model/source/revision mapping, capabilities, owned_by, sizes, variant, and cache paths. A cached model also offers **更多 → 重新同步**. It asks for confirmation: the default-checked **重新从 FlashHub 解析该模型** option re-resolves the model id using the form it was originally requested with (`requested`): a versionless id resolves to the current default version, a pinned id keeps its version. Other cached versions stay listed. If the same model+version resolves to a different ref, the old ref is replaced when it is not loaded/busy. The **强制重新校验并重新下载（force）** box is off by default; an already-ready target only updates the alias/plan. Without re-resolution, the current model version is re-pulled as a repair for a mutable revision, not as a version update. When a versionless resync moves to a new version, the completion prompt offers to clean the superseded old version (it is never deleted implicitly). The **加载** field in the local list takes a FlashHub model id (`namespace/model[:version]`) or a cached model name; a cached name resolves to its model id, and unknown values go to the server for hub resolution. 使用 → **请求测试** opens the **请求日志** window immediately: it shows the POST URL/body, a live elapsed timer and 请求已发送 state while the request runs, then appends the response or error body and final elapsed time. The window stays open until closed (copy/close/×); the status bar only keeps a one-line summary. Inference is served by the gateway and the scheduler starts residents on demand; the desktop does not offer application-level model start/stop. FlashHub search is **model-level**: rows show `model_name` (for example `ibm-granite/granite-4.0-h-350m`), category, version/version-count, downloads, and last update (hardware tags on hover). A model can be published by several bundle repositories and organizations, so the list does not show one repository or publisher: that single value would be misleading. Row actions are equally sized: **复制** (the full model id, ready for OpenAI calls), **预加载** (a red **卸载** once cached, matching the local list), and **详情**, which reads the latest version, **estimated size**, file count, downloads, update time and hardware on demand (the list endpoint omits size and version). When the device is unbound (`organization_id=0`), the page shows an empty list; there is no public-catalog fallback. Bind the device/org in FlashHub for a device-filtered list.
- **应用** — a sidebar page for FlashHub apps: a cover-card grid (name, version · domain, description; applications are keyed by name (`name[:version]`) and `user.username` is display-only publisher metadata; search and domain filters; category chips are ordered 全部, 通用Agent, 专用Agent, 音视频制作, then extra domains alphabetically) plus a detail pane with all available metadata — publisher/downloads/status, description, supported OS/arch, every platform install command, dependency models and serve options, local state/models (app-facing model ids only; bundle refs stay internal), gateway connection URL — and install/setup/uninstall through `/api/v1/apps`. The lifecycle is **install package → prepare models → run configuration**; there is no app start/stop step. 安装 first shows the manifest install step: a script runs, or an installer URL is downloaded and run, on the client OS (a Windows app installs on Windows, not in WSL) — only after 运行脚本并安装 / 下载并安装; 跳过 installs the models without it, and a plain page URL opens in the browser. Install only installs the application and **prepares** the model bundles; it does not start them. Preparation uses the same shared preload job/state as the model page, so the 模型 page shows the same 准备中 state and progress while the app installs. 应用配置 writes the flashserver gateway connection (`http://<host>:8790/v1`) and runs `setup.scripts`; it never starts a model. The detail actions are **安装/重新安装**, **应用配置/重新配置应用**, and **卸载**; there is no app start/stop or running state. The gateway connection is shown for prepared and configured apps. The daemon rejects an install without an explicit decision (`install_command: client | run | skip`). Progress streams into the detail pane; progress text and the banner name the model id, never the internal bundle ref. When the manifest declares `setup.scripts`, 应用配置 asks which scripts to run; the daemon runs them in manifest order, verifies `sha256`, and maps the client home into WSL so the application's real config is written. The confirmed definitions, keys and client home are saved. A failure is logged, shown on the app, and stops the remaining scripts; **应用配置** re-runs the selected scripts. Setup configures the app with the model id (`google/...`), never the internal bundle ref. The last setup output is kept on the app (`last_log`), so the detail pane still shows recent lines and a full-log entry. One application installs at a time: while a job runs, its card shows `安装中 · 阶段 xx%` with a bar, a banner appears above the grid, and the other apps' actions are disabled. Everything is served by `flashserver` (`/api/v1/apps`). The application list and manifests are fetched from FlashHub on every request (no local manifest cache); the desktop keeps the current list/detail in memory, so use 刷新 or reselect after a manifest change. 刷新 re-downloads every app cover without client or HTTP caching, and failed covers retry on the next list refresh. App versions are immutable: publish a new version instead of editing one in place. Uninstall removes the install record; the optional "同时删除模型缓存" checkbox also deletes that app's model caches (bundle, weights, runtime, and derived runtime cache; a reinstall downloads them again). The app's own installed program and its data are never removed.
- **Logs** — the service log (日志 page, clear / Save-As) and a model's serve log (模型 → 更多 → 查看日志, with 另存为). The service log covers API calls (method/path/status/duration, credentials redacted), background job steps (app install/setup, model preload/unload/resync), setup-script output and clean/uninstall, and is persisted to `~/.flashcli/logs/flashserver.log` (4 MiB rotation with a `.1` backup), so it survives a daemon restart. The page loads once and then appends new lines over `/api/v1/ws`; successful status and log polling requests are not written to the log. The app detail also keeps the last setup log with its own 查看完整日志 entry.
- **Settings** — service start/stop, auto-start, domestic mirrors, shared-cache cleanup, scheduler idle stop (`idle_stop_seconds`, 0 disables) and resident slot limit (`max_loaded`, 0 = unlimited; lowering it never stops a running model), WSL resources and firewall ports, theme (`Ctrl+T`), and the **关于** entry for the device-info dialog (with a **刷新设备 ID** action through the local Agent: it previews the id derived from the current environment, completes directly with a note when unchanged, and shows the confirmation notes before applying a changed id), the **License 设置** dialog, API docs and the local console. The License dialog loads the currently effective full code from the loopback-only device-info payload (copy supported), sets or clears it through `PATCH /api/v1/settings` (`flashhub.license_code`), and triggers a new device report; `GET /api/v1/settings` itself exposes only a masked tail. On Linux the page also has **数据访问**: grant the runtime service account read-only or read-write access to the whole home or to specific directories (the first-run dialog defaults to the whole home, read-write). There is no quit-client button in Settings.

Destructive actions (stop service, disable auto-start, unload model, and applying a changed-device-id refresh) ask for confirmation; long operations show a progress overlay and a result toast.

## Model lifecycle

**Preload** downloads the bundle/weights and prepares the runtime/venv (and the derived runtime-cache directory) without starting a serve process. **Unload** removes the bundle, weights, runtime, and derived runtime cache and offers two choices after confirmation: wait up to 30 seconds for active requests to drain, or force-stop immediately (cancelling active requests and an in-flight preload). Both remove the disk assets. Resident start/stop is owned by the flashserver scheduler; the desktop only shows the state and calls the gateway for inference.


- Downloads are serialized: while a job runs, load/download actions are disabled. A forced preload of a resident model returns HTTP 409; unload it first.
- Progress (bundle sync, runtime, weights) shows the model id, phase, byte counts, and percentage; failed checksum downloads retry.
- Model size = Bundle + that model's runtime + weights + derived runtime cache. Weights are cached per actual source key `store/<source>/<repo>@<revision>-<hash>` and shared across bundle versions that resolve to the same key (totals de-duplicate by weights key); each bundle version has its own runtime directory and derived runtime cache. The model detail shows runtime-cache size/capacity with an over-capacity warning.
- Settings toggles domestic mirrors through `PATCH /api/v1/settings {"mirror":{"enabled":true}}` and cleans only the shared cache (downloads, base Python, uv, and cached model data from another device or unidentifiable legacy markers). Current model bundle, weights, runtime, and derived runtime-cache cleanup lives on the Models page. The storage panel shows that old-device model data as its own `stale_models` row and derived runtime caches as the `runtime_cache` rollup; both are already counted in the main storage areas (`runtime_cache` is included in `models`), so the rows are informational and the dialog adds `stale_models` to the shared-cache size instead of the total.

## UI acceptance test (Windows)

`tests/e2e/desktop/verify_desktop_ui.ps1` drives the real desktop window with Windows UI Automation (AccessKit) against a running `flashserver`; it does not use a mock API. It opens a temporary `LOCALAPPDATA` so the normal desktop connection state is untouched and removes that temporary state on success, failure, or timeout.

`python scripts/test.py desktop` is the supported entry point. By default it runs the `windows-wsl` target (the only auto target implemented today; native Windows/Linux targets are reserved) and provisions the disposable daemon automatically:

- `tests/e2e/desktop/run_desktop_acceptance.py` cleans stale run state from earlier interrupted runs, builds missing/stale Linux `flashcli`/`flashserver` dev binaries from the current tree, and creates an isolated per-run home with overlayfs on top of a prepared read-only base home inside the disposable test WSL distro (`FLASHCLI_DESKTOP_BASE_HOME`, default `/root/.flashcli/desktop-acceptance-base`). The base home must contain cached serve models/bundles/runtimes; it is never mutated.
- It starts the current `flashserver` on a free loopback port with the current `flashcli` and `FLASHCLI_HOME` set to the run overlay. If WSL cannot reach FlashHub directly, the harness starts a temporary host loopback HTTP proxy and points the daemon at it; if WSL reaches FlashHub directly no proxy is started.
- It discovers cached serve model ids from `GET /api/v1/models` (or uses `FLASHCLI_DESKTOP_MODELS`; bundle refs are ignored) and runs the flows. The full default flow needs three models (first two = scheduler/UI pair, third = disposable unload model); set `FLASHCLI_DESKTOP_MULTI=0` for the single-model UI flow when the base home has only one/two models.
- On success, failure, timeout, or cancellation it stops the daemon and child processes, unmounts/removes the per-run overlay/home, closes the proxy and port, verifies the port is closed, and terminates the disposable test distro. Re-running is safe and does not reuse mutable daemon/app state.

The explicit disposable-daemon mode remains supported by setting `FLASHCLI_DESKTOP_API_URL` (plus `FLASHCLI_DESKTOP_MODELS`, `FLASHCLI_DESKTOP_WSL_DISTRO`, `FLASHCLI_DESKTOP_WSL_HOME`) yourself; preflight then requires a disposable daemon with a disposable cache copy, never the user's host installation or the host runtime WSL distro (`flashserver_ubuntu`), and verifies the target rather than relying only on `/health`. The first model must be stopped before a full gate; the auto harness starts a fresh daemon.

```powershell
$env:FLASHCLI_DESKTOP_MULTI = "0"   # optional: single-model UI-only run
python scripts/test.py desktop
```

The release `desktop/target/release/flashcli-desktop.exe` must already exist (`cargo build --release --manifest-path desktop/Cargo.toml`).

Each flow is an independent desktop process with its own timeout (`FLASHCLI_DESKTOP_FLOW_TIMEOUT`, default 240 s): a flow that exceeds it is killed, reported as a failure, and the remaining flows still run. The default order is:

```text
preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler
```

- `preload` and `unload` run first and own the main model disk-cache lifecycle: preload repairs/resyncs the first model (including removing a weight file and re-pulling it); unload deletes the third (disposable) model.
- `models` (options) and `request` are read-only; `ui` and `app` never delete a model cache, but `app` installs/configures/uninstalls the real app state and `ui` saves scheduler settings. `ui` always cancels its unload dialog.
- `hub` is opt-in (`FLASHCLI_DESKTOP_HUB=1`); it removes and restores a weight file through a real FlashHub pull.
- `scheduler` is the multi-model resident/LRU/eviction flow. It runs last with `-NoUnload`, so it never deletes a cache; it may leave residents, which are cleaned up with the disposable daemon/home.
- `FLASHCLI_DESKTOP_MULTI=0` skips the scheduler and unload flows (and the third model requirement) for a UI-only run.

For a single focused run, call the script directly:

```powershell
powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_ui.ps1 `
  -ApiUrl http://127.0.0.1:8793 `
  -ModelRef xym/hunyuan_05b_instruct_rtx:1.0.0
```

The default `-UnloadMode Cancel` only opens and cancels the unload dialog. Use `-UnloadMode Graceful` or `-UnloadMode Force` against an **isolated cache copy** to exercise the real stop/delete paths (`Graceful` waits up to 30 s; `Force` cancels active requests).

The `desktop` profile runs independent scenarios, each in its own desktop process (`-Flow`):

| Flow | What it proves |
|------|----------------|
| `preload` | Resync confirmation (force only when the verify box is checked; the default FlashHub option re-resolves the recorded model-id form), a real repair pull (one weight file removed, then the detail `加载` button), and manual load by model name. |
| `models` | Unloaded model: detail → options (`恢复默认`/`保存`/close). |
| `unload` | Resident disposable model: unload dialog cancel; a real stop/delete with a non-cancel mode. |
| `app` | Real application lifecycle: list → select → install (daemon job; the external npm installer is skipped through the product's "skip script" path) → configure (first run) → configure (rerun) → uninstall → reinstall → configure → uninstall. The full-log dialog, setup dialog, and uninstall dialog are all clicked. |
| `ui` (default) | All five tabs, overview cards and layout, apps list/search/refresh, use/info/model-log dialogs, resident cleanup exclusion, unload graceful/forced choices, FlashHub controls, service-log page and clear, settings controls (asserting no quit-client button), theme switch, cache dialog, and return to overview. |
| `hub` | Real FlashHub search, copy, preload/unload, and the detail dialog, plus the multi-connection download path. Heavy and requires a device-bound catalog (an unbound device lists no models); enable with `FLASHCLI_DESKTOP_HUB=1`. |

The app flow uses `xym/openhands` (its default model must be cached). Set `FLASHCLI_DESKTOP_APPS=0` to skip it. Native save dialogs and service stop/autostart/firewall changes remain manual because they modify the host or open native dialogs. The device-info **刷新设备 ID**, **确认刷新设备 ID**, and **取消** controls are declared `not-reachable` in `tests/e2e/desktop/button_coverage.json` because they delegate host identity refreshes through the local Agent and setup binary; the preview, unchanged-skip, confirmation, and apply paths are covered by the Rust and Go setup/Agent tests instead of the shared desktop acceptance daemon.

The multi-model resident/eviction/scheduler flow is part of the default `desktop` profile and runs last with `-NoUnload`. It exercises both models through the real 使用 → 请求测试 path and verifies both responses and resident status (or resource-driven LRU eviction when one 8 GiB card cannot hold both). It does **not** delete a cache; the separate unload flow owns that:

```powershell
powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_multi_model.ps1 `
  -ApiUrl http://127.0.0.1:8793 `
  -ModelRefs xym/ernie45_0p3b_rtx:1.0.0,xym/hunyuan_05b_instruct_rtx:1.0.0 `
  -NoUnload
```

## Startup parameters and LAN access

Per-model parameters come from the bundle's `serve_options` in `flashcli-bundle.json` (including v4 environment overlays), plus a port:

- Child serve processes always bind loopback (`127.0.0.1`); a saved LAN host is ignored because child endpoints are internal to the gateway.
- `port`: `0` picks any free port; fixed ports are checked for conflicts.
- Empty option values use bundle defaults; non-empty values are appended as `--flag value` to `flashcli serve`. Host-level `host`/`ip`/`port` entries are represented by the fields above and are not added twice.
- Values are stored in `$FLASHCLI_HOME/flashserver/serve-options.json` (the API and desktop share it; the CLI writes no serve options); saving takes effect on the next resident start.

Only the flashserver gateway (`addr`, `public_host`, optional `token`) is a LAN surface. To reach it from other devices:

1. Settings → WSL 资源 → 局域网访问 writes `networkingMode=mirrored` to `%USERPROFILE%\.wslconfig`.
2. The client requests UAC and allows the configured inbound TCP ports (empty = all TCP, e.g. `18000-18999`) on the Private/Domain profiles.
3. Applying restarts WSL and `flashserver`; residents are stopped and restart on demand.

The same panel edits `.wslconfig` `memory`/`processors`/`swap` (empty = WSL defaults: 50% RAM, all logical CPUs, 25% swap). `autoMemoryReclaim=gradual` is on by default: WSL returns idle page cache to Windows instead of holding it for the whole session (reusable pages, so a later model load may read them from disk again). These apply to every WSL2 distro and need a WSL restart. Mirrored networking requires Windows 11 22H2+. Public internet access additionally needs a Public-profile rule and router port forwarding; never expose the API without a token.

## Settings and files

The desktop is stateless for application/model data: installed apps, model readiness, install/job progress and logs are always read from flashserver (`/api/v1/*`) and kept in memory for display. These files only hold connection and UI preferences; the desktop never writes its own app/model database.

- Windows: `%LOCALAPPDATA%\flashcli-desktop\settings.json` — theme, firewall ports, stop-WSL behavior; `distro.txt` — the WSL distro the client controls (`flashserver_ubuntu`, or a legacy `Ubuntu`); `api-url.txt` — the daemon URL, including a non-default port.
- Linux: `~/.config/flashcli-desktop/settings.json` — theme, the one-time data-access decision, and the selected directories + read-only/read-write; the grant itself lives in the files' POSIX ACLs, not in this file; `~/.config/flashcli-desktop/api-url.txt` — an optional daemon URL. Without it the client reads `/etc/flashserver/api-url` and then falls back to `http://127.0.0.1:8790`.

### Data access (Linux)

`flashserver` runs as the dedicated `flashserver` system account, so it cannot read the signed-in user's files by default. On first launch a dialog asks once: the default is the whole home, **read-write**; the user can pick read-only, specific directories (each read-only or read-write), or skip. The same choice is available later in **设置 → 数据访问**. The desktop runs `setfacl` as the signed-in user; the daemon never changes permissions and only reports the result through the loopback-only `GET /api/v1/access/capabilities` and `POST /api/v1/access/check`. Granting is local-only: a desktop connected to a remote daemon hides the panel and must upload files instead.

Files created under a granted directory inherit the default ACL. Files moved in from elsewhere keep their own ACL, so re-apply the grant if a model reports `permission denied`. Only entries owned by the signed-in user are changed: root-owned leftovers from `sudo` (or an app extracted as root) are skipped instead of failing the whole grant. The setting survives package upgrades and runtime reinstalls (it is on the user's files); the desktop re-verifies it when the settings page opens and shows ✓/✗ per path. Revoking removes the entries immediately. ACLs require a filesystem that supports them (ext4/xfs/btrfs); exFAT/NTFS mounts do not. Granting a directory also lets a model (and any local API caller that can reference the path) read that content, so share the narrowest directory that works and avoid secrets; read-write additionally allows a model to modify or delete those files.

Theme is dark by default and applied at startup (independent of the Windows app theme). Service state and auto-start are independent: stopping never disables auto-start, and toggling auto-start never starts or stops the service.

Service start/stop and auto-start go through the local `flashserver-agent` first (Linux: `/run/flashcli/control.json`, mode `0640` group `flashcli`; Windows: `%LOCALAPPDATA%\flashcli-desktop\agent\control.json`). The desktop re-reads that file for every action because the Agent restarts with a new random port and token; it retries briefly on a connection failure or `401`. On Windows the "停止服务时同时关闭 WSL 发行版" checkbox is forwarded as `POST /v1/runtime/stop {"close_wsl":true|false}`; stopping always ends the keepalive, and only `close_wsl` terminates the distro. When the Agent is missing, stopped, wedged, or too old, the desktop falls back to `systemctl` (`pkexec` on Linux, `wsl.exe -u root` for the Windows WSL flavor) or `flashserver-setup --start-service`/`--stop-service` for native Windows, and to `flashserver-setup --enable-autostart` for auto-start; only the WSL fallback performs `wsl --terminate` itself or invokes `wsl.exe`. A user outside the `flashcli` group sees an explicit "re-login / usermod -aG flashcli" hint. A 5-second health watchdog keeps the displayed state accurate.
