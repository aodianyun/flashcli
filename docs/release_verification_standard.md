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

The `release` profile runs:

- unit, contract, and integration suites;
- real gateway and bundle E2E (`e2e/gateway`, `e2e/bundle`);
- live FlashHub/PyPI/ModelScope/HuggingFace contracts (`e2e/flashhub`);
- release-only build/install checks (`tests/release`): build every published Go
  asset (Linux amd64/arm64 `flashcli`/`flashserver`/`flashserver-setup`, Windows
  `flashserver-setup`), verify the staged release layout and `sha256sums.txt`,
  install from those assets through a local HTTP server, and prove a corrupt
  checksum or missing manifest entry is rejected;
- writes `dist/test-reports/release.json` and `dist/e2e-pass.json` with the
  current commit, `heavy=true`, `network=true`, `strict=true`, `skipped=0`.

On a GPU host, run `bash scripts/test.sh release-gpu` to add the real scheduler
matrix before publishing. The matrix loads public bundles, so the host must
provide the glibc/libstdc++ versions they require (for example Ubuntu 24.04 or
an NVIDIA PyTorch container). Building the Ubuntu 22.04 packages is unaffected,
but the scheduler matrix can fail on 22.04 with `GLIBCXX`/`GLIBC` errors.

On Windows, run `python scripts/test.py release-windows` (after the `release`
gate produced `dist/go`) to build the real desktop client and Inno Setup
installer. It verifies the artifact name, PE/version metadata, input checksums,
and, in an elevated shell with `-InstallSmoke`, installs it and compares the
installed payload hashes.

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

   Linux packages must be built on the Ubuntu 22.04 baseline. Build and inspect
   the amd64 packages, then cross-build the arm64 UI/headless/embed packages:

   ```bash
   bash scripts/test.sh release-linux
   bash scripts/test.sh release-linux-arm64
   ```

   These profiles write `dist/linux-package.json` and
   `dist/linux-package-arm64.json`. With `FLASHCLI_LINUX_INSTALL_SMOKE=1` (root)
   the amd64 profile also installs the headless/UI `.deb` packages, checks
   `systemctl is-active` and `/health`, and records `install_smoke=true`.

   Windows packaging runs on Windows:

   ```bash
   python scripts/test.py release-windows
   ```

   This builds the real desktop client and Inno Setup installers and checks the
   artifact name, PE/version metadata, and embedded input checksums. It needs
   `dist/go`, `cargo`, and Inno Setup 6. If the gate ran in a separate `dev`
   worktree, run `bash scripts/build_go.sh` on `main` first so `dist/go` exists
   in this worktree; `release_go.sh` rebuilds the published assets from source
   anyway. In an elevated shell, run
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke`
   to install the result, compare payload hashes, and record `install_smoke`.
   The result and `dist/windows-package.json` /
   `dist/windows-server-package.json` evidence are the upload artifacts;
   `release_go.sh` rejects a missing, stale, or smoke-less evidence record on
   `--upload`.

   The results are `dist/linux/*.deb` / `*.tar.gz`,
   `dist/windows/flashcli-desktop-setup-windows-amd64.exe`,
   `dist/windows-server/flashcli-server-setup-windows-amd64.exe`, and
   `dist/windows-embed/flashserver-embed-windows-amd64.zip`. If you rebuild one
   manually, rerun the matching profile so the evidence matches the new hash
   (`FLASHCLI_WINDOWS_EVIDENCE` / `FLASHCLI_LINUX_EVIDENCE` override the
   evidence paths).
6. **Prepare release notes** (§5) against the previous published release.
7. **Publish from `main`:**

   ```bash
   FLASHCLI_LINUX_EVIDENCE=dist/linux-package.json:dist/linux-package-arm64.json \
   bash scripts/release_go.sh --upload \
     --notes-file <notes.md> \
     --linux-package dist/linux/flashserver-linux-amd64.deb \
     --linux-package dist/linux/flashcli-desktop-linux-amd64.deb \
     --linux-package dist/linux/flashserver-embed-linux-amd64.tar.gz \
     --linux-package dist/linux/flashserver-linux-arm64.deb \
     --linux-package dist/linux/flashcli-desktop-linux-arm64.deb \
     --linux-package dist/linux/flashserver-embed-linux-arm64.tar.gz \
     --windows-installer dist/windows/flashcli-desktop-setup-windows-amd64.exe \
     --windows-server-installer dist/windows-server/flashcli-server-setup-windows-amd64.exe \
     --windows-embed dist/windows-embed/flashserver-embed-windows-amd64.zip
   ```

   The script verifies the gate, clean `main == origin/main`, creates/pushes the
   tag at HEAD, builds/uploads the Go assets plus every passed platform package,
   and fails if either GitHub or Gitee upload fails.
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
- [ ] Linux packages were built by `release-linux` / `release-linux-arm64` on the released commit on Ubuntu 22.04; `dist/linux-package.json` and `dist/linux-package-arm64.json` match their SHA256 and record `install_smoke` where required.
- [ ] Windows installers were built by `release-windows` on the released commit;
      `dist/windows-package.json` and `dist/windows-server-package.json` match
      their SHA256 and record `install_smoke`.
- [ ] `verify_release.sh --version X` passes (and `--mirror` for Gitee).
- [ ] Release notes follow §5 on both hosts.
- [ ] Stable download links resolve.
- [ ] The next development cycle starts from an updated `dev`.
