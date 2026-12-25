# AGENTS.md

flashcli is the host CLI that distributes and runs FlashRT **Model Bundles**. It contains no model forward passes or CUDA kernels — those live in bundle `entry` modules and the sibling `FlashRT/` clone (build input only).

## Repo layout
- `go/` — the host (module `github.com/aodianyun/flashcli/go`): `cmd/flashcli` + `internal/*`. The Python host (`src/flashcli/`) was **removed**; do not reintroduce it.
- `flashcli-bundle/` — protocol + infer package (`flashcli_bundle`); separate `pyproject.toml`, `dependencies = []`, not on PyPI. Installed into bundle venvs as `flashcli-bundle[infer]`.
- `bundles/<name>/` — bundle **sources** only; published artifacts live on FlashHub, not in git.
- `desktop/` — egui/eframe desktop client.
- `installer/windows/` — Inno Setup installer (built by `scripts/build_windows_package.ps1`).
- `scripts/` — build/release pipeline · `docs/` — authoritative specs · `tests/` — pytest.

## Dev setup
```bash
pip install -e "./flashcli-bundle"           # protocol (for pytest)
pip install -e "./flashcli-bundle[infer]"    # optional, to run infer subprocess tests
pip install -e "./flashcli-bundle[test]"     # optional, pytest/httpx/httpx2/numpy for the full suite
```
Go host needs Go >= 1.24. In CN networks set `GOPROXY=https://goproxy.cn,direct` (and `GOSUMDB=sum.golang.google.cn`). Module path: `go/`.

**Local test binaries:** `bash scripts/build_dev_bins.sh` builds only `flashcli-linux-amd64` and `flashserver-linux-amd64`. `scripts/build_go.sh` is release-only (Linux amd64/arm64 + Windows assets for `flashcli`, `flashserver`, `flashserver-agent`, and `flashserver-setup`) — never use it just to run tests. Profiles that use dev binaries refuse `dist/go` binaries older than `go/` sources; `scripts/test.sh` rebuilds them by default.

Distribution:
```bash
bash install.sh [--mirror]          # one-click host install (build-from-source, else release assets)
bash scripts/build_go.sh [OUT]      # cross-compile + sha256sums (version from pyproject)
bash scripts/build_release.sh --collect-only  # materialize the verified immutable snapshot and stage dist/release/v<version>/
python scripts/test.py install_smoke --with-wsl  # isolated Windows + WSL smoke; only declared Windows steps use the one-UAC broker
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1  # client + Go + Windows installer
bash scripts/release_go.sh --upload --no-build  # verify/materialize the snapshot, then publish to GitHub + Gitee
bash scripts/verify_release.sh [--version X]  # isolated install + smoke (never touches host state)
```
`install.sh` installs the standalone `flashcli` into one root (default `~/.flashcli`: `bin/flashcli`, bundle wheel, ownership marker; optional data home), and `install.ps1` is its Windows counterpart. Release installs verify binary and `flashcli_bundle-*.whl` checksums, pin `<home>/install.env`, and support `--mirror`/`-Mirror`; `--from-source` builds with Go. `flashcli upgrade` self-updates binary and standalone wheel, `flashcli uninstall` keeps data, and `flashcli purge` removes program and data. Missing OS tools are auto-installed via the package manager. `auto_install.sh` remains only as the legacy compatibility entry.

**Releases come from `main` only, and `main` only fast-forwards.** `main` advances solely to a `dev` commit that passed the full host gate when a release is actually being cut (`python scripts/test.py release` on a Windows host with WSL; on Linux `release` fails closed and `release --platform linux` is only an explicit partial run; `scripts/verify_e2e.sh --heavy --network` is only the Linux partial wrapper and cannot substitute for Windows evidence); never squash or merge-commit into `main`. **`dev` is PR-only:** never push `dev` directly, including version bumps and release-specific changes; ordinary PRs follow their affected development checks and do not have to run `release`, install smoke, or prepare release evidence. Many ordinary PRs may merge between releases. When maintainers decide to cut a release, freeze one final selected `origin/dev` candidate; if a version bump or release-blocking fix is still needed, merge it through a normal reviewed PR and re-select the tip. Normalize each ordinary PR's own unmerged branch before merge (one logical commit per root cause; fold self-corrections and repeated same-class fixes with `--force-with-lease`); never rewrite already-merged `dev` or `main` during a release. Follow [docs/release_verification_standard.md](docs/release_verification_standard.md) §4 (Steps 1–16) from that release decision onward: an existing merged PR needs no extra release-only PR, the untracked release review report records scope/results, and the selected candidate runs the required standalone/full verification. Run `python scripts/test.py flashhub` and `release` on the frozen final `dev` tip without routine `--fresh`. Evidence is bound to the real Git tree OID (`HEAD^{tree}`) and exact toolchain/environment digest: `dist/e2e-pass.json` records commit provenance and tree identity, and publication accepts it only when the released tree/environment matches and validation passes. Rebase-and-merge may change commit SHA while preserving the tree, so unchanged full phases and immutable snapshots reuse; any tracked tree or toolchain change invalidates them. Never inject environment variables, alternate git remotes, test selectors, caches, or host overrides to make a step pass; fix the host or the test. Formal profiles run from a clean `git archive` materialization in a unique work session. Success freezes an immutable snapshot in the release cache; failed/cancelled work is deleted with only a compressed log retained; stale dead sessions are cleaned on the next run and GC keeps the active tree plus the newest three published host trees. Release notes are **not committed**: keep them in an untracked file (for example `dist/release-notes.md`), pass that file to `release_go.sh --notes-file`, and use the same text for the annotated tag, GitHub, and Gitee. `release_go.sh --upload --no-build` enforces a clean `main` equal to `origin/main`, creates/pushes the tag, and publishes the verified snapshot without rebuilding; `FLASHCLI_RELEASE_TARGET` overrides the target branch. Formal upload requires both GitHub and Gitee credentials and fails non-zero when either is missing; `--allow-single-host` is debug-only. Gitee retention validates actual attachment hashes, protects the current plus newest two complete historical host versions, counts but never deletes `tools-*`, and grows/shrinks dynamically within quota. Never push `main` without explicit maintainer approval. Full checklist: [docs/release_verification_standard.md](docs/release_verification_standard.md) (short summary: [CONTRIBUTING.md](CONTRIBUTING.md) → Releases).

**Windows elevation:** only steps explicitly declaring `requires: [admin]` use the per-workspace elevation broker; ordinary orchestration, builds, tests, packaging, staging and uploads remain in the normal-privilege parent. Already-Administrator processes run directly with zero UAC calls and never start/contact the broker. A normal human session starts it with one UAC and reuses it across failures, retries and registered administrator workflows until `python scripts/test.py --stop-broker` or idle expiry. The broker accepts only registered workflows/fixed scripts/bounded parameters over authenticated loopback IPC, serializes shared VM resources, kills complete child jobs on timeout/cancel, and forbids nested elevation. No unattended elevation service/task/agent exists; WSL root and clean-VM guest administrators are separate layers.

## Tests
```bash
pytest                       # bare pytest = tests/unit only, no external services
bash scripts/test.sh dev     # unit + contract (Go + Python + gofmt)
bash scripts/test.sh pr      # + offline integration with real dev binaries
bash scripts/test.sh gateway # gateway module only
bash scripts/test.sh scheduler  # scheduler coverage gate + real GPU matrix
bash scripts/test.sh heavy   # + real gateway/bundle E2E
bash scripts/test.sh flashhub   # live FlashHub/PyPI contracts
bash scripts/test.sh github     # uv GitHub release fallback
python scripts/test.py gate      # current OS correctness gate (GPU required by default)
python scripts/test.py gate --skip-gpu  # explicit, recorded GPU block waiver
python scripts/test.py gate --with-wsl  # Windows: native Windows + WSL Linux gate
python scripts/test.py install_smoke    # package + real install/startup smoke
python scripts/test.py release   # all platforms by default (Windows + WSL; Linux fails closed)
python scripts/test.py release --check-env   # probe the selected release environment
python scripts/test.py release --list-steps  # print the step plan, timeouts, and outputs
python scripts/test.py release --fresh       # rerun every step, ignoring saved results
python scripts/test.py release --platform linux  # Linux host explicit partial run
python scripts/test.py release --platform windows
bash scripts/test.sh coverage   # Go coverage report (review, not a gate)
bash scripts/test.sh desktop    # Linux cargo test; Windows cargo test + real UI Automation
bash scripts/build_dev_bins.sh  # only the two Linux test binaries
bash scripts/verify_cache.sh    # cache-key/cache-hit diagnostic (may report SKIP)
```

Profiles are scenarios with explicit `platforms.linux` / `platforms.windows`
variants; the runner selects the current host's variant by default. Shared
platform-independent tests run natively on both platforms; Linux evidence never
substitutes for Windows evidence, and there is no implicit WSL fallback. On
Windows, `--with-wsl` explicitly adds the Linux variant; profiles without a
Windows variant fail preflight with a hint. `windows-python` is retired and
`--gpu` was removed; use `--skip-gpu` for an explicit audited waiver. All
profile/module/JSON identifiers use `snake_case` (`install_smoke`, `gpu_block`).

`pr`/`heavy`/`release` also need a Python 3.12 interpreter for the ServeEngine
integration fixtures where those tests are supported (`FLASHCLI_TEST_PY312`
overrides the lookup). Explicit WSL coverage and the Linux half of `release` use
a **disposable** WSL distro: on Windows the runner creates/reuses
`flashserver_test_ubuntu24` by cloning the prepared Ubuntu-24.04 template (or a
clean rootfs with `FLASHCLI_TEST_WSL_SOURCE=rootfs`) under `D:\WSL` unless
`FLASHCLI_WSL_DISTRO` is set (`FLASHCLI_TEST_WSL_ROOT` overrides the disk root;
`FLASHCLI_TEST_WSL_CREATE=0` disables creation). It refuses the host runtime
distro `flashserver_ubuntu` (override only with `FLASHCLI_ALLOW_HOST_WSL=1`).
Windows `-InstallSmoke` evidence is clean-VM only: set
`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` and use the `clean-no-wsl-v3` (native) and
`wsl-ready-logon` (WSL) checkpoints. The legacy `-Flavor wsl` host smoke uses
`flashserver_test_win_ubuntu24`, refuses a host that already has
flashcli-desktop/server installed or a listener on 8790, writes
`%LOCALAPPDATA%\flashcli-desktop`, and is a non-clean development fallback even
with `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1`. `--list`/`--list-steps` never create
a distro.

**OS-neutral module contract and tests.** Shared functional modules expose the same caller-visible API and behavior on every supported OS; OS mechanics (paths/suffixes, permissions, signals/process control, services, package provisioning, GPU/ABI probes) stay behind build-tagged adapters. Ambient host reads (`runtime.GOOS`, `platform.system()`, `os.name`) are limited to thin host-default entry points/constructors that construct explicit platform facts/capabilities or select adapters; caller-visible policy and shared logic must not branch on the ambient host OS. Shared/business/feature tests are identical caller code on Linux and Windows and must not read the host OS or branch on host paths, suffixes, permissions, signals, or OS error text. Real-OS adapter integration tests are allowed only as narrow syscall-boundary acceptance (Job Objects, WSL, systemd, POSIX signals, ELF/NVML), not as business-test copies or profile allowlists. Follow [docs/architecture.md → Cross-platform module boundary](docs/architecture.md#cross-platform-module-boundary-required-reading), [docs/testing_standard.md → Platform-independent contract tests](docs/testing_standard.md#platform-independent-contract-tests), and [CONTRIBUTING.md → Cross-platform contracts and tests](CONTRIBUTING.md#cross-platform-contracts-and-tests). Host-OS checks in shared tests are guarded as defects; do not add exceptions or platform-only exclusions.

Run the smallest profile that owns the change; `release` is the publishing gate,
not an edit loop. `gate` and `install_smoke` are standalone profiles with Linux
and Windows variants; `release` only composes them. Plain `release` means all
platforms: on Windows it runs native Windows `gate` + `install_smoke` and Linux
`gate` + `install_smoke` in WSL; on Linux it fails closed with the explicit
`release --platform linux` hint. Full upload requires strict, zero-skip gate
evidence for both Linux and Windows on the same commit plus both platform
install-smoke records. Linux **package** builds still require the Ubuntu 22.04
baseline. `gate` and other GPU-dependent profiles declare a required `gpu_block`:
missing GPU/native ABI fails preflight unless `--skip-gpu` records an explicit
waiver; the Linux `gate` variant still runs the scheduler coverage gate while
the Windows variant runs its real GPU doctor/env-key acceptance block. Every profile variant
writes `dist/test-reports/<profile>-<platform>.json` plus an aggregate
`dist/test-reports/<profile>.json`, persists successful phases in
`dist/test-state/<base_label>-<platform>.json` (same profile/platform/commit/tree/command/outputs
are reused by default; `--fresh` clears and reruns), and appends to
`dist/test-reports/timings.jsonl`; `python scripts/test.py --timings` prints
recent runs, and `WARN` means the run exceeded `budget_s`.
`tests/profiles.json` is the single source of truth for profile variants and
module selection. A selected test that cannot run fails the profile; required
profiles report `skipped == 0`. Never use `pytest.skip`, `pytest.mark.skipif`,
or `pytest.importorskip` to hide a missing environment in a required suite — add
the capability to the profile variant or move the test to the module that owns
it. New/changed tests follow [docs/testing_standard.md](docs/testing_standard.md).
Tests must prefer isolated/disposable environments (temp home/ports/processes,
dedicated daemon, disposable WSL distro/VM) for every mutating flow, while
reusing prepared environments and caching expensive setup (toolchains, venvs,
torch/CUDA wheels, weights, prepared bundles/models, clean rootfs/golden VM
images) in cache directories such as `dist/` or configured cache roots; reset
only the cheap per-run layer and link/copy from read-only caches without mutating
them. Cleanup is mandatory on success, failure, timeout, and cancellation and
must be link-safe, preserve reusable bases/caches, and fail the flow/evidence if
host-visible state remains.

Cache-key derivation is covered by `go/internal/weights/bundle_test.go` (remote repo-name / local id / source+revision) and `go/internal/runtime/runtime_test.go` (symlink canonicalization) — keep these in sync with the `flashcli-bundle` protocol. `verify_cache.sh` is the diagnostic counterpart (needs pulled bundles; missing prereqs SKIP).

There is **no** Python lint/typecheck/formatter/CI config — do not invent commands.

`tests/contract/conformance/` is the language-agnostic execution-ABI gate (`docs/bundle_execution_abi.md`): fixtures for `python` / `native-exec` / `native-abi`. It runs Go via `FLASHCLI_GO_BIN` or a fresh `go build`; the `dev`/`pr` profiles require Go.

**Parity gates:**
- `tests/contract/conformance/test_command_parity.py` — the Go command tree must cover the expected surface (`PYTHON_COMMANDS` = the historical contract checklist) and list Go-only commands in `GO_ONLY_COMMANDS`.
- `tests/contract/conformance/test_go_parity.py` — execution-ABI validation agreement across fixtures.

## flashserver (resident scheduler + local console)
- `go/cmd/flashserver` (daemon), `go/cmd/flashserver-setup` (installer backend), `go/cmd/flashserver-agent` (resident control plane), `go/internal/server` (HTTP API + console), `go/internal/runtimecontrol` (Agent control API), `go/internal/setup` (Linux/WSL/native Windows install), `go/internal/gpu` (single authoritative GPU probe: NVML with process fallback, static metadata cache + fresh dynamic values, AMD probes).
- The console is embedded from `go/internal/server/web` (`go:embed`); no Node build. API auth is **off by default** (local single-user); `--token` enables `X-Flashcli-Token`/Bearer. `FLASHCLI_WEB_DIR` overrides assets for development.
- `go/internal/server/openapi.yaml` is the single authoritative HTTP contract (embedded and served at `/openapi.yaml`). Do not add a second copy under `docs/`; update the contract, API index, and console reference in the same change.
- Windows UI installers: `installer/windows/flashcli-native.iss` (default native), `installer/windows/flashcli-desktop.iss` (WSL) + `scripts/build_windows_package.ps1` (wraps the client build, `dist/go`, and Inno Setup 6.6+). The release smoke is `tests/release/windows_package.ps1`; both consume `dist/go` produced by `scripts/build_go.sh` / a local build.
- WSL: the setup writes a per-user `ONLOGON` task with a hidden `sleep infinity` keepalive (WSL `vmIdleTimeout` stops the distro otherwise). Service PATH includes `/usr/lib/wsl/lib` for `nvidia-smi`.
- The default Go suite is `go test ./...` on every supported OS for every paired profile; do not add a Windows-only package allowlist. Shared business/feature/contract tests call the same APIs with the same assertions on each OS. Only thin real-OS adapter integration tests may stay platform-tagged (for example Windows Job Objects/WSL/HKLM/named mutex, Linux systemd/POSIX signals/ELF/NVML real stat); they use the same adapter contract expectations and are not a model for business tests. The Python-infer host packages (`cuda`, `nativeabi`, `nativeexec`, `inferexec`, `runtime`, `ref`, `host`, `venv`, `uv`, `pythonprovision`, `native`, `manifest`, `doctor`, `gpu`, `weights`, `preflight`, `cli`, `system`, `selfupdate`) run shared tests through the Windows variants of `dev`, `pr`, `heavy`, `runtime`, and `gate`; Windows `native-abi`/`native-exec` lanes fail closed. Windows Python bundles use `.pyd` extensions and `venv\Scripts\python.exe`; releases publish `flashcli-windows-amd64.exe` and `flashcli upgrade` supports Windows (running `.exe` swapped via `.old` cleanup). Existing `bundles/` remain Linux-only; the shared helpers support Windows cells, but a dedicated Windows bundle example/MSVC build flow is not planned in this delivery.

## Architecture invariants
- Protocol `flashcli-bundle` keeps `dependencies = []` — no fastapi/uvicorn/torch/`huggingface_hub` there.
- The Go host never imports Python infer code; it re-execs `python -m flashcli_bundle.infer` (or drives a native backend). Never prepend host site-packages/PYTHONPATH.
- Bundle venvs get `flashcli-bundle[infer]` + manifest `python_dependencies` only; resolution source is `FLASHCLI_BUNDLE_PIP_SPEC` / local `flashcli-bundle/` / `FLASHCLI_INSTALL_REPO`+`REF` (see `go/internal/venv/spec.go`).
- Bundle venvs are created/installed with **uv** by default (`go/internal/uv`, `venv.SelectInstaller`). uv is **not shipped**: it is resolved from `FLASHCLI_UV_BIN`/PATH/provisioned, else downloaded from the PyPI index (sha256) with a GitHub release fallback into `~/.flashcli/tools/uv/<version>/`. `UV_CACHE_DIR` defaults under `$FLASHCLI_HOME/cache/uv` (same FS as `runtimes/` → hardlinks share torch/CUDA). `FLASHCLI_VENV_BACKEND=pip` is a deprecated escape hatch; native bundles need no uv.
- Large weight downloads use the built-in ranged downloader (`go/internal/weights`) and may use **m314dl** (`go/internal/m314dl`, MIT, not shipped) through its local RPC API. m314dl is resolved from `FLASHCLI_M314DL_BIN`/PATH/`~/.flashcli/tools/m314dl/<version>/`, else provisioned from the Gitee mirror (`scripts/mirror_m314dl.sh` → `tools-m314dl-v<version>`) and GitHub in mirror-aware order with pinned SHA-256. Any failure falls back to the built-in downloader; `.incomplete` stays the shared resume path. See `docs/architecture.md` → Weight download transport.
- The host is a **generic, model-agnostic driver**: no model-specific logic (forward, preprocessing/postprocessing, modality shapes/dtypes, option→port mapping/defaults) outside the bundle. Python bundles own it in `entry`; native bundles declare it in the manifest `native` block + runtime port descriptors. Never hardcode a model's constants/shapes/preprocessing in `go/`.
- **flashserver gateway/scheduler contract:** `/v1/*` is the OpenAI gateway and `/api/v1/*` is management. Every external model identifier is a FlashHub `namespace/model` id (`namespace/model[:version]`). A resolved bundle ref is an internal cache/routing key and is rejected from requests; the model-list payloads (`GET /api/v1/models` and the `/api/v1/ws` `models` snapshot) are the only external surfaces that expose it, as the display-only `bundle_ref` field. The local cache identity is `(model_name, model_version, device_tag)`: a versionless id means the latest version, a versioned id is exact, and one identity has exactly one active bundle ref. `repo`/`X-Flashcli-Repo` is an optional resolution hint for an explicit advanced operation, never part of the identity or a parallel cache key; normal desktop preload/resync must not send it. Preload is local-first; clean with a version removes that version, clean without a version removes every cached version; resync may replace the ref for the same identity. Standard `/v1` routes are host-owned and capability-gated; any other `/v1/*` path is a bundle-owned custom route (`register_routes`) selected by body `model` or `?model=` and forwarded unchanged, never capability-gated. Applications and the desktop must not start/stop/load/unload models or use child serve endpoints; preload/unload are disk operations and resident start/stop is internal scheduling. Placement is host-only; bundles declare runtime cells and resource requirements (`min_vram_mib`, optional `gpu_count`/`min_ram_mib`), never devices or placement policy. Read and update [docs/flashserver_gateway_scheduler_spec.md](docs/flashserver_gateway_scheduler_spec.md) + its zh-CN mirror for every behavior change, and follow [docs/plans/flashserver_gateway_scheduler_plan.md](docs/plans/flashserver_gateway_scheduler_plan.md).
- **Native Windows:** the default Windows installer/runtime is native Windows and must not detect or call WSL: current-user flashserver install under `%LOCALAPPDATA%\Programs\flashcli-server`, config/Agent state under `%LOCALAPPDATA%\flashcli-desktop`, fresh-install data home in the flashserver program directory (`%LOCALAPPDATA%\Programs\flashcli-server`), hidden `wscript.exe` HKCU Run logon entry, per-user Agent owning one `flashserver.exe` in a kill-on-close Job Object, and model children in Job Objects. Legacy upgrades inherit the old home recorded in `server-home.txt` or the old config `log_dir` (typically `%USERPROFILE%\.flashcli`) without migrating data; `server-home.txt` persists the resolved home for later upgrades. flashserver packages do not ship `flashcli`; model children re-exec `flashserver modelserve <ref> ...`. The Windows+WSL installer/runtime is an explicit separate flavor (`--backend wsl`, `flashcli-desktop-setup-windows-wsl-amd64.exe`); the two flavors are mutually exclusive, each installer offers to uninstall the other (optionally with data cleanup), and the `flashserver-setup` CLI rejects install/repair that would mix them. Windows PID-file reuse and termination verify the recorded executable against the expected flashserver/Agent path. Agent-managed `/v1/runtime/ensure` lets setup install/update the runtime without replacing the running Agent, which then starts the daemon. Windows installer smoke is clean-VM only; desktop UI automation auto-provisions only `windows-wsl` (native targets reserved).
- **Device identity:** only flashserver talks to FlashHub. `device_uuid` is internal hash material and is never sent; `device_id` is internal outbound state, never exposed by inference APIs (only the loopback-only `/api/v1/device-info` returns it for the local desktop's diagnostics dialog). It is derived from SMBIOS/host UUID + normalized `gpu_model` + sorted GPU UUIDs (CPU-only: CPU model + host UUID; integrated GPU without a per-GPU UUID: host UUID + `gpu_model` + CPU model), or overridden by `FLASHCLI_DEVICE_ID`; no device-id file is written. The device report sends the raw DMI hardware vendor/model/serial (vendor+model together; serial optional); FlashHub normalizes them and these values are never sent in inference requests (the loopback-only `/api/v1/device-info` returns the report payload for local diagnostics). Outbound FlashHub URLs in errors/logs redact the device id (`device_id=redacted`, `/devices/redacted`). Windows-managed WSL injects the id and the `FLASHCLI_HARDWARE_*` DMI values into the service; direct WSL/Linux reads its local DMI. See [docs/device_identity_spec.md](docs/device_identity_spec.md).
- **CLI and flashserver share one cache layer:** cache discovery, weights key/readiness, runtime IDs/paths, disk accounting, ref-path resolution, and cleanup live in `go/internal/host` and are called by both `go/internal/cli` and `go/internal/server`. Do not duplicate marker walkers, size walkers, readiness checks, or cleanup path resolvers in either frontend. See `docs/architecture.md` → Shared host and service modules.
- **App management and model readiness are shared Go logic:** `/api/v1/apps*` handlers call `apps.Service` (`Manifest`, `Installed`, `Install`, `Setup`, `Status`, `Uninstall`); every prepare path (app prepare, preload) calls `host.Pull`, which enforces `host.ModelReady`. Application config uses model ids, never bundle refs. The desktop is a stateless HTTP client: only client-side connection/UI preferences persist (`settings.json`, `api-url.txt`, `distro.txt`), never app/model/install/job state. Cache markers are atomic and an invalid marker is treated as absent and repaired by pull. See `CONTRIBUTING.md` → Shared code and `docs/testing_standard.md` → App install/prepare acceptance.
- **All shared logic MUST be implemented once.** This includes pull/prepare (`host.Pull`, `host.EnsureRuntime`, `host.EnsureRuntimeForRun`), GPU/system probes (`gpu.*` / `preflight.*`), host CPU/memory facts (`cpustat.*` / `gpu.HostMemory`), kernel/WSL metadata (`hostinfo.*`), autostart marker state (`autostart.*`), and serve log naming/tailing/readiness (`modelrun.LogName`, `modelrun.TailLines`, `modelrun.WaitHealthy`) used by flashserver. GPU information has one authoritative interface, `gpu.Monitor`/`gpu.ProbeHost`: static caching/invalidation lives inside `gpu`, `preflight.DetectGPU` only converts a `gpu.ProbeHost` snapshot for host identity, and callers must not add another GPU cache or call vendor tools directly. App install/activation/state (`apps.*`), the model-id view (`modelview`), and model-id resolution plus its device-scoped alias cache (`modelref.Resolve`, `modelref.Cache`) are flashserver services. Never add a parallel implementation under `go/internal/cli`, `go/internal/server`, or `go/internal/preflight`: add it to the shared package and call it from the frontend that owns it. **Only logic that must produce the same decision/state is shared** — frontend-specific behavior (HTTP/auth/jobs, CLI flags/prompts/output, Manager slots/VRAM/ownership, scheduler/telemetry, desktop UI) stays in its frontend; do not force it into a shared package or make one frontend emulate the other. `go test ./internal/architecture/...` enforces the mechanical cases: frontend guards cover vendor-tool calls, log-name sanitizers, cache walkers, and download markers; the platform-contract guard walks all non-test Go files under `go/internal` (only the owning package exempt) for `/proc` memory/CPU/kernel reads, autostart marker paths/content, and low-level `gpu.Probe*` calls. See [CONTRIBUTING.md](CONTRIBUTING.md) → Shared code (CLI + flashserver).
- Manifest `protocol_version` must equal `flashcli_bundle.version.PROTOCOL_VERSION` (currently `1`); native kinds add `runtime_abi_version` / `exec_protocol_version` = `1`.
- **Weights: download completeness ≠ bundle readiness.** The host owns download completeness: it writes `.flashcli_download.json` (expected remote `path`+`size`) **before** transferring, keeps it on failure (resume), and marks in-progress downloads with `.flashcli_download.incomplete`; `pull` re-lists. The bundle owns readiness via `flashcli-bundle.json` (`allow_patterns`/`require_any_patterns`/`require_norm_stats`). Never encode model-specific filenames in `go/`.
- **Offline guarantee:** `run`/`serve` are local-first — a complete manifest or a legacy cache (no manifest, no incomplete marker) that satisfies bundle readiness is accepted **without network**; network is used only when artifacts are missing, on an explicit `flashcli pull` (forces remote verification), or for a protocol `CACHE_SCHEMA_VERSION` upgrade. Once preparation succeeds, later runs must work offline. A present-but-incomplete manifest is never accepted; an interrupted download resumes from the recorded expected set.

Details: `docs/module_layers.md`, `docs/architecture.md`, `docs/bundle_execution_abi.md`.

## Working with bundles
- Ref syntax: FlashHub `flashcli-bundle/<name>:<version>` or local `bundles/<name>` (dir must contain `flashcli-bundle.json`). v4 bundles are one model / one implementation; split models into separate bundles.
- The CLI is **bundle-ref based**: `run`/`serve`/`pull`/`bundle sync`/`bundle clean` take bundle refs or local paths. Model ids and app management exist only in flashserver/desktop; the CLI has no model-id resolution and no `app` commands.
- Local dev build (needs a FlashRT clone), then run:
  ```bash
  bash bundles/qwen3_8b_nvfp4/build.sh --repo-root /path/to/FlashRT -j "$(nproc)"
  flashcli serve bundles/qwen3_8b_nvfp4 --port 8000
  # Qwen3.6-27B is a separate bundle: bundles/qwen36_27b_nvfp4
  ```
- Release: `bash scripts/release_bundle.sh --bundle <name> --clean` (current host env) or `cd bundles/<name> && bash release.sh --clean`; full Docker/multi-CUDA matrix is opt-in with `--matrix`. Validate with `flashcli bundle validate bundles/<name>`.
- Long builds/serves: `bash scripts/run_bg.sh --name JOB -- <cmd>`, then `--status` / `--tail` / `--wait` / `--stop` (logs under `logs/`).
- Weights are never stored in the bundle; the tree is shared at `~/.flashcli/bundles/<name>/<version>/` and v4 weights live in the shared store `~/.flashcli/models/store/<source>/<repo>@<revision>-<hash>/` (extra weights under `extra/<key>/`).

## Conventions
- Code, shell, and JSON/YAML comments in **English**; user docs English with a **`*.zh-CN.md` mirror kept in sync in the same change**.
- **Docs**: see [CONTRIBUTING.md](CONTRIBUTING.md) → Documentation. Keep docs clear, concise, accurate, complete; one concept per doc, no duplication; **delete/fix outdated content**; update the authoritative spec + bundle README/BUILD + `environment.md` when behavior changes.
- **Release notes**: follow [docs/release_verification_standard.md](docs/release_verification_standard.md) → Release notes standard (one-line overview + **Features/Fixes** + Full Changelog; no extra sections; do not repeat the asset list) on **both** GitHub and Gitee. GitHub preserves complete incremental history. Gitee is a backup/domestic mirror: retain the current release plus the two newest complete historical FlashCLI host versions, keep additional complete versions when quota permits, and otherwise delete incomplete/oldest versions outside that protected window—including Gitee Release/tag—until the current release fits. Tool mirrors such as `tools-*` count toward quota but are never deleted. Write notes as a **comparison with the previous published release** — Features are capabilities absent from `vPREV`, Fixes are `vPREV` behavior that was broken; never dump branch commits. Keep the notes in an **untracked file** (for example `dist/release-notes.md`) and pass it to `release_go.sh --notes-file`; notes are never committed to the repository.
- **Git / commits**: see [CONTRIBUTING.md](CONTRIBUTING.md) → Git workflow. In short: branch off `dev`, PR into `dev` (rebase-and-merge by default; squash only with `Co-authored-by`); **never push `dev` directly** — it is PR-only, including version bumps and release notes; Conventional Commits, **one logical change per commit**; `main` only fast-forwards to a gate-validated `dev` commit at release time, then gets an annotated tag. The release gate refuses a commit that is not on `origin/dev`. Never force-push `main`/`dev`. **Never push to `main` (including releases or hotfixes) without explicit maintainer approval** — prepare the fast-forward locally and wait for confirmation.
- Do not commit secrets/tokens, `dist/`, `build/`, `.native-cache/`, `logs/`, weights, or FlashRT source.
- `bundles/<name>/README.md` is user-facing (FlashHub); `BUILD.md` is maintainer-facing.
- Do not commit FlashRT source into this repo; it is a sibling clone used only as build input.
- Version is single-sourced from root `pyproject.toml [project].version`; `scripts/build_go.sh` injects it into the Go binary via `-ldflags`. The host version is `X.Y.Z.YYYYMMDD` (no dots in the date) and the release tag is `v<version>` (for example `v1.0.9.20261120`). The desktop `Cargo.toml` keeps the three-part prefix (for example `1.0.9`) and packaging fails if it does not match.
