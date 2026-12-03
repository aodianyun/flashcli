# 共享运行时与控制 Agent

<p align="right"><a href="shared_runtime_agent.md">English</a> · <strong>简体中文</strong></p>

宿主应用可以共用一个 `flashserver` 实例，而不是各自内嵌一套运行时。本文定义共享运行时、安装与控制的职责划分，以及本地控制 API。

## 1. 组件

| 组件 | 职责 |
|---|---|
| `flashserver` | 常驻调度器、gateway、管理 API。 |
| `flashcli` | bundle、模型、缓存以及 `run`/`serve` CLI。 |
| `flashserver-setup` | 一次性安装、升级、卸载和 Agent 注册。 |
| `flashserver-agent` | 常驻本地控制面，负责生命周期和状态。 |
| `flashcli-desktop` | 可选 UI 客户端，不安装第二套运行时。 |

安装由 `flashserver-setup` 负责；Agent 是独立的常驻控制面。两者共享服务适配器和运行时布局，但不重复承担安装/升级职责。

## 2. 安装与生命周期划分

- 首次安装：`flashserver-setup --agent` 安装运行时、注册 Agent 服务、启动并检查 `/health`。
- 运行时控制：`flashserver-agent` 提供 `ensure`、`start`、`stop`、`restart`、`status`、`events`、`logs`。运行时安装和升级仍由 `flashserver-setup` 负责。
- Agent 升级、修复和卸载：由 `flashserver-setup` 负责（Agent 不替换或卸载自己）。
- Linux 第一方客户端可直接使用 systemd D-Bus；Windows 因运行时在 WSL 内，必须使用 Agent。

## 3. 控制 API

Agent 写入 loopback 端点文件，并提供 JSON + SSE：

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

`ensure` 只启动已安装的运行时；未安装时返回 `NOT_INSTALLED`，首次安装属于 `flashserver-setup`。

状态：

```text
absent / installing / starting / ready / stopping / stopped / upgrading
failed / reboot_required / incompatible
```

第一版传输为 loopback HTTP + SSE，并使用每个 Agent 独立的 token。后续可增加 Unix socket 或 Windows named pipe 适配器，不改变控制契约。

## 4. 共享运行时布局

Linux：

```text
/usr/lib/flashserver/                 打包 payload
/usr/bin/flashcli                     setup 安装
/usr/bin/flashserver
/usr/bin/flashserver-agent
/usr/bin/flashserver-setup
/usr/local/share/flashcli/            内置 flashcli-bundle 源
/etc/flashserver/config.json
/var/lib/flashserver/.flashcli/       共享 FLASHCLI_HOME
/run/flashcli/control.json            Agent 端点 + token
```

Windows 使用共享 WSL 发行版（`flashserver_ubuntu`），按用户存放状态到 `%LOCALAPPDATA%\flashcli`。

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

- Agent 只绑定 loopback，不暴露到网络接口。
- 使用随机 token。端点文件需允许本机宿主应用读取，并通过宿主账户和文件权限保护。
- 只接受固定操作，不接受任意命令或路径。
- Linux 共享范围为整机；Windows 因 WSL 按用户注册，共享范围为当前用户。
- 私有实例、远程 UI、RPM/AppImage 桌面包和 macOS 不在本期范围。
