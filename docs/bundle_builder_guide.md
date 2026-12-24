# Bundle build and release guide

<p align="right"><strong>English</strong> · <a href="bundle_builder_guide.zh-CN.md">简体中文</a></p>

> **Maintainer doc.** Entry point: [CONTRIBUTING.md](../CONTRIBUTING.md). External publish contract (manifest / entry / `.so` / FlashHub layout): [bundle_publish_standard.md](bundle_publish_standard.md).

For **Model Bundle maintainers**: environment setup, local dev, matrix builds, validation, FlashHub upload, and ref updates.

---

## 1. Roles

| Role | Goal | Install |
|------|------|---------|
| **Bundle builder** | Edit `run.py` / manifest, compile FlashRT, publish | `./install.sh --from-source` (Go host) + `pip install -e ./flashcli-bundle` + FlashRT + GPU |
| **End user** | `flashcli run <ref>` | `install.sh` / `auto_install.sh` (Go binary; bundle venv gets `flashcli-bundle[infer]` on demand) |

Python entry code imports **`flashcli_bundle` only** — never the `flashcli` CLI package:

```python
from flashcli_bundle.context import active_bundle
from flashcli_bundle.options import option_value, run_option_defaults
from flashcli_bundle.protocol import ChatRequest, RunEngine
from flashcli_bundle.preset import Preset
```

Native-only bundles have no Python entry at all (see §5).

---

## 2. Recommended environment (mirrors)

### Hardware

| Bundle | GPU | CUDA userland | Notes |
|--------|-----|---------------|-------|
| `pi05_libero` | SM120 (Blackwell) | **cu130 only** | per-environment root (`sm120-cu130-linux-x86_64-py312/`) |
| `higgs_audio` | SM120 (Blackwell) | **cu130 only** | Python 3.10 |

### Software

- **OS**: Linux x86_64
- **Docker + NVIDIA Container Toolkit** (matrix releases run in containers)
- **Go ≥ 1.24** (host CLI); bundle venvs pin their own `python_abi`
- **Windows CLI / Windows Python bundles**: releases publish `flashcli-windows-amd64.exe`.
  Windows Python bundles use `...-windows-x86_64-py{PY}` cells with `.pyd` extensions and
  `venv\Scripts\python.exe`. Existing bundles under `bundles/` stay Linux-only and keep
  their POSIX shell build scripts; a dedicated in-repo Windows bundle example/MSVC build
  flow is not planned in this delivery, although shared pack/manifest helpers accept
  Windows cells.

### Restricted network (mirrors)

```bash
# 1) install flashcli (Gitee + mirrors)
curl -fsSL https://gitee.com/aodiansoft/flashcli/raw/main/install.sh | sh -s -- --mirror

# 2) or build from source (Go/git; the script auto-installs)
curl -fsSL https://gitee.com/aodiansoft/flashcli/raw/main/install.sh | sh -s -- --from-source

# 3) Hugging Face weights (pull/run)
export HF_ENDPOINT=https://hf-mirror.com

# 4) bundle venv pip (torch/runtime)
export PIP_INDEX_URL=https://mirrors.aliyun.com/pypi/simple/
export PIP_TRUSTED_HOST=mirrors.aliyun.com
```

Matrix container images are declared per bundle in `release-matrix.env` (e.g. `nvcr.io/nvidia/pytorch:25.10-py3`).

---

## 3. Workspace

```text
workspace/
├── flashcli/                 # this repo
│   ├── flashcli-bundle/      # protocol + infer package
│   ├── go/                   # Go host CLI
│   ├── bundles/<name>/       # bundle sources
│   └── scripts/release_bundle.sh
└── FlashRT/                  # inference kernel (auto-cloned by release; build input only)
```

```bash
git clone https://github.com/aodianyun/flashcli.git   # or Gitee
cd flashcli
./install.sh --from-source        # Go host
pip install -e ./flashcli-bundle  # protocol (local dev/tests)
flashcli doctor
flashcli models list
```

---

## 4. Bundle directory

Python bundle (example `bundles/pi05_libero/`):

```text
pi05_libero/
├── flashcli-bundle.json                  # author manifest (see §4.1)
├── sm120-cu130-linux-x86_64-py312/      # environment runtime directory
│   ├── run.py                           # entry.run → main
│   ├── _pi05_compat.py                  # bundle-private helper
│   ├── flash_rt/                        # FlashRT Python tree (optional)
│   ├── flash_rt_kernels-...so
│   └── flash_rt_fa2-...so
├── release-matrix.env                   # SM / CUDA / py ABI / pack files
├── _bundle_build.sh                     # cmake + build logic
├── build.sh                             # local single-env build
├── release.sh                           # → scripts/release_bundle.sh
└── dist/                                # publish tree
```

Native-only bundles (`defaults.entry.kind = native-abi|native-exec`) omit `run.py` / `flash_rt/` and place their C libraries in the declared runtime directory (for example `runtime/<runtime-dir>/substrate/`).

`flash_rt/` is optional for Python bundles. Each environment's `runtime` path is arbitrary; the root `runtime/<runtime-dir>/` layout is a convention, not a host requirement. For per-environment isolation, set `runtime` to the whole environment directory and put `run.py`, helpers, optional `flash_rt/`, and `.so` files directly there. Files outside every declared runtime directory are common and are downloaded for all environments. See [bundle_publish_standard.md](bundle_publish_standard.md) §2.3.

### 4.1 Manifest essentials (format_version 4)

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "pi05_libero",
  "description": "Pi0.5 LIBERO VLA",
  "defaults": {
    "python_abi": "312",
    "resources": { "min_vram_mib": 12288 },
    "run_options": [ "…" ],
    "python_dependencies": { "torch": { "package": "torch", "index": "auto" } },
    "weights": { "source": "huggingface", "repo": "org/model", "revision": "0123456789abcdef0123456789abcdef01234567" }
  },
  "environments": {
    "sm120-cu130-linux-x86_64-py312": {
      "runtime": "sm120-cu130-linux-x86_64-py312",
      "entry": {
        "run": {
          "module": "sm120-cu130-linux-x86_64-py312.run",
          "attr": "main",
          "mode": "script"
        }
      }
    }
  }
}
```

- `defaults` and `environments` are required. Entry may be defined in `defaults.entry` or per environment under `environments.<key>.entry`.
- `runtime` is required for native environments; Python/CPU environments may omit it.
- Multiple environments may point to the same runtime directory. Fallback entries use `match` (no `priority`); equal-specificity overlapping fallbacks fail `bundle validate`.
- `protocol_version` must equal the installed `flashcli-bundle` `PROTOCOL_VERSION` (currently **1**).
- One bundle = one model + one implementation. Do not use `variants`, `backends`, or `entries`; split bundles instead.
- `run_options` / `serve_options` are the single source of CLI flags + defaults; read them via `run_option_defaults()` — never hardcode.
- Native kinds add `runtime_abi_version` / `exec_protocol_version` and a `native` block (see [bundle_execution_abi.md](bundle_execution_abi.md)).
- Published `dist/flashcli-bundle.json` also carries generated `build.sources[]`; `flashcli models show <ref>` prints them.
- Pin every `weights` / `extra_weights` revision to a full commit SHA; never publish `main`/`master`/branch/tag.
- Optional `weights.alternates` is a single object with the complementary hub (`huggingface` ↔ `modelscope`, one each, format_version 4 only); pin each side and verify both sources are pullable before publishing. Cache directories are per actual source and local cache is checked across all declared sources first.
- `defaults.runtime_cache.capacity_bytes` (v4 only) declares the disk budget for a bundle-owned derived cache; the host injects `FLASHCLI_CACHE_DIR` / `{cache_dir}`. It is required when load/startup has reusable preprocessing artifacts: write only reusable model-derived preprocessing artifacts there (never generated outputs or persistent job stores), load them on cache hit and skip regeneration, keep derived artifacts out of `dist/`, and continue without persistence when `FLASHCLI_CACHE_DIR` is absent on older hosts (see [bundle_publish_standard.md](bundle_publish_standard.md) §3.4.3 and §4.7).

Full field reference: [bundle_publish_standard.md](bundle_publish_standard.md).

---

## 5. Local dev loop (single env, no matrix)

**Goal:** build one env's native libs on the host GPU and iterate on the entry.

### Step A — build native

```bash
cd flashcli
export FLASHRT_REPO=/path/to/FlashRT   # optional; the script can clone it
bash bundles/pi05_libero/build.sh --repo-root "$FLASHRT_REPO" -j "$(nproc)"
```

Python bundles stage FlashRT pybind extensions and `flash_rt/` into the declared environment runtime directory.
Existing bundle build scripts are Linux/POSIX-shell only. A dedicated in-repo Windows bundle example is not planned in this
delivery; the shared helpers accept `windows` cells with `.pyd` artifacts built on Windows with
MSVC/clang-cl (not WSL/Linux).
Native bundles build the Python-free C libraries (e.g. FA2 raw → `flashrt_exec`/producer → Nexus) and stage them under `runtime/<runtime-dir>/substrate/`.

### Step B — validate manifest + layout

```bash
export BUNDLE="$(pwd)/bundles/pi05_libero"
flashcli bundle validate "$BUNDLE"
```

### Step C — pull weights + smoke

```bash
export HF_ENDPOINT=https://hf-mirror.com
flashcli pull "$BUNDLE"
flashcli run "$BUNDLE" --prompt "pick up the red block" --image /path/to/base.jpg
flashcli run "$BUNDLE" --help
```

`kind=python` syncs → creates the bundle venv → installs torch + `flashcli-bundle[infer]` → re-execs the entry
(Windows: `venv\Scripts\python.exe`). `native-exec`/`native-abi` skip the venv and drive the native backend directly
on Linux; on Windows those native lanes fail closed.

V4 serve locally:

```bash
export BUNDLE="$(pwd)/bundles/qwen3_vl_8b_nvfp4"
flashcli serve "$BUNDLE" --host 127.0.0.1 --port 8000
```

---

## 6. Release pipeline

One command from the repo root builds and packs the **current host environment only**:

```bash
bash scripts/release_bundle.sh --bundle pi05_libero --clean
```

Equivalent to `cd bundles/<name> && bash release.sh --clean`. It runs the bundle's `build.sh`, then packs only the staged, manifest-declared runtime directory. Pass `--matrix` for the full Docker/multi-CUDA matrix release.

### Script stages

| Stage | Action | Output |
|-------|--------|--------|
| 1. Read `release-matrix.env` | SM, CUDA tags, Python ABI, Docker images, pack files | matrix dims |
| 2. Ensure FlashRT | clone/update `../FlashRT` (`FLASHRT_REPO` overrides) | source |
| 3. Current-env build | `build.sh` (or `_bundle_build.sh` via `--matrix`) | current native libs |
| 4. Write runtime directory | manifest-declared runtime dir for the current env (examples use `runtime/<runtime-dir>/`) | native artifacts |
| 5. `pack.sh` | copy entry tree + current runtime cell, refresh manifest | `dist/` |
| 6. Validate | ABI / layout / manifest options / protocol | exit on failure |

Full matrix (opt-in):

```bash
bash scripts/release_bundle.sh --bundle pi05_libero --matrix --clean
```

`--clean` removes `lib/`, `dist/`, `.build*` to avoid stale caches. `pack.sh` also accepts `--all-envs` / `--verify-matrix` for a full matrix pack,
and `--os-name windows --arch x86_64` for Windows `.pyd` cell verification. Matrix verification follows the runtime paths declared in the manifest, so both the conventional root `runtime/<env-key>/` layout and per-environment roots are verified.

### Background run + logs

```bash
bash scripts/run_bg.sh --name release-pi05 -- bash scripts/release_bundle.sh --bundle pi05_libero --clean
bash scripts/run_bg.sh --name release-pi05 --tail
```

### Output directory

```text
bundles/pi05_libero/dist/
├── flashcli-bundle.json
└── sm120-cu130-linux-x86_64-py312/
    ├── run.py
    ├── _pi05_compat.py
    ├── flash_rt/
    ├── flash_rt_kernels-...so
    └── flash_rt_fa2-...so
```

**Keep `dist/` minimal.** Do not ship `build.sh`, `.build*/`, tests, refs, caches, or unused FlashRT models/frontends. Build scripts must stage a minimal publish tree (including `flash_rt/` when present); `pack` copies only `RELEASE_PACK_FILES` + the selected runtime cell.

---

## 7. Pre-publish checklist

- [ ] `flashcli bundle validate bundles/<name>` passes
- [ ] `format_version: 4`, `protocol_version: 1`
- [ ] `dist/` contains every runtime directory declared by `environments`
- [ ] `dist/flashcli-bundle.json` carries `build.sources[]`
- [ ] Every `weights` / `alternates` / `extra_weights` revision is a full immutable commit SHA
- [ ] When `alternates` is declared, both complementary hubs were pulled successfully with `FLASHCLI_WEIGHTS_SOURCE=<source>`
- [ ] Smoke `flashcli run` / `serve` on the target GPU
- [ ] Bundles with large prepared weights (MoE, larger than VRAM): warm and cold startup measured and recorded in the README per [bundle_publish_standard.md](bundle_publish_standard.md) §4.8
- [ ] `dist/` is minimal: no dev artifacts, tests, refs, caches, unused model/frontend modules, or weights

---

## 8. Upload to FlashHub

1. Upload the whole **`dist/`** tree to FlashHub.
2. Note the pinned ref, e.g. `flashcli-bundle/pi05_libero:1.0.6`.
3. Update the ref in the bundle `README.md` / `BUILD.md`, e.g. `flashcli-bundle/pi05_libero:1.0.6`.
4. Users sync it with `flashcli run <ref>` or `flashcli bundle sync <ref>`.

---

## 9. Matrix summary

| | pi05_libero | higgs_audio |
|---|---|---|
| SM | 120 | 120 |
| CUDA | **130 only** | **130 only** |
| python_abi | 312 | 310 |
| entry | run | run |
| Docker cu124 | — | — |
| Docker cu130 | 25.10-py3 | 25.10-py3 |

Details: [runtime_matrix.md](runtime_matrix.md).

---

## 10. Adding a new bundle

1. Copy `bundles/pi05_libero/` or `bundles/higgs_audio/`.
2. Write `flashcli-bundle.json` (`protocol_version: 1`) and the entry (`run.py` / `serve.py`, or a native block).
3. Write `release-matrix.env` and `_bundle_build.sh`.
4. `build.sh` + `flashcli bundle validate` + smoke `run` / `serve`.
5. `release_bundle.sh --clean` → upload `dist/` → update pinned refs in docs.


### 10.1 Bundle README / BUILD standard

Every bundle directory MUST contain the English + Chinese pair:

- `README.md` / `README.zh-CN.md` — user-facing FlashHub documentation.
- `BUILD.md` / `BUILD.zh-CN.md` — maintainer build/release documentation.

`README` structure (use `bundles/pi05_libero/README.zh-CN.md` as the reference):

1. `# <Model display name>`.
2. Language switch (`English · 简体中文`).
3. Short model overview and capabilities.
4. Metadata table: `Ref`, `Weights`, `GPU`, `CUDA`, `Python`, `Capabilities`.
5. Inputs / outputs and a short weights-download note.
6. `## Run` with real commands and the pinned ref.
7. `## Serve` when `entry.serve` exists.
8. `## Parameters` generated from manifest `run_options` / `serve_options`.
9. Link to `BUILD.md`.

`BUILD` structure:

1. `# <bundle> — build & smoke test`.
2. Language switch.
3. Maintainer workflow summary and `Requires`.
4. Host / FlashRT setup.
5. `## 1. Build` with the exact `build.sh` command and outputs.
6. `## 2. Pack` (`pack.sh` / `pack_bundle.sh` output tree).
7. `## 3. Validate`.
8. `## 4. Smoke test` with real `run` / `serve` commands.
9. `## 5. Publish` with the pinned FlashHub ref.
10. Troubleshooting table.

Rules:

- Documentation describes the **v4 manifest** only (`defaults` / `environments`).
- Use exact refs and exact default values from `flashcli-bundle.json`.
- Do not include `@variant`, v3 `runtime` maps, or stale local paths.
- Do not copy build implementation into `README`; keep it in `BUILD`.
- Keep English and Chinese mirrors structurally identical.

---

## 11. Troubleshooting

| Symptom | Fix |
|---------|-----|
| `protocol_version` mismatch | update the host `pip install -e ./flashcli-bundle`; manifest `protocol_version: 1` |
| run still uses an old bundle | compare `runtime_id`/`repo` in output with `flashcli doctor`; `flashcli bundle sync <ref> --force` |
| bundle venv missing `flashcli_bundle` | delete `~/.flashcli/runtimes/<id>/` and rerun; or trigger a rebuild |
| bundle venv missing `flashcli-bundle` | set `FLASHCLI_BUNDLE_PIP_SPEC=/path/to/flashcli-bundle[infer]` or `~/.flashcli/install.env` `FLASHCLI_INSTALL_REPO/REF`; never `pip install flashcli` |
| Windows `native-exec`/`native-abi` fails | Windows native lanes are deferred; use a Python bundle (`entry.kind = python`) |
| Weight download fails | Retry the selected source; for HF use `export HF_ENDPOINT=https://hf-mirror.com`, or pick the declared hub with `FLASHCLI_WEIGHTS_SOURCE=modelscope|huggingface`, then `flashcli pull` |
| `NativeEnvironmentNotSupportedError` | ensure the manifest has this host's env key; `flashcli bundle sync <ref> --force` |
| qwen build fails on cu124 | qwen is cu130-only; use the 25.10-py3 container |

---

## 12. Related docs

| Doc | Contents |
|-----|----------|
| [bundle_publish_standard.md](bundle_publish_standard.md) | **External** publish contract: manifest, entry, `.so`/`.pyd`, FlashHub layout |
| [bundle_execution_abi.md](bundle_execution_abi.md) | `entry.kind` backends + native contracts |
| [model_bundle_standard.md](model_bundle_standard.md) | bundle ref syntax + runtime flow |
| [architecture.md](architecture.md) | host CLI vs bundle venv |
| [environment.md](environment.md) | environment variables |
| [CONTRIBUTING.md](../CONTRIBUTING.md) | PR / git rules |
| [flashcli-bundle/README.md](../flashcli-bundle/README.md) | protocol package API |
