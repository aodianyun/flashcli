# Development verification standard

**English** · [简体中文](development_verification_standard.zh-CN.md)

This is the authoritative process for verifying a change **before it is merged to `dev`**. Release gating is separate: see [release_verification_standard.md](release_verification_standard.md). How to add or change tests is defined in [testing_standard.md](testing_standard.md). An ordinary PR is not a release step: it does not have to run `release`, install smoke, or prepare release evidence. Several ordinary PRs may merge between releases; the release standard starts only when maintainers decide to cut one.

The test suite has four dimensions:

| Dimension | Encodes | Lives in |
|---|---|---|
| **Tier** | execution boundary and isolation | first directory under `tests/` |
| **Module** | ownership and feature area | second directory under `tests/` |
| **Profile** | scenario and selected modules | `tests/profiles.json` |
| **Platform variant** | OS execution environment and requirements (not a different contract or test suite) | `platforms.linux` / `platforms.windows` in `tests/profiles.json` |

A profile runs the variant for the current host OS by default. A selected test that cannot run is a **failure**, not a skip. A test outside the selected variants is **not collected**. Linux passing never substitutes for Windows evidence: the same shared contract tests and Go package entries must run natively in both variants. A platform variant supplies environment capabilities, not a different API or a host-specific shared-test filter. On Windows, `--with-wsl` explicitly adds the Linux variant; there is no implicit WSL fallback. Profile names and JSON keys are `snake_case`.

## 1. Branch and commit policy

- Default: branch from `dev` (`feat/<topic>` or `fix/<topic>`), open a PR into `dev`.
- **Never commit or push directly to `dev`.** `dev` is PR-only, including "local-only" maintenance, version bumps, and release notes. Do the work on a local branch and merge it through a reviewed PR. A commit that is not on `origin/dev` cannot be the release tip: `scripts/test.py release` refuses to start unless HEAD is reachable from `origin/dev`.
- Never commit directly to `main`. `dev` → `main` is maintainer-approved **fast-forward only** — no squash and no merge commit; see [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow).
- One logical change per commit. Do not mix unrelated code, refactors, and docs.
- **Fix root causes, not symptoms.** Do not submit workaround patches that hide an invariant violation by swallowing exceptions, ignoring errors, skipping checks, special-casing an environment, or adding retry-only fallbacks. When the implementation and the authoritative specification disagree, resolve the shared model or the specification deliberately (including the zh-CN mirror) and add regression tests for the failing path. A temporary workaround requires explicit maintainer approval, must be tracked in the review report, and must state its removal condition.

## 2. Prerequisites

| Requirement | Notes |
|---|---|
| Go >= 1.24 | `GO=/path/to/go` overrides the binary for helper scripts. |
| `flashcli-bundle` editable install | `pip install -e "./flashcli-bundle[infer,test]"`. |
| Rust MSVC (desktop profile) | `cargo test` from `desktop/`; Windows UI Automation also needs the built desktop exe and desktop API. |
| Native platform toolchain | Linux variants need Linux tools; Windows variants run natively on Windows with PowerShell and Windows binaries. |
| Git for Windows Bash | Windows profiles with `bash`-driven build/test steps resolve Git Bash (or `FLASHCLI_BASH`); `test_env_check.py` rejects the WindowsApps WSL alias. |
| WSL (optional Linux coverage on Windows; full `release`) | Full `release` on Windows needs the disposable `flashserver_test_ubuntu24` distro for Linux gate/test runs and a dedicated disposable Ubuntu 22.04 test distro for Linux package install smoke; ordinary profiles use WSL only with `--with-wsl`. |
| root / elevated steps | Linux `install_smoke` and release/install steps need root; the shared dedicated WSL environment runs as root by default (`FLASHCLI_WSL_USER` overrides). Windows clean-VM installer/CLI steps need Hyper-V, `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`, and the `clean-no-wsl-v3` / `wsl-ready-logon` checkpoints (override with `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` / `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`); `test_env_check.py` and `test_env_prepare.py` validate the variable, local VM, and checkpoints before any build. An already-admin process runs directly with zero UAC; otherwise the read-only VM status probe and the declared smoke steps reuse one per-workspace broker. |
| NVIDIA GPU | Required by default for `gate`, `scheduler`, `desktop.platforms.windows`, and other variants declaring a `gpu_block`; `test_env_check.py` reports it missing unless `--skip-gpu` is explicitly passed. |
| Network | Required for `flashhub`, `gate`, `install_smoke`, and release runs that access FlashHub/PyPI. Explicit environment proxies override the Windows system registry proxy, and `NO_PROXY`/`no_proxy` bypasses are preserved, matching browser access. |
| Test caches / disposable environments | Reuse prepared environments/toolchains/venvs/distros/VM bases and cache expensive artifacts; large fixed resources (weights, prepared bundles/models, wheels/uv caches, clean rootfs/golden VM images) may be pre-populated in `dist/` or configured roots (`FLASHCLI_TEST_WSL_ROOT`, `FLASHCLI_ACCEPTANCE_HOME`) and seeded into disposable environments via link/copy/overlay. Test temp files default next to the checkout on the same drive (`<checkout>-test-tmp`, for example `D:\flashcli-test-tmp`) and Go/uv caches plus release sessions live under the ignored `dist/` tree (`dist/cache/go-build`, `dist/cache/uv`, `dist/release-cache`), so runs stay off the Windows system drive when the repository is on another drive; `FLASHCLI_TEST_TMP` and `FLASHCLI_RELEASE_CACHE` override them. Mutating flows copy first; cleanup removes only per-run state/overlays and is mandatory on success, failure, and timeout (see [testing_standard.md](testing_standard.md) → Disposable environments). |

Elevation belongs only to explicitly declared Windows admin steps. Already-admin processes run directly and never start/contact the broker. A normal human session starts one per-workspace broker with a single UAC and reuses it for failures, retries, and later admin workflows; ordinary builds/tests/packaging stay non-elevated, nested elevation fails, and no unattended runner exists (see [testing_standard.md](testing_standard.md) → Elevated flows).

Formal `gate`, `install_smoke`, and `release` runs materialize the committed Git tree with `git archive` into an isolated cache session and run from that clean copy; ignored/untracked developer files never enter evidence. `--module` narrowing is rejected for `gate` and `release`; ordinary `dev`/`pr` iteration keeps the developer-tree shortcuts described here. The `dist/go` paths below inside a formal run are private outputs of that materialization.

Run the four workflow responsibilities separately:

```bash
python scripts/test_env_check.py pr
python scripts/test_env_prepare.py pr
python scripts/test_env_check.py pr
python scripts/test.py pr
```

`test_env_check.py` is read-only: its Python-extras check compiles and imports the required modules from current disk sources, runs `python -m pytest --version`, checks required distribution versions through package metadata (for example `uv>=0.14`), and requires `flashcli_bundle` to resolve from the current checkout. For Windows `install_smoke`/`release` it also checks the clean-VM capability (`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`, the local Hyper-V VM, and both required checkpoints); when non-elevated it uses the read-only `hyperv-vm-status` broker workflow, reusing the one-UAC broker later smoke steps need. `test_env_prepare.py` creates a dedicated `dist/test-env` virtual environment with uv or stdlib venv and installs repository dependencies there; uv uses copy mode so the disposable venv is isolated from cache inodes. Preparation is state-aware: a complete venv is skipped, missing modules or outdated repository extras are installed/upgraded in place, and an unhealthy interpreter or an environment still incomplete after incremental installation fails with a `--recreate` hint instead of rebuilding automatically. It validates the clean-VM resource for Windows `install_smoke`/`release`, auto-discovering and saving the unique local VM with both clean checkpoints into `dist/cache/test-harness.json` (or accepting `--windows-install-smoke-vm NAME`), and fails early with remediation when no matching VM/checkpoints exist; `test.py` and `test_env_check.py` load the saved selection when `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` is unset. System tools, GPU drivers, WSL, VMs, and virtualisation features themselves remain owned by their standard installers. `test.py` automatically runs the shared fast environment check once before executing tests and does not prepare, install, or manage the elevated worker. When the venv exists, `test_env_check.py` and `test.py` verify the interpreter starts and re-exec into it; `--recreate` rebuilds all selected environments, while `--recreate-venv` and `--recreate-wsl KIND` rebuild one role explicitly. Administrator workflows use the independent `scripts/elevated_runner.py` client and worker.

For Windows Linux coverage, add `--with-wsl` to `test_env_prepare.py` and `test_env_check.py`. Preparation creates or reuses one shared dedicated WSL environment used by all profiles, rebinds its editable `flashcli-bundle` to the current checkout, and configures portable Git access without cloning the distro. Missing or outdated repository Python extras are repaired in place; a ready distro is not restarted just to reconfigure it, and non-repository prerequisites are reported for their standard installers rather than triggering a rebuild. The check verifies the source binding, installed versions, and Git readability. `test.py` only uses that environment and leaves it intact after success or failure. Remove it only with `test_env_prepare.py --with-wsl --clean`; `--recreate` or the targeted `--recreate-wsl KIND` explicitly rebuilds it.

`test.py` automatically runs the fast local environment check once for the union of selected profiles before building or testing. Failure prints the preparation command and executes no tests. Standalone `test_env_check.py` uses the same implementation; `--network` enables deeper live-service probes and uses the Windows system proxy (registry plus environment overrides and `NO_PROXY`) so a browser-reachable endpoint is not reported as unreachable.

Build only the binaries the tests use:

```bash
bash scripts/build_dev_bins.sh
```

On Linux this produces `dist/go/flashcli-linux-amd64` and `dist/go/flashserver-linux-amd64`. On Windows, the runner's `dev-bins` step builds `dist/go/flashcli-windows-amd64.exe` with the project version injected; `e2e/windows` also builds a temporary `flashcli.exe`. Do **not** run `scripts/build_go.sh` for testing: it builds release assets, none of which the ordinary pytest suites use. Never borrow a Linux binary on Windows.

## 3. Test layout

```text
tests/
  unit/
    bundle/        bundle manifests, dependencies, infer, runtime layout
    models/        bundle-local model helpers
    runtime/       CUDA userland, native ABI, registration order
    scripts/       build-script bootstrap
    serve/         host-owned OpenAI/Anthropic protocols
  contract/
    conformance/   command surface and execution-ABI parity
  integration/
    apps/          apps API + fake FlashHub
    cli/           real CLI surface
    server/        real flashserver API
    serve/         real ServeEngine protocol matrix
    sync/          offline FlashHub sync
  e2e/
    gateway/       real daemon gateway + scheduler child
    bundle/        real bundle run/serve
    scheduler/     real GPU scheduler + host GPU reporting
    flashhub/      live FlashHub/PyPI contracts
    runtime/       install/runtime matrix
    flashrt/       real FlashRT headers and ABI echo
    desktop/       Windows UI Automation
    windows/       native Windows CLI/Python-infer run/serve and setup/Agent/daemon lifecycle acceptance
  release/         release build, install, and artifact checks
  bench/           benchmark helper tests only
  support/         paths, capabilities, fake services
  profiles.json    profile and module registry
```

Go tests stay next to their packages (`go/internal/*`). Focused profiles use `go test ./internal/<area>/...`; the default Go suite is `go test ./...`.

### Platform-neutral functional contracts

Development follows the cross-platform boundary in [architecture.md](architecture.md#cross-platform-module-boundary-required-reading) and the caller-contract rules in [testing_standard.md](testing_standard.md):

- A shared functional module has one caller-visible API and behavioral contract on every supported OS. OS mechanics (paths, executable suffixes, permissions, signals/process/job control, services/elevation, package provisioning, hardware/ABI probes) belong behind build-tagged platform adapters. Ambient reads such as `runtime.GOOS`/`platform.system()` are limited to thin host-default entry points/constructors that build explicit host facts or select an adapter; core policy accepts explicit facts or injected capabilities and does not branch on the ambient host OS.
- Shared tests simulate a caller who does not know the implementation: they call the same API with the same expectations on both OSes and inject a fake or explicit platform adapter for OS-dependent effects. They must not read the host OS or branch on path separators, `.exe`, permission bits, signal names, or OS-specific error text. Real-OS adapter tests are allowed only at the syscall boundary and never replace shared contract tests.
- Business/feature behavior is never platform-specific: do not create OS-tagged copies, platform fixtures, or profile exclusions for it. Real-OS adapter integration tests are a thin boundary acceptance layer, not another functional test suite; if a business expectation changes by OS, fix the abstraction.
- Paired profile variants use the same Go package entry (`./...` by default) and the same shared Python tests. A platform variant may differ only in required environment capabilities, real adapter steps, and declared GPU/install steps; it must not maintain a host-specific allowlist for a shared module.
- Shared tests must not add host-OS branches, duplicate platform test files, or platform-only profile exclusions. Changing an OS-dependent contract requires moving the mechanism behind an adapter and adding platform-neutral contract coverage; platform-tagged files are limited to thin genuine OS-adapter integration tests.

## 4. Profiles

`tests/profiles.json` is the only source of truth. Each profile is a scenario with explicit `platforms: {linux, windows}` variants; each variant declares its own required capabilities, budget, and selected paths/modules/commands. A profile has no implicit OS fallback: running it selects the current host's variant, and a missing variant fails preflight with a remediation hint.

| Profile | Linux variant | Windows variant | Use |
|---|---|---|---|
| `dev` | shared unit/contract tests + Go `./...` | the same shared tests and Go `./...` natively on Windows; only real OS adapter tests are build-tagged | Every edit |
| `pr` | dev + integration with real Linux dev binaries | the same shared integration suite natively on Windows; only genuine POSIX native-exec/ELF adapter fixtures stay platform-tagged | Before PR / merge to `dev` |
| `gateway` | gateway module + server Go tests, dev binaries | the same gateway module: shared server Go `./internal/server/...`, gateway E2E, and dev binaries natively on Windows | Gateway/API changes |
| `scheduler` | scheduler module + real GPU matrix + coverage, GPU required | scheduler module + coverage + shared host-GPU reporting + real native Windows GPU model matrix (`tests/e2e/scheduler/scheduler_windows.py`: preload, LRU model switch, crash recovery, idle stop/restart) | Scheduler/placement changes |
| `heavy` | unit, contract, integration, gateway, bundle E2E | shared unit/contract/integration + gateway/bundle/host-GPU E2E natively on Windows + `e2e/windows` native acceptance | Before `main` / RC |
| `flashhub` | live FlashHub/PyPI contracts | the same live Python and Go package contracts natively on Windows (no Linux substitution) | Nightly / before release |
| `github` | uv GitHub release fallback | the same uv GitHub fallback Go tests natively on Windows | GitHub fallback changes |
| `runtime` | Linux runtime/install matrix | Windows runtime/venv/uv/provision/cache contract tests; only genuine POSIX root/mode/ELF runtime adapter checks remain Linux-tagged | Runtime changes |
| `flashrt` | real FlashRT headers and ABI echo | only when Windows FlashRT headers/artifacts exist | Native ABI changes |
| `desktop` | `cargo test --manifest-path desktop/Cargo.toml` | `cargo test` + real Windows UI Automation acceptance; GPU block required by default | Desktop changes |
| `cli_commands` | real-binary standalone CLI command-surface smoke | the same command-surface smoke natively on Windows | CLI command changes; also selected by `gate` |
| `gate` | Linux correctness gate (shared tests, Go `./...`, format, release checks, scheduler GPU block) | native Windows correctness gate (same shared tests and Go `./...` as Linux, Python infer, gateway/scheduler/API tests, fail-closed lanes, Windows GPU block) | Release correctness gate |
| `install_smoke` | Linux package build + mandatory real install/startup smoke + standalone CLI install/upgrade/uninstall matrix and clean-environment CLI smoke | Windows native+WSL installer/embed build + mandatory clean-VM install, reinstall, and flavor-switch smoke + standalone CLI install/upgrade/uninstall matrix and clean-VM CLI smoke | Release packaging/install acceptance |
| `release` | Composition of `gate` + `install_smoke`; on Windows the Linux variants run in WSL | Native Windows `gate` + `install_smoke`; default full release runs both platforms | Publish gate and packaging |
| `bench` | benchmark helpers | benchmark helpers | Manual performance work |
| `coverage` | all Go packages | the same all-Go-packages coverage run natively on Windows | Coverage review |

`windows-python` is retired; its tests belong to the Windows variants of `dev`/`pr`/`heavy`/`runtime`/`gate` and the `windows` module (`e2e/windows`). Do not introduce OS+language profile names.

Run from the repository root:

```bash
python scripts/test.py dev
python scripts/test.py pr
python scripts/test.py gateway
python scripts/test.py scheduler                 # GPU required by default
python scripts/test.py scheduler --skip-gpu      # explicit, audited waiver
python scripts/test.py heavy
python scripts/test.py flashhub
python scripts/test.py github
python scripts/test.py runtime
python scripts/test.py desktop
python scripts/test.py cli_commands              # standalone CLI command surface
python scripts/test.py gate                      # current OS correctness gate
python scripts/test.py gate --skip-gpu           # waive only declared GPU block
python scripts/test.py gate --with-wsl           # Windows: native + WSL Linux gate
python scripts/test.py install_smoke             # current OS package + install smoke
python scripts/test.py install_smoke --with-wsl  # Windows: native + WSL Linux install smoke
python scripts/test_env_check.py release       # probe selected release environment
python scripts/test.py release --list-steps      # print executable release plan
python scripts/test.py release                   # all platforms by default
python scripts/test.py release --platform linux  # Linux host explicit partial run
python scripts/test.py release --platform windows
python scripts/test.py release --fresh           # bypass command outputs and Go's test-result cache
python scripts/test.py coverage
python scripts/test.py gateway scheduler
python scripts/test.py pr --module gateway
```

`gate` and `install_smoke` are standalone profiles; `release` only composes them. Plain `release` means **all platforms**:

- On Windows, plain `release` runs native Windows `gate` + `install_smoke` and runs Linux `gate` + `install_smoke` inside the shared dedicated WSL test environment. A Windows release host must have a working WSL distribution.
- On Linux, plain `release` fails closed because the host cannot provide native Windows evidence. The error prints the explicit Linux-only command: `python scripts/test.py release --platform linux`.
- `release --platform linux` runs only Linux `gate` + `install_smoke` (native on Linux; in WSL on Windows); `--platform windows` requires a Windows host and runs only the Windows variants; `--platform all` is the default.
- `--skip-gpu` is forwarded to the selected `gate` variants and waives only their declared `gpu_block`; the waiver is recorded in evidence and reports.
- `gate` and `install_smoke` are independently runnable for debugging and packaging. A package/install run does not include the correctness gate unless you run `gate` or `release`.

`gate` correctness and GPU rules:

- shared platform-independent tests are included in both the Linux and Windows variants; Linux gate evidence never replaces Windows gate evidence;
- `gate` requires a GPU by default through its declared `gpu_block`: the Linux variant runs scheduler coverage plus the scheduler Go/GPU matrix, while the Windows variant runs the real GPU doctor/env-key acceptance block. Missing GPU or a missing native ABI fails preflight with a `--skip-gpu` hint;
- `--skip-gpu` prints a warning, skips only the declared `gpu_block`, continues the required non-GPU gate, and records `waivers.gpu` + skipped block names;
- if nothing executable remains after a waiver, the run fails.

`install_smoke` builds real packages and performs real installation/startup checks. On Windows it builds the real desktop client, both Inno installers (native default + WSL), and the embed zip, then verifies the clean-VM scenarios with observable progress assertions: clean native install (`clean-no-wsl-v3`, no WSL invocation); clean WSL install (`wsl-ready-logon`); WSL-over-WSL reinstall; WSL→native switch; and native→WSL switch. Each phase checks the installed flavor, runtime/Agent readiness and health, payload hashes, uninstall, and cleanup. Package building is a normal-privilege `windows-package-build` step; native and WSL clean-VM smoke are separate `requires: [admin]` steps (`windows-installer-native-smoke` with a 1500s hard timeout/600s expected budget and `windows-installer-wsl-smoke` with 1500s/900s). A failed flavor retries only its smoke step against the already-built package evidence, and each clean-VM scenario defaults to a 1200s timeout. On Linux amd64 it builds and install-smokes the native package and cross-builds the arm64 package for inspection only; an arm64 host runs the native Linux package variant. `pr`, `heavy`, and `gate` Windows variants also build the host `flashcli-windows-amd64.exe` dev binary for Windows CLI/contract tests. The Ubuntu 22.04 baseline still applies to Linux package builds. `install_smoke` requires root on Linux. On Windows the native installer, WSL installer, and standalone CLI clean-VM smoke steps use Hyper-V (`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`): already-admin runs with zero UAC, otherwise one human-approved broker UAC is reused; ordinary package phases stay non-elevated. Host smoke without a VM is not clean evidence.

`--list`/`--list-steps` inspect the selected variants and plan without creating a WSL distro or requiring capabilities. `test_env_check.py` probes the selected variants and prints the concrete WSL/GPU plan.

### Windows development execution

On Windows, profiles default to their native Windows variant. WSL is used only when `--with-wsl` is passed or when `release` explicitly runs the Linux half of an all-platform release. The disposable test distro is `flashserver_test_ubuntu24` (see §7), and `--list`/`--list-steps` never create a distro. Profiles without a native Windows variant fail preflight with a clear message and suggest `--with-wsl` for Linux/WSL coverage; they never show a Linux pass as a Windows pass. Every profile except Linux-only `flashrt` has native Windows execution.

When a Linux variant is selected explicitly or by `release`, the runner forwards PyPI/proxy/HuggingFace, scheduler routing/cache, and test-timeout variables into WSL; path-valued variables (`FLASHCLI_ACCEPTANCE_HOME`, `FLASHCLI_SCHEDULER_HOME`, `FLASHCLI_TEST_PY312`, `FLASHRT_INCLUDE_DIRS`) must already be WSL paths. The distro's own `~/.flashcli/mirror.env` also applies.

`scripts/verify_e2e.sh` is a Linux-only compatibility wrapper:

| Invocation | Profile |
|---|---|
| `verify_e2e.sh` | `pr` |
| `verify_e2e.sh --heavy` | `heavy` |
| `verify_e2e.sh --heavy --network` | `release --platform linux` (explicit Linux partial run; full all-platform release requires Windows evidence) |
| `verify_e2e.sh --network` | `pr flashhub` |

The old `--gpu` flag was removed: GPU blocks are required by default, and `--skip-gpu` is the explicit audited opt-out. The old `windows-python` profile is also removed; Windows coverage lives in each profile's Windows variant.

## 5. Zero-skip contract

A required profile must report `skipped == 0`.

1. Missing capability is checked **before** collection and exits with `[test-profile] ERROR`. It never becomes a skipped test.
2. Required suites must not use `pytest.skip`, `pytest.mark.skipif`, `pytest.importorskip`, or environment-variable gates.
3. Platform-specific adapter tests may be excluded by a platform variant's directory/module selection or Go build tags only at the real syscall boundary. Shared contract tests and their Go package entry are the same on both platforms; host OS/package allowlists for a shared module are not permitted. Missing capability fails preflight or returns the module's stable unsupported contract, never a silent skip.
4. The only permitted omission is an explicitly declared capability block waiver (e.g. `--skip-gpu` skipping `gpu_block`). It prints a warning, is recorded in the report/evidence with the skipped block names, and never turns required tests into skips.
5. Go live/benchmark/GitHub tests use `//go:build live`, `//go:build bench`, or `//go:build github`; the default `go test ./...` has no skips.
6. `xfail(strict=True)` is allowed only for a known bug with an issue link and an expiry date, never for a missing environment.
7. `--allow-skips` is a local debugging escape hatch. It is forbidden in PR and release runs.

Each run writes:

```text
dist/test-reports/<profile>-<platform>.xml   JUnit
dist/test-reports/<profile>-<platform>.json  variant: commit, requirements, counts
dist/test-reports/<profile>.json             aggregate variant report
```

The JSON report records `passed`, `failed`, `skipped`, selected modules, and the environment. A release gate checks the commit, tree fingerprint, clean working tree, heavy/network flags, `strict=true`, cleanup status, and `skipped=0` in `dist/e2e-pass.json`. The release profile also refuses to start unless HEAD is on `origin/dev` (`dev` is PR-only); see [release_verification_standard.md](release_verification_standard.md) §3.

## 6. Contract checks by change type

| Change | Required work |
|---|---|
| Any observable behavior change | Update the authoritative doc and its `.zh-CN.md` mirror in the same change, using the mapping in [documentation_standard.md](documentation_standard.md#7-behavior-and-contract-documentation-sync). Code and tests alone are an incomplete change. |
| OS-dependent behavior in a shared module | Keep the caller-visible API/contract identical across OSes; move host mechanics behind a platform adapter or pass explicit host facts; add the same platform-neutral contract tests with fake platform values and run them natively on both platforms. Do not add `runtime.GOOS`/`platform.system()` branches or platform-only exclusions to shared tests/profiles; update [architecture.md](architecture.md) and [testing_standard.md](testing_standard.md) when the boundary changes. |
| HTTP API (`/v1/*`, `/api/v1/*`) | Update `go/internal/server/openapi.yaml` (the **single** contract; embedded and served at `/openapi.yaml`). Update `docs/flashserver_api.md` + `.zh-CN.md` (`/docs` renders the contract automatically), the desktop caller, and an acceptance/unit test. Grep the old path and confirm it returns 404. |
| CLI command/flag | Command help + CLI tests; `tests/contract/conformance/test_command_parity.py` if the command surface changed. |
| Desktop behavior | `desktop/README.md`, `docs/flashserver_desktop.md` + `.zh-CN.md`, `cargo test`; run the `desktop` profile for UI changes. |
| Bundle manifest / execution ABI | Authoritative spec + `.zh-CN.md`, bundle `README`/`BUILD`, `flashcli bundle validate`, conformance fixtures. |
| Scheduler / gateway placement | `docs/flashserver_gateway_scheduler_spec.md` + `.zh-CN.md`; run `gateway` and, when hardware is available, `scheduler`. |
| Docs only | [documentation_standard.md](documentation_standard.md) checklist. |

Do not land a behavior change with only code and tests: the authoritative doc and its zh-CN mirror are part of the change. The mapping is in [documentation_standard.md §7](documentation_standard.md#7-behavior-and-contract-documentation-sync); examples include `docs/cli_guide.md` for CLI changes, the scheduler spec for placement/lifecycle changes, and `docs/flashserver_desktop.md` for desktop behavior. Reviewers must check the doc claims against the implementation (status codes, defaults, limits, paths, and error codes); a doc that contradicts code is a defect even when the doc was not otherwise touched.

Do not land an API change with only the handler and a unit test: the OpenAPI contract, API index, console reference, desktop caller, and zh-CN mirror are part of the change.

## 7. Stale-binary and environment rules

- Profiles that use `dev_bins` either build them (the `dev-bins` step) or, when reusing them (`--no-build` or a variant that does not build), refuse binaries older than `go/` sources. The runner checks before collection and fails fast with a rebuild command; the pytest fixtures repeat the check for a single-file run.
- `FLASHCLI_GO_BIN` / `FLASHSERVER_BIN` explicitly set by the caller are trusted; the freshness check is skipped.
- `PYTHON_BIN=/path/to/python` selects the interpreter for the runner.
- `FLASHCLI_ACCEPTANCE_HOME` reuses the uv/Python/venv cache between runs (default `dist/cache/acceptance` under the repo). It is a cache root: per-test mutable `FLASHCLI_HOME` must still be a test-owned temp directory, and tests must not leave mutable state in the shared cache.
- Reuse prepared test environments and expensive build products rather than rebuilding them per test/run: a session/profile should prepare a toolchain, venv, daemon base, WSL distro template, or VM base once and reset only the cheap mutable layer (temp home/logs/ports/overlay) per test. Expensive items (model weights, prepared bundles/model caches, torch/CUDA/Python wheels, uv caches, Go/Rust build caches, clean rootfs/golden VM images, installer toolchains) should be prepared once in a cache directory (`dist/...`, `FLASHCLI_TEST_WSL_ROOT`, or the acceptance home) instead of redownloaded or rebuilt every run. Disposable environments may symlink/junction, bind, hardlink/reflink, overlay, or copy from that cache; tests that mutate a resource (missing-weight pull, resync, unload, app install, cache repair) must mutate a copy inside the disposable environment. Cache entries are keyed by revision/ABI/toolchain/checksum and invalidated only when inputs change; cleanup/reset must be link-safe, remove only per-run state, and must not delete the canonical cache or reusable base environment. Go and pytest use their own result mechanisms as described in [testing_standard.md](testing_standard.md). Packaging and tests that observe live system state still run against current artifacts. `--fresh` bypasses explicit command-output reuse and Go's native test-result cache; it does not delete expensive resource caches.
- `FLASHCLI_TEST_PROBE_TIMEOUT_S`, `FLASHCLI_TEST_INDEX_TIMEOUT_S`, `FLASHCLI_TEST_SLOW_PROBE_S`, and `FLASHCLI_TEST_HEARTBEAT_S` tune the separate environment check and step visibility. The automatic check is fast and local; explicit `python scripts/test_env_check.py PROFILE --network` probes the configured PyPI index and external services so a wrong mirror is reported before a long run.
- `python scripts/test_env_check.py release` runs the same fast local check interactively. `test.py` invokes it automatically once for the selected profile union; `--network` adds optional live-service probes. `test.py release --list-steps` prints the step plan and budgets without requiring the environment.
- Only ordered command steps with declared outputs reuse successful artifacts for the same tree. Go and pytest do not use runner-owned verdict state. `--fresh` bypasses explicit command outputs and Go's result cache instead of clearing unrelated tool caches.
- On Windows, `test_env_prepare.py --with-wsl` prepares one shared dedicated Ubuntu test environment under `D:\WSL` (or `FLASHCLI_TEST_WSL_ROOT`). Every profile reuses it through `test.py`. `test_env_check.py --with-wsl` inspects that same environment. Normal runs do not clean it; only explicit `--clean` removes it and explicit `--recreate`/`--recreate-wsl KIND` rebuilds it. Native Windows tests do not require WSL.
- Linux **package install smoke** uses the shared dedicated Ubuntu 22.04 test environment prepared and checked through `test_env_prepare.py` / `test_env_check.py --with-wsl`. It is never a daily driver or host runtime distro and remains available after a run until explicit `--clean`; a host override is explicit, audited, and not release evidence.
- Windows installer smoke is clean-VM only. The native installer runs in a no-WSL checkpoint (`clean-no-wsl-v3`, must not invoke `wsl.exe` or create a scheduled task). The WSL installer runs in a WSL-ready checkpoint (`wsl-ready-logon`) using `flashserver_test_win_ubuntu24`, then the same guest verifies WSL-over-WSL reinstall, WSL→native switch, and native→WSL switch before cleanup. Every phase checks flavor, Agent-ready health, payload hashes, uninstall, and cleanup. Use the clean Hyper-V harness in `tests/release/windows-vm/`; every run must restore the checkpoint and clean installer state, logon entries/tasks, test distro, processes, ports, and temp dirs. Native lifecycle E2E (`tests/e2e/windows/test_native_runtime_lifecycle.py`) runs non-elevated, uses only an isolated `LOCALAPPDATA`/`FLASHCLI_HOME`/prefix/port and a unique HKCU Run value, and verifies uninstall cleanup as well as crash cleanup via Job Objects.
- Desktop runs use a temporary `LOCALAPPDATA` for the client and must target a disposable daemon with a disposable cache copy. The preflight must verify that target (not just `/health`), reject the host runtime/installed daemon unless an explicit override is set, and pass the daemon distro/home explicitly rather than hardcoding `flashserver_ubuntu`.
- `FLASHCLI_SCHEDULER_PORT` selects the scheduler port when the default `8795` is reserved (for example a Windows Hyper-V excluded range).
- Every `gate` variant declares a required `gpu_block`; missing GPU or native ABI fails preflight with a `--skip-gpu` hint. `--skip-gpu` waives only that block, records the waiver, and lets the non-GPU gate continue. `release` forwards the waiver to its selected `gate` variants. `scheduler` and `desktop` follow the same rule for their GPU-dependent parts.
- Desktop profile: `python scripts/test.py desktop` auto-provisions a disposable `windows-wsl` daemon (the default and only auto target implemented today; native Windows/Linux auto targets remain reserved with the same wrapper contract) through `tests/e2e/desktop/run_desktop_acceptance.py`. The harness uses a prepared read-only base home in the disposable test WSL distro (`FLASHCLI_DESKTOP_BASE_HOME`, default `/root/.flashcli/desktop-acceptance-base`) as the overlayfs lower layer, builds missing/stale Linux `flashcli`/`flashserver` dev binaries from the current tree, starts a fresh daemon with the current binaries on a free loopback port, auto-detects cached serve models (or uses `FLASHCLI_DESKTOP_MODELS`; first two = scheduler/UI pair, third = disposable unload model; bundle refs are rejected), starts a temporary host loopback proxy only when WSL cannot reach FlashHub directly, and on success/failure/timeout/cancellation stops processes, unmounts/removes per-run state, closes the port/proxy, and terminates the test distro. Stale runs from interrupted invocations are cleaned before each run, so re-running needs no manual daemon startup. Preflight verifies the disposable distro/base and rejects `flashserver_ubuntu`/daily distros unless `FLASHCLI_ALLOW_HOST_DESKTOP=1` is recorded as a non-clean-evidence waiver. Explicit disposable-daemon mode is still supported by setting `FLASHCLI_DESKTOP_API_URL`, `FLASHCLI_DESKTOP_MODELS`, `FLASHCLI_DESKTOP_WSL_DISTRO`, and `FLASHCLI_DESKTOP_WSL_HOME`; the API URL must point at a disposable daemon with a disposable cache copy, never the user's host installation or host runtime distro. Flows run as `preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler`; each has its own `FLASHCLI_DESKTOP_FLOW_TIMEOUT` (default 240 s) and a timeout is a failure, not an infinite wait. All mutating flows (preload/resync, unload, app install/config/uninstall, UI scheduler-setting save, optional hub weight delete/pull) must target only the disposable daemon; the scheduler flow uses `-NoUnload`. Client state uses a temporary `LOCALAPPDATA` and is removed on success/failure/timeout. Set `FLASHCLI_DESKTOP_MULTI=0` for a UI-only run (and when the base home has fewer than three cached serve models).

## 8. Definition of done for a PR

- [ ] `python scripts/test.py dev` passes on the current platform with `skipped == 0`.
- [ ] Shared functional modules keep one caller-visible contract across OSes: no new host-OS checks, host path/suffix/permission/signal/error-text assertions in shared tests, no business/feature tests under platform-specific test files, no duplicate shared contract tests, and no platform-only Go package/test allowlist for a shared module.
- [ ] OS-dependent effects are behind a platform adapter and covered by the same platform-neutral contract tests with explicit host facts/fake adapters; only narrow real-OS adapter tests are build-tagged, and each supported platform has native contract evidence.
- [ ] `python scripts/test.py pr` passes for API/CLI/daemon/cache changes; shared tests are verified on the host OS and, where supported, both platform variants have native evidence.
- [ ] `python scripts/test.py heavy` passes on the current platform before `main` or an RC.
- [ ] Scheduler/gateway changes run `gateway`; scheduler/placement changes run `scheduler` or `gate` on a GPU host. `gate` requires GPU by default; use `--skip-gpu` only as an explicit audited waiver. The scheduler profile includes `scripts/check_scheduler_coverage.py` and the real GPU matrix.
- [ ] Scheduler-critical changes run `go test -race ./internal/server` three consecutive times; flaky timing/wait tests are fixed, not retried.
- [ ] New scheduler transitions follow [logging_standard.md](logging_standard.md) and have tests that assert the stable event/fields.
- [ ] Removed scheduler mechanisms have their old tests removed in the same change and replacement coverage at the new boundary.
- [ ] Desktop changes run `cargo test` on the current platform and the `desktop` Windows variant (including the default multi-model flow) needs a GPU and two cached serve models; `--skip-gpu` is an explicit waiver only.
- [ ] Release/package changes run `gate` and `install_smoke` on the relevant platform variants; on Windows, `--with-wsl` adds Linux coverage when the change affects shared code.
- [ ] Authoritative docs and zh-CN mirror updated for every behavior change (documentation_standard §7); removed endpoints return 404.
- [ ] New/changed tests run in a disposable/isolated environment, reuse prepared environments and large fixed resources from a cache without mutating them, avoid rebuilding expensive setup per test/run, and clean up on success/failure/timeout with no host-visible leftovers.
- [ ] No stale `dist/go` binaries, secrets, weights, or build output committed.
- [ ] Commits are logical Conventional Commits; branch is rebased on `dev`.
- [ ] Documentation links resolve and `docs/README.md` indexes new docs.

## 9. Failure handling

| Symptom | Action |
|---|---|
| `[test-profile] ERROR: missing requirements` | Install the missing capability or select a profile variant that does not require it. |
| `missing GPU` / `missing native ABI` | Use a supported GPU host, or pass `--skip-gpu` only to explicitly waive the declared `gpu_block`; the report records the waiver. |
| `profile has no <os> variant` | Run on the matching OS, or on Windows pass `--with-wsl` to explicitly run the Linux variant; this never counts as native Windows evidence. |
| `release requires all platforms` on Linux | Run `python scripts/test.py release --platform linux` for a partial Linux-only run, or use a Windows host with WSL for the full all-platform release. |
| `skipped > 0` | Move the test to the module/profile variant that owns its environment; do not weaken it with `skipif`. |
| Stale binary | Run `scripts/build_dev_bins.sh`, then rerun. |
| New endpoint returns 405 instead of 404 | Check route ordering/catch-all patterns; add the path to an acceptance test. |
| Cleanup fails or leaves host state | Fix cleanup, remove the stale environment, rerun with `--fresh`; the run is not valid evidence. |
| Docs/API drift | Fix the authoritative contract first, then the index/console/mirror. |
| Flaky or environment-only failure | Reproduce with the same profile; record the command and environment in the PR. Do not mark green without a run. |

## 10. Scheduler-critical changes

`go/internal/server/scheduler.go`, the gateway admission path (`serveModelRequest`, `acquireForRequest`, `fastFailInferenceQueue`, `nonGatedTimeout`), the Manager drain/health path, and the serve-host inference gate are **scheduler-critical**. A change there is incomplete unless all of the following are true.

1. **Flow inventory.** The PR lists every affected flow: acquire → wait/queue → evict/preempt → drain/resume → stop/start; fast-fail; non-gated timeout; client cancel; child crash; idle stop; shutdown.
2. **Verification.** Follow [testing_standard.md](testing_standard.md) §11: branch tests for every decision, flow tests, the real GPU/scheduler profile, three consecutive `go test -race ./internal/server` runs, and log-contract tests. The Linux `gate` variant always runs the coverage gate and requires its GPU block by default; `--skip-gpu` is an explicit, recorded waiver and is not a green GPU matrix. The Windows gate runs the server scheduler/gateway tests with platform-aware fixtures and the GPU doctor/env-key block. The `scheduler` profile has a native Windows variant too: coverage gate plus the real Windows daemon/model matrix (`scheduler_windows.py`).
3. **Coverage gate.** `python scripts/test.py scheduler` must stay green: 100% statement coverage for `scheduler.go`, `scheduler_log.go`, and the listed admission/drain/start/evict/preempt functions. A new branch needs a deterministic test or a documented test seam.
4. **Log contract.** New transitions use the `sched` schema in [logging_standard.md](logging_standard.md); tests assert the event and stable `key=value` fields, not raw error text.
5. **Old-scheme cleanup.** Deleting or replacing a scheduler mechanism deletes its tests and adds replacement coverage at the new boundary in the same change. No host-FIFO test may remain after the host FIFO is removed.
6. **Contracts.** Update [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md)
   + `.zh-CN.md` and the OpenAPI/API contract for every behavior change.

The `scheduler` profile's `scheduler-coverage` step enforces 100% statement coverage for `scheduler.go`, `scheduler_log.go`, and the listed admission, drain, eviction, preemption, and start functions. A green run without these steps is not scheduler acceptance.
