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
- Host releases are **incremental**: never rewrite or delete a published tag,
  release record, or release body. GitHub keeps every attachment. Gitee's
  community repositories share a 1 GB attachment quota, so the release script
  keeps complete attachments for the current host release and at least the two
  newest prior host releases (three total), pruning only attachments from older
  `vX.Y.Z.YYYYMMDD` releases. Other release families such as `tools-m314dl-*`
  are never pruned. `GITEE_KEEP_RELEASES` may raise the retained count; values
  below three are clamped to three.
- The release gate must pass for the exact commit being published.
- `dev` is **PR-only**: never push `dev` directly. The released `dev` tip must be
  the result of a reviewed PR merged with rebase-and-merge. Version bumps,
  release notes, and "local-only" maintenance follow the same rule; a commit
  that is not on `origin/dev` cannot be the release tip, and a direct push does
  not become reviewed by cutting a release.
- The composed `release` profile refuses to start unless HEAD is reachable from
  `origin/dev`; the runner fetches `origin/dev` before any step (see §3).
  Standalone `gate` and `install_smoke` do not impose this guard and can
  produce commit-bound evidence for a review branch (§4).
- A host release uses **one release review branch/PR**: candidate checks run
  before merge, and release-commit verification runs after merge on the final
  `origin/dev` commit; `dev` stays frozen from that PR's merge through
  publication (or explicit abandonment). The process is Steps 1–16 in §4; the
  evidence rules are commit-bound, not stage-bound. The release review report
  is untracked and never committed.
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

Before the composed `release` profile runs, the runner fetches `origin/dev` and
requires HEAD to be an ancestor of it; an unmerged local tip must go through a
PR first before running `release`. `--list` and `--list-steps` skip this check
because they do not execute anything. Standalone `gate` and `install_smoke`
have no such guard: they may run on a release review branch, and the resulting
evidence names that commit. Whether it can be used for publication is decided
by the commit-bound rules in §4, not by which profile produced it.

### Default platform behavior

| Host | Plain `release` behavior | Notes |
|---|---|---|
| Windows amd64 (with WSL) | All platforms: native Windows `gate` + `install_smoke`, then Linux `gate` + `install_smoke` in the disposable WSL distro | Standard full-release host; administrator capability (runner starts/reuses its elevated worker when needed), Hyper-V, and Git for Windows Bash required |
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
| `gate.platforms.linux` | Shared unit/contract/integration tests, `e2e/gateway/**`, `e2e/bundle/**`, `e2e/flashhub/**`, `release/**`, `e2e/cli_commands/**` standalone CLI command-surface smoke, Go `./...` with `live`, gofmt, dev binaries, desktop `cargo test`, scheduler coverage, and the required GPU block (`scheduler` module, `e2e/scheduler/**`, real GPU matrix) | `dist/test-reports/gate-linux.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `gate.platforms.windows` | All Windows-runnable shared tests natively (unit, portable contract/parity manifests, CLI integration + offline sync, standalone CLI command surface), the shared Go package matrix including the platform-aware `internal/server` gateway/scheduler/API tests, `e2e/windows/**` native Python infer run/serve, upgrade E2E and fail-closed native lanes, Windows desktop `cargo test`, and the required Windows GPU block (`e2e/windows_gpu/**` real doctor GPU/env-key acceptance); unsupported native modules fail closed or are explicitly classified Linux-only | `dist/test-reports/gate-windows.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `install_smoke.platforms.linux` | `scripts/build_go_assets.sh --platform linux`, Linux desktop `.deb` + host-embed packages, package inspection, mandatory native install/startup smoke, the standalone CLI install/upgrade/uninstall matrix (`e2e/cli_install`, local fake mirror release), and the clean-environment `install.sh --mirror` smoke; on an amd64 host the cross arm64 package is inspection-only | `dist/linux-package.json`, `dist/linux-package-arm64.json`, `dist/test-reports/cli-install-matrix-linux.xml`, `dist/cli-install-smoke-linux.json`, package artifacts |
| `install_smoke.platforms.windows` | Windows native setup Go tests, standalone CLI install/upgrade/uninstall matrix (`e2e/cli_install`, local fake mirror release), real desktop release build, dual Inno installers (native default + WSL), host-embed zip, metadata/checksum verification, mandatory clean-VM smoke covering clean native install, clean WSL install, WSL-over-WSL reinstall, WSL→native switch, and native→WSL switch, plus clean-VM standalone CLI install (`install.ps1 -Mirror`) smoke | `dist/windows-package.json`, `dist/windows-wsl-package.json`, `dist/test-reports/cli-install-matrix-windows.xml`, `dist/cli-install-smoke-windows.json`, `dist/windows/flashcli-desktop-setup-windows-amd64.exe`, `dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe`, `dist/windows-embed/flashserver-embed-windows-amd64.zip` |

Linux `gate` coverage includes release-only build/install checks (`tests/release`):
build the full Go binary set, verify that only CLI binaries and packaged assets
are staged and listed in `sha256sums.txt`, install from those assets through a
local HTTP server, and prove a corrupt checksum or missing manifest entry is
rejected. Both Linux package steps consume prebuilt `dist/go` binaries; identical
commands across selected variants are deduplicated. The Windows `install_smoke` variant builds the full Go set first because its
WSL installer payload embeds Linux runtime binaries; the Linux `install_smoke`
variant runs `scripts/build_go_assets.sh --platform linux`, must leave existing
`*-windows-*` outputs byte-identical, and must keep the smoke-tested wheel
rather than rebuilding it. Rerunning the Windows variant after Linux smoke can
rebuild shared Linux/wheel outputs; final validation then reports a hash
mismatch, in which case rerun the owning Linux smoke on the final artifacts and
regenerate staging. Never rely on stale evidence. The final `dist/go` CLI and
wheel hashes must match both platform CLI smoke records and package evidence
for the exact commit; full non-partial `scripts/build_release.sh --collect-only`
and upload validation check this (`release_go.sh --verify-artifacts`).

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
- Do not use `--fresh` by default: the fingerprint already invalidates changed
  commits/trees, commands, environments, or missing outputs. Pass `--fresh`
  only after changing a global toolchain or cache, when a phase's behavior
  changed, when saved state is known bad, or when an explicit clean full rerun
  is required. It clears the selected variant state and executes every phase
  again; `release --fresh` clears all selected platform state and forces every
  step to rerun. `--list-steps` prints the plan with timeouts and expected
  budgets.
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
- Preflight verifies real tool binaries (`--version` output, not a WindowsApps
  store alias) and probes the live network endpoints used by tests
  (`flashhub-api.aodianyun.com`, `hf-mirror.com` with redirects followed,
  ModelScope, GitHub, and Gitee) with bounded timeouts.
  A missing live endpoint fails preflight with a host-prerequisite message
  rather than surfacing as a late, hard-to-diagnose gate failure.
- Each step heartbeats every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20) and
  is killed on timeout (exit 124). Exceeding `expected_s` prints a WARN; the
  report and `--timings` list the slowest steps, pytest tests, and Go tests so a
  slow sub-step is attributable.

### No injected gate inputs

The gate must run the checked-in commands and profiles unchanged from a clean
checkout. A result used for publication is valid only for the exact commit
being released (which must be on `origin/dev`) and an unmodified invocation.
Evidence from standalone checks on a review branch names that branch commit
and is accepted for publication only when it is the same released SHA (§4).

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

- **Elevation is declared by profiles and acquired once by the runner.**
  `scripts/test.py` resolves the selected Windows variants and checks their
  `requires`: profiles declaring `admin` (for example `install_smoke.windows`;
  composed `release` inherits it) either run directly when already elevated or
  reuse a persistent elevated test worker for this checkout, starting it with
  UAC only once. Child steps and subsequent retry/fix runs inherit the same
  token and never invoke RunAs; stop the worker with
  `python scripts/test.py --stop-elevated` or let it expire (default 480 min).
  Non-admin profiles (`gate`, `pr`, `dev`, ...) never prompt. `root` on Linux
  is detected by preflight; disposable WSL install-smoke runs as its distro root.
  Child scripts such as `tests/release/windows_package.ps1 -InstallSmoke` fail
  fast when called non-elevated; only this runner-owned worker may remain for a
  release/debug session.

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
They may also be run on an unmerged release review branch as candidate checks
(§4.2). Such a run writes evidence for the branch commit; it can be used for
publication only if that exact commit is the final released commit and the
publication checks pass (§4).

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
inspection, the release host, `scripts/test.py install_smoke`, this standard,
and the release notes; docs alone are not sufficient.

`scripts/release_go.sh --upload` refuses to publish unless the evidence matches
the exact HEAD, covers all required platforms, is strict, reports `skipped=0`,
and matches the platform install smoke records. A Linux-only/partial run or an
explicit `--skip-gpu` waiver is recorded as such and cannot be presented as full
GPU/all-platform evidence. `FLASHCLI_SKIP_E2E_GATE=1` exists only for pipeline
tests; never use it for a real release.

## 4. Release review and release sequence

This is one ordered process. **Steps 1–8** run on the single release review branch before merge. **Steps 9–16** run after that PR is merged, first on the final `dev` commit and then on `main`. Complete a step's exit criteria before advancing; on failure use that step's failure rule.

### Evidence is bound to a commit, not to a stage label

`dist/e2e-pass.json` has no separate "candidate" or "official" identity. It records the exact commit it tested, together with the tree state, platform records, strict/skip/waiver results and cleanup status. The acceptance rules use that recorded content:

- `scripts/release_go.sh --upload` validates the marker against the HEAD being published (`release_gate_evidence.py`): the marker's `commit` must equal `main` HEAD, and its tree/platform/strict/skip/waiver/cleanup conditions must pass. It also validates the supplied package artifacts against their evidence hashes and smoke records.
- `python scripts/test.py release` refuses to start unless HEAD is reachable from `origin/dev` (fetched first). That is a restriction on invoking the composed profile, not a different kind of evidence. The standalone `gate` and `install_smoke` profiles can run on an unmerged review branch: `gate` writes `dist/e2e-pass.json` naming that branch HEAD, and `install_smoke` writes package/install records that are checked by artifact hash and smoke status.
- Therefore evidence produced during review is valid for the commit it names. If the commit eventually released is that exact same SHA and the publication validation passes, it is usable; no rule rejects it merely because it was produced before merge. If rebase-and-merge creates a new SHA (the normal PR merge), the marker still names the old branch commit and no longer matches the released `dev`/`main` HEAD, so verification must run on the final commit and produce evidence naming it. The deciding factor is the commit SHA, not when or on which branch the run happened.
- Phase reuse follows the same identity: the runner's fingerprint includes `HEAD`. A rerun on the same commit may resume matching phases; a different commit—even with identical tree content—does not reuse them, so the new commit's selected phases run. Do not use `--fresh` to force that invalidation.

This flow avoids a `dev` PR and a new `dev` commit for every review or test iteration: all such fixes stay on one branch/PR. It does not remove the need to verify a new merged commit, and a release-blocking tracked change found after merge still needs a reviewed fix PR.

### 4.1 Preconditions

- Baseline is the previous published tag `vPREV`; the candidate is the HEAD of **one** release review branch created from current `origin/dev`.
- The branch contains the version bump (§2) and all review fixes. Only one release PR is merged to `dev`.
- Required host/tool prerequisites are in §3 (Windows host with WSL, administrator capability with Hyper-V clean-VM access, disposable Ubuntu 22.04 package environment, GPU plus compatible native ABI, network/GitHub/Gitee access). Never inject gate inputs (§3).
- Review report `dist/release-review-<version>.md` and release notes `dist/release-notes.md` are untracked and never committed.
- Starting with the release PR merge, `dev` is frozen until publication completes or the release is explicitly abandoned.

### 4.2 Pre-merge review (release review branch)

#### Step 1 — Create the release review branch and define scope
- **Action:** `git fetch origin`; create one branch from current `origin/dev`. Apply the version bump (§2) and all review fixes on this branch. Record the release scope with `git log --oneline vPREV..HEAD` and `git diff --stat vPREV...HEAD`.
- **Exit criteria:** branch based on latest `origin/dev`; clean working tree; scope covers every change since `vPREV` and separates already-merged `dev` work from this branch's bump/fixes; one branch and one PR to `dev`.
- **If not met:** rebase/restart the branch on current `origin/dev`; do not work on or push `dev` directly.
- **Human confirmation:** none yet.

#### Step 2 — Review code changes
- **Action:** inspect the full diff for correctness, failure paths, security/privacy, compatibility, architecture and contracts. Record each finding with severity and disposition.
- **Exit criteria:** every changed production behavior is reviewed; every finding is `fixed`, `not a defect`, or `deferred` with explicit reason and risk; no unresolved release blocker; all fixes are on this branch.
- **If not met:** fix on this branch, then re-review; never defer a known release blocker or edit `dev` directly.
- **Human confirmation:** reviewer completes this step; no separate approval gate yet.

#### Step 3 — Review test coverage
- **Action:** map each changed behavior to unit/contract/integration/E2E tests and the relevant platform variants. Add missing positive/negative regression tests; run focused tests while iterating. Before starting the full `gate --with-wsl`, run the affected-package fast matrix on both platforms: Windows and WSL `go test ./...` for changed packages (shared helpers: all callers), corresponding Windows/WSL pytest files, `bash -n`/PowerShell parser checks for changed scripts, and focused release-script tests for `scripts/**`/profiles changes.
- **Exit criteria:** each changed behavior has direct coverage or an explicitly accepted risk recorded in the review report; changed tests pass; required suites do not skip or waive missing environments; the affected-package Windows+WSL fast matrix passes and is recorded in the review report before the full gate starts. Tests must not rely on interactive UAC or firewall Allow dialogs, must use loopback listeners, must isolate host-global Windows state, and live network tests must have committed timeouts.
- **If not met:** fix the test or fixture on this branch (and the implementation if it is wrong); return to Step 2 if behavior changes.
- **Human confirmation:** none.

#### Step 4 — Review documentation and release notes
- **Action:** check affected authoritative specs, user docs/API/OpenAPI and matching `*.zh-CN.md` mirrors. Draft untracked `dist/release-notes.md` per §5 and verify every claim against the diff or a run.
- **Exit criteria:** docs match behavior; mirrors are in sync; version references and links are valid; release notes are English-only and follow §5; no stale contradictions.
- **If not met:** fix docs/notes on this branch; do not commit notes or the review report.
- **Human confirmation:** none.

#### Step 5 — Write the release review report
- **Action:** create untracked `dist/release-review-<version>.md` containing the `vPREV` and candidate commit, scope, findings and dispositions, test/coverage evidence, docs/notes status, candidate-check results, and go/no-go.
- **Exit criteria:** report is complete; every claim is traceable to the diff or a run; go/no-go is `go`; no local artifact paths or hashes are pasted as if they were published metadata.
- **If not met:** `no-go` blocks merge; fix or explicitly resolve each open finding and update the report.
- **Human confirmation:** none.

#### Step 6 — Normalize the commit series (required before the final candidate run)
- **Action:** inspect `git log --oneline origin/dev..HEAD`. Make every final commit correspond to one logical reason or root cause. Implementation, tests and docs for one reason belong in that commit. Fold every later commit that repairs an earlier commit in this PR, or fixes the same problem class again, into the commit it corrects, for example with `git rebase -i --autosquash origin/dev` (mark later commits `fixup`/`squash`). Keep the version bump as its own logical commit. This is the only permitted history rewrite: it is limited to this dedicated, unmerged release review branch, uses `git push --force-with-lease`, and never touches `dev` or `main`.
- **Exit criteria:** the final series has one commit per independent reason; no `WIP`, `fixup`, "address review", "fix test", "fix review", repeated same-problem or same-class self-correction commits remain; `git diff origin/dev...HEAD` contains exactly the intended change. Multiple commits are correct only when they have independent root causes.
- **If not met:** fold the redundant commits into their original logical commit and update the review report's branch SHA. Rewriting changes `HEAD`: re-request review on the new head and repeat Step 7.
- **Human confirmation:** re-review is required if the head changed after approval.

#### Step 7 — Run candidate checks on the normalized branch head
- **Action:** with a clean tree, record `git rev-parse HEAD`, then run the standalone profiles on this branch:

  ```bash
  python scripts/test.py gate --with-wsl
  python scripts/test.py install_smoke --with-wsl
  ```

  Run them on the Windows host with WSL per §3 (Linux package smoke uses disposable Ubuntu 22.04). On Windows, `scripts/test.py` handles elevation from the selected profile declarations: an already-elevated shell runs directly without any prompt; otherwise a profile declaring `admin` reuses a persistent elevated test worker, starting it with UAC only once for the checkout and holding that token across profiles, failure diagnosis/fixes and subsequent reruns (`python scripts/test.py --stop-elevated`, or `FLASHCLI_ELEVATED_IDLE_MINUTES` expiry, default 480 minutes, ends it). `gate` alone declares no admin requirement and never prompts; `install_smoke`/`release` do. Never re-prompt per step, retry or rerun and never use a blocking user confirmation in the automated flow. These standalone profiles are legal on an unmerged branch; `gate` writes the marker naming this branch commit, and `install_smoke` writes the package/install records for these artifacts.
- **Exit criteria:** both profiles pass with strict, zero-skip checks and no non-clean waiver; `dist/e2e-pass.json` names the same commit as branch HEAD; final `dist/go` hashes match the CLI smoke/package evidence (`build_release.sh --collect-only` passes `--verify-artifacts`) and the review report records that SHA and the results. The evidence is valid for that SHA under the rule above; it is usable for publication only if the final released commit is that same SHA and publication validation passes.
- **If not met:** a transient failure on an unchanged commit is retried with the same command without `--fresh`. For a tracked defect, fix the root cause on this branch with its tests/docs, do not open a PR to `dev`, return to Step 6 to fold the fix into the correct logical commit, then repeat this step. Run focused tests while editing; run the complete pair on each coherent head proposed for merge. Any new or rewritten commit changes `HEAD` and invalidates this branch's saved phases, so expect the selected phases to run again. Do not run the composed `release` profile here: it fails closed until the commit is on `origin/dev`. Use `--fresh` only under §3.
- **Human confirmation:** none.

#### Step 8 — Finalize the one release PR and merge to dev
- **Action:** update the review report for the final branch SHA. Confirm the PR targets `dev`, contains only the version bump plus reviewed fixes, the working tree is clean, and the commit series passes Step 6. Request review approval on this final head. After approval, merge with rebase-and-merge.
- **Exit criteria:** approving review recorded for the final head; candidate checks green on that head; commit series clean; merge completed without direct push to `dev`.
- **If not met:** if review requests changes or conflict resolution rewrites the branch, fix on the branch, repeat Steps 6–7 on the new head, and request approval again. Never bypass `dev` protection.
- **Human confirmation:** **required PR review/approval; wait for approval before merging.** After merge, `dev` is frozen (Step 9).

### 4.3 Release after merge (final dev commit and main)

#### Step 9 — Start from the final dev tip and freeze dev
- **Action:** fetch and verify `HEAD` is the merged release result on `origin/dev`; record its exact SHA. Keep `dev` frozen until publication or explicit abandonment.
- **Exit criteria:** clean tree, `HEAD == origin/dev`, review PR merged, final SHA recorded in the review report.
- **If not met:** a transient or late check failure on an unchanged tree is retried with the same command (Step 11), not "fixed". Only a release-blocking tracked defect is an exception: stop, batch the fix into one reviewed PR to `dev` (with clean logical commits as in Step 6), update the review report, and restart at Step 11 on the new `dev` tip. Record why candidate checks missed it. Do not open a PR per red run.
- **Human confirmation:** none; the PR approval was completed before merge.

#### Step 10 — Check live FlashHub/PyPI contracts
- **Action:** on the final `dev` commit run `python scripts/test.py flashhub` (`bash scripts/test.sh flashhub` is equivalent).
- **Exit criteria:** exit code 0; live contract checks pass.
- **If not met:** do not bypass the network. If a tracked fix is needed, use the Step 9 exception and restart at Step 11 on the new tip.
- **Human confirmation:** none.

#### Step 11 — Run release verification on the exact dev commit
- **Action:** on the exact `dev` commit run `python scripts/test.py release` (Windows host with WSL, all platforms). This profile declares Windows `admin` through its composed `install_smoke`; an elevated shell runs directly, otherwise one persistent elevated test worker holds the token for the whole flow and all diagnosis/reruns until `--stop-elevated` or idle expiry. Execute the checked-in command unchanged: no injected environment variables, alternate remotes, test selectors, pre-seeded outputs/state or host overrides. Default to no `--fresh`: on the same commit, matching phases resume by fingerprint; `--fresh` is only for the §3 conditions (toolchain/cache or phase behavior change, known-bad saved state, explicit clean rerun).
- **Exit criteria:** `dist/e2e-pass.json` names this exact `origin/dev` commit and records `heavy=true`, `network=true`, `strict=true`, `skipped=0`, strict zero-skip `linux` + `windows` gate entries, no non-clean waiver and `gpu_waived=false`; required GPU blocks pass; both platforms' install-smoke evidence is clean and **final artifact hashes match the tested artifacts** (CLI smoke records match final `dist/go` CLI/server binaries; package evidence matches staged packages; `build_release.sh --collect-only`/`release_go.sh --verify-artifacts` succeeds). A rebase-and-merge SHA differs from the branch candidate SHA even when the tree is identical; its marker is intentionally invalid and every phase reruns on the final dev SHA without `--fresh` (budget roughly 30–45 minutes for `release` plus ~3 minutes for `flashhub`).
- **If not met:** if the merged SHA differs from the branch head checked in Step 7, the earlier marker names the old SHA, so this run executes the selected phases for the new SHA; this is expected commit binding, not a reason for `--fresh`. A transient/late failure on the unchanged commit is retried with the same command. A needed tracked change uses the Step 9 exception. Never tag or publish while red; never hand-edit evidence.
- **Human confirmation:** none.

#### Step 12 — Prepare release notes and local staging
- **Action:** write untracked `dist/release-notes.md` per §5. On the machine holding all final artifacts run `bash scripts/build_release.sh --collect-only`, producing `dist/release/v<version>/`; this now runs `release_go.sh --verify-artifacts` and fails if final `dist/go` hashes disagree with CLI smoke/package evidence.
- **Exit criteria:** notes follow §5 against `vPREV`; staging contains `release.json` naming the exact final commit, `sha256sums.txt`, `evidence/`, CLI binaries, the `flashcli_bundle-*.whl` wheel, Linux `.deb`/embed packages, both Windows installers and the Windows embed zip; checksums match; final-artifact hash validation passes; no hand-edited metadata. If a final artifact was overwritten after its smoke, rerun the owning clean-VM/package check against the final artifact and regenerate staging; never hand-edit evidence.
- **If not met:** if Step 11 ran `release`, packages and evidence already exist for this exact commit—do not rebuild or rerun identical passed steps. Evidence or artifacts that name only a different branch commit are not a substitute for the final commit; if the final commit differs, run the missing official profile on the final commit. If a final artifact is missing or was built on another host, run `python scripts/test.py install_smoke` on that host at the same final `dev` commit per §3; rebuilding any artifact requires rerunning its matching profile variant so hashes match. Staging before the `main` fast-forward is valid because the commit does not change. To embed exact published binaries, build them first with `bash scripts/build_go.sh` and pass `-SkipGo` to Windows packaging; if the pinned m314dl version/assets changed, mirror first with `GITEE_TOKEN=... bash scripts/mirror_m314dl.sh --upload` (tag `tools-m314dl-v<version>`).
- **Human confirmation:** none.

#### Step 13 — Obtain explicit maintainer confirmation
- **Action:** present the review report, release notes, final evidence summary, staging verification and exact commit SHA. Request explicit approval to update `main`, create/push the tag, and upload.
- **Exit criteria:** explicit approval for this exact commit, notes, evidence and artifacts.
- **If not met:** no approval or rejection means stop: no `main` change, tag or upload. Any code/evidence/notes/artifact change after approval requires re-confirmation.
- **Human confirmation:** **required; wait here until the maintainer confirms.**

#### Step 14 — Fast-forward main to the approved dev commit
- **Action:** after Step 13 approval, verify `main` is clean and equal to `origin/main`. Then fast-forward and push the approved commit:

  ```bash
  git switch main
  git pull --ff-only origin main
  git merge --ff-only dev
  git push origin main
  ```

  Verify `main`, `origin/main` and the approved SHA are identical. Do not create the tag here.
- **Exit criteria:** fast-forward only (no squash or merge commit), clean tree, pushed `main` equals the approved `dev` commit.
- **If not met:** never push `main` without approval. If `main` diverged, or the commit/evidence/notes changed, stop and obtain confirmation again.
- **Human confirmation:** covered by Step 13 while commit/evidence/notes are unchanged.

#### Step 15 — Publish from main
- **Action:** on `main` run

  ```bash
  bash scripts/release_go.sh --upload --no-build --auto-assets \
    --stage dist/release/v<version> --notes-file dist/release-notes.md
  ```
- **Exit criteria:** script exits 0; annotated tag `v<version>` points at the approved commit; GitHub and Gitee both have the same notes body and the complete asset set; checksums verified.
- **Gitee retention:** before uploading, `release_go.sh` removes attachments from host releases older than the newest three, preserves their tags and release metadata, and skips an existing current-release attachment when its name and byte size already match. A size mismatch stops the retry rather than overwriting published history.
- **If not met:** `--no-build` makes the upload use the existing approved `dist/go` outputs and packages instead of calling `build_go.sh` again. The script validates the all-platform gate/install evidence and clean `main == origin/main`; on validation failure stop; if one host upload fails, fix credentials and retry. Configure GitHub (`gh` or `GITHUB_TOKEN`/`GH_TOKEN`) and `GITEE_TOKEN` before starting: unset credentials are reported as a skipped host while the script can still exit 0, so exit code 0 alone does not prove both hosts published. Do not hand-edit published assets/evidence or rebuild uploaded installers; changes to approved state require re-confirmation. `FLASHCLI_RELEASE_TARGET` is only for a different release branch; `--allow-non-target` is for tests only.
- **Human confirmation:** uses Step 13 approval; re-confirm if released state changes.

#### Step 16 — Verify the published release
- **Action:** in a clean isolated environment run `bash scripts/verify_release.sh --version X` (add `--mirror` for Gitee). Check asset names/SHA256 and both hosts; complete §8.
- **Exit criteria:** verification passes; both hosts contain `flashcli-linux-{amd64,arm64}`, `flashcli-windows-amd64.exe`, the `flashcli_bundle-*.whl` wheel, the Linux `.deb`/embed packages, both native + WSL Windows installers and the Windows embed zip; stable links resolve; no leftover state.
- **If not met:** if a bad release was published, fix forward with a new version/tag; never rewrite/delete published history. Clean disposable state and start the next development cycle from updated `dev`.
- **Human confirmation:** none; report the result.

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
| `flashcli_bundle-<version>-py3-none-any.whl` | Standalone CLI bundle wheel (package version, not host version) |
| `flashcli-desktop-linux-<arch>.deb` | Linux desktop + shared runtime package |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows desktop installer, native runtime (default) |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows desktop installer, Windows + WSL runtime |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux host-embed package |
| `flashserver-embed-windows-amd64.zip` | Windows host-embed package |
| `sha256sums.txt` | SHA256 of every published asset |

- Packages bundle `flashserver`, `flashserver-setup`, and `flashserver-agent`;
  they do **not** contain a `flashcli` CLI (model children use
  `flashserver modelserve`). Runtime binaries are not published standalone.
- Linux arm64 publishes the desktop `.deb` and embed package; the UI is
  cross-built from the amd64 baseline with the aarch64 Rust target.
- `scripts/build_go.sh` builds the full Go binary set for packaging plus the
  standalone Windows CLI; it is not a test build. Only CLI binaries
  (`flashcli-linux-<arch>` and `flashcli-windows-amd64.exe`) and the
  `flashcli_bundle-<version>-py3-none-any.whl` wheel are published standalone.
- Published asset names are **stable and unversioned** except the wheel, whose
  version is the `flashcli-bundle` package version. The tag carries the host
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
| A pre-merge `gate`/`install_smoke` check is red or a review fix is needed | Fix the root cause on the same release review branch/PR; do not open a per-fix PR to `dev` and do not merge yet. Follow Steps 6–7: fold self-corrections into the original logical commit, then run the standalone profiles on the normalized head. |
| A pre-merge failure is transient on an unchanged commit | Rerun the same standalone command without `--fresh`; matching passed phases resume by fingerprint. |
| The branch series merely repairs an earlier commit in the same PR, or repeats a fix for the same problem class | Do not merge. Fold those commits into the original logical commit per Step 6 (only this unmerged review branch may be rewritten with `--force-with-lease`), update the report SHA, re-request review if needed, and rerun Step 7 on the new head. |
| Release-commit verification is red | Stop. Retry an unchanged-commit transient failure with the same command; a tracked fix needs the Step 9 release-blocking exception. Do not tag or publish. |
| Release PR was merged by rebase-and-merge and the merged SHA differs from the checked branch head | The marker still names the old branch commit and does not match the new `dev` HEAD. Run `release` on the new `dev` commit and expect the selected phases to run for that SHA; do not edit or copy the old marker. |
| The final released SHA is the same SHA whose evidence already exists | That evidence names the released commit and may be used when publication validation passes; there is no separate candidate-identity rejection. Phase reuse still follows the fingerprint for that SHA. |
| A late release-commit failure occurs on an unchanged commit | Rerun the same command without `--fresh`; matching passed phases resume by fingerprint. |
| A test/tooling issue is found only after the release PR merge | Stop; treat it as a release-blocking exception: fix through one reviewed PR with a clean commit series (Step 6), update the review report, and rerun release verification on the new `dev` tip. Do not create a chain of routine fix PRs. |
| HEAD is not on `origin/dev` | Merge the change through a PR first; never bypass `dev` protection to release an unpublished commit. |
| `release` on Linux reports all platforms are required | Use `python scripts/test.py release --platform linux` for an explicit partial Linux run, or run the full all-platform release on Windows with WSL; do not fake Windows evidence. |
| GPU capability is missing | Use a GPU host with a compatible native ABI, or pass `--skip-gpu` as an explicit recorded waiver for the declared `gpu_block`; a waiver is not a passed GPU matrix. |
| `profile has no <os> variant` | Run on the matching OS, or on Windows pass `--with-wsl` to explicitly run the Linux variant; this never counts as native Windows evidence. |
| `dist/e2e-pass.json` is missing/stale or lacks a platform | Rerun the required gate on the exact HEAD for every missing platform. |
| `main` is dirty or ahead/behind `origin/main` | Resolve, re-verify, and rerun the gate if HEAD changed. |
| Cleanup leaves host state, services, tasks, or a test distro behind | Fix cleanup/remove the stale environment, rerun `--fresh` in a clean disposable environment; the previous result is not valid evidence. |
| GitHub or Gitee upload fails, or one host is skipped for missing credentials | Configure both hosts' credentials. A missing token is a skip, not proof of publication; rerun after fixing credentials and verify both hosts. Do not hand-edit published assets. On a Gitee quota error, verify `GITEE_KEEP_RELEASES >= 3` and that older host attachments were pruned while tool mirrors and all tags/Release metadata remain. If three retained versions still exceed the plan quota, upgrade the quota or formally change the distribution policy. |
| Windows installer or Linux package was already uploaded | Do not rebuild it; rebuild only before upload. |
| A bad release was published | Fix forward with a new version/tag; never rewrite or delete published history. |

## 8. Post-release checklist

- [ ] The release review report is complete per §4.2, all findings are fixed or
      explicitly deferred with risk, and candidate `gate`/`install_smoke` passed
      before the release PR was merged.
- [ ] The release reached `dev` through one release review PR; `dev` was not
      modified between that merge and publication (any documented exception
      followed §4.3).
- [ ] The evidence used for publication names the exact final released commit
      and passes `release_go.sh` validation (metadata, platforms, strict,
      zero-skip, no non-clean waiver, matching artifact hashes). Evidence for a
      different commit was not accepted by treating identical tree content as
      equivalent.
- [ ] Verification was run on the final `origin/dev` commit without injected
      inputs or routine `--fresh` reruns. If rebase-and-merge created a new SHA,
      the new commit was verified; if the released SHA was the one already
      verified, its evidence was valid on its merits and reused normally.
- [ ] The final released commit series satisfies Step 6: one commit per
      independent reason/root cause, with no WIP/fixup/review-fix or repeated
      same-problem/same-class self-correction commits.
- [ ] All-platform `gate` passed for the released commit on both Linux and
      Windows with `strict=true` and `skipped=0`; any `--skip-gpu` waiver is
      explicit and recorded, not reported as GPU evidence.
- [ ] Final artifact hashes match CLI smoke/package evidence for the released commit (`build_release.sh --collect-only`/`--verify-artifacts` passed); multi-platform `go-assets` did not overwrite another platform's tested binaries.
- [ ] Candidate/release checks ran from one persistent elevated entry when needed (already-admin reused, otherwise one self-elevation), with no repeated UAC/blocking prompts; tests bound loopback, did not require firewall Allow, and isolated host-global Windows state; live network tests had committed timeouts.
- [ ] Release-script upload/tag tests used an isolated temporary git repository and left the real repository refs/tags unchanged.
- [ ] Tag `v<version>` exists at the release commit and is pushed.
- [ ] The current release has the complete asset set on GitHub and Gitee, and
      Gitee retains complete attachments for the two newest prior FlashCLI host
      releases as well. Older Gitee host releases retain their tags and release
      metadata even when their attachments were pruned; tool-mirror releases are
      preserved.
- [ ] Neither host was silently skipped: GitHub (`gh` or token) and
      `GITEE_TOKEN` were configured, and both release pages were checked.
- [ ] Linux packages were built by the `install_smoke` Linux variant on the
      released commit on Ubuntu 22.04; `dist/linux-package.json` and
      `dist/linux-package-arm64.json` match their SHA256 and record
      `install_smoke` where required.
- [ ] Windows installers (native and WSL) were built by the `install_smoke`
      Windows variant on the released commit; `dist/windows-package.json` and
      `dist/windows-wsl-package.json` match their SHA256 and record
      `install_smoke` with clean-VM checkpoints.
- [ ] The `install_smoke` standalone CLI steps passed on the released commit:
      `dist/test-reports/cli-install-matrix-linux.xml` and
      `dist/test-reports/cli-install-matrix-windows.xml` passed, and
      `dist/cli-install-smoke-linux.json` and `dist/cli-install-smoke-windows.json`
      have `ok=true` and record install, PATH version, uninstall-keeps-data,
      purge-removes-data, and `modelserve` checks with cleanup.
- [ ] Release verification ran in disposable/isolated environments, reused
      large fixed resources only from validated caches, and left no installed
      package/service, logon task, listener, WSL test distro/VM, or temp state
      behind; only declared `dist/` evidence/outputs and reusable caches remain.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts, including the UTF-8 and relevance
      rules.
- [ ] Local staging was generated by `build_release.sh --collect-only` (or the
      equivalent `release_go.sh` staging invocation) without hand-edited
      metadata or evidence.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
