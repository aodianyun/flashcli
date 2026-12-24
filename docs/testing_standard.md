# Testing standard

<p align="right"><strong>English</strong> · <a href="testing_standard.zh-CN.md">简体中文</a></p>

This is the authoritative standard for **adding or changing tests**. The
pre-merge process is in
[development_verification_standard.md](development_verification_standard.md);
release gating is in
[release_verification_standard.md](release_verification_standard.md).

## 1. Principles

1. **Tier + module + profile + platform variant.** Directories encode the
   execution boundary and the owning module. `tests/profiles.json` defines
   profile scenarios and explicit `platforms.linux` / `platforms.windows`
   variants. Profile names, module names, and JSON keys are `snake_case`
   (`install_smoke`, `gpu_block`, `platforms`, ...); OS+language profile names
   such as `windows-python` are not allowed.
2. **Current platform by default; WSL is explicit.** A profile runs its variant
   for the host OS. On Windows, `--with-wsl` runs the native Windows variant
   (when one exists) and also runs the Linux variant in the disposable WSL test
   distro; it never silently replaces the Windows variant with WSL. A profile
   with no variant for the current OS fails preflight with a remediation hint.
3. **OS-independent tests for one caller contract.** Every shared functional
   module exposes the same caller-visible API and behavior on every supported
   OS. Shared/contract tests assert that contract from the caller's point of
   view and must not inspect the host OS (`runtime.GOOS`, `platform.system()`,
   `os.name`, `sys.platform`) or branch on path separators, executable suffixes,
   permission bits, signals, or OS-specific error text. OS differences are
   injected through an explicit platform value/fake adapter or exercised only
   in a real-OS adapter test at the syscall boundary. The same test code runs
   natively in every supported variant; a Linux pass never proves Windows
   behavior, so every variant still needs its own native evidence.
4. **Selected means executed.** A test selected by a profile variant must run.
   Missing hardware, network, binaries, or Python extras is a **profile
   failure**, not a skipped test. Only an explicit, declared capability waiver
   (for example `--skip-gpu` for a declared `gpu_block`) may omit that capability
   block; the waiver prints a warning and is recorded in the report. Required
   suites still report `skipped == 0`.
5. **No hidden coverage.** A test outside the profile is not collected; it is
   never silently skipped. Required profiles report `skipped == 0`.
6. **Real boundaries where they matter.** Use real binaries, real HTTP sockets,
   and real subprocesses for integration/E2E. Use local fakes only for external
   services (FlashHub, PyPI) that would make the test non-deterministic. Release
   tests must compile and package the real artifacts; a mocked build, a
   pre-baked binary, or a checksum-free install never counts as release evidence.
   Every bug fix reproduces the reported symptom through the same entry point and
   environment where it occurred. Lower-layer tests (a parser, a graphical
   primitive, or a platform adapter called directly) do not cover a wrong
   decision or wiring above them. When behavior depends on a host fact such as a
   TTY, inject that fact into the shared decision test and exercise the real OS
   boundary separately (for example a nested pseudo-terminal for a foreground
   terminal flow).
7. **One behavior per test.** Prefer a focused test with an explicit failure
   message over a large flow that hides which assertion failed.
8. **Isolated state; disposable environments by default.** Every test gets its
   own home/temp directory and ports. Tests must not depend on a previous test or
   on the developer's `~/.flashcli`. Any flow that mutates runtime, cache, app,
   service, package, registry, task, or host-install state runs in a disposable
   environment (per-test temp state, dedicated daemon, disposable WSL distro, or
   throwaway VM); it must never target the developer's live home, host daemon,
   host runtime WSL distro, or installed product. Isolation must be verified,
   not assumed from a health probe alone.
9. **Bounded and auditable.** Every profile step has a hard timeout, a heartbeat,
   and, for release/install steps, an expected duration and declared outputs.
   Every test that runs a subprocess or network call sets an explicit timeout; the
   committed pytest timeout (600 s) and the runner no-output stall bound (default
   600 s) are backstops, not substitutes. A stalled mirror or subprocess is a
   timed failure with a remediation message, never an invisible wait. Release
   steps are resumable only for the same commit/tree and only when their declared
   outputs still exist. Long-running installer/setup acceptance must assert
   observable progress (for example the Inno progress trace in the installer
   log), not only exit code, health, or payload hashes.
10. **Thin caches for large immutable resources.** Large fixed, pre-provisionable
    resources (model weights, prepared bundle/model caches, toolchains, Python/uv
    caches, clean rootfs/VM golden images, installers) may be prepared ahead of
    time in stable cache directories such as `dist/` or the documented external
    cache roots (`FLASHCLI_TEST_WSL_ROOT`, `FLASHCLI_ACCEPTANCE_HOME`, default
    `dist/cache/acceptance`). Disposable
    environments seed from those caches through symlink/junction, bind mount,
    hardlink/reflink, overlay, or golden-image copy instead of re-downloading
    them. Cache entries are read-only inputs: mutating flows copy or
    copy-on-write into their disposable environment, and cleanup must never
    mutate or delete through a link into the cache.
11. **Reuse before rebuild.** Reuse prepared environments, toolchains, daemon
    bases, OS templates, and caches whenever isolation still holds. Build an
    expensive environment once per session/profile or persistent cache; reset
    only the cheap mutable layer (temp home, logs, ports, overlay) per test or
    per flow instead of recreating a venv, Python toolchain, distro, VM, or
    re-downloading weights for every test/run. Any setup that takes significant
    time or downloads/builds large artifacts must have a reusable/cached path
    keyed by version, ABI, source revision, and checksum, invalidated only when
    those inputs change. Reuse must not leak mutable state or secrets between
    tests/runs, and cleanup deletes only per-run state/overlays, not the shared
    prepared base/cache. Release evidence is never satisfied by a cached build
    output or cached test result: release steps still build real artifacts from
    the current tree and execute every selected test.

## 2. Layout and ownership

```text
tests/
  unit/<module>/          pure Python/protocol; no daemon, no network, no GPU
  contract/<module>/      stable CLI/API/manifest/ABI contracts
  integration/<module>/   real dev binaries and local fake services
  e2e/<module>/           real daemon, bundle, GPU, network, Windows UI
  release/                release artifacts and clean install
  bench/                  benchmark helpers only
  support/                paths, capabilities, fake services, shared fixtures
  profiles.json           profile and module registry
```

| Directory | May use | Must not use |
|---|---|---|
| `unit` | temp files, TestClient, pure subprocess stubs | real daemon, real network, GPU, pulled bundles |
| `contract` | Go/Python binaries, fixture bundles, local HTTP | GPU, live FlashHub, bundle venv |
| `integration` | real `flashcli`/`flashserver`, local fake FlashHub | GPU, live internet, release artifacts |
| `e2e/gateway` | real daemon + scheduler + ServeEngine child | live external services |
| `e2e/bundle` | real bundle venv and inference | GPU unless the file is in `e2e/scheduler` |
| `e2e/scheduler` | real GPU, real VRAM, real child crash | fake GPU accounting |
| `e2e/flashhub` | live FlashHub, PyPI | offline-only assertions |
| `e2e/desktop` | real Windows window + UI Automation | HTML console/mock API |
| `e2e/windows` | real native Windows CLI, uv venv, `Scripts\python.exe`, bundle run/serve, native setup/Agent/daemon lifecycle (HKCU logon entry, Job Object cleanup, Agent-managed `/v1/runtime/ensure`), fail-closed native lanes | POSIX-only fixtures or Linux ABI assumptions |
| `release` | real release builds, installers, install scripts | ordinary feature assertions |

Go tests stay in the package they cover. Use `//go:build live`,
`//go:build bench`, or `//go:build github` for opt-in external tests; never an
environment-variable `t.Skip`.

## 3. Where to add a test

| Change | Tier | Typical command |
|---|---|---|
| Protocol/infer helper | `unit/bundle` or `unit/serve` | `python scripts/test.py dev` |
| CLI command surface | `contract/conformance` | `python scripts/test.py pr` |
| Manifest/ABI rule | `contract/conformance` + fixture | `python scripts/test.py pr` |
| CLI behavior | `integration/cli` | `python scripts/test.py pr` |
| Standalone CLI command surface | `e2e/cli_commands` | `python scripts/test.py cli_commands` (also in `gate`) |
| Server API/settings/jobs | `integration/server` | `python scripts/test.py pr` |
| App install/activation | `integration/apps` | `python scripts/test.py pr` |
| Offline sync | `integration/sync` | `python scripts/test.py pr` |
| Gateway request/scheduling | `e2e/gateway` | `python scripts/test.py gateway` |
| Real bundle run/serve | `e2e/bundle` | `python scripts/test.py heavy` |
| Real GPU placement/eviction | `e2e/scheduler` | `python scripts/test.py scheduler` |
| Live FlashHub/PyPI contract | `e2e/flashhub` | `python scripts/test.py flashhub` |
| Desktop Rust tests + UI | `desktop` profile (`cargo test`; `e2e/desktop` UI) | `python scripts/test.py desktop` |
| Native Windows Python infer | `e2e/windows` | `python scripts/test.py gate` (Windows variant; also `heavy` Windows) |
| Release correctness/artifacts | `release` | `python scripts/test.py gate` |
| Platform package + install smoke | package scripts + `install_smoke` (includes standalone CLI clean-environment install smoke) | `python scripts/test.py install_smoke` |

If a test needs two tiers (for example “real daemon + fake GPU”), put it in the
lowest tier that owns the environment and add a capability to the profile.

The release workflow is three profiles: `gate` (correctness gate with
`platforms.linux` and `platforms.windows`, including the `cli_commands`
profile's tests), `install_smoke` (platform package build plus real
install/startup smoke and the standalone CLI install/upgrade/uninstall lifecycle
matrix and clean-environment install smoke with `platforms.linux` and
`platforms.windows`), and `release` (composition
of both across all platforms).
Plain `release` means **all platforms**: on Windows it runs native Windows
`gate` + `install_smoke` and the Linux `gate` + `install_smoke` in WSL. On Linux
it fails closed with a hint to run `release --platform linux`, because a Linux
host cannot provide native Windows evidence. `gate` requires GPU resources by
default; missing GPU fails preflight with a `--skip-gpu` hint. See
[release_verification_standard.md](release_verification_standard.md) §3 for the
exact modules and evidence each profile produces.

### Standalone CLI command and install acceptance

The standalone `flashcli` verification is split strictly by responsibility:

1. **Layer 2 — command behavior (`cli_commands`, gated on both platforms).**
   `tests/e2e/cli_commands` runs a real-binary command-surface smoke covering
   every top-level command and documented subcommand (`--help`/`version`/`help`,
   `doctor`, `du`, `models list/show`, `bundle validate`, `cache clean`,
   `bundle clean`, shell completions, and clean argument errors for
   `pull`/`run`/`serve`/`bundle install|sync|validate`). Deep functional
   execution of `pull`/`run`/`serve` remains in the integration/e2e profiles.
   This profile does not install, upgrade, uninstall, or purge the CLI.
2. **Layer 3 — install/upgrade/uninstall lifecycle (`install_smoke`, thus in
   `release`).** `install_smoke` has two CLI lifecycle steps on each platform:
   - `cli-install-matrix` builds real `flashcli` and `flashserver` binaries from
     the checkout, serves a local fake release over loopback HTTP, and runs the
     real PowerShell or POSIX installer in isolated temporary directories.
     Every installation uses mirror mode (`install.ps1 -Mirror` /
     `install.sh --mirror`) and the local release base so the tests stay
     offline. Cases cover directory combinations (default, only install dir,
     only home, both), wheel download/checksum failures, legacy release without
     a wheel, upgrade with and without wheel replacement, missing/invalid
     markers, legacy uninstall, `uninstall` vs `purge`, POSIX PATH symlink and
     managed rc blocks, Windows HKCU PATH-independent default paths and
     unknown-binary `-Force`, and the `flashserver modelserve --help` entry with
     no `flashcli` on PATH. Destructive lifecycle cases also verify that
     `uninstall`/`purge` abort without changes on EOF, Enter, `n`, or `yes`,
     accept explicit `y`, and that `-y`/`--yes` skips only the confirmation.
   - `cli-standalone-linux-smoke` runs `install.sh --mirror` in the disposable
     Linux test distro, and `cli-standalone-windows-smoke` runs `install.ps1
     -Mirror` in the clean Windows VM checkpoint (`clean-no-wsl-v3`). Both
     consume the real `dist/go` binaries and a real `flashcli_bundle-*.whl`
     built from the current checkout, exercise the default install root, PATH
     activation, version, uninstall-keeps-data and purge-removes-data, and clean
     up after themselves.

   These steps test artifacts built from the current commit before publishing;
   verifying the public published release URL remains a separate post-publish
   check.

### App install/prepare acceptance

Any change to `internal/apps`, `host.Pull`, app management endpoints, or the
desktop app flow must cover the real flow, not only a mocked `Prepare`:

- fresh install → prepare → each model appears in `GET /api/v1/models` with
  `bundle_cached` and `weights_cached` true; app state is `prepared`;
- reinstall when app state says `prepared` but the bundle marker is truncated:
  the `AlreadyReady` shortcut must fall through, `host.Pull` repairs the marker,
  and the model becomes visible;
- force reinstall re-runs pull (it must not trust the previous `prepared` flag);
- cancel install → `canceled` (not `failed`), and a retry succeeds;
- interrupted `configuring` returns to `prepared` with a retry hint;
- a corrupted uv wheel cache recovers automatically (no manual cache clean);
- a Windows-only app can be prepared on the Linux host;
- uninstall keeps model caches unless `--purge-models` is set.

### flashserver API flows

Any new or changed flashserver endpoint, request field, or response field must
also be driven through the real daemon over HTTP (not only a Go handler unit
test). The acceptance tests live in `integration/server` and `integration/apps`;
inference belongs in `e2e/gateway`. Cover each changed flow:

- **Model disk:** preload → `GET /api/v1/models` → serve options → clean/unload.
  Requests use `model`; the list row exposes normalized `model`
  (`namespace/model:version`) plus the display-only `bundle_ref`; jobs, scheduler
  rows, logs, and clean results use `model`; no `ref`/`refs`/`requested_model`
  appears in an external payload. Cover versioned and versionless preload
  (versionless = latest cached version, repaired if incomplete, else catalog latest), versioned clean
  (one version) and versionless clean (all versions), and local-first behavior
  when the catalog is unavailable. Seed two cached refs with the same
  model+version and assert the list returns one row; reseed two versions and
  assert two rows. `repo` is an advanced resolution hint, not a cache key; a
  hint must not create a second row for the same model+version. A preload whose\n  manifest declares an impossible VRAM/RAM/GPU requirement must return 409 and\n  leave the bundle cache empty (the manifest is fetched alone for admission).
- **App lifecycle:** install → status → run configuration (`setup.scripts`) →
  uninstall (keep caches) → reinstall → configure. All state is read from
  `/api/v1/apps*`; app models expose `model` only, and the setup script receives
  the model id (never the internal bundle ref). Install/prepare job events are
  user-facing: their message text and app log lines name the model id and never
  the internal ref. Use a fake catalog where the model id differs from the
  bundle ref, then assert no event message (or failure text) contains the ref.
- **Inference:** a request by model id reaches the child and returns the model
  id; a bundle ref is rejected; the gateway returns no bundle-ref header.

## 4. Writing a test

- File name: `test_<behavior>.py`; no `test_utils.py`, no `test_helpers.py`.
- Module docstring: one sentence explaining the boundary and required profile.
- Use `tests/support/paths.py` for `ROOT`, `TESTS_DIR`, `CONFORMANCE_FIXTURES`;
  never recompute `parents[N]`.
- Use `tests/support/acceptance.py` for `run_cli`, `prepare_bundle`, `free_port`,
  `wait_json`, `http_json`; never duplicate these helpers.
- Use `tmp_path` / `tmp_path_factory` for state. Set `FLASHCLI_HOME` to a temp
  directory; never write to the developer's real home.
- Allocate ports with `free_port()`; never hardcode a port that may be in a
  Windows excluded range.
- Wait for readiness with `wait_json`/bounded loops; never `time.sleep(30)` as a
  synchronization primitive.
- Failure messages must include the command, exit code, and relevant
  stdout/stderr tail.
- A test that starts a process must stop it in `finally`/fixture teardown.

### Platform-independent contract tests

- **Test as a caller.** Call the same exported/module interface on every OS and
  assert caller-observable results (return values, state transitions, stable
  error codes, CLI exit codes, HTTP schemas) rather than internal branches.
- **Business and feature behavior is never platform-specific.** Do not create
  `*_windows_test.go`/`*_linux_test.go` copies, platform-only fixtures/modules,
  or profile exclusions for business rules or feature flows. If an expected
  business result changes with the host OS, the module abstraction is leaking;
  fix the contract/adapter boundary instead of writing an OS branch.
- **Do not detect the host OS in shared tests.** `runtime.GOOS`,
  `platform.system()`, `os.name`, `sys.platform`, `if is_windows` and equivalent
  host checks are not valid inputs to a shared contract test. Do not hardcode a
  host path separator, `.exe` suffix, permission-bit expectation, signal name,
  or localized/OS-specific error wording there either.
- **Inject platform facts.** Pass an explicit host/platform value (OS, arch,
  executable suffix, path style, file-mode policy, process adapter, package
  manager, probe) into core functions or construct the module with a fake
  platform adapter. Table-driven tests may exercise both Linux and Windows
  cases on either host. Thin host-default entry points/constructors may read
  the real host OS only to build those facts or select an adapter; shared tests
  must never read it.
- **Keep the shared suite shared.** The same parametrized contract test runs on
  Linux and Windows with native platform variants supplying only environment
  capabilities (binaries, hardware, services). Do not duplicate a shared
  contract into `_windows_test.go`/`_linux_test.go` or exclude whole packages
  from a Windows/Linux variant because of host OS.
- **Adapter tests are separate and narrow.** A build-tagged/platform-specific
  integration test is allowed only when it verifies a real OS facility at the
  syscall boundary (for example Job Objects, WSL, systemd, ELF/NVML probes).
  It is not a business/feature test, uses the same contract expectations as the
  shared suite, and never replaces shared contract coverage.

### Disposable environments and large-resource caches

Prefer the cheapest environment that fully isolates the side effects; escalate
only when the test reaches a host-level facility:

1. **Per-test process/temp isolation (default).** Use `tmp_path`,
   `tmp_path_factory`, temp `FLASHCLI_HOME`/`UV_CACHE_DIR`/client state, a
   `free_port()`, and a test-owned process tree. Stop processes and remove temp
   state in `finally`/fixture teardown. Never share a mutable `FLASHCLI_HOME`
   between tests; shared acceptance homes may only hold rebuildable caches.
2. **Per-flow disposable runtime.** When a flow mutates a daemon (preload/unload,
   app install/config, settings, cache pulls), start a dedicated daemon/CLI on an
   isolated port with an isolated home, cache, and log directory, and remove it
   afterwards. The target must be identified and checked as disposable; a
   reachable `/health` endpoint is not proof of isolation.
3. **Disposable OS environment.** System-wide mutations (installers, `.deb`/
   package installation, systemd units, scheduler tasks, registry entries,
   global ACLs, machine-wide services) require a disposable OS boundary: a
   dedicated WSL distro with a role-specific test name created from a clean
   rootfs or prepared template, a throwaway VM/clean snapshot, or an equivalent
   container where the tested behavior is faithful. Daily-use distros, the host
   runtime distro (`flashserver_ubuntu`), and a developer's installed product are
   never valid targets. Windows-native tests that only touch temp files (or use
   an isolated `LOCALAPPDATA`/home/prefix/port and unique HKCU Run value, like
   the native lifecycle E2E) can run on the host; Windows installer smoke and
   Linux package install smoke need a disposable host/VM/distro. Native
   installer smoke uses a no-WSL checkpoint; WSL installer smoke uses a
   WSL-ready checkpoint. **Windows Sandbox is not a WSL2/installer
   substitute** (nested virtualization is unreliable), and a separate user
   account is not isolation for machine-wide services, WSL, tasks, or
   `%LOCALAPPDATA%`-adjacent state.
4. **Desktop UI.** Keep the real Windows UI Automation boundary, but isolate the
   client state (temporary `LOCALAPPDATA`) and point the flows at a disposable
   daemon whose cache/apps may be mutated. Never point it at the user's host
   installation or the host runtime WSL distro. The default `desktop` profile
   runner auto-provisions the disposable `windows-wsl` daemon through
   `tests/e2e/desktop/run_desktop_acceptance.py` (overlay per-run home on a
   prepared read-only base, current Linux binaries, fresh port, optional host
   loopback proxy, full cleanup/termination; re-runs clean stale state first).
   Explicit `FLASHCLI_DESKTOP_API_URL` mode remains available for a caller-owned
   disposable daemon; tests must not hardcode a host distro name for cache
   manipulation, and the disposable daemon's distro/home must be passed through.
   Native Windows/Linux auto targets are reserved; use a GPU-passthrough VM only
   when a local disposable daemon cannot provide the required isolation.
5. **GPU tests.** Reuse a dedicated GPU test home/cache rather than the main
   `~/.flashcli`, keep cleanup scoped to that home, and isolate VRAM/GPU by
   scheduling or a dedicated GPU host/VM; a shared GPU is a declared resource,
   not something temp directories can isolate.

**Windows disposable-state isolation.** Tests that launch the setup/installer
flavor guard must use `tests/support/windows_isolation.py`
(`isolated_windows_env(...)`), which redirects `LOCALAPPDATA`/`FLASHCLI_HOME`,
sets `FLASHCLI_WINDOWS_FLAVOR_PROBE=0`, and sets loopback no-proxy env. This
prevents an existing host native/WSL install registry record from changing the
result; native lifecycle and installer guard tests must use this helper rather
than copying keys. PowerShell-only desktop E2E scripts must set the same
`FLASHCLI_WINDOWS_FLAVOR_PROBE=0` around their temporary `LOCALAPPDATA` and
restore it in `finally`. The helper does **not** virtualize HKCU Run/logon
entries, scheduled tasks, services, firewall rules, WSL distros, or PATH.
Tests that assert such a host-global write (for example the native lifecycle
autostart test) must use unique test-owned names, clean up in `finally`, and be
treated as host-mutating tests: prefer a disposable VM for release evidence or
explicitly accept cleanup-based isolation. Other temp-state tests that do not
read flavor guards need only isolate their own temp dirs/env and must not leave
host-global state behind.

**Test listeners are loopback-only.** Every test-owned server/Agent/HTTP
listener binds an explicit loopback address such as `127.0.0.1:0` or `[::1]:0`;
tests must not bind `0.0.0.0`, `[::]`, or `:port` wildcard addresses (and must
not call port helpers that probe wildcard sockets). This avoids Windows
Defender Firewall interactive prompts on temporary test binaries; an
administrator token does not imply automatic firewall consent. A test that
genuinely exercises LAN/wildcard binding belongs in a disposable clean VM with
explicit firewall policy, not the default host gate.

Reuse before rebuild:

- Prefer one prepared environment/toolchain/base per session or profile over
  rebuilding it per test. Tests remain isolated by cheap per-test state: temp
  `FLASHCLI_HOME`/client state/logs/ports, or a copy-on-write overlay/clone of
  the prepared base. A shared base is read-only during tests; never install
  packages or mutate venvs/toolchains in a base that other tests reuse.
- Treat a setup as expensive when it downloads/builds large artifacts or takes
  noticeable wall time: model weights, torch/CUDA/Python wheels, uv/pip caches,
  prepared model/bundle venvs, Go/Rust build caches and dev binaries, clean
  rootfs/prepared WSL distros, golden VHDX/VM images, and installer toolchains.
  Prepare these once and reuse them; do not recreate them per test, per flow, or
  on every rerun. For tests that must modify a prepared resource, seed a
  disposable copy/overlay from it and keep the canonical cache untouched.
- Cache entries are immutable inputs addressed by a stable key: source
  revision/tag/commit, model revision/checksum, toolchain/compiler/Python ABI,
  OS/arch, and format/protocol version. Validate presence and checksum/size
  cheaply at preflight; fail with a documented preparation command instead of
  silently rebuilding/downloading or using partial data. Prepare caches in
  `dist/cache/...` (or the documented cache root) ahead of time where possible.
- Reuse has a clean invalidation path: changing the source tree, ABI, toolchain,
  model revision, or cache format invalidates the affected entry, and an explicit
  cache clean/refresh command may remove or rebuild it. `--fresh` clears step
  resume state and disposable run state; it must not force deleting expensive
  shared resource caches unless an explicit cache invalidation is requested.
- Reset functions must be cheap and safe: reset the disposable layer (temp home,
  logs, ports, overlay, installed package state in a disposable OS) without
  deleting the reusable base cache. If cheap copy-on-write is unavailable, copy
  only the mutable slice needed for the test rather than cloning multi-GiB trees.
- Reuse never replaces real boundaries or evidence: release/install steps still
  build packages/installers from the current checkout (no cached/pre-baked release
  artifact), dev binaries still follow the freshness rule, and every selected
  test still executes and asserts results. A cache hit is an environment
  precondition, not a substituted test outcome.

Large fixed resources:

- Model weights, downloaded bundles, package/toolchain caches, clean rootfs
  tarballs, golden VHDX/VM images, and prebuilt fixtures may be prepared once in
  a stable cache directory under `dist/` (for example `dist/cache/...`,
  `dist/bundles/...`) or an explicitly documented external cache root. Do not
  redownload multi-GiB resources on every run when a validated cache exists.
- Seed disposable environments from the cache via read-only bind/symlink/
  junction, hardlink/reflink, overlay, or a golden-image clone. Anything the
  test mutates (missing-weight pull, resync, unload, app install, cache repair)
  must operate on a copy/copy-on-write view inside the disposable environment,
  never on the canonical cache entry.
- Cache entries must be versioned or pinned (model revision, toolchain version,
  rootfs/VM image checksum) and cheaply validated; a missing, stale, or corrupt
  prerequisite fails preflight with a preparation instruction rather than
  silently downloading or using partial data. Tests that require offline
  execution must pass once the cache is prepared.
- Disposable environments may be created by copying/linking from a golden
  template, but private user data/secrets from a developer distro or home must
  be excluded. Cache directories stay out of git and release artifacts unless an
  explicit release step declares them as inputs; never cache secrets.

### Cleanup and teardown

Cleanup is part of the test contract, not best effort:

- Run cleanup on **success, failure, timeout, and cancellation** via `finally`,
  fixture teardown, `trap`, or the runner's process-tree kill. `SilentlyContinue`
  must not swallow host-visible leftovers.
- Stop every daemon, child, service, and process tree started by the flow; close
  listeners; remove temporary directories, install directories, logs, sockets,
  env overrides, symlinks/junctions, and references created for the run. Remove
  installed packages/users/groups, systemd units, scheduled/logon tasks,
  registry keys, ACLs, and WSL test distros/VM checkpoints created by the run.
  Restore any global setting or path modified for the flow.
- Leave only explicitly declared outputs/evidence under `dist/` and explicitly
  reusable base/cache entries (weights, toolchains, prepared distros/golden
  images). Remove per-test overlays, temporary homes, logs, and mutable clones.
  Do not leave test scratch under the user's home, and never leave a running
  service, listener, privileged task, mounted distro, or stale lock behind;
  cleanup must not delete the reusable base environment or cache.
- Cleanup must be link-safe: unlink symlinks/junctions/reparse points themselves
  and never recurse through them into a shared cache; verify the resolved path
  is inside the disposable root before recursive deletion, and have a copy
  fallback where links are unsupported.
- Use unique, test-owned names/paths under the cache root and delete only those.
  Stale disposable environments from an interrupted prior run may be cleaned at
  preflight only when ownership is unambiguous. Cleanup must be idempotent and
  bounded in time.
- A cleanup failure that leaves host-visible state is reported and fails the
  flow (without hiding the primary failure); release/install/desktop evidence is
  invalid if its disposable environment or privileged side effects were not
  fully torn down. An explicit debug "keep" switch may preserve state for a
  human, but must not be the default and is never used for evidence runs.
- **Release/upload script tests use a git sandbox.** Tests covering
  `release_go.sh --upload`, tags, or GitHub/Gitee publishing must run in a
  temporary git repository/clone/worktree (or equivalent copy with its own
  refs) and stub external `gh`/`curl` commands. They must not create, move, or
  push tags in the developer's real repository; after each test assert the real
  repository's `git tag -l` and refs are unchanged and clean up the sandbox.
  Negative upload/validation tests must fail before any tag creation or upload
  call is attempted.

### Elevated flows

When a flow requires elevated privileges (Windows Administrator or Linux root):

- Acquire elevation **once** at the flow entry point (the outer runner/wrapper).
  Keep that elevated process/token for the entire flow until it exits; child
  steps inherit it and must not invoke `RunAs`, `sudo`, or UAC again.
- If already elevated, proceed without prompting. If not, either fail fast with
  one clear instruction or self-elevate once at entry. Never prompt per test,
  step, package, install, or cleanup step, and never drop/re-acquire elevation
  mid-flow.
- Child scripts invoked inside an elevated flow must assert elevation and fail
  fast with a clear message when run directly non-elevated instead of prompting
  again (for example `tests/release/windows_package.ps1 -InstallSmoke` inside
  `install_smoke`).
- The legacy standalone Hyper-V harness entry points
  (`tests/release/windows-vm/scripts/New-Environment.ps1`, `run-acceptance.ps1`)
  are their own outer flows: `GuestLib.ps1` may self-elevate those entry
  scripts once at entry. They are not children of `test.py`. Installer-smoke
  children invoked inside `install_smoke` (`run-installer-smoke.ps1`,
  `windows_package.ps1 -InstallSmoke`) only assert elevation and never prompt.
- When a one-shot flow exits (success, failure, or timeout), its elevated
  process and temporary privileged state end. The Windows `scripts/test.py`
  runner may keep one explicitly-owned elevated **worker** alive for its
  release/debug session (bounded idle expiry or `python scripts/test.py
  --stop-elevated`) so reruns after diagnosing/fixing a failure reuse the same
  token without another UAC prompt; this is the only allowed long-lived elevated
  process and must be stopped when the session is finished. No other background
  elevated service may remain.
- **Profile-declared elevation.** `scripts/test.py` resolves the selected
  Windows profile variants and checks their `requires`; a profile declaring
  `admin` (currently `install_smoke.windows`; composed `release` inherits it)
  is the only kind that may use the persistent elevated test worker. If the
  caller is already elevated, `test.py` runs directly and never starts a worker
  or prompts. Otherwise it reuses a live worker for this checkout or starts one
  with UAC exactly once (`dist/elevated-runner/worker.json`; idle expiry is
  `FLASHCLI_ELEVATED_IDLE_MINUTES`, default 480) and holds that token across
  failed steps, fixes, retries, later profiles and new script invocations. Stop
  it with `python scripts/test.py --stop-elevated` or idle expiry. The worker
  writes `dist/elevated-runner/status.json` and UTF-8 request logs under
  `dist/elevated-runner/logs/`; child steps never invoke RunAs. Read-only
  commands (`--list`, `--list-steps`, `--check-env`, `--timings`) and profiles
  without `admin`/`root` requirements never prompt. Never re-request elevation
  per step/retry/rerun or use a blocking human-confirmation wait in the
  automated flow.

## 5. Profiles, platform variants, and capabilities

`tests/profiles.json` has two maps:

- `modules`: named path globs (`gateway`, `scheduler`, `bundle`, ...)
- `profiles`: profile scenarios. Each profile declares `platforms: {linux,
  windows}`; each variant declares its `requires`, `budget_s`, and selection
  (`include`, `modules`, `commands`, `steps`, `go_packages`, `gpu_block`, ...).
  There is no implicit top-level `platform` fallback and no automatic WSL
  delegation.

Profile roles:

| Profile | Purpose | Platform variants |
|---|---|---|
| `dev` | Fast unit/contract suite | linux and windows; shared tests run natively in both |
| `pr` | dev + integration with real dev binaries | linux and windows where fixtures are portable; every remaining Linux-only fixture must be ported or owned by a platform-specific module |
| `heavy` | dev/pr + gateway/bundle E2E and real Python infer | linux and windows; Windows includes native Python infer E2E (`e2e/windows`) |
| `gateway` | Gateway module profile | linux and windows; the shared gateway/server tests run natively on both hosts |
| `scheduler` | Scheduler module profile | linux: real GPU matrix; windows: native coverage gate + real Windows daemon/model matrix (`tests/e2e/scheduler/scheduler_windows.py`: preload, cross-model eviction, child crash recovery, idle stop/restart) |
| `runtime`, `flashhub`, `github` | Domain/module profiles | linux and windows |
| `flashrt` | Runtime matrix profile | linux only |
| `desktop` | Desktop module | linux: `cargo test`; windows: `cargo test` + real Windows UI Automation; GPU required where declared and waivable only with `--skip-gpu` |
| `cli_commands` | Standalone CLI command surface | linux and windows; real host binary; selected by `gate` |
| `gate` | Release correctness gate | linux and windows; shared tests run natively on each OS; GPU block required by default |
| `install_smoke` | Package build + real install/startup smoke, including standalone CLI install/upgrade/uninstall lifecycle matrix and clean-environment install smoke | linux and windows; root/admin required by platform |
| `release` | Composition of `gate` + `install_smoke` | all platforms by default (native Windows + WSL Linux on Windows; Linux host fail-closed with `--platform linux`) |
| `bench`, `coverage` | Non-gating utilities | declared variants |

`windows-python` is retired. Tests that lived there move to the Windows variants
of `dev`/`pr`/`heavy`/`runtime`/`gate`; `e2e/windows` is the native Windows
module. Do not add new OS+language profile names.

### Selection rules

- Default: select only `platforms[host_os]`.
- On Windows, `--with-wsl` additionally runs `platforms.linux` in WSL. If the
  native Windows variant does not exist, it runs only the Linux variant and says
  so; a missing native variant is never reported as passing Windows coverage.
- On Linux, `--with-wsl` is rejected with an explicit message; Windows evidence
  requires a Windows host.
- A missing variant fails preflight with an actionable message, never an
  automatic WSL fallback.
- All selected variants must pass. Reports identify the OS/platform variant
  (`platform`, `requested_platforms`, `wsl`) so native and WSL evidence cannot
  be confused.

### Shared tests and platform exclusions

For every shared functional module, the contract test suite is the same test
code on both variants. Paired variants use the same Go package entry (`./...`
by default); a platform variant must not maintain a host-specific package or
test allowlist for a shared module. A test may be absent from a variant only
when it verifies a real OS-specific facility at the adapter boundary (for
example `/proc`, systemd, ELF/`ldd`, POSIX shell fixtures, Windows UI
Automation). Such adapter tests use build tags/platform directories and must
not replace the shared contract suite or hide a missing capability with skip
markers. Do not use “Linux passed” as a reason to omit a Windows test.

Go tests put shared contract coverage in ordinary `*_test.go` files and keep
only real adapter integration checks in `//go:build` OS-specific suites; those
files must not contain business policies or feature flows. Python tests use a
platform adapter/fake or explicit host value for shared behavior; only real
OS-facility fixtures may be selected through platform-specific modules, never
through `pytest.skip`. Shared tests must contain no host-OS branches or
platform-only exclusions; platform-tagged files are limited to thin genuine
OS-adapter integration tests, and any new exception is a defect.

### Capability blocks and explicit waivers

Capabilities remain fail-closed. A profile variant may declare a `gpu_block`
with its GPU-only `modules`/`include`/`commands` and `requires: ["gpu"]`.
Every variant that declares a `gpu_block` requires it by default (currently
`gate.platforms.linux`, `gate.platforms.windows`, `scheduler`, and
`desktop.platforms.windows`):

- missing GPU (or another missing required capability) is a preflight failure
  with a remediation hint naming `--skip-gpu` where applicable;
- `--skip-gpu` explicitly waives the declared `gpu_block` only: print a warning,
  skip that block, continue every required non-GPU test/command, and record the
  waiver in the report (`waivers.gpu`, skipped block names);
- if nothing executable remains after the waiver, fail with
  `profile has no non-GPU tests`;
- the waived block is not a `pytest.skip`; required suites still require
  `skipped == 0`.

Other capability/module waivers follow the same explicit, declared, and reported
pattern; never auto-skip a missing capability based on host detection. All
profile, module, and JSON identifiers use `snake_case` (`install_smoke`,
`gpu_block`, `platforms`, `go_packages`, ...).

Profiles also run commands or steps. Each command/step is an object with `name`,
`run`, `timeout_s`, and `expected_s`; release/install steps additionally declare
`outputs`. Identical `run` commands across selected variants are deduplicated,
and the runner uses the declared limits for heartbeats, slow-step warnings, and
the hard timeout.

Add a capability to `tests/support/capabilities.py` when a new environment is
needed (for example a new GPU vendor or external service). Then add it to every
profile variant that runs the test. A missing capability fails preflight with a
remediation message. `test_extras` includes the pytest plugins required by the
committed pytest configuration (`pytest`, `pytest-timeout`, and the in-process
test dependencies).

Every capability probe is independently timed and bounded (`FLASHCLI_TEST_PROBE_TIMEOUT_S`,
`FLASHCLI_TEST_INDEX_TIMEOUT_S`). `go` means **Go >= 1.24** (the version is
parsed, not just `which go`), and `python_index` probes the configured
`UV_DEFAULT_INDEX` / `UV_INDEX_URL` / `PIP_INDEX_URL` (also
`~/.flashcli/mirror.env`; default PyPI) so a wrong or unresponsive mirror fails
before the suite starts. `--check-env` prints the full preflight table with
durations and exits without collecting tests; `--list-steps` prints the
executable plan without requiring its environment.

Do **not** add:

```python
pytest.skip("no GPU")
pytest.mark.skipif(os.environ.get("CI"), ...)
pytest.importorskip("fastapi")
```

Instead:

- move the test to the module/profile variant that owns the requirement, or
- make the profile variant require the capability and fail preflight; use only
  a declared explicit waiver such as `--skip-gpu` to omit its capability block.

## 6. Adding a test: checklist

- [ ] The test is in the correct `tier/module` directory.
- [ ] It has no `pytest.skip`, `skipif`, or `importorskip`.
- [ ] It uses shared `support` paths/helpers and `tmp_path`.
- [ ] It tests a caller-visible contract and does not read `runtime.GOOS`,
      `platform.system()`, `os.name`, or `sys.platform` to choose assertions.
- [ ] OS differences are injected through an explicit host value/fake adapter;
      any real-OS adapter test is build-tagged/platform-specific and uses the
      same contract expectations.
- [ ] New capability is in `support/capabilities.py` and relevant profiles.
- [ ] New directory is added to a module in `tests/profiles.json`.
- [ ] New release step declares `name`, `timeout_s`, `expected_s`, and the
      `outputs` that prove it ran; an identical command is deduplicated.
- [ ] The test runs in a disposable/isolated environment (temp home/port/process,
      dedicated daemon, disposable WSL distro/VM) and cannot modify the
      developer's live state.
- [ ] Windows temp-state E2E uses `tests/support/windows_isolation.py` (or sets
      equivalent host-global isolation including `FLASHCLI_WINDOWS_FLAVOR_PROBE=0`)
      and passes on a host with an existing real native/WSL installation.
- [ ] Test-owned servers/listeners bind explicit loopback (`127.0.0.1:0`/
      `[::1]:0`), never wildcard, and do not depend on interactive firewall Allow.
- [ ] Live/network tests have committed per-request/attempt timeouts and bounded
      retry budgets; external endpoints are probed by preflight.
- [ ] Large fixed resources come from a prepared cache; mutating flows copy
      them into the disposable environment instead of changing the cache.
- [ ] Expensive setup (venv/toolchain/distro/VM/weights/wheels) is reused or
      cached rather than rebuilt per test/run; reuse respects isolation and does
      not leak mutable state or secrets.
- [ ] Cleanup runs on success/failure/timeout and removes processes, services,
      tasks, distro/VM state, temp files, and links without following them into
      caches or deleting reusable base environments.
- [ ] The owning profile passes with `skipped == 0`.
- [ ] The report `dist/test-reports/<profile>.json` shows the new tests.
- [ ] The test is mentioned in the relevant spec/standard if it pins behavior.

## 7. Review checklist for test changes

- [ ] Does the test fail for the bug/behavior it claims to cover?
- [ ] Does it test the real boundary (binary/daemon/socket/GPU) when the risk is
      at that boundary?
- [ ] Would the same shared test code and assertions run unchanged on Linux and
      Windows, with only environment capabilities supplied by the variant?
- [ ] Does it avoid host OS/path/suffix/permission/signal/error-text branches in
      shared tests, and does OS-specific logic live behind an adapter instead of
      being bypassed in the test?
- [ ] Is the environment declared in a profile instead of hidden in a skip?
- [ ] Is state isolated (home, ports, temp dirs, processes)? Is a disposable
      environment used for every mutating flow, and is the target verified
      disposable instead of a host install/runtime distro? For Windows, are
      registry/uninstall, HKCU Run, scheduled tasks, services, firewall, WSL and
      PATH state isolated (flavor probe disabled) so previous host installs do
      not affect results?
- [ ] Are test listeners loopback-only, live tests timeout-bounded, and
      release upload/tag tests executed only in a temporary git sandbox that
      leaves the real repository refs/tags unchanged?
- [ ] Are large fixed resources reused from a prepared cache without mutation,
      with copy/link-safe handling and version/checksum validation?
- [ ] Does the test reuse prepared environments/caches instead of rebuilding
      expensive toolchains/venvs/distros/VM/weights per test/run? Is only the
      cheap mutable layer reset per test, with safe cache invalidation?
- [ ] Does cleanup cover success/failure/timeout, stop all processes/services/
      tasks, remove distro/VM/install/temp state, report failures, avoid
      following links into shared caches, and preserve reusable bases?
- [ ] Are host overrides explicit and excluded from release evidence?
- [ ] Is the assertion specific enough to diagnose a regression?
- [ ] Does a focused module profile still pass after the change?
- [ ] Are English docs and the zh-CN mirror updated when behavior changes?

## 8. Fakes and live services

- **Fake FlashHub**: use a local `http.server`/`httptest` fixture. It must serve
  the same JSON shape as the real index, including both CDN layouts.
- **Platform adapters**: shared contract tests inject explicit platform values
  or fake adapters (filesystem/path rules, process control, permissions,
  package manager, GPU/ABI probe) so the caller code runs unchanged on either
  host. Use real platform adapters only in narrow adapter integration tests.
- **Live services** belong in `e2e/flashhub` and must be cheap: index/manifest
  fetch, no multi-GiB download unless the test is explicitly a pull test. Every
  live network test must wrap each request/attempt in a committed timeout
  (never an unbounded `context.Background()`), limit retries, and be covered by
  the runner's endpoint preflight (including HTTP redirects). Only an explicit
  external transient failure may be retried with the same command without
  `--fresh`; a missing endpoint is a fast host-prerequisite failure, not a late
  gate hang.
- **GPU** tests use the real device; do not model VRAM with a fake when the
  claim is about placement, eviction, or OOM behavior. Unit tests may use a fake
  allocator for policy branches.
- **Desktop** tests use the real window via Windows UI Automation; mocks are not
  accepted for UI behavior. They mutate the target daemon (preload/unload and
  app install/config/uninstall) and may delete/repair weight files, so
  the default auto harness (`tests/e2e/desktop/run_desktop_acceptance.py`) uses
  a per-run overlay home on a prepared read-only base in a disposable test WSL
  distro, or explicit `FLASHCLI_DESKTOP_API_URL` mode must point at a disposable
  runtime with a disposable cache copy, never the user's host installation or
  the host runtime distro. The client state uses a temporary `LOCALAPPDATA`;
  scripts must not hardcode a host WSL distro for cache manipulation, and the
  disposable daemon's distro/home must be explicit (see §4). Every button in
  `desktop/src/main.rs` must be listed
  in `tests/e2e/desktop/button_coverage.json` with a real check, a unit/backend
  test, or an explicit `not-reachable` reason. A state the acceptance host can
  produce is **not** a valid `not-reachable` reason: remove the dead branch or
  drive the real flow. The Windows acceptance host has explicit
  `not-reachable` entries only for states it cannot produce (Linux-only data
  access UI, the device-info error state, and typing into egui's custom
  TextEdit for the logs search clear button). The contract test
  `tests/e2e/desktop/test_button_coverage.py` fails when a new button has no
  declared coverage or a manifest check does not exist. Browser and native-dialog
  buttons are still clicked for real; `FLASHCLI_DESKTOP_TEST_LINKS` and
  `FLASHCLI_DESKTOP_TEST_EXPORT_DIR` only replace the external side effect.

## 9. Reports, timing, and commands

Every profile variant writes:

```text
dist/test-reports/<profile>-<platform>.xml   JUnit for one selected platform variant
dist/test-reports/<profile>-<platform>.json  variant, commit, requirements, counts, timings, waivers
dist/test-reports/<profile>.json             aggregate result for all selected variants
dist/test-reports/timings.jsonl              one line per variant run (successes and failures)
dist/test-state/<base_label>-<platform>.json successful phase records for that profile variant
dist/test-reports/go-test-<platform>.jsonl   per-platform Go test JSON stream
dist/test-reports/<label>-go-failure.log     Go failure detail when a go phase fails
```

Examples: `gate-windows.json`, `gate-linux.json` (with `"wsl": true` for the
WSL variant), `release-windows.json`, `release-linux.json`, and an aggregate
`release.json`. A report records `platform`, `requested_platforms`, `wsl`,
`gpu_block` status, and explicit `waivers` (for example `--skip-gpu` with the
skipped block names).

Each report records `duration_s`, `platform`, `requested_platforms`, `wsl`,
`waivers`, a `steps` array (name, status, exit, duration, declared outputs), and a
`phases` array (`dev-bins`, `gofmt`, `pytest`, `go`, cargo, and every
package/build step; gate profiles also run an early `go-compile` phase before
pytest so cross-platform build-tag/$GOOS compile errors fail fast). All runner
logs are UTF-8 and per-platform: never reuse one mutable `go-test.jsonl` across
Windows/Linux runs. On a failed Go phase keep the failure output in the report
and its `<label>-go-failure.log` so diagnosis does not require a rerun. A failed run still writes
its report and timing line, with `failed_phase`, so a slow broken phase is
visible too; a missing capability writes a preflight report with
`failed_phase: "preflight"` and the timed probe table. `pytest` runs with
`--durations=10`; the report also keeps the ten slowest pytest and Go tests, so a
single slow test is attributable instead of being buried in a suite total.

Every step declares `timeout_s` (hard kill) and, for release steps,
`expected_s` (review budget) plus the artifacts in `outputs`. The runner prints
a heartbeat every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20), so a step
waiting on a broken mirror is visibly stuck; when the timeout fires the whole
process tree is killed and the step fails with 124. Exceeding `expected_s`
prints a `WARN` without failing. Every profile also declares `budget_s`;
exceeding it prints a `WARN` with the slowest phases. Treat both as review items
and adjust the test instead of accepting a slow profile. Inspect recent runs:

```bash
python scripts/test.py --timings
```

### Resumable profile steps

Every profile variant is resumable by default: its phases (`dev-bins`, `gofmt`,
`pytest`, `go`, commands, and package/install steps) are recorded in
`dist/test-state/<base_label>-<platform>.json` with the commit + working-tree
fingerprint, profile and platform variant, resolved command, relevant
`FLASHCLI_*` environment, timeouts, selection metadata, and declared outputs.
State is isolated per profile label and platform variant. On a rerun:

- a phase is **skipped** only when the fingerprint matches exactly and every
  declared output still exists;
- a failed or interrupted phase is never recorded (its old record is deleted
  before execution), so it always reruns;
- changing the commit, any working-tree file, the profile/platform variant, the
  command, a declared output, timeout, selection, or relevant environment value
  invalidates reuse (the tree fingerprint is global, so a code change
  conservatively reruns recorded phases);
- `--fresh` clears the selected variant's state and executes every phase again
  even on the same tree (use it after changing a global toolchain or cache);
- `--list-steps` prints the phase names, timeouts, expected budgets, and outputs;
  `--list`/`--check-env` never execute phases or use state.

`release` is a composition of `gate` and `install_smoke`: each component runs
with its own resumable variant state. A late package failure therefore resumes
at the failed component/phase without repeating successful `gate` phases, while
a later successful run still revalidates packaging evidence in `release_go.sh`.

**Development loop:** run only the smallest profile that owns the change, then
the module gate, and run the full `release` profile only before publishing:

```bash
bash scripts/test.sh dev --module models   # or the owning module
bash scripts/test.sh gateway               # module gate
bash scripts/test.sh scheduler             # GPU required by default
bash scripts/test.sh scheduler --skip-gpu  # explicit, audited waiver
bash scripts/test.sh pr                    # integration gate, before merge
python scripts/test.py gate                # correctness gate for current OS
python scripts/test.py cli_commands        # standalone CLI command surface (also in gate)
python scripts/test.py gate --skip-gpu     # waive only the GPU block
python scripts/test.py install_smoke       # package + real install smoke
python scripts/test.py gate --with-wsl     # Windows: native + WSL Linux gate
python scripts/test.py release --check-env # probe the selected release environment
python scripts/test.py release --list-steps
python scripts/test.py release             # full all-platform release (Windows + WSL)
python scripts/test.py release --platform linux   # Linux host explicit partial release
python scripts/test.py release --fresh     # rerun every step; ignore saved results
```

Do not rerun `release` after every edit. Use `--timings` to compare a change
against previous runs; if a simple change makes a profile much slower, find the
regressed phase before merging.

On Windows, profiles default to their native Windows variant. `--with-wsl`
explicitly adds the Linux WSL variant; a profile without a Windows variant fails
preflight with a hint instead of silently running Linux. `desktop`, `gate`,
`install_smoke`, `release`, and `bench` have native Windows execution (see
[development_verification_standard.md](development_verification_standard.md) —
Windows development execution).

`pytest` with no arguments runs `tests/unit` only. `pytest tests/<path>` is fine
for a single file during development, but it does not replace the profile gate.
`tests/unit/scripts/test_profiles.py` enforces the layout, module globs, strict
pytest config, and the no-skip rule for both Python and Go.

For a coverage review, run:

```bash
bash scripts/test.sh coverage
go tool cover -func=dist/test-reports/go-cover.out
```

`coverage` is a review tool, not a pass/fail gate by itself. Gateway/scheduler
changes should inspect uncovered branches in `internal/server` before merging.

## 10. Anti-patterns

| Anti-pattern | Why it is rejected |
|---|---|
| `pytest.skip` for a missing environment | Hides coverage and makes “green” meaningless |
| `pytest.importorskip` in a required suite | Turns a broken setup into a passing run |
| Shared `~/.flashcli` or fixed port | Order-dependent, flaky, destructive |
| Testing against host daemon/`flashserver_ubuntu`/daily distro | Mutates user state; evidence is not isolated |
| Mutating weights/apps in the shared cache | Corrupts later tests and offline runs |
| Rebuilding a venv/toolchain/distro/VM or redownloading weights per test/run | Wastes large setup time; should reuse a prepared cache/base |
| Resetting a test by deleting the shared reusable base/cache | Destroys expensive prepared environments for later tests/runs |
| Cleanup deleting through symlinks/junctions into a cache | Destroys shared large resources |
| Cleanup only on the happy path, or ignoring leftovers | Pollutes the host and the next run |
| Assuming `/health` proves disposable | A reachable host daemon is still the host daemon |
| `time.sleep` for readiness | Slow and racy; use readiness probes |
| Network call in `unit` | Non-deterministic and slow |
| Implicit WSL fallback for a Windows run | Reports Linux evidence as if it were Windows |
| Linux-only pass cited as Windows coverage | Shared source still contains OS-specific branches |
| Shared test reads `runtime.GOOS`/`platform.system()`/`os.name` | Makes the contract OS-dependent and hides an adapter boundary leak |
| Shared contract test asserts host `.exe` suffix, path separator, permission bits, signal name, or OS wording | Pins an implementation/host detail instead of the caller contract |
| Platform-only package or test exclusion for a shared module | Produces different suites instead of one shared contract with injected OS adapters |
| Copying a shared contract into `_windows_test.go` / `_linux_test.go` | Duplicates the test and lets the two behaviors drift; parameterize/inject instead |
| Putting business/feature tests into a platform-specific test file | Makes the functional contract depend on the host OS; business behavior must be tested once by the shared suite |
| OS+language profile names (`windows-python`) | Fragments the test matrix; belongs in platform variants |
| Auto-skipping a missing GPU instead of failing | Turns a required capability into a hidden skip |
| Asserting on log text when a structured field exists | Brittle and hard to diagnose |
| One giant E2E test covering ten behaviors | A failure does not identify the regression |
| Copying helpers into a test file | Diverges from the shared host behavior |
| Testing only a parser, rendering helper, or adapter and citing it as coverage for the reported flow | Misses the decision/wiring that selects the helper; reproduce through the reported entry point and environment |
| Treating a non-TTY `go test`/CI process as coverage for an interactive-terminal branch | The branch is never exercised; inject the host fact and run a real terminal-boundary acceptance |

## 11. Scheduler-critical acceptance

A change to `go/internal/server/scheduler.go`, gateway admission, Manager
drain/health, or the serve-host inference gate needs all four layers:

1. **Branch unit tests** for every decision and failure branch.
2. **Flow tests** that drive the real transition (queue then release, drain then
   resume, preempt then restart) rather than only calling helpers.
3. **Real GPU acceptance**: every `gate` and `scheduler` variant requires its
   declared `gpu_block` by default. `gate` Linux runs scheduler coverage, the Go
   matrix, `e2e/scheduler/**`, and `scheduler_public.py`; `gate` Windows runs
   the GPU doctor/env-key acceptance block. The `scheduler` profile has native
   variants too: Linux uses `scheduler_public.py`, while Windows runs
   `scripts/check_scheduler_coverage.py` plus
   `tests/e2e/scheduler/scheduler_windows.py` against real native OmniVoice and
   Spark bundles (preload, LRU eviction, child crash recovery, idle stop and
   restart). Missing GPU or native ABI fails preflight with a `--skip-gpu` hint;
   passing `--skip-gpu` waives only the declared GPU block and is recorded in
   the report. Locally, `python scripts/test.py scheduler` follows the same
   fail-closed rule and accepts the same explicit waiver.
4. **Race and log proof**: `go test -race ./internal/server` three consecutive
   runs, plus tests that assert the documented `sched` event/fields.

### Required branch matrix

- **Acquire**: existing ready/busy lease; starting/stopping/draining wait; start
  error; context cancel; placement success; eviction; busy preemption; enqueue;
  queue full; wait timeout; start failure; scheduler shutdown.
- **Placement**: max_loaded, VRAM shortage, CPU fallback, CPU disabled, no
  compatible runtime, no manifest metadata, reserved inventory.
- **Eviction/drain**: LRU idle victim, background-busy skip, drain endpoint
  error, not-idle resume, cancel during drain, lease race before stop, stop
  timeout, force unload.
- **Preemption**: starvation, min residency from `readyAt`, cooldown, no victim,
  defer reasons, victim drain/resume, draining counted as active.
- **Restart/crash/idle**: child crash with a lease, idle stop, restart on demand,
  daemon shutdown, stream cut.
- **Admission/fast-fail**: child queue full, busy timeout, stale snapshot,
  non-gated timeout, `X-Request-Id` propagation.
- **Logs**: one `sched acquire` per call, one `wait begin/end` per wait, one
  transition per drain/preempt/stop/start, no 50 ms repetition.

### Mechanics

- Do not use `time.Sleep` as the synchronization or assertion. Wait on state,
  an event, or a log line with a bounded timeout.
- Use thread-safe log sinks; background start/drain goroutines may log after the
  caller returns.
- Make drain/lease waits overridable in tests (they are package variables) and
  restore them with `t.Cleanup`.
- A test that passes only because a background branch did not run is not
  coverage; assert the transition.

### Old-scheme cleanup

When a scheduler mechanism is removed (for example the host FIFO inference
queue), delete its tests in the same change and add replacement tests at the
new boundary (serve-host gate, gateway fast-fail, Manager drain). A stale test
that still asserts the removed mechanism is a defect, even if it passes.

### Commands

```bash
python scripts/test.py scheduler              # coverage gate + real GPU matrix (GPU required)
python scripts/test.py scheduler --skip-gpu   # explicit waiver; non-GPU checks still run
python scripts/test.py gate                   # release correctness gate (GPU required)
go test -race -count=1 ./internal/server      # run three times
python scripts/check_scheduler_coverage.py
```
