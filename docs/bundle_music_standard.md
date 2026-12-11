# Music generation bundle standard (`openai.music` jobs, format_version 4, engine mode)

<p align="right"><strong>English</strong> · <a href="bundle_music_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** The generic manifest, layout, entry, runtime, weights, and publishing rules remain authoritative in [bundle_publish_standard.md](bundle_publish_standard.md) (zh: [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)). This page adds only music-generation requirements.
>
> **Host-owned serving behavior.** In engine mode the host owns the base routes (health, models), the five `/v1/music` routes, request parsing, authentication, the concurrency gate, and the error envelope. These are defined in [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§5.8.1. A bundle must not register any `/v1/music*` route; it implements only the five `ServeEngine` music job methods.
>
> **You will generate code.** Any script-mode bundle, Gradio demo, or self-hosted HTTP layer you were given is a reference for model maths only. Discard it and generate only the engine-mode files described here.
>
> **Scope.** Text-to-music models that produce songs or instrumentals from a style description and optional lyrics (for example MiniMax Music). Not in scope: sound effects and general audio (`openai.audios`, [bundle_audio_standard.md](bundle_audio_standard.md)) and text-to-speech (`openai.audio.speech`, [bundle_tts_standard.md](bundle_tts_standard.md)).

This standard has the same job model, job store, and output encoding as [bundle_audio_standard.md](bundle_audio_standard.md); this page states only what differs. Read §1, §3, §4, and §7 of the audio standard first: every rule there applies with `audio` replaced by `music`. §8 is the authoritative checklist.

---

## 0. What you are building

| Host-owned | Bundle-owned |
|---|---|
| flashserver gateway: model selection, auto-pull, resident start/stop, leases, placement | Model loading and generation |
| `POST /v1/music` JSON + multipart parsing into `MusicRequest` | `ServeEngine.create_music()` — validate, render, persist |
| `GET /v1/music`, `GET/DELETE /v1/music/{id}`, `GET /v1/music/{id}/content` | `list_music` / `get_music` / `delete_music` / `download_music` |
| `seconds` / `response_format` / `lyrics` / `instrumental` type checks, `limit`, `object` defaults | Job store on disk, audio encoding, media type |
| Inference queue beyond the `serve.concurrency` slots, error envelope | Request validation (`400` / `413`) |

So a music bundle is: **manifest + `serve.py` (`ServeEngine`) + `job_store.py` + `audio_encode.py` + `engine.py` (model maths)**. `job_store.py` and `audio_encode.py` are copied unchanged from [bundle_audio_standard.md](bundle_audio_standard.md) §10.2 and §10.3.

`openai.music` is a flashcli extension: OpenAI has no music API. It reuses the OpenAI video job shape.

| Public route | Gateway model selector | Host → engine | Gated |
|---|---|---|---|
| `POST /v1/music` | body `model` (JSON field or multipart part) | `create_music(MusicRequest)` | yes |
| `GET /v1/music` | `?model=` | `list_music()` | no |
| `GET /v1/music/{id}` | `?model=` | `get_music(id)` | no |
| `DELETE /v1/music/{id}` | `?model=` | `delete_music(id)` | no |
| `GET /v1/music/{id}/content` | `?model=` | `download_music(id)` | no |

`/v1/music/*` is reserved: only `{id}` and `{id}/content` exist. Rendering happens inside `create_music` exactly as in the audio standard §3; a song may take minutes, during which the create request stays open and the job is visible as `in_progress` through `GET /v1/music/{id}`.

---

## 1. Hard prohibitions

All of [bundle_audio_standard.md](bundle_audio_standard.md) §2 apply, with these changes:

| # | Prohibited | Check |
|---|---|---|
| 3 | Background rendering after `create_music` returns | no threads/tasks/executors/queues for rendering |
| 13 | Declares speech or general audio | `capabilities` is exactly `["openai.music"]` |
| 14 | Rewrites or translates lyrics | lyrics reach the model as sent (section tags mapped only by `engine.py`) |

---

## 2. Request contract (`create_music`)

```python
from flashcli_bundle.protocol import MusicRequest, AudioContent
# MusicRequest(prompt: str = "", model: str = "", lyrics: str | None = None,
#              instrumental: bool | None = None, seconds: float | None = None,
#              response_format: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

How the host fills it:

| Field | JSON body | multipart |
|---|---|---|
| `prompt` | string; non-string → host `400`; missing or `null` → `""` | form `prompt` |
| `model` | string; non-string → host `400`; `null` → `""` | form `model` |
| `lyrics` | string; non-string → host `400`; empty → `None` | form field |
| `instrumental` | boolean; other types → host `400` | `true`/`false`/`1`/`0`/`yes`/`no`/`on`/`off`; other → host `400` |
| `seconds` | `float`; non-number or `<= 0` → host `400` | same |
| `response_format` | string; non-string → host `400` | form field |
| `input_reference` | **always `None`**; a JSON value arrives in `extras` | uploaded file part → `bytes` |
| `extras` | every other non-null key, original JSON types | every other **non-file** part, as `str` |

### 2.1 Standard fields

| Field | Rule |
|---|---|
| `prompt` | Style, genre, mood, tempo, instrumentation, vocal description. ≤ `MAX_PROMPT_CHARS` (default 2000) |
| `lyrics` | ≤ `MAX_LYRICS_CHARS` (default 3500). Lines separated by `\n`; optional section tags on their own line: `[intro]`, `[verse]`, `[pre-chorus]`, `[chorus]`, `[bridge]`, `[outro]`, `[inst]`. Unknown tags are passed to the model unchanged |
| `instrumental` | `None` → `false`. `true` → no vocals; combining with non-empty `lyrics` → `400` |
| `seconds` | `None` → the model decides (for example from the lyrics). If `SUPPORTS_SECONDS` is `False`, a value → `400`; otherwise it must be within `[MIN_SECONDS, MAX_SECONDS]` |
| `response_format` | `None` → first of `SUPPORTED_FORMATS` (recommended `mp3`); must be in `SUPPORTED_FORMATS` (values and media types: audio standard §7) |
| `model` | Opaque; echo `request.model or model_id` in the job |

Content rules, checked in this order (all `400`):

1. `instrumental` with `lyrics` → `"lyrics cannot be combined with instrumental"`.
2. `instrumental` on a model without `SUPPORTS_INSTRUMENTAL` → `"this model does not support instrumental"`.
3. `lyrics` on a model without `SUPPORTS_LYRICS` → `"this model does not accept lyrics"`.
4. Neither `prompt` nor `lyrics` (after strip) → `"prompt or lyrics is required"`.
5. `REQUIRES_LYRICS` and no `lyrics` and not `instrumental` → `"lyrics is required unless instrumental is true"`.

### 2.2 Standard extensions (`extras`)

| Key | Type | Meaning |
|---|---|---|
| `seed` | int | Deterministic seed; default model constant |
| `num_inference_steps` | int | Within the model's allowed range (diffusion models) |
| `guidance_scale` | float | Within the model's allowed range |

Unknown `extras` keys → `400 "unsupported parameter: <key>"`. Model-specific extensions (for example `bpm`, `key`, `temperature`) are allowed only if documented in the bundle `README.md` and added to the allowed set.

### 2.3 `input_reference` (reference track)

For models that condition on an existing track (style reference, continuation, cover). Same transport rules as the audio standard §5.3: multipart file or JSON data URL/base64; URLs and paths → `400`; > `MAX_REFERENCE_BYTES` (default 50 MiB) → `413`; undecodable → `400`; delivered as float32 `(samples, CHANNELS)` at `SAMPLE_RATE`. Models with `SUPPORTS_AUDIO_REFERENCE = False` reject it with `400`, before decoding it.

Errors follow the audio standard §5.4.

---

## 3. Job object

```json
{
  "id": "music_0123456789abcdef0123456789abcdef",
  "object": "music",
  "model": "acme/my-music-model",
  "status": "completed",
  "progress": 100,
  "created_at": 1795079000,
  "completed_at": 1795079095,
  "expires_at": 1795165495,
  "prompt": "upbeat synth-pop, female vocals, 120 bpm",
  "lyrics": "[verse]\nCity lights ...",
  "instrumental": false,
  "seconds": 151.2,
  "response_format": "mp3",
  "sample_rate": 44100,
  "channels": 2,
  "error": null
}
```

| Field | Rule |
|---|---|
| `id` | `music_<32 hex>`; job store `prefix="music"` |
| `seconds` | number; `null` while `in_progress` if the model chooses the length, then the actual duration |
| `lyrics`, `instrumental` | the effective values used |
| other fields | as in the audio standard §6 |

| Method | Contract |
|---|---|
| `list_music() -> list[dict]` | Every non-expired job, newest first |
| `get_music(id) -> dict` | Persisted job; `KeyError` when unknown or expired |
| `download_music(id) -> AudioContent` | Only for `completed`; `KeyError` otherwise |
| `delete_music(id) -> bool` | `True` when removed; `KeyError` when unknown; `False` when `in_progress` |

---

## 4. `engine.py` contract

```python
SAMPLE_RATE: int                   # e.g. 44100
CHANNELS: int                      # usually 2
SUPPORTS_SECONDS: bool             # False: the model decides the length
DEFAULT_SECONDS: float | None      # used when SUPPORTS_SECONDS and seconds is None; None = model decides
MIN_SECONDS: float                 # e.g. 10.0
MAX_SECONDS: float                 # e.g. 240.0
SUPPORTED_FORMATS: list[str]       # subset of audio standard §7; first = default (mp3 recommended)
SUPPORTS_LYRICS: bool
REQUIRES_LYRICS: bool              # vocals models that cannot sing without lyrics
SUPPORTS_INSTRUMENTAL: bool
SUPPORTS_AUDIO_REFERENCE: bool
DEFAULTS: dict                     # seed and model-specific numeric defaults
RANGES: dict                       # key -> (min, max) for numeric extensions

def load(checkpoint: Path, **options) -> None: ...
def generate(*, prompt: str, lyrics: str | None, instrumental: bool, seconds: float | None,
             seed: int, num_inference_steps: int | None, guidance_scale: float | None,
             reference: "np.ndarray | None",
             progress: Callable[[float], None]) -> "np.ndarray": ...
    # returns float32 samples in [-1, 1], shape (samples, CHANNELS);
    # when seconds is given, samples == round(seconds * SAMPLE_RATE)
```

- Section-tag mapping and lyric tokenization belong here, never in `serve.py`.
- `num_inference_steps` / `guidance_scale` are `None` when the model has no such knob (omit them from `DEFAULTS`/`RANGES`; a client value is then an unknown extra → `400`).
- `progress(f)` with `f` in `[0, 1]`; for autoregressive models report generated duration / expected duration.

---

## 5. Manifest requirements (music-specific)

Identical to [bundle_audio_standard.md](bundle_audio_standard.md) §9 except:

- `"name": "<model>_music"`, `"description": "<Model> text-to-music (FlashRT)"`.
- `"capabilities": ["openai.music"]`.
- `output_root` help text and default directory `<tmp>/<name>_music`.
- `resources.min_vram_mib` measured at `MAX_SECONDS` (or the longest lyrics the model accepts).
- FlashHub tag: `audio-model`.

---

## 6. Reference `serve.py`

`job_store.py` and `audio_encode.py`: copy [bundle_audio_standard.md](bundle_audio_standard.md) §10.2 and §10.3 unchanged.

```python
"""ServeEngine for <model>. The host owns HTTP and /v1/music routing."""
from __future__ import annotations

import base64
import binascii
import logging
import tempfile
import time
from pathlib import Path
from typing import Any

from fastapi import HTTPException
from flashcli_bundle.protocol import AudioContent, MusicRequest

import audio_encode
import engine
import job_store

log = logging.getLogger(__name__)

MAX_PROMPT_CHARS = 2000
MAX_LYRICS_CHARS = 3500
MAX_REFERENCE_BYTES = 50 * 1024 * 1024
ALLOWED_EXTRAS = {"seed", "input_reference"} | set(engine.RANGES)


class ServeEngine:
    model_id = "<model>_music"

    def __init__(self) -> None:
        self.store: job_store.JobStore | None = None

    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        root = str(options.get("output_root") or "") or str(Path(tempfile.gettempdir()) / "<model>_music")
        self.store = job_store.JobStore(
            Path(root),
            prefix="music",
            retention_sec=int(options.get("output_retention_sec", 86400)),
            max_jobs=int(options.get("max_jobs", 100)),
        )
        engine.load(checkpoint)

    def warmup(self, spec: str | None = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- gated: create = validate + render + persist ---------------------
    def create_music(self, request: MusicRequest) -> dict:
        p = self._validate(request)  # raises 400/413 before any job exists
        job = self.store.create({
            "model": request.model or self.model_id,
            "prompt": p["prompt"], "lyrics": p["lyrics"], "instrumental": p["instrumental"],
            "seconds": p["seconds"], "response_format": p["format"],
            "sample_rate": engine.SAMPLE_RATE, "channels": engine.CHANNELS, "seed": p["seed"],
        })
        mid = job["id"]
        t0 = time.time()
        try:
            samples = engine.generate(
                prompt=p["prompt"], lyrics=p["lyrics"], instrumental=p["instrumental"],
                seconds=p["seconds"], seed=p["seed"],
                num_inference_steps=p["num_inference_steps"], guidance_scale=p["guidance_scale"],
                reference=p["reference"],
                progress=lambda f: self.store.update(mid, progress=min(99, int(f * 100))),
            )
            part = self.store.part_path(mid, p["format"])
            audio_encode.encode(samples, engine.SAMPLE_RATE, p["format"], part)
            return self.store.complete(
                mid, part,
                seconds=round(len(samples) / engine.SAMPLE_RATE, 3),
                timing={"e2e_ms": round((time.time() - t0) * 1000, 1)},
            )
        except Exception as exc:  # generation failure is a failed job, not an HTTP error
            log.exception("music %s failed", mid)
            return self.store.fail(mid, "generation_failed", str(exc))

    # -- metadata (not gated, no GPU) ------------------------------------
    def list_music(self) -> list[dict]:
        return self.store.list()

    def get_music(self, music_id: str) -> dict:
        return self.store.get(music_id)

    def download_music(self, music_id: str) -> AudioContent:
        data, fmt = self.store.content(music_id)
        return AudioContent(data=data, media_type=audio_encode.MEDIA_TYPES[fmt])

    def delete_music(self, music_id: str) -> bool:
        return self.store.delete(music_id)

    # -- validation ------------------------------------------------------
    def _validate(self, req: MusicRequest) -> dict:
        extras = dict(req.extras or {})
        unknown = sorted(set(extras) - ALLOWED_EXTRAS)
        if unknown:
            raise HTTPException(400, f"unsupported parameter: {unknown[0]}")

        prompt = (req.prompt or "").strip()
        lyrics = (req.lyrics or "").strip() or None
        instrumental = bool(req.instrumental)
        if instrumental and lyrics:
            raise HTTPException(400, "lyrics cannot be combined with instrumental")
        if instrumental and not engine.SUPPORTS_INSTRUMENTAL:
            raise HTTPException(400, "this model does not support instrumental")
        if lyrics and not engine.SUPPORTS_LYRICS:
            raise HTTPException(400, "this model does not accept lyrics")
        if not prompt and not lyrics:
            raise HTTPException(400, "prompt or lyrics is required")
        if engine.REQUIRES_LYRICS and not lyrics and not instrumental:
            raise HTTPException(400, "lyrics is required unless instrumental is true")
        if len(prompt) > MAX_PROMPT_CHARS:
            raise HTTPException(400, f"prompt exceeds {MAX_PROMPT_CHARS} characters")
        if lyrics and len(lyrics) > MAX_LYRICS_CHARS:
            raise HTTPException(400, f"lyrics exceeds {MAX_LYRICS_CHARS} characters")

        seconds = req.seconds
        if seconds is not None and not engine.SUPPORTS_SECONDS:
            raise HTTPException(400, "this model chooses the duration; omit seconds")
        if seconds is None and engine.SUPPORTS_SECONDS:
            seconds = engine.DEFAULT_SECONDS
        if seconds is not None and not engine.MIN_SECONDS <= seconds <= engine.MAX_SECONDS:
            raise HTTPException(400, f"seconds must be between {engine.MIN_SECONDS} and {engine.MAX_SECONDS}")

        fmt = req.response_format or engine.SUPPORTED_FORMATS[0]
        if fmt not in engine.SUPPORTED_FORMATS:
            raise HTTPException(400, f"response_format must be one of: {', '.join(engine.SUPPORTED_FORMATS)}")

        has_reference = req.input_reference is not None or extras.get("input_reference") is not None
        if has_reference and not engine.SUPPORTS_AUDIO_REFERENCE:
            raise HTTPException(400, "this model does not support input_reference")
        reference = _reference(req.input_reference, extras.get("input_reference")) if has_reference else None

        def knob(key: str, kind: type) -> Any:
            if key not in engine.RANGES:
                return None
            return _number(extras, key, kind, engine.DEFAULTS[key], engine.RANGES[key])

        return {
            "prompt": prompt, "lyrics": lyrics, "instrumental": instrumental,
            "seconds": None if seconds is None else float(seconds), "format": fmt,
            "seed": _number(extras, "seed", int, engine.DEFAULTS["seed"], (0, 2**32 - 1)),
            "num_inference_steps": knob("num_inference_steps", int),
            "guidance_scale": knob("guidance_scale", float),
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

### 6.1 `engine.py` (fill the TODOs)

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path
from typing import Callable

import numpy as np

SAMPLE_RATE = 44100
CHANNELS = 2
SUPPORTS_SECONDS = True
DEFAULT_SECONDS = None          # None: the model sizes the song from the lyrics
MIN_SECONDS = 10.0
MAX_SECONDS = 240.0
SUPPORTED_FORMATS = ["mp3", "wav", "flac", "opus", "aac", "pcm"]
SUPPORTS_LYRICS = True
REQUIRES_LYRICS = False
SUPPORTS_INSTRUMENTAL = True
SUPPORTS_AUDIO_REFERENCE = False
DEFAULTS = {"seed": 42, "num_inference_steps": 50, "guidance_scale": 5.0}
RANGES = {"num_inference_steps": (1, 200), "guidance_scale": (0.0, 15.0)}

_model = None


def load(checkpoint: Path, **options) -> None:
    global _model
    if _model is not None:
        return
    # TODO(1): build the model on the default CUDA device and inject FlashRT kernels.
    raise NotImplementedError


def generate(*, prompt, lyrics, instrumental, seconds, seed, num_inference_steps,
             guidance_scale, reference, progress: Callable[[float], None]) -> np.ndarray:
    if _model is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): map section tags in `lyrics` to the model's format; build conditioning
    #          from `prompt` (+ no-vocals flag when `instrumental`).
    # TODO(3): generate; call progress(f) as work advances.
    # TODO(4): return float32 (samples, CHANNELS) in [-1, 1]; exactly
    #          round(seconds * SAMPLE_RATE) samples when `seconds` is not None.
    raise NotImplementedError
```

---

## 7. Output tree

```text
<bundle>/
├── flashcli-bundle.json
├── serve.py            # ServeEngine: validation + job orchestration (§6)
├── job_store.py        # = bundle_audio_standard.md §10.2
├── audio_encode.py     # = bundle_audio_standard.md §10.3
├── engine.py           # model adapter (§6.1)
├── README.md           # user-facing: lyrics format, durations, formats, extensions, VRAM
├── flash_rt/           # optional, Python only
└── runtime/<env-key>/  # native .so
```

---

## 8. Acceptance checklist (authoritative)

Manifest and tree:

- [ ] Tree = §7; no tests/docs/caches/weights/sample media/build scripts
- [ ] `format_version: 4`, `protocol_version: 1`; `entry.serve` is python/engine/`serve`/`ServeEngine`
- [ ] `capabilities` = `["openai.music"]`; `concurrency: 1` (unless async + VRAM for N)
- [ ] `pip` has `imageio-ffmpeg`, `numpy`, model package; excludes platform packages
- [ ] `resources.min_vram_mib` measured at the longest supported output
- [ ] `weights.revision` = 40-hex SHA; `serve_options` = `output_root` / `output_retention_sec` / `max_jobs` only

Engine:

- [ ] `ServeEngine` implements `model_id`, `load`, `warmup`, `create_music`, `list_music`, `get_music`, `download_music`, `delete_music`
- [ ] `job_store.py` / `audio_encode.py` identical to the audio standard; store created with `prefix="music"`
- [ ] Render happens inside `create_music`; jobs persist; `in_progress` jobs become `failed`/`interrupted` on `load()`
- [ ] §2.1 content rules enforced in order before a job exists; unknown extras → `400`
- [ ] Generation failure returns a persisted `failed` job with `error.code = "generation_failed"`
- [ ] Job `seconds`, `lyrics`, `instrumental`, `response_format`, `sample_rate`, `channels` describe the real output
- [ ] `download_music` returns `AudioContent` with the audio standard §7 media type, only for `completed`
- [ ] `flashcli bundle validate <tree>` passes

Smoke through flashserver (`M` = the model id):

```bash
curl -s -X POST $BASE/v1/music -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"upbeat synth-pop, female vocals","lyrics":"[verse]\nCity lights tonight\n[chorus]\nWe run"}'
# -> 200, object "music", status "completed", id music_<hex>, seconds > 0
curl -s -X POST $BASE/v1/music -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"calm piano, rain","instrumental":true,"response_format":"wav"}'   # -> 200
curl -s -X POST $BASE/v1/music -F model=$M -F prompt='lofi beat' -F instrumental=true   # multipart -> 200
curl -s "$BASE/v1/music?model=$M&limit=5"                                       # newest first, has_more
curl -s -D- "$BASE/v1/music/$ID/content?model=$M" -o song.mp3 && ffprobe song.mp3  # audio/mpeg
curl -s -X DELETE "$BASE/v1/music/$ID?model=$M"                                 # {"object":"music.deleted","deleted":true}
```

- [ ] Errors: `{}` → 400; `lyrics` + `instrumental:true` → 400; over-long lyrics → 400; `seconds` out of range (or set when `SUPPORTS_SECONDS` is false) → 400; unsupported `response_format` → 400; unknown extra → 400
- [ ] Restart flashserver, then `GET /v1/music/$ID?model=$M` still returns the completed job and content
- [ ] Vocals follow the supplied lyrics; `instrumental: true` output has no vocals (listening check)

---

## Related

- [bundle_audio_standard.md](bundle_audio_standard.md) — job model, job store, encoding shared with this standard
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — `ServeEngine`, capabilities, `/v1/music` host routes (§5.8.1)
- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, weights, publishing
- [bundle_tts_standard.md](bundle_tts_standard.md) — text-to-speech (`openai.audio.speech`)
- [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) — gateway model selection, leases, idle stop
