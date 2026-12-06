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
- The `dev` tip being released must be the result of a reviewed PR merged with
  rebase-and-merge (or the local-only maintenance exception in
  [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow)); a direct push does not
  become reviewed by cutting a release.

## 2. Versioning

- Bump `[project].version` in `pyproject.toml` (the single source), `version`
  in `desktop/Cargo.toml` (three-part prefix, for example `1.0.9`), and
  `info.version` in `go/internal/server/openapi.yaml` on `dev`. Packaging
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

`release` is one profile with four targets. Plain `release` runs the **full host
gate plus every host-applicable package target**: on Linux amd64 that is `gate` +
`linux` + `linux-arm64`; on Linux arm64 it is `gate` + `linux` (the native target
already builds arm64, so the cross `linux-arm64` target is omitted). On Windows
it runs the Linux targets (`gate` + `linux` + `linux-arm64` on an amd64 host)
inside WSL, then the native `windows` package. A Windows release host therefore
needs a working WSL distribution
(`FLASHCLI_WSL_DISTRO` is optional: the runner prefers an installed
`Ubuntu-24.04`, then `Ubuntu-22.04`, and falls back to the WSL default; the
delegated run uses root by default via `FLASHCLI_WSL_USER` because the native
package install smoke requires it).
`--target` narrows the run to exactly the named target(s) and does not run the
gate unless `gate` is included.

| Target | What it runs | Evidence/artifacts |
|---|---|---|
| `gate` | `unit/**`, `contract/**`, `integration/**`, `e2e/gateway/**`, `e2e/bundle/**`, `e2e/flashhub/**`, `release/**`, Go `./...` with `live`, desktop `cargo test`, plus the optional real GPU scheduler matrix (Linux only) | `dist/test-reports/release.json`, `dist/e2e-pass.json` |
| `linux` | native-arch package: `scripts/build_go.sh`, `tests/release/linux_package.sh --all --install-smoke` (headless/UI `.deb`, embed, package inspection, mandatory install smoke) | `dist/linux-package.json` |
| `linux-arm64` | cross arm64 package from an amd64 host: `scripts/build_go.sh`, then `tests/release/linux_package.sh --all --arch arm64 --no-install-smoke` (package inspection only) | `dist/linux-package-arm64.json` |
| `windows` | real desktop release build + UI/headless Inno installers, metadata/checksum verification, mandatory elevated install smoke | `dist/windows-package.json`, `dist/windows-server-package.json` |

The `gate` target covers:

- unit, contract, and integration suites;
- real gateway and bundle E2E (`e2e/gateway`, `e2e/bundle`);
- live FlashHub/PyPI/ModelScope/HuggingFace contracts (`e2e/flashhub`);
- release-only build/install checks (`tests/release`): build every published Go
  asset (Linux amd64/arm64 `flashcli`/`flashserver`/`flashserver-setup`/
  `flashserver-agent`, Windows `flashserver-setup`/`flashserver-agent`), verify
  the staged release layout and `sha256sums.txt`,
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

An explicit package target (`linux`, `linux-arm64`, `windows`) does **not** run
the gate unless `gate` is also selected. To run the gate alone use
`release --target gate`; to build packages without re-running the gate use an
explicit package target. Plain `release` on Linux already includes both the gate
and both Linux packages, so on the release host one command covers everything.
On Windows, plain `release` delegates `gate`/`linux`/`linux-arm64` to WSL and
then runs the native `windows` target; `--target windows` runs only the native
package.

`--gpu` makes the GPU scheduler matrix mandatory and is valid only when the
selected targets include `gate`; it fails without a GPU, a compatible host ABI,
or when the selection excludes `gate`. Plain `release` on Linux and Windows
includes `gate` (Windows forwards `--gpu` to the WSL gate), so `release --gpu`
works on both. Plain `release` auto-runs the matrix only when the host ABI can
load the public bundles; otherwise it prints a hint and continues.
The matrix loads public bundles, so the host must
provide the glibc/libstdc++ versions they require (for example Ubuntu 24.04 or
an NVIDIA PyTorch container). Building the Ubuntu 22.04 packages is unaffected,
but the scheduler matrix can fail on 22.04 with `GLIBCXX`/`GLIBC` errors.

On Windows, plain `python scripts/test.py release` first runs the Linux targets
in WSL (which produces `dist/go`), then runs the native `windows` package
target. `--target windows` is the explicit native-only equivalent. It builds
the real desktop client and Inno Setup installer, verifies the artifact name,
PE/version metadata, and input checksums, then installs it and compares the
installed payload hashes. The release target always passes `-InstallSmoke`, so
the shell must be elevated. A missing WSL distribution is a hard failure for a
full Windows release; the runner prefers an installed `Ubuntu-24.04`, then
`Ubuntu-22.04` (or set `FLASHCLI_WSL_DISTRO` to another distribution). Ubuntu
24.04 also satisfies the GPU scheduler matrix ABI (glibc 2.39 / GLIBCXX
3.4.32+), so `release --gpu` can run there.

`scripts/release_go.sh --upload` refuses to publish unless the marker matches
the exact HEAD, `heavy=true`, `network=true`, `strict=true`, and
`skipped=0`. `FLASHCLI_SKIP_E2E_GATE=1` exists only for pipeline tests; never
use it for a real release.

## 4. Release sequence

1. **Bump versions on `dev`** (§2) and commit.
2. **Check the live FlashHub index contract on `dev`** (index JSON only, a few KiB):

   ```bash
   bash scripts/test.sh flashhub
   ```

3. **Run the full gate on the `dev` tip** (§3). The marker must name that exact
   commit. Do not move `main` or publish on a red gate.
4. **Fast-forward `main`** to the validated `dev` commit
   (`git switch main && git merge --ff-only dev`). This requires explicit
   maintainer approval; never squash, never create a merge commit, and do not
   push `main` without approval.
5. **Build and verify the platform packages from `main`.**

   On Linux, plain `bash scripts/test.sh release` runs the full gate and both
   Linux package targets in one pass. When the gate already passed on the same
   commit, narrow the run to packaging only:

   Linux packages must be built on the Ubuntu 22.04 baseline. Build and inspect
   the amd64 packages, then cross-build the arm64 UI/headless/embed packages:

   ```bash
   bash scripts/test.sh release --target linux
   bash scripts/test.sh release --target linux-arm64
   ```

   These targets write `dist/linux-package.json` and
   `dist/linux-package-arm64.json`. The amd64 target (root) installs the
   headless/UI `.deb` packages, checks `systemctl is-active` and `/health`, and
   records `install_smoke=true`; this is mandatory for the release target. The
   arm64 cross target records package inspection only because those packages
   cannot install on an amd64 host.

   Windows packaging runs on Windows. Plain `release` already includes the WSL
   Linux gate/packages first, then the native Windows package; this explicit
   form is useful when the Linux gate already passed:

   ```powershell
   python scripts/test.py release --target windows
   ```

   This builds the real desktop client and Inno Setup installers and checks the
   artifact name, PE/version metadata, and embedded input checksums. It needs
   `dist/go`, `cargo`, and Inno Setup 6. If the gate ran in a separate `dev`
   worktree, run `bash scripts/build_go.sh` on `main` first so `dist/go` exists
   in this worktree; `release_go.sh` rebuilds the published assets from source
   anyway. In an elevated shell, run
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke`
   for the UI installer and
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -ServerOnly -InstallSmoke`
   for the headless installer to install the result, compare payload hashes, and
   record `install_smoke`. The result and `dist/windows-package.json` /
   `dist/windows-server-package.json` evidence are the upload artifacts;
   `release_go.sh` rejects a missing, mismatched, or smoke-less evidence record
   on `--upload`.

   After both hosts have built their packages, assemble one versioned release
   directory (Go binaries + Linux/Windows packages + evidence):

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  (release.json + sha256sums.txt included)
   ```

   If you rebuild one artifact manually, rerun the matching target so the
   evidence matches the new hash (`FLASHCLI_WINDOWS_EVIDENCE` /
   `FLASHCLI_LINUX_EVIDENCE` override the evidence paths).
6. **Prepare release notes** (§5) against the previous published release.
7. **Publish from `main`:**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file <notes.md>
   ```

   The script verifies the gate, clean `main == origin/main`, creates/pushes the
   tag at HEAD, stages/uploads every discovered asset (Go, Linux, Windows), and
   fails if either GitHub or Gitee upload fails.
8. **Verify the published assets** in a clean, isolated environment:

   ```bash
   bash scripts/verify_release.sh --version X
   # add --mirror for Gitee / CN mirrors
   ```

9. **Sanity-check** the published installer and package names/SHA256, and that
   `flashcli-linux-{amd64,arm64}`, `flashserver-*`, the Linux `.deb`/embed
   packages, and both Windows installers exist on both hosts.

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
- A **Feature** is a capability absent from `vPREV`; a **Fix** is behavior that
  was broken in `vPREV`.
- Drop internal churn, refactors with no visible effect, and test/doc-only work.
- Verify each claim against the diff or a real run.
- End with `.../compare/vPREV...vNEW`.

## 6. Artifacts and naming

| Artifact | Purpose |
|---|---|
| `flashcli-<os>-<arch>` | CLI: pull/run/serve/models/cache/… |
| `flashserver-<os>-<arch>` | Resident scheduler + local console |
| `flashserver-setup-<os>-<arch>` | Installer backend (Linux systemd, Windows WSL2) |
| `flashserver-agent-<os>-<arch>` | Local control plane (Linux systemd / Windows WSL) |
| `flashserver-linux-<arch>.deb` | Linux headless runtime package |
| `flashcli-desktop-linux-<arch>.deb` | Linux UI + shared runtime package |
| `flashcli-desktop-linux-<arch>.tar.gz` | Portable Linux UI binary + launcher + icon |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux host-embed package |
| `flashserver-embed-windows-amd64.zip` | Windows host-embed package |
| `flashcli-server-setup-windows-amd64.exe` | Windows headless installer |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows desktop installer |

- Linux arm64 publishes the UI/headless `.deb` and embed package; the UI is
  cross-built from the amd64 baseline with the aarch64 Rust target.
- Windows UI and headless installers are mutually exclusive and block the other
  variant at install time.
- `scripts/build_go.sh` builds **release** Go assets only: Linux amd64/arm64
  plus the Windows setup and agent binaries. It is not a test build.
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
| `dist/e2e-pass.json` is missing/stale | Rerun the full gate on the exact HEAD. |
| `main` is dirty or ahead/behind `origin/main` | Resolve, re-verify, and rerun the gate if HEAD changed. |
| GitHub or Gitee upload fails | The release script fails; rerun after fixing credentials. Do not hand-edit published assets. |
| Windows installer or Linux package was already uploaded | Do not rebuild it; rebuild only before upload. |
| A bad release was published | Fix forward with a new version/tag; never rewrite or delete published history. |

## 8. Post-release checklist

- [ ] Full gate passed for the released commit (`heavy=true`, `network=true`, `strict=true`, `skipped=0`).
- [ ] Tag `v<version>` exists at the release commit and is pushed.
- [ ] GitHub and Gitee both have all Go assets, Linux `.deb`/embed packages, and the Windows installers/embed zip.
- [ ] Linux packages were built by `release --target linux` / `--target linux-arm64` on the released commit on Ubuntu 22.04; `dist/linux-package.json` and `dist/linux-package-arm64.json` match their SHA256 and record `install_smoke` where required.
- [ ] Windows installers were built by `release --target windows` on the released commit;
      `dist/windows-package.json` and `dist/windows-server-package.json` match
      their SHA256 and record `install_smoke`.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
