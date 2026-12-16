# Audio generation bundle standard (`openai.audios` jobs, format_version 4, engine mode)

<p align="right"><strong>English</strong> · <a href="bundle_audio_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** The generic manifest, layout, entry, runtime, weights, and publishing rules remain authoritative in [bundle_publish_standard.md](bundle_publish_standard.md) (zh: [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)). This page adds only audio-generation requirements.
>
> **Host-owned serving behavior.** In engine mode the host owns the base routes (health, models), the five `/v1/audios` routes, request parsing, authentication, the concurrency gate, and the error envelope. These are defined in [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§5.8.1. A bundle must not register any `/v1/audios*` route; it implements only the five `ServeEngine` audio job methods.
>
> **You will generate code.** Any script-mode bundle, Gradio demo, or self-hosted HTTP layer you were given is a reference for model maths only. Discard it and generate only the engine-mode files described here.
>
> **Scope.** Text-to-audio models that turn a description into general audio: sound effects, ambience, foley, instrument loops, and similar (for example Stable Audio). Not in scope: text-to-speech (`openai.audio.speech`, [bundle_tts_standard.md](bundle_tts_standard.md)), songs with lyrics or structured music (`openai.music`, [bundle_music_standard.md](bundle_music_standard.md)), and stem separation ([bundle_audio_separation_standard.md](bundle_audio_separation_standard.md)).

One bundle serves one audio model through one execution implementation. §10 contains reference implementations; §11 is the authoritative checklist. If any text conflicts with §11, §11 wins.

---

## 0. What you are building

| Host-owned | Bundle-owned |
|---|---|
| flashserver gateway: model selection, auto-pull, resident start/stop, leases, placement | Model loading and generation |
| `POST /v1/audios` JSON + multipart parsing into `AudioRequest` | `ServeEngine.create_audio()` — validate, render, persist |
| `GET /v1/audios`, `GET/DELETE /v1/audios/{id}`, `GET /v1/audios/{id}/content` | `list_audios` / `get_audio` / `delete_audio` / `download_audio` |
| `seconds` / `response_format` type checks, `limit` validation and list slicing, `object` defaults | Job store on disk, audio encoding, media type |
| Inference queue beyond the `serve.concurrency` slots (`429 queue_full` only when full), error envelope | Request validation (`400` / `413`) |

So an audio bundle is: **manifest + `serve.py` (`ServeEngine`) + `job_store.py` + `audio_encode.py` + `engine.py` (model maths)**.

`openai.audios` is a flashcli extension: OpenAI has no text-to-audio API. It reuses the OpenAI video job shape so clients handle videos, audios, and music the same way.

---

## 1. Request path (read first)

```text
client ──► flashserver /v1/audios*            (go/internal/server: gateway.go, gateway_custom.go, server.go)
             │ selects model, requires capability "openai.audios", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_audio_jobs.py)
             │ parses request, applies gate to create only
             ▼
           ServeEngine audio job methods       (this bundle)
```

| Public route | Gateway model selector | Host → engine | Gated |
|---|---|---|---|
| `POST /v1/audios` | body `model` (JSON field or multipart part) | `create_audio(AudioRequest)` | yes |
| `GET /v1/audios` | `?model=` | `list_audios()` | no |
| `GET /v1/audios/{id}` | `?model=` | `get_audio(id)` | no |
| `DELETE /v1/audios/{id}` | `?model=` | `delete_audio(id)` | no |
| `GET /v1/audios/{id}/content` | `?model=` | `download_audio(id)` | no |

Facts the bundle must design around:

1. **`POST /v1/audios` is a gateway multipart route that also accepts JSON.** Body limits: JSON 32 MiB, multipart 256 MiB by default.
2. **The four query routes are registered directly in flashserver** and select the model with `?model=<model>`; the gateway strips `model` before forwarding. Without it the gateway returns `400 model_required`.
3. **`/v1/audios/*` is reserved.** Only `{id}` and `{id}/content` exist; any other subpath is a host `404`/`405`. An audio id MUST be a single URL-safe path segment.
4. **`/v1/audios` is not `/v1/audio/*`.** Speech, transcription, and custom `/v1/audio/*` routes are unrelated.
5. **Every query route also needs the resident.** The gateway leases the model for metadata calls too; if it was idle-stopped, `GET /v1/audios/{id}` cold-starts it. Job state MUST survive a process restart (§4).
6. **A resident with no active lease may be idle-stopped or evicted.** Work that continues after `create_audio` returns is unprotected. Rendering MUST therefore happen inside `create_audio` (§3).
7. The gateway rewrites a top-level string `model` in JSON responses to the requested model id. Job objects should carry `model`.

---

## 2. Hard prohibitions (self-check before finishing)

| # | Prohibited | Check |
|---|---|---|
| 1 | Bundle owns HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | Bundle declares routes or `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | Background rendering after `create_audio` returns | no `threading.Thread`, `asyncio.create_task`, executors, or queues for rendering |
| 4 | In-memory-only job state | jobs live under the job store root (§4) |
| 5 | Reads host-internal env | no `FLASHCLI_RUNTIME_ID`, `FLASHCLI_IN_BUNDLE_VENV`, `FLASHCLI_CHECKPOINT`, or host paths |
| 6 | Selects devices | no `CUDA_VISIBLE_DEVICES` writes or hardcoded GPU ids |
| 7 | Loads native libraries itself | no `ctypes` / `dlopen` |
| 8 | Ships weights or sample media | none in the tree |
| 9 | Legacy manifest shape | no `variants` / `backends` / `entries` / top-level `runtime` / `format_version: 3` |
| 10 | Platform packages in `pip` | no `flashcli-bundle`, `fastapi`, `uvicorn`, `python-multipart` |
| 11 | Mutable weights revision | full 40-hex commit SHA only |
| 12 | Fetches remote media | `input_reference` URLs/paths are rejected, never downloaded (§5.3) |
| 13 | Declares speech or music | `capabilities` is exactly `["openai.audios"]` |

---

## 3. Execution model: synchronous render, persistent job

`create_audio` is the only gated call. It MUST:

1. validate the request completely and raise `HTTPException(400|413)` **before** creating a job;
2. create the job (`status: "in_progress"`) and persist it;
3. render and encode **in the same call**, updating `progress` on disk;
4. persist the terminal state (`completed` or `failed`) and return the job.

Consequences (all intended, identical to video):

- The gateway lease and the inference slot are held for the whole render, so the scheduler cannot idle-stop or evict the model mid-render.
- `status: "queued"` is never returned by a conforming bundle; requests wait in the host FIFO inference queue (a full queue returns `429 queue_full` with `Retry-After: 5`).
- A client that disconnects or times out does not cancel the render; the finished job is discoverable through `GET /v1/audios`.
- `GET /v1/audios/{id}` during a render (another connection) returns the persisted `in_progress` job with current `progress`.

Generation failure after the job exists is **not** an HTTP error: persist `status: "failed"` with `error: {"code": "generation_failed", "message": ...}` and return the job (HTTP 200). Only validation errors are HTTP errors.

`serve.concurrency` stays `1` unless the engine is truly async and VRAM fits `N` renders (see [bundle_serve_protocols.md](bundle_serve_protocols.md) §4).

---

## 4. Job store

Layout under `output_root` (serve option, default `<tmp>/<bundle-name>_audios`). `output_root` is persistent job/output storage and must be kept separate from bundle-derived caches (see [bundle_publish_standard.md](bundle_publish_standard.md) §3.4.3):

```text
<output_root>/<audio_id>/job.json         # the job object, atomically replaced
<output_root>/<audio_id>/output.<format>  # present only when status == "completed"
```

Rules:

- `audio_id` = `"audio_" + uuid4().hex`. Reject ids that do not match `^audio_[0-9a-f]{32}$` as unknown (`KeyError`), which also prevents path traversal.
- On `load()`, any job still `in_progress` belongs to a dead process: mark it `failed` with `error.code = "interrupted"`.
- Retention: delete terminal jobs older than `output_retention_sec` (default `86400`; `0` = keep) and keep at most `max_jobs` (default `100`) terminal jobs, oldest first. Prune before creating a job.
- `expires_at` = `completed_at + output_retention_sec` (or `null` when retention is `0`).
- All mutations hold one process-wide `threading.Lock` (metadata routes run on the server loop while the render runs on the inference loop).

The reference `job_store.py` (§10.2) is shared with music bundles; only the id prefix differs.

---

## 5. Request contract (`create_audio`)

```python
from flashcli_bundle.protocol import AudioRequest, AudioContent
# AudioRequest(prompt: str, model: str = "", seconds: float | None = None,
#              response_format: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

How the host fills it:

| Field | JSON body | multipart |
|---|---|---|
| `prompt` | string; non-string → host `400`; missing or `null` → `""` | form `prompt` |
| `model` | string; non-string → host `400`; `null` → `""` | form `model` |
| `seconds` | `float(body["seconds"])`; non-number or `<= 0` → host `400` | same |
| `response_format` | string; non-string → host `400` | form field |
| `input_reference` | **always `None`**; a JSON `input_reference` arrives in `extras` | uploaded file part → `bytes` |
| `extras` | every other non-null key, original JSON types | every other **non-file** part, as `str` |

### 5.1 Standard fields

| Field | Rule |
|---|---|
| `prompt` | Required, non-empty after strip, ≤ `MAX_PROMPT_CHARS` (default 4000) → else `400` |
| `model` | Opaque. Never validate against `model_id`; echo it in the job (`request.model or model_id`) |
| `seconds` | `None` → `engine.DEFAULT_SECONDS`. Must be within `[MIN_SECONDS, MAX_SECONDS]` → else `400` naming the range |
| `response_format` | `None` → first of `engine.SUPPORTED_FORMATS`. Must be in `SUPPORTED_FORMATS` → else `400` listing allowed values |

Supported format values and media types (§7): `wav`, `flac`, `mp3`, `opus`, `aac`, `pcm`. A model lists the subset it supports; `wav` is the recommended default.

### 5.2 Standard extensions (`extras`)

All audio bundles use these names; a model that does not support one rejects it with `400`.

| Key | Type | Meaning |
|---|---|---|
| `negative_prompt` | string | Negative conditioning; ≤ 4000 chars |
| `seed` | int | Deterministic seed; default model constant |
| `num_inference_steps` | int | Within the model's allowed range |
| `guidance_scale` | float | Within the model's allowed range |

Rules: coerce `str` → `int`/`float` (multipart sends strings), out-of-range → `400`. **Unknown `extras` keys → `400 "unsupported parameter: <key>"`.** Model-specific extensions are allowed only if documented in the bundle `README.md` and added to the allowed set.

### 5.3 `input_reference` (audio-to-audio)

Only for models that condition on an input clip (style transfer, variation, init audio).

- A multipart file part arrives as bytes. A JSON value in `extras["input_reference"]` may be a `data:audio/...;base64,` URL or bare base64.
- `http(s)://` URLs, `file://`, and local paths → `400`.
- Decoded size > `MAX_REFERENCE_BYTES` (default 50 MiB) → `413`. Not decodable audio → `400`.
- The engine receives it resampled to `SAMPLE_RATE` / `CHANNELS`.
- A model with `SUPPORTS_AUDIO_REFERENCE = False` rejects `input_reference` with `400`, before decoding it.

### 5.4 Errors

| Situation | Raise | Client receives |
|---|---|---|
| Invalid/unsupported field | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| Oversized reference | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| Any other exception escaping `create_audio` | — | `500` + fixed message (details go to the log) |
| Inference slot busy | (host) | Host FIFO queue; `429 queue_full`, `Retry-After: 5` when full |
| Unknown id in get/download/delete | `KeyError` | `404` |

Use a plain string `detail`; the host renders the OpenAI error envelope.

---

## 6. Job object and metadata methods

```json
{
  "id": "audio_0123456789abcdef0123456789abcdef",
  "object": "audio",
  "model": "acme/my-audio-model",
  "status": "completed",
  "progress": 100,
  "created_at": 1795079000,
  "completed_at": 1795079012,
  "expires_at": 1795165412,
  "prompt": "rain on a tin roof, distant thunder",
  "seconds": 10.0,
  "response_format": "wav",
  "sample_rate": 44100,
  "channels": 2,
  "error": null
}
```

| Field | Rule |
|---|---|
| `status` | `in_progress` → `completed` \| `failed` (never `queued`) |
| `progress` | integer 0–100; `100` only when `completed` |
| `seconds` | **number**; the actual duration of the output |
| `response_format` | the format of `/content` |
| `sample_rate`, `channels` | the output's actual values |
| `error` | `null`, or `{"code": "...", "message": "..."}` when `failed` |
| extra keys | allowed (for example `seed`, `timing`); never required by clients |

| Method | Contract |
|---|---|
| `list_audios() -> list[dict]` | Every non-expired job, **newest first**. The host validates `limit` (1–100, default 20), slices, and sets `has_more` |
| `get_audio(id) -> dict` | Persisted job; `KeyError` when unknown or expired |
| `download_audio(id) -> AudioContent` | `AudioContent(data, media_type)` of a `completed` job; `KeyError` when unknown, expired, not completed, or failed |
| `delete_audio(id) -> bool` | Removes the job directory and returns `True`; `KeyError` when unknown; `False` (no deletion) when `in_progress` |

Metadata methods must not touch the GPU or the model and must not raise anything except `KeyError`.

---

## 7. Output encoding (`audio_encode.py`)

| `response_format` | Encoding | Media type |
|---|---|---|
| `wav` | PCM 16-bit little-endian, RIFF/WAVE | `audio/wav` |
| `flac` | FLAC | `audio/flac` |
| `mp3` | MP3 (libmp3lame), 192 kbps | `audio/mpeg` |
| `opus` | Opus in Ogg, 128 kbps | `audio/ogg` |
| `aac` | AAC in ADTS, 192 kbps | `audio/aac` |
| `pcm` | raw signed 16-bit little-endian, interleaved, no header (`sample_rate`/`channels` from the job) | `audio/pcm` |

- Output sample rate and channel count = model `SAMPLE_RATE` / `CHANNELS`. Peak-limit to `[-1, 1]` before encoding.
- Use the ffmpeg from the `imageio-ffmpeg` pip package, not system ffmpeg, so `system.requires` stays empty. `wav`/`pcm` need no ffmpeg.
- Encode to `output.<format>.part`, then `os.replace`. Never return a partial file.

---

## 8. `engine.py` contract (the only model-specific file)

```python
SAMPLE_RATE: int                   # e.g. 44100
CHANNELS: int                      # 1 or 2
DEFAULT_SECONDS: float             # e.g. 10.0
MIN_SECONDS: float                 # e.g. 1.0
MAX_SECONDS: float                 # e.g. 47.0
SUPPORTED_FORMATS: list[str]       # subset of §7; first = default
DEFAULTS: dict                     # seed / num_inference_steps / guidance_scale
RANGES: dict                       # key -> (min, max) for numeric extensions
SUPPORTS_AUDIO_REFERENCE: bool     # audio-to-audio (input_reference)

def load(checkpoint: Path, **options) -> None: ...   # idempotent, called once by the host
def generate(*, prompt: str, negative_prompt: str | None, seconds: float, seed: int,
             num_inference_steps: int, guidance_scale: float,
             reference: "np.ndarray | None",
             progress: Callable[[float], None]) -> "np.ndarray": ...
    # returns float32 samples in [-1, 1], shape (round(seconds * SAMPLE_RATE), CHANNELS)
```

- Model length constraints (latent frame multiples, maximum window) are handled inside `generate()`; it trims/pads to exactly the requested sample count.
- `reference` is float32 `(samples, CHANNELS)` at `SAMPLE_RATE`.
- `progress(f)` with `f` in `[0, 1]`, at most once per denoising step.
- No HTTP, encoding, job, or file logic here; plain exceptions on failure. Default CUDA device only.

---

## 9. Manifest requirements (audio-specific)

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "<model>_audio",
  "description": "<Model> text-to-audio (FlashRT)",
  "defaults": {
    "entry": {
      "serve": {
        "kind": "python",
        "module": "serve",
        "attr": "ServeEngine",
        "mode": "engine",
        "capabilities": ["openai.audios"],
        "concurrency": 1
      }
    },
    "python_abi": "312",
    "python_dependencies": {
      "torch": { "package": "torch", "index": "auto" },
      "pip": ["numpy", "imageio-ffmpeg", "<model-package>"]
    },
    "resources": { "min_vram_mib": 12288 },
    "serve_options": [
      { "name": "output_root", "type": "string", "default": "", "help": "Job store directory (empty = <tmp>/<name>_audios).", "phase": "load" },
      { "name": "output_retention_sec", "type": "integer", "default": 86400, "help": "Seconds to keep finished jobs (0 = keep).", "phase": "load" },
      { "name": "max_jobs", "type": "integer", "default": 100, "help": "Maximum finished jobs kept on disk.", "phase": "load" }
    ],
    "weights": {
      "source": "huggingface",
      "repo": "<org>/<model>",
      "revision": "<40-hex commit sha>"
    }
  },
  "environments": {
    "sm120-cu130-linux-x86_64-py312": { "runtime": "runtime/sm120-cu130-linux-x86_64-py312" }
  }
}
```

Rules:

1. `capabilities` is exactly `["openai.audios"]`. Never add chat, speech, or music capabilities.
2. `concurrency: 1` for a synchronous engine; the host owns the gate, do not add locks around generation.
3. `resources.min_vram_mib` = measured peak at `MAX_SECONDS` plus a small margin. Never declare devices.
4. Model-tuning values (durations, sample rate, steps) are `engine.py` constants, not `serve_options`.
5. FlashHub tag: `audio-model`. `build.sources[]` is written by `pack`, never by hand.
6. Every other rule: [bundle_publish_standard.md](bundle_publish_standard.md) §3.

Output tree:

```text
<bundle>/
├── flashcli-bundle.json
├── serve.py            # ServeEngine: validation + job orchestration (§10.1)
├── job_store.py        # persistent job store (§10.2)
├── audio_encode.py     # encoding + reference decoding (§10.3)
├── engine.py           # model adapter (§10.4)
├── README.md           # user-facing: durations, formats, extensions, VRAM
├── flash_rt/           # optional, Python only
└── runtime/<env-key>/  # native .so
```

---

## 10. Reference implementations

### 10.1 `serve.py`

```python
"""ServeEngine for <model>. The host owns HTTP and /v1/audios routing."""
from __future__ import annotations

import base64
import binascii
import logging
import tempfile
import time
from pathlib import Path
from typing import Any

from fastapi import HTTPException
from flashcli_bundle.protocol import AudioContent, AudioRequest

import audio_encode
import engine
import job_store

log = logging.getLogger(__name__)

MAX_PROMPT_CHARS = 4000
MAX_REFERENCE_BYTES = 50 * 1024 * 1024
ALLOWED_EXTRAS = {"negative_prompt", "seed", "num_inference_steps", "guidance_scale", "input_reference"}


class ServeEngine:
    model_id = "<model>_audio"

    def __init__(self) -> None:
        self.store: job_store.JobStore | None = None

    # -- lifecycle -------------------------------------------------------
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        root = str(options.get("output_root") or "") or str(Path(tempfile.gettempdir()) / "<model>_audios")
        self.store = job_store.JobStore(
            Path(root),
            prefix="audio",
            retention_sec=int(options.get("output_retention_sec", 86400)),
            max_jobs=int(options.get("max_jobs", 100)),
        )
        engine.load(checkpoint)

    def warmup(self, spec: str | None = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- gated: create = validate + render + persist ---------------------
    def create_audio(self, request: AudioRequest) -> dict:
        params = self._validate(request)  # raises 400/413 before any job exists
        job = self.store.create({
            "model": request.model or self.model_id,
            "prompt": params["prompt"],
            "seconds": params["seconds"],
            "response_format": params["format"],
            "sample_rate": engine.SAMPLE_RATE,
            "channels": engine.CHANNELS,
            "seed": params["seed"],
        })
        aid = job["id"]
        t0 = time.time()
        try:
            samples = engine.generate(
                prompt=params["prompt"], negative_prompt=params["negative_prompt"],
                seconds=params["seconds"], seed=params["seed"],
                num_inference_steps=params["num_inference_steps"],
                guidance_scale=params["guidance_scale"], reference=params["reference"],
                progress=lambda f: self.store.update(aid, progress=min(99, int(f * 100))),
            )
            part = self.store.part_path(aid, params["format"])
            audio_encode.encode(samples, engine.SAMPLE_RATE, params["format"], part)
            return self.store.complete(
                aid, part,
                seconds=round(len(samples) / engine.SAMPLE_RATE, 3),
                timing={"e2e_ms": round((time.time() - t0) * 1000, 1)},
            )
        except Exception as exc:  # generation failure is a failed job, not an HTTP error
            log.exception("audio %s failed", aid)
            return self.store.fail(aid, "generation_failed", str(exc))

    # -- metadata (not gated, no GPU) ------------------------------------
    def list_audios(self) -> list[dict]:
        return self.store.list()

    def get_audio(self, audio_id: str) -> dict:
        return self.store.get(audio_id)

    def download_audio(self, audio_id: str) -> AudioContent:
        data, fmt = self.store.content(audio_id)
        return AudioContent(data=data, media_type=audio_encode.MEDIA_TYPES[fmt])

    def delete_audio(self, audio_id: str) -> bool:
        return self.store.delete(audio_id)

    # -- validation ------------------------------------------------------
    def _validate(self, req: AudioRequest) -> dict:
        extras = dict(req.extras or {})
        unknown = sorted(set(extras) - ALLOWED_EXTRAS)
        if unknown:
            raise HTTPException(400, f"unsupported parameter: {unknown[0]}")

        prompt = (req.prompt or "").strip()
        if not prompt:
            raise HTTPException(400, "prompt is required")
        if len(prompt) > MAX_PROMPT_CHARS:
            raise HTTPException(400, f"prompt exceeds {MAX_PROMPT_CHARS} characters")

        seconds = req.seconds if req.seconds is not None else engine.DEFAULT_SECONDS
        if not engine.MIN_SECONDS <= seconds <= engine.MAX_SECONDS:
            raise HTTPException(400, f"seconds must be between {engine.MIN_SECONDS} and {engine.MAX_SECONDS}")

        fmt = req.response_format or engine.SUPPORTED_FORMATS[0]
        if fmt not in engine.SUPPORTED_FORMATS:
            raise HTTPException(400, f"response_format must be one of: {', '.join(engine.SUPPORTED_FORMATS)}")

        negative = extras.get("negative_prompt")
        if negative is not None:
            negative = str(negative)
            if len(negative) > MAX_PROMPT_CHARS:
                raise HTTPException(400, f"negative_prompt exceeds {MAX_PROMPT_CHARS} characters")

        has_reference = req.input_reference is not None or extras.get("input_reference") is not None
        if has_reference and not engine.SUPPORTS_AUDIO_REFERENCE:
            raise HTTPException(400, "this model does not support input_reference")
        reference = _reference(req.input_reference, extras.get("input_reference")) if has_reference else None

        return {
            "prompt": prompt, "negative_prompt": negative, "seconds": float(seconds), "format": fmt,
            "seed": _number(extras, "seed", int, engine.DEFAULTS["seed"], (0, 2**32 - 1)),
            "num_inference_steps": _number(extras, "num_inference_steps", int,
                                           engine.DEFAULTS["num_inference_steps"],
                                           engine.RANGES["num_inference_steps"]),
            "guidance_scale": _number(extras, "guidance_scale", float,
                                      engine.DEFAULTS["guidance_scale"],
                                      engine.RANGES["guidance_scale"]),
            "reference": reference,
        }


def _reference(upload: bytes | None, value: Any):
    data = upload
    if data is None and value is not None:
        if not isinstance(value, str) or not value.strip():
            raise HTTPException(400, "input_reference must be a data URL or base64 string")
        value = value.strip()
        if value.startswith("data:"):
            value = value.partition(",")[2]
        elif "://" in value or value.startswith(("/", "~", ".")):
            raise HTTPException(400, "input_reference URLs and paths are not accepted; send the audio")
        try:
            data = base64.b64decode(value, validate=True)
        except (binascii.Error, ValueError):
            raise HTTPException(400, "input_reference is not valid base64") from None
    if data is None:
        return None
    if len(data) > MAX_REFERENCE_BYTES:
        raise HTTPException(413, f"input_reference exceeds {MAX_REFERENCE_BYTES // (1024 * 1024)} MiB")
    try:
        return audio_encode.decode(data, engine.SAMPLE_RATE, engine.CHANNELS)
    except ValueError:
        raise HTTPException(400, "input_reference is not decodable audio") from None


def _number(extras: dict, key: str, kind: type, default: Any, bounds: tuple) -> Any:
    raw = extras.get(key)
    if raw is None or raw == "":
        return default
    try:
        value = kind(raw)
    except (TypeError, ValueError):
        raise HTTPException(400, f"{key} must be {'an integer' if kind is int else 'a number'}") from None
    lo, hi = bounds
    if not lo <= value <= hi:
        raise HTTPException(400, f"{key} must be between {lo} and {hi}")
    return value
```

### 10.2 `job_store.py`

Shared by audio and music bundles (`prefix="audio"` / `prefix="music"`).

```python
"""Persistent audio/music job store: <root>/<id>/job.json + output.<format>."""
from __future__ import annotations

import json
import os
import re
import shutil
import threading
import time
import uuid
from pathlib import Path

_TERMINAL = {"completed", "failed"}


class JobStore:
    def __init__(self, root: Path, *, prefix: str, retention_sec: int, max_jobs: int) -> None:
        self.root = root
        self.prefix = prefix
        self.id_re = re.compile(rf"^{re.escape(prefix)}_[0-9a-f]{{32}}$")
        self.retention = max(0, retention_sec)
        self.max_jobs = max(1, max_jobs)
        self.lock = threading.Lock()
        root.mkdir(parents=True, exist_ok=True)
        with self.lock:  # jobs left running by a dead process
            for job in self._all():
                if job.get("status") not in _TERMINAL:
                    self._fail_locked(job, "interrupted", "the server stopped during generation")

    # -- paths / io ------------------------------------------------------
    def _dir(self, jid: str) -> Path:
        if not self.id_re.match(jid or ""):
            raise KeyError(jid)
        return self.root / jid

    def part_path(self, jid: str, fmt: str) -> Path:
        return self._dir(jid) / f"output.{fmt}.part"

    def _write(self, job: dict) -> dict:
        d = self._dir(job["id"])
        tmp = d / "job.json.tmp"
        tmp.write_text(json.dumps(job, ensure_ascii=False), encoding="utf-8")
        os.replace(tmp, d / "job.json")
        return dict(job)

    def _read(self, jid: str) -> dict:
        try:
            return json.loads((self._dir(jid) / "job.json").read_text(encoding="utf-8"))
        except (OSError, ValueError):
            raise KeyError(jid) from None

    def _all(self) -> list[dict]:
        jobs = []
        for d in self.root.iterdir():
            try:
                jobs.append(self._read(d.name))
            except KeyError:
                continue
        return jobs

    def _expired(self, job: dict) -> bool:
        exp = job.get("expires_at")
        return exp is not None and exp <= time.time()

    # -- mutations -------------------------------------------------------
    def create(self, fields: dict) -> dict:
        with self.lock:
            self._prune_locked()
            jid = f"{self.prefix}_{uuid.uuid4().hex}"
            self._dir(jid).mkdir()
            job = {"id": jid, "object": self.prefix, "status": "in_progress", "progress": 0,
                   "created_at": int(time.time()), "completed_at": None,
                   "expires_at": None, "error": None, **fields}
            return self._write(job)

    def update(self, jid: str, **fields) -> None:
        with self.lock:
            job = self._read(jid)
            job.update(fields)
            self._write(job)

    def complete(self, jid: str, part: Path, **fields) -> dict:
        with self.lock:
            job = self._read(jid)
            os.replace(part, self._dir(jid) / f"output.{job['response_format']}")
            now = int(time.time())
            job.update(fields, status="completed", progress=100, completed_at=now,
                       expires_at=now + self.retention if self.retention else None)
            return self._write(job)

    def fail(self, jid: str, code: str, message: str) -> dict:
        with self.lock:
            return self._fail_locked(self._read(jid), code, message)

    def _fail_locked(self, job: dict, code: str, message: str) -> dict:
        now = int(time.time())
        job.update(status="failed", error={"code": code, "message": message[:2000]},
                   completed_at=now, expires_at=now + self.retention if self.retention else None)
        for path in self._dir(job["id"]).glob("output.*"):
            path.unlink(missing_ok=True)
        return self._write(job)

    def delete(self, jid: str) -> bool:
        with self.lock:
            job = self._read(jid)
            if job.get("status") not in _TERMINAL:
                return False
            shutil.rmtree(self._dir(jid), ignore_errors=True)
            return True

    def _prune_locked(self) -> None:
        done = sorted((j for j in self._all() if j.get("status") in _TERMINAL),
                      key=lambda j: j.get("created_at", 0))
        drop = [j for j in done if self._expired(j)]
        keep = [j for j in done if not self._expired(j)]
        drop += keep[: max(0, len(keep) - self.max_jobs + 1)]
        for job in drop:
            shutil.rmtree(self._dir(job["id"]), ignore_errors=True)

    # -- reads -----------------------------------------------------------
    def get(self, jid: str) -> dict:
        with self.lock:
            job = self._read(jid)
        if self._expired(job):
            raise KeyError(jid)
        return job

    def list(self) -> list[dict]:
        with self.lock:
            jobs = [j for j in self._all() if not self._expired(j)]
        return sorted(jobs, key=lambda j: j.get("created_at", 0), reverse=True)

    def content(self, jid: str) -> tuple[bytes, str]:
        job = self.get(jid)
        if job.get("status") != "completed":
            raise KeyError(jid)
        fmt = job["response_format"]
        try:
            return (self._dir(jid) / f"output.{fmt}").read_bytes(), fmt
        except OSError:
            raise KeyError(jid) from None
```

### 10.3 `audio_encode.py`

Shared by audio and music bundles.

```python
"""Encode float32 samples (N, C) in [-1, 1]; decode reference audio. Uses the bundled ffmpeg."""
from __future__ import annotations

import subprocess
import tempfile
import wave
from pathlib import Path

import numpy as np

MEDIA_TYPES = {
    "wav": "audio/wav", "flac": "audio/flac", "mp3": "audio/mpeg",
    "opus": "audio/ogg", "aac": "audio/aac", "pcm": "audio/pcm",
}
_FFMPEG_OUT = {
    "flac": ["-c:a", "flac", "-f", "flac"],
    "mp3": ["-c:a", "libmp3lame", "-b:a", "192k", "-f", "mp3"],
    "opus": ["-c:a", "libopus", "-b:a", "128k", "-f", "ogg"],
    "aac": ["-c:a", "aac", "-b:a", "192k", "-f", "adts"],
}


def _ffmpeg() -> str:
    import imageio_ffmpeg
    return imageio_ffmpeg.get_ffmpeg_exe()


def _pcm16(samples: np.ndarray) -> tuple[np.ndarray, int]:
    samples = np.asarray(samples, dtype=np.float32)
    if samples.ndim == 1:
        samples = samples[:, None]
    if samples.ndim != 2 or samples.shape[0] == 0:
        raise ValueError(f"expected (samples, channels) float32 audio, got {samples.shape}")
    return (np.clip(samples, -1.0, 1.0) * 32767.0).astype("<i2"), samples.shape[1]


def encode(samples: np.ndarray, sample_rate: int, fmt: str, out: Path) -> None:
    pcm, channels = _pcm16(samples)
    if fmt == "pcm":
        out.write_bytes(pcm.tobytes())
        return
    if fmt == "wav":
        with wave.open(str(out), "wb") as w:
            w.setnchannels(channels)
            w.setsampwidth(2)
            w.setframerate(sample_rate)
            w.writeframes(pcm.tobytes())
        return
    cmd = [_ffmpeg(), "-hide_banner", "-loglevel", "error", "-y",
           "-f", "s16le", "-ar", str(sample_rate), "-ac", str(channels), "-i", "pipe:0",
           *_FFMPEG_OUT[fmt], str(out)]
    proc = subprocess.run(cmd, input=pcm.tobytes(), stderr=subprocess.PIPE, check=False)
    if proc.returncode != 0:
        out.unlink(missing_ok=True)
        raise RuntimeError("ffmpeg failed: " + proc.stderr.decode(errors="replace")[:400])


def decode(data: bytes, sample_rate: int, channels: int) -> np.ndarray:
    """Decode any ffmpeg-readable audio to float32 (samples, channels); ValueError if not audio."""
    with tempfile.NamedTemporaryFile(suffix=".bin") as src:
        src.write(data)
        src.flush()
        cmd = [_ffmpeg(), "-hide_banner", "-loglevel", "error", "-i", src.name,
               "-vn", "-f", "f32le", "-ac", str(channels), "-ar", str(sample_rate), "pipe:1"]
        proc = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=False)
    if proc.returncode != 0 or not proc.stdout:
        raise ValueError("not decodable audio")
    return np.frombuffer(proc.stdout, dtype="<f4").reshape(-1, channels).copy()
```

### 10.4 `engine.py` (fill the TODOs)

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path
from typing import Callable

import numpy as np

SAMPLE_RATE = 44100
CHANNELS = 2
DEFAULT_SECONDS = 10.0
MIN_SECONDS = 1.0
MAX_SECONDS = 47.0
SUPPORTED_FORMATS = ["wav", "flac", "mp3", "opus", "aac", "pcm"]
DEFAULTS = {"seed": 42, "num_inference_steps": 100, "guidance_scale": 7.0}
RANGES = {"num_inference_steps": (1, 250), "guidance_scale": (0.0, 20.0)}
SUPPORTS_AUDIO_REFERENCE = False

_pipe = None


def load(checkpoint: Path, **options) -> None:
    global _pipe
    if _pipe is not None:
        return
    # TODO(1): build the pipeline on the default CUDA device and inject FlashRT kernels.
    raise NotImplementedError


def generate(*, prompt, negative_prompt, seconds, seed, num_inference_steps,
             guidance_scale, reference, progress: Callable[[float], None]) -> np.ndarray:
    if _pipe is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): run denoising for the model window covering `seconds`,
    #          call progress(step / num_inference_steps) once per step.
    # TODO(3): decode, then return exactly round(seconds * SAMPLE_RATE) float32 samples
    #          shaped (samples, CHANNELS) in [-1, 1].
    raise NotImplementedError
```

---

## 11. Acceptance checklist (authoritative)

Manifest and tree:

- [ ] Tree = §9; no tests/docs/caches/weights/sample media/build scripts
- [ ] `format_version: 4`, `protocol_version: 1`; no `variants`/`backends`/`entries`/top-level `runtime`
- [ ] `entry.serve`: `kind: python`, `mode: engine`, `module: serve`, `attr: ServeEngine`
- [ ] `capabilities` = `["openai.audios"]`; `concurrency: 1` (unless async + VRAM for N)
- [ ] `pip` has `imageio-ffmpeg`, `numpy`, model package; excludes `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` measured at `MAX_SECONDS`
- [ ] `weights.revision` (and `extra_weights.*.revision`) = 40-hex SHA
- [ ] `serve_options` = `output_root` / `output_retention_sec` / `max_jobs` only

Engine:

- [ ] `ServeEngine` implements `model_id`, `load`, `warmup`, `create_audio`, `list_audios`, `get_audio`, `download_audio`, `delete_audio`
- [ ] Render happens inside `create_audio`; no background threads/tasks/queues
- [ ] Jobs persist under `output_root`; `in_progress` jobs are marked `failed`/`interrupted` on `load()`
- [ ] Ids are `audio_<32 hex>`; malformed ids are `KeyError`
- [ ] Validation errors raise `HTTPException(400|413)` before a job exists; unknown extras → `400`
- [ ] Generation failure returns a persisted `failed` job with `error.code = "generation_failed"`
- [ ] `seconds`, `response_format`, `sample_rate`, `channels` in the job describe the real output
- [ ] `download_audio` returns `AudioContent` with the §7 media type, only for `completed`; `delete_audio` refuses `in_progress`
- [ ] No `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` passes

Smoke through flashserver (`M` = the model id, base `http://127.0.0.1:<port>`):

```bash
curl -s -X POST $BASE/v1/audios -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"rain on a tin roof, distant thunder","seconds":10}'
# -> 200, object "audio", status "completed", progress 100, id audio_<hex>
curl -s -X POST $BASE/v1/audios -F model=$M -F prompt='door creak' -F seed=7 -F response_format=mp3  # multipart -> 200
curl -s "$BASE/v1/audios?model=$M&limit=5"                                     # newest first, has_more
curl -s "$BASE/v1/audios/$ID?model=$M"                                         # same job
curl -s -D- "$BASE/v1/audios/$ID/content?model=$M" -o out.wav && ffprobe out.wav  # audio/wav, sample rate, duration
curl -s -X DELETE "$BASE/v1/audios/$ID?model=$M"                               # {"object":"audio.deleted","deleted":true}
curl -s "$BASE/v1/audios/$ID?model=$M"                                         # 404
```

- [ ] Errors: missing `prompt` → 400; `seconds` outside the range → 400; unsupported `response_format` → 400; `"steps": 5` (unknown extra) → 400; `input_reference: "https://…"` → 400; oversized reference → 413
- [ ] Restart flashserver (or wait for idle stop), then `GET /v1/audios/$ID?model=$M` still returns the completed job and content
- [ ] Every format in `SUPPORTED_FORMATS` downloads with its §7 media type and decodes with `ffprobe` (`pcm`: byte length = `seconds × sample_rate × channels × 2`)

---

## Related

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, weights, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — `ServeEngine`, capabilities, `/v1/audios` host routes (§5.8.1)
- [bundle_music_standard.md](bundle_music_standard.md) — text-to-music (`openai.music`); shares §10.2 and §10.3
- [bundle_tts_standard.md](bundle_tts_standard.md) — text-to-speech (`openai.audio.speech`)
- [bundle_video_standard.md](bundle_video_standard.md) — the job model this standard follows
- [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) — gateway model selection, leases, idle stop
