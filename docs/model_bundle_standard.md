# Model Bundle — bundle ref and runtime flow

**English** · [简体中文](model_bundle_standard.zh-CN.md)

For **integrators** wiring bundle refs to FlashHub. Full manifest / entry / `.so`/`.pyd` spec → **[bundle_publish_standard.md](bundle_publish_standard.md)**.

## Discovering bundles (FlashHub)

Published Model Bundles live on **[FlashHub](https://flashhub.top)**. Pick a repo/version there, then pass its ref to flashcli. There is **no bundled catalog file** in the flashcli repo.

`flashcli models list` shows **locally cached** bundles by bundle ref (`namespace/bundle:version`) with bundle/runtime/weights disk usage, derived runtime-cache size/capacity (marked when over capacity), and shared-weight markers (after `run`, `serve`, `pull`, or `bundle sync`). It is the CLI cache view, not the flashserver model list.

## Bundle ref (FlashHub)

```text
namespace/bundle:version
```

Examples:

```bash
flashcli run flashcli-bundle/pi05_libero:1.0.5
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0
```

| Part | Meaning |
|------|---------|
| `namespace/bundle:version` | FlashHub repo slug + pinned version |
| Full URL | `https://flashhub-api.aodianyun.com/api/v1/repos/flashcli-bundle/pi05_libero:1.0.5` also accepted |

**API base** (env): `FLASHCLI_FLASHHUB_API` (default `https://flashhub-api.aodianyun.com/api/v1/repos`). Browse published bundles on **[flashhub.top](https://flashhub.top)** — the public site; the API is not yet served on that domain. Resolved repo URL: `{FLASHCLI_FLASHHUB_API}/{namespace}/{bundle}:{version}`.

**Local dev** (positional; directory must contain `flashcli-bundle.json`):

```bash
flashcli run bundles/pi05_libero
flashcli pull bundles/pi05_libero
```

## Environment selection

The host first matches an exact `environments.<env>` key. If none matches, it evaluates explicit `match` entries by their dimensions (`os`, `arch`, `python_abi`, optional `vendor`, `sm`, `cuda`, `gfx`/`rocm`, `accel`, `runtime`, `runtime_min`); more matching dimensions win. A pure `os`/`arch`/`python_abi` fallback remains allowed as the lowest-priority default for platforms that are not adapted yet. Use `windows` as the canonical env-key OS segment; `win32` is accepted only as a fallback `match.os` alias. A second environment may share the same runtime directory. A runtime-less environment is pure Python/CPU fallback. Token and compatibility rules are owned by [accelerator_runtime_standard.md](accelerator_runtime_standard.md).


## After sync

```text
{bundle_root}/
├── flashcli-bundle.json
├── run.py / serve.py            # may also live inside the runtime directory
├── flash_rt/                    # optional
└── <runtime-dir>/               # declared by environments.<key>.runtime
    └── *.so / *.pyd             # loaded directly from this directory
```

Only the selected environment's declared runtime directory is downloaded. Every file outside all declared runtime directories is common and is downloaded for every environment. The path is arbitrary; examples commonly use `runtime/<runtime-dir>/`. `flash_rt/` is optional; a root `flash_rt/` is common and takes precedence, while a runtime-local one is importable because the selected runtime directory is appended to `sys.path`.

> Native-only bundles (`defaults.entry.kind = native-abi|native-exec`) omit `run.py`/`serve.py` and `flash_rt/`; C libraries live under the selected runtime directory (for example `runtime/<runtime-dir>/substrate/`).

Weights are **not** in the bundle. v4 uses source-specific readable stores keyed by `source + repo + revision` for each declared source (normally `~/.flashcli/models/store/<source>/...`); a manifest may declare an `alternates` hub (the complementary `huggingface`/`modelscope` pair). Pull checks every declared source's local cache first and reuses any ready cache; otherwise it selects one source by `FLASHCLI_WEIGHTS_SOURCE` / the domestic-mirror switch. Extra weights default to `<selected-store>/extra/<key>/`.

If the manifest declares `runtime_cache.capacity_bytes` (v4 only, see §3.4.3 of the publish standard), the host also creates `~/.flashcli/models/derived/<bundle-cache-key>/` and injects it as `FLASHCLI_CACHE_DIR` / `{cache_dir}` (plus `FLASHCLI_CACHE_CAPACITY_BYTES`). The bundle owns its internal layout and preprocessing; the host only measures it, checks free disk for the remaining budget at admission, reports over-capacity as a warning, and removes it with model clean / `bundle clean --all` or targeted `bundle clean --runtime-cache` (API `parts: ["runtime_cache"]`); `bundle clean --orphans` also removes it after its marker is gone, and shared cache clean leaves it alone.

## End-user runtime flow

1. Parse REF → local directory uses `local_root`; otherwise `bundle.repo` URL (or synced marker)
2. FlashHub manifest → **preflight** env key on this host
3. Download the manifest, common files, and **only** the selected environment's declared runtime directory
4. `kind=python`: create bundle venv (`python_abi`, manifest torch). Native kinds skip the venv.
5. `kind=python`: **re-exec** infer inside the bundle venv (Windows: `venv\Scripts\python.exe`) — [architecture.md](architecture.md). `native-exec`/`native-abi`: the host spawns / `dlopen`s the bundle backend directly on Linux; Windows native lanes are deferred and fail closed.
6. **Host** (before inference): ensure `weights` + `extra_weights` + `post_pull`. The host writes the expected remote file set to `<weights_dir>/.flashcli_download.json` **before** transferring, resumes interrupted downloads, and accepts a complete manifest offline; `flashcli pull` re-lists and rewrites it. 7. **Bundle**: resolve local checkpoint only (`HF_HUB_OFFLINE=1`); run `entry` (or the native backend)

`flashcli pull <ref>` runs steps 1–6 without inference. First `flashcli run` / `serve` also runs 1–6 automatically when cache is cold.

`flashcli bundle sync <ref>` pre-fetches the FlashHub tree and prepares its runtime (no weights).

**Environment and weights source** (`flashcli models show <ref>`): the host selects an exact environment or matching fallback from `flashcli-bundle.json`; weights `source`/`repo`/`revision` come from the same manifest. Multiple environments may share one runtime directory.

## Execution backends (`entry.kind`)

A bundle's `entry` selects how flashcli invokes inference. The user command is unchanged either way:

| `entry.kind` | Backend |
|--------------|---------|
| `python` (default) | bundle venv re-exec → `python -m flashcli_bundle.infer` |
| `native-exec` | host spawns a bundle executable (NDJSON stdio / HTTP; Linux-only, Windows fails closed) |
| `native-abi` | host `dlopen`s an `frt_model_runtime_v1` `.so` and drives it in-process (Linux-only, Windows fails closed) |

Bundles without `entry.kind` behave exactly as before. Full contract: [bundle_execution_abi.md](bundle_execution_abi.md).

## Quick checks

```bash
flashcli models list          # cached bundle refs + runtime cache/runtime/weights usage
flashcli models show <ref>    # paths, runtime cache size/capacity/status
flashcli du                   # unique allocated bundles/models/runtimes/cache + runtime_cache rollup
flashcli bundle clean <ref> --runtime-cache   # remove only the derived runtime cache
flashcli bundle validate /path/to/bundle
flashcli run <ref> --help
```
