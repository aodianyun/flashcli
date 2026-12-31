# 架构说明

[English](architecture.md) · **简体中文**

flashcli 是 FlashRT 的**分发与运行宿主**：解析 bundle ref、从 FlashHub 拉取 Model Bundle、按 GPU 环境 preflight、创建 bundle venv、缓存权重，并调用 bundle 内 **`entry`** 的 `RunEngine` / `ServeEngine`。

**不负责**具体模型 forward、CUDA kernel；这些在 bundle 的 `run.py`（及 `flash_rt/`、`.so`）中实现。**仅原生** bundle 则改用原生 model-runtime ABI、无 Python entry（`entry.kind = native-abi|native-exec`；见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)）。

> **Go host。** 主机 CLI 是 `go/`（module `github.com/aodianyun/flashcli/go`）下的静态 Go 二进制；Python host 已移除。`flashcli-bundle/` 保留：它是装进 bundle venv 的 **protocol** + **infer** 包（`flashcli-bundle[infer]`）。执行 backend（`entry.kind`）规范见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)。

## 架构图与流程图

![flashcli 系统架构](images/architecture_overview.zh-CN.svg)

系统总览刻意保持概览；其他图都是**步骤级**：输入、决策、分支、状态转换、错误/重试路径，以及每一步触及的组件。样式要求见 [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams)。

| 图 | 内容 |
|---|---|
| [系统总览](images/architecture_overview.zh-CN.svg) · [PNG](images/architecture_overview.zh-CN.png) | 客户端（桌面端、已安装应用、CLI）、flashserver 模块（网关、调度、管理、应用、系统/GPU）、flashcli 执行、Model Bundle + FlashRT、共享缓存、FlashHub、权重源 |
| [flashcli 模型推理流程](images/flashcli_flow.zh-CN.svg) · [PNG](images/flashcli_flow.zh-CN.png) | `EnsureBundle`（本地 / 标记 / 同步）、manifest + preflight、权重、venv、CUDA userland、`inferexec`、bundle 内 `load`/`predict`/`build_app`；原生与 script 入口见侧注 |
| [应用安装与配置流程](images/app_lifecycle.zh-CN.svg) · [PNG](images/app_lifecycle.zh-CN.png) | manifest/平台、AlreadyReady、`planned → install 命令 → preparing → prepared → configuring → ready`、`setup_error`、卸载/清理模型、桌面端角色；应用不拥有模型启停 |
| [flashserver 网关与模型调度](images/flashserver_gateway_flow.zh-CN.svg) · [PNG](images/flashserver_gateway_flow.zh-CN.png) | 认证、路由归属、模型选择、磁盘/preload 与 capability 门禁、`Acquire`、`planLocked`/`placementFor`（`max_loaded=0`、runtime cell、显存 + headroom、GPU 数量、CPU 兜底、LRU/队列）、resident 启动/健康、lease、代理、释放 |
| [FlashHub bundle 与权重获取/缓存](images/flashhub_flow.zh-CN.svg) · [PNG](images/flashhub_flow.zh-CN.png) | build → pack → validate → 人工上传、repo index、`EnsureBundle`（标记复用 vs 同步）、venv/preflight、权重下载/就绪、本地缓存与离线规则 |

总览是手工排版 SVG；所有流程图由 `images/<name>.<lang>.dot` 的 Graphviz 源生成，`.dot` 是权威源文件。重建命令：`python scripts/gen_architecture_diagrams.py`，然后 `dot -Tsvg <name>.<lang>.dot -o <name>.<lang>.svg`、`dot -Tpng -Gdpi=110 <name>.<lang>.dot -o <name>.<lang>.png`。样式要求见 [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams)。

## 核心原则

1. **推理在 bundle 内** — bundle 拥有**全部模型专属逻辑**：前向、预处理/后处理、模态形状与 dtype、输入/输出语义、option→端口映射与默认值。flashcli 只是**通用、与模型无关的驱动器**：解析 ref、准备环境、调用 bundle 提供的接口——`kind=python` 用 `entry`，`native-exec`/`native-abi` 用声明的 model-runtime ABI + manifest `native` 块。**host（`go/`）中不得出现任何模型专属常量、形状或预处理。**
2. **Bundle ref** — 用户使用 `namespace/bundle:version`；`FLASHCLI_FLASHHUB_API` 配置 API 基址。
3. **manifest-first + 分包下载** — 先拉 manifest → 解析本机对应的 environment → 下载公共文件，以及只下载该 environment 声明的 runtime 目录 → 再 preflight 选中的 cell。
4. **固定 Python ABI** — 每个 bundle 一个 venv（`python_abi`）；CLI 准备完成后 **re-exec** 进 bundle venv。
5. **单一 Go 主机** — 主机为 `go/` 静态二进制；bundle venv 仅 pip **`flashcli-bundle[infer]`**（protocol + infer）。
6. **一条命令** — `flashcli run <ref>` 串联：sync → 权重（主机缺失则下载，含 `post_pull`）→ venv/依赖 → CUDA userland → bundle venv 内离线推理。
7. **单一 host 缓存层** — `go/internal/host` 是缓存发现、权重 key/就绪判断、runtime ID/路径、磁盘统计、ref 路径解析和清理的唯一实现。`flashcli` 与 `flashserver` 只是前端：解析输入、调用 `host`、格式化/传输结果；不得各自重写这些检查。
8. **跨操作系统统一调用契约** — 每个共享功能模块在所有支持的 OS 上提供相同的可调用接口、结果/错误契约以及 CLI/HTTP 行为。调用方和测试只依赖该契约，绝不依赖 `runtime.GOOS` 或宿主路径布局。OS 机制（路径与可执行文件后缀、文件权限位、信号与进程控制、服务/提权、包环境准备、GPU/ABI 探测）必须封装在带 build tag 的平台适配器内部，不得泄漏到共享策略逻辑或与平台无关的测试中。暂不支持的能力保持同一调用形式，返回稳定的 fail-closed 错误或显式 typed unsupported 结果。

### 模块放哪（必读）

**主机（Go）→ `go/internal/*`；只有 infer 用到 → `flashcli_bundle/infer/`；两层都用 → `flashcli_bundle/` protocol。** Re-export 不能作为把逻辑塞进 protocol 的理由。详见 [module_layers.zh-CN.md](module_layers.zh-CN.md)。

### 跨平台模块边界（必读）

一个功能模块只有一份契约，平台机制通过适配器边界隔离：

- **核心/用例层：** 与 OS 无关的行为和策略。它接收显式输入以及注入的平台能力（文件系统/路径规则、命令执行器、进程/Job 控制器、文件模式策略、服务/包管理器、硬件/ABI 探测）。凡属于对外契约的决策，不得通过读取 `runtime.GOOS` 来改变。
- **平台适配器层：** 带 build tag 或平台后缀的实现（`*_windows.go`、`*_linux.go`、`*_unix.go`、`*_other.go`），负责真实 OS 调用并归一化为模块契约。适配器选择发生在组合根，不发生在每个调用点。
- **平台专属能力：** WSL 管理、Windows Job Object、systemd、提权等设施只能存在于适配器接口或独立的适配器包之后。其他 OS 通过相同调用形式获得稳定的 unsupported 结果；共享调用方不得判断宿主 OS。
- **宿主事实是值，不是隐式环境读取：** 把显式 host/platform 值或能力对象传给核心函数和适配器。`runtime.GOOS`/`platform.system()` 等环境读取只允许出现在很薄的宿主默认入口/构造器中，用于构造这些事实或选择适配器，不得包含调用方可见策略。纯函数可以接收显式的 OS/arch 参数，从而在一台宿主上以 table-driven 方式测试所有平台行为。共享测试使用注入的事实/fake，并由守卫测试拒绝测试代码中的宿主 OS 读取。
- **测试就是调用方：** 共享/契约测试用显式宿主事实或 fake 适配器验证调用方可见的模块契约，同一份测试代码在 Linux 和 Windows 上原样运行。业务/功能行为绝不按平台分叉，不创建 OS 专属测试副本或 profile 排除。真实 OS 适配器测试只是系统调用边界的窄范围集成检查，须使用相同契约期望，绝不替代共享契约测试。

## 主机 CLI 与 bundle infer（必读）

`flashcli pull` / `bundle sync` / 权重下载在 **Go 主机**中执行。`flashcli run` / `serve` 先准备 bundle，随后：`entry.kind: python` 时 **re-exec** 到 **bundle venv**（`python -m flashcli_bundle.infer`）；`native-exec` / `native-abi` 时驱动原生 backend。

| 内容 | 位置 | 安装方式 |
|------|------|----------|
| `flashcli` CLI | PATH 上的 Go 二进制（`go/`） | `install.sh` |
| **`flashcli-bundle`**（协议） | 主机（build/开发） | `flashcli-bundle/` 源码 |
| **`flashcli-bundle[infer]`** | 仅 bundle venv | `venv.Ensure` → pip（`FLASHCLI_BUNDLE_PIP_SPEC` / repo / 本地 checkout） |
| 推理栈（torch、transformers…） | `~/.flashcli/runtimes/<id>/venv/` | `flashcli-bundle.json` → `python_dependencies` |
| Bundle venv infer 入口 | 同一个 bundle venv | `python -m flashcli_bundle.infer` — **不**使用 host 包 |

**依赖隔离：** 主机除 `flashcli-bundle[infer]` 与 manifest `python_dependencies` 外不向 bundle venv 安装任何东西。权重下载仅在**主机**执行；bundle infer 子进程只解析缓存或 bundle 本地路径（`HF_HUB_OFFLINE=1`）。

## 共用 host 与服务模块（CLI + flashserver）

`flashcli`（CLI）与 `flashserver`（常驻服务）是同一份磁盘状态的两个前端。**两个前端都需要的行为必须在共享包实现一次并由双方调用**；在 `go/internal/cli` 或 `go/internal/server` 再写一份（即使当前行为一致）也视为缺陷。CLI 列为 `—` 表示该模块是 server-only，只通过 flashserver/桌面端暴露。

| 能力 | 共享 API | CLI | flashserver |
|------|----------|-----|-------------|
| Pull / 运行时 + venv 准备 / 权重 / 就绪 | `host.Pull`、`host.EnsureRuntime`、`host.EnsureRuntimeForRun`、`host.ResolveWeights`、`host.ModelReady` | `flashcli pull`、`run`/`serve` | `/api/v1/models/preload`、应用准备、Manager |
| Serve 日志名 / tail / 就绪 | `modelrun.LogName`、`modelrun.TailLines`、`modelrun.WaitHealthy` | — | `/api/v1/logs`、Manager/调度器 |
| 应用 manifest / 已安装列表 / 安装 / 配置 / 状态 | `apps.Service`（`Manifest`、`Installed`、`Install`、`Setup`、`Status`、`Uninstall`） | — | `/api/v1/apps`、网关 setup |
| model id -> bundle ref + 按 device 失效的 alias 缓存 | `modelref.Resolve`、`modelref.Cache` | — | `/v1` 模型解析 |
| 缓存区域 + 唯一分配字节 | `host.Storage()` | `flashcli du` | `GET /api/v1/storage` |
| 缓存 bundle 行、大小、就绪、运行时字节 | `host.ListBundleRows()`、`host.ListCachedBundles()` | `flashcli models list`（ref 视图） | `GET /api/v1/models` |
| bundle 派生运行时缓存 | `host.EnsureRuntimeCache`、`host.RuntimeCacheStatus*`、`host.RuntimeCacheDir`、`host.RuntimeCacheEnv`、`host.RuntimeCachePaths*`、`host.RemoveRuntimeCache` | `run`/`serve` 准入与环境变量、`models list/show`、`du`、`bundle clean --runtime-cache` | preload 准入/环境变量经 `flashcli serve`、模型行/存储汇总、`models/clean` `parts` |
| model id 视图 / 缓存 ref / alias 路由 | `modelview.ListModels`、`modelview.ModelRefs`、`modelview.PreferredModelRef`、`modelview.PublicModelID` | — | `/api/v1/models`、Manager/调度器 |
| Bundle 可用性 / serve 能力 | `host.BundleRootUsable`，以及 `host.ListBundleRows` 的 `Serve`/`Capabilities` | `models list/show` | `GET /api/v1/models` |
| 权重 key + 就绪 | `host.MarkerWeightsKey`、`host.WeightsInfo`、`host.WeightsCachedForMarker` | `models list/show` | `/api/v1/models` |
| 规范 ref/cache key | `host.RefCacheKey` | ref 解析 | 清理 |
| 清理路径选择 + 删除 | `host.RefPaths`、`host.RuntimePaths`、`host.OrphanPaths`、`host.AllDataPaths`、`host.SharedCachePaths`、`host.RemovePaths`、`host.RuntimeCachePathsForRef` | `flashcli bundle clean`、`flashcli cache clean` | `/api/v1/models/clean`、`/api/v1/storage/clean` |
| 删除模型缓存 | `host.RemoveCachedRef`（定向时用 `host.RemoveRuntimeCache`） | `bundle clean` 语义 | `/api/v1/models/clean` |
| GPU / 系统探测 | `gpu.Monitor`/`gpu.ProbeHost`（唯一权威 GPU 接口；进程内 NVML 快路径、进程回退、内部静态元数据缓存 + 动态值实时查询）、`gpu.HostMemory`（CPU/RAM 与统一内存 SoC 共用的唯一宿主内存 + cgroup 快照）、`cpustat`（平台适配器背后唯一的宿主 CPU 型号、物理/逻辑核心数、频率、计数器、每核心使用率、负载均值与容器 CPU 配额）、`hostinfo`（唯一的宿主内核版本/WSL 事实）、`preflight.DetectGPU`（仅做适配转换）、`host.EnsureSystemRequirements` | run/serve、models | Manager 准入、scheduler inventory、`/api/v1/system`、设备/GPU 遥测 |

规则：

- **禁止**在 `go/internal/cli` 或 `go/internal/server` 再写 marker 遍历、权重就绪判断、目录大小遍历、清理路径解析、pull 编排、日志名/tail、健康等待循环、应用状态判定。
- 新行为只在共享包实现一次，再由两个前端暴露；表格、颜色、提示等纯展示逻辑留在前端。
- **Pull/准备只有一条流水线**：`flashcli pull`、`/api/v1/models/preload`、应用准备都走 `host.Pull`；`host.EnsureRuntime` 负责 pull 的运行时/venv 准备，`host.EnsureRuntimeForRun` 是 `flashcli run`/`serve` 立即执行 Python 时的同一步骤（保留 `FLASHCLI_SKIP_VENV_SETUP`/`FLASHCLI_FORCE_VENV` 处理）。二者都必须与 daemon 的 serve 路径保持一致（系统能力、协议缓存 schema、CUDA）。
- **Serve 子进程**的日志命名/尾部读取统一用 `modelrun.LogName`/`modelrun.TailLines`，就绪等待统一用 `modelrun.WaitHealthy`。日志目录固定为 `~/.flashcli/logs/serve`（配置 `log_dir` 可覆盖），daemon 的 `/api/v1/logs` 读取同一路径。
- **应用安装/配置/状态判定**只在 `apps`（`Service.Manifest`、`Service.Installed`、`Service.Status`、`Registry`）实现，daemon 和桌面端不得各自推导。
- **就绪由 pull 证明**：`host.ModelReady` 是唯一的本地缓存就绪判断，由 `host.Pull` 强制执行。应用安装/预加载只能调用 pull，不得另写就绪判断。
- **GPU 遥测统一为一个 probe 服务**：scheduler placement、Manager 准入、设备/GPU 状态、系统快照、GPU 历史、doctor 和 preflight 的 host 身份探测都走共享的 `gpu.Monitor`/`gpu.ProbeHost`/`gpu.ProbeSnapshot` 路径及 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md) 定义的统一 `Device`/`Snapshot` 契约。统一内存设备（例如 NVIDIA GB10/Grace 级、AMD APU、Intel 核显）在适配器提供权威显存时保留设备/运行时报告的 GPU 可用显存（Intel 原生 Windows 使用 DXGI + Level Zero + WDDM 共享显存上限/占用；Windows+WSL Intel 使用 DXCore/D3DKMT 上限与 DXCore memory-budget 占用，并受 WSL 客户机可用内存限制；原生 Windows Intel Level Zero 与客户机 ZE/SYCL 能力独立探测）；否则沿用 `gpu.HostMemory` 的 cgroup 裁剪共享宿主内存池（`MemTotal`/`MemAvailable`）；CPU/RAM 消费方读取同一宿主内存快照。动态显存每次重新查询；只有慢变化的静态元数据由 GPU 模块内部缓存，并带刷新和设备变化失效机制。调用方不得再添加 GPU 缓存、另一套宿主内存探测，也不要在 `go/internal/server` 为不同端点另写 `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo` 调用。
- **宿主 CPU 事实统一为一个 probe 服务**：设备身份首次初始化与硬件上报（`device.HostFacts`）、inventory 的 CPU 行、CPU 型号、物理/逻辑核心数、标称 MHz、整机/每核心使用率、负载均值和容器 CPU 配额都读取 `cpustat`；`/proc` 与 Win32 调用只存在于其按平台构建的适配器中。持久化 `device_id` 存储归 `device` 包所有；flashserver 与 setup 必须共用该存储，不得各自重新派生 ID。Windows 通过 `GetLogicalProcessorInformationEx` 读取物理核心数、`NtQuerySystemInformation` 读取每核心计数器、CPU 注册表键读取标称 MHz，并用忙逻辑处理器数的 EWMA 报告与 Linux 同量纲的 1/5/15 分钟负载均值。原生 Windows 与 macOS 路径不依赖 Linux `/proc` 文件；调用方不得在 `go/internal/server` 或 `go/internal/device` 另写 CPU 探针。
- **OS 元数据与自启动状态是共享契约**：内核版本/WSL 探测走 `hostinfo`（Linux 读 `/proc`，原生 Windows 稳定返回空/false，其他平台同一契约）；自启动标记的路径、读写与状态逻辑走 `autostart`，供 installer、runtime Agent 与 `/api/v1/system` 共用。前端不得再读取 `/proc/sys/kernel/osrelease`、`/proc/version`，也不得硬编码 `/etc/flashserver/autostart` 或原生标记路径。
- **flashserver 是桌面的权威数据源**：桌面是纯 HTTP 客户端，应用/模型/安装/任务数据只在内存中用于展示，不得持久化自己的副本；只保存客户端连接/UI 偏好（`settings.json`、`api-url.txt`、`distro.txt`）。操作后和重连时从 `/api/v1/*` 刷新。
- **对外只有一个模型标识**：所有 flashserver 请求/响应字段、应用 manifest/配置、任务目标、调度行、日志选择器都使用 FlashHub **model id**（`namespace/model[:version]`）。解析后的 bundle ref 只在内部使用，`/v1` 和管理端模型操作都拒绝它；模型列表 payload（`GET /api/v1/models` 与 `/api/v1/ws` 的 `models` 快照）是唯一允许暴露 bundle ref 的 API 接口，字段为仅用于展示的 `bundle_ref`，且不得作为输入接受。CLI 是 bundle 开发/测试工具：`run`/`serve`/`pull`/`bundle sync`/`bundle clean` 接受 bundle ref 或本地路径，不解析 model id；`models list`/`models show` 只显示 bundle ref，CLI 没有 `app` 命令。本地映射为 `(model_name, version, device_tag) -> bundle_ref`：不带版本表示 latest，带版本精确匹配，一个身份只有一个 active ref，`repo` 只是高级解析 hint。preload 与模型 id 解析均本地优先：先查设备级别名缓存和当前设备已缓存的 marker，再查 FlashHub 目录（带版本精确匹配，不带版本取最新缓存版本），只有真正未命中或显式 resync 才请求 FlashHub；设备上报失败、设备未绑定或目录不可用都不会使本地已缓存模型不可用。clean 按版本（不带版本删所有版本），resync 可替换同一身份的 ref。
- **隔离**：daemon 可以用 Launcher/Stopper 包装共享服务（例如带 owner 的 Manager 准入），但生命周期逻辑仍在 `apps`；CLI 不得另写一份。
- **范围——只共享真正公共的行为。** 不要把前端特有的行为硬塞进共享包，也不要让一个前端去模拟另一个：
  - CLI：参数、交互提示、人类可读表格/颜色、单进程启动行为。
  - flashserver：HTTP/鉴权/任务/WebSocket、Manager 槽位/显存/owner 准入、恢复调度、遥测/GPU 历史。
  - desktop：全部 UI、弹窗、本地应用/安装器执行。
  - Launcher/Stopper/Log 等适配器允许两端不同。
- **判断标准：** 只有“两个前端必须对同一份磁盘状态/模型就绪做出相同判断”时才共享（cache key、权重就绪、pull/准备步骤、serve 日志名/就绪、应用状态）。编排、调度策略、UX、展示逻辑留在前端。
- `flashcli cache clean` 只清理共享缓存（`cache` + 基础 Python + uv/m314dl）。API 的 `cache` target 还会清理 `stale_models`；CLI 没有设备身份，模型数据明确留给 `flashcli bundle clean` / flashserver。共享缓存 clean 绝不会删除派生的 bundle 运行时缓存（`models/derived`），它属于模型数据。模型数据/运行时/派生缓存使用 `flashcli bundle clean` / `/api/v1/models/clean`；共享权重/运行时按引用保留，派生缓存按 bundle ref/版本隔离。磁盘统计和 ref 路径选择在 `host` 共享。
- **防跑偏测试**：`go test ./internal/architecture/...` 会拦截机械性重复（直接 `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo`，`gpu` 之外的低层 `gpu.Probe`/`gpu.ProbeAMD`/`gpu.DetectAMD`，`/proc/meminfo`/`/sys/fs/cgroup/memory`，`cpustat` 之外的 `/proc` CPU/负载/cgroup 读取，`hostinfo` 之外的内核/WSL 读取，`autostart` 之外的自启动标记路径/内容写入，日志名 `NewReplacer`、`filepath.Walk*`、`.flashcli_download.incomplete`）。前端守卫覆盖 `cli`/`server`/`preflight`/`device` 中的厂商工具、日志、缓存与下载模式；平台契约守卫会遍历 `go/internal` 下所有非测试 Go 文件以检查 `/proc`、自启动与低层 GPU 模式，只豁免拥有该契约的包。发现新的重复类型时，把模式补进该测试。
- 测试：`go test ./...`；host 测试覆盖统计/清理/运行时缓存状态与准入，CLI 测试通过 host 函数覆盖 `du`、`models list`、`bundle clean`。详见 [module_layers.zh-CN.md](module_layers.zh-CN.md)。

**协议缓存 schema：** venv 的 fingerprint 只跟踪 manifest `python_dependencies`，**不跟踪** `flashcli-bundle` 的 git ref。当磁盘缓存布局变化（`flashcli_bundle.version.CACHE_SCHEMA_VERSION`）时，`venv.EnsureProtocolCacheSchema` 会在 re-exec 前把已有 venv 里的 `flashcli-bundle` **就地升级**（使用选定的安装器：默认 `uv pip`，回退 `pip`；参数为 `--upgrade --force-reinstall --no-deps`，来源不变），使旧 venv 无需整体重建即可与主机缓存路径保持一致（不重装 torch/依赖）。同一通道也用于分发 `flashcli-bundle` 的行为修复：提升 `CACHE_SCHEMA_VERSION`（以及 `venv.RequiredCacheSchema`）即可让已有 venv 在下次运行时重装该包；重装使用相同的解析结果（内置 wheel、本地源码目录或固定 git ref），因此该来源必须可用。

## 本地服务栈（desktop、`flashserver`、`flashserver-agent`、`flashserver-setup`）

四者一起发布，且都不重复实现缓存逻辑：它们调用 `flashcli` 或上文共享的 `host` 函数。

| 组件 | 源码 | 职责 |
|------|------|------|
| `flashserver` | `go/cmd/flashserver`、`go/internal/server` | 常驻调度器 + 本地控制台：OpenAI 网关（`/v1`）、管理 API（`/api/v1`）、磁盘 preload/unload、resident 启停、按 GPU 准入、任务队列、每模型 serve 日志、`GET /health`、`/docs`、`/openapi.yaml`；内嵌控制台页面（`/` 对应 `go/internal/server/web`，`/console/` 对应 `go/internal/server/console`，可用 `FLASHCLI_WEB_DIR` 覆盖） |
| `flashserver-agent` | `go/cmd/flashserver-agent`、`go/internal/runtimecontrol` | 仅 loopback 的控制面，供宿主安装器与桌面端使用：状态、带进度的安装、启停/重启/开机启动、日志与 SSE 事件。持有跨进程运行时锁并驱动 `flashserver-setup`，提供免鉴权 `/health`；Linux 由 systemd watchdog 监管，Windows 由登录包装脚本维持；写出端点文件（`/run/flashcli/control.json`，`0640`、组 `flashcli`；Windows 为 `%LOCALAPPDATA%\flashcli-desktop\agent\control.json`）。Windows 可选原生适配器（每用户一个 `flashserver.exe`，由 kill-on-close Job Object 持有）或 WSL 适配器（`--backend wsl`） |
| `flashserver-setup` | `go/cmd/flashserver-setup`、`go/internal/setup` | 安装后端。Linux 写 `/etc/flashserver/config.json` + `flashserver.service`。Windows 原生（默认、当前用户、无需管理员）把二进制安装到 `%LOCALAPPDATA%\Programs\flashcli-server`，配置写入 `%LOCALAPPDATA%\flashcli-desktop\config.json`，Agent 状态在 `agent\`，并在 HKCU Run 登录项注册隐藏的 `wscript` 包装脚本；`flashserver-setup --backend wsl` 导入/使用 `flashserver_ubuntu` WSL2 发行版、systemd 与 `flashserver-wsl` 登录任务，并在 Windows 暴露 Intel GPU 时于 FlashServer 专用发行版内预置/验证 Intel GPU compute 与 SYCL 运行时。另有 `--start-service` / `--stop-service`、`--enable-autostart` / `--disable-autostart`、`--uninstall`（`--purge-*`）、`--dry-run`、供 UI 读取的 `--progress-file` |
| 桌面客户端 | `desktop/`（Rust，egui/eframe） | Windows/Linux GUI：只访问守护进程的 HTTP API 与 `/api/v1/ws`；启停/开机启动优先走 `flashserver-agent`，Agent 不可用时回退到 `flashserver-setup`（原生 Windows）、WSL 或 `systemctl`，不直接读取缓存内部；原生模式隐藏 WSL 专属设置 |

```mermaid
flowchart LR
  subgraph WIN[Windows 安装包]
    ISSN["flashcli-desktop-setup-windows-amd64.exe<br/>原生默认，无需管理员"] --> CLIENT[flashcli-desktop.exe]
    ISSW["flashcli-desktop-setup-windows-wsl-amd64.exe<br/>Windows + WSL，管理员"] --> CLIENT
    ISSN --> SETUP[flashserver-setup.exe]
    ISSW --> SETUP
    ISSN --> AGENT[flashserver-agent.exe]
    ISSW --> AGENT
  end
  CLIENT -- "HTTP + /api/v1/ws" --> SRV["flashserver :8790"]
  CLIENT -- "HKCU 登录项 / setup" --> SETUP
  CLIENT -- UAC --> SETUP
  INSTALLER["宿主安装器"] -- "控制 API" --> AGENT
  AGENT -- "驱动 setup" --> SETUP
  AGENT -- "start/stop/health（Job Object / systemd）" --> SRV
  SETUP -- "systemd 单元 / 原生 HKCU 登录项 + WSL 任务" --> SRV
  SRV -- "re-exec / serve" --> CLI[flashcli]
  CLI --> HOST[(~/.flashcli)]
  SRV --> HOST
```

`flashserver` 不导入任何 Python infer 代码：它通过运行 `flashcli` 来准备并服务模型，因此两个前端共用同一套缓存实现。其状态位于 `$FLASHCLI_HOME/flashserver/`（`serve-options.json`、`preload.json`、`models.json`、`apps.json`）；每模型 serve 日志位于 `$FLASHCLI_HOME/logs/serve`。HTTP 契约见 [openapi.yaml](../go/internal/server/openapi.yaml)，面向用户的行为见 [flashserver.zh-CN.md](flashserver.zh-CN.md)。

### 数据面与控制面

`flashserver` 在同一端口分离推理流量与管理流量：

- **数据面 `/v1/*`** — OpenAI 兼容网关，以及已文档化的 host 自有扩展 job API。应用和桌面在 `model` 中传 FlashHub `namespace/model` id；bundle ref 只在内部使用，外部请求会被拒绝。flashserver 内部解析为具体 ref。调度器自动准备缺失资产、内部启停 resident、每个 active 请求持有 lease，并把 JSON/SSE/multipart/WebSocket 代理到 loopback child。child endpoint 和 bundle ref 绝不返回给客户端。
- 标准路由由 host 拥有并按 capability 门控。其他 `/v1/*` 路径都是 **bundle 拥有的 custom path**（`register_routes`）：网关从 body 或 `?model=` 选择模型、剥离选择器，原样转发 method、path、body、SSE 和二进制响应。custom path 不做 capability 门控，由 bundle 决定路由是否存在。使用 GPU 的 custom 路由必须由 `register_routes` 声明为门控（请求级 `(method, path)`，job 级 `(method, path, "job")`）；serve host 随后用与标准推理路由相同的 FIFO 队列和槽位调度它。被 `register_routes` 覆盖的标准路径自动保留其门控分类。
- **host 自有扩展 job API** 是已文档化、与模型无关的 job 路由（例如音频/音乐生成）。其准入规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §4.1，所有分类/模型语义仍由 bundle 规范负责。它们与标准路由一样按 capability 门控并使用保留命名空间，`register_routes` 不得覆盖。
- **控制面 `/api/v1/*`** — 管理面：缓存/模型列表、磁盘 preload/unload、任务、应用、设备/调度遥测、日志和管理 WebSocket。

磁盘状态（`absent → preloading → preloaded → unloading`）与 resident 状态（`stopped → starting → ready ⇄ busy → draining → stopping`）相互独立。preload/unload 是磁盘操作；resident 启停由调度器负责。自动淘汰只停止 resident，绝不删除资产。每个 `flashserver modelserve` 子进程按平台持有（Unix 独立进程组；原生 Windows 为 kill-on-close Job Object），单次启动受 `resident_start_timeout_seconds` 约束，守护进程退出前按 HTTP、进行中的 start、resident 的顺序有界地停止并记录日志。权威契约见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)。

```mermaid
flowchart LR
  A["应用 / OpenAI SDK"] -- "/v1 标准 + custom" --> G["OpenAI 网关"]
  D["桌面"] -- "/api/v1/*" --> C["管理 API"]
  G --> S["调度器（lease、placement）"]
  C --> S
  S --> M["Resident 管理"]
  M -- "仅 loopback" --> P["flashserver modelserve child"]
  C -- "preload / unload（磁盘）" --> H[(bundle、权重、运行时)]
```

**Re-exec 命令**（在 bundle venv 内）：

```text
# Unix
bundle_venv/bin/python -m flashcli_bundle.infer run|serve
# Windows
bundle_venv\Scripts\python.exe -m flashcli_bundle.infer run|serve …
```

bundle venv **不** prepend 主机 `PYTHONPATH`。实现：Go `internal/{inferexec,nativeexec,nativeabi}` + `flashcli-bundle` 的 `flashcli_bundle.infer`。

Windows 上 bundle venv 解释器位于 `bundle_venv\Scripts\python.exe`；选中的 runtime cell 中 Windows Python 原生扩展使用 `.pyd`，`flashcli_bundle` 在加载前通过 `os.add_dll_directory` 注册 runtime/torch/CUDA DLL 目录。`native-abi`/`native-exec` 在本版本仍仅支持 Linux，在 Windows 上会明确 fail closed。

运行时选择由宿主负责：`flashcli run`/`serve`（以及复用同一路径的 flashserver `modelserve` 子进程）在 Go 中解析 v4/旧版环境——包括 CUDA、AMD ROCm 与 `match` 回退——然后把 `FLASHCLI_RUNTIME_ENV_KEY` 注入 infer 子进程；若选中的是 CUDA cell（包括名字里没有 tag 的 v4 符号回退 key），同时注入 `FLASHCLI_RUNTIME_CUDA_TAG`。tag 取自选中的规范 key 或其 manifest `match` 声明；只有两者都不带加速器元数据时才回退到宿主授权 GPU 探测。`flashcli_bundle.infer` 将这些值视为权威，仅对照 manifest 校验 env key，不做任何 NVIDIA GPU 探测。CUDA userland（为 native `.so` 准备/预加载 `libcublas`、`libcudart`）与 torch wheel index 选择只消费注入的 tag。直接执行 `python -m flashcli_bundle.infer` 必须设置 `FLASHCLI_RUNTIME_ENV_KEY`；key 本身不带 tag 语法的 CUDA cell 还需设置 `FLASHCLI_RUNTIME_CUDA_TAG`。

### 禁止事项（避免再次跑偏）

- **不要**在 bundle venv 里 `pip install flashcli` — infer 在 `flashcli-bundle[infer]` 中。
- **不要**把主机 ``site-packages`` 或主机 ``flashcli`` 放进 bundle 进程的 ``PYTHONPATH`` — 否则主机的 ``huggingface_hub`` 1.x 会泄漏到 bundle（实现 bug，非设计）。

`activate_bundle()` 还会把 **bundle 根目录** prepend 到 `PYTHONPATH`，以便 `import entry` / `flash_rt`。

## 与 FlashRT 的边界

| 职责 | flashcli | Model Bundle |
|------|----------|----------------|
| Bundle ref / FlashHub | ✓ | |
| `flashcli-bundle.json` | | ✓ |
| FlashHub 拉取 / 本地 `path` | ✓ | |
| bundle venv、PYTHONPATH、pip | ✓ | `python_dependencies` |
| OpenAI + Anthropic HTTP（`serve`） | ✓ | |
| `RunEngine` / `ServeEngine` | | ✓ |
| `flash_rt`、`*.so`/`*.pyd` | | ✓ |

flashcli **不** pip 依赖 `flash-rt`。`import flash_rt` 仅在 `activate_bundle()` 之后可用。

## 数据流（`flashcli run flashcli-bundle/pi05_libero:1.0.5`）

```mermaid
sequenceDiagram
  participant U as 用户
  participant CLI as flashcli（Go host）
  participant FH as flashhub
  participant Pre as preflight
  participant W as weights
  participant Venv as venv
  participant CUDA as cuda.Ensure
  participant Infer as flashcli_bundle.infer

  U->>CLI: flashcli run flashcli-bundle/pi05_libero:1.0.5
  CLI->>FH: 拉取 repo index（若未 sync）
  FH-->>CLI: files[] + download_url
  CLI->>FH: 同步公共文件 + 声明的 runtime 目录
  CLI->>Pre: env key + native cell + host ABI
  CLI->>W: ensure 权重（+ post_pull/extra_pull）
  CLI->>Venv: 创建 bundle venv + torch 依赖
  CLI->>CUDA: CUDA userland（SONAME + dlopen）
  CLI->>Infer: re-exec: bundle python -m flashcli_bundle.infer
  Note over Infer: bundle venv: flashcli-bundle[infer] only
  Infer->>Infer: activate + 本地 checkpoint + RunEngine/ServeEngine/script
```

**Entry modes**: `engine`（默认）加载 `RunEngine`/`ServeEngine` 并解析 manifest CLI 选项；`script` 将 argv 透传给 bundle 入口脚本。主机侧消费 `--checkpoint` 覆盖权重解析，但不会把它注入 engine argv。

**Backends**：`entry.kind` 选择 `python`（re-exec，如上）、`native-exec`（主机 spawn）或 `native-abi`（主机 `dlopen`）。见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)。

**Bundle 解析顺序**：本地 positional path（含 `flashcli-bundle.json` 的目录）> 已 sync 的 bundle 缓存（`bundles/<cache-key>/` 下 bundle marker）；FlashHub ref 由 `bundle sync` 同步。

**Runtime cell 选择**（`flashcli` 与 `flashserver` 共用）：

1. 本机的精确 `environments` key（NVIDIA：`sm<sm>-cu<cuda>-<os>-<arch>-py<abi>`；AMD：`gfx<arch>-rocm<tag>-<os>-<arch>-py<abi>`）；
2. environment 上显式的 `match` 块（可以忽略 runtime tag）；
3. 按分数兜底（`preflight.ScoreEnvKeyMatch`），只在 vendor/加速器/OS/arch/Python 一致的 cell 中选，并优先同一 runtime 大版本；不会跨厂商或跨 gfx/SM 架构。

宿主 key 的 CUDA 以共享 GPU 探测接口（`gpu.ProbeHost`：NVML 优先，`nvidia-smi` 进程回退）提供的**驱动能力**优先，其次才是本机安装的 `nvcc`；AMD 在原生 Linux 通过同一 GPU 模块（`amd-smi`/`rocminfo`）检测；原生 Windows 的 Intel 支持通过平台适配器（DXGI + Level Zero + WDDM 计数器）得到架构 token 与 Level Zero runtime 能力；Windows+WSL 的 Linux 适配器通过 `/dev/dxg` + DXCore/D3DKMT 探测并独立报告 ZE/SYCL 能力，OS 段保持 `linux`。Windows+WSL 安装/修复/升级会在 FlashServer 专用 WSL 发行版内预置客户机 Intel 运行环境。原生 Linux Intel 仍为后续适配器，同样保持 `linux` OS 段。要求比主机运行时更新的 cell 会被直接拒绝（不会等到 `dlopen` 才失败）；跨架构兼容必须在 manifest 显式声明，架构不一致的 cell 永远不会被选中。AMD WSL 走 `/dev/dxg` 而非 `/dev/kfd`，暂不检测/支持。

## 权重缓存：下载完整性 vs 就绪（离线保证）

两项独立检查，刻意分开：

1. **主机 —— 下载完整性。** 列出远端文件集（并应用 bundle 的 `allow_patterns`）后，主机在**传输前**把预期集写入 `<weights_dir>/.flashcli_download.json`（`path`、`size`）。只有清单内每个文件都存在且 size 匹配时才算完整。下载失败时保留预期集，下一次只补缺失/大小不符的文件；下载进行中或中断时，`<weights_dir>/.flashcli_download.incomplete` 存在。该检查与模型无关，绝不含 bundle 专属文件名。主权重与每个 `extra_weights` 目标各自有清单。
2. **Bundle —— 就绪。** `flashcli-bundle.json` 声明 entry 需要什么（`allow_patterns`、`require_any_patterns`、`require_norm_stats`）；主机仅用这些规则判断“该 bundle 是否可用”。

**网络策略 —— `run`/`serve` 本地优先：**

- 有**完整的下载清单** → 本地校验 + bundle 就绪（不联网）；
- 清单文件存在但无法解析时**绝不**当作完整清单，主机会重新列远端；
- 清单缺失或不完整时，`run`/`serve` 自动准备（需要联网）并按预期集续传；显式 `flashcli pull` 总是重新列远端并重写预期集，即使本地清单已完整。

因此**一旦准备成功**（bundle 树 + 权重 + venv/依赖），此后每次 `run`/`serve` 都**离线可用**。只有产物缺失、显式 `flashcli pull` 或协议 `CACHE_SCHEMA_VERSION` 变化需要升级 venv 内 `flashcli-bundle` 时才需要联网。

清单存在但**不完整时绝不接受**，即使宽松的 bundle 就绪判定会通过；中断的下载可凭已记录的预期集续传。

## 权重下载传输（内置 + m314dl 加速器）

`go/internal/weights` 负责传输层；Hub 协议（列表、解析 URL、token、allow_patterns、manifest）保持不变。

- **内置下载器（始终可用）。** 大文件按 4 MiB 分片，通过 HTTP/1.1、最多 64 个连接、浏览器 User-Agent、单次重定向解析、每个分片的 part 文件支持续传，并带 stall watchdog。小文件或不支持 Range 的服务器使用单流。
- **m314dl 加速器（可选）。** `host` 按 `FLASHCLI_M314DL_BIN` → `PATH` → `~/.flashcli/tools/m314dl/<version>/` → 按需下载（国内镜像开启时 Gitee 镜像 → 上游 GitHub；未开启时 GitHub → Gitee 镜像）解析。压缩包用 `go/internal/m314dl/m314dl.go` 中固定的 SHA-256 表校验。它以 `m314dl -rpc` 在 loopback 上运行，带随机 token；每个文件是一个 RPC job（`POST /add`、`GET /jobs`、`GET /jobs/{id}` 获取完整日志、`POST /jobs/{id}/stop`）。
- **进度。** `go/internal/progress` 把传输聚合成一行：文件数、字节、百分比和当前速率（1 秒窗口速率，不是全程平均）。CLI 输出和 `flashserver` job 事件（`/api/v1/jobs`、SSE/WebSocket）都带这些信息，因此下载权重时桌面端状态卡片和任务日志显示相同的速度。
- **失败提示。** 权重下载开始前，`weights` 会按缺失字节数检查剩余空间；传输、解压、安装错误统一经 `errs.Wrap`/`errs.HTTPHint` 追加简短处置建议（释放空间、权限、DNS/超时、HTTP 401/403/404/429/5xx），同时保留 errno 或状态码原文。`flashserver` 每个失败只写一行日志，桌面端横幅显示首行、完整内容看日志。
- **回退契约。** 任何失败（不可用、校验和、job 错误、stall）都对该文件回退到内置下载器。文件仍走正常 `.incomplete` 路径，因此取消的加速器任务可用 m314dl 续传，失败的任务可用内置下载器续传。每个进程只尝试解析一次；多分片模型不会逐文件重试镜像。
- **镜像。** `scripts/mirror_m314dl.sh` 把固定 release 镜像到独立的 Gitee `aodiansoft/flashcli-tools` 仓库的 `tools-m314dl-v<version>` 下（assets + `checksums.txt` + MIT `LICENSE` + `index.json`）。国内镜像开启时先试 Gitee，再试上游 GitHub；未开启时先 GitHub 再 Gitee。镜像缺失不致命。

## Bundle venv 安装器（uv）

bundle venv 默认用 **uv** 创建与安装（仍保持每模型隔离）。uv **不随 flashcli 发布**：`uv.Ensure` 依次解析 `FLASHCLI_UV_BIN` → `PATH` 上的 `uv` → 已供给的副本；否则从配置的 PyPI 索引（国内镜像）按需下载并校验 sha256，安装到 `~/.flashcli/tools/uv/<version>/`。

- 供给优先使用配置的 **PyPI 索引**（最新稳定 wheel，校验 sha256）；索引不可达时先查 **GitHub latest release**，再退回内置默认版本，并下载 **GitHub Release** 的 tarball（Linux）或 zip（Windows），校验 sha256。
- `uv venv --python <base> --seed` 建 venv；`uv pip install --python …` 安装 `flashcli-bundle[infer]`、torch 与 manifest 依赖。协议升级与 CUDA userland 安装也走同一安装器。
- manifest 的 pip 依赖描述的是已安装 distribution，并不都提供 Python 模块。目标 venv 中的 `python -I` 探测返回结构化结果：distribution 元数据与版本必须匹配，`RECORD` 列出的全部已安装载荷文件（Python 模块、原生运行库、许可证和数据）必须位于 venv 内且大小与记录一致。该检查验证安装布局；真正加载模块的运行期 import 仍由对应的推理入口负责。
- 由 host 渲染输出的安装器命令（非 quiet 的前台 `run`/`serve`、CLI `pull` renderer、flashserver/desktop job）通过伪终端运行，让 uv 在被 `lineWriter` 捕获时仍输出字节/百分比进度。Linux 使用 `script(1)`，Windows 使用 ConPTY。host 将 uv 的宽多包进度表聚合成一行简短摘要（包计数、字节数和百分比）：前台终端在同一行原地刷新，绝不回显原始 uv 表格，并且即使 uv 在帧间静默（例如解包大型 wheel），也由 host 每秒用实测已用秒数重绘一次；sink、重定向输出和非交互日志只接收稀疏里程碑。没有 job 的 quiet 命令和 ConPTY 不可用的主机仍走普通管道路径并显示摘要。
- `UV_CACHE_DIR` 默认 `~/.flashcli/cache/uv`（与 `runtimes/` 同文件系统，uv 用**硬链接**共享 wheel，torch/CUDA 重层只存一份）；Unix 设置 `UV_LINK_MODE=hardlink`，Windows 不强制该变量。
- `FLASHCLI_VENV_BACKEND=pip` 是显式逃生口（已弃用）；默认 `uv` 在不可用时明确报错。native bundle 不需要 uv。
- 系统崩溃可能在 uv 缓存里留下写了一半的 wheel。若 uv 报 `WHEEL` 无效/为空，host 会对该安装步骤自动改用 `--no-cache` 重试并重新解包真实 wheel；打包的 bundle wheel 在安装前也会校验完整性。无需手动清缓存即可恢复。
- venv 建好后即可离线使用（uv 只在安装时需要）；`flashcli cache clean` 只清理共享缓存（`~/.flashcli/cache`、基础 Python、uv/m314dl 工具），不影响已建 venv、Bundle、权重、派生运行时缓存，也不清理设备相关的 `stale_models`；`flashcli cache prune` 清理 uv 中不可达的缓存对象（较保守；`cache clean` 才全部清空）。`flashcli du` 显示 bundles、models、runtimes、cache（含 Python/工具）的唯一分配占用，并附加信息性 `runtime_cache` 汇总（已包含在 `models` 中）。
- `flashcli bundle clean <ref>` 只删该 ref 的 runtime；`--runtime-cache` 只删该 ref 的派生运行时缓存（不带 ref 时删所有派生缓存）；加 `--all` 同时删其 bundle 树、权重和派生缓存。共享权重/运行时在还有其他缓存 ref 引用时保留（剩余 bundle marker 即引用计数）。`flashcli bundle clean` 删除所有 runtime；`flashcli bundle clean --all` 重置全部 runtime、bundles、models 和派生缓存。交互模式先打印受影响路径及大小并询问 `Continue? [y/N]`；脚本用 `--yes` 跳过确认及其删除前大小遍历，只打印路径。CLI 删除同时跳过删除前后的全库空间核算遍历，因为结果 `freed_bytes` 会被丢弃；API 清理使用 `host.RemovePaths`，保留该核算供调用方返回。CLI 删除保持同步，并按文件系统条目（文件与目录）显示 `Removing... done/total (percent)`：交互终端在同一行原地刷新，重定向输出只接收稀疏的 10% 里程碑；只有全部条目物理删除完后才返回。
- `flashcli bundle clean --orphans` 清理 bundle marker 的 `bundle_root` 已失效的 bundle/model 缓存、没有有效 bundle root 的 runtime，以及没有可用 marker 的派生缓存；有效缓存不动。删除本地 bundle 或测试缓存后使用。

## 本机目录

```text
~/.flashcli/
├── install.env              # flashcli-bundle[infer] 来源：本地 checkout（源码构建）或 repo/ref（发布安装）
├── mirror.env               # install.sh --mirror 写入（pip/HF/GitHub 镜像）
├── src/                     # --from-source 源码 checkout（构建输入；默认 ~/.flashcli/src）
├── python/                  # 可选：standalone Python，供 bundle venv 使用
├── python-runtime.env       # provision standalone Python 后写入 FLASHCLI_PY<abi>_BIN=…
├── flashserver/             # 守护进程状态：serve-options.json、preload.json、models.json、apps.json
├── logs/                    # flashserver.log + 每模型 serve 日志
├── runtimes/<id>/           # bundle venv + .runtime.json marker
├── bundles/<name>/<version>/.flashcli_bundle.json   # 同步树（所有 environments 共享）
├── cache/repo-index/        # FlashHub listing 缓存
├── cache/uv/                # uv 包缓存（默认 UV_CACHE_DIR）
├── tools/uv/<version>/      # 已供给的 uv 二进制
├── tools/m314dl/<version>/  # 已供给的 m314dl 下载加速器
├── models/store/<source>/<repo>@<revision>-<hash>/     # v4 按实际来源共享的权重 store +
│                                                       #   .flashcli_download.json / .flashcli_download.incomplete
└── models/derived/<bundle-cache-key>/                  # bundle 自有派生运行时缓存（注入为 FLASHCLI_CACHE_DIR）
```

## Bundle 布局（sync 后）

```text
{bundle_root}/
├── flashcli-bundle.json
├── run.py                       # 也可放在 runtime 目录内
├── flash_rt/                    # 可选
└── <runtime-dir>/               # 由 environments.<key>.runtime 声明
    └── *.so / *.pyd             # 从选中的目录就地加载
```

> 仅原生 bundle 省略 `run.py` / `flash_rt/`，C 库放在选中的 runtime 目录（例如 `runtime/<runtime-dir>/substrate/`）。所有已声明 runtime 目录之外的文件都是公共文件，会为每个 environment 下载。

详见 [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

## 模块划分

权威的 host / infer / protocol 包划分与归属规则见 [module_layers.zh-CN.md](module_layers.zh-CN.md)。

## 示例 ref

| Ref | 能力 | 说明 |
|-----|------|------|
| `flashcli-bundle/pi05_libero:1.0.5` | `run` | Pi0.5 LIBERO |
| `flashcli-bundle/groot_n16:1.0.1` | `run` | GROOT N1.6 |
| `flashcli-bundle/groot_n17:1.0.1` | `run` | GROOT N1.7 |
| `flashcli-bundle/qwen3_8b_nvfp4:1.0.0` | `run`, `serve` | Qwen3-8B |
| `flashcli-bundle/qwen36_27b_nvfp4:1.0.0` | `run`, `serve` | Qwen3.6-27B |
| `flashcli-bundle/qwen3_vl_8b_nvfp4:1.0.0` | `run`, `serve` | Qwen3-VL 8B |
| `flashcli-bundle/wan22:1.0.1` | `run` | Wan2.2 TI2V-5B |
| `flashcli-bundle/higgs_audio:1.0.1` | `run` | Higgs Audio |
| `flashcli-bundle/pi05_libero_nexus:1.0.3` | `run`, `serve` | Pi0.5 LIBERO Nexus |

见 [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

## 相关文档

- [module_layers.md](module_layers.md) — 三层模块归属与 import 规则
- [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md) — bundle ref + 运行时流程
- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) — manifest 与 entry 规范
- [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) — 执行 backend（`entry.kind`）与原生契约
