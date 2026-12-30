# flashserver OpenAI 网关与模型调度

[English](flashserver_gateway_scheduler_spec.md) · **简体中文**

**flashserver 数据面与调度的权威契约。** 任何路由、状态、准入、preload/unload、placement、桌面/应用对接的改动，都必须在同一次变更中更新本文档及英文原文。

## 1. 范围与不变量

- flashserver 单个端口提供两个命名空间：
  - `/v1/*`：OpenAI 兼容网关。
  - `/api/v1/*`：管理 API。
- 应用和桌面只通过 `/v1/*` 做推理，**不能**启动/停止/加载/卸载模型，也不能选择设备。
- `model` 必须是 FlashHub `namespace/model`。完整 bundle ref 只是内部缓存/路由 key，外部请求不接受。flashserver 在内部解析为具体 bundle ref；调用方不发送 `device_id` 或 bundle ref。客户端唯一能看到的 bundle ref 是模型列表 payload（`GET /api/v1/models` 与 `/api/v1/ws` 的 `models` 快照）中的展示字段 `bundle_ref`。解析后的 ref 只在内部作为缓存/调度/租约身份。
- preload/remove 是磁盘操作；resident start/stop 是内部调度，不对外暴露。
- bundle 只声明支持的 runtime cell 和资源需求，不选择设备/GPU ID/placement。
- host 与模型无关：`go/` 中不得出现具体模型的请求/响应或调度逻辑。

### 1.1 架构与请求流程

```mermaid
flowchart LR
  subgraph Clients
    D[Desktop]
    A[Apps / OpenAI SDK]
  end
  subgraph FS[flashserver :8790]
    C[Management API<br>/api/v1]
    G[OpenAI Gateway<br>/v1]
    S[Scheduler]
    M[Model Manager]
    V[Device Inventory]
    P[flashcli serve children<br>loopback only]
  end
  D --> C
  A --> G
  C --> S
  G --> S
  S --> M
  S --> V
  M --> P
  C -. preload / unload .-> H[(Bundle, weights, runtime)]
```

```mermaid
sequenceDiagram
  participant C as Client
  participant G as Gateway
  participant S as Scheduler
  participant M as Manager
  participant P as Serve child
  C->>G: POST /v1/... {model: namespace/model}
  G->>G: 校验 model id + capability
  alt not preloaded
    G-->>C: 503 model_preparing + Retry-After
    Note over G: background preload continues
  else preloaded
    G->>S: ensureResident(ref)
    S->>M: start if stopped
    M->>P: spawn + health
    S-->>G: lease
    G->>P: proxy JSON / SSE / WS
    P-->>G: response
    G-->>C: response
    G->>S: release lease
  end
```

```mermaid
stateDiagram-v2
  [*] --> Absent
  Absent --> Preloading: preload
  Preloading --> Preloaded: success
  Preloaded --> Starting: request
  Starting --> Resident: health ok
  Resident --> Busy: lease
  Busy --> Resident: release
  Resident --> Stopping: idle / evict
  Stopping --> Preloaded
  Preloaded --> Unloading: unload
  Resident --> Stopping: unload with force
  Unloading --> Absent
```

## 2. 术语

| 术语 | 含义 |
|---|---|
| **preload** | 下载 bundle 和权重、创建 runtime/venv 与派生运行时缓存目录、执行 preflight。使用 `host.Pull`。不启动 serve，不占显存。 |
| **unload** | 删除 bundle、权重、runtime/venv、派生运行时缓存和 preload 状态。要求模型已停止且没有 active 请求（或 `force`）。 |
| **resident start** | 内部：启动 `flashcli serve`，加载权重到显存/内存，等待 health。 |
| **resident stop** | 内部：停止 serve，释放显存/内存，保留磁盘资产。 |
| **lease** | 一个 active 推理请求持有 resident 模型。有 lease 的模型不能被驱逐或普通 unload。 |
| **admission** | `max_loaded`、runtime 兼容性、`min_vram_mib`/`min_ram_mib`、headroom、设备预留。 |
| **placement** | host 内部为一个 resident 模型选择设备/runtime cell。 |
| **queue** | 暂时没有可用 placement 时的有界等待。 |

## 3. 模型状态

磁盘状态和 resident 状态相互独立。

`preloaded` 是缓存声明，不是永久事实。当 source 仍然列出该 ref 时，`POST /api/v1/models/preload` 会重新检查共享缓存；bundle、权重或运行时任一缺失就启动新的 preload 任务。只有在 source 视图里暂时找不到该 ref（例如瞬时库存缺口）时，才信任已存的 `preloaded` 状态。

desktop 通过轮询 `/api/v1/jobs/{id}` 跟随模型任务：任务完成后清空进度卡片；300 秒没有新事件则以可见超时失败（总上限 2 小时）。因此 WebSocket 丢失终态不会再让客户端永远停在“下载中”。

```text
磁盘:
  absent -> preloading -> preloaded -> unloading -> absent

Resident:
  stopped -> starting -> ready <-> busy -> draining -> stopping -> stopped
```

管理状态示例：

```json
{
  "model": "namespace/model",
  "bundle_ref": "flashcli-bundle/qwen3_8b_nvfp4:1.0.0",
  "preload": "absent|preloading|preloaded|unloading",
  "resident": "stopped|starting|ready|busy|draining|stopping",
  "active_requests": 0,
  "last_used": "2026-11-25T10:00:00Z",
  "capabilities": ["openai.chat"]
}
```

放置设备由 `GET /api/v1/scheduler`（`reservations[].devices`）和 `GET /api/v1/devices` 暴露，不在单个模型对象上重复。

规则：

- `preloaded` 表示资产已准备，但没有 serve 进程。
- 只有 `stopped` 且无 active 请求才能普通 unload。
- resident stop 回到 `preloaded`，不是 `absent`。
- `force` 可以停止 busy 模型并取消请求后再 unload。
- 自动空闲淘汰只做 resident stop，绝不删除磁盘资产。
- 守护进程退出会取消进行中的 resident start 并停止 resident，不留下 serve 子进程。
- resident start 受 `resident_start_timeout_seconds`（默认 `120`）约束。超时后宿主会停掉 serve 进程、上报 `resident_start_failed`，并保留磁盘资产。调度器另有一个更晚的兜底期限（预算 + 30 秒）：始终不返回的 start 会被摘除，模型不会一直停在 `starting` 直到下次重启。
- 每个 serve 子进程都在独立进程组中运行。停止一个模型只向该进程组发信号，永远不会波及调度它的守护进程。
- 退出顺序为 HTTP 监听、进行中的 start、resident，总预算 45 秒；每个阶段都写入日志（`shutdown: ...`）。若子进程在 SIGKILL 后仍无法回收（驱动处于不可中断调用），会记录并释放该模型的 ref，而不是永远等待；后续请求可以重试。
- 收到终止信号会记录日志，进程以 128+N 状态退出（SIGINT 为 130、SIGTERM 为 143），而不是 0，便于 `systemctl show` 记录结束方式。unit 声明 `SuccessExitStatus=130 143`，因此显式的 `systemctl stop` 仍是成功结束；无人请求的停止由 `Restart=always` 恢复（受 `StartLimitBurst=10`/`StartLimitIntervalSec=300` 限制，显式启动/重启会先执行 `systemctl reset-failed` 清除限制）。服务日志里的信号行用来指明原因。

## 4. 路由

### 4.1 网关 `/v1/*`

```text
GET    /v1/models
GET    /v1/models/{id}
POST   /v1/chat/completions
POST   /v1/completions
POST   /v1/responses
GET    /v1/responses/{id}
DELETE /v1/responses/{id}
POST   /v1/responses/{id}/cancel
POST   /v1/embeddings
POST   /v1/moderations
POST   /v1/audio/transcriptions
POST   /v1/audio/translations
POST   /v1/audio/speech
POST   /v1/images/generations
POST   /v1/images/edits
POST   /v1/images/variations
POST   /v1/videos
GET    /v1/videos
GET    /v1/videos/{id}
DELETE /v1/videos/{id}
GET    /v1/videos/{id}/content
POST   /v1/audios
GET    /v1/audios
GET    /v1/audios/{id}
DELETE /v1/audios/{id}
GET    /v1/audios/{id}/content
POST   /v1/music
GET    /v1/music
GET    /v1/music/{id}
DELETE /v1/music/{id}
GET    /v1/music/{id}/content
POST   /v1/messages
POST   /v1/messages/count_tokens
WS     /v1/realtime
*      /v1/<custom-path>
```

- `/v1/models` 和 `/v1/models/{id}` 由 host 拥有。列表来自 FlashHub `/models`（由 flashserver 内部 device_id 过滤）加上本地已 preload/resident 的 model id；设备未绑定（`organization_id: 0`）时 catalog 不贡献条目，但本地 preload/resident 的 model id 仍会列出，不回退到公共目录。`device_id` 不对外暴露。带 `anthropic-version` 时返回 Anthropic 结构。
- 标准路由只有在模型声明了对应 capability 时才可用；未声明时返回 capability 错误，不会静默转发。
- **host 自有扩展 job API** 是并非 OpenAI/Anthropic 端点的标准路由。只有满足以下条件才能归入此类：具有统一、与模型无关的 job/请求形状；host 不声明任何模型特有字段或默认值；按 capability 门控；使用保留命名空间；在 `openapi.yaml` 中标记为扩展；所有分类/模型语义都交给 bundle 规范。扩展路由列在本节中，且不得被 `register_routes` 覆盖；bundle 规范禁止注册这些路径。`openai.audios` 与 `openai.music` 是此类第一批路由，其分类规则见 bundle 音频/音乐规范。
- 其他 `/v1/*` 路径都是 **custom path**，由 bundle 的 `register_routes` 拥有。网关原样转发 method、path、剩余 query、body、SSE 和二进制响应。custom path **不**做 capability 门控，由 bundle 决定路由是否存在。
- custom 请求用 body `model`（JSON/multipart）或 `?model=<model>`（GET/DELETE/HEAD 以及 body 不带 `model` 的请求）选择模型。值必须是 FlashHub `namespace/model` id，bundle ref 只在内部使用并会被拒绝；网关先解析，再剥离 `model` query 并转发；两个选择器不一致时返回 `400 model_conflict`。
- `/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*`保留给 host 路由，永远不会作为 custom path 转发。已知标准路径的 method 不匹配返回 `405` + `Allow`；保留命名空间下的非法路径返回 `404`。
- 不支持 custom WebSocket 路由；实时场景使用 `/v1/realtime`。
- child serve endpoint 只在内部使用，绝不返回给应用。

### 4.2 管理 `/api/v1/*`

```text
GET  /api/v1/models
POST /api/v1/models/preload         {"model":"...","force":false} -> 202 job
POST /api/v1/models/unload          {"model":"...","wait_seconds":0,"force":false}
POST /api/v1/models/clean           {"models":["..."],"parts":["runtime_cache"]?}
GET/PUT/DELETE /api/v1/models/options?model=...
GET  /api/v1/devices
GET  /api/v1/scheduler
GET  /api/v1/jobs/{id}
GET  /api/v1/ws
GET  /api/v1/settings               类型化全局设置
PATCH /api/v1/settings              {"mirror":{"enabled":true}}
GET/POST/DELETE /api/v1/apps/*      应用 install/prepare/setup/status
GET  /api/v1/logs
```

- 应用接口**不提供**模型 start/stop；`app install/prepare` 可以 preload 默认模型，推理一律走 `/v1`。应用触发的准备与 `POST /api/v1/models/preload` 使用同一套 preload job/状态：模型在 `/api/v1/models` 中显示 `preload: preloading`，进度就是同一个模型 job，unload/clean 也按“进行中”处理。
- `GET /api/v1/models` 每个 `(model, version)` 返回一行规范化结果。不带版本表示 latest，带版本精确匹配；同一身份只有一个 active ref。`bundle_ref` 是别名/当前 ref，`repo` 不属于身份或缓存 key。每行还提供仅用于展示的 `requested`（最初请求的 model id 形式）与 `version_pinned`，重新同步时固定版本保持原版本、只有不带版本的 id 会重新解析。clean 带版本只删该版本，不带版本删该 model 的所有版本；同时清理指向被删 ref 的模型别名。默认 clean 删除 bundle、权重、runtime 和派生运行时缓存；可选 `parts: ["runtime_cache"]` 只删除派生缓存，并保留 loaded/busy/preloading 保护。
- 配置 token 后管理 API 需要鉴权。

## 5. preload 与 unload

### 5.1 preload

```http
POST /api/v1/models/preload
{"model":"<namespace>/<model>[:<version>]"}
```

- 启动异步 job，内部调用 `host.Pull`。Pull 同时确保按 ref/版本隔离的派生运行时缓存目录，并执行空闲空间准入检查（`runtime_cache`，见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3.4.3）。
- 先做准入检查：本地已有 `flashcli-bundle.json` 时直接读取，否则只拉取该文件（不同步 bundle 树），在下载大文件前拒绝不满足 VRAM/RAM/GPU 数量的模型。`min_vram_mib` 只对 GPU runtime 生效：本机没有匹配的 GPU runtime cell、但 bundle 声明了 CPU cell 时，按 CPU 路径放行（检查 `min_ram_mib`，不要求显存）。
- 本地优先：带版本使用该版本的本地缓存，不带版本使用本地最新缓存版本（不完整则修复），只有未命中才请求 FlashHub。
- 幂等：preloading/preloaded 返回已有状态/job。
- 同一 model 的并发 preload 共享一个 job。
- `force=true` 重新列取/下载已缓存的 bundle 树和权重（缓存修复）；模型 resident 时返回 `409`。
- `refresh=true` 配合 FlashHub `namespace/model` 时跳过缓存别名、通过目录重新解析 bundle ref（桌面重新同步选项，别名默认一直保留）。`repo` 是可选高级解析 hint，不属于身份或缓存 key；桌面正常预加载/重新同步不发送。resync 若为同一身份解析出不同 ref，只在旧 ref 未 loaded/busy/preloading 时替换。响应和 job 都使用规范化的 model id；解析后的 bundle ref 只在内部使用（仅模型列表 payload 以展示字段 `bundle_ref` 返回）。
- 失败保留 job 错误和可续传的下载状态。
- 不启动 serve，不预留显存。

### 5.2 unload

```http
POST /api/v1/models/unload
{"model":"...","wait_seconds":0,"force":false}
```

- 模型 resident 或有 active 请求时：
  - 默认 `409 model_busy`，不删除。
  - `wait_seconds > 0`：最多等待这么多秒。
  - 超时 `409 model_busy`。
  - `force: true`：停止进程、取消请求，再删除。
- 非 resident 且无 lease：必要时先 stop，再 `host.RemoveCachedRef` 并删除 preload 状态。
- preload 任务仍在写缓存时，unload 默认返回 `409 model_busy`；`force` 会取消任务并等待其停止后再删除。多 ref 清理会跳过 preload 进行中的 ref。
- 共享 bundle/权重/runtime 仍被其他 ref 使用时保留；响应返回 `shared_bundle` / `shared_weights` / `shared_runtime`。该 ref 的派生运行时缓存按 ref/版本隔离，随该 ref 一起删除。
- unload 是 local-first：ref 来自本地 marker/别名（以及进行中的 preload intent），不会请求 FlashHub；不带版本的 id 跟随当前别名指向（没有别名则取最新缓存版本）。同时清理指向被删 ref 的模型别名，下次准备会重新向 FlashHub 解析，而不是用悬空别名把已删的 ref 又拉回来。
- unload 是同步操作：删除完成后返回 `removed` 与 `freed_bytes`；缓存较大时请求会耗时更久。

## 6. 推理请求流程

```text
client -> /v1/<route> {model: namespace/model}
  -> auth
  -> model id 解析为具体 bundle ref（没有 bundle ref 直通）
  -> 校验路由 capability
  -> 未 preloaded：启动/复用 auto-pull job
       -> 返回 503 model_preparing（见 Retry-After）
  -> scheduler.ensureResident(ref)
       -> ready：lease++
       -> starting：等待/503 model_starting
       -> stopped：placement/admission/可能的 eviction/start
       -> 无 placement：排队或 503
  -> 代理到 child endpoint（JSON / SSE / multipart / WebSocket）
  -> 释放 lease；更新 last_used
  -> 空闲后内部 stop；磁盘资产保留
```

- 单请求内部的 `n`、prompt 数组等仍是串行；并发发生在请求之间。
- 客户端断开时取消上游并释放 lease。
- 标准路由校验路由 capability；custom path 跳过该检查，但仍然获取 lease，避免请求进行中模型被驱逐。
- 请求体不是合法 JSON 时返回 `400`，**`code: null`、`param: null`**（OpenAI 对无法解析 body 的原始形状）；网关无法从中选择模型，因此在模型解析前终止。网关写出的 OpenAI 信封错误统一带齐四个键（`message`/`type`/`param`/`code`，已知时附加 `model`、`job_id`），且从不填 `param`。
- JSON 和 SSE 响应中的 `model` 为字符串时回显请求的 model id。解析后的 bundle ref 仅在内部使用，网关不通过任何响应头返回；`GET /api/v1/models` 只以展示字段 `bundle_ref` 暴露。超过网关 body 上限的 JSON 响应会直接流式透传，不再缓冲或截断。

### 6.1 按请求形态选择模型

网关不会根据路由或“唯一 resident”猜测模型，始终需要显式的 `model`。解析后的 bundle ref 才是缓存 key 和调度 key，不是展示名。

| 请求 | 网关读取 `model` 的位置 |
|---|---|
| `POST /v1/chat/completions`、`/completions`、`/responses`、`/embeddings`、`/moderations`、`/audio/speech`、`/images/generations`、`/messages`、`/messages/count_tokens` | JSON body `model` |
| `POST /v1/audio/transcriptions`、`/audio/translations`、`/images/edits`、`/images/variations`、`/v1/videos`、`/v1/audios`、`/v1/music` | multipart form 字段 `model`；`/v1/videos`、`/v1/audios`、`/v1/music` 也接受 JSON body `model` |
| `WS /v1/realtime` | `?model=<model>` |
| `GET /v1/{videos,audios,music}`、`GET/DELETE /v1/{videos,audios,music}/{id}`、`GET /v1/{videos,audios,music}/{id}/content` | `?model=<model>` |
| `GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel` | `?model=<model>` |
| custom `/v1/*` JSON/multipart | body/form `model`；body 故意不带时用 `?model=` |
| custom `/v1/*` GET/DELETE/HEAD/其他 body | `?model=<model>` |
| `GET /v1/models`、`GET /v1/models/{id}` | 不选模型；只做列表/详情 |

规则：

- 必须是 FlashHub `namespace/model`。解析为本地优先且没有 bundle ref 直通：先查设备级别名缓存，再查当前设备已缓存的 bundle marker（带版本精确匹配，不带版本取最新缓存版本），只有真正未命中或显式 resync 才请求 FlashHub 目录。设备上报失败、FlashHub 设备未绑定或目录不可用都不会阻塞本地已缓存模型；bundle ref 只在内部使用。对外标识和响应只使用 model id，不出现 `xym/...` 形式的 bundle 仓库。
- body/form 和 query 同时出现时必须一致；不一致返回 `400 model_conflict`。
- 转发前剥离 `model` query；path 和 body（包括 body/form 中原始的 `model` 值）原样转发。解析后的 ref 只用于缓存、调度、租约和诊断。
- custom JSON body 可以是数组或标量；只有对象中的字符串 `model` 才作为选择器。
- `device_id` 只存在于 flashserver 内部，不出现在这些请求或推理响应中。仅 loopback 可访问的 `GET /api/v1/device-info` 会为本机 desktop 的设备信息弹窗返回它。
- child 自己的 `model_id` 不参与路由；网关会把字符串响应 `model` 回显为请求值。

## 7. auto-pull 与 Retry-After

auto-pull 不应无限阻塞首个推理请求：

1. 启动/复用 preload job。
2. 返回 `503`、`Retry-After`、`X-Flashcli-Preload-Job`。
3. 客户端重试；job 在后台继续。
4. preloaded 后，同一请求路径启动 resident。

错误体：

```json
{"error":{"message":"model is being preloaded","type":"server_busy",
  "code":"model_preparing","param":null,"model":"namespace/model","job_id":"..."}}
```

`Retry-After` 策略（整数秒，不能为 0）：

| 情况 | Retry-After |
|---|---|
| 排在另一个 preload 后面 | `5` |
| 已知 ETA（剩余字节/速率或进度） | `clamp(ceil(eta), 5, 60)` |
| 无 ETA，job < 1 分钟 | `5` |
| 无 ETA，1–5 分钟 | `15` |
| 无 ETA，5–15 分钟 | `30` |
| 无 ETA，> 15 分钟 | `60` |
| 可重试的 preload 失败 | `10` |
| 永久失败（坏 ref/校验/磁盘） | 不返回 Retry-After |

resident start 同样处理：

- 最多等待 `resident_start_wait_seconds`（默认 `10`）完成 health。
- 未 ready 返回 `503 model_starting`；scheduler 继续启动。若本 daemon 之前启动过该模型，`Retry-After` 取预计就绪剩余时间（按上一次成功启动的耗时；启动已超过该耗时则为 `2` 秒），否则取剩余启动预算。它不超过剩余预算，并限制在 `1..300` 秒，使调用方在接近就绪时重试，而不是等到预算耗尽。
- 永久失败返回 `502`/`503`，不带重试提示。

队列耗尽返回 `429 queue_full`，`Retry-After` 按队列策略。OpenAI SDK 本身会重试 `429`/`5xx` 并遵守 `Retry-After`。

### 7.1 推理准入与队列

准入在 serve host（子进程）内完成，不在 flashserver。flashserver 只获取 lease、转发请求，由子进程的有界 FIFO 任务队列按 `serve.concurrency` 槽位调度。这样直连 `flashcli serve` 与 flashserver 行为一致，后台任务（`responses` background 或声明为 `job` 的路由）也能从 job 开始一直持有槽位到终态。

- 子进程队列由 `inference_queue_max`（默认 `16`）限制，同步等待由 `inference_wait_seconds`（默认 `30`）限制；flashserver 启动子进程时通过 `FLASHCLI_SERVE_QUEUE_MAX` / `FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` 注入。
- 子进程队满返回 `429 queue_full`；等待超时返回 `429 rate_limit_exceeded`；都带 `Retry-After: 5`。
- flashserver 在最新健康快照显示 `queue_depth >= queue_max` 时，只对**门控**请求做 fast-fail；否则正常转发，由子进程决定。快照来自启动时的 `/health`，并通过 `X-Flashcli-Active-Tasks` / `X-Flashcli-Queue-Depth` / `X-Flashcli-Queue-Max` 响应头刷新；过期快照不会触发 fast-fail。
- flashserver 为每个转发的请求持有一个 lease。门控路由下，子进程最多接纳 `serve.concurrency + inference_queue_max` 个任务（运行中 + 等待中）；溢出立即返回 `429 queue_full`，因此 flashserver 不会累积无界的推理等待。placement 等待者数量由 `queue_max` 限制，每次 placement 等待由 `placement_wait_seconds` 限制。
- 只有门控路由参与。元数据路由（job status/list/download、`count_tokens`、`/health`、`/v1/models`）不占槽，也不会被推理队列 fast-fail。`WS /v1/realtime` 为连接持有 scheduler lease（因此 idle stop 不会关闭它），但不占推理槽；每次 `response.create` 由 serve host 门控。
- 不占槽请求不排队。flashserver 用 `non_gated_timeout_seconds`（默认 `30`）限制其总耗时，超时返回 `504 request_timeout`；门控路由不受影响。不占槽工作应保持短小（元数据或快速 custom 路由）。
- `placement_wait_seconds` 限制 placement 等待，`inference_wait_seconds` 限制同步推理等待；`queue_timeout_seconds` 作为 placement 的兼容别名保留。
- 等待 placement 的模型在超过 `starvation_seconds`（默认 `60`）且没有 idle victim、并且 victim 已驻留至少 `min_residency_seconds`（默认 `60`）时，可以抢占一个 busy resident。scheduler 选择 LRU 的 ready/busy resident 标记为 draining：它的新请求改为等待（不会收到 503），在途请求完成后停止它，让等待的模型启动。`switch_cooldown_seconds`（默认 `60`）避免两个模型来回抢占。在途请求永不打断；若 victim 在有界窗口内无法 drain，则放弃抢占并 resume。
- `min_residency_seconds` **只约束 busy resident 的抢占**。无 lease 的 ready resident 仍会在别的模型需要资源时被 LRU 立即驱逐；idle stop 使用 `idle_stop_seconds`。驻留计时从 resident 变为 ready 时开始，而不是进程启动时，慢启动不会吃掉服务窗口。
- `switch_cooldown_seconds` 是**抢占切换之间的全局冷却**，不是 idle 驱逐延迟。它让上一次切换启动的模型获得一个窗口，之后才允许新的抢占开始。

- flashserver 只启动并服务 Python **engine** entry。script / native serve entry 返回 `400 model_not_servable`；这些部署形态请使用 CLI。
- idle stop 与 LRU 驱逐在停止模型前先 drain 子进程。只有子进程 idle（`state: "idle"`：无门控任务、无排队任务、且无在途请求，包括不占槽请求）才允许停止。scheduler 先把 resident 标记为 draining，通过事件唤醒等待 scheduler lease 清零（新请求会等待并取消 drain），然后调用 `POST /__flashcli/drain?wait=1&timeout_ms=<drainIdleWait>`，仅在返回快照为 idle 时停止进程；若期间出现 lease 或 host 不再空闲，则调用 `POST /__flashcli/resume` 并保留模型。lease 释放、drain 取消或 resident 状态变化会立即唤醒等待者，不再使用固定 50/100ms 轮询。drain 期间新到的 HTTP 请求会等待 stop 调用完成，然后重新启动模型，而不是返回 `503`；WebSocket 会话若到达仍在 drain 的 child，则以 `1013` 关闭。force 卸载跳过 drain 和探测。忽略 wait 参数（或返回旧 drain 响应）的 child 回退到带指数退避的有界 `/health` 探测；没有 drain 端点的旧 child 回退到原有的 lease 保护停止流程。
- ready resident 走快路径：对 `ready`/`busy` resident 的请求直接增加 lease 并返回，不做 manifest 解析、GPU inventory 探测或磁盘/preload 检查。准入元数据按 bundle ref 缓存，并用本地 manifest 文件身份（size/mtime）和当前 GPU 环境校验；pull/resync/clean 显式失效缓存。

## 8. 资源契约

### 8.1 bundle manifest

GPU runtime 必填：

```json
"resources": {"min_vram_mib": 8192}
```

可选：

```json
"resources": {
  "gpu_count": 1,
  "min_ram_mib": 16384
}
```

- `min_vram_mib`：每个 GPU 的最低显存要求。
- `gpu_count`：预留给未来多卡模型，默认 `1`；一个模型跨多卡时必须声明。
- `min_ram_mib`：CPU runtime 可选的内存准入要求。
- 不要求 `cpu_cores`；CPU 少核只影响速度，不能仅因此失败。
- 不允许设备 ID、placement 列表、CUDA_VISIBLE_DEVICES 或调度策略。
- runtime matrix 声明设备/OS/arch/runtime 兼容性；没有 CPU runtime cell 就不能 CPU 回退。
- 过渡期：声明 `resources` 块即进入严格校验，GPU runtime 必须包含 `min_vram_mib`，否则 `bundle validate` 拒绝。没有 `resources` 块的 legacy bundle 只产生警告，并按未声明显存要求准入，保证已发布 bundle 仍可运行。

### 8.2 placement（host 内部）

1. 通过唯一的统一 `gpu` 模块枚举可见设备：先 OS 原生适配器枚举，再只对检测到的厂商加载进程内 API（NVIDIA NVML 并回退 `nvidia-smi`；AMD 原生 Linux sysfs/`amd-smi`/`rocminfo`；Intel 原生 Windows DXGI + Level Zero + WDDM 计数器；Windows+WSL Linux `/dev/dxg` + DXCore/D3DKMT 并独立探测 Level Zero 与 SYCL 能力），以及 host/cgroup 的 CPU/RAM。统一快照拥有宿主内存快照（`gpu.HostMemory`）、运行时能力与 GPU 可用显存字段；Intel 核显共享显存来自设备/运行时（原生 Windows 为 WDDM 共享上限/占用，Windows+WSL 为 DXCore 适配器显存上限与 memory-budget 占用并受 WSL 客户机可用内存限制），不被旧的 shared host-pool 覆盖。厂商内存查询返回不可用/不支持内存的设备（例如 NVIDIA GB10/Grace 级或其他统一内存 SoC）标记为 `unified_memory` 并保留，而不是丢弃设备或降级 CPU。动态显存每次 placement 都重新读取；静态 GPU 元数据（身份、总显存、compute capability、driver/runtime 能力）在适配器区分静态/动态值时按有界 TTL 缓存，并在动态探测发现设备变化或失败时失效。原生 Windows Intel 探测在进程内刷新 DXGI/Level Zero 元数据与 WDDM 计数器，不调用外部厂商工具；Windows+WSL 使用客户机 DXCore 桥接并只宣告真正初始化成功的 runtime family。scheduler、设备 API、GPU 状态、遥测采样、doctor 和 preflight 的 host 身份探测共用同一快照。静态 GPU 元数据的缓存/失效由该模块内部负责，调用方不得再添加 GPU 缓存或另一套宿主内存探测。AMD WSL 和原生 Windows 上的 AMD GPU 不在范围内；原生 Windows 支持 NVIDIA/CUDA 与 Intel/Level Zero 运行时；Windows+WSL 支持 NVIDIA/CUDA 以及安装流程预置的 Intel ZE/SYCL 运行时；原生 Linux 的 Intel 探测仍为后续项。
2. 为每个设备和 CPU 构造 runtime 兼容候选；manifest cell 按显式的 vendor/加速器/runtime 约束匹配（含 runtime 能力集合与 `runtime_min`）；跨架构兼容必须在 `match.accel` 显式声明，尚未适配的主机仍可使用最低优先级的 OS/ABI fallback。详见 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md)。
3. 有兼容 GPU runtime 时优先 GPU。
4. `gpu_count > 1` 时预留同样数量的 GPU，每张都要满足 VRAM 需求：已声明的 bundle 为 `min_vram_mib + vram_headroom_mib`，未声明 `min_vram_mib` 的 legacy bundle 使用保守的 6144 MiB 下限（`FLASHCLI_VRAM_HEADROOM_MIB=0` 可关闭预留）；全部成功或全部失败。
   - 统一内存设备（NVIDIA GB10/Grace 级、AMD APU、Intel 核显等集成 SoC/APU）没有独立 VRAM，标记 `unified_memory: true`。显存字段是设备/运行时报告的 GPU 可用显存：Intel 原生 Windows 使用 WDDM/DXGI 共享显存上限与 WDDM adapter 占用，并受当前宿主可用内存约束；Windows+WSL 的 Intel 使用 DXCore 适配器显存上限与 memory-budget 占用并受 WSL 客户机可用内存约束；NVIDIA/AMD 旧统一内存设备仍以共享宿主内存池为准。共用同一内存池的多个统一内存 GPU 需求累计计算；`min_vram_mib` 表示模型可用的显存。启动中的 resident 预扣在共享池视图上只扣一次，独立显存 GPU 仍按设备独立预留。`min_ram_mib` 只用于 CPU placement 准入。
   - 设备隔离由运行时定义：NVIDIA `CUDA_VISIBLE_DEVICES`；AMD `HIP_VISIBLE_DEVICES`/`ROCR_VISIBLE_DEVICES`；Intel `ze` 使用 `ZE_AFFINITY_MASK`，`sycl` 使用 `ONEAPI_DEVICE_SELECTOR=level_zero:<ids>`（见 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md)）。
5. 没有兼容 GPU runtime 且 bundle 有 CPU runtime cell 时，CPU 才是候选。CPU 准入在声明 `min_ram_mib` 时按其检查；未声明时为 best-effort（不预留 RAM）。host 没有对应探测的加速器不会出现在设备列表里；只有 CPU cell 能匹配的 bundle 因此走 CPU 路径，**不做显存预留**。同一张卡上多个这类 bundle 时用 `max_loaded` 限制并发。
6. **有 GPU runtime 但显存暂时不足时，不降级 CPU**；先淘汰空闲 resident、排队或 503。
7. 无候选：`503 no_placement`（`no_compatible_runtime` 或 `resource_exhausted`）。
8. 空闲 LRU 只停止无 lease 的 resident；不删资产，不驱逐 busy 模型。驱逐后等待请求立即重新探测动态 inventory，一旦可见显存满足准入就立刻放行，使用短时间有界退避而不是固定宽限睡眠；若仍无可用容量则进入正常 placement 队列。生产环境的 resident 统一归**调度器**所有：应用只准备磁盘资产，模型页不启动进程，因此空闲停止适用于所有无 lease 的 resident，不存在应用/模型页持有而长期不退出的情况。

设备与调度状态通过 `/api/v1/devices`、`/api/v1/scheduler` 暴露。

## 9. 配置

```json
{
  "max_loaded": 0,
  "vram_headroom_mib": 512,
  "idle_stop_seconds": 600,
  "resident_start_wait_seconds": 10,
  "resident_start_timeout_seconds": 120,
  "queue_timeout_seconds": 120,
  "placement_wait_seconds": 120,
  "inference_wait_seconds": 30,
  "queue_max": 64,
  "inference_queue_max": 16,
  "non_gated_timeout_seconds": 30,
  "min_residency_seconds": 60,
  "starvation_seconds": 60,
  "switch_cooldown_seconds": 60,
  "auto_pull": true,
  "cpu_fallback": "no-gpu-runtime"
}
```

- `max_loaded` 默认 `0`（不限制槽位）；placement 由兼容 GPU/CPU 和可用内存决定，而不是任意模型数量。也可通过 `PATCH /api/v1/settings`（`scheduler.max_loaded`）在运行时修改；调小不会停止已运行的 resident，只影响下一次启动。
- `vram_headroom_mib` 默认 512 MiB，可用 `FLASHCLI_VRAM_HEADROOM_MIB`（或配置文件）覆盖。未声明 `resources.min_vram_mib` 的 bundle 改为至少预留 6144 MiB；`FLASHCLI_VRAM_HEADROOM_MIB=0` 可关闭预留。
- `cpu_fallback` 默认 `no-gpu-runtime`，或 `disabled`；容量不足永不触发 CPU 回退。
- auto-pull 立即返回标准 503 + `Retry-After`；网关不会阻塞等待 preload。
- `idle_stop_seconds` 默认 600，也可通过 `PATCH /api/v1/settings`（`scheduler.idle_stop_seconds`，0 关闭）在运行时修改；覆盖值保存在 `$FLASHCLI_HOME/flashserver/settings.json`，优先于配置文件，无需重启或 root。
- `resident_start_timeout_seconds` 默认 `120` 秒，约束一次 resident start（拉起进程 + 就绪），同时限制网关等待，请求等待不会超过 start 本身。`GET /api/v1/settings` 只读暴露（`scheduler.resident_start_timeout_seconds`）；`resident_start_wait_seconds` 仍是单个请求自己等待多久后收到 `503 model_starting`。
- `queue_max` 默认 64，限制 flashserver 的 placement 等待者。`inference_queue_max` 默认 16，会作为 `FLASHCLI_SERVE_QUEUE_MAX` 注入每个 resident，限制该 serve host 的 FIFO 推理队列（`0` = 不限制）。`non_gated_timeout_seconds` 默认 30，限制不占槽请求（元数据、未声明 custom path）的总耗时；门控路由不受影响。`min_residency_seconds`、`starvation_seconds`、`switch_cooldown_seconds` 默认 60，控制 busy resident 抢占。`placement_wait_seconds` 默认 120，`inference_wait_seconds` 默认 30；`queue_timeout_seconds` 作为 placement 的兼容别名保留。
- 启动时校验配置，非法值直接失败。

## 10. 应用与桌面契约

- 应用生命周期是安装安装包 -> 准备模型 -> 执行配置；不 start/stop/load/unload 模型，不接收 child endpoint。
- setup 脚本通过命令行参数获得 `{base_url}`、`{model}`（第一个应用层模型 id，绝不是内部 bundle ref）和 `{api_key}`；`HOME`/`USERPROFILE` 指向配置的客户端 home。
- AppState 不再把 `pid`/child `endpoint` 作为推理入口。
- 桌面管理调用 `/api/v1/*`，推理示例使用 `/v1/*`。
- 桌面可显示 preload/unload（磁盘）和 resident 状态，但不提供应用级模型启停。
- 桌面必须在同一次变更中完成路由迁移；不要求兼容旧版本。

## 11. 安全与可观测性

- 网关与管理 API 共用 flashserver token；OpenAI 客户端使用 `Authorization: Bearer`。
- child serve 只绑定 loopback，绝不对外暴露。
- 网关转发前移除客户端 token。
- 每个请求记录：model、capability、preload/resident 决策、placement、排队时间、上游状态、lease 释放。
- 启动时用 `sched config ...` 逐项打印生效的调度策略（每项带简短说明），避免排障时还要结合 config 文件和 `settings.json` 覆盖去推断。
- 调度决策使用 `sched ...` 行，带外部 model id 和 [logging_standard.zh-CN.md](logging_standard.zh-CN.md) 定义的字段：`id`（转发或生成的 request id）、`model`、`outcome`、`code`/`reason`、`state`、`leases`、`waiting`、`waiters`、`queue_depth`、`queue_max`、耗时、`victim` 和 `devices`。事件包括 `acquire`、`wait begin/end`、`queue`、`evict`、`preempt`、`drain`、`resume`、`stop`、`stopped`、`start`、`idle`、`fastfail`、`nongated`、`admit`、`unload`、`shutdown`、`config`。每次 `Acquire` 恰好一行 `sched acquire` outcome；每次 drain/抢占/stop/start 转换一行。不能按 50ms 重试循环重复打印，不要记录每个 lease，也不要重复 gateway 请求行。禁止写入请求体、bundle ref、device id/UUID 或密钥。
- 记录收到的终止信号、每个退出阶段、失败的 resident start（耗时 + 子进程最后一行日志）以及一次性的加速器探测失败。未捕获的 panic 也会写入服务日志文件（`debug.SetCrashOutput`）。
- 通过 `/api/v1/ws` 推送 preload/unload/start/stop/evict 事件。

## 12. 校验与验收

单元测试：

- 模型解析（仅 FlashHub model id）、capability 路由、错误映射。
- custom `/v1/*` 透传：body/query 选模型、`model_conflict`、剥离选择器、method/path/query/body 保持、跳过 capability 门控、lease 释放、拒绝 custom WebSocket。
- 保留的 host 路径保持 `405`/`Allow` 语义；`/v1/models/{id}` 由 host 拥有，不转发。
- 客户端取消或上游流中断都会释放 lease，并保留已输出的部分内容。
- preload/unload 幂等、active lease 等待/409/force、共享资产保留。
- auto-pull job 去重、Retry-After 策略、完成后重试成功。
- 调度准入、LRU 空闲 stop、max_loaded、VRAM headroom、队列。
- 退出前停完 resident 并记录每个阶段；卡死的 start 在期限到达时被摘除；`model_starting` 携带预计就绪剩余时间（不超过剩余启动预算）；serve 子进程运行在独立进程组。
- 多卡 `gpu_count` 预留和 CPU runtime 回退。
- WSL 设备盘点和 no-placement 路径。

集成/验收：

- 假 child：JSON、SSE、multipart、WebSocket、客户端取消。
- 通过 fake FlashHub 拉取真实 `ServeEngine` bundle：preload → daemon 重启后仍为 preloaded → JSON/SSE → busy/force unload（`tests/e2e/gateway/test_gateway_server.py`）。
- 缺失模型自动 preload，重试后推理成功。
- 空闲 resident stop 不删资产，下次请求复用资产。
- busy 时 unload：409/等待/force。
- 只有无兼容 GPU runtime 时才 CPU 回退。
- 应用 install/preload + 只通过 `/v1` 推理，不使用 endpoint。
- 纯 HTTP 模型磁盘流程：preload → 模型列表（`model` + 展示用 `bundle_ref`）→ options → clean；job、调度、日志都使用 `model`，不出现 `ref`。
- 纯 HTTP 应用流程：安装 → 状态 → 配置（脚本收到 model id）→ 卸载（保留缓存）→ 重装 → 再配置。

真实 GPU + 公开模型验收（可复现）：

```bash
python scripts/test.py scheduler
```

默认 `8795` 被占用（例如 Windows Hyper-V 排除端口段）时设置 `FLASHCLI_SCHEDULER_PORT`。

脚本默认使用 `xym/hunyuan_05b_instruct_rtx:1.0.0` 和 `xym/ernie45_0p3b_rtx:1.0.0`（可用 `FLASHCLI_SCHEDULER_MODEL_A/B` 覆盖），在单张 8 GiB GPU 上覆盖：

- 默认 `max_loaded=0`，两个真实模型同时驻留同一张卡；
- 空闲 stop 保留磁盘 preload，下一次请求重新启动；
- 杀死 serve 子进程后，下一次请求只重启一次；
- VRAM hog 占用显存时，真实空闲显存准入拒绝启动；
- `max_loaded=1`：第二个模型排队并在超时后返回 `no_placement`；
- 第一个模型空闲后，LRU 淘汰并启动第二个模型；
- 活跃流进行中重启 daemon：客户端流被中断，磁盘 preload 保留，下一次请求用新的 resident 服务；
- busy unload 返回 409，`wait_seconds` 返回 409，`force` 中断流并释放 lease。

首次运行需要网络；脚本保留 home/cache，后续运行更快（`FLASHCLI_SCHEDULER_HOME`，`FLASHCLI_SCHEDULER_FRESH=1` 可重置）。

## 13. 不在范围内

- 不带 namespace 的短模型名、没有显式映射的用户 alias、无边界漂移的 `latest`。FlashHub `namespace/model` 解析属于支持范围，并会固定选中版本；bundle ref 只在内部使用，外部请求会被拒绝。
- AMD WSL、原生 Windows 上的 AMD GPU 支持；原生 Linux 的 Intel GPU 支持（后续适配器，OS key 保持 `linux`）。AMD 原生 Linux 已支持（NVIDIA + AMD GPU，CPU fallback）；原生 Windows 支持 NVIDIA/CUDA 与 Intel/Level Zero 运行时；Windows+WSL 支持 NVIDIA/CUDA 与安装流程预置的 Intel ZE/SYCL 运行时（在 Linux 内通过 `/dev/dxg` 直接读取，不引入 helper，OS key 保持 `linux`）。
- 超出 `gpu_count` 的跨 GPU tensor-parallel 拓扑要求。
- 模型专属参数 schema；未来由 bundle 规范声明，网关做通用 schema 校验。
- 应用级模型启停或 endpoint 访问。
