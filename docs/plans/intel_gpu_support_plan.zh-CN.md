# Intel GPU 支持计划

[English](intel_gpu_support_plan.md) · **简体中文**

本计划跟踪 Windows 原生与 Windows+WSL Intel GPU 支持以及统一 GPU 模块与 doctor 重构的交付顺序、测试与退出条件。行为契约见 [accelerator_runtime_standard.zh-CN.md](../accelerator_runtime_standard.zh-CN.md)、[bundle_publish_standard.zh-CN.md](../bundle_publish_standard.zh-CN.md)、[flashserver_gateway_scheduler_spec.zh-CN.md](../flashserver_gateway_scheduler_spec.zh-CN.md) 与 [flashserver_api.zh-CN.md](../flashserver_api.zh-CN.md)；本计划只记录交付安排。

## 范围

| 项目 | 第一版 | 后续 |
|---|---|---|
| Windows 原生 Intel 核显 | 纳入：探测、GPU 可用显存、运行时能力、调度、doctor、API | — |
| Windows+WSL Intel | 纳入：Linux 进程内 `/dev/dxg` + DXCore/D3DKMT 探测、ZE+SYCL 能力集合、WSL 安装期运行环境预置/验证、调度、doctor、API；不引入 Windows helper；OS key 保持 `linux` | — |
| 原生 Linux Intel | 不纳入 | DRM sysfs + Level Zero 适配器 |
| 厂商/doctor 探测 | 统一快照；先 OS 原生枚举，只对实际存在厂商加载进程内 API | 更多运行时家族 |
| Manifest 兼容 | 精确 key、带 GPU 约束的 `match`（含 `accel`/`runtime`/`runtime_min`），以及最低优先级的 OS/ABI 宽泛 fallback | — |

## 工作项

| 阶段 | 工作 | 交付物 | 验收 |
|---|---|---|---|
| 0. 规范与模型 | 定义 token 注册表、HostProfile 运行时能力、统一 GPU 快照字段、显存语义、manifest 匹配规则、可见性契约 | `accelerator_runtime_standard.zh-CN.md`、本计划、索引与关联规范更新 | 英文/zh-CN 镜像同步；文档索引完整；不复制契约 |
| 1. 统一 GPU 模块与匹配 | 统一 `gpu.Snapshot`/`Device`/`RuntimeCapability`；Intel token 解析与 host key；manifest `runtime`/`runtime_min` 匹配；前端消费统一模型；设备身份首次从硬件事实初始化后持久化 | `gpu`、`preflight`、`manifest`、`device`、`host`、`server`、`venv`、`mirror` 改动与测试 | 共享 contract 测试；宽泛 OS/ABI fallback 回归；显式跨架构与 runtime 家族测试；架构守卫 |
| 2. Windows 原生 Intel 探测 | 一次 DXGI 枚举并按厂商路由；PCI ID → 架构表；Level Zero loader 能力探测；WDDM PDH 共享显存占用；注册表驱动版本；权威 GPU 显存不被 HostMemory 覆盖；进程内探测不调用外部 CLI 工具 | `gpu/intel*.go` 与测试 | fixture/单测；Intel Windows 实机临时只读探测的名称/架构/runtime/驱动/显存与系统值一致 |
| 3. 调度、API、doctor | Intel inventory/placement 使用 GPU 可用显存；runtime 适配器提供可见性环境；OpenAPI/API 字段；doctor 分组输出与 `--verbose`/`--json`、按厂商适用检查 | server、scheduler、doctor、CLI、OpenAPI、文档更新 | Intel placement/可见性测试；doctor 输出测试；Windows Go 测试与文档布局/链接检查 |
| 4. 验证与清理 | 运行相关 Go 测试与测试机只读验证；清理临时文件；核对文档与测试 | PR 中的验证记录；不改变测试机状态 | 测试机除已清理临时文件外无改动；无过时测试或矛盾文档 |
| 5. Windows+WSL Intel | Linux 适配器通过 `/dev/dxg` + `libdxcore.so`（DXCore COM/D3DKMT 桥接）枚举，映射 PCI ID/显存/驱动，独立探测 Linux Level Zero 与 `sycl-ls`，按运行时序号排序设备；Windows+WSL 安装流程在 FlashServer 专用发行版内预置/验证客户机 Intel compute + SYCL runtime；doctor 报告桥接与运行时健康 | `gpu/intel_wsl*`、`setup/windows_wsl_intel.go`、`doctor`、测试与文档 | 单测/共享测试；在专用 WSL 上验证预置脚本/探测/doctor 的名称/架构/ZE+SYCL/显存；不影响现有主机环境；双语文档同步 |

## 后续 TODO

| 项目 | 要求 |
|---|---|
| 原生 Linux Intel | DRM sysfs vendor `0x8086`、xe/i915 映射、Level Zero 能力、统一内存语义 |

## 风险

| 风险 | 缓解 |
|---|---|
| 不同驱动的显存 API 语义不同 | 在真实 Intel Windows 主机验证数值，并在规范中记录采用的数据源 |
| 运行时可见性变量名归各 runtime 所有 | 放在运行时适配器中，并针对随驱动发布的版本验证；不在调度器硬编码 |
| 宽泛 OS/ABI fallback 可能与特定匹配重叠 | 按具体度排序并拒绝歧义；宽泛 fallback 只作为未适配主机的最低优先级路径 |
| 旧驱动缺少字段 | 适配器内部降级，不伪造数值 |
| WSL 客户机缺少 Level Zero/SYCL 运行时 | 安装/修复/升级时从 Intel Ubuntu/oneAPI 仓库在 FlashServer 专用发行版内预置并验证 `libze_loader.so.1` + `sycl-ls`；网络/仓库失败会中止安装并输出诊断，doctor 报告缺失组件且不上报不支持的 cell |
