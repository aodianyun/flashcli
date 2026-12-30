# 设备身份与模型映射

[English](device_identity_spec.md) · **简体中文**

本文定义 flashserver 内部使用的 FlashHub 设备身份，以及对外模型 ID 的映射规则。设备身份不会发送给 FlashHub 客户端；本机 desktop 可通过仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口读取。

## 1. 两个不同概念

| 名称 | 可见性 | 用途 |
|---|---|---|
| `device_uuid` | 仅内部 | 稳定主机身份原料，不发送给 FlashHub |
| `device_id` | 仅内部；仅本机 desktop 可读 | 不透明的 `flc_...`，用于 `/devices/{id}` 与模型 catalog 的 `device_id` 查询；只由仅 loopback 可访问的 `GET /api/v1/device-info` 返回 |
| `gpu_uuid` | 仅内部 | 物理 GPU 身份，参与 device_id 哈希 |
| `gpu_model` | 会上报 | 规范化 GPU 型号，如 `sm89-cu130-linux-x86_64`（NVIDIA）或 `gfx1151-rocm102-linux-x86_64`（AMD） |
| `hardware` | 会上报；仅本机 desktop 可读 | 原始 DMI vendor/model/serial，交给 FlashHub 归一；只由仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口返回（不会出现在推理请求/响应中） |
| `license_code` | 会上报；仅本机 desktop 可读 | 可选的 FlashHub License 码，来自本机配置；只由仅 loopback 可访问的诊断接口返回，不会出现在推理请求/响应中 |

外部客户端不发送 `device_id`。本机 desktop 可通过仅 loopback 可访问的 `GET /api/v1/device-info` 诊断接口读取；OpenAI 客户端及其他远程调用方不会收到。只有 flashserver 访问 FlashHub。

## 2. device_id 生成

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

无稳定 GPU UUID 的集成/统一内存 GPU（如 AMD APU 或其他统一内存 SoC）：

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

规范化是哈希契约的一部分：

- `device_uuid`：去首尾空白、去外层花括号、去 CR/LF、转小写。
- `device_uuid_source`：去首尾空白、转小写。
- `gpu_model`：去首尾空白、转小写，去掉结尾 `-pyNNN`。因此只改 Python ABI 不改变 device_id。
- `cpu_model`：去首尾空白、转小写，连续空白压缩为一个空格。
- GPU UUID：去首尾空白、去外层花括号、去 CR/LF、转小写、去重、排序。

不同身份类型实际参与哈希的信息不同：

- `kind=gpu`：host UUID 及 source、规范化 `gpu_model`、GPU UUID 集合。`gpu_model` 的组成包含计算架构（SM/gfx）、运行时 tag（CUDA/ROCm）、OS 和 CPU 架构，任一项变化都会改变 ID。CPU 型号、hostname、硬件 DMI、`license_code` 不在该哈希中。
- `kind=gpu-integrated`：host UUID 及 source、规范化 `gpu_model`、规范化 CPU 型号；CPU 型号变化会改变 ID。
- `kind=cpu`：host UUID 及 source、规范化 CPU 型号；CPU 型号变化会改变 ID。

ID 为 36 字符（`flc_` + 32 hex），满足 FlashHub 的 `^[A-Za-z0-9_-]{8,64}$`。

flashserver 在进程启动时解析一次 ID 并在该进程内缓存；硬件事实变化后需重启 daemon。Windows 管理的 WSL 使用注入 service 环境的 ID，更换 GPU 或主机硬件后需重新运行 setup 刷新该值。

## 3. 输入优先级

```text
0. FLASHCLI_DEVICE_ID（最终覆盖，校验格式，不持久化）
1. SMBIOS system UUID
2. Windows MachineGuid / Linux machine-id / macOS IOPlatformUUID
3. 没有 host UUID 时：GPU 主机仍以空的 `device_uuid_source` / `device_uuid` 字段和 GPU UUID 集合派生 `kind=gpu`；仅 CPU 主机没有稳定身份
4. unavailable（无 device_id 的目录）
```

`FLASHCLI_DEVICE_ID` 只覆盖最终 ID，不改变 `device_uuid` 定义。

## 4. 多卡

使用全部物理 GPU UUID：

- 去首尾空白和花括号、去 CR/LF、统一小写
- 去重
- 按 UUID 排序，不按 index
- 使用父 GPU UUID，不使用 MIG instance UUID

增加、移除、更换 GPU 都会改变 `device_id`。这是有意设计：身份代表主机 GPU 集合。AMD 从 sysfs 读取 `unique_id`（`/sys/class/drm/card*/device/unique_id`）；`0x0`、`GPU-XX`（部分驱动会掩码）等占位值不是稳定 UUID，APU 没有稳定 UUID 时走上面的 `gpu-integrated` 派生。Intel 核显没有稳定单卡 UUID，使用 `gpu-integrated` 派生，其规范化 `gpu_model` 为 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md) 定义的硬件/运行时环境 key（例如 `xelp-ze-windows-x86_64`）。

## 5. 仅 CPU

派生子哈希时 `gpu_model` 与 `gpu_uuids` 为空。上报 FlashHub 时仍发送 `gpu_model`，值为 CPU 运行时 key `cpu-<os>-<arch>`（例如 `cpu-linux-x86_64`），而不是 CPU 商品名。`device_uuid` 与 `cpu_model` 参与哈希；上报值不影响派生出的 device_id。没有稳定 device UUID 时返回不可用，不生成随机 ID，也不用 hostname/MAC 兜底。

CPU 型号来自共享 `cpustat` 探针的平台适配器：Linux 读取 `/proc/cpuinfo`；Windows 使用 `PROCESSOR_IDENTIFIER`，缺失时回退到 `Win32_Processor.Name`。因此原生 Windows 的仅 CPU 主机也能派生并上报身份，包括 `license_code`。macOS 没有 CPU 型号来源，仅 CPU 主机仍报告身份不可用（不会回退到 hostname/MAC）。

## 6. Windows 管理 WSL

Windows 负责主机事实并计算最终 ID：

```text
Windows installer/launcher
  -> 读取 SMBIOS UUID + GPU facts（linux runtime cell key + 物理 GPU UUID）
  -> 计算 device_id
  -> 读取 Windows DMI vendor/model/serial
  -> 写入 WSL service unit 环境 FLASHCLI_DEVICE_ID 与
     FLASHCLI_HARDWARE_{VENDOR,MODEL,SERIAL}
```

在独立 GPU 路径上，GPU 分量与 WSL 上报的规范化 runtime cell key 一致（`sm<cap>-cu<tag>-linux-<arch>`）；当两边能读到同一 host UUID 与 GPU UUID 集合时，哈希输入与直连 WSL 相同。Windows setup 与原生 flashserver 使用同一套共享主机事实装配（目标指向 Linux runtime cell）：传入 host UUID、CPU 型号、Linux runtime GPU key、物理 GPU UUID 和集成 GPU 标志。仅 CPU 的 WSL 主机中，Windows 使用 `PROCESSOR_IDENTIFIER` / Win32 处理器名称，Linux 使用 `/proc/cpuinfo`，因此 Windows 注入 ID 可能与 WSL 本地派生 ID 不同；有注入值时以注入值为准。

WSL 自身的 `/sys/class/dmi/id/*` 是虚拟机 DMI，不是 Windows 主机。Linux 侧优先使用注入的 `FLASHCLI_HARDWARE_*`；直连 WSL/原生 Linux 才读取本机 DMI。

flashserver 直接使用注入值，不再重算。删除并重装 WSL 发行版后 ID 不变。该 ID 是 service 环境值，不是 device_id 文件。更换 GPU 或主机硬件后需重新运行 setup，让注入值跟随新事实；无法推导时 unit 不写该变量，由 WSL 本地推导。

## 7. 直连 WSL（无 desktop）

没有注入 `FLASHCLI_DEVICE_ID` 时，flashserver 使用 WSL 本地事实：优先 SMBIOS，其次 `/etc/machine-id`，再次 GPU UUID。删除 WSL 发行版可能改变身份，这是直连 WSL 的已知限制。

## 8. 出站行为

- 启动：异步 `PUT /api/v1/devices/{device_id}`，上报运行时 key（`gpu_model`：GPU 运行时 key，纯 CPU 为 `cpu-<os>-<arch>`）、`device_name`、`cli_version`、可选的 `license_code`，以及可选的原始 DMI `hardware: {vendor, model, serial}`。vendor 与 model 必须成对；serial 可选。FlashHub 负责归一 DMI，并按有效 `license_code`、整机型号、GPU 标签的顺序匹配运行时分组；`serial` 不参与归属。有效 License 优先绑定到其运行时分组。失效、已作废或已绑定其他设备的 License 会返回 HTTP 400。
- 每次跳过的上报都会带原因写日志（catalog 未配置，或无法解析设备身份），不会被静默丢弃。失败的 PUT 在首次尝试后最多重试 3 次（共 4 次尝试），采用 1s、2s、4s 指数退避；每次尝试仍受 `PutDevice` 自身的 8s 超时约束。若生效的 `license_code` 已变化（新设置已经触发自己的上报）或上下文被取消，等待中的重试会放弃。最终失败会记录尝试次数；上报不阻塞网关，也不会让设置 PATCH 失败。
- `license_code` 的生效优先级：运行时设置覆盖（通过 `PATCH /api/v1/settings` 的 `flashhub.license_code`，桌面设置也使用它）> flashserver 配置的 `license_code`（由 `flashserver --license-code` 或 `flashserver-setup --license-code` 写入）> `FLASHCLI_LICENSE_CODE`。运行时覆盖保存在 `$FLASHCLI_HOME/flashserver/settings.json`（权限 0600），保存后触发一次异步重新上报；PATCH 在上传结束前就返回，因此上传失败只能在 flashserver 日志中看到。空字符串会显式清除并遮蔽配置/环境变量值。只发送 `license_code` 字段（不发送旧的 `license` 字段）；空值会去除空白后省略。未提供新码时，repair/升级会保留配置中已有的值。`GET /api/v1/settings` 只返回 `flashhub.license_code_set` 和 `license_code_masked`；完整 License 仍只出现在仅 loopback 可访问的设备信息载荷中。
- GPU 探测拿不到真实型号时，不把内部占位值 `unknown` 作为 `gpu_model` 上报；仍可通过 `license_code` 或 `hardware` 绑定。
- 目录：`GET /api/v1/models/{namespace}/{model}?device_id=<id>`（可再加 `version`/`repo`）；无 ID 时不带该参数。FlashHub 返回设备未绑定（`organization_id: 0`）时模型列表为空，不回退到公共目录。
- 上报是异步的；成功、跳过、重试、放弃和最终失败都会写日志，上报失败不阻塞网关。
- 错误/日志里的 FlashHub URL 会脱敏内部 `device_id`（`device_id=redacted`、`/devices/redacted`）；推理响应永不返回。只有仅 loopback 可访问的 `GET /api/v1/device-info` 会为本机 desktop 的设备信息弹窗返回 `device_id` 以及完整的 device-report 载荷（含可选的 License 码和 DMI 硬件字段）。
- device_id 变化时清空模型 alias 缓存。

## 9. 模型映射

请求 `model` 使用 FlashHub model id：

| 请求 `model` | 行为 |
|---|---|
| `namespace/model[:version]` | 通过 FlashHub catalog（`GET /api/v1/catalog/{namespace}/{model}`）解析 |
| 多发布 | catalog 选 canonical 发布；显式 `repo` hint 只影响本次解析，不属于模型身份或缓存 key |
| 不存在 | `404 model_not_found` |
| 无法解析/非 bundle | `422 model_not_resolvable` |
| 上游不可用 | `503 catalog_unavailable` |
| 完整 bundle ref | 拒绝；bundle ref 只在内部使用 |

响应 `model` 回显请求的 model id。解析后的 bundle ref 用于 cache、scheduler、resident、lease 和 preload；它不能作为输入，也不会出现在响应头中。模型列表 payload（`GET /api/v1/models` 与 `/api/v1/ws` 的 `models` 快照）只以展示字段 `bundle_ref` 暴露。

本地映射为 `(model_name, model_version, device_tag) -> bundle_ref`。不带版本的请求取 latest，带版本为精确匹配；`/api/v1/models` 每个身份返回一行规范化的 `namespace/model:version`。`repo`/`X-Flashcli-Repo` 是显式高级操作的解析 hint，绝不产生同一身份的第二个映射；桌面正常预加载/重新同步不发送。

## 10. 缓存

网关与应用安装共用同一个解析器和 alias 缓存：`$FLASHCLI_HOME/flashserver/model-aliases.json`。只有 flashserver 解析 model id，因此只有 daemon 推导 `device_id`（或使用 `FLASHCLI_DEVICE_ID`）并限定缓存作用域；拿不到 device id 时禁用缓存，而不是复用没有设备作用域的条目。CLI 基于 bundle ref、不解析 model id，也不读写该缓存。alias 缓存不是设备身份，可安全删除；它只存不可逆的 device tag，不存 device_id。缓存 key 为规范化 model name + version + device tag；repo hint 只用于诊断，不参与 key；device_id 变化时失效。没有 device tag 的旧 alias 文件会被接受一次，并在下次保存时写入当前 tag；不同且非空的 tag 仍会使其失效。别名会跨重启保留；`namespace/model` 会一直解析到已存储的 bundle ref，直到显式 `refresh=true`（桌面重新同步选项）、device_id 变化、删除别名文件，或卸载/清理对应缓存 ref（两者都会清掉指向被删 ref 的别名）。一个 model version 只有一个 active bundle ref；`GET /api/v1/models` 每个 `(model_name, version)` 返回一行规范化结果；clean 带版本只删该版本，不带版本删该 model 的所有版本；resync 可以替换同一身份的 ref。列表按当前 device tag 过滤；没有 tag 的旧 marker 视为当前设备，其他 device 的缓存会保留在磁盘上，直到按 model id 清理。

## 11. 从旧版本升级

flashcli/flashserver 升级不会重新下载或让现有缓存整体过期。`bundles/`、`models/`、`runtimes/` 原地保留，按需惰性规范化：

- 当前版本写入的 marker（`model_name`、`model_version`、`device_tag`）直接使用，离线也可用。
- 缺少这些字段的旧 marker 会从记录的 `model_id`/`model_ids` 或 alias 缓存规范化，随后列出并复用，不触发网络下载；下一次成功 pull 会重写 marker。
- 无法识别的旧 marker 不会伪装成模型行；它进入 `stale_models` 存储 rollup，并由 `cache clean`/`stale_models`、`flashcli bundle clean --all` 或 orphan 清理删除。
- 其他 device tag 的缓存对当前设备隐藏，计入 `stale_models`，并由同一缓存清理目标删除；仍被当前设备引用的共享资产保留。派生运行时缓存（`models/derived/`）不会被共享缓存 clean 删除；它们可由模型 clean、定向 `bundle clean --runtime-cache` / API `parts: ["runtime_cache"]` 或 `bundle clean --all` 清理；`flashcli bundle clean --orphans` 也会在 marker 消失后清理它们。

只有显式 preload/run 未命中或 resync（`refresh=true`）才会向 FlashHub 请求新解析。满足 bundle readiness 的完整缓存在升级后仍可离线工作。
