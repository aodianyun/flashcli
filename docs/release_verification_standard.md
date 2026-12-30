# Release verification standard

**English** · [简体中文](release_verification_standard.zh-CN.md)

This is the authoritative process for verifying and publishing a **host release**. Development checks before merge are separate: see [development_verification_standard.md](development_verification_standard.md). It applies only when maintainers decide to cut a release. An ordinary PR is not required to run `release`, install smoke, or prepare a release report; many ordinary PRs may merge to `dev` between two releases. Start this standard at the release decision, freeze the selected final `origin/dev` candidate, and run release-time review and evidence against that candidate. A version-bump or release-fix PR is needed only when that change has not already been merged.

## 1. Scope and preconditions

- Releases are cut from **`main`** only. Never publish an intermediate release from `dev`.
- `main` must be clean and equal to `origin/main`; the release script enforces this.
- GitHub is the complete incremental archive: never rewrite or delete its published tags, release records, or attachments. Gitee is a backup/domestic mirror: before upload, retain the current FlashCLI host release plus the two newest complete historical host versions. Incomplete historical host releases are always removed outside the protected window, even when quota permits, and never enter the protected window; a Gitee host release absent from or inconsistent with the GitHub asset manifest is incomplete. When quota permits, keep additional complete historical versions; when it does not, delete the oldest complete versions outside that protected window—whole Gitee Release and tag included—until the current version fits. Account for non-host mirrors such as `tools-*` in quota usage and never delete them. If the protected versions plus current assets and tools cannot fit, fail before deleting any protected version or uploading. Tag removal uses Git refs when the host API lacks a tag-delete operation; retention cleanup is idempotent, tolerates already-absent releases/tags, and removes orphan host tags outside the protected window without touching `tools-*`.
- The release gate must pass for the exact Git source tree being published, and the final commit must carry the same Git tree through reviewed branch provenance.
- `dev` is **PR-only**: never push `dev` directly. The released `dev` tip must be the result of a reviewed PR merged with rebase-and-merge. Version bumps, release notes, and "local-only" maintenance follow the same rule; a commit that is not on `origin/dev` cannot be the release tip, and a direct push does not become reviewed by cutting a release.
- The composed `release` profile refuses to start unless HEAD is reachable from `origin/dev`; the runner fetches `origin/dev` before any step (see §3). Standalone `gate` and `install_smoke` do not impose this guard and can produce tree-bound evidence for a review branch (§4).
- A host release selects **one final `origin/dev` candidate** after the release decision. Zero or more ordinary PRs may already have merged into it since `vPREV`; they use the development verification standard and normally need no release run. If a version bump or release-blocking fix is still needed, merge it through normal PR review, then re-select the final tip. From candidate selection through publication (or explicit abandonment), `dev` stays frozen. The process is Steps 1–16 in §4; evidence is tree-bound, and the release review report is untracked and never committed.
- Release notes are **not committed**: they are release-metadata passed to `release_go.sh --notes-file` and used verbatim for the annotated tag, GitHub, and Gitee. The local annotated tag is the single source of truth; the same annotated tag object is verified or synchronized to GitHub and Gitee, and tag targets, tag objects, release notes, and release metadata are checked before creating or extending a release.

## 2. Versioning

- When the release decision requires a version bump, bump `[project].version` in `pyproject.toml` (the single source), `version` in `desktop/Cargo.toml` (three-part prefix, for example `1.0.9`), and `info.version` in `go/internal/server/openapi.yaml` in the normal PR that prepares that release, then merge it into `dev`. Packaging fails if the desktop prefix diverges; `tests/unit/server/test_version_sync.py` fails if the OpenAPI version does. The daemon injects its running version into the served `/openapi.yaml`, so `/docs` cannot show a stale release.
- Host version: `X.Y.Z.YYYYMMDD` (no dots in the date).
- Tag: `v<version>` (for example `v1.0.9.20261120`).
- Commit message: `chore(release): bump version to X`.

## 3. Gate, install smoke, and release profiles

Release verification is built from three profiles:

- `gate`: the **correctness gate**, with `platforms.linux` and `platforms.windows`. Shared platform-independent tests run natively in both variants; Linux gate evidence never substitutes for Windows gate evidence.
- `install_smoke`: the **package and real install/startup acceptance**, with `platforms.linux` and `platforms.windows`.
- `release`: the **composition** of `gate` + `install_smoke`, defaulting to **all platforms**. It does not duplicate test definitions.

Profile names and JSON keys are `snake_case` (`install_smoke`, `gpu_block`, `platforms`). There are no `--target` or `--gpu` options and no OS+language profiles such as `windows-python`; use `--platform`, `--with-wsl`, `--skip-gpu`, and explicit capability blocks instead.

```bash
python scripts/test.py gate                 # correctness gate for the current OS
python scripts/test.py gate --skip-gpu      # explicit, audited GPU-block waiver
python scripts/test.py gate --with-wsl      # Windows: native Windows + WSL Linux gate
python scripts/test.py install_smoke        # package + real install smoke, current OS
python scripts/test_env_check.py release  # probe selected variants and prerequisites
python scripts/test.py release --list-steps # print the executable plan
python scripts/test.py release              # all platforms by default
python scripts/test.py release --platform linux   # Linux host explicit partial run
python scripts/test.py release --platform windows # Windows host explicit partial run
```

Before the composed `release` profile runs, the runner fetches `origin/dev` and requires HEAD to be an ancestor of it; an unmerged local tip must go through a PR first before running `release`. `--list` and `--list-steps` skip this check because they do not execute anything. Standalone `gate` and `install_smoke` have no such guard: they may run on a release review branch, and the resulting evidence names that commit and its Git tree. Whether it can be used for publication is decided by the tree-bound rules in §4, not by which profile produced it.

### Default platform behavior

| Host | Plain `release` behavior | Notes |
|---|---|---|
| Windows amd64 (with WSL) | All platforms: Linux `gate` + `install_smoke` in the shared dedicated WSL environments first, then native Windows `gate` + `install_smoke` | Standard full-release host; the Linux producer runs first so Windows packaging consumes the already-verified Linux snapshot. Hyper-V, Git for Windows Bash, and one human-approved broker elevation when an administrator step runs are required |
| Linux amd64/arm64 | **Fail-closed** with an explicit message and the Linux-only command | `python scripts/test.py release --platform linux` runs Linux `gate` + `install_smoke` only; it cannot provide native Windows evidence |

Plain `release` never silently downgrades to the current platform. `--platform linux` on a Linux host is an explicit partial run for Linux packaging/local verification; a full publish still requires evidence for both platforms on the same commit (`release --platform windows` on a Windows host or plain `release` on Windows). `--platform` is a `release`-only selection; ordinary profiles use `--with-wsl` on Windows to add Linux coverage.

### `gate` platform variants

Every `gate` variant declares a required `gpu_block` by default:

- missing GPU or missing native-host ABI fails preflight and prints a remediation hint naming `--skip-gpu`;
- `--skip-gpu` explicitly waives only the declared `gpu_block`: it prints a warning, skips that block, continues all required non-GPU checks, and records `waivers.gpu` plus skipped block names in the report/evidence;
- if nothing executable remains after the waiver, the run fails;
- a waived block is never reported as a passed GPU matrix and is not a pytest skip; required suites still report `skipped == 0`.

| Profile variant | What it runs | Evidence/artifacts |
|---|---|---|
| `gate.platforms.linux` | Shared unit/contract/integration tests, `e2e/gateway/**`, `e2e/bundle/**`, `e2e/flashhub/**`, `release/**`, `e2e/cli_commands/**` standalone CLI command-surface smoke, Go `./...` with `live`, gofmt, dev binaries, desktop `cargo test`, scheduler coverage, and the required GPU block (`scheduler` module, `e2e/scheduler/**`, real GPU matrix) | `dist/test-reports/gate-linux.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `gate.platforms.windows` | All Windows-runnable shared tests natively (unit, portable contract/parity manifests, CLI integration + offline sync, standalone CLI command surface), the shared Go package matrix including the platform-aware `internal/server` gateway/scheduler/API tests, `e2e/windows/**` native Python infer run/serve, upgrade E2E and fail-closed native lanes, Windows desktop `cargo test`, and the required Windows GPU block (`e2e/windows_gpu/**` real doctor GPU/env-key acceptance); unsupported native modules fail closed or are explicitly classified Linux-only | `dist/test-reports/gate-windows.json` (+ `.xml`), aggregate `dist/test-reports/gate.json`, gate evidence |
| `install_smoke.platforms.linux` | `scripts/build_go_assets.sh --platform linux`, Linux desktop `.deb` + host-embed packages, package inspection, mandatory native install/startup smoke, the standalone CLI install/upgrade/uninstall matrix (`e2e/cli_install`, local fake mirror release), and the clean-environment `install.sh --mirror` smoke; on an amd64 host the cross arm64 package is inspection-only | `dist/linux-package.json`, `dist/linux-package-arm64.json`, `dist/test-reports/cli-install-matrix-linux.xml`, `dist/cli-install-smoke-linux.json`, package artifacts |
| `install_smoke.platforms.windows` | Windows native setup Go tests, standalone CLI install/upgrade/uninstall matrix (`e2e/cli_install`, local fake mirror release), real desktop release build, dual Inno installers (native default + WSL), host-embed zip, metadata/checksum verification, mandatory clean-VM smoke covering clean native install, clean WSL install, WSL-over-WSL reinstall, WSL→native switch, and native→WSL switch, plus clean-VM standalone CLI install (`install.ps1 -Mirror`) smoke | `dist/windows-package.json`, `dist/windows-wsl-package.json`, `dist/test-reports/cli-install-matrix-windows.xml`, `dist/cli-install-smoke-windows.json`, `dist/windows/flashcli-desktop-setup-windows-amd64.exe`, `dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe`, `dist/windows-embed/flashserver-embed-windows-amd64.zip` |

Linux `gate` coverage includes release-only build/install checks (`tests/release`): build the full Go binary set, verify that only CLI binaries and packaged assets are staged and listed in `sha256sums.txt`, install from those assets through a local HTTP server, and prove a corrupt checksum or missing manifest entry is rejected. Formal `gate`, `install_smoke`, and `release` runs materialize the committed Git tree with `git archive` into a unique work session; ignored and untracked files never enter it, and host-side Python imports bind to that materialized `flashcli-bundle/src` instead of a prepared environment's editable checkout while bundle venvs keep their installed packages. Every build, package, smoke, and staging step reads that session's outputs. A successful session is frozen into the immutable artifact store keyed by the real Git tree OID and the exact toolchain/environment digest (Go, Rust, Python, uv, Inno Setup, WSL/dpkg, and the VM lock identity).

The full release runs the isolated WSL Linux producer before Windows. Linux `install_smoke` builds and packages the Linux Go binaries and wheel; the Windows release producer runs with `FLASHCLI_RELEASE_PLATFORM_COMPONENT=windows`, so it builds Windows targets and preserves the already-tested Linux binaries for the WSL installer payload. No producer writes into another producer's worktree or the immutable store. Publication materializes a private copy of the newest complete snapshot for the same tree and environment; a missing, stale, or hash-mismatched snapshot is rejected, never repaired by rebuilding. Successful sessions delete their worktree immediately; failed or cancelled sessions retain only a compact compressed log, and abandoned sessions are removed on the next start. Artifact GC keeps the active tree and the newest three published host tags' trees; compact manifests stay in the catalog. Full non-partial `build_release.sh --collect-only` and upload validation consume this snapshot through `release_go.sh --verify-artifacts`.

The `install_smoke` Linux amd64 native package must perform the mandatory real install smoke (`install_smoke=true`); the arm64 cross package cannot install on an amd64 host and records package inspection only. The Windows install smoke runs the installer with Inno `/LOG` and asserts intermediate `flashcli-progress step=...` trace lines before completion. A blank, stalled, or skipped progress display fails even when the install eventually succeeds; exit code, health, and payload hashes alone are not enough.

### Evidence, reports, and waivers

Each selected profile variant writes its own report:

```text
dist/test-reports/<profile>-<platform>.xml   JUnit for that platform variant
dist/test-reports/<profile>-<platform>.json  variant, commit, requirements, counts, timings, waivers
dist/test-reports/<profile>.json             aggregate across selected variants
```

A report records `platform`, `requested_platforms`, `wsl`, `gpu_block` status, and explicit `waivers` (for example `--skip-gpu` and skipped block names). Linux and Windows evidence are distinct; a Linux-only report can never satisfy a Windows gate requirement. `dist/e2e-pass.json` and upload evidence must identify the platforms covered and include the required `gate` evidence plus the `install_smoke` evidence for both platforms when publishing a full release.

### Command reuse, environment checks, and timeouts

Go owns package-level test-result reuse through its native cache. pytest owns its `.pytest_cache` state and may use `--lf` for an explicit repair run. `test.py` does not save or replay pytest or Go verdicts. Only explicitly declared command steps with `outputs` may reuse a previous result for the same tree after the output content still matches; this keeps an already-built installer available to later install-smoke scenarios without creating a general test-result cache. A changed tree invalidates those command outputs.

`--fresh` bypasses reusable command outputs and appends `-count=1` to Go tests. It does not delete uv, Go build, Cargo, WSL, VM, or downloaded-resource caches. `--list-steps` prints the plan with timeouts and expected budgets. Artifact hashes are still rechecked before publication.

Run `python scripts/test_env_check.py release` interactively when diagnosing. `test.py` automatically invokes the same fast local check once for the complete selected release scope before materialization, build, or test execution. Failure stops with the preparation command; standalone `test_env_check.py --network` performs optional live-service probes using the Windows system registry proxy plus explicit environment overrides (preserving `NO_PROXY`). `test_env_prepare.py` prepares repository-owned dependencies with uv or pip and validates the clean Hyper-V VM/checkpoints (`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`) for Windows `install_smoke`/`release`, auto-discovering and saving the unique matching VM in `dist/cache/test-harness.json` (or using `--windows-install-smoke-vm NAME`); system toolchains, drivers, WSL, VM templates, and virtualisation features themselves remain with their standard installers. Administrator work uses the independent persistent `scripts/elevated_runner.py` worker, including the read-only `hyperv-vm-status` preflight probe when non-elevated, and is reused across preparation and execution without repeated UAC prompts.

- Each step heartbeats every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20) and is killed on timeout (exit 124). Exceeding `expected_s` prints a WARN; the report and `--timings` list the slowest steps, pytest tests, and Go tests so a slow sub-step is attributable.

### No injected gate inputs

The gate must run the checked-in commands and profiles unchanged from a clean checkout. A result used for publication is valid only for the exact Git tree being released with an unmodified invocation. The final released commit must be on `origin/dev`, and its `HEAD^{tree}` must equal the evidence Git tree. Evidence from standalone checks on a review branch names that branch commit and remains valid when rebase-and-merge changes commit metadata without changing the tree (§4).

- Do **not** inject environment variables, alternate git remotes, test selectors, pre-seeded gate outputs/result state, or host-specific overrides to make a failing step pass. `PIP_INDEX_URL`, `GIT_CONFIG_*`, `PYTEST_ADDOPTS`, `FLASHCLI_TEST_STALL_S`, and a replaced `origin` URL are not part of the gate invocation. Pre-populated **immutable resource caches** (weights, toolchains, rootfs/golden VM images) are allowed host prerequisites, not injected results: they must be validated and used through disposable copies/links. Tests whose result policy is fresh still execute without native verdict reuse, and every final artifact is verified.
- Timeouts, stall detection, and progress reporting must be committed configuration in `pyproject.toml`, `tests/profiles.json`, or the runner, not a shell wrapper around the gate.
- Host prerequisites (network reachability, DNS/IPv4, package index, GPU, toolchain, admin/root) are configured outside the gate and verified by `python scripts/test_env_check.py release` (local prerequisites) and the explicit `python scripts/test_env_check.py release --network` deep probe (live endpoints/index); the automatic per-run check remains fast and local. A broken prerequisite fails the gate and is reported; it is never bypassed with an override. `--skip-gpu` is the only explicit capability waiver and is recorded as such.
- If a step hangs, the committed per-test timeout and the step timeout are the only permitted bounds. Fix the test or the host, then rerun the same command.

### Test-host isolation

Release verification is destructive and must not reconfigure the machine the user actually runs. Prefer an isolated/disposable environment for every mutating flow (see [testing_standard.md](testing_standard.md) → Disposable environments and large-resource caches):

- **Only explicitly declared Windows steps use the reusable broker.** The normal-privilege parent runs materialization, builds, tests, packaging, staging, and uploads. Only steps carrying `requires: [admin]` (the clean-VM native/WSL installer smoke steps and the clean-VM standalone CLI smoke step) are submitted to the per-workspace elevation broker; the read-only clean-VM capability probe in `test_env_check.py`/`test_env_prepare.py` may also submit the fixed `hyperv-vm-status` workflow when non-elevated, reusing the same broker. Already-administrator processes run directly with zero UAC and never start or contact the broker; a normal human-started session starts it with one UAC and reuses that token for failures, retries, and later administrator workflows. Stop it with `python scripts/elevated_runner.py --stop` or the default 480-minute idle expiry. The broker uses an ACL-protected state directory and authenticated loopback JSON protocol, accepts only registered workflows/scripts and bounded parameters, serializes shared VM resources, and kills the complete child job on timeout or cancel. Children inherit `FLASHCLI_ADMIN_SESSION`; any nested elevation request fails. `gate`, `dev`, `pr`, `heavy`, and WSL/Linux root flows never contact the broker. A disposable WSL root shell and a clean-VM guest administrator are separate privilege layers from the host broker.

- **Reuse prepared environments and cache expensive setup.** Model weights, prepared bundles/model caches, torch/CUDA/Python wheels, uv/pip and Go/Rust caches, clean rootfs tarballs, prepared WSL distro templates, golden VHDX/VM images, and installer toolchains should be prepared once and reused; do not redownload/rebuild them per test, per flow, or on every rerun. Store them under `dist/` (for example `dist/cache/...`) or configured cache roots such as `D:\WSL` (`FLASHCLI_TEST_WSL_ROOT`), keyed by revision/ABI/toolchain/checksum and invalidated only when inputs change. Release sessions default to `<checkout>/dist/release-cache` and test temp/Go/uv caches default under `<checkout>/dist/cache/` so work stays off the Windows system drive when the checkout is on another drive; `FLASHCLI_RELEASE_CACHE` and `FLASHCLI_TEST_TMP` override those paths. Disposable environments seed from them via link/junction, bind, hardlink/reflink, overlay, or golden-image copy, and reset only the cheap per-run layer. Cache entries are immutable inputs: tests that mutate weights or caches (missing-weight pull, resync, unload, app install/repair) must operate on a copy inside the disposable environment. Cleanup must be link-safe, remove per-run state/overlays, and never delete the canonical cache or reusable base environment. Go and pytest use their native result mechanisms; packaging and tests that must observe live system state run against the current artifacts. `--fresh` bypasses explicit command outputs and Go's native test-result cache without deleting expensive resource caches.

- On Windows, Linux coverage uses one shared dedicated WSL environment prepared explicitly by `python scripts/test_env_prepare.py ... --with-wsl`. All profiles use that same environment through `scripts/test.py`; normal success or failure does not terminate or unregister it. `scripts/test_env_check.py ... --with-wsl` checks the same environment. Only `test_env_prepare.py --with-wsl --clean` removes it; `--recreate` or the targeted `--recreate-wsl KIND` explicitly rebuilds it. Environment defects are fixed by iterating preparation and checking rather than by test cleanup; missing non-repository prerequisites are fixed with their standard installers rather than by rebuilding the distro.
- **Linux package builds and install smoke use the shared dedicated Ubuntu 22.04 environment.** `test_env_prepare.py --with-wsl` prepares it and `test_env_check.py --with-wsl` verifies `VERSION_ID=22.04`. All package profiles reuse it until explicit cleanup. Never use a daily-use distro, the host runtime distro, or the 24.04 environment for 22.04 packages. The runner does not clean the shared environment after the run; run (or restore the VM snapshot). Running package install smoke on a Linux host directly is allowed only on a dedicated disposable test host/snapshot (mark it with `FLASHCLI_DISPOSABLE_HOST=1`); any `FLASHCLI_ALLOW_HOST_WSL=1` override is explicit, audited as a non-clean-evidence waiver, and cannot be used as release evidence.
- The Windows `-InstallSmoke` runs the real installer and must use a disposable Windows host/VM for release evidence; the reproducible clean Hyper-V harness in `tests/release/windows-vm/` is the preferred path. On a development host the test script sets `FLASHCLI_SETUP_DISTRO=flashserver_test_win_ubuntu24` (override `FLASHCLI_TEST_WSL_INSTALLER_DISTRO`) so setup imports/uses a separate disposable distro under `D:\WSL` instead of the host runtime, and it refuses a host with `flashcli-desktop`/`flashcli-server` installed or a listener on port 8790; `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1` is an explicit override. The installer still writes client state under `%LOCALAPPDATA%\flashcli-desktop`, creates/removes logon tasks, and unregisters its test distro; cleanup must remove the run's install dir, logs, temp state, and test distro on success/failure/timeout, and verify no logon task, service, listener, or WSL distro remains. A cleanup failure that leaves host-visible state fails the flow and is not valid evidence.
- Ordinary Windows profiles run their native Windows variants by default; WSL is created only for an explicit `--with-wsl` run or the Linux half of `release`. Every profile except Linux-only `flashrt` has a native Windows variant (including `desktop` Windows UI Automation, `gate`, `install_smoke`, `release`, and `bench`); `--list`/`--list-steps` never create a distro.
- The `desktop` profile drives a live daemon through UI Automation and mutates that daemon's cache/apps during preload/unload/app flows, and can delete/repair weight files. By default `tests/e2e/desktop/run_desktop_acceptance.py` auto-provisions the disposable `windows-wsl` daemon (per-run overlay home on a read-only prepared base in a disposable test WSL distro, current Linux binaries, fresh port, host loopback proxy only when WSL cannot reach FlashHub, cleanup and distro termination on all exits; stale runs are cleaned first), so no manual daemon startup is required. Explicit `FLASHCLI_DESKTOP_API_URL` mode must point at a disposable daemon with a disposable cache copy, never at the host installation or host runtime distro; preflight must verify the target is disposable, and scripts must pass the daemon distro/home explicitly instead of hardcoding `flashserver_ubuntu`. Client state uses a temp `LOCALAPPDATA` and is removed even on failure/timeout; the disposable daemon's temp home/logs are removed too. A debug keep-open switch is not used for release evidence.
- **Shared test environments persist.** A release or profile run does not terminate, unregister, or reset the shared dedicated WSL environment or its venv. Only explicit `test_env_prepare.py ... --clean` removes them. Test-owned temporary daemons and short-lived process trees still stop normally so a command does not hang, but this does not clean the shared environment.
- `test_env_check.py` performs the same prepared-environment selection and refusal check. It is read-only and neither creates nor cleans the shared environment; the only elevated action it may request is the fixed read-only `hyperv-vm-status` probe for the Windows clean-VM requirement.

`gate` and `install_smoke` can be run independently; a package/install step does not run the correctness gate unless you run `gate` or `release`. If the gate already passed on the same tree, packaging steps reuse their own recorded success, so a failed package can be retried without rebuilding the others. An author may optionally run them on an ordinary unmerged PR branch when that risk warrants it; ordinary PRs do not have to run or pass them. Such a run writes evidence for the branch commit and can be reused only when the final selected `origin/dev` commit has the same Git tree and publication checks pass.

The GPU block loads public bundles, so the host must provide the glibc/libstdc++ versions they require (for example Ubuntu 24.04 or an NVIDIA PyTorch container). Building the Ubuntu 22.04 packages is unaffected, but the GPU matrix can fail on 22.04 with `GLIBCXX`/`GLIBC` errors. If the host lacks a GPU or the compatible ABI, `gate` fails preflight until you use a supported host or pass the explicit `--skip-gpu` waiver.

**Why are host packages still built on the 22.04 baseline?** glibc compatibility is backward-only: a binary built on 22.04 (glibc 2.35) runs on 22.04, 24.04, and newer, while a binary built on 24.04 requires glibc 2.39 and will not start on 22.04. The model runtime bundles are separate artifacts with their own ABI gate (many need the 24.04 libstdc++/glibc), but that does not force the host CLI/daemon/desktop packages onto a newer baseline. Building the host on 22.04 therefore maximizes compatibility at no cost to 24.04 users. Moving the package baseline to 24.04 is a support-policy change: it must update `build_linux_package.sh` dependencies (the cross-UI `libc6 >= 2.35`), package inspection, the release host, `scripts/test.py install_smoke`, this standard, and the release notes; docs alone are not sufficient.

`scripts/release_go.sh --upload` refuses to publish unless the evidence matches the exact HEAD, covers all required platforms, is strict, reports `skipped=0`, and matches the platform install smoke records. A Linux-only/partial run or an explicit `--skip-gpu` waiver is recorded as such and cannot be presented as full GPU/all-platform evidence. `FLASHCLI_SKIP_E2E_GATE=1` exists only for pipeline tests; never use it for a real release.

## 4. Release review and release sequence

This is one ordered release-time process. **Steps 1–8** review and verify the selected candidate on `origin/dev`; they do not impose release work on unrelated PRs. If a release-specific version bump or fix PR is still required, merge it normally and select the new final tip before continuing. **Steps 9–16** then run on that frozen `dev` commit and on `main`. Complete a step's exit criteria before advancing; on failure use that step's failure rule.

### Evidence is bound to the verified Git tree

`dist/e2e-pass.json` records both the tested commit and `HEAD^{tree}`. Commit SHA preserves provenance; Git tree OID is the source identity used to reuse tests and artifacts. The acceptance rules use that content:

- `scripts/release_go.sh --upload` validates that the marker has a complete Git tree identity and that the publish HEAD's `HEAD^{tree}` equals it. The marker's platform, strict/skip/waiver and cleanup conditions must also pass. Supplied package artifacts must match their evidence hashes and smoke records.
- `python scripts/test.py release` refuses to start unless HEAD is reachable from `origin/dev`. Final-commit verification rewrites the marker with the final commit while retaining valid platform results for the same tree. It validates `gate` and `install_smoke` evidence independently for each platform and skips only components with complete clean tree/environment-bound evidence; `--fresh` or incomplete/mismatched evidence executes them again.
- rebase-and-merge normally changes commit SHA while preserving `HEAD^{tree}`. Evidence from the normalized review commit remains usable for the final dev commit when the tree is identical and publication validation passes.
- Phase reuse uses the clean Git tree. Dirty worktrees use a content-based development fingerprint and cannot produce formal release evidence. Any tracked content, path, mode, symlink or submodule change changes the Git tree and forces full verification.
- Evidence without `git_tree`, or with a different tree from the release HEAD, is invalid and must be regenerated.

This flow avoids repeating the same full verification solely because a rebase changed commit metadata. It does not skip PR provenance checks, and a release-blocking tracked change after merge still requires a reviewed fix PR.

### 4.1 Preconditions

- Baseline is the previous published tag `vPREV`; the candidate is the final selected `origin/dev` tip after the release decision.
- Ordinary PRs already merged since `vPREV` used the development standard and do not need retroactive release runs. Any version bump (§2), review fix, or test/doc correction still needed for this release merges through normal PR review before the candidate is selected.
- Required host/tool prerequisites are in §3 (Windows host with WSL, administrator capability with Hyper-V clean-VM access, disposable Ubuntu 22.04 package environment, GPU plus compatible native ABI, network/GitHub/Gitee access). Never inject gate inputs (§3).
- Review report `dist/release-review-<version>.md` and release notes `dist/release-notes.md` are untracked and never committed.
- Once the candidate is selected, `dev` is frozen until publication completes or the release is explicitly abandoned.

### 4.2 Release-time candidate review

#### Step 1 — Select the release candidate and define scope
- **Action:** `git fetch origin`, inspect the final `origin/dev` tip, and select it as the release candidate. If this release still needs a version bump (§2), release-blocking fix, or missing tests/docs, merge those changes through normal reviewed PR(s), then fetch and select the new tip. Record the scope with `git log --oneline vPREV..CANDIDATE` and `git diff --stat vPREV...CANDIDATE`.
- **Exit criteria:** candidate is the latest selected `origin/dev` tip; clean tree; scope covers every change since `vPREV`; no unmerged release-required change remains. Ordinary PRs in that range are not required to have run the release profile.
- **If not met:** merge the missing change through normal PR review and re-select the final candidate; never push `dev` directly.
- **Human confirmation:** none yet.

#### Step 2 — Review code changes
- **Action:** inspect the full diff for correctness, failure paths, security/privacy, compatibility, architecture and contracts. Record each finding with severity and disposition.
- **Exit criteria:** every changed production behavior since `vPREV` has review evidence (normally from its ordinary merged PR); every finding is `fixed`, `not a defect`, or `deferred` with explicit reason and risk; no unresolved release blocker.
- **If not met:** merge each required fix through normal reviewed PR(s), then re-select the final `origin/dev` candidate; never defer a known release blocker or push `dev` directly.
- **Human confirmation:** reviewer completes this step; no separate approval gate yet.

#### Step 3 — Review test coverage
- **Action:** map each changed behavior to unit/contract/integration/E2E tests and the relevant platform variants. Add missing positive/negative regression tests; run focused tests while iterating. Before starting the full `gate --with-wsl`, run the affected-package fast matrix on both platforms: Windows and WSL `go test ./...` for changed packages (shared helpers: all callers), corresponding Windows/WSL pytest files, `bash -n`/PowerShell parser checks for changed scripts, and focused release-script tests for `scripts/**`/profiles changes.
- **Exit criteria:** each changed behavior has direct coverage or an explicitly accepted risk recorded in the review report; changed tests pass; required suites do not skip or waive missing environments; the affected-package Windows+WSL fast matrix passes and is recorded in the review report before the full gate starts. Tests must not rely on interactive UAC or firewall Allow dialogs, must use loopback listeners, must isolate host-global Windows state, and live network tests must have committed timeouts.
- **If not met:** fix the test, fixture, or implementation through a normal PR, then re-select the candidate; return to Step 2 if behavior changes.
- **Human confirmation:** none.

#### Step 4 — Review documentation and release notes
- **Action:** check affected authoritative specs, user docs/API/OpenAPI and matching `*.zh-CN.md` mirrors. Draft untracked `dist/release-notes.md` per §5 and verify every claim against the diff or a run.
- **Exit criteria:** docs match behavior; mirrors are in sync; version references and links are valid; release notes are English-only and follow §5; no stale contradictions.
- **If not met:** merge documentation fixes through a normal PR; keep notes and the release review report untracked.
- **Human confirmation:** none.

#### Step 5 — Write the release review report
- **Action:** create untracked `dist/release-review-<version>.md` containing the `vPREV` and candidate commit, scope, findings and dispositions, test/coverage evidence, docs/notes status, candidate-check results, and go/no-go.
- **Exit criteria:** report is complete; every claim is traceable to the diff or a run; go/no-go is `go`; no local artifact paths or hashes are pasted as if they were published metadata.
- **If not met:** `no-go` blocks this release (not ordinary PR merges); merge required fixes through normal PR review or explicitly resolve each open finding, then update the report.
- **Human confirmation:** none.

#### Step 6 — Verify commit history before freezing the candidate
- **Action:** inspect commits since `vPREV` and their PRs. Each ordinary PR normalizes its own unmerged branch before merge (one logical reason per commit; fold self-corrections and repeated same-class fixes into the original commit). At release time, do not rewrite already-merged `origin/dev` or `main`; if a release-specific PR is still unmerged, normalize that PR before merging it. Keep any version bump as its own logical commit.
- **Exit criteria:** merged PR review history is retained; the final candidate has no release-specific unmerged `WIP`/`fixup`/review-fix chain; any remaining rewrite was done only on that PR's own unmerged branch with `--force-with-lease` and never on `dev` or `main`.
- **If not met:** merge a normal cleanup PR if policy requires it, then re-select the final candidate. Never rewrite published `dev` history during a release.
- **Human confirmation:** use the completed PR reviews; only a changed unmerged release-prep PR needs re-review.

#### Step 7 — Run candidate checks on the normalized branch head
- **Action:** with a clean tree, record `git rev-parse HEAD` on the frozen `origin/dev` candidate, then run the standalone profiles:

  ```bash
  python scripts/test.py gate --with-wsl
  python scripts/test.py install_smoke --with-wsl
  ```

Run them on the Windows host with WSL per §3 (Linux package smoke uses disposable Ubuntu 22.04). Only the Windows installer and standalone CLI smoke steps declare `admin`; all other phases stay in the normal user token. If the caller is already elevated those steps run directly and make zero UAC calls. Otherwise the first administrator step starts the per-workspace broker with one human-approved UAC; failures, retries, fixes, and later administrator steps reuse that broker until `python scripts/elevated_runner.py --stop` or the default 480-minute idle expiry. `gate` and ordinary profiles never contact the broker. These standalone profiles are legal on an unmerged branch; they materialize the same Git tree, freeze a complete artifact snapshot, and write tree-bound evidence for that branch commit.
- **Exit criteria:** both profiles pass with strict, zero-skip checks and no non-clean waiver; the restored immutable snapshot contains `dist/e2e-pass.json` naming the same commit and Git tree as branch HEAD; `build_release.sh --collect-only` resolves that snapshot and `--verify-artifacts` confirms every tested CLI/package hash; the review report records that SHA, tree, artifact set ID and environment digest. Evidence is reusable after rebase only when the final commit's Git tree and the exact toolchain/environment are unchanged, and publication validation passes.
- **If not met:** retry a transient failure on an unchanged tree with the same command and without `--fresh`. For a tracked defect, stop the release, fix it through a normal reviewed PR with tests/docs, let `dev` advance to that reviewed tip, re-select the candidate, and rerun the affected verification. A tracked-content change changes `HEAD^{tree}` and invalidates affected phases; a metadata-only rewrite that preserves the tree may resume complete phases. Use `--fresh` only under §3.
- **Human confirmation:** none.

#### Step 8 — Freeze the verified candidate
- **Action:** update the review report with the exact candidate SHA, tree, artifact snapshot/environment identity, and results. If the candidate is already the reviewed `origin/dev` tip, freeze it directly; do not create an extra release PR. If a release-prep PR still remains unmerged, merge it through its normal reviewed rebase-and-merge first, then fetch and verify the resulting tip.
- **Exit criteria:** candidate is `origin/dev`; its PR review provenance is complete; candidate checks are green for that tip; working tree is clean; no extra release-only PR was required when no release-specific code change remained.
- **If not met:** fix through normal PR review and re-select; never bypass `dev` protection or push `dev` directly.
- **Human confirmation:** existing PR reviews cover code changes; publication approval remains a separate Step 13.

### 4.3 Release from the frozen dev candidate to main

#### Step 9 — Start from the final dev tip and freeze dev
- **Action:** fetch and verify `HEAD` is the selected release candidate on `origin/dev`; record its exact SHA. Keep `dev` frozen until publication or explicit abandonment.
- **Exit criteria:** clean tree, `HEAD == origin/dev`, all included changes have merged PR provenance, final SHA recorded in the review report.
- **If not met:** a transient or late check failure on an unchanged tree is retried with the same command (Step 11), not "fixed". Only a release-blocking tracked defect is an exception: stop, batch the fix into one reviewed PR to `dev` (with clean logical commits as in Step 6), update the review report, and restart at Step 11 on the new `dev` tip. Record why candidate checks missed it. Do not open a PR per red run.
- **Human confirmation:** none; code-change PR reviews are already complete.

#### Step 10 — Check live FlashHub/PyPI contracts
- **Action:** on the final `dev` commit run `python scripts/test.py flashhub` (`python scripts/test.py flashhub` is equivalent).
- **Exit criteria:** exit code 0; live contract checks pass.
- **If not met:** do not bypass the network. If a tracked fix is needed, use the Step 9 exception and restart at Step 11 on the new tip.
- **Human confirmation:** none.

#### Step 11 — Run release verification on the exact dev commit
- **Action:** on the exact `dev` commit run `python scripts/test.py release` (Windows host with WSL, all platforms). The runner materializes the committed tree, runs the WSL Linux producer first, then the Windows producer from the same immutable inputs. Only the explicitly declared Windows smoke steps use the one-UAC broker; orchestration, builds, tests, packaging, staging, and uploads stay non-elevated. Execute the checked-in command unchanged: no injected environment variables, alternate remotes, test selectors, pre-seeded outputs/state or host overrides. Default to no `--fresh`: phases resume by Git tree, exact toolchain/environment identity, and output content hashes; `--fresh` is only for the §3 conditions.
- **Exit criteria:** the restored immutable snapshot's `dist/e2e-pass.json` names this `origin/dev` commit and records its `git_tree`, `heavy=true`, `network=true`, `strict=true`, `skipped=0`, strict zero-skip `linux` + `windows` gate entries, no non-clean waiver and `gpu_waived=false`; required GPU blocks pass; both platforms' install-smoke evidence is clean and **every final artifact hash matches the tested artifact**. `build_release.sh --collect-only` resolves the same artifact set ID and `release_go.sh --verify-artifacts` succeeds. When rebase-and-merge preserves the Git tree and environment, matching full phases resume from that snapshot and evidence is finalized for the new commit; any tree or toolchain change reruns invalidated work.
- **If not met:** if the merged commit has a different Git tree from the verified candidate, all invalidated phases rerun; if only commit metadata changed, the same tree-keyed results remain valid. A transient/late failure on the unchanged tree is retried with the same command. A needed tracked change uses the Step 9 exception. Never tag or publish while red; never hand-edit evidence.
- **Human confirmation:** none.

#### Step 12 — Prepare release notes and local staging
- **Action:** write untracked `dist/release-notes.md` per §5. On the machine holding the verified artifact cache run `bash scripts/build_release.sh --collect-only`, producing `dist/release/v<version>/` from a private materialization of the immutable snapshot. The command runs `release_go.sh --verify-artifacts` and fails if any final binary/package hash differs from its tested evidence. On Windows run the publishing scripts from Git for Windows Bash with the prepared Python environment on `PATH` or set `PYTHON_BIN`; `release_go.sh` rejects unusable Python aliases instead of silently selecting them.
- **Exit criteria:** notes follow §5 against `vPREV`; staging contains `release.json` naming the exact final commit, `sha256sums.txt`, `evidence/`, CLI binaries, the `flashcli_bundle-*.whl` wheel, Linux `.deb`/embed packages, both Windows installers and the Windows embed zip; checksums match; final-artifact hash validation passes; no hand-edited metadata. If a final artifact was overwritten after its smoke, rerun the owning clean-VM/package check against the final artifact and regenerate staging; never hand-edit evidence.
- **If not met:** if Step 11 ran `release`, the immutable snapshot already contains packages and evidence for this tree—do not rebuild or rerun identical passed steps. Evidence for another Git tree or toolchain digest is not a substitute. If an artifact is missing or was built with another environment, run the owning profile for the new identity; rebuilding requires rerunning its matching smoke variant. Staging before the `main` fast-forward is valid because the tree does not change. If the pinned m314dl version/assets changed, mirror first with `GITEE_TOKEN=... bash scripts/mirror_m314dl.sh --upload` (tag `tools-m314dl-v<version>`).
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
- **Exit criteria:** script exits 0; annotated tag `v<version>` (same tag object) points at the approved commit on GitHub and Gitee; GitHub and Gitee both have the same notes body/title and the complete asset set; every remote asset is verified by name, size, and actual SHA-256; releases are non-draft and non-prerelease. Publication is idempotent: an existing release is reconciled by uploading only missing assets after verifying existing assets/notes/tag state, conflicts are rejected without overwriting, while idempotent reads/downloads retry with bounded HTTP backoff and a failed mutating request reconciles by rerunning publication instead of blind re-POST.
- **Gitee retention:** before creating or extending the current Gitee release, `release_go.sh` reads the GitHub release asset manifest and verifies every Gitee host version's names, sizes, checksum manifest, and actual attachment hashes (cached by immutable attachment identity). The current version and newest two complete historical versions are protected; incomplete historical versions are always removed outside the protected window and never enter it. `tools-*` mirrors count toward quota and are never deleted. With sufficient capacity, additional complete historical versions remain; otherwise delete the oldest complete versions outside the protected window, deleting their Gitee Release and tag together, until the current version fits. If the protected set plus current assets and tools exceed the configured quota (default 1 GiB, 32 MiB reserve), the command fails before any protected deletion or upload. Tag removal uses Git refs when the host API lacks a tag-delete operation; retry skips same-name/same-size attachments only after actual hash verification, rejects any conflict without overwriting, is idempotent, and removes orphan host tags outside the protected window. Checksum or attachment verification failures fail closed: a transient download/API error aborts retention without deleting any release, and duplicate attachment names are rejected.
- **If not met:** `--no-build` resolves and materializes the approved immutable snapshot instead of rebuilding `dist/go` or packages. The script validates complete tree-bound evidence and clean `main == origin/main`; on validation failure stop; if one host fails, fix the cause and retry idempotently. Retrying after a partial host failure verifies existing remote assets and notes (normalizing provider digest prefixes such as `sha256:`), uploads only missing assets after hash verification, rejects conflicts without overwriting, and finishes retention/orphan-tag cleanup through live state. Both GitHub (`gh` or `GITHUB_TOKEN`/`GH_TOKEN`) and Gitee (`GITEE_TOKEN`) credentials are mandatory for a formal upload; missing credentials or any host failure return non-zero. `--allow-single-host` exists only as an explicit debugging override. Do not hand-edit published assets/evidence or rebuild uploaded installers; changes to approved state require re-confirmation. `FLASHCLI_RELEASE_TARGET` is only for a different release branch; `--allow-non-target` is for tests only.
- **Human confirmation:** uses Step 13 approval; re-confirm if released state changes.

#### Step 16 — Verify the published release
- **Action:** in a clean isolated environment run `bash scripts/verify_release.sh --version X` (add `--mirror` for Gitee). Check asset names/SHA256 and both hosts; complete §8.
- **Exit criteria:** verification passes; both hosts contain `flashcli-linux-{amd64,arm64}`, `flashcli-windows-amd64.exe`, the `flashcli_bundle-*.whl` wheel, the Linux `.deb`/embed packages, both native + WSL Windows installers and the Windows embed zip; stable links resolve; no leftover state.
- **If not met:** if a bad release was published, fix forward with a new version/tag; never rewrite/delete published history. Clean disposable state and start the next development cycle from updated `dev`.
- **Human confirmation:** none; report the result.

## 5. Release notes standard

Concise; **Features** and **Fixes** only. Same text on GitHub and Gitee. Write against the previous published release, not against the commit list.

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
- Keep the notes in an **untracked file** (for example `dist/release-notes.md`) and pass that file to `release_go.sh --notes-file`; never add or update a `release-notes/` file in the tree.
- Keep each paragraph/bullet on one line; do not hard-wrap, so GitHub/Gitee use the full page width.
- A **Feature** is a capability absent from `vPREV`; a **Fix** is behavior that was broken in `vPREV`.
- Drop internal churn, refactors with no visible effect, and test/doc-only work.
- Verify each claim against the diff or a real run.
- Author release notes and release reports as UTF-8 Markdown with no mojibake, no C0 control characters other than newline/tab, and no `U+FFFD` replacement characters. When authoring through a shell or API, write a UTF-8 file and serialize it (for example as JSON); never interpolate Markdown through a double-quoted PowerShell here-string, where backtick escapes drop characters and inject control characters.
- Keep notes and reports relevant and intelligible: no unrelated trivia, unexplained internal shorthand, opaque filler, or untracked local artifact paths/hashes. State that a build or check was performed locally unless the artifact is an official release asset.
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

- Packages bundle `flashserver`, `flashserver-setup`, and `flashserver-agent`; they do **not** contain a `flashcli` CLI (model children use `flashserver modelserve`). Runtime binaries are not published standalone.
- Linux arm64 publishes the desktop `.deb` and embed package; the UI is cross-built from the amd64 baseline with the aarch64 Rust target.
- `scripts/build_go.sh` builds the full Go binary set for packaging plus the standalone Windows CLI; it is not a test build. Only CLI binaries (`flashcli-linux-<arch>` and `flashcli-windows-amd64.exe`) and the `flashcli_bundle-<version>-py3-none-any.whl` wheel are published standalone.
- Published asset names are **stable and unversioned** except the wheel, whose version is the `flashcli-bundle` package version. The tag carries the host version. Do not add `-v<version>` to Go asset names.
- The Linux assets are reproducible (`-buildvcs=false`). The Inno Setup installer is **not** byte-reproducible: build it once, upload it, and do not rebuild it after upload.
- Share stable links:

  ```text
  https://github.com/aodianyun/flashcli/releases/latest/download/<name>
  https://gitee.com/aodiansoft/flashcli/releases/download/latest/<name>
  ```

## 7. Failure and abort rules

| Situation | Action |
|---|---|
| An ordinary PR's development check is red or review requests a fix | Fix the root cause on that PR with focused tests/docs; release verification is not required for ordinary PR merge. If a release candidate was already frozen, stop that release and re-select after the fix merges. |
| A release-time `gate`/`install_smoke` check fails on the frozen candidate | Fix the tracked defect through a normal reviewed PR, re-select the new `origin/dev` tip, and rerun affected checks; do not rewrite merged `dev`. |
| An unmerged PR contains repeated self-corrections for one root cause | Fold them into the original logical commit on that PR's branch with `--force-with-lease`; never rewrite `dev` or `main`. |
| Release-commit verification is red | Stop. Retry an unchanged-commit transient failure with the same command; a tracked fix needs the Step 9 release-blocking exception. Do not tag or publish. |
| A selected candidate changed after a normal PR merged by rebase-and-merge | Re-select the new `origin/dev` tip. If `HEAD^{tree}` and toolchain/environment identities match, complete phases resume and evidence is finalized for the new commit; any tree change reruns invalidated work. Never hand-edit the marker. |
| The final released SHA is the same SHA whose evidence already exists | That evidence names the released commit and may be used when publication validation passes; there is no separate candidate-identity rejection. Phase reuse still follows the fingerprint for that SHA. |
| A late release-commit failure occurs on an unchanged commit | Rerun the same command without `--fresh`; matching passed phases resume by fingerprint. |
| A test/tooling issue is found after the release candidate is selected | Stop the release; fix through a normal reviewed PR, update the report, re-select the new `dev` tip, and rerun affected verification. |
| HEAD is not on `origin/dev` | Merge the change through a PR first; never bypass `dev` protection to release an unpublished commit. |
| `release` on Linux reports all platforms are required | Use `python scripts/test.py release --platform linux` for an explicit partial Linux run, or run the full all-platform release on Windows with WSL; do not fake Windows evidence. |
| GPU capability is missing | Use a GPU host with a compatible native ABI, or pass `--skip-gpu` as an explicit recorded waiver for the declared `gpu_block`; a waiver is not a passed GPU matrix. |
| `profile has no <os> variant` | Run on the matching OS, or on Windows pass `--with-wsl` to explicitly run the Linux variant; this never counts as native Windows evidence. |
| `dist/e2e-pass.json` is missing/stale or lacks a platform | Rerun the required gate on the exact HEAD for every missing platform. |
| `main` is dirty or ahead/behind `origin/main` | Resolve, re-verify, and rerun the gate if HEAD changed. |
| Cleanup leaves host state, services, tasks, or a test distro behind | Fix cleanup/remove the stale environment, rerun `--fresh` in a clean disposable environment; the previous result is not valid evidence. |
| GitHub or Gitee upload fails, or one host lacks credentials | A formal upload requires both credentials and returns non-zero when either is absent. `--allow-single-host` is debug-only and cannot be used as release evidence. Rerun after fixing the cause and verify both hosts; do not hand-edit published assets. |
| Windows installer or Linux package was already uploaded | Do not rebuild it; rebuild only before upload. |
| A bad release was published | Fix forward with a new version/tag; never rewrite or delete published history. |

## 8. Post-release checklist

- [ ] The release review report is complete per §4.2, all findings are fixed or explicitly deferred with risk, and candidate `gate`/`install_smoke` passed on the selected final `origin/dev` tip.
- [ ] Ordinary PRs did not have to run release verification; the final `origin/dev` candidate was selected after the release decision and `dev` was not modified between that selection and publication (any documented exception followed §4.3).
- [ ] The evidence used for publication names the final released commit and its exact `HEAD^{tree}`, and passes `release_go.sh` validation. Rebase metadata changes reused results only when the Git tree was identical; any tree change invalidated them.
- [ ] Final-`dev` verification ran without injected inputs or routine `--fresh`; it reused tree-keyed phases only where toolchain/environment identity also matched and finalized evidence for the released commit.
- [ ] The final released commit series satisfies Step 6: one commit per independent reason/root cause, with no WIP/fixup/review-fix or repeated same-problem/same-class self-correction commits.
- [ ] All-platform `gate` passed for the released commit on both Linux and Windows with `strict=true` and `skipped=0`; any `--skip-gpu` waiver is explicit and recorded, not reported as GPU evidence.
- [ ] Final artifact hashes match CLI smoke/package evidence for the released tree (`build_release.sh --collect-only`/`--verify-artifacts` resolved the immutable snapshot and passed); the Linux WSL producer ran before the Windows producer and no build overwrote another producer's tested binaries.
- [ ] Each formal run used a clean Git-archive materialization in a unique workspace. Success left no worktree, failure/cancel retained only a compressed log, abandoned sessions were cleaned, and GC kept the active tree plus the newest three published host trees.
- [ ] Only declared Windows admin steps used the one-UAC broker. Already-admin runs made zero UAC calls and never started/contacted it; ordinary builds, tests, packaging, staging and uploads stayed non-elevated; nested elevation failed; VM checkpoint cleanup and kill-on-close job cleanup passed.
- [ ] Release-script upload/tag tests used an isolated temporary git repository and left the real repository refs/tags unchanged.
- [ ] Tag `v<version>` exists at the release commit and is pushed.
- [ ] GitHub retains all published history and the current release has the complete asset set. Gitee has the complete current release plus the two newest complete historical FlashCLI host releases; any additional Gitee versions that remain are also complete. Tool-mirror releases remain intact.
- [ ] Both mandatory hosts were published: GitHub (`gh` or token) and `GITEE_TOKEN` were configured, the upload exited non-zero on any missing credential/host failure, and both release pages were checked.
- [ ] Linux packages were built by the `install_smoke` Linux variant on the released commit on Ubuntu 22.04; `dist/linux-package.json` and `dist/linux-package-arm64.json` match their SHA256 and record `install_smoke` where required.
- [ ] Windows installers (native and WSL) were built by the `install_smoke` Windows variant on the released commit; `dist/windows-package.json` and `dist/windows-wsl-package.json` match their SHA256 and record `install_smoke` with clean-VM checkpoints.
- [ ] The `install_smoke` standalone CLI steps passed on the released commit: `dist/test-reports/cli-install-matrix-linux.xml` and `dist/test-reports/cli-install-matrix-windows.xml` passed, and `dist/cli-install-smoke-linux.json` and `dist/cli-install-smoke-windows.json` have `ok=true` and record install, PATH version, uninstall-keeps-data, purge-removes-data, and `modelserve` checks with cleanup.
- [ ] Release verification used the shared prepared environments. Transient test processes/listeners stopped normally; the persistent WSL environment was changed only through explicit prepare/clean operations.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts, including the UTF-8 and relevance rules.
- [ ] Local staging was generated by `build_release.sh --collect-only` (or the equivalent `release_go.sh` staging invocation) without hand-edited metadata or evidence.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
