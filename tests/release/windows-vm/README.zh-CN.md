# Windows VM 验收环境（干净、无 WSL）

<p align="right"><a href="README.md">English</a> · <strong>简体中文</strong></p>

本目录提供 Windows 安装器的可复现 Hyper-V 验收环境：创建一个干净的
Windows 11 Enterprise 评估版 guest，**不包含 WSL**，然后在该环境中运行安装器场景。

测试 guest 完全隔离：安装器场景不会修改宿主机的 WSL。只有生成 answer ISO 会使用
宿主机 WSL，并在缺少 `genisoimage` 时安装它。

## 设计理由

- 标准 Hyper-V Gen2 VM，启用 vTPM、Secure Boot 和嵌套虚拟化。
  Microsoft 支持在 Hyper-V VM 内嵌套运行 WSL2。
- 不使用 Windows Sandbox：它不能可靠提供嵌套虚拟化和 checkpoint。
- 不使用第三方 Ghost/ESD；镜像是 Microsoft 官方 Windows 11 Enterprise
  评估版 ISO（90 天，无需产品密钥）。
- answer file 基于成熟的 `StefanScherer/packer-windows` Windows 11 模板，
  再做干净基线裁剪：无 debloat、不禁用 Defender/更新、保留 UAC、无产品密钥、
  使用 Enterprise Evaluation image index 1。
- 通过 PowerShell Direct 自动化，不依赖 WinRM。

## 流程

两个阶段，各有一个一键入口。两个入口脚本都只请求一次管理员权限，然后在同一个
提权进程中完成全部步骤。

### 阶段 A · 准备环境

推荐：从已准备好的干净磁盘启动，不经过 Windows Setup：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
  -VMName FLASHTEST-VHD `
  -VhdxPath D:\vm\golden\clean-no-wsl.vhdx `
  -WithBaseline `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload `
  -AppInstallerMsix D:\vm\winget\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle `
  -AppInstallerDepsDir D:\vm\winget\deps `
  -WslMsi D:\vm\winget\wsl.3.0.5.0.x64.msi
```

需要从 ISO 构建这块干净磁盘时（一次性，见第 7 节）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
  -VMName GOLDEN-BUILD `
  -IsoPath D:\vm\iso\win11-enterprise-eval-zh-cn.iso `
  -WithBaseline `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload `
  -AppInstallerMsix D:\vm\winget\Microsoft.DesktopAppInstaller_8wekyb3d8bbwe.msixbundle `
  -AppInstallerDepsDir D:\vm\winget\deps `
  -WslMsi D:\vm\winget\wsl.3.0.5.0.x64.msi
```

- `-VhdxPath` 会跳过 ISO 与 answer ISO 阶段，直接启动 Windows；否则校验 ISO
  哈希、生成 answer ISO，并从 ISO 创建 Gen2/vTPM/nested VM。
- 两种路径都会移除 WSL 并创建原始的 `clean-no-wsl-v2`（WSL 功能关闭、无发行版）。
- `-WithBaseline` 额外安装已签名的 App Installer 与官方 WSL MSI，创建
  `clean-no-wsl-v3`（保持 WSL 功能关闭、无发行版，但包含这些基线组件），执行一次
  安装，并创建 `installed-logon` 与 `wsl-ready-logon`。`clean-no-wsl-v3` 用于默认
  安装/干净主机消息场景；`clean-no-wsl-v2` 保留给未决恢复保护场景（该保护只在尚未
  安装 WSL 运行时前执行）。
- 部分 Hyper-V 主机上新 Gen2 VM 的 Windows ISO UEFI 引导器会加载失败（即使
  ISO 哈希正确）；请改用 `-VhdxPath`，或修复/重建 VM 后再试 ISO。若只是漏掉
  “Press any key” 提示，则是另一类问题，可在控制台按键恢复。
- 阶段状态写入 `<WorkDir>\windows-vm-<VMName>.json`：重跑跳过所有 `done`
  阶段，只重试失败/未完成阶段。`-Plan` 不提权、只打印阶段计划。
- 下方步骤 1–5 的分步脚本保留，供手动或部分执行。

### 阶段 B · 测试验证

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-acceptance.ps1 `
  -SetupExe D:\vm\payload\flashserver-setup.exe -PayloadDir D:\vm\payload -Scenario all
```

- `-SetupExe` 指定要测试的 setup 二进制；`-PayloadDir` 需包含 Linux payload
  （`flashcli-linux-amd64`、`flashserver-linux-amd64`，以及场景需要的 agent）。
  发布物不单独提供 `flashserver-setup.exe`：可从
  `flashserver-embed-windows-amd64.zip`、桌面安装包中获取，或按对应 tag 构建。
- 为每个场景恢复 checkpoint、复制 setup/payload、在 guest 内执行阶段脚本、
  校验退出码，并写入证据和追加式 ledger。
- 重跑跳过已记录为通过的场景，并重跑失败/未完成场景；用 `-RetryFailed` 连同已记录为
  通过的场景一起重跑。
- `-ValidateOnly` 不提权、不改 VM，只打印 setup 二进制报告的版本、checkpoint
  和 ledger 状态。

该环境是手动验收（Hyper-V、管理员权限、guest 桌面），不是
`scripts/test.sh` 的 profile，不在 CI 中运行。它驱动 setup 引擎场景，也通过
`scripts/run-installer-smoke.ps1` 运行真实 Inno 安装器 smoke
（`tests/release/windows_package.ps1` 为 clean-VM checkpoint 调用它）。VHDX/ISO
不进入 git。

## 前置条件

| 输入 | 干净环境 | 含基线环境 |
| --- | --- | --- |
| Windows 10/11 Pro/Enterprise + Hyper-V + `Default Switch` | 必需 | 必需 |
| 管理员权限 | 一次 UAC | 一次 UAC |
| 8 GB+ 内存、60 GB+ 可用磁盘 | 必需 | 必需 |
| 官方 Windows 11 Enterprise Evaluation ISO | 必需（`-VhdxPath` 时除外） | 必需（`-VhdxPath` 时除外） |
| answer ISO | 自动生成 | 自动生成 |
| 宿主 WSL（含 `genisoimage`） | 生成 answer ISO 时需要（`-VhdxPath` 时不需要） | 生成 answer ISO 时需要（`-VhdxPath` 时不需要） |
| `flashserver-setup.exe` + bin payload | 可选 | 必需 |
| 官方 App Installer MSIX + x64 依赖 | 可选 | 必需 |
| 官方 WSL MSI | 可选 | 必需 |
| Ubuntu rootfs 压缩包 | 可选（场景 06 必需） | 可选 |

运行测试矩阵另外需要 `-SetupExe` 与 `-PayloadDir`；基线列描述
`-WithBaseline` 所需资源。`New-AnswerIso.ps1` 通过宿主 WSL 生成 answer ISO；
没有 WSL 时可用 Windows ADK `oscdimg` 手工生成。

ISO 链接与 SHA256 见 `versions.lock`；App Installer 与 WSL MSI 条目记录固定
版本和哈希。宿主机 WSL 仅用于 `genisoimage` 生成 answer ISO（guest 内无 WSL）。

## 文件

```text
answer/Autounattend.xml        # zh-CN、Enterprise Evaluation index 1、本地管理员
scripts/New-Environment.ps1    # 一键准备环境（可断点续跑）
scripts/New-AnswerIso.ps1      # 通过宿主 WSL 生成 answer ISO
scripts/New-TestVM.ps1         # 创建 Gen2/vTPM/SecureBoot/nested VM（ISO 或 -VhdxPath）
scripts/Send-VMBootKey.ps1     # 发送“按任意键从 CD 启动”；-Restart 重试启动
scripts/Wait-TestVM.ps1        # 等待 PowerShell Direct 并记录 guest 状态
scripts/New-VMCheckpoint.ps1   # 创建命名 checkpoint（VM 必须已关机）
scripts/Restore-VMCheckpoint.ps1 # 关机、恢复 checkpoint、可选启动
scripts/ensure-no-wsl.ps1      # guest：注销发行版、删除 AppX、禁用功能
scripts/GuestLib.ps1           # PowerShell Direct 辅助与交互式任务运行器
scripts/collect-evidence.ps1   # 复制 guest 状态/日志到证据目录
scripts/run-acceptance.ps1     # 场景驱动脚本（可续跑，-SetupExe）
scripts/run-installer-smoke.ps1 # 在 clean checkpoint 运行 native/WSL 安装器 smoke
scenarios/*.ps1                # guest 侧阶段脚本
versions.lock                  # ISO/VM/answer 来源与哈希
```

## 1. 放置并校验 ISO

```powershell
$iso = 'D:\vm\iso\win11-enterprise-eval-zh-cn.iso'
Get-FileHash -Algorithm SHA256 $iso
# 与 versions.lock 对比
```

## 2. 生成 answer ISO

answer 文件作为第二个 DVD 挂载，Windows Setup 会在根目录找到
`Autounattend.xml`。

```bash
# 宿主机 WSL，不是 guest
cd /mnt/d/vm
mkdir -p answer
cp <repo>/tests/release/windows-vm/answer/Autounattend.xml answer/
genisoimage -quiet -o answer.iso -J -R -V ANSWER answer
```

`genisoimage` 属于 `genisoimage` 包（`apt-get install genisoimage`）。

也可以在管理员 PowerShell 中运行：`.\scripts\New-AnswerIso.ps1 -OutIso D:\vm\answer.iso`
（若宿主默认 WSL 发行版不是要使用的那一个，传 `-WslDistro`）。

## 3. 创建并安装 VM

在**管理员 PowerShell**中运行（需要点 UAC）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-TestVM.ps1 `
  -VMName FLASHTEST-W11 `
  -Root D:\vm\vms `
  -IsoPath D:\vm\iso\win11-enterprise-eval-zh-cn.iso `
  -AnswerIso D:\vm\answer.iso `
  -MemoryGB 8 -CPU 4 -DiskGB 128
```

脚本创建 Gen2 + vTPM + Secure Boot + nested 的 VM 并启动 ISO。
日志：`D:\vm\vms\FLASHTEST-W11-create.log`。

Windows ISO 会等待按键（`Press any key to boot from CD or DVD`）。
`New-TestVM.ps1` 会通过 Hyper-V 控制台自动发送按键。如果 VM 停在 UEFI
boot summary，管理员运行：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\Send-VMBootKey.ps1 -Restart
```

## 4. 等待安装并检查状态

管理员运行：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\Wait-TestVM.ps1
```

最多等待 45 分钟，通过 PowerShell Direct（`vagrant` / `vagrant`）连接，
然后写入 `D:\vm\vms\FLASHTEST-W11-state.txt`：OS build、WSL 可执行文件/包、
App Installer、`wsl --status`/`--list` 输出。

若超时，打开 Hyper-V Manager / `vmconnect` 完成 OOBE 提示后再运行。

## 5. 移除 WSL 并建立基线 checkpoint

首次启动后：

1. 通过 PowerShell Direct 在 guest 内运行 `scripts/ensure-no-wsl.ps1`。
2. 重启并确认 `wsl --status` / `wsl --list --quiet` 失败、无 WSL AppX、
   无发行版。
3. 关机后创建基线 checkpoint：

   ```powershell
   powershell -File .\scripts\New-VMCheckpoint.ps1 -VMName FLASHTEST-W11 -Name clean-no-wsl-v3 -Replace
   ```

场景使用的 checkpoint（首次安装成功后各创建一次；
`scripts/run-acceptance.ps1` 会在每个场景前恢复）：

| Checkpoint | 状态 |
| --- | --- |
| `clean-no-wsl-v2` | 原始干净 Windows：未安装 WSL 运行时更新、无发行版、功能关闭 |
| `clean-no-wsl-v3` | 同样保持 WSL 功能关闭且无发行版，但已安装签名的 App Installer 与官方 WSL MSI（由 `-WithBaseline` 安装） |
| `installed-logon` | 默认安装成功（WSL 运行时 + 发行版 + flashserver） |
| `wsl-ready-logon` | WSL 运行时已安装、功能已启用、无发行版 |
| `wsl-ready-logon`（配合 `-UbuntuRootfs`） | 同上，并暂存 `C:\flashcli-test\ubuntu-rootfs.tar.xz` 供场景 06 使用 |

带 `-logon` 的 checkpoint 在 `AutoAdminLogon=1` 时创建，恢复后会直接进入
`vagrant` 交互式会话；若 checkpoint 是在自动登录计数耗尽后创建，恢复后停在
锁屏，场景运行器会因等待交互式会话而失败。

`scripts/Restore-VMCheckpoint.ps1 -VMName FLASHTEST-W11 -Name <checkpoint>`
会关机、恢复 checkpoint，并可选启动。

评估版镜像自带 App Installer 1.21，其 `winget.exe` 未签名，Setup 会按设计
拒绝 Store 路径，而 legacy `wsl.exe` stub 又要求手动 `wsl --update`。
`New-Environment -WithBaseline` 会在创建 `clean-no-wsl-v3` 前安装
`versions.lock` 中 `test_assets` 指定的 App Installer 与官方 WSL MSI；这与
Windows Update 执行的更新一致，属于基线的一部分，不是绕过。若手动创建
checkpoint，请先安装这两个组件并确认 winget 签名为 `Valid`、WSL CLI 为 MSI 版本。

## 6. guest 自动化模型

Setup 会校验拥有登录会话的交互式 Windows shell，因此拒绝在 PowerShell
Direct 会话中运行。场景脚本由计划任务 `FlashcliGuestTask`（交互式登录、最高
权限）执行；`scripts/GuestLib.ps1` 首次使用时注册该任务。任务在 `vagrant`
控制台会话中运行脚本，写入 `C:\flashcli-test\task.log` 和 `task.exit`。
`Invoke-GuestScript` 负责复制脚本、触发任务、等待退出并返回两者。

## 7. 复用 golden VHDX

预先准备好的干净 Windows 磁盘是“确定的一键环境”的推荐输入：

- 用 ISO 构建一次（阶段 A），在干净无 WSL 状态时关机，复制**基线 `.vhdx`**
  （不是 `.avhdx` 差分盘）到稳定位置，并记录 SHA256 到 `versions.lock`。
- 用正常入口从它启动新环境：

  ```powershell
  powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\New-Environment.ps1 `
    -VMName FLASHTEST-VHD `
    -VhdxPath D:\vm\golden\clean-no-wsl.vhdx `
    -WithBaseline ...
  ```

  `New-Environment` 会把磁盘复制到新 VM、直接启动 Windows、重建
  `clean-no-wsl-v2` / `clean-no-wsl-v3` 并生成基线；不再重复 Windows Setup、ISO
  启动提示或 OOBE。
- golden 磁盘放在本地或内部存储并记录 SHA256，**不要上传到公网 CDN**：
  它包含测试凭据和 Windows 评估版镜像。可复现的来源是从官方 ISO 重建；
  VHDX 是快速、确定的缓存。
- 单个 VHDX 不包含 checkpoint；`New-Environment` 会重新创建。
- 评估版 90 天到期后 `slmgr /rearm`（次数有限）或从 ISO 重建；
  ISO 本身不会过期。

## 8. 运行场景

在任意 PowerShell 中运行；脚本只请求一次管理员权限：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\run-acceptance.ps1 `
  -SetupExe D:\vm\payload\flashserver-setup.exe `
  -PayloadDir D:\vm\payload `
  -Scenario all
```

`-ValidateOnly` 只打印 setup 二进制报告的版本、checkpoint 与 ledger 状态，
不改任何东西。

`-Scenario` 可指定下表中的一项或 `all`。每个场景会恢复对应 checkpoint、
启动 VM、等待 PowerShell Direct、复制 setup 与 payload、执行阶段脚本、校验
退出码，并把证据写入 `dist/windows-vm-evidence/<scenario>-<timestamp>/`
（guest 状态、setup 日志、WinGet 日志、progress 文件、恢复记录）。

| 场景 | Checkpoint | 阶段 | 预期 |
| --- | --- | --- | --- |
| `01-default-install` | `clean-no-wsl-v3` | 安装、重启、再安装 | `3` 然后 `0` |
| `02-move-wsl-dir` | `installed-logon` | `--wsl-dir C:\wsl-flashcli --allow-global-wsl-shutdown` | `0`，Lxss `BasePath` 已移动 |
| `03-preflight-retry` | `clean-no-wsl-v2` | 未决记录，再改 `preflight-failed` | `2` 然后 `3` |
| `04-legacy-reuse` | `installed-logon` | 有 keepalive、无 marker | `0`，marker 已迁移 |
| `05-vmp-recover` | `installed-logon` | 禁用 VMP、重启、安装 | `0` 然后 `3` |
| `06-cancel-install` | `wsl-ready-logon` | 导入中取消 | `2`，不进入后续步骤；若导入已完成则保留发行版与恢复记录供检查，随后由场景清理 |
| `07-uninstall-purge` | `installed-logon` | `--uninstall --purge-settings` | `0`，保留 WSL |
| `08-clean-host-messages` | `clean-no-wsl-v3` | zh-CN 干净主机 | `3` |
| `09-no-appinstaller`（可选） | `wsl-ready-logon` | 删除 App Installer 后导入 rootfs | Setup 退出码（回退路径仍须安装成功） |

`-CleanCheckpoint` 选择带基线前置组件的 checkpoint（默认 `clean-no-wsl-v3`），
`-PreflightCheckpoint` 选择场景 03 使用的原始 checkpoint（默认 `clean-no-wsl-v2`）。

### Clean VM 安装器 smoke（发布证据）

真实的 Windows 安装器 smoke 可以在一次性 VM 中运行，宿主仍负责构建安装包并按常规
运行 `gate`：

```powershell
$env:FLASHCLI_WINDOWS_INSTALL_SMOKE_VM = 'FLASHTEST-VHD'
# native：clean-no-wsl-v3（默认）；WSL：wsl-ready-logon（默认）
python scripts/test.py install_smoke
```

宿主构建两种安装器，把各安装包和期望的 payload 哈希复制进 guest，运行
`scenarios/11-installer-smoke.ps1`（真实静默安装、进度断言、运行时/Agent/payload
校验、卸载与清理），随后恢复 checkpoint。native checkpoint 验证干净安装 native；
WSL checkpoint 先验证干净安装 WSL，再验证 **WSL 覆盖安装 WSL**、**WSL→native 切换**、
**native→WSL 切换**，每个阶段检查 flavor、Agent-ready 健康状态、payload 哈希和清理。native 使用
`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`（默认 `clean-no-wsl-v3`）；WSL
使用 `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`（默认 `wsl-ready-logon`）。
`dist/windows-package.json` 与 `dist/windows-wsl-package.json` 均记录
`host_install_override: false` 与 `clean_vm` 信息；干净证据不得设置
`FLASHCLI_ALLOW_HOST_INSTALL_SMOKE`。若 checkpoint 尚未暂存 rootfs，宿主可使用
`D:\WSL\rootfs\noble-server-cloudimg-amd64-root.tar.xz`。
Windows `install_smoke` 步骤硬超时 1800s（预期预算 900s），每个 VM 场景默认超时
1200s。

`all` 只运行 01–08。09 为可选项：评估版把 Microsoft App Installer 作为 Windows
系统组件，`Remove-AppxPackage` 返回 `0x80070032`，无法建立“无 App Installer”
前提；无 WinGet 回退由 01a/01b 覆盖（内置 App Installer 1.21 签名无效）。

默认安装路径取决于镜像与网络：当内置 App Installer 的 `winget.exe` 具有有效
Microsoft 签名时，安装器通过 WinGet/Microsoft Store 安装 WSL；否则走文档化的
兼容路径。若干净 Windows 11 镜像内置的是 legacy `wsl.exe` stub，安装器会
拒绝无人值守的 `wsl --update`；此时在拥有 WSL 的账户下手动 `wsl --update`
后重跑 Setup，或先安装当前版 App Installer 再重测。

### Store 部署卡住

部分网络中 Microsoft Store 的 WSL 部署会停在
`Started MSStore package execution`：`winget` 空闲、没有 Store 连接，Setup
在 30 分钟 WinGet 超时后记录 `stage=unknown` 并留下 `winget` 进程。随后内置
`wsl.exe` stub 会不断拉起
`wsl.exe --update --confirm --prompt-before-exit`，因此
`--reset-wsl-recovery --confirm-store-idle` 会以
`Store/WSL installer processes are active` 正确拒绝。

本环境使用的测试步骤：

1. 结束 `winget` 和挂起的 `wsl --update` 子进程。
2. 安装已签名的 WSL MSI（`versions.lock` 中 `test_assets.wsl_msi`），校验
   Authenticode 签名；`wsl --version` 应为 3.x。
3. 若 `--reset-wsl-recovery` 因运行时已健康仍拒绝，用
   `scenarios/10b-manual-reset.ps1` 只清理过期记录。
4. 重新运行 Setup。默认名称 `flashserver_ubuntu` 直接使用 TUNA/USTC 镜像导入
   Ubuntu rootfs，不依赖 Store；只有自定义 `--distro` 才走 `wsl --install -d`，
   并在 90 秒后回退到该 rootfs。

## 排障

- **UAC 被取消**：批准 `New-Environment.ps1` 或 `run-acceptance.ps1` 弹出的
  单次提权请求；分步脚本需要在管理员 PowerShell 中运行。
- **Default Switch 不存在**：创建名为 `Default Switch` 的交换机；当前 harness 脚本
  硬编码该名称。
- **PowerShell Direct 失败**：确认 guest 已完成启动、`vagrant` 本地管理员存在、
  集成服务运行。
- **OOBE 停住**：用 `vmconnect` 完成语言/账户/网络提示，再运行等待脚本。
- **Store/WinGet 不可用**：记录网络/代理状态；安装器可能走 CLI 兼容路径。
- **评估版过期**：rearm 或用记录的 ISO 重建。

## 已知限制

- 仅用于测试；`vagrant` 密码和自动登录是刻意设置的弱凭据。
- 部分 Hyper-V 主机上新 Gen2 VM 的 Windows ISO UEFI 引导器会加载失败
  （`Virtual Machine Boot Summary: The boot loader failed`），即使 ISO 哈希
  正确；请用 `-VhdxPath` 复用干净磁盘，或修复/重建 VM 后再试 ISO。
- 复制 VHDX 未 sysprep 会产生重复 SID；安装器/VM 测试可接受，域/生产环境不可用。
  需要时使用 `sysprep /generalize`。
- 嵌套 WSL2 依赖宿主 CPU/固件与 Hyper-V 配置。
- golden VHDX 和 ISO 体积大，放在 git 之外。
