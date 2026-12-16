# 音频生成 bundle 规范（`openai.audios` job，format_version 4，engine 模式）

<p align="right"><a href="bundle_audio_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充。** 通用 manifest、目录、entry、runtime、权重与发布规则仍以 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准。本页只补充音频生成的要求。
>
> **host 负责的服务行为。** 在 engine 模式下，host 负责基础路由（health、models）、五个 `/v1/audios` 路由、请求解析、鉴权、并发门限与错误信封，定义见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §3–§5.8.1。bundle 不得注册任何 `/v1/audios*` 路由，只实现五个 `ServeEngine` 音频 job 方法。
>
> **你将生成代码。** 收到的 script 模式 bundle、Gradio demo 或自带 HTTP 层只作为模型计算的参考。丢弃它们，只生成本文描述的 engine 模式文件。
>
> **范围。** 把描述文本转成通用音频的文生音频模型：音效、环境声、拟音、乐器循环等（例如 Stable Audio）。不在范围内：文本转语音（`openai.audio.speech`，[bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md)）、带歌词或结构化的音乐（`openai.music`，[bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md)）、音轨分离（[bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md)）。

一个 bundle 通过一种执行实现服务一个音频模型。§10 为参考实现；§11 为权威检查清单。若正文与 §11 冲突，以 §11 为准。

---

## 0. 你要构建什么

| host 负责 | bundle 负责 |
|---|---|
| flashserver 网关：选模型、自动拉取、常驻启停、租约、放置 | 模型加载与生成 |
| 把 `POST /v1/audios` 的 JSON + multipart 解析为 `AudioRequest` | `ServeEngine.create_audio()`——校验、渲染、持久化 |
| `GET /v1/audios`、`GET/DELETE /v1/audios/{id}`、`GET /v1/audios/{id}/content` | `list_audios` / `get_audio` / `delete_audio` / `download_audio` |
| `seconds` / `response_format` 类型检查、`limit` 校验与列表截断、`object` 默认值 | 磁盘 job 存储、音频编码、media type |
| 超出 `serve.concurrency` 槽位的推理队列（仅队满时 `429 queue_full`）、错误信封 | 请求校验（`400` / `413`） |

因此一个音频 bundle 是：**manifest + `serve.py`（`ServeEngine`）+ `job_store.py` + `audio_encode.py` + `engine.py`（模型计算）**。

`openai.audios` 是 flashcli 扩展：OpenAI 没有文生音频 API。它复用 OpenAI 视频 job 的形状，客户端可以用同一种方式处理视频、音频和音乐。

---

## 1. 请求路径（先读）

```text
client ──► flashserver /v1/audios*            (go/internal/server: gateway.go, gateway_custom.go, server.go)
             │ selects model, requires capability "openai.audios", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_audio_jobs.py)
             │ parses request, applies gate to create only
             ▼
           ServeEngine audio job methods       (this bundle)
```

| 公开路由 | 网关模型选择 | host → engine | 占门限 |
|---|---|---|---|
| `POST /v1/audios` | body `model`（JSON 字段或 multipart 字段） | `create_audio(AudioRequest)` | 是 |
| `GET /v1/audios` | `?model=` | `list_audios()` | 否 |
| `GET /v1/audios/{id}` | `?model=` | `get_audio(id)` | 否 |
| `DELETE /v1/audios/{id}` | `?model=` | `delete_audio(id)` | 否 |
| `GET /v1/audios/{id}/content` | `?model=` | `download_audio(id)` | 否 |

bundle 必须围绕以下事实设计：

1. **`POST /v1/audios` 是网关 multipart 路由，同时接受 JSON。** 默认 body 上限：JSON 32 MiB，multipart 256 MiB。
2. **四个查询路由直接注册在 flashserver 中**，用 `?model=<model>` 选模型；网关转发前会剥离 `model`。缺少时网关返回 `400 model_required`。
3. **`/v1/audios/*` 是保留命名空间。** 只有 `{id}` 与 `{id}/content`；其他子路径由 host 返回 `404`/`405`。音频 id 必须是单个 URL 安全的路径段。
4. **`/v1/audios` 不是 `/v1/audio/*`。** speech、转写以及 custom `/v1/audio/*` 路由与它无关。
5. **每个查询路由也需要常驻实例。** 网关对元数据调用同样持有租约；若模型已空闲停止，`GET /v1/audios/{id}` 会冷启动它。job 状态必须能跨进程重启保留（§4）。
6. **没有活动租约的常驻实例可能被空闲停止或驱逐。** `create_audio` 返回后继续的工作不受保护，因此渲染必须在 `create_audio` 内完成（§3）。
7. 网关会把 JSON 响应顶层字符串 `model` 改写为请求的 model id。job 对象应包含 `model`。

---

## 2. 硬性禁止项（完成前自检）

| # | 禁止 | 检查 |
|---|---|---|
| 1 | bundle 自己承载 HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | bundle 声明路由或 `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | `create_audio` 返回后在后台渲染 | 渲染不使用 `threading.Thread`、`asyncio.create_task`、executor 或队列 |
| 4 | 仅内存中的 job 状态 | job 位于 job 存储根目录下（§4） |
| 5 | 读取 host 内部环境变量 | 不使用 `FLASHCLI_RUNTIME_ID`、`FLASHCLI_IN_BUNDLE_VENV`、`FLASHCLI_CHECKPOINT` 或 host 路径 |
| 6 | 自行选择设备 | 不写 `CUDA_VISIBLE_DEVICES`，不硬编码 GPU id |
| 7 | 自行加载 native 库 | 不使用 `ctypes` / `dlopen` |
| 8 | 携带权重或示例媒体 | 目录中没有 |
| 9 | 旧 manifest 形状 | 没有 `variants` / `backends` / `entries` / 顶层 `runtime` / `format_version: 3` |
| 10 | 在 `pip` 中声明平台包 | 没有 `flashcli-bundle`、`fastapi`、`uvicorn`、`python-multipart` |
| 11 | 可变的权重 revision | 只用完整 40 位十六进制 commit SHA |
| 12 | 拉取远程媒体 | `input_reference` 的 URL/路径直接拒绝，绝不下载（§5.3） |
| 13 | 声明 speech 或 music | `capabilities` 恰好是 `["openai.audios"]` |

---

## 3. 执行模型：同步渲染、持久化 job

`create_audio` 是唯一占门限的调用。它必须：

1. 完整校验请求，并在创建 job **之前**抛出 `HTTPException(400|413)`；
2. 创建 job（`status: "in_progress"`）并持久化；
3. **在同一次调用中**渲染并编码，同时在磁盘上更新 `progress`；
4. 持久化终态（`completed` 或 `failed`）并返回 job。

后果（均为预期行为，与视频一致）：

- 网关租约与推理槽位在整个渲染期间被持有，调度器不会在渲染中途空闲停止或驱逐模型。
- 合规 bundle 永远不会返回 `status: "queued"`；请求在 host FIFO 推理队列中等待（队满返回 `429 queue_full` 与 `Retry-After: 5`）。
- 客户端断开或超时不会取消渲染；完成的 job 可通过 `GET /v1/audios` 找到。
- 渲染期间（另一个连接）`GET /v1/audios/{id}` 返回已持久化的 `in_progress` job 及当前 `progress`。

job 创建后的生成失败**不是** HTTP 错误：持久化 `status: "failed"` 与 `error: {"code": "generation_failed", "message": ...}`，并返回该 job（HTTP 200）。只有校验错误是 HTTP 错误。

除非引擎真正异步且显存足以容纳 `N` 个渲染，否则 `serve.concurrency` 保持 `1`（见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §4）。

---

## 4. job 存储

位于 `output_root`（serve option，默认 `<tmp>/<bundle-name>_audios`）下。`output_root` 是持久化 job/输出存储，必须与 bundle 派生缓存保持分离（见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3.4.3）：

```text
<output_root>/<audio_id>/job.json         # the job object, atomically replaced
<output_root>/<audio_id>/output.<format>  # present only when status == "completed"
```

规则：

- `audio_id` = `"audio_" + uuid4().hex`。不匹配 `^audio_[0-9a-f]{32}$` 的 id 视为未知（`KeyError`），同时防止路径穿越。
- `load()` 时，仍为 `in_progress` 的 job 属于已退出的进程：标记为 `failed`，`error.code = "interrupted"`。
- 保留策略：删除早于 `output_retention_sec`（默认 `86400`；`0` = 永久保留）的终态 job，并最多保留 `max_jobs`（默认 `100`）个终态 job，先删最旧的。创建 job 前先清理。
- `expires_at` = `completed_at + output_retention_sec`（保留为 `0` 时为 `null`）。
- 所有修改持有同一个进程级 `threading.Lock`（元数据路由运行在服务循环上，渲染运行在推理循环上）。

参考 `job_store.py`（§10.2）与音乐 bundle 共用，只有 id 前缀不同。

---

## 5. 请求契约（`create_audio`）

```python
from flashcli_bundle.protocol import AudioRequest, AudioContent
# AudioRequest(prompt: str, model: str = "", seconds: float | None = None,
#              response_format: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

host 如何填充：

| 字段 | JSON body | multipart |
|---|---|---|
| `prompt` | string；非字符串 → host `400`；缺失或 `null` → `""` | 表单 `prompt` |
| `model` | string；非字符串 → host `400`；`null` → `""` | 表单 `model` |
| `seconds` | `float(body["seconds"])`；非数字或 `<= 0` → host `400` | 同上 |
| `response_format` | string；非字符串 → host `400` | 表单字段 |
| `input_reference` | **始终为 `None`**；JSON 中的 `input_reference` 进入 `extras` | 上传文件 → `bytes` |
| `extras` | 其他所有非 null 键，保留 JSON 类型 | 其他所有**非文件**字段，为 `str` |

### 5.1 标准字段

| 字段 | 规则 |
|---|---|
| `prompt` | 必填，strip 后非空，≤ `MAX_PROMPT_CHARS`（默认 4000）→ 否则 `400` |
| `model` | 不透明。绝不与 `model_id` 比较；在 job 中回显（`request.model or model_id`） |
| `seconds` | `None` → `engine.DEFAULT_SECONDS`。必须在 `[MIN_SECONDS, MAX_SECONDS]` 内 → 否则 `400` 并说明范围 |
| `response_format` | `None` → `engine.SUPPORTED_FORMATS` 的第一个。必须在 `SUPPORTED_FORMATS` 中 → 否则 `400` 并列出允许值 |

支持的格式与 media type（§7）：`wav`、`flac`、`mp3`、`opus`、`aac`、`pcm`。模型列出它支持的子集；推荐默认 `wav`。

### 5.2 标准扩展（`extras`）

所有音频 bundle 使用这些名称；不支持某项的模型以 `400` 拒绝它。

| 键 | 类型 | 含义 |
|---|---|---|
| `negative_prompt` | string | 负向条件；≤ 4000 字符 |
| `seed` | int | 确定性种子；默认为模型常量 |
| `num_inference_steps` | int | 在模型允许范围内 |
| `guidance_scale` | float | 在模型允许范围内 |

规则：把 `str` 转为 `int`/`float`（multipart 发送字符串），越界 → `400`。**未知 `extras` 键 → `400 "unsupported parameter: <key>"`。** 模型特有扩展只有在 bundle `README.md` 中说明并加入允许集合后才可使用。

### 5.3 `input_reference`（音频到音频）

仅适用于以输入片段为条件的模型（风格迁移、变体、初始音频）。

- multipart 文件以 bytes 传入。`extras["input_reference"]` 中的 JSON 值可以是 `data:audio/...;base64,` URL 或纯 base64。
- `http(s)://` URL、`file://` 与本地路径 → `400`。
- 解码后大小 > `MAX_REFERENCE_BYTES`（默认 50 MiB）→ `413`。无法解码为音频 → `400`。
- 引擎收到的是重采样到 `SAMPLE_RATE` / `CHANNELS` 的数据。
- `SUPPORTS_AUDIO_REFERENCE = False` 的模型以 `400` 拒绝 `input_reference`，且在解码之前拒绝。

### 5.4 错误

| 情况 | 抛出 | 客户端收到 |
|---|---|---|
| 字段非法/不支持 | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| 参考音频过大 | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| 其他从 `create_audio` 逃逸的异常 | — | `500` + 固定文案（细节写入日志） |
| 推理槽位繁忙 | （host） | host FIFO 队列；队满时 `429 queue_full`、`Retry-After: 5` |
| get/download/delete 遇到未知 id | `KeyError` | `404` |

`detail` 使用纯字符串；host 负责渲染 OpenAI 错误信封。

---

## 6. job 对象与元数据方法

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

| 字段 | 规则 |
|---|---|
| `status` | `in_progress` → `completed` \| `failed`（永不为 `queued`） |
| `progress` | 0–100 的整数；仅 `completed` 时为 `100` |
| `seconds` | **number**；输出的实际时长 |
| `response_format` | `/content` 的格式 |
| `sample_rate`、`channels` | 输出的实际值 |
| `error` | `null`，或 `failed` 时为 `{"code": "...", "message": "..."}` |
| 额外键 | 允许（如 `seed`、`timing`）；客户端不得依赖 |

| 方法 | 契约 |
|---|---|
| `list_audios() -> list[dict]` | 所有未过期 job，**新的在前**。host 校验 `limit`（1–100，默认 20）、截断并设置 `has_more` |
| `get_audio(id) -> dict` | 持久化的 job；未知或过期时 `KeyError` |
| `download_audio(id) -> AudioContent` | `completed` job 的 `AudioContent(data, media_type)`；未知、过期、未完成或失败时 `KeyError` |
| `delete_audio(id) -> bool` | 删除 job 目录并返回 `True`；未知时 `KeyError`；`in_progress` 时返回 `False`（不删除） |

元数据方法不得访问 GPU 或模型，除 `KeyError` 外不得抛出其他异常。

---

## 7. 输出编码（`audio_encode.py`）

| `response_format` | 编码 | media type |
|---|---|---|
| `wav` | PCM 16 位小端，RIFF/WAVE | `audio/wav` |
| `flac` | FLAC | `audio/flac` |
| `mp3` | MP3（libmp3lame），192 kbps | `audio/mpeg` |
| `opus` | Ogg 封装的 Opus，128 kbps | `audio/ogg` |
| `aac` | ADTS 封装的 AAC，192 kbps | `audio/aac` |
| `pcm` | 原始有符号 16 位小端、交错，无文件头（`sample_rate`/`channels` 见 job） | `audio/pcm` |

- 输出采样率与声道数 = 模型 `SAMPLE_RATE` / `CHANNELS`。编码前限幅到 `[-1, 1]`。
- 使用 `imageio-ffmpeg` pip 包自带的 ffmpeg，不用系统 ffmpeg，使 `system.requires` 保持为空。`wav`/`pcm` 不需要 ffmpeg。
- 先编码到 `output.<format>.part`，再 `os.replace`。绝不返回不完整文件。

---

## 8. `engine.py` 契约（唯一的模型相关文件）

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

- 模型长度约束（latent 帧倍数、最大窗口）在 `generate()` 内处理；它裁剪/补齐到恰好等于请求的样本数。
- `reference` 为 `SAMPLE_RATE` 下的 float32 `(samples, CHANNELS)`。
- `progress(f)` 的 `f` 在 `[0, 1]` 内，每个去噪步最多调用一次。
- 这里不放 HTTP、编码、job 或文件逻辑；失败时抛普通异常。只使用默认 CUDA 设备。

---

## 9. manifest 要求（音频特有）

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

规则：

1. `capabilities` 恰好是 `["openai.audios"]`。绝不添加 chat、speech 或 music 能力。
2. 同步引擎使用 `concurrency: 1`；门限由 host 负责，不要在生成外加锁。
3. `resources.min_vram_mib` = 在 `MAX_SECONDS` 下实测的峰值加少量余量。绝不声明设备。
4. 模型调参值（时长、采样率、步数）是 `engine.py` 常量，不是 `serve_options`。
5. FlashHub 标签：`audio-model`。`build.sources[]` 由 `pack` 写入，不要手写。
6. 其他规则：[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3。

输出目录：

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

## 10. 参考实现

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

音频与音乐 bundle 共用（`prefix="audio"` / `prefix="music"`）。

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

音频与音乐 bundle 共用。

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

### 10.4 `engine.py`（补全 TODO）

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

## 11. 验收检查清单（权威）

manifest 与目录：

- [ ] 目录 = §9；没有测试/文档/缓存/权重/示例媒体/构建脚本
- [ ] `format_version: 4`、`protocol_version: 1`；没有 `variants`/`backends`/`entries`/顶层 `runtime`
- [ ] `entry.serve`：`kind: python`、`mode: engine`、`module: serve`、`attr: ServeEngine`
- [ ] `capabilities` = `["openai.audios"]`；`concurrency: 1`（除非异步且显存足够 N 个）
- [ ] `pip` 包含 `imageio-ffmpeg`、`numpy`、模型包；不含 `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` 在 `MAX_SECONDS` 下实测
- [ ] `weights.revision`（及 `extra_weights.*.revision`）= 40 位十六进制 SHA
- [ ] `serve_options` 只有 `output_root` / `output_retention_sec` / `max_jobs`

引擎：

- [ ] `ServeEngine` 实现 `model_id`、`load`、`warmup`、`create_audio`、`list_audios`、`get_audio`、`download_audio`、`delete_audio`
- [ ] 渲染在 `create_audio` 内完成；没有后台线程/任务/队列
- [ ] job 持久化在 `output_root` 下；`load()` 时把 `in_progress` job 标记为 `failed`/`interrupted`
- [ ] id 形如 `audio_<32 hex>`；格式错误的 id 视为 `KeyError`
- [ ] 校验错误在 job 创建前抛出 `HTTPException(400|413)`；未知 extras → `400`
- [ ] 生成失败返回持久化的 `failed` job，`error.code = "generation_failed"`
- [ ] job 中的 `seconds`、`response_format`、`sample_rate`、`channels` 描述真实输出
- [ ] `download_audio` 仅对 `completed` 返回带 §7 media type 的 `AudioContent`；`delete_audio` 拒绝 `in_progress`
- [ ] 没有 `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` 通过

经 flashserver 冒烟测试（`M` = model id，base 为 `http://127.0.0.1:<port>`）：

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

- [ ] 错误：缺少 `prompt` → 400；`seconds` 越界 → 400；不支持的 `response_format` → 400；`"steps": 5`（未知 extra）→ 400；`input_reference: "https://…"` → 400；参考音频过大 → 413
- [ ] 重启 flashserver（或等待空闲停止）后，`GET /v1/audios/$ID?model=$M` 仍返回已完成的 job 与内容
- [ ] `SUPPORTED_FORMATS` 中每种格式都以 §7 的 media type 下载并能被 `ffprobe` 解码（`pcm`：字节数 = `seconds × sample_rate × channels × 2`）

---

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、权重、发布
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) —— `ServeEngine`、能力、`/v1/audios` host 路由（§5.8.1）
- [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md) —— 文生音乐（`openai.music`）；共用 §10.2 与 §10.3
- [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md) —— 文本转语音（`openai.audio.speech`）
- [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) —— 本规范沿用的 job 模型
- [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) —— 网关选模型、租约、空闲停止
