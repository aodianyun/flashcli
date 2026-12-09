# 安装包使用说明

<p align="right"><a href="installer_usage.md">English</a> · <strong>简体中文</strong></p>

本文说明共享运行时、桌面 UI 和宿主内嵌包的用户安装场景。

## 1. Windows 桌面端

```powershell
flashcli-desktop-setup-windows-amd64.exe
```

向导会在需要时启用 WSL2，安装共享运行时和控制 Agent，安装桌面客户端，并在健康检查通过后启动。若 Windows 需要重启，请重启后再次运行安装器。

静默安装：

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

不再提供无 UI 的 Windows 安装器。只需要运行时的宿主应用请使用
`flashserver-embed-windows-amd64.zip`（§3）。

## 2. Linux 桌面端

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# 或下载并安装最新 release：
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

安装桌面客户端并确保共享运行时。安装后从应用菜单打开 **flashcli Desktop**。

不再提供无 UI 的 `.deb`。宿主应用请使用
`flashserver-embed-linux-<arch>.tar.gz`（§3）。

## 3. 宿主应用内嵌

解压平台内嵌包并运行一次 setup：

```bash
sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent \
  --agent-control-file-mode 0640 --agent-control-file-group flashcli
```

```powershell
.\flashserver-setup.exe --backend wsl --bin-dir .\payload --agent
```

读取控制端点，然后使用 Agent API：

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
POST /v1/runtime/autostart          {"enabled":true|false}
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

使用控制端点文件中的 token。端点只绑定 loopback。Windows 上
`POST /v1/runtime/stop` 还接受 `{"close_wsl":true}`，在确认服务停止后终止 WSL 发行版。

## 5. 升级与卸载

- 更新运行时即安装新版本的安装包/安装器，运行时数据保留。
- 就地修复：用包内 payload 执行 `flashserver-setup repair`（`--bin-dir`）。
- CLI 通过 `flashcli upgrade` 自更新。`flashserver-setup` 不再提供
  `upgrade`/`upgrade-agent` 命令，Agent 也没有升级端点。
- Linux：`apt remove` 保留模型；`apt purge` 会删除配置和 `/var/lib/flashserver`
  （模型与权重）。需要保留共享缓存时用 `remove`；手动安装用
  `flashserver-setup --uninstall --purge-models` 明确删除数据。
- Windows：卸载器提供模型缓存、CLI、设置和 WSL 发行版清理选项。其他应用可能仍在使用共享模型时请保留。

## 6. 就绪语义

只有运行时已安装、服务正在运行且 `/health` 成功时，安装器才报告就绪。模型 bundle 和 weights 在首次使用时下载，不属于安装器就绪条件。
