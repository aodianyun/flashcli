# Image generation bundle standard (OpenAI-compatible `/v1/images/*`, format_version 4, engine mode)

<p align="right"><strong>English</strong> · <a href="bundle_image_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** The generic manifest, layout, entry, runtime, weights, and publishing rules remain authoritative in [bundle_publish_standard.md](bundle_publish_standard.md) (zh: [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)). This page adds only image-generation requirements.
>
> **Host-owned serving behavior.** In engine mode the host owns the base routes (health, models), the three `/v1/images/*` routes, request parsing, authentication, the concurrency gate, response shaping, and the error envelope. These are defined in [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§5.7. A bundle must not register any `/v1/images*` route; it implements only `ServeEngine.generate_images`.
>
> **You will generate code.** Any script-mode bundle, Gradio/ComfyUI workflow, or self-hosted HTTP layer you were given is a reference for model maths only. Discard it and generate only the engine-mode files described here.
>
> **Scope.** Text-to-image, image-to-image / inpainting, and image-variation models served through the standard OpenAI Images API (`generations`, `edits`, `variations`). Video generation is a different contract: see [bundle_video_standard.md](bundle_video_standard.md).

One bundle serves one image model through one execution implementation. §9 contains reference implementations; §10 is the authoritative checklist. If any text conflicts with §10, §10 wins.

---

## 0. What you are building

| Host-owned | Bundle-owned |
|---|---|
| flashserver gateway: model selection, auto-pull, resident start/stop, leases, placement | Model loading and generation |
| `POST /v1/images/generations` JSON and `POST /v1/images/{edits,variations}` multipart parsing into `ImageGenerationRequest` | `ServeEngine.generate_images()` — validate, generate `n` images, encode |
| Response shape `{created, data:[{url\|b64_json, revised_prompt?}], usage}`, `data:` URL building | Encoded image bytes + media type in `ImageGenerationResult` |
| Capability gating per route (`400 unsupported_capability`) | Request field and extension validation (`400` / `413`) |
| Inference queue beyond the `serve.concurrency` slots (`429 queue_full` only when full), error envelope | — |

So an image bundle is: **manifest + `serve.py` (`ServeEngine`) + `image_encode.py` + `engine.py` (model maths)**. There is no job store and no persistent request state; generated images are returned inline.

---

## 1. Request path (read first)

```text
client ──► flashserver /v1/images/*           (go/internal/server: gateway.go)
             │ selects model, requires capability "openai.images.<route>", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_images.py)
             │ parses request, applies the inference gate
             ▼
           ServeEngine.generate_images         (this bundle)
```

| Public route | Body | Capability | Host → engine | Gated |
|---|---|---|---|---|
| `POST /v1/images/generations` | JSON | `openai.images.generations` | `generate_images(mode="generate")` | yes |
| `POST /v1/images/edits` | multipart | `openai.images.edits` | `generate_images(mode="edit")` | yes |
| `POST /v1/images/variations` | multipart | `openai.images.variations` | `generate_images(mode="variation")` | yes |

Facts the bundle must design around:

1. **`generations` is a gateway JSON route** (body limit 32 MiB). **`edits` and `variations` are gateway multipart routes** (default limit 256 MiB, `Server.MaxUploadBytes`). A JSON body sent to `edits`/`variations` is forwarded, but the host form parser finds no `image` part and returns `400 image is required`; treat them as multipart-only.
2. **The model is selected by body `model`** (JSON field or multipart part). Without it the gateway returns `400 model_required`.
3. **Each route is capability-gated in the gateway.** A route whose capability the manifest does not declare returns `400 unsupported_capability` without reaching the bundle. Declare exactly the modes the model supports (§8).
4. **Generation is synchronous.** The gateway lease and one inference slot are held for the whole call, including all `n` images. There are no follow-up routes, so nothing may continue after `generate_images` returns.
5. The response has no top-level `model`, so the gateway's `model` rewrite does not apply. Responses larger than 32 MiB are streamed through unchanged (never truncated), but bound the response size with `MAX_N` and the size list anyway.
6. **`/v1/images/*` other subpaths are not reserved:** the gateway would forward them as bundle custom routes. Image bundles must still not register any `/v1/images*` path; a non-standard image operation belongs to a separate category standard.

---

## 2. Hard prohibitions (self-check before finishing)

| # | Prohibited | Check |
|---|---|---|
| 1 | Bundle owns HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | Bundle declares routes or `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | Background work after `generate_images` returns | no `threading.Thread`, `asyncio.create_task`, executors, or queues |
| 4 | Writes outputs to disk or returns file/HTTP URLs | `ImageGenerationResult.images` holds encoded `bytes` only; the host builds `data:` URLs |
| 5 | Reads host-internal env | no `FLASHCLI_RUNTIME_ID`, `FLASHCLI_IN_BUNDLE_VENV`, `FLASHCLI_CHECKPOINT`, or host paths |
| 6 | Selects devices | no `CUDA_VISIBLE_DEVICES` writes or hardcoded GPU ids; use `cuda` / current device |
| 7 | Loads native libraries itself | no `ctypes` / `dlopen` |
| 8 | Ships weights or sample media | none in the tree |
| 9 | Legacy manifest shape | no `variants` / `backends` / `entries` / top-level `runtime` / `format_version: 3` |
| 10 | Platform packages in `pip` | no `flashcli-bundle`, `fastapi`, `uvicorn`, `python-multipart` (installed by `flashcli-bundle[infer]`) |
| 11 | Mutable weights revision | full 40-hex commit SHA only |
| 12 | Fetches remote media | image URLs/paths in `extras` are rejected as unknown parameters, never downloaded (§4.2) |
| 13 | Silently ignores a field | unsupported values of standard fields and unknown extras → `400` |

---

## 3. Execution model: synchronous and stateless

`generate_images` is the only engine call. It MUST:

1. validate the request completely and raise `HTTPException(400|413)` **before** touching the GPU;
2. generate the `n` images in the same call (sequentially by default, §7);
3. encode each image (§6) and return one `ImageGenerationResult`.

Consequences (all intended):

- The lease and the inference slot cover the whole request, so the scheduler cannot idle-stop or evict the model mid-generation and VRAM accounting stays correct.
- Concurrent requests beyond the `serve.concurrency` slots wait in the serve host's FIFO inference queue (bounded by `FLASHCLI_SERVE_QUEUE_MAX`, default 16; only a full queue returns `429 queue_full` with `Retry-After: 5`). Do not add locks around generation.
- A client that disconnects does not cancel generation; the result is discarded. There is no way to fetch it later.
- Any exception escaping `generate_images` (including CUDA OOM) becomes `500 {"detail": "image generation failed: …"}`. There is no partial result: either all `n` images are returned or the request fails.

`serve.concurrency` stays `1` unless the engine is truly async and VRAM fits `N` concurrent requests at `MAX_N` × largest size (see [bundle_serve_protocols.md](bundle_serve_protocols.md) §4).

---

## 4. Request contract (`generate_images`)

```python
from flashcli_bundle.protocol import ImageGenerationRequest, ImageGenerationResult
# ImageGenerationRequest(prompt: str, model: str = "", mode: str = "generate",
#                        n: int = 1, size: str = "1024x1024", quality: str = "auto",
#                        style: str | None = None, response_format: str = "url",
#                        images: list[bytes] = [], mask: bytes | None = None,
#                        extras: dict = {})
```

How the host fills it:

| Field | `generations` (JSON) | `edits` / `variations` (multipart) |
|---|---|---|
| `prompt` | `body["prompt"]`; missing or empty → host `400` | form `prompt`; required for `edit` (host `400`), `""` when absent for `variation` |
| `model` | `str(body["model"])` | form `model` |
| `mode` | `"generate"` | `"edit"` / `"variation"` |
| `n` | `int(body["n"])`, default `1`; non-integer → host `400` | same |
| `size` | `str(body["size"])`, **default `"1024x1024"`** | same |
| `quality` | default `"auto"` | same |
| `style` | `body["style"]` as sent (any JSON type) or `None` | form `style` or `None` |
| `response_format` | default `"url"`; **not validated by the host** | same |
| `images` | `[]` | every `image` / `image[]` file part, in order; none → host `400` |
| `mask` | `None` | first `mask` file part, or `None` |
| `extras` | every other key with its original JSON type (**`null` values included**) | every other **non-file** part, as `str`; other file parts are dropped |

Because the host substitutes `"1024x1024"` for a missing `size`, the bundle cannot tell an omitted size from an explicit one. Every image bundle therefore MUST support `1024x1024` (§7).

### 4.1 Standard fields

| Field | Rule |
|---|---|
| `mode` | Must be in `engine.MODES` → else `400` (defensive; the gateway already gates undeclared routes) |
| `prompt` | `generate`/`edit`: required, non-empty after strip, ≤ `MAX_PROMPT_CHARS` (default 4000). `variation`: must be empty unless the model documents text-guided variations → else `400` |
| `model` | Opaque. Never validate against `model_id` (see `bundle_publish_standard.md` §4.3.1) |
| `n` | `1 ≤ n ≤ engine.MAX_N` → else `400` |
| `size` | `"auto"` → `SUPPORTED_SIZES[0]`. Otherwise `<width>x<height>` in `SUPPORTED_SIZES` → else `400` listing allowed values |
| `quality` | `auto` \| `low` \| `medium` \| `high`; DALL·E aliases `standard` = `medium`, `hd` = `high` → else `400`. Maps to a step preset (§7); an explicit `num_inference_steps` wins |
| `style` | `None` only; any value → `400` unless the model documents styles |
| `response_format` | `url` \| `b64_json` → else `400`. `url` is a `data:<media_type>;base64,…` URI built by the host |

### 4.2 Standard extensions (`extras`)

All image bundles use these names; a model that does not support one rejects it with `400`. `null` values are treated as absent.

| Key | Type | Meaning |
|---|---|---|
| `negative_prompt` | string | Negative conditioning; ≤ 4000 chars; `400` if `SUPPORTS_NEGATIVE_PROMPT` is false |
| `seed` | int | `0 ≤ seed < 2**32`. Image `i` uses `(seed + i) % 2**32`. Absent → a random seed per request |
| `num_inference_steps` | int | Within `RANGES["num_inference_steps"]`; overrides `quality` |
| `guidance_scale` | float | Within `RANGES["guidance_scale"]` |
| `strength` | float | `edit` only (img2img denoise strength), within `RANGES["strength"]`; other modes → `400` |
| `output_format` | string | `png` (default) \| `jpeg` \| `webp` (OpenAI `gpt-image` field) |
| `output_compression` | int | `0–100` encoder quality for `jpeg`/`webp` (default `100`); with `png` → `400` |
| `user` | string | OpenAI end-user tag; accepted and ignored |

Rules: coerce `str` → `int`/`float` (multipart sends strings), out-of-range → `400`. **Unknown `extras` keys → `400 "unsupported parameter: <key>"`** — this also rejects `stream`, `background`, `moderation`, `partial_images`, image URL fields, and typos. Model-specific extensions are allowed only if documented in the bundle `README.md` and added to the allowed set.

### 4.3 Input images and mask (`edit`, `variation`)

- Each `images[i]` and `mask` > `MAX_IMAGE_BYTES` (default 20 MiB) → `413`. Not a decodable image, or more than `MAX_INPUT_PIXELS` (default `4096*4096`) pixels → `400`.
- `len(images) > engine.MAX_INPUT_IMAGES` → `400`.
- Input images are converted to RGB. The engine resizes/crops them to the target `size`.
- `mask` follows OpenAI semantics: a PNG with an alpha channel, the same dimensions as `images[0]`; **fully transparent pixels (`alpha == 0`) are the area to repaint**. No alpha channel, wrong dimensions, `mode != "edit"`, or `SUPPORTS_MASK` false → `400`. `serve.py` converts it to an `L` mask where `255` = repaint.
- Images are only accepted as uploaded file parts. There is no remote fetch and no filesystem access from requests.

### 4.4 Errors

| Situation | Raise | Client receives |
|---|---|---|
| Invalid/unsupported field or extension | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| Oversized input image or mask | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| Any other exception escaping `generate_images` | — | `500` + `{"error": {…}}` with a fixed message (details go to the log) |
| Return value is not `ImageGenerationResult` | (host) | `500` |
| Inference slot busy | (host) | Queued in the host FIFO queue; `429 queue_full`, `Retry-After: 5` when the queue is full |
| Route capability not declared | (gateway) | `400 unsupported_capability` |
| Missing `model` | (gateway) | `400 model_required` |

Use a plain string `detail`; the host renders the single OpenAI error envelope. Do not invent a second envelope.

---

## 5. Result contract

```python
ImageGenerationResult(
    images=[b"<png bytes>", ...],     # exactly n items, encoded bytes, request order
    response_format=req.response_format,
    media_type="image/png",           # matches output_format
    revised_prompt=None,              # set only if the model rewrites the prompt
    usage={},
)
```

The host turns it into the OpenAI response:

```json
{
  "created": 1795079000,
  "data": [
    {"b64_json": "iVBORw0KGgo..."},
    {"b64_json": "iVBORw0KGgo..."}
  ],
  "usage": {}
}
```

| Field | Rule |
|---|---|
| `images` | `bytes` only, `len == n`, each image exactly the requested `WxH`. Never return `str` (the host would pass it through unchecked) |
| `media_type` | `image/png` \| `image/jpeg` \| `image/webp`, matching the encoded bytes; used for `url` data URIs |
| `response_format` | Echo the validated request value |
| `revised_prompt` | `None` unless the model really rewrites the prompt (for example a prompt-enhancer LLM); applies to every item |
| `usage` | `{}`. Do not invent OpenAI token counts |

---

## 6. Output encoding (`image_encode.py`)

- Pillow only (no system tools), so `system.requires` stays empty.
- `png` (default): lossless, keeps an alpha channel if the engine returns `RGBA`.
- `jpeg`: converted to RGB, `quality = clamp(output_compression, 1, 95)`.
- `webp`: `quality = output_compression` (`100` = best).
- Do not embed the prompt, seed, or other request data in image metadata.
- Encoding happens in memory; no request output is written to disk.

---

## 7. `engine.py` contract (the only model-specific file)

```python
MODES: set[str]                   # subset of {"generate", "edit", "variation"}; matches capabilities
SUPPORTED_SIZES: list[str]        # MUST include "1024x1024"; first = "auto" default
MAX_N: int                        # e.g. 4
MAX_INPUT_IMAGES: int             # e.g. 1; 0 when MODES == {"generate"}
SUPPORTS_MASK: bool               # inpainting with `mask`
SUPPORTS_NEGATIVE_PROMPT: bool
DEFAULTS: dict                    # num_inference_steps / guidance_scale / strength
RANGES: dict                      # key -> (min, max) for numeric extensions
QUALITY_STEPS: dict               # {"low": .., "medium": .., "high": ..} -> num_inference_steps

def load(checkpoint: Path, **options) -> None: ...   # idempotent, called once by the host
def generate(*, mode: str, prompt: str, negative_prompt: str | None,
             width: int, height: int, seed: int, num_inference_steps: int,
             guidance_scale: float, strength: float,
             images: "list[PIL.Image.Image]", mask: "PIL.Image.Image | None"
             ) -> "PIL.Image.Image": ...
    # one image, exactly width x height, mode "RGB" (or "RGBA" if the model produces alpha)
```

- `serve.py` calls `generate()` once per image with seed `seed + i`. This keeps peak VRAM independent of `n`. Batching inside the engine is allowed only if `min_vram_mib` is measured at `MAX_N` × largest size and the outputs equal the sequential ones for the same seeds.
- Model size constraints (for example multiples of 16) are reflected in `SUPPORTED_SIZES`, not fixed up silently.
- No HTTP, encoding, or file logic here; plain exceptions on failure.
- Device: default CUDA device only. Placement belongs to flashserver.

---

## 8. Manifest requirements (image-specific)

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "<model>_image",
  "description": "<Model> text-to-image (FlashRT)",
  "defaults": {
    "entry": {
      "serve": {
        "kind": "python",
        "module": "serve",
        "attr": "ServeEngine",
        "mode": "engine",
        "capabilities": ["openai.images.generations", "openai.images.edits"],
        "concurrency": 1
      }
    },
    "python_abi": "312",
    "python_dependencies": {
      "torch": { "package": "torch", "index": "auto" },
      "pip": ["numpy", "pillow", "<model-package>"]
    },
    "resources": { "min_vram_mib": 16384 },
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

1. `capabilities` contains only `openai.images.*` IDs, one per entry of `engine.MODES`: `generate` ↔ `openai.images.generations`, `edit` ↔ `openai.images.edits`, `variation` ↔ `openai.images.variations`. Never add chat capabilities (they would require `chat`/`chat_stream`).
2. `concurrency: 1` for a synchronous engine; the host owns the gate.
3. `resources.min_vram_mib` = measured peak at the **largest** supported size (and `MAX_INPUT_IMAGES` inputs for `edit`) plus a small margin. Never declare devices.
4. Model-tuning values (sizes, steps, guidance, `MAX_N`) are `engine.py` constants, not `serve_options`. An image bundle normally has no `serve_options`; add one only for a real operator setting, and have the engine read it with the same default as the manifest.
5. FlashHub tag: `image-model`. `build.sources[]` is written by `pack`, never by hand.
6. Every other rule: [bundle_publish_standard.md](bundle_publish_standard.md) §3.

Output tree:

```text
<bundle>/
├── flashcli-bundle.json
├── serve.py            # ServeEngine: validation + generation loop (§9.1)
├── image_encode.py     # PNG/JPEG/WebP encoding (§9.2)
├── engine.py           # model adapter (§9.3)
├── README.md           # user-facing: modes, sizes, extensions, mask format, VRAM
├── flash_rt/           # optional, Python only
└── runtime/<env-key>/  # native .so
```

---

## 9. Reference implementations

### 9.1 `serve.py`

```python
"""ServeEngine for <model>. The host owns HTTP and /v1/images routing."""
from __future__ import annotations

import io
import logging
import secrets
import time
from pathlib import Path
from typing import Any

from fastapi import HTTPException
from flashcli_bundle.protocol import ImageGenerationRequest, ImageGenerationResult

import engine
import image_encode

log = logging.getLogger(__name__)

MAX_PROMPT_CHARS = 4000
MAX_IMAGE_BYTES = 20 * 1024 * 1024
MAX_INPUT_PIXELS = 4096 * 4096
RESPONSE_FORMATS = {"url", "b64_json"}
QUALITY = {"auto": None, "low": "low", "medium": "medium", "standard": "medium",
           "high": "high", "hd": "high"}
ALLOWED_EXTRAS = {"negative_prompt", "seed", "num_inference_steps", "guidance_scale",
                  "strength", "output_format", "output_compression", "user"}


class ServeEngine:
    model_id = "<model>_image"

    # -- lifecycle -------------------------------------------------------
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        engine.load(checkpoint)

    def warmup(self, spec: str | None = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- gated: validate + generate n + encode ---------------------------
    def generate_images(self, request: ImageGenerationRequest) -> ImageGenerationResult:
        p = self._validate(request)  # raises 400/413 before any GPU work
        t0 = time.time()
        out: list[bytes] = []
        for i in range(p["n"]):
            image = engine.generate(
                mode=request.mode, prompt=p["prompt"], negative_prompt=p["negative_prompt"],
                width=p["width"], height=p["height"], seed=(p["seed"] + i) % 2**32,
                num_inference_steps=p["num_inference_steps"],
                guidance_scale=p["guidance_scale"], strength=p["strength"],
                images=p["images"], mask=p["mask"],
            )
            if image.size != (p["width"], p["height"]):
                raise RuntimeError(f"engine returned {image.size}, expected {p['width']}x{p['height']}")
            out.append(image_encode.encode(image, p["output_format"], p["output_compression"]))
        log.info("generated %d image(s) %dx%d seed=%d in %.1f ms", p["n"], p["width"],
                 p["height"], p["seed"], (time.time() - t0) * 1000)
        return ImageGenerationResult(
            images=out,
            response_format=p["response_format"],
            media_type=image_encode.MEDIA_TYPES[p["output_format"]],
            usage={},
        )

    # -- validation ------------------------------------------------------
    def _validate(self, req: ImageGenerationRequest) -> dict:
        mode = req.mode
        if mode not in engine.MODES:
            raise HTTPException(400, f"this model does not support image {mode}")
        extras = {k: v for k, v in (req.extras or {}).items() if v is not None}
        unknown = sorted(set(extras) - ALLOWED_EXTRAS)
        if unknown:
            raise HTTPException(400, f"unsupported parameter: {unknown[0]}")

        prompt = (req.prompt or "").strip()
        if mode == "variation":
            if prompt:
                raise HTTPException(400, "prompt is not accepted for variations")
        elif not prompt:
            raise HTTPException(400, "prompt is required")
        if len(prompt) > MAX_PROMPT_CHARS:
            raise HTTPException(400, f"prompt exceeds {MAX_PROMPT_CHARS} characters")

        if not 1 <= req.n <= engine.MAX_N:
            raise HTTPException(400, f"n must be between 1 and {engine.MAX_N}")
        size = engine.SUPPORTED_SIZES[0] if req.size == "auto" else req.size
        if size not in engine.SUPPORTED_SIZES:
            raise HTTPException(400, f"size must be one of: auto, {', '.join(engine.SUPPORTED_SIZES)}")
        width, height = (int(v) for v in size.split("x"))

        quality = req.quality or "auto"
        if quality not in QUALITY:
            raise HTTPException(400, f"quality must be one of: {', '.join(QUALITY)}")
        if req.style is not None:
            raise HTTPException(400, "style is not supported by this model")
        if req.response_format not in RESPONSE_FORMATS:
            raise HTTPException(400, "response_format must be url or b64_json")

        output_format = str(extras.get("output_format", "png")).lower()
        if output_format not in image_encode.MEDIA_TYPES:
            raise HTTPException(400, "output_format must be png, jpeg, or webp")
        if output_format == "png" and "output_compression" in extras:
            raise HTTPException(400, "output_compression requires output_format jpeg or webp")

        negative = extras.get("negative_prompt")
        if negative is not None:
            if not engine.SUPPORTS_NEGATIVE_PROMPT:
                raise HTTPException(400, "this model does not support negative_prompt")
            negative = str(negative)
            if len(negative) > MAX_PROMPT_CHARS:
                raise HTTPException(400, f"negative_prompt exceeds {MAX_PROMPT_CHARS} characters")
        if "strength" in extras and mode != "edit":
            raise HTTPException(400, "strength is only accepted for edits")

        if len(req.images) > engine.MAX_INPUT_IMAGES:
            raise HTTPException(400, f"at most {engine.MAX_INPUT_IMAGES} input image(s) are accepted")
        opened = [_open(data, "image") for data in req.images]
        mask = None
        if req.mask is not None:
            if mode != "edit" or not engine.SUPPORTS_MASK or not opened:
                raise HTTPException(400, "this model does not support mask")
            mask = _mask(req.mask, opened[0].size)
        images = [img.convert("RGB") for img in opened]

        preset = QUALITY[quality]
        steps = engine.QUALITY_STEPS[preset] if preset else engine.DEFAULTS["num_inference_steps"]
        return {
            "prompt": prompt, "negative_prompt": negative, "n": req.n,
            "width": width, "height": height,
            "seed": _number(extras, "seed", int, secrets.randbelow(2**32), (0, 2**32 - 1)),
            "num_inference_steps": _number(extras, "num_inference_steps", int, steps,
                                           engine.RANGES["num_inference_steps"]),
            "guidance_scale": _number(extras, "guidance_scale", float,
                                      engine.DEFAULTS["guidance_scale"],
                                      engine.RANGES["guidance_scale"]),
            "strength": _number(extras, "strength", float, engine.DEFAULTS["strength"],
                                engine.RANGES["strength"]),
            "output_format": output_format,
            "output_compression": _number(extras, "output_compression", int, 100, (0, 100)),
            "response_format": req.response_format,
            "images": images, "mask": mask,
        }


def _open(data: bytes, field: str):
    if len(data) > MAX_IMAGE_BYTES:
        raise HTTPException(413, f"{field} exceeds {MAX_IMAGE_BYTES // (1024 * 1024)} MiB")
    from PIL import Image
    try:
        img = Image.open(io.BytesIO(data))
    except Exception:
        raise HTTPException(400, f"{field} is not a decodable image") from None
    if img.width * img.height > MAX_INPUT_PIXELS:
        raise HTTPException(400, f"{field} exceeds {MAX_INPUT_PIXELS} pixels")
    try:
        img.load()
    except Exception:
        raise HTTPException(400, f"{field} is not a decodable image") from None
    return img


def _mask(data: bytes, size: tuple[int, int]):
    img = _open(data, "mask")
    if "A" not in img.getbands():
        raise HTTPException(400, "mask must be a PNG with an alpha channel")
    if img.size != size:
        raise HTTPException(400, f"mask must be {size[0]}x{size[1]} like the image")
    # OpenAI: transparent pixels are edited. Engine mask: 255 = repaint.
    return img.getchannel("A").point(lambda a: 255 if a == 0 else 0)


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

### 9.2 `image_encode.py`

```python
"""Encode PIL images to PNG / JPEG / WebP bytes in memory."""
from __future__ import annotations

import io

MEDIA_TYPES = {"png": "image/png", "jpeg": "image/jpeg", "webp": "image/webp"}


def encode(image, fmt: str = "png", compression: int = 100) -> bytes:
    buf = io.BytesIO()
    if fmt == "png":
        image.save(buf, format="PNG", compress_level=6)
    elif fmt == "jpeg":
        image.convert("RGB").save(buf, format="JPEG", quality=min(95, max(1, compression)))
    elif fmt == "webp":
        image.save(buf, format="WEBP", quality=compression)
    else:
        raise ValueError(f"unsupported output format {fmt!r}")
    return buf.getvalue()
```

### 9.3 `engine.py` (fill the TODOs)

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path

MODES = {"generate", "edit"}
SUPPORTED_SIZES = ["1024x1024", "1152x896", "896x1152", "1344x768", "768x1344"]
MAX_N = 4
MAX_INPUT_IMAGES = 1
SUPPORTS_MASK = True
SUPPORTS_NEGATIVE_PROMPT = True
DEFAULTS = {"num_inference_steps": 28, "guidance_scale": 3.5, "strength": 0.8}
RANGES = {"num_inference_steps": (1, 100), "guidance_scale": (0.0, 20.0), "strength": (0.0, 1.0)}
QUALITY_STEPS = {"low": 12, "medium": 28, "high": 50}

_pipe = None


def load(checkpoint: Path, **options) -> None:
    global _pipe
    if _pipe is not None:
        return
    # TODO(1): build the pipeline on the default CUDA device and inject FlashRT kernels.
    raise NotImplementedError


def generate(*, mode, prompt, negative_prompt, width, height, seed, num_inference_steps,
             guidance_scale, strength, images, mask):
    if _pipe is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): mode "generate": text-to-image. mode "edit": img2img from images[0]
    #          with `strength`, inpainting when mask is given (L mask, 255 = repaint).
    #          mode "variation": image-conditioned generation from images[0].
    # TODO(3): seed a torch.Generator on the CUDA device with `seed`; return one
    #          PIL.Image of exactly width x height.
    raise NotImplementedError
```

---

## 10. Acceptance checklist (authoritative)

Manifest and tree:

- [ ] Tree = §8; no tests/docs/caches/weights/sample media/build scripts
- [ ] `format_version: 4`, `protocol_version: 1`; no `variants`/`backends`/`entries`/top-level `runtime`
- [ ] `entry.serve`: `kind: python`, `mode: engine`, `module: serve`, `attr: ServeEngine`
- [ ] `capabilities` = exactly the `openai.images.*` IDs matching `engine.MODES`; `concurrency: 1` (unless async + VRAM for N)
- [ ] `pip` has `pillow`, `numpy`, model package; excludes `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` measured at the largest size (and max input images for `edit`)
- [ ] `weights.revision` (and `extra_weights.*.revision`) = 40-hex SHA
- [ ] No model-tuning values in `serve_options`

Engine:

- [ ] `ServeEngine` implements `model_id`, `load`, `warmup`, `generate_images`
- [ ] `SUPPORTED_SIZES` contains `1024x1024`; `size: "auto"` maps to `SUPPORTED_SIZES[0]`
- [ ] Validation errors raise `HTTPException(400|413)` before GPU work; unknown extras → `400`; `null` extras ignored
- [ ] `quality`, `style`, `response_format`, `n`, `output_format` validated per §4.1–§4.2
- [ ] `mask` uses alpha semantics (transparent = repaint) and must match the image dimensions
- [ ] Returns exactly `n` encoded `bytes` images of the requested size; `media_type` matches `output_format`
- [ ] Same `seed` + same request → identical images; image `i` uses `seed + i`
- [ ] No background work, no files written, no URLs returned
- [ ] No `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` passes

Smoke through flashserver (`M` = the model id, base `http://127.0.0.1:<port>`):

```bash
curl -s -X POST $BASE/v1/images/generations -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"a lighthouse at dusk, oil painting","n":2,"response_format":"b64_json","seed":7}' \
  | python3 -c 'import sys,json,base64; [open(f"out{i}.png","wb").write(base64.b64decode(d["b64_json"])) for i,d in enumerate(json.load(sys.stdin)["data"])]'
# -> out0.png, out1.png, 1024x1024
curl -s -X POST $BASE/v1/images/generations -H 'Content-Type: application/json' \
  -d '{"model":"'$M'","prompt":"a cat","output_format":"jpeg","output_compression":80}'   # data[0].url starts with data:image/jpeg;base64,
curl -s -X POST $BASE/v1/images/edits -F model=$M -F image=@in.png -F mask=@mask.png \
  -F prompt='add a red umbrella' -F response_format=b64_json                            # edit with mask -> 200
curl -s -X POST $BASE/v1/images/variations -F model=$M -F image=@in.png -F n=2          # only if declared
```

- [ ] Errors: unsupported `size` → 400; `"steps": 5` (unknown extra) → 400; `n` = 0 or `MAX_N + 1` → 400; `"style":"vivid"` → 400; `"response_format":"png"` → 400; 21 MiB `image` → 413; mask with different dimensions or no alpha → 400
- [ ] A route whose capability is not declared → gateway `400 unsupported_capability`
- [ ] Two identical requests with `"seed":7` return byte-identical PNGs
- [ ] OpenAI Python SDK: `client.images.generate(model=M, prompt=..., response_format="b64_json", extra_body={"seed": 7})` and `client.images.edit(model=M, image=open("in.png","rb"), mask=open("mask.png","rb"), prompt=...)` work against the gateway

---

## Related

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, weights, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — `ServeEngine`, capabilities, `/v1/images/*` host routes (§5.7)
- [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) — gateway model selection, leases, idle stop
- [bundle_video_standard.md](bundle_video_standard.md) — video generation (`/v1/videos`)
