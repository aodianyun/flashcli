# Model startup speed plan

<p align="right"><strong>English</strong> · <a href="model_startup_speed_plan.zh-CN.md">简体中文</a></p>

Status: proposal. This document describes the scheme, ownership boundaries, and
delivery order for reducing model startup time. It intentionally avoids
model-specific implementation details.

## 1. Problem

Startup time is roughly:

```text
read weights + quantize/calibrate + convert/layout + H2D copy
  + Python/CUDA init + CUDA graph capture + compile/autotune
```

Two different cases dominate today:

1. **Calibration-heavy bundles** repeat quantization/calibration on every start.
   Example: `rsi-flashrt/qwen35_4b_nvfp4:1.0.3` documents about **13 minutes of
   in-memory calibration per start**.
2. **Already pre-quantized bundles** still spend tens of seconds loading and
   preparing weights. Example: `thinkingmachines/Inkling-2-Mini` is NVFP4/MXFP8
   with no startup calibration, but `flashcli run` measured **49.9 s warm /
   54.8 s cold** on an RTX 4060 8 GB (19 GB weights; only ~1.3 s is inference).

`flashserver` keep-warm/prewarm can hide or move this cost, but it does not
reduce a single first load. The plan therefore separates **artifact**,
**loader**, and **orchestration** layers.

## 2. Evidence

| Case | Observation |
|---|---|
| `rsi-flashrt/qwen35_4b_nvfp4:1.0.1` | 2.64 GB bundle with offline GPTQ NVFP4 weights (2.36 GB) + ViT GPTQ (170 MB); no 13-minute calibration |
| `rsi-flashrt/qwen35_4b_nvfp4:1.0.3` | 111 MB bundle; 192 COCO calibration images; `calibrate(...)` at load; ~13 min/start, ~15.1 GB during calibration |
| `thinkingmachines/Inkling-2-Mini` | Pre-quantized, no calibration; 19 GB weights; ~48 s load after subtracting ~2 s import and ~1.3 s inference |

## 3. Three layers

| Layer | Scheme | Owner |
|---|---|---|
| Artifact | Prepared checkpoint + generic prepare cache | Bundle / HF·ModelScope / flashcli |
| Loader | First-load optimization after artifacts are ready | FlashRT / bundle |
| Orchestration | Keep-warm, prewarm, early readiness, fast swap | flashserver |

## 4. Direction 1 — avoid or reuse quantization/calibration (artifact layer)

### 4.1 Publish a FlashRT-native prepared checkpoint

- Publish to HF/ModelScope under a repository we maintain.
- Contents: pre-quantized weights, precomputed calibration scales, fused
  qkv/gate_up, kernel-native layout, expert placement, optional draft tokens.
- Produce per **SM / precision / FlashRT layout version**.
- The bundle manifest references the repository and revision; `load` consumes
  the prepared form directly.
- Do not put GB-scale weights in FlashHub by default; FlashHub keeps the small
  runtime and metadata.
- Validate accuracy and include a `prepare_manifest.json` with source revision,
  converter version, FlashRT commit, ABI/SM, precision, file sizes and hashes.

### 4.2 Generic bundle prepare cache in flashcli

- The bundle declares a `prepare` block: entry, outputs, key material,
  calibration data, optional `required`, size limit.
- flashcli provides a shared `host.EnsurePrepared`:
  - deterministic cache directory (for example under the weights store
    `derived/<prepare-key>/`);
  - key calculation from manifest fields + host facts (SM/ABI) + option hash;
  - lock, atomic tmp+rename, completeness marker;
  - progress through CLI output and flashserver jobs;
  - failure recovery, cleanup, disk accounting, reference counting.
- The bundle decides what to cache; flashcli never understands the model format.
- Trigger points: `pull`, `preload`, and first `load`.
- Default `required=false`: `load` falls back to on-the-fly preparation when the
  cache is missing. A bundle may set `required=true` when the prepared artifact
  is mandatory for correctness.

### 4.3 Relationship

Publish first, local fallback: use a published prepared repository when
available; otherwise build and cache locally with the same key/format.

Until `host.EnsurePrepared` exists, bundles that run GPTQ calibration at load
follow the interim bundle-owned cache in
[bundle_serve_protocols.md](../bundle_serve_protocols.md) §4 (load the cache,
else calibrate and save). The host prepare cache replaces that location and
adds cleanup and disk accounting.

## 5. Direction 2 — optimize first load after artifacts are ready (loader layer)

FlashRT/bundle work, analogous to inference optimization but for startup:

- **Read less**: do not read BF16 source for already calibrated projections; load
  only needed layers, hot experts, MTP/vision, and lazily allocate KV.
- **Convert less**: pre-fuse tensors, precompute prefill formats, precompute
  scales/layout; `load` should copy, not transform.
- **Copy less**: preallocated arena, pinned host buffers, asynchronous H2D,
  multiple streams.
- **Overlap**: parallel shard reads, read/copy/init/graph-capture overlap.
- **Cache compiler/graph work**: persist autotune, Triton/Inductor/CUDA caches;
  reduce or defer CUDA graph capture.
- **Initialization**: optional persistent worker to reuse Python/CUDA context;
  lower priority because of complexity and fragmentation risk.

## 6. Direction 3 — runtime orchestration (complement, not fundamental)

- keep-warm / pinned residents;
- warm after preload, warm at daemon start;
- longer `resident_start_wait_seconds`, early `/health`, progress;
- faster stop, parallel stop/start, avoid unnecessary eviction;
- per-model idle policy.

This avoids or hides cold starts; it does not replace Directions 1 and 2.

## 7. Boundaries and compliance

- flashcli stays a generic, model-agnostic host: cache path/key/lock/marker/
  cleanup/progress only.
- Quantization, calibration, fusion, layout, and model-specific shapes remain in
  the bundle / FlashRT.
- No model-specific constants or filenames in `go/`.
- Prepared artifacts are local-first after creation; `run`/`serve` stay offline.
- Incomplete artifacts are never trusted; atomic markers are required.
- Cleanup and disk accounting include derived artifacts.
- Do not default to shipping GB-scale weights through FlashHub.
- Do not calibrate at startup as a design choice; do not serialize CUDA graphs.

## 8. Benchmark plan

- **Primary A/B**: `rsi-flashrt/qwen35_4b_nvfp4:1.0.1` (pre-quantized) vs
  `:1.0.3` (runtime calibration) on an SM120 16 GB host.
  - variants: `--calib-images 192/1`, `--spec-k 0/3`, `--max-seq` changes;
  - record calibration time, frontend build time, `loaded in`, total startup,
    peak VRAM.
- **Local residual**: Inkling on RTX 4060 8 GB with `--expert-counts`,
  `--expert-cache-mb`, `--max-seq` variants; add phase timing for read, copy,
  layout, graph capture.
- **Metrics**: total startup, load/calibration/build phases, cache hit/miss,
  peak VRAM, first-request TTFT, decode throughput.
- **Acceptance**: prepared cache hit removes the repeated calibration; no
  accuracy regression; no host-stage regression beyond the agreed budget.

## 9. Delivery order

1. Measure the baseline (qwen35 A/B; Inkling phase breakdown).
2. Implement the generic prepare cache contract (`prepare` manifest block,
   `host.EnsurePrepared`, `pull/preload --prepare`) with one model.
3. Apply high-ROI loader fixes (redundant BF16 reads, per-layer
   `empty_cache`, duplicate format copies).
4. Batch-publish prepared checkpoints to HF/ModelScope with a CI matrix.
5. Add orchestration safeguards (keep-warm, prewarm, early health, fast swap).

## 10. Open questions

- Which model families are the first prepared-artifact targets?
- Who owns and validates each prepared HF/ModelScope repository?
- Which SM/precision variants are published vs built locally?
- What is the size budget for derived artifacts per model?
- What is the accuracy gate for a prepared artifact?
- What is the cache retention/eviction policy when several models share a store?

## Related docs

- [architecture.md](../architecture.md)
- [flashserver_gateway_scheduler_spec.md](../flashserver_gateway_scheduler_spec.md)
- [bundle_publish_standard.md](../bundle_publish_standard.md)
- [bundle_llm_standard.md](../bundle_llm_standard.md)
