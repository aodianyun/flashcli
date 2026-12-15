# Bundle serve 协议对接（OpenAI + Anthropic）

<p align="right"><a href="bundle_serve_protocols.md">English</a> · <strong>简体中文</strong></p>

**范围：Python `serve` 入口的 `engine` 模式（`ServeEngine`）。** 只有该模式由 host 拥有
HTTP/WebSocket 接口，并按 `serve.capabilities` 挂载 OpenAI/Anthropic 路由及已文档化的
扩展 job 路由。其他 serve 入口形式由 bundle 自行接管服务；见 [§1](#1-集成模式先读这里)。

Manifest、目录与发布规则见
[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)；entry 后端见
[bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)。

## 1. 集成模式（先读这里）

`entry.serve` 可以是 Python 或 native，Python 又分 `engine`/`script`。只有
**Python + engine** 才获得本文描述的 host 自有协议面。

| `entry.serve` | Host HTTP/WS 服务 | 谁实现 OpenAI/Anthropic + 扩展 job | `serve.capabilities` |
|---------------|-------------------|--------------------------|----------------------|
| `kind:"python"`、`mode:"engine"` | Host（`build_app` + uvicorn） | Host 路由 + `ServeEngine` 方法 | **有效；本文范围** |
| `kind:"python"`、`mode:"script"` | 无（bundle 自行启动） | Bundle `main(argv)` | 非法 |
| `kind:"native-exec"`、`transport:"http"` | 无（host 仅监管） | Bundle 进程端点 | 不适用 |
| `kind:"native-exec"`、`transport:"stdio"` | — | serve 尚未实现 | 不适用 |
| `kind:"native-abi"` | — | serve 尚未实现 | 不适用 |

**Engine 模式（本文）。** Host 加载 `ServeEngine`，调用 `load`/`warmup`，构建 FastAPI
应用，并按能力挂载路由。`/health` 与模型端点为 host 自有。

**Script 模式由 bundle 全接管。** Host 只准备 bundle/权重、注入
`FLASHCLI_CHECKPOINT` / `FLASHCLI_BUNDLE_ROOT` / `FLASHCLI_PRESET`（manifest 声明 `runtime_cache` 时还注入 `FLASHCLI_CACHE_DIR` / `FLASHCLI_CACHE_CAPACITY_BYTES`），并把剩余 argv
（含 `--host`/`--port`）透传给 `main(argv)`。脚本必须自行启动并拥有 HTTP 服务、路由、
SSE/WS、鉴权、错误、`/health` 和模型端点。Host 不会挂载 `/health`、`/v1/models`、
OpenAI/Anthropic 路由或扩展 job 路由。`serve.capabilities` 在 script 模式下非法（`bundle validate`
会拒绝），`serve_options` 仅为文档说明。

**Native serve。** `native-exec` + `transport:"http"` 由 host 启动、等待 ready、随后监管；
host 打印 bundle 端点且不做反向代理，协议完全由 bundle 拥有。`native-exec` stdio 与
`native-abi` 的 serve 尚未实现。

本文以下内容**仅描述 Python engine 模式**。

### 1.1 分类补充规范

LLM、ASR、TTS、OCR、音频分离、音频生成、音乐生成、图像生成、视频生成、视频擦除 bundle 还有额外的服务要求，需同时遵循对应分类规范：

- [bundle_llm_standard.zh-CN.md](bundle_llm_standard.zh-CN.md)
- [bundle_asr_standard.zh-CN.md](bundle_asr_standard.zh-CN.md)
- [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md)
- [bundle_ocr_standard.zh-CN.md](bundle_ocr_standard.zh-CN.md)
- [bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md)
- [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md)
- [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md)
- [bundle_image_standard.zh-CN.md](bundle_image_standard.zh-CN.md)
- [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md)
- [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md)

这些分类可通过 `register_routes` 暴露原生路由（如 `/v1/ocr*`、`/v1/audio/spec`、`/v1/audio/separations`、`/v1/video/erase*`）。flashserver `/v1` 网关会把这些自定义路径和方法透传到模型 serve 端点，不需要网关侧逐路由白名单。

### 1.2 自定义路径与模型选择

host 拥有 `GET /health`、`GET /v1/models`、`GET /v1/models/{id}`，以及 `serve.capabilities` 启用的全部标准 OpenAI/Anthropic 路由：chat、completions、responses（含 job 子路由）、embeddings、moderations、audio、images、videos（含 job 子路由）、messages、`count_tokens`、realtime。这些路由按 capability 门控。

host 还拥有已文档化的通用扩展 job API `openai.audios` 与 `openai.music`（`/v1/audios*`、`/v1/music*`；§5.8.1）。它们之所以由 host 拥有，是因为具有统一、与模型无关的 job 形状；准入规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §4.1，所有分类/模型语义仍由 bundle 音频/音乐规范负责。

`/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*` 这些前缀还额外是**保留命名空间**：其中的未知路径由 host 返回 `404`/`405`，永远不会当作 custom path。

其他 `/v1/*` 路径才是 **custom path**，会透传到所选模型的 serve 端点。custom path 不做 capability 门控，由 bundle 的 `register_routes` 决定是否存在。

网关是多模型服务，自定义请求必须选择 resident 模型：

- JSON/multipart body 中有 `model` 字段时，用该值选择模型（FlashHub `namespace/model` id）；
- 否则通过 query 选择：`?model=<model>`（GET/DELETE，以及像音频分离这种 body 故意不带 `model` 的 POST）。

网关解析 resident 模型后，在转发前去掉 `model` query，路径和 body 保持不变。body/form 中的 `model` 值会按请求原样转发，bundle 必须把它当作不透明字段，不能用 `model_id` 校验它。直连 `flashcli serve` 会忽略该 query。前端/路由矩阵见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §4.3.1。

### 1.3 engine 模式默认能力（host 持有）

engine 模式下 host 始终提供以下能力；bundle 不实现，分类规范应链接到这里而不是重复。

| 范围 | host 提供 |
|---|---|
| 基础路由 | `GET /health`、`GET /v1/models`、`GET /v1/models/{id}` |
| 能力路由 | 由 `serve.capabilities` 开启的 OpenAI/Anthropic 路由及已文档化的扩展 job 路由（chat、completions、responses、embeddings、moderations、audio、images、videos、audios、music、realtime） |
| 请求处理 | JSON/multipart 解析与校验、SSE/WebSocket 传输、OpenAI/Anthropic 错误信封、请求日志 |
| 访问控制 | 配置后的 token/鉴权、能力门、模型选择 |
| 并发 | `serve.concurrency` 推理槽（默认 `1`）；`N > 1` 时同步 gated 方法被拒绝 |
| Engine 接口 | `model_id`、`load(checkpoint, preset, **options)`、`warmup(spec)`、§4 的能力方法，以及可选的 `register_routes(app)` |

`serve.capabilities` 缺省保持 legacy `["openai.chat"]`；`[]` 不暴露推理路由。`register_routes(app)` 自定义路由挂载在 host 路由之前并保持优先级（§1.2 中列出的 host 保留路由 `/health`、`/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*` 除外，bundle 不得注册）；它们不替代 host 持有的 health/model/基础路由。bundle 在保留路径上注册的路由会在启动时被移除并打印一条 warning（兼容旧 bundle），而不是启动失败，因此 `/health` 始终返回 host 准入快照。各能力的精确请求字段见 §5。

bundle 可通过 `register_routes` 注册标准路径来**覆盖** host 默认路由（例如 OCR 的 chat/responses 加 `ocr` 扩展、ASR 的转写返回更丰富形状、视频 chat/responses 加 `erase` 扩展）。覆盖路由自行负责该路径的请求解析、SSE 和错误形状；host 的鉴权/日志中间件仍然生效。host 基础路由仍由 host 持有。§1.2 中的 host 保留路由不可覆盖，bundle 不得注册它们。

**门控分类由路径决定，与注册方式无关。** 被覆盖的标准路径自动保留该标准路由的分类；host 会为请求（或整个 SSE 流）持有槽位。custom path 默认不占槽，除非 `register_routes` 返回 `(method, path)` 或 `(method, path, hold)` 元组来声明它；`hold` 为 `request`（默认）或 `job`。`request` 路由由 host 按 HTTP 请求门控；`job` 路由由 bundle worker 从 create handler 调用 `app.state.inference_gate.submit_background(request_id, coro_factory)` 提交：它同步预留队列位置，在接纳 job 之前抛出 `GpuQueueFullError` 或 `GpuBusyError`，并返回一个必须被 await 或保留的 `asyncio.Task`；后台 job 按 FIFO 等待，没有 busy 超时。create handler 必须把这两个异常翻译成 `429 queue_full` / `429 rate_limit_exceeded`（bundle 自定义路由没有 host 全局异常处理）；不要让它们变成 `500`。声明会在启动时校验：声明了但未注册会导致 serve 启动失败。声明必须是注册为 `APIRoute` 的字面路径：路径模板（`{...}`）、通配符以及挂在 `Mount` 下的路由都会在启动时被拒绝，因为门控是按 `(method, path)` 做字面匹配。只有提交方法（通常是 `POST`）占槽；状态、列表、下载、取消都不占槽。已被 host 门控的路由不得为自己的工作调用 `inference_gate.acquire`/`run` 或 `common.chat_once`/`call_engine`：host 已经持有槽位，第二次获取在槽位繁忙时会自锁。

错误信封按协议区分：**OpenAI 路由（chat/completions/responses/embeddings/images/moderations/videos/audio/audios/music）统一返回顶层 `{"error": {"message", "type", "param", "code"}}`**；Anthropic 路由保持 Anthropic 的错误形状（`{"type": "error", "error": {"type", "message"}}`）；`register_routes` 自定义路由自行决定错误形状。

- `type` 仅三种：`invalid_request_error`（4xx）、`rate_limit_error`（429）、`server_error`（5xx）。
- 请求体不是 JSON 对象（空 body / 数组 / `null` / 非法 JSON）→ `400`，**`code: null`、`param: null`** —— 这正是 OpenAI 对无法解析的 body 的返回 —— **不再是 FastAPI 的 `422 {"detail": [...]}`**，且**不回显**请求体中的 `input`。这只覆盖 body 解析；对合法 JSON 的路由级校验会返回各自的 code，并可能带上 `param`。
- `500` 消息是固定文案，不含异常文本、路径或 traceback；详情只进日志。
- 每个响应（含 `4xx`/`5xx`）都带 `X-Request-ID`，与日志中的 id 一致。
- 推理槽位被占时返回 `429`（`type: rate_limit_error`；等待超时为 `code: rate_limit_exceeded`，有界队列已满为 `code: queue_full`；带 `Retry-After`）。这是对 OpenAI 过载信号（`503 service_unavailable_error` / `server_is_overloaded`）的**有意偏离**：`429` 让 SDK 抛出 `RateLimitError`，调用方可以直接重试，而不是看到 `InternalServerError`。
- 已声明但本宿主尚未实现的端点返回 `501`，`type: server_error`，`code: not_implemented`（计划中的能力为 `capability_not_implemented`）。

## 2. 职责归属（engine 模式）

| 层 | 负责 |
|----|------|
| Host | HTTP/WS 路由、请求解析、SSE/WS 传输、能力门控、`serve.concurrency` 推理槽位（默认 1）、请求日志、协议错误转换 |
| Bundle `ServeEngine` | 权重、chat template、工具/推理解析、解码、模型专属扩展 |
| `register_routes(app)` | 可选自定义路由；挂在 host 路由之前并保持优先 |

Engine 模式下 bundle 不得自行启动 `uvicorn`/`FastAPI` 服务。

**事件循环规则。** `async def` handler 运行在 host 的服务端事件循环上；普通 `def` handler 由 Starlette 放到线程池执行。不得在 `async def` 中阻塞服务端事件循环：`register_routes` 覆盖路由或自定义路由中的同步推理、解码、文件转换或阻塞式锁等待，必须 offload 到工作线程（`run_in_threadpool` / `asyncio.to_thread`）或实现为非阻塞的 async 工作；`hold` 为 `job` 的 custom 路由应通过 `app.state.inference_gate.submit_background` 提交工作。host 已为它门控的路由提供有界准入（§4），不要再叠加一层无界 gate；如果 handler 内部需要加锁，锁等待必须有界，并返回该路由文档化的 `429` busy 响应，而不是无限期占用请求。已被 host 门控的路由不得为自己的工作调用 `inference_gate.acquire`/`run` 或 `common.chat_once`/`call_engine`，因为 host 已经持有它的槽位：第二次获取在槽位繁忙时会自锁。阻塞的 `async def` handler 会同时阻塞 `/health`、`/v1/models` 以及同一 serve 进程内的所有其他路由；阻塞的 `def` handler 可能耗尽共享线程池。host 自有的门控路由已满足该规则：受门控的 engine 调用和 host 后台任务运行在专用 inference loop 上，HTTP handler 只 await 结果。元数据方法（`count_tokens`、job 的 list/get/download/delete）由 host 直接在服务端事件循环上调用，必须保持轻量、非阻塞。

## 3. 能力声明（engine 模式）

```json
"entry": {
  "serve": {
    "kind": "python",
    "module": "serve",
    "attr": "ServeEngine",
    "mode": "engine",
    "capabilities": ["openai.chat", "anthropic.messages"],
    "concurrency": 1
  }
}
```

| 规则 | 行为 |
|------|------|
| 缺省 `capabilities` | 兼容默认：`["openai.chat"]` |
| `capabilities: []` | 仅保留 `/health`、`/v1/models`、`/v1/models/{id}` |
| 缺省 `concurrency` | `1`（同一时间一个 host 自有推理调用） |
| `concurrency: N` | 最多 `N` 个并发推理调用；`N >= 1`。`N > 1` 要求受门控方法为异步；同步方法会被拒绝 |
| 非 python 或非 engine serve | `capabilities` / `concurrency` 非法 |
| 未知或重复 ID | `bundle validate` 失败 |
| 已声明但 host 未实现 | HTTP `501`（`capability_not_implemented`） |
| `--host` / `--port` | 由 host 提供；禁止在 `serve_options` 声明 `ip`/`host`/`port` |

### 能力 → 端点 → engine 方法

| 能力 | 端点 | Engine 方法 |
|------|------|-------------|
| `openai.chat` | `POST /v1/chat/completions` | `chat` / `chat_stream` |
| `openai.completions` | `POST /v1/completions` | `chat` / `chat_stream` |
| `openai.responses` | `POST /v1/responses`；`GET/DELETE /v1/responses/{id}`；`POST /v1/responses/{id}/cancel` | `chat` / `chat_stream` |
| `openai.embeddings` | `POST /v1/embeddings` | `embed` |
| `openai.moderations` | `POST /v1/moderations` | `moderate` |
| `openai.audio.transcriptions` | `POST /v1/audio/transcriptions` | `transcribe(task="transcribe")` |
| `openai.audio.translations` | `POST /v1/audio/translations` | `transcribe(task="translate")` |
| `openai.audio.speech` | `POST /v1/audio/speech` | `speech` |
| `openai.images.generations` | `POST /v1/images/generations` | `generate_images(mode="generate")` |
| `openai.images.edits` | `POST /v1/images/edits` | `generate_images(mode="edit")` |
| `openai.images.variations` | `POST /v1/images/variations` | `generate_images(mode="variation")` |
| `openai.videos` | `GET/POST /v1/videos`；`GET/DELETE /v1/videos/{id}`；`GET /v1/videos/{id}/content` | `create_video` / `list_videos` / `get_video` / `download_video` / `delete_video` |
| `openai.audios` | `GET/POST /v1/audios`；`GET/DELETE /v1/audios/{id}`；`GET /v1/audios/{id}/content` | `create_audio` / `list_audios` / `get_audio` / `download_audio` / `delete_audio` |
| `openai.music` | `GET/POST /v1/music`；`GET/DELETE /v1/music/{id}`；`GET /v1/music/{id}/content` | `create_music` / `list_music` / `get_music` / `download_music` / `delete_music` |
| `openai.realtime` | `WS /v1/realtime` | `realtime_session`（可选） |
| `anthropic.messages` | `POST /v1/messages` | `chat` / `chat_stream` |
| `anthropic.count_tokens` | `POST /v1/messages/count_tokens` | `count_tokens` |
| `anthropic.models` | `GET /v1/models`（带 `anthropic-version`）；`GET /v1/models/{id}` | `model_id` |

Engine 模式下 `/health`、`GET /v1/models`、`GET /v1/models/{id}` 始终可用。
`/health` 还报告 flashserver 使用的准入快照：`state`（`idle`/`busy`/`draining`）、
`idle`、`in_flight_requests`（除 `/health`、`/v1/models*`、`/__flashcli/drain`
和 `/__flashcli/resume` 外的所有 HTTP 请求 + 打开的 realtime WebSocket 连接，
包括不占槽的请求）、
`active_tasks`（running 的门控任务）、`queue_depth`（等待中的任务，含已接纳的后台 job）、
`queue_max`、当前的 `inference_busy`/holder，以及 `gated_routes`（request 级
`{method, path}` 集合）。`POST /__flashcli/drain` 停止接受新请求并等待在途工作完成
（HTTP 返回 `503`，WebSocket 在握手后以关闭码 `1013` 关闭）；`POST /__flashcli/resume` 取消 drain。
`POST /__flashcli/drain?wait=1&timeout_ms=<N>`（默认 `5000`，上限 60 秒）会等待
host 变为 idle 或超时，并返回当前准入快照加 `"drained": true|false`；不带 `wait=1`
时立即返回旧的 `{"status":"draining"}`，保持旧客户端和旧 host 兼容。同样的计数会放在 `X-Flashcli-*` 响应头中，
网关无需轮询即可 fast-fail 队满；响应头描述当前响应结束后的状态，元数据/控制类豁免路径
返回当前计数。

声明能力时必须实现该能力对应的所有 engine 方法。具体来说，`openai.videos`
需要 `create_video`、`list_videos`、`get_video`、`download_video`、
`delete_video`；`openai.audios` 与 `openai.music` 同样需要各自的五个 job 方法；三个 image 能力都需要 `generate_images`；audio 需要
`transcribe` / `speech`；`anthropic.count_tokens` 需要 `count_tokens`。这些在
engine 加载时检查。

## 4. `ServeEngine` 契约（engine 模式）

始终必需：

```python
class ServeEngine:
    model_id: str
    def load(self, checkpoint: Path, preset: Preset, **options) -> None: ...
    def warmup(self, spec: str | None) -> None: ...
```

所有门控路由共用一个有界 FIFO 任务队列和一个由 `serve.concurrency` 决定大小的门限：
host 自有路由、通过 `register_routes` 覆盖的标准路由，以及 bundle 声明为 gated 的 custom 路由。
能立即开始的任务直接占槽；否则按 FIFO 等待（只占队列位置，不占槽位）。`FLASHCLI_SERVE_QUEUE_MAX`
（默认 `16`；`0` = 不限制）限制等待者数量，
`FLASHCLI_SERVE_BUSY_TIMEOUT_SEC`（默认 `30`；`0` = 立即拒绝）限制同步等待时间；队满返回 `429 queue_full`，等待超时返回
`429 rate_limit_exceeded`，都带 `Retry-After: 5`。所有门控路由（包括被覆盖的
`/v1/chat/completions`）的队满都返回 `queue_full`。`N > 1` 时异步引擎方法可以重叠执行。

### 并发要求（`serve.concurrency > 1`）

只有异步引擎方法会重叠。声明 `N > 1` 的 bundle 必须：

- chat 能力实现 `chat_async` / `chat_stream_async`，其它能力使用 `async def`
  实现 `embed`、`moderate`、`transcribe`、`speech`、`generate_images` 及所声明的
  视频/音频/音乐 job 方法；
- 支持重叠请求与流：不能假设同时只有一个请求，每请求状态相互独立，并为 `N`
  个调用准备足够的 GPU 显存 / KV cache；
- `load` / `warmup` 不在门限内（host 只调用一次）；
- 只有 `create_video` / `create_audio` / `create_music` 调用占门限；引擎自己的后台渲染在门限之外。

受门控的同步方法在 `N > 1` 时会被拒绝；同步引擎请使用 `N = 1`。`N` 个槽位都占用时，请求按
`FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` 等待，或返回 `429` + `Retry-After`（`code: rate_limit_exceeded`）。

### 各 API 的并发行为

`N > 1` 的 async 方法要求针对的是已声明能力所要求的 engine 方法，而不是 `register_routes` handler。通过 `register_routes` 覆盖的标准路由，以及 bundle 声明为 gated 的 custom 路由，仍由 host 门控；未声明的 custom 路由由 bundle 自行管理。无论哪种情况，handler 都必须遵守 §2 的事件循环规则，并且不得再叠加一层无界 gate。

门限是**每个 serve 进程**独立。单个请求内部的 `n`、prompt 数组等仍是串行；
`concurrency` 只让不同请求重叠。

| API | 占用推理槽位 | 异步方法 | 说明 |
|-----|--------------|----------|------|
| `/health`、`/v1/models`、`/v1/models/{id}` | 否 | — | 始终可用 |
| `POST /v1/chat/completions` | 是 | `chat_async` / `chat_stream_async` | 请求或整个 SSE 流期间占槽位；`n` 个 choice 串行 |
| `POST /v1/completions` | 是 | `chat_async` / `chat_stream_async` | 单个请求内 prompt × `n` 串行 |
| `POST /v1/responses` | 是 | `chat_async` / `chat_stream_async` | 流式请求占槽位；后台响应运行期间占槽位 |
| `POST /v1/messages` | 是 | `chat_async` / `chat_stream_async` | Anthropic SSE 期间占槽位 |
| `POST /v1/embeddings` | 是 | `embed` | 每请求一次引擎调用 |
| `POST /v1/moderations` | 是 | `moderate` | 每请求一次引擎调用 |
| `POST /v1/audio/transcriptions` / `translations` | 是 | `transcribe` | 每请求一次引擎调用 |
| `POST /v1/audio/speech` | 是 | `speech` | 每请求一次引擎调用 |
| `POST /v1/images/*` | 是 | `generate_images` | 每请求一次引擎调用；`n` 由引擎处理 |
| `POST /v1/videos` | 是 | `create_video` | 只有 create 调用占槽位 |
| `GET/DELETE /v1/videos*`、`/v1/videos/{id}/content` | 否 | — | 任务元数据/下载；引擎后台渲染不在门限内 |
| `POST /v1/audios`、`POST /v1/music` | 是 | `create_audio` / `create_music` | 只有 create 调用占槽位 |
| `GET/DELETE /v1/audios*`、`/v1/music*`（含 `/content`） | 否 | — | 任务元数据/下载 |
| `WS /v1/realtime` | 是 | `realtime_session` 或 `chat_async` | 每次 `response.create` 占一个槽位；连接本身不占槽；`N > 1` 可多会话 |
| `POST /v1/messages/count_tokens` | 否 | `count_tokens` | 元数据操作 |
| 通过 `register_routes` 覆盖的标准路径 | 是 | bundle handler | 保留标准路由分类；host 为请求/流持有槽位 |
| 声明为 `request` 的 custom 路由 | 是 | bundle handler | 由 `register_routes` 声明；host 为请求持有槽位 |
| 声明为 `job` 的 custom 路由 | 是 | bundle worker | 提交返回 `202`/`queued`；worker 持有槽位到 job 终态 |
| 未声明的 custom 路由 | 否 | bundle 自有 | bundle 自行管理 GPU 准入 |
| `load` / `warmup` | 否 | — | host 在开始服务前调用一次 |

`/health`、`/v1/models`、`count_tokens` 以及视频/音频/音乐的
list/get/download/delete 属于元数据操作，不占推理槽位；job 创建会占用。
realtime WebSocket 连接本身不占槽：每次 `response.create` 占一个槽位，并在该 response
结束时释放，因此空闲会话保留连接但不占 GPU。flashserver 会为连接持有 scheduler lease，
所以 idle stop / LRU 驱逐不会关闭已打开的会话。不支持自定义 WebSocket 路由；请使用
`/v1/realtime`。

仅当声明对话类能力（`openai.chat`、`openai.completions`、`openai.responses`、
`anthropic.messages`），或声明 `openai.realtime` 但 bundle 未提供
`realtime_session` 时才要求 `chat` / `chat_stream`。仅模态类 bundle
（ASR/TTS/图像/视频/仅 embedding）**不需要** chat 桩。

```python
    def chat(self, request: ChatRequest) -> ChatResult: ...
    def chat_stream(self, request: ChatRequest) -> Iterator[ChatChunk]: ...
```

对话类能力要求 `chat` + `chat_stream`，或异步版本 `chat_async` +
`chat_stream_async`。异步版本优先：`chat_async(request) -> ChatResult`、
`chat_stream_async(request) -> AsyncIterator[ChatChunk]`。

可选能力方法（鸭子类型；同步返回值或 awaitable）：

| 方法 | 请求 / 结果 |
|------|-------------|
| `embed(EmbeddingRequest)` | `EmbeddingResult`；每个输入一个 embedding |
| `moderate(ModerationRequest)` | `ModerationResult`；每个输入一个结果 |
| `transcribe(AudioTranscriptionRequest)` | `AudioTranscriptionResult` |
| `speech(SpeechRequest)` | `SpeechResult` |
| `generate_images(ImageGenerationRequest)` | `ImageGenerationResult` |
| `create_video(VideoRequest)` | 含 `id` 的 job `dict` |
| `list_videos()` | job `dict` 列表 |
| `get_video(id)` | job `dict`；未知时抛 `KeyError` |
| `download_video(id)` | `bytes` |
| `delete_video(id)` | `bool` |
| `create_audio(AudioRequest)` / `create_music(MusicRequest)` | 含 `id` 的 job `dict` |
| `list_audios()` / `list_music()` | job `dict` 列表 |
| `get_audio(id)` / `get_music(id)` | job `dict`；未知时抛 `KeyError` |
| `download_audio(id)` / `download_music(id)` | `AudioContent(data, media_type)` |
| `delete_audio(id)` / `delete_music(id)` | `bool` |
| `count_tokens(ChatRequest)` | `int` |
| `realtime_session(websocket, model)` | Realtime 事件协议的 async handler |

声明了能力就必须在 engine 加载时实现对应方法；缺少成员会使 serve 启动失败。
运行期若方法意外不可用，host 仍会防御性返回 `501`。未提供 `realtime_session` 时，
host 运行自带文本状态机（session、item、音频缓冲 + 可选 `transcribe`、
response create/cancel）；提供 handler 时由 bundle 接管完整事件协议。其他异常按该
端点的协议错误返回。

### 加载时 GPTQ 校准缓存

适用于所有分类的 bundle，`serve` 与 `run` 均适用：只要 `load()` 执行 GPTQ 校准
（GPTQ 量化以及同一校准过程中计算的各类 scale），就必须遵循本节。校准对相同输入是
确定的，每次启动都重做只会增加启动时间。分类规范若禁止启动时校准（例如
[bundle_ocr_standard.zh-CN.md](bundle_ocr_standard.zh-CN.md)），仍以其禁止为准；
发布预量化权重（[model_startup_speed_plan.zh-CN.md](plans/model_startup_speed_plan.zh-CN.md)
§4.1）则可完全避免校准。

1. **先查缓存。** 校准前，`load()` 先按当前 key 查找缓存条目；存在完整条目时直接
   加载并跳过校准。
2. **未命中则校准后保存。** 缓存未命中时执行校准，并在 `load()` 返回前把结果保存到
   该条目。
3. **位置。** `$FLASHCLI_HOME/cache/calibration/<bundle 名>/<key>/`（`FLASHCLI_HOME`
   默认 `~/.flashcli`；Python 代码使用 `flashcli_bundle.paths.FLASHCLI_HOME`）。
   路径由 bundle 自行计算。校准结果不得写入 bundle 目录树、权重 store 或 runtime venv。
4. **Key。** 对所有影响结果的输入取哈希：
   - 权重的 `source`、`repo`、`revision`；
   - bundle 名与版本，以及量化代码版本（例如 FlashRT commit）；
   - 校准输入与参数：校准数据（内容哈希）、样本数，以及 damping、group size、
     act order、sequential 模式、目标精度等算法设置；
   - 加速器目标（`sm` / `gfx`）与选中的 runtime env key；
   - 所有会改变校准哪些层或如何校准的加载选项。

   key 之外的任何输入都不得影响结果，因此 bundle 升级版本后总会重新校准一次。
   把 key 原始材料写成条目内的 `key.json`，便于排查。
5. **原子写入、完整条目。** 先写入同级临时目录（`<key>.tmp-<pid>`），最后写完整性
   标记，再 rename 为 `<key>/`。rename 时若目标已存在（其他进程先完成），丢弃临时目录
   并使用已有条目。没有完整性标记的条目视为不存在；残留的 `*.tmp-*` 目录可以删除。
6. **缓存问题不得导致 `load()` 失败。** 无法加载的条目（损坏或不匹配）记录日志、删除
   并重新校准；保存失败（只读文件系统、磁盘满）记录日志，模型继续使用内存中的结果提供
   服务。
7. **离线。** 读写缓存不需要网络，符合 `run`/`serve` 的离线保证。
8. **日志。** 每次加载输出一行：命中时给出条目路径与加载耗时；未命中时给出校准耗时与
   保存路径。engine 模式 serve 时，该耗时计入 `startup phase=infer_prepare` 行的
   `load_ms`（[logging_standard.zh-CN.md](logging_standard.zh-CN.md)）。
9. **清理。** host 目前不管理该目录：`flashcli bundle clean`、flashserver clean 与
   磁盘统计都不包含它，旧条目也不会自动清除。需手动删除：
   `rm -rf ~/.flashcli/cache/calibration/<bundle 名>/`。该位置是过渡约定，将由 host
   prepare cache（[model_startup_speed_plan.zh-CN.md](plans/model_startup_speed_plan.zh-CN.md)
   §4.2）取代。
10. **发布。** 缓存条目不得随 bundle 发布
    （[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §2.5）。

## 5. OpenAI 对接（engine 模式）

### 5.0 通用约定

- `model` 可为任意值；chat/completions/responses 的响应使用 `engine.model_id`。
- 错误：`400` 非法请求（无法解析的 body → `code: null`）、`404` 未知资源、`429` + `Retry-After: 5`
  （推理槽位占用）、`500` 推理异常、`501` host 未实现或防御性缺失 engine 方法。
  状态码不改变信封：一律顶层 `{"error": …}`。
- SSE 流以 `data: [DONE]` 结束。
- 未知请求字段进入 `ChatRequest.extras`，交给 bundle。

### 5.1 `POST /v1/chat/completions`

| 输入 | 说明 |
|------|------|
| `messages` | 必填非空；`role`、`content`、`tool_calls`、`tool_call_id`、`name` |
| `max_tokens` / `max_completion_tokens` | 默认 256 |
| `temperature`、`top_p`、`top_k`、`stop`（字符串或数组）、`seed` | 映射到 `ChatRequest` |
| `stream` | SSE |
| `tools` | 函数工具 |
| `n` | ≥ 1；流式与非流式均支持多 choice |
| `tool_choice`、`response_format`、`logprobs`、penalty、`user` | 通过 `extras` 透传 |

输出（非流式）：`chat.completion`，`choices[{index, message, finish_reason}]`，`usage`。
`message` 含 `content`、可选 `reasoning_content`、`tool_calls`。

输出（流式）：`chat.completion.chunk`；首个 chunk 带 `role`（开启 thinking 时为
`reasoning_content`/`reasoning`，否则 `content`），随后 delta、finish chunk（
有 usage 时附带）、`[DONE]`。`choices[].index` 区分 `n>1` 的 choice。

### 5.2 `POST /v1/completions`

| 输入 | 说明 |
|------|------|
| `prompt` | 字符串或字符串数组；空串/空数组 → `400` |
| `max_tokens`、`temperature`、`top_p`、`stop`、`seed`、`stream`、`n`、`echo` | 映射 |
| `logprobs`、`best_of`、`suffix` | 不支持 → `400` |

输出：`text_completion` / SSE 文本增量。choice 数 = prompts × `n`。

### 5.3 `POST /v1/responses`

| 输入 | 说明 |
|------|------|
| `input` | 字符串或 item 数组 |
| items | `message`（`input_text`/`output_text`/`text`、`input_image`、`input_file`）、`function_call`、`function_call_output`、`reasoning` |
| `input_file` | 支持 `file_data`（base64 或内联 UTF-8）；`file_id` → `501` |
| `instructions` | System message |
| `max_output_tokens`、`temperature`、`top_p` | 映射 |
| `tools`、`tool_choice` | 仅 function 工具；其他类型 → `400` |
| `previous_response_id` | 回放存储的会话；未知 → `400` |
| `metadata`、`store` | 内存存储；`store:false` 不可检索 |
| `text.format` | 映射为 extras 中的 `response_format` |
| `reasoning`、`truncation`、`parallel_tool_calls` | 通过 extras 透传 |
| `background` | 异步执行；与 `stream` 同用 → `400` |

输出：`response` 对象，含 `status`（`completed`/`incomplete`）、`output`
（`reasoning`/`message`/`function_call`）、`output_text`、`usage`。流式事件：
`response.created`、`in_progress`、output item/content part add/done、
`output_text.delta/done`、reasoning delta、`function_call_arguments.done`、
`response.completed`/`failed`。

| 附加端点 | 输出 |
|----------|------|
| `GET /v1/responses/{id}` | 存储的 response，或 `404` |
| `DELETE /v1/responses/{id}` | `{id, object:"response.deleted", deleted:true}` |
| `POST /v1/responses/{id}/cancel` | 取消运行中的 background response；已完成/不存在 → `400`/`404` |

`finish_reason == "length"` 时状态为 `incomplete`。

### 5.4 `POST /v1/embeddings`

输入：`input`（字符串 / 字符串数组 / token 数组 / token 数组的数组）、`dimensions`、
`encoding_format`（`float` 或 `base64`，小端 float32）。输出：`list`，含
`data[{object:"embedding", embedding, index}]`、`model`、`usage`。engine 返回数量不一致
→ `500`；声明 embeddings 能力但没有 `embed` 会使启动失败，运行期方法消失时防御性
返回 `501`。

### 5.5 `POST /v1/moderations`

输入：`input`（字符串/字符串数组）。输出：`id`、`model`、`results[]`、`usage`。

### 5.6 音频

| 端点 | 输入 | 输出 |
|------|------|------|
| `POST /v1/audio/transcriptions` | multipart `file`（必填）、`model`、`language`、`prompt`、`response_format`（`json`/`text`/`srt`/`vtt`/`verbose_json`）、`temperature`、`timestamp_granularities[]` | JSON/文本/字幕；`verbose_json` 含 `task:"transcribe"`、segments、words |
| `POST /v1/audio/translations` | 同上 | 同上，`verbose_json` 的 `task` 为 `"translate"` |
| `POST /v1/audio/speech` | JSON `input`（必填）、`model`、`voice`、`response_format`（mp3/opus/aac/flac/wav/pcm）、`speed`、`instructions` | 音频字节 + media type |

### 5.7 图像

| 端点 | 输入 | 输出 |
|------|------|------|
| `POST /v1/images/generations` | JSON `prompt`（必填）、`model`、`n`、`size`、`quality`、`style`、`response_format` | `{created, data:[{url|b64_json, revised_prompt?}], usage}` |
| `POST /v1/images/edits` | multipart `image`（必填）、`mask`、`prompt`（必填）及公共字段 | 同上 |
| `POST /v1/images/variations` | multipart `image`（必填）及公共字段 | 同上 |

`url` 输出为 `data:image/...;base64,...` URI。

### 5.8 视频

| 端点 | 输入 | 输出 |
|------|------|------|
| `POST /v1/videos` | JSON 或 multipart：`prompt`、`model`、`seconds`、`size`、可选 `input_reference` | job `{id, object:"video", status, created_at, ...}` |
| `GET /v1/videos` | `limit` 1–100（默认 20） | `{object:"list", data:[job], has_more}` |
| `GET /v1/videos/{id}` | — | job 或 `404` |
| `GET /v1/videos/{id}/content` | — | `video/mp4` 字节 |
| `DELETE /v1/videos/{id}` | — | `{id, object:"video.deleted", deleted:bool}` |

### 5.8.1 音频生成与音乐生成 job

OpenAI 没有文生音频或文生音乐 API。`openai.audios` 与 `openai.music` 是
**flashcli 扩展**，复用 OpenAI 视频 job 的形状（§5.8）：create 返回 job，轮询 job，
再从 `/content` 下载结果。

它们是 **host 自有的扩展 job 路由**：host 只有在同时满足以下条件时才能拥有——job/请求
形状统一且与模型无关、不在 host 中声明模型相关字段或默认值、按 capability 门控、使用
保留命名空间、并在 OpenAPI 契约中标记为扩展。资格规则见
[flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)
§4.1。分类规则（渲染、job 存储、校验、输出编码）见
[bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) 与
[bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md)。

| 能力 | 用途 | 示例模型 | 不适用于 |
|---|---|---|---|
| `openai.audio.speech` | 文本转语音：用 `voice` 朗读 `input`；同步 | TTS 模型 | 音效、音乐 |
| `openai.audios` | 文生音频：由 `prompt` 描述的音效、环境声、拟音、循环片段等通用音频 | Stable Audio | 语音、带歌词的歌曲 |
| `openai.music` | 文生音乐：由风格 `prompt` 和可选 `lyrics` 生成歌曲或纯音乐 | MiniMax Music | 语音、短音效 |

`/v1/audios`、`/v1/music` 与 `/v1/audio/*` 系列（transcriptions、translations、
speech 以及 custom `/v1/audio/*` 路由）互相独立。

| 端点 | 输入 | 输出 |
|------|------|------|
| `POST /v1/audios` | JSON 或 multipart：`prompt`、`model`、`seconds`、`response_format`、可选 `input_reference` 文件 | job `{id, object:"audio", status, created_at, ...}` |
| `POST /v1/music` | JSON 或 multipart：`prompt`、`lyrics`、`instrumental`、`model`、`seconds`、`response_format`、可选 `input_reference` 文件 | job `{id, object:"music", status, created_at, ...}` |
| `GET /v1/audios`、`GET /v1/music` | `limit` 1–100（默认 20） | `{object:"list", data:[job], has_more}` |
| `GET /v1/{audios,music}/{id}` | — | job 或 `404` |
| `GET /v1/{audios,music}/{id}/content` | — | 音频字节，media type 由 bundle 决定 |
| `DELETE /v1/{audios,music}/{id}` | — | `{id, object:"audio.deleted" 或 "music.deleted", deleted:bool}` |

host 如何填充 `AudioRequest` / `MusicRequest`
（`from flashcli_bundle.protocol import AudioRequest, MusicRequest, AudioContent`）：

| 字段 | JSON body | multipart | host 校验 |
|---|---|---|---|
| `prompt` | string；非字符串 → `400`；缺失或 `null` → `""` | 表单 `prompt` | 非字符串 → `400`；由 bundle 要求必填 |
| `model` | `body["model"]`；非字符串 → `400`；`null` → `""` | 表单 `model` | 不透明；`null` 绝不会变成字符串 `"None"` |
| `seconds` | number | string → `float` | 非数字或 `<= 0` → `400` |
| `response_format` | string 或 `None` | 表单字段 | 非字符串 → `400`；支持哪些值由 bundle 决定 |
| `lyrics`（music） | string 或 `None` | 表单字段 | 非字符串 → `400` |
| `instrumental`（music） | boolean 或 `None` | `true`/`false`/`1`/`0`/`yes`/`no`/`on`/`off` | 其他值 → `400` |
| `input_reference` | **始终为 `None`**；JSON 值进入 `extras` | 上传文件 → `bytes` | 无 |
| `extras` | 其他所有非 null 键，保留 JSON 类型 | 其他所有非文件字段，为 `str` | 无 |

其余校验——`prompt` 必填（music 为 `prompt`/`lyrics` 至少一个）、支持的时长与格式、
未知 `extras`——由 bundle 在创建 job 之前用 `HTTPException(400|413)` 完成。

job 与 content 规则（除特别说明外与视频相同）：

- create 经过推理门限；list/get/download/delete 不经过。
- host 在 create 结果和 list 项上补默认 `object`（`"audio"` / `"music"`）、`status`
  （`"queued"`）、`created_at`，在 get 上补默认 `object`。create 结果没有 `id` 时返回 `500`。
- get/download/delete 抛 `KeyError` → `404`；其他异常 → 固定文案的 `500`。
- `download_*` 返回 `AudioContent(data, media_type)`；host 用该 media type 发送 `data`。
  `media_type` 为空返回 `500`；返回普通 `bytes` 可被接受，按
  `application/octet-stream` 发送。与视频不同，没有固定容器。
- 与视频不同，`AudioRequest`/`MusicRequest` 中的 `seconds` 是 float。

### 5.9 `WS /v1/realtime`

若 bundle 实现 `realtime_session(websocket, model)`，由它负责完整事件协议；host 只负责
接受连接、选模型、能力门控和错误转发。

未提供 handler 时，host 提供文本状态机：

| 方向 | 事件 |
|------|------|
| 客户端 → 服务端 | `session.update`、`conversation.item.create/delete/truncate`、`input_audio_buffer.append/commit/clear`、`response.create`、`response.cancel` |
| 服务端 → 客户端 | `session.created/updated`、`conversation.item.created/deleted/truncated`、`input_audio_buffer.committed/cleared`、`response.created`、`response.output_item.added/done`、`response.content_part.added/done`、`response.output_text.delta/done`、`response.function_call_arguments.done`、`response.done`、`error` |

`session.update` 只接受已知字段（`id`/`object`/`model` 不可改）。`response.create` 可带
`response` 覆盖（`instructions`、`tools`、`tool_choice`、`temperature`、
`max_output_tokens`）。音频 `append` 会缓冲；`commit` 生成输入 item，并在 engine 支持
`transcribe` 时自动转写。

### 5.10 模型

Engine 模式下 `GET /v1/models` 与 `GET /v1/models/{id}` 始终可用。默认返回 OpenAI 结构；
当带 `anthropic-version` 且声明 `anthropic.models` 时返回 Anthropic 结构。未知 id → `404`
（`model_not_found` / `not_found_error`）。

## 6. Anthropic 对接（engine 模式）

### 6.1 `POST /v1/messages`

| 输入 | 说明 |
|------|------|
| `messages` | 必填非空 |
| blocks | `text`（保留 `cache_control`）、`image`（base64/url，保留 `cache_control`）、`tool_use`、`tool_result`（文本/图片/`is_error`/`cache_control`）、`thinking`/`redacted_thinking`、`document` |
| `system` | 字符串或 blocks；保留 `cache_control` |
| `max_tokens`、`temperature`、`top_p`、`top_k`、`stop_sequences` | 映射 |
| `stream` | SSE |
| `tools` | `{name, description, input_schema}` → OpenAI function |
| `tool_choice` | `auto`→`auto`、`any`→`required`、`none`→`none`、`tool`→function 对象 |
| `thinking` | extras 中写入 `anthropic_thinking`；`enable_thinking` 由 `type != "disabled"` 推导 |
| `metadata` 等 | extras |

输出（非流式）：`message`，`content` 为 `thinking`/`text`/`tool_use` 块，`stop_reason`
（`end_turn`、`max_tokens`、`tool_use`、`stop_sequence`、`refusal`）、
`usage{input_tokens, output_tokens}`。

输出（流式）：SSE `message_start`、`content_block_start`、`content_block_delta`
（`thinking_delta`/`text_delta`/`input_json_delta`）、`content_block_stop`、
`message_delta`、`message_stop`、`error`。

`tool_result` 中的图片保留为 image part；`cache_control` 在 system、text、image、
tool_result part 上保留。

### 6.2 `POST /v1/messages/count_tokens`

与 messages 相同的校验。输出 `{input_tokens:int}`。声明 `anthropic.count_tokens`
能力但没有 `count_tokens` 会使启动失败；计数异常 → `500`，运行期方法消失时防御性
返回 `501`。

### 6.3 模型

`GET /v1/models` 支持 `limit`（1–1000）与 `before_id`/`after_id`；单模型 host 对任何
游标返回空页。`GET /v1/models/{id}` 在带 `anthropic-version` 时返回 Anthropic 结构。

## 7. 通用转换规则（engine 模式）

| 区域 | 规则 |
|------|------|
| `extras` | `tool_choice`、`response_format`、penalty、`user`、Responses 控制字段、Anthropic thinking 参数透传给 bundle |
| `tool_choice` | Anthropic 归一化为 OpenAI 形式 |
| 多模态 | Anthropic image block → image URL part；tool_result 图片保留 |
| 推理 | 结果用 `reasoning_content`；输出为 `thinking` 块 / `reasoning` item |
| `n > 1` | chat 与 completions 的流式/非流式均支持；usage 合并 |
| Usage | chat/responses 由 engine usage 推导；缺失字段默认 0 |
| Busy | `serve.concurrency` 推理槽位；`429`（`rate_limit_error`；超时为 `rate_limit_exceeded`，队满为 `queue_full`）+ `Retry-After: 5` |

## 8. 兼容与门控（engine 模式）

- 无 `serve.capabilities` 的旧 manifest 仅保留 `openai.chat`。
- `[]` 仅保留 health/models，无推理路由。
- 通过 `register_routes` 覆盖的标准路径保留其标准门控分类。
- custom 路径只有在 `register_routes` 中声明后才门控（见 §1.3）；未声明的 custom 路径由 bundle 自管。
- 未知能力 ID 校验失败。
- Script 与 native serve 不使用该门控模型，由自身实现端点。

## 9. 校验与验收（engine 模式）

```bash
flashcli bundle validate <bundle-or-dist>
pytest tests/unit/serve/test_serve_protocol_matrix.py tests/unit/serve/test_serve_realtime.py tests/unit/serve/test_serve_concurrency.py tests/unit/serve/test_serve_gate_queue.py tests/unit/serve/test_serve_audio_music_jobs.py

# 真实 bundle 验收：生成 llm/code/anthropic/asr/tts/audio/image/video/audiogen/legacy 测试 bundle，
# 通过 flashcli-bundle.infer serve 启动并做真实 socket 请求。
bash scripts/test.sh pr
```

`flashcli bundle validate` 只做静态 manifest/文件检查：能力 ID、重复项、并发值、
entry 模块文件是否存在。若有可用的 Python 解释器（不需要 venv），还会对直接定义的
`ServeEngine` 类做 best-effort AST 方法检查；`concurrency > 1` 时同时检查受门控方法
是否为异步。导入/继承/动态类以及没有 Python 的环境会跳过该检查；`flashcli serve` 与
`flashserver` 的加载检查仍是权威。直接可见的类缺少声明能力的方法时 `bundle validate`
会失败；无论如何，serve 启动都会再次强制检查。可用 `--skip-static-serve`
跳过 AST 检查；用 `FLASHCLI_PYTHON` 指定解释器。

发布前用发布树执行 `flashcli serve`，至少验证非流式 + 流式 chat、工具与 `tool_choice`、
Anthropic messages 与流式事件、`count_tokens`，以及所有已声明的非 chat 能力。

## 10. 已知限制

以下限制针对 **engine 模式的 host 协议面**；script/native serve 可在 bundle 内自行实现。

| 区域 | 限制 |
|------|------|
| Chat | `logprobs`/`response_format` 仅透传，不生成/不强制 |
| Completions | `logprobs`/`best_of`/`suffix` 被拒绝 |
| Responses | 不支持 `file_id`/非文本文件；无 input_items/input_tokens/include；无内置工具；background 仅内存 |
| Audio | 无流式转写/分块；speech 无流式 |
| Images | 无 stream/background/output format 控制 |
| Videos | 无 remix 或游标分页 |
| Audios / music | 无 cancel、流式或游标分页；flashcli 扩展，没有对应的 OpenAI SDK 资源 |
| Realtime | 文本状态机；无 TTS/VAD/音频输出；reasoning 不输出 |
| Anthropic | 无 batches/files/MCP/container/context_management/output_config；`disable_parallel_tool_use` 丢弃 |
| 平台 API | OpenAI Batch/Files/Fine-tuning/Assistants/Vector Stores 范围外 |
| 鉴权/限流 | 本地单用户 CLI，故意不实现 |
| Serve 形式 | `native-exec` stdio 与 `native-abi` 的 serve 尚未实现 |
| 并发 | `serve.concurrency > 1` 要求受门控方法为异步；同步受门控方法会被拒绝 |

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、发布
- [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) —— entry kind 与 native serve 行为
- [module_layers.zh-CN.md](module_layers.zh-CN.md) —— host/infer/protocol 归属
- [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) —— 构建与发布
