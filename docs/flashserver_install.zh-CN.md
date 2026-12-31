# flashserver：安装与运维

[English](flashserver_install.md) · **简体中文**

常驻调度器的安装、配置、运行与卸载。功能概述见 [flashserver.zh-CN.md](flashserver.zh-CN.md)。

## 安装

### Windows 安装包

发布两个安装器；默认是原生 Windows，不探测、不调用也不依赖 WSL：

- `flashcli-desktop-setup-windows-amd64.exe`（默认、当前用户；默认安装到 `%LOCALAPPDATA%\Programs\flashcli-server` 时无需管理员）：安装 `flashserver.exe`、`flashserver-agent.exe`、内置 `flashcli-bundle` wheel、桌面客户端和配置（**不含 `flashcli` CLI**，模型子进程由 `flashserver modelserve` 启动）；在当前用户的 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 登录项中注册隐藏的 `wscript.exe` 包装脚本；启动 Agent/daemon 并等待 `/health`。Agent 在 kill-on-close Job Object 中持有每用户唯一 daemon；`flashserver` 开机启动由 `<server home>\flashserver\autostart` 独立控制。
- `flashcli-desktop-setup-windows-wsl-amd64.exe`（Windows + WSL 形态，管理员）：通过 `flashserver-setup --backend wsl` 安装并在健康检查通过后打开客户端。

两个形态使用独立安装器标识，不能共存；另一种安装器会先提示卸载旧形态并可选择清理旧数据。`flashserver-setup` CLI 对 Windows 安装与修复执行同样的规则：检查已安装产品登记、已安装形态标记和磁盘上的安装状态，拒绝混装；卸载和服务控制操作不受此阻断。原生形态的 `flashserver-setup --backend native` 支持 `--no-service`、`--start-service`、`--stop-service`、`--enable-autostart`、`--disable-autostart` 与 `--uninstall`，均无需提权。全新原生安装的数据目录默认就是程序目录 `%LOCALAPPDATA%\Programs\flashcli-server`；旧版原生安装升级继承原 home（通常是 `%USERPROFILE%\.flashcli`），继续使用旧缓存，不迁移、不删除。客户端/Agent 状态位于 `%LOCALAPPDATA%\flashcli-desktop`。

以下 WSL 专属细节仅适用于 `flashcli-desktop-setup-windows-wsl-amd64.exe`（或 `--backend wsl`）：它以实时进度页驱动 `flashserver-setup`，健康检查成功后打开桌面客户端：

```text
[1/9] 检查/启用 WSL2 → [2/9] 注册发行版 → [3/9] 启用 systemd
[4/9] 安装 Linux payload → [5/9] 配置 Intel GPU 运行环境 → [6/9] 写配置 + 服务
[7/9] 启动服务 → [8/9] 登录任务 + 防火墙规则 → [9/9] 等待 /health
```

当 Intel 是 Windows 上选中的加速器时（存在 Intel 适配器且没有 NVIDIA/AMD 适配器），第 5 步会让 FlashServer 专用 WSL 发行版具备 Intel 执行环境：验证 `/dev/dxg` 与 `/usr/lib/wsl/lib/libdxcore.so`，从 Intel Ubuntu 仓库安装 Intel GPU compute runtime（`intel-gpu-compute`）与 oneAPI SYCL runtime/探针（`intel-oneapi-compiler-dpcpp-cpp-runtime` 及匹配的 `intel-oneapi-compiler-shared-common-<version>`），并在继续前验证 `libze_loader.so.1` 以及 `sycl-ls` 能枚举 Level Zero GPU。该步骤在修复/升级时幂等，需要网络与较新的 Windows Intel 显卡驱动/WSL，且绝不会修改非 FlashServer 拥有的 WSL 发行版。若桥接缺失或验证失败，安装会失败并保留诊断，而不是留下不完整的环境。

若 WSL Runtime 已可用，Setup 会直接复用，不会安装或升级它。若 WSL 不可用，Setup 会先确认当前进程与交互式目标用户一致，并检查 Microsoft App Installer 包、`winget.exe` 签名及所需 WinGet 参数，然后通过 Microsoft Store 安装官方 WSL 包。若无法安全启动 WinGet，Setup 会再次检查 WSL 状态，再走受支持的 WSL CLI 兼容流程。WinGet 启动后若超时、退出码非零或包/Runtime 状态无法确认，Setup 会保存未决状态；在检查 Store 操作和 WSL 状态前，不会启动第二个安装器。

交互式目标用户检查意味着 Setup 必须在该用户的桌面会话中运行；计划任务、服务或 Agent 会话无法完成 WSL 的准备工作。

Setup 会分别查询 WSL2 所需的 Windows 功能，使用有时限的 PowerShell 命令、重试及只读 DISM 查询回退。只会启用已确认禁用的功能。待完成的更改需要重启 Windows 后再次运行安装器；若功能状态仍未知，Setup 会停止且不启动安装器。

- 退出码 **3** 表示需要重启 Windows，重启后再运行一次。重复运行是幂等的，用于修复安装，不会重复创建服务。
- 若 `[5/9] 配置 Intel GPU 运行环境` 失败，请检查 Windows Intel 显卡驱动与 WSL 是否为较新版本（专用发行版内必须存在 `/dev/dxg` 与 `/usr/lib/wsl/lib/libdxcore.so`），确认主机可访问 Intel Ubuntu/oneAPI 仓库，查看 `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` 后重新运行 Setup/repair；该步骤幂等且只操作 FlashServer 专用发行版。预置由 Setup 执行，不受 `FLASHCLI_AUTO_INSTALL_SYSTEM` 控制。
- 若 `8790` 被 Windows 保留（Hyper-V/WinNAT），setup 自动选下一个空闲端口并写入 `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`；客户端和安装器读取该文件。服务端 `/docs` 页面使用自身的静态地址。
- 新安装把发行版导入为 `flashserver_ubuntu`。旧版 `Ubuntu` 只有被 FlashServer 发行版标记或旧版 keepalive 任务明确识别、且 WSL2 Guest 探针通过后才会复用；保留注册表中的真实 BasePath。实际名称记录在 `%LOCALAPPDATA%\flashcli-desktop\distro.txt`。
- 新安装默认启用国内镜像，并添加 `FlashServer models` 防火墙规则（Private/Domain，默认放行所有 TCP 端口）。
- 错误对话框会指向完整日志 `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`。`setup.log` 只保留本次运行；更早的运行会归档为同目录下的 `setup-run-*.log`。每次 Store/WinGet 操作的诊断日志也会写在同一目录，文件名为 `wsl-store-*.log`。
- 不确定的 Store 安装和 Ubuntu 导入状态记录在 `wsl-install-state.json`、`wsl-import-state.json` 以及机器级 `HKLM\SOFTWARE\FlashHub\flashcli-desktop\WSLInstallGuard` 中。
- Windows 端客户端状态目录为 `%LOCALAPPDATA%\flashcli-desktop`；升级时会自动重命名旧目录 `%LOCALAPPDATA%\FlashServer`。全新安装目录为 `%ProgramFiles%\flashcli-desktop`。

### Linux

桌面 UI + 共享运行时：

```bash
sudo apt install ./flashcli-desktop-linux-amd64.deb
```

第三方应用通过 `flashserver-embed-linux-<arch>.tar.gz` 内嵌共享运行时；不再提供单独的无 UI 安装器。解压后运行包内的 `flashserver-setup`，并用 `--bin-dir ./payload` 指向 payload。

安装包会安装二进制（`flashserver`、`flashserver-agent`、setup）、内置 `flashcli-bundle` wheel、`flashserver` 服务用户、`/etc/flashserver/config.json` 以及 `flashserver`/`flashserver-agent` systemd 单元。它不安装 `flashcli` 命令；旧包残留的 `/usr/bin/flashcli` 不处理。安装包会替换旧的 `flashserver` 无 UI 包，升级时不会留下两套运行时。包内安装器仍可用于修复：

```bash
sudo /usr/lib/flashserver/flashserver-setup --backend native \
  --bin-dir /usr/lib/flashserver --prefix /usr --agent \
  --agent-control-file-mode 0640 --agent-control-file-group flashcli
```

服务账户为 `flashserver`，共享缓存在 `/var/lib/flashserver/.flashcli`。本地控制代理把 `/run/flashcli/control.json` 写为 `0640 root:flashcli`。安装包会创建 `flashcli` 组，并把 `sudo` 组成员（以及 `$SUDO_USER`）加入该组；组成员关系对新会话生效，安装后需注销并重新登录一次。其他桌面用户可执行 `sudo usermod -aG flashcli <user>` 加入。

### 数据访问

运行时使用独立账户，默认读不到用户 home 里的文件。在本机 Linux 桌面上，**首次启动对话框**（以及之后的 **设置 → 数据访问**）会以 POSIX ACL 授权该账户访问。对话框默认授权整个用户目录（**读写**）；用户可改为只读、指定目录（每个目录可单独选择只读/读写），或暂不授权。授权由桌面端以登录用户身份执行 `setfacl`；`flashserver` 从不修改权限，只通过仅 loopback 的 `GET /api/v1/access/capabilities` 与 `POST /api/v1/access/check` 报告结果。`acl` 包是桌面包的依赖。选择只记录一次，之后不再弹窗；后续修改在设置页完成。

- 授权写在用户文件上，包升级和运行时重装都不会丢失；桌面端打开设置页时会复查。
- 已授权目录下新建的文件会继承默认 ACL；从别处移动进来的文件会保留自己的 ACL，若模型报 `permission denied`，重新应用一次授权。
- 只修改属于登录用户的条目。`sudo` 留下的 root 文件、以 root 解压的应用等会被跳过，不会让整次授权失败；这些文件仍可能凭自身权限被读取。
- ACL 需要 ext4/xfs/btrfs 等支持 ACL 的文件系统；exFAT/NTFS 挂载不支持。授权使用 `find -xdev`，只作用于同一文件系统。
- 该功能仅限本机桌面：连接远程 daemon 的客户端不会显示，需改用上传文件。只共享必要的最小目录：任何能调用本机 API 的客户端都能引用已授权路径，模型也能读取其中全部内容。读写授权还会允许模型创建、修改或删除这些文件（包括隐藏配置），因此优先使用只读或专门的数据目录。
- 撤销设置会立即移除 ACL。

AMD GPU 仅支持**原生 Linux**。安装支持该 GPU `gfx` 目标的 ROCm（gfx1151 类 APU 已在 ROCm 10.2 上验证），确保 `/dev/kfd` 和 `/dev/dri` 对 `flashserver` 服务账户可见（加入 `video`/`render` 组），并使用带 `gfx...-rocm...` cell 的 bundle。AMD WSL 暂不支持。

如果 `127.0.0.1:8790` 已被占用（另一个 flashserver、WSL 镜像或保留端口段），Linux 安装器会依次探测 `18790`、`28790`、`38790`、`48790` 直到找到空闲端口，把结果写入 `/etc/flashserver/config.json`，并写入所有用户可读的 `/etc/flashserver/api-url`。桌面端按 `FLASHCLI_DESKTOP_API_URL` → `~/.config/flashcli-desktop/api-url.txt` → `/etc/flashserver/api-url` → `http://127.0.0.1:8790` 的顺序解析地址。若安装后端口才被占用，`flashserver` 会明确报 “port is already in use”（见 `journalctl -u flashserver`），而不是静默失败。

### 容器 / 没有 systemd 的主机

安装器会检查 `/run/systemd/system`。如果不存在（常见于 Docker 容器），会安装二进制和配置，但跳过 systemd 单元并打印警告，而不是直接失败。安装结束时还会打印一个醒目的总结横幅和手动启动命令。此时安装 `systemd` 包也不能解决：systemd 必须是 PID 1，需要 systemd 主机/VM，或用 systemd 作为 init 重建容器。可手动启动：

```bash
FLASHCLI_HOME=/var/lib/flashserver/.flashcli /usr/bin/flashserver \
  --config /etc/flashserver/config.json
/usr/bin/flashserver-agent --listen 127.0.0.1:0 \
  --control-file /run/flashcli/control.json --control-file-mode 0640 \
  --control-file-group flashcli \
  --service flashserver --api-url "$(cat /etc/flashserver/api-url)"
```

桌面 UI 还需要显示服务；请用桌面 VM，或无头检查时使用 `xvfb-run`。

### 命令行参数

| 参数 | 说明 |
|---|---|
| `--backend auto\|native\|wsl` | 默认 `auto`（Linux 与 Windows 均用 native；Windows + WSL 形态需显式指定 `--backend wsl`） |
| `--agent` | 安装常驻的 `flashserver-agent` 控制面及其 unit/任务 |
| `--agent-control-file-mode` | Agent 端点文件权限；默认 `0640`（可选 `0600`/`0640`/`0644`） |
| `--agent-control-file-group` | Linux 上端点文件的属组；默认 `flashcli` |
| `--bin-dir DIR` | 本地 payload 目录：`flashserver` 或 `flashserver-<os>-<arch>`；指定 `--agent` 时还需 `flashserver-agent-<os>-<arch>`，Linux 还需 `flashserver-setup-linux-<arch>`。安装包与 embed 包会自动传入 |
| `--license-code CODE` | 可选：写入 flashserver 配置的 FlashHub License 码，用于设备绑定；省略或为空时保留已有配置值 |
| `refresh-device-id [--preview\|--yes]` | 用冻结旧版派生按当前环境重新计算持久化 `device_id`。`--preview` 只报告是否变化；`--yes` 在派生值等于已存值时跳过全部修改/重启，否则替换文件/unit 并只重启目标 flashserver 服务（Windows+WSL 只更新 unit 环境变量并 reload/重启该服务，不重启 WSL 发行版） |
| `--wsl-dir DIR` | 把新发行版放在 DIR；已有且经所有权核验的 `flashserver_ubuntu` 可以迁移。旧版或自定义发行版如位于其他路径，显式迁移请求会在安装 WSL 前失败，已有数据保持不变。若仅终止目标发行版后 VHDX 仍被占用，迁移需要 `--allow-global-wsl-shutdown` |
| `--wsl-dir-default` | 仅供安装器使用：DIR 只是新发行版的建议路径，已有产品发行版按真实 BasePath 原位复用 |
| `--distro NAME` | 要准备的发行版名称（默认 `flashserver_ubuntu`） |
| `--cancel-file FILE` | 仅供安装器使用：监视 FILE，出现后取消当前 setup |
| `--allow-global-wsl-shutdown` | 仅当产品发行版的定向迁移失败时，允许执行一次全局 WSL 关闭 |
| `--reset-wsl-recovery --confirm-store-idle` | 人工确认 Store 已空闲后，核查目标 SID、事务记录、安装进程、AppX 注册、WSL Runtime 和发行版注册状态，允许再次尝试 |
| `--distro-rootfs FILE` | 导入本地 rootfs 压缩包（离线安装） |
| `--progress-file FILE` | 机器可读的 `[n/9]` 进度行 + `DONE <code>`（0 就绪、3 需重启、2 出错）；`--dry-run` 打印安装计划而不执行步骤 |
| `--no-service` | 只装二进制和配置（容器或无 systemd 环境） |
| `--dry-run` | 只打印计划，不修改主机 |
| `--uninstall` / `--purge-*` | 见 [卸载](#卸载) |

### WSL 安装恢复

安装超时或 Store 结果不确定时，先查看 `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log` 和对应的 `wsl-store-*.log`，并在 Store 下载页、已安装应用和任务管理器中确认部署已结束。运行 `wsl.exe --status` 与 `wsl.exe --list --verbose`；如果 WSL 已可用，直接重新运行 Setup。若确认 Store 空闲、Runtime 仍不可用且目标发行版未注册，以原 Windows 用户身份在提升权限的 PowerShell 终端运行以下命令之一。第一行适用于当前目录中的发布资产；第二行适用于安装后的 payload，示例使用桌面版默认目录，如果在向导中改过安装位置，应替换为实际路径：

```powershell
.\flashserver-setup-windows-amd64.exe --backend wsl --reset-wsl-recovery --confirm-store-idle
& "$env:ProgramFiles\flashcli-desktop\payload\flashserver-setup.exe" --backend wsl --reset-wsl-recovery --confirm-store-idle
```

重置入口会拒绝仍在运行或无法确认的进程、来自其他用户的记录、已有 AppX 注册、可用 Runtime、已注册目标发行版以及未完成的 Ubuntu 导入；同一用户的运行 ID 不一致会被自动对齐而不是阻止恢复。它仅把恢复阶段改为 `preflight-failed`，保留事务 ID 和日志；不会注销发行版、删除 VHDX 或卸载 WSL。任何核查不确定时应保留记录继续排查。`--uninstall --purge-settings` 只删除客户端 API URL，保留 WSL 所有权、恢复记录与日志。如果 Setup 在 `wsl --import` 期间被杀，记录停在 `import-starting`，请重新运行 Setup（不要用 reset）：未注册且目标目录为空的导入会自动清除（`prepared`、`import-starting`、`import-finished` 使用同一安全性证明），目标目录非空则保留供人工检查；`--reset-wsl-recovery` 有意不清理导入记录。`preflight-failed` 阶段可安全重试，因为它没有启动安装器；每用户记录仍会校验目标 SID。在 WSL CLI 不可用的主机上，`--wsl-dir` 仍可能在恢复记录检查之前的目录预检处停止。其他未决恢复阶段仍需检查或使用 `--reset-wsl-recovery`。

## 配置

```json
{
  "addr": "127.0.0.1:8790",
  "license_code": "FH-XXXX-XXXX-XXXX-XXXX",
  "public_host": "127.0.0.1",
  "serve_host": "127.0.0.1",
  "log_dir": "/home/me/.flashcli/logs/serve",
  "max_loaded": 0,
  "vram_headroom_mib": 512,
  "idle_stop_seconds": 600,
  "resident_start_wait_seconds": 10,
  "resident_start_timeout_seconds": 120,
  "placement_wait_seconds": 120,
  "inference_wait_seconds": 30,
  "queue_max": 64,
  "inference_queue_max": 16,
  "non_gated_timeout_seconds": 30,
  "min_residency_seconds": 60,
  "starvation_seconds": 60,
  "switch_cooldown_seconds": 60,
  "auto_pull": true,
  "cpu_fallback": "no-gpu-runtime"
}
```

- `max_loaded=0`（默认）表示不限制槽位：准入由 GPU/CPU 资源决定。某张兼容 GPU 的空闲显存达到 `resources.min_vram_mib` 加 `vram_headroom_mib`（默认 512，可用 `FLASHCLI_VRAM_HEADROOM_MIB` 覆盖）时准入。声明了 `resources` 块的 bundle 若为 GPU runtime 必须声明 `min_vram_mib`；没有该块的 legacy bundle 改为预留保守的 6144 MiB（`FLASHCLI_VRAM_HEADROOM_MIB=0` 可关闭预留）。若配置了槽位上限，正在启动的模型仍计入。`max_loaded` 也可在桌面设置页运行时修改（`PATCH /api/v1/settings`），调小不会停止正在运行的模型。应用调用网关，与模型页共享同一调度器。
- `idle_stop_seconds`（默认 600）停止无 lease 的 resident；`placement_wait_seconds`（默认 120）限制 placement 等待，`inference_wait_seconds`（默认 30）注入每个 resident 作为推理等待；`queue_max`（默认 64）只限制 placement 等待者；`inference_queue_max`（默认 16）作为 `FLASHCLI_SERVE_QUEUE_MAX` 注入每个 resident，限制 serve host 的 FIFO 推理队列；`non_gated_timeout_seconds`（默认 30）限制不占槽请求的总耗时；`min_residency_seconds` / `starvation_seconds` / `switch_cooldown_seconds`（默认 60）控制 busy resident 抢占；`auto_pull`（默认 true）在后台准备缺失模型；`cpu_fallback` 为 `no-gpu-runtime`（默认）或 `disabled`。
- `resident_start_timeout_seconds`（默认 120）约束一次模型启动（拉起进程 + 就绪）。需要更久的慢模型会以 `resident_start_failed` 上报，并附带已耗时和子进程最后一行日志，此时调大该值；`resident_start_wait_seconds`（默认 10）只是单个请求自己等待多久后收到 `503 model_starting`，其 `Retry-After` 跟随预计就绪剩余时间（不超过剩余启动预算）。
- WSL 默认：`addr=0.0.0.0:8790`、`public_host=localhost`。`serve_host` 为遗留字段，已忽略：child serve 始终绑定 loopback，只由网关访问。Windows 通过 localhost 转发访问服务。
- `token` 可选。设置后除 `/health`、`/`、`/docs`、`/ui/*`、`/console/*`、`/openapi.yaml` 外的所有路径都需要 `Authorization: Bearer <token>` 或 `X-Flashcli-Token`。网关转发前会移除客户端 token。
- `management_auth`（默认 false，参数 `--management-auth`）要求 `/api/v1/*` 使用登录会话，见 [flashserver_api.zh-CN.md](flashserver_api.zh-CN.md#11-鉴权)。Setup 在安装、修复和升级时会重写该文件，只保留 `license_code`（Linux 和原生 Windows 还保留 `addr`），之后需要重新设置 `management_auth`。
- `license_code` 可选。在配置中设置它（或给 setup/flashserver 传 `--license-code`），会随设备身份上报，并将本设备绑定到该 License 所属运行时分组。配置为空时回退到 `FLASHCLI_LICENSE_CODE`；repair/升级会保留配置中已有的值。也可在桌面设置中运行时设置，或调用 `PATCH /api/v1/settings`（`flashhub.license_code`），会持久化覆盖值并立即重新上报。该码只保存在权限 0600 的配置中，仅由 loopback 的设备信息诊断载荷返回；flashserver 不记录它，也不会在推理请求中发送。
- 镜像：`PATCH /api/v1/settings {"mirror":{"enabled":true}}`（或桌面开关）会写 `~/.flashcli/mirror.env`（阿里云 pip、hf-mirror、gh-proxy、Gitee、SJTU torch），对新下载立即生效，不需要重启服务。

## 服务生命周期

`load` 时 `flashserver` 在回环地址启动 `flashcli serve <ref> --port <allocated>`（`--host` 固定为 `127.0.0.1`，保存的 LAN host 不会用于 child），等 `/health` 通过后才报告 `ready`；`unload`/退出会停止该子进程。

Linux 使用 systemd 单元（`flashserver.service`；可选控制面为 `flashserver-agent.service`）。两者都在任何退出后重启（`Restart=always` + `RestartSec=3`，并用 `StartLimitBurst=10` / `StartLimitIntervalSec=300` 限制崩溃循环），显式的 `systemctl stop` 不会被重启。达到启动上限的单元可以再次启动恢复：`flashserver-setup` 和桌面端的启动/重启会先执行 `systemctl reset-failed` 清除失败状态。Agent unit 另外使用 `Type=notify` 和 `WatchdogSec=30`，卡死或崩溃时会被重启，且不会影响正在运行的运行时。退出时守护进程按 HTTP、进行中的模型启动、resident 的顺序有界地停止并记录日志，而不是把模型子进程留给 systemd 去 SIGKILL。WSL 使用 systemd 加 `flashserver-wsl` 登录任务：任务启动发行版并用隐藏的 `sleep infinity` 会话保持常驻（否则 WSL 在空闲约一分钟后会停掉发行版）。Windows 的 Agent 包装脚本会探测 `/health` 并重启卡死的 Agent。

```powershell
flashserver-setup.exe --stop-service        # 停止服务并关闭开机启动
flashserver-setup.exe --disable-autostart   # 保持运行，仅关闭开机启动
flashserver-setup.exe --enable-autostart    # 仅开启开机启动，保持当前状态
flashserver-setup.exe --start-service       # 开启开机启动并启动服务
```

服务状态与开机启动相互独立：停止不会关闭开机启动，开自启也不会启停服务。`/api/v1/system` 报告当前自启状态（`enabled`、`disabled`、`unknown`）。

### 重启后的恢复

服务启动时会恢复上一次会话：

- 模型页加载过的模型会重新加载（集合记录在 `~/.flashcli/flashserver/models.json`；本次加载失败的模型会保留在文件中，下次启动继续重试）；
- 应用保留已记录的配置状态，重启时**不会**代其启动模型；调度器在 `/v1` 请求使用对应 model id 时按需启动 resident。

模型恢复在后台按顺序执行，不会阻塞 HTTP API。开机启动只决定服务本身是否随系统启动——客户端应用本体（WorkBuddy、Grok CLI 等）仍由它自己的开机启动设置决定。

## 修复与升级

```bash
# Linux：用包内 payload 重写二进制/服务/配置
sudo /usr/lib/flashserver/flashserver-setup repair --bin-dir /usr/lib/flashserver
```

更新运行时请安装新版本的安装包/安装器；setup 会替换二进制并重启服务。`flashserver-setup` 不再提供独立的 `upgrade`/`upgrade-agent` 命令，控制 Agent 也没有升级端点。只有 CLI 支持自更新：

```bash
flashcli upgrade
```

## 卸载

```bash
sudo /usr/lib/flashserver/flashserver-setup --uninstall --prefix /usr   # 保留模型缓存和发行版
```

| 参数 | 删除内容 |
|---|---|
| `--purge-models` | `FLASHCLI_HOME`（bundle、权重、运行时、派生运行时缓存、共享缓存）以及 `/usr/local/share/flashcli` 下打包的 `flashcli_bundle-*.whl` |
| `--remove-cli` | 仅遗留参数；新安装包已无内置 CLI |
| `--purge-settings` | 原生：删除其余客户端设置/UI 状态；运行时配置、API URL、Agent 状态和登录项无论是否带该标志都会在卸载时移除。WSL：仅删除客户端 API URL。两者都保留 `%LOCALAPPDATA%\flashcli-desktop` 下的日志与 WSL 所有权/恢复记录 |
| `--purge-distro` | 当前 WSL 发行版及其 `ext4.vhdx`（内部数据全部丢失；仅 WSL 形态） |

Windows 卸载器提供模型缓存、设置清理（WSL 形态另提供发行版清理）及全选；静默卸载保留模型缓存、其余客户端设置、WSL 所有权/恢复状态和日志。原生卸载始终移除 `HKCU\...\Run` 登录项、Agent 状态、配置、API URL 和本地开机启动标记，不触碰 WSL。卸载时若模型正在加载或启动，会先停止服务和相关任务（缓存状态会在下次安装后继续）。

## 存储与网络

- **原生 Windows 磁盘位置**：全新安装的 bundle、权重、运行时和派生缓存位于程序目录 `%LOCALAPPDATA%\Programs\flashcli-server`（`FLASHCLI_HOME`）；旧版原生安装升级继承旧 home（通常是 `%USERPROFILE%\.flashcli`）。持久化设备身份位于 `%LOCALAPPDATA%\flashcli-desktop\device-id`，由原生 Windows 与 Windows 管理的 WSL 注入共用；只有显式执行 `flashserver-setup refresh-device-id --yes` 且当前环境派生出不同 ID 时才会更新（可用 `--preview` 预览），模型/数据 purge 会删除它。这些数据只属于 flashserver，不与独立 CLI 共享。Windows bundle venv 使用 `venv\Scripts\python.exe` 与 `.pyd` 扩展名，并显式注册 CUDA DLL 目录。
- **WSL 形态磁盘位置**：权重、运行时和派生运行时缓存在 WSL 的 `ext4.vhdx` 里，默认与安装目录同级（安装在 `Program Files` 下时为 `%LOCALAPPDATA%\flashcli-desktop-wsl`）。设备身份本身位于共享的 Windows 侧 `%LOCALAPPDATA%\flashcli-desktop\device-id` 并注入 unit；重跑 setup 或重建发行版保持同一 ID。删除数据不会自动缩小：请清理数据 home（全新安装在 `/var/lib/flashserver/.flashcli`，旧安装继承 `/root/.flashcli`），可用同一环境中的独立 `flashcli` 或删除缓存条目，再用 `wsl --manage <distro> --set-sparse true` 或 `diskpart` 压缩。
- **Ubuntu 发行版下载**：默认的 `flashserver_ubuntu` 通过 `wsl --import` 导入官方 Ubuntu 24.04 rootfs，依次尝试清华、中科大镜像和 `cloud-images.ubuntu.com`；使用 `--distro-rootfs FILE` 可离线安装。自定义发行版名称会先运行 `wsl --install -d`，若失败或 90 秒无进度则回退到同一 rootfs 导入流程。
- **端口**：守护进程默认只监听本机。局域网/公网访问需要镜像网络和防火墙端口，见 [flashserver_desktop.zh-CN.md](flashserver_desktop.zh-CN.md#启动参数与局域网访问)。

## 排障

原生 Windows 检查进程、控制端点和日志：

```powershell
Get-Process flashserver, flashserver-agent
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\agent\control.json"
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\agent\logs\flashserver.log" -Tail 100
Get-Content "$env:LOCALAPPDATA\flashcli-desktop\logs\setup.log" -Tail 100
```

WSL 形态在 WSL 内检查实际进程：

```bash
wsl -d flashserver_ubuntu
ps -ef | grep '[f]lashserver.*modelserve'
cat /proc/<pid>/cmdline | tr '\0' ' '; echo   # 参数以 NUL 分隔
cat /var/lib/flashserver/.flashcli/flashserver/serve-options.json  # 全新安装；旧安装继承 /root/.flashcli
journalctl -u flashserver -n 100 --no-pager
```

服务以 root 运行（全新安装 `FLASHCLI_HOME=/var/lib/flashserver/.flashcli`，旧安装继承例如 `/root/.flashcli`）；实际发行版名称见 `%LOCALAPPDATA%\flashcli-desktop\distro.txt`。安装与守护进程日志：Windows 在 `%LOCALAPPDATA%\flashcli-desktop\logs\setup.log`，发行版内在数据 home 下的 `logs/`（全新安装为 `/var/lib/flashserver/.flashcli/logs`，旧安装继承 `/root/.flashcli/logs`）。

耗时参考（RTX 4060 8 GB、约 100 Mbit/s）：安装器已缓存 4–6 秒（缺少 WSL2 时 5–15 分钟并通常需重启一次）；Bundle 同步约 46 秒 / 181 MiB；权重约 6–7 分钟 /~7 GiB；Python + torch 2–5 分钟；模型加载约 40 秒。
