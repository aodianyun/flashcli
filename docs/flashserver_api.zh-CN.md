# flashserver 对外 HTTP API（OpenAI 兼容）

[English](flashserver_api.md) · **简体中文**

> 适用版本：`1.2.5.20261224` > 适用对象：通过 HTTP 调用 flashserver 的应用、SDK、桌面端与运维脚本。> 权威契约：[`go/internal/server/openapi.yaml`](../go/internal/server/openapi.yaml)。服务运行时在 `/openapi.yaml` 提供该文件，在 `/docs` 提供内嵌 Swagger UI；`info.version` 始终等于正在运行的 flashserver 版本。

本文档把 flashserver 的**全部对外 HTTP 接口**汇总到一处：

- OpenAI / Anthropic 兼容推理网关：`/v1/*`
- 管理 API：`/api/v1/*`
- 标准图像/视频/音频生成接口（含 `openai.audios` 与 `openai.music` 扩展任务 API），以及五类专用接口：ASR、TTS、音频分离、视频擦除、OCR
- 模型选择、调度、错误码、限流与生命周期行为

本文档面向调用方。bundle 的内部实现、manifest、打包与发布规则见各分类标准。

---

## 目录

1. [概览](#1-概览)
2. [快速开始](#2-快速开始)
3. [通用约定](#3-通用约定)
4. [OpenAI 兼容网关 `/v1`](#4-openai-兼容网关-v1)
5. [模型调度与生命周期](#5-模型调度与生命周期)
6. [多模态类别接口](#6-多模态类别接口)
   - [6.1 ASR 语音识别](#61-asr-语音识别)
   - [6.2 TTS 语音合成](#62-tts-语音合成)
   - [6.3 音频分离](#63-音频分离)
   - [6.4 视频擦除](#64-视频擦除)
   - [6.5 OCR 文字识别](#65-ocr-文字识别)
7. [管理 API `/api/v1`](#7-管理-api-apiv1)
8. [错误码总表](#8-错误码总表)
9. [客户端接入示例](#9-客户端接入示例)
10. [限制与已知约束](#10-限制与已知约束)
11. [相关文档](#11-相关文档)

---

## 1. 概览

flashserver 是本地单用户模型调度守护进程。**默认接口地址**为：

```text
http://127.0.0.1:8790/v1
```

管理 API 使用相同主机和端口下的 `http://127.0.0.1:8790/api/v1`。Windows 安装器可能选择其他端口；端口记录在 `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`。

同一个端口提供两个命名空间：

| 命名空间 | 用途 | 调用方 |
|---|---|---|
| `/v1/*` | **OpenAI 兼容推理网关** | 应用、OpenAI/Anthropic SDK、桌面端推理 |
| `/api/v1/*` | **管理 API** | 桌面端、运维脚本、控制台 |

关键边界：

- 应用和桌面端**只通过 `/v1/*` 做推理**，不启动、停止、加载、卸载模型，也拿不到 child serve 端点。
- preload/unload 是**磁盘操作**；resident 的启动/停止由调度器内部完成。
- `/v1/*` 中的标准路由按模型声明的 `capabilities` 开放；其他 `/v1/*` 路径是 bundle 自定义路由，由 bundle 决定是否存在。
- `device_id` 只在 flashserver 内部使用，**不会出现在推理请求或响应中**。只有 loopback-only 的 `GET /api/v1/device-info` 会为本地桌面诊断对话框返回它。

### 1.1 鉴权

默认关闭鉴权：未启用 `--management-auth` 且未配置静态 `token` 时，能访问 `addr` 的任何人都可以调用全部 API；`addr` 绑定 `0.0.0.0` 时也包括局域网内的其他设备。

守护进程以 `--management-auth`（配置项 `management_auth: true`）启动时，**管理 API（`/api/v1/*`）** 需要登录会话。桌面客户端尚不支持登录，因此无法使用开启该选项的服务。系统只有一个账号，保存在 SQLite `$FLASHCLI_HOME/flashserver/auth.db` 中；首次登录为 `admin` / `888888`。不能新增或删除账号，只能修改密码。

1. 调用 `POST /api/v1/auth/login` 登录，密码字段传 `md5(密码)` 的 32 位十六进制字符串（不传明文）：

   ```bash
   curl -X POST http://127.0.0.1:8790/api/v1/auth/login \
     -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"21218cca77804d2ba1922c33e0151105"}'
   # {"token":"<token>","token_type":"Bearer","expires_at":"...","expires_in":86400,"username":"admin"}
   ```

2. 其他 `/api/v1/*` 调用都携带该令牌：

   ```http
   Authorization: Bearer <token>
   ```

或 `X-Flashcli-Token: <token>`。仅 `/api/v1/ws` WebSocket 握手允许浏览器使用 `?token=<token>`。

- 令牌有效期 24 小时。缺少令牌返回 `403 auth_required`；令牌无效、已注销或已过期返回 `403 invalid_token`。本地 loopback 调用方同样适用。
- 服务端保存的是客户端 md5 摘要加随机盐后的 PBKDF2-SHA256 哈希，会话令牌只保存 SHA-256 哈希。

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/v1/auth/login` | `{username, password: md5hex}` → `{token, token_type, expires_at, expires_in, username}`；`400 invalid_password_format`、`401 invalid_credentials` |
| `POST` | `/api/v1/auth/logout` | 注销当前令牌 |
| `GET` | `/api/v1/auth/account` | `{username, created_at, password_changed_at?, default_password}` |
| `PUT` | `/api/v1/auth/password` | `{old_password: md5hex, new_password: md5hex}`；注销其他所有会话；旧密码错误返回 `400 invalid_old_password` |
| `GET` | `/api/v1/auth/logins?limit=50&offset=0` | 登录记录（最新优先）：`{id, time, username, success, reason?, remote_addr, user_agent, expires_at?}` |

每次登录尝试（成功或失败）都会记录时间、对端地址和 User-Agent。

**AI 网关（`/v1/*`）** 不需要登录会话。如果守护进程配置了静态 `token`，`/v1/*` 需要以 `Authorization: Bearer <token>` 或 `X-Flashcli-Token` 携带它（否则 `401`）；该静态 token 在 `/api/v1/*` 上同样有效。

免鉴权路径：

```text
/health
/
/docs
/ui/*
/console/*
/openapi.yaml
POST /api/v1/auth/login
```

---

## 2. 快速开始

默认接口地址为 `http://127.0.0.1:8790/v1`；OpenAI 兼容 SDK 将它用作 `base_url`。

```bash
# 1) 列出可用模型
curl http://127.0.0.1:8790/v1/models

# 2) 对话（调度器会自动 preload 并启动 resident）
curl http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Hello"}]
  }'

# 3) 语音识别（multipart，model 是表单字段）
curl http://127.0.0.1:8790/v1/audio/transcriptions \
  -F model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B \
  -F file=@speech.wav \
  -F response_format=verbose_json

# 4) 语音合成（JSON）
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "k2-fsa/OmniVoice",
    "input": "你好，世界",
    "reference_audio": "/data/ref.wav",
    "reference_text": "你好",
    "language": "zh",
    "response_format": "wav"
  }' --output out.wav

# 5) OCR（自定义路由，用 ?model= 或 body model 选择模型）
curl 'http://127.0.0.1:8790/v1/ocr?model=baidu/PP-OCRv6' \
  -H 'Content-Type: application/json' \
  -d '{"image": "/data/pages/page.png"}'

# 6) 音频分离（自定义路由）
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -F 'file=@input.wav' \
  -F 'output_directory=/data/output/'

# 7) 视频擦除（自定义路由，异步任务）
curl 'http://127.0.0.1:8790/v1/video/erase?model=zibojia/minimax-remover' \
  -H 'Content-Type: application/json' \
  -d '{"video": "data:video/mp4;base64,...", "mask": "data:image/png;base64,...", "async": true}'
```

首次请求缺失模型时，flashserver 会返回 `503 model_preparing` 并在后台自动 preload；客户端按 `Retry-After` 重试即可。

---

## 3. 通用约定

### 3.1 模型标识 `model`

`model` 始终是 FlashHub **`namespace/model`** id，可选带版本：

| 形式 | 示例 | 说明 |
|---|---|---|
| `namespace/model` | `thinkingmachines/Inkling-2-Mini` | 最新版本；优先本地缓存，否则通过 FlashHub 目录解析 |
| `namespace/model:version` | `Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B:1.0.0` | 精确版本 |

规则：

- **不支持**不带 namespace 的短名、用户自定义 alias、显式 `latest`，以及内部 bundle ref（`flashcli-bundle/<name>:<version>` 或仓库风格的 `owner/name:version`）。bundle ref 是缓存/调度键，网关会以 `400 invalid_model` 拒绝。
- 不带版本表示最新版本，带版本表示精确版本。flashserver 在内部把它解析为一个具体 bundle ref；调用方不提供也不需要它。
- 解析为本地优先：先查设备级别名缓存，再查当前设备已缓存的 bundle marker（带版本精确匹配，不带版本取最新缓存版本），之后才请求 FlashHub 目录；只有真正未命中或显式 resync 才请求 FlashHub。设备上报失败、设备未绑定或目录不可用都不会阻塞本地已缓存模型。
- 解析后的 bundle ref 只通过 `GET /api/v1/models` 与 `/api/v1/ws` `models` 快照的 `bundle_ref` 展示/诊断字段暴露，网关不会返回它。
- 同一次请求中，body/form 的 `model` 与 query 的 `?model=` 可以同时出现，但**必须完全一致**，否则返回 `400 model_conflict`。
- 响应中的 `model` 字段会回显调用方请求的值。
- 当模型有多个发布仓库时，可发送 `X-Flashcli-Repo: <owner/name>` 和 `X-Flashcli-Version: <version>` 选择。`repo` 只是可选的高级解析提示，从不属于模型身份或缓存键。

### 3.2 各请求形态从哪里读取 `model`

| 请求 | `model` 位置 |
|---|---|
| `POST /v1/chat/completions`、`/completions`、`/responses`、`/embeddings`、`/moderations`、`/audio/speech`、`/images/generations`、`/messages`、`/messages/count_tokens` | JSON body `model` |
| `POST /v1/audio/transcriptions`、`/audio/translations`、`/images/edits`、`/images/variations`、`/videos`、`/audios`、`/music` | multipart 表单字段 `model`；`/videos`、`/audios`、`/music` 也接受 JSON body `model` |
| `WS /v1/realtime` | `?model=<model>` |
| `GET /v1/videos`、`GET/DELETE /v1/videos/{id}`、`GET /v1/videos/{id}/content` | `?model=<model>` |
| `GET /v1/audios`、`GET/DELETE /v1/audios/{id}`、`GET /v1/audios/{id}/content` | `?model=<model>` |
| `GET /v1/music`、`GET/DELETE /v1/music/{id}`、`GET /v1/music/{id}/content` | `?model=<model>` |
| `GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel` | `?model=<model>` |
| 自定义 `/v1/*` JSON/multipart | body/form `model`；body 刻意不携带时用 `?model=` |
| 自定义 `/v1/*` GET/DELETE/HEAD/其他 body | `?model=<model>` |
| `GET /v1/models`、`GET /v1/models/{id}` | 不需要模型选择，仅列表/详情 |

### 3.3 请求头

| 请求头 | 方向 | 说明 |
|---|---|---|
| `Authorization: Bearer <token>` | 请求 | 管理 API 会话令牌，或网关静态 token |
| `X-Flashcli-Token: <token>` | 请求 | 另一种令牌写法 |
| `X-Flashcli-Repo: <owner/name>` | 请求 | 当 `namespace/model` 有多个发布时固定仓库 |
| `X-Flashcli-Version: <version>` | 请求 | 固定版本 |
| `anthropic-version` | 请求 | `GET /v1/models`、`GET /v1/models/{id}` 返回 Anthropic 结构 |
| `X-Flashcli-Preload-Job` | 响应 | `503 model_preparing` 时携带后台 preload 任务 id |
| `Retry-After` | 响应 | 建议重试秒数（整数，不会为 0） |
| `Allow` | 响应 | `405` 时列出该路径允许的方法 |

### 3.4 请求体大小

| 类型 | 上限 | 说明 |
|---|---|---|
| 网关 JSON 请求/响应体 | 32 MiB | 超过返回 `413 request_too_large` |
| 网关 multipart 上传 | 默认 256 MiB | 由 `max_upload_bytes` 配置 |

### 3.5 流式响应（SSE）

- `Content-Type: text/event-stream`。
- 每个事件以 `data: <json>` 行发送，空行分隔。
- OpenAI Chat Completions 与 Completions 流以 `data: [DONE]` 结束；Responses 流以 `response.completed` 或 `response.failed` 结束。
- Anthropic Messages 流以 `message_stop` 事件结束。
- 网关会原样转发 SSE，并改写 payload 中字符串类型的 `model` 字段为调用方请求值；超过 32 MiB 的 JSON 响应不缓冲、不重写，直接透传。

### 3.6 错误结构

网关自身的调度/校验错误使用 OpenAI 风格：

```json
{
  "error": {
    "message": "model is being preloaded",
    "type": "server_busy",
    "param": null,
    "code": "model_preparing",
    "model": "thinkingmachines/Inkling-2-Mini",
    "job_id": "job_..."
  }
}
```

字段：

| 字段 | 说明 |
|---|---|
| `message` | 人类可读信息 |
| `type` | `invalid_request_error` / `server_busy` / `server_error` 等 |
| `param` | 网关产生的错误始终为 `null`：网关不会指向单个字段 |
| `code` | 机器可读错误码；请求体无法解析时为 `null`（OpenAI 的形状） |
| `model` | 出错请求的模型值（可能省略） |
| `job_id` | 后台任务 id（`model_preparing` 时可能出现） |

bundle 自定义路由（ASR/TTS/OCR/音频分离/视频擦除）由 bundle 自己产生错误体；它们遵循各自标准的 OpenAI 风格结构，可能额外包含 `param`、`details` 等字段。

管理 API 的错误体通常是字符串：

```json
{"error": "targets is required"}
```

busy/准入冲突（`409`）使用结构化 envelope：

```json
{"error": {"message": "...", "type": "conflict", "code": "model_busy", "model": "..."}}
```

### 3.7 标准路由与自定义路由

- **标准路由**：OpenAI/Anthropic 推理路由 + 模型列表/详情。推理路由按 capability 门控；模型列表/详情由 host 拥有且始终可用。推理路由未声明 capability 时返回 `400 unsupported_capability`。
- **自定义路由**：任何其他 `/v1/*` 路径，由 bundle `register_routes(app)` 拥有。网关**不做 capability 门控**，只负责模型选择、生命周期、租约和原样转发。
- **门控自定义路由**：`register_routes` 可返回 `(method, path)` 或 `(method, path, hold)` 元组把推理路由声明为占槽。serve host 会为请求（`hold=request`）或整个 job（`hold=job`）持有推理槽位；未声明的自定义路由由 bundle 自管、不门控。被 `register_routes` 覆盖的标准路径自动保留标准分类。
- 保留路径：`/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*`。这些路径下的未知路径不会作为自定义路由转发；方法不匹配返回 `405` + `Allow`，畸形路径返回 `404`。
- 不支持自定义 WebSocket 路由；实时场景使用 `/v1/realtime`。

---

## 4. OpenAI 兼容网关 `/v1`

### 4.0 路由总表

| 方法 | 路径 | Capability | 说明 |
|---|---|---|---|
| `GET` | `/v1/models` | — | 模型列表 |
| `GET` | `/v1/models/{id}` | — | 模型详情 |
| `POST` | `/v1/chat/completions` | `openai.chat` | Chat Completions |
| `POST` | `/v1/completions` | `openai.completions` | 旧版文本补全 |
| `POST` | `/v1/responses` | `openai.responses` | Responses API |
| `GET` | `/v1/responses/{id}` | `openai.responses` | 查询存储的响应（`?model=`） |
| `DELETE` | `/v1/responses/{id}` | `openai.responses` | 删除存储的响应（`?model=`） |
| `POST` | `/v1/responses/{id}/cancel` | `openai.responses` | 取消后台响应（`?model=`） |
| `POST` | `/v1/embeddings` | `openai.embeddings` | 向量嵌入 |
| `POST` | `/v1/moderations` | `openai.moderations` | 内容审核 |
| `POST` | `/v1/audio/transcriptions` | `openai.audio.transcriptions` | 语音识别（multipart） |
| `POST` | `/v1/audio/translations` | `openai.audio.translations` | 语音翻译（multipart） |
| `POST` | `/v1/audio/speech` | `openai.audio.speech` | 语音合成 |
| `POST` | `/v1/images/generations` | `openai.images.generations` | 图像生成 |
| `POST` | `/v1/images/edits` | `openai.images.edits` | 图像编辑（multipart） |
| `POST` | `/v1/images/variations` | `openai.images.variations` | 图像变体（multipart） |
| `POST` | `/v1/videos` | `openai.videos` | 视频生成（JSON 或 multipart） |
| `GET` | `/v1/videos` | `openai.videos` | 视频任务列表（`?model=`） |
| `GET` | `/v1/videos/{id}` | `openai.videos` | 视频任务详情（`?model=`） |
| `DELETE` | `/v1/videos/{id}` | `openai.videos` | 删除视频任务（`?model=`） |
| `GET` | `/v1/videos/{id}/content` | `openai.videos` | 下载视频内容（`?model=`） |
| `POST` | `/v1/audios` | `openai.audios` | 文生音频任务（JSON 或 multipart） |
| `GET` | `/v1/audios` | `openai.audios` | 音频任务列表（`?model=`） |
| `GET` | `/v1/audios/{id}` | `openai.audios` | 音频任务详情（`?model=`） |
| `DELETE` | `/v1/audios/{id}` | `openai.audios` | 删除音频任务（`?model=`） |
| `GET` | `/v1/audios/{id}/content` | `openai.audios` | 下载音频内容（`?model=`） |
| `POST` | `/v1/music` | `openai.music` | 文生音乐任务（JSON 或 multipart） |
| `GET` | `/v1/music` | `openai.music` | 音乐任务列表（`?model=`） |
| `GET` | `/v1/music/{id}` | `openai.music` | 音乐任务详情（`?model=`） |
| `DELETE` | `/v1/music/{id}` | `openai.music` | 删除音乐任务（`?model=`） |
| `GET` | `/v1/music/{id}/content` | `openai.music` | 下载音乐内容（`?model=`） |
| `POST` | `/v1/messages` | `anthropic.messages` | Anthropic Messages |
| `POST` | `/v1/messages/count_tokens` | `anthropic.count_tokens` | Anthropic token 计数 |
| `WS` | `/v1/realtime` | `openai.realtime` | 实时会话（`?model=`） |
| `*` | `/v1/<custom-path>` | — | bundle 自定义路由 |

所有标准推理路由都要求显式 `model`（FlashHub `namespace/model` id）；网关不会根据路由或当前 resident 猜测模型。`GET /v1/models` 与 `GET /v1/models/{id}` 不需要 model 选择器。

`/v1/audios*` 与 `/v1/music*` 是 flashcli 扩展，不是 OpenAI 端点。它们是 host 自有的通用扩展 job API：归类规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §4.1，OpenAPI 契约用 `x-flashcli-extension: true` 标记这些路径。

---

### 4.1 模型列表与详情

#### `GET /v1/models`

返回 OpenAI 列表结构：

```json
{
  "object": "list",
  "data": [
    {
      "id": "thinkingmachines/Inkling-2-Mini",
      "object": "model",
      "created": 1760000000,
      "owned_by": "flashcli",
      "capabilities": ["openai.chat", "openai.responses"]
    }
  ]
}
```

说明：

- 列表 = FlashHub `/models` 目录（由 flashserver 内部 `device_id` 过滤）+ 本地已 preload/resident 的 model id。
- 设备未绑定（FlashHub 返回 `organization_id: 0`）时，目录不贡献条目；本地已 preload/resident 的 model id 仍会列出，不回退公共目录。
- `capabilities` 在模型未声明任何能力时省略；否则为非空数组，列出 host 拥有的能力。需要区分 `null`（script/native 或未知）与 `[]`（关闭 host 推理路由）时，请使用 `GET /api/v1/models`。

带 `anthropic-version` 请求头时返回 Anthropic 结构：

```json
{
  "data": [
    {
      "type": "model",
      "id": "thinkingmachines/Inkling-2-Mini",
      "display_name": "thinkingmachines/Inkling-2-Mini",
      "created_at": "2026-11-30T10:00:00Z"
    }
  ],
  "has_more": false,
  "first_id": "thinkingmachines/Inkling-2-Mini",
  "last_id": "thinkingmachines/Inkling-2-Mini"
}
```

Anthropic 列表支持 `limit`（1–1000，默认 20）、`before_id`、`after_id`。

#### `GET /v1/models/{id}`

- `id` 可 URL 编码斜杠。
- 默认返回 OpenAI 模型对象；带 `anthropic-version` 时返回 Anthropic 对象。
- 未找到返回 `404 model_not_found`（Anthropic：`404 not_found_error`）。

---

### 4.2 `POST /v1/chat/completions`

Capability：`openai.chat`。

#### 请求字段

| 字段 | 类型 | 必填 | 默认 | 说明 |
|---|---|---|---|---|
| `model` | string | 是 | — | 模型标识 |
| `messages` | array | 是 | — | 非空；元素支持 `role`、`content`、`tool_calls`、`tool_call_id`、`name` |
| `max_tokens` / `max_completion_tokens` | integer | 否 | 256 | 最大生成 token 数 |
| `temperature` | number | 否 | 0 | 采样温度 |
| `top_p` | number | 否 | 1 | 核采样 |
| `top_k` | integer | 否 | 0 | Top-k 采样（扩展字段） |
| `stop` | string / array | 否 | — | 停止序列 |
| `seed` | integer | 否 | — | 随机种子 |
| `stream` | boolean | 否 | false | 是否 SSE 流式 |
| `tools` | array | 否 | — | 函数工具 |
| `functions` | array | 否 | — | 旧版 OpenAI functions（映射为 tools） |
| `tool_choice` | string / object | 否 | — | 工具选择策略 |
| `parallel_tool_calls` | boolean | 否 | — | 允许并行函数调用 |
| `reasoning_effort` | string | 否 | — | 推理强度提示 |
| `stream_options` | object | 否 | — | `include_usage` 在最后一个 SSE chunk 中附带 usage |
| `n` | integer | 否 | 1 | 生成候选数，≥1 |
| `response_format` | object | 否 | — | 透传给 bundle，不强制 |
| `logprobs` | boolean | 否 | — | 透传给 bundle，不保证产生 |
| `presence_penalty` / `frequency_penalty` | number | 否 | — | 透传给 bundle |
| `user` | string | 否 | — | 透传给 bundle |

未知字段会进入 `ChatRequest.extras` 交给 bundle。

#### 非流式响应

```json
{
  "id": "chatcmpl-...",
  "object": "chat.completion",
  "created": 1760000000,
  "model": "thinkingmachines/Inkling-2-Mini",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "Hello!",
        "reasoning_content": "...",
        "tool_calls": []
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 12,
    "completion_tokens": 8,
    "total_tokens": 20
  }
}
```

- `content` 可能为 `null`（纯工具调用时）。
- `reasoning_content` 在启用思考且模型支持时出现；`<think>` 标签不会泄漏到正文。
- `tool_calls` 为 OpenAI 结构。

#### 流式响应

- 事件类型：`chat.completion.chunk`。
- 首个 chunk 携带 `role`（以及 `reasoning_content`/`reasoning` 或 `content`）。
- 随后是增量 delta；结束时发送 finish chunk（可能含 `usage`），最后 `data: [DONE]`。
- `n > 1` 时用 `choices[].index` 区分候选。

#### 示例

```bash
curl http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "用一句话解释 FlashRT"}],
    "max_tokens": 256,
    "stream": false
  }'
```

---

### 4.3 `POST /v1/completions`

Capability：`openai.completions`。

| 字段 | 说明 |
|---|---|
| `prompt` | 字符串或字符串数组；空字符串/空数组 → `400` |
| `max_tokens`、`temperature`、`top_p`、`stop`、`seed`、`stream`、`n`、`echo` | 映射到引擎 |
| `logprobs`、`best_of`、`suffix` | 不支持 → `400` |

输出为 `text_completion` 或 SSE 文本增量；choice 数量 = prompts × `n`。

---

### 4.4 `POST /v1/responses`

Capability：`openai.responses`。

#### 请求字段

| 字段 | 说明 |
|---|---|
| `input` | 字符串或 item 数组 |
| items | `message`（`input_text`/`output_text`/`text`、`input_image`、`input_file`）、`function_call`、`function_call_output`、`reasoning` |
| `input_file` | `file_data` 支持 base64 或内联 UTF-8 文本；`file_id` → `501` |
| `instructions` | 系统消息 |
| `max_output_tokens`、`temperature`、`top_p` | 映射 |
| `tools`、`tool_choice` | 仅函数工具；其他类型 → `400` |
| `previous_response_id` | 重放已存储对话；未知 → `400` |
| `metadata`、`store` | 内存存储；`store:false` 禁止检索 |
| `text.format` | 映射为 `response_format` 放入 extras |
| `reasoning`、`truncation`、`parallel_tool_calls` | 透传给 bundle |
| `background` | 异步执行；与 `stream` 同时使用 → `400` |

#### 响应

标准 `response` 对象：

- `status`：`completed` / `incomplete`
- `output`：`reasoning` / `message` / `function_call`
- `output_text`
- `usage`

流式事件：

```text
response.created
response.in_progress
response.output_item.added
response.content_part.added
response.reasoning_summary_text.delta
response.reasoning_summary_text.done
response.output_text.delta
response.output_text.done
response.content_part.done
response.output_item.done
response.function_call_arguments.done
response.completed / response.failed
```

`finish_reason == "length"` 时 `status` 为 `"incomplete"`。

#### 后台响应子路由

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/v1/responses/{id}?model=<model>` | 查询存储的响应；未知 → `404` |
| `DELETE` | `/v1/responses/{id}?model=<model>` | 返回 `{id, object:"response.deleted", deleted:true}` |
| `POST` | `/v1/responses/{id}/cancel?model=<model>` | 取消运行中的后台响应；已完成/不存在 → `400`/`404` |

---

### 4.5 `POST /v1/embeddings`

Capability：`openai.embeddings`。

| 字段 | 说明 |
|---|---|
| `input` | 字符串 / 字符串数组 / token 数组 / token 数组的数组 |
| `dimensions` | 输出维度 |
| `encoding_format` | `float` 或 `base64`（小端 float32） |

响应：

```json
{
  "object": "list",
  "data": [{"object": "embedding", "embedding": [0.1, 0.2], "index": 0}],
  "model": "acme/embedding-model",
  "usage": {"prompt_tokens": 5, "total_tokens": 5}
}
```

引擎输出数量不匹配 → `500`。

---

### 4.6 `POST /v1/moderations`

Capability：`openai.moderations`。

| 字段 | 说明 |
|---|---|
| `input` | 字符串或字符串数组 |

响应：`id`、`model`、`results[]`、`usage`。

---

### 4.7 音频（通用 OpenAI 路由）

> ASR/TTS 专用扩展见 [6.1](#61-asr-语音识别) 与 [6.2](#62-tts-语音合成)。本节是 host 提供的标准 OpenAI 子集。

#### `POST /v1/audio/transcriptions`

Capability：`openai.audio.transcriptions`。`Content-Type: multipart/form-data`。

| 字段 | 必填 | 说明 |
|---|---|---|
| `file` | 是 | 音频文件 |
| `model` | 是 | 模型标识（表单字段） |
| `language` | 否 | 语言提示 |
| `prompt` | 否 | 上下文/术语提示 |
| `response_format` | 否 | `json` / `text` / `srt` / `vtt` / `verbose_json` |
| `temperature` | 否 | 采样温度 |
| `timestamp_granularities[]` | 否 | `word` / `segment` |

输出：

- `json`：`{"text": "..."}`
- `text`：纯文本
- `srt` / `vtt`：字幕
- `verbose_json`：`task:"transcribe"`、segments、words

#### `POST /v1/audio/translations`

Capability：`openai.audio.translations`。字段与 transcriptions 相同；`verbose_json` 使用 `task:"translate"`。

#### `POST /v1/audio/speech`

Capability：`openai.audio.speech`。JSON body。

| 字段 | 必填 | 说明 |
|---|---|---|
| `input` | 是 | 待合成文本 |
| `model` | 是 | 模型标识 |
| `voice` | 否 | 音色（默认 `alloy`；bundle 可忽略） |
| `response_format` | 否 | `mp3`（默认）/ `opus` / `aac` / `flac` / `wav` / `pcm` |
| `speed` | 否 | 0.25–4.0（默认 `1.0`） |
| `instructions` | 否 | 风格指令（bundle 可忽略） |

输出：对应媒体类型的音频字节。TTS 专用扩展见 [6.2](#62-tts-语音合成)。

---

### 4.8 图像

三个路由都由 host 拥有并按 capability 门控；bundle 实现 `ServeEngine.generate_images()`，不得注册任何 `/v1/images*` 路由。

| 方法 | 路径 | Body | Capability |
|---|---|---|---|
| `POST` | `/v1/images/generations` | JSON | `openai.images.generations` |
| `POST` | `/v1/images/edits` | multipart | `openai.images.edits` |
| `POST` | `/v1/images/variations` | multipart | `openai.images.variations` |

#### 请求字段

| 字段 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `prompt` | `generations`/`edits` 必填；`variations` 必须为空（除非 bundle 文档声明支持文本引导） | — | ≤ 4000 字符 |
| `model` | 是 | — | FlashHub `namespace/model` id（对 bundle 不透明） |
| `n` | 否 | `1` | 1 ≤ `n` ≤ bundle `MAX_N` |
| `size` | 否 | `1024x1024` | `auto` 或 bundle 支持列表中的 `<width>x<height>`；每个 bundle 都必须支持 `1024x1024` |
| `quality` | 否 | `auto` | `auto` / `low` / `medium` / `high`；DALL·E `standard` → `medium`、`hd` → `high` |
| `style` | 否 | — | 只能是 `null`，除非 bundle 文档声明支持风格 |
| `response_format` | 否 | `url` | `url` / `b64_json` |
| `image` / `image[]` | `edits`/`variations` 必填 | — | multipart 文件部分，按顺序 |
| `mask` | 否 | — | multipart 文件；带 alpha 的 PNG，透明像素为需重绘区域；仅 `edits` |

`extras` 标准扩展键：`negative_prompt`、`seed`、`num_inference_steps`、`guidance_scale`、`strength`（仅 `edits`）、`output_format`（`png`/`jpeg`/`webp`）、`output_compression`、`user`。未知键返回 `400 unsupported parameter: <key>`；`null` 视为未提供。

响应：

```json
{
  "created": 1760000000,
  "data": [{"url": "data:image/png;base64,...", "revised_prompt": "..."}],
  "usage": {}
}
```

`url` 是 `data:image/...;base64,...` URI；`b64_json` 携带同样的字节但不含 data URI 前缀。`data` 恰好 `n` 项，按请求顺序排列；`usage` 为 `{}`。

错误：字段/扩展无效或不受支持 → `400`（`invalid_request_error`）；输入图像或 mask 超过 20 MiB → `413 request_too_large`；推理槽位忙 → `429`（`rate_limit_error`，`Retry-After: 5`）；其他 bundle 失败 → `500`。

---

### 4.9 视频

Capability：`openai.videos`。路由由 host 拥有；bundle 实现 `create_video` / `list_videos` / `get_video` / `delete_video` / `download_video`。

| 方法 | 路径 | 模型选择 | 说明 |
|---|---|---|---|
| `POST` | `/v1/videos` | body/form `model` | JSON 或 multipart |
| `GET` | `/v1/videos` | `?model=` | `limit` 1–100（默认 20），最新在前；`{object:"list", data:[...], has_more}` |
| `GET` | `/v1/videos/{id}` | `?model=` | 任务详情或 `404` |
| `GET` | `/v1/videos/{id}/content` | `?model=` | 已完成任务的 `video/mp4` 字节 |
| `DELETE` | `/v1/videos/{id}` | `?model=` | `{id, object:"video.deleted", deleted:bool}` |

#### `POST /v1/videos`

| 字段 | 说明 |
|---|---|
| `prompt` | 必填、非空、≤ 4000 字符 |
| `model` | FlashHub `namespace/model` id |
| `seconds` | 时长；必须在 bundle 支持集合中 |
| `size` | `<width>x<height>`；必须在 bundle 支持集合中 |
| `input_reference` | multipart 文件 → bytes。JSON `extras.input_reference` 接受 `data:` URL、裸 base64 或 `{"image_url": "<data URL>"}`；远程 URL 和本地路径被拒绝（`400`） |

标准扩展键：`negative_prompt`、`seed`、`num_inference_steps`、`guidance_scale`、`fps`。未知键 → `400`。

任务对象（也是 `GET /v1/videos` 的每个元素）：

```json
{
  "id": "video_0123456789abcdef0123456789abcdef",
  "object": "video",
  "model": "thinkingmachines/Inkling-2-Mini",
  "status": "in_progress",
  "progress": 40,
  "created_at": 1795079000,
  "completed_at": null,
  "expires_at": 1795165400,
  "prompt": "a red fox running through snow",
  "seconds": "4",
  "size": "832x480",
  "error": null
}
```

- `status`：`in_progress` → `completed` | `failed`（不使用 `queued`）。
- `progress`：0–100；仅 `completed` 时为 `100`。
- `seconds` 是字符串；`size` 是实际渲染出的 `video.mp4` 尺寸。
- `error`：`null`，失败时为 `{"code","message"}`。
- 元数据路由同样会租用/启动 resident，并且任务必须在守护进程重启后保留。
- `GET /v1/videos/{id}/content` 忽略 `?variant=`，始终返回 `video/mp4`。
- 对 `in_progress` 任务执行 `DELETE` 返回 `deleted:false`，不删除任务。

错误：字段无效 → `400`；参考图过大 → `413 request_too_large`；任务未知/过期 → `404`；推理槽位忙 → `429`（`rate_limit_error`，`Retry-After: 5`）；其他 bundle 失败 → `500`。

---

### 4.10 音频与音乐生成任务

Capability：`openai.audios`（文生音频）与 `openai.music`（文生音乐）。两者都是 flashcli 扩展 job API，复用 OpenAI video job 形状；路由由 host 拥有，bundle 实现 `create_audio` / `list_audios` / `get_audio` / `download_audio` / `delete_audio`（音乐对应方法同理）。

| 方法 | 路径 | 模型选择 | 说明 |
|---|---|---|---|
| `POST` | `/v1/audios` | body/form `model` | 创建音频任务；JSON 或 multipart |
| `GET` | `/v1/audios` | `?model=` | `limit` 1–100（默认 20），最新优先；`{object:"list", data:[...], has_more}` |
| `GET` | `/v1/audios/{id}` | `?model=` | 任务详情或 `404` |
| `DELETE` | `/v1/audios/{id}` | `?model=` | `{id, object:"audio.deleted", deleted:bool}` |
| `GET` | `/v1/audios/{id}/content` | `?model=` | 音频字节；媒体类型由 bundle 设置 |
| `POST` | `/v1/music` | body/form `model` | 创建音乐任务；JSON 或 multipart |
| `GET` | `/v1/music` | `?model=` | `limit` 1–100（默认 20），最新优先；`{object:"list", data:[...], has_more}` |
| `GET` | `/v1/music/{id}` | `?model=` | 任务详情或 `404` |
| `DELETE` | `/v1/music/{id}` | `?model=` | `{id, object:"music.deleted", deleted:bool}` |
| `GET` | `/v1/music/{id}/content` | `?model=` | 音频字节；媒体类型由 bundle 设置 |

请求字段：

| 字段 | 适用 | 说明 |
|---|---|---|
| `prompt` | audios / music | 文本描述；音乐中为风格 prompt。bundle 校验其必需值 |
| `lyrics` | music | 字符串，可选；行以 `\n` 分隔；`[verse]` / `[chorus]` 等段落标签原样传递 |
| `instrumental` | music | 布尔，可选；`true` 表示纯音乐，不能与非空 `lyrics` 同时使用 |
| `seconds` | audios / music | 大于 0 的数值；bundle 校验支持范围。音乐可省略，由模型决定时长 |
| `response_format` | audios / music | bundle 定义的输出格式（例如 `wav` / `mp3`） |
| `input_reference` | audios / music | multipart 文件字段；JSON 值通过 `extras.input_reference` 传递 data URL 或裸 base64。远程 URL 和本地路径会被拒绝 |

任务对象：`{id, object:"audio"|"music", status, progress, created_at, completed_at, expires_at, prompt, seconds, error, ...}`。

- `status`：`in_progress` → `completed` | `failed`（没有 `queued`）。
- 创建任务占用推理槽位；list/get/download/delete 是元数据操作，不占用。
- `GET .../content` 返回编码后的字节，媒体类型由 bundle 设置。
- 对 `in_progress` 任务执行 `DELETE` 返回 `deleted:false`，不删除任务。
- 任务状态在 daemon 重启后保留；分类规则（渲染、任务存储、输出编码）见 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) 与 [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md)。

错误：字段无效 → `400`；参考音频过大 → `413 request_too_large`；任务未知/过期 → `404`；推理槽位忙 → `429`（`rate_limit_error`，`Retry-After: 5`）；其他 bundle 失败 → `500`。

---

### 4.11 Anthropic 兼容路由

#### `POST /v1/messages`

Capability：`anthropic.messages`。

| 输入 | 说明 |
|---|---|
| `messages` | 必填非空 |
| blocks | `text`（保留 `cache_control`）、`image`（base64/url）、`tool_use`、`tool_result`、`thinking`/`redacted_thinking`、`document` |
| `system` | 字符串或 blocks；保留 `cache_control` |
| `max_tokens`、`temperature`、`top_p`、`top_k`、`stop_sequences` | 映射 |
| `stream` | SSE |
| `tools` | `{name, description, input_schema}` → OpenAI function |
| `tool_choice` | `auto` / `any` / `none` / `tool` |
| `thinking` | `anthropic_thinking` 放入 extras；`enable_thinking` 由 `type != "disabled"` 推导 |
| `metadata` 等 | 透传 |

非流式输出：

```json
{
  "id": "msg_...",
  "type": "message",
  "role": "assistant",
  "model": "thinkingmachines/Inkling-2-Mini",
  "content": [{"type": "text", "text": "..."}],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 12, "output_tokens": 8}
}
```

流式事件：`message_start`、`content_block_start`、`content_block_delta`（`thinking_delta`/`text_delta`/`input_json_delta`）、`content_block_stop`、`message_delta`、`message_stop`、`error`。

#### `POST /v1/messages/count_tokens`

Capability：`anthropic.count_tokens`。校验规则与 messages 相同；输出：

```json
{"input_tokens": 123}
```

---

### 4.12 `WS /v1/realtime`

Capability：`openai.realtime`。通过 `?model=<model>` 选择模型。

如果 bundle 实现 `realtime_session(websocket, model)`，bundle 拥有完整事件协议；否则 host 提供文本状态机。

host 状态机事件：

| 方向 | 事件 |
|---|---|
| 客户端 → 服务端 | `session.update`、`conversation.item.create/delete/truncate`、`input_audio_buffer.append/commit/clear`、`response.create`、`response.cancel` |
| 服务端 → 客户端 | `session.created/updated`、`conversation.item.created/deleted/truncated`、`input_audio_buffer.committed/cleared`、`response.created`、`response.output_item.added/done`、`response.content_part.added/done`、`response.output_text.delta/done`、`response.function_call_arguments.done`、`response.done`、`error` |

限制：文本状态机；无 TTS/VAD/音频输出；reasoning 不输出。

---

### 4.13 自定义路由 `/v1/<custom-path>`

任何不属于标准路由的 `/v1/*` 路径都转发给选中模型的 `register_routes(app)`。

- 网关解析模型、管理生命周期、持有租约，然后**原样转发** method、path、剩余 query、body、SSE 和二进制响应。
- 不做 capability 门控；bundle 决定路由是否存在。
- 模型选择：JSON/multipart body 的 `model`；GET/DELETE/HEAD 以及 body 不带 `model` 时用 `?model=`。
- 网关会剥离 `?model=` 后再转发，但不会修改 body/form 中的 `model`；bundle 应把 body 中的 `model` 当作不透明值。
- 不支持自定义 WebSocket；返回 `501 custom_websocket_unsupported`。

典型自定义路由：

```text
POST /v1/audio/separations
GET  /v1/audio/spec
POST /v1/ocr
POST /v1/ocr/batch
GET  /v1/ocr/info
POST /v1/video/erase
GET  /v1/video/erase/jobs
GET  /v1/video/erase/jobs/{job_id}
GET  /v1/video/erase/jobs/{job_id}/result
DELETE /v1/video/erase/jobs/{job_id}
GET  /v1/video/erase/files/{job_id}/{path}
GET  /v1/video/erase/info
```

---

## 5. 模型调度与生命周期

### 5.1 一次推理请求的处理流程

```text
client -> /v1/<route> {model}
  -> 鉴权
  -> 解析 namespace/model 为一个具体 bundle ref（没有 bundle ref 直通）
  -> 校验路由 capability
  -> 未 preload：启动/复用 preload job
       -> 返回 503 model_preparing + Retry-After + X-Flashcli-Preload-Job
  -> scheduler.ensureResident(ref)
       -> ready：获取 lease
       -> starting：等待或 503 model_starting
       -> stopped：placement / admission / 必要时驱逐 / 启动
       -> no placement：排队或 503
  -> 代理到 child serve endpoint（JSON / SSE / multipart / WebSocket）
  -> 释放 lease；更新 last_used
  -> 空闲后停止 resident；磁盘资产保留
```

- 一个请求内部的 `n`、prompt 数组等是串行的；并发来自多个请求。
- 客户端断开时取消上游请求并释放租约。
- 标准路由校验 capability；自定义路由跳过 capability 校验，但仍获取租约，避免请求中途被驱逐。

### 5.2 首次请求与自动 preload

缺失模型时不会无限阻塞：

1. 启动或复用后台 preload 任务。
2. 返回 `503`、`Retry-After`、`X-Flashcli-Preload-Job`。
3. 客户端按 `Retry-After` 重试；任务在后台继续。
4. preload 完成后，同一请求路径会启动 resident。

`Retry-After` 策略（整数秒）：

| 条件 | `Retry-After` |
|---|---|
| 任务排在另一个 preload 之后 | `5` |
| 已知 ETA（剩余字节/速率或进度） | `clamp(ceil(eta), 5, 60)` |
| 无 ETA，任务年龄 < 1 分钟 | `5` |
| 无 ETA，1–5 分钟 | `15` |
| 无 ETA，5–15 分钟 | `30` |
| 无 ETA，> 15 分钟 | `60` |
| 可重试的临时 preload 失败 | `10` |
| 永久失败（非法 ref、校验、磁盘） | 不返回 `Retry-After` |

resident 启动：

- 最多等待 `resident_start_wait_seconds`（默认 10 秒）健康检查。
- 未就绪返回 `503 model_starting`，`Retry-After` 按预计就绪剩余时间返回（依据本 daemon 中该模型上一次成功启动的耗时，否则为剩余启动预算；不超过预算，`1..300` 秒）；启动在调度器内继续。
- 永久启动失败返回 `502`/`503`，不带重试提示。

### 5.3 调度错误与 HTTP 状态

| HTTP | `code` | `type` | 场景 |
|---|---|---|---|
| 400 | `model_required` | `invalid_request_error` | 请求未提供 `model` |
| 400 | `invalid_model` | `invalid_request_error` | `model` 不是 FlashHub `namespace/model` id（例如内部 bundle ref） |
| 400 | `model_conflict` | `invalid_request_error` | body/form 与 query 的 `model` 不一致 |
| 400 | `unsupported_capability` | `invalid_request_error` | 模型未声明该标准路由的 capability |
| 400 | `model_not_servable` | `invalid_request_error` | bundle 没有 serve entry，或 serve 模式不是 Python engine |
| 404 | `model_not_found` | `invalid_request_error` | 模型不可用；或未 preload 且 `auto_pull` 关闭 |
| 422 | `model_not_resolvable` | `invalid_request_error` | catalog 返回不完整/歧义的模型版本，或 bundle 身份无效 |
| 429 | `queue_full` | `server_busy` | placement 队列已满；`Retry-After: 5` |
| 429 | `queue_full` | `rate_limit_error` | serve host 推理队列已满；`Retry-After: 5` |
| 429 | `rate_limit_exceeded` | `rate_limit_error` | 推理槽位等待超时；`Retry-After: 5` |
| 499 | `client_closed` | `invalid_request_error` | 客户端提前断开（非标准状态码） |
| 502 | `model_start_failed` | `server_error` | resident 启动失败 |
| 502 | `proxy_error` | `server_error` | 无法访问 child serve 或实时端点 |
| 504 | `request_timeout` | `server_error` | 不占槽请求超过 `non_gated_timeout_seconds` |
| 503 | `model_preparing` | `server_busy` | 正在 preload；带 `Retry-After` 和 `X-Flashcli-Preload-Job` |
| 503 | `model_starting` | `server_busy` | resident 正在启动；`Retry-After` 按预计就绪剩余时间返回，不超过剩余启动预算（`1..300` 秒） |
| 503 | `no_placement` | `server_error` | 没有可用设备/运行时或资源耗尽；可能带 `Retry-After: 5` |
| 503 | `catalog_unavailable` | `server_error` | FlashHub 目录不可用 |
| 413 | `request_too_large` | `invalid_request_error` | JSON/multipart 超过限制 |
| 405 | `method_not_allowed` | `invalid_request_error` | 标准路径方法不匹配；带 `Allow` |
| 404 | `not_found` | `invalid_request_error` | 保留路径不存在 |
| 501 | `custom_websocket_unsupported` | `invalid_request_error` | 自定义 WebSocket 路由 |
| 501 | `capability_not_implemented` | — | 声明了 host 未实现的 capability |

### 5.4 placement 与资源

- placement 只由 host 决定；bundle 只声明 `min_vram_mib`、可选 `gpu_count`、可选 `min_ram_mib`，不选择设备。
- 有兼容 GPU runtime 时优先 GPU；显存暂时不足时**不会**回退 CPU，而是驱逐空闲 resident、排队或返回 `503`。
- 只有不存在兼容 GPU runtime 时，CPU 才作为候选。
- 空闲 LRU 驱逐只停止 resident，不删除磁盘资产。
- 详细规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)。

---

## 6. 多模态类别接口

ASR、TTS、音频分离、视频擦除、OCR 由具体 bundle 实现。flashserver 的职责是：

- 解析模型、管理生命周期、持有租约；
- 对标准路由做 capability 门控；
- 对自定义路由原样转发。

以下接口形状来自各分类标准；实际可用字段以对应 bundle 的 `register_routes` / `/info` / `/spec` 声明为准。

---

### 6.1 ASR 语音识别

ASR bundle 通常声明 `openai.audio.transcriptions`（支持翻译时声明 `openai.audio.translations`），并通过 `register_routes` **覆盖** `/v1/audio/transcriptions`，同时提供 `/v1/audio/spec`。

| 方法 | 路径 | 说明 | 网关模型选择 |
|---|---|---|---|
| `POST` | `/v1/audio/transcriptions` | 语音识别，`multipart/form-data` | 表单字段 `model` |
| `GET` | `/v1/audio/spec` | 规范版本与模型能力声明 | `?model=<model>` |

> host 默认的 `ServeEngine.transcribe` 路由只提供标准 OpenAI 子集；更丰富的 ASR 契约由 bundle 覆盖实现。

#### 请求字段

`Content-Type: multipart/form-data`。数组参数使用**带方括号的重复字段**：`languages[]`、`keywords[]`、`timestamp_granularities[]`、`known_speaker_names[]`、`known_speaker_references[]`、`include[]`。

| 字段 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `file` | 是 | — | 音频文件；解码由模型侧负责 |
| `model` | 是 | — | 直接部署时匹配模型 id；经 flashserver 代理时视为不透明值，不校验 |
| `language` | 否 | `auto` | 单一语言提示，ISO-639-1 |
| `languages[]` | 否 | `[]` | 可能出现的语言集合，ISO-639-1 |
| `prompt` | 否 | `""` | 术语/上下文提示，不是指令 |
| `response_format` | 否 | `json` | `json` / `text` / `srt` / `verbose_json` / `vtt` / `diarized_json` |
| `temperature` | 否 | `0` | 非零且模型确定性解码时按声明降级 |
| `timestamp_granularities[]` | 否 | `["segment"]` | `word` / `segment`；仅对 `response_format=verbose_json` 生效（其他格式忽略） |
| `stream` | 否 | `false` | 本规范未定义流式；不支持时 422 |
| `include[]` | 否 | `[]` | 目前仅 `logprobs` |
| `keywords[]` | 否 | `[]` | 热词/术语提示 |
| `known_speaker_names[]` | 否 | `[]` | 已注册说话人名称 |
| `known_speaker_references[]` | 否 | `[]` | 与名称按索引配对的参考音频 data URL，2–10 秒 |
| `chunking_strategy` | 否 | `auto` | `auto` / `vad` / `fixed` / `none` |
| `strict` | 否 | `false` | 将可降级参数升级为 422 |
| `x_*` | 否 | — | bundle 声明的扩展参数，必须在 `/v1/audio/spec` 的 `extensions` 中声明 |

#### `GET /v1/audio/spec` 响应

```json
{
  "spec_version": "2026-12-03",
  "models": [
    {
      "id": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
      "object": "model",
      "description": "…",
      "parameters": {
        "file": {"support": "native"},
        "model": {"support": "native"},
        "language": {"support": "native", "values": ["*"]},
        "languages": {"support": "unsupported", "on_unsupported": "degrade", "max_items": 4},
        "prompt": {"support": "native"},
        "response_format": {
          "support": "native",
          "values": ["json", "text", "srt", "verbose_json", "vtt", "diarized_json"],
          "on_unsupported": "reject"
        },
        "temperature": {"support": "unsupported", "on_unsupported": "degrade", "values": {"min": 0, "max": 1}},
        "timestamp_granularities": {"support": "native", "values": ["segment"], "max_items": 1, "on_unsupported": "reject"},
        "stream": {"support": "unsupported", "on_unsupported": "reject"},
        "include": {"support": "unsupported", "on_unsupported": "degrade", "values": ["logprobs"], "max_items": 1},
        "keywords": {"support": "emulated", "max_items": 50},
        "known_speaker_names": {"support": "unsupported", "on_unsupported": "reject", "min_items": 1, "max_items": 4},
        "known_speaker_references": {"support": "unsupported", "on_unsupported": "reject", "min_items": 1, "max_items": 4},
        "chunking_strategy": {"support": "emulated", "values": ["auto", "none"], "on_unsupported": "reject"}
      },
      "limits": {
        "formats": ["wav", "mp3", "m4a", "flac", "ogg", "webm"],
        "max_audio_seconds": 3600,
        "max_timestamped_audio_seconds": 300
      },
      "extensions": {}
    }
  ]
}
```

`parameters[*].support`：`native` / `emulated` / `unsupported`；`on_unsupported`：`reject` / `degrade`。

#### 响应格式

| `response_format` | 响应类型 | Content-Type |
|---|---|---|
| `json` | `Transcription` | `application/json` |
| `verbose_json` | `TranscriptionVerbose` | `application/json` |
| `diarized_json` | `TranscriptionDiarized` | `application/json` |
| `text` | 纯文本 | `text/plain; charset=utf-8` |
| `srt` | SubRip | `text/plain; charset=utf-8` |
| `vtt` | WebVTT | `text/plain; charset=utf-8` |

**`json`：**

```json
{
  "text": "够了，这已经是你第四次了……",
  "languages": [{"code": "zh"}],
  "logprobs": null,
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {}
  }
}
```

**`verbose_json`：**

```json
{
  "duration": 193.813,
  "language": null,
  "text": "够了，这已经是你第四次了……",
  "segments": [
    {
      "id": 0,
      "seek": null,
      "start": 14.11,
      "end": 17.94,
      "text": "够了，这已经是你第四次了，别忘了你的身份",
      "tokens": null,
      "temperature": null,
      "avg_logprob": null,
      "compression_ratio": null,
      "no_speech_prob": null
    }
  ],
  "words": null,
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {"segments_source": "segments", "segmentation": "native"}
  }
}
```

**`diarized_json`：**

```json
{
  "duration": 193.813,
  "segments": [
    {
      "id": "0",
      "start": 14.11,
      "end": 17.94,
      "speaker": "A",
      "text": "够了，这已经是你第四次了，别忘了你的身份",
      "type": "transcript.text.segment"
    }
  ],
  "task": "transcribe",
  "text": "够了，这已经是你第四次了……",
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {"speaker_labels": {"A": "S01", "B": "S02"}}
  }
}
```

#### `null` 与 `[]` 语义

| 值 | 含义 |
|---|---|
| `languages: null` | 模型无语言检测能力 / 未上报 |
| `languages: []` | 有检测能力但未能可靠检测 |
| `language: null` | 未检测 / 模型不上报 |
| `segments: null`（verbose） | 模型无 segment 级时间戳能力 |
| `segments: []`（verbose） | 有分段能力，但音频中无语音 |
| `segments: []`（diarized） | 有说话人能力，但音频中无语音 |
| `words: null` | 未请求或模型无能力 |
| `words: []` | 已请求且有该能力，但无对齐结果 |
| `logprobs: null` | 未请求或模型不支持 |

#### 校验与 `strict`

1. `limits` 硬限制：违反立即拒绝（`413`/`400`/`415`），不受 `strict` 影响。
2. 结构违规：数值范围、`min_items`/`max_items`、`known_speaker_*` 长度不一致、数组格式非法 → `400 invalid_request_error`。
3. 能力/枚举：`support:"unsupported"` 或值不在枚举 → 按 `on_unsupported`：`reject` → `422 unsupported_parameter`；`degrade` → 继续处理并写入 `x_gateway.degraded`。
4. `strict=true`：把本应 `degrade` 的项升级为 `422`；`reject` 和硬限制不变。

输出通道类参数（`timestamp_granularities`、`response_format`、`chunking_strategy`、`stream`、`known_speaker_*`）**只能声明 `reject`**，不能静默降级。

#### 错误码

| HTTP | `code` | 场景 |
|---|---|---|
| 400 | `invalid_request_error` | 空文件、范围/数量越界、数组格式非法、`known_speaker_*` 长度不一致、音频格式不支持、multipart 解析失败 |
| 404 | `model_not_found` | `model` 不在服务列表 |
| 413 | `audio_too_long` | 超过 `max_audio_seconds` 或 `max_timestamped_audio_seconds` |
| 422 | `unsupported_parameter` | 枚举不支持且 `on_unsupported=reject`；`support=unsupported` 且 `reject`；`strict=true` 升级；请求流式 |
| 500 | `inference_failed` | 模型异常；不返回堆栈 |
| 503 | `model_overloaded` | 队列满（保留） |

#### 示例

```bash
curl http://127.0.0.1:8790/v1/audio/transcriptions \
  -F model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B \
  -F file=@meeting.wav \
  -F response_format=diarized_json \
  -F 'timestamp_granularities[]=segment'
```

```bash
curl 'http://127.0.0.1:8790/v1/audio/spec?model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B'
```

---

### 6.2 TTS 语音合成

TTS bundle 声明 `openai.audio.speech`，由 host 提供标准路由 `/v1/audio/speech`。

| 方法 | 路径 | 说明 | 网关模型选择 |
|---|---|---|---|
| `POST` | `/v1/audio/speech` | 语音合成，JSON | body `model` |

#### 请求字段

| 字段 | 必填 | 说明 |
|---|---|---|
| `input` | 是 | 待合成文本 |
| `model` | 是 | 模型标识 |
| `voice` | 否 | 音色（默认 `alloy`）；单模型 bundle 通常忽略 |
| `response_format` | 否 | `mp3`（默认）/ `opus` / `aac` / `flac` / `wav` / `pcm` |
| `speed` | 否 | 0.25–4.0（默认 `1.0`），保持音高的时间伸缩 |
| `instructions` | 否 | 风格指令；无风格能力时忽略 |

#### 克隆类 TTS 扩展字段

当前参考实现（如 OmniVoice/Chatterbox/CosyVoice/Qwen3-TTS 克隆模式）在 `extras` 中读取以下字段：

| 扩展字段 | 必填 | 契约 |
|---|---|---|
| `reference_audio` | 是 | 参考音频的**绝对路径**；必须存在、可读、可解码、≤ 10 MiB，且 ≤ 60 秒 |
| `reference_text` | 是 | 参考音频转写文本；非空、≤ 2000 字符 |
| `language` | 是 | 语言提示，如 `zh` / `en` / `auto`；非空 |

这些字段由 bundle 校验；缺失/非法返回 `400`，参考音频超过 10 MiB 返回 `413`。非克隆模型可能不使用这些字段，应以 bundle README 为准。

#### 响应

- 成功：`200`，音频字节，`Content-Type` 由 `response_format` 决定。
- 输出为 24 kHz 单声道；`pcm` 是 headerless s16le。

#### 错误

宿主统一渲染 OpenAI 错误信封 `{"error": {message, type, param, code}}`；bundle 只抛出 `400`/`413`。

| 情况 | HTTP | `code` / `param` |
|---|---|---|
| 扩展字段缺失 | 400 | `missing_required_parameter`；`param` 为首个缺失项，message 列出全部 |
| `input` / `speed` / `language` / `reference_audio` 非法 | 400 | `invalid_value`，带对应 `param` |
| `input` / `reference_text` 超长 | 400 | `string_above_max_length` |
| `response_format` 不在六值枚举内 | 400 | `invalid_value`，`param: response_format` |
| `response_format` 合法但本机不可编码 | 400 | `unsupported_value`，`param: response_format` |
| `instructions` 非空 / `stream_format: "sse"` | 400 | `unsupported_parameter` / `unsupported_value` |
| 参考音频超过 10 MiB | 413 | `request_too_large` |
| 模型/GPU 失败 | 500 | `server_error`，固定文案 |
| 请求体无法解析 | 400 | `code: null`、`param: null`（宿主产生；TTS 引擎永不返回 `422`） |
| bundle 之前的模型解析失败 | 422 | `model_not_resolvable`（宿主产生；见 §8.1） |

`429 rate_limit_error` 是宿主的推理槽位门控；`401`、`404 model_not_found` 和 `500` 信封同样由宿主产生。

#### 示例

```bash
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "k2-fsa/OmniVoice",
    "input": "你好，欢迎使用 FlashRT。",
    "reference_audio": "/data/ref.wav",
    "reference_text": "你好",
    "language": "zh",
    "response_format": "wav",
    "speed": 1.0
  }' --output speech.wav

# 另一个已发布的 TTS 模型（标准 voice 字段）
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "netease-youdao/Confucius4-TTS",
    "input": "你好，世界",
    "voice": "alloy",
    "response_format": "wav"
  }' --output speech-2.wav
```

---

### 6.3 音频分离

音频分离 bundle 通过 `register_routes` 暴露 **bundle 自定义路由**。任何从输入音频中分离出一部分声音的模型（对话人声/环境声、音乐人声/伴奏等，无论音频是音乐还是其他）都属于音频分离，统一使用默认的 `voice` / `ambience` 两条分轨；完整契约见 [bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md)。

| 方法 | 路径 | 说明 | 网关模型选择 |
|---|---|---|---|
| `POST` | `/v1/audio/separations` | 把音频分离为人声与其余声音 | `?model=<model>` |

- 直接 `flashcli serve` 部署时，服务即为模型，请求体**没有** `model` 字段。
- 经 flashserver 网关时，必须用 query 选择模型：`POST /v1/audio/separations?model=<model>`；网关解析 resident、剥离 query 后原样转发路径与 body。
- 响应**没有** `model` 字段。

#### 请求

`Content-Type: multipart/form-data` 或 `application/json`。

| 参数 | 类型 | 必填 | 默认 | 说明 |
|---|---|---|---|---|
| `stems` | array[string] | 否 | `["voice","ambience"]` | 要生成的 stem 类型 |
| `prompt` | string | 否 | `""` | 文本提示；不支持提示的模型忽略，不报错 |
| `output_format` | string | 否 | `wav` | `wav` 或 `mp3` |
| `output_directory` | string | 是 | — | 服务器本地输出目录；stem 直接写入该目录 |

输入源（**三者恰好一个**）：

| 参数 | 编码 | 说明 |
|---|---|---|
| `file` | multipart | 上传音频文件 |
| `audio_url` | JSON | 服务端下载的音频 URL |
| `audio_path` | JSON | 服务器本地音频路径 |

规则：

- 零个或多个输入源 → `400 invalid_input`，`param` 指向冲突字段。
- `audio_path` 在模型进程所在机器解析；文件缺失/不可读 → `404 file_not_found`。
- `audio_url` 只允许 `http`/`https`，默认阻止 loopback/私网/link-local，限制端口与重定向。
- 输入支持 WAV/MP3；视频输入不支持。
- `output_directory` 不存在时可创建（含父目录）；**不得**在其下创建任何子目录。stem 路径为 `<output_directory>/<stem>.<ext>`。

#### 响应

```json
{
  "id": "sep_123456",
  "object": "audio.separation",
  "status": "completed",
  "input": {
    "filename": "input.wav",
    "format": "wav",
    "duration": 120.5
  },
  "output": {
    "format": "wav",
    "directory": "/data/output/",
    "stems": [
      {"type": "voice", "format": "wav", "path": "/data/output/voice.wav"},
      {"type": "ambience", "format": "wav", "path": "/data/output/ambience.wav"}
    ]
  }
}
```

字段：

| 字段 | 说明 |
|---|---|
| `id` | 本次请求标识；不是异步 job id |
| `object` | 固定 `audio.separation` |
| `status` | 成功同步完成为 `completed` |
| `input.filename/format/duration` | 输入信息 |
| `output.format/directory` | 输出格式与目录 |
| `output.stems[].type/format/path` | 实际生成的 stem |

语义：

- `voice`：人声；包括对话、旁白等语音，以及音乐中的演唱、主唱、和声等歌唱人声（模型按其能力输出对应人声类型）。
- `ambience`：其余所有声音（伴奏、背景音乐、乐器、环境声等）。
- 两个 stem 来自同一输入，必须时间对齐。
- 只为**请求且成功生成**的 stem 返回路径。
- 返回路径是服务器本地路径；跨机器读取需要共享挂载。

#### 错误

| HTTP | `code` | `param` | 场景 |
|---|---|---|---|
| 400 | `invalid_input` | 冲突的源字段 | 零个或多个输入源 |
| 400 | `unsupported_audio_format` | `file`/`audio_url`/`audio_path` | 非 WAV/MP3 或无法解码 |
| 400 | `unsupported_stem` | `stems` | stem 不是 `voice`/`ambience` |
| 400 | `unsupported_separation_capability` | — | 模型无法分离人声与其余声音 |
| 404 | `file_not_found` | `audio_path` | 本地输入不存在或不可读 |
| 500 | `separation_failed` | — | 推理或编码失败 |

#### 示例

```bash
# multipart 上传
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -F 'file=@input.wav' \
  -F 'stems=["voice","ambience"]' \
  -F 'output_format=wav' \
  -F 'output_directory=/data/output/'

# JSON + 服务器本地路径
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -H 'Content-Type: application/json' \
  -d '{
    "audio_path": "/data/input/input.wav",
    "output_format": "mp3",
    "output_directory": "/data/output/"
  }'
```

---

### 6.4 视频擦除

视频擦除 bundle（参考实现 MiniMax-Remover）通过 `register_routes` 暴露原生 `/v1/video/erase*` 路由，并**覆盖** `/v1/chat/completions`、`/v1/responses` 以增加 `erase` 扩展和进度 SSE。bundle 需声明 `openai.chat` 和 `openai.responses`，使网关路由被覆盖的路径；只有同时实现标准视频路由时才声明 `openai.videos`。

#### 端点

| 方法 | 路径 | 说明 | 网关模型选择 |
|---|---|---|---|
| `POST` | `/v1/video/erase` | `async=false` 同步执行；`async=true` 返回 `202` + job | body `model` 或 `?model=` |
| `GET` | `/v1/video/erase/jobs` | 最近任务列表（`?limit=N`，默认 50） | `?model=` |
| `GET` | `/v1/video/erase/jobs/{job_id}` | 任务状态；完成时包含完整结果 | `?model=` |
| `GET` | `/v1/video/erase/jobs/{job_id}/result` | 结果别名；失败时返回原始错误状态 | `?model=` |
| `DELETE` | `/v1/video/erase/jobs/{job_id}` | 已完成：删除记录和输出；运行中：请求取消 | `?model=` |
| `GET` | `/v1/video/erase/files/{job_id}/{path}` | 下载 frames / ZIP / MP4 / result.json | `?model=` |
| `GET` | `/v1/video/erase/info` | 能力、限制、默认值、运行状态 | `?model=` |
| `POST` | `/v1/chat/completions` | `erase` 扩展 + 进度 SSE | body `model` |
| `POST` | `/v1/responses` | `erase` 扩展 + 进度 SSE | body `model` |

> 经网关访问 `/v1/video/erase/files/...` 等 GET 路径时，也要带 `?model=`；返回的 URL 是相对路径，客户端访问网关时需补选择器。

#### 媒体输入形式

`video`、`frames`、`mask`、`masks`、`frames_archive` 接受相同来源：

| 形式 | 示例 |
|---|---|
| data URL | `data:video/mp4;base64,...`、`data:image/png;base64,...`、`data:application/zip;base64,...` |
| 裸 base64 | PNG/JPEG/MP4/ZIP 字节的 base64 |
| HTTP(S) | `https://example.com/clip.mp4`（默认拒绝私网/loopback） |
| 本地路径 | `/data/clips/tennis/`、相对路径、`~/...` |
| `file://` | `file:///data/clips/mask.png` |

对象形式：

```json
{"url": "https://..."}
{"path": "/data/..."}
{"base64": "..."}
{"data_url": "data:video/mp4;base64,..."}
```

视频源：

- `video`：一个视频容器（MP4/MOV/WebM/MKV/AVI/MPEG/TS）。
- `frames`：帧列表，或单个 ZIP/视频/图片。ZIP 内图片按文件名数字排序。
- `frames_archive` / `archive`：显式 ZIP 帧包。
- `video` 与 `frames`/`frames_archive` 互斥。

Mask：

| 字段 | 语义 |
|---|---|
| `mask` | 图片 = 静态 mask；视频/ZIP = 逐帧 mask |
| `mask_video` | 显式逐帧 mask |
| `masks` | 图片/视频/ZIP 列表；长度 1 视为静态；不足的帧视为全黑（不擦除） |

- Mask 为 8-bit 灰度；`> mask_threshold`（默认 127）为擦除区域。
- 尺寸不一致时用最近邻缩放到帧尺寸。
- 所有 mask 为空时不执行推理，直接输出源帧。

#### 请求

```json
{
  "model": "zibojia/minimax-remover",
  "video": "data:video/mp4;base64,...",
  "mask": "data:image/png;base64,...",
  "options": {
    "num_inference_steps": 12,
    "iterations": 6,
    "seed": 42,
    "max_frames": 0,
    "width": 0,
    "height": 0,
    "mask_threshold": 127
  },
  "output": {"format": "frames", "fps": 0, "crf": 18},
  "async": false,
  "prompt": null
}
```

帧序列形式：

```json
{
  "frames": ["data:image/png;base64,...", "..."],
  "masks": ["data:image/png;base64,...", "..."],
  "output": {"format": "zip"}
}
```

multipart 字段：`video`、`mask`、`mask_video`、`frames`（可重复）、`masks`（可重复）、`frames_archive`、`options`（JSON 字符串）、`output`（JSON 字符串）、`async`、`model`、`prompt`。

#### 同步响应（200）

```json
{
  "object": "video.erase.result",
  "version": 1,
  "job_id": "erase-0123456789abcdef",
  "status": "completed",
  "model": "zibojia/minimax-remover",
  "engine": "flashrt-minimax-remover",
  "route": "fp8-nvfp4-graph",
  "precision": "fp8+nvfp4",
  "device": "NVIDIA GeForce RTX 5060 Ti",
  "input": {"kind": "video", "width": 432, "height": 240, "frames": 70, "fps": 24.0, "bytes": 1234567},
  "mask": {"mode": "image", "static": true, "frames": 70, "has_region": true, "region_fraction": 1.0, "threshold": 127},
  "options": {"num_inference_steps": 12, "iterations": 6, "seed": 42, "max_frames": 0, "width": 0, "height": 0, "mask_threshold": 127},
  "output": {
    "format": "frames",
    "fps": 24.0,
    "frame_count": 70,
    "width": 432,
    "height": 240,
    "frames": [{"index": 0, "filename": "000000.png", "url": "/v1/video/erase/files/<job>/frames/000000.png"}],
    "zip_url": null,
    "mp4_url": null
  },
  "timing": {"queue_ms": 0.2, "media_ms": 380.1, "inference_ms": 3120.4, "encode_ms": 240.8, "e2e_ms": 3741.5},
  "memory": {"peak_allocated_gib": 2.78, "peak_reserved_gib": 3.10},
  "prompt": null
}
```

#### 异步响应（202）

```json
{
  "object": "video.erase.job",
  "id": "erase-0123456789abcdef",
  "job_id": "erase-0123456789abcdef",
  "status": "queued",
  "created_at": 1795079000,
  "queue_s": null,
  "cancel_requested": false
}
```

之后轮询 `GET /v1/video/erase/jobs/{job_id}`。

任务状态：`queued` → `running` → `completed` | `failed` | `cancelled`。

- 取消：排队任务立即取消；**运行中的 CUDA Graph 无法中途打断**，会运行到完成并保留结果，响应标记 `cancel_requested=true`。
- 同步请求超过 `request_timeout_sec`（默认 900 秒）返回 `504`；任务继续在后台运行。
- 已完成任务输出保留 `output_retention_sec`（默认 3600 秒），最多保留 `max_jobs`（默认 64）条。

#### 输出格式

| `output.format` | 产物 | 响应字段 |
|---|---|---|
| `frames`（默认） | `<job>/frames/%06d.png` | `output.frames[].url` |
| `zip` | `<job>/output.zip` | `output.zip_url` |
| `mp4` | `<job>/output.mp4`（H.264） | `output.mp4_url` |
| `base64` | 不落盘；PNG 帧内联 | `output.frames[].content_base64` |
| `none` | 仅元数据 | — |

- `output.fps`：MP4 帧率；0 = 输入视频 fps，帧序列默认 24。
- `output.crf`：x264 CRF（0–51，默认 18）。
- `base64` 总大小受 `max_inline_bytes`（默认 32 MiB）限制，超出返回 `413`。

#### OpenAI Chat Completions 扩展

`POST /v1/chat/completions` 在标准 vision message 上扩展：

- **video part**：`{"type": "video_url", "video_url": {"url": "<media source>"}}`（别名 `video`、`input_video`）。
- **mask part**：`{"type": "mask_image" | "mask_url" | "video_mask", ...}`。
- **`image_url` part**：当同一请求已有视频源时作为 mask；1 张 = 静态 mask，多张 = 按顺序逐帧 mask。
- 文本 part 作为 `prompt` 接受，但不参与计算。
- `tools` / `functions` / `n>1` 返回 `400`。

`erase` 扩展对象：

```json
{
  "erase": {
    "mask": "<media source>",
    "mask_video": "<media source>",
    "masks": ["<media source>", "..."],
    "frames": "<ZIP or frame-list source>",
    "options": {"num_inference_steps": 12, "iterations": 6, "seed": 42, "max_frames": 0, "width": 0, "height": 0, "mask_threshold": 127},
    "output": {"format": "frames", "fps": 0, "crf": 18},
    "content_format": "text",
    "async": false
  }
}
```

`extra_body.erase`（OpenAI Python SDK 风格）也接受。

响应在标准 `chat.completion` 上增加顶层 `erase`：

```json
{
  "id": "chatcmpl-...",
  "object": "chat.completion",
  "model": "zibojia/minimax-remover",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "Erased the masked region from 70 frame(s) ..."},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
  "erase": {"object": "video.erase.result", "...": "same as sync result"}
}
```

- `content` 默认是摘要文本；`erase.content_format=json` 或 `response_format={"type":"json_object"}` 时是 `erase` 对象的 JSON 字符串。
- 结构化结果始终在顶层 `erase`。
- `async=true` 时返回普通 `chat.completion`，`erase` 是任务快照（`object: video.erase.job`）。

#### OpenAI Responses 扩展

`POST /v1/responses`：

- `input` 是字符串或 item 列表。
- `input_text` / `message.content` 中的文本作为 prompt。
- `input_video` / `video_url` item（或 message content parts）是视频源。
- `input_image` / `image_url` / `input_mask` item 是 mask。
- `erase` 扩展对象与 Chat Completions 相同。
- `previous_response_id`、`tools` 返回 `400`（无状态、无工具）。

响应是标准 `response` 对象，增加顶层 `erase`；`output_text` 与 Chat Completions 的 `content` 相同。

#### SSE 进度

`stream: true` 时：

- Chat Completions：`chat.completion.chunk` 序列；每个进度 chunk 携带 `erase: {object:"video.erase.progress", phase, ...}`；最后 chunk 携带 `finish_reason:"stop"`、`usage`（如 `stream_options.include_usage`）和完整 `erase` 结果，随后 `data: [DONE]`。
- Responses：`response.created` / `response.in_progress` / `response.erase.progress` / `response.output_text.*` / `response.completed`。

阶段：

| `phase` | 含义 |
|---|---|
| `queued` | 已入队 |
| `running` | worker 开始执行 |
| `media` | 解码视频/帧、加载 mask |
| `inference` | 校准 / graph capture / CUDA Graph replay |
| `inference_done` | 推理完成（含 timing/memory） |
| `encode` | 打包输出 |
| `completed` / `failed` / `cancelled` | 终态 |

#### 错误码

| HTTP | `code` | 说明 |
|---|---|---|
| 400 | `video_required` | 缺少视频/帧源 |
| 400 | `mask_required` | 缺少 mask |
| 400 | `unsupported_parameter` | `tools` / `n>1` / 未知 option |
| 400 | `invalid_video` / `invalid_image` / `invalid_archive` | 解码失败 |
| 400 | `invalid_media_url` / `private_media_url` | URL 非法 / SSRF 阻止 |
| 400 | `local_media_paths_disabled` / `local_media_outside_root` | 本地路径策略 |
| 401 | `invalid_api_key` | 鉴权失败 |
| 404 | `job_not_found` / `file_not_found` | 任务/文件不存在 |
| 413 | `media_too_large` / `frames_limit_exceeded` / `pixels_limit_exceeded` / `inline_limit_exceeded` | 超限 |
| 503 | `server_busy` / `not_ready` | 队列满 / 未加载 |
| 504 | `request_timeout` | 同步等待超时（任务继续） |
| 500 | `internal_error` | 推理失败（含 CUDA OOM） |

#### 示例

```bash
curl 'http://127.0.0.1:8790/v1/video/erase?model=zibojia/minimax-remover' \
  -H 'Content-Type: application/json' \
  -d '{
    "video": "data:video/mp4;base64,...",
    "mask": "data:image/png;base64,...",
    "output": {"format": "mp4"}
  }'
```

---

### 6.5 OCR 文字识别

OCR bundle 通过 `register_routes` 暴露原生 `/v1/ocr*` 路由，并**覆盖** `/v1/chat/completions`、`/v1/responses` 以增加 `ocr` 扩展。bundle 需声明 `openai.chat` 和 `openai.responses`，使网关路由被覆盖的路径；`/v1/ocr*` 是自定义路径，不需要单独的 OCR capability。

#### 端点

| 方法 | 路径 | 说明 | 网关模型选择 |
|---|---|---|---|
| `POST` | `/v1/ocr` | 单图/多图结构化识别 | body `model` 或 `?model=` |
| `POST` | `/v1/ocr/batch` | JSON 批量多输出 | body `model` 或 `?model=` |
| `GET` | `/v1/ocr/info` | 能力、限制、运行状态 | `?model=` |
| `POST` | `/v1/chat/completions` | 图像 part + `ocr` 扩展 | body `model` |
| `POST` | `/v1/responses` | `input_image` + `ocr` 扩展 | body `model` |

#### `ocr` 扩展对象

所有 OpenAI 响应在标准字段之上增加顶层 `ocr`：

```json
{
  "object": "ocr.result",
  "version": 1,
  "engine": "<engine-id>",
  "model": "<model-id>",
  "device": "cuda",
  "precision": "fp16",
  "image_count": 1,
  "line_count": 2,
  "text": "First line\nSecond line",
  "e2e_ms": 15.23,
  "images": [
    {
      "index": 0,
      "width": 896,
      "height": 528,
      "text": "First line\nSecond line",
      "line_count": 2,
      "lines": [
        {"text": "First line", "score": 0.9987, "polygon": [[12, 30], [220, 30], [220, 62], [12, 62]]},
        {"text": "Second line", "score": 0.9971, "polygon": [[12, 70], [300, 70], [300, 102], [12, 102]]}
      ],
      "det_scores": [0.987, 0.981],
      "e2e_ms": 15.23,
      "image_bytes": 123456
    }
  ]
}
```

请求级 OCR 选项：

| 选项 | 类型/默认 | 说明 |
|---|---|---|
| `format` | `text` | `text`：content 是纯文本；`json`：content 是 `ocr` 对象的 JSON 字符串 |
| `line_separator` | string / `\n` | 行分隔符；非空、≤ 8 字符 |
| `include_polygons` | boolean / `true` | 是否返回 `lines[].polygon` |
| `include_scores` | boolean / `true` | 是否返回识别 `score` |
| `include_det_scores` | boolean / `true` | 是否返回 `det_scores` |

未知 `ocr` 键返回 `400`。

#### Chat Completions 扩展

- 图像 part：`image_url` 和 `input_image`；`image_url` 可以是 `{"url": "..."}` 或裸字符串。
- 一条 message 可包含多张图；多条 message 的图像按出现顺序合并。
- 至少一张图；否则 `400 image_required`。
- `stream: true` 支持；`text` 格式逐行流式，`json` 格式一次性发送。
- 最后一个流式 chunk 携带 `finish_reason:"stop"`、`usage` 和完整 `ocr`。
- `response_format: {"type":"json_object"}` 等价于 `ocr.format=json`。
- `max_tokens` / `temperature` / `top_p` / `stop` 无效果（OCR 不生成 token）；`n>1`、`tools`/`functions`、未知 part 类型返回 `400`。

#### Responses 扩展

- `input` 是字符串或 item 列表；item 支持 `message` / `input_text` / `input_image`；content part 接受 `text` / `image_url` 别名。
- 至少一个 `input_image`；否则 `400`。
- 不支持 `previous_response_id`、`tools`、`function_call` / `function_call_output` / `reasoning` item。
- 非流式返回 `object:"response"`、`output[]`、`output_text`、`usage`、`ocr`。
- 流式事件：`response.created`、`response.in_progress`、`response.output_item.added`、`response.content_part.added`、`response.output_text.delta`、`response.output_text.done`、`response.content_part.done`、`response.output_item.done`、`response.completed`（携带 `usage` 和 `ocr`）。
- `usage` 必须包含 `input_tokens_details.cached_tokens` / `cache_write_tokens` 和 `output_tokens_details.reasoning_tokens`，否则官方 OpenAI SDK 可能解析失败。

#### `POST /v1/ocr`

```json
{
  "model": "<model-id>",
  "images": [
    "https://example.com/page.jpg",
    "/data/pages/page-1.png",
    "file:///data/pages/page-2.png",
    {"path": "/data/pages/page-3.png"},
    "data:image/png;base64,..."
  ],
  "line_separator": "\n",
  "include_polygons": true,
  "include_scores": true,
  "include_det_scores": true
}
```

- `image` 与 `images` 可同时出现；`images` 在前，`image` 在后。
- `images[]` 元素可以是字符串或对象（`url` / `path` / `file` / `file_url` / `data_url` / `base64` / `image_url` / `data`）。
- 响应是 `ocr.result`，额外包含 `created`。
- 不支持流式。

#### `POST /v1/ocr/batch`

```json
{
  "continue_on_error": true,
  "requests": [
    {"id": "page-1", "image": "/data/pages/1.png", "format": "json"},
    {"id": "page-2", "images": ["https://example.com/2.jpg", "/data/pages/2b.png"], "format": "text", "include_polygons": false}
  ]
}
```

- `requests` 也可写作 `inputs` / `items`。
- 每个 item 支持 `image` / `images`、`format`（text/json）、`ocr` 选项对象；顶层 `format` / `line_separator` / `include_*` 提供默认值。
- 响应 HTTP 200，`object:"ocr.batch"`，`results[]` 与输入顺序一一对应：

```json
{
  "object": "ocr.batch",
  "batch_size": 2,
  "succeeded": 2,
  "failed": 0,
  "skipped": 0,
  "e2e_ms": 40.1,
  "results": [
    {"index": 0, "id": "page-1", "status": "ok", "format": "json", "content": "{...}", "ocr": {}, "e2e_ms": 18.2},
    {"index": 1, "id": "page-2", "status": "ok", "format": "text", "content": "First line\nSecond line", "ocr": {}, "e2e_ms": 21.9}
  ]
}
```

- `continue_on_error=true`（默认）：单项失败不影响后续；失败项 `status:"error"` + `error`。
- `continue_on_error=false`：首次失败后剩余项 `status:"skipped"`。
- 重复 `id` 视为该项错误。
- 整个 batch 占一个 GPU 槽位，item 串行执行。

#### `GET /v1/ocr/info`

返回能力、限制、默认值、运行时状态。经网关时使用 `?model=<model>`。

#### 图像输入形式

1. Data URL：`data:image/png;base64,...`
2. 裸 base64（标准或 URL-safe）
3. `http://` / `https://` URL
4. 本地路径：绝对路径、`./` / `../` / `~/`、带图像扩展名的相对路径
5. `file://` URL（空 host 或 `localhost`）

规则：

- `max_image_bytes` 限制解码后字节数。
- URL 默认端口 80/443，阻止私网/loopback，每次重定向重新校验，最多 4 跳，超时 `image_url_timeout_sec`。
- 本地路径由 `allow_local_image_paths`（默认 true）控制；`local_image_root` 非空时 `resolve()` 后必须位于该目录内。
- 本地文件缺失 → `400 image_not_found`；非图像内容 → `400 unsupported_image_type`。
- JPEG / PNG / WebP / BMP / TIFF / GIF 支持；解码失败返回 `400`。

#### 错误码

| HTTP | `code` | 场景 |
|---|---|---|
| 400 | `image_required` | 无图像 |
| 400 | `invalid_image` | base64/data URL 非法或不可解码 |
| 400 | `invalid_image_source` | `file:` URL / 路径形式非法 |
| 400 | `local_image_paths_disabled` | 本地路径被禁用 |
| 400 | `local_image_outside_root` | 本地路径不在 `local_image_root` 内 |
| 400 | `image_not_found` | 本地文件缺失/不可读/非普通文件 |
| 400 | `invalid_image_url` | 非 http(s)、含凭据、端口不允许、无法解析 |
| 400 | `private_image_url` | 指向私网/loopback 且未允许 |
| 400 | `unsupported_image_type` | 非图像内容 |
| 400 | `image_fetch_failed` | 下载失败/超时 |
| 400 | `null` | body 不是 JSON 对象（`param` 同样为 `null`） |
| 400 | `unsupported_parameter` | `n`、`tools`、`response_format`、未知 part 等 |
| 400 | `too_many_images` | 超过 `max_images` |
| 400 | `batch_too_large` | 超过 `max_batch` |
| 400 | `duplicate_id` | batch item id 重复 |
| 401 | `invalid_api_key` | API key 缺失或不匹配 |
| 413 | `image_too_large` | 超过 `max_image_bytes` |
| 503 | `server_busy` | 队列满或等待超时 |
| 503 | `not_ready` | 模型未加载完成 |
| 500 | `internal_error` | 推理/内部异常 |

batch 单项错误不改变 HTTP 状态码（仍为 200）。

#### 示例

```bash
# Chat Completions + ocr 扩展
curl 'http://127.0.0.1:8790/v1/chat/completions' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "baidu/PP-OCRv6",
    "messages": [{"role": "user", "content": [
      {"type": "image_url", "image_url": "/data/pages/page.png"}
    ]}],
    "ocr": {"format": "json"}
  }'

# 原生批量
curl 'http://127.0.0.1:8790/v1/ocr/batch' \
  -H 'Content-Type: application/json' \
  -d '{
    "requests": [
      {"id": "a", "image": "/data/pages/a.png", "format": "json"},
      {"id": "b", "images": ["/data/pages/b1.png", "/data/pages/b2.png"], "format": "text"}
    ]
  }'
```

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8790/v1", api_key="unused")
r = client.chat.completions.create(
    model="baidu/PP-OCRv6",
    messages=[{"role": "user", "content": [
        {"type": "image_url", "image_url": "/data/pages/page.png"}
    ]}],
    extra_body={"ocr": {"format": "json"}},
)
print(r.model_extra["ocr"]["images"][0]["lines"])
```

---

## 7. 管理 API `/api/v1`

管理 API 用于缓存模型、磁盘 preload/unload、任务、应用、遥测、日志和设置。推理**不要**走这里。启用 `--management-auth` 后，除 `POST /api/v1/auth/login` 外，所有路由都需要会话令牌（见 §1.1），否则返回 `403`。

### 7.1 路由总表

| 分组 | 方法 | 路径 | 说明 |
|---|---|---|---|
| 健康/版本 | `GET` | `/health` | 存活探针；返回 `{status:"ok", version:"..."}`；免鉴权 |
| 健康/版本 | `GET` | `/api/v1/version` | 守护进程版本 |
| 鉴权 | `POST` | `/api/v1/auth/login` | 以 md5 密码登录，返回 24 小时令牌（无需令牌） |
| 鉴权 | `POST` | `/api/v1/auth/logout` | 注销当前令牌 |
| 鉴权 | `GET` | `/api/v1/auth/account` | 唯一账号信息 |
| 鉴权 | `PUT` | `/api/v1/auth/password` | 修改密码（md5 旧/新密码） |
| 鉴权 | `GET` | `/api/v1/auth/logins` | 登录记录 |
| 模型 | `GET` | `/api/v1/models` | 缓存模型与 resident 实例；返回 `{models:[...], loaded:[...]}` |
| 模型 | `POST` | `/api/v1/models/preload` | 异步下载 bundle/权重，准备运行时和派生运行时缓存目录；已 preloaded 返回 `200`，否则返回 `202` + job |
| 模型 | `POST` | `/api/v1/models/unload` | 停止 resident 并删除磁盘资产；同步返回 |
| 模型 | `POST` | `/api/v1/models/clean` | 多模型清理（含派生运行时缓存 `parts`）；resident/preloading/busy 跳过 |
| 模型策略 | `GET` | `/api/v1/models/policy?model=...` | 预热/resident 策略、resident 状态、预估占用与受影响模型（需完整版本） |
| 模型策略 | `PUT` | `/api/v1/models/policy` | 按完整模型版本持久化 `on_demand`/`resident` 策略 |
| 模型策略 | `POST` | `/api/v1/models/warm` | 预热模型到 resident ready（`202` + `job_id`，已就绪返回 `200`）；资源不足返回 `409` + 原因/受影响模型 |
| 模型策略 | `POST` | `/api/v1/models/release` | 安全停止 resident 模型，保留文件与策略；有活跃请求或后台任务时 `409` |
| 模型参数 | `GET` | `/api/v1/models/options?model=...` | 读取 `serve_options` 与已保存 host/port |
| 模型参数 | `PUT` | `/api/v1/models/options` | 保存启动参数 |
| 模型参数 | `DELETE` | `/api/v1/models/options?model=...` | 重置为 bundle/server 默认 |
| 任务 | `GET` | `/api/v1/jobs` | 任务列表，支持 `state`/`type`/`model`/`app` 过滤、分页与保留时间 |
| 任务 | `GET` | `/api/v1/jobs/{id}` | 任务状态、结构化进度与事件 |
| 任务 | `GET` | `/api/v1/jobs/{id}/events` | 任务进度 SSE |
| 任务 | `POST` | `/api/v1/jobs/{id}/cancel` | 取消任务（对所有订阅者共享生效） |
| 任务 | `POST` | `/api/v1/jobs/{id}/retry` | 重试失败/已取消任务，不重复启动同一目标下载 |
| 系统 | `GET` | `/api/v1/system` | 系统与 GPU 盘点 |
| 系统 | `GET` | `/api/v1/gpu` | GPU 设备与 CUDA 进程 |
| 系统 | `GET` | `/api/v1/gpu/history?seconds=300` | 近期 GPU 遥测（10–900 秒） |
| 系统 | `GET` | `/api/v1/system/history?seconds=300` | GPU + CPU 遥测（`gpu/history` 别名） |
| 系统 | `GET` | `/api/v1/resources` | 调度准入视图 |
| 系统 | `GET` | `/api/v1/devices` | 可见设备（NVIDIA/AMD/Intel/CPU）、RAM、runtime 能力、cgroup 限制 |
| 系统 | `GET` | `/api/v1/device-info` | Loopback-only 设备身份与硬件诊断 |
| 系统 | `GET` | `/api/v1/scheduler` | resident、槽位、队列、预留、placement 答案 |
| 存储 | `GET` | `/api/v1/storage` | 磁盘占用（bundles/models/runtimes/cache，含 `stale_models` 与 `runtime_cache` 汇总） |
| 存储 | `POST` | `/api/v1/storage/clean` | 清理共享缓存 |
| 目录 | `GET` | `/api/v1/catalog` | FlashHub 公共目录搜索 |
| 目录 | `GET` | `/api/v1/catalog/tags` | FlashHub 分类 |
| 目录 | `GET` | `/api/v1/catalog/{namespace}/{model}` | 解析模型到仓库/版本 |
| 设置 | `GET` | `/api/v1/settings` | 类型化全局设置 |
| 设置 | `PATCH` | `/api/v1/settings` | 更新可写字段 |
| 数据访问 | `GET` | `/api/v1/access/capabilities` | Loopback-only 运行时账户与 ACL 能力 |
| 数据访问 | `POST` | `/api/v1/access/check` | Loopback-only 检查一个绝对路径的读写权限 |
| 应用 | `GET` | `/api/v1/apps` | FlashHub 应用 + 本地状态 |
| 应用 | `GET` | `/api/v1/apps/installed` | 已安装应用注册表 |
| 应用 | `GET` | `/api/v1/apps/{name}` | 应用 manifest + 本地状态 |
| 应用 | `GET` | `/api/v1/apps/{name}/status` | 应用状态 + 实时健康 |
| 应用 | `POST` | `/api/v1/apps/{name}/install` | 安装应用（异步 job） |
| 应用 | `POST` | `/api/v1/apps/{name}/prepare` | 准备默认 bundle（异步 job） |
| 应用 | `POST` | `/api/v1/apps/{name}/setup` | 配置应用（不启动模型） |
| 应用 | `DELETE` | `/api/v1/apps/{name}` | 卸载应用状态 |
| 日志 | `GET` | `/api/v1/logs?kind=server&lines=200` | 尾部日志 |
| 日志 | `GET` | `/api/v1/logs/download` | 下载完整日志 |
| 实时 | `GET` | `/api/v1/ws` | 系统快照 + 任务进度 WebSocket |
| 指标 | `GET` | `/api/v1/metrics/summary` | 从首次运行至今的 Token 总量，以及当天请求数、输出速度与 TTFT |
| 指标 | `GET` | `/api/v1/metrics/timeseries` | 补零的 Token/请求趋势桶（`minute`/`hour`/`day`） |
| 指标 | `GET` | `/api/v1/metrics/apps` | 按应用统计 Token 用量及 `today_total_tokens` |
| 指标 | `GET` | `/api/v1/metrics/categories` | 请求分类分布（问答/编码/ASR/TTS 等） |
| 指标 | `GET` | `/api/v1/metrics/outcomes` | 按任务结果（成功/未采用/未回传/失败）统计任务数、占比与平均耗时 |
| 请求 | `GET` | `/api/v1/requests` | 最近请求记录，支持过滤与分页 |
| 请求 | `GET` | `/api/v1/requests/{id}` | 按关联 `request_id` 查询请求阶段耗时与详情 |
| 诊断 | `GET` | `/api/v1/diagnostics/events` | 结构化脱敏事件，可按 `request_id`/`job_id`/`model`/`kind`/`event`/`level` 过滤 |
| 诊断 | `GET` | `/api/v1/diagnostics/report` | 可分享的脱敏诊断报告与权限说明 |
| 文档 | `GET` | `/`、`/console/`、`/docs`、`/openapi.yaml` | 内置控制台、模型控制台、Swagger UI、契约 |

### 7.2 模型对象

`GET /api/v1/models` 的 `models[]` 元素：

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "requested": "thinkingmachines/Inkling-2-Mini",
  "version_pinned": false,
  "bundle_ref": "flashcli-bundle/inkling_2_mini_nvfp4:1.0.0",
  "cache_key": "...",
  "variant": "...",
  "bundle_cached": true,
  "weights_cached": true,
  "serve": true,
  "capabilities": ["openai.chat"],
  "bundle_bytes": 123456,
  "runtime_id": "...",
  "runtime_bytes": 123456,
  "weights_bytes": 123456,
  "weights_key": "...",
  "weights_source": "huggingface",
  "weights_repo": "...",
  "weights_revision": "...",
  "runtime_cache_bytes": 123456,
  "runtime_cache_capacity_bytes": 21474836480,
  "runtime_cache_over_capacity": false,
  "directory": "...",
  "preload": "preloaded",
  "resident": "ready",
  "active_requests": 0,
  "last_used": "2026-11-25T10:00:00Z"
}
```

- `model`：规范化的对外 id（`namespace/model:version`）。缓存身份是 `(model_name, model_version, device_tag)`；列表每个 model+version 返回一行。
- `runtime_cache_bytes` / `runtime_cache_capacity_bytes` / `runtime_cache_over_capacity`：该 bundle ref 在 `models/derived` 下的实际字节数、当前主机所选 environment overlay 声明的运行时缓存预算（声明时），以及实际用量是否超过预算（仅警告/状态，绝不因此拒绝）。列表按当前主机选择解析，不使用 bundle 缓存时记录的 `env_key`。
- `weights_key` / `weights_source` / `weights_repo` / `weights_revision`：当前实际使用的就绪权重缓存（v4 manifest 可声明 `alternates` 互补来源；拉取前会先检查所有声明来源的本地缓存，未命中才选择来源下载）。
- `bundle_ref`：守护进程当前路由到的内部 ref（仅展示/诊断；请求永不接受它）。同一身份的多个发布缓存同时存在时只展示这一个 ref，其余保持内部。
- `requested` / `version_pinned`：最初请求的对外 id，以及是否带显式版本。resync 用它们保留 pinned 版本，只对无版本 id 重新解析到当前默认版本。`model` 和底层本地 bundle marker 始终带版本；不带版本的 `requested` 只是原始请求记录的展示/解析形式。
- `repo` 不属于身份或缓存键。列表按当前设备 tag 过滤；无 tag 的 legacy 标记视为当前设备，其他设备的缓存隐藏但保留在磁盘，直到按模型 id 清理。
- `preload`：`absent` / `preloading` / `preloaded` / `unloading`（磁盘状态）。
- `resident`：`stopped` / `starting` / `ready` / `busy` / `draining` / `stopping`（调度器状态）。
- `capabilities`：当前主机所选 runtime cell 生效的 host 推理路由。`null` 表示 script/native 或未知；`[]` 表示显式关闭 host 推理路由。
- `loaded[]` 列出 resident 实例（`model`、`state`、`endpoint`、`pid`、`loaded_at`、`capabilities`、`vram_bytes`、`output_tokens_per_second`、`active_requests`）；`GET /api/v1/ws` 使用同一份增强视图。
- `access`：`{source_type, scope, allowed_methods[], restriction_reason?}`。`source_type` 为 `vendor` 或 `third_party`；`scope` 为 `vendor_only` 或 `third_party`；`allowed_methods` 列出允许调用的能力。vendor-only 模型即使调用方知道其 id 也会被网关拒绝（`403 model_restricted`），不允许的方法返回 `403 method_restricted`。`GET /api/v1/models` 与网关 `/v1/models` 都会返回这些元数据。
- `adaptation`：`{runtime, runtime_keys[]?, min_version, download_bytes, temp_space_bytes, startup_peak_vram_bytes, startup_peak_ram_bytes, sources{}}`。`sources` 把每个值标注为 `measured`、`declared`、`estimated` 或 `unknown`；未知值保持 0，不编造。`download_bytes` 优先使用已缓存 bundle/权重/运行时字节数，声明值来自 manifest 的 `adaptation` 块，临时 staging 空间缺失时按下载大小估算。
- `availability`：`{state, reason?, message?, devices[]?}`，`state` 为 `compatible`、`incompatible`（无匹配运行时或不可 serve）、`resource_unavailable`（GPU/RAM 暂时不足）或 `unknown`（未缓存或元数据不可用）。同一个 `model` 键按版本分别返回元数据，因此 `namespace/model:1.0.0` 与 `:2.0.0` 会各自拥有独立的 access/adaptation/availability。

### 7.3 preload

```http
POST /api/v1/models/preload
Content-Type: application/json
```

```json
{
  "model": "thinkingmachines/Inkling-2-Mini",
  "force": false,
  "refresh": false
}
```

| 字段 | 说明 |
|---|---|
| `model` | FlashHub `namespace/model[:version]` id（bundle ref 仅内部使用） |
| `force` | 重新列出/下载已缓存 bundle 和权重（桌面“重新同步”修复）；resident 时 `409` |
| `refresh` | 跳过别名缓存重新解析 `namespace/model`；对本地开发 bundle 路径无效 |
| `repo` | 可选的高级解析提示，用于模型有多个发布时；从不属于身份或缓存键。也接受 `X-Flashcli-Repo` 头 |

本地优先：带版本 id 使用精确缓存版本，不带版本使用最新缓存版本（不完整时修复），只有未命中才询问 FlashHub。准入先读取 bundle manifest，因此 VRAM/RAM/GPU 数量要求会在大下载前被拒绝。解析后的别名会跨重启保留，只有 `refresh=true`、设备变化、删除别名文件，或 unload/clean 相关缓存 ref 时才重新解析。

响应：

- `200`：已 preloaded。
- `202`：已启动/复用 job。

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "preload": "preloading",
  "job_id": "job_...",
  "state": "running"
}
```

已完成的 preload 返回 `200` 和 `{"model": "...", "preload": "preloaded"}`。

其他状态：`400` 请求非法，`409` resident 时重新同步或准入/资源要求不满足，`501` bundle 形态不支持准备。

### 7.4 unload

```http
POST /api/v1/models/unload
```

```json
{"model": "thinkingmachines/Inkling-2-Mini", "wait_seconds": 0, "force": false}
```

- resident、有 active 请求或仍在 preloading → `409 model_busy`。
- `wait_seconds > 0`：等待租约和 serve host 后台工作排空；超时仍 `409`。
- `force: true`：停止进程、取消 active 请求（preload 中则取消任务）后删除。
- 共享 bundle/权重/运行时在仍有其他缓存 bundle ref 引用时保留；该 ref 的派生运行时缓存按 ref/版本隔离，随该 ref 一起删除。
- 本地优先：ref 来自缓存标记/别名（以及待处理的 preload 意图），不询问 FlashHub；无版本 id 跟随当前路由的 ref。指向已删除 ref 的别名会被丢弃。
- 同步返回：

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "preload": "absent",
  "removed": true,
  "freed_bytes": 123456789,
  "shared_bundle": false,
  "shared_weights": false,
  "shared_runtime": false
}
```

其他状态：`400` 请求非法，`409 model_busy`，`500` 清理失败。

### 7.5 clean

```http
POST /api/v1/models/clean
```

```json
{"models": ["thinkingmachines/Inkling-2-Mini", "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B:1.0.0"]}
```

- 可选 `parts` 选择清理子集（默认 `all`，或 `runtime_cache`）；`{"models":["..."],"parts":["runtime_cache"]}` 只删除派生运行时缓存，保留 bundle/权重/runtime。非法 parts 返回 `400`。
- 带版本的 id 删除该身份；不带版本的 id 删除该模型名的所有缓存版本。每个请求最多 100 个 id。
- resident、busy、preloading 的 ref 跳过（包括 `parts: ["runtime_cache"]`）；该身份的其他 ref/标记仍会被修复。
- 默认删除 bundle、权重、runtime 和派生运行时缓存。共享权重/运行时在仍有其他缓存 bundle ref 引用时保留；该 ref 的派生运行时缓存按 ref/版本隔离，随该 ref 一起删除。
- 指向已删除 ref 的别名会被丢弃；查找本地优先，不调用 FlashHub。每个结果携带请求的 model id；不返回解析后的 ref 或 `requested_model` 字段。
- 返回 `freed_bytes` 与 `results[]`（每项含 `model`、`removed`、`freed_bytes`、`skipped`、`shared_bundle`、`shared_weights`）。

模型启动参数使用同一个 `model` 键：`GET /api/v1/models/options?model=...` 返回 `{model, host, default_host, public_host, port, restart_required, options[]}`；`PUT /api/v1/models/options` 接受 `{model, host?, port?, options{}}` 并返回保存后的文档；`DELETE /api/v1/models/options?model=...` 重置为 bundle/server 默认。resident 时保存不会改变正在运行的进程，需 unload 后重新启动。

### 7.6 模型策略、预热与释放

策略与生命周期操作要求 **完整版本 id**（`namespace/model:version`）；不带版本返回 `400`。

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/v1/models/policy?model=<id>` | 读取单个版本的策略视图；不带 `model` 时列出所有持久化策略及受控 resident |
| `PUT` | `/api/v1/models/policy` | `{"model":"<完整 id>","policy":"on_demand"|"resident"}`；按完整版本持久化 |
| `POST` | `/api/v1/models/warm` | `{"model":"<完整 id>"}`；预热期间返回 `202` + `job_id`，已就绪返回 `200` |
| `POST` | `/api/v1/models/release` | `{"model":"<完整 id>"}`；停止 resident 进程，保留缓存文件与策略 |

- 策略视图包含 `policy`、`policy_persisted`（true：策略跨守护进程重启保留）、`resident_persisted`（false：resident 进程不跨重启保留，需重新 `warm`）、`state`、`preload`、`devices`、`active_requests`、`can_stop`/`stop_blocked_reason`、`estimated_occupancy`（`gpu_count`、预估/声明的 VRAM 与 RAM、`vram_headroom_mib`）以及 `affected_models[]`（其他受控模型及其 resident 状态/策略/活跃请求/protected 标记）。
- `resident` 策略保护模型不被空闲回收或抢占驱逐，但不会启动进程；默认策略为 `on_demand`。
- `warm` 启动 `warm` 任务；任务 `done` 时模型已 resident ready（`resident=ready`）。无法满足 placement 时返回 `409`，包含 `code=no_placement`、`reason`（`resource_exhausted` 或 `no_compatible_runtime`）、`model` 与 `affected_models[]`，便于调用方查看当前占用主机的模型。
- 有请求持有租约时 `release` 拒绝执行（`409 active_requests`），serve host 后台任务运行时返回 `409 background_busy`；否则停止进程并返回 `{model, released, resident, preload, files_retained}`，磁盘资产、preload 状态与已保存策略保持不变。
- 会启动工作的策略操作会返回 job id；长任务始终可通过 `/api/v1/jobs/{id}` 与 `/api/v1/jobs/{id}/events` 观测。

### 7.7 任务

`POST .../preload`、应用 install/prepare/setup 返回的任务句柄：

| 方法 | 路径 | 说明 |
|---|---|---|
| `GET` | `/api/v1/jobs?state=&type=&model=&app=&limit=50&offset=0` | 过滤/分页任务列表，含 `total`、`retention_seconds` 与 `capabilities` |
| `GET` | `/api/v1/jobs/{id}` | 完整任务快照（含进度与事件） |
| `GET` | `/api/v1/jobs/{id}/events` | SSE，`event: progress` + JSON payload，最后 `event: done` + `{}` |
| `POST` | `/api/v1/jobs/{id}/cancel` | 取消；返回 `{job_id, state}`；无法取消时 `409` |
| `POST` | `/api/v1/jobs/{id}/retry` | `202` 启动替代任务，或 `200` 返回 `reused=true`/`complete=true` |

- `type`：`preload` / `app-install` / `app-prepare` / `app-setup` / `warm`。
- 模型任务带 `model`（对外模型 id）；应用任务带 `app`。
- `state`：`running` / `done` / `failed` / `canceled`。
- 任务字段：`phase`、`error_code`（`canceled`、`timeout`、`resource_exhausted`、`incompatible`、`network_error`、`not_found`、`job_failed`）、`retryable`、`started_at`/`updated_at`/`finished_at`、`completed_bytes`、`total_bytes`/`percent`（总大小未知时两者均为 `null`，不伪造进度）、`files_done`/`files_total`、`speed_bps`、`source`（实际下载来源）以及能力标记 `pause_supported`（false）、`resume_supported`（true；恢复/重试复用已下载的临时文件）、`shared_cancel_supported`（true；一次取消会对所有 SSE/WebSocket 订阅者生效）。
- `events[]` 每项为 `{time, phase, message?, completed_bytes, total_bytes?, percent?, files_done?, files_total?, speed_bps?, source?}`；进度文本使用模型 id（绝不使用内部 bundle ref），同时通过 `/api/v1/ws` 推送。
- 已完成任务保留 `retention_seconds`（默认 24 小时）；运行中任务永不清理。刷新浏览器或重连任务流后可通过 `GET /api/v1/jobs` 找回任务；断线或重启后可通过 `/retry` 重试失败/已取消任务；如果同一目标已有运行中任务，直接返回该任务，不会重复下载。

### 7.8 设置

`GET /api/v1/settings` 返回唯一的类型化设置文档：

```json
{
  "mirror": {"enabled": false, "pip_index_url": "...", "hf_endpoint": "...", "git_proxy": "...", "install_repo": "..."},
  "flashhub": {"license_code_set": false, "license_code_masked": ""},
  "scheduler": {
    "vram_headroom_mib": 512,
    "max_loaded": 0,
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
  },
  "server": {"addr": "...", "auth_enabled": false, "version": "..."},
  "paths": {"home": "...", "bundles": "...", "models": "..."},
  "writable": ["mirror.enabled", "flashhub.license_code", "scheduler.idle_stop_seconds", "scheduler.max_loaded"]
}
```

`PATCH /api/v1/settings` 只接受：

```json
{
  "mirror": {"enabled": true},
  "flashhub": {"license_code": "FH-XXXX-XXXX-XXXX-XXXX"},
  "scheduler": {"idle_stop_seconds": 0, "max_loaded": 0}
}
```

- `scheduler.idle_stop_seconds`：0 关闭空闲停止，默认 600；保存在 `$FLASHCLI_HOME/flashserver/settings.json`。
- `scheduler.max_loaded`：0 表示不限制槽位；调小不会停止正在运行的模型，只影响下一次启动。
- `flashhub.license_code`：把运行时 License 覆盖值保存到 `$FLASHCLI_HOME/flashserver/settings.json`（权限 0600），并立即异步重新上报设备信息；PATCH 不等待上传完成，上报失败最多重试 3 次并采用指数退避（见 `device_identity_spec.zh-CN.md`）。它优先于 daemon 配置和 `FLASHCLI_LICENSE_CODE`；空字符串清除上报码并遮蔽这些回退值。`GET /api/v1/settings` 只返回 `flashhub.license_code_set` 和 `flashhub.license_code_masked`；完整 License 只能通过仅 loopback 可访问的 `GET /api/v1/device-info` 诊断载荷读取。
- 其他 scheduler/server 字段只读，需修改 daemon 配置并重启。未知 section 或非可写字段返回 `400`。

### 7.9 系统、设备、调度与存储

- `GET /api/v1/version`：守护进程 `{version}`。
- `GET /api/v1/system`：`version`、协议/runtime ABI 版本、OS/arch、WSL 标记、auth/autostart、host/kernel/driver、NVIDIA CUDA/SM/torch index、AMD ROCm/gfx/runtime tag 或 Intel accel/runtime 能力、启动时间、uptime、已加载数量、`gpu[]` 盘点、CPU/RAM 计数，以及数据主目录文件系统的 `disk`（`path`、`total_bytes`、`used_bytes`、`free_bytes`、`used_pct`）。
- `GET /api/v1/gpu`：GPU 设备与 CUDA 进程。
- `GET /api/v1/gpu/history?seconds=300` 与 `GET /api/v1/system/history?seconds=300`：近期遥测采样（`seconds` 10–900；`system/history` 是 GPU+CPU 别名）。
- `GET /api/v1/resources`：调度准入视图（`gpu[]`、`loaded[]`、计数）。
- `GET /api/v1/devices`：来自统一 GPU 快照的可见设备：NVIDIA GPU（`nvidia-smi`/NVML，含统一内存 SoC）、AMD GPU（原生 Linux 上的 `amd-smi`/`rocminfo`）、Intel GPU（原生 Windows 的 DXGI + Level Zero + WDDM 计数器；Windows+WSL 的 Linux `/dev/dxg` + DXCore/D3DKMT 并独立探测 ZE/SYCL 能力）、CPU、RAM、cgroup 限制与 `vram_headroom_mib`。设备 payload 带 `kind`（`cuda`/`rocm`/`ze`/`cpu`）、`vendor`、`accel`、`form_factor`、`runtimes`（`{name, version?}`）与 `unified_memory`；inventory 同时暴露主 `runtime_tag` 与 `runtimes`。显存字段表示设备/运行时报告的 GPU 可用显存；Intel 核显 `unified_memory: true` 使用 WDDM/DXCore 共享显存上限与占用（Windows+WSL 下并受宿主/客户机可用内存约束），不是无条件的主机内存池视图，也不能与 CPU/RAM 行相加。token 与 runtime 规则见 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md)。AMD WSL 与原生 Windows 上的 AMD 设备不在范围；原生 Linux Intel 探测为后续项。
- `GET /api/v1/device-info`：loopback-only；返回持久化设备身份（`device_id`、`device_id_source`、`device_id_origin`、`gpu_model`、`device_kind`）以及 flashserver 发给 FlashHub 的完整 device-report payload（含可选的 `license_code` 与 DMI 硬件 vendor/model/serial），供桌面 Settings → About 对话框使用。硬件/运行时变化只更新上报字段，不更换 `device_id`；只有显式刷新（`flashserver-setup refresh-device-id --yes`，或桌面端/Agent 的预览后确认流程）会在派生 ID 不同时更新它。远程调用返回 `403`；推理请求和响应不会携带这些值。
- `GET /api/v1/access/capabilities` 与 `POST /api/v1/access/check`：loopback-only，供桌面数据访问设置使用。`capabilities` 报告运行时服务账户以及 POSIX ACL 流程是否可用；`check` 报告该账户能否读写指定绝对路径且不会修改路径。路径不存在时返回 `200`，`readable: false` 并带原因。
- `GET /api/v1/scheduler`：

```json
{
  "slots": {"used": 1, "max": 0},
  "resident": [],
  "queue": [],
  "reservations": [
    {"model": "...", "state": "ready", "devices": ["cuda:0"], "active_requests": 0, "vram_bytes": 1073741824, "output_tokens_per_second": 42.5, "started_at": "...", "last_used": "..."}
  ],
  "active_leases": 0,
  "waiters": 0,
  "vram_headroom_mib": 512,
  "requirements": [
    {"model": "...", "gpu_count": 1, "min_vram_mib": 8192, "min_ram_mib": 0, "gpu_compatible": true, "gpu_cells": ["..."], "gpus": ["cuda:0"], "cpu_compatible": false, "cpu_admitted": false, "reason": null}
  ]
}
```

- `requirements` 按每个已缓存 serve bundle 报告：是否有匹配的 GPU runtime cell、哪些设备满足 `gpu_count` 与显存需求（`min_vram_mib + vram_headroom_mib`，或旧 bundle 的 6144 MiB 下限）、是否存在 CPU runtime，以及无 placement 原因（`no_compatible_runtime` / `resource_exhausted`）。统一内存设备按共享宿主内存池（cgroup 裁剪后的 `MemTotal`/`MemAvailable`）判断，同一 SoC 上多个统一内存 GPU 累计消耗该池。placement 只由 host 决定，bundle 不选择设备。
- `GET /api/v1/storage`：`areas[]`，每项 `{name, path, bytes, rollup}`；区域为 `bundles`、`models`、`runtimes`、`cache`。`stale_models` 与 `runtime_cache` 是信息性汇总（`rollup: true`），其字节已包含在其他区域中（`runtime_cache` 属于 `models`），不要重复累加。
- `POST /api/v1/storage/clean`：`{"targets":["cache"]}`（或 `{"targets":["stale_models"]}`）；返回 `{freed_bytes, targets}`。`cache` 删除下载缓存、base Python、uv 工具，以及其他设备或无法识别 legacy 标记的缓存模型数据；`stale_models` 只删除这部分模型数据。当前设备仍引用的资产会保留；共享缓存 clean 绝不删除派生运行时缓存。`runtimes`/`all` 返回 `400`：当前模型的 bundle/权重/runtime/运行时缓存通过 `/api/v1/models/clean` 按模型 id 清理（CLI：`flashcli bundle clean`）。CLI `flashcli cache clean` 只删除 `cache`/`python`/`tools`，刻意把 `stale_models` 留给 daemon/API。

### 7.10 日志与 WebSocket

- `GET /api/v1/logs?kind=server|model&model=<model>&lines=200&since=<unix>`：返回 `{kind, model?, lines[]}`，oldest first；`kind` 默认 `server`，`kind=model` 时 `model` 必填，`lines` 为 1–2000。
- `GET /api/v1/logs/download?kind=server|model&model=<model>`：纯文本附件。
- `GET /api/v1/ws`：WebSocket，先发 `hello`，随后约每 2 秒发 `system` 快照、约每 2 秒发模型快照（缓存）、约每 60 秒发存储快照，并推送 `job` 进度、mirror 状态和日志行。`models` 快照使用与 `GET /api/v1/models` 相同的增强视图。配置 token 时用 `?token=`。

### 7.11 目录与应用

- `GET /api/v1/catalog?q=&tag=&sort=updated|downloads&page=1&page_size=20`：返回 `{repos[], total, page, page_size, organization_id}`。flashserver 应用内部设备过滤；未绑定设备得到空列表（不回退公共目录）。
- `GET /api/v1/catalog/tags`：`{tags:[{id,name,name_cn}]}`。
- `GET /api/v1/catalog/{namespace}/{model}?version=&repo=`：返回 `{repo, versions[], total}`。
- `GET /api/v1/apps?search=&domain=&page=&page_size=` → `{apps[], total}`；`GET /api/v1/apps/installed` → `{apps: {<name>:<version>: AppState}}`（按 name/version 为键的注册表）。
- `GET /api/v1/apps/{name}[?version=]` → `{manifest, name, version, local?}`；`GET .../status` → 带实时健康状态的 `AppState`。应用按 FlashHub 名称（`name[:version]`）为键；`version` 固定精确版本。
- `POST .../install` 必须提供 `{"install_command":"run|skip|client"}`，可带 `version`、`bundles`、`client_os`、`client_arch`、`force`；返回 `202` job。它只准备所有 `default: true` bundle，绝不启动模型。
- `POST .../prepare`（以及 `install` 的模型阶段）接受 `version`、`bundles`，返回 `202` job。它通过与 `POST /api/v1/models/preload` 相同的 preload job/state 准备模型：模型在 `/api/v1/models` 中显示为 `preload: preloading`，其 job 是共享 preload job，unload/clean 会将其视为进行中。
- `POST .../setup[?async=1]` 接受 `setup_scripts`、`client_home`；运行已确认脚本并记录网关连接。不带 `async` 时返回结果 `AppState`；`async=1` 返回 `202` job。
- `DELETE /api/v1/apps/{name}[?purge_models=1]` 卸载应用状态；除非 `purge_models=1`，模型缓存保留。
- 应用 detail/status 的 `local` payload 只暴露 `models[].model`；注册表保存的 bundle ref 保持内部。catalog 列表的 `model_bundles` 是 FlashHub hint（bundle ref），不是可执行 model id。推理始终走 `/v1`；没有应用级模型启停。

### 7.12 指标与请求分析

flashserver 将每条网关请求（`/v1/*`）记录在本地 SQLite 数据库 `$FLASHCLI_HOME/flashserver/analytics.db` 中。记录在响应完成后写入，不会阻塞或导致推理失败；若数据库无法打开，当前进程会禁用分析功能，网关继续正常服务。每条记录包含应用、模型、分类、endpoint、method、状态、错误、流式标记、输入/输出/总 Token、TTFT、耗时和输出 Token 速度，以及请求阶段耗时（`queue_ms`、`load_ms`、`prefill_ms`、`decode_ms`、`cold_start`、`model_switched`、`device`、`end_reason`）。响应中存在 `usage`（OpenAI、Anthropic、Responses 以及 bundle 上报的 `prompt_tokens`/`completion_tokens`）时使用其数值；否则根据返回内容估算输出 Token。TTFT 为首个响应字节（JSON 响应体或首个 SSE 事件）的时间。流式响应增量解析，不缓存完整流；非流式 JSON 响应最多缓存 4 MiB 用于提取 usage。

- 应用归属：请求头 `X-Flashcli-App` 指定应用；缺省时取 User-Agent 产品名，否则为 `unknown`。
- 分类：按路由推断（chat→`qa`、embeddings→`embedding`、语音合成→`tts`、转写→`asr`、图像→`image`、视频→`video`、OCR→`ocr`、翻译→`translation`、音乐→`music`、审核→`moderation`、实时→`realtime`，其他→`other`）；chat 请求 prompt 含代码特征时记为 `coding`。`X-Flashcli-Category: <category>` 可覆盖。
- 时间范围（timeseries/apps/categories/requests）：`range=today`（默认，本地时间今日 0 点至当前）或 `1h`/`6h`/`24h`/`7d`/`30d`/`all`；或显式 `from`/`to`，支持 RFC3339、`YYYY-MM-DD`/`YYYY-MM-DDTHH:MM[:SS]` 或 Unix 秒/毫秒。非法范围以及 `to < from` 返回 `400`。
- `GET /api/v1/metrics/summary`：`{total_input_tokens,total_output_tokens, total_tokens,today_requests,today_success_requests,today_error_requests, today_input_tokens,today_output_tokens,today_total_tokens,today_avg_ttft_ms, today_latest_ttft_ms,today_avg_output_tokens_per_second, today_latest_output_tokens_per_second}`。`total_*` 为首次运行至今的全部记录；`today_*` 为当前本地日，`latest` 取最近一条非零值请求。
- `GET /api/v1/metrics/timeseries?range=|from=&to=&interval=`：`{from,to,range, interval,points:[{time,requests,input_tokens,output_tokens,total_tokens, avg_ttft_ms,output_tokens_per_second}]}`。`interval` 为 `minute`、`hour` 或 `day`（省略时自动选择）；桶按本地时间对齐、补零，最多 5000 个。
- `GET /api/v1/metrics/apps?range=|from=&to=`：`{from,to,range, today_total_tokens,total_requests,total_tokens,apps:[{app,requests, input_tokens,output_tokens,total_tokens,request_share,token_share,share}]}`。
- `GET /api/v1/metrics/categories?range=|from=&to=`：`{from,to,range, total_requests,total_tokens,categories:[{category,requests,tasks, input_tokens,output_tokens,total_tokens,request_share,token_share,share}]}`（`tasks` 是 `requests` 的别名）。
- `GET /api/v1/metrics/outcomes?range=|from=&to=`：`{from,to,range,total_requests, avg_duration_ms,outcomes:[{outcome,label,requests,share,avg_duration_ms}]}`。结果固定按 `success`（成功）、`rejected`（未采用，提交到模型前失败）、`no_response`（未回传，已提交但下游没有返回）、`failed`（失败，下游返回失败）顺序返回；`range` 默认 `today`。
- `GET /api/v1/requests?range=|from=&to=&app=&model=&category=&status=&request_id=&limit=50&offset=0`：`{total,limit,offset,from?,to?,requests:[{id,request_id,time,app,model, category,endpoint,method,status,outcome,error,stream,input_tokens, output_tokens,total_tokens,ttft_ms,duration_ms,output_tokens_per_second, queue_ms,load_ms,prefill_ms,decode_ms,cold_start,model_switched,device, end_reason}]}`，按最新优先。`limit` 为 1–500；`status` 为 `success`、`error` 或 HTTP 状态码；`request_id` 与网关 `X-Request-Id` 响应头关联。
- `GET /api/v1/requests/{id}` 按关联 `request_id` 返回单条记录（未知返回 `404`）。阶段耗时规则：`queue_ms` 是调度准入/驱逐等待（立即准入为 `0`）；`load_ms` 是冷启动/模型切换的启动等待（热 resident 为 `0`）；`prefill_ms` 是到首个输出 Token 的时间，`decode_ms` 是此后生成时间。阶段可以重叠（冷启动先排队再加载时 `queue_ms + load_ms` 都可能非零）；若请求在进入该阶段前就结束（被拒绝、客户端断开、无回传、上游失败），`prefill_ms` 与 `decode_ms` 均为 `null`；`0` 表示真实测量值而非缺失。`end_reason` 为 `completed`、`rejected`、`client_closed`、`upstream_error`、`upstream_timeout` 或 `no_response`；`device` 为运行时设备（例如 `cuda:0`）。
- 运行中模型字段：`GET /api/v1/models`（`loaded[]`）、`GET /api/v1/scheduler`（`resident[]`、`reservations[]`）以及 WebSocket `models` 快照包含 `vram_bytes`（按 PID 汇总 GPU 进程表，缓存约 2 秒）、`output_tokens_per_second`（近期分析平均值）和 `active_requests`。

### 7.13 诊断与日志

结构化诊断保存在有界内存环中（最新优先），由网关、catalog 解析器、调度/策略操作和任务生命周期写入。

- `GET /api/v1/diagnostics/events?request_id=&job_id=&model=&kind=&event=&level=&since=&limit=100&offset=0`：`{events:[{id,time,level,kind,event,request_id?,job_id?,model?,message,details?}], total, limit, offset}`。`kind` 为 `catalog`、`resource`、`inference`、`permission`、`job` 或 `server`；`level` 为 `debug`/`info`/`warning`/`error`；`since` 接受 Unix 秒或 RFC3339。`limit` 为 1–500；非法过滤参数返回 `400`。
- 可追踪的失败类别包括 catalog 查询失败/超时（`catalog_timeout`、`catalog_unavailable`）、资源不足（`resource_shortage`，带原因/模型）、推理失败/超时（`inference_failed`、`inference_timeout`，带上游状态与阶段）、权限拒绝（`model_restricted` / `method_restricted` 对应 `permission_denied`）以及任务失败（`job_failed`、`job_canceled`、`job_done`）。
- `GET /api/v1/diagnostics/report` 接受相同过滤参数（最多 200 条事件），返回 `{generated_at, server, permissions, counts, total_events, events, jobs, redaction}`。`permissions` 说明是否启用 token 鉴权、接受的认证头、网关与管理 API 访问边界以及仅 loopback 路由；`redaction` 说明凭据、对话/请求/响应正文、用户/主目录路径和设备唯一标识均被排除或脱敏。
- 两个端点都在写入时脱敏：`Authorization`/`Bearer`、token、API key、cookie、device id/UUID/serial、对话正文字段（`content`、`prompt`、`messages`、`input`、`output`、`body` 等）替换为 `***`，用户路径替换为 `<path>`。报告不包含原始服务日志，因此分享报告不会泄露对话内容。两个端点遵循与其他 `/api/v1/*` 相同的 token 策略；按 `request_id` 过滤使用网关 `X-Request-Id` 头。

### 7.14 管理 API 示例

```bash
# preload
curl -X POST http://127.0.0.1:8790/api/v1/models/preload \
  -H 'Content-Type: application/json' \
  -d '{"model":"thinkingmachines/Inkling-2-Mini"}'

# 查看任务
curl http://127.0.0.1:8790/api/v1/jobs/<job_id>

# unload（强制）
curl -X POST http://127.0.0.1:8790/api/v1/models/unload \
  -H 'Content-Type: application/json' \
  -d '{"model":"thinkingmachines/Inkling-2-Mini","force":true}'

# 读取/修改设置
curl http://127.0.0.1:8790/api/v1/settings
curl -X PATCH http://127.0.0.1:8790/api/v1/settings \
  -H 'Content-Type: application/json' \
  -d '{"mirror":{"enabled":true},"scheduler":{"idle_stop_seconds":900}}'
```

---

## 8. 错误码总表

### 8.1 网关调度/校验

| HTTP | `code` | 说明 |
|---|---|---|
| 400 | `model_required` | 缺少 `model` |
| 400 | `invalid_model` | `model` 不是 FlashHub `namespace/model` id |
| 400 | `model_conflict` | body/form 与 query 的 `model` 不一致 |
| 400 | `unsupported_capability` | 模型未声明该路由 capability |
| 400 | `model_not_servable` | bundle 无 serve entry，或 serve 模式不是 Python engine |
| 400 | `null` | 请求体无法解析（`param` 同样为 `null`，不发明错误码） |
| 400 | `invalid_multipart` | multipart 格式非法 |
| 403 | `model_restricted` | 模型仅限厂商内部使用（`permission_error`） |
| 403 | `method_restricted` | 该模型不允许此能力/方法（`permission_error`） |
| 404 | `model_not_found` | 模型不可用 |
| 404 | `not_found` | 保留路径不存在 |
| 405 | `method_not_allowed` | 标准路径方法不匹配 |
| 413 | `request_too_large` | 请求体过大 |
| 422 | `model_not_resolvable` | catalog 返回不完整/歧义的版本，或 bundle 身份无效 |
| 429 | `queue_full` | 队列满 |
| 499 | `client_closed` | 客户端断开 |
| 501 | `custom_websocket_unsupported` | 自定义 WS 不支持 |
| 501 | `capability_not_implemented` | host 未实现声明的 capability |
| 502 | `model_start_failed` | resident 启动失败 |
| 502 | `proxy_error` | child endpoint 不可达 |
| 503 | `model_preparing` | 正在 preload |
| 503 | `model_starting` | resident 正在启动 |
| 503 | `no_placement` | 无可用 placement |
| 503 | `catalog_unavailable` | FlashHub 目录不可用 |

bundle 拥有的标准路由（chat、images、videos、audio 等）还可能返回 child serve 的错误，典型的是推理槽位忙时的 `429 rate_limit_exceeded`（`type: rate_limit_error`，`Retry-After: 5`）。

### 8.2 各分类接口

| 类别 | 主要错误码 |
|---|---|
| 图像生成 | `invalid_request_error`（字段/扩展无效或不受支持）、`request_too_large`、`rate_limit_error`、通用 `500` |
| 视频生成 | `invalid_request_error`、`request_too_large`、`404` 任务未知/过期、`rate_limit_error`、通用 `500` |
| ASR | `invalid_request_error`、`model_not_found`、`audio_too_long`、`unsupported_parameter`、`inference_failed`、`model_overloaded` |
| TTS | `missing_required_parameter`、`invalid_value`、`string_above_max_length`、`request_too_large`、`unsupported_value`、`unsupported_parameter`、`server_error`（单一 OpenAI 信封） |
| 音频分离 | `invalid_input`、`unsupported_audio_format`、`unsupported_stem`、`unsupported_separation_capability`、`file_not_found`、`separation_failed` |
| 视频擦除 | `video_required`、`mask_required`、`unsupported_parameter`、`invalid_video`、`invalid_image`、`invalid_archive`、`invalid_media_url`、`private_media_url`、`local_media_paths_disabled`、`local_media_outside_root`、`invalid_api_key`、`job_not_found`、`file_not_found`、`media_too_large`、`frames_limit_exceeded`、`pixels_limit_exceeded`、`inline_limit_exceeded`、`server_busy`、`not_ready`、`request_timeout`、`internal_error` |
| OCR | `image_required`、`invalid_image`、`invalid_image_source`、`local_image_paths_disabled`、`local_image_outside_root`、`image_not_found`、`invalid_image_url`、`private_image_url`、`unsupported_image_type`、`image_fetch_failed`、`unsupported_parameter`、`too_many_images`、`batch_too_large`、`duplicate_id`、`invalid_api_key`、`image_too_large`、`server_busy`、`not_ready`、`internal_error` |

---

## 9. 客户端接入示例

### 9.1 OpenAI Python SDK

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://127.0.0.1:8790/v1",
    api_key="unused",  # 未配置 token 时任意值
)

# Chat
resp = client.chat.completions.create(
    model="thinkingmachines/Inkling-2-Mini",
    messages=[{"role": "user", "content": "Hello"}],
)
print(resp.choices[0].message.content)

# 翻译（LLM）
tr = client.chat.completions.create(
    model="Tencent-Hunyuan/Hy-MT2-7B",
    messages=[{"role": "user", "content": "把这句话翻译成英文：你好，世界"}],
)
print(tr.choices[0].message.content)

# ASR
with open("speech.wav", "rb") as f:
    tx = client.audio.transcriptions.create(
        model="Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
        file=f,
        response_format="verbose_json",
    )
print(tx.text)

# TTS
with client.audio.speech.with_streaming_response.create(
    model="k2-fsa/OmniVoice",
    voice="alloy",
    input="你好，世界",
    response_format="wav",
    extra_body={
        "reference_audio": "/data/ref.wav",
        "reference_text": "你好",
        "language": "zh",
    },
) as response:
    response.stream_to_file("out.wav")

# 另一个已发布的 TTS 模型（标准 voice 选择）
with client.audio.speech.with_streaming_response.create(
    model="netease-youdao/Confucius4-TTS",
    voice="alloy",
    input="你好，世界",
    response_format="wav",
) as response:
    response.stream_to_file("out-2.wav")
```

### 9.2 Anthropic SDK / Claude Code

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8790
export ANTHROPIC_API_KEY=<token-if-configured>
claude --model thinkingmachines/Inkling-2-Mini
```

Anthropic 客户端使用根地址（不带 `/v1`）；`/v1/models` 在带 `anthropic-version` 时返回 Anthropic 结构。

### 9.3 curl 流式

```bash
curl -N http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "写一首短诗"}],
    "stream": true
  }'
```

### 9.4 处理首次请求的 503

```python
import time
import requests

resp = requests.post("http://127.0.0.1:8790/v1/chat/completions", json={
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Hello"}],
})
while resp.status_code == 503:
    retry = int(resp.headers.get("Retry-After", "5"))
    time.sleep(retry)
    resp = requests.post(..., json=...)
```

OpenAI SDK 默认会重试 `429`/`5xx` 并遵守 `Retry-After`。

---

## 10. 限制与已知约束

| 区域 | 限制 |
|---|---|
| Chat | `logprobs`/`response_format` 透传，不保证产生/强制 |
| Completions | `logprobs`/`best_of`/`suffix` 被拒绝 |
| Responses | `file_id`/非文本文件不支持；无 input_items/input_tokens/include；无内置工具；background 仅内存 |
| Audio | 无流式转写/分块；无流式语音合成 |
| Images | 无 stream/background/输出格式控制 |
| Videos | 无 remix 或游标分页 |
| Realtime | 文本状态机；无 TTS/VAD/音频输出；reasoning 不输出 |
| Anthropic | 无 batches/files/MCP/container/context_management/output_config；`disable_parallel_tool_use` 丢弃 |
| 平台 API | OpenAI Batch/Files/Fine-tuning/Assistants/Vector Stores 不在范围 |
| 鉴权/限流 | 本地单用户；无多租户配额 |
| serve 形态 | native `native-exec` stdio 和 `native-abi` serve 未实现 |
| 并发 | `serve.concurrency > 1` 要求异步 gated 方法；同步方法会被拒绝 |
| 调度 | placement 只由 host 决定；bundle 不能选择设备 |
| 视频擦除 | A100/H100/Hopper 不支持；SM86/SM89/SM120 |
| OCR | 单 GPU 单槽，host FIFO 准入；`429 queue_full` / `rate_limit_exceeded` |

---

## 11. 相关文档

- [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) — 网关与调度权威契约
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) — engine mode 标准路由与 ServeEngine 契约
- [bundle_llm_standard.zh-CN.md](bundle_llm_standard.zh-CN.md) — LLM bundle 服务标准
- [bundle_asr_standard.zh-CN.md](bundle_asr_standard.zh-CN.md) — ASR 服务标准
- [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md) — TTS 服务标准
- [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) — 文生音频（`openai.audios`）任务标准
- [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md) — 文生音乐（`openai.music`）任务标准
- [bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md) — 音频分离标准
- [bundle_image_standard.zh-CN.md](bundle_image_standard.zh-CN.md) — 图像生成标准
- [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) — 视频生成标准
- [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md) — 视频擦除标准
- [bundle_ocr_standard.zh-CN.md](bundle_ocr_standard.zh-CN.md) — OCR 标准
- [flashserver_desktop.zh-CN.md](flashserver_desktop.zh-CN.md) — 桌面端与启动参数
- [device_identity_spec.zh-CN.md](device_identity_spec.zh-CN.md) — 设备身份
- [`openapi.yaml`](../go/internal/server/openapi.yaml) — 权威 OpenAPI 契约
