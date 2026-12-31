# Architecture

**English** · [简体中文](architecture.zh-CN.md)

flashcli is the **distribution and runtime host** for FlashRT: it resolves bundle refs, fetches Model Bundles from FlashHub, preflights the host GPU environment, creates a bundle venv, caches weights, and calls `RunEngine` / `ServeEngine` from each bundle’s **`entry`**.

It does **not** implement model forward passes or CUDA kernels; those live in bundle modules such as `run.py` (and optional `flash_rt/` / `.so` files). A **native-only** bundle may instead drive a native model-runtime ABI with no Python entry (`entry.kind = native-abi|native-exec`; see [bundle_execution_abi.md](bundle_execution_abi.md)).

> **Go host.** The host CLI is a static Go binary under `go/` (module `github.com/aodianyun/flashcli/go`); the Python host was removed. `flashcli-bundle/` remains: it is the **protocol** + **infer** package installed into bundle venvs (`flashcli-bundle[infer]`). Execution backends (`entry.kind`) are specified in [bundle_execution_abi.md](bundle_execution_abi.md).

## Diagrams

![flashcli system architecture](images/architecture_overview.en.svg)

The system overview is intentionally coarse. The other diagrams are **step-level**: inputs, decisions, branches, state transitions, error/retry paths, and the component each step touches. Style rules: [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams).

| Diagram | Contents |
|---|---|
| [System overview](images/architecture_overview.en.svg) · [PNG](images/architecture_overview.en.png) | Clients (Desktop, installed apps, CLI), flashserver modules (gateway, scheduler, manager, management, apps, system/GPU), flashcli execution, Model Bundle + FlashRT, shared cache, FlashHub, weight sources |
| [flashcli model inference flow](images/flashcli_flow.en.svg) · [PNG](images/flashcli_flow.en.png) | `EnsureBundle` (local / marker / sync), manifest + preflight, weights, venv, CUDA userland, `inferexec`, bundle `load`/`predict`/`build_app`; native and script entries in the side note |
| [Application install/setup flow](images/app_lifecycle.en.svg) · [PNG](images/app_lifecycle.en.png) | Manifest/platform, AlreadyReady, `planned → install command → preparing → prepared → configuring → ready`, `setup_error`, uninstall/purge, desktop role; no app-owned model start/stop |
| [flashserver gateway and model scheduling](images/flashserver_gateway_flow.en.svg) · [PNG](images/flashserver_gateway_flow.en.png) | Auth, route ownership, model selection, disk/preload and capability gates, `Acquire`, `planLocked`/`placementFor` (`max_loaded=0`, runtime cell, VRAM + headroom, GPU count, CPU fallback, LRU/queue), resident start/health, lease, proxy, release |
| [FlashHub bundle and weights fetch/cache](images/flashhub_flow.en.svg) · [PNG](images/flashhub_flow.en.png) | build → pack → validate → manual upload, repo index, `EnsureBundle` (marker vs sync), venv/preflight, weights download/readiness, local cache and offline rules |

The overview is a hand-laid SVG. Every flow diagram is generated from a Graphviz source at `images/<name>.<lang>.dot`; the `.dot` file is authoritative. Rebuild with `python scripts/gen_architecture_diagrams.py`, then `dot -Tsvg <name>.<lang>.dot -o <name>.<lang>.svg` and `dot -Tpng -Gdpi=110 <name>.<lang>.dot -o <name>.<lang>.png`. Style requirements: [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams).

## Core principles

1. **Inference lives in the bundle** — the bundle owns **all model-specific logic**: the forward pass, preprocessing/postprocessing, modality shapes and dtypes, input/output semantics, and option→port mapping/defaults. flashcli is a **generic, model-agnostic driver**: it resolves the ref, prepares the environment, and invokes the bundle-provided interface — `entry` for `kind=python`, or the declared model-runtime ABI + manifest `native` block for `native-exec`/`native-abi`. **No model-specific constants, shapes, or preprocessing may live in the host** (`go/`).
2. **Bundle ref** — users pass `namespace/bundle:version`; `FLASHCLI_FLASHHUB_API` sets the API base.
3. **Manifest-first + split download** — fetch manifest → resolve the environment for this host → download common files plus only that environment's declared runtime directory → preflight the selected cell.
4. **Fixed Python ABI** — one venv per bundle (`python_abi`); CLI **re-execs** into that venv after prepare.
5. **Single Go host** — the host is a static Go binary; bundle venvs pip-install **`flashcli-bundle[infer]`** (never a host `flashcli` package).
6. **One command** — `flashcli run <ref>` chains sync → weights (host download if missing, including `post_pull`) → venv/deps → CUDA userland → offline inference in the bundle venv.
7. **One host cache layer** — `go/internal/host` is the single implementation of cache discovery, weights key/readiness, runtime IDs/paths, disk accounting, ref-path resolution, and cleanup. `flashcli` and `flashserver` are frontends: they parse input, call `host`, and format/transport results. They must not reimplement these checks.
8. **One caller-visible contract across operating systems** — every shared functional module exposes the same callable interface, result/error contract, and CLI/HTTP behavior on every supported OS. Callers and tests are written against that contract, never against `runtime.GOOS` or host layout details. OS mechanics (paths and executable suffixes, file modes/permissions, signals and process control, services/elevation, package provisioning, GPU/ABI probing) are implementation details behind build-tagged platform adapters and must not leak into shared policy logic or platform-independent tests. An unsupported capability uses the same call shape and returns a stable fail-closed error or explicit typed unsupported result.

### Where modules live (required reading)

**Host-only → `go/internal/`. Infer-only → `flashcli_bundle/infer/`. Both → `flashcli_bundle/` protocol.** Re-export is not an excuse to put single-layer logic in protocol. See [module_layers.md](module_layers.md).

### Cross-platform module boundary (required reading)

A functional module has one contract, with platform mechanics behind an adapter boundary:

- **Core/use-case layer:** OS-independent behavior and policy. It accepts explicit inputs and injected platform capabilities (filesystem/path rules, command runner, process/job controller, file-mode policy, service/package manager, hardware/ABI probe). It must not call `runtime.GOOS` to change a decision that is part of the public contract.
- **Platform adapter layer:** build-tagged or platform-suffixed implementations (`*_windows.go`, `*_linux.go`, `*_unix.go`, `*_other.go`) that perform the real OS calls and normalize them into the module's contract. Adapter selection belongs at the composition root, not in every caller.
- **Platform-only capabilities:** WSL management, Windows Job Objects, systemd, elevation, and similar facilities may exist only behind an adapter interface or a separate adapter package. Other OSes still see a stable unsupported result through the same call shape; shared callers do not branch on host OS.
- **Host facts are values, not ambient reads:** pass an explicit host/platform value or capability object into core functions and adapters. Ambient reads such as `runtime.GOOS`/`platform.system()` are limited to thin host-default entry points/constructors that construct those facts or select an adapter; they must not contain caller-visible policy. A pure function may be parameterized by an explicit OS/arch value so its behavior is table-testable for every platform on one host. Shared tests use injected facts/fakes and a guard rejects host-OS reads in test code.
- **Tests are callers:** shared and contract tests exercise the caller-visible module contract with explicit host facts or fake adapters, so the same test code runs unchanged on Linux and Windows. Business/feature behavior is never platform-specific and gets no OS-tagged copies or profile exclusions. Real-OS adapter tests are narrow integration checks allowed only at the syscall boundary; they must use the same contract expectations and never replace shared contract tests.

## Host CLI vs bundle infer (important)

`flashcli pull` / `bundle sync` / weight download run in the **Go host**. `flashcli run` / `serve` prepare the bundle, then either **re-exec** into the **bundle venv** (`python -m flashcli_bundle.infer`) for `entry.kind: python`, or drive a **native** backend for `native-exec` / `native-abi`.

| What | Where it lives | Installed how |
|------|----------------|---------------|
| `flashcli` CLI (pull, sync, doctor) | Go binary on PATH (`go/`) | `install.sh` |
| **`flashcli-bundle`** (protocol) | Host (build/dev) | `flashcli-bundle/` source |
| **`flashcli-bundle[infer]`** | Bundle venv only | `venv.Ensure` → pip (`FLASHCLI_BUNDLE_PIP_SPEC` / repo / local checkout) |
| Bundle inference stack (torch, transformers, …) | `~/.flashcli/runtimes/<id>/venv/` | From `flashcli-bundle.json` → `python_dependencies` |
| Bundle venv infer entrypoint | Same bundle venv | `python -m flashcli_bundle.infer` — **no** host package |

**Dependency isolation:** the host never installs into the bundle venv except `flashcli-bundle[infer]` and manifest `python_dependencies`. Weight download runs on the **host** only; the bundle infer subprocess resolves cached or bundle-local paths only (`HF_HUB_OFFLINE=1`).

## Shared host and service modules (CLI + flashserver)

`flashcli` (CLI) and `flashserver` (resident daemon) are two frontends over the same on-disk state. **Any behavior needed by both MUST be implemented once in a shared package and called from both**; a second implementation in `go/internal/cli` or `go/internal/server` is a defect, even if the two copies agree today. A `—` in the CLI column means the module is server-only and is exposed through flashserver/desktop.

| Capability | Shared API | CLI use | flashserver use |
|------------|------------|---------|-----------------|
| Pull / runtime + venv preparation / weights / readiness | `host.Pull`, `host.EnsureRuntime`, `host.EnsureRuntimeForRun`, `host.ResolveWeights`, `host.ModelReady` | `flashcli pull`, `run`/`serve` | `/api/v1/models/preload`, app prepare, Manager |
| Serve log name / tail / readiness | `modelrun.LogName`, `modelrun.TailLines`, `modelrun.WaitHealthy` | — | `/api/v1/logs`, Manager/scheduler |
| App manifest / installed list / install / setup / state | `apps.Service` (`Manifest`, `Installed`, `Install`, `Setup`, `Status`, `Uninstall`) | — | `/api/v1/apps`, gateway setup |
| Model id -> bundle ref + device-scoped alias cache | `modelref.Resolve`, `modelref.Cache` | — | `/v1` model resolution |
| Cache areas + unique allocated bytes | `host.Storage()` | `flashcli du` | `GET /api/v1/storage` |
| Cached bundle rows, sizes, readiness, runtime bytes | `host.ListBundleRows()`, `host.ListCachedBundles()` | `flashcli models list` (ref view) | `GET /api/v1/models` |
| Bundle derived runtime cache | `host.EnsureRuntimeCache`, `host.RuntimeCacheStatus*`, `host.RuntimeCacheDir`, `host.RuntimeCacheEnv`, `host.RuntimeCachePaths*`, `host.RemoveRuntimeCache` | `run`/`serve` admission + env, `models list/show`, `du`, `bundle clean --runtime-cache` | preload admission/env via `flashcli serve`, model rows/storage rollup, `models/clean` `parts` |
| Model-id view / cached refs / alias routing | `modelview.ListModels`, `modelview.ModelRefs`, `modelview.PreferredModelRef`, `modelview.PublicModelID` | — | `/api/v1/models`, Manager/scheduler |
| Bundle usability / serve capability | `host.BundleRootUsable`, plus `Serve`/`Capabilities` from `host.ListBundleRows` | `models list/show` | `GET /api/v1/models` |
| Weights key + readiness | `host.MarkerWeightsKey`, `host.WeightsInfo`, `host.WeightsCachedForMarker` | `models list/show` | `/api/v1/models` |
| Canonical ref/cache key | `host.RefCacheKey` | ref resolution | cleanup |
| Cleanup path selection + removal | `host.RefPaths`, `host.RuntimePaths`, `host.OrphanPaths`, `host.AllDataPaths`, `host.SharedCachePaths`, `host.RemovePaths`, `host.RuntimeCachePathsForRef` | `flashcli bundle clean`, `flashcli cache clean` | `/api/v1/models/clean`, `/api/v1/storage/clean` |
| Remove model cache | `host.RemoveCachedRef` (+ targeted `host.RemoveRuntimeCache`) | `bundle clean` semantics | `/api/v1/models/clean` |
| GPU / system probes | `gpu.Monitor`/`gpu.ProbeHost` (single authoritative GPU interface; in-process NVML fast path, process fallback, internal static metadata cache with fresh dynamic values), `gpu.HostMemory` (single host/shared memory + cgroup snapshot for CPU/RAM and unified-memory SoCs), `cpustat` (single host CPU model, physical/logical counts, frequency, counters, per-core usage, load average, and container CPU quota behind platform adapters), `hostinfo` (single host kernel-release/WSL facts), `preflight.DetectGPU` (adapter only), `host.EnsureSystemRequirements` | run/serve, models | Manager admission, scheduler inventory, `/api/v1/system`, device/GPU telemetry |

Rules:

- **Do not** add another marker walker, weights-readiness check, directory-size walker, cleanup path resolver, pull orchestration, log-name sanitizer/tailer, readiness loop, or app-state predicate under `go/internal/cli` or `go/internal/server`.
- Add the behavior once in the shared package, then expose it through both frontends. Presentation-only helpers (tables, colors, prompts) stay in the frontend.
- **Pull/prepare is one pipeline:** `host.Pull` is used by `flashcli pull`, `/api/v1/models/preload` and app preparation; `host.EnsureRuntime` is the runtime/venv preparation used by pull, and `host.EnsureRuntimeForRun` is the same step for an immediate Python exec by `flashcli run`/`serve` (it keeps the `FLASHCLI_SKIP_VENV_SETUP`/`FLASHCLI_FORCE_VENV` handling). Both must stay aligned with the daemon's serve path (system requirements, protocol cache schema, CUDA).
- **Serve children** use `modelrun.LogName`/`modelrun.TailLines` for log file naming/tailing and `modelrun.WaitHealthy` for readiness. Serve logs live under the canonical `~/.flashcli/logs/serve` (config `log_dir` overrides); the daemon's `/api/v1/logs` reads the same name.
- **App install/setup/state predicates** live in `apps` (`Service.Manifest`, `Service.Installed`, `Service.Status`, `Registry`); the daemon and the desktop must not re-derive them.
- **Readiness is proven by pull:** `host.ModelReady` is the single local-cache readiness check, and `host.Pull` enforces it. App install/preload must call pull and must not add a parallel readiness check.
- **GPU telemetry is one probe service:** scheduler placement, Manager admission, device/GPU status, system snapshot, GPU history, doctor, and preflight host-identity detection all read the shared `gpu.Monitor`/`gpu.ProbeHost`/`gpu.ProbeSnapshot` path and its unified `Device`/`Snapshot` contract in [accelerator_runtime_standard.md](accelerator_runtime_standard.md). Unified-memory devices (for example NVIDIA GB10/Grace-class, AMD APUs, and Intel iGPUs) keep provider-reported GPU-usable memory when the adapter supplies it (native Windows Intel uses DXGI + Level Zero + WDDM shared-memory budget/usage; Windows+WSL Intel uses DXCore/D3DKMT limits and the DXCore memory-budget usage capped by WSL guest available memory; native Windows Intel Level Zero and guest ZE/SYCL capabilities are independently probed) and otherwise use the legacy cgroup-limited host pool from `gpu.HostMemory` (`MemTotal`/`MemAvailable`); CPU/RAM consumers read the same host snapshot. Dynamic memory is queried fresh; only slow-changing static metadata is cached inside the GPU module, with refresh and invalidation on device changes. Callers must not add another GPU cache, another host-memory probe, or per-endpoint `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo` calls in `go/internal/server`.
- **Host CPU facts are one probe service:** first-time device-identity initialization and hardware reporting (`device.HostFacts`), the inventory CPU row, CPU model, physical/logical counts, nominal MHz, total/per-core usage, load averages, and the container CPU quota all read `cpustat`; its build-tagged adapters own `/proc` and Win32 calls. The persistent `device_id` store is owned by `device`; flashserver and setup must use that shared store instead of re-deriving ids. Windows reads physical cores through `GetLogicalProcessorInformationEx`, per-core counters through `NtQuerySystemInformation`, nominal MHz from the CPU registry key, and reports load averages as an EWMA of busy logical processors on the same scale as Linux. Native Windows and macOS paths never depend on Linux `/proc` files, and callers must not add another CPU probe in `go/internal/server` or `go/internal/device`.
- **OS metadata and autostart state are shared contracts:** kernel-release/WSL detection goes through `hostinfo` (Linux `/proc`, native Windows false/empty, stable contract elsewhere), and autostart marker paths/read/write/status logic go through `autostart` for the installer, runtime Agent, and `/api/v1/system`. Frontends must not re-read `/proc/sys/kernel/osrelease`, `/proc/version`, or hardcode `/etc/flashserver/autostart` or native marker paths.
- **flashserver is authoritative for the desktop:** the desktop is a pure HTTP client. It keeps app/model/install/job data only in memory for display and must not persist its own copy; it keeps only client-side connection/UI preferences (`settings.json`, `api-url.txt`, `distro.txt`). It refreshes from `/api/v1/*` after actions and on reconnect.
- **One external model identity:** every flashserver request/response field, app manifest/config value, job target, scheduler row, and log selector uses the FlashHub **model id** (`namespace/model[:version]`). A resolved bundle ref is internal; `/v1` and management model operations reject it. The model-list payloads (`GET /api/v1/models` and the `/api/v1/ws` `models` snapshot) are the only API surfaces allowed to expose it, as the display-only `bundle_ref`; do not accept that field as input. The CLI is a bundle dev/test tool: `run`/`serve`/`pull`/`bundle sync`/`bundle clean` take bundle refs or local paths and never resolve model ids; `models list`/`models show` display only the bundle ref, and the CLI has no `app` commands. The local mapping is `(model_name, version, device_tag) -> bundle_ref`: a versionless id means latest, a versioned id is exact, one identity has one active ref, and `repo` is only an advanced resolution hint. Preload and model-id resolution are local-first: the device-scoped alias cache and the current device's cached markers are checked before the FlashHub catalog (versioned id exact, versionless id latest cached version), and only a real miss or explicit resync queries FlashHub; a failed device report, an unbound device, or a catalog outage never makes a locally cached model unavailable. Clean is version-scoped (versionless = all versions); resync may replace the ref for the same identity.
- **Isolation:** the daemon may wrap a shared service with a Launcher/Stopper (for example owner-aware Manager admission), but the lifecycle logic itself stays in `apps`; the CLI must not grow a parallel copy.
- **Scope — only genuinely common behavior is shared.** Do **not** force frontend-specific behavior into a shared package or make one frontend emulate the other. Keep the following in the respective frontend:
  - CLI: flags, prompts, human-readable tables/colors, single-process launch behavior.
  - flashserver: HTTP/auth/jobs/websocket, Manager slot/VRAM/owner admission, restore scheduling, telemetry/GPU history.
  - desktop: all UI, dialogs and local app/installer execution.
  - Adapters (Launcher/Stopper/Log hooks) may differ between frontends.
- **Decision test:** share it only if both frontends must make the **same decision about the same on-disk state or model readiness** (cache key, weights readiness, pull/prepare steps, serve log name/readiness, app state). If it is orchestration, scheduling policy, UX, or presentation, keep it in the frontend.
- `flashcli cache clean` removes the shared cache group (`cache` + base Python + uv/m314dl). The API target `cache` additionally removes `stale_models`; the CLI has no device identity and deliberately leaves model data to `flashcli bundle clean` / flashserver. Shared cache clean never removes derived bundle runtime caches (`models/derived`), which are model data. Model data/runtimes/derived caches use `flashcli bundle clean` / `/api/v1/models/clean`; shared weights/runtime are reference-counted and kept, while derived caches are per bundle ref/version. Disk accounting and ref-path selection are shared in `host`.
- **Guard:** `go test ./internal/architecture/...` fails on the mechanical re-introductions (direct `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo`, low-level `gpu.Probe`/`gpu.ProbeAMD`/`gpu.DetectAMD` outside `gpu`, `/proc/meminfo`/`/sys/fs/cgroup/memory`, `/proc` CPU/load/cgroup reads outside `cpustat`, kernel/WSL reads outside `hostinfo`, autostart marker paths/content outside `autostart`, log-name `NewReplacer`, `filepath.Walk*`, `.flashcli_download.incomplete`). Frontend guards cover the vendor-tool/log/cache/download patterns in `cli`/`server`/`preflight`/`device`; the platform-contract guard walks every non-test Go file under `go/internal` for the `/proc`, autostart, and low-level GPU patterns and exempts only the owning package. Add a pattern there when a new class of duplication is found.
- Tests: `go test ./...`; host tests cover accounting/cleanup/runtime-cache status and admission, CLI tests exercise `du`, `models list`, and `bundle clean` through the host functions. See [module_layers.md](module_layers.md).

**Protocol cache schema:** the venv fingerprint tracks only manifest `python_dependencies` — it does **not** track the `flashcli-bundle` git ref. When the on-disk cache layout changes (`flashcli_bundle.version.CACHE_SCHEMA_VERSION`), `venv.EnsureProtocolCacheSchema` upgrades `flashcli-bundle` in an existing venv **in place** (through the selected installer — `uv pip` by default, `pip` as the fallback — with `--upgrade --force-reinstall --no-deps`, from the same source) before re-exec, so old venvs keep matching the host's cache paths without a full rebuild (no torch/dependency reinstall). The same channel ships `flashcli-bundle` behaviour fixes: bump `CACHE_SCHEMA_VERSION` (and `venv.RequiredCacheSchema`) so existing venvs reinstall the package on the next run; the reinstall uses the same resolved spec (packaged wheel, local source tree, or pinned git ref), so that source must remain available.

## Local service stack (desktop, `flashserver`, `flashserver-agent`, `flashserver-setup`)

Four components ship together. None of them duplicates cache logic: they call `flashcli` or the shared `host` functions described above.

| Component | Source | Role |
|-----------|--------|------|
| `flashserver` | `go/cmd/flashserver`, `go/internal/server` | Resident scheduler and local console: OpenAI gateway (`/v1`), management API (`/api/v1`), disk preload/unload, resident start/stop, GPU-aware admission, job queue, per-model serve logs, `GET /health`, `/docs`, `/openapi.yaml`; embeds the console UI (`go/internal/server/web` at `/`, `go/internal/server/console` at `/console/`; `FLASHCLI_WEB_DIR` overrides it) |
| `flashserver-agent` | `go/cmd/flashserver-agent`, `go/internal/runtimecontrol` | Loopback-only control plane for host installers and the desktop: status, install with progress, start/stop/restart/autostart, logs and SSE events. Holds the cross-process runtime lock and drives `flashserver-setup`; exposes unauthenticated `/health`; writes the endpoint file (`/run/flashcli/control.json`, `0640` group `flashcli`; Windows `%LOCALAPPDATA%\flashcli-desktop\agent\control.json`). Windows selects the native adapter (one per-user `flashserver.exe` owned by a kill-on-close Job Object) or the WSL adapter (`--backend wsl`) |
| `flashserver-setup` | `go/cmd/flashserver-setup`, `go/internal/setup` | Installer backend. Linux writes `/etc/flashserver/config.json` + `flashserver.service`. Windows native (default, current user, no admin) installs binaries under `%LOCALAPPDATA%\Programs\flashcli-server`, config under `%LOCALAPPDATA%\flashcli-desktop\config.json`, Agent state under `agent\`, and a hidden `wscript` wrapper in the HKCU Run logon entry; `flashserver-setup --backend wsl` imports/uses the `flashserver_ubuntu` WSL2 distro, systemd and the `flashserver-wsl` logon task, and provisions/verifies the Intel GPU compute plus SYCL runtime inside the FlashServer-owned distro when Windows exposes an Intel GPU. Also `--start-service` / `--stop-service`, `--enable-autostart` / `--disable-autostart`, `--uninstall` (`--purge-*`), `--dry-run`, `--progress-file` for the UI |
| Desktop client | `desktop/` (Rust, egui/eframe) | Windows/Linux GUI: talks only to the daemon's HTTP API and `/api/v1/ws`, and starts/stops the service through the Agent/`flashserver-setup` (native Windows), WSL, or systemd; it never reads cache internals. Native Windows mode hides WSL-specific settings |

```mermaid
flowchart LR
  subgraph WIN[Windows packages]
    ISSN["flashcli-desktop-setup-windows-amd64.exe<br/>native, default, no admin"] --> CLIENT[flashcli-desktop.exe]
    ISSW["flashcli-desktop-setup-windows-wsl-amd64.exe<br/>Windows + WSL, admin"] --> CLIENT
    ISSN --> SETUP[flashserver-setup.exe]
    ISSW --> SETUP
    ISSN --> AGENT[flashserver-agent.exe]
    ISSW --> AGENT
  end
  CLIENT -- "HTTP + /api/v1/ws" --> SRV["flashserver :8790"]
  CLIENT -- "HKCU logon / setup" --> SETUP
  CLIENT -- UAC --> SETUP
  INSTALLER["host installer"] -- "control API" --> AGENT
  AGENT -- "drives setup" --> SETUP
  AGENT -- "start/stop/health (Job Object / systemd)" --> SRV
  SETUP -- "systemd unit / native HKCU logon + WSL task" --> SRV
  SRV -- "re-exec / serve" --> CLI[flashcli]
  CLI --> HOST[(~/.flashcli)]
  SRV --> HOST
```

`flashserver` never imports Python infer code: it prepares and serves models by running `flashcli`, so both frontends share one cache implementation. Its state lives under `$FLASHCLI_HOME/flashserver/` (`serve-options.json`, `preload.json`, `models.json`, `apps.json`); per-model serve logs live under `$FLASHCLI_HOME/logs/serve`. The HTTP contract is [openapi.yaml](../go/internal/server/openapi.yaml); user-facing behavior is [flashserver.md](flashserver.md).

### Data plane vs control plane

`flashserver` separates inference traffic from management traffic on one port:

- **Data plane `/v1/*`** — OpenAI-compatible gateway plus documented host-owned extension job APIs. Applications and the desktop send a FlashHub `namespace/model` id in `model`; bundle refs are internal and rejected. flashserver resolves the id to a concrete bundle ref internally. The scheduler preloads missing assets, starts/stops residents internally, holds a lease per active request, and proxies JSON/SSE/multipart/WebSocket traffic to a loopback child. Child endpoints and bundle refs are never returned to clients.
- Standard routes are host-owned and capability-gated. Any other `/v1/*` path is a **bundle-owned custom route** (`register_routes`): the gateway selects the model from the body or `?model=`, strips that selector, and forwards the method, path, body, SSE, and binary response unchanged. Custom paths are not capability-gated; the bundle decides whether the route exists. A custom route that uses the GPU is declared gated by `register_routes` (`(method, path)` for a request, `(method, path, "job")` for a job); the serve host then schedules it through the same FIFO queue and slots as standard inference routes. Standard paths overridden by `register_routes` keep their gating class automatically.
- **Host-owned extension job APIs** are documented, model-agnostic job routes such as audio/music generation. They follow the qualification rules in [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §4.1 and keep all category/model semantics in the bundle standards. They are capability-gated and reserved like standard routes; `register_routes` must not override them.
- **Control plane `/api/v1/*`** — management. Cache/model listings, disk preload/unload, jobs, applications, devices/scheduler telemetry, logs, and the management WebSocket.

Disk state (`absent → preloading → preloaded → unloading`) and resident state (`stopped → starting → ready ⇄ busy → draining → stopping`) are independent. Preload/unload are disk operations; resident start/stop is scheduler-owned. Automatic eviction only stops residents and never deletes assets. Each `flashserver modelserve` child is owned per platform (its own process group on Unix, a kill-on-close Windows Job Object on native Windows), a start is bounded by `resident_start_timeout_seconds`, and daemon shutdown stops HTTP, in-flight starts, and residents in that order (bounded, logged) before the process exits. The authoritative contract is [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) (zh-CN mirror alongside).

```mermaid
flowchart LR
  A["Apps / OpenAI SDK"] -- "/v1 standard + custom" --> G["OpenAI gateway"]
  D["Desktop"] -- "/api/v1/*" --> C["Management API"]
  G --> S["Scheduler (leases, placement)"]
  C --> S
  S --> M["Resident manager"]
  M -- "loopback only" --> P["flashserver modelserve children"]
  C -- "preload / unload (disk)" --> H[(bundle, weights, runtime)]
```


**Re-exec command** (inside bundle venv):

```text
# Unix
bundle_venv/bin/python -m flashcli_bundle.infer run|serve
# Windows
bundle_venv\Scripts\python.exe -m flashcli_bundle.infer run|serve …
```

The bundle venv does **not** prepend host `PYTHONPATH`. On Windows the interpreter is `bundle_venv\Scripts\python.exe`; Windows Python bundles use `.pyd` native extensions in the selected runtime cell, and `flashcli_bundle` registers runtime/torch/CUDA DLL directories (`os.add_dll_directory`) before loading them. `native-abi`/`native-exec` entries remain Linux-only and fail closed on Windows in this version. Implementation: Go `internal/{inferexec,nativeexec,nativeabi}` + `flashcli_bundle.infer` in `flashcli-bundle[infer]`.

Runtime selection is host-owned: `flashcli run`/`serve` (and flashserver's `modelserve` child, which uses the same path) resolve the v4/legacy environment in Go — including CUDA, AMD ROCm, and `match` fallbacks — then inject `FLASHCLI_RUNTIME_ENV_KEY` into the infer child, plus `FLASHCLI_RUNTIME_CUDA_TAG` for CUDA cells (including symbolic v4 fallback keys without a tag in their name). The tag comes from the selected canonical key or its manifest `match` declaration; the authorized host GPU probe is only a fallback when neither carries accelerator metadata. `flashcli_bundle.infer` treats those values as authoritative and validates the env key against the manifest; it performs no NVIDIA GPU probing. CUDA userland (`libcublas`/`libcudart` provisioning and preload for native `.so` files) and torch wheel index selection consume the injected tag. Direct `python -m flashcli_bundle.infer` invocation requires `FLASHCLI_RUNTIME_ENV_KEY` and, for CUDA cells whose key has no tag syntax, `FLASHCLI_RUNTIME_CUDA_TAG`.

### Do not (common mistakes)

- **Do not** prepend host `PYTHONPATH` or import a host `flashcli` package in the bundle infer process.
- **Do not** assume `flashcli` is pip-installable — it is a Go binary; only `flashcli-bundle` is Python.

During `activate_bundle()`, `PYTHONPATH` prepends the **bundle root** so `entry` and `flash_rt` import correctly.

## Boundary with FlashRT

| Responsibility | flashcli | Model Bundle |
|----------------|----------|----------------|
| Bundle ref / FlashHub | ✓ | |
| `flashcli-bundle.json` | | ✓ |
| FlashHub fetch / local `path` | ✓ | |
| bundle venv, PYTHONPATH, pip | ✓ | `python_dependencies` |
| OpenAI + Anthropic HTTP (`serve`) | ✓ | |
| `RunEngine` / `ServeEngine` | | ✓ |
| `flash_rt`, `*.so`/`*.pyd` | | ✓ |

flashcli does **not** pip-depend on `flash-rt`. `import flash_rt` is only valid after `activate_bundle()`.

## Data flow (`flashcli run flashcli-bundle/pi05_libero:1.0.5`)

```mermaid
sequenceDiagram
  participant U as User
  participant CLI as flashcli (Go host)
  participant FH as flashhub
  participant Pre as preflight
  participant W as weights
  participant Venv as venv
  participant CUDA as cuda.Ensure
  participant Infer as flashcli_bundle.infer

  U->>CLI: flashcli run flashcli-bundle/pi05_libero:1.0.5
  CLI->>FH: fetch repo index (if not synced)
  FH-->>CLI: files[] + download_url
  CLI->>FH: sync common files + declared runtime dir
  CLI->>Pre: env key + native cell + host ABI
  CLI->>W: ensure weights (+ post_pull/extra_pull)
  CLI->>Venv: create bundle venv + torch deps
  CLI->>CUDA: CUDA userland (SONAME + dlopen)
  CLI->>Infer: re-exec: bundle python -m flashcli_bundle.infer
  Note over Infer: bundle venv: flashcli-bundle[infer] only
  Infer->>Infer: activate + local checkpoint + RunEngine/ServeEngine/script
```

**Entry modes**: `engine` (default) loads `RunEngine`/`ServeEngine` and parses manifest CLI options; `script` passes argv through to the bundle entry script. The host consumes `--checkpoint` to override weight resolution and does not inject it into the engine argv.

**Backends**: `entry.kind` selects `python` (re-exec, above), `native-exec` (host spawns), or `native-abi` (host `dlopen`s). See [bundle_execution_abi.md](bundle_execution_abi.md).

**Resolution order**: local positional path (directory with `flashcli-bundle.json`) > synced bundle cache (bundle marker under `bundles/<cache-key>/`); FlashHub refs are synced via `bundle sync`.

**Runtime cell selection** (shared by `flashcli` and `flashserver`):

1. exact `environments` key for this host (`sm<sm>-cu<cuda>-<os>-<arch>-py<abi>` for NVIDIA, `gfx<arch>-rocm<tag>-<os>-<arch>-py<abi>` for AMD);
2. explicit `match` blocks on an environment (they may ignore the runtime tag);
3. scored fallback (`preflight.ScoreEnvKeyMatch`) over cells that agree on vendor/accelerator/OS/arch/Python, preferring the same runtime family. A cell never crosses vendors or gfx/SM architectures.

The host key uses the **driver's** CUDA capability from the shared GPU probe (`gpu.ProbeHost`: NVML with an `nvidia-smi` process fallback) before the installed `nvcc`. On AMD native Linux the ROCm tag comes from the same GPU module (`amd-smi`/`rocminfo`); on native Windows Intel support the architecture token and Level Zero runtime capability come from the platform adapter (DXGI + Level Zero + WDDM counters); on Windows+WSL the Linux adapter reads `/dev/dxg` via DXCore/D3DKMT and reports independently probed ZE/SYCL capabilities while keeping the `linux` OS segment. The FlashServer-owned WSL distribution is provisioned with the Intel guest runtime during Windows+WSL install/repair/upgrade. Native Linux Intel remains a follow-up adapter with the same `linux` OS segment. A cell that requires a newer runtime than the host reports is rejected instead of failing later at `dlopen`; explicit cross-architecture compatibility must be declared in the manifest, and a cell for a different SM/gfx architecture is never selected. AMD WSL is not detected (it uses `/dev/dxg`, not `/dev/kfd`).

## Weights cache: completeness vs readiness (offline guarantee)

Two independent checks, deliberately separated:

1. **Host — download completeness.** After listing the remote file set (and applying the bundle's `allow_patterns`), the host writes the **expected set** to `<weights_dir>/.flashcli_download.json` (`path`, `size`) **before** transferring files. A cache is complete only when every recorded file exists with its recorded size. The expected set is kept on failure, so the next attempt resumes missing/incomplete files. While a download is in progress or interrupted, `<weights_dir>/.flashcli_download.incomplete` is present. This is model-agnostic: it never encodes bundle-specific filenames. The main weights and every `extra_weights` destination have their own manifest.
2. **Bundle — readiness.** `flashcli-bundle.json` declares what the entry needs (`allow_patterns`, `require_any_patterns`, `require_norm_stats`); the host evaluates those rules only to decide whether the bundle is usable.

**Network policy — `run`/`serve` are local-first:**

- a **complete download manifest** → local verification + bundle readiness (no network);
- a manifest file that exists but cannot be parsed is **never** treated as complete; the host re-lists;
- when the manifest is missing or incomplete, `run`/`serve` auto-prepare (network) and resume the expected set; an explicit `flashcli pull` always re-lists the remote and rewrites the expected set, even when the local manifest is complete.

Therefore **once preparation succeeds** (bundle tree + weights + venv/deps), every later `run`/`serve` runs **offline**. Network is only needed when artifacts are missing, on an explicit `flashcli pull`, or when a protocol `CACHE_SCHEMA_VERSION` change requires upgrading the venv's `flashcli-bundle`.

A manifest that exists but is **incomplete is never accepted**, even if the lenient bundle readiness would otherwise pass; an interrupted download is resumed from the recorded expected set.

## Weight download transport (built-in + m314dl accelerator)

`go/internal/weights` owns the transfer layer; the Hub protocol (listing, resolve URLs, tokens, allow_patterns, manifests) stays unchanged.

- **Built-in downloader (always available).** Large files are split into 4 MiB ranges over HTTP/1.1 with up to 64 connections, a browser User-Agent, one redirect resolution, per-range part files for resume, and a stall watchdog. Small files and servers without Range support use one stream.
- **m314dl accelerator (optional).** `host` resolves `FLASHCLI_M314DL_BIN` → `PATH` → `~/.flashcli/tools/m314dl/<version>/` → on-demand provisioning (Gitee mirror then GitHub when domestic mirrors are on, GitHub then the Gitee mirror otherwise). The archive is verified against the pinned SHA-256 table in `go/internal/m314dl/m314dl.go`. It runs as `m314dl -rpc` on loopback with a random token; each file is one RPC job (`POST /add`, `GET /jobs`, `GET /jobs/{id}` for the full log, `POST /jobs/{id}/stop`).
- **Progress.** `go/internal/progress` aggregates the transfer into one line: files done/total, bytes, percent and the current rate (a 1-second windowed rate, not the run average). Both the CLI output and `flashserver` job events (`/api/v1/jobs`, SSE/WebSocket) carry it, so the desktop status card and job log show the same speed while weights download.
- **Failure messages.** Before a weight download starts, `weights` checks free space against the missing bytes. Transfer, extraction, and install errors go through `errs.Wrap`/`errs.HTTPHint`, which append a short remedy (free space, permissions, DNS/timeout, HTTP 401/403/404/429/5xx) while keeping the errno or status text. `flashserver` logs one line per failure and the desktop banner shows the first line, with the full detail in the log.
- **Fallback contract.** Any failure (unavailable, checksum, job error, stall) falls back to the built-in downloader for that file. The file stays in the normal `.incomplete` path, so a cancelled accelerator run resumes with m314dl and a failed one resumes with the built-in downloader. Resolution is attempted once per process; a model with many shards does not retry mirrors per file.
- **Mirror.** `scripts/mirror_m314dl.sh` mirrors the pinned release to the dedicated Gitee `aodiansoft/flashcli-tools` repository under `tools-m314dl-v<version>` (assets + `checksums.txt` + MIT `LICENSE` + `index.json`). Domestic mirrors on: Gitee first, then upstream GitHub; mirrors off: GitHub first, then Gitee. A missing mirror is not fatal.

## Bundle venv installer (uv)

Bundle venvs are created and installed with **uv** by default (per-model isolation is kept). uv is **not shipped** with flashcli: `uv.Ensure` resolves `FLASHCLI_UV_BIN` → `uv` on `PATH` → a previously provisioned copy, and otherwise provisions a pinned/current uv from the configured PyPI index (CN mirror) with sha256 verification into `~/.flashcli/tools/uv/<version>/`.

- Provisioning prefers the configured **PyPI index** (latest stable wheel, sha256-verified). If the index is unreachable it asks the **GitHub latest release**, then a pinned default, and downloads the **GitHub release** tarball (Linux) or zip (Windows), sha256-verified.
- `uv venv --python <base> --seed` creates the venv; `uv pip install --python …` installs `flashcli-bundle[infer]`, torch, and manifest deps. Protocol upgrades and CUDA userland installs go through the same installer.
- Manifest pip requirements describe installed distributions, which need not expose Python modules. A `python -I` probe returns a structured result from the target venv: distribution metadata and version must match, and every installed payload file listed by `RECORD` (Python modules, native libraries, licenses, and data) must exist inside the venv at its recorded size. This is installation-layout verification; runtime imports belong to the inference entry that actually loads a module.
- Installer commands with host-rendered output (non-quiet foreground `run`/`serve`, the CLI `pull` renderer, and flashserver/desktop jobs) run through a pseudo-terminal so uv emits byte/percentage progress even though its output is captured by `lineWriter`. Linux uses `script(1)` and Windows uses ConPTY. uv's wide multi-package progress table is aggregated into one short summary line with package count, bytes and percent. A foreground terminal updates that line in place (it never echoes the raw uv table) and repaints it once per second with host-measured elapsed seconds even while uv is quiet between frames (for example while unpacking a large wheel); sinks, redirected output and non-interactive logs receive sparse milestones. Quiet commands without a job and hosts where ConPTY is unavailable keep the normal pipe path with summary lines.
- `UV_CACHE_DIR` defaults to `~/.flashcli/cache/uv` (same filesystem as `runtimes/`, so uv **hardlinks** shared wheels and the heavy torch/CUDA layer is stored once); `UV_LINK_MODE=hardlink` is set on Unix and omitted on Windows.
- `FLASHCLI_VENV_BACKEND=pip` is an explicit escape hatch (deprecated) for environments where uv cannot run; the default `uv` fails clearly if uv is unavailable. Native bundles do not need uv.
- A crash can leave a partially written wheel in the uv cache. If uv reports an invalid/empty `WHEEL`, the host retries that install step with `--no-cache` and re-extracts the real wheel; the packaged bundle wheel is also validated before installation. No manual cache cleanup is needed to recover.
- After a venv is created it is offline-usable (uv is only needed when installing). `flashcli cache clean` removes only the shared cache (`~/.flashcli/cache`, base Python, uv/m314dl tools); it does not touch existing venvs, bundles, weights, derived runtime caches, or device-scoped `stale_models` data. `flashcli cache prune` prunes unreachable uv cache objects (conservative; `cache clean` fully clears the cache group).
- `flashcli bundle clean <ref>` removes only that ref's runtime; `--runtime-cache` removes only the ref's derived runtime cache (or all derived caches without a ref); `--all` also removes its bundle tree, weights, and derived cache. Shared weights/runtime stay while another cached ref references them (the remaining bundle markers are the reference count). `flashcli bundle clean` removes all runtimes; `flashcli bundle clean --all` resets all runtimes, bundles, models, and derived caches. Interactive cleanup prints the affected paths with sizes and asks `Continue? [y/N]`; `--yes` skips the prompt and its pre-delete size walk, printing paths only. CLI deletion also skips the before/after whole-storage accounting walk because it discards `freed_bytes`; API cleanup uses `host.RemovePaths` and keeps that accounting for its caller-visible result. CLI removal remains synchronous and reports `Removing... done/total (percent)` by filesystem entry (files and directories): an interactive terminal updates one line in place, while redirected output receives sparse 10% milestones. It returns only after all entries are physically removed.
- `flashcli bundle clean --orphans` removes stale bundle/model cache entries whose bundle marker `bundle_root` no longer exists, runtime dirs with no valid bundle root, and derived caches with no usable marker. Valid caches are untouched; use it after deleting a local bundle or a test cache.

## Local directories

```text
~/.flashcli/
├── install.env              # flashcli-bundle[infer] source: local checkout (source build) or repo/ref (release)
├── mirror.env               # written by install.sh --mirror (pip/HF/GitHub mirrors)
├── src/                     # --from-source checkout (build input; default ~/.flashcli/src)
├── python/                  # optional standalone Pythons for bundle venv base
├── python-runtime.env       # FLASHCLI_PY<abi>_BIN=… written when standalone Python is provisioned
├── flashserver/             # daemon state: serve-options.json, preload.json, models.json, apps.json
├── logs/                    # flashserver.log + per-model serve logs
├── runtimes/<id>/           # bundle venv + .runtime.json marker
├── bundles/<name>/<version>/.flashcli_bundle.json   # synced tree (shared by all environments)
├── cache/repo-index/        # FlashHub listing cache
├── cache/uv/                # uv package cache (default UV_CACHE_DIR)
├── tools/uv/<version>/      # provisioned uv binaries
├── tools/m314dl/<version>/  # provisioned m314dl download accelerator
├── models/store/<source>/<repo>@<revision>-<hash>/     # v4 shared per-selected-source weights store +
│                                                       #   .flashcli_download.json / .flashcli_download.incomplete
└── models/derived/<bundle-cache-key>/                  # bundle-owned derived runtime cache (injected as FLASHCLI_CACHE_DIR)
```

## Bundle layout (after sync)

```text
{bundle_root}/
├── flashcli-bundle.json
├── run.py                       # may also live inside the runtime directory
├── flash_rt/                    # optional
└── <runtime-dir>/               # declared by environments.<key>.runtime
    └── *.so / *.pyd             # loaded in place from the selected directory
```

> Native-only bundles omit `run.py` / `flash_rt/` and keep their C libraries under the selected runtime directory (for example `runtime/<runtime-dir>/substrate/`). Files outside all declared runtime directories are common and are downloaded for every environment.

See [model_bundle_standard.md](model_bundle_standard.md).

## Module map

See [module_layers.md](module_layers.md) for the authoritative host / infer / protocol package map and placement rules.

## Example refs

| Ref | capabilities |
|-----|--------------|
| `flashcli-bundle/pi05_libero:1.0.5` | `run` |
| `flashcli-bundle/groot_n16:1.0.1` | `run` |
| `flashcli-bundle/groot_n17:1.0.1` | `run` |
| `flashcli-bundle/qwen3_8b_nvfp4:1.0.0` | `run`, `serve` |
| `flashcli-bundle/qwen36_27b_nvfp4:1.0.0` | `run`, `serve` |
| `flashcli-bundle/qwen3_vl_8b_nvfp4:1.0.0` | `run`, `serve` |
| `flashcli-bundle/wan22:1.0.1` | `run` |
| `flashcli-bundle/higgs_audio:1.0.1` | `run` |
| `flashcli-bundle/pi05_libero_nexus:1.0.3` | `run`, `serve` |

## Related docs

- [module_layers.md](module_layers.md) — three-layer module ownership and import rules
- [model_bundle_standard.md](model_bundle_standard.md) — bundle ref + runtime flow
- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest and entry spec
- [bundle_execution_abi.md](bundle_execution_abi.md) — execution backends (`entry.kind`) and native contracts
