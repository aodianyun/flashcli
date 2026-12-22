# TTS bundle standard (OpenAI-compatible speech, format_version 4, engine mode)

<p align="right"><strong>English</strong> · <a href="bundle_tts_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** The generic manifest, layout, entry, runtime, weights, and publishing rules remain authoritative in [bundle_publish_standard.md](bundle_publish_standard.md) (zh: [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)). This page adds only TTS-specific requirements.
>
> **Host-owned serving behavior.** In engine mode the host owns the base routes (health, models), authentication, the concurrency gate, request parsing, the error envelope, and the HTTP/SSE transport. These are defined in [bundle_serve_protocols.md](bundle_serve_protocols.md) (zh: [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)). A bundle must not reimplement host-owned routes; this page only defines what the TTS engine files and `ServeEngine.speech()` must do.
>
> **You will generate code.** Any script-mode bundle or self-hosted HTTP layer you were given is a reference for model maths only. Discard it and generate only the engine-mode files described here.

This standard is the acceptance contract for a publishable FlashCLI TTS bundle built from scratch for any TTS model. `model` is single-valued: one bundle serves one TTS model through one execution implementation. §12 (Appendix A) contains a complete reference implementation; §10 is the authoritative checklist and the only place acceptance criteria are defined. If any text conflicts with §10, §10 wins.

---

## 0. What you are building

In **engine mode** the FlashCLI host owns HTTP:

| Owned by the host | Owned by the bundle |
|---|---|
| FastAPI app, uvicorn, routes | model loading + inference |
| `POST /v1/audio/speech` parsing | `ServeEngine.speech()` |
| `/v1/models`, `/v1/models/{id}` | `ServeEngine.model_id` |
| inference queue beyond the `serve.concurrency` slots (`429 queue_full` + `Retry-After: 5` only when full) | (nothing — no locks) |
| protocol errors, response headers | raising `HTTPException` for 4xx |
| weight download (per manifest) | using the `checkpoint` path passed to `load()` |

So a TTS bundle is: **manifest + `serve.py` (ServeEngine) + `engine.py` (model maths) + `audio_encode.py`**.

---

## 1. Output tree (exactly this)

```
<bundle>/
├── flashcli-bundle.json      # manifest, format_version 4      (§6)
├── serve.py                  # class ServeEngine                (§3; code in §12)
├── audio_encode.py           # response_format encoding         (§4; code in §12)
├── engine.py                 # model adapter                    (§5)
├── flash_rt/                 # optional, Python only, no .so/.pyd
└── runtime/<env-key>/        # native .so (Unix) or .pyd (Windows), one dir per environment
```

The per-environment root layout in [bundle_publish_standard.md](bundle_publish_standard.md) §2.3 is also valid: `serve.py`, `engine.py`, `audio_encode.py`, `flash_rt/`, and native artifacts may live directly under `runtime/<env-key>/` instead of the bundle root.

Rules

- Files at the bundle root are **public**: downloaded for every environment. Keep them small.
- Native `.so` (Unix) or `.pyd` (Windows) only inside an environment's `runtime` directory. Never at root, never in `flash_rt/`.
- Do **not** ship: tests, docs, `*.md` (optional short README aside), sample audio, caches, weights,
  build scripts, `__pycache__`, `.pyc`.
- If a source tree already contains a self-hosted HTTP layer (own FastAPI routes, `main()` +
  uvicorn, `FLASHCLI_CHECKPOINT` reading, response timing headers, `format_version: 3` manifest),
  discard it and generate the files above instead. Keep only the model maths.
- Do **not** write: `run.py` (unless you also declare a `run` capability), `openai_compat.py`,
  `uvicorn` bootstrapping, custom routes.

---

## 2. Hard prohibitions (self-check before finishing)

| # | Prohibited |
|---|------------|
| 1 | Bundle owns HTTP — no `uvicorn`, no `FastAPI(` |
| 2 | Bundle declares routes — no `@app.`, no `@router.` |
| 3 | Reads host-internal env — `FLASHCLI_RUNTIME_ID`, `FLASHCLI_IN_BUNDLE_VENV`, host paths |
| 4 | Loads native libs itself — no `ctypes`/`dlopen` of `.so`/`.pyd` |
| 5 | Ships weights or checkpoint files |
| 6 | Legacy manifest shape — `variants`/`backends`/`entries`/top-level `runtime`/`format_version: 3` |
| 7 | `python-multipart` in deps — JSON only, audio arrives as a path |
| 8 | Binaries in `flash_rt/` — Python sources only |
| 9 | Mutable weights revision — `weights.revision` must be a full 40-hex commit SHA |

The mechanical check for every row lives in **§10.2** (one copy, executable).

---

## 3. `ServeEngine` contract (the only host-facing interface)

```python
class ServeEngine:
    model_id: str                                                  # attribute or property
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None: ...
    def warmup(self, spec: Optional[str] = None) -> None: ...
    def speech(self, request: SpeechRequest) -> SpeechResult: ...
```

Platform types (import from the bundle package, never redefine):

```python
from flashcli_bundle.protocol import SpeechRequest, SpeechResult
# SpeechRequest(input, model, voice, response_format, speed, instructions, extras)
# SpeechResult(audio: bytes, media_type: str = "", usage: dict = {})
```

### 3.1 What the client sees

This table is the contract. Anything not in it is an implementation choice.

| Request field | Required | Rule | Client sees |
|---|---|---|---|
| `input` | **yes** | 1–4096 code points, not blank | `400 invalid_value` / `string_above_max_length`, `param: input` |
| `reference_audio` | **yes** | server-side absolute path, ≤10 MiB, decodable, ≤60 s | `400 missing_required_parameter`, `param: reference_audio` (aggregated with the others) · `413 request_too_large` · `400 invalid_value` |
| `reference_text` | **yes** | 1–2000 code points, verbatim transcript | `400 missing_required_parameter`, `param: reference_text` (aggregated) / `string_above_max_length` |
| `language` | **yes** | in the model's declared set | `400 missing_required_parameter`, `param: language` (aggregated) / `invalid_value` |
| `model` | OpenAI: yes | accepted, never read, never validated | always `200` |
| `voice` | OpenAI: yes | accepted and **discarded** (string or object; never `str()`, never logged by value) | always `200` |
| `response_format` | no (`mp3`) | one of the six (§4) | `400 invalid_value` (not in the enum) / `400 unsupported_value` (valid but not encodable here), `param: response_format` |
| `speed` | no (`1.0`) | 0.25–4.0, finite | `400 invalid_value`, `param: speed` |
| `instructions` | no | non-empty → reject | `400 unsupported_parameter`, `param: instructions` |
| `stream_format` | no (`audio`) | `"sse"` → reject | `400 unsupported_value`, `param: stream_format` |
| anything else | — | ignored, never `400` | — |

Rules

1. **Required = cannot be omitted**: `input` plus the three extensions. `model`/`voice` are OpenAI-required
   but accepted-and-ignored here — strictness on them breaks every standard client.
2. **Extensions are top-level JSON members**; `extra_body` is an SDK argument name, never a wire field.
   A nested `extras`/`extra_body` object is rejected with `400` naming that key. Missing extension
   fields produce **one** aggregated `400 missing_required_parameter`: `param` is the **first** missing
   field in the fixed order `reference_audio` → `reference_text` → `language`, and `message` names all
   of them.
3. **Never silently ignore a value that asks for behaviour we lack** (`instructions: "nervous"`,
   `stream_format: "sse"`). Reject it. Ignoring is allowed **only** when the value equals our fixed
   behaviour (`stream_format: "audio"`).
4. **All validation happens before `engine.synthesize()`**, in any order you like — a typo must never
   cost a generation.

### 3.2 Rejection vocabulary (honour or reject)

| Value | Why | Code / param |
|---|---|---|
| `instructions` non-empty | no style control | `unsupported_parameter` / `instructions` |
| `stream_format: "sse"` | protocol 1 carries one whole body | `unsupported_value` / `stream_format` |
| `response_format` not in the six values | a typo, not a capability gap | `invalid_value` / `response_format` |
| `response_format` valid but not encodable here (no `ffmpeg`) | deployment limitation | `unsupported_value` / `response_format` |
| `speed` outside 0.25–4.0, or `NaN`/`±Inf` | never clamped, by design | `invalid_value` / `speed` |
| `language` outside the declared set | engine needs a closed set | `invalid_value` / `language` |

`unsupported_parameter` = the parameter is not offered at all; `unsupported_value` = parameter known,
this value is not. Never swap them.

Our behaviour equals OpenAI's **for `tts-1` / `tts-1-hd`** (both reject `sse` and `instructions`) —
say that in client docs instead of presenting it as our own restriction. `stream` (boolean) is not an
`audio.speech` field: unknown, ignored.

### 3.3 Errors: raise, never render

The host renders `{"error":{message,type,param,code}}`; the bundle only raises.

| Bundle raises | Host returns |
|---|---|
| `HTTPException(400, "…")` | `400` + `type: invalid_request_error`, `code: null` |
| `HTTPException(413, "…")` | `413` + `code: request_too_large` |
| `HTTPException(400, {"message","code","param"})` | `400` with that `code`/`param` |
| anything else | `500` + fixed message + `X-Request-ID` |

1. `speech()` raises `400`/`413` **only**; admission is host-owned — requests wait in the host FIFO queue, and a full queue returns `429 queue_full` with `Retry-After: 5`.
2. Request-attributable failures are `400`, never `500` (undecodable/oversized reference, bad format,
   bad speed). No blanket `except` that hides real bugs.
3. No exception text, path, checkpoint path or binary name in a message — log it instead.
4. `speech()` may attach **only these six codes** — no others, ever:

   | HTTP | `code` | `param` | When |
   |---|---|---|---|
   | 400 | `missing_required_parameter` | first missing of `reference_audio` · `reference_text` · `language` | any extension absent (**one** aggregated error; `message` names all) |
   | 400 | `invalid_value` | `input` · `speed` · `language` · `reference_audio` | blank input; `speed` out of 0.25–4.0 or non-finite; undeclared language; unusable reference path |
   | 400 | `string_above_max_length` | `input` · `reference_text` | > 4096 / > 2000 code points |
   | 413 | `request_too_large` | `reference_audio` | reference file > 10 MiB |
   | 400 | `invalid_value` | `response_format` | name not in the six-value enum |
   | 400 | `unsupported_value` | `response_format` · `stream_format` | valid value not encodable here; `sse` |
   | 400 | `unsupported_parameter` | `instructions` | non-empty |

   Everything else — `401`, `404 model_not_found`, `429`, `500 server_error`, and `400` with
   `code: null` for an unparseable body — is produced by the host, never by the bundle. The two documents overlap
   on the six above and must stay identical (`TTS_API_REFERENCE.md` §3.4).
5. `/v1/*` never returns `422`; the host maps body-parse failures to `400` with
   `code: null, param: null` (OpenAI's own shape for an unparsable body).

## 4. `response_format` encoding

The bundle returns, for each of the six values, bytes plus the exact media type. The source waveform is
always **1-D `float32` at 24 kHz**; a 2-D array is an engine bug → raise (`500`). Never `reshape(-1)`:
that interleaves stereo and silently doubles the effective rate.

### 4.1 media types (normative — must match OpenAI byte-for-byte)

| `response_format` | `media_type` | Encoding |
|---|---|---|
| `mp3`  | `audio/mpeg` | MP3 128 kbps |
| `opus` | `audio/opus` | Opus 48 kbps, **Ogg-encapsulated** |
| `aac`  | `audio/aac`  | AAC 128 kbps (ADTS) |
| `flac` | `audio/flac` | FLAC, 24 kHz mono |
| `wav`  | `audio/wav`  | PCM 16-bit, 24 kHz mono |
| `pcm`  | `audio/pcm`  | headerless s16le, 24 kHz mono |

`opus` declares `audio/opus`: the Ogg container is an implementation detail, and `audio/ogg` is a
compatibility break, not a correction.

### 4.2 Rules

- `wav`/`flac`/`pcm` need only `soundfile`. `mp3`/`opus`/`aac` need `ffmpeg` — a **third-party**
  dependency: never vendor a binary, never `apt-get`, never `import ffmpeg`. Resolve with
  `shutil.which("ffmpeg")`.
- No `ffmpeg` → those three return `400 unsupported_value` listing what is available. **Never** fall
  back to `wav`: the client would write wav bytes into a `.mp3` file.
- Two distinct outcomes, because the client must do different things:
  unknown name → `400 invalid_value`, `response_format 'x' is not supported. Valid values: …` (fix the typo);
  known but unavailable here → `400 unsupported_value`, `response_format 'mp3' is not available on this
  server. Available: …` (pick another format). Neither message may mention `ffmpeg`, paths or binary names.
- Decide availability **once at startup** (log one line); `encode()` must not shell out per request to ask.
- `speed` (pitch-preserving time-stretch) is applied here, never in `engine.py`. It is validated once in
  `speech()`; `encode()` trusts its input.
- The reference clip must decode: probe it **before** `synthesize()`. Undecodable → `400`, never `500`
  (by extension/MIME is not a valid check — decode the content).

## 5. `engine.py` (the only model-specific file)

```python
def load(checkpoint: Path, **options) -> None: ...
def synthesize(text: str, *, ref_audio: str, ref_text: str | None,
               language: str) -> "np.ndarray": ...    # 24 kHz mono float32
```

1. `synthesize()` returns 1-D `float32` at 24 kHz and does **not** encode, apply `speed`, or speak HTTP.
   If you see `response_format`, `ffmpeg`, `base64`, `soundfile.write` or `fastapi` in this file, the
   layering is broken.
2. Reset the RNG seed per call, so identical requests produce identical audio. Raise plain exceptions for
   model failures (host → `500`).
3. Fixed decoding parameters are bundle constants, never request fields:

```
mode=clone · seed=42 · num_step=32 · guidance_scale=2.0 · position_temperature=5.0
denoise=True · preprocess_prompt=True · postprocess_output=True
```

## 6. `flashcli-bundle.json` (format_version 4)

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "<model>_flashrt",
  "description": "<model> TTS on FlashRT (<precision/engine>); GPU range; measured RTF <x>",
  "defaults": {
    "entry": {
      "serve": {
        "kind": "python",
        "module": "serve",
        "attr": "ServeEngine",
        "mode": "engine",
        "capabilities": ["openai.audio.speech"],
        "concurrency": 1
      }
    },
    "python_abi": "312",
    "python_dependencies": {
      "torch": { "package": "torch==<ver>", "index": "<130>" },
      "pip": ["numpy", "soundfile", "librosa", "fastapi", "<model-package>"]
    },
    "env": { "FLASHRT_EAGER_CODEC": "1" },
    "resources": { "min_vram_mib": 12288 },
    "weights": {
      "source": "huggingface",
      "repo": "<org>/<model>",
      "revision": "<40-hex commit sha>"
    }
  },
  "environments": {
    "sm86-cu130-linux-x86_64-py312":  { "runtime": "runtime/sm86-cu130-linux-x86_64-py312" },
    "sm89-cu130-linux-x86_64-py312":  { "runtime": "runtime/sm89-cu130-linux-x86_64-py312" },
    "sm120-cu130-linux-x86_64-py312": { "runtime": "runtime/sm120-cu130-linux-x86_64-py312" }
  }
}
```

Rules

1. `format_version` **4**, `protocol_version` **1**.
2. `entry.serve`: `kind: "python"`, `mode: "engine"`, `attr: "ServeEngine"`, module file must exist.
3. `capabilities`: exactly `["openai.audio.speech"]`. Never add chat capabilities (they would require
   `chat`/`chat_stream`). `[]` would expose no speech route at all.
4. `concurrency: 1` for a synchronous `speech()`; `N>1` requires async gated methods.
5. `weights.revision` (and `extra_weights.*.revision`): full 40-hex SHA — branches/tags rejected.
6. `python_abi` must match the `-py{PY}` suffix of every environment key.
7. `env` is the only way to declare bundle-level env vars in engine mode (never read
   `FLASHCLI_CHECKPOINT` — that is script mode).
8. Do not list `flashcli-bundle` (or `flashcli`) in `pip`: the host installs the platform package
   itself. `pydantic`/`uvicorn` are not needed either — the host owns request models and the server.
9. `resources.min_vram_mib`: measured peak with small margin (peak 11.4 GiB → `12288`).
10. `build.sources[]` is written by `pack` into `dist/flashcli-bundle.json`; do not hand-write it.
11. `runtime` dirs: native artifacts must match the environment OS (`.so` on Linux/macOS, `.pyd` on Windows); a runtime dir may be pure Python; multiple envs may share one.

---

## 7. Native artifacts

```
runtime/<env-key>/
└── {module_base}-{flashrt_abi}-{build_tag}.{so|pyd}  # .so on Unix, .pyd on Windows
```

- The host registers each `.so`/`.pyd` as an extension module by `module_base` **before** importing the entry.
- Do not hardcode env keys inside filenames; do not place `.so`/`.pyd` at root or in `flash_rt/`.
- `flash_rt/` (if shipped) contains Python only; it is either public (root) or per-environment
  (inside a runtime dir).

---

## 8. Build → pack → validate (what you run)

```bash
# 1) author tree: manifest + serve.py + audio_encode.py + engine.py (+ flash_rt/ + runtime/)
# 2) static validation
flashcli bundle validate <bundle-root-or-dist>

# 3) host smoke (host runs HTTP; the bundle only supplies the engine)
flashcli serve <bundle-root> &        # or: flashcli serve flashcli-bundle/<name>:<version>
until curl -sf localhost:8000/v1/models >/dev/null; do sleep 1; done
# standard OpenAI client shape: model+voice are sent and MUST be accepted-and-ignored
curl -s -X POST localhost:8000/v1/audio/speech -H 'Content-Type: application/json' -d '{
  "model":"tts-1",
  "voice":"alloy",
  "input":"hello",
  "reference_audio":"/abs/ref.wav",
  "reference_text":"hello",
  "language":"en",
  "response_format":"wav"}' -o /tmp/t.wav -w '%{http_code}\n'
file /tmp/t.wav                    # RIFF, 24000 Hz, mono
```

Error paths are **not** re-listed here: run the eight assertions of §10.1 (one `curl` each).

`pack` (maintainer side) copies only the release set + the selected runtime unit into `dist/` and
merges `build.sources[]` into `dist/flashcli-bundle.json`. Upload `dist/` as the new FlashHub version, then confirm the version endpoint returns the complete
`files[]` — including `.so`/`.pyd` URLs under `runtime/` subdirectories.

---

## 9. Reference implementation

The three files are `serve.py` (`ServeEngine`), `audio_encode.py` (six formats) and `engine.py`
(model maths). Their mandatory behaviour is §3–§5; their worked-out code is **Appendix A (§12)**.
Start from the appendix, replace the model-specific parts, then run §10.

## 10. Acceptance checklist (authoritative)

- [ ] Tree = §1 or the per-environment root layout in the generic standard §2.3; no tests/docs/caches/weights/build scripts
- [ ] `flashcli-bundle.json` at root; `format_version: 4`, `protocol_version: 1`
- [ ] `defaults` present; `environments` non-empty; no `variants`/`backends`/`entries`/top-level `runtime`
- [ ] `entry.serve`: `kind: python`, `mode: engine`, `module: serve`, `attr: ServeEngine`
- [ ] `capabilities` = `["openai.audio.speech"]`; `concurrency: 1`
- [ ] `python_abi` matches `-py{PY}` suffix of every env key
- [ ] `python_dependencies.pip` includes `fastapi`/`soundfile`/`librosa` and the model package; excludes `python-multipart`
- [ ] `.so` (Unix) / `.pyd` (Windows) only inside runtime dirs; `flash_rt/` contains Python only, with no `.pyc` or `__pycache__`
- [ ] `weights.revision` (and any `extra_weights.*.revision`) = 40-hex SHA
- [ ] `resources.min_vram_mib` set from a measured peak (recommended)
- [ ] every non-empty `environments.<key>.runtime` directory exists; a **pure-Python/CPU env may omit `runtime`**
- [ ] if a runtime dir contains native artifacts, filenames are recognizable extension modules and the suffix matches the server OS (`{module_base}-….so` on Unix, `.pyd` on Windows)
- [ ] no ambiguous fallback entries: exact env keys first; fallbacks (if any) must differ by `os`/`arch`/`python_abi`/`vendor`/`sm`/`cuda`
- [ ] files that must not be shared live inside the owning environment's runtime dir; everything else is public
- [ ] `flash_rt/` (if shipped) contains **only modules reachable from the entry** (no unused model/frontend code)
- [ ] uploaded version returns the complete `files[]`, including `.so`/`.pyd` URLs under subdirectories
- [ ] `ServeEngine` implements `model_id`, `load`, `warmup`, `speech`
- [ ] `speech()` reads `reference_audio` / `reference_text` / `language` from `request.extras`
- [ ] `speech()` validates: absolute path, regular file, ≤10 MiB, decodable (probe), duration cap,
      `reference_text` ≤2000, `language` in the declared set (not merely non-empty)
- [ ] `speech()` rejects out-of-range `speed` (`400`) and passes `speed` through untouched;
      the time-stretch is applied in `audio_encode.encode()`, never in `engine.py`
- [ ] no `uvicorn`/`FastAPI(`/`@app.`/`@router.`/`ctypes` in the bundle
- [ ] `flashcli bundle validate <tree>` passes
- [ ] smoke: `/v1/models` 200 → speech 200 → `wav` is 24 kHz mono
- [ ] error smoke: missing/relative/missing-file reference → 400; >10 MiB → 413
- [ ] `dist/flashcli-bundle.json` contains `build.sources[]`, identical for all environments

### 10.1 Bundle-side negative assertions (must fail)

A bundle that passes only the positive list is **not** acceptable: the previous round scored 45/45
positive cases and still shipped four defects. One `curl` per line.

- [ ] `speed: 0.1`, `speed: 10`, `speed: NaN` → **`400 invalid_value`**, no audio, and the response
      comes back far faster than a generation (proves no GPU work happened)
- [ ] `instructions: "cheerful"` → `400 unsupported_parameter`; `stream_format: "sse"` → `400
      unsupported_value` (both with `param`); `stream_format: "audio"` → `200`
- [ ] all three extension fields absent → **one** `400 missing_required_parameter`, `param:
      reference_audio` (first missing), message naming all three
- [ ] extra unknown top-level key (`"foo": 1`) → `200` (unknown keys are how the extensions travel)
- [ ] `response_format: "ogg"` → `400 invalid_value` + `is not supported. Valid values: …`; with no
      `ffmpeg`, `"mp3"` → `400 unsupported_value` + `is not available on this server. Available: …` and
      **never** a wav body under `200`
- [ ] `response_format: "opus"` → `Content-Type: audio/opus` (not `audio/ogg`); `wav`/`pcm` are
      24 kHz mono
- [ ] bad `reference_audio` (relative / `~` / URL / directory / FIFO / undecodable / >60 s) → `400`
      **before any GPU work**; `language: "xx"` → `400`

### 10.2 Mechanical self-check (run before upload)

```bash
cd /path/to/bundle            # the unpacked bundle root
FILES="serve.py engine.py audio_encode.py flashcli-bundle.json"

# 1) no HTTP layer, no error rendering, no `detail` envelopes
grep -rnE '@(app|router)\.|FastAPI\(|JSONResponse|StreamingResponse|add_exception_handler|"detail"' $FILES >/dev/null \
  && echo "FAIL: http/error layer" || echo "OK: no http layer"

# 2) no fallbacks, no clamping, no wrong MIME, no vendored binaries
grep -rnE 'or "mp3"|min\(4\.0, max\(0\.25|reshape\(-1\)|audio/ogg|apt-get' $FILES >/dev/null \
  && echo "FAIL: fallback/clamp/mime" || echo "OK: no fallbacks"

# 3) layering: engine.py must not encode or speak HTTP
grep -nE 'soundfile|ffmpeg|base64|response_format|fastapi' engine.py >/dev/null \
  && echo "FAIL: engine.py encodes" || echo "OK: layering"

# 4) no invented error vocabulary
grep -rnE 'server_busy|gpu_busy|model_not_loaded|service_unavailable_error|server_is_overloaded' $FILES >/dev/null \
  && echo "FAIL: invented code" || echo "OK: vocabulary"

# 5) required entry points exist
grep -q 'class ServeEngine' serve.py && grep -q 'def speech' serve.py \
  && echo "OK: symbols" || echo "FAIL: missing ServeEngine.speech"
```

The four positive assertions that cannot be grepped (event order, envelope shape, MIME, fixed 500 text)
are covered by §10.1 with one `curl` each — do not add prose instead.

### 10.3 Host-side behaviour is out of scope here

The error envelope, `422`→`400` mapping, concurrency status (`429`), `X-Request-ID`, and the
`media_type` fallback rule are **host** behaviour, specified in `bundle_serve_protocols.md`.
If one of them is wrong, the defect is in `flashcli` (or the gateway) and **no amount of
re-bundling will fix it** — do not record it as a model or bundle defect.

## 11. Model adaptation table

| Model | `load()` | `synthesize()` notes |
|---|---|---|
| OmniVoice | `from_pretrained` fp16 + FlashRT inject | `create_voice_clone_prompt(ref_audio, ref_text)` → `generate(voice_clone_prompt=…)` |
| Chatterbox | multilingual weights | reference clip as speaker prompt |
| CosyVoice | CosyVoice + vocoder | `inference_zero_shot(text, ref_text, ref_audio)` |
| Qwen3-TTS | Base vs CustomVoice | cloning via Base; style via CustomVoice |
| Piper / Kokoro | onnx + voice config | no cloning → `reference_audio` supplied → `400`; `voice` **required** and validated against the voice table |

All of them: 24 kHz mono `float32` out of `synthesize()`; `speed` and encoding stay outside `engine.py`.


---

## 12. Appendix A — reference implementation (copy, then fill the TODOs)

> This appendix exists so that a single `.md` is a complete input for a bundling agent.
> It is **reference code, not additional requirements**: if it disagrees with §3, §4 or §10,
> the earlier section wins and the appendix must be corrected.

### 12.1 `serve.py`

```python
"""ServeEngine for <model>. The host owns HTTP; this module only implements the engine contract."""
from __future__ import annotations

import math
from pathlib import Path
from typing import Any, Optional

from fastapi import HTTPException
from flashcli_bundle.protocol import SpeechRequest, SpeechResult

import audio_encode
import engine

MAX_INPUT_CHARS = 4096
REF_TEXT_MAX = 2000
REF_MAX_MB = 10
REF_MAX_SECONDS = 60

#: Languages this model accepts (keep in sync with the bundle doc, §3.1).
LANGUAGES = ("zh", "en", "ja", "ko", "auto")


def _error(status: int, code: str, param: Optional[str], message: str) -> HTTPException:
    """Error carrying the machine-readable code plus the offending field."""
    return HTTPException(status, {"message": message, "code": code, "param": param})


class ServeEngine:
    """Host-loaded engine: load → warmup → speech()."""

    model_id = "<model>_flashrt"

    # -- lifecycle -------------------------------------------------------
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        audio_encode.probe_formats()          # one log line about available response formats
        engine.load(checkpoint, **options)

    def warmup(self, spec: Optional[str] = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- inference -------------------------------------------------------
    def speech(self, request: SpeechRequest) -> SpeechResult:
        text = request.input
        if not text.strip():
            raise _error(400, "invalid_value", "input", "input is required")
        if len(text) > MAX_INPUT_CHARS:
            raise _error(400, "string_above_max_length", "input",
                         f"input exceeds {MAX_INPUT_CHARS} characters")

        speed = float(request.speed)
        if not math.isfinite(speed) or not 0.25 <= speed <= 4.0:
            raise _error(400, "invalid_value", "speed",
                         f"speed must be within 0.25-4.0, got {speed}")

        extras = request.extras or {}
        ref_audio = str(extras.get("reference_audio") or "").strip()
        ref_text = str(extras.get("reference_text") or "").strip()
        language = str(extras.get("language") or "").strip().lower()

        # One aggregated error, but `param` names the first missing field so that a
        # client keying on e.param still gets something actionable.
        missing = [name for name, value in (
            ("reference_audio", ref_audio),
            ("reference_text", ref_text),
            ("language", language),
        ) if not value]
        if missing:
            raise _error(400, "missing_required_parameter", missing[0],
                         "missing required field(s): " + ", ".join(missing))

        path = Path(ref_audio)
        if not path.is_absolute():
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio must be an absolute path")
        if not path.is_file():
            raise _error(400, "invalid_value", "reference_audio",
                         f"reference_audio not found: {path}")
        try:
            size = path.stat().st_size
        except OSError:
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio is unreadable") from None
        if size > REF_MAX_MB * 1024 * 1024:
            raise _error(413, "request_too_large", "reference_audio",
                         f"reference_audio exceeds {REF_MAX_MB} MiB")

        if len(ref_text) > REF_TEXT_MAX:
            raise _error(400, "string_above_max_length", "reference_text",
                         f"reference_text must be at most {REF_TEXT_MAX} characters")
        if language not in LANGUAGES:
            raise _error(400, "invalid_value", "language",
                         f"language '{language}' is not supported; "
                         f"use one of {', '.join(LANGUAGES)}")

        try:
            seconds = audio_encode.probe(str(path))
        except ValueError:
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio is not decodable") from None
        if seconds > REF_MAX_SECONDS:
            raise _error(400, "invalid_value", "reference_audio",
                         f"reference_audio is {seconds:.1f}s, "
                         f"max {REF_MAX_SECONDS:.0f}s")

        wav = engine.synthesize(text, ref_audio=str(path), ref_text=ref_text,
                                language=language)
        audio, media_type = audio_encode.encode(wav, request.response_format, speed)
        return SpeechResult(audio=audio, media_type=media_type)
```

### 12.2 `audio_encode.py`

```python
"""Encode a 24 kHz mono float32 waveform into an OpenAI response_format."""
from __future__ import annotations

import io
import json
import logging
import math
import shutil
import subprocess
from typing import Any

import numpy as np
import soundfile as sf
from fastapi import HTTPException

log = logging.getLogger(__name__)

SAMPLE_RATE = 24000
VALID_FORMATS = ("mp3", "opus", "aac", "flac", "wav", "pcm")

_FFMPEG_FORMATS = {
    "mp3": (["-c:a", "libmp3lame", "-b:a", "128k", "-f", "mp3"], "audio/mpeg"),
    "opus": (["-c:a", "libopus", "-b:a", "48k", "-f", "ogg"], "audio/opus"),
    "aac": (["-c:a", "aac", "-b:a", "128k", "-f", "adts"], "audio/aac"),
}

_AVAILABLE: list[str] | None = None


def _ffmpeg() -> str | None:
    return shutil.which("ffmpeg")


def available_formats() -> list[str]:
    global _AVAILABLE
    if _AVAILABLE is None:
        _AVAILABLE = ["wav", "flac", "pcm"] + (list(_FFMPEG_FORMATS) if _ffmpeg() else [])
    return list(_AVAILABLE)


def probe_formats() -> list[str]:
    """Called once from load()/warmup(): detect capabilities and log one actionable line."""
    formats = available_formats()
    missing = [f for f in VALID_FORMATS if f not in formats]
    if missing:
        log.warning(
            "ffmpeg not found - %s disabled; available: %s. Install ffmpeg in the image "
            "(mp3 is the OpenAI default), or always send response_format=wav",
            "/".join(missing), ", ".join(formats))
    else:
        log.info("audio formats: %s", ", ".join(formats))
    return list(formats)


def probe(path: str) -> float:
    """Duration in seconds of a reference clip; ValueError when it does not decode."""
    try:
        info = sf.info(path)
        if info.frames > 0 and info.samplerate > 0:
            return info.frames / float(info.samplerate)
    except Exception:
        pass

    ffprobe = shutil.which("ffprobe")
    if ffprobe:
        proc = subprocess.run(
            [ffprobe, "-v", "error", "-select_streams", "a:0",
             "-show_entries", "stream=sample_rate,duration_ts", "-of", "json", str(path)],
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60, check=False)
        if proc.returncode == 0:
            try:
                stream = json.loads(proc.stdout)["streams"][0]
                rate, frames = int(stream["sample_rate"]), int(stream.get("duration_ts") or 0)
                if rate > 0 and frames > 0:
                    return frames / float(rate)
            except Exception:
                pass

    raise ValueError("not decodable by soundfile or ffprobe")


def _mono(audio: Any) -> np.ndarray:
    a = np.asarray(audio, dtype=np.float32)
    if a.ndim != 1:
        raise RuntimeError(f"engine must return 1-D float32, got shape {a.shape}")
    peak = float(np.max(np.abs(a))) if a.size else 0.0
    if peak > 1.0:
        a = a / peak
    return np.clip(a, -1.0, 1.0)


def _stretch(audio: np.ndarray, speed: float) -> np.ndarray:
    if abs(speed - 1.0) < 1e-3 or audio.size == 0:
        return audio
    import librosa

    if not math.isfinite(speed) or not 0.25 <= speed <= 4.0:
        raise RuntimeError(f"speed {speed!r} reached encode() — speech() must reject it first")
    return librosa.effects.time_stretch(audio, rate=float(speed)).astype(np.float32, copy=False)


def encode(wav: Any, response_format: str = "mp3",
           speed: float = 1.0) -> tuple[bytes, str]:
    a = _stretch(_mono(wav), speed)
    fmt = str(response_format or "").strip().lower()

    if fmt == "pcm":
        return (a * 32767.0).astype("<i2").tobytes(), "audio/pcm"

    if fmt in ("wav", "flac"):
        buf = io.BytesIO()
        sf.write(buf, a, SAMPLE_RATE, format=fmt.upper(), subtype="PCM_16")
        return buf.getvalue(), f"audio/{fmt}"

    if fmt not in VALID_FORMATS:
        raise HTTPException(400, {
            "message": f"response_format '{fmt}' is not supported. "
                       f"Valid values: {', '.join(VALID_FORMATS)}",
            "code": "invalid_value", "param": "response_format"})
    if fmt not in available_formats():
        raise HTTPException(400, {
            "message": f"response_format '{fmt}' is not available on this server. "
                       f"Available: {', '.join(available_formats())}",
            "code": "unsupported_value", "param": "response_format"})

    args, media_type = _FFMPEG_FORMATS[fmt]
    wav_bytes = io.BytesIO()
    sf.write(wav_bytes, a, SAMPLE_RATE, format="WAV", subtype="PCM_16")
    proc = subprocess.run(
        [ffmpeg, "-hide_banner", "-loglevel", "error", "-i", "pipe:0", *args, "pipe:1"],
        input=wav_bytes.getvalue(), stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        timeout=300, check=False)
    if proc.returncode != 0:
        raise RuntimeError("ffmpeg failed: " + proc.stderr.decode(errors="replace")[:400])
    return proc.stdout, media_type
```

### 12.3 `engine.py`

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path
from typing import Optional

import numpy as np

_model = None

NUM_STEPS = 32
GUIDANCE_SCALE = 2.0
POSITION_TEMPERATURE = 5.0
DEFAULT_SEED = 42


def load(checkpoint: Path, **options) -> None:
    global _model
    if _model is not None:
        return
    # TODO(1): build the model in fp16 on cuda:0 and inject the native runtime, e.g.
    #   import torch
    #   from mymodel import Model
    #   m = Model.from_pretrained(str(checkpoint), device_map="cuda:0", dtype=torch.float16).eval()
    #   import flash_rt; flash_rt.inject(m)
    #   _model = m
    raise NotImplementedError


def synthesize(text: str, *, ref_audio: str, ref_text: Optional[str],
               language: str) -> np.ndarray:
    if _model is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): build conditioning from ref_audio / ref_text
    # TODO(3): generate and return a 24 kHz mono float32 waveform
    raise NotImplementedError
```
