# 视频生成 Bundle 标准（OpenAI 兼容 `/v1/videos`，format_version 4，engine 模式）

<p align="right"><a href="bundle_video_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充规范。** 通用 manifest、目录、entry、运行时、权重与发布规则仍以 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准（英文：[bundle_publish_standard.md](bundle_publish_standard.md)）。本文只补充视频生成特有要求。
>
> **宿主负责的服务行为。** engine 模式下，host 基础路由（health、models）、五个 `/v1/videos` 路由、请求解析、鉴权、并发门控与错误封装均由宿主负责，定义见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §3–§5.8。bundle 不得注册任何 `/v1/videos*` 路由，只实现 `ServeEngine` 的五个视频方法。
>
> **你需要生成代码。** 已拿到的 script 模式 bundle、Gradio demo 或自带 HTTP 层只能作为模型数学的参考；请丢弃它们，只生成本文描述的 engine 模式文件。
>
> **适用范围。** 通过标准 OpenAI 视频任务 API 提供服务的文生视频、图生视频模型。掩码引导的视频编辑（物体/字幕去除）是另一套使用自定义路由的契约，见 [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md)。

一个 bundle 通过一套执行实现服务一个视频模型。§10 提供参考实现；§11 是权威清单。若其他文字与 §11 冲突，以 §11 为准。

---

## 0. 构建目标

| 宿主负责 | Bundle 负责 |
|---|---|
| flashserver 网关：模型选择、自动拉取、常驻启停、租约、放置 | 模型加载与生成 |
| `POST /v1/videos` 的 JSON + multipart 解析为 `VideoRequest` | `ServeEngine.create_video()`——校验、渲染、持久化 |
| `GET /v1/videos`、`GET/DELETE /v1/videos/{id}`、`GET /v1/videos/{id}/content` | `list_videos` / `get_video` / `delete_video` / `download_video` |
| `limit` 校验与列表截断、`object` 默认值、`video/mp4` 响应 | 磁盘任务存储、MP4 编码 |
| 超出 `serve.concurrency` 槽位的推理队列（仅队列满时 `429 queue_full`）、错误封装 | 请求扩展字段校验（`400` / `413`） |

因此，一个视频 bundle 由 **manifest + `serve.py`（`ServeEngine`）+ `job_store.py` + `video_encode.py` + `engine.py`（模型数学）** 组成。

---

## 1. 请求链路（先读）

```text
client ──► flashserver /v1/videos*            (go/internal/server: gateway.go, gateway_custom.go, server.go)
             │ selects model, requires capability "openai.videos", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_videos.py)
             │ parses request, applies gate to create only
             ▼
           ServeEngine video methods           (this bundle)
```

| 公共路由 | 网关模型选择方式 | 宿主 → 引擎 | 占用推理槽 |
|---|---|---|---|
| `POST /v1/videos` | body `model`（JSON 字段或 multipart 字段） | `create_video(VideoRequest)` | 是 |
| `GET /v1/videos` | `?model=` | `list_videos()` | 否 |
| `GET /v1/videos/{id}` | `?model=` | `get_video(id)` | 否 |
| `DELETE /v1/videos/{id}` | `?model=` | `delete_video(id)` | 否 |
| `GET /v1/videos/{id}/content` | `?model=` | `download_video(id)` | 否 |

bundle 设计必须基于以下事实：

1. **`POST /v1/videos` 是同时接受 JSON 的网关 multipart 路由**（`gatewayMultipartHandler`）。默认 body 上限：JSON 32 MiB，multipart 256 MiB。
2. **四个查询路由直接注册在 flashserver 中**（`server.go`），用 `?model=<model>` 选择模型；网关转发前会去掉 `model`。缺少时网关返回 `400 model_required`；body `model` 与 query `model` 不一致时返回 `400 model_conflict`。
3. **`/v1/videos/*` 为保留前缀。** 只存在 `{id}` 与 `{id}/content`；其他子路径由宿主返回 `404`/`405`，永远不会到达 bundle。因此视频 id 必须是单个 URL 安全路径段（不含 `/`）。
4. **每个查询路由也需要常驻实例。** 网关对元数据请求同样会租用模型；若模型已被空闲停止，`GET /v1/videos/{id}` 会冷启动它。任务状态必须能跨进程重启保留（§4）。
5. **没有活动租约的常驻实例可能被调度器空闲停止或驱逐。** `create_video` 返回后仍在进行的工作不受保护，所以渲染必须在 `create_video` 内完成（§3）。
6. 网关会把 JSON 响应顶层的字符串 `model` 改写为请求的模型 id。任务对象应带 `model`；列表元素不会被改写。

---

## 2. 硬性禁止项（完成前自检）

| # | 禁止 | 检查 |
|---|---|---|
| 1 | bundle 自己提供 HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | bundle 声明路由或 `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | `create_video` 返回后后台渲染 | 渲染不得使用 `threading.Thread`、`asyncio.create_task`、executor 或队列 |
| 4 | 仅内存保存任务状态 | 任务保存在任务存储根目录下（§4） |
| 5 | 读取宿主内部环境变量 | 不得使用 `FLASHCLI_RUNTIME_ID`、`FLASHCLI_IN_BUNDLE_VENV`、`FLASHCLI_CHECKPOINT` 或宿主路径 |
| 6 | 自行选择设备 | 不写 `CUDA_VISIBLE_DEVICES`、不硬编码 GPU 编号；使用 `cuda` / 当前设备 |
| 7 | 自行加载 native 库 | 不得 `ctypes` / `dlopen` |
| 8 | 携带权重或示例媒体 | 目录树中不得出现 |
| 9 | 旧版 manifest 结构 | 不得出现 `variants` / `backends` / `entries` / 顶层 `runtime` / `format_version: 3` |
| 10 | `pip` 中列出平台包 | 不得列 `flashcli-bundle`、`fastapi`、`uvicorn`、`python-multipart`（由 `flashcli-bundle[infer]` 安装） |
| 11 | 可变的权重 revision | 只允许完整 40 位十六进制 commit SHA |
| 12 | 拉取远程媒体 | `input_reference` 的 URL/路径一律拒绝，绝不下载（§5.3） |

---

## 3. 执行模型：同步渲染、持久化任务

`create_video` 是唯一占用推理槽的调用。它必须：

1. 完整校验请求，并在创建任务**之前**抛出 `HTTPException(400|413)`；
2. 创建任务（`status: "in_progress"`）并持久化；
3. **在同一次调用中**完成渲染与编码，并把 `progress` 更新到磁盘；
4. 持久化终态（`completed` 或 `failed`）并返回任务。

由此带来的结果（均为有意设计）：

- 整个渲染期间网关租约与推理槽都被持有，调度器不会在渲染中途空闲停止或驱逐模型，显存核算保持正确。
- 合规 bundle 永远不会返回 `status: "queued"`；请求在宿主 FIFO 推理队列中等待（上限 `FLASHCLI_SERVE_QUEUE_MAX`，默认 16；队列满时返回 `429 queue_full` 与 `Retry-After: 5`）。
- 客户端断开或超时不会取消渲染；完成的任务可通过 `GET /v1/videos` 找到。
- 渲染期间（其他连接）调用 `GET /v1/videos/{id}` 返回已持久化的 `in_progress` 任务及当前 `progress`。

任务创建后的生成失败**不是** HTTP 错误：持久化 `status: "failed"`，`error: {"code": "generation_failed", "message": ...}`，并返回该任务（HTTP 200），与 OpenAI 任务语义一致。只有校验错误才是 HTTP 错误。

除非引擎是真正的 async 且显存能容纳 `N` 个渲染，`serve.concurrency` 保持 `1`（见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §4）。

---

## 4. 任务存储

`output_root`（serve option，默认 `<tmp>/<bundle-name>_videos`）下的布局。`output_root` 是持久化 job/输出存储，必须与 bundle 派生缓存保持分离（见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3.4.3）：

```text
<output_root>/<video_id>/job.json     # the job object, atomically replaced (write .tmp + os.replace)
<output_root>/<video_id>/video.mp4    # present only when status == "completed"
```

规则：

- `video_id` = `"video_" + uuid4().hex`——唯一、URL 安全、单个路径段。不匹配 `^video_[0-9a-f]{32}$` 的 id 视为未知（`KeyError`），同时防止路径穿越。
- `load()` 时，仍处于 `in_progress` 的任务属于已退出的进程：标记为 `failed`，`error.code = "interrupted"`。
- 保留策略：删除超过 `output_retention_sec`（默认 `86400`；`0` = 永久保留）的终态任务，并最多保留 `max_jobs`（默认 `100`）个终态任务，从最旧的开始删除。在创建任务前清理。
- `expires_at` = `completed_at + output_retention_sec`（保留期为 `0` 时为 `null`）。
- 所有修改持有同一个进程级 `threading.Lock`（元数据路由运行在服务事件循环上，而渲染运行在推理循环上）。

---

## 5. 请求契约（`create_video`）

```python
from flashcli_bundle.protocol import VideoRequest
# VideoRequest(prompt: str, model: str = "", seconds: int | None = None,
#              size: str | None = None, input_reference: bytes | None = None,
#              extras: dict = {})
```

宿主如何填充：

| 字段 | JSON body | multipart |
|---|---|---|
| `prompt` | `body["prompt"]` 转为 `str`（缺失 → `""`） | 表单 `prompt` |
| `model` | `body["model"]` | 表单 `model` |
| `seconds` | `int(body["seconds"])`；非整数 → 宿主 `400` | 同左 |
| `size` | `str(body["size"])` | 同左 |
| `input_reference` | **始终为 `None`**；JSON 中的 `input_reference` 出现在 `extras` 里 | 上传的文件字段 → `bytes` |
| `extras` | 其余所有非 null 键，保留 JSON 原始类型 | 其余所有**非文件**字段，均为 `str` |

### 5.1 标准字段

| 字段 | 规则 |
|---|---|
| `prompt` | 必填，strip 后非空，≤ `MAX_PROMPT_CHARS`（默认 4000）→ 否则 `400` |
| `model` | 不透明值。不得与 `model_id` 比对校验；在任务中回显（`request.model or model_id`） （见 `bundle_publish_standard.zh-CN.md` §4.3.1） |
| `seconds` | `None` → 模型默认值。必须在模型的 `SUPPORTED_SECONDS` 中 → 否则 `400` 并列出允许值 |
| `size` | `None` → 模型默认值。格式 `<width>x<height>`，必须在 `SUPPORTED_SIZES` 中 → 否则 `400` 并列出允许值 |

### 5.2 标准扩展字段（`extras`）

所有视频 bundle 使用这些名称；模型不支持某字段时以 `400` 拒绝。

| 键 | 类型 | 含义 |
|---|---|---|
| `negative_prompt` | string | 负向条件；≤ 4000 字符 |
| `seed` | int | 确定性种子；默认为模型常量 |
| `num_inference_steps` | int | 在模型允许范围内 |
| `guidance_scale` | float | 在模型允许范围内 |
| `fps` | int | 仅当模型支持时可用；否则输出使用 `FPS` |

规则：把 `str` 转换为 `int`/`float`（multipart 传的是字符串），超出范围 → `400`。**未知 `extras` 键 → `400 "unsupported parameter: <key>"`**；禁止静默忽略拼写错误。模型特有扩展只有在 bundle `README.md` 中写明并加入允许集合后才可使用。

### 5.3 `input_reference`（图生视频）

- multipart 文件字段以 bytes 到达。JSON 中 `extras["input_reference"]` 的值可以是 `data:image/...;base64,` URL、裸 base64，或 `{"image_url": "<data URL>"}`。
- `http(s)://` URL、`file://` 与本地路径 → `400`（不拉取远程资源，不允许请求访问文件系统）。
- 解码后大小 > `MAX_REFERENCE_BYTES`（默认 20 MiB）→ `413`；不是可解码图片 → `400`。
- 引擎负责将其缩放/裁剪到目标 `size`。
- 仅支持文生视频的模型以 `400` 拒绝 `input_reference`；仅支持图生视频的模型必须要求提供它。

### 5.4 错误

| 情形 | 抛出 | 客户端收到 |
|---|---|---|
| 字段无效/不支持 | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| 参考图过大 | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| 其他从 `create_video` 抛出的异常 | — | `500` + `{"error": {…}}`，消息固定（详情只进日志） |
| 推理槽忙 | （宿主） | 进入宿主 FIFO 队列；队列满时 `429 queue_full`，`Retry-After: 5` |
| get/download/delete 的 id 未知 | `KeyError` | `404` + `{"error": {…, "type": "invalid_request_error"}}` |

`detail` 使用纯字符串；宿主统一渲染唯一的 OpenAI 错误信封。不要另造错误封装。

---

## 6. 任务对象与元数据方法

任务对象（由 `create_video`、`get_video` 返回，也是 `list_videos` 的每个元素；兼容 OpenAI `Video` 结构）：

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

| 字段 | 规则 |
|---|---|
| `status` | `in_progress` → `completed` \| `failed`（不使用 `queued`，见 §3） |
| `progress` | 整数 0–100；仅 `completed` 时为 `100` |
| `seconds` | **字符串**（OpenAI SDK 类型）；实际渲染时长 |
| `size` | `video.mp4` 的实际 `WxH` |
| `error` | `null`，或 `failed` 时为 `{"code": "...", "message": "..."}` |
| 额外键 | 允许（如 `seed`、`fps`、`frames`、`timing`）；客户端不得依赖 |

| 方法 | 契约 |
|---|---|
| `list_videos() -> list[dict]` | 所有未过期任务，**最新在前**。宿主校验 `limit`（1–100，默认 20）、截断并设置 `has_more`。不支持游标分页 |
| `get_video(id) -> dict` | 已持久化的任务；未知或过期时抛 `KeyError` |
| `download_video(id) -> bytes` | `completed` 任务的 MP4 字节；未知、过期、未完成或失败时抛 `KeyError`（宿主在此没有其他 4xx 路径；非 `KeyError` 会变成 `500`）。宿主忽略 `?variant=`，始终返回 `video/mp4` |
| `delete_video(id) -> bool` | 删除任务目录并返回 `True`；未知时抛 `KeyError`；任务为 `in_progress` 时返回 `False`（不删除） |

元数据方法不得访问 GPU 或模型，除 `KeyError` 外不得抛出其他异常。

---

## 7. 输出编码（`video_encode.py`）

- 容器 MP4，编码 H.264（`libx264`），`-pix_fmt yuv420p`，`-movflags +faststart`，除非模型另有要求，CRF 为 18。
- 奇数宽/高补齐为偶数（`pad=ceil(iw/2)*2:ceil(ih/2)*2`）。
- 帧率 = 模型 `FPS`（或经校验的 `fps`）。帧数 = `round(seconds * fps)`；引擎负责把模型输出裁剪/补齐到该帧数。
- 使用 `imageio-ffmpeg` pip 包自带的 ffmpeg，不用系统 ffmpeg，从而 `system.requires` 保持为空。
- 先编码到 `video.mp4.part`，再 `os.replace` 为 `video.mp4`。永远不返回不完整的文件。
- 音频：无，除非模型本身生成音频（此时用 AAC，并在 README 中说明）。

---

## 8. `engine.py` 契约（唯一的模型特定文件）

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

- 模型的帧数约束（如 `4k+1`）在 `generate()` 内部处理；它总是恰好返回 `num_frames` 帧。
- `progress(f)` 的 `f` 位于 `[0, 1]`，每个去噪步最多调用一次。
- 这里不放 HTTP、编码、任务或文件逻辑；失败时抛普通异常。
- 设备：只使用默认 CUDA 设备。放置由 flashserver 决定。

---

## 9. Manifest 要求（视频特有）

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

规则：

1. `capabilities` 必须恰好是 `["openai.videos"]`。不得加入 chat 能力（那会要求 `chat`/`chat_stream`）。
2. 同步引擎使用 `concurrency: 1`；门控由宿主负责，不要在生成外层加锁。
3. `resources.min_vram_mib` = 在**最大**支持尺寸与时长下实测的峰值加少量余量。不得声明设备。
4. 模型调优值（尺寸、时长、fps、步数）是 `engine.py` 常量，而不是 `serve_options`。`serve_options` 只放运维设置；引擎读取每个选项时使用与 manifest 相同的默认值。
5. FlashHub 标签：`video-model`。`build.sources[]` 由 `pack` 写入，不要手写。
6. 其他所有规则：[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3。

输出目录：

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

## 10. 参考实现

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

### 10.4 `engine.py` （补全 TODO）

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

## 11. 验收清单（权威）

Manifest 与目录：

- [ ] 目录 = §9；无测试/文档/缓存/权重/示例媒体/构建脚本
- [ ] `format_version: 4`、`protocol_version: 1`；无 `variants`/`backends`/`entries`/顶层 `runtime`
- [ ] `entry.serve`：`kind: python`、`mode: engine`、`module: serve`、`attr: ServeEngine`
- [ ] `capabilities` = `["openai.videos"]`；`concurrency: 1`（除非 async 且显存足够 N 个）
- [ ] `pip` 包含 `imageio-ffmpeg`、`pillow`、`numpy` 与模型包；不包含 `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` 在最大尺寸 × 时长下实测
- [ ] `weights.revision`（及 `extra_weights.*.revision`）= 40 位十六进制 SHA
- [ ] `serve_options` 仅包含 `output_root` / `output_retention_sec` / `max_jobs`

引擎：

- [ ] `ServeEngine` 实现 `model_id`、`load`、`warmup`、`create_video`、`list_videos`、`get_video`、`download_video`、`delete_video`
- [ ] 渲染在 `create_video` 内完成；无后台线程/任务/队列
- [ ] 任务持久化在 `output_root` 下；`load()` 时把 `in_progress` 任务标记为 `failed`/`interrupted`
- [ ] id 为 `video_<32 位十六进制>`；格式错误的 id 抛 `KeyError`
- [ ] 校验错误在任务创建前抛 `HTTPException(400|413)`；未知 extras → `400`
- [ ] 生成失败返回已持久化的 `failed` 任务，`error.code = "generation_failed"`
- [ ] 任务中的 `seconds` 为字符串；`size` 为实际输出尺寸
- [ ] `list_videos` 最新在前；`download_video` 仅对 `completed` 生效；`delete_video` 拒绝 `in_progress`
- [ ] 无 `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` 通过

通过 flashserver 冒烟（`M` = 模型 id，基地址 `http://127.0.0.1:<port>`）：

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

- [ ] 错误：非法 `size`/`seconds` → 400；`"steps": 5`（未知扩展）→ 400；`input_reference: "https://…"` → 400；21 MiB 参考图 → 413
- [ ] 重启 flashserver（或等待空闲停止）后，`GET /v1/videos/$ID?model=$M` 仍返回已完成任务与内容
- [ ] OpenAI Python SDK：`client.videos.create(...)`、`client.videos.retrieve(id, extra_query={"model": M})`、`client.videos.download_content(id, extra_query={"model": M})` 均可通过网关使用

---

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、权重、发布
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) —— `ServeEngine`、能力、`/v1/videos` 宿主路由（§5.8）
- [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) —— 网关模型选择、租约、空闲停止
- [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md) —— 掩码引导的视频编辑（自定义路由）
