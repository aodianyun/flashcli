# 发布资产

<p align="right"><a href="release_assets.md">English</a> · <strong>简体中文</strong></p>

本文列出发布的安装包和运行时资产。发布门禁、版本号与发布规则仍以
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) 为准。

## 1. 发布资产

每个 release 只发布以下稳定、不带版本号的文件（版本由 tag 表示）：

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows（默认） | 桌面 UI + 原生 Windows 运行时 + 控制 Agent（不依赖 WSL，无需管理员） |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL | 桌面 UI + 共享 WSL2 运行时 + 控制 Agent（管理员） |
| `flashcli-desktop-linux-amd64.deb` | Linux amd64 | 桌面 UI + 共享运行时 + 控制 Agent |
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | 桌面 UI + 共享运行时 + 控制 Agent（交叉构建） |
| `flashcli-linux-amd64` | Linux amd64 | CLI（`flashcli`），用于 pull/run/serve/models/cache |
| `flashcli-linux-arm64` | Linux arm64 | CLI（`flashcli`），用于 pull/run/serve/models/cache |
| `flashcli-windows-amd64.exe` | Windows amd64 | 独立 CLI（`flashcli.exe`），用于 pull/run/serve/models/cache |
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | 宿主内嵌包：setup、payload、bundle wheel、UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | 宿主内嵌包：setup、payload、bundle wheel、UI |
| `flashserver-embed-windows-amd64.zip` | Windows | 宿主内嵌包：setup、原生 Windows + Linux（WSL）payload、Agent、bundle wheel、UI |
| `sha256sums.txt` | — | 每个发布资产的 SHA256 |

桌面安装包是最终用户入口，不再提供无 UI 安装包。第三方应用通过
`flashserver-embed-*` 内嵌共享运行时：解压后运行包内的 `flashserver-setup`，
并用 `--bin-dir` 指向其 payload。

每个 release 都会与 Linux CLI 一同发布 `flashcli-windows-amd64.exe`。Windows 上的
`flashcli upgrade` 会下载该资产、校验 `sha256sums.txt`，通过 `.old` 备份安全替换正在运行的
可执行文件，并在下次启动时清理备份。独立 Windows CLI 按以下顺序获取 `flashcli-bundle[infer]`：
`FLASHCLI_BUNDLE_PIP_SPEC`、本地 checkout、与 `flashcli.exe` 同目录或 `%FLASHCLI_HOME%\lib`
下的预构建 `flashcli_bundle-*.whl`，最后是已配置的 git fallback。桌面安装包和 Windows
embed zip 已在 `payload/` 内附带 wheel；离线使用独立 CLI 时将其解压或复制到 CLI 同目录即可。
Windows `native-abi`/`native-exec` bundle lane 会 fail closed。

`flashserver`、`flashserver-agent`、`flashserver-setup` **不再**作为独立二进制发布，
它们位于桌面包和内嵌包内，宿主不会从 release 下载运行时二进制。更新运行时即安装新
版本安装包；只有 CLI 支持自更新（`flashcli upgrade`）。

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
powershell -ExecutionPolicy Bypass -File scripts/test_install_smoke.ps1
```

脚本使用 WSL 完成 Linux 包/安装冒烟（专用的 Ubuntu-22.04 一次性发行版同时提供
安装包基线和隔离的 Linux 冒烟，默认 `flashserver_test_ubuntu22`）。该发行版必须存在；请创建/导入它，
或传 `-BuildDistro`。只有明确发布部分包时才使用 `-SkipWindows` 或 `-SkipLinux`。
Windows 安装器冒烟仅允许 clean VM：运行 `install_smoke`/`release` 前设置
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

调试或一次性上传仍支持显式的 `--linux-package` / `--windows-installer` /
`--windows-wsl-installer` / `--windows-embed` 参数。

## 4. 验证

- 用 `sha256sums.txt` 校验每个资产的 SHA256。
- 在干净机器上安装桌面包，确认 `/health` 和控制端点。
- 确认宿主内嵌包可以复用已有共享运行时。
- 确认 `flashcli upgrade` 只替换 CLI 二进制。
