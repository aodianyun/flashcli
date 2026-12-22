# 发布验证规范

<p align="right"><a href="release_verification_standard.md">English</a> · <strong>简体中文</strong></p>

本文是**host 发布**验证与发布的权威流程。合并前的开发检查见
[development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)。

## 1. 范围与前置条件

- 发布只从 **`main`** 出，绝不以 `dev` 发布中间版本。
- `main` 必须干净且等于 `origin/main`；发布脚本会强制检查。
- host 发布是**增量**的：保留所有已发布版本和 tag；只删除未发布的测试/草稿版本。
- 发布门禁必须针对**即将发布的同一个 commit** 通过。
- `dev` **只接受 PR**：绝不直接推送 `dev`。被发布的 `dev` 提交必须来自已 review 的
  PR（rebase-and-merge）。版本号变更、release notes 和所谓“本地”维护同样必须走
  PR；不在 `origin/dev` 上的提交不能作为发布 tip，直接推送不会因为发布而变成已
  review。
- 门禁启动前会 fetch `origin/dev`，只有 HEAD 可从 `origin/dev` 到达才会继续（见
  §3）。
- release notes **不提交**：它是发布元数据文件，通过 `release_go.sh --notes-file`
  传入，并原样用于 annotated tag、GitHub 和 Gitee。

## 2. 版本号

- 在 release 分支修改 `pyproject.toml` 的 `[project].version`（唯一来源）、
  `desktop/Cargo.toml` 的 `version`（三段前缀，例如 `1.0.9`）和
  `go/internal/server/openapi.yaml` 的 `info.version`，再通过 PR 合入 `dev`。桌面前缀
  不一致会导致打包失败；OpenAPI 版本不一致会让
  `tests/unit/server/test_version_sync.py` 失败。
  服务会在 `/openapi.yaml` 中注入当前运行版本，`/docs` 不会显示过期版本。
- host 版本：`X.Y.Z.YYYYMMDD`（日期不带点）。
- tag：`v<version>`（例如 `v1.0.9.20261120`）。
- 提交信息：`chore(release): bump version to X`。

## 3. 门禁、安装验收与发布 profile

发布验证由三个 profile 组成：

- `gate`：**正确性门禁**，包含 `platforms.linux` 和 `platforms.windows`。共享的
  平台无关测试必须在两个变体都原生运行；Linux 门禁证据不能替代 Windows 门禁证据。
- `install_smoke`：**打包 + 真实安装/启动验收**，包含 `platforms.linux` 和
  `platforms.windows`。
- `release`：`gate` + `install_smoke` 的**组合**，默认运行**全平台**，不重复定义
  测试。

profile 名和 JSON 键统一使用 `snake_case`（`install_smoke`、`gpu_block`、
`platforms`）。不再有 `release --target` 场景，也不允许 `windows-python` 这类
OS+语言 profile。

```bash
python scripts/test.py gate                 # 当前 OS 的正确性门禁
python scripts/test.py gate --skip-gpu      # 显式、可审计的 GPU block 豁免
python scripts/test.py gate --with-wsl      # Windows：原生 Windows + WSL Linux 门禁
python scripts/test.py install_smoke        # 当前 OS 的打包 + 真实安装 smoke
python scripts/test.py release --check-env  # 探测选中的变体和前提
python scripts/test.py release --list-steps # 打印可执行计划
python scripts/test.py release              # 默认全平台
python scripts/test.py release --platform linux   # Linux 主机显式局部运行
python scripts/test.py release --platform windows # Windows 主机显式局部运行
```

正式证据运行前，runner 会 fetch `origin/dev`，并要求 HEAD 可从 `origin/dev` 到达。
因此证据只对已经合入 `dev` 的 commit 有效；未合并的本地 tip 必须先走 PR。
`--list` 和 `--list-steps` 不执行任何步骤，因此跳过该检查。

### 默认平台行为

| 宿主 | 直接运行 `release` | 说明 |
|---|---|---|
| Windows amd64（有 WSL） | 全平台：先原生 Windows `gate` + `install_smoke`，再在一次性 WSL 发行版运行 Linux `gate` + `install_smoke` | 标准完整发布宿主；需要管理员 shell、Hyper-V 和 Git for Windows Bash |
| Linux amd64/arm64 | **Fail-closed**，明确报错并给出仅 Linux 命令 | `python scripts/test.py release --platform linux` 只运行 Linux `gate` + `install_smoke`，不能提供原生 Windows 证据 |

直接运行 `release` 绝不静默降级为当前平台。Linux 主机上的 `--platform linux` 是
显式的局部运行，用于 Linux 打包/本地验证；完整发布仍需要同一 commit 上两个平台的
证据（在 Windows 主机运行 `release --platform windows`，或在 Windows 上直接运行
`release`）。`--platform` 仅用于 `release`；普通 profile 在 Windows 上使用
`--with-wsl` 追加 Linux 覆盖。

### `gate` 平台变体

每个 `gate` 变体默认声明必需的 `gpu_block`：

- 缺 GPU 或缺 native-host ABI 时 preflight 失败，并提示使用 `--skip-gpu`；
- `--skip-gpu` 只显式豁免声明的 `gpu_block`：打印 warning、跳过该 block、继续所有
  必需的非 GPU 检查，并把 `waivers.gpu` 和被跳过的 block 名写入报告/证据；
- 豁免后若没有任何可执行测试，运行失败；
- 被豁免的 block 绝不报告成通过 GPU 矩阵，也不是 pytest skip；required 套件仍必须
  满足 `skipped == 0`。

| Profile 变体 | 运行内容 | 证据/产物 |
|---|---|---|
| `gate.platforms.linux` | 共享 unit/contract/integration、`e2e/gateway/**`、`e2e/bundle/**`、`e2e/flashhub/**`、`release/**`、带 `live` 的 Go `./...`、gofmt、dev 二进制、桌面 `cargo test`、scheduler 覆盖率，以及必需的 GPU block（`scheduler` 模块、`e2e/scheduler/**`、真实 GPU 矩阵） | `dist/test-reports/gate-linux.json`（及 `.xml`）、聚合 `dist/test-reports/gate.json`、gate 证据 |
| `gate.platforms.windows` | 所有可在 Windows 原生运行的共享测试（unit、可移植 contract/parity manifest、CLI integration + 离线 sync）、共享 Go 包矩阵（含平台感知的 `internal/server` gateway/scheduler/API 测试）、`e2e/windows/**` 原生 Python infer run/serve、upgrade E2E 与 fail-closed native lane、Windows 桌面 `cargo test`，以及必需的 Windows GPU block（`e2e/windows_gpu/**` 真实 doctor GPU/env-key 验收）；尚未原生支持的模块 fail-closed 或明确归类为 Linux-only | `dist/test-reports/gate-windows.json`（及 `.xml`）、聚合 `dist/test-reports/gate.json`、gate 证据 |
| `install_smoke.platforms.linux` | `scripts/build_go.sh`、Linux 桌面 `.deb` + 宿主内嵌包、包检查、强制真实安装/启动 smoke；amd64 主机上的 arm64 交叉包只做检查 | `dist/linux-package.json`、`dist/linux-package-arm64.json`、安装包产物 |
| `install_smoke.platforms.windows` | Windows 原生 setup Go 测试、真实桌面 release 构建、双 Inno 安装包（原生默认 + WSL）、宿主内嵌 zip、元数据/校验和检查，以及覆盖干净 native 安装、干净 WSL 安装、WSL 覆盖安装 WSL、WSL→native 切换、native→WSL 切换的强制 clean-VM smoke | `dist/windows-package.json`、`dist/windows-wsl-package.json`、`dist/windows/flashcli-desktop-setup-windows-amd64.exe`、`dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe`、`dist/windows-embed/flashserver-embed-windows-amd64.zip` |

Linux `gate` 覆盖包含仅发布使用的构建/安装检查（`tests/release`）：构建完整 Go
二进制集，校验 release 目录只包含 CLI 二进制和平台包资产并与 `sha256sums.txt` 一致，
通过本地 HTTP 服务安装这些资产，并验证错误校验和/缺失清单条目会被拒绝。两个 Linux
包步骤消费预构建的 `dist/go`；跨选中变体的相同命令会去重。

`install_smoke` 的 Linux amd64 原生包必须执行强制真实安装 smoke
（`install_smoke=true`）；arm64 交叉包无法在 amd64 主机安装，只记录包检查结果。
Windows 安装 smoke 使用 Inno `/LOG` 运行安装器，并断言完成前出现中间
`flashcli-progress step=...` 追踪行；即使安装最终成功，进度页空白、停滞或没有更新也
会失败，仅通过退出码、health 和 payload 哈希不算验收。

### 证据、报告与豁免

每个被选中的 profile 变体写入自己的报告：

```text
dist/test-reports/<profile>-<platform>.xml   该平台变体的 JUnit
dist/test-reports/<profile>-<platform>.json  变体、commit、要求、计数、耗时、豁免
dist/test-reports/<profile>.json             跨选中变体的聚合结果
```

报告记录 `platform`、`requested_platforms`、`wsl`、`gpu_block` 状态和显式
`waivers`（例如 `--skip-gpu` 及被跳过的 block 名）。Linux 与 Windows 证据相互独立；
Linux-only 报告永远不能满足 Windows 门禁要求。`dist/e2e-pass.json` 和上传证据必须
标识覆盖的平台，并在完整发布时同时包含两个平台必需的 `gate` 证据和
`install_smoke` 证据。

### 可恢复步骤、preflight 与超时

每个 profile 变体都有显式有序阶段。每个阶段声明硬超时 `timeout_s`、审查预算
`expected_s`，以及证明其执行过的 `outputs`（证据、安装包、二进制）。runner 把成功
阶段记录到 `dist/test-state/<base_label>-<platform>.json`，按 profile/平台隔离，指纹
包含 commit、完整工作树状态、profile/平台变体、解析后的命令、相关 `FLASHCLI_*`
环境、超时、选择元数据和声明产物。

- 同一工作树重跑时，只有指纹匹配且产物仍存在才跳过成功阶段；失败、被中断或缺少产物
  的阶段绝不复用。
- 后段失败（例如 Windows 安装包）会从失败阶段继续，不再重跑本工作树上已通过的门禁和
  更早的包。`release` 组合独立的 `gate` 与 `install_smoke` 子状态，因此已通过的
  `gate` 不会在安装步骤失败后被重复执行。任何代码改动都会改变工作树指纹，因此已记录
  阶段会保守地重跑。
- `--fresh` 清空所选变体状态并强制全部重跑（更换全局工具链/缓存，或阶段行为变化后
  使用）；`--list-steps` 打印计划、超时和预期预算。
- 复用不会绕过证据校验：打包脚本会重新哈希/检查产物，`release_go.sh --upload` 仍会
  核对证据、文件、平台覆盖和 `install_smoke`。
- 长跑前执行 `release --check-env`（直接 `release` 也会先 preflight）。它会探测
  Go >= 1.24、Python/PyPI 索引可达性、FlashHub、GPU、cargo/dpkg/Inno Setup、
  root/admin 和 dev 二进制（若本次运行会自行构建则不要求预先存在），并记录每个探测
  的耗时。Windows 会在真正的 WSL 运行前先在 WSL 内 preflight Linux 变体。探测过慢
  会打印需要修复的镜像/配置提示；依赖 GPU 的变体缺 GPU 会 fail-closed 并提示
  `--skip-gpu`。
- 每个步骤每 `FLASHCLI_TEST_HEARTBEAT_S` 秒（默认 20）打印心跳，超时后杀掉整个进程
  树并以 124 失败。超过 `expected_s` 打印 `WARN`；报告和 `--timings` 会列出最慢的
  步骤、pytest 测试和 Go 测试，慢子步骤可直接定位。

### 不允许向 gate 注入输入

gate 必须从干净 checkout 按仓库内命令和 profile 原样运行。只有 `origin/dev` 上的准确
commit 和未修改的调用方式才产生有效结果。

- **禁止**注入环境变量、替换 git remote、挑选/排除测试、预置 gate 输出/结果状态、
  宿主专属覆盖来让失败步骤通过。`PIP_INDEX_URL`、`GIT_CONFIG_*`、`PYTEST_ADDOPTS`、
  `FLASHCLI_TEST_STALL_S`，以及替换 `origin` URL 都不属于 gate 调用。预置的**不可变
  资源缓存**（权重、工具链、rootfs/黄金 VM 镜像）属于合法的宿主前提，不是注入结果：
  它们必须经过校验，并通过一次性副本/链接使用；gate 仍必须执行每个选中测试并重新
  校验每个产物。
- 超时、stall 检测和进度输出必须是 `pyproject.toml`、`tests/profiles.json` 或 runner
  中的提交配置，不能用 shell 包装器注入。
- 宿主前提（网络可达、DNS/IPv4、包索引、GPU、工具链、root/admin）在 gate 之外配置，
  并由 `release --check-env` / preflight 检查。前提损坏时 gate 失败并报告，不能用
  覆盖绕过。`--skip-gpu` 是唯一显式能力豁免，并且会被记录。
- 步骤挂起时，只允许依赖已提交的单用例超时和 step 超时。修复测试或宿主后，用完全
  相同的命令重跑。

### 测试宿主隔离

发布验证是破坏性操作，不能重新配置用户实际在用的机器：

- **提升权限只在流程入口获取一次，并持续到流程结束。** `install_smoke`/`release`
  在 preflight 检查 `admin`/`root`；提升包装脚本（例如
  `scripts/test_install_smoke.ps1`）只在入口自提升一次，子步骤继承该提升令牌，不能
  再次弹窗提权。`tests/release/windows_package.ps1 -InstallSmoke` 等子脚本在普通
  权限下被直接调用时必须快速失败，不能自行提权。流程退出后提升进程结束，不留下特权
  后台服务。

- **复用已准备环境并缓存昂贵初始化。** 模型权重、准备好的 bundle/模型缓存、torch/
  CUDA/Python wheel、uv/pip 与 Go/Rust 缓存、干净 rootfs 包、已准备 WSL 发行版模板、
  黄金 VHDX/VM 镜像和安装器工具链应准备一次并复用；不要每个测试、每个流程、每次重跑
  都重新下载/构建。放在 `dist/`（例如 `dist/cache/...`）或 `D:\WSL`
  （`FLASHCLI_TEST_WSL_ROOT`）等配置的缓存根中，按 revision/ABI/工具链/校验和寻址，
  只在输入变化时失效。一次性环境通过符号链接/junction、bind、硬链接/reflink、overlay
  或黄金镜像克隆从缓存初始化，只重置廉价的本次运行层。缓存条目是不可变输入：会修改
  权重或缓存的测试（缺权重重拉、resync、unload、应用安装/修复）必须操作一次性环境内
  的副本。清理必须对链接安全，删除本次运行状态/overlay，不能删除规范缓存或可复用
  基础环境。缓存命中不能替代从当前工作树构建真实发布产物或执行每个选中测试；
  `--fresh` 清空步骤/一次性状态，除非明确请求缓存刷新，否则不删除昂贵资源缓存。

- Windows 上完整 `release` 的 Linux 部分以及显式 `--with-wsl` 使用
  `FLASHCLI_WSL_DISTRO` 指定的发行版。未设置时，runner 会创建并复用专用
  `flashserver_test_ubuntu24`，磁盘（以及缓存/导出镜像）放在 `D:\WSL`（可用
  `FLASHCLI_TEST_WSL_ROOT` 覆盖）。默认源是已准备好的 `Ubuntu-24.04` 模板
  （`FLASHCLI_TEST_WSL_SOURCE=auto` 会克隆一次；导入后删除导出镜像，除非
  `FLASHCLI_TEST_WSL_KEEP_IMAGE=1`）。这样保留已安装的 Go/Rust/Python 工具链；导入
  后会删除克隆中的 `/home` 和常见 root 密钥/缓存。需要干净镜像时使用
  `FLASHCLI_TEST_WSL_SOURCE=rootfs`（Ubuntu 24.04 cloud rootfs，工具链需自行安装），
  或用 `FLASHCLI_TEST_WSL_TEMPLATE` 指定模板。`FLASHCLI_TEST_WSL_CREATE=0` 关闭自动
  创建，`FLASHCLI_TEST_WSL_ROOTFS` 指向本地 rootfs tar，`FLASHCLI_TEST_WSL_DIR`
  覆盖磁盘目录，`FLASHCLI_TEST_WSL_IMPORT_TIMEOUT_S` / `..._EXPORT_TIMEOUT_S` 限制
  导入/导出时间。`FLASHCLI_TEST_WSL_RESET=1` 会注销并重建测试发行版（例如更新模板
  后）。runner **拒绝**使用宿主 flashcli-desktop 所属的 `flashserver_ubuntu`；请指定
  一次性发行版，或显式设置 `FLASHCLI_ALLOW_HOST_WSL=1` 接受影响。原生包步骤会在该
  发行版内系统级安装 `.deb` 并启停 `flashserver`，不要指向日常使用的发行版。每次运行
  的临时文件（临时仓库、rootfs 下载的 `.part`、导入镜像、日志）必须清理；可复用的
  测试发行版/缓存只作为明确命名的测试缓存保留；如果发行版状态不确定，发布证据运行
  必须使用 `FLASHCLI_TEST_WSL_RESET=1`（或重新导入）保证干净。
- **Linux 安装包构建和安装 smoke 必须使用一次性 Ubuntu 22.04 环境。** 在专用一次性
  22.04 测试发行版或干净 22.04 VM/快照中构建和 smoke（例如通过
  `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO` 指定 runner 自有的测试发行版，并从干净 22.04
  rootfs 或准备好的模板创建），校验 `VERSION_ID=22.04`；绝不能使用用户日常使用的
  `Ubuntu-22.04` 发行版、宿主运行时发行版，也不能用 24.04 测试发行版构建 22.04 安装包。
  runner 必须在运行后清理/注销一次性 smoke 环境以及安装的包/服务/状态（或恢复 VM
  快照）。在 Linux 主机上直接运行安装 smoke 只允许在专用一次性测试主机/快照中进行
  （用 `FLASHCLI_DISPOSABLE_HOST=1` 显式标记）；任何 `FLASHCLI_ALLOW_HOST_WSL=1`
  覆盖都必须显式、作为非干净证据 waiver 审计，且不能作为 release 证据。
- Windows `-InstallSmoke` 运行真实安装器，发布证据必须使用一次性 Windows 主机/VM；
  仓库中的干净 Hyper-V 验收环境 `tests/release/windows-vm/` 是推荐路径。在开发主机上
  测试脚本设置 `FLASHCLI_SETUP_DISTRO=flashserver_test_win_ubuntu24`（可用
  `FLASHCLI_TEST_WSL_INSTALLER_DISTRO` 覆盖），让 setup 在 `D:\WSL` 下导入/使用独立的
  一次性发行版，而不是宿主运行时；它还拒绝已安装 `flashcli-desktop`/`flashcli-server`
  或 8790 端口被占用的主机。`FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1` 是显式覆盖。安装器
  仍会写 `%LOCALAPPDATA%\flashcli-desktop` 状态、创建/删除登录任务并注销测试发行版；
  清理必须在成功/失败/超时后删除本次安装目录、日志、临时状态和测试发行版，并确认没有
  遗留登录任务、服务、监听端口或 WSL 发行版。留下宿主可见状态的清理失败会使流程
  失败，且不能作为有效证据。
- 普通 Windows profile 默认运行原生 Windows 变体；只有显式 `--with-wsl` 或
  `release` 的 Linux 部分才创建 WSL。`desktop`（Windows UI Automation）、`gate`、
  `install_smoke`、`release`、`bench` 支持原生 Windows 变体；`--list`/`--list-steps`
  不创建发行版。
- `desktop` profile 通过 UI Automation 驱动一个真实 daemon，并在 preload/unload/app
  流程中修改该 daemon 的缓存/应用状态，还可能删除/修复权重文件。默认由
  `tests/e2e/desktop/run_desktop_acceptance.py` 自动准备一次性 `windows-wsl` daemon
  （一次性测试 WSL 发行版内只读基础 home 上的每次 overlay home、当前 Linux 二进制、新端口、
  仅 WSL 无法直连 FlashHub 时的宿主回环代理、所有退出路径清理并终止发行版；开始前清理残留
  状态），无需手工启动 daemon。显式 `FLASHCLI_DESKTOP_API_URL` 模式必须指向带一次性缓存
  副本的一次性 daemon（缓存可从准备好的缓存注入），绝不能指向宿主安装或宿主运行时发行版；
  preflight 必须校验目标是一次性的，脚本必须显式传入 daemon 发行版/home，不得硬编码
  `flashserver_ubuntu`。客户端状态使用临时 `LOCALAPPDATA` 并在失败/超时也删除；一次性
  daemon 的临时 home/日志同样清理。调试保留开关不能用于 release 证据。
- **清理与收尾：** 每个发布流程在成功、失败、超时和取消时都必须清理：停止 daemon/
  服务/进程树，关闭监听端口，删除临时/安装/日志/socket 目录，恢复环境/全局设置，
  注销本次创建的 WSL 发行版/VM checkpoint，删除安装的包/用户/ACL/任务/注册表项，
  并在不跟随链接进入缓存的前提下删除符号链接/junction。只允许留下声明的 `dist/`
  证据/输出和明确命名的可复用缓存。清理必须幂等、有超时上限且对链接安全；留下宿主
  可见状态的清理失败必须报告并使证据运行失败。
- `--check-env` 在开始耗时探测前执行同样的发行版选择/创建和拒绝检查。

`gate` 和 `install_smoke` 可以独立运行；只运行打包/安装不会包含正确性门禁，除非同时
运行 `gate` 或 `release`。如果门禁已在同一工作树通过，打包步骤会复用自身记录，因此
某个包失败后重试不会重建其他包。

该 GPU block 会加载公共 bundle，宿主需提供它们要求的 glibc/libstdc++ 版本（例如
Ubuntu 24.04 或 NVIDIA PyTorch 容器）。构建 Ubuntu 22.04 安装包不受影响，但在 22.04
上运行 GPU 矩阵可能因 `GLIBCXX`/`GLIBC` 版本不足而失败。宿主缺 GPU 或兼容 ABI 时，
`gate` 会 fail-closed，直到使用支持的主机或显式传入 `--skip-gpu` 豁免。

**为什么 host 安装包仍以 22.04 为基线？** glibc 兼容性是单向的：在 22.04
（glibc 2.35）上构建的二进制可在 22.04、24.04 及更新版本运行；在 24.04 上构建则要求
glibc 2.39，无法在 22.04 启动。模型 runtime bundle 是独立产物，有自己的 ABI 门禁（很多
需要 24.04 的 libstdc++/glibc），但这不会强迫 host CLI/daemon/desktop 包也使用新基线。
在 22.04 上构建 host 包不会降低 24.04 用户的支持，反而最大化兼容范围。若要把安装包
基线改为 24.04，这是支持策略变更：必须同步修改 `build_linux_package.sh` 的依赖
（跨架构 UI 的 `libc6 >= 2.35`）、包检查、发布机、`test_install_smoke.ps1`、本规范
和 release notes；只改文档不够。

`scripts/release_go.sh --upload` 只有在证据与当前 HEAD 完全匹配、覆盖所有必需平台、
`strict=true`、`skipped=0` 且平台安装 smoke 记录匹配时才允许发布。Linux-only/局部
运行或显式 `--skip-gpu` 豁免会被如实记录，不能当作完整 GPU/全平台证据。
`FLASHCLI_SKIP_E2E_GATE=1` 仅用于流水线测试，真实发布绝不使用。

## 4. 发布顺序

1. **在 release 分支升版本**（§2），通过 PR 合入 `dev`。门禁启动前版本号变更必须
   已在 `origin/dev` 上。
2. **在 `dev` 检查实时 FlashHub index 契约**（只读 index JSON，几 KiB）：

   ```bash
   python scripts/test.py flashhub
   ```

3. **在 `dev` tip 跑 gate/install smoke**（§3）。证据必须对应该准确 commit；运行器
   会拒绝不在 `origin/dev` 上的提交。门禁未绿不得移动 `main`、打 tag 或发布。Windows
   上直接 `release`（或 `release --platform all`）会跑原生 Windows `gate` +
   `install_smoke` 以及 WSL 中的 Linux 变体。Linux 构建主机上 `release` 会
   fail-closed；仅做 Linux 检查时使用显式局部命令
   `python scripts/test.py release --platform linux`，并在发布前从同一 commit 的
   Windows 主机收集 Windows 证据。修复后段失败后重跑同一命令；未改动工作树上已成功
   的步骤会被跳过（需要干净重跑时用 `--fresh`）。
4. **将 `main` fast-forward 到已验证的 `dev` 提交**
   （`git switch main && git merge --ff-only dev`）。需要维护者明确批准；
   不要 squash，不要生成 merge commit，未批准不得推送 `main`。
5. **在 `main` 构建并验证各平台安装包。**

   Windows 上直接 `python scripts/test.py release` 会运行两个平台的 `gate` +
   `install_smoke`；若门禁已在同一 commit 通过，`python scripts/test.py install_smoke`
   只构建/验证包。`--platform windows` / `--platform linux` 显式只跑某一个平台的
   profile 半部。`release --list-steps` 显示准确顺序和预算。

   Linux 安装包必须在 Ubuntu 22.04 基线上构建。在 Linux 22.04 主机上运行显式 Linux
   profile：

   ```bash
   python scripts/test.py install_smoke
   ```

   Windows 上可在专用一次性 22.04 WSL 发行版（设置
   `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO=<22.04-test-distro>`）运行 Linux 变体，或在
   一次性 Linux 22.04 主机/VM 构建；不得使用日常使用的发行版。安装 smoke 后必须清理
   一次性环境（或注销它），并确认没有遗留安装包/服务。amd64 包步骤（root）会真实安装
   桌面 `.deb`，检查 `flashserver`/`flashserver-agent` 的 `systemctl is-active`、运行时
   `/health`、Agent `/health`，以及 `0640 root:flashcli` 的 control file，并记录
   `install_smoke=true`；这是发布的强制步骤。arm64 交叉包无法在 amd64 主机安装，只
   记录包检查。安装步骤会写入 `dist/linux-package.json` 和
   `dist/linux-package-arm64.json`。

   Windows 打包在 Windows 主机运行：

   ```powershell
   python scripts/test.py install_smoke
   ```

   该步骤运行 Windows 原生 setup Go 测试，构建真实桌面客户端、两种 Inno Setup 安装器
   （默认 native 与 WSL）和宿主内嵌 zip，并校验文件名、PE/版本元数据与内嵌输入校验和。
   它需要 Go 工具链、`dist/go`、`cargo`、Inno Setup 6.6 或更新版本，以及 Git for
   Windows Bash（或 `FLASHCLI_BASH`）。普通管理员 shell 不足以产生强制 `-InstallSmoke`
   的 clean-VM 证据；必须在带 Hyper-V 访问的管理员 shell 中设置
   `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD` 后运行 `install_smoke`/`release`。
   宿主负责构建与校验双安装包，随后 `run-installer-smoke.ps1` 恢复一次性 Hyper-V
   checkpoint（native 使用 `clean-no-wsl-v3`，WSL 使用 `wsl-ready-logon`），把安装包
    复制进 guest，运行 `scenarios/11-installer-smoke.ps1`（真实安装、进度断言、运行时/
    Agent/payload 校验、卸载与清理），并在 WSL 场景中继续验证 WSL 覆盖安装 WSL、
    WSL→native 切换、native→WSL 切换；每阶段检查 flavor、Agent-ready 健康状态与 payload
    哈希，最后再次恢复 checkpoint。生成的
   `dist/windows-package.json` 与 `dist/windows-wsl-package.json` 均记录
   `host_install_override: false` 和 `clean_vm` 信息；干净证据不得设置
   `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE`。`gate` 仍按常规在原生 Windows 主机和 WSL 上
   运行；只有 `install_smoke` 需要 clean VM。`tests/release/windows-vm/README.zh-CN.md`
   中的 Hyper-V 可复现环境还用于运行安装器场景矩阵。产物与两份
   `windows*-package.json` 证据才是上传对象；`release_go.sh` 会拒绝缺失、不匹配或
   未做 clean-VM 安装验证的证据。

   两个主机各自构建完成后，合并为一个版本目录（CLI 二进制 + 桌面/embed 包 + 证据）：

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  （含 release.json 与 sha256sums.txt）
   ```

   若手工重建某个产物，必须重跑对应 profile 变体，确保证据与新哈希一致
   （`FLASHCLI_WINDOWS_EVIDENCE` / `FLASHCLI_LINUX_EVIDENCE` 可覆盖证据路径）。
6. **把 release notes 写到未跟踪文件**（例如 `dist/release-notes.md`，§5），以上一个
   已发布版本为基准。不要提交；下一步的 `--notes-file` 会用同一份文本作为 tag 正文、
   GitHub 和 Gitee 正文。
7. **从 `main` 发布：**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file dist/release-notes.md
   ```

   脚本会校验全平台 gate/install 证据、`main == origin/main` 且干净，用 `--notes-file`
   在 HEAD 创建/推送 tag，收集并上传发布资产集；GitHub 或 Gitee 任一失败即整体失败。
8. **在干净隔离环境中验证已发布资产：**

   ```bash
   bash scripts/verify_release.sh --version X
   # 验证 Gitee / 国内镜像时加 --mirror
   ```

9. **检查**发布的安装包/包名称与 SHA256，以及两个平台上的
   `flashcli-linux-{amd64,arm64}`、`flashcli-windows-amd64.exe`、Linux 桌面 `.deb`/embed 包、
   Windows 原生与 WSL 安装包以及 Windows embed zip 是否齐全。

## 5. Release notes 规范

简洁，只写 **Features** 和 **Fixes**。GitHub 与 Gitee 使用同一份文本。内容以**上一个
已发布版本**为基准，而不是 commit 列表。

```markdown
# flashcli <version>

<一行概述；加粗重点>

## Features
- **<area>**: <用户可见的变化>

## Fixes
<!-- 可选：只写 vPREV 中确实坏掉的行为；没有则整节省略 -->
- **<area>**: <原来坏在哪里 → 现在如何>

**Full Changelog**: <compare 或 commits 链接>
```

规则：

- 短条目；不要粘贴原始 commit；不要额外章节。
- **只用英文**；不要写中文摘要行。
- 不要重复资产列表或 SHA256。
- release notes 放在**未跟踪文件**（例如 `dist/release-notes.md`），通过
  `release_go.sh --notes-file` 传入；不要在仓库里新增或修改 `release-notes/` 文件。
- 每个段落/条目保持一行，不要硬换行，避免 GitHub/Gitee 页面右侧出现大段空白。
- **Feature** 是 `vPREV` 没有的能力；**Fix** 是 `vPREV` 中坏掉、现在修好的行为。
- 去掉内部改动、无可见影响的 refactor、纯测试/文档工作。
- 每条都要能用 diff 或实际运行证明。
- release notes 和 release 报告使用 UTF-8 Markdown，禁止乱码、除换行/制表符外的
  C0 控制字符以及 `U+FFFD` 替换字符。通过 shell 或 API 写入时，先把内容写入 UTF-8
  文件并序列化（例如 JSON）；不要把 Markdown 放进 PowerShell 双引号 here-string，
  反引号转义会丢失字符并注入控制字符。
- notes 和报告必须相关且可理解：不要写无关琐事、未解释的内部简写、含糊填充内容或
  未跟踪的本地构建产物路径/哈希。本地构建或检查只写“已在本地构建/验证”，除非产物
  是正式发布资产。
- 结尾放 `.../compare/vPREV...vNEW`。

## 6. 资产与命名

| 资产 | 用途 |
|---|---|
| `flashcli-linux-<arch>` | CLI：pull/run/serve/models/cache/… |
| `flashcli-windows-amd64.exe` | Windows CLI：pull/run/serve/models/cache/upgrade |
| `flashcli-desktop-linux-<arch>.deb` | Linux 桌面 + 共享运行时包 |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows 桌面安装包（原生运行时，默认） |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows 桌面安装包（Windows + WSL 运行时） |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux 宿主内嵌包 |
| `flashserver-embed-windows-amd64.zip` | Windows 宿主内嵌包 |
| `sha256sums.txt` | 每个发布资产的 SHA256 |

- 安装包内置 `flashserver`、`flashserver-setup`、`flashserver-agent` 和 `flashcli` CLI；
  它们**不再**作为独立资产发布。
- Linux arm64 发布桌面 `.deb` 和 embed 包；UI 通过 aarch64 Rust 目标从 amd64 基线交叉构建。
- `scripts/build_go.sh` 构建完整 Go 二进制供打包使用，外加独立 Windows CLI；它不是
  测试构建。只有 CLI 二进制（`flashcli-linux-<arch>` 和 `flashcli-windows-amd64.exe`）
  单独发布。
- 发布资产名**稳定且不带版本号**，版本由 tag 表示。不要给 Go 资产加
  `-v<version>`。
- Linux 资产可复现（`-buildvcs=false`）。Inno Setup 安装包**不是**字节可复现的：
  只构建一次、上传后不要重建。
- 分享稳定链接：

  ```text
  https://github.com/aodianyun/flashcli/releases/latest/download/<name>
  https://gitee.com/aodiansoft/flashcli/releases/download/latest/<name>
  ```

## 7. 失败与中止规则

| 情况 | 处理 |
|---|---|
| 门禁未绿 | 停止。修复后重跑；不得打 tag 或发布。 |
| HEAD 不在 `origin/dev` 上 | 先通过 PR 合入；不得绕过 `dev` 保护去发布未合并的提交。 |
| Linux 上 `release` 报需要全平台 | 用 `python scripts/test.py release --platform linux` 做显式局部 Linux 运行，或在带 WSL 的 Windows 主机跑完整全平台发布；不得伪造 Windows 证据。 |
| 缺少 GPU 能力 | 使用具备兼容 native ABI 的 GPU 主机，或传 `--skip-gpu` 作为针对声明 `gpu_block` 的显式记录豁免；豁免不算通过 GPU 矩阵。 |
| 提示 `profile has no <os> variant` | 在对应 OS 运行；或在 Windows 上传 `--with-wsl` 显式运行 Linux 变体；这不算原生 Windows 证据。 |
| `dist/e2e-pass.json` 缺失/过期或缺少平台 | 在当前 HEAD 为缺失平台重跑所需门禁。 |
| `main` 不干净或与 `origin/main` 不一致 | 先解决；HEAD 变化后必须重跑门禁。 |
| GitHub 或 Gitee 上传失败 | 脚本会失败；修复凭据后重跑。不要手工修改已发布资产。 |
| Windows 安装包或 Linux 包已上传 | 不要重建；只能在上传前重建。 |
| 发布了坏版本 | 用新版本/新 tag 向前修复；绝不重写或删除已发布历史。 |
| 清理后仍遗留宿主状态、服务、任务或测试发行版 | 修复清理并移除过期环境，在干净一次性环境中用 `--fresh` 重跑；之前的结果不能作为有效证据。 |

## 8. 发布后检查清单

- [ ] 发布 commit 的全平台 `gate` 已在 Linux 与 Windows 通过，`strict=true` 且
      `skipped=0`；任何 `--skip-gpu` 豁免都是显式的并已记录，没有当作 GPU 证据。
- [ ] tag `v<version>` 存在于发布 commit 并已推送。
- [ ] GitHub 和 Gitee 都有完整 CLI（`flashcli-linux-{amd64,arm64}` 和
      `flashcli-windows-amd64.exe`）、Linux 桌面 `.deb`/embed 包、Windows 原生与 WSL
      安装包和 Windows embed zip。
- [ ] Linux 包由发布 commit 上的 `install_smoke` Linux 变体在 Ubuntu 22.04 构建；
      `dist/linux-package.json` 和 `dist/linux-package-arm64.json` 的 SHA256 与之一致，
      并按需记录 `install_smoke`。
- [ ] Windows 安装包（native 与 WSL）由发布 commit 上的 `install_smoke` Windows
      变体生成；`dist/windows-package.json` 与 `dist/windows-wsl-package.json` 的
      SHA256 与之一致，并记录 `install_smoke` 与 clean-VM checkpoint。
- [ ] 发布验证在一次性/隔离环境中运行，大体积固定资源只从经过校验的缓存复用，且没有
      遗留安装包/服务、登录任务、监听端口、WSL 测试发行版/VM 或临时状态；只留下声明的
      `dist/` 证据/输出和可复用缓存。
- [ ] `verify_release.sh --version X` 通过（Gitee 加 `--mirror`）。
- [ ] 两个平台的 release notes 符合 §5，包括 UTF-8 与内容相关性规则。
- [ ] 稳定下载链接可访问。
- [ ] 下一个开发周期从更新后的 `dev` 开始。
