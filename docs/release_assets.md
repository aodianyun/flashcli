# Release assets

**English** · [简体中文](release_assets.zh-CN.md)

This page lists the published installer and runtime assets. The release gate, versioning, and publish rules remain authoritative in [release_verification_standard.md](release_verification_standard.md).

## 1. Published assets

Every release publishes exactly this set (the tag carries the version; CLI binaries and packages use stable, unversioned names, while the bundle wheel carries the `flashcli-bundle` package version):

| Asset | Platform | Contents |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows (default) | Desktop UI + native Windows runtime + control agent (no WSL, no admin required) |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL | Desktop UI + shared WSL2 runtime + control agent (admin) |
| `flashcli-desktop-linux-amd64.deb` | Linux amd64 | Desktop UI + shared runtime + control agent |
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | Desktop UI + shared runtime + control agent (cross-built) |
| `flashcli-linux-amd64` | Linux amd64 | CLI (`flashcli`) for pull/run/serve/models/cache |
| `flashcli-linux-arm64` | Linux arm64 | CLI (`flashcli`) for pull/run/serve/models/cache |
| `flashcli-windows-amd64.exe` | Windows amd64 | Standalone CLI (`flashcli.exe`) for pull/run/serve/models/cache |
| `flashcli_bundle-<version>-py3-none-any.whl` | All | Prebuilt pure-Python bundle protocol/infer package; `<version>` is the `flashcli-bundle` package version (independent of the host version) |
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | Host-embed package: setup, payload, bundle wheel, UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | Host-embed package: setup, payload, bundle wheel, UI |
| `flashserver-embed-windows-amd64.zip` | Windows | Host-embed package: setup, native Windows + Linux (WSL) payload, agent, bundle wheel, UI |
| `sha256sums.txt` | — | SHA256 of every published asset |

The desktop installers are the end-user route; there is no UI-less installer. Third-party applications embed the shared runtime with the `flashserver-embed-*` packages: extract the archive and run the bundled `flashserver-setup` with `--bin-dir` pointing at its payload.

Every release publishes the standalone CLI binaries plus the versioned `flashcli_bundle-*.whl`. Both install scripts place the binary, wheel, and a standalone marker in `<root>/bin`; `flashcli upgrade` replaces the binary and wheel together (`.old` backup on Windows). The wheel version comes from `flashcli-bundle/pyproject.toml`, not the host version, so scripts discover it from the `sha256sums.txt` entry. Existing bundle venvs only reinstall `flashcli-bundle[infer]` when `CACHE_SCHEMA_VERSION` is older than the host's `RequiredCacheSchema` (currently 9); a pure package-version bump does not force an update. Old releases without a wheel entry keep the previous `install.env` git-source fallback; a listed wheel that fails download/checksum is an error. Windows `native-abi`/`native-exec` bundle lanes fail closed.

`flashserver`, `flashserver-agent`, and `flashserver-setup` are **not** published as standalone binaries. They travel inside the desktop and embed packages, so a host never downloads runtime binaries from a release. Desktop and embed packages no longer contain a `flashcli` binary: `flashserver` serves model children via its internal `modelserve` subcommand. Updating a runtime means installing the new package; only the standalone CLI supports self-update (`flashcli upgrade`).

## 2. Build and isolate

```bash
# Assemble the complete verified snapshot into dist/release/v<version>/
bash scripts/build_release.sh --collect-only
```

`build_release.sh` is a staging-only command. It resolves the newest complete immutable artifact snapshot for the exact Git tree and toolchain/environment, materializes a private copy, and verifies every file before producing `dist/release/v<version>/` with the published assets plus `evidence/`, `release.json`, and `sha256sums.txt`. It never invokes a compiler, installer builder, or install smoke. Use `--linux`, `--windows`, or `--go` together with `--collect-only` only for an explicitly partial collection.

Formal producers run through `gate`, `install_smoke`, or `release`. Each formal profile starts from a clean `git archive` materialization in a unique work session. A successful run freezes its outputs into `artifacts/<git-tree>/<environment-digest>/<manifest-digest>/`; failed or cancelled work is deleted and only a compressed log is retained. The full release runs the WSL Linux producer first and then the Windows producer, which preserves the already-tested Linux binaries. Low-level build scripts remain available for development debugging with explicit output directories, but they are not the formal release path.

Before publishing a complete release, run the unified install smoke. In the composed release it runs the Linux producer first, then Windows; either standalone invocation creates its own materialized session and snapshot:

```powershell
python scripts/test.py install_smoke --with-wsl
```

The `--with-wsl` variant adds the Linux package/install half in WSL (a dedicated disposable Ubuntu-22.04 distro for both the package baseline and the isolated Linux install smoke, `flashserver_test_ubuntu22` by default); plain `install_smoke` runs only the current host variant. `--platform` is only for the `release` profile. `root` inside WSL is separate from the host privilege layer. On Windows only the installer and standalone CLI clean-VM steps declare `admin`; an already-admin process runs them directly with zero UAC, otherwise those steps share one per-workspace broker started by one human UAC, and the non-elevated clean-VM capability preflight reuses that broker through its fixed read-only `hyperv-vm-status` workflow. Ordinary builds, package steps, tests, staging, and uploads stay non-elevated. Windows installer smoke is clean-VM only: set `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD` before running `install_smoke`/`release`, or let `test_env_prepare.py` auto-discover the unique matching clean VM (or pass `--windows-install-smoke-vm NAME`) and save the selection in `dist/cache/test-harness.json`; `test_env_check.py` and `test_env_prepare.py` validate the variable, local VM, and checkpoints before any build. By default both flavors are verified: the native installer in a no-WSL checkpoint (`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`, default `clean-no-wsl-v3`) and the WSL installer in a WSL-ready checkpoint (`FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`, default `wsl-ready-logon`).

Linux desktop builds must use the Ubuntu 22.04 baseline; Windows installers must be built on Windows (or via `powershell.exe` from WSL). Windows installers bundle the native Windows payload (default) plus the WSL payload and Windows agent. The low-level builders (`build_go.sh`, `build_linux_package.sh`, `build_windows_package.ps1`) remain available for debugging with explicit output directories. `build_release.sh --collect-only` only stages a verified snapshot; use `python scripts/test.py install_smoke` (or `release`) to produce the clean install/startup evidence in §3.

## 3. Evidence and upload

- Linux amd64: `dist/linux-package.json` from `tests/release/linux_package.sh`.
- Linux arm64: `dist/linux-package-arm64.json` from `tests/release/linux_package.sh --all --arch arm64`.
- Windows native installer: `dist/windows-package.json` (includes the embed zip hash and a `clean_vm` block with checkpoint/cleanup evidence).
- Windows WSL installer: `dist/windows-wsl-package.json`.

`release_go.sh` accepts both installers and rejects missing, mismatched, or smoke-less evidence on upload. The unified directory can be uploaded directly:

```bash
bash scripts/release_go.sh --upload --no-build --auto-assets \
  --stage dist/release/v<version> --notes-file dist/release-notes.md
```

Explicit `--linux-package` / `--windows-installer` / `--windows-wsl-installer` / `--windows-embed` arguments remain supported for debugging or a one-off upload.

Release automation keeps mutable attempts under the configured release cache's `work/` directory. By default it is `<checkout>/dist/release-cache`, keeping large materialized trees and snapshots on the checkout drive instead of the `C:` system drive when the repository is elsewhere; `FLASHCLI_RELEASE_CACHE` may point it at another user-owned location. Successful outputs are copied into an immutable `artifacts/<git-tree>/<environment>/<manifest-digest>/` snapshot with sizes and SHA-256 hashes; consumers materialize a private copy and never write the snapshot. Completed sessions are removed immediately, failed sessions retain only explicitly requested time-bounded debug state, and stale dead sessions are collected on the next run. Artifact GC retains trees/sets referenced by the active release and the newest released versions while compact manifests remain in `catalog/`.

Gitee upload applies dynamic retention before creating the current release. It reads the GitHub release manifest, parses each version's checksum manifest, and verifies names, sizes, and actual remote attachment hashes (cache keyed by attachment identity). The current release and two newest complete historical FlashCLI host versions are protected; incomplete historical host releases are always removed outside the protected window, even when quota permits, and never enter it. If the configured quota (1 GiB by default with 32 MiB safety reserve) has room, additional complete historical versions remain; otherwise the upload deletes oldest complete versions outside the protected window, including their Gitee Release and tag. Tool mirrors such as `tools-m314dl-*` count toward quota but are never removed. Insufficient capacity fails before protected versions are deleted or the current upload begins. `GITEE_QUOTA_BYTES` and `GITEE_QUOTA_SAFETY_BYTES` configure capacity. Annotated tags are synchronized and verified through Git refs on both hosts (the Gitee API has no tag-delete operation), tag targets/notes/metadata are checked before extending a release, and retention cleanup is idempotent, including orphan host tags outside the protected window. Retries normalize provider digest prefixes, compare existing attachment names, sizes, and actual hashes, continue only when they match, and reject any conflict without overwriting. Formal upload requires both GitHub and Gitee credentials and returns non-zero if either is missing; `--allow-single-host` is debug-only. Idempotent reads/downloads retry with bounded HTTP backoff; mutating requests reconcile on rerun instead of blind re-POST; verification failures (including transient checksum download errors and duplicate attachment names) fail closed without deleting releases; and the final current release asset set and hashes are checked on both hosts after upload.

## 4. Verification

- Verify the SHA256 of every asset against `sha256sums.txt`.
- Install the desktop package on clean machines and confirm `/health` and the control endpoint.
- Confirm a host-embed package can reuse an existing shared runtime.
- Confirm `flashcli upgrade` updates the CLI binary, bundled wheel, and install marker together.
