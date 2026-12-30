# flashcli-desktop

Native desktop client for `flashserver`, built with Rust + [egui/eframe](https://github.com/emilk/egui). No WebView: the UI is rendered by egui through `eframe`, so the binary stays small and runs on Windows, Linux and macOS.

## Features

- Overview: GPU environment (driver + CUDA or ROCm on one row, used/total VRAM or unified memory, compute capability/gfx, torch, temperature, clocks, power) with a 0-100 utilization/VRAM chart, CPU info with a 0-100 usage chart, and compact two-row service/disk cards (disk title includes the total). A flat status bar shows GPU/VRAM/CPU/RAM percentages.
- Models: one page for local and FlashHub sources.
  - Applications: a dedicated 应用 page in the sidebar lists FlashHub apps as cover cards (cover image on top at its own aspect ratio, then name, version · domain and description; search + domain filter rows; 刷新 re-downloads every cover and failed covers retry on list refreshes), with a detail pane that shows everything the manifest and local state carry: publisher (`user.username`)/downloads/status, description, supported OS/arch vs this build, every platform install command (current one highlighted, script vs download page), dependency bundles with their serve options, install/prepare progress, local state and models, and the connection URL/api_key. Install/setup/uninstall go through `/api/v1/apps` (bundle preparation is part of install); 安装 opens a confirmation dialog that shows the install step and runs it on the client OS — a shell script, or an installer URL downloaded and executed (exe/msi on Windows, dmg/pkg on macOS; a plain page opens in the browser). Only after the application install succeeds does the daemon prepare the models; 跳过 prepares them without installing the app. Applications have no start/stop or running state: 安装 / 应用配置 / 卸载 are the only lifecycle actions, and 应用配置 only writes the gateway connection and runs the selected setup scripts. Progress (phase, percent, MiB/GiB, speed) streams into the detail pane and 查看完整日志 opens the full install log; per-model serve logs are under 模型 → 更多 → 查看日志 and the daemon journal is on the 日志 page.
  - Local: bundle/runtime/weight readiness, serve capability (run-only bundles are marked "仅 run"), separate bundle/runtime/weight sizes, total size, disk preload and scheduler resident state (starting/ready/busy/stopping) with active requests, async preload (bundle/runtime/weights) progress, row actions (使用 / 更多 → 详情 / 查看日志 / 重新同步 / 卸载), and multi-select cache cleanup (all cleanable rows selected by default; resident models are skipped). 卸载 can wait up to 30 s for active requests or force-stop immediately. "加载" prepares a model to the ready state; serving and the resident lifecycle belong to the flashserver scheduler, started on demand by gateway requests. Serve models offer one OpenAI-compatible request test inside the 使用 dialog. The 使用 dialog shows the model's gateway endpoint, the real OpenAI-compatible curl example, and the request test; API docs and the local console are in Settings → 关于.
  - FlashHub: nothing is listed until you search or pick a category. Rows show the model id, category, version/version-count, downloads and last update (hardware tags on hover), with equally sized 复制 (full model id), 预加载 (red 卸载 once cached, matching the Local tab) and 详情 (on-demand latest version, estimated size, file count, downloads, hardware). A model can be published by several repositories and organizations, so the list does not show one repository or publisher. A search with no matches shows "no results" (not a request failure). The Local tab shows "仅 run" and hides the start action for bundles without a serve entry.
- Logs: server `journalctl` tail or a specific started model's serve log (返回服务日志 switches back), a case-insensitive search box that filters the visible lines, "清空" for server logs (only lines after the clear are kept), and "另存为…" saves the full log via a native file dialog. Every line uses the same `YYYY/MM/DD HH:MM:SS` prefix; API calls use key=value fields (`host`, `method`, `status`, `path`, `duration`, `bytes`, `body`, `resp`) so the request/response is readable in one line.
- Settings: start/stop the daemon without elevation; enable/disable auto-start (UAC) through `flashserver-setup`; enable domestic mirrors (pip/HuggingFace/ModelScope/GitHub) for new downloads; clean the shared cache (download cache, base Python, uv) with per-item sizing; scheduler idle stop; dark/light theme (the saved choice is applied at startup regardless of the Windows app theme); under 关于, API docs, the local console, a 设备信息 dialog (device_id, gpu_model, FlashHub device-report fields; 刷新设备 ID previews the derived id, completes directly when unchanged, and asks for confirmation with notes before applying a changed id) and a License 设置 dialog that views, sets or clears the full License code and triggers a new report. There is no quit-client button in Settings. Model bundles/weights/runtimes are cleaned from the Models page (multi-select), not from Settings.
- API URL: reads `api-url.txt` from the per-user state directory (Windows `%LOCALAPPDATA%\flashcli-desktop`, Linux `~/.config/flashcli-desktop`; written by setup when the default port 8790 is reserved) and falls back to `http://127.0.0.1:8790`. The settings page shows the selected address.
- Copy actions (Serve address, usage example) show a result toast; the usage example is also selectable.
- Destructive actions (stop service, disable auto-start, unload model, and a changed-device-id refresh) require confirmation.
- Live data: WebSocket `/api/v1/ws` streams system, model, storage, mirror and job state; HTTP is used for commands, on-demand queries, and short-lived job/transition polling (never while a desktop job is already reporting progress).
- Load progress shows the bundle ref, current phase (bundle sync, Python runtime/venv, weights), file/byte counts and percentage. Checksum-mismatched downloads are retried. A completed load banner disappears after a few seconds.
- Downloads are serialized; load/preload actions are disabled while a job is active; the local row shows "加载中…" and the Hub row shows "预加载中…".
- Model size is Bundle + per-model runtime + weights. Weights are cached per source key `store/<source>/<repo>@<revision>-<hash>` and may be repeated across rows, while model totals de-dupe by weights key. Runtime directories are per bundle/version. Settings shows the grouped shared cache (downloads + base Python + uv); model bundles/weights/runtimes are cleaned from the Models page.

## Build (Windows)

Requirements: Rust MSVC toolchain (`rustup default stable-x86_64-pc-windows-msvc`), Windows SDK/MSVC build tools.

The release binary uses the Windows GUI subsystem, so it starts without a console window. `rfd` is used for the native "Save As" dialog.

```powershell
cd desktop
cargo build --release
# desktop/target/release/flashcli-desktop.exe (~4.7 MB)
```

`build.rs` embeds `build/icon.ico` (generated from `ui/icon.png`) into the executable; the window icon is loaded from the same PNG.

## Build (Ubuntu / Linux)

Requirements: Rust stable (1.81+), a C toolchain, and the eframe/rfd system libraries. On Ubuntu 24.04:

```bash
sudo apt-get install build-essential pkg-config libssl-dev libgtk-3-dev \
  libxkbcommon-dev libwayland-dev libx11-dev libxcursor-dev libxrandr-dev \
  libxi-dev libxinerama-dev libgl1-mesa-dev libfontconfig1-dev
cd desktop
cargo build --release
# desktop/target/release/flashcli-desktop
cargo test            # pure helper tests, no service/GPU required
```

Or build the `.deb` package (desktop client + shared runtime payload):

```bash
bash scripts/build_linux_package.sh --all
# dist/linux/flashcli-desktop-linux-amd64.deb
# dist/linux/flashserver-embed-linux-amd64.tar.gz
```

The UI `.deb` already contains the shared runtime payload and its `postinst` runs the bundled `/usr/lib/flashserver/flashserver-setup`, so installing it is sufficient. The `.deb` puts the binary in `/usr/bin`, the icon in the hicolor theme and the launcher in `/usr/share/applications`, so it appears in the desktop application menu. The window's Wayland `app_id` and the X11 `StartupWMClass` both use `flashcli-desktop`, so the dock/task switcher also uses the launcher icon:

```bash
sudo apt install ./dist/linux/flashcli-desktop-linux-amd64.deb
```

The embed tarball is the third-party integration package; see [docs/release_assets.md](../docs/release_assets.md).

The Linux build is a native client: it has no WSL settings. Service start/stop and auto-start go through the local `flashserver-agent` first (`/run/flashcli/control.json`, `0640` group `flashcli`); it falls back to `systemctl`/`pkexec` and `flashserver-setup` only when the Agent is unavailable, and updates `/etc/flashserver/autostart` the same way `flashserver-setup` does. Package installers handed out by apps are supported for Linux too: `.AppImage` is downloaded and executed, `.deb`/`.rpm` are installed through `pkexec`; `.exe`/`.msi` remain Windows-only and `.dmg`/`.pkg` macOS-only.

## Run / package

- Both Windows installers (native default and WSL) are produced by `scripts/build_windows_package.ps1` (client + Go assets + Inno Setup) and copy the binary to `{app}\flashcli-desktop.exe`, then open it after installation.
- Install the Linux UI `.deb` (it brings the shared runtime) or run the built binary directly and add `desktop/linux/flashcli-desktop.desktop` to your launcher.
- The Windows client looks for `flashserver-setup.exe` in `payload\flashserver-setup.exe`, `..\payload\flashserver-setup.exe` or next to itself; `FLASHSERVER_SETUP_BIN` overrides the path.
- Service control is platform-specific. The desktop first uses the per-user local Agent (`%LOCALAPPDATA%\flashcli-desktop\agent\control.json` on Windows, `/run/flashcli/control.json` on Linux), re-reading the endpoint because the port and token rotate on every Agent restart; it retries briefly on a connection failure or `401`. On native Windows it falls back to `flashserver-setup --backend native --start-service/--stop-service` and `--enable-autostart/--disable-autostart`. On the Windows + WSL flavor the stop checkbox is forwarded as `POST /v1/runtime/stop {"close_wsl":true|false}`; stopping always ends the keepalive, and only `close_wsl` terminates the distro. When the Agent is unavailable it falls back to `wsl.exe -d <distro> -u root systemctl ...` on the WSL flavor or `systemctl` through `pkexec` on Linux, and to `flashserver-setup --enable-autostart/--disable-autostart` for auto-start; only the WSL direct fallback runs `wsl --terminate` itself. Long operations use a modal progress overlay plus a result toast; the elevated console is hidden.
- Settings live in `%LOCALAPPDATA%\flashcli-desktop\settings.json` on Windows and `~/.config/flashcli-desktop/settings.json` on Linux (theme; Windows also stores `wsl_ports`/`stop_wsl`); a UTF-8 BOM is tolerated.

## Keyboard

- `Ctrl+T` — toggle dark/light theme.

## Cross-platform status

The UI, WebSocket client and HTTP client are platform independent. Windows and Linux (Ubuntu, native systemd) are supported: the Linux build hides all WSL elements and has no WSL dependency. macOS has no flashserver backend yet. Build on each OS with the platform Rust target.
