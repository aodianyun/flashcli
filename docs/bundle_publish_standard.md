# flashcli Model Bundle publish standard (format_version 4)

<p align="right"><strong>English</strong> · <a href="bundle_publish_standard.zh-CN.md">简体中文</a></p>

External specification for **third-party bundle authors**: directory layout, `flashcli-bundle.json` fields, entry conventions, build provenance, and native artifact naming required when publishing to FlashHub.

---

## 1. Overview

| Concept | Description |
|---------|-------------|
| **Model Bundle** | A published inference runtime artifact: manifest + Python entry + optional `flash_rt/` + environment-scoped `.so`/`.pyd` files |
| **format_version** | **4** |
| **protocol_version** | `flashcli-bundle` protocol API version; currently **1** |
| **Weights** | **Not** shipped in the bundle; declared in the manifest and fetched on first run |
| **Version** | Pinned by the FlashHub ref (`flashcli-bundle/<name>:<version>`), not by a version file |
| **Build provenance** | Recorded as `build.sources[]` (`name` + `source` + `commit`) in the published manifest |

**Python vs native-only bundles.** A Python bundle uses a Python `entry` and may carry a `flash_rt/` tree. `flash_rt/` is optional and may live at the bundle root or inside an environment runtime directory. A **native-only** bundle sets `entry.kind` to `native-abi` or `native-exec` (see [bundle_execution_abi.md](bundle_execution_abi.md) §6–7): it ships **no** Python entry and **no** `flash_rt/`, and places its C libraries under the selected runtime directory (for example `runtime/<runtime-dir>/substrate/`).

**Windows Python native extensions.** Python native extension modules use `.pyd` on Windows environment cells (for example `flash_rt_kernels-{abi}-sm120-cu130-windows-x86_64-py312.pyd`); Unix cells use `.so`. Both follow the same layout and naming rules below; the extension matches the environment OS (`windows` -> `.pyd`, `linux`/`macos` -> `.so`). Use `windows` as the canonical env-key OS segment. A runtime cell may contain only Python source (no native files); it is then a pure-Python environment root.

**v4 model.** One bundle = one model + one execution implementation. Platform differences live in `environments`. `variants`, `backends`, and `entries` are not valid in v4; use separate bundles for different models/backends.

End users resolve bundles via inline refs (`flashcli-bundle/<name>:<version>`). flashcli downloads `flashcli-bundle.json` first, selects the host environment, then downloads only that environment's declared runtime directory. Every file outside the selected runtime directory is common and is downloaded for every environment.

**Layout contract.** The hard layout requirements are:

1. `flashcli-bundle.json` exists at the bundle root and conforms to this standard.
2. Every relative path declared by the manifest exists and stays inside the bundle root: entry module files, environment `runtime` directories, and native `library` / `preload` globs.
3. The entry is importable and conforms to the execution contract; declared native libraries are loadable.
4. Only the selected environment's declared runtime directory is downloaded. Files outside every declared runtime directory are common and are downloaded for every environment.
5. Derived `runtime_cache` artifacts are never shipped in the bundle; they are created at runtime under `$FLASHCLI_MODELS_DIR/derived/` (§3.4.3).

Everything else is a convention or recommendation: the `runtime/` directory name, whether `flash_rt/` is shared or per-environment, and whether runtime cells share code. See §2.3 for an isolated per-environment layout.

### 1.1 Category standards (mandatory supplements)

**Base contract (no separate supplement):** non-OCR VLM, embedding/rerank, and standard image engine-serve bundles are covered by this standard plus [bundle_serve_protocols.md](bundle_serve_protocols.md). LLM bundles also follow [bundle_llm_standard.md](bundle_llm_standard.md). The table below lists every category supplement.

Some model categories have additional serving and packaging rules. A bundle in one of these categories **MUST** also satisfy its category standard; a bundle that does not is not publishable.

| Category | FlashHub tag | Standard | Typical integration |
|---|---|---|---|
| LLM | `LLM` | [bundle_llm_standard.md](bundle_llm_standard.md) | engine + capabilities (`ServeEngine.chat`) |
| ASR | `ASR` | [bundle_asr_standard.md](bundle_asr_standard.md) | engine (`ServeEngine.transcribe`) or script |
| TTS | `TTS` | [bundle_tts_standard.md](bundle_tts_standard.md) | engine (`ServeEngine.speech`) |
| OCR | `VLM` (OCR) | [bundle_ocr_standard.md](bundle_ocr_standard.md) | engine + `register_routes` |
| Audio separation | `audio-model` | [bundle_audio_separation_standard.md](bundle_audio_separation_standard.md) | engine + `register_routes` |
| Audio generation (non-TTS) | `audio-model` | [bundle_audio_standard.md](bundle_audio_standard.md) | engine (`openai.audios`) |
| Music generation | `audio-model` | [bundle_music_standard.md](bundle_music_standard.md) | engine (`openai.music`) |
| Image generation | `image-model` | [bundle_image_standard.md](bundle_image_standard.md) | engine (`openai.images.*`) |
| Video generation | `video-model` | [bundle_video_standard.md](bundle_video_standard.md) | engine (`openai.videos`) |
| Video erase | `video-model` | [bundle_video_erase_standard.md](bundle_video_erase_standard.md) | engine + `register_routes` |

These documents add to this standard and never override it. They state only category-specific rules; generic manifest, layout, `runtime_cache`, and startup requirements remain in this standard and are not repeated in category standards. The flashserver `/v1` gateway forwards custom category paths (`/v1/ocr*`, `/v1/audio/spec`, `/v1/audio/separations`, `/v1/video/erase*`) to the model's serve endpoint, so they are available through the same base URL as the standard routes.

### 1.2 Local paths in a shared runtime

Some bundles accept or return **server-local paths** as a local-execution
convenience (for example `audio_path`, `output_directory`, or a local image
path option). In the flashserver shared runtime the daemon runs as the
dedicated service account, so such paths only work for directories the
signed-in user granted through the desktop (Settings → 数据访问); a client on
another machine has no shared filesystem.

- A bundle that accepts local paths MUST also accept an upload (multipart,
  base64, or data URL) or an `http(s)` URL, and SHOULD default local paths off
  or require an explicit root in a shared deployment.
- Outputs written to a server-local directory MUST be exposed through a
  download route or returned inline; a response that only names a host path is
  not usable by a remote client.
- The bundle never manages the ACL: the desktop grants the service account
  read (or read-write) access to the selected directories, and the bundle only
  reads or writes the paths the host exposes.
- Category standards keep their own option names, defaults, and error codes;
  this section is the shared deployment rule that applies to all of them.

---

## 2. FlashHub publish layout

Upload the **entire publish root** (preserve relative paths). The FlashHub semantic API returns `data.files[]` with `download_url`, `file_name`, `file_size`, and `md5_hash` per file; paths in `download_url` must match the tree below.

Runtime directories are declared by `environments.<key>.runtime` and may be any relative path under the publish root. The `runtime/` prefix used below is a convention, not a requirement. Everything outside the selected environment's runtime directory is common and downloaded for every environment.

### 2.1 Single environment (example: pi05_libero)

The root `runtime/<runtime-dir>/` layout below is a common convention, not a requirement. See §2.3 for a per-environment alternative.

```text
my_bundle/                              ← upload root (version directory contents)
├── flashcli-bundle.json                ← required; fetched first
├── run.py                              ← entry.run module
├── _pi05_compat.py                     ← bundle helper (optional; ship with source)
├── flash_rt/                           ← FlashRT Python tree (no .so inside)
│   ├── __init__.py
│   ├── api.py
│   └── …
└── runtime/
    └── sm120-cu130-linux-x86_64-py312/ ← runtime directory name is arbitrary
        ├── flash_rt_kernels-{abi}-sm120-cu130-linux-x86_64-py312.so
        └── flash_rt_fa2-{abi}-sm120-cu130-linux-x86_64-py312.so
```

### 2.2 Multiple environments in one bundle

`environments` is the only platform matrix. OS/GPU/CUDA/Python differences belong in environments, not in separate refs.

```text
my_bundle/
├── flashcli-bundle.json
├── run.py
├── flash_rt/
└── runtime/
    ├── sm89-cu124-linux-x86_64-py312/
    │   ├── flash_rt_kernels-…-py312.so
    │   └── flash_rt_fa2-…-py312.so
    └── sm120-cu130-linux-x86_64-py312/
        ├── flash_rt_kernels-…-py312.so
        └── flash_rt_fa2-…-py312.so
```

### 2.3 Per-environment roots (recommended for isolated code)

Put each environment's entry, helpers, optional `flash_rt/`, and native libraries directly in its declared runtime directory:

```text
my_bundle/
├── flashcli-bundle.json
├── sm89-cu124-linux-x86_64-py312/
│   ├── run.py
│   ├── _helper.py
│   ├── flash_rt/
│   └── flash_rt_kernels-{abi}-sm89-cu124-linux-x86_64-py312.so
└── sm120-cu130-linux-x86_64-py312/
    ├── run.py
    ├── _helper.py
    ├── flash_rt/
    └── flash_rt_kernels-{abi}-sm120-cu130-linux-x86_64-py312.so
```

In this layout `environments.<key>.runtime` points at the whole environment directory (for example `"runtime": "sm89-cu124-linux-x86_64-py312"`), so the complete cell is downloaded only for that environment. Files outside every declared runtime directory are common: they are copied for all environments. If a file must not be shared, place it inside the environment's runtime directory.

The manifest points each environment at that whole directory and at its own entry:

```json
"environments": {
  "sm89-cu124-linux-x86_64-py312": {
    "runtime": "sm89-cu124-linux-x86_64-py312",
    "entry": {
      "run": { "module": "sm89-cu124-linux-x86_64-py312.run", "attr": "RunEngine" }
    }
  },
  "sm120-cu130-linux-x86_64-py312": {
    "runtime": "sm120-cu130-linux-x86_64-py312",
    "entry": {
      "run": { "module": "sm120-cu130-linux-x86_64-py312.run", "attr": "RunEngine" }
    }
  }
}
```

Native `.so` files are discovered directly in the runtime directory; put them there rather than in a nested `runtime/` subdirectory.

### 2.4 Minimal publish package (required)

The publish tree MUST be minimal, not merely free of build scripts:

- Include only the manifest, entry modules/helpers, optional `flash_rt/` modules reachable from the entry, and the runtime directories declared by `environments`.
- `flash_rt/` is optional. If present, stage only the modules reachable from the entry. Do not ship unrelated models, frontends, tests, reference implementations, examples, docs, caches, or unused optional modules.
- A bundle may include optional modules only when a manifest-declared option or environment can reach them. "Just in case" files are not publishable.
- A current-environment release contains exactly that one runtime cell; a full matrix contains exactly the cells listed in `environments`.

Pack/build tooling owns this pruning: bundle build scripts MUST stage a minimal publish tree, and `pack` MUST copy only `RELEASE_PACK_FILES` + the selected runtime cell.

### 2.5 Must not appear in the publish package

| Path / file | Reason |
|-------------|--------|
| `flash_rt_*.so` at bundle root | Native libs must live under the environment's declared runtime directory |
| Dev-only files (`build.sh`, `.build-*`, tests, refs, examples, docs, caches) | Not required at inference time |
| Unused `flash_rt` model/frontend/backend modules | Not reachable from the entry; increases package size |
| `flash_rt/` `.so`/`.pyc`/`__pycache__` | `flash_rt/` is Python source only |
| Model weight checkpoints | Declared in manifest `weights` / `extra_weights`; fetched externally |
| Top-level `runtime`, `variants`, `backends`, `entries` | v4 uses `environments`; these fields are not part of v4 |

### 2.6 Bundle refs (for integrators)

```text
flashcli-bundle/<name>:<version>
```

Examples:

```bash
flashcli run flashcli-bundle/pi05_libero:1.0.5
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0
```

- OS/GPU/CUDA/Python are selected from `environments` by the host; they are **not** part of the ref.
- Local dev: `flashcli run bundles/<name>` (directory must contain `flashcli-bundle.json`).

Full ref syntax: [model_bundle_standard.md](model_bundle_standard.md).

### 2.7 Startup accuracy level `--accuracy-level`

`--accuracy-level` is a bundle-level option: `flashcli` forwards it unchanged and does not interpret it. Bundles that support dynamic precision switching MUST expose it under this canonical name (`accuracy_level`, flag `--accuracy-level`); the declared option MUST actually change the selected inference strategy rather than being accepted and ignored. This is a bundle-review requirement, not a host runtime check; the mapping from level to strategy is bundle-defined.

| Item | Description |
|------|-------------|
| Value | `0 < level <= 1.0` |
| `1.0` | The bundle selects its highest-accuracy inference strategy |
| `< 1.0` | The bundle may select a faster or lower-cost inference strategy; accuracy may drop |
| Default | `0.99` (the bundle declares it as its `default`) |

Pass-through rules:

- **Engine mode**: declare the option in `run_options` / `serve_options` for each entry the bundle supports (under `variants.<name>` when the bundle has variants), with `phase` set to `load`. The `flashcli_bundle` infer process passes the value to `RunEngine.load` / `ServeEngine.load` as the `accuracy_level` keyword:

  ```json
  {
    "name": "accuracy_level",
    "type": "float",
    "default": 0.99,
    "phase": "load",
    "help": "Startup precision level in (0, 1.0]; 1.0 = highest accuracy."
  }
  ```

- **Script mode**: bundle arguments after REF are forwarded to `main(argv)` (host flags such as `--checkpoint` and `--no-auto-install` are stripped); the entry parses `--accuracy-level` itself.
- **Native entries**: `native-exec` and `native-abi` session entries receive undeclared `--flags` as string-valued options; a plain `native-abi` entry does not forward flags.

The bundle MUST validate the value and reject `<= 0`, `> 1.0`, `NaN`, or `Inf`; when the flag is omitted, use `0.99`. Engine-mode argparse already rejects non-numeric input but does not check the range; script and native paths must validate both.

---

## 3. `flashcli-bundle.json` reference

### 3.0 Author manifest and generated artifacts

**`flashcli-bundle.json` in the bundle source tree is authoritative and complete.** Publishers own all author fields (`defaults`, `environments` non-runtime fields, etc.), edited by hand in git and reviewed in PRs. Build / pack / release tooling **must not modify** this file.

Generated artifacts (never committed):

| File | Written by | Contents |
|------|-----------|----------|
| `.build/manifest-overlay.json` | `build.sh` / matrix finalize | build metadata: `build`, scanned runtime cells, `python_abi` |
| `dist/flashcli-bundle.json` | `pack.sh` | publishable manifest = author manifest + selected runtime mapping + `build` provenance |

Script contracts:

- **build / matrix cell** MAY add tagged native libs to the environment's runtime directory (examples: `runtime/<env>/`, or `runtime/<env>/substrate/` for native-only) and MAY write `.build/manifest-overlay.json`; it MUST NOT modify `flashcli-bundle.json`.
- **pack** reads the author manifest read-only, copies the selected runtime cell(s) to their manifest-declared paths, merges `build` from the overlay, and writes the merged manifest only to `dist/flashcli-bundle.json`.
- **pack default** is the current host environment only. Use `--all-envs` / `--verify-matrix` for a full matrix release.
- End users and FlashHub consume **`dist/flashcli-bundle.json`**, never the overlay alone.

### 3.1 Global fields

| Field | Required | Description |
|-------|----------|-------------|
| `format` | yes | Must be `"flashcli-model-bundle"` |
| `format_version` | yes | Must be **4** |
| `protocol_version` | yes | Must be **1** (matches the shipped `flashcli-bundle` protocol) |
| `name` | yes | Bundle id (descriptive only); matching the FlashHub repo name is a readability convention |
| `description` | recommended | Human-readable summary |
| `defaults` | yes | Model-wide configuration shared by all environments |
| `environments` | yes | Non-empty env-key → platform overrides; `runtime` is required for native entries and optional for pure-Python/CPU environments |
| `build` | generated | FlashRT/build provenance; written into `dist/` by pack |
| `system` | optional | System capabilities required at runtime (see §3.4.1) |
| `resources` | required for GPU runtimes | Model-agnostic admission requirements (see §3.4.2) |
| `runtime_cache` | conditional | Bundle-owned derived runtime-cache budget (`capacity_bytes`; v4 only; required when load/startup has reusable preprocessing artifacts, see §3.4.3 and §4.7) |
| `runtime_abi_version` | conditional | Required for `native-abi`; must be **1** |
| `exec_protocol_version` | conditional | Required for `native-exec`; must be **1** |
| `variants` / `backends` / `entries` | forbidden | v4 has one model and one implementation; split bundles instead |

### 3.2 `defaults.entry`

`defaults.entry` defines capabilities shared by all environments. A bundle may instead declare entries only under `environments.<key>.entry`; an environment may also add or override a capability. `module` is always relative to the bundle root and may point inside the selected runtime directory.

```json
"entry": {
  "run": {
    "kind": "python",
    "module": "run",
    "attr": "RunEngine"
  },
  "serve": {
    "kind": "python",
    "module": "serve",
    "attr": "ServeEngine"
  }
}
```

| Subfield | Description |
|----------|-------------|
| `run` / `serve` | Capability; `run` enables `flashcli run`, `serve` enables `flashcli serve` |
| `kind` | `python` (default), `native-exec`, or `native-abi` |
| `module` | Python module name relative to the bundle root (Python only) |
| `attr` | Class/callable name (`RunEngine`/`ServeEngine` or script `main`) |
| `mode` | `engine` (default) or `script` (Python only) |
| `capabilities` | Python engine serve only: host-owned protocol routes to enable. Absent keeps the legacy `["openai.chat"]` behavior; `[]` disables host inference routes. |
| `concurrency` | Python engine serve only: simultaneous host-owned inference calls (default `1`). `N > 1` requires async gated methods; synchronous methods are rejected. |

A capability has exactly one implementation. Native backends use the sibling `native` block defined in [bundle_execution_abi.md](bundle_execution_abi.md).

`serve.capabilities` controls only host-owned routes (`/health`, `/v1/models`, and `/v1/models/{id}` stay enabled). Current capability IDs are `openai.chat`, `openai.responses`, `openai.completions`, `openai.embeddings`, `openai.moderations`, `openai.audio.*`, `openai.images.*`, `openai.videos`, `openai.audios`, `openai.music`, `openai.realtime`, `anthropic.messages`, `anthropic.count_tokens`, and `anthropic.models`. Unknown or duplicate IDs fail `bundle validate`. `register_routes` remains available for custom routes and keeps its legacy priority over host routes, except the reserved host-owned routes (`/health`, `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, `/v1/music/*`), which bundles must not register. It may return `(method, path)` or `(method, path, hold)` tuples to declare gated custom routes (`hold` is `request` or `job`); see [bundle_serve_protocols.md](bundle_serve_protocols.md) §1.3. Capability behavior and the `ServeEngine` contract are specified in [bundle_serve_protocols.md](bundle_serve_protocols.md).

`openai.*` is the OpenAI-style namespace: it includes OpenAI-compatible IDs and the documented flashcli extension job IDs (`openai.audios`, `openai.music`). Their route ownership rule is in [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §4.1.

`serve.concurrency` sizes the shared host inference gate (default `1`). Every host-owned inference route uses it, including chat, embeddings, moderation, audio, images, and video/audio/music job creation. Values above `1` require async gated methods; synchronous methods are rejected when `concurrency > 1`.

`flashcli bundle validate` checks this manifest field, the entry file, and a
best-effort AST check of directly defined Python `ServeEngine` classes (no venv;
imported/inherited/dynamic classes are skipped). When `concurrency > 1`, it also
checks that the gated methods are async. Declared capability methods are also
enforced when `flashcli serve` / `flashserver` loads the engine; a missing or
synchronous gated method fails serve startup.

### 3.3 `defaults.python_abi`

```json
"python_abi": "312"
```

- Bundle venv Python ABI as a three-digit string.
- Must match the `-py{PY}` suffix in every environment key.
- Omit for native-only bundles; their env keys have no Python suffix.
- An environment may override it only when that platform really uses another ABI.

### 3.4 `defaults.python_dependencies`

```json
"python_dependencies": {
  "torch": { "package": "torch", "index": "auto" },
  "pip": ["numpy", "safetensors", "transformers<4.56", "pillow"]
}
```

| Key | Description |
|-----|-------------|
| `torch` | PyTorch wheel; `index: "auto"` selects the accelerator index from the host. `index` also accepts `rocm6.4`/`rocm10.2` (or `rocm64`/`rocm102`) and a full index URL. Set `false` for bundles that never import torch: an absent key defaults to `torch`, so stub/fixture bundles must opt out explicitly. |
| `pip` | Additional pip packages; direct wheel URLs are allowed (the current AMD bundles install the ROCm SDK wheels this way). |

An environment replaces this block completely when it defines `python_dependencies`.

AMD bundles that import torch must set an explicit ROCm `index` (or a full wheel URL). The host only infers a `rocm*` index when the ROCm runtime tag is available; it does not guess a CUDA index on AMD.

### 3.4.1 `defaults.system` (optional)

Declares host capabilities required before the bundle entry starts. Only v4 bundles
may declare this field. It uses fixed capability tokens; package names are resolved by
the host for the current OS.

```json
"system": {
  "requires": ["c-compiler", "python-headers"]
}
```

| Capability | Use |
|---|---|
| `c-compiler` | Native C compilation, including Triton's runtime C launcher |
| `cxx-compiler` | C++ extensions |
| `python-headers` | `Python.h` for the bundle `python_abi` |

Rules:

- `requires` is a non-empty array of unique tokens.
- `python-headers` requires a valid `defaults.python_abi`.
- Unknown tokens are invalid.
- `system.optional` is not supported.
- Bundles must not supply arbitrary package names or install commands.
- `flashcli models show <ref>` displays requirement status; it never installs.
- `run` / `serve` check these capabilities in the bundle context. Missing capabilities
  fail with the distro package mapping, or are installed automatically when the host is
  root and `FLASHCLI_AUTO_INSTALL_SYSTEM` permits it.

### 3.4.2 `defaults.resources` (flashserver admission)

Declares model-agnostic resource requirements used by `flashserver` placement.
Bundles never select a device, GPU id, `CUDA_VISIBLE_DEVICES`, or placement
policy; the host decides those.

```json
"resources": {
  "min_vram_mib": 12288,
  "gpu_count": 1,
  "min_ram_mib": 16384
}
```

- `min_vram_mib` — free GPU memory (MiB) required **per GPU**. Set it from the
  measured peak usage; the host additionally reserves the small
  `vram_headroom_mib` margin (default 512 MiB).
  Declaring a `resources` block opts into strict validation: a GPU runtime must
  include `min_vram_mib`, otherwise `bundle validate` fails. Legacy bundles with
  no `resources` block validate with a warning and keep running with a
  conservative 6144 MiB placement floor instead.
- `gpu_count` — optional, default `1`. Number of GPUs one model spans. The
  scheduler reserves that many GPUs all-or-nothing.
- `min_ram_mib` — optional, CPU runtime only. Free RAM required for CPU
  placement. CPU is used only when no compatible GPU runtime exists.
- Only these three keys are allowed. Device ids, placement hints, policies, or
  any other key fail `bundle validate`.
- A v4 environment overlay may override the block.
- Admission returns `503`/`409` semantics for `resource_exhausted` and
  `no_compatible_runtime`; see
  [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md).

### 3.4.3 `defaults.runtime_cache` (conditional)

Declares the disk budget for a bundle-owned derived runtime cache. Only
`format_version: 4` bundles may declare it; a v4 environment overlay may override
the block. It is optional only for bundles with no reusable load-time
preprocessing artifacts; bundles that generate reusable startup artifacts MUST
declare it and follow the cache-reuse requirements in §4.7.

```json
"runtime_cache": {
  "capacity_bytes": 21474836480
}
```

| Field | Rule |
|---|---|
| `runtime_cache` | Conditional object (required with reusable startup preprocessing, §4.7); environment overlay may replace it |
| `capacity_bytes` | Required when the block is present; positive integer (bytes); no other fields are allowed |

- Absent block: the host does not create or inject a derived cache directory for
  the bundle.
- When declared, the host creates and injects one directory per bundle
  ref/version at `$FLASHCLI_MODELS_DIR/derived/<bundle-cache-key>/` (the same
  key as `CacheKeyFor`, for example `<repo-name>/<version>/` or
  `<local-id>/local/`). It is exposed as `FLASHCLI_CACHE_DIR` and `{cache_dir}`
  for Python, `native-exec`, and `native-abi`, plus optional
  `FLASHCLI_CACHE_CAPACITY_BYTES`. Cache directories are never shared across
  versions.
- **Purpose and allowed contents.** `runtime_cache` is only for reusable,
  bundle-derived model artifacts that are reconstructed from the bundle's
  declared inputs (bundle files, declared weights, manifest options) and whose
  loss causes recomputation only. Examples: quantized/calibrated/rotated/
  converted checkpoint tensors, preprocessor or kernel-tuning metadata derived
  from the checkpoint, and internal cache markers/locks/temporary staging files.
  It MUST NOT store:
  - generated inference results or request outputs (images, audio, video, OCR
    output, text responses);
  - persistent job stores or job metadata (for example `job.json`,
    `output.mp4`, `audio.wav`), which belong to the category standard's
    configured output/job-store directory (audio/music: see
    [bundle_audio_standard.md](bundle_audio_standard.md) §10.2 and
    [bundle_music_standard.md](bundle_music_standard.md) §6; video: see
    [bundle_video_standard.md](bundle_video_standard.md) §10.2); image and OCR
    outputs are returned inline and never cached;
  - user uploads, logs, secrets, downloaded model weights, or bundle source
    files.

  Deleting `FLASHCLI_CACHE_DIR` must never lose user data, generated outputs, or
  persistent API state.
- The bundle owns **all** cache internals: layout, entry keys, schema/versioning,
  locks, atomic staging/commit, markers, validation, cleanup of old entries, and
  all preprocessing (quantization/calibration/conversion/etc.). The host does not
  inspect or modify internal files.
- At pull/preload/run/serve admission the host computes the current derived size
  and `needed = max(0, capacity_bytes - current_bytes)`, then requires free disk
  space of at least `needed` in the cache parent. Existing usage above
  `capacity_bytes` is a warning/status (`over_capacity`) only: the host never
  rejects the next run/preload solely for exceeding the declared budget and
  never auto-deletes or runs LRU eviction.
- Bundles write/delete only inside `FLASHCLI_CACHE_DIR`; missing
  `FLASHCLI_CACHE_DIR` means an older host without persistent cache support, so
  the bundle should continue without caching unless it requires a newer host.
- Cleanup is explicit and shared with model cache cleanup: model clean /
  `bundle clean --all` removes the derived root, targeted
  `bundle clean --runtime-cache` or API `parts: ["runtime_cache"]` removes only
  the derived cache, `bundle clean --orphans` removes derived caches with no
  usable bundle marker, and shared cache clean leaves it alone.
- Host path checks enforce canonical containment under
  `$FLASHCLI_MODELS_DIR/derived/`: cache paths and their parents must be real
  directories (no symlink escapes or traversal), and cleanup only removes
  contained directories. Bundle code is trusted; these checks are a
  containment/cleanup boundary, not an OS sandbox.
- Optional Python helper: `flashcli_bundle.cache.cache_dir()` (alias
  `runtime_cache_dir()`), `cache_capacity_bytes()` (alias
  `runtime_cache_capacity_bytes()`), `runtime_cache_contains()`, and
  `safe_remove_runtime_cache_path()`.

### 3.5 `defaults.env`

Engine-mode environment variables applied before the entry runs. Values may use `{models_dir}`, `{bundle_root}`, and (when `runtime_cache` is declared) `{cache_dir}`. An environment merges its own `env` map over defaults. Script mode does not apply `defaults.env`; it receives the `FLASHCLI_*` variables in §4.5.

### 3.6 `defaults.weights`

```json
"weights": {
  "source": "huggingface",
  "repo": "lerobot/pi05_libero_finetuned_v044",
  "revision": "0123456789abcdef0123456789abcdef01234567",
  "alternates": {
    "source": "modelscope",
    "repo": "lerobot/pi05_libero_finetuned_v044",
    "revision": "89abcdef0123456789abcdef0123456789abcdef"
  },
  "require_norm_stats": true
}
```

| Field | Description |
|-------|-------------|
| `source` | `huggingface` or `modelscope` (primary source; kept compatible with older hosts) |
| `repo` / `revision` | Model id + **full 40-character commit SHA (required for releases)** |
| `alternates` | Optional **single object** naming the complementary hub; only supported on format_version 4. When present, primary and alternate MUST be one `huggingface` and one `modelscope` (no duplicate source, no array). Shared filters/readiness fields apply to both; each side may set its own `repo`, `revision` (omitted defaults to `main`), and optional `endpoint`. |
| `allow_patterns` | Optional file filter; omit for the full repo |
| `require_norm_stats` | Set `true` for VLA policies that need norm stats |
| `weights_dir` | Optional relative subdirectory; **default is unset** |

Primary and `alternates` are peer download sources. The cache directory is keyed by the **actually selected** source (`source + repo + revision` readable dir + hash) under `~/.flashcli/models/store/<source>/...`; extra weights default to `<store>/extra/<key>/` under the selected main store. Local cache lookup checks every declared source first and reuses any complete ready cache (offline), regardless of mirror state. Only when none is cached does the host select a source: `FLASHCLI_WEIGHTS_SOURCE` (`auto` default; explicit `huggingface`/`modelscope` must match a source declared by that multi-source block, while single-source blocks always use their only source) or, for `auto`, the domestic-mirror switch (`mirror.Enabled()` on prefers ModelScope, off prefers Hugging Face). A failed source is retried only; the host does **not** fall back to the other source.

**Release requirement:** every primary and alternate `revision` MUST be an immutable full commit SHA. `main`, `master`, branch names, and moving tags are invalid for a published bundle. Pin the exact commit used for validation so the cached weights and the published bundle stay reproducible. `extra_weights.*.revision` follows the same rule. Publishers must verify every declared source is actually fetchable (for example pull once with `FLASHCLI_WEIGHTS_SOURCE=huggingface` and once with `modelscope`); `flashcli bundle validate` only checks static format.

Do not set `weights_dir: "checkpoint"` for new v4 bundles unless an explicit layout is required.

### 3.7 `defaults.extra_weights`

```json
"extra_weights": {
  "tokenizer": {
    "source": "huggingface",
    "repo": "Qwen/Qwen3-1.7B",
    "revision": "0123456789abcdef",
    "allow_patterns": ["tokenizer.json", "tokenizer_config.json", "vocab.json", "merges.txt"]
  }
}
```

| Field | Description |
|-------|-------------|
| `source` / `repo` / `revision` | Sidecar repo coordinates; `revision` must be a full immutable commit SHA |
| `alternates` | Same single-object complementary-hub rule as `weights` (optional, format_version 4) |
| `allow_patterns` / `require_any_patterns` | Download/readiness filters |
| `weights_dir` | Optional relative path; **default `extra/<key>`** under the main weights store |
| `require_norm_stats` | Optional readiness condition |

`weights_dir` must be relative and must not contain `..`.

### 3.7.1 `defaults.extra_pull`

`extra_pull` entries accept the same optional `alternates` object as `weights` / `extra_weights`; local cache is checked across all declared sources before selecting one with the same `FLASHCLI_WEIGHTS_SOURCE` / mirror rules.

### 3.8 `defaults.run_options` / `defaults.serve_options`

These are the only source of defaults for bundle-specific CLI flags. `flashcli --help` is generated from them.

| Field | Required | Description |
|-------|----------|-------------|
| `name` | yes | Python keyword / CLI name (snake_case) |
| `type` | no | `string` (default), `integer`, `float`, `boolean` |
| `default` | no | Value when the user omits the flag |
| `help` | yes | Help text |
| `phase` | no | `load` / `predict` (run) or `load` / `warmup` (serve) |
| `flag` | no | Long CLI name; defaults to `name` with `_` → `-` |

Host-provided flags such as `--checkpoint`, `--host`, and `--port` are not declared here. Bundle-level options such as `--accuracy-level` are declared in these option lists for engine mode (see §2.7; under `variants.<name>` when the bundle has variants); in script mode these entries are documentation-only, and native backends receive undeclared flags directly. An environment may replace the option list.

### 3.9 `environments`

```json
"environments": {
  "sm120-cu130-linux-x86_64-py312": {
    "runtime": "runtime/sm120-cu130-linux-x86_64-py312",
    "env": { "FLASHRT_PRECISION": "fp8" }
  }
}
```

| Subfield | Required | Description |
|----------|----------|-------------|
| `runtime` | conditional | Relative path to a shared runtime directory; optional for pure-Python/CPU environments and required for native entries |
| `match` | fallback only | Multi-dimensional fallback selector (`os`, `arch`, `python_abi`, optional `vendor`, `sm`, `cuda`, `gfx`/`rocm`, or the generic `accel`/`runtime`) |
| `entry` | no | Platform-specific entry override |
| `python_abi` | no | Platform Python ABI override |
| `python_dependencies` | no | Full replacement of defaults |
| `env` | no | Map merged over defaults |
| `weights` / `weights_dir` | no | Platform-specific weights/layout |
| `extra_weights` | no | Platform-specific sidecars |
| `run_options` / `serve_options` | no | Full replacement |
| `post_pull` / `extra_pull` | no | Platform-specific resource handling |
| `runtime_cache` | no | Platform-specific derived runtime-cache budget (merged/replaced per `defaults.runtime_cache`) |
| `runtime_abi_version` / `exec_protocol_version` | no | Native version axes |

An entry without `match` is an exact env key. Multiple exact env keys may point to the same `runtime` directory when they reference compatible environments; the directory is stateless and must use one OS extension family (`.so` for Unix, `.pyd` for Windows). A missing/empty `runtime` means pure Python (CPU fallback): no native `.so`/`.pyd` is loaded.

#### 3.9.1 Fallback matching

```json
"nvidia-linux-py312": {
  "runtime": "runtime/rtx-fat-linux-py312",
  "match": {
    "os": "linux",
    "arch": "x86_64",
    "python_abi": "312",
    "vendor": "nvidia"
  }
},
"cpu-linux-py312": {
  "match": {
    "os": "linux",
    "arch": "x86_64",
    "python_abi": "312",
    "vendor": "cpu"
  }
}
```

- Exact env key wins.
- Fallbacks are considered only when no exact key matches.
- All fallbacks require `os`, `arch`, and `python_abi`.
- More match dimensions = higher priority. No `priority` field.
- Two fallbacks with the same specificity that can match the same host are invalid and MUST fail `bundle validate`/`pack`.
- Mutually exclusive fallbacks (e.g. `vendor: nvidia` vs `vendor: amd`) are allowed.
- `runtime` may be omitted for a CPU fallback.
- AMD fallbacks use `vendor: amd` plus `gfx` (for example `gfx1151`) and `rocm` (for example `102`). A loose match never crosses vendors or gfx architectures.
- `vendor: cpu` on a non-CPU runtime cell is a **legacy compatibility workaround** from the first AMD bundles. New bundles MUST use the exact `gfx...-rocm...` key or an AMD-specific `match` block; `bundle validate` warns for the legacy form, and packagers must not use it for new bundles.
- Packaging helper: `flashcli doctor --json --python-abi <abi>` prints the detected `vendor`/`accel`/`runtime_tag` and the exact `env_key` for the current host. Cross-target builds must pass the target key explicitly.

### 3.10 Build provenance (which sources built this bundle?)

Published manifests record the immutable source repositories used to build the bundle. The schema is extensible beyond FlashRT:

```json
"build": {
  "sources": [
    {
      "name": "flashrt",
      "source": "https://github.com/flashrt-project/FlashRT.git",
      "commit": "66b18eb766e73e2fcad406bc622bd3bfd70664c1"
    },
    {
      "name": "wan",
      "source": "https://github.com/Wan-Video/Wan2.2.git",
      "commit": "0123456789abcdef0123456789abcdef01234567"
    }
  ]
}
```

- `name` is a stable identifier (`flashrt`, `flashrt-nexus`, `wan`, …); `source` is the repository URL; `commit` is the full 40-character commit SHA.
- Include every source that contributes runtime/Python artifacts. `flashrt` is required for bundles built on FlashRT.
- All `environments` in one bundle must use the same `build.sources` list. If a runtime cell needs a different source/commit, publish it as a separate bundle.
- Do **not** publish generated details such as `runtime_version`, `build_id`, `target`, `features`, `native_artifact_tag`, or tags. They remain in the maintainer-only `.build/manifest-overlay.json`.
- `pack` writes this minimal object from the overlay. If an older overlay has no `sources`, pack synthesizes `flashrt` from the overlay/`git remote get-url origin` + `git rev-parse HEAD`.
- Read `dist/flashcli-bundle.json`, or run `flashcli models show <ref>`.
- `substrate/VERSION` remains a bundle-specific diagnostic, not a substitute for `build`.

### 3.11 Full example

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "pi05_libero",
  "description": "Pi0.5 LIBERO VLA",
  "build": {
    "sources": [
      {
        "name": "flashrt",
        "source": "https://github.com/flashrt-project/FlashRT.git",
        "commit": "66b18eb766e73e2fcad406bc622bd3bfd70664c1"
      }
    ]
  },
  "defaults": {
    "entry": { "run": { "module": "run", "attr": "main", "mode": "script" } },
    "python_abi": "312",
    "resources": { "min_vram_mib": 12288 },
    "python_dependencies": {
      "torch": { "package": "torch", "index": "auto" },
      "pip": ["numpy", "pyyaml", "safetensors", "pillow"]
    },
    "run_options": [
      { "name": "prompt", "type": "string", "help": "Task instruction.", "phase": "predict" }
    ],
    "weights": {
      "source": "modelscope",
      "repo": "lerobot/pi05_libero_finetuned_v044",
      "revision": "0123456789abcdef0123456789abcdef01234567",
      "require_norm_stats": true
    }
  },
  "environments": {
    "sm120-cu130-linux-x86_64-py312": {
      "runtime": "runtime/sm120-cu130-linux-x86_64-py312"
    }
  }
}
```

---

## 4. Entry rules

### 4.1 Module location and imports

- `entry.*.module` maps to `{module}.py` (or a package directory) under the bundle root. It may live at the root or inside the selected environment's runtime directory.
- The bundle root is added to `sys.path` first. The selected environment's runtime directory is appended to `sys.path` when it exists, so per-environment `flash_rt/` and helpers are importable without entry changes. A root `flash_rt/` takes precedence over a runtime-local one.
- Module names are passed to `importlib.import_module`, so a path segment may contain `-` (for example `sm120-cu130-linux-x86_64-py312.run`). Literal `import sm120-cu...` syntax is not valid; use relative imports or `importlib` inside the module.
- Entry code may depend on **`flashcli_bundle`** only. Do not `import flashcli` (the CLI package).

### 4.2 Native `.so`/`.pyd` loading

Before invoking the entry, flashcli:

1. Selects the runtime directory declared by the selected environment.
2. Registers its `.so`/`.pyd` files as extension modules (import names such as `flash_rt_kernels`, `flash_rt_fa2`; no env suffix). A runtime directory with no native files is valid and is treated as a Python-only environment root. On Windows, runtime/torch/CUDA DLL directories are registered with `os.add_dll_directory` before loading `.pyd` modules.
3. Adds the bundle root to `sys.path` first, then appends the selected runtime directory so `import flash_rt` and local helpers work.

Script mode must not load native extensions through environment variables or manual `dlopen`/`LoadLibrary`.

### 4.3 Engine mode

`RunEngine.load(checkpoint, preset, **options)` loads weights; `RunEngine.predict(...)` runs inference. `ServeEngine` always requires `model_id`, `load`, and `warmup`; chat capabilities require `chat`/`chat_stream` or `chat_async`/`chat_stream_async`. Declared capabilities may add `embed`, `moderate`, `transcribe`, `speech`, `generate_images`, video/audio/music job methods, `count_tokens`, and `realtime_session`. See [bundle_serve_protocols.md](bundle_serve_protocols.md) for the full contract and capability-to-endpoint mapping. Read defaults via `flashcli_bundle` helpers; do not duplicate manifest defaults in code.

#### 4.3.1 `model` handling

In engine mode, `model` is opaque: the host never guarantees that it equals the bundle's `model_id`. A bundle must never validate it against `model_id` — neither when served directly by `flashcli serve` nor when proxied by `flashserver`. Use `model_id` for identity and responses.

| Frontend | `model` value | Bundle behavior |
|---|---|---|
| `flashserver` host-owned standard routes (OpenAI/Anthropic + documented extension job APIs) | any value; the host resolves and selects the model | ignore for identity; never validate; responses use `model_id` |
| `flashserver` custom path (`register_routes`) | forwarded as sent (the selected value is a FlashHub `namespace/model` id); the `?model=` query is stripped | treat as opaque; never validate; ignore the query selector |
| direct `flashcli serve` | any value; clients may send anything | treat as opaque; never validate; never return `model_not_found` |

See [bundle_serve_protocols.md](bundle_serve_protocols.md) §1.2 and §5.0 for the protocol detail.

### 4.4 Script mode

`def main(argv: list[str] | None = None) -> int | None` receives bundle flags; weights come from environment variables. `run_options`/`serve_options` are documentation-only in script mode.

In `serve`, script mode owns the HTTP server, routes, SSE/WS, and protocol; the host does not mount `/health`, `/v1/models`, OpenAI/Anthropic routes, or extension job routes, and `serve.capabilities` is invalid. See [bundle_serve_protocols.md](bundle_serve_protocols.md) §1.

### 4.5 Entry environment variables

| Variable | Mode | Description |
|----------|------|-------------|
| `FLASHCLI_CHECKPOINT` | script | Absolute main-weights directory |
| `FLASHCLI_BUNDLE_ROOT` | script | Absolute bundle root |
| `FLASHCLI_PRESET` | script | Bundle ref string |
| `FLASHCLI_EXTRA_WEIGHT_<KEY>` | script | Absolute path for `extra_weights.<key>` |
| `FLASHCLI_CACHE_DIR` | script + engine | Absolute derived runtime-cache root, injected only when the manifest declares `runtime_cache` |
| `FLASHCLI_CACHE_CAPACITY_BYTES` | script + engine | Declared `runtime_cache.capacity_bytes` (decimal string), when declared |
| manifest `env` / `defaults.env` | engine | Author-defined keys; supports `{models_dir}`, `{bundle_root}`, `{cache_dir}` |

`native-exec` receives the same cache env variables and supports `{cache_dir}` (and `{cache_capacity_bytes}`) in command args and `native.env`; `native-abi` receives them in config placeholders. See [bundle_execution_abi.md](bundle_execution_abi.md).

Do not rely on internal variables such as `FLASHCLI_RUNTIME_ID`, `FLASHCLI_IN_BUNDLE_VENV`, or host path config.

### 4.6 File mapping

| Manifest | File in publish package |
|----------|-------------------------|
| `entry.run.module: "run"` | `run.py` with `RunEngine` or `main` |
| `entry.serve.module: "serve"` | `serve.py` with `ServeEngine` or `main` |
| Both | Both files are required |

The file path is always `{entry.*.module}` under the bundle root; it may be at the root or inside the selected environment's runtime directory (for example `entry.run.module: "sm120-cu130-linux-x86_64-py312.run"`).

### 4.7 Startup preprocessing and cache reuse (normative)

Bundles MUST minimize load/startup time and MUST NOT repeat expensive deterministic preprocessing on every load.

- **Persist reusable startup artifacts.** Any load/startup step that deterministically derives reusable artifacts from the bundle's declared inputs and takes non-trivial time MUST write them under `FLASHCLI_CACHE_DIR` (`defaults.runtime_cache`, §3.4.3) and load them from there on later runs. Examples: quantized/calibrated/rotated/converted/fused/packed checkpoint weights; derived tokenizer/processor/index tables; expensive kernel/tuning selection results; model-specific serialized preprocessing outputs. Request outputs and persistent job stores are forbidden there (§3.4.3).
- **Cache hit MUST skip preprocessing.** When a matching cache entry exists and passes cheap validation, the bundle MUST load the derived artifact directly and MUST NOT invoke the generation/preprocessing path again, recompute the artifact, or overwrite it. Cache validation MUST reject stale or incompatible entries when any key input changes.
- **Complete cache key.** Cache key material MUST cover every input that can change the derived result: schema/version, source identity (weights `source`/`repo`/`revision`), bundle name/version, preprocessing code version (the code that produces the cached bytes, not loader or serving code; §4.8.4), relevant options/parameters, and target hardware/runtime env key. Store the material (for example `key.json`) in the entry for diagnosis. Anything not represented in the key MUST NOT affect the result.
- **Atomic entry contract.** Bundle owns layout, keys, markers, and validation. Cache metadata MUST include the complete key material above and allow detecting truncated/partial payloads (for example size/checksum). Writes MUST stage under a temporary path inside `FLASHCLI_CACHE_DIR`, write a completeness marker last, then atomically rename; concurrent writers MUST be serialized (lock or single-writer discipline) or use create-or-reuse atomic rename so a losing writer discards its temporary copy and uses the existing entry. Partial/temporary entries MUST never be treated as hits. The bundle MUST clean obsolete schema and temporary entries. Self-limit writes with `FLASHCLI_CACHE_CAPACITY_BYTES` when present by replacing/cleaning its own obsolete entries rather than expecting host eviction; exceeding the budget is warning-only and MUST NOT by itself fail startup. Missing `FLASHCLI_CACHE_DIR` (older host) falls back to uncached startup unless the bundle requires a newer host (§3.4.3).
- **Cache failures MUST NOT fail `load()` or startup.** A corrupt, unreadable, or incompatible entry is logged, treated as a miss, rebuilt from source, and replaced. If saving the new entry fails (read-only filesystem, disk full, permission error), log the failure and continue serving from the in-memory result.
- **Startup cache observability.** Log one hit/miss line per startup cache lookup with entry path and timing: on a hit include the loaded path and load time; on a miss include generation/calibration time and the saved path. For engine-mode serve this time falls inside `load_ms` of `startup phase=infer_prepare` ([logging_standard.md](logging_standard.md)).
- **Prefer published prepared weights.** When quantization, calibration, or other deterministic preprocessing can be performed ahead of time and published as pre-quantized/prepared weights, publishing them is preferred; target-host startup caching remains the fallback for artifacts that must be derived on the target.
- **Startup path hygiene.** Avoid side effects and heavy work at module import; keep optional/heavy dependencies lazy; do not read the checkpoint repeatedly or copy large tensors redundantly; do not perform network calls during load/startup (the host prepares weights offline); capture only required CUDA graphs/warmup work and defer optional modalities/features until requested; do not recompute immutable startup metadata/tuning on every start when it can be cached. Large prepared weights additionally follow the load-path rules in §4.8.
- **Acceptance verification.** Before publishing, verify on the target runtime that: (1) first load writes the derived entry under `FLASHCLI_CACHE_DIR`; (2) a second load with the cache present hits it and skips the preprocessing path; (3) corrupt/partial cache rebuilds correctly; (4) a failed save still serves and is logged; (5) over-capacity is warning-only; (6) targeted cleanup removes the cache and the next start rebuilds; (7) hit/miss log lines include path and timing. Publishers SHOULD record first-vs-cached load timing in the bundle README or validation notes.

**GPTQ calibration caches.** A load-time GPTQ calibration cache (quantization
and any scales computed in the same calibration pass) MUST also include the
calibration data content hash, sample count, and calibration algorithm settings
(damping, group size, act order, sequential mode, target precision) in its key;
changing any of these MUST invalidate the entry.

### 4.8 Large-weight load path and memory residency (normative)

§4.7 makes expensive preparation run once. This section governs how prepared weights are **loaded** on a cache hit, so that startup is bounded by what the first request needs instead of by the total model size. It applies to every bundle whose prepared or cached weights exceed about 1 GB; it matters most for MoE models and for models larger than device memory.

#### 4.8.1 Classify tensors by runtime residency

Every prepared tensor belongs to exactly one class. The cache layout and the load path follow the class.

| Class | Typical tensors | Load rule |
|---|---|---|
| Device-resident | Dense/attention/norm weights, router and shared experts, `lm_head`, MoE experts when all of them fit in VRAM | MUST be on the device before the first request; load in bulk (below) |
| Host-resident, read by device kernels | MoE routed experts that do not fit in VRAM, offloaded layers, host-side embedding tables | MUST NOT be copied into page-locked memory on every start when the platform can read pageable memory; memory-map the cache file (below) |
| Host-only small state | Per-expert scales/alphas, small tables the Python side may modify | Read into ordinary memory |
| Large sparse lookup tables | Tables of tens of GB of which a request reads a few rows | Memory-map from the checkpoint or cache; never load whole |

- **Layout follows residency.** Store each class in one (or a few) large files, not in per-tensor containers: device-resident tensors aligned to at least 256 bytes, host-mapped tensors aligned to 2 MiB and ordered as the forward pass reads them (layer order). Keep tensor offsets, dtypes and shapes in a metadata file and write the completeness marker last (§4.7). Deserializing per-tensor containers into temporary CPU tensors and copying them again doubles memory traffic and MUST NOT be the hit path for large weights.
- **Device-resident bulk load.** Read the file with several threads into a few small page-locked bounce buffers (at most about 4 MiB each, double-buffered per worker) and copy them asynchronously into one preallocated device arena; tensors are views into the arena. Do not allocate page-locked buffers per tensor or one buffer the size of the model: once the page cache fills RAM (the steady state of a cached model), large page-locked allocations stall in kernel memory compaction, and caching pinned allocators may round requests up to the next power of two.
- **Host-resident tensors are mapped, not copied.** When the device can read pageable host memory (NVIDIA: `CU_DEVICE_ATTRIBUTE_PAGEABLE_MEMORY_ACCESS` = 1, i.e. HMM or ATS), map the cache file read-only and pass the mapped addresses to the kernels; pages are faulted in when first used. A page-locked copy costs about as much as reading the file, keeps a second copy in RAM, and pushes the cache file out of the page cache, so every start reads the disk again. Without pageable access, fall back to copying into page-locked memory, one allocation per tensor. Registering file mappings as page-locked memory (`cuMemHostRegister`) is not supported and is not a substitute.
- **Mappings are read-only and live for the process.** Keep the mapping object alive as long as any tensor or captured graph holds its addresses. Code that modifies host-resident weights (for example re-calibration) MUST work on a private copy.
- **Fallbacks never regenerate.** A valid cache entry that fails on the fast path (mapping, allocation) MUST be retried through a slower path (for example page-locked copy) before it is treated as a miss; a miss re-runs the whole preparation.
- **Layout migration.** When the cache layout changes but the prepared bytes do not, convert an existing entry of the previous layout once, under the cache lock, and remove it afterwards, instead of preparing from the checkpoint again.

#### 4.8.2 Weights larger than device memory (MoE and offload)

| Model shape | Startup plan |
|---|---|
| All weights fit in VRAM (dense or MoE) | Everything is device-resident (§4.8.1); no host tier |
| MoE whose routed experts do not fit | Dense layers, router and shared experts device-resident; routed experts host-mapped behind a device expert cache filled on demand. The first request reads only the experts it routes to |
| Dense model larger than VRAM | Offloaded layers host-mapped and streamed layer by layer with the next layer prefetched |
| Model with very large sparse tables | Tables memory-mapped from the checkpoint; rows gathered per request |

- **Ready means device-resident only.** The first request may start as soon as the device-resident class is loaded; the host tier is read on demand.
- **No speculative bulk work on the critical path.** Do not fill the device expert cache, or pre-build device mappings for the whole host tier (for example `cuMemAdvise(SET_ACCESSED_BY)` + `cuMemPrefetchAsync` on HMM memory), before or during the first requests by default. Bulk mapping competes with the requests' own page faults and allocations inside the driver and adds teardown time at exit; offer it only as an opt-in.
- **Document the RAM needed to keep the host tier cached** (host tier + process + headroom) in the bundle README; below that the bundle still works but re-reads from disk.

#### 4.8.3 Cold start (cache files not in the page cache)

- **Background fill.** A background thread reads the missing parts of the host-tier file in file (= layer) order; it checks residency first (`mincore`) and skips cached ranges, so a warm start costs nothing.
- **Demand readahead.** When the model knows which parts it needs shortly before using them (an MoE layer's routing, a prediction of the next layer's routing), read exactly those byte ranges ahead of the device, with a pool of threads issuing buffered reads of at most about 1 MiB and many requests in flight. On NVMe this is several times faster than `posix_fadvise(WILLNEED)` on the same ranges. Pause the background fill while demand reads run. Do this only on eager paths, never while a CUDA graph is being captured.
- **Hand-off at exit.** If the process exits before the fill completes (for example a one-shot `flashcli run`), hand the remaining fill to a detached, low-priority reader (one at a time per file) so the next start is warm.

#### 4.8.4 Startup overlap and one-shot runs

- **Overlap independent work.** Start CPU-only startup work (tokenizer/processor construction) on a thread before importing the heavy framework, so it overlaps the framework import and the weight load. When the tokenizer class is known from the checkpoint config (for example `auto_map`), load that class directly instead of a generic auto-loader that imports every model package; verify identical token ids and chat rendering.
- **Capture graphs that will be replayed.** Capture per-shape CUDA graphs on serve warmup or when a shape recurs, not on the first request of a one-shot run; keep benchmark modes measuring replays.
- **Background CUDA work vs. capture.** Background threads that issue CUDA calls (stream/event queries or synchronizations) MUST be serialized with CUDA graph capture (for example a lock held around capture), because such calls from another thread invalidate a global-mode capture.
- **Cache key vs. loader code.** The "preprocessing code version" in the cache key (§4.7) identifies the code that produces the cached bytes; it MUST NOT be a hash of loader or serving code, so that load-path changes keep existing caches valid.

#### 4.8.5 Measuring startup

- Report the time until the first output is printed and the process exit time separately, for a **warm** start (cache files in the page cache) and a **cold** start (page cache dropped, as after a reboot), with at least three runs each.
- After a run, check the page-cache residency of the cache files (`mincore`/`fincore`): a warm start must leave them cached.
- Show that the new load path changes nothing else: identical greedy outputs against the previous release, identical cache bytes from a fresh preparation and from a layout conversion, and no steady-state throughput regression.
- Record the numbers in the bundle README (§4.7 acceptance verification).

---

## 5. Native `.so`/`.pyd` layout and naming

### 5.1 Environment key

```text
{platform_tail}-{os}-{arch}-py{PY}
```

| Segment | Meaning | Example |
|---------|---------|---------|
| `platform_tail` | Opaque platform/runtime id | `sm120-cu130` |
| `os` | OS | `linux` / `windows` (canonical exact-key segment) |
| `arch` | CPU arch | `x86_64` |
| `PY` | Python ABI | `312` |

Native-only bundles omit the `-py{PY}` segment. Non-NVIDIA platform tails are allowed (e.g. `gfx942-rocm611`).

### 5.2 Directory rules

1. Native `.so`/`.pyd` files live directly in the runtime directory declared by `environments.<key>.runtime`. The path is arbitrary; the examples use `runtime/<dir>/` as a convention.
2. Multiple environments may point to the same runtime directory and share the same `.so`/`.pyd` files. A shared directory must be single-OS: its native extensions must match every referencing environment's OS, so mixing `.so` and `.pyd` in one shared cell is rejected.
3. Do not ship `.so`/`.pyd` at the bundle root or under `lib/`.
4. `flash_rt/` is optional. If present, it contains Python source only, no `.so`/`.pyd`, `.pyc`, or `__pycache__`.
5. On sync, end users download the selected runtime directory, plus every common file outside all declared runtime directories. Other environment runtime directories are not downloaded.
6. A runtime directory with no `.so`/`.pyd` is a Python-only environment root. Per-environment code placed there is downloaded only for that environment.

### 5.3 Runtime loading and filename conventions

```text
{module_base}-{flashrt_abi}-{build_tag}.{so|pyd}
```

- The selected `environments.<key>.runtime` directory already binds OS, arch,
  accelerator, and Python ABI. The host discovers every `*.so`/`*.pyd` file
  directly inside that directory; **individual filenames are not a
  compatibility or acceptance contract**.
- The Python import name is the leading identifier before the first `.` or
  `-` (for example `flash_rt_fa2.cp312-win_amd64.pyd`,
  `flash_rt_fa2.cpython-312-x86_64-linux-gnu.so`, `flash_rt_fa2.pyd`, and
  `flash_rt_fa2-{build_tag}.so` all register as `flash_rt_fa2`). The extension
  must export the matching `PyInit_<name>` symbol.
- Directly loaded runtime extensions keep the FlashRT module namespace: the
  logical import name must start with `flash_rt`. Native-only helper libraries
  that the host must not auto-load as Python extensions belong under
  `substrate/`; non-extension dependencies explicitly loaded by bundle Python
  code (for example a DLL loaded with `ctypes`) may stay beside the runtime
  code. `flashcli bundle validate` rejects non-`flash_rt` Python extensions
  directly in the selected cell.
- The pattern above remains the recommended FlashRT build-tag convention for
  tooling (`{module_base}`, optional `flashrt_abi` and `build_tag`), but the
  runtime does not parse or require those tags, or bind them to the env key.
  CPython ABI-tagged or plain extension names are equally valid. Extension
  family must match the environment OS (`linux`/`macos` -> `.so`, `windows` ->
  `.pyd`).
- Prefer one artifact per module per runtime directory. If several files map to
  the same import name, the host tries them in filename order and uses the
  first that loads; compatibility remains the publisher's responsibility.
- Fat binaries (multiple SM architectures/PTX) are allowed; compatibility is the publisher's responsibility.

### 5.4 Matrix notes

- Each supported `(SM, CUDA, python_abi)` combination gets one environment key.
- All cells should expose the same `module_base` set unless a platform genuinely differs.
- A release may contain one environment (current host) or a full matrix, but the manifest's `environments` must match the uploaded runtime directories exactly.

---

## 6. Pre-publish checklist

- [ ] `format_version: 4`, `protocol_version: 1`
- [ ] `defaults` non-empty; `environments` non-empty
- [ ] Every native environment has `runtime`; pure-Python/CPU environments may omit it
- [ ] No `variants`, `backends`, `entries`, or top-level `runtime`
- [ ] Native entries: `runtime_abi_version` / `exec_protocol_version` set exactly for the declared `kind`
- [ ] `flashcli-bundle.json` at publish root
- [ ] Every Python `entry.*.module` has a matching file and symbol
- [ ] `python_abi` + `python_dependencies` present for Python entries; any `-py` suffix on an env key matches `python_abi`
- [ ] Every non-empty `environments.<key>.runtime` directory exists; any native `.so`/`.pyd` files directly inside it match the environment OS, native-only helpers live under `substrate/`, and explicitly loaded DLL dependencies follow the bundle loader (or no native files for a pure-Python root)
- [ ] Files that must not be shared are inside the environment runtime directory; all other files are intentionally common
- [ ] Shared runtime directories are referenced by compatible environments; no ambiguous fallback
- [ ] No stray `.so`/`.pyd` at bundle root, under `lib/`, or inside `flash_rt/`
- [ ] `flash_rt/` is optional. If present at the bundle root it is common to all environments; if per-environment it lives inside that runtime directory
- [ ] `build.sources[]` present with `name` + `source` + `commit`; all environments use the same sources
- [ ] Every `weights`, `alternates`, and `extra_weights` revision is a full immutable commit SHA (no `main`/`master`/branch/tag)
- [ ] If `alternates` is present it is a single complementary hub object (one `huggingface` + one `modelscope`), and both declared sources were pulled successfully with `FLASHCLI_WEIGHTS_SOURCE=<source>`
- [ ] Reusable load-time preprocessing is declared via `runtime_cache` (v4-only, only `capacity_bytes`) and verified to write once, hit cache and skip generation on later loads, rebuild on corrupt/stale cache, keep cache failures non-fatal and logged, emit a hit/miss log line with path/timing, and fall back when `FLASHCLI_CACHE_DIR` is absent (§4.7)
- [ ] `dist/` contains no derived runtime-cache artifacts; generated outputs and job stores stay outside `FLASHCLI_CACHE_DIR` (§3.4.3)
- [ ] Startup avoids import-time heavy work, redundant checkpoint reads, and network calls; first-vs-cached load timing verified where caching applies (§4.7)
- [ ] Prepared weights above about 1 GB follow §4.8: cache files laid out by residency class; device-resident tensors bulk-loaded through small page-locked bounce buffers; host-resident tensors memory-mapped (page-locked copy only as the fallback without pageable device access); a valid entry that fails on the fast path is retried before it counts as a miss
- [ ] MoE and larger-than-VRAM models: the first request waits only for the device-resident class; no default bulk pre-mapping of the host tier; cold start uses demand readahead plus background fill with exit hand-off; warm and cold startup measured (first output and exit, at least three runs each) with outputs identical to the previous release (§4.8.5)
- [ ] `flashcli bundle validate` passes (static format only)
- [ ] Engine mode: `model` is opaque; the bundle never validates it against `model_id` (see §4.3.1)
- [ ] Bundles that support dynamic precision switching declare `accuracy_level` / `--accuracy-level` (see §2.7)
- [ ] Smoke `flashcli run` / `serve` on the target GPU
- [ ] `dist/` is minimal: no dev artifacts, tests, refs, caches, unused model/frontend modules, or weights
- [ ] `flash_rt/` contains only modules reachable from the entry and manifest-declared options
- [ ] After upload, `bundle.repo` returns the full `files[]` list including `.so` URLs

---

## 7. Related docs

| Doc | Content |
|-----|---------|
| [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) | 简体中文 |
| [model_bundle_standard.md](model_bundle_standard.md) | Refs and end-user runtime flow |
| [bundle_execution_abi.md](bundle_execution_abi.md) | Native entry contracts |
| [bundle_serve_protocols.md](bundle_serve_protocols.md) | Engine-mode OpenAI/Anthropic serve integration |
| [bundle_builder_guide.md](bundle_builder_guide.md) | Maintainer build/release workflow |
| [flashcli-bundle/README.md](../flashcli-bundle/README.md) | `flashcli_bundle` Python API |
