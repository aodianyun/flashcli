# 测试规范

[English](testing_standard.md) · **简体中文**

本文是**新增或修改测试**的权威规范。合并前流程见 [development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)；发布门禁见 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md)。

## 1. 原则

1. **层级 + 模块 + profile + 平台变体。** 目录表达执行边界和归属模块；`tests/profiles.json` 定义 profile 场景以及显式的 `platforms.linux` / `platforms.windows` 变体。profile 名、模块名和 JSON 键统一用 `snake_case`（`install_smoke`、`gpu_block`、`platforms`……）；禁止 `windows-python` 这类 OS+语言拼接的 profile 名。
2. **默认当前平台；WSL 必须显式启用。** profile 默认运行当前宿主 OS 对应的变体。Windows 上传 `--with-wsl` 会先跑原生 Windows 变体（若存在），再在一次性 WSL 测试发行版里追加 Linux 变体；绝不用 WSL 静默替代 Windows 变体。当前 OS 没有对应变体时 preflight 直接失败并给出修复提示。
3. **统一调用契约，测试与宿主 OS 无关。** 每个共享功能模块在所有支持的 OS 上暴露相同的调用方可见 API 和行为。共享/契约测试站在调用方角度断言该契约，不得读取宿主 OS（`runtime.GOOS`、`platform.system()`、`os.name`、`sys.platform`），也不得根据路径分隔符、可执行文件后缀、权限位、信号或 OS 专属错误文案分支。OS 差异通过显式平台值/fake 适配器注入，或只在系统调用边界的真实 OS 适配器测试中覆盖。同一份测试代码在每个支持的变体中原生运行；Linux 通过不能证明 Windows 正确，每个变体仍必须提供自己的原生证据。
4. **选中就必须执行。** 被 profile 变体选中的测试必须真正运行。缺硬件、网络、二进制或 Python 依赖是 **profile 失败**，不是 skipped。只有显式声明的能力豁免（例如通过 `--skip-gpu` 跳过声明的 `gpu_block`）才能省略对应能力块；豁免会打印警告并写入报告。required 套件仍必须满足 `skipped == 0`。
5. **不隐藏覆盖。** 不在 profile 中的测试不收集，绝不静默 skip；required profile 必须满足 `skipped == 0`。
6. **关键边界用真实实现。** 集成/E2E 使用真实二进制、真实 HTTP socket、真实子进程。只有 FlashHub、PyPI 等外部服务可以用本地 fake 保证确定性。release/install 测试必须编译并打包真实产物；mock 构建、预置假二进制、没有校验和的安装都不能作为发布证据。每个缺陷修复都必须从用户报告时的同一入口和环境复现原症状；解析器、绘制原语或直接调用底层适配器的测试不能替代对其上层“选择/接线”决策的覆盖。当行为依赖 TTY 等宿主事实时，把该事实注入共享决策测试，并另外在真实 OS 边界验收（例如在嵌套伪终端里驱动前台终端流程）。
7. **一个测试只验证一个行为。** 失败信息要能直接指出断言的业务含义。
8. **专用环境共享；测试自有状态隔离。** 准备好的 venv 和专用 WSL 发行版由所有 profile 共享，但不是开发者日常使用的环境。每个测试仍使用自己的临时 home、缓存、端口和短生命周期 daemon，不得指向宿主正在使用的 home、daemon、运行时 WSL 发行版或已安装产品。共享 venv/WSL 环境在成功或失败后持续保留；只有显式 `test_env_prepare.py ... --clean` 才删除。普通测试结束不会清理或重建该环境。
9. **有界且可审计。** 每个 profile 步骤都有硬超时、心跳；release/install 步骤还声明预期耗时和产物。每个运行子进程或网络调用的测试都必须设置显式超时；仓库配置的 pytest 超时（600 秒）和 runner 的无输出 stall 上限（默认 600 秒）只是兜底，不能替代显式超时。镜像或子进程卡住会以可修复的超时失败，不能变成无感知等待。只有显式声明产物、用于命令步骤的复用结果，才能在相同工作树且产物内容仍匹配时复用。Go 和 pytest 的结果由工具自身管理，runner 不复制它们的测试结果缓存。长耗时安装器/setup 验收必须断言可观察的进度（例如安装器日志里的 Inno 进度追踪），不能只检查退出码、health 或 payload 哈希。
10. **大体积固定资源使用瘦缓存。** 模型权重、准备好的 bundle/模型缓存、工具链、Python/uv 缓存、干净 rootfs/VM 黄金镜像、安装器等大体积且可提前准备的固定资源，可以预置在稳定的缓存目录中，例如 `dist/` 或文档化的外部缓存根（`FLASHCLI_TEST_WSL_ROOT`、`FLASHCLI_ACCEPTANCE_HOME`，默认 `dist/cache/acceptance`）。一次性环境通过符号链接/junction、bind mount、硬链接/reflink、overlay 或黄金镜像克隆从缓存初始化，避免每次重新下载。缓存条目是只读输入：会修改资源的流程先复制或 copy-on-write 到自己的一次性环境；清理时绝不能沿链接修改或删除缓存内容。
11. **优先使用工具自己的复用机制。** 只要能保持隔离，就复用已准备好的环境、工具链、daemon 基础运行时、OS 模板和缓存。专用 venv 和 WSL 环境由所有 profile 共用，只准备一次；每个测试/流程只重置廉价的易变层（临时 home、日志、端口、overlay），不要为每个测试重新创建 venv、Python 工具链、发行版、VM 或重新下载权重。任何耗时明显或会下载/构建大产物的初始化都必须有可复用/缓存路径，按版本、ABI、源码 revision 和校验和寻址，只在输入变化时失效。测试自有可变状态和密钥不得泄漏；对专用共享 venv/WSL 环境所做的修改按设计保留到显式清理。Go 默认使用原生成功包测试缓存；只有明确需要观察实时状态的步骤才强制重新执行。pytest 完整运行使用标准命令，修复阶段可使用原生 `--lf`。发布打包，以及观察网络、硬件、WSL、VM 或已安装系统状态的测试，仍必须针对当前产物重新执行。

## 1.1 命令与模块边界

测试工作流按职责拆成独立命令：

| 命令 | 职责 |
|---|---|
| `python scripts/test_env_check.py PROFILE [--with-wsl]` | 只读检查能力，包括 Windows 上共享的专用 WSL 环境；不安装、修复或清理。 |
| `python scripts/test_env_prepare.py PROFILE [--with-wsl] [--recreate] [--recreate-venv] [--recreate-wsl KIND] [--windows-install-smoke-vm NAME]` | 在 `dist/test-env`（可用 `FLASHCLI_TEST_ENV` 覆盖）创建一套共享的专用测试 venv 并安装仓库依赖。Windows 上带 `--with-wsl` 时准备共享的专用 Ubuntu 测试环境。针对 `install_smoke`/`release`，它会校验 `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`，或自动发现唯一拥有两个 clean checkpoint 的本地 Hyper-V VM 并把选择持久化到 `dist/cache/test-harness.json`；`--windows-install-smoke-vm NAME` 可显式指定。`--recreate` 重建全部选中环境；`--recreate-venv` 与 `--recreate-wsl gate、package 或 all` 只显式重建指定角色。编译器、驱动、VM 和虚拟化能力继续由标准平台工具管理。 |
| `python scripts/elevated_runner.py` | 通过一个常驻提权 worker 运行登记的管理员工作流；`--stop` 和 `--status` 管理 worker。 |
| `python scripts/test.py PROFILE` | 解析 profile 并运行已经准备好的 pytest、Go、Cargo 或仓库脚本；绝不准备、安装或修复环境，但会在执行前自动运行一次共享快速环境检查。 |

环境准备与检查的集中自检：

```bash
python scripts/test_env_selftest.py              # 隔离临时 venv；WSL 只检查计划
python scripts/test_env_selftest.py --real-python # 在临时 venv 验证真实测试依赖
python scripts/test_env_selftest.py --with-wsl   # 同时准备并检查共享 WSL
```

自检创建临时专用 venv，并使用现场生成的无依赖本地 wheel，因此可离线运行且绝不执行测试 profile。它验证这些状态转换：无环境 → 检查发现缺失 → 准备 → 检查通过；完整环境 → 准备跳过 → 检查通过；模块被移除 → 检查报告 → 准备增量补足 → 检查通过；已安装依赖版本低于仓库最低要求 → 检查报告版本错误；已安装源码被 NUL 损坏 → 即使存在字节码缓存也由检查拒绝 → 普通准备只报错、不重建 → 显式 `--recreate` 才重建 → 检查通过；解释器损坏 → 检出 → 普通准备只报错、不重建 → 显式 `--recreate` 才重建 → 通过；显式 `--clean` → 删除 → 检查失败。WSL 默认只验证计划；任何真实 WSL 操作之前，自检会先运行离线适配器矩阵，覆盖缺失、完整、缺或过期仓库测试 extras、缺非仓库前置条件、其他不完整、版本不符和显式清理状态；只有仓库 extras 会原地增量修复，任何重建都必须显式指定 `--recreate`（或对应的定向选项）。`--with-wsl` 随后才准备并检查真实共享 WSL，`--network` 为该检查增加可选实时探测。`--real-python` 是真实 `flashcli-bundle[infer,test]` 依赖集在隔离 venv 中的验收步骤，可能访问配置的包索引；`--with-wsl` 会同时执行该步骤。默认运行覆盖快速离线状态矩阵和 WSL 计划/模拟。

`test.py` 保持为唯一测试入口，多余的 `test.sh` 包装已经删除。profile 解析和命令构造位于 `test_plan.py`，有界子进程执行位于 `test_process.py`，WSL 适配位于 `test_wsl_support.py`，管理员执行仍由独立的 `elevated_runner.py` 负责。

专用环境存在时，`test_env_check.py` 和 `test.py` 会先确认其解释器可启动，再切换到该环境的 Python 解释器检查或执行 Python 测试；解释器不可用时会给出明确的 `--recreate` 提示，而不是裸 re-exec 失败。准备仍必须显式运行：这两个命令都不会创建或修复环境。`--recreate` 从头重建选中的环境，不会修改调用者的 Python 解释器。`test_extras` 探测会在全新的临时字节码前缀下编译并导入每个必需模块、运行 `python -m pytest --version`、通过包元数据校验依赖最低版本（例如 `uv>=0.14`），并确认 `flashcli_bundle` 来自当前 checkout 的 `flashcli-bundle/src`；`find_spec` 之类的路径存在检查不算健康证据。

WSL 遵循同样的共享环境规则。`test_env_prepare.py --with-wsl` 创建或复用一套专用测试发行版；所有 profile 通过 `test.py` 使用同一环境，后者不创建、配置、停止或注销它。正常结束或失败都保留环境供下一个 profile 使用。只有 `test_env_prepare.py ... --with-wsl --clean` 才删除环境，`--recreate` 或定向 `--recreate-wsl KIND` 才显式重建。准备会无需克隆发行版地把 WSL 中 editable `flashcli-bundle` 重新绑定到当前 checkout，并把 linked worktree 的 `.git` 指针规范为 Windows 与 Linux Git 都能解析的形式。只读 WSL 检查会确认导入源码路径以及 Git 可以读取当前 checkout。环境缺陷在准备与检查命令中修复，不再进入测试执行器。

准备过程会判断当前状态：完整的专用 venv 直接跳过，缺少模块或仓库测试依赖版本过期时增量安装/升级到现有 venv。uv 以复制模式安装仓库测试包，避免损坏一次性 venv 时连带修改共享缓存 inode。准备好的 venv 还会向验收夹具提供 uv；夹具把 uv 和已准备的 Python 解释器一并传给 CLI，使隔离物化运行不会再次从公网供给工具。安装后必须通过真实导入、版本与 pytest 运行探测。解释器不健康，或现有环境在增量安装后仍不完整时，准备直接报错并提示使用 `--recreate`，绝不自动重建。WSL 会先修复轻量的仓库绑定与 Git 访问，再检查共享环境；缺少或过期的仓库 Python extras 会原地增量安装/升级后重新检查，已就绪的发行版不会仅因配置步骤被重启。剩余失败会分类处理：非仓库前置条件缺失时提示使用标准安装器，而不是建议重建；环境缺陷保留现有发行版并提示显式 `--recreate` 或定向 `--recreate-wsl`。只有显式重建选项才会删除并重建环境。若重建源本身不完整，准备直接失败而不掩盖问题。

执行 profile 前，`test.py` 自动调用同一套 `test_env_check.check_environment()`，检查本次调用全部 profile 的需求并集。检查只执行一次，位于构建、测试和正式源码物化之前；失败立即退出并打印准备命令，不执行任何测试。嵌套的 release profile 与 WSL 子进程继承本次调用的检查结果，不重复检查。不写凭据文件。`--list` 和 `--list-steps` 只查看计划，不执行环境检查。

自动检查只做本地快速验证。包索引和外部服务的实时探测默认排除，需要时显式运行 `test_env_check.py --network` 做深度检查。

## 2. 目录与归属

```text
tests/
  unit/<module>/          纯 Python/协议；不启动 daemon、不联网、不用 GPU
  contract/<module>/      稳定的 CLI/API/manifest/ABI 契约
  integration/<module>/   真实 dev 二进制 + 本地 fake 服务
  e2e/<module>/           真实 daemon、bundle、GPU、网络、Windows UI
  release/                发布产物与干净安装
  bench/                  仅 benchmark 辅助
  support/                路径、能力检查、fake 服务、共享 fixture
  profiles.json           profile 与模块注册表
```

| 目录 | 可以使用 | 禁止使用 |
|---|---|---|
| `unit` | 临时文件、TestClient、纯 subprocess stub | 真实 daemon、真实网络、GPU、已拉取 bundle |
| `contract` | Go/Python 二进制、fixture bundle、本地 HTTP | GPU、live FlashHub、bundle venv |
| `integration` | 真实 `flashcli`/`flashserver`、本地 fake FlashHub | GPU、live 互联网、发布产物 |
| `e2e/gateway` | 真实 daemon + scheduler + ServeEngine 子进程 | live 外部服务 |
| `e2e/bundle` | 真实 bundle venv 与推理 | GPU（除非文件在 `e2e/scheduler`） |
| `e2e/scheduler` | 真实 GPU、真实 VRAM、真实子进程崩溃 | 假 GPU 记账 |
| `e2e/flashhub` | live FlashHub、PyPI | 仅离线断言 |
| `e2e/desktop` | 真实 Windows 窗口 + UI Automation | HTML 控制台/mock API |
| `e2e/windows` | 真实原生 Windows CLI、uv venv、`Scripts\python.exe`、bundle run/serve、原生 setup/Agent/daemon 生命周期（HKCU 登录项、Job Object 清理、Agent-managed `/v1/runtime/ensure`）、fail-closed native lane | POSIX-only fixture 或 Linux ABI 假设 |
| `release` | 发布构建、安装器、安装脚本 | 普通功能断言 |

Go 测试保留在对应 package。外部可选测试使用 `//go:build live`、`//go:build bench` 或 `//go:build github`，不要用环境变量 `t.Skip`。

## 3. 测试放在哪里

| 变更 | 层级 | 常用命令 |
|---|---|---|
| 协议/infer 辅助 | `unit/bundle` 或 `unit/serve` | `python scripts/test.py dev` |
| CLI 命令面 | `contract/conformance` | `python scripts/test.py pr` |
| Manifest/ABI 规则 | `contract/conformance` + fixture | `python scripts/test.py pr` |
| CLI 行为 | `integration/cli` | `python scripts/test.py pr` |
| 独立 CLI 命令面 | `e2e/cli_commands` | `python scripts/test.py cli_commands`（也包含在 `gate`） |
| Server API/settings/jobs | `integration/server` | `python scripts/test.py pr` |
| 应用安装/激活 | `integration/apps` | `python scripts/test.py pr` |
| 离线同步 | `integration/sync` | `python scripts/test.py pr` |
| 网关请求/调度 | `e2e/gateway` | `python scripts/test.py gateway` |
| 真实 bundle run/serve | `e2e/bundle` | `python scripts/test.py heavy` |
| 真实 GPU 放置/淘汰 | `e2e/scheduler` | `python scripts/test.py scheduler` |
| live FlashHub/PyPI 契约 | `e2e/flashhub` | `python scripts/test.py flashhub` |
| 桌面 Rust 测试 + UI | `desktop` profile（`cargo test`；`e2e/desktop` UI） | `python scripts/test.py desktop` |
| 原生 Windows Python infer | `e2e/windows` | Windows 上 `python scripts/test.py gate`（也包含在 `heavy` Windows） |
| 发布正确性/产物 | `release` | `python scripts/test.py gate` |
| 平台安装包 + 安装 smoke | 打包脚本 + `install_smoke`（包含独立 CLI 安装/升级/卸载矩阵与干净环境安装 smoke） | `python scripts/test.py install_smoke` |

如果一个测试同时需要两个层级（例如“真实 daemon + fake GPU”），把它放在拥有该环境的较低层级，并给 profile 变体增加对应能力。

发布流程由三个 profile 组成：`gate`（正确性门禁，含 `platforms.linux` 和 `platforms.windows`，并运行 `cli_commands` profile 的测试）、`install_smoke`（平台打包 + 真实安装/启动验收以及独立 CLI 安装/升级/卸载生命周期矩阵和干净环境安装 smoke，含 `platforms.linux` 和 `platforms.windows`）和 `release`（默认跨全平台组合二者）。直接运行 `release` 表示**全平台**：Windows 上先跑原生 Windows `gate` + `install_smoke`，再在 WSL 跑 Linux `gate` + `install_smoke`；Linux 主机无法提供原生 Windows 证据，默认 fail-closed 并提示使用 `release --platform linux`。`gate` 默认要求 GPU 资源，缺失时 preflight 失败并提示 `--skip-gpu`。每个 profile 覆盖的模块和证据见 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) §3。

### 独立 CLI 命令与安装验收

独立 `flashcli` 的验证按职责严格分层：

1. **第二层 — 命令行为（`cli_commands`，Linux/Windows 均进入 `gate`）。**`tests/e2e/cli_commands` 对编译后的真实二进制运行命令面 smoke：覆盖所有顶级命令和文档中的子命令（`--help`/`version`/`help`、`doctor`、`du`、`models list/show`、`bundle validate`、`cache clean`、`bundle clean`、各 shell completion，以及 `pull`/`run`/`serve`/`bundle install|sync|validate` 缺少参数时的干净报错）。`pull`/`run`/`serve` 的深入功能执行仍由 integration/e2e profiles 覆盖。该 profile 不安装、升级、卸载或 purge CLI。
2. **第三层 — 安装/升级/卸载生命周期（`install_smoke`，因此随 `release` 门禁执行）。** `install_smoke` 在每个平台有两类 CLI 生命周期步骤：
   - `cli-install-matrix` 从当前 checkout 构建真实 `flashcli` 与 `flashserver` 二进制，通过本地回环 HTTP 提供假 release，在隔离临时目录中运行真实的 PowerShell 或 POSIX 安装脚本。所有安装统一使用镜像模式（`install.ps1 -Mirror` / `install.sh --mirror`）并指向本地 release，测试离线且不依赖 GitHub 速度。覆盖目录组合（默认、只指定安装目录、只指定 home、两者都指定）、wheel 下载/校验失败、旧 release 无 wheel、带/不带 wheel 的升级、marker 缺失/损坏、旧版未标记卸载、`uninstall` 与 `purge` 的区别、POSIX PATH 软链与受管 rc block、Windows 不依赖 HKCU PATH 的默认目录与未知二进制 `-Force`，以及 PATH 中没有 `flashcli` 时的 `flashserver modelserve --help`。破坏性生命周期用例还验证：`uninstall`/`purge` 在 EOF、空 Enter、`n` 或 `yes` 时不做修改并中止，明确输入 `y` 才执行，`-y`/`--yes` 只跳过确认。
   - `cli-standalone-linux-smoke` 在一次性 Linux 测试发行版中运行 `install.sh --mirror`；`cli-standalone-windows-smoke` 在干净 Windows VM 检查点 `clean-no-wsl-v3` 中运行 `install.ps1 -Mirror`。两者使用当前当前不可变物化快照中的真实 `dist/go` 二进制和 `flashcli_bundle-*.whl`，覆盖默认安装根目录、PATH 生效、版本检查、`uninstall` 保留数据与 `purge` 清理数据，并完成清理。

这些步骤验证发布前由当前 commit 构建的产物；公网已发布 release URL 的验证仍是独立的发布后检查。

### 应用安装/准备验收

任何涉及 `internal/apps`、`host.Pull`、应用管理接口或桌面应用流程的改动，都必须覆盖真实流程，不能只测 mock 的 `Prepare`：

- 全新安装 → 准备 → 每个模型都出现在 `GET /api/v1/models`，`bundle_cached` 和 `weights_cached` 均为 true；应用状态为 `prepared`；
- 应用状态是 `prepared` 但 bundle marker 被截断时重装：`AlreadyReady` 快捷路径必须落到真实准备，`host.Pull` 修复 marker，模型重新可见；
- 强制重装会重新执行 pull（不能相信之前的 `prepared` 标记）；
- 取消安装 → `canceled`（不是 `failed`），之后重试成功；
- 配置过程被中断的 `configuring` 回到 `prepared` 并提示重新配置；
- uv wheel 缓存损坏能自动恢复（无需手动清缓存）；
- Windows-only 应用可以在 Linux host 上准备；
- 卸载默认保留模型缓存（`--purge-models` 才删除）。

### flashserver 接口流程

任何新增或修改的 flashserver 端点、请求字段或响应字段，除了 Go handler 单测，还必须通过真实 daemon 的 HTTP 接口驱动验证。验收测试放在 `integration/server` 和 `integration/apps`，推理流程放在 `e2e/gateway`。按流程覆盖：

- **模型磁盘流程**：preload → `GET /api/v1/models` → serve options → clean/unload。请求使用 `model`；列表行返回规范化的 `model`（`namespace/model:version`）和仅用于展示的 `bundle_ref`；job、调度行、日志、清理结果都使用 `model`；对外 payload 不再出现 `ref`/`refs`/`requested_model`。覆盖带版本/不带版本 preload（不带版本 = 本地最新缓存版本（不完整则修复），否则 catalog latest）、带版本 clean（单版本）与不带版本 clean（所有版本），以及 catalog 不可用时的本地优先行为。用同一个 model+version 预置两个缓存 ref，断言列表只返回一行；再用两个版本断言两行。`repo` 是高级解析 hint，不是缓存 key，不能为同一 model+version 创建第二行。声明了不可能满足的 VRAM/RAM/GPU 需求的 preload 必须\n  返回 409 且不在 bundle 缓存中留下任何文件（准入只拉取 manifest）。
- **应用流程**：安装 → 状态 → 应用配置（`setup.scripts`）→ 卸载（保留缓存）→ 重装 → 再配置。所有状态从 `/api/v1/apps*` 读取；应用模型只返回 `model`，setup 脚本收到的是 model id（绝不是内部 bundle ref）。安装/准备 job 事件是用户可见的：事件 message 与应用日志行必须使用 model id，绝不包含内部 ref；用 model id 与 bundle ref 不同的假 catalog 断言任何事件 message（以及失败文本）都不含 ref。当前设备已缓存的 app 模型 id 在安装/准备时无需请求 catalog 即可解析，catalog 不可用时仍可工作（本地优先，并按设备 tag 隔离）。
- **推理流程**：用 model id 请求能到达 child 并返回同一 model id；bundle ref 被拒绝；网关不返回 bundle-ref 响应头。

## 4. 编写测试

- 文件名：`test_<behavior>.py`；不要 `test_utils.py`、`test_helpers.py`。
- 模块 docstring：一句话说明边界和所需 profile。
- 使用 `tests/support/paths.py` 的 `ROOT`、`TESTS_DIR`、`CONFORMANCE_FIXTURES`；不要重新计算 `parents[N]`。
- 使用 `tests/support/acceptance.py` 的 `run_cli`、`prepare_bundle`、`free_port`、`wait_json`、`http_json`；不要复制这些 helper。
- 使用 `tmp_path` / `tmp_path_factory` 保存状态；把 `FLASHCLI_HOME` 指向临时目录，绝不写开发者真实 home。
- 端口用 `free_port()`；不要硬编码可能落在 Windows 排除段的端口。
- 用 `wait_json`/有界循环等待就绪；不要用 `time.sleep(30)` 当同步手段。
- 失败信息必须包含命令、退出码和关键 stdout/stderr 尾部。
- 启动进程的测试必须在 `finally`/fixture teardown 中停止进程。

### 与平台无关的契约测试

- **站在调用方测试。** 在每个 OS 调用相同的导出/模块接口，断言调用方可观察结果（返回值、状态迁移、稳定错误码、CLI 退出码、HTTP schema），而不是内部实现分支。
- **业务与功能行为绝不按平台分叉。** 不为业务规则或功能流程创建 `*_windows_test.go`/`*_linux_test.go` 副本、平台专属 fixture/模块或 profile 排除。如果预期业务结果随宿主 OS 改变，说明模块抽象仍在泄漏；应修复契约/适配器边界，而不是写 OS 分支。
- **共享测试不得探测宿主 OS。** `runtime.GOOS`、`platform.system()`、`os.name`、`sys.platform`、`if is_windows` 或等价宿主判断不能作为共享契约测试的输入；也不得在其中硬编码宿主路径分隔符、`.exe` 后缀、权限位期望、信号名或本地化/OS 专属错误文案。
- **注入平台事实。** 把显式 host/platform 值（OS、arch、可执行后缀、路径风格、文件模式策略、进程适配器、包管理器、探测能力）传给核心函数，或用 fake 平台适配器构造模块。table-driven 测试可以在任意宿主上覆盖 Linux 与 Windows 两种用例。只有很薄的宿主默认入口/构造器可以读取真实宿主 OS 来构造这些事实或选择适配器；共享测试绝不能读取真实宿主 OS。
- **共享套件保持共享。** 同一份参数化契约测试在 Linux 和 Windows 原生运行，平台变体只提供环境能力（二进制、硬件、服务）。不得把共享契约复制成 `_windows_test.go`/`_linux_test.go`，也不得因宿主 OS 从某个 Windows/Linux 变体排除整个包。
- **适配器测试独立且窄。** 只有验证系统调用边界的真实 OS 设施（例如 Job Object、WSL、systemd、ELF/NVML 探测）时才允许 build-tagged/平台专属集成测试。它不是业务/功能测试，使用与共享套件相同的契约期望，绝不替代共享契约覆盖。

### 共享已准备环境与测试自有状态

选择能完整隔离副作用的最低成本环境；只有测试真正触及系统级设施时才升级隔离层级：

1. **单测试进程/临时隔离（默认）。** 使用 `tmp_path`、`tmp_path_factory`、临时 `FLASHCLI_HOME`/`UV_CACHE_DIR`/客户端状态、`free_port()` 和测试自有的进程树；在 `finally`/fixture teardown 中停止进程并清理临时状态。禁止在测试间共享可变的 `FLASHCLI_HOME`；共享的 acceptance home 只能存放可重建的缓存。
2. **按流程隔离的一次性运行时。** 会修改 daemon 的流程（preload/unload、应用安装/配置、调度设置、缓存拉取）必须启动独立端口、独立 home/cache/日志的专用 daemon/CLI，并在流程结束后移除。必须显式声明并校验目标是一次性环境；`/health` 可达不能证明目标隔离。
3. **专用共享 OS 环境。** 系统级修改（安装器、`.deb`/包安装、systemd 服务、计划任务、注册表、全局 ACL、机器级服务）使用已准备的专用 WSL 环境、可丢弃 VM/干净快照，或在被测行为真实可信的前提下的等价容器。日常使用的发行版、宿主运行时发行版（`flashserver_ubuntu`）和开发者已安装的产品都不是合法目标。只写临时文件的 Windows 原生测试可以在宿主运行；Windows 安装器 smoke 与 Linux 包安装 smoke 使用共享专用 WSL 环境或可丢弃 VM。Native 安装器 smoke 使用无 WSL 检查点；WSL 安装器 smoke 使用已启用 WSL 的检查点。**Windows Sandbox 不能替代 WSL2/安装器环境**（嵌套虚拟化不可靠），单独建 Windows 用户也无法隔离机器级服务、WSL、计划任务以及 `%LOCALAPPDATA%` 周边状态。共享 WSL 环境在 profile 成功后或失败后都保留；只有显式 `test_env_prepare.py --clean` 才删除。测试不能假设每个 profile 开始前环境会被重置。
4. **Desktop UI。** 必须保留真实 Windows UI Automation 边界，但客户端状态要隔离（临时 `LOCALAPPDATA`），并让流程指向允许被修改缓存/应用的一次性 daemon。绝不能指向用户宿主安装或宿主运行时 WSL 发行版。默认 `desktop` profile 通过 `tests/e2e/desktop/run_desktop_acceptance.py` 自动准备 `windows-wsl` 一次性 daemon（在只读基础 home 上用 overlay 创建每次隔离的 home、当前 Linux 二进制、新端口、按需临时宿主回环代理、完整清理并终止发行版；重跑前先清理残留状态）。仍支持调用方自行设置 `FLASHCLI_DESKTOP_API_URL` 的显式一次性 daemon 模式；测试不得为操作缓存而硬编码宿主发行版名，必须显式传入一次性 daemon 的发行版/home。原生 Windows/Linux 自动目标预留；只有本地一次性 daemon 无法提供隔离时才使用 GPU 直通 VM。
5. **GPU 测试。** 使用专用 GPU 测试 home/cache，而不是主 `~/.flashcli`；清理范围限定在该 home，并通过调度或专用 GPU 主机/VM 隔离 VRAM/GPU。共享 GPU 是声明的资源，不是临时目录能隔离的对象。

**Windows 一次性状态隔离。** 启动 setup/installer flavor guard 的测试必须使用 `tests/support/windows_isolation.py` 的 `isolated_windows_env(...)`：重定向 `LOCALAPPDATA`/`FLASHCLI_HOME`、设置 `FLASHCLI_WINDOWS_FLAVOR_PROBE=0` 和 loopback no-proxy，避免宿主已有的 native/WSL 安装注册表记录改变结果；native lifecycle 与 installer guard 测试必须使用该 helper，不能复制零散键。仅 PowerShell 的 desktop E2E 脚本必须在临时 `LOCALAPPDATA` 期间设置同样的 `FLASHCLI_WINDOWS_FLAVOR_PROBE=0` 并在 `finally` 恢复。该 helper **不**虚拟化 HKCU Run/登录项、计划任务、服务、防火墙规则、WSL 发行版或 PATH。确实断言这些主机级写入的测试（例如 native lifecycle 自启动测试）必须使用唯一的测试自有名称、在 `finally` 清理，并视为会修改宿主的测试：发布证据优先用一次性 VM，或明确接受基于清理的隔离。不读取 flavor guard 的其他临时状态测试只需隔离各自临时目录/env，且不得留下主机全局状态。

**测试监听地址仅限 loopback。** 所有测试自有服务器/Agent/HTTP 监听器必须绑定显式回环地址，如 `127.0.0.1:0` 或 `[::1]:0`；测试不得绑定 `0.0.0.0`、`[::]` 或 `:port` 通配地址，也不得调用探测通配 socket 的端口 helper。这样可避免 Windows Defender 防火墙对临时测试二进制弹交互式提示；管理员令牌不意味着自动放行防火墙。确实要测试 LAN/通配绑定的用例必须放到有明确防火墙策略的一次性 clean VM，不能放进默认宿主 gate。

复用优先于重建：

- 一套专用 venv 和 WSL 环境由所有 profile 共享，而不是每个 profile 创建或重建。测试仍使用廉价的单测试 `FLASHCLI_HOME`/客户端状态/日志/端口，但在共享环境中安装的包或修改的工具链会保留到显式 `test_env_prepare.py --clean`。profile 不会自动获得重置副本，其准备步骤必须容忍这些保留状态。
- 若初始化会下载/构建大产物或耗时明显，即视为昂贵：模型权重、torch/CUDA/Python wheel、uv/pip 缓存、准备好的模型/bundle venv、Go/Rust 构建缓存与 dev 二进制、干净 rootfs/已准备 WSL 发行版、黄金 VHDX/VM 镜像和安装器工具链。这些应准备一次并复用；不要每个测试、每个流程、每次重跑都重新创建。必须修改已准备资源的测试应从中复制/overlay 出一次性副本，规范缓存保持不变。
- 缓存条目是不可变输入，使用稳定 key 寻址：源码 revision/tag/commit、模型 revision/校验和、工具链/编译器/Python ABI、OS/arch 以及格式/协议版本。preflight 需要低成本校验存在性和校验和/大小；缺失时给出文档化的准备命令，不能静默重建/下载或使用不完整数据。尽量提前准备在 `dist/cache/...`（或文档化缓存根）中。
- 缓存必须有清晰的失效路径：源码工作树、ABI、工具链、模型 revision 或缓存格式变化会使对应条目失效；可以显式提供清理/刷新缓存的命令。`--fresh` 清空步骤恢复状态和一次性运行状态，不强制删除昂贵的共享资源缓存，除非明确请求缓存失效。
- 重置必须廉价且安全：只重置一次性层（临时 home、日志、端口、overlay、一次性 OS 中安装的包状态），不删除可复用基础缓存。若没有廉价 copy-on-write，只复制测试需要的可变部分，不克隆多 GiB 整树。
- 复用不能替代真实边界或证据：release/install 步骤仍必须从当前 checkout 构建包/安装器（不能用缓存/预烘焙的发布产物），dev 二进制仍遵循新鲜度规则，每个选中测试仍必须执行并断言结果。缓存命中只是环境前提，不能替代测试结果。

大体积固定资源：

- 模型权重、已下载 bundle、包/工具链缓存、干净 rootfs 包、黄金 VHDX/VM 镜像和预构建 fixture 可以一次性准备在 `dist/` 下的稳定缓存目录（例如 `dist/cache/...`、`dist/bundles/...`）或明确记录的外部缓存根中。存在经过校验的缓存时，不要每次重跑都重新下载多 GiB 资源。
- 通过只读 bind/符号链接/junction、硬链接/reflink、overlay 或黄金镜像克隆从缓存初始化一次性环境。任何会被测试修改的操作（缺权重重拉、resync、unload、应用安装、缓存修复）必须在一次性环境内的副本/copy-on-write 视图上执行，绝不能修改规范缓存条目。
- 缓存条目必须版本化或钉住版本（模型 revision、工具链版本、rootfs/VM 镜像校验和），并能低成本校验；缺失、过期或损坏的前提条件应在 preflight 失败并给出准备指令，不能静默重下或使用不完整数据。要求离线执行的测试必须在缓存准备好后可以通过。
- 可以从黄金模板复制/链接创建一次性环境，但必须排除开发者发行版或 home 中的私有用户数据/密钥。缓存目录不进入 git 或发布产物，除非某个明确声明的 release 步骤把它作为输入；绝不能缓存密钥。

### 清理与收尾

清理针对测试自有进程和临时状态。共享 venv 与专用 WSL 环境不属于单次测试，会保留到显式 `test_env_prepare.py --clean`：

- 无论**成功、失败、超时还是取消**，都必须通过 `finally`、fixture teardown、`trap` 或 runner 的进程树终止执行清理。不得用 `SilentlyContinue` 吞掉宿主可见残留。
- 停止流程启动的所有 daemon、子进程、服务和进程树；关闭监听端口；删除为本次运行创建的临时目录、安装目录、日志、socket、环境变量覆盖、符号链接/junction 和引用。删除本次安装产生的包/用户/组、systemd 单元、计划/登录任务、注册表键、ACL，以及测试创建的 VM checkpoint；恢复流程修改过的全局设置或 PATH。测试 teardown 绝不终止、注销或删除共享已准备的 WSL 环境。
- 只允许留下 `dist/` 下明确声明的输出/证据，以及明确可复用的基础环境/缓存（权重、工具链、已准备发行版/黄金镜像）。删除单测试 overlay、临时 home、日志和可变克隆。不得在用户 home 留下测试临时文件，不得遗留运行中的服务、监听端口、特权任务、挂载中的发行版或过期锁；清理不得删除可复用基础环境或缓存。
- 清理必须对链接安全：只删除符号链接/junction/reparse point 本身，绝不沿它们递归进入共享缓存；递归删除前校验解析后的真实路径位于一次性根目录内；平台不支持链接时提供复制回退。
- 在缓存根下使用唯一、属于本次测试的命名/路径，只删除自己的内容。中断运行遗留的过期一次性环境只有在归属明确时才允许在 preflight 清理。清理必须幂等且有超时上限。
- 遗留宿主可见状态的清理失败必须报告并使流程失败（不能掩盖主要失败）；release/install/desktop 证据如果其一次性环境或特权副作用没有完整收尾则无效。显式的调试“保留”开关可以供人工排查，但不能默认开启，也绝不用于证据运行。
- **release/upload 脚本测试使用 git sandbox。** 覆盖 `release_go.sh --upload`、tag、GitHub/Gitee 发布的测试必须在临时 git 仓库/clone/worktree（或拥有独立 refs 的等价副本）中运行，使用 fake `gh`/HTTP 客户端或本地 bare Git remote，且不能触碰开发者的真实仓库或在线发布服务。测试不得在真实仓库创建、移动或推送 tag；每个测试后断言真实仓库的 `git tag -l` 和 refs 未变化并清理 sandbox。负向 upload/校验测试必须在任何 tag 创建或上传调用之前失败。

### 提升权限流程

流程需要提升权限（Windows 管理员或 Linux root）时：

- 提权属于显式声明的步骤，不属于整个 profile。普通构建、测试、打包、staging、上传、诊断和清理都留在普通权限父进程；只有带 `requires: [admin]` 的 Windows 步骤或注册的 Windows-only workflow 才可调用 elevation broker。
- 已是 Administrator 时直接运行该步骤，不启动、不连接、也不探测 broker，UAC 次数记为 0。已有管理员权限的进程绝不再次请求提权。
- 普通权限人工会话最多启动一个每工作区 broker，并只弹一次 UAC；之后所有管理员步骤、失败排查、修复、重试和新调用持续复用。由人用 `python scripts/elevated_runner.py --stop` 或默认 480 分钟有界 idle 过期停止。不得增加无人值守任务、服务或 CI 管理员 agent。
- broker 通过 ACL 限制的状态目录（`%LOCALAPPDATA%\flashcli\elevation\<workspace-hash>` 或显式 `FLASHCLI_ELEVATION_STATE`）提供带令牌认证的 loopback JSON IPC。只接受注册 workflow ID、固定脚本、有界类型参数、安全配置环境键和存活的同工作区调用者；拒绝任意可执行文件、shell、路径、令牌、profile 覆盖和已死亡 requester PID。共享 VM 资源串行化；超时、取消和 broker 关闭通过 Windows Job Object（失败时 `taskkill` 回退）终止完整子进程树。
- 子进程继承 `FLASHCLI_ADMIN_SESSION` 和记录的 UAC 次数。带会话标记但没有管理员权限的子进程直接失败；已提升子进程再次 bootstrap 或 `RunAs` 也失败。证据记录 `already_admin/uac_count=0`、`broker_session/uac_count=1` 或 `no_admin/uac_count=0`。
- `gate`、`dev`、`pr`、`heavy`、普通只读命令（`--list`、`--list-steps`、`--timings`）和普通打包不会弹窗或连接 broker。唯一例外是 Windows `install_smoke`/`release` 的 clean-VM 能力检查（`windows_install_smoke_vm`）：非管理员时提交固定的只读 `hyperv-vm-status` workflow，并复用后续管理员步骤所需的 broker；已是管理员时直接探测。Linux root 与共享专用 WSL 环境的 root 是独立权限层；clean-VM guest 管理员属于 guest，宿主机的 Hyper-V checkpoint/验收步骤仍使用宿主机 broker。
- 直接以普通权限调用管理员专用脚本时快速失败并给出明确提示。正式 `test.py` 步骤和 Hyper-V 入口 helper（`GuestLib.ps1`）调用 broker client，不再保留第二条 `Start-Process -Verb RunAs` 路径。

## 5. Profile、平台变体与能力

`tests/profiles.json` 有两个 map：

- `modules`：命名的路径 glob（`gateway`、`scheduler`、`bundle`……）
- `profiles`：profile 场景。每个 profile 声明 `platforms: {linux, windows}`；每个变体声明自己的 `requires`、`budget_s` 以及选择项（`include`、`modules`、`commands`、`steps`、`go_packages`、`gpu_block`……）。不存在隐式的顶层 `platform` 回退，也不自动委托 WSL。

Profile 角色：

| Profile | 用途 | 平台变体 |
|---|---|---|
| `dev` | 快速 unit/contract 套件 | linux 与 windows；共享测试在两个平台都原生运行 |
| `pr` | dev + 使用真实 dev 二进制的 integration | fixture 可移植的 linux 与 windows；剩余 Linux-only fixture 必须移植或由平台专属模块拥有 |
| `heavy` | dev/pr + gateway/bundle E2E 与真实 Python infer | linux 与 windows；Windows 包含原生 Python infer E2E（`e2e/windows`） |
| `gateway` | 网关模块 profile | linux 与 windows；共享 gateway/server 测试在两个宿主原生运行 |
| `scheduler` | 调度模块 profile | linux：真实 GPU 矩阵；windows：原生覆盖率门禁 + 真实 Windows daemon/模型矩阵（`tests/e2e/scheduler/scheduler_windows.py`：预加载、跨模型驱逐、子进程崩溃恢复、空闲停止/重启） |
| `runtime`、`flashhub`、`github` | 领域/模块 profile | linux 与 windows |
| `flashrt` | 运行时矩阵 profile | 仅 linux |
| `desktop` | 桌面模块 | linux：`cargo test`；windows：`cargo test` + 真实 Windows UI Automation；声明的 GPU 默认必需，只能用 `--skip-gpu` 显式豁免 |
| `cli_commands` | 独立 CLI 命令面 | linux 与 windows；真实宿主二进制；同时被 `gate` 选择 |
| `gate` | 发布正确性门禁 | linux 与 windows；共享测试在两个 OS 各自原生运行；默认要求 GPU block |
| `install_smoke` | 打包 + 真实安装/启动 smoke，包含独立 CLI 安装/升级/卸载生命周期矩阵与干净环境安装 smoke | linux 与 windows；按平台要求 root/admin |
| `release` | `gate` + `install_smoke` 的组合 | 默认全平台（Windows 上原生 Windows + WSL Linux；Linux 主机 fail-closed 并提示 `--platform linux`） |
| `bench`、`coverage` | 非门禁工具 | 按声明提供变体 |

`windows-python` 取消。其中测试迁入 `dev`/`pr`/`heavy`/`runtime`/`gate` 的 Windows 变体；`e2e/windows` 是原生 Windows 模块。不要新增 OS+语言拼接的 profile 名。

### 选择规则

- 默认：只选择 `platforms[host_os]`。
- Windows 上 `--with-wsl` 额外在 WSL 中运行 `platforms.linux`。如果不存在原生 Windows 变体，则只运行 Linux 变体并明确说明；绝不把缺失的原生变体报告成通过了 Windows 覆盖。
- Linux 上 `--with-wsl` 直接给出明确错误；Windows 证据必须在 Windows 主机获得。
- 缺少变体时 preflight 失败并给出可操作提示，绝不自动回退 WSL。
- 所有被选中的变体都必须通过。报告记录 OS/平台变体（`platform`、`requested_platforms`、`wsl`），避免原生结果与 WSL 结果混淆。

### 共享测试与平台排除

对每个共享功能模块，契约测试套件在两个变体中必须是同一份测试代码。成对变体使用相同的 Go 测试包入口（默认 `./...`）；平台变体不得为共享模块维护宿主专属的包或测试白名单。只有验证适配器边界真实 OS 设施（例如 `/proc`、systemd、ELF/`ldd`、POSIX shell fixture、Windows UI Automation）的测试才可以不进入某个变体。这类适配器测试使用 build tag/平台目录，不得替代共享契约套件，也不得用 skip 隐藏缺失能力；不能以“Linux 已通过”为理由省略 Windows 测试。

Go 共享契约覆盖放在普通 `*_test.go`，只有真实适配器集成检查放在 `//go:build` OS 专属套件；这些文件不得包含业务策略或功能流程。Python 共享行为通过平台适配器/fake 或显式宿主值覆盖；只有真实 OS 设施 fixture 才可以通过平台专属模块选择，绝不使用 `pytest.skip`。共享测试中不得包含宿主 OS 分支或平台专属排除；平台标签文件仅限窄范围真实 OS 适配器集成测试，任何新增例外都视为缺陷。

### 能力块与显式豁免

能力要求始终 fail-closed。profile 变体可以声明 `gpu_block`，包含仅 GPU 使用的 `modules`/`include`/`commands` 以及 `requires: ["gpu"]`。声明了 `gpu_block` 的变体默认都要求该 block（当前为 `gate.platforms.linux`、`gate.platforms.windows`、`scheduler`、`desktop.platforms.windows`）：

- 缺少 GPU（或其他必需能力）时 preflight 失败，并在适用时提示使用 `--skip-gpu`；
- `--skip-gpu` 只豁免声明的 `gpu_block`：打印 warning、跳过该 block、继续执行所有必需的非 GPU 测试/命令，并把豁免写入报告（`waivers.gpu`、被跳过的 block 名）；
- 豁免后如果没有任何可执行测试，显式失败并提示 `profile has no non-GPU tests`；
- 被豁免的 block 不是 `pytest.skip`；required 套件仍必须满足 `skipped == 0`。

其他能力/模块豁免遵循同样显式、声明并记录的模式；绝不根据宿主探测自动跳过缺失能力。所有 profile、模块和 JSON 标识符使用 `snake_case`（`install_smoke`、`gpu_block`、`platforms`、`go_packages`……）。

profile 还可以执行命令或步骤。每条命令/步骤是一个对象，包含 `name`、`run`、`timeout_s`、`expected_s`；release/install 步骤还必须声明 `outputs`。跨选中变体的完全相同的 `run` 会去重；runner 用这些声明做心跳、慢步骤告警和硬超时。

新增环境能力时，在 `tests/support/capabilities.py` 增加检查（例如新的 GPU 厂商或外部服务），然后加入所有运行该测试的 profile 变体。缺能力时由 `test_env_check.py` 直接报告并给出修复提示。`test_extras` 必须覆盖已提交的 pytest 配置所需插件（`pytest`、`pytest-timeout` 以及进程内测试依赖），并通过包元数据校验依赖最低版本（例如 `uv>=0.14`）。

每个能力探测都独立计时并有上限（`FLASHCLI_TEST_PROBE_TIMEOUT_S`、`FLASHCLI_TEST_INDEX_TIMEOUT_S`）。`go` 表示 **Go >= 1.24**（解析版本，不只是 `which go`）；Windows `install_smoke`/`release` 变体要求 `windows_install_smoke_vm`，在构建前校验 `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`、本地 Hyper-V VM 以及 `clean-no-wsl-v3` / `wsl-ready-logon` checkpoint（遵守 checkpoint 覆盖变量）；仅非管理员时使用只读 broker 状态探测。`test_env_prepare.py` 会自动发现并保存唯一匹配的 VM 到 `dist/cache/test-harness.json`（也可用 `--windows-install-smoke-vm NAME` 显式指定）；`test.py` 与 `test_env_check.py` 在环境变量未设置时读取该保存选择。`python_index` 和实时服务探测在显式 `--network` 模式下会合并 Windows 系统注册表代理并保留显式环境代理与 `NO_PROXY`/`no_proxy`，使浏览器可访问的 endpoint 在这里也可达；`python_index` 探测实际使用的 `UV_DEFAULT_INDEX` / `UV_INDEX_URL` / `PIP_INDEX_URL`（也读取 `~/.flashcli/mirror.env`；默认 PyPI），并拒绝 403 等 HTTP 错误，索引配错或不可达会在显式 `--network` 检查或实际下载依赖时失败。profile 测试与宿主镜像配置隔离：pytest 会移除镜像环境变量，验收测试夹具也不读取 `~/.flashcli/mirror.env`，因此测试子进程只使用显式测试环境变量或默认 PyPI。验收夹具通过 `sysconfig` 从已准备测试解释器的脚本目录解析 `uv`（找不到时回退 PATH），同一套 helper 同时适用于专用 Windows venv 与共享 WSL 测试环境。Windows `test.py`/pytest 子进程默认把 `TEMP`/`TMP` 放在同一磁盘 checkout 旁的 `<checkout>-test-tmp`，把 `GOCACHE`、`UV_CACHE_DIR` 和发布会话放在 checkout 的 `dist/` 下（可用 `FLASHCLI_TEST_TMP` / `FLASHCLI_RELEASE_CACHE` 覆盖），避免占满 `C:` 系统盘。`python scripts/test_env_check.py PROFILE` 打印快速本地检查结果；`test.py` 会自动执行同一套快速检查。`--list-steps` 打印可执行计划且不要求环境就绪。

禁止：

```python
pytest.skip("no GPU")
pytest.mark.skipif(os.environ.get("CI"), ...)
pytest.importorskip("fastapi")
```

应该：

- 把测试移到拥有该要求的模块/profile 变体；或
- 让 profile 变体声明该能力并在 preflight 失败；只有声明的显式豁免（例如 `--skip-gpu`）才能跳过对应能力块。

## 6. 新增测试检查清单

- [ ] 测试位于正确的 `tier/module` 目录。
- [ ] 没有 `pytest.skip`、`skipif`、`importorskip`。
- [ ] 使用共享 `support` 路径/helper 和 `tmp_path`。
- [ ] 测试调用方可见契约，不读取 `runtime.GOOS`、`platform.system()`、`os.name`、`sys.platform` 来决定断言。
- [ ] OS 差异通过显式宿主值/fake 适配器注入；真实 OS 适配器测试使用 build tag 或平台专属文件，并保持相同契约期望。
- [ ] 新能力已加入 `support/capabilities.py` 和相关 profile。
- [ ] 新目录已加入 `tests/profiles.json` 的某个模块。
- [ ] 新 release 步骤声明 `name`、`timeout_s`、`expected_s` 和用于证明执行过的 `outputs`；完全相同的命令会被去重。
- [ ] 测试在一次性/隔离环境中运行（临时 home/端口/进程、专用 daemon、共享专用 WSL 发行版/VM），不会修改开发者的真实状态。
- [ ] Windows 临时环境 E2E 使用 `tests/support/windows_isolation.py`（或等价主机全局隔离，包含 `FLASHCLI_WINDOWS_FLAVOR_PROBE=0`），在已有真实 native/WSL 安装的主机上也能通过。
- [ ] 测试自有服务器/监听器绑定显式 loopback（`127.0.0.1:0`/`[::1]:0`），不绑定通配地址，不依赖交互式防火墙 Allow。
- [ ] live/网络测试有 committed 的每请求/每次尝试 timeout 与有界重试预算；preflight 探测外部 endpoint。
- [ ] 大体积固定资源来自准备好的缓存；会修改资源的流程先复制到一次性环境，不改变规范缓存。
- [ ] 昂贵初始化（venv/工具链/发行版/VM/权重/wheel）被复用或缓存，不会每个测试/每次运行重建；复用遵守隔离，不泄漏可变状态或密钥。
- [ ] 清理在成功/失败/超时都会处理测试自有进程、服务/任务、临时文件和链接；不会删除共享 venv/WSL 环境，只有显式准备命令 `--clean` 才删除。
- [ ] 所属 profile 通过且 `skipped == 0`。
- [ ] `dist/test-reports/<profile>.json` 中能看到新增测试。
- [ ] 如果测试固化了行为，相关 spec/standard 已更新。

## 7. 测试变更 review 清单

- [ ] 测试能否为它声称覆盖的 bug/行为失败？
- [ ] 风险在真实边界时，是否测了真实边界（二进制/daemon/socket/GPU）？
- [ ] 同一份共享测试代码和断言是否能在 Linux 与 Windows 原样运行，平台变体只提供环境能力？
- [ ] 共享测试是否避免了宿主 OS/路径/后缀/权限/信号/错误文案分支，OS 专属逻辑是否放在适配器内部而不是被测试绕过？
- [ ] 环境是否声明在 profile 中，而不是藏在 skip 里？
- [ ] 状态是否隔离（home、端口、临时目录、进程）？每个会修改状态的流程是否使用一次性环境，且已验证目标是一次性的而不是宿主安装/运行时发行版？Windows 是否隔离了注册表/uninstall、HKCU Run、计划任务、服务、防火墙、WSL 和 PATH（关闭 flavor probe），使宿主已有安装不影响结果？
- [ ] 测试监听是否为 loopback-only、live 测试是否有界超时、release upload/tag 测试是否只在临时 git sandbox 中运行且不改变真实仓库 refs/tags？
- [ ] 大体积固定资源是否从缓存复用且不被修改，复制/链接安全并有版本/校验和验证？
- [ ] 是否复用已准备环境/缓存而不是每个测试/每次运行重建昂贵工具链/venv/发行版/VM/权重？是否只重置廉价可变层并有安全的缓存失效路径？
- [ ] 清理是否覆盖测试自有进程、服务/任务和临时状态，避免沿链接进入共享缓存，并保留共享 venv/WSL 环境供所有 profile 继续使用？
- [ ] 宿主覆盖开关是否显式且不用于 release 证据？
- [ ] 断言是否足够具体，能定位回归？
- [ ] 若这是缺陷修复，回归是否从报告时的真实入口与环境复现原症状，并能证明上层决策/接线错误会导致失败，而不只是底层辅助函数通过？
- [ ] 修改后聚焦模块 profile 是否仍通过？
- [ ] 行为变化时，英文文档和中文镜像是否已更新？

## 8. Fake 与 live 服务

- **Fake FlashHub**：使用本地 `http.server`/`httptest` fixture，必须提供与真实 index 相同的 JSON 形状，包括两种 CDN layout。
- **平台适配器**：共享契约测试注入显式平台值或 fake 适配器（文件系统/路径规则、进程控制、权限、包管理器、GPU/ABI 探测），使调用代码在任一宿主上原样运行。只有窄范围适配器集成测试才使用真实平台适配器。
- **live 服务**只放在 `e2e/flashhub`，并且要便宜：只取 index/manifest；只有明确的拉取测试才能下载多 GiB 权重。所有 live 网络测试的每次请求/尝试必须包在 committed timeout 内（禁止无界 `context.Background()`），限制重试次数，并由显式 `test_env_check.py --network` 深度 preflight 覆盖（跟随 HTTP 重定向）；每次运行前的自动检查保持快速且本地。只有明确外部瞬态失败才允许原命令不带 `--fresh` 重试；endpoint 缺失是快速宿主前提失败，不能拖成 gate 后段卡住。
- **GPU** 测试使用真实设备；当断言涉及放置、淘汰或 OOM 时，不要用 fake VRAM。单元测试可以用 fake allocator 覆盖策略分支。
- **桌面**测试必须通过 Windows UI Automation 操作真实窗口；UI 行为不接受 mock。测试会修改目标 daemon（preload/unload、应用安装/配置/卸载），还可能删除/修复权重文件；默认自动 harness（`tests/e2e/desktop/run_desktop_acceptance.py`）在一次性测试 WSL 发行版的只读基础 home 上用 overlay 创建每次隔离的 home，显式 `FLASHCLI_DESKTOP_API_URL` 模式则必须指向带一次性缓存副本的一次性运行时，绝不能指向用户的宿主安装或宿主运行时发行版。客户端状态使用临时 `LOCALAPPDATA`；脚本不得为操作缓存而硬编码宿主 WSL 发行版，必须显式传入一次性 daemon 的发行版/home（见 §4）。`desktop/src/main.rs` 里的每个按钮都必须登记在 `tests/e2e/desktop/button_coverage.json`，并写明真实检查、单元/后端测试，或显式的 `not-reachable` 原因。验收机能够产生的状态**不能**作为 `not-reachable` 理由：删除死分支，或驱动真实流程。Windows 验收机仅对无法产生的状态保留显式 `not-reachable` 条目（Linux-only 数据访问 UI、设备信息错误态，以及无法向 egui 自定义 TextEdit 输入日志搜索词）。契约测试 `tests/e2e/desktop/test_button_coverage.py` 会在新按钮没有覆盖声明、或声明的检查不存在时失败。浏览器和原生对话框按钮仍然真实点击；`FLASHCLI_DESKTOP_TEST_LINKS` / `FLASHCLI_DESKTOP_TEST_EXPORT_DIR` 只替换外部副作用。

## 9. 报告、耗时与命令

每个 profile 变体写入：

```text
dist/test-reports/<profile>-<platform>.xml   单个平台变体的 JUnit
dist/test-reports/<profile>-<platform>.json  变体、commit、要求、计数、耗时、豁免
dist/test-reports/<profile>.json             所有选中变体的聚合结果
dist/test-reports/timings.jsonl              每个变体每次运行一行（成功和失败）
dist/test-state/<base_label>-<platform>.json 该 profile 变体成功的阶段记录（恢复状态）
dist/test-reports/go-test-<platform>.jsonl   各平台独立的 Go test JSON 流
dist/test-reports/<label>-go-failure.log     go 阶段失败时的失败详情
```

例如 `gate-windows.json`、`gate-linux.json`（WSL 变体带 `"wsl": true`）、`release-windows.json`、`release-linux.json` 以及聚合的 `release.json`。报告记录 `platform`、`requested_platforms`、`wsl`、`gpu_block` 状态和显式 `waivers`（例如 `--skip-gpu` 及被跳过的 block 名）。

报告记录 `duration_s`、`platform`、`requested_platforms`、`wsl`、`waivers`、`steps`（名称、状态、退出码、耗时、声明产物）和 `phases`（`dev-bins`、`gofmt`、`pytest`、`go`、cargo 以及每个打包/构建步骤；gate profile 还会在 pytest 前运行 `go-compile` 早期阶段，使跨平台 build tag/$GOOS 编译错误快速失败）。runner 日志统一 UTF-8 且按平台隔离，Windows/Linux 不得复用同一个可变 `go-test.jsonl`。Go 阶段失败时报告与 `<label>-go-failure.log` 保留失败输出，不必为了诊断重跑。失败运行也会写报告和耗时行，并带上 `failed_phase`，因此慢的坏阶段同样可见；缺能力由独立的 `test_env_check.py` 报告观察值和耗时。`pytest` 使用 `--durations=10`；报告还保留最慢的 10 个 pytest 和 Go 测试，单个慢测试可直接定位，不会被套件总耗时掩盖。

每个步骤声明 `timeout_s`（硬杀）以及 release 步骤的 `expected_s`（审查预算）和 `outputs`（产物）。runner 每 `FLASHCLI_TEST_HEARTBEAT_S` 秒（默认 20）打印心跳，等待坏镜像的步骤会明显卡住；超时后杀掉整个进程树并以 124 失败。超过 `expected_s` 只打印 `WARN` 不失败。每个 profile 还声明 `budget_s`；超出预算会打印带最慢阶段的 `WARN`。二者都应作为 review 项去调整测试，而不是接受慢 profile。查看最近运行：

```bash
python scripts/test.py --timings
```

### 工具自身复用与显式命令产物

Go 使用原生缓存复用成功的包测试结果。runner 默认不传 `-count=1`；需要观察实时状态时由 `--fresh` 恢复该参数。pytest 默认完整运行选中的路径，标准 `.pytest_cache` 可支持显式 `--last-failed`/`--lf` 修复运行。runner 不保存 pytest 或 Go 的测试结论。

只有声明 `outputs` 的有序命令步骤，才能在同一工作树且输出文件仍匹配记录哈希时复用。用途限于已经构建的安装包供后续 smoke 场景重复使用等明确产物。失败或中断的步骤绝不复用。`--fresh` 绕过全部此类输出并强制 Go 不复用测试结果，但不会删除 uv、Go 构建、Cargo、WSL、VM 或下载资源缓存。`--list` 和 `--list-steps` 不执行也不复用步骤。

组合 `release` profile 会按平台和组件独立校验恢复的 tree/environment 绑定证据：完整的 `gate` marker/report 证据只跳过该平台的 `gate`，干净的 `install_smoke` 报告只跳过该组件的 `install_smoke`；复用证据会用当前 commit 重新定稿，并重新生成 release 汇总报告。证据缺失/过期、环境或 tree 不匹配，或使用 `--fresh` 时，仍会执行受影响组件。

环境检查与准备是独立命令。`test.py` 不安装、修复或供给工具；它会在执行前自动运行一次共享快速环境检查，管理员工作流由独立的 `elevated_runner.py` 模块管理。

**开发循环：** 只运行拥有该变更的最小 profile，再跑模块门禁；完整 `release` 只在发布前运行：

```bash
python scripts/test.py dev --module models   # 或对应模块
python scripts/test.py gateway               # 模块门禁
python scripts/test.py scheduler             # 默认要求 GPU
python scripts/test.py scheduler --skip-gpu  # 显式、可审计豁免
python scripts/test.py pr                    # 合并前集成门禁
python scripts/test.py gate                # 当前 OS 的正确性门禁
python scripts/test.py cli_commands        # 独立 CLI 命令面（也包含在 gate）
python scripts/test.py gate --skip-gpu     # 只豁免 GPU block
python scripts/test.py install_smoke       # 打包 + 真实安装 smoke
python scripts/test.py gate --with-wsl     # Windows：原生 + WSL Linux 门禁
python scripts/test_env_check.py release # 探测选中的发布环境
python scripts/test.py release --list-steps
python scripts/test.py release             # 全平台完整发布（Windows + WSL）
python scripts/test.py release --platform linux   # Linux 主机显式局部发布
python scripts/test.py release --fresh     # 绕过命令产物复用和 Go 原生测试结果缓存
```

不要每次改动都重跑 `release`。用 `--timings` 与之前的运行对比；如果简单改动让 profile 明显变慢，先定位回退的阶段再合并。

Windows 上 profile 默认运行原生 Windows 变体。`--with-wsl` 才会额外运行 WSL Linux 变体；没有 Windows 变体的 profile 会 preflight 失败并给出提示，而不是静默跑 Linux。除仅支持 Linux 的 `flashrt` 外，所有 profile 均支持原生 Windows 执行（见 [development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md) — Windows 开发执行）。

不带参数的 `pytest` 只运行 `tests/unit`。开发时可以用 `pytest tests/<path>` 跑单个文件，但它不能替代 profile 门禁。`tests/unit/scripts/test_profiles.py` 会强制检查目录布局、模块 glob、pytest 严格配置，以及 Python/Go 的零 skip 规则。

覆盖率审查：

```bash
python scripts/test.py coverage
go tool cover -func=dist/test-reports/go-cover.out
```

`coverage` 是审查工具，本身不是通过/失败门禁。网关/调度改动合并前应检查 `internal/server` 的未覆盖分支。

## 10. 反模式

| 反模式 | 拒绝原因 |
|---|---|
| 用 `pytest.skip` 处理缺环境 | 隐藏覆盖，让 “green” 失去意义 |
| required 套件里用 `pytest.importorskip` | 把坏环境变成通过 |
| 共享 `~/.flashcli` 或固定端口 | 顺序依赖、flake、破坏性 |
| 对宿主 daemon/`flashserver_ubuntu`/日常发行版运行写测试 | 修改用户状态；证据不隔离 |
| 修改共享缓存中的权重/应用 | 污染后续测试和离线运行 |
| 每个测试/每次运行重建 venv/工具链/发行版/VM 或重下权重 | 浪费大量初始化时间；应复用准备缓存/基础环境 |
| 通过删除共享可复用基础/缓存来重置测试 | 破坏后续测试/运行所需的昂贵准备环境 |
| 沿符号链接/junction 递归删除缓存 | 破坏共享大体积资源 |
| 只在成功路径清理或忽略残留 | 污染宿主和下一次运行 |
| 假设 `/health` 可达就是一次性环境 | 可达的宿主 daemon 仍是宿主 daemon |
| 用 `time.sleep` 等就绪 | 慢且不稳定；应使用 readiness 探测 |
| `unit` 里联网 | 不确定且慢 |
| Windows 运行隐式回退 WSL | 把 Linux 证据报告成 Windows 证据 |
| 用 Linux-only 通过替代 Windows 覆盖 | 共享源码仍包含 OS 分支 |
| 共享测试读取 `runtime.GOOS`/`platform.system()`/`os.name` | 让契约依赖 OS，掩盖适配器边界泄漏 |
| 共享契约测试断言宿主 `.exe` 后缀、路径分隔符、权限位、信号名或 OS 文案 | 固化了宿主/实现细节，而不是调用方契约 |
| 为共享模块维护平台专属包或测试排除 | 产生不同套件，而不是一份共享契约加注入的 OS 适配器 |
| 把共享契约复制到 `_windows_test.go` / `_linux_test.go` | 重复测试且允许两端行为漂移；应参数化/注入 |
| 把业务/功能测试放进平台专属测试文件 | 让功能契约依赖宿主 OS；业务行为必须由共享套件统一测试一次 |
| `windows-python` 这类 OS+语言 profile 名 | 割裂测试矩阵；应归入平台变体 |
| 缺 GPU 时自动跳过而不是 fail-closed | 把必需能力变成隐藏 skip |
| 有结构化字段却断言日志文本 | 脆弱且难以定位 |
| 一个巨大 E2E 测试覆盖十个行为 | 失败无法定位回归 |
| 把 helper 复制进测试文件 | 与共享 host 行为漂移 |
| 只测解析器、绘制 helper 或适配器就当作已覆盖用户报告流程 | 漏掉选择或连接 helper 的决策层；必须从报告时的入口和环境复现 |
| 用非 TTY 的 `go test`/CI 进程充当交互终端分支的覆盖 | 该分支从未执行；应注入宿主事实并在真实终端边界验收 |

## 11. 调度关键验收

修改 `go/internal/server/scheduler.go`、网关准入、Manager drain/health 或 serve-host 推理门控时，需要同时具备四层：

1. **分支单元测试**：每个决策和失败分支都有。
2. **流程测试**：驱动真实转换（排队后释放、drain 后 resume、抢占后重启），不能只调用 helper。
3. **真实 GPU 验收**：每个 `gate` 和 `scheduler` 变体默认要求其声明的 `gpu_block`。`gate` Linux 运行调度覆盖率、Go 矩阵、`e2e/scheduler/**` 与 `scheduler_public.py`；`gate` Windows 运行真实 GPU doctor/env-key 验收块。`scheduler` profile 也有原生的 Linux/Windows 变体：Linux 使用 `scheduler_public.py`，Windows 运行 `scripts/check_scheduler_coverage.py` 加 `tests/e2e/scheduler/scheduler_windows.py`，对真实原生 OmniVoice、Spark bundle 执行预加载、LRU 驱逐、子进程崩溃恢复、空闲停止与重启。缺 GPU 或 native ABI 时 preflight 失败并提示 `--skip-gpu`；传入 `--skip-gpu` 只豁免声明的 GPU block，并记录到报告。本地 `python scripts/test.py scheduler` 遵循同样的 fail-closed 规则且接受同样的显式豁免。
4. **竞态与日志证明**：连续 3 次 `go test -race ./internal/server`，以及断言文档化 `sched` 事件/字段的测试。

### 必需分支矩阵

- **Acquire**：已有 ready/busy lease；starting/stopping/draining 等待；启动失败；context 取消；placement 成功；驱逐；busy 抢占；入队；队满；等待超时；启动失败；scheduler shutdown。
- **Placement**：max_loaded、显存不足、CPU fallback、CPU disabled、无兼容 runtime、无 manifest 元数据、启动中显存预留。
- **驱逐/drain**：LRU idle victim、后台 busy 跳过、drain 端点失败、非 idle resume、drain 中取消、stop 前 lease 竞态、stop 超时、force unload。
- **抢占**：starvation、`readyAt` 的 min residency、cooldown、无 victim、defer 原因、victim drain/resume、draining 计入 active。
- **重启/崩溃/idle**：持有 lease 时子进程崩溃、idle stop、按需重启、daemon shutdown、流被切断。
- **准入/fast-fail**：子进程队满、busy 超时、stale snapshot、非门控超时、`X-Request-Id` 透传。
- **日志**：每次调用一条 `sched acquire`，每次等待一条 `wait begin/end`，每次 drain/preempt/stop/start 一条转换；不能每 50ms 重复。

### 测试机制

- 不要用 `time.Sleep` 做同步或断言；用有超时的状态/事件/日志等待。
- 使用线程安全的日志 sink；后台 start/drain goroutine 可能在调用方返回后继续写日志。
- drain/lease 等待在测试中可覆盖（包级变量），并用 `t.Cleanup` 恢复。
- 测试不能因为后台分支没跑到而“通过”；必须断言转换。

### 旧方案清理

删除调度机制（例如 host FIFO 推理队列）时，同一次变更删除其测试，并在新边界（serve-host gate、gateway fast-fail、Manager drain）补齐替代测试。仍断言已删除机制的旧测试属于缺陷，即使它能通过。

### 命令

```bash
python scripts/test.py scheduler              # 覆盖率门禁 + 真实 GPU 矩阵（默认要求 GPU）
python scripts/test.py scheduler --skip-gpu   # 显式豁免；非 GPU 检查仍运行
python scripts/test.py gate                   # 发布正确性门禁（默认要求 GPU）
go test -race -count=1 ./internal/server      # 连续运行 3 次
python scripts/check_scheduler_coverage.py
```
