# flashcli

**English** · [简体中文](README.zh-CN.md)

**Production CLI for shipping [FlashRT](https://github.com/flashrt-project/FlashRT) inference.**

One install, one bundle ref — flashcli resolves the right native runtime for your GPU, fetches a versioned **Model Bundle** from FlashHub, installs its Python dependencies, caches weights, and runs **`run`** (inference) or **`serve`** (OpenAI/Anthropic-compatible HTTP) without hand-wiring FlashRT, CUDA tags, or pip matrices.

```bash
# Linux: default
curl -fsSL https://cli.flashhub.top/flashcli/install | sh
# Linux: Mainland China mirror
curl -fsSL https://gitee.com/aodiansoft/flashcli/raw/main/install.sh | sh -s -- --mirror
flashcli doctor
flashcli run flashcli-bundle/<name>:<version>
```

---

## Bundles

All supported models and hardware live on **[FlashHub](https://flashhub.top)** — browse there and use the ref shown on each bundle page. GPU/CUDA/Python requirements, capabilities, and the `run` / `serve` commands and options are documented on the bundle page and its `README.md` (index: [bundles/](bundles/README.md)).

Ref syntax: `flashcli-bundle/<name>:<version>` (FlashHub) or `bundles/<name>` (local dev; the directory must contain `flashcli-bundle.json`). Details: [model_bundle_standard.md](docs/model_bundle_standard.md). Run `flashcli --help` for the full command list.

---

## News

| Month | What's new |
|-------|------------|
| **2026-12** | **FlashHub model ids in the gateway** — every external interface uses `namespace/model` ids; `/v1` and management operations reject internal bundle refs (the model list exposes one as display-only `bundle_ref`); the model list merges the device-selected FlashHub catalog with local models, while model-id resolution is local-first (cached models win; FlashHub is queried only on a real miss or explicit resync); an internal `device_id` is a persistent per-installation identity (initialized once from host/GPU facts or injected on Windows, unchanged by environment changes, with an explicit refresh command/API/desktop action) and is never sent in inference requests (only the loopback-only `/api/v1/device-info` returns it for the desktop diagnostics dialog) |
| **2026-11** | **FlashServer** — resident scheduler and OpenAI/Anthropic gateway (`/v1`) with on-demand model start/stop, leases, VRAM-aware placement, a local console, live `/api/v1/ws` state, and per-model startup parameters; a dedicated `flashserver_ubuntu` WSL2 distro plus a Windows installer; `cache clean` / `bundle clean` split and a host layer shared by the CLI and the daemon |
| **2026-10** | **Go-only host** — one static binary (the Python host is gone); **native-exec** / **native-abi** backends run bundles **without Python**; the synced bundle tree and weights cache are **shared across environments** |
| **2026-06** | Production-grade **Qwen3.6 chat serving** — faster real-world replies (early stop on end-of-text), true streaming, longer outputs, and a lighter install path for HTTP + inference |
| **2026-05** | **Qwen NVFP4 on Blackwell (SM120)** on FlashHub — one-command `run` and OpenAI-compatible `serve`; reproducible multi-env release bundles |

Full history: `git log`.

---

## Getting started

### Install the host (`flashcli`)

The standalone CLI installer uses one URL and selects the native script by platform (the company Nginx endpoint serves `install.ps1` / `install.sh`):

Default (global sources):

```powershell
# Windows PowerShell
irm https://cli.flashhub.top/flashcli/install | iex
```

```bash
# Linux
curl -fsSL https://cli.flashhub.top/flashcli/install | sh
```

Mainland China mirror (same installer URL, Gitee release and domestic package mirrors):

```powershell
# Windows PowerShell (Mainland China mirror)
$env:FLASHCLI_USE_MIRROR='1'; irm https://cli.flashhub.top/flashcli/install | iex
```

```bash
# Linux (Mainland China mirror)
curl -fsSL https://gitee.com/aodiansoft/flashcli/raw/main/install.sh | sh -s -- --mirror
```

The Windows command enables mirror mode in the current PowerShell session before running the same unified installer URL. The installer prefers Gitee for release assets, then persists `mirror.env` in the install root so later downloads (pip, Hugging Face, GitHub tools, releases) use domestic mirrors. Do not pass `-Mirror`/`--mirror` with the default commands; the flags are not needed for the default global sources.

It downloads `flashcli-<os>-<arch>`, the versioned `flashcli_bundle-*.whl`, and `sha256sums.txt`, verifies sha256, and installs one root directory: `<root>/bin` holds the binary, wheel, and standalone marker while model data lives under the same root. Defaults are `%LOCALAPPDATA%\flashcli` on Windows and `~/.flashcli` on Linux. `-InstallDir`/`-HomeDir` (Windows) and `--dir`/`--home` (Linux) are optional. Only the standalone CLI is added to PATH. Use `flashcli uninstall` to remove the program (keeping data) or `flashcli purge` to remove program and data; both ask for interactive confirmation by default, and `-y`/`--yes` skips the prompt for non-interactive use. `-Mirror`/`--mirror` selects the Gitee mirror; Linux also keeps `--from-source`. Legacy releases without a wheel fall back to the previous `install.env` git source.

The standalone CLI is independent of flashserver/desktop packages, which no longer ship a `flashcli` command. For the older Linux reachability wrapper see `auto_install.sh`; new installs should use the unified URL above.

**From source (developers)**

```bash
git clone https://github.com/aodianyun/flashcli.git && cd flashcli
bash scripts/build_go.sh
```

Build targets, tests, and packaging: [CONTRIBUTING.md](CONTRIBUTING.md#binaries-and-the-desktop-client). The host is a static Go binary (no Python host); bundle venvs still get `flashcli-bundle[infer]` on demand (source: [flashcli-bundle/](flashcli-bundle/)).

### Preflight

```bash
flashcli doctor
flashcli models show flashcli-bundle/<name>:<version>   # cached paths + native matrix vs this GPU
flashcli du                                            # disk usage by cache area
```

### Run and serve

```bash
flashcli run   flashcli-bundle/<name>:<version> [OPTIONS]        # inference
flashcli serve flashcli-bundle/<name>:<version> --port 8000      # OpenAI/Anthropic-compatible HTTP

curl -N http://127.0.0.1:8000/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{"model":"<model-id>","messages":[{"role":"user","content":"Hello"}],"max_tokens":512,"stream":true}'
```

First run syncs the FlashHub runtime, creates the bundle venv, installs the torch stack, and pulls weights. The host records the expected weight file set before downloading, resumes interrupted downloads, and verifies it offline on later runs. Model-specific flags, defaults, and examples are in each bundle [README](bundles/README.md).

**Local dev bundle** (rebuilt from FlashRT, not FlashHub) — build steps are in [bundles/README.md](bundles/README.md) and each bundle's `BUILD.md`:

```bash
flashcli run bundles/pi05_libero --prompt "pick up the red block"
```

### Local server (`flashserver`)

Run models as a resident local service with a browser console, HTTP API, and a Windows/Linux desktop client:

```text
flashcli-desktop-setup-windows-amd64.exe    Windows desktop + shared runtime
flashcli-desktop-linux-amd64.deb            Linux desktop + shared runtime
```

Third-party applications can embed the shared runtime with the `flashserver-embed-*` packages. See [docs/release_assets.md](docs/release_assets.md).

Then open `http://localhost:8790/`. Overview: [docs/flashserver.md](docs/flashserver.md) · install/ops: [docs/flashserver_install.md](docs/flashserver_install.md) · desktop client: [docs/flashserver_desktop.md](docs/flashserver_desktop.md) · API: [docs/flashserver_api.md](docs/flashserver_api.md).

---

## Documentation

| Role | Read in order |
|------|----------------|
| **End user** | This README (install + run) → [cli_guide.md](docs/cli_guide.md) → bundle [README](bundles/README.md) → [environment.md](docs/environment.md) |
| **Integrator** | [FlashHub](https://flashhub.top) → [model_bundle_standard.md](docs/model_bundle_standard.md) — bundle ref syntax |
| **Bundle author** | [bundle_publish_standard.md](docs/bundle_publish_standard.md) → [flashcli-bundle/README.md](flashcli-bundle/README.md) |
| **Desktop / local server** | [flashserver.md](docs/flashserver.md) — Windows/Linux installers, desktop client, local console, HTTP API ([openapi.yaml](go/internal/server/openapi.yaml)) |

How the host, bundle venv, and FlashHub sync work: [architecture.md](docs/architecture.md). Full index: [docs/README.md](docs/README.md).

---

## Contributing & license

Contributions welcome — see [CONTRIBUTING.md](CONTRIBUTING.md).

**License**: Apache-2.0 ([`pyproject.toml`](pyproject.toml))
