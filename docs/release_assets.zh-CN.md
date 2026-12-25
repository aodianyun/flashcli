# 发布资产

<p align="right"><a href="release_assets.md">English</a> · <strong>简体中文</strong></p>

本文列出发布的安装包和运行时资产。发布门禁、版本号与发布规则仍以
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) 为准。

## 1. 发布资产

每个 release 只发布以下文件（版本由 tag 表示；CLI 二进制与安装包使用稳定、不带版本号的文件名，bundle wheel 则携带 `flashcli-bundle` 包版本）：

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows（默认） | 桌面 UI + 原生 Windows 运行时 + 控制 Agent（不依赖 WSL，无需管理员） |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL | 桌面 UI + 共享 WSL2 运行时 + 控制 Agent（管理员） |
| `flashcli-desktop-linux-amd64.deb` | Linux amd64 | 桌面 UI + 共享运行时 + 控制 Agent |
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | 桌面 UI + 共享运行时 + 控制 Agent（交叉构建） |
| `flashcli-linux-amd64` | Linux amd64 | CLI（`flashcli`），用于 pull/run/serve/models/cache |
| `flashcli-linux-arm64` | Linux arm64 | CLI（`flashcli`），用于 pull/run/serve/models/cache |
| `flashcli-windows-amd64.exe` | Windows amd64 | 独立 CLI（`flashcli.exe`），用于 pull/run/serve/models/cache |
| `flashcli_bundle-<version>-py3-none-any.whl` | 全平台 | 预构建的纯 Python bundle 协议/infer 包；`<version>` 是 `flashcli-bundle` 包自身版本，与 host 版本无关 |
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | 宿主内嵌包：setup、payload、bundle wheel、UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | 宿主内嵌包：setup、payload、bundle wheel、UI |
| `flashserver-embed-windows-amd64.zip` | Windows | 宿主内嵌包：setup、原生 Windows + Linux（WSL）payload、Agent、bundle wheel、UI |
| `sha256sums.txt` | — | 每个发布资产的 SHA256 |

桌面安装包是最终用户入口，不再提供无 UI 安装包。第三方应用通过
`flashserver-embed-*` 内嵌共享运行时：解压后运行包内的 `flashserver-setup`，
并用 `--bin-dir` 指向其 payload。

每个 release 与独立 CLI 二进制一起发布带版本的 `flashcli_bundle-*.whl`。两个安装脚本
把二进制、wheel 和独立安装标记放进 `<root>/bin`；`flashcli upgrade` 同时替换二进制和
wheel（Windows 通过 `.old` 备份）。wheel 版本来自 `flashcli-bundle/pyproject.toml`，
不是 host 版本，脚本从 `sha256sums.txt` 的 `flashcli_bundle-*.whl` 条目查找。已有
bundle venv 只在 `CACHE_SCHEMA_VERSION` 低于 host 的 `RequiredCacheSchema`（当前 8）
时重装 `flashcli-bundle[infer]`；单纯包版本升级不强制更新。没有 wheel 条目的旧 release
沿用之前的 `install.env` git 源回退；清单列了 wheel 但下载/校验失败会报错。
Windows `native-abi`/`native-exec` bundle lane 会 fail closed。

`flashserver`、`flashserver-agent`、`flashserver-setup` **不再**作为独立二进制发布，
它们位于桌面包和内嵌包内，宿主不会从 release 下载运行时二进制。桌面包和内嵌包
**不再包含 `flashcli` 二进制**：`flashserver` 通过内部 `modelserve` 子命令启动模型进程。
更新运行时即安装新版本安装包；只有独立 CLI 支持自更新（`flashcli upgrade`）。

## 2. 构建

```bash
# 一次生成完整 release 目录：Go + Linux amd64/arm64 + Windows
bash scripts/build_release.sh --all

# 只打部分包（仅在明确只发布子集时使用）
bash scripts/build_release.sh --linux
bash scripts/build_release.sh --windows
bash scripts/build_release.sh --go

# 合并各主机已构建的产物
bash scripts/build_release.sh --collect-only
```

默认输出为 `dist/release/v<version>/`，包含上述发布资产、`evidence/`、
`release.json`，以及 `sha256sums.txt`。`--all` 在缺少任一平台资产时会失败；只有明确
只发布子集时才使用部分选择器或 `--allow-partial`。`build_go.sh` 仍会构建完整运行时
二进制供打包使用，外加独立 Windows CLI（`FLASHCLI_WINDOWS_CLI_TARGETS`，默认
`windows/amd64`），但 `release_go.sh` 只发布上表列出的文件。

发布完整 release 前先跑统一安装冒烟（先 Windows、后 Linux）：它会构建测试包、安装，
全部成功后才组装 `dist/release/v<version>/`；任一步失败都会在生成最终目录前停止：

```powershell
python scripts/test.py install_smoke --with-wsl
```

`--with-wsl` 变体会在 WSL 中追加 Linux 包/安装冒烟（专用的 Ubuntu-22.04 一次性
发行版同时提供安装包基线和隔离的 Linux 冒烟，默认 `flashserver_test_ubuntu22`）；
单独运行 `install_smoke` 只执行当前宿主变体。`--platform` 只适用于 `release`。
该 profile 在 Windows 声明
`admin`（一次性 WSL distro 内为 `root`）；已是管理员时 `test.py` 直接运行，否则仅
一次启动并复用常驻提升 worker。Windows 安装器冒烟仅允许 clean VM：运行 `install_smoke`/`release` 前设置
`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD`。默认验证两种形态：原生安装器使用
无 WSL 的 checkpoint（`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`，默认
`clean-no-wsl-v3`），WSL 安装器使用 WSL-ready checkpoint
（`FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`，默认 `wsl-ready-logon`）。

Linux 桌面包必须在 Ubuntu 22.04 基线上构建；Windows 安装包必须在 Windows
（或通过 WSL 调用 `powershell.exe`）构建。Windows 安装包内置原生 Windows
payload（默认）、WSL payload 和 Windows Agent。底层的 `build_go.sh`、
`build_linux_package.sh`、`build_windows_package.ps1` 仍可用于调试。
`build_release.sh` 只构建/暂存安装包，不运行安装冒烟；请用
`python scripts/test.py install_smoke`（或 `release`）生成 §3 所需的干净安装/启动证据。

## 3. 证据与上传

- Linux amd64：`tests/release/linux_package.sh` 生成 `dist/linux-package.json`。
- Linux arm64：`tests/release/linux_package.sh --all --arch arm64` 生成
  `dist/linux-package-arm64.json`。
- Windows 原生安装器：`dist/windows-package.json`（含 embed zip 哈希与带
  checkpoint/cleanup 证据的 `clean_vm` 块）。
- Windows WSL 安装器：`dist/windows-wsl-package.json`。

`release_go.sh` 接收两种安装器，并在上传时拒绝缺失、不匹配或缺少安装冒烟的证据。
可以直接上传统一目录：

```bash
bash scripts/release_go.sh --upload --no-build --auto-assets \
  --stage dist/release/v<version> --notes-file dist/release-notes.md
```

上传 Gitee 前，脚本会执行附件保留策略：当前 FlashCLI host 版本及至少两个最新的
历史 host 版本保留完整附件；更早的 `vX.Y.Z.YYYYMMDD` 版本只删除附件，保留 tag
与 Release 元数据。`tools-m314dl-*` 等工具镜像 Release 不在清理范围内。
`GITEE_KEEP_RELEASES` 可以提高保留数量，脚本会强制最低保留三个版本。重试上传时，
名称和字节数一致的已有附件会跳过；大小不一致则报错，不覆盖已发布历史。

调试或一次性上传仍支持显式的 `--linux-package` / `--windows-installer` /
`--windows-wsl-installer` / `--windows-embed` 参数。

## 4. 验证

- 用 `sha256sums.txt` 校验每个资产的 SHA256。
- 在干净机器上安装桌面包，确认 `/health` 和控制端点。
- 确认宿主内嵌包可以复用已有共享运行时。
- 确认 `flashcli upgrade` 会一起更新 CLI 二进制、内置 bundle wheel 与安装标记。
