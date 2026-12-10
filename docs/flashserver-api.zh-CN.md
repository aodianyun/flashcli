# flashserver：HTTP API

<p align="right"><a href="flashserver-api.md">English</a> · <strong>简体中文</strong></p>

守护进程在本机 `127.0.0.1:8790` 提供 HTTP API（Windows 安装器可能选择其他端口，
见 `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`）。同一端口提供两个命名空间：

- `/v1/*` — **OpenAI 兼容网关**。应用和桌面只通过它做推理，不能启动/停止/加载/
  卸载模型，也拿不到 child serve endpoint。
- `/api/v1/*` — **管理 API**：缓存模型、磁盘 preload/unload、任务、应用、遥测、日志
  和管理 WebSocket。

[openapi.yaml](../go/internal/server/openapi.yaml) 是**权威契约**，服务也在 `/openapi.yaml` 提供；`/docs` 使用内嵌 Swagger UI 渲染该
契约，服务返回的 `info.version` 始终等于当前 flashserver 版本。网关与调度行为以
[flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)
为准。

默认关闭鉴权。配置 token 后，除 `/health`、`/`、`/docs`、`/ui/*`、`/openapi.yaml`
外的所有路径都需要 `Authorization: Bearer <token>` 或 `X-Flashcli-Token`。

## 网关（`/v1`）

| 端点 | 说明 |
|---|---|
| `GET /v1/models`、`GET /v1/models/{id}` | FlashHub `namespace/model` 与本地已 preload/resident 的 model id 列表/详情；带 `anthropic-version` 时返回 Anthropic 结构 |
| `POST /v1/chat/completions`、`/completions`、`/responses`、`/embeddings`、`/moderations` | 模型声明对应 capability 时才开放 |
| `GET/DELETE /v1/responses/{id}`、`POST /v1/responses/{id}/cancel` | `openai.responses` 后台响应查询/取消；用 `?model=` 选择模型 |
| `POST /v1/audio/*`、`/images/*`、`/videos`、`/audios`、`/music`、`/messages`、`/messages/count_tokens` | 按 capability 开放 |
| `GET /v1/videos`、`GET/DELETE /v1/videos/{id}`、`GET /v1/videos/{id}/content` | `openai.videos` 的任务元数据/下载；用 `?model=` 选择模型 |
| `GET /v1/audios`、`GET/DELETE /v1/audios/{id}`、`GET /v1/audios/{id}/content` | `openai.audios`（文生音频）的任务元数据/下载；用 `?model=` 选择模型 |
| `GET /v1/music`、`GET/DELETE /v1/music/{id}`、`GET /v1/music/{id}/content` | `openai.music`（文生音乐）的任务元数据/下载；用 `?model=` 选择模型 |
| `<method> /v1/<custom-path>` | bundle `register_routes` 自定义路由透传 |
| `WS /v1/realtime` | 按 capability 开放 |

- `/v1/audios*` 与 `/v1/music*` 是 flashcli 扩展，不是 OpenAI 端点。它们属于 host 自有的通用扩展 job API：资格规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §4.1，OpenAPI 契约中这些路径以 `x-flashcli-extension: true` 标记。
- `model` 必须是 FlashHub `namespace/model` id。bundle ref
  （`flashcli-bundle/<name>:<version>` 或 `xym/...:version`）是内部缓存/路由 key，
  对外请求一律拒绝，调用方不需要也不能提供。
- `device_id` 只存在于 flashserver 内部，不出现在推理请求或响应中。仅 loopback 可访问的
  `GET /api/v1/device-info` 会为本机 desktop 的设备信息弹窗返回它。
- `GET /api/v1/access/capabilities` 与 `POST /api/v1/access/check` 仅供本机 desktop
  的数据访问设置使用，且仅 loopback 可访问。POSIX ACL 只能由文件所有者（或 root）修改，
  daemon 无法给自己授权：桌面端以登录用户身份执行 `setfacl`，再调用这两个接口确认运行时
  账户能否读写已授权的路径。`check` 从不写入该路径；路径不存在时返回 `200`，
  `readable: false` 并附带原因。
- 不支持不带 namespace 的短名、用户 alias 和显式 `latest`；请使用 FlashHub
  `namespace/model`。
- 调度器自动准备缺失资产、在内部启停 resident。模型准备/启动过程中网关返回
  `503` + `Retry-After`，不会无限阻塞首个请求。缺失模型会启动后台 preload 并返回
  `503 model_preparing` + `X-Flashcli-Preload-Job`；正在启动的 resident 返回
  `503 model_starting`，`Retry-After` 取剩余启动预算（`1..300` 秒）。
- `503 no_placement` 和 `429 queue_full` 表示调度失败；响应中的 `model` 回显请求的
  model id，child serve endpoint 和 bundle ref 绝不暴露。
- multipart 路由（`audio/transcriptions`、`audio/translations`、`images/edits`、
  `images/variations`、JSON 或 multipart 的 `videos`/`audios`/`music`）从表单读取 `model`，上传体按
  `max_upload_bytes`（默认 256 MiB）限制并缓冲。
- `WS /v1/realtime` 通过 query 参数传 `model`，只有校验、preload、准入都成功后才升级。
  Anthropic `messages`/`count_tokens` 使用相同的 ref 与 capability 规则。
- 标准路由按 capability 门控。其他 `/v1/*` 路径都是 bundle `register_routes` 拥有的
  **custom path**：JSON/multipart body 用 `model` 选择模型；GET/DELETE/HEAD 以及
  body 不带 `model` 的请求用 `?model=<model>`。网关剥离该 query 后原样转发
  method、path、剩余 query、body、SSE 和二进制响应。custom path 不做 capability
  门控，由 bundle 决定路由是否存在。
- `/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*` 由 host 拥有，永远不会作为 custom
  path 转发。已知标准路径的 method 不匹配返回 `405` + `Allow`。不支持 custom
  WebSocket，实时场景使用 `/v1/realtime`。

## 管理（`/api/v1`）

| 分组 | 端点 | 说明 |
|---|---|---|
| 健康 / 版本 | `GET /health`、`GET /api/v1/version` | `/health` 不需要鉴权 |
| 模型 | `GET /api/v1/models`、`POST /api/v1/models/preload`、`POST /api/v1/models/unload`、`POST /api/v1/models/clean` | schema 见 [openapi.yaml](../go/internal/server/openapi.yaml) |
| 模型参数 | `GET/PUT/DELETE /api/v1/models/options` | `serve_options` + 已保存的 host/port，见 [flashserver-desktop.zh-CN.md](flashserver-desktop.zh-CN.md#启动参数与局域网访问) |
| 任务 | `GET /api/v1/jobs/{id}`、`GET /api/v1/jobs/{id}/events`、`POST /api/v1/jobs/{id}/cancel` | preload、install/prepare/setup 的异步任务句柄；模型任务带 `model`，应用任务带 `app`；进度文本使用 model id（绝不使用内部 bundle ref），也通过 `/api/v1/ws` 推送 |
| 系统 | `GET /api/v1/system`、`GET /api/v1/gpu`、`GET /api/v1/gpu/history`、`GET /api/v1/system/history`、`GET /api/v1/resources`、`GET /api/v1/devices`、`GET /api/v1/device-info`、`GET /api/v1/scheduler`、`GET /api/v1/storage` | 遥测、设备盘点/身份与 placement 结果 |
| 日志 | `GET /api/v1/logs`、`GET /api/v1/logs/download` | `?kind=server\|model&model=…&lines=N`；服务日志保留 API 调用和每个任务阶段一行，不记录下载/安装进度 |
| 目录 | `GET /api/v1/catalog`、`GET /api/v1/catalog/tags`、`GET /api/v1/catalog/{namespace}/{model}` | FlashHub 代理；flashserver 内部应用设备过滤，设备未绑定时返回空列表且不回退公共目录 |
| 设置 | `GET /api/v1/settings`、`PATCH /api/v1/settings` | 类型化全局设置；`writable` 列出可写字段（`mirror.enabled`、`scheduler.idle_stop_seconds`、`scheduler.max_loaded`） |
| 数据访问 | `GET /api/v1/access/capabilities`、`POST /api/v1/access/check` | 仅 loopback。返回运行时服务账户以及它对绝对路径的读写能力；POSIX ACL 授权由桌面端以登录用户身份执行，daemon 从不修改权限 |
| 应用 | `GET /api/v1/apps`、`GET /api/v1/apps/installed`、`GET /api/v1/apps/{name}`、`GET .../status`、`POST .../install`、`POST .../prepare`、`POST .../setup`、`DELETE /api/v1/apps/{name}` | 安装/准备/配置应用；应用以 FlashHub name（`name[:version]`）为键；推理一律走 `/v1`；没有应用级启停 |
| 实时 / 界面 | `GET /api/v1/ws`、`GET /`、`GET /docs`、`GET /openapi.yaml` | WebSocket 状态与内置控制台；其中 `models` 快照与 `GET /api/v1/models` 使用同一视图，包含 `preload`、`resident`、`active_requests` |

`POST /api/v1/apps/{name}/prepare`（以及 `install` 的模型阶段）与
`POST /api/v1/models/preload` 使用同一套 preload job/状态：模型在 `/api/v1/models`
中显示 `preload: preloading`，进度就是同一个 preload job，unload/clean 也按“进行中”处理。

网关模型列表来自 FlashHub `/models`（由 flashserver 内部 `device_id` 过滤），再加上本地已 preload/resident 的 model id。FlashHub 返回设备未绑定（`organization_id: 0`）时，catalog 不贡献条目，但本地 preload/resident 的 model id 仍会列出，不回退到公共目录。`model` 必须是列表中的 `namespace/model` id；响应 `model` 回显请求值。详见 [device_identity_spec.zh-CN.md](device_identity_spec.zh-CN.md)。

`GET /api/v1/models` 的模型对象包含 `model`（规范化的对外 model id
`namespace/model:version`）与 `bundle_ref`（解析后的内部 bundle ref，仅用于展示/诊断，
请求不接受该字段），以及 `capabilities` 数组。本地映射身份为
`(model_name, version, device_tag)`：不带版本表示 latest，带版本精确匹配；同一身份只有
一个 active ref，因此列表每个 model+version 只返回一行；`bundle_ref` 是当前路由使用的
ref（别名缓存目标，否则最新的完整缓存 ref）。`repo` 不属于身份或缓存 key。
每行还带 `requested`（最初请求的对外 model id）与 `version_pinned`：重新同步时固定版本
保持原版本，只有不带版本的 id 才会重新解析到当前默认版本。
列表按当前 device tag 过滤；没有 tag 的旧 marker 视为当前设备，其他 device 的缓存会隐藏
但仍占用磁盘，直到按 model id 清理。
`null` 表示 host
不拥有该 serve 条目的路由（script/native 或未知）；`[]` 表示显式关闭 host 推理路由。
响应中的 `loaded` 字段列出 resident 实例，同样以 `model` 标识。应用详情/状态的 `local`
只暴露 `models[].model`；registry 内部保存的 bundle ref 不返回。目录列表的
`model_bundles` 是 FlashHub 提示（bundle ref），不是可执行的 model id。

`GET /api/v1/settings` 是唯一的类型化全局设置文档。`mirror`、`scheduler`、`server`、
`paths` 均为生效值；`PATCH` 可写 `mirror.enabled`、
`scheduler.idle_stop_seconds`（0 表示关闭空闲停止，默认 600 秒）和
`scheduler.max_loaded`（0 表示不限制驻留数量）。设置保存在
`$FLASHCLI_HOME/flashserver/settings.json`，不需要 root 或修改 daemon 配置。
调小 `max_loaded` 不会停止正在运行的模型，从下一次启动开始生效。其他
调度器/服务字段为只读，需要修改 daemon 配置并重启。每模型的 host/port/serve options
仍放在 `/models/options`。

## 设备与 placement

- `GET /api/v1/devices` 返回可见设备：NVIDIA dGPU（`nvidia-smi`）、AMD GPU
  （原生 Linux 的 `amd-smi`/`rocminfo`）、CPU、内存和 cgroup 限制。设备 payload 带
  `kind`（`cuda`/`rocm`/`cpu`）、`vendor`、`accel`、`unified_memory`。AMD WSL 和
  Windows native 不在范围内。
- `GET /api/v1/device-info` 仅允许 loopback，返回设备身份（`device_id`、`gpu_model`、
  source/kind）以及完整的 FlashHub device-report 载荷（含可选的 DMI 硬件 vendor/model/
  serial），供 desktop 设置 → 关于弹窗使用。远程调用返回 `403`；推理请求和响应永不携带
  这些值。
- `GET /api/v1/scheduler` 返回 resident 模型、槽位、队列/预留，以及每个已缓存 serve
  bundle 的 `ResourceRequirement`：匹配的 GPU runtime cell、满足 `gpu_count` 与 VRAM 需求
  （`min_vram_mib + vram_headroom_mib`，或 legacy 6144 MiB 下限）的设备、是否存在 CPU
  runtime，以及无 placement 的原因（`no_compatible_runtime` / `resource_exhausted`）。
- placement 只由 host 决定。bundle 只声明 `min_vram_mib`、可选 `gpu_count` 和可选
  `min_ram_mib`，绝不选择设备。
- 只有在不存在兼容 GPU runtime 时 CPU 才是候选；显存暂时不足不会触发 CPU 回退。

## 缓存模型生命周期

- `POST /api/v1/models/preload` 接收 `{"model":"namespace/model[:version]"}`，准备
  bundle、权重和运行时/venv，不启动 serve。准入检查先读取 bundle manifest：本地已有
  `flashcli-bundle.json` 时直接读取，否则只拉取该文件（不同步 bundle 树），因此
  VRAM/RAM/GPU 数量不满足时会在下载大文件前被拒绝。它是本地优先的：带版本使用该版本的本地
  缓存，不带版本使用本地最新缓存版本（不完整则修复），只有未命中才请求 FlashHub。幂等；运行中
  返回 job，响应和 job 都使用规范化的 model id（`namespace/model:version`）。`force=true` 会重新下载已缓存的
  bundle/权重（桌面 **重新同步** 修复动作），模型 resident 时返回 409。`refresh=true`
  跳过别名缓存重新解析。`repo` 是显式高级操作的**解析 hint**，不属于模型身份或缓存
  key；桌面正常预加载/重新同步不发送。resync 若为同一身份解析出不同 ref，只在旧 ref
  未 loaded/busy/preloading 时替换。解析出的别名会跨重启保留，只有 `refresh=true`、
   device_id 变化、删除别名文件、或卸载/清理对应缓存 ref 时才会重新解析。
- `POST /api/v1/models/unload` 接收 `{"model":"namespace/model"}`，停止 resident 并删除
  bundle、权重、运行时和缓存记录。resident、有 active 请求或仍在 preload 时返回
  `409 model_busy`；`wait_seconds` 等待，`force` 先停止（preload 中则取消任务并等待）。
  仍被其他缓存 bundle ref 引用的共享 bundle/权重/运行时保留。unload 是 local-first：
  ref 来自本地 marker/别名（以及进行中的 preload intent），不会请求 FlashHub；不带版本的
  id 跟随当前别名指向。同时清理指向被删 ref 的别名，下次准备会重新向 FlashHub 解析。
  响应回显 `model`。
- `POST /api/v1/models/clean` 是多模型清理版本：
  `{"models":["namespace/model[:version]", ...]}`；带版本只删除该身份，不带版本删除该
  model name 的所有缓存版本。resident、busy 或 preload 中的 ref 会跳过，但该身份的
  其他 ref/marker 仍会修复；指向被删 ref 的别名会一并清理，查找同样是 local-first、
  不请求 FlashHub。每个结果只返回请求的 `model`
  id，不再返回解析后的 ref 或 `requested_model`。
- `GET/PUT/DELETE /api/v1/models/options` 的 query/body key 与响应均为 `model`。

网关契约在此基础上增加由调度器管理的 resident 启停；见
[flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)。

## 示例

```bash
# 预加载磁盘资产，不启动模型
curl -H 'Content-Type: application/json' \
  -d '{"model":"ibm-granite/granite-4.0-h-350m:1.0.0"}' \
  http://127.0.0.1:8790/api/v1/models/preload

# 读取设置 / 切换国内镜像（scheduler idle stop 与 max_loaded 也可写）
curl http://127.0.0.1:8790/api/v1/settings
curl -X PATCH -H 'Content-Type: application/json' \
  -d '{"mirror":{"enabled":true}}' \
  http://127.0.0.1:8790/api/v1/settings

# 通过网关推理（调度器自动启动 resident）
curl -H 'Content-Type: application/json' \
  -d '{"model":"Qwen/Qwen3-8B:1.0.0",
       "messages":[{"role":"user","content":"Hello"}]}' \
  http://127.0.0.1:8790/v1/chat/completions
```

- 当 `addr` 绑定 `0.0.0.0` 且没有配置 token 时，局域网内其他设备可直接访问 API。

## 清理语义

- **共享缓存**（`~/.flashcli/cache`、`python`、`tools`，以及旧设备或无法识别旧 marker
  的模型缓存）—— `POST /api/v1/storage/clean {"targets":["cache"]}`。
  CLI 的 `flashcli cache clean` 只删除 `cache`/`python`/`tools`：它没有设备身份，
  因此刻意把 `stale_models` 留给 daemon/API。`GET /api/v1/storage` 将该部分模型缓存单独列为
  `stale_models` rollup 行；其字节已包含在 `bundles`/`models`/`runtimes` 中，客户端应单独
  展示且不重复计入总量。`targets:["stale_models"]` 只删除这部分模型数据；仍被当前设备
  引用的资产会保留。
- **模型数据**（Bundle、每个 bundle 的运行时、权重）——
  `POST /api/v1/models/clean {"models":[...]}`（CLI：`flashcli bundle clean`）。仍被其他缓存
  bundle ref 引用的共享权重/运行时保留；两个接口都返回释放字节数。HTTP API 以 model id
  为键并删除该 id 的所有缓存 ref；`flashcli bundle clean <ref>` 仍是缓存内部的 ref 工具，
  不解析 model alias。

磁盘统计和清理路径来自共享的 `host` 层，因此 CLI 与 API 始终一致。幂等性、错误码和
请求/响应结构以 [openapi.yaml](../go/internal/server/openapi.yaml) 为准。
