# Runtime release matrix

**English** · [简体中文](runtime_matrix.zh-CN.md)

> **Internal maintainer doc** — indexed from [CONTRIBUTING.md](../CONTRIBUTING.md) and [docs/README.md](README.md).

How maintainers build **multi CUDA / SM native artifacts** and publish via **FlashHub**.

## Overview

| Bundle | SM | CUDA lines | Python ABI | Native modules |
|--------|-----|------------|------------|----------------|
| `pi05_libero` | **120** | **cu130 only** | **3.12** (`python_abi: 312`) | `flash_rt_kernels`, `flash_rt_fa2` |
| `qwen3_vl_8b_nvfp4` | **120** | **cu130 only** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4`, `flash_rt_qwen3_vl_kernels` |
| `groot_n16` | **120** | **cu130 only** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2` |
| `higgs_audio` | **120** | **cu130 only** | **3.10** | `flash_rt_kernels`, `flash_rt_fa2` |
| `wan22` | **120** | **cu130 only** | **3.10** | `flash_rt_kernels` |
| `qwen3_8b_nvfp4` | **120** | **cu130 only** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4` |
| `qwen36_27b_nvfp4` | **120** | **cu130 only** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4` |
| `pi05_libero_nexus` | **120** | **cu130 only** | **none** | `runtime/<dir>/substrate/` C libs (native-abi) |

| `groot_n17` | **120** | **cu130 only** | **3.10** *(Isaac-GR00T)* | `flash_rt_kernels`, `flash_rt_fa2` |

OS / arch: **linux-x86_64**. Config: `bundles/<name>/release-matrix.env`. Existing bundles remain Linux-only. Shared packaging accepts Windows Python cells with OS segment `windows` and `.pyd` artifacts (for example `sm120-cu130-windows-x86_64-py312`), built on Windows with MSVC/clang-cl; a dedicated in-repo Windows bundle example/MSVC build flow is not planned in this delivery, while the shared helpers accept Windows cells.

### AMD (ROCm) cells

AMD cells use `gfx{arch}-rocm{major}{minor}-{os}-{arch}-py{PY}` (for example `gfx1151-rocm102-linux-x86_64-py312`; no decimal point in the ROCm tag). Native Linux AMD detection uses `amd-smi`/`rocminfo`; AMD WSL is not supported yet. New bundles declare the exact cell, or a fallback `match` with `vendor: amd`, `gfx`, and `rocm`. The old `match.vendor: cpu` workaround is legacy-only and must not be used for new bundles. The ROCm tag uses a **single-digit minor** (`102` means ROCm 10.2). A minor >= 10 cannot be encoded unambiguously in the key; pin a dotted `python_dependencies.torch.index` (for example `rocm6.11`) and declare the cell explicitly when that happens.

Packaging helper: `flashcli doctor --json --python-abi <abi>` prints the detected `vendor`/`accel`/`runtime_tag` and the exact `env_key` (for example `gfx1151-rocm102-linux-x86_64-py312`). Use that string as the runtime cell key so the build and runtime agree. `pack_bundle.sh --env-key-from-host` (and `release_bundle.sh --env-key-from-host`) call the same command with the bundle's `python_abi`; set `FLASHCLI_BIN` when `flashcli` is not on `PATH`.

### Intel cells

Intel cells follow [accelerator_runtime_standard.md](accelerator_runtime_standard.md): `<arch>-<runtime>-{os}-{arch}-py{PY}`, for example `xelp-ze-windows-x86_64-py312`, `xelpg-ze-windows-x86_64-py312`, or `xe3-sycl-linux-x86_64-py312`. Architecture and runtime tokens come from the central registry (`xelp`, `xelpg`, `xehpg`, `xehpc`, `xe2lpg`, `xe2hpg`, `xe3`; `ze`, `sycl`). GPU probing supports native Windows (DXGI + Level Zero + WDDM counters) and Windows+WSL (Linux `/dev/dxg` + DXCore/D3DKMT + independently probed Level Zero and SYCL capabilities); both keep canonical OS segments, and Windows+WSL uses `linux`. Native Linux Intel remains a follow-up item and also keeps the `linux` OS segment. Cross-architecture compatibility is declared explicitly through `match.accel` lists, and the host runtime capability set drives `match.runtime`/`runtime_min`.

## Publish layout (`dist/`)

After `pack_bundle.sh`:

```text
dist/
  flashcli-bundle.json    # environments: { env_key: { runtime: "<runtime-dir>" } }
  run.py, flash_rt/, ...
  runtime/                 # conventional root layout; manifest path is arbitrary
    sm89-cu124-linux-x86_64-py312/
      flash_rt_kernels-...-py312.so
      flash_rt_fa2-...-py312.so
    ...
```

At runtime, flashcli loads matching `.so`/`.pyd` files directly from the selected environment's declared runtime directory (the examples use `runtime/<runtime-dir>/`).

Each published bundle is pinned by a **FlashHub ref** (`flashcli-bundle/<name>:<version>`) — see [model_bundle_standard.md](model_bundle_standard.md).

### Native `.so`/`.pyd` convention and runtime loading

```text
{module}-{FlashRT_ABI}-{build_tag}.so      # linux/macos
{module}-{FlashRT_ABI}-{build_tag}.pyd     # windows
```

The pattern above is the recommended build-tag convention, not a runtime filename whitelist. The selected runtime directory is discovered by extension (`*.so` on Unix, `*.pyd` on Windows); the Python import name is the leading identifier before the first `.` or `-`, so CPython ABI-tagged names such as `flash_rt_kernels.cp312-win_amd64.pyd` are valid too; the logical name must still start with `flash_rt` (native-only helper libraries belong under `substrate/`). See [bundle_publish_standard.md](bundle_publish_standard.md) §5.3.

### FlashHub publish

1. `bash scripts/release_bundle.sh --bundle <name> --clean` (current env; add `--matrix` for full matrix)
2. Upload the full `dist/` tree to FlashHub
3. Tell users to pin the new ref (e.g. bump version in `flashcli-bundle/pi05_libero:1.0.6`)

Example repo URL:

```text
https://flashhub-api.aodianyun.com/api/v1/repos/flashcli-bundle/pi05_libero:1.0.6
```

## Shared release pipeline

| Script | Role |
|--------|------|
| [`scripts/release_bundle.sh`](../scripts/release_bundle.sh) | **Recommended**: current host env by default; `--matrix` for full Docker/multi-CUDA matrix |
| [`scripts/build_release_matrix.sh`](../scripts/build_release_matrix.sh) | Explicit host matrix loop |
| [`scripts/pack_bundle.sh`](../scripts/pack_bundle.sh) | Pack current env; `--all-envs` / `--verify-matrix` for full matrix |

**One command (current env):**

```bash
cd flashcli
bash scripts/release_bundle.sh --bundle pi05_libero --clean
```

**Full matrix (opt-in):**

```bash
bash scripts/release_bundle.sh --bundle pi05_libero --matrix --clean
```

**Local single-env dev:**

```bash
cd bundles/pi05_libero
bash build.sh --repo-root /path/to/FlashRT
```

---

## pi05_libero

**GPU**: SM120 (Blackwell). **CUDA**: cu130 only.

Host key: `sm120-cu130-linux-x86_64-py312`. Check: `flashcli models show flashcli-bundle/pi05_libero:1.0.6`.

Upload `dist/` to FlashHub; users pin `flashcli-bundle/pi05_libero:<version>`.

---

## Runtime selection (end users)

| Stage | Behavior |
|-------|----------|
| `flashcli bundle sync` | FlashHub API → manifest → preflight → common files + this env’s declared runtime directory |
| `flashcli run` | bundle venv installs torch → load `.so`/`.pyd` from the declared runtime directory → weights → `entry` |

Do not use a system Python that mismatches manifest `python_abi`.

## Local debug (no FlashHub)

```bash
flashcli run bundles/pi05_libero \
  --image /path/to.jpg
```

Bundle ref and bundle format: [model_bundle_standard.md](model_bundle_standard.md).

Local dev trees need `.so`/`.pyd` under the selected environment’s declared runtime directory (examples use `runtime/<runtime-dir>/`; `build.sh` → `lib/`, then stage to that directory; see bundle `BUILD.md`).
