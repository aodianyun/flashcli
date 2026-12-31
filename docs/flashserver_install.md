# flashserver: install and operations

**English** · [简体中文](flashserver_install.zh-CN.md)

How to install, configure, run, and remove the resident scheduler. Start with [flashserver.md](flashserver.md) for the overview.

## Install

### Windows installers

Two installers are published; the default is native Windows and does **not** require or invoke WSL:

- `flashcli-desktop-setup-windows-amd64.exe` (default, current user, no admin needed for the default `%LOCALAPPDATA%\Programs\flashcli-server` location): installs `flashserver.exe`, `flashserver-agent.exe`, the bundled `flashcli-bundle` wheel, desktop client, and config (no `flashcli` CLI); model children run through `flashserver modelserve`. It registers the hidden `wscript.exe` wrapper in the current user's `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` logon entry; starts the Agent and daemon and waits for `/health`. The Agent owns the single per-user daemon in a kill-on-close Job Object; `flashserver` autostart is the separate per-user marker under `<server home>\flashserver\autostart`.
- `flashcli-desktop-setup-windows-wsl-amd64.exe` (Windows + WSL flavor, elevated): drives `flashserver-setup --backend wsl` behind a live progress page and opens the desktop client after a successful health check.

The two flavors have separate installer identities and cannot coexist; the other installer offers to uninstall the existing flavor first and optionally delete its data. The `flashserver-setup` CLI enforces the same rule for Windows install and repair by checking the installed-product record, its installed-flavor marker, and on-disk installation state; it refuses to mix flavors. Uninstall and service-control actions are not blocked. On the native flavor, `flashserver-setup --backend native` supports `--no-service`, `--start-service`, `--stop-service`, `--enable-autostart`, `--disable-autostart`, and `--uninstall` without elevation. A fresh native install keeps runtime data in the program directory `%LOCALAPPDATA%\Programs\flashcli-server`; upgrades from older native builds inherit the previous home (usually `%USERPROFILE%\.flashcli`) and keep using its caches without moving or deleting them. Client / Agent state stays in `%LOCALAPPDATA%\flashcli-desktop`.

The progress/WSL details below apply only when `flashcli-desktop-setup-windows-wsl-amd64.exe` (or `--backend wsl`) is used.

```text
[1/9] check/enable WSL2  → [2/9] register the distro → [3/9] enable systemd
[4/9] install Linux payload → [5/9] configure Intel GPU runtime → [6/9] config + unit
[7/9] start service → [8/9] logon task + firewall rule → [9/9] wait for /health
```

When Intel is the selected accelerator on Windows (an Intel adapter is present and no NVIDIA/AMD adapter is), step 5 makes the FlashServer-owned WSL distribution ready for Intel execution: it verifies `/dev/dxg` and `/usr/lib/wsl/lib/libdxcore.so`, installs the Intel GPU compute runtime (`intel-gpu-compute`) and the oneAPI SYCL runtime/probe (`intel-oneapi-compiler-dpcpp-cpp-runtime` plus the matching `intel-oneapi-compiler-shared-common-<version>`) from Intel's Ubuntu repositories, and verifies `libze_loader.so.1` plus a `sycl-ls` Level Zero GPU before continuing. The step is idempotent on repair/upgrade, requires network access and an up-to-date Windows Intel graphics driver/WSL, and never modifies a WSL distribution not owned by FlashServer. Missing bridge or failed verification fails the install instead of leaving an incomplete environment.

A ready WSL runtime is reused without installing or upgrading it. If WSL is not usable, Setup verifies that it is running as the interactive target user and checks the Microsoft App Installer package, the `winget.exe` signature, and the required WinGet options before installing the official WSL package from the Microsoft Store. If WinGet cannot be safely started, Setup rechecks WSL state before using the supported WSL CLI compatibility path. Once WinGet has started, a timeout, nonzero exit, or uncertain package/runtime check is saved as an unresolved install; Setup will not start a second installer until the Store operation and WSL state have been checked.

The interactive target-user check means Setup must run from that user's desktop session; a scheduled task, service, or agent session cannot provision WSL.

WSL2 Windows features are queried separately with bounded PowerShell commands, retries, and a read-only DISM fallback. Setup enables only features confirmed disabled. A pending change requires a Windows restart and another installer run; if feature state remains unknown, Setup stops without starting an installer.

- Exit code **3** means Windows must restart; run the installer again afterwards. Re-running is idempotent and repairs the install without duplicating services.
- If `[5/9] configure Intel GPU runtime` fails, check that the Windows Intel graphics driver and WSL are current (`/dev/dxg` and `/usr/lib/wsl/lib/libdxcore.so` must exist inside the dedicated distro), confirm the host can reach Intel's Ubuntu/oneAPI repositories, inspect `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`, and rerun Setup/repair; the step is idempotent and only targets the FlashServer-owned distribution. Provisioning is performed by Setup and is not controlled by `FLASHCLI_AUTO_INSTALL_SYSTEM`.
- If Windows reserves `8790` (Hyper-V/WinNAT), setup picks the next free port and records the URL in `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`; the client and installer read that file. The served `/docs` page uses its own static server URL.
- New installs import the distro as `flashserver_ubuntu`. An existing legacy `Ubuntu` is reused only when the recorded FlashServer distro marker or the legacy keepalive task identifies it and its WSL2 Guest probe succeeds. Its actual registered BasePath is kept. The active name is recorded in `%LOCALAPPDATA%\flashcli-desktop\distro.txt`.
- New installs enable domestic mirrors and add the `FlashServer models` firewall rule (Private/Domain, all TCP by default).
- The error dialog points to the full trace at `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`. `setup.log` holds the current run; earlier runs are archived beside it as `setup-run-*.log`. Per-run Store/WinGet diagnostics are saved in the same directory as `wsl-store-*.log`.
- Uncertain Store installation and Ubuntu import stages are recorded in `wsl-install-state.json`, `wsl-import-state.json`, and the machine `HKLM\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard` guard.
- Windows-side client state lives in `%LOCALAPPDATA%\flashcli-desktop`; an upgrade renames the legacy `%LOCALAPPDATA%\FlashServer` directory automatically. A clean WSL-flavor install uses `%ProgramFiles%\flashcli-desktop`; the native flavor defaults to `%LOCALAPPDATA%\Programs\flashcli-server`.

### Linux

Desktop UI plus the shared runtime:

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
```

Third-party applications embed the shared runtime with the `flashserver-embed-linux-<arch>.tar.gz` package; there is no separate headless installer. Extract the archive and run its `flashserver-setup` with `--bin-dir ./payload`.

The package installs the binaries (`flashserver`, `flashserver-agent`, setup), the bundled `flashcli-bundle` wheel, the `flashserver` service user, `/etc/flashserver/config.json`, and the `flashserver`/`flashserver-agent` systemd units. It installs no `flashcli` command; old `/usr/bin/flashcli` files left by previous packages are not removed. It replaces the legacy `flashserver` headless package, so an upgrade cannot leave two runtimes running. The packaged installer remains available for repair:

```bash
sudo /usr/lib/flashserver/flashserver-setup --backend native \
  --bin-dir /usr/lib/flashserver --prefix /usr --agent \
  --agent-control-file-mode 0640 --agent-control-file-group flashcli
```

The service account is `flashserver`; its shared cache is `/var/lib/flashserver/.flashcli`. The local control agent writes `/run/flashcli/control.json` as `0640 root:flashcli`. The package creates the `flashcli` group and adds `sudo` group members (and `$SUDO_USER`); group membership applies to new sessions, so log out and back in once after installation. Use `sudo usermod -aG flashcli <user>` for additional desktop users.

### Data access

Because the runtime is a dedicated account, it cannot read files in a user's home by default. On a local Linux desktop the **first-run dialog** (and later **Settings → 数据访问**) grants the account POSIX ACL access. The dialog defaults to the whole home, **read-write**; the user can choose read-only, specific directories (each read-only or read-write), or skip. The desktop runs `setfacl` as the signed-in user; `flashserver` never changes permissions and only reports the result through the loopback-only `GET /api/v1/access/capabilities` and `POST /api/v1/access/check`. The `acl` package is a package dependency. The decision is recorded once, so the dialog does not reappear; later changes use the settings page.

- The grant is written to the user's files, so it survives package upgrades and runtime reinstalls; the desktop re-verifies it when the settings page opens.
- Files created under a granted directory inherit the default ACL. Files moved in from elsewhere keep their own ACL, so re-apply the grant if a model reports `permission denied`.
- Only entries owned by the signed-in user are changed. Root-owned leftovers from a `sudo` command (or an app extracted as root) are skipped instead of failing the whole grant; such files may still be readable through their own permissions.
- ACLs require ext4/xfs/btrfs (or another ACL-capable filesystem); exFAT/NTFS mounts do not support them. `find -xdev` keeps the grant on one filesystem.
- This is a local-desktop feature: a client connected to a remote daemon does not show it and must upload files instead. Grant the narrowest directory that works: any client that can call the local API can reference the granted paths, and a model can read everything inside them. Read-write additionally lets a model create, modify, or delete those files (including hidden configuration), so prefer read-only or a dedicated data directory.
- Revoking the setting removes the ACL entries immediately.

AMD GPUs are supported on **native Linux only**. Install a ROCm runtime that supports the GPU's `gfx` target (`gfx1151`-class APUs were validated with ROCm 10.2), ensure `/dev/kfd` and `/dev/dri` are visible to the `flashserver` service account (add it to the `video`/`render` groups), and use a bundle with a `gfx...-rocm...` cell. AMD WSL is not supported yet.

If `127.0.0.1:8790` is already taken (another flashserver, a WSL mirror, or a reserved port range), the Linux installer probes the next free loopback port (`18790`, `28790`, `38790`, `48790`), writes the choice to `/etc/flashserver/config.json`, and records it in the world-readable `/etc/flashserver/api-url`. The desktop client resolves the API URL from `FLASHCLI_DESKTOP_API_URL`, `~/.config/flashcli-desktop/api-url.txt`, `/etc/flashserver/api-url`, then `http://127.0.0.1:8790`. If the port is taken after installation, `flashserver` fails with an explicit "port is already in use" message (see `journalctl -u flashserver`) instead of failing silently.

### Containers and hosts without systemd

The installer checks `/run/systemd/system`. If it is absent (typical Docker container), it installs the binaries/config and skips the unit with a warning instead of failing. The package also prints a prominent final banner with the manual commands after setup. Installing the `systemd` package does not help: systemd must be PID 1, which requires a systemd host/VM or a container recreated with systemd as its init. Start manually:

```bash
FLASHCLI_HOME=/var/lib/flashserver/.flashcli /usr/bin/flashserver \
  --config /etc/flashserver/config.json
/usr/bin/flashserver-agent --listen 127.0.0.1:0 \
  --control-file /run/flashcli/control.json --control-file-mode 0640 \
  --control-file-group flashcli \
  --service flashserver --api-url "$(cat /etc/flashserver/api-url)"
```

The desktop UI also needs a display server; use a desktop VM or `xvfb-run` for headless checks.

### CLI options

| Flag | Purpose |
|---|---|
| `--backend auto\|native\|wsl` | Default `auto` (native on Linux and Windows; Windows + WSL requires `--backend wsl`) |
| `--agent` | Install the resident `flashserver-agent` control plane and its unit/task |
| `--agent-control-file-mode` | Agent endpoint mode; default `0640` (`0600`/`0640`/`0644`) |
| `--agent-control-file-group` | Group that owns the endpoint on Linux; default `flashcli` |
| `--bin-dir DIR` | Local payload directory: `flashserver` or `flashserver-<os>-<arch>`, plus `flashserver-agent-<os>-<arch>` when `--agent` is set and `flashserver-setup-linux-<arch>` on Linux. Packages and embed archives pass it automatically |
| `--license-code CODE` | Optional FlashHub License code written to the flashserver config for device binding; omitted/blank preserves an existing configured value |
| `refresh-device-id [--preview\|--yes]` | Recompute the persistent `device_id` from the current environment with the frozen legacy derivation. `--preview` only reports whether it differs; `--yes` skips every mutation/restart when the derived id matches the stored id, otherwise replaces the store/unit and restarts only the target flashserver service (Windows+WSL rewrites the unit env and reloads/restarts that service, no WSL distro restart) |
| `--wsl-dir DIR` | Place a new distro at DIR; an existing FlashServer-owned `flashserver_ubuntu` can be moved after BasePath and ownership checks. An existing legacy or custom distro at another path is left unchanged and an explicit move request fails before WSL installation. If the VHDX is still held after a target-only terminate, the move requires `--allow-global-wsl-shutdown` |
| `--wsl-dir-default` | Installer-only: treat DIR as a suggestion for a new distro; reuse any existing owned distro at its registered BasePath |
| `--distro NAME` | Distribution name to prepare (default `flashserver_ubuntu`) |
| `--cancel-file FILE` | Installer-only: watch FILE and cancel the running setup when it appears |
| `--allow-global-wsl-shutdown` | Permit one global WSL shutdown only if a target-only move of a FlashServer-owned distro fails |
| `--reset-wsl-recovery --confirm-store-idle` | Manual WSL package recovery after checking Store activity; verifies the target SID, stored transaction, installer processes, AppX registration, WSL runtime and distro registration before allowing another attempt |
| `--distro-rootfs FILE` | Import a local rootfs tarball (offline) |
| `--progress-file FILE` | Machine-readable `[n/9]` progress lines + `DONE <code>` (0 ready, 3 restart, 2 error); `--dry-run` prints the setup plan instead of executing steps |
| `--no-service` | Binaries + config only (containers, no systemd) |
| `--dry-run` | Print the plan, change nothing |
| `--uninstall` / `--purge-*` | See [Uninstall](#uninstall) |

### WSL install recovery

After a timeout or an uncertain Store result, inspect `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` and the matching `wsl-store-*.log`. Check Store downloads, installed apps and Task Manager; wait for any deployment to finish. Run `wsl.exe --status` and `wsl.exe --list --verbose`, then rerun Setup if WSL is usable. For a confirmed idle Store with no usable runtime or registered target distro, run one of these commands from an elevated PowerShell shell as the same Windows user. The first name is the extracted release asset in the current directory; the second is the executable installed under the wizard's selected directory (shown here with the default desktop location):

```powershell
.\flashserver-setup-windows-amd64.exe --backend wsl --reset-wsl-recovery --confirm-store-idle
& "$env:ProgramFiles\flashcli-desktop\payload\flashserver-setup.exe" --backend wsl --reset-wsl-recovery --confirm-store-idle
```

The reset refuses active or unverifiable processes, a record from another user, AppX registration, a usable runtime, a registered target distro, and pending Ubuntu import. A same-user run ID mismatch is reconciled instead of blocking. It changes the recovery stage to `preflight-failed` and preserves transaction IDs and logs; it never unregisters a distro, removes a VHDX, or uninstalls WSL. If any check is inconclusive, preserve the records and investigate before retrying. On the WSL flavor `--uninstall --purge-settings` removes the client API URL but preserves WSL ownership, recovery records and logs; on the native flavor it also removes settings, config, Agent state and the HKCU logon entry while preserving logs. If Setup was interrupted during `wsl --import` and the record is stuck at `import-starting`, rerun Setup (not reset): an unregistered import whose target is empty is cleared automatically (the same proof covers `prepared`, `import-starting`, and `import-finished`), while a non-empty target is preserved for inspection. `--reset-wsl-recovery` intentionally does not clear import records. A `preflight-failed` stage is safe to retry because no installer was started; the per-user record still enforces the target SID. On a host without a usable WSL CLI, `--wsl-dir` can still stop at the directory preflight before the recovery-record check; any other unresolved recovery stage still requires inspection or `--reset-wsl-recovery`.

## Configuration

```json
{
  "addr": "127.0.0.1:8790",
  "license_code": "FH-XXXX-XXXX-XXXX-XXXX",
  "public_host": "127.0.0.1",
  "serve_host": "127.0.0.1",
  "log_dir": "/home/me/.flashcli/logs/serve",
  "max_loaded": 0,
  "vram_headroom_mib": 512,
  "idle_stop_seconds": 600,
  "resident_start_wait_seconds": 10,
  "resident_start_timeout_seconds": 120,
  "placement_wait_seconds": 120,
  "inference_wait_seconds": 30,
  "queue_max": 64,
  "inference_queue_max": 16,
  "non_gated_timeout_seconds": 30,
  "min_residency_seconds": 60,
  "starvation_seconds": 60,
  "switch_cooldown_seconds": 60,
  "auto_pull": true,
  "cpu_fallback": "no-gpu-runtime"
}
```

- `max_loaded=0` (the default) means no slot limit: admission is driven by GPU and CPU resources. A start is admitted when a compatible GPU has `resources.min_vram_mib` plus `vram_headroom_mib` (default 512, override with `FLASHCLI_VRAM_HEADROOM_MIB`) free. Bundles with a `resources` block must declare `min_vram_mib` for a GPU runtime; legacy bundles without a declaration reserve a conservative 6144 MiB instead (`FLASHCLI_VRAM_HEADROOM_MIB=0` disables the reservation). The slot limit, when configured, still counts starting models. `max_loaded` is also writable at runtime from the desktop settings page (`PATCH /api/v1/settings`); lowering it never stops a running model. Applications call the gateway and share the same scheduler.
- `idle_stop_seconds` (default 600) stops residents with no leases; `placement_wait_seconds` (default 120) bounds placement waiting; `inference_wait_seconds` (default 30) is injected into each resident as its inference wait; `queue_max` (default 64) bounds placement waiters; `inference_queue_max` (default 16) is injected into each resident as the serve-host FIFO queue bound; `non_gated_timeout_seconds` (default 30) caps requests that do not hold a slot; `min_residency_seconds`, `starvation_seconds`, and `switch_cooldown_seconds` (default 60) control busy-resident preemption; `auto_pull` (default true) preloads an absent model in the background; `cpu_fallback` is `no-gpu-runtime` (default) or `disabled`.
- `resident_start_timeout_seconds` (default 120) bounds one model start (process spawn + readiness). A slow model that needs longer reports `resident_start_failed` with the elapsed time and the child's last log line; raise this value for it. `resident_start_wait_seconds` (default 10) is only how long one request waits before it gets `503 model_starting` with a `Retry-After` that follows the expected time until ready (bounded by the remaining start budget).
- WSL defaults: `addr=0.0.0.0:8790`, `public_host=localhost`. `serve_host` is legacy and ignored: child serve processes always bind loopback and are reached only by the gateway. Windows reaches the service through localhost forwarding.
- `token` is optional. When set, every path except `/health`, `/`, `/docs`, `/ui/*`, `/console/*`, and `/openapi.yaml` requires `Authorization: Bearer <token>` or `X-Flashcli-Token`. The gateway strips the client token before forwarding.
- `management_auth` (default false, flag `--management-auth`) requires a login session on `/api/v1/*`; see [flashserver_api.md](flashserver_api.md#11-authentication). Setup rewrites this file on install, repair, and upgrade and keeps only `license_code` (plus `addr` on Linux and native Windows), so set `management_auth` again afterwards.
- `license_code` is optional. Set it in the config (or pass `--license-code` to setup/flashserver) to report it with the device identity and bind this device to the license's runtime group. It can also be set at runtime from desktop Settings or `PATCH /api/v1/settings` (`flashhub.license_code`), which persists an override and re-reports immediately. A blank config value falls back to `FLASHCLI_LICENSE_CODE`; repair/upgrade preserves an existing config value. The code stays in the mode-0600 config, is returned only by the loopback device-info diagnostics payload, and flashserver does not log it or send it in inference requests.
- Mirrors: `PATCH /api/v1/settings {"mirror":{"enabled":true}}` (or the desktop toggle) writes `~/.flashcli/mirror.env` (Aliyun pip, hf-mirror, gh-proxy, Gitee, SJTU torch) and applies to new downloads without restarting the service.

## Service lifecycle

On load, `flashserver` starts `flashcli serve <ref> --port <allocated>` on loopback (`--host` is always `127.0.0.1`; a saved LAN host is never used for the child) and waits for `/health` before reporting `ready`; unload/shutdown stops the child.

Linux uses a systemd unit (`flashserver.service`; the optional control plane is `flashserver-agent.service`). Both restart on any exit (`Restart=always` + `RestartSec=3`, with a `StartLimitBurst=10` / `StartLimitIntervalSec=300` cap so a crash loop stops retrying), and a requested `systemctl stop` is never restarted. A unit that hit the start limit is recovered by starting it again: `flashserver-setup` and the desktop runtime start/restart clear the failure state with `systemctl reset-failed` first. The Agent unit is additionally `Type=notify` with `WatchdogSec=30`, so a hung or crashed control plane is restarted without touching a running runtime. On shutdown the daemon stops HTTP, in-flight model starts, and residents in that order (bounded, logged) instead of leaving model children for systemd to SIGKILL. WSL uses systemd plus the `flashserver-wsl` logon task, which starts the distro and keeps it alive with a hidden `sleep infinity` session (otherwise WSL stops the idle distro after about a minute). The Windows Agent wrapper probes its `/health` endpoint and restarts a wedged Agent.

```powershell
flashserver-setup.exe --stop-service        # stop service, disable auto-start
flashserver-setup.exe --disable-autostart   # keep running, disable auto-start
flashserver-setup.exe --enable-autostart    # enable auto-start, keep state
flashserver-setup.exe --start-service       # enable auto-start and start
```

Service state and auto-start are independent: stopping never disables auto-start, and toggling auto-start never starts or stops the service. `/api/v1/system` reports the current auto-start state (`enabled`, `disabled`, `unknown`).

### Restart behavior

On service start, `flashserver` resumes the previous session:

- models loaded from the 模型 page are reloaded (the set is recorded in `~/.flashcli/flashserver/models.json`; a model that fails now stays in the file and is retried on the next start);
- applications keep their stored setup state; they never start models on restart. The scheduler starts residents on demand when a `/v1` request uses their model id.

Restores run in the background and sequentially, so a slow model does not block the HTTP API; an app restore failure is logged and marks the app `failed`. Auto-start only controls whether the service starts at boot — the client application itself (WorkBuddy, Grok CLI, …) keeps its own autostart.

## Repair and upgrade

```bash
# Linux: rewrite binaries/service/config from the packaged payload
sudo /usr/lib/flashserver/flashserver-setup repair --bin-dir /usr/lib/flashserver
```

Update the runtime by installing the new release package or installer; setup replaces the binaries and restarts the service. `flashserver-setup` has no standalone `upgrade`/`upgrade-agent` commands and the control Agent has no upgrade endpoint. Only the standalone CLI self-updates (and replaces its wheel):

```bash
flashcli upgrade
```

## Uninstall

```bash
sudo /usr/lib/flashserver/flashserver-setup --uninstall --prefix /usr  # keeps model caches and the distro
```

| Flag | Removes |
|---|---|
| `--purge-models` | `FLASHCLI_HOME` (bundles, weights, runtimes, derived runtime caches, shared caches) and the packaged `flashcli_bundle-*.whl` under `/usr/local/share/flashcli` |
| `--remove-cli` | legacy flag only; new packages contain no bundled CLI |
| `--purge-settings` | Native: remove remaining client settings/UI state; the runtime config, API URL, Agent state, and logon entry are removed by uninstall regardless. WSL: remove the client API URL only. Both preserve logs and WSL ownership/recovery records under `%LOCALAPPDATA%\flashcli-desktop` |
| `--purge-distro` | the active WSL distro and its `ext4.vhdx` (all data inside; WSL flavor only) |

The Windows uninstaller offers model-cache and settings cleanups (the WSL flavor also offers distro cleanup) plus select-all; a silent uninstall keeps model caches, remaining client settings, WSL ownership/recovery state, and logs. Native uninstall always removes the `HKCU\...\Run` logon entry, Agent state, config, API URL, and local autostart marker without touching WSL. Uninstalling during load/start stops the service and its jobs first (cached state resumes on the next install).

## Storage and networks

- **Native Windows disk location**: fresh installs keep bundles, weights, runtimes, and derived caches in the program directory (`%LOCALAPPDATA%\Programs\flashcli-server`, `FLASHCLI_HOME`); upgrades from older native builds inherit the old home (usually `%USERPROFILE%\.flashcli`). The persistent device identity lives at `%LOCALAPPDATA%\flashcli-desktop\device-id` and is shared by native Windows and Windows-managed WSL injection; it changes only when an explicit `flashserver-setup refresh-device-id --yes` finds a different derived id for the current environment (preview with `--preview`), and model/data purge removes it. This data is private to flashserver and not shared with a standalone CLI. Windows bundle venvs use `venv\Scripts\python.exe` and `.pyd` extensions; CUDA DLL directories are registered explicitly.
- **WSL disk location**: for the WSL flavor, weights, runtimes, and derived runtime caches live in the WSL `ext4.vhdx`, defaulting to a sibling of the install directory (`%LOCALAPPDATA%\flashcli-desktop-wsl` under `Program Files`). The device identity itself lives in the shared Windows-side `%LOCALAPPDATA%\flashcli-desktop\device-id` and is injected into the unit; re-running setup or recreating the distro keeps the same id. Deleting data does not shrink it: clean the data home (`/var/lib/flashserver/.flashcli` on fresh installs; older installs inherit `/root/.flashcli`) with a standalone `flashcli` installed in that environment or by removing cache entries, then compact with `wsl --manage <distro> --set-sparse true` or `diskpart`.
- **Ubuntu distro download**: the default `flashserver_ubuntu` distribution is imported from the official Ubuntu 24.04 rootfs using `wsl --import`. The Tsinghua and USTC mirrors are tried before `cloud-images.ubuntu.com`; use `--distro-rootfs FILE` for offline installs. For a custom distro name, setup uses `wsl --install -d` first and falls back to the same rootfs if it fails or makes no progress for 90 seconds.
- **Ports**: the daemon is local-only by default. LAN/public access needs mirrored networking and firewall ports — see [flashserver_desktop.md](flashserver_desktop.md#startup-parameters-and-lan-access).

## Troubleshooting

On native Windows, check the processes, control endpoint, and logs:

```powershell
Get-Process flashserver, flashserver-agent
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\agent\control.json"
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\agent\logs\flashserver.log" -Tail 100
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\logs\setup.log" -Tail 100
```

For the WSL flavor, inspect the running process inside WSL:

```bash
wsl -d flashserver_ubuntu
ps -ef | grep '[f]lashserver.*modelserve'
cat /proc/<pid>/cmdline | tr '\0' ' '; echo   # NUL-separated args
cat /var/lib/flashserver/.flashcli/flashserver/serve-options.json  # fresh installs; older ones inherit /root/.flashcli
journalctl -u flashserver -n 100 --no-pager
```

The service runs as root (`FLASHCLI_HOME=/var/lib/flashserver/.flashcli` for fresh installs, or the inherited old home such as `/root/.flashcli`); the active distro name is in `%LOCALAPPDATA%\flashcli-desktop\distro.txt`. Setup and daemon logs: `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` on Windows, `logs/` under the data home inside the distro (`/var/lib/flashserver/.flashcli/logs` on fresh installs; older installs inherit `/root/.flashcli/logs`).

Typical timings (RTX 4060 8 GB, ~100 Mbit/s): installer 4–6 s warm (5–15 min and one reboot when WSL2 is missing); bundle sync ~46 s per 181 MiB; weights ~6–7 min per ~7 GiB; Python + torch 2–5 min; model load ~40 s.
