# 安装包使用说明

<p align="right"><a href="installer_usage.md">English</a> · <strong>简体中文</strong></p>

本文说明共享运行时、桌面 UI 和宿主内嵌包的用户安装场景。

## 1. Windows 带 UI

```powershell
flashcli-desktop-setup-windows-amd64.exe
```

向导会在需要时启用 WSL2，安装共享运行时和控制 Agent，安装桌面客户端，并在健康检查通过后启动。若 Windows 需要重启，请重启后再次运行安装器。

静默安装：

```powershell
flashcli-desktop-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

## 2. Windows 不带 UI

```powershell
flashcli-server-setup-windows-amd64.exe
```

向导只安装共享 WSL 运行时和控制 Agent，不安装桌面客户端。通过 Agent API 或 WSL CLI 控制：

```powershell
wsl -d flashserver_ubuntu -u root flashcli models
```

静默安装：

```powershell
flashcli-server-setup-windows-amd64.exe /VERYSILENT /SUPPRESSMSGBOXES /NORESTART
```

## 3. Linux 带 UI

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
# 或下载并安装最新 release：
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --desktop
```

安装桌面客户端并确保共享运行时。安装后从应用菜单打开 **flashcli Desktop**。

## 4. Linux 不带 UI

```bash
sudo apt install ./flashserver-linux-amd64.deb
# 或：
curl -fsSL https://raw.githubusercontent.com/aodianyun/flashcli/main/install_linux.sh \
  | sudo sh -s -- --headless
```

只安装共享运行时和控制 Agent：

```bash
systemctl status flashserver flashserver-agent
curl http://127.0.0.1:8790/health
```

独立安装器仍然可用：

```bash
sudo ./flashserver-setup --backend native --agent
```

## 5. 宿主应用内嵌

解压平台内嵌包并运行一次 setup：

```bash
sudo ./flashserver-setup --backend native --bin-dir ./payload --prefix /usr --agent
```

```powershell
.\flashserver-setup.exe --backend wsl --bin-dir .\payload --agent
```

读取控制端点，然后使用 Agent API：

```text
/run/flashcli/control.json                    Linux
%LOCALAPPDATA%\flashcli-desktop\agent\control.json   Windows
```

可选 `ui/` 目录只是客户端组件，不会安装第二套运行时。

## 6. 控制 API

```text
GET  /v1/runtime/status
POST /v1/runtime/ensure
POST /v1/runtime/start
POST /v1/runtime/stop
POST /v1/runtime/restart
POST /v1/runtime/upgrade
GET  /v1/runtime/events
GET  /v1/runtime/logs
```

使用控制端点文件中的 token。端点只绑定 loopback。`version` 为空表示升级到最新
release；仅在明确回滚时设置 `allow_downgrade`。

## 7. 升级与卸载

- 重新运行同一安装器/包即可升级，运行时数据保留。
- 无人值守升级：`flashserver-setup upgrade --target-version <release>`（仅在明确回滚时加 `--allow-downgrade`）。
- 不下载、只修复：`flashserver-setup repair`。
- 只更新控制 Agent：`flashserver-setup upgrade-agent`。
- 宿主也可通过 `POST /v1/runtime/upgrade` 请求运行时升级；Agent 调用 setup 并上报进度。
- Linux：`apt remove` 保留模型；`apt purge` 会删除配置和 `/var/lib/flashserver`（模型与权重）。需要保留共享缓存时用 `remove`；手动安装用 `flashserver-setup --uninstall --purge-models` 明确删除数据。
- Windows：卸载器提供模型缓存、CLI、设置和 WSL 发行版清理选项。其他应用可能仍在使用共享模型时请保留。
- UI 与无 UI 变体互斥，只能安装一个。

## 8. 就绪语义

只有运行时已安装、服务正在运行且 `/health` 成功时，安装器才报告就绪。模型 bundle 和 weights 在首次使用时下载，不属于安装器就绪条件。
