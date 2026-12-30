# 共享运行时与控制 Agent

[English](shared_runtime_agent.md) · **简体中文**

宿主应用可以共用一个 `flashserver` 实例，而不是各自内嵌一套运行时。本文定义共享运行时、安装与控制的职责划分，以及本地控制 API。

## 1. 组件

| 组件 | 职责 |
|---|---|
| `flashserver` | 常驻调度器、gateway、管理 API。 |
| `flashcli` | bundle、模型、缓存以及 `run`/`serve` CLI。 |
| `flashserver-setup` | 一次性安装、修复、升级、卸载和 Agent 注册。 |
| `flashserver-agent` | 常驻本地控制面，负责生命周期和状态。 |
| `flashcli-desktop` | 可选 UI 客户端，不安装第二套运行时。 |

安装由 `flashserver-setup` 负责；Agent 是独立的常驻控制面。两者共享服务适配器和运行时布局，但不重复承担安装/升级职责。

## 2. 安装与生命周期划分

- 首次安装：平台安装包/安装器执行 `flashserver-setup install --bin-dir <payload> --agent`，安装运行时、注册 Agent 服务、启动并检查 `/health`。
- 运行时控制：`flashserver-agent` 提供 `ensure`、`start`、`stop`、`restart`、`autostart`、`status`、`events` 和 `logs`。
- `ensure` 让运行时进入可用状态。未安装时，Agent 调用已安装的 `flashserver-setup install`；没有 setup 二进制则返回 `NOT_INSTALLED`。Agent 不重复实现安装。
- setup 子命令：`install`、`repair`、`uninstall`。`repair` 用已安装 payload 重写二进制/服务/配置；更新运行时即安装新版本安装包/安装器，只有 CLI 支持自更新（`flashcli upgrade`）。
- Agent 不卸载自己；卸载始终由 `flashserver-setup` 执行。
- Agent 的 Linux 适配器通过 `systemctl` 操作；桌面端优先使用该控制 API（不需要 polkit 授权），仅在 Agent 不可用时回退到 `systemctl`/`pkexec`。Windows 上 native 与 WSL 运行时都由 Agent 管理。
- Windows 上 Agent 是按用户登录包装脚本（native 为 HKCU Run 登录项，WSL 为 ONLOGON 任务），不是机器级服务：WSL 发行版按用户注册，SYSTEM 服务无法启动当前用户的运行时。包装脚本会监督 Agent：进程退出或连续 `/health` 失败时重启。每个控制端点由一个进程锁保证只有一个 Agent；第二个 Agent 会退出而不是覆盖 `control.json`。

## 3. 控制 API

Agent 写入 loopback 端点文件，并提供 JSON + SSE：

```text
GET  /health                        （免鉴权存活检查，不读取服务状态）
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop           body 可选：{"close_wsl":true|false}
POST /v1/runtime/restart
GET  /v1/runtime/refresh-device-id   （预览：{"changed":bool}，只读）
POST /v1/runtime/refresh-device-id   （应用派生 ID；未变化时跳过重启）
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`/health` 只返回 `{status, schema, version, pid}`，不调用 systemd；桌面端或 systemd watchdog 无需读取 token 即可发现卡死的 Agent。`autostart` 只切换开机启动，不启动或停止正在运行的服务；适配器无法报告时 `status.autostart` 会省略。`GET /v1/runtime/refresh-device-id` 将只读预览委托给 setup（`refresh-device-id --preview`）并返回派生 ID 是否与当前不同。`POST /v1/runtime/refresh-device-id` 通过已安装的 setup 二进制执行显式刷新（`refresh-device-id --yes`，agent-managed）；setup 报告未变化时 Agent 跳过运行时重启，否则只重启运行时适配器。Windows+WSL 刷新发生变化时会重写 unit 环境变量并 reload systemd，再由适配器重启 `flashserver.service`，不重启 WSL 发行版。原 `/v1/runtime/reset-device-id` 路径已移除并返回 `404`。

Windows 上 `stop` 总是停止 systemd unit 并结束 `sleep infinity` keepalive；`{"close_wsl":true}` 会在确认服务已停止后额外终止 WSL 发行版（否则后续 systemctl 探测会把发行版重新拉起）。Linux 上 `close_wsl` 为空操作。

`ensure` 在 Agent 配置了 setup 二进制时，会通过 `flashserver-setup` 安装缺失的运行时，然后启动并等待 `/health`；没有 setup 二进制则返回 `NOT_INSTALLED`，宿主需先运行一次平台安装包。当 setup 以退出码 **3** 结束（Windows 需要重启才能完成 WSL2 启用）时，操作返回 `REBOOT_REQUIRED`，状态为 `reboot_required`，直到运行时恢复健康；宿主应提示用户重启后重试，而不是按安装失败处理。

在原生 Windows 上，Agent 驱动的 `ensure` 会以 `--agent-managed` 调用 setup：setup 安装或更新运行时后返回，不安装或替换正在运行的 Agent 包装脚本；随后由 Agent 启动 daemon 并等待 `/health`。Windows 在复用或终止 PID 文件记录的进程前，原生适配器和 setup 会校验其可执行文件路径仍匹配预期的 flashserver/Agent 二进制；被复用的 PID 会按陈旧记录清除，不会被终止。

状态：

```text
absent / installing / starting / ready / stopping / stopped
failed / reboot_required / incompatible
```

`status` 包含 `service_installed`、`service_active`、`health`、`autostart`（已知时）、`runtime_version`、`min_compatible`、`compatible`，以及可选的 `progress` 快照。

Linux 上 Agent unit 使用 `Type=notify` + `WatchdogSec=30` + `Restart=always`：控制文件和监听就绪后发送 `READY=1`，之后每 10 秒发送 `WATCHDOG=1`。Agent 卡死时停止心跳，systemd 会杀掉并重启它，而不是留下一个半死的控制面。Windows 的登录包装脚本每 10 秒探测 `/health`，连续失败 6 次（约 1 分钟）后重启；进程退出时仍立即重启。

`GET /v1/runtime/events` 输出三类 SSE 事件：

```text
event: status     data: {"type":"status","status":{...}}
event: progress   data: {"type":"progress","progress":{...}}
event: heartbeat  data: {"type":"heartbeat","status":{...}}
```

进度结构为 `{schema, phase, percent, message, version, seq, updated_at}`，`percent` 为 0-100。稳定阶段：`preparing`、`downloading`、`verifying`、`installing`、`starting`、`checking_health`、`compatible`、`repairing`、`upgrading_agent`、`negotiating`、`done`、`failed`。心跳是真实事件（默认 15s），不是 SSE 注释，客户端可据此区分空闲运行时与 Agent 失联。当前快照也可通过 `status.progress` 获取。

版本兼容是显式契约：

- `status.version` 是 Agent 构建版本；`status.runtime_version` 来自运行时 `/health`。
- `status.min_compatible` 是 Agent 可配对的最旧运行时，`status.compatible` 是协商结果。过旧运行时报告为 `incompatible`，宿主必须拒绝使用。
- 低于 `min_compatible` 的升级始终拒绝，即使 `allow_downgrade` 为真。
- 变更操作使用跨进程锁：Linux 为 `FLASHCLI_HOME/runtime.lock`；Windows 为宿主状态目录下的 `runtime.lock`（`%FLASHCLI_HOME%`，默认 `%USERPROFILE%\.flashcli`），因为 setup 的 `--home` 是 WSL 路径。原生 Windows 的 setup 服务控制委托给 Agent API，由 Agent 持锁。setup 与 Agent 不会并发安装/升级/启停；第二个调用方会等待锁，若持有者在调用方超时前未完成则返回 `BUSY`/`TIMEOUT`。

第一版传输为 loopback HTTP + SSE，并使用每个 Agent 独立的 token。后续可增加 Unix socket 或 Windows named pipe 适配器，不改变控制契约。

## 4. 共享运行时布局

Linux：

```text
/usr/lib/flashserver/                 打包 payload
/usr/bin/flashserver
/usr/bin/flashserver-agent
/usr/bin/flashserver-setup
/usr/local/share/flashcli/            内置 flashcli-bundle wheel
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       共享 FLASHCLI_HOME
/run/flashcli/control.json            Agent 端点 + token
```

Windows 原生（默认、当前用户）：

```text
%LOCALAPPDATA%\Programs\flashcli-server\  flashserver.exe、payload\、全新安装的数据（models\、runtimes\、lib\、logs\）
%LOCALAPPDATA%\flashcli-desktop\          config.json、api-url.txt、settings.json、agent\
%LOCALAPPDATA%\flashcli-desktop\agent\    flashserver-agent.exe、control.json、logs\、脚本
%USERPROFILE%\.flashcli\                  旧版原生 server home；升级继承，不迁移
HKCU\Software\Microsoft\Windows\CurrentVersion\Run\flashserver-agent
                                         隐藏的 wscript.exe 登录包装脚本
```

原生 Agent 在 kill-on-close Job Object 中持有每用户唯一 `flashserver.exe`，并在登录时读取独立的自启动标记。Windows + WSL 形态则使用共享 WSL 发行版（`flashserver_ubuntu`，或已有 `/etc/flashserver/config.json` 的旧 `Ubuntu`）、`flashserver-wsl` 登录任务，按用户存放状态到 `%LOCALAPPDATA%\flashcli-desktop`（Agent 端点为 `agent\control.json`）。

## 5. 安装包

最终用户安装包：

```text
flashcli-desktop-linux-<arch>.deb            桌面客户端 + 共享运行时
flashcli-desktop-setup-windows-amd64.exe     桌面客户端 + 原生 Windows 运行时（默认）
flashcli-desktop-setup-windows-wsl-amd64.exe 桌面客户端 + Windows + WSL 运行时
flashcli-linux-<arch>                        CLI 二进制
flashcli-windows-amd64.exe                   独立 CLI 二进制
flashcli_bundle-<version>-py3-none-any.whl   独立 CLI 的 bundle wheel
```

宿主内嵌包：

```text
flashserver-embed-linux-<arch>.tar.gz
flashserver-embed-windows-amd64.zip
```

宿主安装器运行一次内置的 `flashserver-setup`，之后使用 Agent API。可选 UI 只是客户端组件，不会安装第二套服务。

## 6. 安全与范围

- Agent 只绑定 loopback。启动时 `--listen` 拒绝 `0.0.0.0`、`[::]` 和非 loopback 地址。
- 使用 256 位随机 token，每次 Agent 启动重新生成（显式 `--token` 除外）。非 loopback `Origin` 的请求会被拒绝，网页无法驱动控制面。
- 端点文件包含 URL 和 bearer token。默认 `0640`；Linux 安装包创建 `flashcli` 组并把管理员用户加入该组，桌面端无需全局可读即可读取 token。`0600` 可用于仅限 root，仅受信任的单用户主机可使用 `0644`。组/全局可写模式会被拒绝。组成员关系只对新会话生效，因此新安装会提示用户注销后重新登录一次。
- Windows 上文件继承按用户的 `%LOCALAPPDATA%` ACL。
- 桌面端必须把端点文件当作缓存：每次操作重新读取；连接失败或 `401` 后短暂重读重试（Agent 重启会换随机端口和 token）；Agent 持续不可用时回退到平台服务命令。
- 只接受固定操作，不接受任意命令或路径。
- 数据访问由文件所有者发起：本机 Linux 桌面以登录用户身份用 `setfacl` 把 POSIX ACL 授权给 `flashserver` 账户；daemon 从不修改权限，只通过仅 loopback 的 `/api/v1/access/*` 报告实际访问能力。Agent 不提供授权操作；远程客户端改用上传文件。
- Linux 共享范围为整机；Windows 因 WSL 按用户注册，共享范围为当前用户。
- 私有实例、远程 UI、RPM/AppImage 桌面包和 macOS 不在本期范围。
