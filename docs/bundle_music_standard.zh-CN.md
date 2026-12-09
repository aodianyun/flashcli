# 音乐生成 bundle 规范（`openai.music` job，format_version 4，engine 模式）

<p align="right"><a href="bundle_music_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充。** 通用 manifest、目录、entry、runtime、权重与发布规则仍以 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准。本页只补充音乐生成的要求。
>
> **host 负责的服务行为。** 在 engine 模式下，host 负责基础路由（health、models）、五个 `/v1/music` 路由、请求解析、鉴权、并发门限与错误信封，定义见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §3–§5.8.1。bundle 不得注册任何 `/v1/music*` 路由，只实现五个 `ServeEngine` 音乐 job 方法。
>
> **你将生成代码。** 收到的 script 模式 bundle、Gradio demo 或自带 HTTP 层只作为模型计算的参考。丢弃它们，只生成本文描述的 engine 模式文件。
>
> **范围。** 根据风格描述与可选歌词生成歌曲或纯音乐的文生音乐模型（例如 MiniMax Music）。不在范围内：音效与通用音频（`openai.audios`，[bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md)）、文本转语音（`openai.audio.speech`，[bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md)）。

本规范与 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) 使用相同的 job 模型、job 存储与输出编码；本页只说明差异。请先阅读音频规范的 §1、§3、§4、§7：把其中的 `audio` 换成 `music` 后全部适用。§8 为权威检查清单。

---

## 0. 你要构建什么

| host 负责 | bundle 负责 |
|---|---|
| flashserver 网关：选模型、自动拉取、常驻启停、租约、放置 | 模型加载与生成 |
| 把 `POST /v1/music` 的 JSON + multipart 解析为 `MusicRequest` | `ServeEngine.create_music()`——校验、渲染、持久化 |
| `GET /v1/music`、`GET/DELETE /v1/music/{id}`、`GET /v1/music/{id}/content` | `list_music` / `get_music` / `delete_music` / `download_music` |
| `seconds` / `response_format` / `lyrics` / `instrumental` 类型检查、`limit`、`object` 默认值 | 磁盘 job 存储、音频编码、media type |
| `serve.concurrency == 1` 的推理队列、错误信封 | 请求校验（`400` / `413`） |

因此一个音乐 bundle 是：**manifest + `serve.py`（`ServeEngine`）+ `job_store.py` + `audio_encode.py` + `engine.py`（模型计算）**。`job_store.py` 与 `audio_encode.py` 原样复制自 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) §10.2 与 §10.3。

`openai.music` 是 flashcli 扩展：OpenAI 没有音乐 API。它复用 OpenAI 视频 job 的形状。

| 公开路由 | 网关模型选择 | host → engine | 占门限 |
|---|---|---|---|
| `POST /v1/music` | body `model`（JSON 字段或 multipart 字段） | `create_music(MusicRequest)` | 是 |
| `GET /v1/music` | `?model=` | `list_music()` | 否 |
| `GET /v1/music/{id}` | `?model=` | `get_music(id)` | 否 |
| `DELETE /v1/music/{id}` | `?model=` | `delete_music(id)` | 否 |
| `GET /v1/music/{id}/content` | `?model=` | `download_music(id)` | 否 |

`/v1/music/*` 是保留命名空间：只有 `{id}` 与 `{id}/content`。渲染与音频规范 §3 一样在 `create_music` 内完成；一首歌可能需要数分钟，期间 create 请求保持打开，job 可通过 `GET /v1/music/{id}` 看到 `in_progress` 状态。

---

## 1. 硬性禁止项

[bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) §2 全部适用，并做如下变更：

| # | 禁止 | 检查 |
|---|---|---|
| 3 | `create_music` 返回后在后台渲染 | 渲染不使用线程/任务/executor/队列 |
| 13 | 声明 speech 或通用音频 | `capabilities` 恰好是 `["openai.music"]` |
| 14 | 改写或翻译歌词 | 歌词按原样到达模型（段落标签只由 `engine.py` 映射） |

---

## 2. 请求契约（`create_music`）

```python
from flashcli_bundle.protocol import MusicRequest, AudioContent
# MusicRequest(prompt: str = "", model: str = "", lyrics: str | None = None,
#              instrumental: bool | None = None, seconds: float | None = None,
#              response_format: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

host 如何填充：

| 字段 | JSON body | multipart |
|---|---|---|
| `prompt` | string；非字符串 → host `400`；缺失或 `null` → `""` | 表单 `prompt` |
| `model` | string；非字符串 → host `400`；`null` → `""` | 表单 `model` |
| `lyrics` | string；非字符串 → host `400`；空 → `None` | 表单字段 |
| `instrumental` | boolean；其他类型 → host `400` | `true`/`false`/`1`/`0`/`yes`/`no`/`on`/`off`；其他 → host `400` |
| `seconds` | `float`；非数字或 `<= 0` → host `400` | 同上 |
| `response_format` | string；非字符串 → host `400` | 表单字段 |
| `input_reference` | **始终为 `None`**；JSON 值进入 `extras` | 上传文件 → `bytes` |
| `extras` | 其他所有非 null 键，保留 JSON 类型 | 其他所有**非文件**字段，为 `str` |

### 2.1 标准字段

| 字段 | 规则 |
|---|---|
| `prompt` | 风格、流派、情绪、节奏、配器、人声描述。≤ `MAX_PROMPT_CHARS`（默认 2000） |
| `lyrics` | ≤ `MAX_LYRICS_CHARS`（默认 3500）。行之间用 `\n` 分隔；段落标签可独占一行：`[intro]`、`[verse]`、`[pre-chorus]`、`[chorus]`、`[bridge]`、`[outro]`、`[inst]`。未知标签原样传给模型 |
| `instrumental` | `None` → `false`。`true` → 无人声；与非空 `lyrics` 同时出现 → `400` |
| `seconds` | `None` → 由模型决定（例如按歌词）。`SUPPORTS_SECONDS` 为 `False` 时传值 → `400`；否则必须在 `[MIN_SECONDS, MAX_SECONDS]` 内 |
| `response_format` | `None` → `SUPPORTED_FORMATS` 的第一个（推荐 `mp3`）；必须在 `SUPPORTED_FORMATS` 中（取值与 media type 见音频规范 §7） |
| `model` | 不透明；在 job 中回显 `request.model or model_id` |

内容规则按以下顺序检查（均为 `400`）：

1. `instrumental` 与 `lyrics` 同时出现 → `"lyrics cannot be combined with instrumental"`。
2. 模型不支持 `SUPPORTS_INSTRUMENTAL` 却请求 `instrumental` → `"this model does not support instrumental"`。
3. 模型不支持 `SUPPORTS_LYRICS` 却传入 `lyrics` → `"this model does not accept lyrics"`。
4. `prompt` 与 `lyrics`（strip 后）都为空 → `"prompt or lyrics is required"`。
5. `REQUIRES_LYRICS` 且没有 `lyrics` 也不是 `instrumental` → `"lyrics is required unless instrumental is true"`。

### 2.2 标准扩展（`extras`）

| 键 | 类型 | 含义 |
|---|---|---|
| `seed` | int | 确定性种子；默认为模型常量 |
| `num_inference_steps` | int | 在模型允许范围内（扩散模型） |
| `guidance_scale` | float | 在模型允许范围内 |

未知 `extras` 键 → `400 "unsupported parameter: <key>"`。模型特有扩展（如 `bpm`、`key`、`temperature`）只有在 bundle `README.md` 中说明并加入允许集合后才可使用。

### 2.3 `input_reference`（参考曲目）

适用于以已有曲目为条件的模型（风格参考、续写、翻唱）。传输规则与音频规范 §5.3 相同：multipart 文件或 JSON data URL/base64；URL 与路径 → `400`；> `MAX_REFERENCE_BYTES`（默认 50 MiB）→ `413`；无法解码 → `400`；以 `SAMPLE_RATE` 下的 float32 `(samples, CHANNELS)` 交给引擎。`SUPPORTS_AUDIO_REFERENCE = False` 的模型在解码前以 `400` 拒绝。

错误处理遵循音频规范 §5.4。

---

## 3. job 对象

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

| 字段 | 规则 |
|---|---|
| `id` | `music_<32 hex>`；job 存储 `prefix="music"` |
| `seconds` | number；由模型决定长度时 `in_progress` 期间为 `null`，完成后为实际时长 |
| `lyrics`、`instrumental` | 实际使用的值 |
| 其他字段 | 同音频规范 §6 |

| 方法 | 契约 |
|---|---|
| `list_music() -> list[dict]` | 所有未过期 job，新的在前 |
| `get_music(id) -> dict` | 持久化的 job；未知或过期时 `KeyError` |
| `download_music(id) -> AudioContent` | 仅对 `completed`；否则 `KeyError` |
| `delete_music(id) -> bool` | 删除后 `True`；未知时 `KeyError`；`in_progress` 时 `False` |

---

## 4. `engine.py` 契约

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

- 段落标签映射与歌词分词放在这里，绝不放在 `serve.py`。
- 模型没有 `num_inference_steps` / `guidance_scale` 这类参数时它们为 `None`（不写入 `DEFAULTS`/`RANGES`；客户端传值则视为未知 extra → `400`）。
- `progress(f)` 的 `f` 在 `[0, 1]` 内；自回归模型报告已生成时长 / 预期时长。

---

## 5. manifest 要求（音乐特有）

与 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) §9 相同，除了：

- `"name": "<model>_music"`、`"description": "<Model> text-to-music (FlashRT)"`。
- `"capabilities": ["openai.music"]`。
- `output_root` 的说明文字与默认目录为 `<tmp>/<name>_music`。
- `resources.min_vram_mib` 在 `MAX_SECONDS`（或模型可接受的最长歌词）下实测。
- FlashHub 标签：`audio-model`。

---

## 6. 参考 `serve.py`

`job_store.py` 与 `audio_encode.py`：原样复制 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) §10.2 与 §10.3。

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

### 6.1 `engine.py`（补全 TODO）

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

## 7. 输出目录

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

## 8. 验收检查清单（权威）

manifest 与目录：

- [ ] 目录 = §7；没有测试/文档/缓存/权重/示例媒体/构建脚本
- [ ] `format_version: 4`、`protocol_version: 1`；`entry.serve` 为 python/engine/`serve`/`ServeEngine`
- [ ] `capabilities` = `["openai.music"]`；`concurrency: 1`（除非异步且显存足够 N 个）
- [ ] `pip` 包含 `imageio-ffmpeg`、`numpy`、模型包；不含平台包
- [ ] `resources.min_vram_mib` 在支持的最长输出下实测
- [ ] `weights.revision` = 40 位十六进制 SHA；`serve_options` 只有 `output_root` / `output_retention_sec` / `max_jobs`

引擎：

- [ ] `ServeEngine` 实现 `model_id`、`load`、`warmup`、`create_music`、`list_music`、`get_music`、`download_music`、`delete_music`
- [ ] `job_store.py` / `audio_encode.py` 与音频规范完全一致；存储以 `prefix="music"` 创建
- [ ] 渲染在 `create_music` 内完成；job 持久化；`load()` 时 `in_progress` job 变为 `failed`/`interrupted`
- [ ] §2.1 内容规则在 job 创建前按顺序执行；未知 extras → `400`
- [ ] 生成失败返回持久化的 `failed` job，`error.code = "generation_failed"`
- [ ] job 中的 `seconds`、`lyrics`、`instrumental`、`response_format`、`sample_rate`、`channels` 描述真实输出
- [ ] `download_music` 仅对 `completed` 返回带音频规范 §7 media type 的 `AudioContent`
- [ ] `flashcli bundle validate <tree>` 通过

经 flashserver 冒烟测试（`M` = model id）：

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

- [ ] 错误：`{}` → 400；`lyrics` + `instrumental:true` → 400；歌词过长 → 400；`seconds` 越界（或 `SUPPORTS_SECONDS` 为 false 时传入）→ 400；不支持的 `response_format` → 400；未知 extra → 400
- [ ] 重启 flashserver 后，`GET /v1/music/$ID?model=$M` 仍返回已完成的 job 与内容
- [ ] 人声遵循所给歌词；`instrumental: true` 的输出没有人声（试听检查）

---

## 相关文档

- [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) —— 与本规范共用的 job 模型、job 存储、编码
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) —— `ServeEngine`、能力、`/v1/music` host 路由（§5.8.1）
- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、权重、发布
- [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md) —— 文本转语音（`openai.audio.speech`）
- [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) —— 网关选模型、租约、空闲停止
