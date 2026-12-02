# 设备身份与模型映射

<p align="right"><a href="device_identity_spec.md">English</a> · <strong>简体中文</strong></p>

本文定义 flashserver 内部使用的 FlashHub 设备身份，以及对外模型 ID 的映射规则。设备身份不暴露给客户端。

## 1. 两个不同概念

| 名称 | 可见性 | 用途 |
|---|---|---|
| `device_uuid` | 仅内部 | 稳定主机身份原料，不发送给 FlashHub |
| `device_id` | 仅内部 | 不透明的 `flc_...`，用于 `/devices/{id}` 与 `/models?device_id=` |
| `gpu_uuid` | 仅内部 | 物理 GPU 身份，参与 device_id 哈希 |
| `gpu_model` | 会上报 | 规范化 GPU 型号，如 `sm89-cu130-linux-x86_64` |

外部客户端不发送、也不接收 `device_id`。desktop 和 OpenAI 客户端只访问 flashserver；只有 flashserver 访问 FlashHub。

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

`normalized_gpu_model` 去掉结尾 `-pyNNN`。只改 Python ABI 不改变 device_id；CUDA、平台、架构、compute capability、GPU UUID 集合、device UUID、CPU 型号变化都会改变。

ID 为 36 字符（`flc_` + 32 hex），满足 FlashHub 的 `^[A-Za-z0-9_-]{8,64}$`。

## 3. 输入优先级

```text
0. FLASHCLI_DEVICE_ID（最终覆盖，校验格式，不持久化）
1. SMBIOS system UUID
2. Windows MachineGuid / Linux machine-id / macOS IOPlatformUUID
3. GPU UUID 集合（没有 host UUID 的 GPU 主机）
4. unavailable（无 device_id 的目录）
```

`FLASHCLI_DEVICE_ID` 只覆盖最终 ID，不改变 `device_uuid` 定义。

## 4. 多卡

使用全部物理 GPU UUID：

- 去空白、统一大小写
- 去重
- 按 UUID 排序，不按 index
- 使用父 GPU UUID，不使用 MIG instance UUID

增加、移除、更换 GPU 都会改变 `device_id`。这是有意设计：身份代表主机 GPU 集合。

## 5. 仅 CPU

派生子哈希时 `gpu_model` 与 `gpu_uuids` 为空。上报 FlashHub 时仍发送 `gpu_model`，值为 CPU 运行时 key `cpu-<os>-<arch>`（例如 `cpu-linux-x86_64`），而不是 CPU 商品名。`device_uuid` 与 `cpu_model` 参与哈希；上报值不影响派生出的 device_id。没有稳定 device UUID 时返回不可用，不生成随机 ID，也不用 hostname/MAC 兜底。

## 6. Windows 管理 WSL

Windows 负责主机事实并计算最终 ID：

```text
Windows installer/launcher
  -> 读取 SMBIOS UUID + GPU facts（linux runtime cell key + 物理 GPU UUID）
  -> 计算 device_id
  -> 写入 WSL service unit 环境 FLASHCLI_DEVICE_ID
```

GPU 分量与 WSL 上报的规范化 runtime cell key 一致
（`sm<cap>-cu<tag>-linux-<arch>`）；当两边能读到同一 host UUID 时，哈希输入与直连 WSL 相同。

flashserver 直接使用注入值，不再重算。删除并重装 WSL 发行版后 ID 不变。该 ID 是
service 环境值，不是 device_id 文件。更换 GPU 或主机硬件后需重新运行 setup，让注入
值跟随新事实；无法推导时 unit 不写该变量，由 WSL 本地推导。

## 7. 直连 WSL（无 desktop）

没有注入 `FLASHCLI_DEVICE_ID` 时，flashserver 使用 WSL 本地事实：优先 SMBIOS，其次 `/etc/machine-id`，再次 GPU UUID。删除 WSL 发行版可能改变身份，这是直连 WSL 的已知限制。

## 8. 出站行为

- 启动：异步 `PUT /api/v1/devices/{device_id}`，上报运行时 key（`gpu_model`：GPU 运行时 key，纯 CPU 为 `cpu-<os>-<arch>`）、`device_name`、`cli_version`。
- 目录：`GET /api/v1/models?device_id=<id>`；无 ID 时调用不带参数的 `GET /api/v1/models`。
  FlashHub 返回设备未绑定（`organization_id: 0`）时返回空模型列表，不回退到公共目录。
- 上报失败不阻塞网关。
- device_id 变化时清空模型 alias 缓存。

## 9. 模型映射

请求 `model` 支持：

| 请求 `model` | 行为 |
|---|---|
| `owner/name:version` | 旧 bundle ref，直接使用 |
| `namespace/model` | 通过 FlashHub catalog（`GET /api/v1/catalog/{namespace}/{model}`）解析 |
| 多发布 | 使用选中/最新发布；可用 `X-Flashcli-Repo` / `X-Flashcli-Version` 显式指定 |
| 不存在 | `404 model_not_found` |
| 无法解析/非 bundle | `422 model_not_resolvable` |
| 上游不可用 | `503 catalog_unavailable` |

响应 `model` 回显请求值。解析后的 bundle ref 用于 cache、scheduler、resident、lease 和 preload；需要诊断时通过 `X-Flashcli-Bundle-Ref` 暴露。

## 10. 缓存

解析器使用内存缓存和版本化 alias 缓存：`$FLASHCLI_HOME/flashserver/model-aliases.json`。alias 缓存不是设备身份，可安全删除；它只存不可逆的 device tag，不存 device_id。缓存 key 包含请求 model 与显式 repo/version；device_id 变化时失效。别名会跨重启保留；`namespace/model` 会一直解析到已存储的
bundle ref，直到显式 `refresh=true`（桌面重新同步选项）、device_id 变化或删除别名文件。
