# Release assets

<p align="right"><strong>English</strong> · <a href="release_assets.zh-CN.md">简体中文</a></p>

This page lists the published installer and runtime assets. The release gate,
versioning, and publish rules remain authoritative in
[release_verification_standard.md](release_verification_standard.md).

## 1. Published assets

Every release publishes exactly this set (the tag carries the version; CLI
binaries and packages use stable, unversioned names, while the bundle wheel
carries the `flashcli-bundle` package version):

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

The desktop installers are the end-user route; there is no UI-less installer.
Third-party applications embed the shared runtime with the
`flashserver-embed-*` packages: extract the archive and run the bundled
`flashserver-setup` with `--bin-dir` pointing at its payload.

Every release publishes the standalone CLI binaries plus the versioned
`flashcli_bundle-*.whl`. Both install scripts place the binary, wheel, and a
standalone marker in `<root>/bin`; `flashcli upgrade` replaces the binary and
wheel together (`.old` backup on Windows). The wheel version comes from
`flashcli-bundle/pyproject.toml`, not the host version, so scripts discover it
from the `sha256sums.txt` entry. Existing bundle venvs only reinstall
`flashcli-bundle[infer]` when `CACHE_SCHEMA_VERSION` is older than the host's
`RequiredCacheSchema` (currently 8); a pure package-version bump does not force
an update. Old releases without a wheel entry keep the previous `install.env`
git-source fallback; a listed wheel that fails download/checksum is an error.
Windows `native-abi`/`native-exec` bundle lanes fail closed.

`flashserver`, `flashserver-agent`, and `flashserver-setup` are **not** published
as standalone binaries. They travel inside the desktop and embed packages, so a
host never downloads runtime binaries from a release. Desktop and embed packages
no longer contain a `flashcli` binary: `flashserver` serves model children via
its internal `modelserve` subcommand. Updating a runtime means installing the
new package; only the standalone CLI supports self-update (`flashcli upgrade`).

## 2. Build

```bash
# One complete release directory: Go + Linux amd64/arm64 + Windows
bash scripts/build_release.sh --all

# Partial builds (only when intentionally shipping a subset)
bash scripts/build_release.sh --linux
bash scripts/build_release.sh --windows
bash scripts/build_release.sh --go

# Assemble the outputs already built on each host
bash scripts/build_release.sh --collect-only
```

The default output is `dist/release/v<version>/` and contains the published
assets plus `evidence/`, `release.json`, and a `sha256sums.txt`. `--all` fails if
a required platform asset is missing; use a partial selector or
`--allow-partial` only when that is intentional. `build_go.sh` still builds the
full runtime binary set because the packages consume it plus the standalone
Windows CLI (`FLASHCLI_WINDOWS_CLI_TARGETS`, default `windows/amd64`), but
`release_go.sh` publishes only the files listed above.

Before publishing a complete release, run the unified install smoke (Windows
first, then Linux). It builds the test packages, installs them, and only then
assembles `dist/release/v<version>/`; any failure stops before the final
directory is produced:

```powershell
python scripts/test.py install_smoke --with-wsl
```

The `--with-wsl` variant adds the Linux package/install half in WSL (a dedicated disposable
Ubuntu-22.04 distro for both the package baseline and the isolated Linux install
smoke, `flashserver_test_ubuntu22` by default); plain `install_smoke` runs only
the current host variant. `--platform` is only for the `release` profile. The profile declares `admin` on
Windows (`root` inside the disposable WSL distro); `test.py` runs directly when
already elevated or once starts/reuses the persistent elevated worker. Windows
installer smoke is clean-VM only: set
`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD` before running
`install_smoke`/`release`. By default both flavors are verified: the native
installer in a no-WSL checkpoint (`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`,
default `clean-no-wsl-v3`) and the WSL installer in a WSL-ready checkpoint
(`FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`, default `wsl-ready-logon`).

Linux desktop builds must use the Ubuntu 22.04 baseline; Windows installers must
be built on Windows (or via `powershell.exe` from WSL). Windows installers bundle
the native Windows payload (default) plus the WSL payload and Windows agent. The
low-level builders (`build_go.sh`, `build_linux_package.sh`,
`build_windows_package.ps1`) remain available for debugging. `build_release.sh`
builds/stages the packages only; it does not run install smoke. Use
`python scripts/test.py install_smoke` (or `release`) to produce the clean
install/startup evidence in §3.

## 3. Evidence and upload

- Linux amd64: `dist/linux-package.json` from `tests/release/linux_package.sh`.
- Linux arm64: `dist/linux-package-arm64.json` from
  `tests/release/linux_package.sh --all --arch arm64`.
- Windows native installer: `dist/windows-package.json` (includes the embed zip
  hash and a `clean_vm` block with checkpoint/cleanup evidence).
- Windows WSL installer: `dist/windows-wsl-package.json`.

`release_go.sh` accepts both installers and rejects missing, mismatched, or
smoke-less evidence on upload. The unified directory can be uploaded directly:

```bash
bash scripts/release_go.sh --upload --no-build --auto-assets \
  --stage dist/release/v<version> --notes-file dist/release-notes.md
```

Before Gitee upload, the script applies attachment retention: full attachments
remain for the current FlashCLI host release and at least the two newest prior
host releases. Attachments on older `vX.Y.Z.YYYYMMDD` releases are removed while
their tags and Release metadata remain. Tool-mirror releases such as
`tools-m314dl-*` are excluded from pruning. `GITEE_KEEP_RELEASES` may raise the
retained count; the script enforces a minimum of three. Retrying an upload skips
an existing attachment with the same name and byte size and rejects a size
mismatch instead of overwriting published history.

Explicit `--linux-package` / `--windows-installer` / `--windows-wsl-installer` /
`--windows-embed` arguments remain supported for debugging or a one-off upload.

## 4. Verification

- Verify the SHA256 of every asset against `sha256sums.txt`.
- Install the desktop package on clean machines and confirm `/health` and the
  control endpoint.
- Confirm a host-embed package can reuse an existing shared runtime.
- Confirm `flashcli upgrade` updates the CLI binary, bundled wheel, and install marker together.
