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

## 3. 门禁与证据

```bash
bash scripts/test.sh release
# 兼容包装：
bash scripts/verify_e2e.sh --heavy --network
```

任何 target 开始前，运行器都会 fetch `origin/dev`，并要求 HEAD 可从 `origin/dev`
到达。因此门禁证据只对已经合入 `dev` 的 commit 有效；未合并的本地 tip 必须先走
PR。`--list` 与 `--list-steps` 不执行任何步骤，因此不做该检查。

`release` 是单一 profile，包含四个 target。直接运行 `release` 会执行**完整宿主门禁 +
当前宿主的全部适用打包 target**：Linux amd64 上为 `gate` + `linux` + `linux-arm64`；
Linux arm64 上为 `gate` + `linux`（原生 target 已构建 arm64，跨架构 `linux-arm64`
被省略）；Windows（amd64 WSL）上先在 WSL 内运行 Linux 的 `gate` + `linux` +
`linux-arm64`，再在本机运行 `windows` 打包。Windows 发布机因此必须有可用的 WSL
（`FLASHCLI_WSL_DISTRO` 可选：运行器在 `D:\WSL` 下创建/复用一次性
`flashserver_test_ubuntu24`；委派运行默认使用 root，可用 `FLASHCLI_WSL_USER`
覆盖，但原生安装 smoke 需要 root 权限）。Linux **安装包**构建仍要求 Ubuntu 22.04
基线；请使用 22.04 构建机，或为打包 target 显式设置 `FLASHCLI_WSL_DISTRO`。`--target`
把运行收窄到指定 target，只有包含 `gate` 时才跑门禁。

| Target | 运行内容 | 证据/产物 |
|---|---|---|
| `gate` | `unit/**`、`contract/**`、`integration/**`、`e2e/gateway/**`、`e2e/bundle/**`、`e2e/flashhub/**`、`release/**`、带 `live` 的 Go `./...`、桌面 `cargo test`、始终运行 `scripts/check_scheduler_coverage.py`；GPU + ABI 满足时还运行 `e2e/scheduler/**` 与真实 GPU 矩阵 | `dist/test-reports/release.json`、`dist/e2e-pass.json` |
| `linux` | 原生架构包：`scripts/build_go.sh`、`tests/release/linux_package.sh --all --install-smoke`（桌面 `.deb`、embed、包检查、强制安装 smoke） | `dist/linux-package.json` |
| `linux-arm64` | amd64 主机交叉构建 arm64 包：`scripts/build_go.sh`，然后 `tests/release/linux_package.sh --all --arch arm64 --no-install-smoke`（仅包检查） | `dist/linux-package-arm64.json` |
| `windows` | 真实桌面 release 构建 + 桌面 Inno 安装器 + 宿主内嵌 zip、元数据/校验和检查、强制管理员安装 smoke | `dist/windows-package.json` |

Windows 安装 smoke 使用 Inno `/LOG` 运行安装器，并断言完成前出现中间
`flashcli-progress step=...` 追踪行。即使安装最终成功，进度页空白、停滞或没有更新
也会使 gate 失败；仅通过退出码、health 和 payload 哈希不算验收。

`gate` 覆盖：

- unit、contract、integration 套件；
- 真实 gateway 与 bundle E2E（`e2e/gateway`、`e2e/bundle`）；
- live FlashHub/PyPI 契约（`e2e/flashhub`）；
- 仅发布使用的构建/安装检查（`tests/release`）：构建完整 Go 二进制集（供打包使用），
  校验 release 目录只包含 CLI 与平台安装包且与 `sha256sums.txt` 一致，通过本地 HTTP
  服务用这些资产执行真实安装，并验证错误校验和/缺失清单条目会被拒绝；
- 写入 `dist/e2e-pass.json`，记录当前 commit、`heavy=true`、`network=true`、
  `strict=true`、`skipped=0`。

两个 Linux 打包 target 都声明 `scripts/build_go.sh`，因为
`build_linux_package.sh` 消费预构建的 `dist/go`。runner 会对相同命令去重，所以同时
选中两个 target 时 Go 资产只构建一次。桌面 `cargo test` 归属 `gate`，不在打包 target
重复执行；它在两个架构的包构建前只跑一次。amd64 包强制执行本机安装 smoke；arm64
交叉包无法在 amd64 主机安装，只记录包检查结果。

### 可恢复步骤、preflight 与超时

每个 target 都是显式有序步骤列表。每个步骤声明硬超时 `timeout_s`、审查预算
`expected_s`，以及证明其执行过的 `outputs`（证据、安装包、二进制）。runner 把成功
步骤记录到 `dist/test-state/release.json`，指纹包含 commit、完整工作树状态、解析后的
命令、相关 `FLASHCLI_*` 环境、宿主平台和声明产物。

- 同一工作树重跑时，只有指纹匹配且产物仍存在才跳过成功步骤；失败、被中断或缺少产物
  的步骤绝不复用。
- 后段失败（例如 Windows 安装包）会从失败步骤继续，不再重跑本工作树上已通过的门禁和
  更早的包。任何代码改动都会改变工作树指纹，因此已记录步骤会保守地重跑。
- `--fresh` 强制全部重跑（更换全局工具链/缓存，或步骤行为变化后使用）；
  `--list-steps` 打印计划、超时和预期预算；`--resume` 让非 release profile 也启用。
- 复用不会绕过证据校验：打包脚本会重新哈希/检查产物，`release_go.sh --upload` 仍会
  核对证据、文件和 `install_smoke`。
- 长跑前执行 `release --check-env`（直接 `release` 也会先 preflight）。它会探测
  Go >= 1.24、Python/PyPI 索引可达性、FlashHub、GPU、cargo/dpkg/Inno Setup、
  root/admin 和 dev 二进制（若本次运行会自行构建则不要求预先存在），并记录每个探测
  的耗时。Windows 会在真正的 WSL 运行前先在 WSL 内 preflight Linux target。探测过慢
  会打印需要修复的镜像/配置提示。
- 每个步骤每 `FLASHCLI_TEST_HEARTBEAT_S` 秒（默认 20）打印心跳，超时后杀掉整个进程
  树并以 124 失败。超过 `expected_s` 打印 `WARN`；发布报告和 `--timings` 会列出最慢
  的步骤、pytest 测试和 Go 测试，慢子步骤可直接定位。

### 不允许向 gate 注入输入

gate 必须从干净 checkout 按仓库内命令和 profile 原样运行。只有 `origin/dev` 上的准确
commit 和未修改的调用方式才产生有效结果。

- **禁止**注入环境变量、替换 git remote、挑选/排除测试、预置缓存或状态、宿主
  专属覆盖来让失败步骤通过。`PIP_INDEX_URL`、`GIT_CONFIG_*`、`PYTEST_ADDOPTS`、
  `FLASHCLI_TEST_STALL_S`，以及替换 `origin` URL 都不属于 gate 调用。
- 超时、stall 检测和进度输出必须是 `pyproject.toml`、`tests/profiles.json` 或 runner
  中的提交配置，不能用 shell 包装器注入。
- 宿主前提（网络可达、DNS/IPv4、包索引、GPU、工具链、root/admin）在 gate 之外配置，
  并由 `release --check-env` / preflight 检查。前提损坏时 gate 失败并报告，不能用
  覆盖绕过。
- 步骤挂起时，只允许依赖已提交的单用例超时和 step 超时。修复测试或宿主后，用完全
  相同的命令重跑。

### 测试宿主隔离

发布验证是破坏性操作，不能重新配置用户实际在用的机器：

- Linux target 在 `FLASHCLI_WSL_DISTRO` 指定的发行版中运行。Windows 上未设置时，
  runner 会创建并复用专用 `flashserver_test_ubuntu24`，磁盘（以及缓存/导出镜像）放在
  `D:\WSL`（可用 `FLASHCLI_TEST_WSL_ROOT` 覆盖）。默认源是已准备好的
  `Ubuntu-24.04` 模板（`FLASHCLI_TEST_WSL_SOURCE=auto` 会克隆一次；导入后删除导出
  镜像，除非 `FLASHCLI_TEST_WSL_KEEP_IMAGE=1`）。这样保留已安装的 Go/Rust/Python
  工具链；导入后会删除克隆中的 `/home` 和常见 root 密钥/缓存。需要干净镜像时使用
  `FLASHCLI_TEST_WSL_SOURCE=rootfs`（Ubuntu 24.04 cloud rootfs，工具链需自行安装），或
  用 `FLASHCLI_TEST_WSL_TEMPLATE` 指定模板。`FLASHCLI_TEST_WSL_CREATE=0` 关闭自动
  创建，`FLASHCLI_TEST_WSL_ROOTFS` 指向本地 rootfs tar，
  `FLASHCLI_TEST_WSL_DIR` 覆盖磁盘目录，`FLASHCLI_TEST_WSL_IMPORT_TIMEOUT_S` /
  `..._EXPORT_TIMEOUT_S` 限制导入/导出时间。`FLASHCLI_TEST_WSL_RESET=1` 会注销并重建
  测试发行版（例如更新模板后）。runner **拒绝**使用宿主 flashcli-desktop
  所属的 `flashserver_ubuntu`；请指定一次性发行版，或显式设置
  `FLASHCLI_ALLOW_HOST_WSL=1` 接受影响。原生安装包 target 会在该发行版内系统级安装
  `.deb` 并启停 `flashserver`，不要指向日常使用的发行版。
- Windows 上 `flashserver_test_ubuntu24` 用于 gate 和开发 profile；Linux **安装包**
  target 仍需要 Ubuntu 22.04 发行版。先使用 24.04 测试发行版跑 gate，再用
  `FLASHCLI_WSL_DISTRO=<22.04-distro> python scripts/test.py release --target
  linux,linux-arm64` 打包，或在 Linux 22.04 主机上构建。不要用 24.04 发行版构建发布包。
- Windows `-InstallSmoke` 运行真实安装器。测试脚本设置
  `FLASHCLI_SETUP_DISTRO=flashserver_test_win_ubuntu24`（可用
  `FLASHCLI_TEST_WSL_INSTALLER_DISTRO` 覆盖），让 setup 在 `D:\WSL` 下导入/使用独立的
  一次性发行版，而不是宿主运行时。它还会拒绝已安装 `flashcli-desktop`/`flashcli-server`
  或 8790 端口被占用的主机；请使用一次性 Windows 主机/VM，只有明确接受影响时才设置
  `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1`。安装器仍会写
  `%LOCALAPPDATA%\flashcli-desktop` 状态，因此一次性主机仍是最稳妥的选择。
- Windows 上所有要求 Linux 的开发 profile（`dev`、`pr`、`gateway`、`scheduler`、
  `heavy`、`flashhub`、`runtime`、`flashrt`、`github`、`coverage`）都使用同一个
  一次性测试发行版，因此本地测试与发布共享工具链和缓存。`desktop`（UI Automation）
  和 `bench` 保持原生；`--list`/`--list-steps` 不创建发行版。
- `desktop` profile 通过 UI Automation 驱动一个真实 daemon，并在 preload/unload/app
  流程中修改该 daemon 的缓存/应用状态。`FLASHCLI_DESKTOP_API_URL` 应指向一次性运行时，
  不要指向用户依赖的宿主安装。
- `--check-env` 在开始耗时探测前执行同样的发行版选择/创建和拒绝检查。

显式指定的打包 target（`linux`、`linux-arm64`、`windows`）**不包含发布门禁**，除非
同时选中 `gate`。只跑门禁用 `release --target gate`；只构建安装包而不重跑门禁，用显式
打包 target。Linux 上直接 `release` 已同时包含门禁和两个 Linux 包，发布机一条命令即可。
Windows 上直接 `release` 会先把 `gate`/`linux`/`linux-arm64` 交给 WSL，再跑本机
`windows`；`--target windows` 只跑本机打包。

`--gpu` 把 GPU 调度矩阵和 `e2e/scheduler` 模块变为硬要求，且只有选中 target 包含
`gate` 时才有效；无 GPU、宿主 ABI 不兼容或选择不含 `gate` 时失败。Linux 和 Windows 的
直接 `release` 都包含 `gate`（Windows 会把 `--gpu` 转发给 WSL 门禁），所以两边的
`release --gpu` 都可用。每次 `gate` 都会运行调度覆盖率门禁；直接 `release` 只在宿主 ABI
能加载公共 bundle 时自动运行矩阵和调度模块，否则打印提示并继续。
该矩阵会加载公共
bundle，宿主需提供它们要求的 glibc/libstdc++ 版本（例如 Ubuntu 24.04 或 NVIDIA
PyTorch 容器）。构建 Ubuntu 22.04 安装包不受影响，但在 22.04 上运行该矩阵可能因
`GLIBCXX`/`GLIBC` 版本不足而失败。

**为什么 host 安装包仍以 22.04 为基线？** glibc 兼容性是单向的：在 22.04
（glibc 2.35）上构建的二进制可在 22.04、24.04 及更新版本运行；在 24.04 上构建则要求
glibc 2.39，无法在 22.04 启动。模型 runtime bundle 是独立产物，有自己的 ABI 门禁（很多
需要 24.04 的 libstdc++/glibc），但这不会强迫 host CLI/daemon/desktop 包也使用新基线。
在 22.04 上构建 host 包不会降低 24.04 用户的支持，反而最大化兼容范围。若要把安装包
基线改为 24.04，这是支持策略变更：必须同步修改 `build_linux_package.sh` 的依赖
（跨架构 UI 的 `libc6 >= 2.35`）、包检查、发布机、`test_install_smoke.ps1`、本规范
和 release notes；只改文档不够。

Windows 上直接运行 `python scripts/test.py release` 会先在 WSL 跑 Linux 门禁/打包
（生成 `dist/go`），再执行本机 `windows` 打包 target；`--target windows` 是只跑本机
打包的显式写法。它构建真实桌面客户端与 Inno Setup 安装包，校验文件名、PE/版本元数据、
输入校验和，然后真实安装并比对已安装 payload 的哈希；release target 总是传
`-InstallSmoke`，因此必须在管理员 shell 中运行。Windows 发布机缺少可用 WSL 时是硬失败，
不会静默跳过 Linux；运行器创建/复用 `flashserver_test_ubuntu24`（也可用
`FLASHCLI_WSL_DISTRO` 指定）。Ubuntu 24.04 同时满足 GPU scheduler 矩阵的 ABI
（glibc 2.39 / GLIBCXX 3.4.32+），因此可在其中运行 `release --gpu`。Linux 安装包构建
仍要求 Ubuntu 22.04 基线。

`scripts/release_go.sh --upload` 只有在标记与当前 HEAD 完全匹配，且
`heavy=true`、`network=true`、`strict=true`、`skipped=0` 时才允许发布。
`FLASHCLI_SKIP_E2E_GATE=1` 仅用于流水线测试，真实发布绝不使用。

## 4. 发布顺序

1. **在 release 分支升版本**（§2），通过 PR 合入 `dev`。门禁启动前版本号变更必须
   已在 `origin/dev` 上。
2. **在 `dev` 检查实时 FlashHub index 契约**（只读 index JSON，几 KiB）：

   ```bash
   bash scripts/test.sh flashhub
   ```

3. **在 `dev` tip 跑完整门禁**（§3），标记必须对应该 commit，且运行器会拒绝不在
   `origin/dev` 上的提交。门禁未绿不得移动 `main`、打 tag 或发布。修复后段失败后
   重跑 `release`：未改动工作树上已成功的步骤会被跳过（若失败来自环境且希望干净
   重跑，用 `--fresh`）。
4. **将 `main` fast-forward 到已验证的 `dev` 提交**
   （`git switch main && git merge --ff-only dev`）。需要维护者明确批准；
   不要 squash，不要生成 merge commit，未批准不得推送 `main`。
5. **在 `main` 构建并验证各平台安装包。**

   Linux 上直接 `bash scripts/test.sh release` 会一次跑完整门禁和两个 Linux 打包
   target。若门禁已在同一 commit 通过，可收窄为只打包：打包步骤会复用自身记录，因此
   某个包失败后重试不会重建其他包。`release --list-steps` 显示准确顺序和预算。

   Linux 安装包必须在 Ubuntu 22.04 基线上构建。先构建并检查 amd64 包，再交叉
   构建 arm64 的桌面/embed 包：

   ```bash
   bash scripts/test.sh release --target linux
   bash scripts/test.sh release --target linux-arm64
   ```

   这些 target 会写入 `dist/linux-package.json` 和
   `dist/linux-package-arm64.json`。amd64 target（root）会真实安装桌面 `.deb`，
   检查 `flashserver`/`flashserver-agent` 的 `systemctl is-active`、运行时 `/health`、
   Agent `/health`，以及 `0640 root:flashcli` 的 control file，并记录
   `install_smoke=true`；这是 release target 的强制步骤。arm64 交叉包无法在 amd64
   主机安装，只记录包检查。

   Windows 打包在 Windows 主机运行。直接 `release` 会先在 WSL 跑 Linux 门禁/包，再跑
   本机 Windows 包；下面的显式写法用于 Linux 门禁已在同一 commit 通过时：

   ```powershell
   python scripts/test.py release --target windows
   ```

   该 target 构建真实桌面客户端、Inno Setup 安装包和宿主内嵌 zip，并校验文件名、
   PE/版本元数据与内嵌输入校验和。该 target 先运行 Windows 原生 setup Go 测试，
   需要 Go 工具链、`dist/go`、`cargo` 和 Inno Setup 6.6 或更新版本。如果门禁
   是在独立的 `dev` worktree 中跑的，先在 `main` 上执行 `bash scripts/build_go.sh`，让
   本 worktree 也有 `dist/go`；`release_go.sh` 最终仍会从源码重建发布资产。在管理员
   shell 中运行
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke`
   会真实安装、比对 payload 哈希并记录 `install_smoke`。干净主机验收可使用
   `tests/release/windows-vm/README.zh-CN.md` 中的 Hyper-V 可复现环境（无 WSL、无
   既有 FlashServer），它按场景矩阵运行，属于可选验收，不在自动门禁内。产物与
   `dist/windows-package.json` 证据才是上传对象；`release_go.sh --upload` 会拒绝缺失、
   不匹配或未做安装验证的证据。

   两个主机各自构建完成后，合并为一个版本目录（CLI 二进制 + 桌面/embed 包 + 证据）：

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  （含 release.json 与 sha256sums.txt）
   ```

   若手工重建某个产物，必须重跑对应 target，确保证据与新哈希一致
   （`FLASHCLI_WINDOWS_EVIDENCE` / `FLASHCLI_LINUX_EVIDENCE` 可覆盖证据路径）。
6. **把 release notes 写到未跟踪文件**（例如 `dist/release-notes.md`，§5），以上一个
   已发布版本为基准。不要提交；下一步的 `--notes-file` 会用同一份文本作为 tag 正文、
   GitHub 和 Gitee 正文。
7. **从 `main` 发布：**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file dist/release-notes.md
   ```

   脚本会校验门禁、`main == origin/main` 且干净，用 `--notes-file` 在 HEAD 创建/推送
   tag，收集并上传发布资产集；GitHub 或 Gitee 任一失败即整体失败。
8. **在干净隔离环境中验证已发布资产：**

   ```bash
   bash scripts/verify_release.sh --version X
   # 验证 Gitee / 国内镜像时加 --mirror
   ```

9. **检查**发布的安装包/包名称与 SHA256，以及两个平台上的
   `flashcli-linux-{amd64,arm64}`、Linux 桌面 `.deb`/embed 包、Windows 桌面安装包
   和 Windows embed zip 是否齐全。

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
| `flashcli-desktop-linux-<arch>.deb` | Linux 桌面 + 共享运行时包 |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows 桌面安装包 |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux 宿主内嵌包 |
| `flashserver-embed-windows-amd64.zip` | Windows 宿主内嵌包 |
| `sha256sums.txt` | 每个发布资产的 SHA256 |

- 安装包内置 `flashserver`、`flashserver-setup`、`flashserver-agent` 和 `flashcli` CLI；
  它们**不再**作为独立资产发布。
- Linux arm64 发布桌面 `.deb` 和 embed 包；UI 通过 aarch64 Rust 目标从 amd64 基线交叉构建。
- `scripts/build_go.sh` 构建完整 Go 二进制供打包使用；它不是测试构建。只有
  `flashcli-linux-<arch>` 单独发布。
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
| `dist/e2e-pass.json` 缺失/过期 | 在当前 HEAD 重跑完整门禁。 |
| `main` 不干净或与 `origin/main` 不一致 | 先解决；HEAD 变化后必须重跑门禁。 |
| GitHub 或 Gitee 上传失败 | 脚本会失败；修复凭据后重跑。不要手工修改已发布资产。 |
| Windows 安装包或 Linux 包已上传 | 不要重建；只能在上传前重建。 |
| 发布了坏版本 | 用新版本/新 tag 向前修复；绝不重写或删除已发布历史。 |

## 8. 发布后检查清单

- [ ] 发布 commit 的完整门禁已通过（`heavy=true`、`network=true`、`strict=true`、`skipped=0`）。
- [ ] tag `v<version>` 存在于发布 commit 并已推送。
- [ ] GitHub 和 Gitee 都有完整 CLI、Linux 桌面 `.deb`/embed 包和 Windows 桌面安装包/embed zip。
- [ ] Linux 包由发布 commit 上的 `release --target linux` / `--target linux-arm64` 在 Ubuntu 22.04 构建；`dist/linux-package.json` 和 `dist/linux-package-arm64.json` 的 SHA256 与之一致，并按需记录 `install_smoke`。
- [ ] Windows 安装包由发布 commit 上的 `release --target windows` 生成；
      `dist/windows-package.json` 的 SHA256 与之一致并记录 `install_smoke`。
- [ ] `verify_release.sh --version X` 通过（Gitee 加 `--mirror`）。
- [ ] 两个平台的 release notes 符合 §5，包括 UTF-8 与内容相关性规则。
- [ ] 稳定下载链接可访问。
- [ ] 下一个开发周期从更新后的 `dev` 开始。
