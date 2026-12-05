# flashserver: install and operations

<p align="right"><strong>English</strong> · <a href="flashserver-install.zh-CN.md">简体中文</a></p>

How to install, configure, run, and remove the resident scheduler. Start with
[flashserver.md](flashserver.md) for the overview.

## Install

### Windows installer

Use `flashcli-desktop-setup-windows-amd64.exe` (elevated). It drives
`flashserver-setup` behind a live progress page and then opens the desktop
client:

```text
[1/8] check/enable WSL2  → [2/8] register the distro → [3/8] enable systemd
[4/8] install Linux payload → [5/8] config + unit → [6/8] start service
[7/8] logon task + firewall rule → [8/8] wait for /health
```

A ready WSL runtime is reused without installing or upgrading it. If WSL is not
usable, Setup verifies that it is running as the interactive target user and
checks the Microsoft App Installer package, the `winget.exe` signature, and
the required WinGet options before installing the official WSL package from
the Microsoft Store. If WinGet cannot be safely started, Setup rechecks WSL
state before using the supported WSL CLI compatibility path. Once WinGet has
started, a timeout, nonzero exit, or uncertain package/runtime check is saved
as an unresolved install; Setup will not start a second installer until the
Store operation and WSL state have been checked.

WSL2 Windows features are queried separately with bounded PowerShell commands,
retries, and a read-only DISM fallback. Setup enables only features confirmed
disabled. A pending change requires a Windows restart and another installer
run; if feature state remains unknown, Setup stops without starting an
installer.

- Exit code **3** means Windows must restart; run the installer again afterwards.
  Re-running is idempotent and repairs the install without duplicating services.
- If Windows reserves `8790` (Hyper-V/WinNAT), setup picks the next free port and
  records the URL in `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`; the client,
  installer, and API docs read that file.
- New installs import the distro as `flashserver_ubuntu`; an existing `Ubuntu`
  that already has `/etc/flashserver/config.json` is reused. The active name is
  in `%LOCALAPPDATA%\flashcli-desktop\distro.txt`.
- New installs enable domestic mirrors and add the `FlashServer models` firewall
  rule (Private/Domain, all TCP by default).
- The error dialog points to the full trace at
  `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`. Per-run Store/WinGet
  diagnostics are saved beside it as `wsl-store-*.log`.
- Windows-side client state lives in `%LOCALAPPDATA%\flashcli-desktop`; an
  upgrade renames the legacy `%LOCALAPPDATA%\FlashServer` directory
  automatically. A clean install uses `%ProgramFiles%\flashcli-desktop`.

### Linux

```bash
sudo flashserver-setup
```

Installs `/usr/local/bin/{flashcli,flashserver}`, writes
`/etc/flashserver/config.json` and `flashserver.service`, enables it at boot, and
checks `/health`.

### CLI options

| Flag | Purpose |
|---|---|
| `--backend auto\|native\|wsl` | Default `auto` (native on Linux, WSL on Windows) |
| `--bin-dir DIR` | Use local unversioned build outputs (`flashcli` / `flashserver` or `flashcli-<os>-<arch>`) instead of downloading |
| `--wsl-dir DIR` | Move the WSL distro to another NTFS drive |
| `--distro-rootfs FILE` | Import a local rootfs tarball (offline) |
| `--progress-file FILE` | Machine-readable `[n/8]` lines + `DONE <code>` (0 ready, 3 restart, 2 error) |
| `--no-service` | Binaries + config only (containers, no systemd) |
| `--dry-run` | Print the plan, change nothing |
| `--uninstall` / `--purge-*` | See [Uninstall](#uninstall) |

## Configuration

```json
{
  "addr": "127.0.0.1:8790",
  "flashcli_bin": "/usr/local/bin/flashcli",
  "public_host": "127.0.0.1",
  "serve_host": "127.0.0.1",
  "log_dir": "/home/me/.flashcli/logs/serve",
  "max_loaded": 0,
  "vram_headroom_mib": 512,
  "idle_stop_seconds": 600,
  "resident_start_wait_seconds": 10,
  "queue_timeout_seconds": 30,
  "queue_max": 16,
  "auto_pull": true,
  "cpu_fallback": "no-gpu-runtime"
}
```

- `max_loaded=0` (the default) means no slot limit: admission is driven by GPU
  and CPU resources. A start is admitted when a compatible GPU has
  `resources.min_vram_mib` plus `vram_headroom_mib` (default 512,
  override with `FLASHCLI_VRAM_HEADROOM_MIB`) free. Bundles with a `resources`
  block must declare `min_vram_mib` for a GPU runtime; legacy bundles without a
  declaration reserve a conservative 6144 MiB instead
  (`FLASHCLI_VRAM_HEADROOM_MIB=0` disables the reservation). The slot limit,
  when configured, still counts starting models. Applications call the gateway
  and share the same scheduler.
- `idle_stop_seconds` (default 600) stops residents with no leases;
  `queue_timeout_seconds`/`queue_max` bound waiting; `auto_pull` (default true)
  preloads an absent model in the background; `cpu_fallback` is
  `no-gpu-runtime` (default) or `disabled`.
- WSL defaults: `addr=0.0.0.0:8790`, `public_host=localhost`. `serve_host` is
  legacy and ignored: child serve processes always bind loopback and are reached
  only by the gateway. Windows reaches the service through localhost forwarding.
- `token` is optional. When set, every path except `/health`, `/`, `/docs`,
  `/ui/*`, and `/openapi.yaml` requires `Authorization: Bearer <token>` or
  `X-Flashcli-Token`. The gateway strips the client token before forwarding.
- Mirrors: `PATCH /api/v1/settings {"mirror":{"enabled":true}}` (or the desktop toggle) writes
  `~/.flashcli/mirror.env` (Aliyun pip, hf-mirror, gh-proxy, Gitee, SJTU torch)
  and applies to new downloads without restarting the service.

## Service lifecycle

On load, `flashserver` starts `flashcli serve <ref> --port <allocated>` on
loopback (`--host` is always `127.0.0.1`; a saved LAN host is never used for the
child) and waits for `/health` before reporting `ready`; unload/shutdown stops
the child.

Linux uses a systemd unit. WSL uses systemd plus the `flashserver-wsl` logon task,
which starts the distro and keeps it alive with a hidden `sleep infinity` session
(otherwise WSL stops the idle distro after about a minute).

```powershell
flashserver-setup.exe --stop-service        # stop service, disable auto-start
flashserver-setup.exe --disable-autostart   # keep running, disable auto-start
flashserver-setup.exe --enable-autostart    # enable auto-start, keep state
flashserver-setup.exe --start-service       # enable auto-start and start
```

Service state and auto-start are independent: stopping never disables auto-start,
and toggling auto-start never starts or stops the service. `/api/v1/system` reports
the current auto-start state (`enabled`, `disabled`, `unknown`).

### Restart behavior

On service start, `flashserver` resumes the previous session:

- models loaded from the 模型 page are reloaded (the set is recorded in
  `~/.flashcli/flashserver/models.json`; a model that fails now stays in the
  file and is retried on the next start);
- applications keep their stored setup state; they never start models on
  restart. The scheduler starts residents on demand when a `/v1` request uses
  their bundle ref.

Restores run in the background and sequentially, so a slow model does not block
the HTTP API; an app restore failure is logged and marks the app `failed`.
Auto-start only controls whether the service starts at boot — the client
application itself (WorkBuddy, Grok CLI, …) keeps its own autostart.

## Uninstall

```bash
sudo flashserver-setup --uninstall          # keeps model caches and the distro
```

| Flag | Removes |
|---|---|
| `--purge-models` | `FLASHCLI_HOME` (bundles, weights, runtimes, caches) and the extracted `flashcli-bundle` |
| `--remove-cli` | `/usr/local/bin/flashcli` |
| `--purge-settings` | desktop settings and the installer log (`%LOCALAPPDATA%\flashcli-desktop`) |
| `--purge-distro` | the active WSL distro and its `ext4.vhdx` (all data inside; WSL only) |

The Windows uninstaller offers the same four cleanups plus select-all; a silent
uninstall keeps everything. Uninstalling during load/start stops the service and
its jobs first (cached state resumes on the next install).

## Storage and networks

- **Disk location**: weights and runtimes live in the WSL `ext4.vhdx`, defaulting
  to a sibling of the install directory (`%LOCALAPPDATA%\flashcli-desktop-wsl` under
  `Program Files`). Deleting data does not shrink it: clean with `flashcli du` /
  `flashcli cache clean` / `flashcli bundle clean`, then compact with
  `wsl --manage <distro> --set-sparse true` or `diskpart`.
- **Ubuntu distro download**: the default `flashserver_ubuntu` distribution is
  imported from the official Ubuntu 24.04 rootfs using `wsl --import`. The
  Tsinghua and USTC mirrors are tried before `cloud-images.ubuntu.com`; use
  `--distro-rootfs FILE` for offline installs. For a custom distro name, setup
  uses `wsl --install -d` first and falls back to the same rootfs if it fails
  or makes no progress for 90 seconds.
- **Ports**: the daemon is local-only by default. LAN/public access needs mirrored
  networking and firewall ports — see
  [flashserver-desktop.md](flashserver-desktop.md#startup-parameters-and-lan-access).

## Troubleshooting

Inspect the running process inside WSL:

```bash
wsl -d flashserver_ubuntu
ps -ef | grep '[f]lashcli.*serve'
cat /proc/<pid>/cmdline | tr '\0' ' '; echo   # NUL-separated args
cat /root/.flashcli/flashserver/serve-options.json
journalctl -u flashserver -n 100 --no-pager
```

The service runs as root (`FLASHCLI_HOME=/root/.flashcli` unless `--home` was
used); the active distro name is in `%LOCALAPPDATA%\flashcli-desktop\distro.txt`.
Setup and daemon logs: `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` on Windows,
`~/.flashcli/logs` inside the distro.

Typical timings (RTX 4060 8 GB, ~100 Mbit/s): installer 4–6 s warm (5–15 min and
one reboot when WSL2 is missing); bundle sync ~46 s per 181 MiB; weights ~6–7 min
per ~7 GiB; Python + torch 2–5 min; model load ~40 s.
