# 设备身份与模型映射

[English](device_identity_spec.md) · **简体中文**

本文定义 flashserver 内部使用的 FlashHub 设备身份，以及对外模型 ID 的映射规则。设备身份不会发送给 FlashHub 客户端；本机 desktop 可通过仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口读取。

## 1. 标识

| 名称 | 可见性 | 用途 |
|---|---|---|
| `device_id` | 仅内部；仅本机 desktop 可读 | 持久化的不透明安装身份 `flc_...`，用于 `/devices/{id}` 与模型 catalog 的 `device_id` 查询；只由仅 loopback 可访问的 `GET /api/v1/device-info` 返回 |
| `device_uuid` | 仅内部 | 稳定主机身份原料，只用于首次旧版 v1 派生和主机事实，永不发送给 FlashHub |
| `gpu_uuid` | 仅内部 | 物理 GPU UUID 集合，只用于首次旧版 v1 派生，永不发送给 FlashHub |
| `gpu_model` | 会上报 | 当前规范化 GPU/运行时 key，如 `sm89-cu130-linux-x86_64`（NVIDIA）、`gfx1151-rocm102-linux-x86_64`（AMD）、`xelp-ze-windows-x86_64`（Windows 原生 Intel）或 `xelp-ze-linux-x86_64`（Windows+WSL Intel） |
| `hardware` | 会上报；仅本机 desktop 可读 | 原始 DMI vendor/model/serial，交给 FlashHub 归一；只由仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口返回（不会出现在推理请求/响应中） |
| `license_code` | 会上报；仅本机 desktop 可读 | 可选的 FlashHub License 码，来自本机配置；只由仅 loopback 可访问的诊断接口返回，不会出现在推理请求/响应中 |

外部客户端不发送 `device_id`。本机 desktop 可通过仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口读取；OpenAI 客户端及其他远程调用方不会收到。只有 flashserver 访问 FlashHub。

## 2. 持久化身份存储

`device_id` 是持久化的安装状态，不是当前环境的实时哈希。格式为 `flc_` + 32 位 hex，满足 FlashHub 的 `^[A-Za-z0-9_-]{8,64}$`。

存储文件是带自身 schema 版本（不是应用版本）的小型 JSON：

```json
{
  "version": 1,
  "device_id": "flc_...",
  "source": "legacy-v1 | random-fallback | migrated-old-daemon | migrated-unit-env | manual-refresh"
}
```

旧版本会把同样的显式刷新来源写成 `manual-reset`；它与其他来源一样按已存储的 source 读取。文件权限为 `0600`，通过临时文件 + fsync + rename 原子写入，同一路径通过进程内互斥锁和跨进程锁只初始化一次；并发初始化时后到者重新读取已生成结果，不会产生第二个 ID。

路径（每个主机安装环境只有一份身份）：

| 场景 | 存储路径 |
|---|---|
| 原生 Windows | `%LOCALAPPDATA%\flashcli-desktop\device-id` |
| Windows + WSL | 同一份 Windows 侧文件；Windows setup/Agent 将其值注入 WSL service unit |
| 原生 Linux systemd | `$FLASHCLI_HOME/flashserver/device-id`（默认 `/var/lib/flashserver/.flashcli/flashserver/device-id`） |
| 原生 Linux 手工安装 | `~/.flashcli/flashserver/device-id` 或 `$FLASHCLI_HOME/flashserver/device-id` |
| 直接 WSL（无 Windows 注入） | WSL 内 `$FLASHCLI_HOME/flashserver/device-id` |

- 普通升级、repair、重启和未 purge 的卸载保留该文件。
- 显式模型/数据 purge 删除该文件；之后重新安装会重新初始化（环境不变时得到相同的旧版派生值；环境变化时可能一次性得到新值，之后保持不变）。
- 文件存在但损坏、版本不支持或无法读取时按错误处理并提示诊断，绝不静默重新生成。

## 3. 解析与首次初始化

```text
0. FLASHCLI_DEVICE_ID（显式最终覆盖，校验格式，不持久化）
1. 已存在且有效的持久化文件（永不重算）
2. 文件缺失时一次性初始化：
   a. 升级时捕获到的实际旧 ID，否则
   b. 用当前环境执行冻结的旧版 v1 派生，否则
   c. 密码学随机生成 flc_... 兜底
```

`FLASHCLI_DEVICE_ID` 只覆盖最终 ID，不创建或改写持久化文件。该覆盖存在时拒绝手动刷新。

首次初始化优先捕获实际旧 ID，避免升级瞬间变化身份：

- 原生 Windows/Linux setup 在存在既有配置时、停止旧 daemon 前调用 loopback `GET /api/v1/device-info`。旧进程内存中持有它启动时解析的 ID，即使之后环境变了也仍返回原值；全新安装（无配置）不会查询无关的 loopback 服务。
- Windows 管理 WSL setup 在替换 unit 前读取现有 unit 的 `Environment=FLASHCLI_DEVICE_ID=...`，写入 Windows 侧持久化文件。
- 无法取得旧 ID 时（例如旧 daemon 从未运行/已经停止且没有 unit 注入），才用冻结旧版 v1 算法按当前环境计算一次；失败则随机生成。全新安装在第 (a) 步无值后同样按 v1 → 随机兜底初始化。
- 文件存在后，GPU/驱动/运行时/CPU/OS 变化、重启、升级和 WSL 重建都不会重算或替换 `device_id`；只有上报字段继续跟随当前环境。显式手动刷新（§7）会用同一冻结算法预计算候选值，仅在候选值与已存值不同时才替换文件。

## 4. 旧版 v1 派生（初始化与显式刷新）

旧版 v1 material 为迁移和全新安装兼容而冻结；已有持久化文件时不会自动执行。显式刷新会对当前环境计算同一派生并在确认后应用变化结果，预览阶段不写入。

GPU 主机：

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=gpu\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "gpu_model=" + normalized_gpu_model + "\n" +
  "gpu_uuids=" + sorted(physical_gpu_uuids).join(",")
)[:16])
```

无稳定单卡 UUID 的集成/统一内存 GPU：

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=gpu-integrated\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "gpu_model=" + normalized_gpu_model + "\n" +
  "cpu_model=" + normalized_cpu_model
)[:16])
```

仅 CPU：

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=cpu\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "cpu_model=" + normalized_cpu_model
)[:16])
```

规范化：`device_uuid` 去首尾空白、去外层花括号和 CR/LF 并转小写；`device_uuid_source` 去空白转小写；`gpu_model` 去空白转小写并去掉结尾 `-pyNNN`；`cpu_model` 去空白、转小写并压缩连续空白；GPU UUID 去空白/花括号/CR/LF、转小写、去重并排序。Intel 核显使用 `gpu-integrated` 路径，`gpu_model` 为 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md) 定义的硬件/运行时 key。

派生可能失败（例如没有 UUID 且未标记 integrated 的 GPU、只有 GPU UUID 没有 model，或 CPU-only 主机缺少 host UUID/CPU model）。首次初始化失败时回退为随机 `flc_...`；已有持久化身份在当前事实无法再派生时仍可正常使用。

## 5. 硬件与运行时事实

每次设备上报和诊断响应仍通过共享适配器采集当前事实，但不再改变 `device_id`：

- 旧版 v1 派生使用的 host UUID 来源：SMBIOS system UUID，其次 Windows MachineGuid / Linux machine-id / macOS IOPlatformUUID。
- CPU 型号来自共享 `cpustat`（Linux `/proc/cpuinfo`；Windows `PROCESSOR_IDENTIFIER`，回退 `Win32_Processor.Name`）。
- GPU 盘点、runtime 能力和 `gpu_model` 遵循统一 GPU 快照（NVIDIA/AMD/Intel/CPU）。增删更换 GPU 只改变上报事实，不改变持久化 ID。
- 上报给 FlashHub 的 `gpu_model` 是当前 runtime key；纯 CPU 主机上报 `cpu-<os>-<arch>`。DMI `hardware` 与 `license_code` 独立上报。

FlashHub 可在同一 `device_id` 下根据上报字段识别硬件变化；本地身份和模型缓存作用域保持稳定。

## 6. Windows 管理 WSL

Windows 侧持有该 Windows 主机的唯一身份：

```text
Windows installer/Agent
  -> 读取/创建 %LOCALAPPDATA%\flashcli-desktop\device-id
  -> 注入 WSL service unit:
     Environment=FLASHCLI_DEVICE_ID=<id>
     FLASHCLI_HARDWARE_{VENDOR,MODEL,SERIAL}
```

- WSL 服务直接使用注入值，不再创建第二份身份；它是 Windows+WSL 的唯一身份来源。
- 删除/重装 WSL 发行版、重跑 setup、或保留 Windows 状态时在原生 Windows 与 WSL 之间切换，都复用同一个 ID。
- 从旧 WSL 安装升级时先把现有 unit 的值迁移到 Windows 持久化文件；若 Windows 文件已存在则以文件为准并重新注入新 unit。
- 注入的 `FLASHCLI_HARDWARE_*` 优先于 WSL 虚拟机自身的 `/sys/class/dmi/id/*`。
- 没有 Windows setup 的直接 WSL 没有注入，使用 WSL 内本地 Linux 存储。

## 7. 手动刷新

只有显式刷新可能更换 `device_id`，并且只有当前环境派生出的身份与已存储身份不同时才会更换：

```text
flashserver-setup refresh-device-id --preview
flashserver-setup refresh-device-id --yes
# 也接受：flashserver-setup --refresh-device-id --yes
```

- 刷新使用与首次初始化相同的事实，对当前环境执行冻结的旧版 v1 派生（§4）：原生 Linux 与原生 Windows 使用本机 host facts；Windows 管理的 WSL 使用 Linux 目标 facts（`linux-<arch>` 对应的 `gpu_model` 加上 Windows host facts）。绝不生成随机替换 ID。
- 预览只计算候选值，不写持久化文件、不修改 WSL unit、不删除 alias 缓存、不重启任何服务。应用时比较派生值与已存值：相同时全部跳过（不写文件/unit、不删 alias 缓存、不重启）并报告未变化；不同时必须显式确认（`--yes`），原子替换持久化文件并写派生值和 `source: "manual-refresh"`，删除 alias 缓存，重启后触发重新上报。派生或存储错误不会修改任何状态。
- `FLASHCLI_DEVICE_ID` 存在时拒绝执行。
- 原生 Windows：替换 Windows 文件，仅通过 Agent 重启 `flashserver.exe`。
- Windows + WSL：替换 Windows 文件，重写 WSL unit 的 `FLASHCLI_DEVICE_ID`，在 WSL 内执行 `systemctl daemon-reload`，仅重启 `flashserver.service`；不重启或终止 WSL 发行版。
- 原生 Linux：替换 `$FLASHCLI_HOME/flashserver/device-id`，保持服务账号属主，删除 alias 缓存，仅重启 `flashserver.service`；unit 未变化，无需 `daemon-reload`。
- 本地 Agent 通过同一 setup 路径暴露预览（`GET /v1/runtime/refresh-device-id` -> `{"changed":bool}`）和应用（`POST /v1/runtime/refresh-device-id`）；setup 报告未变化时应用跳过适配器重启。桌面端设备信息对话框的 **刷新设备 ID** 操作先调用预览：未变化时直接完成并提示，发生变化时弹出注意事项并仅在用户确认后应用。Agent 刷新时绝不重启 WSL。
- 发生变化的刷新会产生新的 FlashHub 设备身份，license/运行时组绑定可能需要重新应用；已有模型缓存 marker 仍带旧 `device_tag`，会进入 `stale_models`，直到重新 preload/resync 或清理。

## 8. 直接 WSL

没有注入 `FLASHCLI_DEVICE_ID` 时，WSL 内的 Linux flashserver 在 `$FLASHCLI_HOME/flashserver/device-id` 创建并读取自己的持久化身份。它与原生 Linux 遵循相同的持久化和显式刷新规则。

## 9. 出站行为

- 启动：异步 `PUT /api/v1/devices/{device_id}`，上报当前 runtime key（`gpu_model`：GPU 运行时 key，纯 CPU 为 `cpu-<os>-<arch>`）、`device_name`、`cli_version`、可选的 `license_code`，以及可选的原始 DMI `hardware: {vendor, model, serial}`。vendor 与 model 必须成对；serial 可选。FlashHub 负责归一 DMI，并按有效 `license_code`、整机型号、GPU 标签的顺序匹配运行时分组；`serial` 不参与归属。有效 License 优先绑定到其运行时分组。失效、已作废或已绑定其他设备的 License 会返回 HTTP 400。
- 每次跳过的上报都会带原因写日志（catalog 未配置，或设备身份存储无法读取/不可用），不会被静默丢弃。失败的 PUT 在首次尝试后最多重试 3 次（共 4 次尝试），采用 1s、2s、4s 指数退避；每次尝试仍受 `PutDevice` 自身的 8s 超时约束。若生效的 `license_code` 已变化（新设置已经触发自己的上报）或上下文被取消，等待中的重试会放弃。最终失败会记录尝试次数；上报不阻塞网关，也不会让设置 PATCH 失败。
- `license_code` 的生效优先级：运行时设置覆盖（通过 `PATCH /api/v1/settings` 的 `flashhub.license_code`，桌面设置也使用它）> flashserver 配置的 `license_code`（由 `flashserver --license-code` 或 `flashserver-setup --license-code` 写入）> `FLASHCLI_LICENSE_CODE`。运行时覆盖保存在 `$FLASHCLI_HOME/flashserver/settings.json`（权限 0600），保存后触发一次异步重新上报；PATCH 在上传结束前就返回，因此上传失败只能在 flashserver 日志中看到。空字符串会显式清除并遮蔽配置/环境变量值。只发送 `license_code` 字段（不发送旧的 `license` 字段）；空值会去除空白后省略。未提供新码时，repair/升级会保留配置中已有的值。`GET /api/v1/settings` 只返回 `flashhub.license_code_set` 和 `license_code_masked`；完整 License 仍只出现在仅 loopback 可访问的设备信息载荷中。
- GPU 探测拿不到真实型号时，不把内部占位值 `unknown` 作为 `gpu_model` 上报；仍可通过 `license_code` 或 `hardware` 绑定。
- 目录：`GET /api/v1/models/{namespace}/{model}?device_id=<id>`（可再加 `version`/`repo`）；无 ID 时不带该参数。FlashHub 返回设备未绑定（`organization_id: 0`）时模型列表为空，不回退到公共目录。
- 上报是异步的；成功、跳过、重试、放弃和最终失败都会写日志，上报失败不阻塞网关，也不影响本地已缓存模型的解析和推理。
- 错误/日志里的 FlashHub URL 会脱敏内部 `device_id`（`device_id=redacted`、`/devices/redacted`）；推理响应永不返回。只有仅 loopback 可访问的 `GET /api/v1/device-info` 会返回 `device_id` 以及完整的 device-report 载荷；诊断响应还暴露 `device_id_source`（`configured | env | persisted`）和 `device_id_origin`（存储的 source、`configured` 或 `env`）。
- 只有派生值发生变化的显式刷新会改变 `device_id`；环境变化本身不会使 alias 缓存失效或隐藏模型缓存。

## 10. 模型映射

请求 `model` 使用 FlashHub model id：

| 请求 `model` | 行为 |
|---|---|
| `namespace/model[:version]` | 本地优先：先查设备级别名缓存或已缓存 marker（带版本精确匹配，不带版本取最新缓存版本），否则通过 FlashHub catalog（`GET /api/v1/catalog/{namespace}/{model}`）解析 |
| 多发布 | catalog 选 canonical 发布；显式 `repo` hint 只影响本次解析，不属于模型身份或缓存 key |
| 不存在 | `404 model_not_found` |
| 无法解析/非 bundle | `422 model_not_resolvable` |
| 上游不可用 | `503 catalog_unavailable` |
| 完整 bundle ref | 拒绝；bundle ref 只在内部使用 |

响应 `model` 回显请求的 model id。解析后的 bundle ref 用于 cache、scheduler、resident、lease 和 preload；它不能作为输入，也不会出现在响应头中。模型列表 payload（`GET /api/v1/models` 与 `/api/v1/ws` 的 `models` 快照）只以展示字段 `bundle_ref` 暴露。

本地映射为 `(model_name, model_version, device_tag) -> bundle_ref`。不带版本的请求取 latest，带版本为精确匹配；`/api/v1/models` 每个身份返回一行规范化的 `namespace/model:version`。`repo`/`X-Flashcli-Repo` 是显式高级操作的解析 hint，绝不产生同一身份的第二个映射；桌面正常预加载/重新同步不发送。网关与管理接口解析均为本地优先：先查设备级别名缓存，再查当前设备已缓存的 bundle marker（带版本精确匹配，不带版本取最新缓存版本），只有真正未命中或显式 resync 才请求 FlashHub 目录。设备上报失败、设备未绑定或目录不可用都不会使本地已缓存模型不可用。

## 11. 缓存

网关与应用安装共用同一个解析器和 alias 缓存：`$FLASHCLI_HOME/flashserver/model-aliases.json`。只有 flashserver 解析 model id，因此只有 daemon 从持久化存储（或 `FLASHCLI_DEVICE_ID`）解析 `device_id` 并限定缓存作用域；拿不到身份时禁用缓存和按设备过滤的 marker 解析，而不是复用没有设备作用域的条目，并按目录解析或报告目录错误。CLI 基于 bundle ref、不解析 model id，也不读写该缓存。alias 缓存不是设备身份，可安全删除；它只存不可逆的 device tag，不存 device_id。alias 文件按 device tag 限定作用域，每条记录以请求形式为 key（不带版本的 `namespace/model` 解析游标，或固定的 `namespace/model:version`），而其存储的 `model_name`、`version` 和 bundle ref 始终是具体且带版本的；本地 bundle marker 和 preload 记录同样始终带版本。因此不带版本的 alias 只是“请求形式 → 具体版本”的映射，不是不带版本的模型缓存。repo hint 只用于诊断，不参与 key；只有发生变化的显式刷新 device_id 才会使其失效。没有 device tag 的旧 alias 文件会被接受一次，并在下次保存时写入当前 tag；不同且非空的 tag 仍会使其失效。别名会跨重启保留；`namespace/model` 会一直解析到已存储的 bundle ref，直到显式 `refresh=true`（桌面重新同步选项）、发生变化的显式刷新 device_id、删除别名文件，或卸载/清理对应缓存 ref（两者都会清掉指向被删 ref 的别名）。一个 model version 只有一个 active bundle ref；`GET /api/v1/models` 每个 `(model_name, version)` 返回一行规范化结果；clean 带版本只删该版本，不带版本删该 model 的所有版本；resync 可以替换同一身份的 ref。列表按当前 device tag 过滤；没有 tag 的旧 marker 视为当前设备，其他 device 的缓存会保留在磁盘上，直到按 model id 清理。

## 12. 从旧版本升级

flashcli/flashserver 升级不会重新下载或让现有缓存整体过期，也不会更换设备身份。`bundles/`、`models/`、`runtimes/` 原地保留，按需惰性规范化：

- 没有持久化文件时的首次运行优先使用实际旧 daemon/WSL unit 的 ID，否则用旧版 v1 派生，否则随机兜底（见 §3）。普通升级、repair、非 purge 卸载保留持久化文件；显式 purge 才删除。
- 当前版本写入的 marker（`model_name`、`model_version`、`device_tag`）直接使用，离线也可用。
- 缺少这些字段的旧 marker 会从记录的 `model_id`/`model_ids` 或 alias 缓存规范化，随后列出并复用，不触发网络下载；下一次成功 pull 会重写 marker。
- 无法识别的旧 marker 不会伪装成模型行；它进入 `stale_models` 存储 rollup，并由 `cache clean`/`stale_models`、`flashcli bundle clean --all` 或 orphan 清理删除。
- 其他 device tag 的缓存（例如发生变化的显式刷新 device_id 后）对当前设备隐藏，计入 `stale_models`，并由同一缓存清理目标删除；仍被当前设备引用的共享资产保留。派生运行时缓存（`models/derived/`）不会被共享缓存 clean 删除；它们可由模型 clean、定向 `bundle clean --runtime-cache` / API `parts: ["runtime_cache"]` 或 `bundle clean --all` 清理；`flashcli bundle clean --orphans` 也会在 marker 消失后清理它们。

只有显式 preload/run 未命中或 resync（`refresh=true`）才会向 FlashHub 请求新解析。满足 bundle readiness 的完整缓存在升级后仍可离线工作。
