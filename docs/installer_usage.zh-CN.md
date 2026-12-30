# 安装包使用说明

[English](installer_usage.md) · **简体中文**

本文说明共享运行时、桌面 UI 和宿主内嵌包的用户安装场景。

## 1. Windows 桌面端

发布两个相互独立的 Windows 安装器：

| 安装器 | 运行时 | 权限 |
|---|---|---|
| `flashcli-desktop-setup-windows-amd64.exe`（默认） | 原生 Windows 运行时；不依赖 WSL | 当前用户；默认安装到 `%LOCALAPPDATA%\Programs\flashcli-server` 时无需管理员权限 |
| `flashcli-desktop-setup-windows-wsl-amd64.exe` | Windows + WSL2（`flashserver_ubuntu` 发行版、systemd） | 管理员（需要启用/准备 WSL2） |

两者都安装桌面客户端、共享运行时和控制 Agent，**不再附带 `flashcli` 命令行程序**：`flashserver` 通过内部 `flashserver modelserve` 入口启动模型子进程。原生安装器直接以 Windows 进程运行 `flashserver`，加载 Windows Python bundle（`.pyd`），并在当前用户的 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 登录项中注册隐藏的 `wscript.exe` 包装脚本。`ONLOGON` 计划任务需要管理员权限；当前用户的 Run 登录项无需提权，在用户登录后启动。`flashserver` 的开机启动是独立设置，Agent 登录后只在该设置开启时才启动它。原生安装器不会探测、调用或依赖 WSL。桌面客户端在原生模式下隐藏 WSL 专属设置。

两种形态使用独立的安装器标识，不能共存。已安装其中一种时，另一种安装器会先提示卸载旧版本，并可选择一并清理旧数据。直接调用 `flashserver-setup` CLI 时也执行同样的安装/修复互斥检查。另一种形态的卸载器按其自身权限运行：从已提权的 WSL 安装器启动 native 卸载器时保持非提权；从 native 安装器启动 WSL 卸载器时请求提权。卸载始终移除运行时二进制/配置、Agent 状态和登录项；模型缓存、其余客户端设置、WSL 归属/恢复状态和日志默认保留，除非选择对应清理项。静默卸载保留这些用户数据。原生安装器尊重用户选择的安装目录。当 Windows+WSL 安装器检测到 Windows 主机存在 Intel GPU 时，会在 FlashServer 专用 WSL 发行版内预置并验证 Intel GPU compute 与 SYCL 运行环境（需要网络及较新的 Windows Intel 显卡驱动/WSL；不会修改用户自己的 WSL 发行版）。

静默安装：

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
flashcli-desktop-setup-windows-wsl-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

不再提供无 UI 的 Windows 安装器。全新原生安装的数据目录默认就是程序目录 `%LOCALAPPDATA%\Programs\flashcli-server`；从旧原生版本升级时继承原有 home（通常是 `%USERPROFILE%\.flashcli`），不迁移、不删除旧数据。只需要运行时的宿主应用请使用 `flashserver-embed-windows-amd64.zip`（§3）；其 payload 同时包含原生 Windows 与 Linux（WSL）二进制。

## 2. Linux 桌面端

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# 或下载并安装最新 release：
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

安装桌面客户端并确保共享运行时：程序位于 `/usr/bin`、支持文件位于 `/usr/lib/flashserver`、数据位于 `/var/lib/flashserver/.flashcli`（服务账户 `flashserver`）。安装包不再附带或暴露 `flashcli` 命令，模型子进程由 `flashserver modelserve` 提供。安装后从应用菜单打开 **flashcli Desktop**。

不再提供无 UI 的 `.deb`。宿主应用请使用 `flashserver-embed-linux-<arch>.tar.gz`（§3）。

## 3. 宿主应用内嵌

解压平台内嵌包并运行一次 setup：

```bash
sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent \
  --agent-control-file-mode 0640 --agent-control-file-group flashcli
```

```powershell
# 原生 Windows（默认，不依赖 WSL）
.\flashserver-setup.exe --backend native --bin-dir .\payload --agent
# Windows + WSL 形态
.\flashserver-setup.exe --backend wsl --bin-dir .\payload --agent
```

payload 不含 `flashcli` 二进制。读取控制端点，然后使用 Agent API：

```text
/run/flashcli/control.json                    Linux（0640，组 flashcli）
%LOCALAPPDATA%\flashcli-desktop\agent\control.json   Windows
```

端点文件包含 bearer token，应保持组可读而不是全局可读。组成员关系对新会话生效。

可选 `ui/` 目录只是客户端组件，不会安装第二套运行时。

## 4. 控制 API

```text
GET  /health                        （免鉴权存活检查）
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
GET  /v1/runtime/refresh-device-id   （预览：{"changed":bool}，只读）
POST /v1/runtime/refresh-device-id   （应用派生 ID；未变化时全部跳过）
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

使用控制端点文件中的 token。端点只绑定 loopback。`GET /v1/runtime/refresh-device-id` 预览按当前环境派生的 ID 是否与已存储 ID 不同且不修改状态；`POST /v1/runtime/refresh-device-id` 通过平台 setup 程序应用。派生值相同时应用跳过文件/unit 写入、alias 缓存清理和运行时重启；不同时只重启运行时（Windows+WSL 重写 unit 环境变量并重启 `flashserver.service`，不重启 WSL 发行版）。桌面端先预览，仅在 ID 将变化时显示注意事项，用户确认后再调用应用。原 `/v1/runtime/reset-device-id` 路径已移除并返回 `404`。Windows+WSL 形态的 `POST /v1/runtime/stop` 还接受 `{"close_wsl":true}`，在确认服务停止后终止 WSL 发行版；原生 Windows 后端忽略该参数，并且不会调用 WSL。

## 5. 升级与卸载

- 更新运行时即安装新版本的安装包/安装器。Windows 全新安装的数据在 `%LOCALAPPDATA%\Programs\flashcli-server`，旧版升级继承原 home（通常是 `%USERPROFILE%\.flashcli`），不移动；Linux 数据保持在 `/var/lib/flashserver/.flashcli`。Windows+WSL 在安装/修复/升级且检测到 Intel GPU 时会重新执行幂等的客户机 Intel GPU 运行环境检查/预置。
- 就地修复：用包内 payload 执行 `flashserver-setup repair`（`--bin-dir`）。
- 设备身份跨升级/修复持久化：Windows 为 `%LOCALAPPDATA%\flashcli-desktop\device-id`（与 Windows 管理的 WSL 注入共用），Linux 为 `$FLASHCLI_HOME/flashserver/device-id`。硬件/驱动/运行时变化不会更换它。需要显式执行 `flashserver-setup refresh-device-id --yes` 刷新（`--preview` 只计算派生候选值、不修改任何状态）：当前环境派生的 ID 与已存储一致时跳过全部操作且不重启；不同时才更新文件/unit（Windows+WSL 只更新 unit 环境变量并重启 `flashserver.service`，不重启 WSL 发行版）并产生新的 FlashHub 设备身份，旧模型缓存会进入旧设备缓存，需重新 preload/resync。purge 模型/数据会删除身份文件，普通卸载保留。
- 独立 CLI 通过 `flashcli upgrade` 自更新，同时替换自身安装目录中的 `flashcli_bundle` wheel。`flashserver-setup` 不再提供 `upgrade`/`upgrade-agent` 命令，Agent 也没有升级端点。
- Linux：`apt remove` 保留模型；`apt purge` 会删除配置和 `/var/lib/flashserver`（模型与权重）。需要保留共享缓存时用 `remove`；手动安装用 `flashserver-setup --uninstall --purge-models` 明确删除数据。
- Windows：卸载器提供模型缓存和设置清理选项；WSL 形态额外提供发行版清理。安装器管理的运行时不再包含 CLI。原生形态始终移除 `HKCU\...\Run` 登录项、Agent 状态、配置和本地开机启动标记，但保留 setup/Agent 日志以及 WSL 归属/恢复状态。其他应用可能仍在使用共享模型时请保留。

## 6. 独立 CLI（Windows 与 Linux）

唯一面向用户的 `flashcli` 产品通过统一入口安装：

```powershell
irm https://cli.flashhub.top/flashcli/install | iex
```

```sh
curl -fsSL https://cli.flashhub.top/flashcli/install | sh
```

GitHub 访问较慢时使用镜像模式。Linux 使用 `--mirror`（或 `FLASHCLI_USE_MIRROR=1`）；Windows 的 `install.ps1` 支持 `-Mirror` / `-Gitee` 或环境变量 `FLASHCLI_USE_MIRROR=1`/`true`/`yes`/`on`，显式 `-Github` 优先于环境变量。镜像模式从 Gitee 下载、写入 `mirror.env`，并为后续 bundle 准备启用国内 pip/HF/Git 镜像源。

```powershell
$env:FLASHCLI_USE_MIRROR='1'; irm https://cli.flashhub.top/flashcli/install | iex
```

```sh
curl -fsSL https://cli.flashhub.top/flashcli/install | sh -s -- --mirror
```

它与 flashserver/desktop 完全独立：一个根目录包含 `bin/`（二进制、bundle wheel、安装标记）和数据，可用 `-InstallDir`/`-HomeDir`（Windows）或 `--dir`/`--home`（Linux）覆盖；Windows 默认根目录 `%LOCALAPPDATA%\flashcli`，Linux 默认 `~/.flashcli`。只有独立 CLI 会加入 PATH。`flashcli uninstall` 删除程序、保留数据；`flashcli purge` 同时删除全部数据。两者默认要求输入 `y` 确认，非交互脚本必须传 `-y`/`--yes`。Linux 安装脚本不删除旧桌面包残留的 `/usr/bin/flashcli`。release 没有 `flashcli_bundle` wheel 时回退旧的 `install.env` git 源；清单中列了 wheel 但下载/校验失败则直接报错。

WSL 同样不再附带 `flashcli`：程序与 Linux flashserver 包一致放在 `/usr/bin`、支持文件在 `/usr/lib/flashserver`，全新安装数据在 `/var/lib/flashserver/.flashcli`，默认以 root 运行；旧 WSL 安装继承原有 home（如 `/root/.flashcli`）。

## 7. 就绪语义

只有运行时已安装、服务正在运行且 `/health` 成功时，安装器才报告就绪。模型 bundle 和 weights 在首次使用时下载，不属于安装器就绪条件。
