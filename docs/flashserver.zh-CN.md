# flashserver

[English](flashserver.md) · **简体中文**

`flashserver` 是单机常驻的模型调度器：负责模型准备、加载、启动、停止和 GPU 准入，并提供本地控制台与 HTTP API；真正的推理在 `flashcli serve` 子进程中运行。

```mermaid
flowchart LR
  UI["桌面客户端 / 浏览器"] -- "HTTP + /api/v1/ws" --> SRV["flashserver :8790"]
  SRV -- "准备 + 启动" --> CLI["flashcli serve"]
  CLI --> MODEL[(已加载模型)]
  SETUP["flashserver-setup"] -- "systemd / 原生 Windows / WSL2" --> SRV
  HOST["宿主安装器"] -- "控制 API" --> AGENT["flashserver-agent"]
  AGENT -- "驱动 setup" --> SETUP
  SRV --- CACHE[(~/.flashcli)]
  CLI --- CACHE
```

## 功能概述

- **一个服务，多个模型** —— 按需加载/卸载本地缓存的 bundle；准入受空闲加速器内存（独立显存或统一内存 SoC 的共享宿主内存池）和可选槽位上限约束。
- **OpenAI/Anthropic 网关** —— 标准路由按 capability 开放；bundle 也可以通过 `register_routes` 暴露 custom `/v1/*` 路由。
- **本地控制台 + HTTP API** —— 内置页面 `http://localhost:8790/`（概览、模型、调度、对话测试、日志、关于），模型控制台 `/console/`，`/docs` 用 Swagger UI 渲染 `/openapi.yaml`，实时状态走 `/api/v1/ws`。
- **桌面客户端** —— Windows 和 Linux 安装包提供概览、模型管理、日志和设置。
- **Linux 与 Windows** —— Linux 用 systemd 单元和共享控制 Agent；Windows 默认使用原生 Windows 进程（当前用户 Agent + HKCU 登录项包装脚本），也可选择 Windows + WSL 形态（`flashserver_ubuntu` 发行版、控制 Agent + `flashserver-wsl` 登录任务）。
- **本地优先** —— 不提供 remote 模式；默认关闭鉴权，可用 `--token`（静态 token）或 `--management-auth`（`/api/v1/*` 登录会话）开启。

## 快速开始

Windows：运行 `flashcli-desktop-setup-windows-amd64.exe`（默认，原生 Windows，默认当前用户目录无需管理员），随后使用它打开的客户端。需要集成 Linux/WSL 运行时的机器请安装 `flashcli-desktop-setup-windows-wsl-amd64.exe`（管理员）。

Linux 桌面：

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
```

第三方应用可通过 `flashserver-embed-*` 包内嵌共享运行时；不再提供单独的无 UI 安装器。

检查服务：

```bash
curl -s http://127.0.0.1:8790/health
```

预加载模型（桌面：模型 → 预加载）；resident 由调度器按需启动：

```bash
curl -H 'Content-Type: application/json' \
  -d '{"model":"<namespace>/<model>:<version>"}' \
  http://127.0.0.1:8790/api/v1/models/preload

curl -H 'Content-Type: application/json' \
  -d '{"model":"<namespace>/<model>:<version>","messages":[{"role":"user","content":"Hello"}]}' \
  http://127.0.0.1:8790/v1/chat/completions
```

## 文档导航

| 主题 | 文档 |
|---|---|
| 安装、配置、端口、磁盘、生命周期、卸载、排障 | [flashserver_install.zh-CN.md](flashserver_install.zh-CN.md) |
| 桌面客户端与按模型启动参数 | [flashserver_desktop.zh-CN.md](flashserver_desktop.zh-CN.md) |
| HTTP API 参考 | [flashserver_api.zh-CN.md](flashserver_api.zh-CN.md) · [openapi.yaml](../go/internal/server/openapi.yaml) |
| 内部实现（进程模型、共享 host 层） | [architecture.zh-CN.md](architecture.zh-CN.md#本地服务栈desktopflashserverflashserver-agentflashserver-setup) |
| 干净虚拟机上的安装验收 | [installer/windows/README.md](../installer/windows/README.md) |
