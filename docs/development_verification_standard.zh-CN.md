# 开发验证规范

[English](development_verification_standard.md) · **简体中文**

本文是**合并到 `dev` 之前**验证变更的权威流程。发布门禁是另一套流程，见 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md)。新增或修改测试的规范见 [testing_standard.zh-CN.md](testing_standard.zh-CN.md)。普通 PR 不是发布步骤，不要求运行 `release`、install smoke 或准备发布证据。两次发布之间可以合入多个普通 PR；只有维护者决定发布时才启动发布规范。

测试体系有四个维度：

| 维度 | 表达 | 位置 |
|---|---|---|
| **层级 tier** | 执行边界与隔离 | `tests/` 下第一层目录 |
| **模块 module** | 归属与功能域 | `tests/` 下第二层目录 |
| **Profile** | 场景与选中的模块 | `tests/profiles.json` |
| **平台变体 platform variant** | OS 执行环境与能力要求（不是不同契约或不同测试套件） | `tests/profiles.json` 的 `platforms.linux` / `platforms.windows` |

profile 默认运行当前宿主 OS 对应的变体。被选中但无法运行的测试是**失败**，不是 skip；不在选中变体中的测试**不收集**。Linux 通过不能替代 Windows 证据：同一份共享契约测试和相同的 Go 测试包入口必须在两个变体都原生执行。平台变体只提供环境能力，不改变 API，也不为共享测试维护宿主专属过滤器。Windows 上只有传 `--with-wsl` 才会显式追加 Linux 变体，不存在隐式 WSL 回退。profile 名与 JSON 键统一使用 `snake_case`。

## 1. 分支与提交规则

- 默认从 `dev` 拉 `feat/<topic>` 或 `fix/<topic>` 分支，PR 回 `dev`。
- **绝不直接提交或推送 `dev`。** `dev` 只接受 PR，包括所谓“本地”维护、版本号变更和 release notes。请在本地分支完成改动，经评审后由 PR 合入。不在 `origin/dev` 上的提交不能作为发布 tip：`scripts/test.py release` 会拒绝启动门禁，除非 HEAD 可从 `origin/dev` 到达。
- 绝不直接提交 `main`。`dev` → `main` 由维护者批准并**只做 fast-forward**，不 squash、不生成 merge commit；见 [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow)。
- 一个提交只做一个逻辑变更，不要把无关代码、重构和文档混在一起。
- **修复根因，而不是修复症状。** 不得用吞掉异常、忽略错误、跳过校验、特判环境或仅增加重试回退等方式打补丁掩盖不变量破坏。实现与权威规范不一致时，必须明确修正共享模型或规范本身（含中文镜像），并为失败路径补充回归测试。临时 workaround 必须经维护者明确批准，在评审报告中记录，并写明移除条件。

## 2. 前置条件

| 要求 | 说明 |
|---|---|
| Go >= 1.24 | 辅助脚本可用 `GO=/path/to/go` 指定二进制。 |
| `flashcli-bundle` 可编辑安装 | `pip install -e "./flashcli-bundle[infer,test]"`。 |
| Rust MSVC（desktop profile） | 在 `desktop/` 执行 `cargo test`；Windows UI Automation 还需要已构建桌面 exe 和桌面 API。 |
| 原生平台工具链 | Linux 变体需要 Linux 工具；Windows 变体在 Windows 上原生运行，使用 PowerShell 和 Windows 二进制。 |
| Git for Windows Bash | 含 `bash` 构建/测试步骤的 Windows profile 会解析 Git Bash（或 `FLASHCLI_BASH`）；`test_env_check.py` 拒绝 WindowsApps 的 WSL 别名。 |
| WSL（Windows 上可选 Linux 覆盖；完整 `release` 必需） | Windows 上完整 `release` 需要一次性 `flashserver_test_ubuntu24` 发行版（Linux gate/测试），以及专用一次性 Ubuntu 22.04 测试发行版（Linux 包安装 smoke）；普通 profile 只在传 `--with-wsl` 时使用 WSL。 |
| root / 管理员步骤 | Linux `install_smoke` 和 release/install 步骤需要 root；共享专用 WSL 默认 root 运行（`FLASHCLI_WSL_USER` 可覆盖）。Windows clean-VM 安装器/CLI 步骤需要 Hyper-V、`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` 以及 `clean-no-wsl-v3` / `wsl-ready-logon` checkpoint（分别可用 `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` / `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` 覆盖）；`test_env_check.py` 和 `test_env_prepare.py` 会在任何构建前校验该变量、本地 VM 与 checkpoint。已是管理员时 UAC 为 0 并直接运行；否则只读 VM 状态探测与声明的 smoke 步骤共享一次人工 UAC 启动的每工作区 broker。 |
| NVIDIA GPU | 默认是 `gate`、`scheduler`、`desktop.platforms.windows` 及其他声明 `gpu_block` 变体的必需能力；`test_env_check.py` 报告缺失，除非显式传 `--skip-gpu`。 |
| 网络 | `flashhub`、`gate`、`install_smoke` 及访问 FlashHub/PyPI 的 release 运行需要。显式环境代理覆盖 Windows 系统注册表代理，并保留 `NO_PROXY`/`no_proxy` 绕过项，与浏览器行为一致。 |
| 测试缓存 / 一次性环境 | 复用已准备环境/工具链/venv/发行版/VM 基础并缓存耗时大项；大体积固定资源（权重、准备好的 bundle/模型、wheel/uv 缓存、干净 rootfs/黄金 VM 镜像）可预置在 `dist/` 或配置的缓存根（`FLASHCLI_TEST_WSL_ROOT`、`FLASHCLI_ACCEPTANCE_HOME`）中，并通过链接/复制/overlay 注入一次性环境。测试临时文件默认位于同一磁盘上 checkout 旁的 `<checkout>-test-tmp`（例如 `D:\flashcli-test-tmp`），Go/uv 缓存与发布会话位于被忽略的 `dist/` 下（`dist/cache/go-build`、`dist/cache/uv`、`dist/release-cache`），仓库位于非系统盘时不会占用 Windows 系统盘；可用 `FLASHCLI_TEST_TMP` 与 `FLASHCLI_RELEASE_CACHE` 覆盖。会修改资源的流程先复制；清理只删除本次运行状态/overlay，且在成功、失败和超时都必须执行（见 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) → 一次性环境与大体积资源缓存）。 |

提权只属于显式声明的 Windows 管理员步骤。已是管理员时直接运行，绝不启动或连接 broker；普通人工会话仅用一次 UAC 启动每工作区 broker，并在失败、重试和后续管理员 workflow 中持续复用。普通构建/测试/打包不提升，嵌套提权失败，不保留无人值守 runner（见 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) → 提升权限流程）。

正式 `gate`、`install_smoke`、`release` 运行会用 `git archive` 把已提交 tree 物化到隔离缓存会话，并从干净副本运行；ignored/untracked 开发文件绝不进入证据。`gate` 和 `release` 不允许 `--module` 收窄；普通 `dev`/`pr` 迭代仍使用这里描述的开发工作树。下文正式运行里的 `dist/go` 是该物化目录的私有输出。

四个流程入口分别运行：

```bash
python scripts/test_env_check.py pr
python scripts/test_env_prepare.py pr
python scripts/test_env_check.py pr
python scripts/test.py pr
```

`test_env_check.py` 是只读的：它的 Python extras 检查会从当前磁盘源码编译并导入必需模块、运行 `python -m pytest --version`、通过包元数据校验依赖最低版本（例如 `uv>=0.14`），并要求 `flashcli_bundle` 来自当前 checkout。针对 Windows `install_smoke`/`release`，它还会校验 clean-VM 能力（`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`、本地 Hyper-V VM 及两个必需 checkpoint）；非管理员时使用只读 `hyperv-vm-status` broker workflow，并复用后续 smoke 步骤所需的一次 UAC broker。`test_env_prepare.py` 使用 uv 或标准库 venv 创建专用的 `dist/test-env` 虚拟环境并把仓库依赖安装到其中；uv 使用复制模式，使一次性 venv 与缓存 inode 隔离。准备会根据状态处理：完整 venv 直接跳过，缺少模块或过期的仓库 extras 原地安装/升级，解释器不健康或增量安装后仍不完整时直接报错并提示 `--recreate`，绝不自动重建。它还会校验 Windows `install_smoke`/`release` 的 clean-VM 资源，自动发现拥有两个 clean checkpoint 的唯一本地 VM 并把选择保存到 `dist/cache/test-harness.json`（也可用 `--windows-install-smoke-vm NAME` 显式指定），在无匹配 VM/checkpoint 时提前失败并给出修复提示；`test.py` 与 `test_env_check.py` 在 `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` 未设置时读取该保存选择。系统工具、GPU 驱动、WSL、VM 和虚拟化能力本身继续由对应标准安装器负责。`test.py` 会在执行测试前自动运行一次共享快速环境检查，不准备、不安装，也不管理提权 worker。管理员工作流使用独立的 `scripts/elevated_runner.py` 客户端和 worker。专用 venv 存在时，`test_env_check.py` 和 `test.py` 会先确认解释器可启动并切换到该环境；`--recreate` 重建全部选中环境，`--recreate-venv` 与 `--recreate-wsl KIND` 只显式重建指定角色。

Windows 上需要 Linux 覆盖时，在 `test_env_prepare.py` 和 `test_env_check.py` 后加 `--with-wsl`。准备阶段创建或复用一套由所有 profile 共享的专用 WSL 环境，无需克隆发行版即可把其 editable `flashcli-bundle` 重新绑定到当前 checkout，并配置可移植的 Git 访问。缺少或过期的仓库 Python extras 会原地修复；已就绪的发行版不会仅因配置步骤被重启，非仓库前置条件会提示使用标准安装器而不会触发重建。检查会验证源码绑定、安装版本和 Git 可读性。`test.py` 只使用该环境，成功或失败后都保留。只有 `test_env_prepare.py --with-wsl --clean` 才删除，`--recreate` 或定向 `--recreate-wsl KIND` 才显式重建。

`test.py` 会在构建或测试前，对本次选中 profile 的并集自动执行一次快速本地环境检查。检查失败会打印准备命令并且不执行任何测试。独立运行的 `test_env_check.py` 使用同一实现；`--network` 启用更深入的实时服务探测，并使用 Windows 系统代理（注册表加环境覆盖，保留 `NO_PROXY`），避免浏览器可访问的 endpoint 被误报为不可达。

只构建测试用二进制：

```bash
bash scripts/build_dev_bins.sh
```

Linux 上产出 `dist/go/flashcli-linux-amd64` 和 `dist/go/flashserver-linux-amd64`。Windows 上 runner 的 `dev-bins` 步骤会构建注入项目版本号的 `dist/go/flashcli-windows-amd64.exe`；`e2e/windows` 还会构建临时 `flashcli.exe`。**不要**为了测试运行 `scripts/build_go.sh`：它构建发布资产，普通 pytest 套件不用。Windows 上绝不能借用 Linux 二进制。

## 3. 测试目录

```text
tests/
  unit/
    bundle/        bundle manifest、依赖、infer、runtime layout
    models/        bundle 内模型辅助逻辑
    runtime/       CUDA userland、native ABI、注册顺序
    scripts/       构建脚本 bootstrap
    serve/         host 自有的 OpenAI/Anthropic 协议
  contract/
    conformance/   命令面与 execution-ABI 对等
  integration/
    apps/          apps API + fake FlashHub
    cli/           真实 CLI 接口
    server/        真实 flashserver API
    serve/         真实 ServeEngine 协议矩阵
    sync/          离线 FlashHub 同步
  e2e/
    gateway/       真实 daemon 网关 + scheduler 子进程
    bundle/        真实 bundle run/serve
    scheduler/     真实 GPU 调度 + host GPU 上报
    flashhub/      live FlashHub/PyPI 契约
    runtime/       install/runtime 矩阵
    flashrt/       真实 FlashRT 头文件与 ABI echo
    desktop/       Windows UI Automation
    windows/       原生 Windows CLI/Python-infer run/serve 及 setup/Agent/daemon 生命周期验收
  release/         发布构建、安装与产物检查
  bench/           仅 benchmark 辅助测试
  support/         路径、能力检查、fake 服务
  profiles.json    profile 与模块注册表
```

Go 测试保留在对应 package 下（`go/internal/*`）。聚焦 profile 使用 `go test ./internal/<area>/...`；默认 Go 套件是 `go test ./...`。

### 与平台无关的功能契约

开发遵循 [architecture.zh-CN.md](architecture.zh-CN.md#跨平台模块边界必读) 的跨平台边界以及 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) 的调用方契约规则：

- 共享功能模块在每个支持的 OS 上只有一份调用方可见 API 和行为契约。OS 机制（路径、可执行后缀、权限、信号/进程/Job 控制、服务/提权、包环境准备、硬件/ABI 探测）放在带 build tag 的平台适配器内部。`runtime.GOOS`/`platform.system()` 等环境读取只允许出现在很薄的宿主默认入口/构造器中，用于构造显式宿主事实或选择适配器；核心策略接收显式事实或注入的能力，不根据环境宿主 OS 分支。
- 共享测试模拟不关心实现的调用方：在两个 OS 上调用相同 API、做相同期望，并通过 fake 或显式平台适配器注入 OS 相关副作用。测试不得读取宿主 OS，也不得根据路径分隔符、`.exe`、权限位、信号名或 OS 专属错误文案分支。只有系统调用边界的真实 OS 适配器测试可以使用 build tag，且绝不替代共享契约测试。
- 业务/功能行为绝不按平台分叉：不为其创建 OS 专属副本、平台 fixture 或 profile 排除。真实 OS 适配器集成测试只是很薄的边界验收层，不是另一套功能测试；如果业务预期随 OS 改变，应修复抽象。
- 成对 profile 变体使用相同的 Go 包入口（默认 `./...`）和相同的共享 Python 测试。平台变体只能改变所需环境能力、真实适配器步骤以及声明的 GPU/安装步骤，不得为共享模块维护宿主专属白名单。
- 共享测试不得新增宿主 OS 分支、重复的平台测试文件或平台专属 profile 排除。若必须改变 OS 相关契约，先把机制移入适配器，并补平台无关契约覆盖；平台标签文件仅限窄范围真实 OS 适配器集成测试。

## 4. Profiles

`tests/profiles.json` 是唯一事实来源。每个 profile 是一个场景，显式声明 `platforms: {linux, windows}` 变体；每个变体声明自己的必需能力、预算以及选中的路径/模块/命令。profile 没有隐式 OS 回退：运行时只选择当前宿主对应的变体，缺失变体会在 preflight 失败并给出修复提示。

| Profile | Linux 变体 | Windows 变体 | 用途 |
|---|---|---|---|
| `dev` | 共享 unit/contract + Go `./...` | 同样的共享测试和 Go `./...` 在 Windows 原生执行；只有真实 OS 适配器测试使用 build tag | 每次修改 |
| `pr` | dev + 真实 Linux dev 二进制的 integration | 同一套共享 integration 在 Windows 原生执行；只有真实 POSIX native-exec/ELF 适配器 fixture 保留平台标签 | PR / 合并 `dev` 前 |
| `gateway` | gateway 模块 + server Go 测试 + dev 二进制 | 同一 gateway 模块：共享 server Go `./internal/server/...`、gateway E2E 和 dev 二进制在 Windows 原生执行 | 网关/API 改动 |
| `scheduler` | scheduler 模块 + 真实 GPU 矩阵 + 覆盖率，默认要求 GPU | scheduler 模块 + 覆盖率 + 共享 host-GPU 上报 + 真实原生 Windows GPU 模型矩阵（`tests/e2e/scheduler/scheduler_windows.py`：预加载、LRU 模型切换、崩溃恢复、空闲停止/重启） | 调度/放置改动 |
| `heavy` | unit/contract/integration + gateway/bundle E2E | 共享 unit/contract/integration + gateway/bundle/host-GPU E2E 在 Windows 原生执行 + `e2e/windows` 原生验收 | 合并 `main` / RC 前 |
| `flashhub` | live FlashHub/PyPI 契约 | 同一套 live Python 与 Go 包契约在 Windows 原生执行（不用 Linux 替代） | nightly / 发布前 |
| `github` | uv GitHub release fallback | 同一套 uv GitHub fallback Go 测试在 Windows 原生执行 | GitHub fallback 改动 |
| `runtime` | Linux runtime/安装矩阵 | Windows runtime/venv/uv/provision/cache 契约测试；只有真实 POSIX root/权限/ELF runtime 适配器检查保留 Linux 标签 | runtime 改动 |
| `flashrt` | 真实 FlashRT 头文件与 ABI echo | 只有存在 Windows FlashRT 头文件/产物时才声明 | native ABI 改动 |
| `desktop` | `cargo test --manifest-path desktop/Cargo.toml` | `cargo test` + 真实 Windows UI Automation 验收；默认要求 GPU block | 桌面端改动 |
| `cli_commands` | 真实二进制独立 CLI 命令面 smoke | 同一套命令面 smoke 在 Windows 原生执行 | CLI 命令改动；同时被 `gate` 选择 |
| `gate` | Linux 正确性门禁（共享测试、Go `./...`、格式、release 检查、scheduler GPU block） | 原生 Windows 正确性门禁（与 Linux 相同的共享测试和 Go `./...`、Python infer、gateway/scheduler/API 测试、fail-closed lane、Windows GPU block） | 发布正确性门禁 |
| `install_smoke` | Linux 打包 + 强制真实安装/启动 smoke + 独立 CLI 安装/升级/卸载矩阵与干净环境 CLI smoke | Windows 原生+WSL 安装包/embed 构建 + 强制 clean-VM 安装、覆盖重装和 flavor 切换 smoke + 独立 CLI 安装/升级/卸载矩阵与 clean-VM CLI smoke | 发布打包/安装验收 |
| `release` | `gate` + `install_smoke` 的组合；Windows 上 Linux 变体在 WSL 运行 | 原生 Windows `gate` + `install_smoke`；默认完整发布同时跑两个平台 | 发布门禁与打包 |
| `bench` | benchmark 辅助 | benchmark 辅助 | 手动性能工作 |
| `coverage` | 所有 Go 包 | 同一套全 Go 包覆盖率运行在 Windows 原生执行 | 高风险改动前覆盖率审查 |

`windows-python` 取消；其中测试归入 `dev`/`pr`/`heavy`/`runtime`/`gate` 的 Windows 变体以及 `windows` 模块（`e2e/windows`）。不要引入 OS+语言拼接的 profile 名。

在仓库根目录运行：

```bash
python scripts/test.py dev
python scripts/test.py pr
python scripts/test.py gateway
python scripts/test.py scheduler                 # 默认要求 GPU
python scripts/test.py scheduler --skip-gpu      # 显式、可审计豁免
python scripts/test.py heavy
python scripts/test.py flashhub
python scripts/test.py github
python scripts/test.py runtime
python scripts/test.py desktop
python scripts/test.py cli_commands              # 独立 CLI 命令面
python scripts/test.py gate                      # 当前 OS 正确性门禁
python scripts/test.py gate --skip-gpu           # 只豁免声明的 GPU block
python scripts/test.py gate --with-wsl           # Windows：原生 + WSL Linux 门禁
python scripts/test.py install_smoke             # 当前 OS 打包 + 安装 smoke
python scripts/test.py install_smoke --with-wsl  # Windows：原生 + WSL Linux 安装 smoke
python scripts/test_env_check.py release       # 探测选中的发布环境
python scripts/test.py release --list-steps      # 打印可执行发布计划
python scripts/test.py release                   # 默认全平台
python scripts/test.py release --platform linux  # Linux 主机显式局部运行
python scripts/test.py release --platform windows
python scripts/test.py release --fresh           # 绕过命令产物复用和 Go 原生测试结果缓存
python scripts/test.py coverage
python scripts/test.py gateway scheduler
python scripts/test.py pr --module gateway
```

`gate` 和 `install_smoke` 是独立 profile；`release` 只负责组合它们。直接运行 `release` 表示**全平台**：

- Windows 上默认 `release` 先跑原生 Windows `gate` + `install_smoke`，再在一次性 WSL 测试发行版中跑 Linux `gate` + `install_smoke`。Windows 发布机必须有可用 WSL。
- Linux 上默认 `release` fail-closed，因为宿主无法提供原生 Windows 证据；错误信息会给出显式的仅 Linux 命令：`python scripts/test.py release --platform linux`。
- `release --platform linux` 只跑 Linux `gate` + `install_smoke`（Linux 主机原生运行，Windows 主机在 WSL 中运行）；`--platform windows` 要求 Windows 主机且只跑 Windows 变体；`--platform all` 是默认值。
- `--skip-gpu` 转发给选中的 `gate` 变体，只豁免其声明的 `gpu_block`；豁免会写入证据和报告。
- `gate` 与 `install_smoke` 可以独立运行用于调试和打包。只跑 package/install 不会包含正确性门禁，除非同时运行 `gate` 或 `release`。

`gate` 正确性与 GPU 规则：

- 共享的平台无关测试同时包含在 Linux 和 Windows 变体中；Linux 门禁证据不能替代 Windows 门禁证据；
- `gate` 通过声明的 `gpu_block` 默认要求 GPU：Linux 变体运行 scheduler 覆盖率与 scheduler Go/GPU 矩阵，Windows 变体运行真实 GPU doctor/env-key 验收。缺 GPU 或 native ABI 时 preflight 失败并提示 `--skip-gpu`；
- `--skip-gpu` 打印 warning、只跳过声明的 `gpu_block`、继续执行必需的非 GPU 门禁，并记录 `waivers.gpu` 和被跳过的 block 名；
- 豁免后若没有任何可执行测试，运行失败。

`install_smoke` 构建真实安装包并执行真实安装/启动验收。Windows 上构建真实桌面客户端、两种 Inno 安装器（默认 native + WSL）和 embed zip，再在 clean VM 中验证以下场景（并检查进度输出）：干净安装 native（`clean-no-wsl-v3`，不得调用 WSL）；干净安装 WSL（`wsl-ready-logon`）；WSL 覆盖安装 WSL；WSL→native 切换；native→WSL 切换。每个阶段都检查当前 flavor、运行时/Agent ready 与健康状态、payload 哈希、卸载和清理。`windows-installer-ui` 步骤硬超时 1800s（预期预算 900s），每个 clean-VM 场景默认超时 1200s。（`clean-no-wsl-v3` + `wsl-ready-logon`）并写入两份证据（`dist/windows-package.json`、`dist/windows-wsl-package.json`）。打包是普通权限的 `windows-package-build` 步骤；native 与 WSL clean-VM smoke 是独立的 `requires: [admin]` 步骤（`windows-installer-native-smoke` 1500s/600s，`windows-installer-wsl-smoke` 1500s/900s）。某个 flavor 失败时只重试该 smoke，复用已构建的安装包证据。Linux amd64 构建并安装 smoke 原生包，同时交叉构建 arm64 包仅做检查；arm64 主机运行原生 Linux 包变体。`pr`、`heavy`、`gate` 的 Windows 变体还会构建宿主 `flashcli-windows-amd64.exe` 测试二进制，用于 Windows CLI/契约测试。Linux 包构建仍要求 Ubuntu 22.04 基线。`install_smoke` 在 Linux 需要 root。Windows 的 native 安装器、WSL 安装器和独立 CLI clean-VM smoke 步骤使用 Hyper-V（`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`）：已是管理员时 UAC 为 0，否则由人工批准一次 broker UAC 并持续复用；普通打包阶段保持普通权限。宿主 smoke 不是 release 证据。

`--list`/`--list-steps` 只查看选中的变体和计划，不创建 WSL 发行版也不要求能力就绪。`test_env_check.py` 探测选中变体并打印具体的 WSL/GPU 计划。

### Windows 开发执行

Windows 上 profile 默认运行原生 Windows 变体。只有传 `--with-wsl`，或 `release` 显式运行全平台发布中的 Linux 部分时，才使用 WSL。一次性测试发行版为 `flashserver_test_ubuntu24`（见 §7）；`--list`/`--list-steps` 从不创建发行版。没有原生 Windows 变体的 profile 会在 preflight 失败并给出提示，说明可用 `--with-wsl` 获取 Linux/WSL 覆盖；绝不会把 Linux 通过显示成 Windows 通过。除仅支持 Linux 的 `flashrt` 外，所有 profile 均支持原生 Windows 执行。

当显式选择 Linux 变体或由 `release` 选中时，runner 会把 PyPI/代理/HuggingFace、调度端口/缓存和测试超时变量转发进 WSL；路径类变量（`FLASHCLI_ACCEPTANCE_HOME`、`FLASHCLI_SCHEDULER_HOME`、`FLASHCLI_TEST_PY312`、`FLASHRT_INCLUDE_DIRS`）必须已经是 WSL 路径。发行版内的 `~/.flashcli/mirror.env` 同样生效。

`scripts/verify_e2e.sh` 是仅限 Linux 的兼容包装：

| 调用 | Profile |
|---|---|
| `verify_e2e.sh` | `pr` |
| `verify_e2e.sh --heavy` | `heavy` |
| `verify_e2e.sh --heavy --network` | `release --platform linux`（显式 Linux 局部运行；完整全平台发布需要 Windows 证据） |
| `verify_e2e.sh --network` | `pr flashhub` |

旧 `--gpu` 参数已删除：GPU block 默认必需，`--skip-gpu` 是显式、可审计的豁免。旧 `windows-python` profile 也已删除；Windows 覆盖放在各 profile 的 Windows 变体中。

## 5. 零 skip 契约

required profile 必须满足 `skipped == 0`。

1. 缺少能力在**收集前**检查，并以 `[test-profile] ERROR` 退出，绝不变成 skipped。
2. required 套件禁止使用 `pytest.skip`、`pytest.mark.skipif`、`pytest.importorskip` 或环境变量门控。
3. 只有真实系统调用边界的平台适配器测试才可以通过平台变体的目录/模块选择或 Go build tag 排除。共享契约测试及其 Go 包入口在两个平台完全相同；不得为共享模块维护宿主 OS/包白名单。缺少能力必须 preflight 失败或返回模块稳定的 unsupported 契约，绝不静默 skip。
4. 唯一允许的省略是显式声明的能力块豁免（例如 `--skip-gpu` 跳过 `gpu_block`）：它打印 warning、把豁免和被跳过的 block 名写入报告/证据，绝不把 required 测试变成 skipped。
5. Go live/benchmark/GitHub 测试使用 `//go:build live`、`//go:build bench` 或 `//go:build github`；默认 `go test ./...` 没有 skip。
6. `xfail(strict=True)` 只允许用于有 issue 链接和到期时间的已知 bug，不能用于缺环境。
7. `--allow-skips` 只是本地调试逃生口，PR 和发布运行禁止使用。

每个 profile 变体写入：

```text
dist/test-reports/<profile>-<platform>.xml   单个平台变体的 JUnit
dist/test-reports/<profile>-<platform>.json  变体报告：profile、平台、commit、要求、计数、豁免
dist/test-reports/<profile>.json             聚合报告
```

JSON 报告记录 `passed`、`failed`、`skipped`、选中的平台变体、模块、环境、WSL 标记和显式 `waivers`。发布门禁检查 commit、工作树指纹、工作区干净状态、跨平台证据、`strict=true`、清理状态和 `skipped=0`；`release_go.sh --upload` 必须同时具备 Linux 与 Windows 的 gate/install_smoke 证据（或按 `--platform linux` 明确说明的局部运行，仅用于本地/局部打包调试）。`release` 还要确认 HEAD 在 `origin/dev` 上（`dev` 只接受 PR）；见 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) §3。

## 6. 按变更类型检查契约

| 变更 | 必须处理 |
|---|---|
| 任何可观察的行为变更 | 在同一次变更中按 [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md#7-行为与契约文档同步) 的映射更新权威文档与 `.zh-CN.md` 镜像；只带代码和测试是不完整的变更。 |
| 共享模块中的 OS 相关行为 | 保持调用方可见 API/契约跨 OS 一致；把宿主机制移入平台适配器或传显式宿主事实；用 fake 平台值补同一套平台无关契约测试，并在两个平台原生运行。不得在共享测试/profile 新增 `runtime.GOOS`/`platform.system()` 分支或平台专属排除；边界变化时更新 [architecture.zh-CN.md](architecture.zh-CN.md) 与 [testing_standard.zh-CN.md](testing_standard.zh-CN.md)。 |
| HTTP API（`/v1/*`、`/api/v1/*`） | 更新 `go/internal/server/openapi.yaml`（**唯一**契约，嵌入并通过 `/openapi.yaml` 提供）；更新 `docs/flashserver_api.md` + `.zh-CN.md`（`/docs` 会自动渲染契约）、桌面调用方和验收/单元测试；grep 旧路径并确认返回 404。 |
| CLI 命令/参数 | 命令帮助 + CLI 测试；命令面变化时更新 `tests/contract/conformance/test_command_parity.py`。 |
| 桌面行为 | `desktop/README.md`、`docs/flashserver_desktop.md` + `.zh-CN.md`、`cargo test`；UI 变化运行 `desktop` profile。 |
| Bundle manifest / 执行 ABI | 权威 spec + `.zh-CN.md`、bundle `README`/`BUILD`、`flashcli bundle validate`、conformance fixtures。 |
| 调度 / 网关放置 | `docs/flashserver_gateway_scheduler_spec.md` + `.zh-CN.md`；运行 `gateway`，有硬件时运行 `scheduler`。 |
| 纯文档 | [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md) 检查清单。 |

不要只带代码和测试提交行为变更：权威文档与中文镜像都属于同一次变更。映射见 [documentation_standard.zh-CN.md §7](documentation_standard.zh-CN.md#7-行为与契约文档同步)；例如 CLI 变更更新 `docs/cli_guide.md`，调度/放置/生命周期变更更新调度 spec，桌面行为更新 `docs/flashserver_desktop.md`。Reviewer 必须把文档描述与实现对照（状态码、默认值、限制、路径和错误码）；文档与代码矛盾本身就是缺陷，即使本次没有改到该文档。

不要只改 handler 和单元测试就提交 API 变更：OpenAPI 契约、API 索引、控制台参考页、桌面调用方和中文镜像都属于同一次变更。

## 7. 过期二进制与环境规则

- 使用 `dev_bins` 的 profile 要么自行构建（`dev-bins` 步骤），要么在复用（`--no-build` 或本身不构建的变体）时拒绝比 `go/` 源码旧的二进制。runner 在收集前检查并给出重建命令；单文件 pytest 运行时 fixture 会重复该检查。
- 显式设置 `FLASHCLI_GO_BIN` / `FLASHSERVER_BIN` 时视为调用方信任该二进制，跳过新鲜度检查。
- `PYTHON_BIN=/path/to/python` 指定 runner 的解释器。
- `FLASHCLI_ACCEPTANCE_HOME` 复用 uv/Python/venv 缓存（默认仓库下 `dist/cache/acceptance`）。它是缓存根：每个测试可变的 `FLASHCLI_HOME` 仍必须是测试自有的临时目录，测试不得在共享缓存中留下可变状态。
- 优先复用已准备测试环境和昂贵构建产物，而不是每个测试/每次运行重建：session/profile 一次性准备好工具链、venv、daemon 基础环境、WSL 发行版模板或 VM 基础，每个测试只重置廉价可变层（临时 home/日志/端口/overlay）。耗时大项（模型权重、准备好的 bundle/模型缓存、torch/CUDA/Python wheel、uv 缓存、Go/Rust 构建缓存、干净 rootfs/黄金 VM 镜像、安装器工具链）应一次性准备在缓存目录（`dist/...`、`FLASHCLI_TEST_WSL_ROOT` 或 acceptance home）中，避免每次重跑重新下载/构建。一次性环境可以通过符号链接/junction、bind、硬链接/reflink、overlay 或复制从缓存初始化；会修改资源的测试（缺权重重拉、resync、unload、应用安装、缓存修复）必须修改一次性环境内的副本。缓存条目按 revision/ABI/工具链/校验和寻址，仅在输入变化时失效；清理/重置必须对链接安全，只删除本次运行状态，不能删除规范缓存或可复用基础环境。缓存的产物/结果不能替代从当前工作树构建发布产物或执行测试。Go 和 pytest 使用 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) 中规定的原生机制；打包和观察实时系统状态的测试仍针对当前产物执行。`--fresh` 绕过显式命令产物复用和 Go 原生测试结果缓存，不删除昂贵的资源缓存。
- `FLASHCLI_TEST_PROBE_TIMEOUT_S`、`FLASHCLI_TEST_INDEX_TIMEOUT_S`、`FLASHCLI_TEST_SLOW_PROBE_S`、`FLASHCLI_TEST_HEARTBEAT_S` 调整独立环境检查与步骤可见性。自动检查快速且本地；显式运行 `python scripts/test_env_check.py PROFILE --network` 会探测实际使用的 PyPI 索引和外部服务，使镜像配错在长跑前报告。
- `python scripts/test_env_check.py release` 可交互执行同一套快速本地检查。`test.py` 自动对选中 profile 并集调用一次；`--network` 增加可选的实时服务探测。`test.py release --list-steps` 打印步骤计划与预算，不要求环境就绪。
- 只有声明产物的有序命令步骤，才能在同一工作树复用成功产物。Go 和 pytest 不使用 runner 保存的测试结论。`--fresh` 绕过显式命令产物和 Go 结果缓存，不清除无关工具缓存。
- Windows 上由 `test_env_prepare.py --with-wsl` 在 `D:\WSL`（可用 `FLASHCLI_TEST_WSL_ROOT` 覆盖）准备一套共享专用 Ubuntu 测试环境。所有 profile 通过 `test.py` 复用它，`test_env_check.py --with-wsl` 检查同一环境。正常运行不清理它；只有显式 `--clean` 才删除，显式 `--recreate`/`--recreate-wsl KIND` 才重建。原生 Windows 测试不需要 WSL。
- Linux **包安装 smoke** 使用通过 `test_env_prepare.py` / `test_env_check.py --with-wsl` 准备并校验的共享专用 Ubuntu 22.04 环境，绝不能用用户的日常发行版；环境持续复用到显式 `--clean`；宿主覆盖必须显式、可审计，且不能作为 release 证据。
- Windows 安装器 smoke 只在 clean VM 中运行。native 使用无 WSL 的 `clean-no-wsl-v3` 检查点（不得调用 `wsl.exe` 或创建计划任务）；WSL 使用 `wsl-ready-logon` 检查点与 `flashserver_test_win_ubuntu24`，并在同一 guest 中继续验证 WSL 覆盖安装 WSL、WSL→native 切换、native→WSL 切换，最后卸载清理。每个阶段都检查 flavor、Agent-ready 健康状态、payload 哈希、卸载和清理。使用 `tests/release/windows-vm/` 的 Hyper-V clean-VM 验收；每次运行都恢复检查点，并清理安装器状态、登录项/任务、测试发行版、进程、端口和临时目录。`-InstallSmoke -Flavor wsl` 的宿主路径是开发回退，不能作为 release 证据。
- Desktop 运行使用临时 `LOCALAPPDATA` 作为客户端状态，并且必须指向带一次性缓存副本的一次性 daemon。preflight 必须校验目标（不能只看 `/health`），默认拒绝宿主运行时/已安装 daemon（除非显式覆盖），并显式传入 daemon 的发行版/home，不得硬编码 `flashserver_ubuntu`。
- 默认 `8795` 被占用（例如 Windows Hyper-V 排除端口段）时，用 `FLASHCLI_SCHEDULER_PORT` 指定调度端口。
- 每个 `gate` 变体都声明必需的 `gpu_block`；缺 GPU 或 native ABI 时 preflight 失败并提示 `--skip-gpu`。`--skip-gpu` 只豁免该 block、记录豁免，并继续运行非 GPU 门禁。`release` 会把该豁免转发给选中的 `gate` 变体。`scheduler` 和 `desktop` 对其 GPU 相关部分遵循同样规则。
- Desktop profile：`python scripts/test.py desktop` 通过 `tests/e2e/desktop/run_desktop_acceptance.py` 自动准备一次性 `windows-wsl` daemon（当前唯一实现的自动目标；原生 Windows/Linux 目标预留）。harness 以一次性测试 WSL 发行版内准备好的只读基础 home（`FLASHCLI_DESKTOP_BASE_HOME`，默认 `/root/.flashcli/desktop-acceptance-base`）作为 overlayfs lowerdir，按当前源码构建缺失/过期的 Linux `flashcli`/`flashserver` 开发二进制，在空闲回环端口用当前二进制启动全新 daemon，自动发现已缓存的可 serve 模型（或使用 `FLASHCLI_DESKTOP_MODELS`；前两个用于调度/UI，第三个用于一次性卸载模型；bundle ref 会被拒绝）；仅当 WSL 无法直连 FlashHub 时启动临时宿主回环代理。无论成功、失败、超时还是取消都会停止进程、卸载并删除本次状态、关闭端口/代理并终止测试发行版。每次运行前清理之前中断残留的状态，可重跑且无需手工启动 daemon。preflight 校验一次性发行版/基础 home，默认拒绝 `flashserver_ubuntu`/日常发行版，除非显式设置 `FLASHCLI_ALLOW_HOST_DESKTOP=1` 并记录为非干净证据 waiver。仍支持显式一次性 daemon 模式：自行设置 `FLASHCLI_DESKTOP_API_URL`、`FLASHCLI_DESKTOP_MODELS`、`FLASHCLI_DESKTOP_WSL_DISTRO`、`FLASHCLI_DESKTOP_WSL_HOME`；API URL 必须指向带一次性缓存副本的一次性 daemon，绝不能指向用户宿主安装或宿主运行时发行版。流程顺序为 `preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler`；每个流程有独立 `FLASHCLI_DESKTOP_FLOW_TIMEOUT`（默认 240 秒），超时即失败，不会无限等待。所有会修改状态的流程（preload/resync、unload、应用安装/配置/卸载、UI 保存调度设置、可选 hub 权重删除/重拉）只能作用于该一次性 daemon；scheduler 流程带 `-NoUnload`。客户端状态使用临时 `LOCALAPPDATA`，并在成功/失败/超时后清理。设置 `FLASHCLI_DESKTOP_MULTI=0` 可只跑 UI（基础 home 少于三个已缓存 serve 模型时也需设置）。

## 8. PR 完成标准

- [ ] `python scripts/test.py dev` 在当前平台通过，`skipped == 0`。
- [ ] 共享功能模块跨 OS 保持一份调用方可见契约：不在共享测试中新增宿主 OS 判断或宿主路径/后缀/权限/信号/错误文案断言，不把业务/功能测试或共享契约副本放进平台专属测试文件，也不为共享模块维护平台专属 Go 包/测试白名单。
- [ ] OS 相关副作用位于平台适配器之后，并由同一套平台无关契约测试通过显式宿主事实/fake 适配器覆盖；只有窄范围真实 OS 适配器测试使用 build tag，且每个支持平台都有原生契约证据。
- [ ] API/CLI/daemon/缓存变更通过 `python scripts/test.py pr`；共享测试在当前 OS 验证，支持 Windows 的变体必须有原生证据。
- [ ] 合并 `main` 或 RC 前在当前平台通过 `python scripts/test.py heavy`。
- [ ] 调度/网关变更运行 `gateway`；调度/放置变更在 GPU 机器上运行 `scheduler` 或 `gate`。`gate` 默认要求 GPU；`--skip-gpu` 只作为显式、可审计豁免使用。`scheduler` profile 包含 `scripts/check_scheduler_coverage.py` 与真实 GPU 矩阵。
- [ ] 调度关键变更连续 3 次通过 `go test -race ./internal/server`；偶发的时序/等待测试要修复，不能靠重试。
- [ ] 新的调度状态转换遵循 [logging_standard.zh-CN.md](logging_standard.zh-CN.md)，并有断言稳定事件/字段的测试。
- [ ] 删除调度机制时，同一次变更删除其旧测试，并在新边界补齐替代覆盖。
- [ ] 桌面端变更在当前平台运行 `cargo test`；`desktop` Windows 变体（含默认多模型流程）需要 GPU 和两个已缓存 serve 模型；`--skip-gpu` 只作为显式豁免。
- [ ] 发布/打包变更在对应平台变体运行 `gate` 与 `install_smoke`；Windows 上如果改动影响共享代码，用 `--with-wsl` 追加 Linux 覆盖。
- [ ] 每个行为变更都更新了权威文档与中文镜像（documentation_standard §7）；删除的端点返回 404。
- [ ] 新增/修改的测试在一次性或隔离环境中运行，复用已准备环境和缓存中的大体积固定资源且不原地修改，不每个测试/每次运行重建昂贵初始化，清理覆盖成功/失败/超时且没有宿主可见残留。
- [ ] 没有提交过期的 `dist/go` 二进制、密钥、权重或构建产物。
- [ ] 提交是按逻辑拆分的 Conventional Commits；分支已 rebase 到 `dev`。
- [ ] 文档链接可解析，新文档已加入 `docs/README.md` 索引。

## 9. 失败处理

| 现象 | 处理 |
|---|---|
| `[test-profile] ERROR: missing requirements` | 安装缺失能力，或选择不要求它的 profile 变体。 |
| 缺少 GPU / native ABI | 使用支持的 GPU 主机；只有确认要豁免声明的 `gpu_block` 时才传 `--skip-gpu`，报告会记录该豁免。 |
| 提示 `profile has no <os> variant` | 在对应 OS 运行；或在 Windows 上传 `--with-wsl` 显式运行 Linux 变体；这不算原生 Windows 证据。 |
| Linux 上提示 `release requires all platforms` | 用 `python scripts/test.py release --platform linux` 跑显式局部 Linux 运行，或使用带 WSL 的 Windows 主机跑完整全平台发布。 |
| `skipped > 0` | 把测试移到拥有该环境的模块/profile 变体；不要用 `skipif` 削弱它。 |
| 二进制过期 | 运行 `scripts/build_dev_bins.sh` 后重跑。 |
| 新端点返回 405 而不是 404 | 检查路由顺序/兜底 pattern；把该路径加入验收测试。 |
| 清理失败或留下宿主状态 | 修复清理，删除过期环境，用 `--fresh` 重跑；本次运行不能作为证据。 |
| 文档/API 不一致 | 先改权威契约，再改索引、控制台和中文镜像。 |
| 偶发或仅环境相关的失败 | 用同一 profile 复现；在 PR 中记录命令和环境。没有实际通过就不得标记为 green。 |

## 10. 调度关键变更

`go/internal/server/scheduler.go`、网关准入路径（`serveModelRequest`、`acquireForRequest`、`fastFailInferenceQueue`、`nonGatedTimeout`）、Manager 的 drain/health 路径，以及 serve-host 推理门控属于**调度关键**代码。变更必须同时满足：

1. **流程清单。** PR 列出受影响的全部流程：acquire → wait/queue → evict/preempt → drain/resume → stop/start；fast-fail；非门控超时；客户端取消；子进程崩溃；idle stop；shutdown。
2. **验证。** 按 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) §11 执行：每个决策分支的单元测试、流程测试、真实 GPU/scheduler profile、连续 3 次 `go test -race ./internal/server`，以及日志契约测试。Linux `gate` 变体始终运行覆盖率门禁并默认要求其 GPU block；`--skip-gpu` 是显式、记录的豁免，不能当通过 GPU 矩阵。Windows gate 使用平台感知夹具运行 server scheduler/gateway 测试以及 GPU doctor/env-key 验收块。`scheduler` profile 也有原生 Windows 变体：覆盖率门禁加真实 Windows daemon/模型矩阵（`scheduler_windows.py`）。
3. **覆盖率门禁。** `python scripts/test.py scheduler` 必须保持绿色：`scheduler.go`、`scheduler_log.go` 以及所列准入/drain/启动/驱逐/抢占函数达到 100% 语句覆盖。新分支必须有确定性测试或文档化的测试 seam。
4. **日志契约。** 新状态转换遵循 [logging_standard.zh-CN.md](logging_standard.zh-CN.md) 的 `sched` schema；测试断言事件和稳定的 `key=value` 字段，而不是原始错误文本。
5. **旧方案清理。** 删除或替换调度机制时，同一次变更删除其测试，并在新边界补齐替代覆盖。host FIFO 删除后不得保留 host FIFO 测试。
6. **契约同步。** 每个行为变更更新 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) 以及 OpenAPI/API 契约。

`scheduler` profile 的 `scheduler-coverage` 步骤强制 `scheduler.go`、`scheduler_log.go` 以及所列准入、drain、驱逐、抢占、启动函数达到 100% 语句覆盖。缺少这些步骤的绿色结果不构成调度验收。
