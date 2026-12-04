# 发布资产

<p align="right"><a href="release_assets.md">English</a> · <strong>简体中文</strong></p>

本文列出发布的安装包和运行时资产。发布门禁、版本号与发布规则仍以
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) 为准。

## 1. 最终用户安装包

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe` | Windows | 桌面 UI + 共享 WSL 运行时 + 控制 Agent |
| `flashcli-server-setup-windows-amd64.exe` | Windows | 无 UI 共享 WSL 运行时 + 控制 Agent |
| `flashcli-desktop-linux-amd64.deb` | Linux | 桌面 UI + 共享运行时 + 控制 Agent |
| `flashserver-linux-amd64.deb` | Linux | 无 UI 共享运行时 + 控制 Agent |

Windows UI 与 headless 安装包互斥，安装器会阻止另一变体；Linux UI 与 headless 包通过 Conflicts 互斥。两个变体使用相同的运行时状态和服务名。Linux UI 与 headless 通过 Conflicts 互斥。arm64 UI 包从 amd64 主机交叉构建。

## 2. 宿主内嵌包

| 资产 | 平台 | 内容 |
|---|---|---|
| `flashserver-embed-linux-amd64.tar.gz` | Linux | setup、payload、bundle wheel、可选 UI |
| `flashserver-embed-windows-amd64.zip` | Windows | setup、Linux payload、bundle wheel、可选 UI |

宿主安装器运行一次内置的 `flashserver-setup`，之后使用 `flashserver-agent` 控制 API。可选 UI 只是客户端组件，不安装第二套运行时。

## 3. 控制二进制

| 资产 | 平台 | 用途 |
|---|---|---|
| `flashserver-agent-linux-amd64` | Linux | 本地控制面 |
| `flashserver-agent-windows-amd64.exe` | Windows | Windows 控制面 |
| `flashserver-setup-linux-amd64` | Linux | 一次性安装器 |
| `flashserver-setup-windows-amd64.exe` | Windows | 一次性安装器 |

## 4. 构建

```bash
# Linux（headless + UI + embed）
bash scripts/build_go.sh
bash scripts/build_linux_package.sh --all

# Linux arm64 UI + 无 UI + embed（从 amd64 主机交叉构建）
bash scripts/build_linux_package.sh --all --arch arm64

# Windows（UI）
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1

# Windows（headless）
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1 -ServerOnly
```

Linux UI 必须在 Ubuntu 22.04 基线上构建。Windows 安装包内置 amd64 Linux payload 和 Windows Agent。

## 5. 证据与上传

- Linux：`tests/release/linux_package.sh` 生成 `dist/linux-package.json`。
- Windows UI：`dist/windows-package.json`。
- Windows headless：`dist/windows-server-package.json`。

`release_go.sh` 接收资产，并在上传时拒绝缺失或过期的证据：

```bash
FLASHCLI_LINUX_EVIDENCE=dist/linux-package.json:dist/linux-package-arm64.json \
  bash scripts/release_go.sh --upload \
  --linux-package dist/linux/flashserver-linux-amd64.deb \
  --linux-package dist/linux/flashcli-desktop-linux-amd64.deb \
  --linux-package dist/linux/flashserver-linux-arm64.deb \
  --linux-package dist/linux/flashserver-embed-linux-amd64.tar.gz \
  --linux-package dist/linux/flashserver-embed-linux-arm64.tar.gz \
  --windows-installer dist/windows/flashcli-desktop-setup-windows-amd64.exe \
  --windows-server-installer dist/windows-server/flashcli-server-setup-windows-amd64.exe \
  --windows-embed dist/windows-embed/flashserver-embed-windows-amd64.zip
```

## 6. 验证

- 用 `sha256sums.txt` 校验每个资产的 SHA256。
- 在干净机器上安装两个变体，确认 `/health` 和控制端点。
- 确认宿主内嵌包可以复用已有共享运行时。
- 确认 UI 与 headless 变体不会同时运行两套服务。
