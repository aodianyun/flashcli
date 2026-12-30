# 加速器与运行时规范

[English](accelerator_runtime_standard.md) · **简体中文**

本规范权威定义加速器身份、运行时能力 token、bundle 环境兼容性与统一 GPU 快照，供 preflight、doctor、flashserver inventory 与调度共同使用。Manifest 字段语法见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)；终端用户环境选择流程见 [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

## 1. 分层模型

加速器支持分为三个相互独立的层，不能混成一个 token。

| 层 | 含义 | 示例 | 兼容性规则 |
|---|---|---|---|
| 硬件身份 | 加速器厂商与架构 token | `sm120`、`gfx1151`、`xelp`、`xelpg`、`xe3` | 不同架构不保证二进制兼容；由 bundle 显式声明支持范围 |
| 运行时 | 执行 API 家族与可选版本 | `cu130`、`rocm102`、`ze`、`sycl`、`sycl20262` | API/版本契约；仍需满足设备特性 |
| 平台信息 | OS、CPU 架构、Python ABI、形态、内存模型 | `windows`、`linux`、`x86_64`、`312`、integrated/discrete | 决定二进制格式与显存口径 |

一个设备可能同时具备多个运行时（例如 Intel `ze` 与 `sycl`）；主机报告的是能力集合，而不是单一运行时字符串。

## 2. Token 注册表

### 2.1 加速器架构 token

| 厂商 | 架构 token | 说明 |
|---|---|---|
| `nvidia` | `sm{cap}`（例如 `sm120`） | CUDA compute capability，不含小数点 |
| `amd` | `gfx{arch}`（例如 `gfx1151`） | ROCm 目标架构 |
| `iluvatar` | `ivcore{ver}`（例如 `ivcore11`） | CoreX 目标 |
| `intel` | `xelp`、`xelpg`、`xehpg`、`xehpc`、`xe2lpg`、`xe2hpg`、`xe3`、`xe` | `xe` 是未分类 Intel 设备的保守通用 token，不能猜测具体架构 |
| `cpu` | 无架构段 | 纯 CPU key |

Intel 架构 token 统一来自 `go/internal/gpu/intel.go` 的 PCI device ID 映射表；新增设备应扩展该表与单测，不按市场名称模糊匹配。

### 2.2 运行时 token

运行时 token 使用小写，格式为 `<family>[<version>]`：

| 家族 | 厂商 | 含义 |
|---|---|---|
| `cuda`（`cu130`、`cu124`） | NVIDIA | CUDA runtime tag |
| `rocm`（`rocm102`） | AMD | ROCm runtime tag |
| `corex` | Iluvatar | CoreX runtime tag |
| `ze` | Intel | Intel oneAPI Level Zero 驱动 API |
| `sycl`（`sycl20262` 或 `sycl2026.2`） | Intel | Intel oneAPI SYCL 运行时；无额外版本约束时可省略版本 |

后续厂商运行时继续扩展该注册表；未知 token 不得推断为其他厂商。

### 2.3 环境 key

```text
<accel>-<runtime>-<os>-<arch>-py<abi>
```

示例：`sm120-cu130-windows-x86_64-py312`、`gfx1151-rocm102-linux-x86_64-py312`、`xelp-ze-windows-x86_64-py312`、`xe3-sycl-linux-x86_64-py312`、`cpu-windows-x86_64-py312`。

规则：

- 规范 OS 段只有 `windows` 与 `linux`；不新增 `wsl-linux` 之类平台段。Windows+WSL 内部是 Linux 适配器，对外仍使用 `linux` key。
- native-only bundle 省略 `-py<abi>`。
- Intel 运行时（`ze`/`sycl`）的主机 key 使用无版本 runtime family token；版本约束由 manifest `match.runtime_min` 表达。NVIDIA/AMD 主机 key 沿用带版本的 runtime token（`cu130`、`rocm102`）。
- 共享 host key 辅助接口（`preflight.HostEnvKeyForInfoTarget`、`preflight.DeviceEnvKeys`）集中处理设备/目标 key 生成；前端（`server`、`device`、`cli`）消费这些接口，不再复制厂商专用 key 分支。

## 3. 统一 GPU 快照

`go/internal/gpu` 是加速器事实的唯一来源。平台/厂商适配器在内部实现探测；调用方只消费统一 `Device` 与 `Snapshot` 模型，不得按主机 OS 或厂商工具写分支。

| 字段 | 含义 |
|---|---|
| `Index` | 运行时可见设备序号；设备选择与环境变量映射按此顺序 |
| `Name` | 设备名称 |
| `Vendor` | `nvidia`、`amd`、`intel` 等 |
| `Kind` | 主设备路径的运行时家族（`cuda`、`rocm`、`ze`） |
| `Accel` | 具体架构 token |
| `FormFactor` | `integrated` 或 `discrete` |
| `UnifiedMemory` | 是否使用共享系统内存而非独立显存 |
| `Runtimes` | 可用运行时能力与可选版本 |
| `MemoryTotalBytes`、`MemoryUsedBytes`、`MemoryFreeBytes` | 设备/运行时报告的 GPU 可用显存，不能无条件被主机内存覆盖 |
| `DriverVersion` | 可用时的驱动版本 |
| 遥测字段（`UtilizationGPU`、`TemperatureC`、`PowerDrawW`、频率等） | 可选；平台不提供时省略 |
| `UUID` | 仅稳定硬件 UUID；Intel GPU 当前不填（Intel 核显走 `gpu-integrated` 身份；Intel 独显为后续项，当前回退到随机身份） |

显存语义：显存字段始终表示 GPU 真实可用的显存。Windows 原生 Intel 核显以 WDDM/DXGI 共享显存上限为 total，以 WDDM adapter shared usage 为 used，以剩余 GPU 可用预算并受当前主机可用内存约束后的值为 free。Windows+WSL 下 Linux 适配器使用 DXCore 共享/独立适配器上限与 DXCore adapter memory-budget usage，并以 WSL 客户机当前可用内存（`gpu.HostMemory`）限制 free；客户机 RAM 上限仍然约束可分配内存。提供权威 GPU 显存数据的适配器不得再被旧的 unified host-pool 覆盖逻辑覆盖。HostMemory 只用于 CPU 行、`min_ram_mib` 以及 GPU API 无数据时的适配器内部降级。

### 3.1 Windows 原生 Intel 适配器

- 静态枚举：一次 DXGI adapter 枚举；PCI vendor/device ID 通过集中映射表转换。
- 运行时发现：Level Zero loader（`ze_loader.dll`）初始化并枚举到至少一个设备后，才宣告 `ze` 能力。
- 动态显存：按 adapter LUID 读取 WDDM PDH 计数器（`GPU Adapter Memory`）；设备顺序按运行时枚举顺序。
- 驱动版本来自与 adapter 描述匹配的 Windows 显示类注册表项。
- 主机不使用 helper 进程或 PowerShell 探测。

### 3.2 Windows+WSL Intel 适配器

- Linux 进程通过 `/dev/dxg`、`/usr/lib/wsl/lib/libdxcore.so`（`DXCoreCreateAdapterFactory` / DXCore COM 与 D3DKMT）在进程内直接读取宿主 GPU，不调用 Windows helper、PowerShell 或 `wsl.exe`；OS 段仍为 `linux`。
- 适配器枚举复用同一张集中式 Intel PCI vendor/device ID 映射表，上报 `DXCoreAdapterProperty::IsIntegrated`/显存上限与 `DXCoreAdapterState::AdapterMemoryBudget`，并从 DXCore 属性读取驱动版本；LUID 不作为硬件 UUID 暴露。
- 两个运行时家族独立探测，只有实际可用时才上报：`ze` 要求客户机 Linux `libze_loader.so.1` 初始化并枚举到至少一个 GPU；`sycl` 要求客户机 `sycl-ls` 枚举到至少一个 Level Zero GPU。两者都成功时能力集合同时包含二者。存在 `ze` 时设备顺序以 Level Zero 枚举为准，使 `ZE_AFFINITY_MASK` 与 `ONEAPI_DEVICE_SELECTOR` 的序号与主机快照一致。
- Windows+WSL 安装/修复/升级会在 FlashServer 专用 WSL 发行版内预置运行环境：安装器检测 Windows 是否存在 Intel GPU，验证 `/dev/dxg` + `libdxcore.so`，从 Intel Ubuntu 仓库安装客户机 Intel GPU compute runtime 与 oneAPI SYCL runtime/探针，并在无法验证客户机运行时时安装失败。预置流程幂等，且绝不操作用户自己的 WSL 发行版。
- 原生 Linux Intel 探测（DRM sysfs + Level Zero 适配器）仍为后续工作，同样保持 `linux` OS 段。

## 4. Manifest 兼容性约束

Bundle 环境在 `environments.<key>.match` 中声明兼容约束。只有主机满足全部已声明维度时，GPU cell 才兼容。

| 维度 | 匹配语义 |
|---|---|
| `os`、`arch`、`python_abi` | 所有 fallback `match` 必填 |
| `vendor` | 与主机 vendor 精确匹配 |
| `accel` / `gfx` | 主机架构必须命中声明的字符串或列表之一 |
| `runtime` | 主机必须提供对应 runtime family（或 family+version token） |
| `runtime_min` | 必需 runtime 版本字符串；主机 runtime 版本不得低于该值 |
| `sm`、`cuda`、`rocm` | NVIDIA/AMD 保留的精确匹配维度 |

解析顺序：

1. 环境 key 精确匹配。
2. 满足 GPU 约束的显式 `match`，按匹配维度数量从多到少优先。
3. 纯 OS/ABI fallback（仅 `os`、`arch`、`python_abi`）仍保留，作为显卡平台尚未适配时的默认回退；权重最低，manifest 校验不得禁止。
4. 同权重且可匹配同一主机的多个 fallback 视为歧义，校验与解析都必须失败。

兼容性规则：

- 跨架构兼容必须显式声明：`xelpg` bundle 只有在 `match.accel` 同时列出 `xelp` 等架构后才允许在对应主机运行；共享同一 runtime 不会自动推断跨架构兼容。
- 不同 runtime family 之间不兼容：`ze` cell 不会匹配只具备 `sycl` 的主机，反之亦然；同家族内通过 `runtime_min` 做版本比较，且只与所请求 runtime family 的主机能力比较。
- 一个 bundle 可以声明多个 environment（例如同时提供 `ze` 与 `sycl`），代码与运行时无关时可共享同一 runtime 目录。
- 宽泛 fallback 是兼容回退，不是省略 GPU 约束的理由；已验证的 GPU cell 应显式声明 `vendor`、`accel` 与 `runtime`。

## 5. 设备选择与可见性

调度器只选择设备序号；可见性环境变量契约归运行时适配器所有，调度器不得硬编码某一个运行时的变量名。

| 运行时家族 | 可见性契约 |
|---|---|
| `ze` | `ZE_AFFINITY_MASK=<逗号分隔序号>` |
| `sycl` | `ONEAPI_DEVICE_SELECTOR=level_zero:<逗号分隔序号>` |
| NVIDIA CUDA / AMD ROCm | 保持 `CUDA_VISIBLE_DEVICES` / `HIP_VISIBLE_DEVICES`+`ROCR_VISIBLE_DEVICES` |

`ZE_AFFINITY_MASK` 已在随驱动发布的 Intel Level Zero 驱动中确认支持；后续运行时家族继续扩展该表与测试。

## 6. Doctor 与探测

- 默认 `flashcli doctor` 按 host、accelerator、checks、warnings（仅存在时）、mirror、tools 分组输出；只输出适用于当前主机的检查项，不再列出无关厂商工具的 `not found`。
- 原生 Windows 的 fallback 先做一次 DXGI 适配器枚举，再只探测实际存在的厂商（NVIDIA `0x10DE` 走现有 `nvidia-smi` 回退，Intel `0x8086` 走进程内 DXGI + Level Zero + WDDM 计数器）；软件适配器与 Microsoft Basic Render 被忽略。现有 Linux NVIDIA/AMD 路径保留兼容探测。Windows+WSL 发现 `/dev/dxg` 时将 Linux Intel 探测路由到 DXCore 适配器；`sycl-ls` 只作为客户机 SYCL 能力验证。
- Intel WSL 的 doctor 检查在 accelerator 行之外报告 `wsl-gpu-bridge`（`/dev/dxg` + `libdxcore.so`）、`level-zero` 与 `sycl` 状态；缺失客户机运行时会给出明确警告。若 `/dev/dxg` 或 `libdxcore.so` 整体缺失，则检测不到 Intel 设备，doctor 报告无受支持加速器而不是 Intel accelerator 行。Windows+WSL setup 仅在 Intel 是选中的加速器（不存在 NVIDIA/AMD 适配器）时才预置 Intel 运行时。
- 静态元数据缓存与失效由共享 GPU 模块负责（对区分静态/动态值的适配器使用 TTL 缓存）；动态显存/遥测每次探测刷新。原生 Windows Intel 探测使用进程内 DXGI/Level Zero 枚举与 WDDM 计数器，不启动外部 CLI 工具。
- `flashcli doctor --verbose` 展示探测细节；`--json` 保持结构化，并保留 host/accelerator/env-key 字段。

## 7. 验证要求

- 共享 contract 测试使用注入的 GPU 快照，不得按测试主机 OS 写平台分支。
- Windows 原生 Intel 测试覆盖架构映射、显存计算、PDH LUID 解析、适配器/运行时排序辅助、manifest 兼容、placement、可见性环境与 doctor 输出。
- Windows+WSL Intel 测试覆盖 DXCore 属性/驱动版本解析、受 WSL 客户机内存约束的共享 Intel 显存语义、Level Zero/SYCL 能力门控、运行时排序、manifest 兼容、doctor 检查，以及安装预置脚本与 runner 行为；实机验证使用专用临时 WSL 发行版，结束后清理临时状态。
- Intel Windows 实机验证在临时目录运行只读探测并清理临时产物，不安装常驻服务、不改动机器配置。
