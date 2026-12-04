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
pip install -e "./flashcli-bundle[test]"     # optional, pytest/httpx/numpy for the full suite
```
Go host needs Go >= 1.24. In CN networks set `GOPROXY=https://goproxy.cn,direct` (and `GOSUMDB=sum.golang.google.cn`). Module path: `go/`.

**Local test binaries:** `bash scripts/build_dev_bins.sh` builds only `flashcli-linux-amd64` and `flashserver-linux-amd64`. `scripts/build_go.sh` is release-only (Linux amd64/arm64 + Windows setup) — never use it just to run tests. Profiles that use dev binaries refuse `dist/go` binaries older than `go/` sources; `scripts/test.sh` rebuilds them by default.

Distribution:
```bash
bash install.sh [--mirror]          # one-click host install (build-from-source, else release assets)
bash scripts/build_go.sh [OUT]      # cross-compile + sha256sums (version from pyproject)
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1  # client + Go + Windows installer
bash scripts/release_go.sh [--upload]  # build, optionally publish to GitHub + Gitee
bash scripts/verify_release.sh [--version X]  # isolated install + smoke (never touches host state)
```
`install.sh` installs the `flashcli` binary (default: latest release assets + sha256; `--from-source` builds with Go) and writes `~/.flashcli/install.env` (bundle venv source: local checkout or repo/ref). Missing OS tools are auto-installed via the package manager. `auto_install.sh` picks GitHub/Gitee by reachability then runs `install.sh`. `flashcli upgrade` self-updates from the same release assets.

**Releases come from `main` only, and `main` only fast-forwards.** `main` advances solely to a `dev` commit that passed the full gate (`bash scripts/verify_e2e.sh --heavy --network`); never squash or merge-commit into `main`. Tag the release with an **annotated tag** whose body is the release notes. `release_go.sh --upload` enforces a clean `main` equal to `origin/main`, creates/pushes the tag, and publishes Go assets plus (when passed) the Windows installer; `FLASHCLI_RELEASE_TARGET` overrides the target branch. Never push `main` without explicit maintainer approval. Full checklist: [CONTRIBUTING.md](CONTRIBUTING.md) → Releases.

## Tests
```bash
pytest                       # bare pytest = tests/unit only, no external services
bash scripts/test.sh dev     # unit + contract (Go + Python + gofmt)
bash scripts/test.sh pr      # + offline integration with real dev binaries
bash scripts/test.sh gateway # gateway module only
bash scripts/test.sh scheduler  # real GPU scheduler matrix
bash scripts/test.sh heavy   # + real gateway/bundle E2E
bash scripts/test.sh flashhub   # live FlashHub/PyPI contracts
bash scripts/test.sh github     # uv GitHub release fallback
bash scripts/test.sh release    # full release gate + GPU scheduler matrix when a GPU is visible
bash scripts/test.sh release-linux  # Linux desktop + headless/UI/embed package gate
bash scripts/test.sh release-linux-arm64  # Linux arm64 headless/embed package gate
bash scripts/test.sh release-gpu  # release with the GPU scheduler matrix required (fails without a GPU)
python scripts/test.py release-windows  # Windows: desktop release + real Inno Setup installer
bash scripts/test.sh coverage   # Go coverage report (review, not a gate)
bash scripts/test.sh desktop    # Windows UI Automation + default multi-model flow
bash scripts/build_dev_bins.sh  # only the two test binaries
bash scripts/verify_cache.sh    # cache-key/cache-hit diagnostic (may report SKIP)
```

Run the smallest profile that owns the change; `release`/`release-gpu` are
publishing gates, not an edit loop. `release` auto-adds the GPU scheduler matrix
when a GPU is visible and prints a hint/falls back to the non-GPU gate otherwise;
`release-gpu` forces the GPU matrix. Every profile records `duration_s`/`phases`
in `dist/test-reports/<profile>.json` and appends to
`dist/test-reports/timings.jsonl`; `python scripts/test.py --timings` prints the
recent runs, and a `WARN` means the run exceeded its `budget_s` and needs a
timing review before merging.
`tests/profiles.json` is the single source of truth for profile capabilities and
module selection. A selected test that cannot run fails the profile; required
profiles report `skipped == 0`. Never use `pytest.skip`, `pytest.mark.skipif`,
or `pytest.importorskip` to hide a missing environment in a required suite — add
the capability to the profile or move the test to the module that owns it.
Reports land in `dist/test-reports/<profile>.json` and `.xml`. New/changed tests
follow [docs/testing_standard.md](docs/testing_standard.md).

Cache-key derivation is covered by `go/internal/weights/bundle_test.go` (remote repo-name / local id / source+revision) and `go/internal/runtime/runtime_test.go` (symlink canonicalization) — keep these in sync with the `flashcli-bundle` protocol. `verify_cache.sh` is the diagnostic counterpart (needs pulled bundles; missing prereqs SKIP).

There is **no** Python lint/typecheck/formatter/CI config — do not invent commands.

`tests/contract/conformance/` is the language-agnostic execution-ABI gate (`docs/bundle_execution_abi.md`): fixtures for `python` / `native-exec` / `native-abi`. It runs Go via `FLASHCLI_GO_BIN` or a fresh `go build`; the `dev`/`pr` profiles require Go.

**Parity gates:**
- `tests/contract/conformance/test_command_parity.py` — the Go command tree must cover the expected surface (`PYTHON_COMMANDS` = the historical contract checklist) and list Go-only commands in `GO_ONLY_COMMANDS`.
- `tests/contract/conformance/test_go_parity.py` — execution-ABI validation agreement across fixtures.

## flashserver (resident scheduler + local console)
- `go/cmd/flashserver` (daemon), `go/cmd/flashserver-setup` (installer backend), `go/internal/server` (HTTP API + console), `go/internal/setup` (Linux/WSL install), `go/internal/gpu` (nvidia-smi telemetry).
- The console is embedded from `go/internal/server/web` (`go:embed`); no Node build. API auth is **off by default** (local single-user); `--token` enables `X-Flashcli-Token`/Bearer. `FLASHCLI_WEB_DIR` overrides assets for development.
- `go/internal/server/openapi.yaml` is the single authoritative HTTP contract (embedded and served at `/openapi.yaml`). Do not add a second copy under `docs/`; update the contract, API index, and console reference in the same change.
- Windows UI installer: `installer/windows/flashcli-desktop.iss` + `scripts/build_windows_installer.ps1` (needs Inno Setup 6). It consumes `dist/go` produced by `scripts/build_go.sh` / a local build.
- WSL: the setup writes a per-user `ONLOGON` task with a hidden `sleep infinity` keepalive (WSL `vmIdleTimeout` stops the distro otherwise). Service PATH includes `/usr/lib/wsl/lib` for `nvidia-smi`.
- Go tests for `server`, `cuda`, `nativeabi`, `nativeexec` only build/run on Linux (purego); on Windows run them in WSL, e.g. `cd go && /usr/local/go/bin/go test ./...`.

## Architecture invariants
- Protocol `flashcli-bundle` keeps `dependencies = []` — no fastapi/uvicorn/torch/`huggingface_hub` there.
- The Go host never imports Python infer code; it re-execs `python -m flashcli_bundle.infer` (or drives a native backend). Never prepend host site-packages/PYTHONPATH.
- Bundle venvs get `flashcli-bundle[infer]` + manifest `python_dependencies` only; resolution source is `FLASHCLI_BUNDLE_PIP_SPEC` / local `flashcli-bundle/` / `FLASHCLI_INSTALL_REPO`+`REF` (see `go/internal/venv/spec.go`).
- Bundle venvs are created/installed with **uv** by default (`go/internal/uv`, `venv.SelectInstaller`). uv is **not shipped**: it is resolved from `FLASHCLI_UV_BIN`/PATH/provisioned, else downloaded from the PyPI index (sha256) with a GitHub release fallback into `~/.flashcli/tools/uv/<version>/`. `UV_CACHE_DIR` defaults under `$FLASHCLI_HOME/cache/uv` (same FS as `runtimes/` → hardlinks share torch/CUDA). `FLASHCLI_VENV_BACKEND=pip` is a deprecated escape hatch; native bundles need no uv.
- Large weight downloads use the built-in ranged downloader (`go/internal/weights`) and may use **m314dl** (`go/internal/m314dl`, MIT, not shipped) through its local RPC API. m314dl is resolved from `FLASHCLI_M314DL_BIN`/PATH/`~/.flashcli/tools/m314dl/<version>/`, else provisioned from the Gitee mirror (`scripts/mirror_m314dl.sh` → `tools-m314dl-v<version>`) and GitHub in mirror-aware order with pinned SHA-256. Any failure falls back to the built-in downloader; `.incomplete` stays the shared resume path. See `docs/architecture.md` → Weight download transport.
- The host is a **generic, model-agnostic driver**: no model-specific logic (forward, preprocessing/postprocessing, modality shapes/dtypes, option→port mapping/defaults) outside the bundle. Python bundles own it in `entry`; native bundles declare it in the manifest `native` block + runtime port descriptors. Never hardcode a model's constants/shapes/preprocessing in `go/`.
- **flashserver gateway/scheduler contract:** `/v1/*` is the OpenAI gateway and `/api/v1/*` is management. `model` accepts a FlashHub `namespace/model` or a legacy full bundle ref; flashserver resolves it to a concrete bundle ref internally. Standard `/v1` routes are host-owned and capability-gated; any other `/v1/*` path is a bundle-owned custom route (`register_routes`) selected by body `model` or `?model=` and forwarded unchanged, never capability-gated. Applications and the desktop must not start/stop/load/unload models or use child serve endpoints; preload/unload are disk operations and resident start/stop is internal scheduling. Placement is host-only; bundles declare runtime cells and resource requirements (`min_vram_mib`, optional `gpu_count`/`min_ram_mib`), never devices or placement policy. Read and update [docs/flashserver_gateway_scheduler_spec.md](docs/flashserver_gateway_scheduler_spec.md) + its zh-CN mirror for every behavior change, and follow [docs/plans/flashserver_gateway_scheduler_plan.md](docs/plans/flashserver_gateway_scheduler_plan.md).
- **Device identity:** only flashserver talks to FlashHub. `device_uuid` is internal hash material and is never sent; `device_id` is internal outbound state, never exposed by public APIs. It is derived from SMBIOS/host UUID + normalized `gpu_model` + sorted GPU UUIDs (or CPU model + host UUID), or overridden by `FLASHCLI_DEVICE_ID`; no device-id file is written. Windows-managed WSL injects the id; direct WSL derives it locally. See [docs/device_identity_spec.md](docs/device_identity_spec.md).
- **CLI and flashserver share one cache layer:** cache discovery, weights key/readiness, runtime IDs/paths, disk accounting, ref-path resolution, and cleanup live in `go/internal/host` and are called by both `go/internal/cli` and `go/internal/server`. Do not duplicate marker walkers, size walkers, readiness checks, or cleanup path resolvers in either frontend. See `docs/architecture.md` → Shared host services.
- **All shared CLI/flashserver logic MUST be implemented once.** This includes pull/prepare (`host.Pull`, `host.EnsureRuntime`), serve log naming/tailing/readiness (`modelrun.LogName`, `modelrun.TailLines`, `modelrun.WaitHealthy`), app install/activation/state (`apps.*`), and GPU/system probes (`gpu.*` / `preflight.*`). Never add a parallel implementation under `go/internal/cli` or `go/internal/server`: add it to the shared package and call it from both. **Only logic that must produce the same decision/state is shared** — frontend-specific behavior (HTTP/auth/jobs, CLI flags/prompts/output, Manager slots/VRAM/ownership, scheduler/telemetry, desktop UI) stays in its frontend; do not force it into a shared package or make one frontend emulate the other. `go test ./internal/architecture/...` enforces the mechanical cases (direct `nvidia-smi`, log-name sanitizers, cache walkers, download markers). See [CONTRIBUTING.md](CONTRIBUTING.md) → Shared code (CLI + flashserver).
- Manifest `protocol_version` must equal `flashcli_bundle.version.PROTOCOL_VERSION` (currently `1`); native kinds add `runtime_abi_version` / `exec_protocol_version` = `1`.
- **Weights: download completeness ≠ bundle readiness.** The host owns download completeness: it writes `.flashcli_download.json` (expected remote `path`+`size`) **before** transferring, keeps it on failure (resume), and marks in-progress downloads with `.flashcli_download.incomplete`; `pull` re-lists. The bundle owns readiness via `flashcli-bundle.json` (`allow_patterns`/`require_any_patterns`/`require_norm_stats`). Never encode model-specific filenames in `go/`.
- **Offline guarantee:** `run`/`serve` are local-first — a complete manifest or a legacy cache (no manifest, no incomplete marker) that satisfies bundle readiness is accepted **without network**; network is used only when artifacts are missing, on an explicit `flashcli pull` (forces remote verification), or for a protocol `CACHE_SCHEMA_VERSION` upgrade. Once preparation succeeds, later runs must work offline. A present-but-incomplete manifest is never accepted; an interrupted download resumes from the recorded expected set.

Details: `docs/module_layers.md`, `docs/architecture.md`, `docs/bundle_execution_abi.md`.

## Working with bundles
- Ref syntax: FlashHub `flashcli-bundle/<name>:<version>` or local `bundles/<name>` (dir must contain `flashcli-bundle.json`). v4 bundles are one model / one implementation; split models into separate bundles.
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
- **Release notes**: follow [CONTRIBUTING.md](CONTRIBUTING.md) → Release notes standard (one-line overview + **Features/Fixes** + Full Changelog; no extra sections; do not repeat the asset list) on **both** GitHub and Gitee; host releases are **incremental** (keep previous releases/tags). Write them as a **comparison with the previous published release** — Features are capabilities absent from `vPREV`, Fixes are `vPREV` behavior that was broken; never dump branch commits.
- **Git / commits**: see [CONTRIBUTING.md](CONTRIBUTING.md) → Git workflow. In short: branch off `dev`, PR into `dev` (rebase-and-merge by default; squash only with `Co-authored-by`); Conventional Commits, **one logical change per commit**; `main` only fast-forwards to a gate-validated `dev` commit at release time, then gets an annotated tag. Never force-push `main`/`dev`. **Never push to `main` (including releases or hotfixes) without explicit maintainer approval** — prepare the fast-forward locally and wait for confirmation.
- Do not commit secrets/tokens, `dist/`, `build/`, `.native-cache/`, `logs/`, weights, or FlashRT source.
- `bundles/<name>/README.md` is user-facing (FlashHub); `BUILD.md` is maintainer-facing.
- Do not commit FlashRT source into this repo; it is a sibling clone used only as build input.
- Version is single-sourced from root `pyproject.toml [project].version`; `scripts/build_go.sh` injects it into the Go binary via `-ldflags`. The host version is `X.Y.Z.YYYYMMDD` (no dots in the date) and the release tag is `v<version>` (for example `v1.0.9.20261120`). The desktop `Cargo.toml` keeps the three-part prefix (for example `1.0.9`) and packaging fails if it does not match.
