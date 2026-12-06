# 发布验证规范

<p align="right"><a href="release_verification_standard.md">English</a> · <strong>简体中文</strong></p>

本文是**host 发布**验证与发布的权威流程。合并前的开发检查见
[development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)。

## 1. 范围与前置条件

- 发布只从 **`main`** 出，绝不以 `dev` 发布中间版本。
- `main` 必须干净且等于 `origin/main`；发布脚本会强制检查。
- host 发布是**增量**的：保留所有已发布版本和 tag；只删除未发布的测试/草稿版本。
- 发布门禁必须针对**即将发布的同一个 commit** 通过。
- 被发布的 `dev` 提交必须来自已 review 的 PR（rebase-and-merge），或
  [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow) 中维护者明确要求的本地未推送维护；
  直接推送不会因为发布而变成已 review。

## 2. 版本号

- 在 `dev` 修改 `pyproject.toml` 的 `[project].version`（唯一来源）、
  `desktop/Cargo.toml` 的 `version`（三段前缀，例如 `1.0.9`）和
  `go/internal/server/openapi.yaml` 的 `info.version`。桌面前缀不一致会导致打包
  失败；OpenAPI 版本不一致会让 `tests/unit/server/test_version_sync.py` 失败。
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

`release` 是单一 profile，包含四个 target。直接运行 `release` 会执行**完整宿主门禁 +
当前宿主的全部适用打包 target**：Linux amd64 上为 `gate` + `linux` + `linux-arm64`；
Linux arm64 上为 `gate` + `linux`（原生 target 已构建 arm64，跨架构 `linux-arm64`
被省略）；Windows（amd64 WSL）上先在 WSL 内运行 Linux 的 `gate` + `linux` +
`linux-arm64`，再在本机运行 `windows` 打包。Windows 发布机因此必须有可用的 WSL
（`FLASHCLI_WSL_DISTRO` 可选：运行器优先使用已安装的 `Ubuntu-24.04`，其次
`Ubuntu-22.04`，否则用 WSL 默认发行版；委派运行默认
使用 root，可用 `FLASHCLI_WSL_USER` 覆盖，但原生安装 smoke 需要 root 权限）。`--target`
把运行收窄到指定 target，只有包含 `gate` 时才跑门禁。

| Target | 运行内容 | 证据/产物 |
|---|---|---|
| `gate` | `unit/**`、`contract/**`、`integration/**`、`e2e/gateway/**`、`e2e/bundle/**`、`e2e/flashhub/**`、`release/**`、带 `live` 的 Go `./...`、桌面 `cargo test`，以及可选的 NVIDIA GPU 调度矩阵（仅 Linux） | `dist/test-reports/release.json`、`dist/e2e-pass.json` |
| `linux` | 原生架构包：`scripts/build_go.sh`、`tests/release/linux_package.sh --all --install-smoke`（headless/UI `.deb`、embed、包检查、强制安装 smoke） | `dist/linux-package.json` |
| `linux-arm64` | amd64 主机交叉构建 arm64 包：`scripts/build_go.sh`，然后 `tests/release/linux_package.sh --all --arch arm64 --no-install-smoke`（仅包检查） | `dist/linux-package-arm64.json` |
| `windows` | 真实桌面 release 构建 + UI/无 UI Inno 安装器、元数据/校验和检查、强制管理员安装 smoke | `dist/windows-package.json`、`dist/windows-server-package.json` |

`gate` 覆盖：

- unit、contract、integration 套件；
- 真实 gateway 与 bundle E2E（`e2e/gateway`、`e2e/bundle`）；
- live FlashHub/PyPI/ModelScope/HuggingFace 契约（`e2e/flashhub`）；
- 仅发布使用的构建/安装检查（`tests/release`）：构建全部已发布 Go 资产（Linux
  amd64/arm64 的 `flashcli`/`flashserver`/`flashserver-setup`/`flashserver-agent`，
  Windows 的 `flashserver-setup`/`flashserver-agent`），校验 release 目录与
  `sha256sums.txt`，通过本地 HTTP 服务用这些资产执行真实安装，并验证错误校验和/
  缺失清单条目会被拒绝；
- 写入 `dist/e2e-pass.json`，记录当前 commit、`heavy=true`、`network=true`、
  `strict=true`、`skipped=0`。

两个 Linux 打包 target 都声明 `scripts/build_go.sh`，因为
`build_linux_package.sh` 消费预构建的 `dist/go`。runner 会对相同命令去重，所以同时
选中两个 target 时 Go 资产只构建一次。桌面 `cargo test` 归属 `gate`，不在打包 target
重复执行；它在两个架构的包构建前只跑一次。amd64 包强制执行本机安装 smoke；arm64
交叉包无法在 amd64 主机安装，只记录包检查结果。

显式指定的打包 target（`linux`、`linux-arm64`、`windows`）**不包含发布门禁**，除非
同时选中 `gate`。只跑门禁用 `release --target gate`；只构建安装包而不重跑门禁，用显式
打包 target。Linux 上直接 `release` 已同时包含门禁和两个 Linux 包，发布机一条命令即可。
Windows 上直接 `release` 会先把 `gate`/`linux`/`linux-arm64` 交给 WSL，再跑本机
`windows`；`--target windows` 只跑本机打包。

`--gpu` 把 GPU 调度矩阵变为硬要求，且只有选中 target 包含 `gate` 时才有效；无 GPU、
宿主 ABI 不兼容或选择不含 `gate` 时失败。Linux 和 Windows 的直接 `release` 都包含
`gate`（Windows 会把 `--gpu` 转发给 WSL 门禁），所以两边的 `release --gpu` 都可用。
直接 `release` 只在宿主 ABI 能加载公共 bundle 时自动运行该矩阵，否则打印提示并继续。
该矩阵会加载公共
bundle，宿主需提供它们要求的 glibc/libstdc++ 版本（例如 Ubuntu 24.04 或 NVIDIA
PyTorch 容器）。构建 Ubuntu 22.04 安装包不受影响，但在 22.04 上运行该矩阵可能因
`GLIBCXX`/`GLIBC` 版本不足而失败。

Windows 上直接运行 `python scripts/test.py release` 会先在 WSL 跑 Linux 门禁/打包
（生成 `dist/go`），再执行本机 `windows` 打包 target；`--target windows` 是只跑本机
打包的显式写法。它构建真实桌面客户端与 Inno Setup 安装包，校验文件名、PE/版本元数据、
输入校验和，然后真实安装并比对已安装 payload 的哈希；release target 总是传
`-InstallSmoke`，因此必须在管理员 shell 中运行。Windows 发布机缺少可用 WSL 时是硬失败，
不会静默跳过 Linux；运行器优先使用已安装的 `Ubuntu-24.04`，其次
`Ubuntu-22.04`（也可用 `FLASHCLI_WSL_DISTRO` 指向其他发行版）。Ubuntu 24.04 同时满足
GPU scheduler 矩阵的 ABI（glibc 2.39 / GLIBCXX 3.4.32+），因此可在其中运行
`release --gpu`。

`scripts/release_go.sh --upload` 只有在标记与当前 HEAD 完全匹配，且
`heavy=true`、`network=true`、`strict=true`、`skipped=0` 时才允许发布。
`FLASHCLI_SKIP_E2E_GATE=1` 仅用于流水线测试，真实发布绝不使用。

## 4. 发布顺序

1. **在 `dev` 升版本**（§2）并提交。
2. **在 `dev` 检查实时 FlashHub index 契约**（只读 index JSON，几 KiB）：

   ```bash
   bash scripts/test.sh flashhub
   ```

3. **在 `dev` tip 跑完整门禁**（§3），标记必须对应该 commit。门禁未绿不得移动
   `main`、打 tag 或发布。
4. **将 `main` fast-forward 到已验证的 `dev` 提交**
   （`git switch main && git merge --ff-only dev`）。需要维护者明确批准；
   不要 squash，不要生成 merge commit，未批准不得推送 `main`。
5. **在 `main` 构建并验证各平台安装包。**

   Linux 上直接 `bash scripts/test.sh release` 会一次跑完整门禁和两个 Linux 打包
   target。若门禁已在同一 commit 通过，可收窄为只打包：

   Linux 安装包必须在 Ubuntu 22.04 基线上构建。先构建并检查 amd64 包，再交叉
   构建 arm64 的 UI/headless/embed 包：

   ```bash
   bash scripts/test.sh release --target linux
   bash scripts/test.sh release --target linux-arm64
   ```

   这些 target 会写入 `dist/linux-package.json` 和
   `dist/linux-package-arm64.json`。amd64 target（root）会真实安装 headless/UI
   `.deb`，检查 `systemctl is-active` 与 `/health`，并记录 `install_smoke=true`；
   这是 release target 的强制步骤。arm64 交叉包无法在 amd64 主机安装，只记录包检查。

   Windows 打包在 Windows 主机运行。直接 `release` 会先在 WSL 跑 Linux 门禁/包，再跑
   本机 Windows 包；下面的显式写法用于 Linux 门禁已在同一 commit 通过时：

   ```powershell
   python scripts/test.py release --target windows
   ```

   该 target 构建真实桌面客户端与 Inno Setup 安装包，并校验文件名、PE/版本元数据
   与内嵌输入校验和。它需要 `dist/go`、`cargo` 和 Inno Setup 6。如果门禁是在独立的
   `dev` worktree 中跑的，先在 `main` 上执行 `bash scripts/build_go.sh`，让本 worktree
   也有 `dist/go`；`release_go.sh` 最终仍会从源码重建发布资产。在管理员 shell 中运行
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -InstallSmoke`
   （UI）和
   `powershell -ExecutionPolicy Bypass -File tests/release/windows_package.ps1 -ServerOnly -InstallSmoke`
   （headless）会真实安装、比对 payload 哈希并记录 `install_smoke`。产物与
   `dist/windows-package.json` / `dist/windows-server-package.json` 证据才是上传对象；
   `release_go.sh --upload` 会拒绝缺失、不匹配或未做安装验证的证据。

   两个主机各自构建完成后，合并为一个版本目录（Go 二进制 + Linux/Windows
   安装包 + 证据）：

   ```bash
   bash scripts/build_release.sh --collect-only
   # dist/release/v<version>/  （含 release.json 与 sha256sums.txt）
   ```

   若手工重建某个产物，必须重跑对应 target，确保证据与新哈希一致
   （`FLASHCLI_WINDOWS_EVIDENCE` / `FLASHCLI_LINUX_EVIDENCE` 可覆盖证据路径）。
6. **准备 release notes**（§5），以上一个已发布版本为基准。
7. **从 `main` 发布：**

   ```bash
   bash scripts/release_go.sh --upload --auto-assets \
     --stage dist/release/v<version> --notes-file <notes.md>
   ```

   脚本会校验门禁、`main == origin/main` 且干净，在 HEAD 创建/推送 tag，
   自动收集并上传 Go、Linux、Windows 全部资产；GitHub 或 Gitee 任一失败即整体失败。
8. **在干净隔离环境中验证已发布资产：**

   ```bash
   bash scripts/verify_release.sh --version X
   # 验证 Gitee / 国内镜像时加 --mirror
   ```

9. **检查**发布的安装包/包名称与 SHA256，以及两个平台上的
   `flashcli-linux-{amd64,arm64}`、`flashserver-*`、Linux `.deb`/embed 包和
   两个 Windows 安装包是否齐全。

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
- **Feature** 是 `vPREV` 没有的能力；**Fix** 是 `vPREV` 中坏掉、现在修好的行为。
- 去掉内部改动、无可见影响的 refactor、纯测试/文档工作。
- 每条都要能用 diff 或实际运行证明。
- 结尾放 `.../compare/vPREV...vNEW`。

## 6. 资产与命名

| 资产 | 用途 |
|---|---|
| `flashcli-<os>-<arch>` | CLI：pull/run/serve/models/cache/… |
| `flashserver-<os>-<arch>` | 常驻调度器 + 本地控制台 |
| `flashserver-setup-<os>-<arch>` | 安装器后端（Linux systemd、Windows WSL2） |
| `flashserver-agent-<os>-<arch>` | 本地控制面（Linux systemd / Windows WSL） |
| `flashserver-linux-<arch>.deb` | Linux 无 UI 运行时包 |
| `flashcli-desktop-linux-<arch>.deb` | Linux UI + 共享运行时包 |
| `flashcli-desktop-linux-<arch>.tar.gz` | Linux 便携 UI 二进制 + 启动器 + 图标 |
| `flashserver-embed-linux-<arch>.tar.gz` | Linux 宿主内嵌包 |
| `flashserver-embed-windows-amd64.zip` | Windows 宿主内嵌包 |
| `flashcli-server-setup-windows-amd64.exe` | Windows 无 UI 安装器 |
| `flashcli-desktop-setup-windows-amd64.exe` | Windows 桌面安装包 |

- Linux arm64 发布 UI/无 UI 运行时和 embed 包；UI 通过 aarch64 Rust 目标从 amd64 基线交叉构建。
- Windows UI 与 headless 安装包互斥，安装时会阻止另一变体。
- `scripts/build_go.sh` 只构建**发布** Go 资产：Linux amd64/arm64 + Windows setup/agent。
  它不是测试构建。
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
| `dist/e2e-pass.json` 缺失/过期 | 在当前 HEAD 重跑完整门禁。 |
| `main` 不干净或与 `origin/main` 不一致 | 先解决；HEAD 变化后必须重跑门禁。 |
| GitHub 或 Gitee 上传失败 | 脚本会失败；修复凭据后重跑。不要手工修改已发布资产。 |
| Windows 安装包或 Linux 包已上传 | 不要重建；只能在上传前重建。 |
| 发布了坏版本 | 用新版本/新 tag 向前修复；绝不重写或删除已发布历史。 |

## 8. 发布后检查清单

- [ ] 发布 commit 的完整门禁已通过（`heavy=true`、`network=true`、`strict=true`、`skipped=0`）。
- [ ] tag `v<version>` 存在于发布 commit 并已推送。
- [ ] GitHub 和 Gitee 都有完整 Go 资产、Linux `.deb`/embed 包和 Windows 安装包/embed zip。
- [ ] Linux 包由发布 commit 上的 `release --target linux` / `--target linux-arm64` 在 Ubuntu 22.04 构建；`dist/linux-package.json` 和 `dist/linux-package-arm64.json` 的 SHA256 与之一致，并按需记录 `install_smoke`。
- [ ] Windows 安装包由发布 commit 上的 `release --target windows` 生成；
      `dist/windows-package.json` 和 `dist/windows-server-package.json` 的 SHA256
      与之一致并记录 `install_smoke`。
- [ ] `verify_release.sh --version X` 通过（Gitee 加 `--mirror`）。
- [ ] 两个平台的 release notes 符合 §5。
- [ ] 稳定下载链接可访问。
- [ ] 下一个开发周期从更新后的 `dev` 开始。
