# 发布资产

[English](release_assets.md) · **简体中文**

本文列出发布的安装包和运行时资产。发布门禁、版本号与发布规则仍以 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) 为准。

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

桌面安装包是最终用户入口，不再提供无 UI 安装包。第三方应用通过 `flashserver-embed-*` 内嵌共享运行时：解压后运行包内的 `flashserver-setup`，并用 `--bin-dir` 指向其 payload。

每个 release 与独立 CLI 二进制一起发布带版本的 `flashcli_bundle-*.whl`。两个安装脚本把二进制、wheel 和独立安装标记放进 `<root>/bin`；`flashcli upgrade` 同时替换二进制和 wheel（Windows 通过 `.old` 备份）。wheel 版本来自 `flashcli-bundle/pyproject.toml`，不是 host 版本，脚本从 `sha256sums.txt` 的 `flashcli_bundle-*.whl` 条目查找。已有 bundle venv 只在 `CACHE_SCHEMA_VERSION` 低于 host 的 `RequiredCacheSchema`（当前 9）时重装 `flashcli-bundle[infer]`；单纯包版本升级不强制更新。没有 wheel 条目的旧 release 沿用之前的 `install.env` git 源回退；清单列了 wheel 但下载/校验失败会报错。Windows `native-abi`/`native-exec` bundle lane 会 fail closed。

`flashserver`、`flashserver-agent`、`flashserver-setup` **不再**作为独立二进制发布，它们位于桌面包和内嵌包内，宿主不会从 release 下载运行时二进制。桌面包和内嵌包**不再包含 `flashcli` 二进制**：`flashserver` 通过内部 `modelserve` 子命令启动模型进程。更新运行时即安装新版本安装包；只有独立 CLI 支持自更新（`flashcli upgrade`）。

## 2. 构建与隔离

```bash
# 从已验证快照组装完整 dist/release/v<version>/
bash scripts/build_release.sh --collect-only
```

`build_release.sh` 只负责 staging：它按精确 Git tree 与工具链/环境找到最新的完整不可变 artifact 快照，物化私有副本并校验每个文件，然后生成包含上述发布资产、`evidence/`、`release.json` 与 `sha256sums.txt` 的 `dist/release/v<version>/`。它绝不调用编译器、安装器构建脚本或 install smoke。只有明确收集子集时，才与 `--collect-only` 一起使用 `--linux`、`--windows` 或 `--go`。

正式 producer 由 `gate`、`install_smoke` 或 `release` 运行。每次正式 profile 都从唯一的 `git archive` 物化目录开始；成功后冻结到 `artifacts/<git-tree>/<environment-digest>/<manifest-digest>/`。失败/取消会删除工作树，只保留压缩日志。完整 release 先运行 WSL Linux producer，再运行 Windows producer，后者保留已经测过的 Linux 二进制。底层构建脚本仍可按显式输出目录用于开发调试，但不是正式发布路径。

发布完整 release 前先跑统一安装冒烟。组合 release 中先运行 Linux producer、再运行 Windows；单独运行任一 profile 都会建立自己的物化会话和快照：

```powershell
python scripts/test.py install_smoke --with-wsl
```

`--with-wsl` 变体会在 WSL 中追加 Linux 包/安装冒烟（专用的 Ubuntu-22.04 一次性发行版同时提供安装包基线和隔离的 Linux 冒烟，默认 `flashserver_test_ubuntu22`）；单独运行 `install_smoke` 只执行当前宿主变体。`--platform` 只适用于 `release`。WSL 内的 `root` 与宿主机权限层相互独立。Windows 只有安装器和独立 CLI clean-VM 两个步骤声明 `admin`；已是管理员时直接运行且 UAC 为 0，否则这些步骤共享由人工一次 UAC 启动的每工作区 broker，而非管理员 preflight 的 clean-VM 能力探测通过固定的只读 `hyperv-vm-status` workflow 复用该 broker。普通构建、打包步骤、测试、staging 和上传保持普通权限。Windows 安装器冒烟仅允许 clean VM：运行 `install_smoke`/`release` 前设置 `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD`，或让 `test_env_prepare.py` 自动发现唯一匹配的 clean VM（也可传 `--windows-install-smoke-vm NAME`）并把选择保存到 `dist/cache/test-harness.json`；`test_env_check.py` 与 `test_env_prepare.py` 会在任何构建前校验该变量、本地 VM 与 checkpoint。默认验证两种形态：原生安装器使用无 WSL 的 checkpoint（`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`，默认 `clean-no-wsl-v3`），WSL 安装器使用 WSL-ready checkpoint（`FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`，默认 `wsl-ready-logon`）。

Linux 桌面包必须在 Ubuntu 22.04 基线上构建；Windows 安装包必须在 Windows（或通过 WSL 调用 `powershell.exe`）构建。Windows 安装包内置原生 Windows payload（默认）、WSL payload 和 Windows Agent。底层 `build_go.sh`、`build_linux_package.sh`、`build_windows_package.ps1` 仍可按显式输出目录用于调试。`build_release.sh --collect-only` 只暂存已验证快照；请用 `python scripts/test.py install_smoke`（或 `release`）生成 §3 所需的干净安装/启动证据。

## 3. 证据与上传

- Linux amd64：`tests/release/linux_package.sh` 生成 `dist/linux-package.json`。
- Linux arm64：`tests/release/linux_package.sh --all --arch arm64` 生成 `dist/linux-package-arm64.json`。
- Windows 原生安装器：`dist/windows-package.json`（含 embed zip 哈希与带 checkpoint/cleanup 证据的 `clean_vm` 块）。
- Windows WSL 安装器：`dist/windows-wsl-package.json`。

`release_go.sh` 接收两种安装器，并在上传时拒绝缺失、不匹配或缺少安装冒烟的证据。可以直接上传统一目录：

```bash
bash scripts/release_go.sh --upload --no-build --auto-assets \
  --stage dist/release/v<version> --notes-file dist/release-notes.md
```

调试或一次性上传仍支持显式的 `--linux-package` / `--windows-installer` / `--windows-wsl-installer` / `--windows-embed` 参数。

发布自动化把可写 attempt 放在发布缓存的 `work/` 目录。默认位于 `<checkout>/dist/release-cache`，仓库位于非系统盘时大体积物化树和快照不会占用 `C:` 系统盘；`FLASHCLI_RELEASE_CACHE` 可指定其他用户自有目录。成功输出会复制到 `artifacts/<git-tree>/<environment>/<manifest-digest>/` 的不可变快照，并记录大小与 SHA-256；消费方只能物化自己的副本，不能写快照。成功会话立即删除，失败会话只保留显式申请且有时间上限的调试状态，死亡进程的遗留目录在下一次运行时清理。Artifact GC 只保留当前发布及最新已发布版本引用的 tree/set，紧凑 manifest 长期保存在 `catalog/`。

Gitee 上传在创建当前 Release 前执行动态保留。它读取 GitHub release 清单、解析每版 checksum manifest，并验证名称、大小与实际远端附件哈希（按附件身份缓存）。当前版本和最新两个完整历史 FlashCLI host 版本受保护；受保护窗口之外的不完整历史 host Release 始终删除，即使配额允许也不保留，并且永不进入受保护窗口。配置配额（默认 1 GiB，预留 32 MiB）足够时保留额外完整历史版本，不足时从受保护窗口之外最旧的完整版本开始删除对应 Gitee Release 与 tag。`tools-m314dl-*` 等工具镜像计入配额但绝不删除。容量不足以容纳受保护集合、当前资产和工具镜像时，在删除受保护版本或上传当前版本前失败。`GITEE_QUOTA_BYTES` 与 `GITEE_QUOTA_SAFETY_BYTES` 可配置容量。两端 annotated tag 通过 Git ref 同步与校验（Gitee API 不提供删除 tag 的接口），扩展 Release 前校验 tag 目标、notes 与元数据，retention 清理可重入并处理受保护窗口之外的孤立 host tag。重试会规范化 provider 的摘要前缀，在名称、大小和实际哈希一致时续传缺失资产，冲突则停止且绝不覆盖。正式上传必须同时具备 GitHub 与 Gitee 凭据，缺任一方均返回非零；`--allow-single-host` 仅用于调试。幂等的读取/下载在有限 HTTP 退避下重试；写请求通过重跑发布来对账，而不是盲目重复 POST；校验失败（包括瞬时 checksum 下载失败和重复附件名）会 fail closed 且不删除任何 Release；上传结束后会核对两个 host 当前 release 的完整资产集合与实际哈希。

## 4. 验证

- 用 `sha256sums.txt` 校验每个资产的 SHA256。
- 在干净机器上安装桌面包，确认 `/health` 和控制端点。
- 确认宿主内嵌包可以复用已有共享运行时。
- 确认 `flashcli upgrade` 会一起更新 CLI 二进制、内置 bundle wheel 与安装标记。
