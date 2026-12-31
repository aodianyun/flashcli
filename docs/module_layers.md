# flashcli module layers

Three runtime layers share one protocol package (`flashcli-bundle`). This document is the checklist for where code belongs and what each layer may import.

**English** · [简体中文](module_layers.zh-CN.md)

## Module placement rule (read this first)

**Ask who imports the module before choosing a home:**

| Used by | Lives in | Do not put in |
|---------|----------|---------------|
| **Host only** (Go `flashcli`) | `go/internal/` | `flashcli_bundle/` |
| **Infer only** (`flashcli_bundle.infer`) | `flashcli_bundle/infer/` | `flashcli_bundle/` protocol root |
| **Both host and infer** | `flashcli_bundle/` (protocol) | duplicated copies in host/infer |

```text
host only  → go/internal/
infer only → flashcli_bundle/infer/
both       → flashcli_bundle/ (protocol, dependencies = [])
```

**Re-export is not a reason to add protocol code.** Thin re-exports exist only for stable import paths. If only one layer needs the logic, implement it in that layer.

Within the Go host there is one more required split:

| Used by | Lives in | Do not put in |
|---------|----------|---------------|
| **Both** `flashcli` CLI and `flashserver` — cache discovery, weights key/readiness, runtime IDs/paths, disk accounting, ref-path resolution, cleanup | `go/internal/host` | `go/internal/cli`, `go/internal/server` |
| **One frontend only** — flag parsing, rendering, HTTP handlers, process spawning | `go/internal/cli` or `go/internal/server` | `go/internal/host` |

**Model-specific logic is never host-only.** The forward pass, preprocessing/postprocessing, modality shapes/dtypes, and option→port mapping/defaults belong to the bundle: a Python `entry`, or — for native kinds — the model-runtime `.so` plus the manifest `native` declarations / runtime port descriptors. `go/internal/` carries only **model-agnostic protocol plumbing** (e.g. building ABI payloads for ports the bundle declares). Hardcoding a model's constants, shapes, or preprocessing in the host is a bug.

**Protocol must not contain** (even with `dependencies = []`):

- Host-only: Hugging Face weight download, `huggingface_hub`, GitHub release download, standalone Python install/probe, FlashHub sync assembly, re-exec
- Infer-only: FastAPI/uvicorn, engine loader, HTTP serve stack, bundle Typer entry

**Shared orchestration allowed in protocol** (host/infer inject deps via callbacks):

- `activate_core.py`, `cache.py`, `post_pull.py`, resolve paths in `weights.py` / `resolve.py` — the Go host injects HF/ModelScope download and per-file `extra_weights` fetch.

**Host-only code** lives in `go/internal/` (Go). Examples: `weights` (HF/ModelScope download, `post_pull`), `flashhub` (sync), `venv`/`pythonprovision`, `inferexec`/`nativeexec`/`nativeabi`, `cli`.

## Layer overview

| Layer | Language / install | May import | Must not import |
|-------|--------------------|------------|-----------------|
| **Protocol** | Python `flashcli-bundle` (`dependencies = []`) | `flashcli_bundle.*` (except `infer`) | fastapi/uvicorn/torch, `flashcli_bundle.infer` |
| **Host** | Go binary (`go/`) | `flashcli_bundle.*` (protocol) at the exec boundary | `flashcli_bundle.infer` |
| **Infer** | Python `flashcli-bundle[infer]` + manifest deps | `flashcli_bundle.*` (incl. `infer`) | `huggingface_hub` (weight download) |

```text
Host (Go)  ──re-exec/exec──►  flashcli_bundle.infer ──► flashcli_bundle (protocol + [infer])
```

The Go host never imports the Python infer package; it starts it as a subprocess (or drives a native backend).

## Protocol modules (`flashcli_bundle/`)

Canonical home for shared types, manifest/options, paths, FlashHub client, preset/weights/cache logic (no HTTP serve stack, no HF hub).

| Module | Role |
|--------|------|
| `protocol.py` | `RunEngine` / `ServeEngine` / request types |
| `manifest.py`, `manifest_ext.py` | Manifest load + layout validation |
| `manifest_resolve.py`, `help_text.py` | Help-only manifest resolution |
| `options.py`, `catalog.py`, `preset.py`, `preset_ref.py` | Ref parsing, preset view |
| `paths.py`, `marker.py`, `context.py`, `errors.py` | Paths, markers, activation context |
| `flashhub.py`, `flashhub_errors.py` | FlashHub index/manifest download |
| `openai_compat.py` | OpenAI-compat helpers (no starlette) |
| `native*.py`, `layout.py`, `checkpoint.py`, `weights_spec.py` | Bundle layout + checkpoint rules |
| `runtime/detect.py`, `runtime/requirements_spec.py`, `runtime/mirror.py` | Torch wheel-index/URL helpers, pip specs, installed-wheel `RECORD` probes, mirrors (no GPU probing) |
| `util/download_progress.py` | HTTP download (lazy tqdm) |
| `cache.py`, `post_pull.py`, `resolve.py`, `weights.py` (resolve), `activate_core.py`, `runtime_cache_spec.py` | Shared when both layers import; download/HF stays host; `cache.py` also exposes the optional runtime-cache helper |

**Not protocol (host-only):** weight download, FlashHub sync assembly, venv provisioning, re-exec — all in `go/internal/`.

## Host (Go, `go/internal/`)

Command tree, FlashHub sync, weight download, preflight, venv, and backend dispatch. Never imports Python infer code.

| Package | Role |
|---------|------|
| `host` | **Shared cache/runtime service layer** for both the CLI and flashserver: markers, bundle rows/usability/serve capability, weights key/readiness, per-bundle runtime paths/sizes, derived runtime-cache paths/admission/env/cleanup, disk accounting, ref-path resolution, cleanup |
| `modelview` | flashserver model view: model ids, cached-ref grouping, alias routing, readiness rows (never imported by the CLI) |
| `apps` | Application install/prepare/setup/activation and state predicates (flashserver + desktop; the CLI has no app commands) |
| `modelrun` | Serve-child supervision for flashserver: log names, tail, readiness; Unix process groups and Windows kill-on-close Job Objects for model process-tree cleanup |
| `cli` | User-facing commands (`run`/`serve`/`pull`/`bundle`/`models`/`cache`/`doctor`/`du`/`upgrade`/`version`) |
| `ref`, `modelref`, `flashhub` | Ref parsing, FlashHub model-id resolution + device-scoped alias cache, FlashHub index + tree sync |
| `device` | Persistent FlashHub device identity store (schema/atomic init/lock/rollback), frozen legacy v1 first-use derivation + random fallback, platform state paths, and explicit derived refresh |
| `deviceid` | Opaque device tag hash shared by the alias cache and cache cleanup (never persists the raw id) |
| `weights` | HF/ModelScope download, cache, `post_pull`, `extra_pull`; built-in ranged downloader and optional m314dl accelerator/RPC backend |
| `m314dl` | Resolve/provision the pinned m314dl accelerator (mirror-aware Gitee/GitHub order, SHA-256) and its local RPC client |
| `preflight`, `native`, `hostabi`, `cuda` | Env-key match, native cell validation, host ABI, CUDA userland |
| `venv`, `pythonprovision`, `bundlewheel` | Bundle venv creation, base Python provisioning, and packaged `flashcli-bundle` wheel selection/validation shared by the installer and CLI |
| `inferexec`, `nativeexec`, `nativeabi` | Execution backends (`entry.kind`) |
| `manifest` | Manifest parse + validation |
| `server` | `flashserver` HTTP API (`go/internal/server/openapi.yaml`) + `/api/v1/ws` state stream, model lifecycle/jobs, embedded console (`go/internal/server/web`, `go/internal/server/console`) |
| `runtimecontrol`, `runtimeclient`, `controlfile` | `flashserver-agent` loopback control plane (status/install/upgrade/logs/SSE, cross-process lock, control-file discovery) and its host-side HTTP client; Windows native adapter (per-user daemon + Job Object, PID ownership verified against the expected executable) and WSL adapter |
| `winjob` | Windows kill-on-close Job Object wrapper used by the native Agent daemon and model serve children |
| `winproc` | Windows executable-path verification for PID-file ownership before reuse or termination |
| `setup` | `flashserver-setup`: Linux systemd unit; Windows native current-user install/Agent HKCU logon entry; Windows WSL flavor (`flashserver_ubuntu` distro + `flashserver-wsl` logon task + firewall rule + Intel GPU compute/SYCL runtime provisioning/verification in the FlashServer-owned distro); native/WSL flavor exclusion for install/repair (installed-product records, flavor marker, on-disk state); device identity migration/reset; uninstall/purge |
| `serveopts`, `gpu`, `system`, `progress`, `mirror` | Saved per-model serve options, shared compute-resource probe (`gpu.Monitor`/`ProbeHost`/`ProbeSnapshot`, unified `Device`/`RuntimeCapability` contract, NVML/AMD/Intel adapters including Windows+WSL DXCore/D3DKMT + ZE/SYCL probing, internal static cache, fresh dynamic telemetry, `gpu.HostMemory` host memory/cgroup snapshot), host capability probes, job progress, mirror env |
| `cpustat`, `hostinfo`, `autostart` | Shared platform adapters for host CPU facts (model, physical/logical cores, MHz, aggregate/per-core counters, load averages, cgroup quota), kernel-release/WSL facts, and the autostart/start-once marker path and read/write contract used by installer, runtime Agent, and server |
| `paths`, `runtime`, `selfupdate`, `postpull`, `version`, `errs` | Support |

Binaries under `go/cmd/` only parse flags and wire these packages: `flashcli` (CLI), `flashserver` (daemon + console), `flashserver-agent` (local control plane), `flashserver-setup` (installer backend used by the packages). The desktop client (`desktop/`, Rust/egui) is outside the Go module and speaks only the HTTP API ([architecture.md](architecture.md#local-service-stack-desktop-flashserver-flashserver-agent-flashserver-setup)).

## Infer modules (`flashcli_bundle/infer/`)

Bundle venv entry: `python -m flashcli_bundle.infer run|serve`.

| Module | Role |
|--------|------|
| `__main__.py`, `app.py`, `cli.py` | Bundle argv + dispatch |
| `engines/*`, `serve/*` | Engine load; `serve/app.py` mounts host-owned OpenAI/Anthropic routes and documented extension job routes by capability ([bundle_serve_protocols.md](bundle_serve_protocols.md)) |
| `deps.py`, `runtime/bundle_venv.py` | Bundle venv pip (read-only paths) |
| `bundle/resolve.py` | `activate_for_preset` (infer activation path) |

**Re-export only** (shared protocol): `preset.py`, `preset_ref.py`, `cache.py`, `runtime/mirror.py` (pip/HF only), etc.

**Infer-only wrappers**: `bundle/weights.py`, `bundle/activate.py`.

## Enforcement

- **Protocol** `flashcli-bundle/pyproject.toml` keeps `dependencies = []`; the infer extra includes the serve stack and excludes `huggingface_hub`.
- **Execution ABI / host parity** is enforced by `tests/contract/conformance/` (command-surface parity, Py↔Go execution-ABI agreement, re-exec/native backends).
- **Shared host logic** is enforced by `go/internal/host` tests plus `go/internal/cli` tests for `du`, `models list`, and `bundle clean`, which exercise the same host functions used by flashserver. Runtime-cache paths, admission, size status, and cleanup live in `host` (`runtime_cache.go`) and `manifest` (`runtime_cache.go`), with Python validation in `runtime_cache_spec.py`; do not add another derived-cache walker or path resolver to `cli`/`server`. Do not add another marker walker, weights-readiness check, size walker, or cleanup path resolver to `cli`/`server`; add it to `host` and test both frontends.
- **Platform probes have one owner:** direct `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo` calls and `/proc/meminfo`/`/sys/fs/cgroup/memory` reads stay in `go/internal/gpu`; `/proc` CPU/cgroup reads stay in `go/internal/cpustat`; kernel/WSL reads stay in `go/internal/hostinfo`; autostart marker paths/content and writes stay in `go/internal/autostart`. `go test ./internal/architecture/...` enforces the `/proc`, autostart, and low-level GPU contracts across every non-test Go file under `go/internal` (only the owning package is exempt); frontend guards cover direct vendor-tool calls in `cli`/`server`/`preflight`/`device`. `preflight.DetectGPU` converts `gpu.ProbeHost` and must not own a cache or call another GPU probe; callers must not add another GPU cache, host-memory/CPU probe, or marker-state implementation.
- **Runtime selection is host-owned:** Go `run`/`serve` resolves the runtime cell and injects `FLASHCLI_RUNTIME_ENV_KEY` plus, for CUDA cells, `FLASHCLI_RUNTIME_CUDA_TAG` derived from the selected key or its manifest `match` declaration. Python `flashcli_bundle` does not probe host GPUs or choose a runtime cell: `resolve_bundle_env_key` validates the host key against the manifest, `runtime_env.py` parses keys/tags only, and `runtime/detect.py` only maps a CUDA tag to a torch wheel index/URL. `flashcli_bundle.infer` consumes those values for torch installation and CUDA userland.
- **Go host** packages are checked by `go test ./...` (manifest/native/preflight/weights/venv/backends).
- The Python host (`src/flashcli/`) was removed; do not reintroduce host-only code under `flashcli_bundle/`.

See also [architecture.md](architecture.md) for runtime flow and directory layout.
