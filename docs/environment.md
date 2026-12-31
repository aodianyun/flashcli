# Environment variables

**English** · [简体中文](environment.zh-CN.md)

flashcli (the Go host) reads these variables for cache locations, FlashHub, GPU/native preflight, weight downloads, the bundle venv, and serve. Anything not listed here has **no effect**. Boolean flags: `1`, `true`, `yes`, `on` (case-insensitive).

## Paths and FlashHub

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_HOME` | `~/.flashcli` (standalone marker or server service overrides it) | Data root (`runtimes/`, `models/`, `bundles/`, `src/`, `cache/`, `tools/`, `python/`, `flashserver/`, `logs/`, `install.env`, `mirror.env`). Standalone CLI installs default to `%LOCALAPPDATA%\flashcli` on Windows and the install marker records the chosen data home; FlashServer services set it explicitly. |
| `FLASHCLI_CLONE_DIR` | `$FLASHCLI_HOME/src` | Source checkout for `install.sh --from-source` (build input, not runtime data). |
| `FLASHCLI_SOURCE_DIR` | unset | Existing checkout for `--from-source`; overrides `FLASHCLI_CLONE_DIR`. |
| `FLASHCLI_SOURCE_UPDATE` | auto | Update an existing checkout before building (`1`/`0`). Explicit `--source-dir` defaults to `0`. |
| `FLASHCLI_RUNTIMES_DIR` | `$FLASHCLI_HOME/runtimes` | Bundle venv + `.runtime.json` markers. |
| `FLASHCLI_BUNDLES_DIR` | `$FLASHCLI_HOME/bundles` | Synced bundle tree + `.flashcli_bundle.json` markers (`<dir>/<name>/<version>`, shared by all environments). |
| `FLASHCLI_MODELS_DIR` | `$FLASHCLI_HOME/models` | v4 weights store (`<dir>/store/<source>/<repo>@<revision>-<hash>/`; extra weights default `extra/<key>/`) with the host's `.flashcli_download.json` expected set and `.flashcli_download.incomplete` marker. |
| `FLASHCLI_FLASHHUB_API` | `https://flashhub-api.aodianyun.com/api/v1/repos` | FlashHub API base for model/bundle resolution. Browse at [flashhub.top](https://flashhub.top). |
| `FLASHCLI_FLASHHUB_WEB_API` | `https://flashhub-api.aodianyun.com/api/v1` | FlashHub web API base for catalog/device/model resolution (`/models`, `/devices`, `/tags`). When only `FLASHCLI_FLASHHUB_API` is overridden, it is derived by trimming `/repos`. |
| `FLASHCLI_DEVICE_ID` | unset | Optional final override for the internal FlashHub device id (validated; never persisted and never exposed by the public API). Without it flashserver uses the persistent local identity store (`%LOCALAPPDATA%\flashcli-desktop\device-id` on Windows, `$FLASHCLI_HOME/flashserver/device-id` elsewhere); only `flashserver-setup refresh-device-id --yes` can update it, and only when the id derived from the current environment differs from the stored id. |
| `FLASHCLI_WINDOWS_FLAVOR_PROBE` | `1` | Set `0` only for isolated E2E runs that redirect `LOCALAPPDATA`/`FLASHCLI_HOME` to temp directories and must ignore machine-registry FlashServer flavor records. |
| `FLASHCLI_HARDWARE_VENDOR` / `_MODEL` / `_SERIAL` | unset | Optional raw DMI overrides for the device report. Windows-managed WSL setup injects the Windows host values; direct WSL/Linux reads `/sys/class/dmi/id`. Never exposed by the public API. |
| `FLASHCLI_LICENSE_CODE` | unset | Optional fallback FlashHub License code included in the device report. A runtime `PATCH /api/v1/settings` override (desktop Settings) or a configured flashserver `license_code` (from `--license-code` or setup `--license-code`) takes precedence. Never sent in inference requests; only the loopback-only device diagnostics endpoint exposes the full report payload (the settings API returns only a masked tail). |
| `FLASHCLI_GO_RELEASE_BASE` | unset | Overrides the release asset root for `install.sh` and `flashcli upgrade` (for example a local mirror or an acceptance HTTP server). It must contain `v<version>/<asset>` and `v<version>/sha256sums.txt`. |
| `FLASHCLI_WSL_DISTRO` | unset → shared dedicated `flashserver_test_ubuntu24` under `D:\WSL` | Dedicated WSL test environment used by all `--with-wsl` profiles. `test_env_prepare.py --with-wsl` creates or reuses it; `test.py` only uses it and leaves it intact. Only explicit `test_env_prepare.py --with-wsl --clean` removes it. Never selects the host runtime distro. |
| `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO` | unset → shared dedicated Ubuntu 22.04 test environment | Ubuntu 22.04 environment for Linux package builds and install smoke. `test_env_check.py` verifies `VERSION_ID=22.04`; profiles reuse it until explicit `test_env_prepare.py --with-wsl --clean`. Never a daily-use distro. |
| `FLASHCLI_WSL_USER` | `root` | WSL user for the delegated Linux run. Root is required for the mandatory native package install smoke; a custom user must be able to install packages and manage `flashserver`. |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` | unset → saved selection in `dist/cache/test-harness.json` | Local clean Hyper-V VM name (for example `FLASHTEST-VHD`) required by the Windows `install_smoke`/`release` variants. `test_env_prepare.py` validates an explicit value or discovers the unique local VM owning both clean checkpoints, then saves it to `dist/cache/test-harness.json`; `--windows-install-smoke-vm NAME` selects explicitly. `test_env_check.py`, `test.py`, and later shells load the saved selection automatically; non-elevated probes use the read-only `hyperv-vm-status` / `hyperv-vm-discover` broker workflows. |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` | `clean-no-wsl-v3` | No-WSL checkpoint used by the native Windows installer and standalone CLI clean-VM smoke. |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` | `wsl-ready-logon` | WSL-ready checkpoint used by the WSL Windows installer clean-VM smoke. |
| `FLASHCLI_RELEASE_CACHE` | unset → `<checkout>/dist/release-cache` | Release session/snapshot cache root; defaults under the checkout's `dist/` so large materialized trees stay off the Windows system drive when the repository is elsewhere. |
| `FLASHCLI_TEST_TMP` | unset → `<checkout>-test-tmp` beside the checkout | Windows test temp root; `test.py`/pytest children also default `GOCACHE` and `UV_CACHE_DIR` under the checkout's `dist/cache/` unless explicitly configured. Placing temp outside the repository tree keeps tests that walk up from a temporary directory isolated from the checkout. Formal materialized runs propagate `FLASHCLI_WORKSPACE_ROOT` (the original checkout) so inner child processes resolve the same workspace-anchored temp/cache/config roots instead of the ephemeral materialized tree. |

The `FLASHCLI_WSL_*` variables are read by the Windows test runner (`scripts/test.py`), not by the Go host.

Test-harness variables are documented in [testing_standard.md](testing_standard.md) §5/§9 and [release_verification_standard.md](release_verification_standard.md) §3. In short: `FLASHCLI_TEST_WSL_ROOT` (reusable cache root, default `D:/WSL`), `FLASHCLI_TEST_WSL_SOURCE` (`auto|clone|rootfs`), `FLASHCLI_TEST_WSL_CREATE`, `FLASHCLI_TEST_WSL_RESET`, `FLASHCLI_TEST_WSL_ROOTFS`, `FLASHCLI_TEST_WSL_ROOTFS_SHA256`, `FLASHCLI_TEST_WSL_PACKAGE_DISTRO`, `FLASHCLI_TEST_WSL_INSTALLER_DISTRO`, `FLASHCLI_ACCEPTANCE_HOME` (reusable cache root, default `dist/cache/acceptance`), `FLASHCLI_TEST_TMP` (Windows temp root, default `<checkout>-test-tmp` beside the checkout), `FLASHCLI_RELEASE_CACHE` (default `dist/release-cache`), `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` (local clean Hyper-V VM), `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` (default `clean-no-wsl-v3`), `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` (default `wsl-ready-logon`), `FLASHCLI_SCHEDULER_HOME` (real-GPU scheduler acceptance home, default `<FLASHCLI_ACCEPTANCE_HOME>/scheduler`; checkouts under WSL `/mnt` default to `~/.flashcli/scheduler-acceptance` inside the distro's ext4 filesystem; forwarded into WSL gate runs), `FLASHCLI_ALLOW_HOST_WSL`, `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE`, `FLASHCLI_ALLOW_HOST_DESKTOP`, `FLASHCLI_DISPOSABLE_HOST`, and `FLASHCLI_TEST_HEARTBEAT_S`. Reusable large resources (weights, prepared bundles/models, toolchains, rootfs/golden images) may be prepared in cache roots. Test-owned mutable state is isolated and cleaned as required; the shared venv/WSL environment persists after success or failure and is removed only by explicit `test_env_prepare.py --clean`. `FLASHCLI_ALLOW_HOST_*` overrides are explicit and audited as non-clean-evidence waivers, never valid release evidence. `FLASHCLI_DISPOSABLE_HOST=1` explicitly marks a dedicated Linux host/VM/container for Linux install smoke. Linux **package builds and install smoke** require the Ubuntu 22.04 baseline in a dedicated disposable 22.04 distro/VM; set `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO` (or `FLASHCLI_TEST_WSL_PACKAGE_DISTRO`) for `install_smoke` (verified as Ubuntu 22.04) or run on a disposable Linux 22.04 host/snapshot.

Desktop test target variables: `FLASHCLI_DESKTOP_WSL_DISTRO` (dedicated disposable daemon distro) and `FLASHCLI_DESKTOP_WSL_HOME` (disposable daemon home/cache copy) are required by the `desktop` profile and manual UI scripts; `FLASHCLI_ALLOW_HOST_DESKTOP=1` is the explicit non-clean-evidence override.

`~/.flashcli` is the default standalone root: the binary lives in `<install-root>/bin/flashcli` (a managed PATH symlink points to it), while the data home defaults to the same root and can be set separately with `--home`. The install marker records both paths. A `--from-source` checkout lives under `~/.flashcli/src` unless overridden.

## GPU / native preflight

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_NVML_LIB` | auto | Override the NVML library path (`libnvidia-ml.so.1`) for the Unix in-process GPU probe. When unset the host uses the platform search paths and falls back to `nvidia-smi` when NVML is unavailable. Native Windows builds use the `nvidia-smi` fallback and do not load NVML in-process. |
| `FLASHCLI_CUDA_TAG` | auto | Override detected CUDA tag (`124`/`128`/`130`) for env-key matching and torch index. |
| `FLASHCLI_ROCM_TAG` | auto | Override detected AMD ROCm tag (`63`/`102`/...) for env-key matching and torch index. |
| `FLASHCLI_RUNTIME_ENV_KEY` | auto | Force the selected runtime directory (e.g. `sm120-cu130-linux-x86_64-py312`, `gfx1151-rocm102-linux-x86_64-py312`). Go `run`/`serve` inject the resolved value into the `flashcli_bundle.infer` child as the authoritative runtime cell. |
| `FLASHCLI_RUNTIME_CUDA_TAG` | auto (internal) | Authoritative CUDA tag (`124`/`128`/`130`) for the host-selected runtime cell. Go `run`/`serve` inject it for CUDA cells, including symbolic v4 fallback keys whose name has no tag syntax; infer uses it to select the torch wheel index and prepare CUDA userland. Normally host-owned; a direct `python -m flashcli_bundle.infer` invocation for a CUDA cell whose key has no tag syntax must set it explicitly. |
| `FLASHCLI_TORCH_INDEX` | auto | Override torch wheel index name (`cu124`/`cu128`/`rocm10.2`). |
| `FLASHCLI_SKIP_CUDA_USERLAND` | `0` | Skip `libcublas`/`libcudart` probing/install (host CUDA userland). |
| `FLASHCLI_SKIP_NATIVE_HOST_ABI` | `0` | Skip host glibc/libstdc++ (`GLIBC_`/`GLIBCXX_`) gate against the selected ELF `.so` (Windows skips the ELF check; `.pyd` files are not ELF). |
| `FLASHCLI_SKIP_PREFLIGHT` | `0` | Skip env-key + native cell + host ABI + CUDA/ROCm preflight (debug only). |
| `FLASHCLI_WEB_DIR` | unset | Serve `flashserver` console assets from this directory instead of the embedded copy (development/customization); `/console/` assets are read from its `console/` subdirectory. |
| `FLASHCLI_AUTO_INSTALL_SYSTEM` | `auto` | Install declared bundle system capabilities (`c-compiler`, `cxx-compiler`, `python-headers`) only as root; `never` disables. |

`run`/`serve`/`pull`/`bundle sync` match the host accelerator against manifest `runtime` keys, verify the selected cell has native extension files (`.so` on Unix, `.pyd` on Windows), check host glibc/libstdc++ on Unix, and ensure CUDA userland (`libcublas`/`libcudart` on Unix; matching `cudart64_*`/`cublas64_*` DLLs discovered from the runtime cell, `torch/lib`, `nvidia/*/bin` (including architecture subdirectories such as `nvidia/cu13/bin/x86_64`), or `CUDA_PATH\bin` on Windows). AMD is detected on native Linux through `amd-smi`/`rocminfo`; AMD WSL and Windows AMD are not supported yet. On Windows+WSL, Intel GPUs are read inside the guest through `/dev/dxg` + DXCore/D3DKMT; the FlashServer-owned WSL install/repair/upgrade provisions and verifies the Intel GPU compute and SYCL runtime from Intel's Ubuntu repositories, and `doctor` reports bridge/Level Zero/SYCL health. `doctor --json` prints the detected `vendor`/`accel`/`runtime_tag` and the resulting `env_key`; on Windows it also resolves `py -3.x` when available. Windows `native-abi`/`native-exec` entries are deferred and fail closed.

For native bundles, host ABI checks parse the ELF `.gnu.version_r` section in-process. `readelf`/`objdump`/`binutils` are not required, and the ABI check itself never runs `apt-get` (so clock drift or a restricted package index cannot block preload). `FLASHCLI_AUTO_INSTALL_SYSTEM` still governs installation of bundle-declared build capabilities such as a C/C++ compiler.

## Weight downloads

Hugging Face:

| Variable | Default | Description |
|----------|---------|-------------|
| `HF_ENDPOINT` | official Hub | Hub endpoint (e.g. `https://hf-mirror.com`). When set, only this endpoint is used. |
| `HF_TOKEN` / `HUGGING_FACE_HUB_TOKEN` | none | Token for gated repos. |
| `FLASHCLI_PREFER_HF_MIRROR` | `0` | Try `hf-mirror.com` before official Hub. |
| `FLASHCLI_NO_MIRROR` | `0` | Disable mirror fallback. |
| `FLASHCLI_SKIP_HF_PROBE` | `0` | Try official Hub without the short reachability probe. |
| `FLASHCLI_HF_RETRY_DELAY` | `5` | Base delay (s) between retries (capped at 60s). |

ModelScope:

| Variable | Default | Description |
|----------|---------|-------------|
| `MODELSCOPE_ENDPOINT` | official | ModelScope API endpoint (manifest `weights.endpoint` overrides). |
| `MODELSCOPE_API_TOKEN` | none | Token for gated models. |

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_SKIP_WEIGHTS` | `0` | Skip weight download/ensure (debug; requires a cached checkpoint). |
| `FLASHCLI_WEIGHTS_SOURCE` | `auto` | Download source for a multi-source weights block (`alternates`): `auto`, `huggingface`, or `modelscope`. `auto` follows `mirror.Enabled()` (on prefers `modelscope`, off prefers `huggingface`); an explicit value must match one of the block's declared sources. Single-source blocks always use their only declared source. No cross-source fallback. |
| `FLASHCLI_WEIGHTS_DOWNLOAD_RETRIES` | `3` | Retry count shared by Hugging Face and ModelScope downloads (resumes partial files); replaces `FLASHCLI_HF_DOWNLOAD_RETRIES` / `FLASHCLI_MS_DOWNLOAD_RETRIES`. |

All sources:

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_DOWNLOAD_CONNECTIONS` | `16` | Parallel TCP connections per large file (`1`–`64`). Large files are split into ranges; HTTP/1.1 is used so each range gets its own connection. |
| `FLASHCLI_DOWNLOAD_CHUNK_MIB` | `4` | Range size for large files. Each range is written to its own part file for resume. |
| `FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB` | `32` | Files at least this size use ranged multi-connection download. Smaller files keep one stream. |
| `FLASHCLI_DOWNLOAD_STALL_SECONDS` | `90` | Abort a file when no bytes arrive for this long; `0` disables the stall watchdog. |
| `FLASHCLI_DOWNLOAD_ACCELERATOR` | `auto` | `auto`/`m314dl` uses the optional m314dl accelerator for large files; `off`/`native` always uses the built-in downloader. |
| `FLASHCLI_DOWNLOAD_ACCEL_MIN_MIB` | `33` | Smallest file that may use the accelerator (kept above m314dl's 32 MiB file/manifest sniff limit). |

### Download accelerator (m314dl)

Large files can be fetched through [m314dl](https://github.com/m314dev/m314dl) (MIT), whose adaptive 4 MiB ranges and 4–64 range connections are faster on some CDNs than a fixed worker pool. It is optional and never required:

```text
FLASHCLI_M314DL_BIN
→ m314dl on PATH
→ ~/.flashcli/tools/m314dl/<version>/m314dl
→ provision: Gitee mirror then upstream GitHub (mirrors on),
  GitHub then Gitee mirror (mirrors off)
→ built-in downloader
```

The host starts `m314dl -rpc` on a loopback port with a random token, submits one job per file (`POST /add`), polls `GET /jobs` for progress, reads the full log from `GET /jobs/{id}` on failure, and stops the job on cancellation. The output stays in the usual `.incomplete` file, so a cancelled run resumes with m314dl and a failed run resumes with the built-in downloader. Every failure falls back to the built-in downloader for that file.

m314dl is **not shipped** with flashcli. Provisioning is pinned to a version, verified against the SHA-256 table in `go/internal/m314dl/m314dl.go` (or the release `checksums.txt` for an unknown version), and cached offline. Maintainers mirror a release with `bash scripts/mirror_m314dl.sh --upload` (Gitee tag `tools-m314dl-v<version>` in the dedicated `aodiansoft/flashcli-tools` repo).

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_M314DL_BIN` | none | Explicit m314dl binary; skips resolution and provisioning. |
| `FLASHCLI_M314DL_VERSION` | `0.3.19` | Version to provision when none is installed. |
| `FLASHCLI_M314DL_BASE` | mirror setting (Gitee↔GitHub) | Comma-separated release bases tried before the built-in order. Each must serve the platform archive and `checksums.txt`. |
| `FLASHCLI_M314DL_SHA256` | pinned | Override the expected SHA-256 of the current platform archive. |
| `FLASHCLI_M314DL_AUTO_INSTALL` | `1` | Set `0` to resolve only (never download m314dl). |

## Bundle venv and Python

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_BUNDLE_PIP_SPEC` | — | Pip spec for `flashcli-bundle[infer]` installed into bundle venvs. Packages set it to the bundled `flashcli_bundle-<version>-py3-none-any.whl[infer]`; a local `…/flashcli-bundle[infer]` source tree also works (it must be writable: pip/uv build it in place). Highest precedence. |
| `FLASHCLI_INSTALL_REPO` / `FLASHCLI_INSTALL_REF` | from `<data home>/install.env` (default `~/.flashcli/install.env`; standalone marker-selected on Windows) | Release-install fallback for `flashcli-bundle[infer]`; release installs pin the ref to the release tag (`v<version>`), any `flashcli` command re-pins it after an upgrade, and source builds write `FLASHCLI_BUNDLE_PIP_SPEC` instead. |
| `FLASHCLI_INSTALL_COMMIT` | from `<data home>/install.env` | Source-build commit (diagnostics; not used for resolution). |
| `FLASHCLI_BASE_PYTHON` | auto | Base interpreter for the bundle venv. |
| `FLASHCLI_PYTHON` | auto | Interpreter used by `bundle validate`'s best-effort serve AST check; falls back to `python3` / `python` / `py`. |
| `FLASHCLI_PY<abi>_BIN` | auto | Pin the interpreter for a `python_abi` (e.g. `FLASHCLI_PY312_BIN`, `FLASHCLI_PY310_BIN`). |
| `FLASHCLI_FORCE_VENV` | `0` | Rebuild the bundle venv. |
| `FLASHCLI_SKIP_VENV_SETUP` | `0` | Skip venv creation/installs (debug; use an existing venv). |
| `PIP_INDEX_URL` / `PIP_TRUSTED_HOST` | — | pip index used when installing into bundle venvs (torch/deps). |

uv installer (Python bundle venvs; uv is **not** shipped, provisioned on demand):

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_VENV_BACKEND` | `uv` | `uv` (required), `pip` (deprecated escape hatch), or `auto` (uv if available, else pip). |
| `FLASHCLI_UV_BIN` | — | Explicit uv binary (highest precedence). |
| `FLASHCLI_UV_VERSION` | latest stable on the index | uv version to provision (when the index is unreachable the host checks the GitHub latest release, then a pinned default). |
| `FLASHCLI_UV_AUTO_INSTALL` | `1` | Allow provisioning uv from the PyPI index. `0` disables. |
| `UV_CACHE_DIR` | `$FLASHCLI_HOME/cache/uv` | uv cache (co-located with `runtimes/` so hardlinks share the heavy layer). |
| `UV_LINK_MODE` | `hardlink` (Unix) | uv link mode; keep hardlinks to avoid duplicating torch/CUDA. The host does not force `hardlink` on Windows (cross-volume/ACL fallback). |
| `UV_INDEX_URL` | `PIP_INDEX_URL` | PyPI index for uv (derived from `PIP_INDEX_URL` when unset). |

Provisioning prefers the configured PyPI index (wheel: `manylinux` on Linux, `win_amd64`/`win_arm64` on Windows) and falls back to the GitHub release tarball (Linux) or zip (Windows). Provisioned uv lives in `$FLASHCLI_HOME/tools/uv/<version>/uv` (or `uv.exe` on Windows); `flashcli cache clean` removes the whole shared-cache group (downloads, base Python, and provisioned uv); `flashcli cache prune` prunes unused cache entries.

The repository test extra includes uv in the dedicated test virtual environment. Acceptance fixtures resolve that executable from the prepared interpreter's scripts directory (with PATH fallback), and pass it plus their prepared Python interpreter to the CLI, so isolated release runs reuse the toolchain instead of downloading another copy. Fixtures also ignore the host `~/.flashcli/mirror.env` and mirror exports; they use only explicit process environment variables (default PyPI), so host mirror state cannot change test results. Release evidence also records the normalized uv version in the environment digest, and `release_toolchain.lock.json` pins it for every release role. This remains test-only: uv is not a runtime dependency and is not shipped in release assets.

Standalone Python provisioning (when the bundle `python_abi` is missing):

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_AUTO_INSTALL_BUNDLE_PYTHON` | `1` | Auto-install python-build-standalone into `$FLASHCLI_HOME/python/`. `0` disables. |
| `FLASHCLI_PYTHON_ROOT` | `$FLASHCLI_HOME/python` | Standalone Python prefix. |
| `FLASHCLI_PYTHON_ENV` | `$FLASHCLI_HOME/python-runtime.env` | Env file written with `FLASHCLI_PY<abi>_BIN=…`. |
| `FLASHCLI_PYTHON_MIRROR_BASE` | `https://gitee.com/aodiansoft/flashcli-tools/releases/download/tools-python-standalone-v%s` | Gitee tools mirror (`%s` is the python-build-standalone tag). Point at a private mirror if needed; it must serve `python-standalone.json` with a `sha256` for every tarball. |
| `FLASHCLI_PYTHON_STANDALONE_TAG` | `20260602` | python-build-standalone tag. |
| `FLASHCLI_PYTHON_STANDALONE_GITHUB_API` | `https://api.github.com` | Upstream release API. |
| `FLASHCLI_PYTHON_STANDALONE_GITHUB_REPO` | `astral-sh/python-build-standalone` | Upstream release repository. |

Resolution order for a bundle's `python_abi`: `FLASHCLI_PY<abi>_BIN` → `$FLASHCLI_HOME/python/<3.x>/bin` (Windows: `$FLASHCLI_HOME/python/<3.x>/python.exe`) → matching `python3.12` on `PATH` (Windows also resolves the `py -3.x` launcher and `python.exe`) → `FLASHCLI_BASE_PYTHON` → auto-install from the **Gitee tools mirror then GitHub** (mirrors on) or **GitHub then the Gitee tools mirror** (mirrors off), verified with SHA256SUMS. A system interpreter of the exact minor version avoids the download entirely; Ubuntu 24.04 normally satisfies `python_abi=312`.

## Behavior and upgrade

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_QUIET` | `0` | Less output from `run`/`serve`/`pull`/`sync`. |
| `FLASHCLI_VRAM_HEADROOM_MIB` | `512` | Free VRAM reserved on top of a bundle's `resources.min_vram_mib` by the flashserver scheduler. Bundles without a declared `min_vram_mib` reserve at least 6144 MiB instead; an explicit `0` disables the reservation. Ignored when the config file sets a positive `vram_headroom_mib`. |
| `FLASHCLI_GO_RELEASE_API` | GitHub release API; Gitee when mirror mode is on | Override the release metadata API used by `flashcli upgrade`. |

## flashserver and app helpers

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_BIN` | unset (removed for FlashServer) | Legacy launcher override only. `flashserver` now starts model children by re-executing itself with the internal `modelserve` subcommand; it never locates a `flashcli` binary. |
| `FLASHCLI_SETUP_PYTHON` | usable `python3` / `python` (or Windows `py -3`) | Interpreter (Python 3.9+) used to run application `setup.scripts`; automatic discovery skips non-working shims such as the Windows Store alias, while an explicit unusable value is rejected with an error. Set it when the daemon's default interpreter cannot run the script. |

## Mirrors (China-friendly)

`install.sh --mirror` and the Windows/Linux FlashServer setup write `~/.flashcli/mirror.env` by default; the Go host loads it at startup (`mirror.Apply`), so it applies to bundle venv pip, HF weight downloads, multi-source weight selection when `FLASHCLI_WEIGHTS_SOURCE=auto` (on prefers ModelScope, off prefers Hugging Face), and GitHub downloads. The desktop toggle rewrites/removes the same file.

| Variable | Default | Description |
|----------|---------|-------------|
| `FLASHCLI_USE_MIRROR` | `0` | Force mirror mode on. |
| `FLASHCLI_NO_MIRROR` | `0` | Force mirror mode off (wins over `mirror.env`). |
| `PIP_INDEX_URL` | (unset) | pip index for bundle venvs; `--mirror` defaults to Aliyun. |
| `PIP_TRUSTED_HOST` | (unset) | Matching trusted host. |
| `HF_ENDPOINT` | (unset) | Hugging Face endpoint; `--mirror` defaults to `https://hf-mirror.com`. |
| `FLASHCLI_GIT_PROXY` | (unset) | GitHub proxy prefix; `--mirror` defaults to `https://gh-proxy.com/`; `0` disables. |
| `FLASHCLI_PREFER_HF_MIRROR` | `0` | Prefer hf-mirror before official Hub. |

`~/.flashcli/mirror.env` (written by `--mirror`): `FLASHCLI_USE_MIRROR=1`, `PIP_INDEX_URL`, `PIP_TRUSTED_HOST`, `HF_ENDPOINT`, `FLASHCLI_PREFER_HF_MIRROR=1`, `FLASHCLI_GIT_PROXY`. PyTorch wheels resolve to `https://mirror.sjtu.edu.cn/pytorch-wheels/<cu>/` in mirror mode (else `download.pytorch.org/whl`). The mirror must expose a PEP 503 index (project pages like `/cu128/torch/`); Aliyun's flat `pytorch-wheels` listing is not usable as `pip --index-url`.

Installer flags: `--mirror` / `--gitee` (also Gitee source), `--pip-mirror NAME` (`tuna|aliyun|tencent|ustc|huawei|pypi`), `--pip-probe` (benchmark PyPI mirrors), `--no-mirror` / `--global` (disable), `--github` (GitHub source).

## Bundle entry environment variables (engine / script)

Injected in the **bundle venv infer process** before the entry runs. Third-party entries should rely only on the names below; other `FLASHCLI_*` values are internal.

### Script mode (`entry.*.mode: "script"`)

| Variable | Required | Description |
|----------|----------|-------------|
| `FLASHCLI_CHECKPOINT` | yes | Main weights directory (absolute, validated). |
| `FLASHCLI_BUNDLE_ROOT` | yes | Bundle root (absolute). |
| `FLASHCLI_PRESET` | yes | Bundle ref string. |
| `FLASHCLI_EXTRA_WEIGHT_<KEY>` | no | One per manifest `extra_weights` key (uppercased; non-alphanumeric → `_`). |
| `FLASHCLI_CACHE_DIR` | no | Absolute derived runtime-cache directory, injected when the manifest declares `runtime_cache` (absent on older hosts). |
| `FLASHCLI_CACHE_CAPACITY_BYTES` | no | Manifest `runtime_cache.capacity_bytes` (decimal string), when declared. |

### Engine mode (default)

| Source | Description |
|--------|-------------|
| manifest **`env`** | Applied before the entry; `{bundle_root}`, `{models_dir}`, `{cache_dir}` placeholders are expanded. |
| **`FLASHCLI_CACHE_DIR`** / **`FLASHCLI_CACHE_CAPACITY_BYTES`** | Host-injected derived runtime cache directory and declared budget when the manifest declares `runtime_cache`. |
| **`post_pull`** | e.g. `FLASH_RT_PALIGEMMA_TOKENIZER`. |
| **`--mtp-checkpoint`** | Sets `FLASHRT_QWEN36_MTP_CKPT_DIR`. |

Engine mode does **not** set `FLASHCLI_CHECKPOINT` (weights are passed to `RunEngine.load(...)`).

### Runtime cache (conditional manifest block)

When `defaults.runtime_cache` (v4 only) declares `capacity_bytes`, the host creates `$FLASHCLI_MODELS_DIR/derived/<bundle-cache-key>/` per bundle ref/version and injects it as `FLASHCLI_CACHE_DIR`. Only rebuildable model-derived preprocessing artifacts belong there (never generated outputs or persistent job stores); the bundle owns all internal files and cleanup, MUST skip regeneration on a valid cache hit, and MUST persist reusable startup artifacts when it declares the block ([bundle_publish_standard.md](bundle_publish_standard.md) §4.7). The host only measures its size, checks free space for `max(0, capacity_bytes - current_bytes)` at admission, and reports `over_capacity` as a warning when actual usage exceeds the budget (never as a rejection or automatic eviction). `native-exec` gets the same env vars and `{cache_dir}`/`{cache_capacity_bytes}` placeholders in command args and `native.env`; `native-abi` gets `{cache_dir}`/`{cache_capacity_bytes}` in config. See [bundle_publish_standard.md](bundle_publish_standard.md) §3.4.3.

## Infer / serve (bundle venv)

| Variable | Default | Description |
|----------|---------|-------------|
| `HF_HUB_OFFLINE` | `1` (set by host) | Blocks Hub network access during inference. |
| `TRANSFORMERS_OFFLINE` | `1` (set by host) | Same for `transformers`. |
| `HF_DATASETS_OFFLINE` | `1` (set by host) | Same for `datasets`. |
| `FLASHCLI_SERVE_LOG_LEVEL` | `INFO` | Application log level for `flashcli serve`. |
| `FLASHCLI_UVICORN_LOG_LEVEL` | `info` | Uvicorn access/error level. |
| `FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` | `30` | How long a request waits for a free inference slot before `429` (`0` = fail immediately when busy). flashserver injects its `inference_wait_seconds` (default `30`) when it starts a resident. |
| `FLASHCLI_SERVE_QUEUE_MAX` | `16` | Bound on tasks waiting for an inference slot; a full queue returns `429 queue_full`. flashserver injects `inference_queue_max` when it starts a resident. |
| `FLASHCLI_SERVE_DRAIN_SEC` | `10` | On shutdown, how long the serve host waits for running gated tasks before exiting. |

## Internal (do not rely on in entry code)

| Variable | Description |
|----------|-------------|
| `FLASHCLI_RUNTIME_ID` | Runtime id at re-exec. |
| `FLASHCLI_IN_BUNDLE_VENV` | `1` in the infer subprocess. |
| `FLASHCLI_BUNDLE_ROOT` | Bundle root at re-exec. |
| `FLASHCLI_STARTUP_T0_MS` | Host `flashcli serve` start time (Unix ms); the infer process reports `total_ms` from it in its startup line. |
| `VIRTUAL_ENV` | Bundle venv (Python standard). |
| `LD_LIBRARY_PATH` | Extended with the venv nvidia lib dirs (`cuda`) |

## Dependency layers (pip)

| Layer | Where installed | Package / source |
|-------|-----------------|------------------|
| Host CLI | PATH | Go binary (`go/`, `install.sh`) |
| Protocol | build/dev + bundle venv | `flashcli-bundle` (`dependencies = []`) |
| Infer runtime | bundle venv | `flashcli-bundle[infer]` |
| Model stack | bundle venv | `flashcli-bundle.json` → `python_dependencies` |

The Go host never imports Python infer code. Bundle venv **must not** `pip install flashcli`.

## Related docs

- [README.md](../README.md) — quick start and cache layout
- [architecture.md](architecture.md) — host / protocol / infer flow
- [bundle_execution_abi.md](bundle_execution_abi.md) — execution backends (`entry.kind`)
