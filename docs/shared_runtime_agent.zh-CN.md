# 共享运行时与控制 Agent

<p align="right"><a href="shared_runtime_agent.md">English</a> · <strong>简体中文</strong></p>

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

- 首次安装：`flashserver-setup --agent`（或 `flashserver-setup install`）安装运行时、注册 Agent 服务、启动并检查 `/health`。
- 运行时控制：`flashserver-agent` 提供 `ensure`、`start`、`stop`、`restart`、`status`、`events`、`logs` 和 `upgrade`。
- `ensure` 让运行时进入可用状态。未安装时，Agent 调用已安装的 `flashserver-setup install`；没有 setup 二进制则返回 `NOT_INSTALLED`。Agent 不重复实现安装。
- `upgrade` 让 Agent 安装目标运行时版本。Agent 调用 `flashserver-setup upgrade` 并上报进度，但不替换自己。
- setup 子命令：`install`、`repair`、`upgrade`、`upgrade-agent`、`uninstall`。`repair` 用已安装 payload 重写二进制/服务/配置；`upgrade-agent` 只更新 Agent 二进制/单元并重启。
- Agent 不卸载自己；卸载始终由 `flashserver-setup` 执行。
- Agent 的 Linux 适配器通过 `systemctl` 操作；Linux 第一方客户端使用同一控制 API（桌面端也是调用 `systemctl`）。
- Windows 上 Agent 是按用户的登录任务，不是机器级服务：WSL 发行版按用户注册，
  SYSTEM 服务无法启动当前用户的运行时。包装脚本会在 Agent 退出后自动重启。

## 3. 控制 API

Agent 写入 loopback 端点文件，并提供 JSON + SSE：

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
POST /v1/runtime/upgrade   {"version":"<release|latest>","allow_downgrade":false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`ensure` 在 Agent 配置了 setup 二进制时，会通过 `flashserver-setup` 安装缺失的运行时，然后启动并等待 `/health`；没有 setup 二进制则返回 `NOT_INSTALLED`，宿主需先执行一次 `flashserver-setup install`。`upgrade` 要求运行时已安装，非法版本返回 `INVALID_VERSION`，降级默认返回 `DOWNGRADE_BLOCKED`（除非 `allow_downgrade` 为真）。低于 `min_compatible` 的版本始终拒绝。当 setup 以退出码 **3** 结束（Windows 需要重启才能完成 WSL2 启用）时，操作返回 `REBOOT_REQUIRED`，状态为 `reboot_required`，直到运行时恢复健康；宿主应提示用户重启后重试，而不是按安装失败处理。

状态：

```text
absent / installing / starting / ready / stopping / stopped / upgrading
failed / reboot_required / incompatible
```

`GET /v1/runtime/events` 输出三类 SSE 事件：

```text
event: status     data: {"type":"status","status":{...}}
event: progress   data: {"type":"progress","progress":{...}}
event: heartbeat  data: {"type":"heartbeat","status":{...}}
```

进度结构为 `{schema, phase, percent, message, version, seq, updated_at}`，
`percent` 为 0-100。稳定阶段：`preparing`、`downloading`、`verifying`、
`installing`、`starting`、`checking_health`、`compatible`、`repairing`、
`upgrading_agent`、`negotiating`、`done`、`failed`。心跳是真实事件（默认 15s），
不是 SSE 注释，客户端可据此区分空闲运行时与 Agent 失联。当前快照也可通过
`status.progress` 获取。

版本兼容是显式契约：

- `status.version` 是 Agent 构建版本；`status.runtime_version` 来自运行时 `/health`。
- `status.min_compatible` 是 Agent 可配对的最旧运行时，`status.compatible` 是协商结果。
  过旧运行时报告为 `incompatible`，宿主必须拒绝使用。
- 低于 `min_compatible` 的升级始终拒绝，即使 `allow_downgrade` 为真。
- 变更操作使用跨进程锁：Linux 为 `FLASHCLI_HOME/runtime.lock`；Windows 为宿主状态
  目录下的 `runtime.lock`（`%FLASHCLI_HOME%`，默认 `%USERPROFILE%\.flashcli`），因为
  setup 的 `--home` 是 WSL 路径。setup 与 Agent 不会并发安装/升级/启停；第二个调用方
  会等待锁，若持有者在调用方超时前未完成则返回 `BUSY`/`TIMEOUT`。

第一版传输为 loopback HTTP + SSE，并使用每个 Agent 独立的 token。后续可增加 Unix socket 或 Windows named pipe 适配器，不改变控制契约。

## 4. 共享运行时布局

Linux：

```text
/usr/lib/flashserver/                 打包 payload
/usr/bin/flashcli                     setup 安装
/usr/bin/flashserver
/usr/bin/flashserver-agent
/usr/bin/flashserver-setup
/usr/local/share/flashcli/            内置 flashcli-bundle wheel
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       共享 FLASHCLI_HOME
/run/flashcli/control.json            Agent 端点 + token
```

Windows 使用共享 WSL 发行版（`flashserver_ubuntu`，或已有 `/etc/flashserver/config.json` 的旧 `Ubuntu`），按用户存放状态到 `%LOCALAPPDATA%\flashcli-desktop`（Agent 端点为 `agent\control.json`）。

## 5. 安装包

最终用户安装包：

```text
flashserver-linux-<arch>.deb             无 UI 运行时
flashcli-desktop-linux-<arch>.deb        UI 客户端 + 共享运行时
flashcli-desktop-setup-windows-amd64.exe     UI + 共享运行时
flashcli-server-setup-windows-amd64.exe      无 UI 运行时
```

宿主内嵌包：

```text
flashserver-embed-linux-<arch>.tar.gz
flashserver-embed-windows-amd64.zip
```

宿主安装器运行一次内置的 `flashserver-setup`，之后使用 Agent API。可选 UI 只是客户端组件，不会安装第二套服务。

## 6. 安全与范围

- Agent 只绑定 loopback。启动时 `--listen` 拒绝 `0.0.0.0`、`[::]` 和非 loopback 地址。
- 使用 256 位随机 token，每次 Agent 启动重新生成（显式 `--token` 除外）。非 loopback
  `Origin` 的请求会被拒绝，网页无法驱动控制面。
- 端点文件包含 URL 和 bearer token。默认 `0644`，便于本机宿主应用读取；可用
  `--control-file-mode 0640` + `--control-file-group <group>` 限制到宿主组，或用
  `0600` 仅限 root。组/全局可写模式会被拒绝。
- Windows 上文件继承按用户的 `%LOCALAPPDATA%` ACL。
- 只接受固定操作，不接受任意命令或路径。
- Linux 共享范围为整机；Windows 因 WSL 按用户注册，共享范围为当前用户。
- 私有实例、远程 UI、RPM/AppImage 桌面包和 macOS 不在本期范围。
