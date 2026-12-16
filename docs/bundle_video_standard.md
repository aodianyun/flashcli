# Video generation bundle standard (OpenAI-compatible `/v1/videos`, format_version 4, engine mode)

<p align="right"><strong>English</strong> · <a href="bundle_video_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** The generic manifest, layout, entry, runtime, weights, and publishing rules remain authoritative in [bundle_publish_standard.md](bundle_publish_standard.md) (zh: [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)). This page adds only video-generation requirements.
>
> **Host-owned serving behavior.** In engine mode the host owns the base routes (health, models), the five `/v1/videos` routes, request parsing, authentication, the concurrency gate, and the error envelope. These are defined in [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§5.8. A bundle must not register any `/v1/videos*` route; it implements only the five `ServeEngine` video methods.
>
> **You will generate code.** Any script-mode bundle, Gradio demo, or self-hosted HTTP layer you were given is a reference for model maths only. Discard it and generate only the engine-mode files described here.
>
> **Scope.** Text-to-video and image-to-video models served through the standard OpenAI video job API. Mask-guided video editing (object/subtitle removal) is a different contract with custom routes: see [bundle_video_erase_standard.md](bundle_video_erase_standard.md).

One bundle serves one video model through one execution implementation. §10 contains reference implementations; §11 is the authoritative checklist. If any text conflicts with §11, §11 wins.

---

## 0. What you are building

| Host-owned | Bundle-owned |
|---|---|
| flashserver gateway: model selection, auto-pull, resident start/stop, leases, placement | Model loading and generation |
| `POST /v1/videos` JSON + multipart parsing into `VideoRequest` | `ServeEngine.create_video()` — validate, render, persist |
| `GET /v1/videos`, `GET/DELETE /v1/videos/{id}`, `GET /v1/videos/{id}/content` | `list_videos` / `get_video` / `delete_video` / `download_video` |
| `limit` validation and list slicing, `object` defaults, `video/mp4` response | Job store on disk, MP4 encoding |
| Inference queue beyond the `serve.concurrency` slots (`429 queue_full` only when full), error envelope | Request extension validation (`400` / `413`) |

So a video bundle is: **manifest + `serve.py` (`ServeEngine`) + `job_store.py` + `video_encode.py` + `engine.py` (model maths)**.

---

## 1. Request path (read first)

```text
client ──► flashserver /v1/videos*            (go/internal/server: gateway.go, gateway_custom.go, server.go)
             │ selects model, requires capability "openai.videos", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_videos.py)
             │ parses request, applies gate to create only
             ▼
           ServeEngine video methods           (this bundle)
```

| Public route | Gateway model selector | Host → engine | Gated |
|---|---|---|---|
| `POST /v1/videos` | body `model` (JSON field or multipart part) | `create_video(VideoRequest)` | yes |
| `GET /v1/videos` | `?model=` | `list_videos()` | no |
| `GET /v1/videos/{id}` | `?model=` | `get_video(id)` | no |
| `DELETE /v1/videos/{id}` | `?model=` | `delete_video(id)` | no |
| `GET /v1/videos/{id}/content` | `?model=` | `download_video(id)` | no |

Facts the bundle must design around:

1. **`POST /v1/videos` is a gateway multipart route that also accepts JSON** (`gatewayMultipartHandler`). Body limits: JSON 32 MiB, multipart 256 MiB by default.
2. **The four query routes are registered directly in flashserver** (`server.go`) and select the model with `?model=<model>`; the gateway strips `model` before forwarding. Without it the gateway returns `400 model_required`. A body `model` and a query `model` that differ return `400 model_conflict`.
3. **`/v1/videos/*` is reserved.** Only `{id}` and `{id}/content` exist; any other subpath is a host `404`/`405` and never reaches the bundle. Therefore a video id MUST be a single URL-safe path segment (no `/`).
4. **Every query route also needs the resident.** The gateway leases the model for metadata calls too; if the model was idle-stopped, `GET /v1/videos/{id}` cold-starts it. Job state MUST survive a process restart (§4).
5. **A resident with no active lease may be idle-stopped or evicted** by the scheduler. Work that continues after `create_video` returns is unprotected. Rendering MUST therefore happen inside `create_video` (§3).
6. The gateway rewrites a top-level string `model` in JSON responses to the requested model id. Job objects should carry `model`; list items are not rewritten.

---

## 2. Hard prohibitions (self-check before finishing)

| # | Prohibited | Check |
|---|---|---|
| 1 | Bundle owns HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | Bundle declares routes or `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | Background rendering after `create_video` returns | no `threading.Thread`, `asyncio.create_task`, executors, or queues for rendering |
| 4 | In-memory-only job state | jobs live under the job store root (§4) |
| 5 | Reads host-internal env | no `FLASHCLI_RUNTIME_ID`, `FLASHCLI_IN_BUNDLE_VENV`, `FLASHCLI_CHECKPOINT`, or host paths |
| 6 | Selects devices | no `CUDA_VISIBLE_DEVICES` writes or hardcoded GPU ids; use `cuda` / current device |
| 7 | Loads native libraries itself | no `ctypes` / `dlopen` |
| 8 | Ships weights or sample media | none in the tree |
| 9 | Legacy manifest shape | no `variants` / `backends` / `entries` / top-level `runtime` / `format_version: 3` |
| 10 | Platform packages in `pip` | no `flashcli-bundle`, `fastapi`, `uvicorn`, `python-multipart` (installed by `flashcli-bundle[infer]`) |
| 11 | Mutable weights revision | full 40-hex commit SHA only |
| 12 | Fetches remote media | `input_reference` URLs/paths are rejected, never downloaded (§5.3) |

---

## 3. Execution model: synchronous render, persistent job

`create_video` is the only gated call. It MUST:

1. validate the request completely and raise `HTTPException(400|413)` **before** creating a job;
2. create the job (`status: "in_progress"`) and persist it;
3. render and encode **in the same call**, updating `progress` on disk;
4. persist the terminal state (`completed` or `failed`) and return the job.

Consequences (all intended):

- The gateway lease and the inference slot are held for the whole render, so the scheduler cannot idle-stop or evict the model mid-render and VRAM accounting stays correct.
- `status: "queued"` is never returned by a conforming bundle; requests wait in the host FIFO inference queue (bounded by `FLASHCLI_SERVE_QUEUE_MAX`, default 16; a full queue returns `429 queue_full` with `Retry-After: 5`).
- A client that disconnects or times out does not cancel the render; the finished job is discoverable through `GET /v1/videos`.
- `GET /v1/videos/{id}` during a render (another connection) returns the persisted `in_progress` job with current `progress`.

Generation failure after the job exists is **not** an HTTP error: persist `status: "failed"` with `error: {"code": "generation_failed", "message": ...}` and return the job (HTTP 200), matching OpenAI job semantics. Only validation errors are HTTP errors.

`serve.concurrency` stays `1` unless the engine is truly async and VRAM fits `N` renders (see [bundle_serve_protocols.md](bundle_serve_protocols.md) §4).

---

## 4. Job store

Layout under `output_root` (serve option, default `<tmp>/<bundle-name>_videos`). `output_root` is persistent job/output storage and must be kept separate from bundle-derived caches (see [bundle_publish_standard.md](bundle_publish_standard.md) §3.4.3):

```text
<output_root>/<video_id>/job.json     # the job object, atomically replaced (write .tmp + os.replace)
<output_root>/<video_id>/video.mp4    # present only when status == "completed"
```

Rules:

- `video_id` = `"video_" + uuid4().hex` — unique, URL-safe, one path segment. Reject ids that do not match `^video_[0-9a-f]{32}$` as unknown (`KeyError`), which also prevents path traversal.
- On `load()`, any job still `in_progress` belongs to a dead process: mark it `failed` with `error.code = "interrupted"`.
- Retention: delete terminal jobs older than `output_retention_sec` (default `86400`; `0` = keep) and keep at most `max_jobs` (default `100`) terminal jobs, oldest first. Prune before creating a job.
- `expires_at` = `completed_at + output_retention_sec` (or `null` when retention is `0`).
- All mutations hold one process-wide `threading.Lock` (metadata routes run on the server loop while the render runs on the inference loop).

---

## 5. Request contract (`create_video`)

```python
from flashcli_bundle.protocol import VideoRequest
# VideoRequest(prompt: str, model: str = "", seconds: int | None = None,
#              size: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

How the host fills it:

| Field | JSON body | multipart |
|---|---|---|
| `prompt` | `body["prompt"]` as `str` (missing → `""`) | form `prompt` |
| `model` | `body["model"]` | form `model` |
| `seconds` | `int(body["seconds"])`; non-integer → host `400` | same |
| `size` | `str(body["size"])` | same |
| `input_reference` | **always `None`**; a JSON `input_reference` arrives in `extras` | uploaded file part → `bytes` |
| `extras` | every other non-null key, original JSON types | every other **non-file** part, as `str` |

### 5.1 Standard fields

| Field | Rule |
|---|---|
| `prompt` | Required, non-empty after strip, ≤ `MAX_PROMPT_CHARS` (default 4000) → else `400` |
| `model` | Opaque. Never validate against `model_id`; echo it in the job (`request.model or model_id`) (see `bundle_publish_standard.md` §4.3.1) |
| `seconds` | `None` → model default. Must be in the model's `SUPPORTED_SECONDS` → else `400` listing allowed values |
| `size` | `None` → model default. Format `<width>x<height>`, must be in `SUPPORTED_SIZES` → else `400` listing allowed values |

### 5.2 Standard extensions (`extras`)

All video bundles use these names; a model that does not support one rejects it with `400`.

| Key | Type | Meaning |
|---|---|---|
| `negative_prompt` | string | Negative conditioning; ≤ 4000 chars |
| `seed` | int | Deterministic seed; default model constant |
| `num_inference_steps` | int | Within the model's allowed range |
| `guidance_scale` | float | Within the model's allowed range |
| `fps` | int | Only if the model supports it; else output uses `FPS` |

Rules: coerce `str` → `int`/`float` (multipart sends strings), out-of-range → `400`. **Unknown `extras` keys → `400 "unsupported parameter: <key>"`**; silently ignoring typos is forbidden. Model-specific extensions are allowed only if documented in the bundle `README.md` and added to the allowed set.

### 5.3 `input_reference` (image-to-video)

- A multipart file part arrives as bytes. A JSON value in `extras["input_reference"]` may be a `data:image/...;base64,` URL, bare base64, or `{"image_url": "<data URL>"}`.
- `http(s)://` URLs, `file://`, and local paths → `400` (no remote fetch, no filesystem access from requests).
- Decoded size > `MAX_REFERENCE_BYTES` (default 20 MiB) → `413`. Not a decodable image → `400`.
- The engine resizes/crops it to the target `size`.
- A text-to-video-only model rejects `input_reference` with `400`; an image-to-video-only model requires it.

### 5.4 Errors

| Situation | Raise | Client receives |
|---|---|---|
| Invalid/unsupported field | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| Oversized reference | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| Any other exception escaping `create_video` | — | `500` + `{"error": {…}}` with a fixed message (details go to the log) |
| Inference slot busy | (host) | Queued in the host FIFO queue; `429 queue_full`, `Retry-After: 5` when the queue is full |
| Unknown id in get/download/delete | `KeyError` | `404` + `{"error": {…, "type": "invalid_request_error"}}` |

Use a plain string `detail`; the host renders the single OpenAI error envelope. Do not invent a second envelope.

---

## 6. Job object and metadata methods

Job object (returned by `create_video`, `get_video`, and each `list_videos` item; compatible with the OpenAI `Video` shape):

```json
{
  "id": "video_0123456789abcdef0123456789abcdef",
  "object": "video",
  "model": "acme/my-video-model",
  "status": "completed",
  "progress": 100,
  "created_at": 1795079000,
  "completed_at": 1795079042,
  "expires_at": 1795165442,
  "prompt": "a red fox running through snow",
  "seconds": "4",
  "size": "832x480",
  "error": null
}
```

| Field | Rule |
|---|---|
| `status` | `in_progress` → `completed` \| `failed` (never `queued`, see §3) |
| `progress` | integer 0–100; `100` only when `completed` |
| `seconds` | **string** (OpenAI SDK type); the actual rendered duration |
| `size` | the actual `WxH` of `video.mp4` |
| `error` | `null`, or `{"code": "...", "message": "..."}` when `failed` |
| extra keys | allowed (for example `seed`, `fps`, `frames`, `timing`); never required by clients |

| Method | Contract |
|---|---|
| `list_videos() -> list[dict]` | Every non-expired job, **newest first**. The host validates `limit` (1–100, default 20), slices, and sets `has_more`. No cursor pagination |
| `get_video(id) -> dict` | Persisted job; `KeyError` when unknown or expired |
| `download_video(id) -> bytes` | MP4 bytes of a `completed` job; `KeyError` when unknown, expired, not completed, or failed (host has no other 4xx path here; a non-`KeyError` becomes `500`). The host ignores `?variant=` and always returns `video/mp4` |
| `delete_video(id) -> bool` | Removes the job directory and returns `True`; `KeyError` when unknown; returns `False` (no deletion) when the job is `in_progress` |

Metadata methods must not touch the GPU or the model and must not raise anything except `KeyError`.

---

## 7. Output encoding (`video_encode.py`)

- Container MP4, codec H.264 (`libx264`), `-pix_fmt yuv420p`, `-movflags +faststart`, CRF 18 unless the model requires otherwise.
- Odd width/height padded to even (`pad=ceil(iw/2)*2:ceil(ih/2)*2`).
- Frame rate = model `FPS` (or validated `fps`). Frame count = `round(seconds * fps)`; the engine trims/pads model output to that count.
- Use the ffmpeg from the `imageio-ffmpeg` pip package (bundled binary), not system ffmpeg, so `system.requires` stays empty.
- Encode to `video.mp4.part`, then `os.replace` to `video.mp4`. Never return a partial file.
- Audio: none unless the model generates audio (then AAC, documented in the README).

---

## 8. `engine.py` contract (the only model-specific file)

```python
SUPPORTED_SIZES: list[str]        # e.g. ["832x480", "480x832"]; first = default
SUPPORTED_SECONDS: list[int]      # e.g. [4, 8]; first = default
FPS: int                          # e.g. 16
DEFAULTS: dict                    # seed / num_inference_steps / guidance_scale
RANGES: dict                      # key -> (min, max) for numeric extensions
SUPPORTS_TEXT: bool               # text-to-video
SUPPORTS_IMAGE: bool              # image-to-video (input_reference)

def load(checkpoint: Path, **options) -> None: ...   # idempotent, called once by the host
def generate(*, prompt: str, negative_prompt: str | None, width: int, height: int,
             num_frames: int, fps: int, seed: int, num_inference_steps: int,
             guidance_scale: float, reference: "PIL.Image.Image | None",
             progress: Callable[[float], None]) -> "np.ndarray": ...
    # returns uint8 RGB frames, shape (num_frames, height, width, 3)
```

- Model frame-count constraints (for example `4k+1`) are handled inside `generate()`; it always returns exactly `num_frames` frames.
- `progress(f)` with `f` in `[0, 1]`, called at most once per denoising step.
- No HTTP, encoding, job, or file logic here; plain exceptions on failure.
- Device: default CUDA device only. Placement belongs to flashserver.

---

## 9. Manifest requirements (video-specific)

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "<model>_video",
  "description": "<Model> text-to-video (FlashRT)",
  "defaults": {
    "entry": {
      "serve": {
        "kind": "python",
        "module": "serve",
        "attr": "ServeEngine",
        "mode": "engine",
        "capabilities": ["openai.videos"],
        "concurrency": 1
      }
    },
    "python_abi": "312",
    "python_dependencies": {
      "torch": { "package": "torch", "index": "auto" },
      "pip": ["numpy", "pillow", "imageio-ffmpeg", "<model-package>"]
    },
    "resources": { "min_vram_mib": 20480 },
    "serve_options": [
      { "name": "output_root", "type": "string", "default": "", "help": "Job store directory (empty = <tmp>/<name>_videos).", "phase": "load" },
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

1. `capabilities` is exactly `["openai.videos"]`. Never add chat capabilities (they would require `chat`/`chat_stream`).
2. `concurrency: 1` for a synchronous engine; the host owns the gate, do not add locks around generation.
3. `resources.min_vram_mib` = measured peak at the **largest** supported size and duration plus a small margin. Never declare devices.
4. Model-tuning values (sizes, seconds, fps, steps) are `engine.py` constants, not `serve_options`. `serve_options` hold only operator settings; the engine reads each with the same default as the manifest.
5. FlashHub tag: `video-model`. `build.sources[]` is written by `pack`, never by hand.
6. Every other rule: [bundle_publish_standard.md](bundle_publish_standard.md) §3.

Output tree:

```text
<bundle>/
├── flashcli-bundle.json
├── serve.py            # ServeEngine: validation + job orchestration (§10.1)
├── job_store.py        # persistent job store (§10.2)
├── video_encode.py     # MP4 encoding (§10.3)
├── engine.py           # model adapter (§10.4)
├── README.md           # user-facing: sizes, seconds, extensions, VRAM
├── flash_rt/           # optional, Python only
└── runtime/<env-key>/  # native .so
```

---

## 10. Reference implementations

### 10.1 `serve.py`

```python
"""ServeEngine for <model>. The host owns HTTP and /v1/videos routing."""
from __future__ import annotations

import base64
import binascii
import io
import logging
import tempfile
import time
from pathlib import Path
from typing import Any

from fastapi import HTTPException
from flashcli_bundle.protocol import VideoRequest

import engine
import job_store
import video_encode

log = logging.getLogger(__name__)

MAX_PROMPT_CHARS = 4000
MAX_REFERENCE_BYTES = 20 * 1024 * 1024
ALLOWED_EXTRAS = {"negative_prompt", "seed", "num_inference_steps", "guidance_scale", "input_reference"}


class ServeEngine:
    model_id = "<model>_video"

    def __init__(self) -> None:
        self.store: job_store.JobStore | None = None

    # -- lifecycle -------------------------------------------------------
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        root = str(options.get("output_root") or "") or str(Path(tempfile.gettempdir()) / "<model>_videos")
        self.store = job_store.JobStore(
            Path(root),
            retention_sec=int(options.get("output_retention_sec", 86400)),
            max_jobs=int(options.get("max_jobs", 100)),
        )
        engine.load(checkpoint)

    def warmup(self, spec: str | None = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- gated: create = validate + render + persist ---------------------
    def create_video(self, request: VideoRequest) -> dict:
        params = self._validate(request)  # raises 400/413 before any job exists
        job = self.store.create({
            "model": request.model or self.model_id,
            "prompt": params["prompt"],
            "seconds": str(params["seconds"]),
            "size": f"{params['width']}x{params['height']}",
            "seed": params["seed"],
        })
        vid = job["id"]
        t0 = time.time()
        try:
            frames = engine.generate(
                prompt=params["prompt"], negative_prompt=params["negative_prompt"],
                width=params["width"], height=params["height"],
                num_frames=params["seconds"] * engine.FPS, fps=engine.FPS,
                seed=params["seed"], num_inference_steps=params["num_inference_steps"],
                guidance_scale=params["guidance_scale"], reference=params["reference"],
                progress=lambda f: self.store.update(vid, progress=min(99, int(f * 100))),
            )
            part = self.store.part_path(vid)
            video_encode.encode_mp4(frames, engine.FPS, part)
            return self.store.complete(vid, part, timing={"e2e_ms": round((time.time() - t0) * 1000, 1)})
        except Exception as exc:  # generation failure is a failed job, not an HTTP error
            log.exception("video %s failed", vid)
            return self.store.fail(vid, "generation_failed", str(exc))

    # -- metadata (not gated, no GPU) ------------------------------------
    def list_videos(self) -> list[dict]:
        return self.store.list()

    def get_video(self, video_id: str) -> dict:
        return self.store.get(video_id)

    def download_video(self, video_id: str) -> bytes:
        return self.store.content(video_id)

    def delete_video(self, video_id: str) -> bool:
        return self.store.delete(video_id)

    # -- validation ------------------------------------------------------
    def _validate(self, req: VideoRequest) -> dict:
        extras = dict(req.extras or {})
        unknown = sorted(set(extras) - ALLOWED_EXTRAS)
        if unknown:
            raise HTTPException(400, f"unsupported parameter: {unknown[0]}")

        prompt = (req.prompt or "").strip()
        if not prompt and engine.SUPPORTS_TEXT:
            raise HTTPException(400, "prompt is required")
        if len(prompt) > MAX_PROMPT_CHARS:
            raise HTTPException(400, f"prompt exceeds {MAX_PROMPT_CHARS} characters")

        size = req.size or engine.SUPPORTED_SIZES[0]
        if size not in engine.SUPPORTED_SIZES:
            raise HTTPException(400, f"size must be one of: {', '.join(engine.SUPPORTED_SIZES)}")
        width, height = (int(v) for v in size.split("x"))

        seconds = req.seconds if req.seconds is not None else engine.SUPPORTED_SECONDS[0]
        if seconds not in engine.SUPPORTED_SECONDS:
            allowed = ", ".join(str(s) for s in engine.SUPPORTED_SECONDS)
            raise HTTPException(400, f"seconds must be one of: {allowed}")

        negative = extras.get("negative_prompt")
        if negative is not None:
            negative = str(negative)
            if len(negative) > MAX_PROMPT_CHARS:
                raise HTTPException(400, f"negative_prompt exceeds {MAX_PROMPT_CHARS} characters")

        reference = self._reference(req.input_reference, extras.get("input_reference"))
        if reference is not None and not engine.SUPPORTS_IMAGE:
            raise HTTPException(400, "this model does not support input_reference")
        if reference is None and not engine.SUPPORTS_TEXT:
            raise HTTPException(400, "input_reference is required")

        return {
            "prompt": prompt, "negative_prompt": negative,
            "width": width, "height": height, "seconds": seconds,
            "seed": _number(extras, "seed", int, engine.DEFAULTS["seed"], (0, 2**32 - 1)),
            "num_inference_steps": _number(extras, "num_inference_steps", int,
                                           engine.DEFAULTS["num_inference_steps"],
                                           engine.RANGES["num_inference_steps"]),
            "guidance_scale": _number(extras, "guidance_scale", float,
                                      engine.DEFAULTS["guidance_scale"],
                                      engine.RANGES["guidance_scale"]),
            "reference": reference,
        }

    @staticmethod
    def _reference(upload: bytes | None, value: Any):
        data = upload
        if data is None and value is not None:
            if isinstance(value, dict):
                value = value.get("image_url")
                if isinstance(value, dict):
                    value = value.get("url")
            if not isinstance(value, str) or not value.strip():
                raise HTTPException(400, "input_reference must be a data URL or base64 string")
            value = value.strip()
            if value.startswith("data:"):
                value = value.partition(",")[2]
            elif "://" in value or value.startswith(("/", "~", ".")):
                raise HTTPException(400, "input_reference URLs and paths are not accepted; send the image")
            try:
                data = base64.b64decode(value, validate=True)
            except (binascii.Error, ValueError):
                raise HTTPException(400, "input_reference is not valid base64") from None
        if data is None:
            return None
        if len(data) > MAX_REFERENCE_BYTES:
            raise HTTPException(413, f"input_reference exceeds {MAX_REFERENCE_BYTES // (1024 * 1024)} MiB")
        try:
            from PIL import Image
            img = Image.open(io.BytesIO(data))
            img.load()
            return img.convert("RGB")
        except Exception:
            raise HTTPException(400, "input_reference is not a decodable image") from None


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

```python
"""Persistent video job store: <root>/<id>/job.json + video.mp4."""
from __future__ import annotations

import json
import os
import re
import shutil
import threading
import time
import uuid
from pathlib import Path

_ID = re.compile(r"^video_[0-9a-f]{32}$")
_TERMINAL = {"completed", "failed"}


class JobStore:
    def __init__(self, root: Path, *, retention_sec: int, max_jobs: int) -> None:
        self.root = root
        self.retention = max(0, retention_sec)
        self.max_jobs = max(1, max_jobs)
        self.lock = threading.Lock()
        root.mkdir(parents=True, exist_ok=True)
        with self.lock:  # jobs left running by a dead process
            for job in self._all():
                if job.get("status") not in _TERMINAL:
                    self._fail_locked(job, "interrupted", "the server stopped during generation")

    # -- paths / io ------------------------------------------------------
    def _dir(self, vid: str) -> Path:
        if not _ID.match(vid or ""):
            raise KeyError(vid)
        return self.root / vid

    def part_path(self, vid: str) -> Path:
        return self._dir(vid) / "video.mp4.part"

    def _write(self, job: dict) -> dict:
        d = self._dir(job["id"])
        tmp = d / "job.json.tmp"
        tmp.write_text(json.dumps(job, ensure_ascii=False), encoding="utf-8")
        os.replace(tmp, d / "job.json")
        return dict(job)

    def _read(self, vid: str) -> dict:
        try:
            return json.loads((self._dir(vid) / "job.json").read_text(encoding="utf-8"))
        except (OSError, ValueError):
            raise KeyError(vid) from None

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
            vid = "video_" + uuid.uuid4().hex
            self._dir(vid).mkdir()
            job = {"id": vid, "object": "video", "status": "in_progress", "progress": 0,
                   "created_at": int(time.time()), "completed_at": None,
                   "expires_at": None, "error": None, **fields}
            return self._write(job)

    def update(self, vid: str, **fields) -> None:
        with self.lock:
            job = self._read(vid)
            job.update(fields)
            self._write(job)

    def complete(self, vid: str, part: Path, **fields) -> dict:
        with self.lock:
            os.replace(part, self._dir(vid) / "video.mp4")
            job = self._read(vid)
            now = int(time.time())
            job.update(fields, status="completed", progress=100, completed_at=now,
                       expires_at=now + self.retention if self.retention else None)
            return self._write(job)

    def fail(self, vid: str, code: str, message: str) -> dict:
        with self.lock:
            return self._fail_locked(self._read(vid), code, message)

    def _fail_locked(self, job: dict, code: str, message: str) -> dict:
        now = int(time.time())
        job.update(status="failed", error={"code": code, "message": message[:2000]},
                   completed_at=now, expires_at=now + self.retention if self.retention else None)
        for name in ("video.mp4.part", "video.mp4"):
            (self._dir(job["id"]) / name).unlink(missing_ok=True)
        return self._write(job)

    def delete(self, vid: str) -> bool:
        with self.lock:
            job = self._read(vid)
            if job.get("status") not in _TERMINAL:
                return False
            shutil.rmtree(self._dir(vid), ignore_errors=True)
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
    def get(self, vid: str) -> dict:
        with self.lock:
            job = self._read(vid)
        if self._expired(job):
            raise KeyError(vid)
        return job

    def list(self) -> list[dict]:
        with self.lock:
            jobs = [j for j in self._all() if not self._expired(j)]
        return sorted(jobs, key=lambda j: j.get("created_at", 0), reverse=True)

    def content(self, vid: str) -> bytes:
        job = self.get(vid)
        if job.get("status") != "completed":
            raise KeyError(vid)
        try:
            return (self._dir(vid) / "video.mp4").read_bytes()
        except OSError:
            raise KeyError(vid) from None
```

### 10.3 `video_encode.py`

```python
"""Encode uint8 RGB frames (T, H, W, 3) to H.264 MP4."""
from __future__ import annotations

import subprocess
from pathlib import Path

import imageio_ffmpeg
import numpy as np


def encode_mp4(frames: np.ndarray, fps: int, out: Path, crf: int = 18) -> None:
    frames = np.ascontiguousarray(frames, dtype=np.uint8)
    if frames.ndim != 4 or frames.shape[-1] != 3 or frames.shape[0] == 0:
        raise ValueError(f"expected (T, H, W, 3) uint8 frames, got {frames.shape}")
    t, h, w, _ = frames.shape
    cmd = [
        imageio_ffmpeg.get_ffmpeg_exe(), "-hide_banner", "-loglevel", "error", "-y",
        "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{w}x{h}", "-r", str(fps), "-i", "pipe:0",
        "-vf", "pad=ceil(iw/2)*2:ceil(ih/2)*2",
        "-c:v", "libx264", "-crf", str(crf), "-pix_fmt", "yuv420p",
        "-movflags", "+faststart", "-f", "mp4", str(out),
    ]
    proc = subprocess.run(cmd, input=frames.tobytes(), stderr=subprocess.PIPE, check=False)
    if proc.returncode != 0:
        out.unlink(missing_ok=True)
        raise RuntimeError("ffmpeg failed: " + proc.stderr.decode(errors="replace")[:400])
```

### 10.4 `engine.py` (fill the TODOs)

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path
from typing import Callable

import numpy as np

SUPPORTED_SIZES = ["832x480", "480x832"]
SUPPORTED_SECONDS = [4, 8]
FPS = 16
DEFAULTS = {"seed": 42, "num_inference_steps": 30, "guidance_scale": 5.0}
RANGES = {"num_inference_steps": (1, 100), "guidance_scale": (0.0, 20.0)}
SUPPORTS_TEXT = True
SUPPORTS_IMAGE = False

_pipe = None


def load(checkpoint: Path, **options) -> None:
    global _pipe
    if _pipe is not None:
        return
    # TODO(1): build the pipeline on the default CUDA device and inject FlashRT kernels.
    raise NotImplementedError


def generate(*, prompt, negative_prompt, width, height, num_frames, fps, seed,
             num_inference_steps, guidance_scale, reference,
             progress: Callable[[float], None]) -> np.ndarray:
    if _pipe is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): round num_frames to the model constraint (e.g. 4k+1), run denoising,
    #          call progress(step / num_inference_steps) once per step.
    # TODO(3): decode, then return exactly num_frames uint8 RGB frames (T, H, W, 3).
    raise NotImplementedError
```

---

## 11. Acceptance checklist (authoritative)

Manifest and tree:

- [ ] Tree = §9; no tests/docs/caches/weights/sample media/build scripts
- [ ] `format_version: 4`, `protocol_version: 1`; no `variants`/`backends`/`entries`/top-level `runtime`
- [ ] `entry.serve`: `kind: python`, `mode: engine`, `module: serve`, `attr: ServeEngine`
- [ ] `capabilities` = `["openai.videos"]`; `concurrency: 1` (unless async + VRAM for N)
- [ ] `pip` has `imageio-ffmpeg`, `pillow`, `numpy`, model package; excludes `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` measured at the largest size × duration
- [ ] `weights.revision` (and `extra_weights.*.revision`) = 40-hex SHA
- [ ] `serve_options` = `output_root` / `output_retention_sec` / `max_jobs` only

Engine:

- [ ] `ServeEngine` implements `model_id`, `load`, `warmup`, `create_video`, `list_videos`, `get_video`, `download_video`, `delete_video`
- [ ] Render happens inside `create_video`; no background threads/tasks/queues
- [ ] Jobs persist under `output_root`; `in_progress` jobs are marked `failed`/`interrupted` on `load()`
- [ ] Ids are `video_<32 hex>`; malformed ids are `KeyError`
- [ ] Validation errors raise `HTTPException(400|413)` before a job exists; unknown extras → `400`
- [ ] Generation failure returns a persisted `failed` job with `error.code = "generation_failed"`
- [ ] `seconds` in the job is a string; `size` is the real output size
- [ ] `list_videos` newest first; `download_video` only for `completed`; `delete_video` refuses `in_progress`
- [ ] No `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` passes

Smoke through flashserver (`M` = the model id, base `http://127.0.0.1:<port>`):

```bash
curl -s -X POST $BASE/v1/videos -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"a red fox running through snow","seconds":4,"size":"832x480"}'
# -> 200, status "completed", progress 100, id video_<hex>
curl -s -X POST $BASE/v1/videos -F model=$M -F prompt='a cat' -F seed=7          # multipart -> 200
curl -s "$BASE/v1/videos?model=$M&limit=5"                                       # newest first, has_more
curl -s "$BASE/v1/videos/$ID?model=$M"                                           # same job
curl -s "$BASE/v1/videos/$ID/content?model=$M" -o out.mp4 && ffprobe out.mp4     # h264, yuv420p, fps, frames
curl -s -X DELETE "$BASE/v1/videos/$ID?model=$M"                                 # {"deleted": true}
curl -s "$BASE/v1/videos/$ID?model=$M"                                           # 404
```

- [ ] Errors: bad `size`/`seconds` → 400; `"steps": 5` (unknown extra) → 400; `input_reference: "https://…"` → 400; 21 MiB reference → 413
- [ ] Restart flashserver (or wait for idle stop), then `GET /v1/videos/$ID?model=$M` still returns the completed job and content
- [ ] OpenAI Python SDK: `client.videos.create(...)`, `client.videos.retrieve(id, extra_query={"model": M})`, `client.videos.download_content(id, extra_query={"model": M})` work against the gateway

---

## Related

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, weights, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — `ServeEngine`, capabilities, `/v1/videos` host routes (§5.8)
- [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) — gateway model selection, leases, idle stop
- [bundle_video_erase_standard.md](bundle_video_erase_standard.md) — mask-guided video editing (custom routes)
