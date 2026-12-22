# Release verification standard

<p align="right"><strong>English</strong> · <a href="release_verification_standard.zh-CN.md">简体中文</a></p>

This is the authoritative process for verifying and publishing a **host
release**. Development checks before merge are separate: see
[development_verification_standard.md](development_verification_standard.md).

## 1. Scope and preconditions

- Releases are cut from **`main`** only. Never publish an intermediate release
  from `dev`.
- `main` must be clean and equal to `origin/main`; the release script enforces
  this.
- Host releases are **incremental**: keep every published release and tag;
  remove only unpublished test/draft releases.
- The release gate must pass for the exact commit being published.
- `dev` is **PR-only**: never push `dev` directly. The released `dev` tip must be
  the result of a reviewed PR merged with rebase-and-merge. Version bumps,
  release notes, and "local-only" maintenance follow the same rule; a commit
  that is not on `origin/dev` cannot be the release tip, and a direct push does
  not become reviewed by cutting a release.
- The gate refuses to start unless HEAD is reachable from `origin/dev`; the
  runner fetches `origin/dev` before any step (see §3).
- Release notes are **not committed**: they are release-metadata passed to
  `release_go.sh --notes-file` and used verbatim for the annotated tag, GitHub,
  and Gitee.

## 2. Versioning

- Bump `[project].version` in `pyproject.toml` (the single source), `version`
  in `desktop/Cargo.toml` (three-part prefix, for example `1.0.9`), and
  `info.version` in `go/internal/server/openapi.yaml` on a release branch, then
  merge that branch into `dev` through a PR. Packaging
  fails if the desktop prefix diverges; `tests/unit/server/test_version_sync.py`
  fails if the OpenAPI version does. The daemon injects its running version
  into the served `/openapi.yaml`, so `/docs` cannot show a stale release.
- Host version: `X.Y.Z.YYYYMMDD` (no dots in the date).
- Tag: `v<version>` (for example `v1.0.9.20261120`).
- Commit message: `chore(release): bump version to X`.

## 3. Gate, install smoke, and release profiles

Release verification is built from three profiles:

- `gate`: the **correctness gate**, with `platforms.linux` and
  `platforms.windows`. Shared platform-independent tests run natively in both
  variants; Linux gate evidence never substitutes for Windows gate evidence.
- `install_smoke`: the **package and real install/startup acceptance**, with
  `platforms.linux` and `platforms.windows`.
- `release`: the **composition** of `gate` + `install_smoke`, defaulting to
  **all platforms**. It does not duplicate test definitions.

Profile names and JSON keys are `snake_case` (`install_smoke`, `gpu_block`,
`platforms`). There are no `release --target` scenarios and no OS+language
profiles such as `windows-python`.

```bash
python scripts/test.py gate                 # correctness gate for the current OS
python scripts/test.py gate --skip-gpu      # explicit, audited GPU-block waiver
python scripts/test.py gate --with-wsl      # Windows: native Windows + WSL Linux gate
python scripts/test.py install_smoke        # package + real install smoke, current OS
python scripts/test.py release --check-env  # probe selected variants and prerequisites
python scripts/test.py release --list-steps # print the executable plan
python scripts/test.py release              # all platforms by default
python scripts/test.py release --platform linux   # Linux host explicit partial run
python scripts/test.py release --platform windows # Windows host explicit partial run
```

Before a release evidence run, the runner fetches `origin/dev` and requires HEAD
to be an ancestor of it. Evidence is therefore valid only for a commit already
merged into `dev`; an unmerged local tip must go through a PR first. `--list`
and `--list-steps` skip this check because they do not execute anything.

### Default platform behavior

| Host | Plain `release` behavior | Notes |
|---|---|---|
| Windows amd64 (with WSL) | All platforms: native Windows `gate` + `install_smoke`, then Linux `gate` + `install_smoke` in the disposable WSL distro | Standard full-release host; elevated shell, Hyper-V, and Git for Windows Bash required |
| Linux amd64/arm64 | **Fail-closed** with an explicit message and the Linux-only command | `python scripts/test.py release --platform linux` runs Linux `gate` + `install_smoke` only; it cannot provide native Windows evidence |

Plain `release` never silently downgrades to the current platform. `--platform
linux` on a Linux host is an explicit partial run for Linux packaging/local
verification; a full publish still requires evidence for both platforms on the
same commit (`release --platform windows` on a Windows host or plain `release`
on Windows). `--platform` is a `release`-only selection; ordinary profiles use
`--with-wsl` on Windows to add Linux coverage.

### `gate` platform variants

Every `gate` variant declares a required `gpu_block` by default:

- missing GPU or missing native-host ABI fails preflight and prints a
  remediation hint naming `--skip-gpu`;
- `--skip-gpu` explicitly waives only the declared `gpu_block`: it prints a
  warning, skips that block, continues all required non-GPU checks, and records
  `waivers.gpu` plus skipped block names in the report/evidence;
- if nothing executable remains after the waiver, the run fails;
- a waived block is never reported as a passed GPU matrix and is not a pytest
  skip; required suites still report `skipped == 0`.

| Profile variant | What it runs | Evidence/artifacts |
|---|---|---|
| `gate.platforms.linux` | Shared unit/contract/integration tests, `e2e/gateway/**`, `e2e/bundle/**`, `e2e/flashhub/**`, `release/**`, Go `./...` with `live`, gofmt, dev binaries, desktop `cargo test`, scheduler coverage, and the required GPU block (`scheduler` module, `e2e/scheduler/**`, real GPU matrix) | `dist/test-reports/gate-linux.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `gate.platforms.windows` | All Windows-runnable shared tests natively (unit, portable contract/parity manifests, CLI integration + offline sync), the shared Go package matrix including the platform-aware `internal/server` gateway/scheduler/API tests, `e2e/windows/**` native Python infer run/serve, upgrade E2E and fail-closed native lanes, Windows desktop `cargo test`, and the required Windows GPU block (`e2e/windows_gpu/**` real doctor GPU/env-key acceptance); unsupported native modules fail closed or are explicitly classified Linux-only | `dist/test-reports/gate-windows.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `install_smoke.platforms.linux` | `scripts/build_go.sh`, Linux desktop `.deb` + host-embed packages, package inspection, mandatory native install/startup smoke; on an amd64 host the cross arm64 package is inspection-only | `dist/linux-package.json`, `dist/linux-package-arm64.json`, package artifacts |
| `install_smoke.platforms.windows` | Windows native setup Go tests, real desktop release build, dual Inno installers (native default + WSL), host-embed zip, metadata/checksum verification, and mandatory clean-VM smoke covering clean native install, clean WSL install, WSL-over-WSL reinstall, WSL→native switch, and native→WSL switch | `dist/windows-package.json`, `dist/windows-wsl-package.json`, `dist/windows/flashcli-desktop-setup-windows-amd64.exe`, `dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe`, `dist/windows-embed/flashserver-embed-windows-amd64.zip` |

Linux `gate` coverage includes release-only build/install checks (`tests/release`):
build the full Go binary set, verify that only CLI binaries and packaged assets
are staged and listed in `sha256sums.txt`, install from those assets through a
local HTTP server, and prove a corrupt checksum or missing manifest entry is
rejected. Both Linux package steps consume prebuilt `dist/go` binaries; identical
commands across selected variants are deduplicated.

The `install_smoke` Linux amd64 native package must perform the mandatory real
install smoke (`install_smoke=true`); the arm64 cross package cannot install on
an amd64 host and records package inspection only. The Windows install smoke
runs the installer with Inno `/LOG` and asserts intermediate
`flashcli-progress step=...` trace lines before completion. A blank, stalled,
or skipped progress display fails even when the install eventually succeeds;
exit code, health, and payload hashes alone are not enough.

### Evidence, reports, and waivers

Each selected profile variant writes its own report:

```text
dist/test-reports/<profile>-<platform>.xml   JUnit for that platform variant
dist/test-reports/<profile>-<platform>.json  variant, commit, requirements, counts, timings, waivers
dist/test-reports/<profile>.json             aggregate across selected variants
```

A report records `platform`, `requested_platforms`, `wsl`, `gpu_block` status,
and explicit `waivers` (for example `--skip-gpu` and skipped block names). Linux
and Windows evidence are distinct; a Linux-only report can never satisfy a
Windows gate requirement. `dist/e2e-pass.json` and upload evidence must identify
the platforms covered and include the required `gate` evidence plus the
`install_smoke` evidence for both platforms when publishing a full release.

### Resumable steps, preflight, and timeouts

Every profile variant has explicit ordered phases. Each phase declares a
hard `timeout_s`, an `expected_s` review budget, and the `outputs` (evidence,
packages, binaries) that prove it ran. The runner records successful phases in
`dist/test-state/<base_label>-<platform>.json`, isolated per profile/platform
with a fingerprint of the commit, exact working-tree state, profile/platform
variant, resolved command, relevant `FLASHCLI_*` environment, timeouts,
selection metadata, and declared outputs.

- Rerunning the same tree skips a successful phase only when its fingerprint
  matches and its outputs exist. A failed, interrupted, or output-less phase is
  never reused.
- A late failure (for example the Windows installer) therefore resumes at the
  failed phase instead of re-running earlier gate/package phases that already
  passed on this tree. `release` composes independent `gate` and `install_smoke`
  child states, so a `gate` that passed is not repeated before a failed install
  step. Any code change changes the tree fingerprint, so recorded phases rerun
  (conservative).
- `--fresh` clears the selected variant state and executes every phase again
  (use it after changing a global toolchain or cache, or when a phase's behavior
  changed); `--list-steps` prints the plan with timeouts and expected budgets.
- Resumption never bypasses evidence validation: packaging scripts re-hash and
  re-inspect their artifacts, and `release_go.sh --upload` still verifies the
  evidence against the supplied files and `install_smoke`.
- Run `release --check-env` (or plain `release`, which preflights first) before a
  long run. It probes Go >= 1.24, Python/PyPI index reachability, FlashHub, GPU,
  cargo/dpkg/Inno Setup, root/admin, and the dev binaries (when the run will not
  build them) with per-probe timing. On Windows the Linux variants are
  preflighted inside WSL before the real WSL run. A slow probe prints a warning
  with the mirror/profile to fix; missing GPU fails closed with a `--skip-gpu`
  hint for GPU-dependent variants.
- Each step heartbeats every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20) and
  is killed on timeout (exit 124). Exceeding `expected_s` prints a WARN; the
  report and `--timings` list the slowest steps, pytest tests, and Go tests so a
  slow sub-step is attributable.

### No injected gate inputs

The gate must run the checked-in commands and profiles unchanged from a clean
checkout. A release result is valid only for the exact commit on `origin/dev`
and an unmodified invocation.

- Do **not** inject environment variables, alternate git remotes, test
  selectors, pre-seeded gate outputs/result state, or host-specific overrides to
  make a failing step pass. `PIP_INDEX_URL`, `GIT_CONFIG_*`, `PYTEST_ADDOPTS`,
  `FLASHCLI_TEST_STALL_S`, and a replaced `origin` URL are not part of the gate
  invocation. Pre-populated **immutable resource caches** (weights, toolchains,
  rootfs/golden VM images) are allowed host prerequisites, not injected results:
  they must be validated and used through disposable copies/links, and the gate
  must still execute every selected test and re-verify every artifact.
- Timeouts, stall detection, and progress reporting must be committed
  configuration in `pyproject.toml`, `tests/profiles.json`, or the runner, not a
  shell wrapper around the gate.
- Host prerequisites (network reachability, DNS/IPv4, package index, GPU,
  toolchain, admin/root) are configured outside the gate and verified by
  `release --check-env` / preflight. A broken prerequisite fails the gate and is
  reported; it is never bypassed with an override. `--skip-gpu` is the only
  explicit capability waiver and is recorded as such.
- If a step hangs, the committed per-test timeout and the step timeout are the
  only permitted bounds. Fix the test or the host, then rerun the same command.

### Test-host isolation

Release verification is destructive and must not reconfigure the machine the
user actually runs. Prefer an isolated/disposable environment for every
mutating flow (see [testing_standard.md](testing_standard.md) → Disposable
environments and large-resource caches):

- **Elevation is acquired once at flow entry and held until the flow exits.**
  The `install_smoke`/`release` flow checks `admin`/`root` in preflight; an
  elevated wrapper (for example `scripts/test_install_smoke.ps1`) self-elevates
  once at entry, and child steps inherit that elevated token without prompting
  again. Child scripts such as `tests/release/windows_package.ps1 -InstallSmoke`
  fail fast when called non-elevated; they never re-prompt. On exit the elevated
  process ends and no privileged background service remains.

- **Reuse prepared environments and cache expensive setup.** Model weights,
  prepared bundles/model caches, torch/CUDA/Python wheels, uv/pip and
  Go/Rust caches, clean rootfs tarballs, prepared WSL distro templates, golden
  VHDX/VM images, and installer toolchains should be prepared once and reused;
  do not redownload/rebuild them per test, per flow, or on every rerun. Store
  them under `dist/` (for example `dist/cache/...`) or configured cache roots
  such as `D:\WSL` (`FLASHCLI_TEST_WSL_ROOT`), keyed by revision/ABI/toolchain/
  checksum and invalidated only when inputs change. Disposable environments seed
  from them via link/junction, bind, hardlink/reflink, overlay, or golden-image
  copy, and reset only the cheap per-run layer. Cache entries are immutable
  inputs: tests that mutate weights or caches (missing-weight pull, resync,
  unload, app install/repair) must operate on a copy inside the disposable
  environment. Cleanup must be link-safe, remove per-run state/overlays, and
  never delete the canonical cache or reusable base environment. Cache hits
  never replace building real release artifacts from the current tree or
  executing every selected test; `--fresh` clears step/disposable state, not
  expensive resource caches unless a cache refresh is explicitly requested.

- On Windows, the full `release` Linux half and explicit `--with-wsl` runs use
  the disposable test distro selected by `FLASHCLI_WSL_DISTRO`. When unset, the
  runner creates and reuses a dedicated `flashserver_test_ubuntu24` distro and
  keeps its disk (plus cache/export images) under `D:\WSL` (override with
  `FLASHCLI_TEST_WSL_ROOT`). The default source is the prepared `Ubuntu-24.04`
  template (`FLASHCLI_TEST_WSL_SOURCE=auto` clones it once; the export image is
  removed after import unless `FLASHCLI_TEST_WSL_KEEP_IMAGE=1`). This preserves
  the installed Go/Rust/Python toolchain; the clone's `/home` and common root
  secrets/caches are removed after import. Use `FLASHCLI_TEST_WSL_SOURCE=rootfs`
  for a clean Ubuntu 24.04 cloud rootfs (then provision the toolchain yourself),
  or `FLASHCLI_TEST_WSL_TEMPLATE` to choose a template.
  `FLASHCLI_TEST_WSL_CREATE=0` disables creation, `FLASHCLI_TEST_WSL_ROOTFS`
  points at a local rootfs tar, `FLASHCLI_TEST_WSL_DIR` overrides the distro
  disk, and `FLASHCLI_TEST_WSL_IMPORT_TIMEOUT_S` / `..._EXPORT_TIMEOUT_S` bound
  the import/export. `FLASHCLI_TEST_WSL_RESET=1` unregisters and recreates the
  test distro (for example after updating the template). The runner **refuses**
  to use `flashserver_ubuntu`, the distro owned by a host-installed
  flashcli-desktop; set an explicit disposable distro or
  `FLASHCLI_ALLOW_HOST_WSL=1` if that impact is intentional. The native package
  step installs system-wide `.deb`s and starts/stops `flashserver` inside the
  test distro, so never point `FLASHCLI_WSL_DISTRO` at a daily-use distro.
  Per-run scratch (temp repos, rootfs downloads' `.part` files, imported export
  images, logs) is removed; the reusable test distro/cache is kept only as an
  explicitly named test cache, and `FLASHCLI_TEST_WSL_RESET=1` (or a fresh
  import) is used for release evidence when the distro state is in doubt.
- **Linux package builds and install smoke require a disposable Ubuntu 22.04
  environment.** Build and smoke in a dedicated disposable 22.04 test distro or
  clean 22.04 VM/snapshot (for example a runner-owned test distro selected via
  `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO`, created from a clean 22.04 rootfs or
  prepared template), verify `VERSION_ID=22.04`, never use a user's daily-use
  `Ubuntu-22.04` distro or the host runtime distro, and never use the 24.04 test
  distro for 22.04 packages. The runner must clean up or unregister the
  disposable smoke environment and its installed package/services/state after the
  run (or restore the VM snapshot). Running package install smoke on a Linux host
  directly is allowed only on a dedicated disposable test host/snapshot (mark it
  with `FLASHCLI_DISPOSABLE_HOST=1`); any `FLASHCLI_ALLOW_HOST_WSL=1` override is
  explicit, audited as a non-clean-evidence waiver, and cannot be used as release
  evidence.
- The Windows `-InstallSmoke` runs the real installer and must use a disposable
  Windows host/VM for release evidence; the reproducible clean Hyper-V harness in
  `tests/release/windows-vm/` is the preferred path. On a development host the
  test script sets `FLASHCLI_SETUP_DISTRO=flashserver_test_win_ubuntu24`
  (override `FLASHCLI_TEST_WSL_INSTALLER_DISTRO`) so setup imports/uses a
  separate disposable distro under `D:\WSL` instead of the host runtime, and it
  refuses a host with `flashcli-desktop`/`flashcli-server` installed or a
  listener on port 8790; `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1` is an explicit
  override. The installer still writes client state under
  `%LOCALAPPDATA%\flashcli-desktop`, creates/removes logon tasks, and unregisters
  its test distro; cleanup must remove the run's install dir, logs, temp state,
  and test distro on success/failure/timeout, and verify no logon task, service,
  listener, or WSL distro remains. A cleanup failure that leaves host-visible
  state fails the flow and is not valid evidence.
- Ordinary Windows profiles run their native Windows variants by default; WSL is
  created only for an explicit `--with-wsl` run or the Linux half of `release`.
  `desktop` (Windows UI Automation), `gate`, `install_smoke`, `release`, and
  `bench` have native Windows variants; `--list`/`--list-steps` never create a
  distro.
- The `desktop` profile drives a live daemon through UI Automation and mutates
  that daemon's cache/apps during preload/unload/app flows, and can delete/repair
  weight files. By default `tests/e2e/desktop/run_desktop_acceptance.py`
  auto-provisions the disposable `windows-wsl` daemon (per-run overlay home on a
  read-only prepared base in a disposable test WSL distro, current Linux
  binaries, fresh port, host loopback proxy only when WSL cannot reach FlashHub,
  cleanup and distro termination on all exits; stale runs are cleaned first), so
  no manual daemon startup is required. Explicit `FLASHCLI_DESKTOP_API_URL` mode
  must point at a disposable daemon with a disposable cache copy, never at the
  host installation or host runtime distro; preflight must verify the target is
  disposable, and scripts must pass the daemon distro/home explicitly instead of
  hardcoding `flashserver_ubuntu`. Client state uses a temp `LOCALAPPDATA` and is
  removed even on failure/timeout; the disposable daemon's temp home/logs are
  removed too. A debug keep-open switch is not used for release evidence.
- **Cleanup and teardown:** every release flow cleans up on success, failure,
  timeout, and cancellation: stop daemons/services/process trees, close
  listeners, remove temp/install/log/socket directories, restore env/global
  settings, unregister run-created WSL distros/VM checkpoints, remove installed
  packages/users/ACL/tasks/registry entries, and delete links/junctions without
  following them into caches. Only declared `dist/` evidence/outputs and named
  reusable caches remain. Cleanup is idempotent, bounded, and link-safe; a
  cleanup failure that leaves host-visible state is reported and fails the
  evidence run.
- `--check-env` performs the same distro selection/creation and refusal before
  spending time on probes.

`gate` and `install_smoke` can be run independently; a package/install step does
not run the correctness gate unless you run `gate` or `release`. If the gate
already passed on the same tree, packaging steps reuse their own recorded
success, so a failed package can be retried without rebuilding the others.

The GPU block loads public bundles, so the host must provide the
glibc/libstdc++ versions they require (for example Ubuntu 24.04 or an NVIDIA
PyTorch container). Building the Ubuntu 22.04 packages is unaffected, but the
GPU matrix can fail on 22.04 with `GLIBCXX`/`GLIBC` errors. If the host lacks a
GPU or the compatible ABI, `gate` fails preflight until you use a supported host
or pass the explicit `--skip-gpu` waiver.

**Why are host packages still built on the 22.04 baseline?** glibc
compatibility is backward-only: a binary built on 22.04 (glibc 2.35) runs on
22.04, 24.04, and newer, while a binary built on 24.04 requires glibc 2.39 and
will not start on 22.04. The model runtime bundles are separate artifacts with
their own ABI gate (many need the 24.04 libstdc++/glibc), but that does not
force the host CLI/daemon/desktop packages onto a newer baseline. Building the
host on 22.04 therefore maximizes compatibility at no cost to 24.04 users.
Moving the package baseline to 24.04 is a support-policy change: it must update
`build_linux_package.sh` dependencies (the cross-UI `libc6 >= 2.35`), package
inspection, the release host, `test_install_smoke.ps1`, this standard, and the
release notes; docs alone are not sufficient.

`scripts/release_go.sh --upload` refuses to publish unless the evidence matches
the exact HEAD, covers all required platforms, is strict, reports `skipped=0`,
and matches the platform install smoke records. A Linux-only/partial run or an
explicit `--skip-gpu` waiver is recorded as such and cannot be presented as full
GPU/all-platform evidence. `FLASHCLI_SKIP_E2E_GATE=1` exists only for pipeline
tests; never use it for a real release.

## 4. Release sequence

1. **Bump versions on a release branch** (§2) and merge it into `dev` through a
   PR. The bump must be on `origin/dev` before the gate.
2. **Check the live FlashHub index contract on `dev`** (index JSON only, a few KiB):

   ```bash
   python scripts/test.py flashhub
   ```

3. **Run the gate/install smoke on the `dev` tip** (§3). Evidence must name that
   exact commit; the runner refuses a commit that is not on `origin/dev`. Do not
   move `main` or publish on a red gate. On Windows, plain `release` (or
   `release --platform all`) runs native Windows `gate` + `install_smoke` and the
   Linux variants in WSL. On a Linux build host, `release` fails closed; use the
   explicit partial command `python scripts/test.py release --platform linux`
   for Linux-only checks, and collect Windows evidence from a Windows host on
   the same commit before publishing. After fixing a late failure, rerun the
   same command; successful steps on the unchanged tree are skipped (use
   `--fresh` for a clean rerun).
4. **Fast-forward `main`** to the validated `dev` commit
   (`git switch main && git merge --ff-only dev`). This requires explicit
   maintainer approval; never squash, never create a merge commit, and do not
   push `main` without approval.
5. **Build and verify the platform packages from `main`.**

   On Windows, plain `python scripts/test.py release` runs both platform
   `gate` + `install_smoke`; when the gate already passed on the same commit,
   `python scripts/test.py install_smoke` builds/verifies packages without
   re-running the gate. `--platform windows` / `--platform linux` explicitly run
   one platform's profile half. `release --list-steps` shows the exact order and
   budgets.

   Linux packages must be built on the Ubuntu 22.04 baseline. On a Linux 22.04
   host, run the explicit Linux profile:

   ```bash
   python scripts/test.py install_smoke
   ```

   On Windows, run the Linux variant in a dedicated disposable 22.04 WSL distro
   (with `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO=<22.04-test-distro>`) or on a
   disposable Linux 22.04 host/VM; never use a daily-use distro. Clean up the
   disposable environment after install smoke (or unregister it) and verify no
   installed package/service remains. The amd64 package step (root) installs the
   desktop `.deb`, checks `systemctl is-active` for `flashserver` and
   `flashserver-agent`, the runtime `/health`, the Agent `/health`, and the
   `0640 root:flashcli` control file, and records `install_smoke=true`; this is
   mandatory for the release. The arm64 cross package records package inspection
   only because those packages cannot install on an amd64 host. The install steps
   write `dist/linux-package.json` and `dist/linux-package-arm64.json`.

   Windows packaging runs on Windows:

   ```powershell
   python scripts/test.py install_smoke
   ```

   This runs native Windows setup Go tests, builds the real desktop client,
   both Inno Setup installers (native default and WSL), and host-embed zip, then
   checks the artifact name, PE/version metadata, and embedded input checksums.
   It needs the Go toolchain, `dist/go`, `cargo`, Inno Setup 6.6 or newer, and
   Git for Windows Bash (or `FLASHCLI_BASH`). An ordinary elevated shell is not
   enough for the mandatory `-InstallSmoke` clean-VM evidence; set
   `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD` and run
   `install_smoke`/`release` from an elevated shell with Hyper-V access. The
   host builds and verifies both installers, then
   `run-installer-smoke.ps1` verifies each flavor in its clean checkpoint. The
   native installer uses `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`
   (default `clean-no-wsl-v3`, no WSL) and verifies no WSL invocation, the
   HKCU logon entry, Agent/daemon health, and cleanup. The WSL installer uses
   `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` (default `wsl-ready-logon`) and
   verifies the disposable test distro, systemd service, and Agent. In that
   same checkpoint it then reinstalls WSL over the existing WSL flavor, switches
   WSL→native, switches native→WSL, and checks flavor, Agent-ready health,
   payload hashes, uninstall, and cleanup at every phase. The
   resulting `dist/windows-package.json` (native, includes embed hash) and
   `dist/windows-wsl-package.json` (WSL) each record `host_install_override:
   false` and a `clean_vm` block; do not set `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE`
   for clean evidence. `gate` remains on the native Windows host and WSL as
   usual; only `install_smoke` needs the clean VM. The reproducible Hyper-V
   harness in `tests/release/windows-vm/README.md` also runs the installer
   scenario matrix against the disposable Windows guest. Both evidence records
   are upload artifacts; `release_go.sh` rejects a missing, mismatched, or
   smoke-less record.

   After all hosts have built their packages, assemble one versioned release
   directory (CLI binaries + desktop/embed packages + evidence):

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  (release.json + sha256sums.txt included)
   ```

   If you rebuild one artifact manually, rerun the matching profile variant so
   the evidence matches the new hash (`FLASHCLI_WINDOWS_EVIDENCE` /
   `FLASHCLI_LINUX_EVIDENCE` override the evidence paths).
6. **Prepare release notes as an untracked file** (for example
   `dist/release-notes.md`) against the previous published release (§5). Never
   commit them: `--notes-file` in the next step uses the same text for the
   annotated tag, GitHub, and Gitee.
7. **Publish from `main`:**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file dist/release-notes.md
   ```

   The script verifies the all-platform gate/install evidence, clean
   `main == origin/main`, creates/pushes the tag at HEAD from `--notes-file`,
   stages/uploads the published asset set, and fails if either GitHub or Gitee
   upload fails.
8. **Verify the published assets** in a clean, isolated environment:

   ```bash
   bash scripts/verify_release.sh --version X
   # add --mirror for Gitee / CN mirrors
   ```

9. **Sanity-check** the published installer and package names/SHA256, and that
   `flashcli-linux-{amd64,arm64}`, `flashcli-windows-amd64.exe`, the Linux desktop `.deb`
   and embed packages, both Windows desktop installers (native and WSL), and the Windows embed zip exist on both hosts.

## 5. Release notes standard

Concise; **Features** and **Fixes** only. Same text on GitHub and Gitee. Write
against the previous published release, not against the commit list.

```markdown
# flashcli <version>

<one-line overview; bold the headline>

## Features
- **<area>**: <what changed, user-visible>

## Fixes
<!-- optional: only behavior broken in vPREV; omit this section when empty -->
- **<area>**: <what was broken → fixed>

**Full Changelog**: <compare or commits link>
```

Rules:

- Short bullets; no raw commit dump; no extra sections.
- **English only**; no translated summary lines.
- Do not repeat the asset list or SHA256.
- Keep the notes in an **untracked file** (for example `dist/release-notes.md`)
  and pass that file to `release_go.sh --notes-file`; never add or update a
  `release-notes/` file in the tree.
- Keep each paragraph/bullet on one line; do not hard-wrap, so GitHub/Gitee use the full page width.
- A **Feature** is a capability absent from `vPREV`; a **Fix** is behavior that
  was broken in `vPREV`.
- Drop internal churn, refactors with no visible effect, and test/doc-only work.
- Verify each claim against the diff or a real run.
- Author release notes and release reports as UTF-8 Markdown with no mojibake,
  no C0 control characters other than newline/tab, and no `U+FFFD` replacement
  characters. When authoring through a shell or API, write a UTF-8 file and
  serialize it (for example as JSON); never interpolate Markdown through a
  double-quoted PowerShell here-string, where backtick escapes drop characters
  and inject control characters.
- Keep notes and reports relevant and intelligible: no unrelated trivia,
  unexplained internal shorthand, opaque filler, or untracked local artifact
  paths/hashes. State that a build or check was performed locally unless the
  artifact is an official release asset.
- End with `.../compare/vPREV...vNEW`.

## 6. Artifacts and naming

| Artifact | Purpose |
|---|---|
| `flashcli-linux-<arch>` | CLI: pull/run/serve/models/cache/… |
| `flashcli-windows-amd64.exe` | Windows CLI: pull/run/serve/models/cache/upgrade |
| `flashcli-desktop-linux-<arch>.deb` | Linux desktop + shared runtime package |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows desktop installer, native runtime (default) |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows desktop installer, Windows + WSL runtime |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux host-embed package |
| `flashserver-embed-windows-amd64.zip` | Windows host-embed package |
| `sha256sums.txt` | SHA256 of every published asset |

- Packages bundle `flashserver`, `flashserver-setup`, `flashserver-agent`, and the
  `flashcli` CLI; these are **not** published as standalone assets.
- Linux arm64 publishes the desktop `.deb` and embed package; the UI is
  cross-built from the amd64 baseline with the aarch64 Rust target.
- `scripts/build_go.sh` builds the full Go binary set for packaging plus the
  standalone Windows CLI; it is not a test build. Only CLI binaries
  (`flashcli-linux-<arch>` and `flashcli-windows-amd64.exe`) are published standalone.
- Published asset names are **stable and unversioned**; the tag carries the
  version. Do not add `-v<version>` to Go asset names.
- The Linux assets are reproducible (`-buildvcs=false`). The Inno Setup
  installer is **not** byte-reproducible: build it once, upload it, and do not
  rebuild it after upload.
- Share stable links:

  ```text
  https://github.com/aodianyun/flashcli/releases/latest/download/<name>
  https://gitee.com/aodiansoft/flashcli/releases/download/latest/<name>
  ```

## 7. Failure and abort rules

| Situation | Action |
|---|---|
| Gate is red | Stop. Fix and rerun; do not tag or publish. |
| HEAD is not on `origin/dev` | Merge the change through a PR first; never bypass `dev` protection to release an unpublished commit. |
| `release` on Linux reports all platforms are required | Use `python scripts/test.py release --platform linux` for an explicit partial Linux run, or run the full all-platform release on Windows with WSL; do not fake Windows evidence. |
| GPU capability is missing | Use a GPU host with a compatible native ABI, or pass `--skip-gpu` as an explicit recorded waiver for the declared `gpu_block`; a waiver is not a passed GPU matrix. |
| `profile has no <os> variant` | Run on the matching OS, or on Windows pass `--with-wsl` to explicitly run the Linux variant; this never counts as native Windows evidence. |
| `dist/e2e-pass.json` is missing/stale or lacks a platform | Rerun the required gate on the exact HEAD for every missing platform. |
| `main` is dirty or ahead/behind `origin/main` | Resolve, re-verify, and rerun the gate if HEAD changed. |
| Cleanup leaves host state, services, tasks, or a test distro behind | Fix cleanup/remove the stale environment, rerun `--fresh` in a clean disposable environment; the previous result is not valid evidence. |
| GitHub or Gitee upload fails | The release script fails; rerun after fixing credentials. Do not hand-edit published assets. |
| Windows installer or Linux package was already uploaded | Do not rebuild it; rebuild only before upload. |
| A bad release was published | Fix forward with a new version/tag; never rewrite or delete published history. |

## 8. Post-release checklist

- [ ] All-platform `gate` passed for the released commit on both Linux and
      Windows with `strict=true` and `skipped=0`; any `--skip-gpu` waiver is
      explicit and recorded, not reported as GPU evidence.
- [ ] Tag `v<version>` exists at the release commit and is pushed.
- [ ] GitHub and Gitee both have all CLI binaries (`flashcli-linux-{amd64,arm64}`
      and `flashcli-windows-amd64.exe`), Linux desktop `.deb`/embed packages, and
      both Windows desktop installers (native and WSL) and the Windows embed zip.
- [ ] Linux packages were built by the `install_smoke` Linux variant on the
      released commit on Ubuntu 22.04; `dist/linux-package.json` and
      `dist/linux-package-arm64.json` match their SHA256 and record
      `install_smoke` where required.
- [ ] Windows installers (native and WSL) were built by the `install_smoke`
      Windows variant on the released commit; `dist/windows-package.json` and
      `dist/windows-wsl-package.json` match their SHA256 and record
      `install_smoke` with clean-VM checkpoints.
- [ ] Release verification ran in disposable/isolated environments, reused
      large fixed resources only from validated caches, and left no installed
      package/service, logon task, listener, WSL test distro/VM, or temp state
      behind; only declared `dist/` evidence/outputs and reusable caches remain.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts, including the UTF-8 and relevance
      rules.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
