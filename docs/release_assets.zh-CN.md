# 发布资产

<p align="right"><a href="release_assets.md">English</a> · <strong>简体中文</strong></p>

本文列出发布的安装包和运行时资产。发布门禁、版本号与发布规则仍以
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) 为准。

## 1. 最终用户安装包

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows | 桌面 UI + 共享 WSL 运行时 + 控制 Agent |
| `flashcli-server-setup-windows-amd64.exe` | Windows | 无 UI 共享 WSL 运行时 + 控制 Agent |
| `flashcli-desktop-linux-amd64.deb` | Linux amd64 | 桌面 UI + 共享运行时 + 控制 Agent |
| `flashserver-linux-amd64.deb` | Linux amd64 | 无 UI 共享运行时 + 控制 Agent |
| `flashserver-linux-arm64.deb` | Linux arm64 | 无 UI 共享运行时 + 控制 Agent |
| `flashcli-desktop-linux-arm64.deb` | Linux arm64 | 桌面 UI + 共享运行时 + 控制 Agent（交叉构建） |
| `flashcli-desktop-linux-amd64.tar.gz` | Linux amd64 | 便携 UI 二进制 + 启动项 + 图标 |
| `flashcli-desktop-linux-arm64.tar.gz` | Linux arm64 | 便携 UI 二进制 + 启动项 + 图标（交叉构建） |

Windows UI 与 headless 安装包互斥，安装器会阻止另一变体；Linux UI 与 headless 包通过 Conflicts 互斥。两个变体使用相同的运行时状态和服务名。arm64 UI 包从 amd64 主机交叉构建。

## 2. 宿主内嵌包

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashserver-embed-linux-amd64.tar.gz` | Linux amd64 | setup、payload、bundle wheel、可选 UI |
| `flashserver-embed-linux-arm64.tar.gz` | Linux arm64 | setup、payload、bundle wheel、可选 UI |
| `flashserver-embed-windows-amd64.zip` | Windows | setup、Linux payload、Windows Agent、bundle wheel、可选 UI |

宿主安装器运行一次内置的 `flashserver-setup`，之后使用 `flashserver-agent` 控制 API。可选 UI 只是客户端组件，不安装第二套运行时。

## 3. 控制二进制

| 资产 | 平台 | 用途 |
|---|---|---|
| `flashserver-agent-linux-amd64` | Linux amd64 | 本地控制面 |
| `flashserver-agent-linux-arm64` | Linux arm64 | 本地控制面 |
| `flashserver-agent-windows-amd64.exe` | Windows | Windows 控制面 |
| `flashserver-setup-linux-amd64` | Linux amd64 | 一次性安装器 |
| `flashserver-setup-linux-arm64` | Linux arm64 | 一次性安装器 |
| `flashserver-setup-windows-amd64.exe` | Windows | 一次性安装器（独立文件；发布 Windows UI/headless 安装包时也会打包在内） |

## 4. 构建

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

默认输出为 `dist/release/v<version>/`，包含所选全部资产、`evidence/`、
`release.json`，以及覆盖所有根级资产的 `sha256sums.txt`。`--all` 在缺少任一
平台资产时会失败；只有明确只发布子集时才使用部分选择器或 `--allow-partial`。

发布完整 release 前先跑统一安装冒烟（先 Windows、后 Linux）：它会构建测试包、
安装两个变体，全部成功后才组装 `dist/release/v<version>/`；任一步失败都会在生成
最终目录前停止：

```powershell
powershell -ExecutionPolicy Bypass -File scripts/test_install_smoke.ps1
```

脚本会为 Windows Inno 安装包自动提权，并使用 WSL（Ubuntu-22.04 构建发行版提供
安装包基线，`flashserver_test_ubuntu24` 做隔离的 Linux 冒烟）。构建发行版必须存在；
请创建/导入它，或传 `-BuildDistro`。只有明确发布部分包时才使用
`-SkipWindows` 或 `-SkipLinux`。统一 `release` target 已对原生包强制传
`--install-smoke` / `-InstallSmoke`；这个脚本额外按顺序验证两个变体。

Linux UI 必须在 Ubuntu 22.04 基线上构建；Windows 安装包必须在 Windows
（或通过 WSL 调用 `powershell.exe`）构建。Windows 安装包内置 amd64 Linux
payload 和 Windows Agent。底层的 `build_go.sh`、`build_linux_package.sh`、
`build_windows_package.ps1` 仍可用于调试；`build_release.sh` 会调用对应的
`tests/release/*` 脚本（含原生安装冒烟），因此同时生成 §5 的证据。

## 5. 证据与上传

- Linux amd64：`tests/release/linux_package.sh` 生成 `dist/linux-package.json`。
- Linux arm64：`tests/release/linux_package.sh --all --arch arm64` 生成
  `dist/linux-package-arm64.json`。
- Windows UI：`dist/windows-package.json`（含 embed zip 的哈希）。
- Windows headless：`dist/windows-server-package.json`。

`release_go.sh` 接收资产，并在上传时拒绝缺失、不匹配或缺少安装冒烟的证据。
可以直接上传统一目录：

```bash
bash scripts/release_go.sh --upload --auto-assets \
  --stage dist/release/v<version>
```

调试或一次性上传仍支持显式的 `--linux-package` / `--windows-*` 参数。

## 6. 验证

- 用 `sha256sums.txt` 校验每个资产的 SHA256。
- 在干净机器上安装两个变体，确认 `/health` 和控制端点。
- 确认宿主内嵌包可以复用已有共享运行时。
- 确认 UI 与 headless 变体不会同时运行两套服务。
