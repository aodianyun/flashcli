# 发布验证规范

<p align="right"><a href="release_verification_standard.md">English</a> · <strong>简体中文</strong></p>

本文是**host 发布**验证与发布的权威流程。合并前的开发检查见
[development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)。
本规范只在维护者决定执行一次发布时启用。普通 PR 不要求运行 `release`、
`install_smoke` 或准备发布报告；两次发布之间可以有多个普通 PR 陆续合入 `dev`。
决定发布后再开始本流程，选定并冻结最终 `origin/dev` 候选，再针对该候选完成发布
审查和证据收集。只有版本 bump 或发布修复尚未合入时，才需要增加相应的普通 PR。

## 1. 范围与前置条件

- 发布只从 **`main`** 出，绝不以 `dev` 发布中间版本。
- `main` 必须干净且等于 `origin/main`；发布脚本会强制检查。
- GitHub 是完整的增量归档：绝不改写或删除已发布 tag、Release 记录和附件。Gitee 是备份/国内镜像：上传前保留当前 FlashCLI host Release 及最新两个完整历史 host 版本；配额允许时可保留更多完整版本，不允许时先删除不完整的旧版本，再从受保护窗口之外最旧的完整版本开始删除整个 Gitee Release 与 tag，直到能容纳当前版本。`tools-*` 等非 host 镜像计入配额但绝不删除。若受保护版本、当前资产和工具镜像仍无法容纳，在删除任何受保护版本或上传前失败。
- 发布门禁必须针对**即将发布的同一个 Git 代码树** 通过，最终 commit 还必须通过已审查分支来源检查并携带相同 Git tree。
- `dev` **只接受 PR**：绝不直接推送 `dev`。被发布的 `dev` 提交必须来自已 review 的
  PR（rebase-and-merge）。版本号变更、release notes 和所谓“本地”维护同样必须走
  PR；不在 `origin/dev` 上的提交不能作为发布 tip，直接推送不会因为发布而变成已
  review。
- 组合 `release` profile 启动前会 fetch `origin/dev`，只有 HEAD 可从 `origin/dev`
  到达才会继续（见 §3）。独立的 `gate` 和 `install_smoke` 不受此限制，可以为发布
  审查分支产生按 Git tree 绑定的证据（§4）。
- 每次 host 发布在决定发布后选择**一个最终 `origin/dev` 候选**。自 `vPREV` 以来
  可以已有任意多个普通 PR 合入，它们使用开发验证规范，通常不需要运行 release。
  若还需要版本 bump 或发布阻断修复，先通过普通 PR review 合入，再重新选定最终
  tip。从选定候选到发布完成（或明确放弃）期间冻结 `dev`。完整流程是 §4 的步骤
  1–16；证据按 Git tree 绑定，发布报告不跟踪、绝不提交。
- release notes **不提交**：它是发布元数据文件，通过 `release_go.sh --notes-file`
  传入，并原样用于 annotated tag、GitHub 和 Gitee。

## 2. 版本号

- 决定发布且需要版本 bump 时，在准备该发布的普通 PR 中修改 `pyproject.toml` 的 `[project].version`（唯一来源）、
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

组合 `release` profile 运行前，runner 会 fetch `origin/dev`，并要求 HEAD 可从
`origin/dev` 到达；未合并的本地 tip 必须先走 PR 才能运行 `release`。
`--list` 和 `--list-steps` 不执行任何步骤，因此跳过该检查。独立的 `gate` 和
`install_smoke` 没有这个限制：作者可在风险需要时于普通未合入 PR 分支运行，产生的
证据指向该 commit；普通 PR 不要求运行。能否用于发布由 §4 的 tree 绑定规则决定，
而不是由哪个 profile 产生。

### 默认平台行为

| 宿主 | 直接运行 `release` | 说明 |
|---|---|---|
| Windows amd64（有 WSL） | 全平台：先在一次性 WSL 发行版运行 Linux `gate` + `install_smoke`，再运行原生 Windows `gate` + `install_smoke` | 标准完整发布宿主；Linux producer 先完成，Windows 打包消费已经验证的 Linux 快照。需要 Hyper-V、Git for Windows Bash，以及管理员步骤运行时由人批准一次 broker 提权 |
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
| `gate.platforms.linux` | 共享 unit/contract/integration、`e2e/gateway/**`、`e2e/bundle/**`、`e2e/flashhub/**`、`release/**`、`e2e/cli_commands/**` 独立 CLI 命令面 smoke、带 `live` 的 Go `./...`、gofmt、dev 二进制、桌面 `cargo test`、scheduler 覆盖率，以及必需的 GPU block（`scheduler` 模块、`e2e/scheduler/**`、真实 GPU 矩阵） | `dist/test-reports/gate-linux.json`（及 `.xml`）、聚合 `dist/test-reports/gate.json`、gate 证据 |
| `gate.platforms.windows` | 所有可在 Windows 原生运行的共享测试（unit、可移植 contract/parity manifest、CLI integration + 离线 sync、独立 CLI 命令面）、共享 Go 包矩阵（含平台感知的 `internal/server` gateway/scheduler/API 测试）、`e2e/windows/**` 原生 Python infer run/serve、upgrade E2E 与 fail-closed native lane、Windows 桌面 `cargo test`，以及必需的 Windows GPU block（`e2e/windows_gpu/**` 真实 doctor GPU/env-key 验收）；尚未原生支持的模块 fail-closed 或明确归类为 Linux-only | `dist/test-reports/gate-windows.json`（及 `.xml`）、聚合 `dist/test-reports/gate.json`、gate 证据 |
| `install_smoke.platforms.linux` | `scripts/build_go_assets.sh --platform linux`、Linux 桌面 `.deb` + 宿主内嵌包、包检查、强制真实安装/启动 smoke、独立 CLI 安装/升级/卸载矩阵（`e2e/cli_install`，本地假 mirror release），以及干净环境 `install.sh --mirror` smoke；amd64 主机上的 arm64 交叉包只做检查 | `dist/linux-package.json`、`dist/linux-package-arm64.json`、`dist/test-reports/cli-install-matrix-linux.xml`、`dist/cli-install-smoke-linux.json`、安装包产物 |
| `install_smoke.platforms.windows` | Windows 原生 setup Go 测试、独立 CLI 安装/升级/卸载矩阵（`e2e/cli_install`，本地假 mirror release）、真实桌面 release 构建、双 Inno 安装包（原生默认 + WSL）、宿主内嵌 zip、元数据/校验和检查，覆盖干净 native 安装、干净 WSL 安装、WSL 覆盖安装 WSL、WSL→native 切换、native→WSL 切换的强制 clean-VM smoke，以及干净 VM 的独立 CLI 安装（`install.ps1 -Mirror`）smoke | `dist/windows-package.json`、`dist/windows-wsl-package.json`、`dist/test-reports/cli-install-matrix-windows.xml`、`dist/cli-install-smoke-windows.json`、`dist/windows/flashcli-desktop-setup-windows-amd64.exe`、`dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe`、`dist/windows-embed/flashserver-embed-windows-amd64.zip` |

Linux `gate` 覆盖包含仅发布使用的构建/安装检查（`tests/release`）：构建完整 Go
二进制集，校验 release 目录只包含 CLI 二进制和平台包资产并与 `sha256sums.txt` 一致，
通过本地 HTTP 服务安装这些资产，并验证错误校验和/缺失清单条目会被拒绝。正式 `gate`、
`install_smoke` 和 `release` 会先用 `git archive` 把已提交 Git tree 物化到唯一的运行
会话，ignored 和 untracked 文件绝不进入构建。每次构建、打包、smoke 和 staging 都读取
该会话产物。会话成功后冻结到不可变产物库，键为真实 Git tree OID 和精确的工具链/环境
digest（Go、Rust、Python、Inno Setup、WSL/dpkg 以及 VM lock 身份）。

完整 release 先运行隔离的 WSL Linux producer。Linux `install_smoke` 构建并打包 Linux
Go 二进制与 wheel；Windows release producer 带
`FLASHCLI_RELEASE_PLATFORM_COMPONENT=windows` 运行，只构建 Windows 目标并保留已测的
Linux 二进制供 WSL 安装包使用。任何 producer 都不会写入另一个 producer 的工作树或
不可变产物库。发布时从同一 tree/环境的最新完整快照物化私有副本；缺失、过期或哈希
不一致都直接失败，不能通过重建“修好”。成功会话立即删除工作树；失败/取消只保留有
期限的压缩日志，异常退出遗留会话在下次启动时清理。artifact GC 保留当前 tree 和最新
三个已发布 host tag 的 tree，紧凑 manifest 长期留在 catalog。完整非 partial 的
`build_release.sh --collect-only` 与上传校验都通过 `release_go.sh --verify-artifacts`
消费该快照。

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
包含真实 Git tree OID（dirty 状态使用内容摘要）、profile/平台变体、解析后的命令、相关 `FLASHCLI_*`
环境、超时、选择元数据和声明产物。

- 同一工作树重跑时，只有指纹匹配、产物存在且每个声明输出的内容哈希仍与成功时记录
  一致才跳过；失败、中断、无输出、缺失或被其他阶段改写的输出绝不复用。
- 后段失败（例如 Windows 安装包）会从失败阶段继续，不再重跑本工作树上已通过的门禁和
  更早的包。`release` 组合独立的 `gate` 与 `install_smoke` 子状态，因此已通过的
  `gate` 不会在安装步骤失败后被重复执行。任何代码改动都会改变工作树指纹，因此已记录
  阶段会保守地重跑。
- 默认不要使用 `--fresh`：fingerprint 已会在 Git tree、命令、环境或缺失产物
  变化时自动失效。只有更换全局工具链/缓存、阶段行为变化、已知保存状态损坏，或明确
  要求干净的完整复验时才传 `--fresh`。它会清空所选变体状态并强制全部重跑；
  `release --fresh` 会清空所有已选平台状态并强制每个步骤重跑。`--list-steps` 打印
  计划、超时和预期预算。
- 复用不会绕过证据校验：打包脚本会重新哈希/检查产物，`release_go.sh --upload` 仍会
  核对证据、文件、平台覆盖和 `install_smoke`。
- 长跑前执行 `release --check-env`（直接 `release` 也会先 preflight）。它会探测
  Go >= 1.24、Python/PyPI 索引可达性、FlashHub、GPU、cargo/dpkg/Inno Setup、
  root/admin 和 dev 二进制（若本次运行会自行构建则不要求预先存在），并记录每个探测
  的耗时。Windows 会在真正的 WSL 运行前先在 WSL 内 preflight Linux 变体。探测过慢
  会打印需要修复的镜像/配置提示；依赖 GPU 的变体缺 GPU 会 fail-closed 并提示
  `--skip-gpu`。
- Preflight 会实际运行工具 `--version`（不把 WindowsApps store alias 当作工具），
  并带 bounded timeout 探测测试实际使用的 live 网络 endpoint
  （`flashhub-api.aodianyun.com`、`hf-mirror.com` 跟随重定向、ModelScope、
  GitHub、Gitee）；外部 endpoint 不可达在 preflight 报宿主
  前提错误，而不是拖到 gate 后段才失败。
- 每个步骤每 `FLASHCLI_TEST_HEARTBEAT_S` 秒（默认 20）打印心跳，超时后杀掉整个进程
  树并以 124 失败。超过 `expected_s` 打印 `WARN`；报告和 `--timings` 会列出最慢的
  步骤、pytest 测试和 Go 测试，慢子步骤可直接定位。

### 不允许向 gate 注入输入

gate 必须从干净 checkout 按仓库内命令和 profile 原样运行。用于发布的结果只对确切的
发布 commit（且该 commit 必须在 `origin/dev` 上）和未修改的调用方式有效。在审查分支
上通过独立 profile 检查产生的证据绑定该分支 commit 的 Git tree；最终发布 commit
携带相同 tree 且校验通过时即可用于发布（§4）。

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

- **只有显式声明的 Windows 管理员步骤使用可复用 broker。** 普通权限父进程完成物化、
  构建、测试、打包、staging 和上传。只有带 `requires: [admin]` 的 clean-VM
  安装器/独立 CLI smoke 步骤提交给每工作区一个 elevation broker。已是管理员的进程
  直接运行且 UAC 次数为 0，绝不启动或连接 broker；普通权限人工会话仅在首个管理员步骤
  触发一次 UAC，之后的失败、重试和后续管理员 workflow 持续复用该令牌。用
  `python scripts/test.py --stop-broker` 或默认 480 分钟 idle 过期停止。broker 使用
  ACL 保护的状态目录和带令牌认证的 loopback JSON 协议，只接受注册的 workflow/脚本
  与有界参数，对共享 VM 资源串行化，并在超时/取消时终止整个子 Job。子进程继承
  `FLASHCLI_ADMIN_SESSION`；任何嵌套提权请求直接失败。`gate`、`dev`、`pr`、`heavy`
  和 WSL/Linux root 流程不会连接 broker；一次性 WSL root 与 clean-VM guest 管理员
  是独立于宿主机 broker 的权限层。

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
某个包失败后重试不会重建其他包。作者也可选择在普通未合入 PR 分支运行，但普通 PR
不要求运行或通过它们。这种运行产生的证据绑定该分支 commit 与 Git tree，只有最终
选定的 `origin/dev` commit 具有相同 tree 且发布校验通过时才能复用（§4）。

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
（跨架构 UI 的 `libc6 >= 2.35`）、包检查、发布机、`scripts/test.py install_smoke`、
本规范和 release notes；只改文档不够。

`scripts/release_go.sh --upload` 只有在证据与当前 HEAD 完全匹配、覆盖所有必需平台、
`strict=true`、`skipped=0` 且平台安装 smoke 记录匹配时才允许发布。Linux-only/局部
运行或显式 `--skip-gpu` 豁免会被如实记录，不能当作完整 GPU/全平台证据。
`FLASHCLI_SKIP_E2E_GATE=1` 仅用于流水线测试，真实发布绝不使用。

## 4. 发布审查与发布顺序

这是一个发布时按顺序执行的过程。**步骤 1–8** 审查并验证已选定的 `origin/dev`
候选；它们不会给无关 PR 增加发布要求。若仍需发布专用版本 bump 或修复 PR，先正常
合入并重新选择最终 tip。**步骤 9–16** 再在该冻结的 `dev` commit 与 `main` 上执行。
每个步骤都满足通过条件后才能继续；失败时按该步骤的失败处理执行。

### 证据绑定已验证的 Git 代码树

`dist/e2e-pass.json` 同时记录被测 commit 与 `HEAD^{tree}`。commit SHA 保存来源，Git tree OID 是测试与产物复用的源码身份。验收规则依据这些内容：

- `scripts/release_go.sh --upload` 要求 marker 包含完整 Git tree 身份，且发布 HEAD 的 `HEAD^{tree}` 与它相同；平台、strict/skip/waiver、cleanup 与产物 evidence 条件仍须全部通过。
- `python scripts/test.py release` 仍要求 HEAD 可从 `origin/dev` 到达。最终提交验证会把 marker 重写为最终 commit，并在 Git tree 相同时保留各平台结果。
- rebase-and-merge 通常改变 commit SHA 但保留 `HEAD^{tree}`。规范化审查提交产生的证据在最终 `dev` tree 完全相同且发布校验通过时继续有效。
- 阶段复用使用干净 Git tree；dirty worktree 使用基于实际内容变化的开发 fingerprint，不能产生正式发布证据。任何跟踪文件内容、路径、权限、符号链接或 submodule 变化都会改变 Git tree，并使旧验证失效。
- 缺少 `git_tree` 或 tree 与发布 HEAD 不一致的证据无效，必须重新生成。

这样可避免仅因 rebase 改变提交元数据就重复完整验证，但不会跳过 PR 来源校验；合入后若跟踪代码发生改变，仍必须通过已审查修复 PR 重新验证。

### 4.1 前置说明

- 基线是上一个已发布 tag `vPREV`；候选是决定发布后选定的最终 `origin/dev` tip。
- 自 `vPREV` 已合入的普通 PR 使用开发规范，不追溯要求 release。仍需用于本次发布的版本 bump（§2）、审查修复或测试/文档修正通过普通 PR review 合入后，再选择候选。
- 宿主/工具前提见 §3（带 WSL 的 Windows 主机、有 Hyper-V clean-VM 权限的管理员能力、一次性 Ubuntu 22.04 打包环境、GPU 加兼容 native ABI、网络/GitHub/Gitee 访问）。禁止注入 gate 输入（§3）。
- 审查报告 `dist/release-review-<version>.md` 和 release notes `dist/release-notes.md` 均为未跟踪文件，绝不提交。
- 从选定候选到发布完成（或明确放弃）期间冻结 `dev`。

### 4.2 发布时的候选审查

#### 步骤 1 — 选定发布候选并确定范围
- **做什么：**`git fetch origin`，检查最终 `origin/dev` tip 并选定发布候选。若本次发布仍需版本 bump（§2）、发布阻断修复或缺失测试/文档，先通过正常 reviewed PR 合入，再 fetch 并选择新 tip。用 `git log --oneline vPREV..CANDIDATE` 和 `git diff --stat vPREV...CANDIDATE` 记录范围。
- **通过条件：**候选是刚选定的最新 `origin/dev` tip；工作树干净；范围覆盖 `vPREV` 后全部改动；不存在尚未合入的发布必需改动。范围内的普通 PR 不要求运行过 release profile。
- **不通过时：**把缺失改动通过正常 PR review 合入并重新选择最终候选；绝不直接推送 `dev`。
- **人工确认：**暂时不需要。

#### 步骤 2 — 审查代码改动
- **做什么：**检查完整 diff 的正确性、失败路径、安全/隐私、兼容性、架构与契约。每个发现记录严重程度和处置。
- **通过条件：**自 `vPREV` 以来的每个生产行为都有 review 证据（通常来自其已合入的普通 PR）；每个发现都是 `fixed`、`not a defect`，或带明确原因与风险的 `deferred`；没有未解决的发布阻断项。
- **不通过时：**把每个必需修复通过普通 reviewed PR 合入，再重新选择最终 `origin/dev` 候选；不得延期已知发布阻断项，也不得直接推送 `dev`。
- **人工确认：**由审查人完成本步，暂无单独批准关口。

#### 步骤 3 — 审查测试覆盖
- **做什么：**把每个改动行为映射到 unit/contract/integration/E2E 测试及相关平台变体；补齐缺失的正向/负向回归测试；迭代时先跑定向测试。启动完整 `gate --with-wsl` 前，在双平台运行受影响包的快速矩阵：Windows 与 WSL 对改动 Go 包的 `go test ./...`（共享 helper 则覆盖所有调用包）、对应 Windows/WSL pytest 文件、改动脚本的 `bash -n`/PowerShell parser 检查，以及 `scripts/**`/profiles 改动的聚焦 release 脚本测试。
- **通过条件：**每个改动行为都有直接覆盖，或已在审查报告中明确记录可接受的风险；改动测试通过；必需套件不得用 skip 或 waiver 隐藏缺失环境；完整 gate 前完成并记录 Windows+WSL 受影响包快速矩阵。测试不得依赖交互式 UAC 或防火墙 Allow，监听地址必须为 loopback，必须隔离 Windows 主机全局状态，live 网络测试必须有 committed timeout。
- **不通过时：**通过普通 PR 修正测试、夹具或实现，再重新选择候选；若行为变化，回到步骤 2。
- **人工确认：**不需要。

#### 步骤 4 — 审查文档与 release notes
- **做什么：**检查受影响的权威规范、用户文档/API/OpenAPI 及对应 `*.zh-CN.md` 镜像。按 §5 起草未跟踪的 `dist/release-notes.md`，并对照 diff 或实际运行核对每条声称。
- **通过条件：**文档与行为一致；镜像同步；版本引用和链接有效；release notes 只用英文并符合 §5；无过期矛盾。
- **不通过时：**通过普通 PR 合入文档修正；notes 和发布审查报告保持未跟踪。
- **人工确认：**不需要。

#### 步骤 5 — 编写发布审查报告
- **做什么：**创建未跟踪的 `dist/release-review-<version>.md`，包含 `vPREV` 与候选 commit、范围、发现及处置、测试/覆盖证据、文档/notes 状态、候选检查结果和 go/no-go。
- **通过条件：**报告完整；每个声称都能追溯到 diff 或运行；go/no-go 为 `go`；不把本地产物路径或哈希当作已发布元数据粘贴。
- **不通过时：**`no-go` 只阻止本次发布，不阻止普通 PR 合入；通过普通 PR review 合入必需修复或明确解决每个未关闭发现，再更新报告。
- **人工确认：**不需要。

#### 步骤 6 — 冻结候选前核对 commit 历史
- **做什么：**检查自 `vPREV` 以来的 commit 及对应 PR。每个普通 PR 在合入前整理自己的未合并分支：每个逻辑原因一个 commit，把自修正和重复同类修复折叠进原始 commit。发布时不重写已合入的 `origin/dev` 或 `main`；若仍有未合并的发布专用 PR，则在合入前整理该 PR。版本 bump 保持独立逻辑 commit。
- **通过条件：**保留已合入 PR 的 review 历史；最终候选没有发布专用且尚未合并的 `WIP`/`fixup`/连续 review-fix 链；任何重写只发生在该 PR 自己的未合并分支，使用 `--force-with-lease`，绝不触碰 `dev` 或 `main`。
- **不通过时：**若政策要求清理，先合入普通清理 PR，再重新选择最终候选；发布期间绝不重写已发布的 `dev` 历史。
- **人工确认：**沿用已完成的代码 PR review；只有尚未合并的发布准备 PR 发生变化时才需要重新 review。

#### 步骤 7 — 在冻结候选上运行发布检查
- **做什么：**工作树干净时记录候选的 `git rev-parse HEAD`，然后运行独立 profile：

  ```bash
  python scripts/test.py gate --with-wsl
  python scripts/test.py install_smoke --with-wsl
  ```

  按 §3 在带 WSL 的 Windows 主机上运行（Linux 包安装验收使用一次性 Ubuntu 22.04）。只有 Windows native/WSL 安装器和独立 CLI clean-VM smoke 步骤声明 `admin`，其余阶段留在普通用户令牌中。调用者已是管理员时这些步骤直接执行且 UAC 次数为 0；否则首个管理员步骤经一次人工批准的 UAC 启动每工作区 broker，失败、重试、修复和后续管理员步骤持续复用它，直到 `python scripts/test.py --stop-broker` 或默认 480 分钟 idle 过期。`gate` 与普通 profile 从不连接 broker。这些独立 profile 可以在未合入分支上运行；它们物化同一 Git tree、冻结完整快照，并为该分支 commit 写出 tree 绑定证据。
- **通过条件：**两个 profile 均通过 strict、zero-skip 检查，无非 clean waiver；恢复的不可变快照包含 `dist/e2e-pass.json`，其 commit 与 Git tree 和分支 HEAD 一致；`build_release.sh --collect-only` 解析同一快照，`--verify-artifacts` 证明测试过的 CLI/安装包哈希一致；审查报告记录 SHA、tree、artifact set ID 和环境 digest。只有最终 commit 的 Git tree 与精确工具链/环境不变且发布校验通过时，该证据才能在 rebase 后复用。
- **不通过时：**未变 tree 上的瞬时失败用同一命令重试，不带 `--fresh`。跟踪缺陷则停止发布，通过普通 reviewed PR 修复并补齐测试/文档，让 `dev` 前进到该 reviewed tip，再重新选择候选并重跑受影响验证。跟踪内容变化会改变 `HEAD^{tree}` 并使受影响阶段失效；仅重写 commit 元数据且保留 tree 时，新 commit 可复用完整阶段。仅按 §3 条件使用 `--fresh`。
- **人工确认：**不需要。

#### 步骤 8 — 冻结已验证候选
- **做什么：**用确切候选 SHA、tree、artifact 快照/环境身份和结果更新审查报告。若候选已经是经过 review 的 `origin/dev` tip，直接冻结，不额外创建 release PR。若仍有未合并的发布准备 PR，先通过正常 reviewed rebase-and-merge 合入，再 fetch 并验证新的 tip。
- **通过条件：**候选就是 `origin/dev`；代码 PR review 来源完整；该 tip 的候选检查全绿；工作树干净；没有发布专用代码改动时未额外要求 release-only PR。
- **不通过时：**通过普通 PR review 修复并重新选择候选；绝不绕过 `dev` 保护或直接推送 `dev`。
- **人工确认：**代码改动沿用已完成 PR review；发布批准仍是独立的步骤 13。

### 4.3 从冻结的 dev 候选发布到 main

#### 步骤 9 — 从最终 dev tip 开始并冻结 dev
- **做什么：**fetch 并确认 `HEAD` 是选定的 `origin/dev` 发布候选；记录其确切 SHA。保持 `dev` 冻结到发布完成或明确放弃。
- **通过条件：**工作树干净，`HEAD == origin/dev`，范围内所有改动都有已合入 PR 来源，最终 SHA 已记录在审查报告中。
- **不通过时：**未变工作树上的瞬时或后段检查失败按步骤 11 用同一命令重试，不改代码。只有发布阻断级跟踪缺陷才是例外：停止，把修复批量放入一个合入 `dev` 的 reviewed PR（按步骤 6 保持 commit 序列干净），更新审查报告，并在新 `dev` tip 上从步骤 11 重来。记录候选检查为何漏掉它。不要每次门禁变红就开一个 PR。
- **人工确认：**不需要；代码改动 PR review 均已完成。

#### 步骤 10 — 检查实时 FlashHub/PyPI 契约
- **做什么：**在最终 `dev` commit 上运行 `python scripts/test.py flashhub`（`bash scripts/test.sh flashhub` 等价）。
- **通过条件：**退出码 0；实时契约检查通过。
- **不通过时：**不要绕过网络；若需要跟踪文件修复，走步骤 9 例外，在新 tip 上从步骤 11 重来。
- **人工确认：**不需要。

#### 步骤 11 — 在确切的 dev commit 上运行发布验证
- **做什么：**在该确切 `dev` commit 上运行 `python scripts/test.py release`（带 WSL 的 Windows 主机，全平台）。runner 物化已提交 tree，先运行 WSL Linux producer，再从同一不可变输入运行 Windows producer。只有显式声明的 Windows smoke 步骤使用一次 UAC broker；编排、构建、测试、打包、staging 和上传都保持普通权限。按仓库内命令原样执行：不注入环境变量、替代 remote、测试选择器、预置输出/状态或宿主覆盖。默认不传 `--fresh`：阶段按 Git tree、精确工具链/环境身份和输出内容哈希复用；仅按 §3 条件使用 `--fresh`。
- **通过条件：**恢复的不可变快照中的 `dist/e2e-pass.json` 指向该确切 `origin/dev` commit 并记录其 `git_tree`，且 `heavy=true`、`network=true`、`strict=true`、`skipped=0`；`linux` 与 `windows` 均有严格零 skip gate 条目；无非 clean waiver，`gpu_waived=false`；必需 GPU block 通过；双平台 install-smoke 证据 clean 且**每个最终产物哈希与已测产物匹配**。`build_release.sh --collect-only` 解析到同一 artifact set ID，`release_go.sh --verify-artifacts` 通过。rebase-and-merge 保留 Git tree 和环境时，匹配阶段从该快照复用并把证据最终化到新 commit；tree 或工具链改变则重跑失效工作。
- **不通过时：**若合入后的 Git tree 与已验证候选不同，失效阶段必须重跑；若仅 commit 元数据变化，同 tree 结果仍有效。未变 tree 上的瞬时/后段失败用同一命令重试。需要修改跟踪文件时走步骤 9 例外。门禁红时绝不打 tag 或发布；绝不手改证据。
- **人工确认：**不需要。

#### 步骤 12 — 准备 release notes 与本地 staging
- **做什么：**按 §5 写未跟踪的 `dist/release-notes.md`。在持有已验证产物缓存的机器上运行 `bash scripts/build_release.sh --collect-only`，从不可变快照的私有物化生成 `dist/release/v<version>/`；该命令运行 `release_go.sh --verify-artifacts`，任何最终二进制/安装包哈希与已测证据不一致即失败。
- **通过条件：**notes 相对 `vPREV` 符合 §5；staging 含指向确切最终 commit 的 `release.json`、`sha256sums.txt`、`evidence/`、CLI 二进制、`flashcli_bundle-*.whl` wheel、Linux `.deb`/embed 包、两个 Windows 安装器和 Windows embed zip；校验和一致；最终产物哈希校验通过；没有手改元数据。若某个最终产物在 smoke 之后被覆盖，必须对最终产物重跑所属 clean-VM/包检查并重新生成 staging，绝不能手改证据。
- **不通过时：**若步骤 11 已运行 `release`，不可变快照已经包含该 tree 的安装包和证据，不要重建或重跑相同已通过步骤。其他 Git tree 或工具链 digest 的证据不能替代。若产物缺失或用其他环境构建，为新身份运行所属 profile；重建任何产物都必须重跑对应 smoke。在 `main` fast-forward 前组装 staging 有效，因为 tree 未变。若固定版本的 m314dl 或资产变化，先用 `GITEE_TOKEN=... bash scripts/mirror_m314dl.sh --upload` 镜像（tag `tools-m314dl-v<version>`）。
- **人工确认：**不需要。

#### 步骤 13 — 获得维护者明确确认
- **做什么：**提交审查报告、release notes、最终证据摘要、staging 验证和确切 commit SHA；请求明确批准更新 `main`、创建/推送 tag 并上传。
- **通过条件：**收到针对该确切 commit、notes、证据和产物的明确批准。
- **不通过时：**没有批准或被拒 -> 停止：不改 `main`、不打 tag、不上传。批准后任何代码/证据/notes/产物变化都需重新确认。
- **人工确认：****需要；在此等待维护者确认。**

#### 步骤 14 — 将 main fast-forward 到批准的 dev commit
- **做什么：**步骤 13 批准后，确认 `main` 干净且等于 `origin/main`。然后 fast-forward 并推送批准的 commit：

  ```bash
  git switch main
  git pull --ff-only origin main
  git merge --ff-only dev
  git push origin main
  ```

  确认 `main`、`origin/main` 与批准的 SHA 相同。不要在这里创建 tag。
- **通过条件：**仅 fast-forward（无 squash 或 merge commit），工作树干净，已推送的 `main` 等于批准的 `dev` commit。
- **不通过时：**未经批准绝不推送 `main`；若 `main` 分叉或 commit/证据/notes 改变，停止并重新取得确认。
- **人工确认：**commit/证据/notes 未变时沿用步骤 13 的批准。

#### 步骤 15 — 从 main 发布
- **做什么：**在 `main` 上运行

  ```bash
  bash scripts/release_go.sh --upload --no-build --auto-assets \
    --stage dist/release/v<version> --notes-file dist/release-notes.md
  ```
- **通过条件：**脚本退出码 0；annotated tag `v<version>` 指向批准 commit；GitHub 与 Gitee 的 notes 正文相同且资产齐全；校验和验证通过。
- **Gitee 保留：**创建或续传当前 Gitee Release 前，`release_go.sh` 读取 GitHub release 资产清单，并逐版验证 Gitee host 版本的名称、大小、checksum manifest 和实际附件哈希（按不可变附件身份缓存）。当前版本与最新两个完整历史版本受保护；`tools-*` 镜像计入配额且永不删除。容量足够时保留额外完整版本；不足时先删不完整版本，再从受保护窗口外最旧完整版本开始，连同 Gitee Release 和 tag 一起删除，直到当前版本可容纳。若受保护集合加当前资产与工具镜像超过配置的配额（默认 1 GiB，预留 32 MiB），在删除任何受保护版本或上传前失败。重试只在同名同大小附件哈希验证一致后跳过；任何冲突都停止，绝不覆盖。
- **不通过时：**`--no-build` 解析并物化已批准的不可变快照，不重建 `dist/go` 或安装包。脚本校验完整 tree 绑定证据和干净 `main == origin/main`；校验失败停止；单主机失败时修复原因后幂等重试。正式上传必须同时配置 GitHub（`gh` 或 `GITHUB_TOKEN`/`GH_TOKEN`）与 Gitee（`GITEE_TOKEN`）；缺任一方或任一 host 失败都返回非零。`--allow-single-host` 只作为显式调试覆盖。不要手改已发布资产/证据或重建已上传安装包；批准状态变化需重新确认。`FLASHCLI_RELEASE_TARGET` 只用于不同发布分支；`--allow-non-target` 仅用于测试。
- **人工确认：**沿用步骤 13 的批准；发布状态变化需重新确认。

#### 步骤 16 — 验证已发布 release
- **做什么：**在干净隔离环境中运行 `bash scripts/verify_release.sh --version X`（Gitee 加 `--mirror`）。检查资产名/SHA256 与两个主机；完成 §8。
- **通过条件：**验证通过；两个主机都含 `flashcli-linux-{amd64,arm64}`、`flashcli-windows-amd64.exe`、`flashcli_bundle-*.whl` wheel、Linux `.deb`/embed 包、native+WSL Windows 安装包和 Windows embed zip；稳定链接可解析；无残留状态。
- **不通过时：**若发布了坏版本，用新版本/tag 向前修复；绝不重写/删除已发布历史。清理一次性状态，下一开发周期从更新后的 `dev` 开始。
- **人工确认：**不需要；报告结果。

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
| `flashcli_bundle-<version>-py3-none-any.whl` | 独立 CLI 的 bundle wheel（包版本，不是 host 版本） |
| `flashcli-desktop-linux-<arch>.deb` | Linux 桌面 + 共享运行时包 |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows 桌面安装包（原生运行时，默认） |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows 桌面安装包（Windows + WSL 运行时） |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux 宿主内嵌包 |
| `flashserver-embed-windows-amd64.zip` | Windows 宿主内嵌包 |
| `sha256sums.txt` | 每个发布资产的 SHA256 |

- 安装包内置 `flashserver`、`flashserver-setup` 和 `flashserver-agent`，**不再包含
  `flashcli` CLI**（模型子进程使用 `flashserver modelserve`）；运行时二进制不作为独立资产发布。
- Linux arm64 发布桌面 `.deb` 和 embed 包；UI 通过 aarch64 Rust 目标从 amd64 基线交叉构建。
- `scripts/build_go.sh` 构建完整 Go 二进制供打包使用，外加独立 Windows CLI；它不是
  测试构建。只有 CLI 二进制（`flashcli-linux-<arch>` 和 `flashcli-windows-amd64.exe`）
  以及 `flashcli_bundle-<version>-py3-none-any.whl` 单独发布。
- 除 wheel 外发布资产名**稳定且不带版本号**；wheel 的版本是 `flashcli-bundle`
  包版本，host 版本由 tag 表示。不要给 Go 资产加 `-v<version>`。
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
| 普通 PR 的开发检查未绿，或 review 要求修复 | 在该 PR 上修复根因并补测试/文档；普通 PR 合入不要求 release 验证。若发布候选已经冻结，停止该次发布，修复合入后重新选择候选。 |
| 未变候选上的发布检查失败是瞬时问题 | 不带 `--fresh` 重跑同一独立命令；匹配的已通过阶段按 fingerprint 恢复。 |
| 分支序列只是在修补本 PR 中更早的 commit，或重复修复同一类问题 | 不要合入。按步骤 6 把这些 commit 折叠进原始逻辑 commit（只有这个未合入的审查分支可用 `--force-with-lease` 重写），更新报告中的 SHA；如有必要重新请求审查，并在新 head 上重跑步骤 7。 |
| 发布 commit 上的验证未绿 | 停止。未变 commit 上的瞬时失败用同一命令重试；需要修复跟踪文件时按步骤 9 的发布阻断例外处理。不得打 tag 或发布。 |
| 选定候选后，普通 PR 经 rebase-and-merge 合入使 SHA 改变 | 重新选择新的 `origin/dev` tip。若 `HEAD^{tree}`、工具链和环境身份相同，完整阶段复用并为新 commit 最终化证据；tree 变化则重跑失效工作。绝不手改 marker。 |
| 最终发布的 SHA 与已有证据所指向的 SHA 相同 | 该证据指向发布 commit，只要发布校验通过就可以使用；不存在按“候选身份”拒绝的规则。阶段复用仍按该 SHA 的 fingerprint 正常判定。 |
| 未变 commit 上的发布验证出现后段失败 | 不带 `--fresh` 重跑同一命令；匹配的已通过阶段按 fingerprint 恢复。 |
| 选定发布候选后才发现测试/工具链问题 | 停止发布；通过普通 reviewed PR 修复，更新审查报告，重新选择新的 `dev` tip 并重跑受影响验证。 |
| HEAD 不在 `origin/dev` 上 | 先通过 PR 合入；不得绕过 `dev` 保护去发布未合并的提交。 |
| Linux 上 `release` 报需要全平台 | 用 `python scripts/test.py release --platform linux` 做显式局部 Linux 运行，或在带 WSL 的 Windows 主机跑完整全平台发布；不得伪造 Windows 证据。 |
| 缺少 GPU 能力 | 使用具备兼容 native ABI 的 GPU 主机，或传 `--skip-gpu` 作为针对声明 `gpu_block` 的显式记录豁免；豁免不算通过 GPU 矩阵。 |
| 提示 `profile has no <os> variant` | 在对应 OS 运行；或在 Windows 上传 `--with-wsl` 显式运行 Linux 变体；这不算原生 Windows 证据。 |
| `dist/e2e-pass.json` 缺失/过期或缺少平台 | 在当前 HEAD 为缺失平台重跑所需门禁。 |
| `main` 不干净或与 `origin/main` 不一致 | 先解决；HEAD 变化后必须重跑门禁。 |
| GitHub 或 Gitee 上传失败，或任一 host 缺少凭据 | 正式上传要求两个凭据，缺任一方即非零失败。`--allow-single-host` 仅用于调试，不能作为发布证据。修复后重跑并核对两个 host；不要手工修改已发布资产。 |
| Windows 安装包或 Linux 包已上传 | 不要重建；只能在上传前重建。 |
| 发布了坏版本 | 用新版本/新 tag 向前修复；绝不重写或删除已发布历史。 |
| 清理后仍遗留宿主状态、服务、任务或测试发行版 | 修复清理并移除过期环境，在干净一次性环境中用 `--fresh` 重跑；之前的结果不能作为有效证据。 |

## 8. 发布后检查清单

- [ ] 按 §4.2 完成发布审查报告，所有发现都已修复或带风险说明明确延期，且选定的
      最终 `origin/dev` 候选上 `gate`/`install_smoke` 已通过。
- [ ] 普通 PR 没有被强制要求运行 release；决定发布后选定最终 `origin/dev` 候选，
      从选定到发布完成期间没有修改 `dev`（任何有记录的例外都遵循 §4.3）。
- [ ] 用于发布的证据记录最终发布 commit 与其精确 `HEAD^{tree}`，并通过
      `release_go.sh` 校验。rebase 只改变提交元数据且 Git tree 完全相同时才复用了
      完整结果；任何 tree 变化都会使旧结果失效。
- [ ] 最终 `dev` 验证没有注入输入或习惯性使用 `--fresh`；只有 tree、工具链与环境
      身份都匹配时才复用阶段，并为最终发布 commit 最终化证据。
- [ ] 最终发布 commit 序列满足步骤 6：每个独立原因/根因恰有一个 commit，不包含
      WIP/fixup/review 修复 commit，也不包含重复修复同一问题/同一类问题的自修正 commit。
- [ ] 发布 commit 的全平台 `gate` 已在 Linux 与 Windows 通过，`strict=true` 且
      `skipped=0`；任何 `--skip-gpu` 豁免都是显式的并已记录，没有当作 GPU 证据。
- [ ] 最终产物哈希与发布 tree 的 CLI smoke/包证据一致（`build_release.sh --collect-only`/`--verify-artifacts` 解析不可变快照并通过）；Linux WSL producer 先于 Windows producer，且没有构建覆盖另一 producer 已测二进制。
- [ ] 每次正式运行都用干净 Git-archive 物化到独立工作区。成功后不留下工作树，失败/取消只保留压缩日志，异常退出会话被清理；GC 保留当前 tree 和最新三个已发布 host tree。
- [ ] 只有显式声明的 Windows 管理员步骤使用一次 UAC broker。已是管理员时 UAC 为 0 且不启动/连接 broker；普通构建、测试、打包、staging、上传保持普通权限；嵌套提权失败；VM checkpoint 与 kill-on-close Job 清理通过。
- [ ] release 脚本 upload/tag 测试使用临时隔离 git 仓库，真实仓库 refs/tags 未变化。
- [ ] tag `v<version>` 存在于发布 commit 并已推送。
- [ ] GitHub 保留全部发布历史，当前版本资产完整。Gitee 的当前版本及最新两个完整历史 FlashCLI host 版本资产完整；Gitee 上如果还保留其他版本，它们也必须完整。工具镜像 Release 保持不变。
- [ ] 两个必选 host 都已发布：已配置 GitHub（`gh` 或 token）和 `GITEE_TOKEN`，
      缺任一方或任一 host 失败均返回非零，并已核对两个 release 页面。
- [ ] Linux 包由发布 commit 上的 `install_smoke` Linux 变体在 Ubuntu 22.04 构建；
      `dist/linux-package.json` 和 `dist/linux-package-arm64.json` 的 SHA256 与之一致，
      并按需记录 `install_smoke`。
- [ ] Windows 安装包（native 与 WSL）由发布 commit 上的 `install_smoke` Windows
      变体生成；`dist/windows-package.json` 与 `dist/windows-wsl-package.json` 的
      SHA256 与之一致，并记录 `install_smoke` 与 clean-VM checkpoint。
- [ ] `install_smoke` 的独立 CLI 步骤在发布 commit 上通过：
      `dist/test-reports/cli-install-matrix-linux.xml` 与
      `dist/test-reports/cli-install-matrix-windows.xml` 通过，且
      `dist/cli-install-smoke-linux.json` 与 `dist/cli-install-smoke-windows.json`
      的 `ok=true`，并记录安装、PATH 版本、卸载保留数据、purge 清理数据、
      `modelserve` 检查以及清理结果。
- [ ] 发布验证在一次性/隔离环境中运行，大体积固定资源只从经过校验的缓存复用，且没有
      遗留安装包/服务、登录任务、监听端口、WSL 测试发行版/VM 或临时状态；只留下声明的
      `dist/` 证据/输出和可复用缓存。
- [ ] `verify_release.sh --version X` 通过（Gitee 加 `--mirror`）。
- [ ] 两个平台的 release notes 符合 §5，包括 UTF-8 与内容相关性规则。
- [ ] 本地 staging 由 `build_release.sh --collect-only`（或等价的 `release_go.sh`
      staging 调用）生成，未手工修改元数据或证据。
- [ ] 稳定下载链接可访问。
- [ ] 下一个开发周期从更新后的 `dev` 开始。
