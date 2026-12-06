# flashserver: install and operations

<p align="right"><strong>English</strong> · <a href="flashserver-install.zh-CN.md">简体中文</a></p>

How to install, configure, run, and remove the resident scheduler. Start with
[flashserver.md](flashserver.md) for the overview.

## Install

### Windows installers

Use `flashcli-desktop-setup-windows-amd64.exe` (elevated) for the desktop UI
plus the local runtime, or `flashcli-server-setup-windows-amd64.exe` for the
headless runtime. Both drive
`flashserver-setup` behind a live progress page. The UI variant opens the
desktop client after a successful health check; the headless variant does not
install or launch the client.

```text
[1/8] check/enable WSL2  → [2/8] register the distro → [3/8] enable systemd
[4/8] install Linux payload → [5/8] config + unit → [6/8] start service
[7/8] logon task + firewall rule → [8/8] wait for /health
```

- Exit code **3** means Windows must restart; run the installer again afterwards.
  Re-running is idempotent and repairs the install without duplicating services.
- If Windows reserves `8790` (Hyper-V/WinNAT), setup picks the next free port and
  records the URL in `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`; the client
  and installer read that file. The served `/docs` page uses its own static
  server URL.
- New installs import the distro as `flashserver_ubuntu`; an existing `Ubuntu`
  that already has `/etc/flashserver/config.json` is reused. The active name is
  in `%LOCALAPPDATA%\flashcli-desktop\distro.txt`.
- New installs enable domestic mirrors and add the `FlashServer models` firewall
  rule (Private/Domain, all TCP by default).
- The error dialog shows an ASCII-only log tail; the full trace is
  `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`.
- Windows-side client state lives in `%LOCALAPPDATA%\flashcli-desktop`; an
  upgrade renames the legacy `%LOCALAPPDATA%\FlashServer` directory
  automatically. A clean UI install uses `%ProgramFiles%\flashcli-desktop`; the
  headless installer uses `%ProgramFiles%\flashcli-server`.

### Linux

Desktop UI plus the shared runtime:

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
```

Headless runtime:

```bash
sudo apt install ./flashserver-linux-amd64.deb
```

The packages install the binaries, the bundled `flashcli-bundle` wheel, the
`flashserver` service user, `/etc/flashserver/config.json`, and the
`flashserver`/`flashserver-agent` systemd units. The standalone installer
remains available:

```bash
sudo flashserver-setup --agent
```

The UI and headless packages are mutually exclusive. The service account is
`flashserver`; its shared cache is `/var/lib/flashserver/.flashcli`.

If `127.0.0.1:8790` is already taken (another flashserver, a WSL mirror, or a
reserved port range), the Linux installer probes the next free loopback port
(`18790`, `28790`, `38790`, `48790`), writes the choice to
`/etc/flashserver/config.json`, and records it in the world-readable
`/etc/flashserver/api-url`. The desktop client resolves the API URL from
`FLASHCLI_DESKTOP_API_URL`, `~/.config/flashcli-desktop/api-url.txt`,
`/etc/flashserver/api-url`, then `http://127.0.0.1:8790`. If the port is taken
after installation, `flashserver` fails with an explicit "port is already in
use" message (see `journalctl -u flashserver`) instead of failing silently.

### Containers and hosts without systemd

The installer checks `/run/systemd/system`. If it is absent (typical Docker
container), it installs the binaries/config and skips the unit with a warning
instead of failing. The package also prints a prominent final banner with the
manual commands after setup. Installing the `systemd` package does not help: systemd
must be PID 1, which requires a systemd host/VM or a container recreated with
systemd as its init. Start manually:

```bash
FLASHCLI_HOME=/var/lib/flashserver/.flashcli /usr/bin/flashserver \
  --config /etc/flashserver/config.json
/usr/bin/flashserver-agent --listen 127.0.0.1:0 \
  --control-file /run/flashcli/control.json --service flashserver \
  --api-url "$(cat /etc/flashserver/api-url)"
```

The desktop UI also needs a display server; use a desktop VM or `xvfb-run` for
headless checks.

### CLI options

| Flag | Purpose |
|---|---|
| `--backend auto\|native\|wsl` | Default `auto` (native on Linux, WSL on Windows) |
| `--agent` | Install/upgrade the resident `flashserver-agent` control plane and its unit/task |
| `--bin-dir DIR` | Use local build outputs instead of downloading: `flashcli`/`flashserver` or `flashcli-<os>-<arch>`, plus `flashserver-agent-<os>-<arch>` when `--agent` is set and `flashserver-setup-linux-<arch>` on Linux |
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

Linux uses a systemd unit (`flashserver.service`; the optional control plane is
`flashserver-agent.service`). WSL uses systemd plus the `flashserver-wsl` logon
task, which starts the distro and keeps it alive with a hidden `sleep infinity`
session (otherwise WSL stops the idle distro after about a minute).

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
  their model id.

Restores run in the background and sequentially, so a slow model does not block
the HTTP API; an app restore failure is logged and marks the app `failed`.
Auto-start only controls whether the service starts at boot — the client
application itself (WorkBuddy, Grok CLI, …) keeps its own autostart.

## Repair and upgrade

```bash
sudo flashserver-setup repair                             # rewrite binaries/service/config
sudo flashserver-setup upgrade --target-version 1.1.0.20261204    # runtime upgrade
sudo flashserver-setup upgrade-agent                      # agent binary/unit only
sudo flashserver-setup upgrade --target-version 1.0.12.20261130 --allow-downgrade
```

`upgrade` downloads the requested release and refuses to go backwards unless
`--allow-downgrade` is set. The control Agent exposes the same runtime upgrade
as `POST /v1/runtime/upgrade`; `upgrade-agent` upgrades only the Agent binary
and unit, so a running Agent never replaces itself mid-request.

## Uninstall

```bash
sudo flashserver-setup --uninstall          # keeps model caches and the distro
```

| Flag | Removes |
|---|---|
| `--purge-models` | `FLASHCLI_HOME` (bundles, weights, runtimes, caches) and the packaged `flashcli_bundle-*.whl` under `/usr/local/share/flashcli` |
| `--remove-cli` | `<prefix>/bin/flashcli` (default `/usr/local/bin`; Linux packages install `/usr/bin/flashcli`) |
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
- **Restricted networks**: when `wsl --install` cannot reach the Store/GitHub (or
  makes no progress for 90 seconds), setup imports the official Ubuntu 24.04
  rootfs from Tsinghua/USTC mirrors (then `cloud-images.ubuntu.com`); use
  `--distro-rootfs FILE` for offline installs.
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
