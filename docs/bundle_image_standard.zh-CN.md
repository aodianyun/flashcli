# 图像生成 Bundle 标准（OpenAI 兼容 `/v1/images/*`，format_version 4，engine 模式）

<p align="right"><a href="bundle_image_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充规范。** 通用 manifest、目录、entry、运行时、权重与发布规则仍以 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准（英文：[bundle_publish_standard.md](bundle_publish_standard.md)）。本文只补充图像生成特有要求。
>
> **宿主负责的服务行为。** engine 模式下，host 基础路由（health、models）、三个 `/v1/images/*` 路由、请求解析、鉴权、并发门控、响应组装与错误封装均由宿主负责，定义见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §3–§5.7。bundle 不得注册任何 `/v1/images*` 路由，只实现 `ServeEngine.generate_images`。
>
> **你需要生成代码。** 已拿到的 script 模式 bundle、Gradio/ComfyUI 工作流或自带 HTTP 层只能作为模型数学的参考；请丢弃它们，只生成本文描述的 engine 模式文件。
>
> **适用范围。** 通过标准 OpenAI Images API（`generations`、`edits`、`variations`）提供服务的文生图、图生图/局部重绘、图像变体模型。视频生成是另一套契约，见 [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md)。

一个 bundle 通过一套执行实现服务一个图像模型。§9 提供参考实现；§10 是权威清单。若其他文字与 §10 冲突，以 §10 为准。

---

## 0. 构建目标

| 宿主负责 | Bundle 负责 |
|---|---|
| flashserver 网关：模型选择、自动拉取、常驻启停、租约、放置 | 模型加载与生成 |
| `POST /v1/images/generations` 的 JSON 与 `POST /v1/images/{edits,variations}` 的 multipart 解析为 `ImageGenerationRequest` | `ServeEngine.generate_images()`——校验、生成 `n` 张图、编码 |
| 响应结构 `{created, data:[{url\|b64_json, revised_prompt?}], usage}`、`data:` URL 拼装 | 在 `ImageGenerationResult` 中返回编码后的图像字节与媒体类型 |
| 按路由的能力门控（`400 unsupported_capability`） | 请求字段与扩展字段校验（`400` / `413`） |
| 超出 `serve.concurrency` 槽位的推理队列（仅队列满时 `429 queue_full`）、错误封装 | — |

因此，一个图像 bundle 由 **manifest + `serve.py`（`ServeEngine`）+ `image_encode.py` + `engine.py`（模型数学）** 组成。没有任务存储，也没有需要持久化的请求状态；生成的图像内联返回。

---

## 1. 请求链路（先读）

```text
client ──► flashserver /v1/images/*           (go/internal/server: gateway.go)
             │ selects model, requires capability "openai.images.<route>", acquires a lease
             ▼
           child serve (host FastAPI)          (flashcli_bundle/infer/serve/protocols/openai_images.py)
             │ parses request, applies the inference gate
             ▼
           ServeEngine.generate_images         (this bundle)
```

| 公共路由 | Body | 能力 | 宿主 → 引擎 | 占用推理槽 |
|---|---|---|---|---|
| `POST /v1/images/generations` | JSON | `openai.images.generations` | `generate_images(mode="generate")` | 是 |
| `POST /v1/images/edits` | multipart | `openai.images.edits` | `generate_images(mode="edit")` | 是 |
| `POST /v1/images/variations` | multipart | `openai.images.variations` | `generate_images(mode="variation")` | 是 |

bundle 设计必须基于以下事实：

1. **`generations` 是网关 JSON 路由**（body 上限 32 MiB）。**`edits` 与 `variations` 是网关 multipart 路由**（默认上限 256 MiB，`Server.MaxUploadBytes`）。发往 `edits`/`variations` 的 JSON body 会被转发，但宿主表单解析找不到 `image` 部分，返回 `400 image is required`；请把它们视为仅支持 multipart。
2. **模型由 body `model` 选择**（JSON 字段或 multipart 字段）。缺少时网关返回 `400 model_required`。
3. **每个路由都在网关做能力门控。** manifest 未声明对应能力的路由返回 `400 unsupported_capability`，不会到达 bundle。只声明模型真正支持的模式（§8）。
4. **生成是同步的。** 网关租约和一个推理槽在整个调用期间（包括全部 `n` 张图）都被占用。没有后续查询路由，`generate_images` 返回后不得有任何工作继续进行。
5. 响应没有顶层 `model`，网关的 `model` 改写不生效。超过 32 MiB 的响应会原样流式透传（不会截断），但仍应通过 `MAX_N` 与尺寸列表约束响应大小。
6. **`/v1/images/*` 的其他子路径不是保留前缀：** 网关会把它们当作 bundle 自定义路由转发。即便如此，图像 bundle 也不得注册任何 `/v1/images*` 路径；非标准的图像操作属于单独的分类标准。

---

## 2. 硬性禁止项（完成前自查）

| # | 禁止 | 检查 |
|---|---|---|
| 1 | Bundle 自己持有 HTTP | `grep -n "uvicorn.run\|FastAPI(" *.py` → 0 |
| 2 | Bundle 声明路由或 `register_routes` | `grep -n "@app\.\|@router\.\|register_routes" *.py` → 0 |
| 3 | `generate_images` 返回后仍有后台工作 | 无 `threading.Thread`、`asyncio.create_task`、executor 或队列 |
| 4 | 把输出写到磁盘或返回文件/HTTP URL | `ImageGenerationResult.images` 只放编码后的 `bytes`；`data:` URL 由宿主拼装 |
| 5 | 读取宿主内部环境变量 | 无 `FLASHCLI_RUNTIME_ID`、`FLASHCLI_IN_BUNDLE_VENV`、`FLASHCLI_CHECKPOINT` 或宿主路径 |
| 6 | 自行选择设备 | 不写 `CUDA_VISIBLE_DEVICES`，不硬编码 GPU id；使用 `cuda` / 当前设备 |
| 7 | 自行加载 native 库 | 无 `ctypes` / `dlopen` |
| 8 | 打包权重或示例媒体 | 目录中没有 |
| 9 | 旧版 manifest 结构 | 无 `variants` / `backends` / `entries` / 顶层 `runtime` / `format_version: 3` |
| 10 | 在 `pip` 中声明平台包 | 无 `flashcli-bundle`、`fastapi`、`uvicorn`、`python-multipart`（由 `flashcli-bundle[infer]` 安装） |
| 11 | 可变的权重 revision | 只能是完整 40 位十六进制 commit SHA |
| 12 | 拉取远程媒体 | `extras` 中的图像 URL/路径按未知参数拒绝，绝不下载（§4.2） |
| 13 | 静默忽略字段 | 标准字段的不支持取值与未知 extras → `400` |

---

## 3. 执行模型：同步、无状态

`generate_images` 是唯一的引擎调用。它必须：

1. 在接触 GPU **之前**完整校验请求，并抛出 `HTTPException(400|413)`；
2. 在同一次调用内生成 `n` 张图（默认逐张生成，§7）；
3. 对每张图编码（§6），并返回一个 `ImageGenerationResult`。

由此带来的结果（均为预期行为）：

- 租约与推理槽覆盖整个请求，调度器不会在生成过程中空闲停止或驱逐模型，显存核算保持正确。
- 超出 `serve.concurrency` 槽位的并发请求进入 serve host 的 FIFO 推理队列（上限 `FLASHCLI_SERVE_QUEUE_MAX`，默认 16；仅队列满时返回 `429 queue_full` 与 `Retry-After: 5`）。不要在生成外再加锁。
- 客户端断开连接不会取消生成，结果被丢弃，之后也无法再取回。
- 任何从 `generate_images` 抛出的异常（包括 CUDA OOM）都会变成 `500 {"detail": "image generation failed: …"}`。不存在部分结果：要么返回全部 `n` 张图，要么请求失败。

`serve.concurrency` 保持 `1`，除非引擎真正是 async 的，且显存足够在 `MAX_N` × 最大尺寸下同时处理 `N` 个请求（见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §4）。

---

## 4. 请求契约（`generate_images`）

```python
from flashcli_bundle.protocol import ImageGenerationRequest, ImageGenerationResult
# ImageGenerationRequest(prompt: str, model: str = "", mode: str = "generate",
#                        n: int = 1, size: str = "1024x1024", quality: str = "auto",
#                        style: str | None = None, response_format: str = "url",
#                        images: list[bytes] = [], mask: bytes | None = None,
#                        extras: dict = {})
```

宿主如何填充：

| 字段 | `generations`（JSON） | `edits` / `variations`（multipart） |
|---|---|---|
| `prompt` | `body["prompt"]`；缺失或为空 → 宿主 `400` | 表单 `prompt`；`edit` 必填（宿主 `400`），`variation` 缺失时为 `""` |
| `model` | `str(body["model"])` | 表单 `model` |
| `mode` | `"generate"` | `"edit"` / `"variation"` |
| `n` | `int(body["n"])`，默认 `1`；非整数 → 宿主 `400` | 同左 |
| `size` | `str(body["size"])`，**默认 `"1024x1024"`** | 同左 |
| `quality` | 默认 `"auto"` | 同左 |
| `style` | 原样的 `body["style"]`（任意 JSON 类型）或 `None` | 表单 `style` 或 `None` |
| `response_format` | 默认 `"url"`；**宿主不校验** | 同左 |
| `images` | `[]` | 所有 `image` / `image[]` 文件部分，按顺序；没有 → 宿主 `400` |
| `mask` | `None` | 第一个 `mask` 文件部分，或 `None` |
| `extras` | 其余所有键，保留原 JSON 类型（**包括 `null` 值**） | 其余所有**非文件**部分，均为 `str`；其他文件部分被丢弃 |

由于宿主会在缺少 `size` 时填入 `"1024x1024"`，bundle 无法区分省略的尺寸与显式指定的尺寸。因此每个图像 bundle 都必须支持 `1024x1024`（§7）。

### 4.1 标准字段

| 字段 | 规则 |
|---|---|
| `mode` | 必须在 `engine.MODES` 中 → 否则 `400`（防御性检查；网关已对未声明的路由做门控） |
| `prompt` | `generate`/`edit`：必填，strip 后非空，≤ `MAX_PROMPT_CHARS`（默认 4000）。`variation`：必须为空，除非模型文档声明支持文本引导的变体 → 否则 `400` |
| `model` | 不透明值。绝不与 `model_id` 比对校验 （见 `bundle_publish_standard.zh-CN.md` §4.3.1） |
| `n` | `1 ≤ n ≤ engine.MAX_N` → 否则 `400` |
| `size` | `"auto"` → `SUPPORTED_SIZES[0]`。否则必须是 `SUPPORTED_SIZES` 中的 `<width>x<height>` → 否则 `400` 并列出允许值 |
| `quality` | `auto` \| `low` \| `medium` \| `high`；DALL·E 别名 `standard` = `medium`、`hd` = `high` → 否则 `400`。映射到步数预设（§7）；显式的 `num_inference_steps` 优先 |
| `style` | 只能是 `None`；任何取值 → `400`，除非模型文档声明支持风格 |
| `response_format` | `url` \| `b64_json` → 否则 `400`。`url` 是宿主拼装的 `data:<media_type>;base64,…` URI |

### 4.2 标准扩展字段（`extras`）

所有图像 bundle 都使用这些名称；不支持某项的模型以 `400` 拒绝。`null` 值视为未提供。

| 键 | 类型 | 含义 |
|---|---|---|
| `negative_prompt` | string | 负向条件；≤ 4000 字符；`SUPPORTS_NEGATIVE_PROMPT` 为 false 时 `400` |
| `seed` | int | `0 ≤ seed < 2**32`。第 `i` 张图使用 `(seed + i) % 2**32`。未提供 → 每个请求随机 seed |
| `num_inference_steps` | int | 在 `RANGES["num_inference_steps"]` 范围内；覆盖 `quality` |
| `guidance_scale` | float | 在 `RANGES["guidance_scale"]` 范围内 |
| `strength` | float | 仅 `edit`（图生图去噪强度），在 `RANGES["strength"]` 范围内；其他模式 → `400` |
| `output_format` | string | `png`（默认）\| `jpeg` \| `webp`（OpenAI `gpt-image` 字段） |
| `output_compression` | int | `jpeg`/`webp` 的编码质量 `0–100`（默认 `100`）；配合 `png` → `400` |
| `user` | string | OpenAI 终端用户标记；接受并忽略 |

规则：把 `str` 转为 `int`/`float`（multipart 发送的都是字符串），超出范围 → `400`。**未知 `extras` 键 → `400 "unsupported parameter: <key>"`**——这同样会拒绝 `stream`、`background`、`moderation`、`partial_images`、图像 URL 字段以及拼写错误。模型特有扩展只有在 bundle `README.md` 中写明并加入允许集合后才可使用。

### 4.3 输入图像与掩码（`edit`、`variation`）

- 任一 `images[i]` 或 `mask` > `MAX_IMAGE_BYTES`（默认 20 MiB）→ `413`。无法解码，或像素数超过 `MAX_INPUT_PIXELS`（默认 `4096*4096`）→ `400`。
- `len(images) > engine.MAX_INPUT_IMAGES` → `400`。
- 输入图像转换为 RGB。由引擎把它们缩放/裁剪到目标 `size`。
- `mask` 遵循 OpenAI 语义：带 alpha 通道的 PNG，尺寸与 `images[0]` 相同；**完全透明的像素（`alpha == 0`）是需要重绘的区域**。无 alpha 通道、尺寸不符、`mode != "edit"` 或 `SUPPORTS_MASK` 为 false → `400`。`serve.py` 把它转换为 `L` 掩码，`255` = 重绘。
- 图像只接受以上传文件部分提交。不从远程拉取，也不因请求访问文件系统。

### 4.4 错误

| 情况 | 抛出 | 客户端收到 |
|---|---|---|
| 字段或扩展无效/不支持 | `HTTPException(400, "…")` | `400` + `{"error": {…, "type": "invalid_request_error"}}` |
| 输入图像或掩码过大 | `HTTPException(413, "…")` | `413` + `{"error": {…, "code": "request_too_large"}}` |
| 其他任何从 `generate_images` 抛出的异常 | — | `500` + `{"error": {…}}`，消息固定（详情只进日志） |
| 返回值不是 `ImageGenerationResult` | （宿主） | `500` |
| 推理槽忙 | （宿主） | 进入宿主 FIFO 队列；队列满时 `429 queue_full`，`Retry-After: 5` |
| 路由能力未声明 | （网关） | `400 unsupported_capability` |
| 缺少 `model` | （网关） | `400 model_required` |

`detail` 使用纯字符串；宿主统一渲染唯一的 OpenAI 错误信封。不要另造一套错误封装。

---

## 5. 结果契约

```python
ImageGenerationResult(
    images=[b"<png bytes>", ...],     # exactly n items, encoded bytes, request order
    response_format=req.response_format,
    media_type="image/png",           # matches output_format
    revised_prompt=None,              # set only if the model rewrites the prompt
    usage={},
)
```

宿主把它转换成 OpenAI 响应：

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

| 字段 | 规则 |
|---|---|
| `images` | 只能是 `bytes`，`len == n`，每张图恰好是请求的 `WxH`。绝不返回 `str`（宿主会不加检查地原样透传） |
| `media_type` | `image/png` \| `image/jpeg` \| `image/webp`，与编码字节一致；用于 `url` 的 data URI |
| `response_format` | 回显校验后的请求值 |
| `revised_prompt` | 为 `None`，除非模型确实改写了 prompt（例如使用 prompt 增强 LLM）；作用于每一项 |
| `usage` | `{}`。不要虚构 OpenAI token 计数 |

---

## 6. 输出编码（`image_encode.py`）

- 只用 Pillow（不依赖系统工具），使 `system.requires` 保持为空。
- `png`（默认）：无损；若引擎返回 `RGBA` 则保留 alpha 通道。
- `jpeg`：转换为 RGB，`quality = clamp(output_compression, 1, 95)`。
- `webp`：`quality = output_compression`（`100` = 最佳）。
- 不要在图像元数据中嵌入 prompt、seed 或其他请求数据。
- 编码在内存中完成；不向磁盘写任何请求输出。

---

## 7. `engine.py` 契约（唯一的模型相关文件）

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

- `serve.py` 对每张图调用一次 `generate()`，seed 为 `seed + i`。这样峰值显存与 `n` 无关。只有在 `min_vram_mib` 按 `MAX_N` × 最大尺寸实测、且相同 seed 下输出与逐张生成一致时，才允许在引擎内部批处理。
- 模型的尺寸约束（例如必须是 16 的倍数）体现在 `SUPPORTED_SIZES` 中，不要静默修正。
- 这里不放 HTTP、编码或文件逻辑；失败时抛普通异常。
- 设备：只用默认 CUDA 设备。放置由 flashserver 负责。

---

## 8. Manifest 要求（图像相关）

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

规则：

1. `capabilities` 只包含 `openai.images.*` ID，与 `engine.MODES` 一一对应：`generate` ↔ `openai.images.generations`，`edit` ↔ `openai.images.edits`，`variation` ↔ `openai.images.variations`。绝不添加 chat 能力（那会要求实现 `chat`/`chat_stream`）。
2. 同步引擎使用 `concurrency: 1`；门控由宿主负责。
3. `resources.min_vram_mib` = 在**最大**支持尺寸下（`edit` 还需加上 `MAX_INPUT_IMAGES` 张输入）实测的峰值，再加少量余量。绝不声明设备。
4. 模型调优参数（尺寸、步数、guidance、`MAX_N`）是 `engine.py` 常量，不是 `serve_options`。图像 bundle 通常没有 `serve_options`；只有真正的运维设置才添加，且引擎读取时使用与 manifest 相同的默认值。
5. FlashHub 标签：`image-model`。`build.sources[]` 由 `pack` 写入，绝不手写。
6. 其他所有规则：[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3。

输出目录：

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

## 9. 参考实现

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

### 9.3 `engine.py`（补全 TODO）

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

## 10. 验收清单（权威）

Manifest 与目录：

- [ ] 目录 = §8；无测试/文档/缓存/权重/示例媒体/构建脚本
- [ ] `format_version: 4`、`protocol_version: 1`；无 `variants`/`backends`/`entries`/顶层 `runtime`
- [ ] `entry.serve`：`kind: python`、`mode: engine`、`module: serve`、`attr: ServeEngine`
- [ ] `capabilities` = 与 `engine.MODES` 一致的 `openai.images.*` ID；`concurrency: 1`（除非 async 且显存足够 N 个）
- [ ] `pip` 包含 `pillow`、`numpy` 与模型包；不包含 `flashcli-bundle`/`fastapi`/`uvicorn`/`python-multipart`
- [ ] `resources.min_vram_mib` 在最大尺寸下实测（`edit` 含最大输入图像数）
- [ ] `weights.revision`（及 `extra_weights.*.revision`）= 40 位十六进制 SHA
- [ ] `serve_options` 中没有模型调优参数

引擎：

- [ ] `ServeEngine` 实现 `model_id`、`load`、`warmup`、`generate_images`
- [ ] `SUPPORTED_SIZES` 包含 `1024x1024`；`size: "auto"` 映射到 `SUPPORTED_SIZES[0]`
- [ ] 校验错误在 GPU 工作前抛 `HTTPException(400|413)`；未知 extras → `400`；`null` extras 被忽略
- [ ] `quality`、`style`、`response_format`、`n`、`output_format` 按 §4.1–§4.2 校验
- [ ] `mask` 使用 alpha 语义（透明 = 重绘），且尺寸必须与图像一致
- [ ] 返回恰好 `n` 张请求尺寸的编码 `bytes` 图像；`media_type` 与 `output_format` 一致
- [ ] 相同 `seed` + 相同请求 → 相同图像；第 `i` 张使用 `seed + i`
- [ ] 无后台工作、不写文件、不返回 URL
- [ ] 无 `uvicorn` / `FastAPI(` / `@app.` / `register_routes` / `ctypes` / `CUDA_VISIBLE_DEVICES`
- [ ] `flashcli bundle validate <tree>` 通过

通过 flashserver 冒烟（`M` = 模型 id，基地址 `http://127.0.0.1:<port>`）：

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

- [ ] 错误：不支持的 `size` → 400；`"steps": 5`（未知 extra）→ 400；`n` = 0 或 `MAX_N + 1` → 400；`"style":"vivid"` → 400；`"response_format":"png"` → 400；21 MiB `image` → 413；尺寸不同或无 alpha 的 mask → 400
- [ ] 未声明能力的路由 → 网关 `400 unsupported_capability`
- [ ] 两次相同且 `"seed":7` 的请求返回逐字节相同的 PNG
- [ ] OpenAI Python SDK：`client.images.generate(model=M, prompt=..., response_format="b64_json", extra_body={"seed": 7})` 与 `client.images.edit(model=M, image=open("in.png","rb"), mask=open("mask.png","rb"), prompt=...)` 可通过网关正常工作

---

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) — manifest、目录、权重、发布
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) — `ServeEngine`、能力、`/v1/images/*` 宿主路由（§5.7）
- [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) — 网关模型选择、租约、空闲停止
- [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) — 视频生成（`/v1/videos`）
