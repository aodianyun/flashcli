# flashcli 模块分层

[English](module_layers.md) · **简体中文**

三层：**Go 主机** + 协议包（`flashcli-bundle`）+ infer。本文是**模块放哪**的判定清单与 import 规则。

## 模块归属判定（核心）

**先问谁 import，再决定放哪：**

| 使用情况 | 放哪里 | 不要放 |
|----------|--------|--------|
| **只有** `flashcli`（Go host）用到 | `go/internal/` | `flashcli_bundle/` |
| **只有** `flashcli_bundle.infer` 用到 | `flashcli_bundle/infer/` | `flashcli_bundle/` 协议根 |
| **host 与 infer 都用** | `flashcli_bundle/`（protocol） | 拆成两份拷贝 |

```text
仅 host  → go/internal/
仅 infer → flashcli_bundle/infer/
两者都用 → flashcli_bundle/（protocol，dependencies = []）
```

**Protocol 不应包含（即使零 pip 依赖也算越界）：**

- Host 专有：Hugging Face 权重下载、`huggingface_hub`、GitHub release 下载、standalone Python 安装/探测、FlashHub sync 组装、re-exec
- Infer 专有：FastAPI/uvicorn、engine loader、HTTP serve 栈、bundle venv 内 Typer 入口

**允许在 protocol 的「共享编排」**（host/infer 各注入依赖，不 duplicate）：

- `activate_core.py` — pip/venv 通过回调注入
- `cache.py` / `weights.py` — resolve 共享；HF **下载实现**与 `extra_weights` 按文件拉取在 Go host（`go/internal/weights`）
- `post_pull.py` — run/pull 后 host 与 infer 都可能触发

**Re-export 不是放 protocol 的理由：** host/infer 的薄 re-export 仅为稳定 import 路径；若逻辑只在一层使用，应直接放在该层。

Go host 内部还有一条必须遵守的拆分：

| 使用方 | 放哪里 | 不要放 |
|--------|--------|--------|
| **`flashcli` CLI 与 `flashserver` 都用** —— 缓存发现、权重 key/就绪判断、runtime ID/路径、磁盘统计、ref 路径解析、清理 | `go/internal/host` | `go/internal/cli`、`go/internal/server` |
| **仅一个前端用** —— 参数解析、渲染、HTTP handler、进程启动 | `go/internal/cli` 或 `go/internal/server` | `go/internal/host` |

**模型专属逻辑绝不放在 host：** 前向、预处理/后处理、模态形状/dtype、option→端口映射与默认值都属于 bundle——Python `entry`，或（native kind）model-runtime `.so` + manifest `native` 声明/运行时 port 描述符。`go/internal/` 只承载**与模型无关的协议管道**（例如按 bundle 声明的端口构造 ABI 载荷）。在 host 里写死某模型的常量、形状或预处理即为缺陷。

**Host 专有代码**位于 `go/internal/`（Go）。示例：`weights`（HF/ModelScope 下载、`post_pull`）、`flashhub`（sync）、`venv`/`pythonprovision`、`inferexec`/`nativeexec`/`nativeabi`、`cli`。

## 分层概览

| 层 | 语言 / 安装 | 可 import | 禁止 |
|----|-------------|-----------|------|
| **Protocol** | Python `flashcli-bundle`（`dependencies = []`） | `flashcli_bundle.*`（除 `infer`） | fastapi/uvicorn/torch、`flashcli_bundle.infer` |
| **Host** | Go 二进制（`go/`） | 执行边界上的 `flashcli_bundle.*`（protocol） | `flashcli_bundle.infer` |
| **Infer** | Python `flashcli-bundle[infer]` + manifest deps | `flashcli_bundle.*`（含 `infer`） | `huggingface_hub`（权重下载） |

```text
Host (Go) ──re-exec/exec──► flashcli_bundle.infer ──► flashcli_bundle (protocol + [infer])
```

Go 主机**不** import Python infer 包；它以子进程启动（或驱动原生 backend）。

## Protocol 模块（`flashcli_bundle/`）

共享类型、manifest/options、paths、FlashHub client、preset/weights/cache 逻辑的规范归属（不含 HTTP serve 栈、不含 HF hub）。

| 模块 | 职责 |
|------|------|
| `protocol.py` | `RunEngine` / `ServeEngine` / 请求类型 |
| `manifest.py`、`manifest_ext.py` | manifest 加载 + 布局校验 |
| `manifest_resolve.py`、`help_text.py` | 仅用于 help 的 manifest 解析 |
| `options.py`、`catalog.py`、`preset.py`、`preset_ref.py` | ref 解析、preset 视图 |
| `paths.py`、`marker.py`、`context.py`、`errors.py` | 路径、marker、激活上下文 |
| `flashhub.py`、`flashhub_errors.py` | FlashHub index/manifest 下载 |
| `openai_compat.py` | OpenAI 兼容 helper（不含 starlette） |
| `native*.py`、`layout.py`、`checkpoint.py`、`weights_spec.py` | bundle 布局 + checkpoint 规则 |
| `runtime/detect.py`、`runtime/requirements_spec.py`、`runtime/mirror.py` | torch wheel index/URL 辅助、pip spec、已安装 wheel 的 `RECORD` 探测、镜像（不做 GPU 探测） |
| `util/download_progress.py` | HTTP 下载（延迟加载 tqdm） |
| `cache.py`、`post_pull.py`、`resolve.py`、`weights.py`（解析）、`activate_core.py`、`runtime_cache_spec.py` | 两层共用；下载/HF 逻辑留在 host；`cache.py` 同时提供可选运行时缓存 helper |

**非 protocol（host-only）：** 权重下载、FlashHub sync 组装、venv 供应、re-exec —— 全在 `go/internal/`。

## Host（Go，`go/internal/`）

命令树、FlashHub sync、权重下载、preflight、venv、backend 分派。**不** import Python infer 代码。

| 包 | 职责 |
|----|------|
| `host` | **CLI 与 flashserver 共用的缓存/运行时服务层**：marker、bundle 行/可用性/serve 能力、权重 key/就绪、每 bundle 运行时路径/大小、派生运行时缓存路径/准入/环境变量/清理、磁盘统计、ref 路径解析、清理 |
| `modelview` | flashserver 的模型视图：model id、缓存 ref 分组、alias 路由、就绪行（CLI 不 import） |
| `apps` | 应用安装/准备/setup/激活与状态判断（flashserver + 桌面端；CLI 无 app 命令） |
| `modelrun` | flashserver 的 serve 子进程监管：日志名、tail、就绪 |
| `cli` | 面向用户的命令（`run`/`serve`/`pull`/`bundle`/`models`/`cache`/`doctor`/`du`/`upgrade`/`version`） |
| `ref`、`modelref`、`flashhub` | ref 解析、FlashHub model id 解析 + 设备作用域 alias 缓存、FlashHub index + 树同步 |
| `device` | 持久化 FlashHub 设备身份存储（schema/原子初始化/锁/回滚）、冻结的旧版 v1 首次派生 + 随机兜底、平台状态路径与显式派生刷新 |
| `deviceid` | alias 缓存与缓存清理共用的不可逆 device tag 哈希（不持久化原始 id） |
| `weights` | HF/ModelScope 下载、缓存、`post_pull`、`extra_pull`；内置分片下载器与可选的 m314dl 加速/RPC 后端 |
| `m314dl` | 解析/按需下载固定版本的 m314dl 加速器（按镜像开关决定 Gitee/GitHub 顺序，SHA-256 校验）及其本地 RPC 客户端 |
| `preflight`、`native`、`hostabi`、`cuda` | env-key 匹配、native cell 校验、宿主 ABI、CUDA userland |
| `venv`、`pythonprovision`、`bundlewheel` | bundle venv 创建、基础 Python 供应，以及安装器与 CLI 共享的预构建 `flashcli-bundle` wheel 选择/校验 |
| `inferexec`、`nativeexec`、`nativeabi` | 执行后端（`entry.kind`） |
| `manifest` | manifest 解析 + 校验 |
| `server` | `flashserver` HTTP API（`go/internal/server/openapi.yaml`）+ `/api/v1/ws` 状态流、模型生命周期/任务、内嵌控制台（`go/internal/server/web`、`go/internal/server/console`） |
| `runtimecontrol`、`runtimeclient`、`controlfile` | `flashserver-agent` loopback 控制面（状态/安装/升级/日志/SSE、跨进程锁、control 文件发现）及宿主侧 HTTP 客户端；Windows 原生适配器（每用户 daemon + Job Object，复用或终止 PID 前校验可执行文件归属）与 WSL 适配器 |
| `winjob` | Windows kill-on-close Job Object 封装，供原生 Agent daemon 与模型 serve 子进程使用 |
| `winproc` | Windows PID 文件归属校验：复用或终止前检查进程可执行文件路径 |
| `setup` | `flashserver-setup`：Linux systemd 单元；Windows 原生当前用户安装/Agent HKCU 登录项；Windows WSL 形态（`flashserver_ubuntu` 发行版 + `flashserver-wsl` 登录任务 + 防火墙规则 + 在 FlashServer 专用发行版内预置/验证 Intel GPU compute/SYCL 运行环境）；安装/修复时强制 native/WSL 形态互斥（已安装产品登记、形态标记、磁盘安装状态）；设备身份迁移/重置；卸载/清理 |
| `serveopts`、`gpu`、`system`、`progress`、`mirror` | 已保存的每模型 serve 参数、共享算力资源探测（`gpu.Monitor`/`ProbeHost`/`ProbeSnapshot`，统一 `Device`/`RuntimeCapability` 契约，NVML/AMD/Intel 适配器含 Windows+WSL DXCore/D3DKMT + ZE/SYCL 探测，内部静态缓存 + 实时动态遥测，`gpu.HostMemory` 提供宿主内存/cgroup 快照）、宿主能力探测、任务进度、镜像环境 |
| `cpustat`、`hostinfo`、`autostart` | 共享平台适配器：宿主 CPU 事实（型号、物理/逻辑核心数、MHz、整机/每核心计数器、负载均值、cgroup 配额）、内核版本/WSL 事实，以及 installer、runtime Agent 与 server 共用的 autostart/start-once 标记路径与读写契约 |
| `paths`、`runtime`、`selfupdate`、`postpull`、`version`、`errs` | 支撑 |

`go/cmd/` 下的二进制只做参数解析与组装：`flashcli`（CLI）、`flashserver`（守护进程 + 控制台）、`flashserver-agent`（本地控制面）、`flashserver-setup`（安装包使用的安装后端）。桌面客户端（`desktop/`，Rust/egui）在 Go 模块之外，只通过 HTTP API 通信（见 [architecture.zh-CN.md](architecture.zh-CN.md#本地服务栈desktopflashserverflashserver-agentflashserver-setup)）。

## Infer 模块（`flashcli_bundle/infer/`）

bundle venv 入口：`python -m flashcli_bundle.infer run|serve`。

| 模块 | 职责 |
|------|------|
| `__main__.py`、`app.py`、`cli.py` | bundle argv + 分派 |
| `engines/*`、`serve/*` | engine 加载；`serve/app.py` 按能力挂载 host 自有的 OpenAI/Anthropic 路由及已文档化的扩展 job 路由（[bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)） |
| `deps.py`、`runtime/bundle_venv.py` | bundle venv pip（只读路径） |
| `bundle/resolve.py` | `activate_for_preset`（infer 激活路径） |

**仅 re-export**（共享 protocol）：`preset.py`、`preset_ref.py`、`cache.py`、`runtime/mirror.py` 等。

**infer-only wrapper**：`bundle/weights.py`、`bundle/activate.py`。

## Enforcement

- **Protocol** `flashcli-bundle/pyproject.toml` 保持 `dependencies = []`；infer extra 含 serve 栈、不含 `huggingface_hub`。
- **执行 ABI / host 对等**由 `tests/contract/conformance/` 强制（命令面对等、Py↔Go execution ABI 一致、re-exec/原生 backend）。
- **平台探测各有唯一归属**：直接 `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo` 调用以及 `/proc/meminfo`/`/sys/fs/cgroup/memory` 读取只留在 `go/internal/gpu`；`/proc` CPU/cgroup 读取只留在 `go/internal/cpustat`；内核/WSL 读取只留在 `go/internal/hostinfo`；autostart 标记路径/内容与读写在 `go/internal/autostart`。`go test ./internal/architecture/...` 会遍历 `go/internal` 下所有非测试 Go 文件以强制 `/proc`、自启动与低层 GPU 契约（只豁免拥有该契约的包）；前端守卫覆盖 `cli`/`server`/`preflight`/`device` 中的厂商工具调用。`preflight.DetectGPU` 从 `gpu.ProbeHost` 转换且不得自有缓存或调用其他 GPU 探测；调用方不得再添加 GPU 缓存、宿主内存/CPU 探测或标记状态实现。
- **运行时选择由宿主负责**：Go `run`/`serve` 解析 runtime cell 后注入 `FLASHCLI_RUNTIME_ENV_KEY`，CUDA cell 还注入取自选中 key 或其 manifest `match` 声明的 `FLASHCLI_RUNTIME_CUDA_TAG`。Python `flashcli_bundle` 不探测宿主 GPU，也不选择 runtime cell：`resolve_bundle_env_key` 只对照 manifest 校验 host key，`runtime_env.py` 只解析 key/tag，`runtime/detect.py` 只把 CUDA tag 映射为 torch wheel index/URL。`flashcli_bundle.infer` 消费这些值完成 torch 安装和 CUDA userland 准备。
- **Go host** 由 `go test ./...` 覆盖。
- **共享 host 逻辑**由 `go/internal/host` 测试 + `go/internal/cli` 的 `du`/`models list`/`bundle clean` 测试强制，这些测试走 flashserver 同一套 host 函数。运行时缓存路径、准入、大小状态和清理位于 `host`（`runtime_cache.go`）与 `manifest`（`runtime_cache.go`），Python 校验位于 `runtime_cache_spec.py`；禁止在 `cli`/`server` 再写派生缓存遍历或路径解析。禁止在 `cli`/`server` 再写 marker 遍历、权重就绪判断、大小遍历或清理路径解析；新逻辑放进 `host` 并同时覆盖两个前端。
- Python host（`src/flashcli/`）已移除；不要重新把 host 专有代码放回 `flashcli_bundle/`。

详见 [architecture.zh-CN.md](architecture.zh-CN.md)。
