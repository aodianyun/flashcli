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

## 3. Gate and evidence

```bash
bash scripts/test.sh release
# equivalent compatibility wrapper:
bash scripts/verify_e2e.sh --heavy --network
```

Before any target runs, the runner fetches `origin/dev` and requires HEAD to be an
ancestor of it. Gate evidence is therefore only produced for a commit that is
already merged into `dev`; an unmerged local tip must go through a PR first.
`--list` and `--list-steps` skip this check because they do not execute anything.

`release` is one profile with four targets. Plain `release` runs the **full host
gate plus every host-applicable package target**: on Linux amd64 that is `gate` +
`linux` + `linux-arm64`; on Linux arm64 it is `gate` + `linux` (the native target
already builds arm64, so the cross `linux-arm64` target is omitted). On Windows
it runs the Linux targets (`gate` + `linux` + `linux-arm64` on an amd64 host)
inside WSL, then the native `windows` package. A Windows release host therefore
needs a working WSL distribution
(`FLASHCLI_WSL_DISTRO` is optional: the runner creates/reuses the disposable
`flashserver_test_ubuntu24` distro under `D:\WSL`; the delegated run uses root by
default via `FLASHCLI_WSL_USER` because the native package install smoke requires
it). Linux **package** builds still require the Ubuntu 22.04 baseline; use a
22.04 build host or an explicit `FLASHCLI_WSL_DISTRO` for those targets.
`--target` narrows the run to exactly the named target(s) and does not run the
gate unless `gate` is included.

| Target | What it runs | Evidence/artifacts |
|---|---|---|
| `gate` | `unit/**`, `contract/**`, `integration/**`, `e2e/gateway/**`, `e2e/bundle/**`, `e2e/flashhub/**`, `release/**`, Go `./...` with `live`, desktop `cargo test`, always `scripts/check_scheduler_coverage.py`, and (when GPU + ABI are present) `e2e/scheduler/**` plus the real GPU matrix | `dist/test-reports/release.json`, `dist/e2e-pass.json` |
| `linux` | native-arch package: `scripts/build_go.sh`, `tests/release/linux_package.sh --all --install-smoke` (desktop `.deb`, embed, package inspection, mandatory install smoke) | `dist/linux-package.json` |
| `linux-arm64` | cross arm64 package from an amd64 host: `scripts/build_go.sh`, then `tests/release/linux_package.sh --all --arch arm64 --no-install-smoke` (package inspection only) | `dist/linux-package-arm64.json` |
| `windows` | real desktop release build + desktop Inno installer + host-embed zip, metadata/checksum verification, mandatory elevated install smoke | `dist/windows-package.json` |

The Windows install smoke runs the installer with Inno `/LOG` and asserts
intermediate `flashcli-progress step=...` trace lines before completion. A
blank, stalled, or skipped progress display fails the gate even when the install
eventually succeeds; exit code, health, and payload hashes alone are not enough.

The `gate` target covers:

- unit, contract, and integration suites;
- real gateway and bundle E2E (`e2e/gateway`, `e2e/bundle`);
- live FlashHub/PyPI contracts (`e2e/flashhub`);
- release-only build/install checks (`tests/release`): build the full Go binary
  set (the packages consume it), verify that only the CLI binaries and packaged
  assets are staged in the release layout and listed in `sha256sums.txt`,
  install from those assets through a local HTTP server, and prove a corrupt
  checksum or missing manifest entry is rejected;
- writes `dist/e2e-pass.json` with the current commit, `heavy=true`,
  `network=true`, `strict=true`, `skipped=0`.

Both Linux package targets declare `scripts/build_go.sh` because
`build_linux_package.sh` consumes the prebuilt `dist/go` binaries. The runner
deduplicates identical commands, so a run that selects both targets builds the
Go assets once. Desktop `cargo test` belongs to `gate`, not to the package
target: it runs once before arch-specific package builds. The amd64 package
runs the mandatory native install smoke; the arm64 cross package cannot install
on an amd64 host and records package inspection only.

### Resumable steps, preflight, and timeouts

Every target is an explicit ordered list of steps. Each step declares a hard
`timeout_s`, an `expected_s` review budget, and the `outputs` (evidence,
packages, binaries) that prove it ran. The runner records successful steps in
`dist/test-state/release.json` keyed by a fingerprint of the commit, the exact
working-tree state, the resolved command, relevant `FLASHCLI_*` environment, the
host platform, and the declared outputs.

- Rerunning the same tree skips a successful step only when its fingerprint
  matches and its outputs exist. A failed, interrupted, or output-less step is
  never reused.
- A late failure (for example the Windows installer) therefore resumes at the
  failed step instead of re-running the gate and earlier packages that already
  passed on this tree. Any code change changes the tree fingerprint, so recorded
  steps rerun (conservative).
- `--fresh` executes every step again (use it after changing a global toolchain
  or cache, or when a step's behavior changed); `--list-steps` prints the plan
  with timeouts and expected budgets; `--resume` enables the same behavior for
  non-release profiles.
- Resumption never bypasses evidence validation: packaging scripts re-hash and
  re-inspect their artifacts, and `release_go.sh --upload` still verifies the
  evidence against the supplied files and `install_smoke`.
- Run `release --check-env` (or plain `release`, which preflights first) before a
  long run. It probes Go >= 1.24, Python/PyPI index reachability, FlashHub, GPU,
  cargo/dpkg/Inno Setup, root/admin, and the dev binaries (when the run will
  not build them) with per-probe timing.
  On Windows the Linux targets are preflighted inside WSL before the real WSL
  run. A slow probe prints a warning with the mirror/profile to fix.
- Each step heartbeats every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20) and
  is killed on timeout (exit 124). Exceeding `expected_s` prints a WARN; the
  release report and `--timings` list the slowest steps, pytest tests, and Go
  tests so a slow sub-step is attributable.

### No injected gate inputs

The gate must run the checked-in commands and profiles unchanged from a clean
checkout. A release result is valid only for the exact commit on `origin/dev`
and an unmodified invocation.

- Do **not** inject environment variables, alternate git remotes, test
  selectors, pre-seeded caches/state, or host-specific overrides to make a
  failing step pass. `PIP_INDEX_URL`, `GIT_CONFIG_*`, `PYTEST_ADDOPTS`,
  `FLASHCLI_TEST_STALL_S`, and a replaced `origin` URL are not part of the gate
  invocation.
- Timeouts, stall detection, and progress reporting must be committed
  configuration in `pyproject.toml`, `tests/profiles.json`, or the runner, not a
  shell wrapper around the gate.
- Host prerequisites (network reachability, DNS/IPv4, package index, GPU,
  toolchain, admin/root) are configured outside the gate and verified by
  `release --check-env` / preflight. A broken prerequisite fails the gate and is
  reported; it is never bypassed with an override.
- If a step hangs, the committed per-test timeout and the step timeout are the
  only permitted bounds. Fix the test or the host, then rerun the same command.

### Test-host isolation

Release verification is destructive and must not reconfigure the machine the
user actually runs:

- Linux targets run in a WSL distro selected by `FLASHCLI_WSL_DISTRO`. On
  Windows, when that is unset, the runner creates and reuses a dedicated
  `flashserver_test_ubuntu24` distro and keeps its disk (plus cache/export
  images) under `D:\WSL` (override with `FLASHCLI_TEST_WSL_ROOT`). The default
  source is the prepared `Ubuntu-24.04` template (`FLASHCLI_TEST_WSL_SOURCE=auto`
  clones it once; the export image is removed after import unless
  `FLASHCLI_TEST_WSL_KEEP_IMAGE=1`). This preserves the installed Go/Rust/Python
  toolchain; the clone's `/home` and common root secrets/caches are removed after
  import. Use `FLASHCLI_TEST_WSL_SOURCE=rootfs` for a clean Ubuntu 24.04 cloud
  rootfs (then provision the toolchain yourself), or
  `FLASHCLI_TEST_WSL_TEMPLATE` to choose a template. `FLASHCLI_TEST_WSL_CREATE=0` disables creation,
  `FLASHCLI_TEST_WSL_ROOTFS` points at a local rootfs tar,
  `FLASHCLI_TEST_WSL_DIR` overrides the distro disk, and
  `FLASHCLI_TEST_WSL_IMPORT_TIMEOUT_S` / `..._EXPORT_TIMEOUT_S` bound the
  import/export. `FLASHCLI_TEST_WSL_RESET=1` unregisters and recreates the test
  distro (for example after updating the template). The runner **refuses** to use `flashserver_ubuntu`, the distro
  owned by a host-installed flashcli-desktop; set an explicit disposable distro
  or `FLASHCLI_ALLOW_HOST_WSL=1` if that impact is intentional. The native
  package target installs system-wide `.deb`s and starts/stops `flashserver`
  inside the test distro, so never point `FLASHCLI_WSL_DISTRO` at a daily-use
  distro.
- On Windows, `flashserver_test_ubuntu24` is for the gate and development
  profiles. Linux **package** targets still need an Ubuntu 22.04 distro: run the
  gate first with the 24.04 test distro, then run packages with
  `FLASHCLI_WSL_DISTRO=<22.04-distro> python scripts/test.py release --target
  linux,linux-arm64`, or build packages on a Linux 22.04 host. Do not use the
  24.04 distro for release packages.
- The Windows `-InstallSmoke` runs the real installer. The test script sets
  `FLASHCLI_SETUP_DISTRO=flashserver_test_win_ubuntu24` (override
  `FLASHCLI_TEST_WSL_INSTALLER_DISTRO`), so setup imports/uses a separate
  disposable distro under `D:\WSL` instead of the host runtime. It also refuses
  a host that already has `flashcli-desktop`/`flashcli-server` installed or a
  listener on port 8790; use a disposable Windows host/VM, or
  `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1` when the impact is intentional. The
  installer still writes client state under `%LOCALAPPDATA%\flashcli-desktop`,
  which is why a disposable host remains the safest option.
- The same disposable test distro is used by every Windows Linux-dependent
  development profile (`dev`, `pr`, `gateway`, `scheduler`, `heavy`, `flashhub`,
  `runtime`, `flashrt`, `github`, `coverage`), so local tests and release share
  one toolchain and one cache. `desktop` (UI Automation) and `bench` stay
  native; `--list`/`--list-steps` never create a distro.
- The `desktop` profile drives a live daemon through UI Automation and mutates
  that daemon's cache/apps during preload/unload/app flows. Point
  `FLASHCLI_DESKTOP_API_URL` at a disposable runtime, not the host installation
  the user depends on.
- `--check-env` performs the same distro selection/creation and refusal before
  spending time on probes.

An explicit package target (`linux`, `linux-arm64`, `windows`) does **not** run
the gate unless `gate` is also selected. To run the gate alone use
`release --target gate`; to build packages without re-running the gate use an
explicit package target. Plain `release` on Linux already includes both the gate
and both Linux packages, so on the release host one command covers everything.
On Windows, plain `release` delegates `gate`/`linux`/`linux-arm64` to WSL and
then runs the native `windows` target; `--target windows` runs only the native
package.

`--gpu` makes the GPU scheduler matrix and `e2e/scheduler` module mandatory and
is valid only when the selected targets include `gate`; it fails without a GPU, a
compatible host ABI, or when the selection excludes `gate`. Plain `release` on
Linux and Windows includes `gate` (Windows forwards `--gpu` to the WSL gate), so
`release --gpu` works on both. Every `gate` run also executes the scheduler
coverage gate; plain `release` auto-runs the matrix and scheduler module only when
the host ABI can
load the public bundles; otherwise it prints a hint and continues.
The matrix loads public bundles, so the host must
provide the glibc/libstdc++ versions they require (for example Ubuntu 24.04 or
an NVIDIA PyTorch container). Building the Ubuntu 22.04 packages is unaffected,
but the scheduler matrix can fail on 22.04 with `GLIBCXX`/`GLIBC` errors.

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

On Windows, plain `python scripts/test.py release` first runs the Linux targets
in WSL (which produces `dist/go`), then runs the native `windows` package
target. `--target windows` is the explicit native-only equivalent. It builds
the real desktop client and Inno Setup installer, verifies the artifact name,
PE/version metadata, and input checksums, then installs it and compares the
installed payload hashes. The release target always passes `-InstallSmoke`, so
the shell must be elevated. A missing WSL distribution is a hard failure for a
full Windows release; the runner creates/reuses
`flashserver_test_ubuntu24` (or uses `FLASHCLI_WSL_DISTRO`). Ubuntu 24.04 also
satisfies the GPU scheduler matrix ABI (glibc 2.39 / GLIBCXX 3.4.32+), so
`release --gpu` can run there. Linux package builds still require the Ubuntu
22.04 baseline.

`scripts/release_go.sh --upload` refuses to publish unless the marker matches
the exact HEAD, `heavy=true`, `network=true`, `strict=true`, and
`skipped=0`. `FLASHCLI_SKIP_E2E_GATE=1` exists only for pipeline tests; never
use it for a real release.

## 4. Release sequence

1. **Bump versions on a release branch** (§2) and merge it into `dev` through a
   PR. The bump must be on `origin/dev` before the gate.
2. **Check the live FlashHub index contract on `dev`** (index JSON only, a few KiB):

   ```bash
   bash scripts/test.sh flashhub
   ```

3. **Run the full gate on the `dev` tip** (§3). The marker must name that exact
   commit, and the runner refuses a commit that is not on `origin/dev`. Do not
   move `main` or publish on a red gate. After fixing a late failure, rerun
   `release`; successful steps on the unchanged tree are skipped (use `--fresh`
   if the failure was environmental and you want a clean rerun).
4. **Fast-forward `main`** to the validated `dev` commit
   (`git switch main && git merge --ff-only dev`). This requires explicit
   maintainer approval; never squash, never create a merge commit, and do not
   push `main` without approval.
5. **Build and verify the platform packages from `main`.**

   On Linux, plain `bash scripts/test.sh release` runs the full gate and both
   Linux package targets in one pass. When the gate already passed on the same
   commit, narrow the run to packaging only: the packaging steps reuse their own
   recorded success, so a failed package can be retried without rebuilding the
   others. `release --list-steps` shows the exact order and budgets.

   Linux packages must be built on the Ubuntu 22.04 baseline. Build and inspect
   the amd64 packages, then cross-build the arm64 desktop/embed packages:

   ```bash
   bash scripts/test.sh release --target linux
   bash scripts/test.sh release --target linux-arm64
   ```

   These targets write `dist/linux-package.json` and
   `dist/linux-package-arm64.json`. The amd64 target (root) installs the
   desktop `.deb`, checks `systemctl is-active` for `flashserver` and
   `flashserver-agent`, the runtime `/health`, the Agent `/health`, and the
   `0640 root:flashcli` control file, and records `install_smoke=true`; this is
   mandatory for the release target. The arm64
   cross target records package inspection only because those packages cannot
   install on an amd64 host.

   Windows packaging runs on Windows. Plain `release` already includes the WSL
   Linux gate/packages first, then the native Windows package; this explicit
   form is useful when the Linux gate already passed:

   ```powershell
   python scripts/test.py release --target windows
   ```

   This builds the real desktop client, the Inno Setup installer, and the
   host-embed zip, then checks the artifact name, PE/version metadata, and
   embedded input checksums. It runs native Windows setup Go tests first and
   needs the Go toolchain, `dist/go`, `cargo`, and Inno Setup 6.6 or newer. If
   the gate ran in a separate `dev` worktree, run `bash scripts/build_go.sh` on
   `main` first so `dist/go` exists in this worktree; `release_go.sh` rebuilds
   the published assets from source anyway. In an elevated shell, run
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke`
   to install the result, compare payload hashes, and record `install_smoke`.
   For a clean-host check (no WSL, no prior FlashServer), the reproducible
   Hyper-V harness in `tests/release/windows-vm/README.md` runs the scenario
   matrix against a disposable Windows guest; it is an opt-in acceptance run,
   not part of the automated gate.
   The result and `dist/windows-package.json` evidence are the upload artifacts;
   `release_go.sh` rejects a missing, mismatched, or smoke-less evidence record
   on `--upload`.

   After both hosts have built their packages, assemble one versioned release
   directory (CLI binaries + desktop/embed packages + evidence):

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  (release.json + sha256sums.txt included)
   ```

   If you rebuild one artifact manually, rerun the matching target so the
   evidence matches the new hash (`FLASHCLI_WINDOWS_EVIDENCE` /
   `FLASHCLI_LINUX_EVIDENCE` override the evidence paths).
6. **Prepare release notes as an untracked file** (for example
   `dist/release-notes.md`) against the previous published release (§5). Never
   commit them: `--notes-file` in the next step uses the same text for the
   annotated tag body, GitHub, and Gitee.
7. **Publish from `main`:**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file dist/release-notes.md
   ```

   The script verifies the gate, clean `main == origin/main`, creates/pushes the
   tag at HEAD from `--notes-file`, stages/uploads the published asset set, and
   fails if either GitHub or Gitee upload fails.
8. **Verify the published assets** in a clean, isolated environment:

   ```bash
   bash scripts/verify_release.sh --version X
   # add --mirror for Gitee / CN mirrors
   ```

9. **Sanity-check** the published installer and package names/SHA256, and that
   `flashcli-linux-{amd64,arm64}`, the Linux desktop `.deb` and embed packages,
   the Windows desktop installer, and the Windows embed zip exist on both hosts.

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
| `flashcli-desktop-linux-<arch>.deb` | Linux desktop + shared runtime package |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows desktop installer |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux host-embed package |
| `flashserver-embed-windows-amd64.zip` | Windows host-embed package |
| `sha256sums.txt` | SHA256 of every published asset |

- Packages bundle `flashserver`, `flashserver-setup`, `flashserver-agent`, and the
  `flashcli` CLI; these are **not** published as standalone assets.
- Linux arm64 publishes the desktop `.deb` and embed package; the UI is
  cross-built from the amd64 baseline with the aarch64 Rust target.
- `scripts/build_go.sh` builds the full Go binary set for packaging; it is not a
  test build. Only `flashcli-linux-<arch>` is published standalone.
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
| `dist/e2e-pass.json` is missing/stale | Rerun the full gate on the exact HEAD. |
| `main` is dirty or ahead/behind `origin/main` | Resolve, re-verify, and rerun the gate if HEAD changed. |
| GitHub or Gitee upload fails | The release script fails; rerun after fixing credentials. Do not hand-edit published assets. |
| Windows installer or Linux package was already uploaded | Do not rebuild it; rebuild only before upload. |
| A bad release was published | Fix forward with a new version/tag; never rewrite or delete published history. |

## 8. Post-release checklist

- [ ] Full gate passed for the released commit (`heavy=true`, `network=true`, `strict=true`, `skipped=0`).
- [ ] Tag `v<version>` exists at the release commit and is pushed.
- [ ] GitHub and Gitee both have all CLI binaries, Linux desktop `.deb`/embed packages, and the Windows desktop installer/embed zip.
- [ ] Linux packages were built by `release --target linux` / `--target linux-arm64` on the released commit on Ubuntu 22.04; `dist/linux-package.json` and `dist/linux-package-arm64.json` match their SHA256 and record `install_smoke` where required.
- [ ] Windows installers were built by `release --target windows` on the released commit;
      `dist/windows-package.json` matches its SHA256 and records `install_smoke`.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts, including the UTF-8 and relevance rules.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
