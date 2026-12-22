# flashserver：桌面客户端

<p align="right"><a href="flashserver_desktop.md">English</a> · <strong>简体中文</strong></p>

Windows 和 Linux 安装包内置 `flashcli-desktop`（Rust + egui/eframe，不用 WebView，无控制台窗口）。
实时状态走 `/api/v1/ws`，命令走 HTTP。每个用户会话只运行一个实例：再次启动会尝试
唤醒已有窗口并退出。Linux 使用共享 `flashserver` 运行时和 systemd 服务；客户端可用
`--api-url` 或 `FLASHCLI_DESKTOP_API_URL` 指向非默认端点。
安装与自行构建见 [../desktop/README.md](../desktop/README.md)。

## 功能

侧边栏顺序：**应用 → 模型 → 状态 → 日志 → 设置**。

- **状态** —— GPU/显存/CPU/内存卡片与 5 分钟曲线、服务与磁盘卡片、当前 API 地址。
- **模型** —— 本地缓存 + FlashHub 搜索；分开展示 Bundle / 运行时 / 权重 / 派生运行时缓存大小（含超容量警告）；
  磁盘预加载/卸载、磁盘 preload 状态、调度器 resident 状态（`starting`、`ready`、`busy`、`draining`、`stopping`）
  与活动请求数；多选清理。本地行显示规范化的对外 model id（`namespace/model:version`），并以接口返回的展示字段
  `bundle_ref` 作为次要文本；详情展示 model id、bundle ref、上游模型/来源/revision
  的映射关系、能力、owned_by、大小、变体和缓存路径。加载输入框接受 FlashHub 模型 ID（`namespace/model[:version]`）或本地模型名称，本地名称解析为对应 model id，未知值交给服务端按 FlashHub 模型解析。已缓存模型
  还提供 **更多 → 重新同步**，点击后弹出确认框：默认勾选「重新从 FlashHub 解析该模型」，
  按模型最初请求的形式（`requested`）重新解析：不带版本的 id 解析到当前默认版本，固定版本
  保持原版本；其他已缓存版本仍会列出，同一 model+version 若解析出不同 ref，会在未
  loaded/busy 时替换旧 ref。「强制重新校验并重新下载（force）」默认不勾选：目标版本已就绪
  时只更新别名/计划。不勾选重新解析则按当前版本重拉，仅用于可变 revision 的修复。不带版本
  重新同步切到新版本后，完成提示会给出“清理旧版本”入口（不会隐式删除旧版本）。模型运行中
  时不可用，正常更新应发布新的 bundle 版本。使用 → **请求测试** 会立即打开 **请求日志**
  窗口：先显示 POST URL/请求体、
  实时耗时和“请求已发送”状态，请求结束后追加响应或错误体与最终耗时。窗口一直保留到手动关闭
  （复制/关闭/×）；状态栏只保留一行摘要。推理由网关提供，resident 由调度器按需启动；
  桌面不提供应用级模型启停。FlashHub 搜索按**模型**展示：行内显示 `model_name`（如
  `ibm-granite/granite-4.0-h-350m`）、分类、版本/版本数、下载数、更新时间（硬件标签见
  悬停提示）；同一个模型可能有多个 bundle 仓库和发布组织，因此列表不显示某一个仓库或
  发布方，避免误导。行内提供等宽 **复制**（完整
  模型名，可直接用于 OpenAI 调用）、**预加载**（已缓存时变为红色 **卸载**，与本地模型一致）
  和 **详情** 按钮；**详情** 会按需读取最新版本、**预估大小**、文件数、下载数、更新时间和
  硬件（列表接口不返回大小/版本）。设备未绑定组织
  （`organization_id=0`）时，页面显示空列表；不回退到
  公共目录。需要设备过滤请在 FlashHub 绑定设备/组织。
- **应用** —— 左侧独立菜单页：封面卡片网格（上方封面按原图比例完整显示，下方名称、
  版本 · domain、简介；应用以 name（`name[:version]`）为键，`user.username` 仅作发布者
  展示；搜索与 domain 过滤各占一行；分类顺序固定为
  全部、通用Agent、专用Agent、音视频制作，其余 domain 按字母序追加）+ 详情区展示能拿到的信息
  （发布者/下载量/状态、简介、supported OS/arch、各平台安装命令、依赖模型与
  serve options、本地状态与模型（仅应用层 model id；bundle ref 不对外）、网关接入地址），并支持安装/配置/卸载；数据全部来自
  `flashserver` 的 `/api/v1/apps`。应用列表和 manifest 每次请求都从 FlashHub 实时获取
  （本地不缓存 manifest）；桌面端在内存中保留当前列表/详情，修改 manifest 后请点
  「刷新」或重新选择应用。「刷新」会绕过客户端与 HTTP 缓存重新下载全部应用封面，
  失败的封面会在下一次列表刷新时重试。应用版本不可变，应发布新版本而不是原地修改。点「安装」会先展示
  manifest 的安装步骤：脚本在
  **客户端 OS 本地执行**（Windows 应用装在 Windows，不在 WSL；其他系统用 `sh -c`），
  安装包 URL（.exe/.msi/.dmg/.pkg）在确认后**下载并运行**，普通页面链接在浏览器打开；
  只有选择「运行脚本并安装 / 下载并安装」才会执行，「跳过」则只准备模型。应用生命周期是
  **安装安装包 -> 准备模型 -> 执行配置**，没有应用启停步骤；安装只负责安装应用并**准备**
  模型，**不会启动**模型；模型准备与模型页预加载使用同一个 preload job/状态，安装期间模型页
  会显示相同的「准备中」状态和进度。「应用配置」是单独操作，写入 flashserver 网关连接
  （`http://<host>:8790/v1`）并执行 `setup.scripts`，同样不会启动模型。应用配置使用应用层
  模型 id（如 `google/...`），不会写入内部 bundle ref。详情操作只有「安装/重新安装」
  「应用配置/重新配置应用」「卸载」，没有应用启停或运行中状态；prepared/ready 都展示网关连接。守护进程
  收到缺少 `install_command`（`client`/`run`/`skip`）的安装请求会拒绝执行。平台校验与
  命令选择使用客户端 OS/arch（`client_os`/`client_arch`）。若 manifest 声明
  `setup.scripts`，应用配置时会弹出确认框选择要执行的脚本；按顺序执行，先校验 `sha256`，
  并把客户端 home 映射到 WSL 写入应用配置。确认的脚本定义、key 与客户端 home 会被保存。
  某个脚本失败会记录日志、显示在应用上并停止后续脚本；详情区提供「应用配置」按钮，
  可重跑选中的脚本。最近一次配置输出会保存在应用上（`last_log`）。
  安装进度直接显示在详情区；进度文本与横幅使用模型 id，绝不显示内部 bundle ref。同一时间只安装一个应用：
  安装中的卡片显示「安装中 · 阶段 xx%」与进度条，页面顶部显示安装横幅，其他应用的操作被禁用。
  domain/分类取自接口返回（FlashHub 的 `category` 会归一为 `domain`），不再写死。
  卸载会删除安装记录；勾选「同时删除模型缓存」会额外删除该应用的模型缓存
  （bundle、权重、运行时和派生运行时缓存；重新安装需重新下载），但不会卸载应用自身安装的程序与数据。
  日志分三类：应用安装/准备日志（详情区显示最近 8 行，点「查看完整日志」看全部、可复制）、
  模型 serve 日志（模型页 → 更多 → 查看日志，可另存为）、服务日志（左侧「日志」页）。
- **日志** —— 服务日志（左侧「日志」页，可清空/另存为）与模型 serve 日志
  （模型页 → 更多 → 查看日志）。服务日志包含 API 调用（方法/路径/状态/耗时，敏感字段
  脱敏）、后台任务步骤（应用安装/配置、模型预加载/重新同步）、setup 脚本输出、
  清理/卸载，并持久化到 `~/.flashcli/logs/flashserver.log`（4 MiB 轮转，保留 `.1`），
  重启后仍可查看。页面首次加载后通过 `/api/v1/ws` 实时追加新日志；成功的状态/日志轮询请求
  不会写入日志。应用详情另有最近配置日志与「查看完整日志」。
- **设置** —— 服务启停、开机启动、国内镜像、共享缓存清理、WSL 资源与防火墙端口、
  调度（空闲停止 `idle_stop_seconds`，0 关闭；最大驻留模型数 `max_loaded`，0 不限制，调小不会停止正在运行的模型）、
  主题（`Ctrl+T`）、关于（设备信息弹窗、**License 设置**弹窗、API 文档、本地控制台）。
  License 弹窗通过仅 loopback 的设备信息载荷读取当前生效的完整 License 码（支持复制），
  通过 `PATCH /api/v1/settings`（`flashhub.license_code`）保存或清除并触发重新上报；
  `GET /api/v1/settings` 本身只返回掩码尾号。Linux 设置页还有
  **数据访问**：授权运行时服务账户只读或读写整个用户目录或指定目录（首次启动对话框
  默认整个用户目录、读写）。

破坏性操作（停止服务、关闭开机启动、卸载模型、退出）都会二次确认；耗时操作显示进度
遮罩并弹出结果提示。

## 模型生命周期

**预加载**下载 Bundle/权重并准备运行时/venv（以及派生运行时缓存目录），不启动 serve；**卸载**会删除 Bundle、权重、运行时和派生运行时缓存，确认后提供两种方式：
最多等待 30 秒让进行中的请求结束，或立即强制停止（会中断请求并取消进行中的 preload）。
两种方式都会删除磁盘资产。resident 启停由 flashserver 调度器负责；桌面只展示状态，推理走网关。

- 下载串行执行：有任务进行中时禁用加载/下载。对 resident 模型发起强制预加载返回
  HTTP 409，需先卸载。
- 进度（Bundle 同步、运行时、权重）显示 model id、阶段、字节数和百分比；校验失败的
  下载会自动重试。
- 模型大小 = Bundle + 该模型运行时 + 权重 + 派生运行时缓存。权重按实际来源 key
  `store/<source>/<repo>@<revision>-<hash>` 缓存，解析到同一 key 的 bundle 版本共享
  （合计按权重 key 去重）；每个 bundle 版本有独立的运行时目录和派生运行时缓存。
  模型详情显示运行时缓存大小/容量及超出容量警告。
- 设置中通过 `PATCH /api/v1/settings {"mirror":{"enabled":true}}` 切换国内镜像，
  并只清理共享缓存（下载缓存、基础 Python、uv，以及旧设备或无法识别旧 marker 的模型
  缓存）；当前模型的 Bundle/权重/运行时/派生运行时缓存均在模型页清理。磁盘占用面板把
  旧设备模型缓存单独显示为 `stale_models` 行，派生运行时缓存显示为 `runtime_cache` 汇总；
  二者都已计入主要存储区域（`runtime_cache` 包含在 `models` 中），因此仅作展示，清理对话框将 `stale_models` 计入共享
  缓存大小而不是总量。

## Windows UI 验收测试

`tests/e2e/desktop/verify_desktop_ui.ps1` 通过 Windows UI Automation（AccessKit）驱动真实桌面
窗口，连接正在运行的 `flashserver`，不使用 mock API；脚本使用临时
`LOCALAPPDATA`，不会改动正常桌面连接状态，并在成功、失败或超时后删除该临时状态。

`python scripts/test.py desktop` 是受支持的入口。默认运行 `windows-wsl` 目标（当前唯一实现的
自动目标；原生 Windows/Linux 目标预留），并自动准备一次性 daemon：

- `tests/e2e/desktop/run_desktop_acceptance.py` 会清理之前中断运行留下的状态，按当前源码构建
  缺失/过期的 Linux `flashcli`/`flashserver` 开发二进制，并在一次性测试 WSL 发行版内以只读准备
  好的基础 home（`FLASHCLI_DESKTOP_BASE_HOME`，默认
  `/root/.flashcli/desktop-acceptance-base`）为 lowerdir 用 overlayfs 创建每次隔离的 home。
  基础 home 必须带已缓存的 serve 模型/bundle/runtime；测试不会修改它。
- 测试使用当前 `flashserver`/`flashcli` 在空闲回环端口启动 daemon，并把 `FLASHCLI_HOME` 指向
  本次 overlay。若 WSL 无法直连 FlashHub，harness 会启动临时宿主回环 HTTP 代理并让 daemon
  使用它；若 WSL 可直连则不启动代理。
- 它从 `GET /api/v1/models` 发现已缓存的可 serve model id（或使用
  `FLASHCLI_DESKTOP_MODELS`；bundle ref 会被忽略）再执行流程。默认完整流程需要三个模型
  （前两个 = 调度/UI，第三个 = 一次性卸载模型）；基础 home 只有一两个模型时设置
  `FLASHCLI_DESKTOP_MULTI=0` 跑单模型 UI 流程。
- 无论成功、失败、超时还是取消，都会停止 daemon 及子进程、卸载并删除本次 overlay/home、关闭
  代理和端口、校验端口已关闭，并终止一次性测试发行版。可安全重跑，不残留可变 daemon/app 状态。

仍支持显式一次性 daemon 模式：自行设置 `FLASHCLI_DESKTOP_API_URL`（以及
`FLASHCLI_DESKTOP_MODELS`、`FLASHCLI_DESKTOP_WSL_DISTRO`、`FLASHCLI_DESKTOP_WSL_HOME`）；此时
preflight 要求带一次性缓存副本的一次性 daemon，绝不能指向用户宿主安装或宿主运行时 WSL 发行版
（`flashserver_ubuntu`），并且会校验目标而不只检查 `/health`。完整门禁前第一个模型必须停止；
自动 harness 每次都会启动全新 daemon。

```powershell
$env:FLASHCLI_DESKTOP_MULTI = "0"   # 可选：单模型 UI-only 运行
python scripts/test.py desktop
```

需要先存在 release 版 `desktop/target/release/flashcli-desktop.exe`
（`cargo build --release --manifest-path desktop/Cargo.toml`）。

每个流程是独立桌面进程，并有独立超时（`FLASHCLI_DESKTOP_FLOW_TIMEOUT`，默认
240 秒）：超时的流程会被终止并报告失败，其余流程继续执行。默认顺序：

```text
preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler
```

- `preload` 和 `unload` 最先执行，负责主要的模型磁盘缓存生命周期：preload
  修复/重新同步第一个模型（包含删除一个权重文件后重新拉取）；unload 删除第三个
  （一次性）模型。
- `models`（参数）和 `request` 只读；`ui`、`app` 不删除模型缓存，但 `app` 会真实
  安装/配置/卸载应用状态，`ui` 会保存调度设置。`ui` 的卸载对话框始终取消。
- `hub` 为可选项（`FLASHCLI_DESKTOP_HUB=1`），通过真实 FlashHub 拉取删除并恢复权重
  文件。
- `scheduler` 是多模型 resident/LRU/淘汰流程，最后执行并带 `-NoUnload`，不删除缓存；
  它可能留下 resident，这些 resident 随一次性 daemon/home 一起清理。
- `FLASHCLI_DESKTOP_MULTI=0` 跳过 scheduler/unload（以及第三个模型要求），只跑 UI。

单独调试时也可以直接调用：

```powershell
powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_ui.ps1 `
  -ApiUrl http://127.0.0.1:8793 `
  -ModelRef xym/hunyuan_05b_instruct_rtx:1.0.0
```

默认 `-UnloadMode Cancel` 只打开并取消卸载对话框。对**隔离的缓存副本**使用
`-UnloadMode Graceful` 或 `-UnloadMode Force` 可验证真实停止/删除路径
（`Graceful` 最多等待 30 秒；`Force` 中断进行中的请求）。

`desktop` profile 按场景分别启动独立桌面进程（`-Flow`）：

| 流程 | 验证内容 |
|------|----------|
| `preload` | 重新同步确认框（仅在勾选校验时 force；默认按记录的形式重新解析模型）、真实修复拉取（删除一个权重文件后点击详情「加载」）、按模型名称手动加载。 |
| `models` | 未运行模型：详情 → 参数（`恢复默认`/`保存`/关闭）。 |
| `unload` | resident 的一次性模型：卸载对话框取消；非取消模式走真实停止/删除。 |
| `app` | 真实应用生命周期：列表 → 选择 → 安装（daemon 任务；外部 npm 安装脚本走产品自带的「跳过脚本」路径）→ 配置（首次）→ 配置（重跑）→ 卸载 → 重装 → 配置 → 再卸载。完整日志、配置、卸载对话框都会被真实点击。 |
| `ui`（默认） | 五个标签页、状态页卡片与布局、应用列表/搜索/刷新、使用/信息/模型日志对话框、resident 清理排除、卸载的等待/强制选项、FlashHub 控件、服务日志与清空、设置控件、主题切换、缓存对话框、退出对话框、返回状态页。 |
| `hub` | 真实 FlashHub 搜索、复制、预加载/卸载与详情，以及多连接下载路径。较重，且需要设备已绑定目录（未绑定设备列表为空）；使用 `FLASHCLI_DESKTOP_HUB=1` 开启。 |

应用流程使用 `xym/openhands`（其默认模型需已缓存）。设置
`FLASHCLI_DESKTOP_APPS=0` 可跳过。原生另存为对话框、服务停止/开机启动/防火墙
修改仍需手工验证，因为它们会修改宿主或打开原生对话框。

多模型 resident/淘汰/调度流程默认包含在 `desktop` profile 中，最后执行并带
`-NoUnload`。它通过真实的「使用 → 请求测试」分别请求两个模型，校验响应与
resident 状态（一张 8 GiB 卡放不下两个时，校验资源驱动的 LRU 淘汰），**不删除**
缓存；卸载由独立的 unload 流程负责：

```powershell
powershell -ExecutionPolicy Bypass -File tests/e2e/desktop/verify_desktop_multi_model.ps1 `
  -ApiUrl http://127.0.0.1:8793 `
  -ModelRefs xym/ernie45_0p3b_rtx:1.0.0,xym/hunyuan_05b_instruct_rtx:1.0.0 `
  -NoUnload
```

## 启动参数与局域网访问

每个模型的启动参数来自 bundle 的 `serve_options`（`flashcli-bundle.json`，含 v4 环境
overlay），再加上端口：

- child serve 始终绑定 loopback（`127.0.0.1`）；保存的 LAN 地址会被忽略，因为 child
  endpoint 只在网关内部使用。
- `port`：`0` 用任意空闲端口；固定端口会先检查占用。
- 参数留空表示用 bundle 默认值；非空值以 `--flag value` 追加到 `flashcli serve`。
  `serve_options` 里的 `host`/`ip`/`port` 由上面的字段表示，不会重复追加。
- 保存在 `$FLASHCLI_HOME/flashserver/serve-options.json`（API 与桌面端共用；CLI 不写 serve 参数）；
  下次 resident 启动时生效。

只有 flashserver 网关（`addr`、`public_host`、可选 `token`）是对外访问面。其他设备访问：

1. 设置 → WSL 资源 → 局域网访问 会向 `%USERPROFILE%\.wslconfig` 写入
   `networkingMode=mirrored`。
2. 客户端请求 UAC，按设置放行 Private/Domain 的 TCP 入站端口（留空 = 所有 TCP，
   例如 `18000-18999`）。
3. 应用设置会重启 WSL 和 `flashserver`，正在运行的模型会中断。

同一面板可修改 `.wslconfig` 的 `memory`/`processors`/`swap`（留空用 WSL 默认值：
内存 50%、全部逻辑 CPU、Swap 25%）。`autoMemoryReclaim=gradual` 默认开启：空闲时把
可回收的 page cache 还给 Windows，避免 WSL 长时间占着内存；代价是之后再次加载模型可能
需要重新读盘（稍慢）。这些设置对所有 WSL2 发行版生效，并需要重启 WSL。镜像网络需要
Windows 11 22H2+。公网访问还需要额外的 Public 规则和路由器端口映射；不要在没有
token 的情况下直接暴露 API。

## 设置与文件

桌面端**不持久化应用/模型数据**：已安装应用、模型就绪、安装/任务进度和日志都从
flashserver（`/api/v1/*`）读取，只在内存中用于展示。下面这些文件只保存连接与 UI
偏好，桌面端不会写自己的应用/模型数据库。

- Windows：`%LOCALAPPDATA%\flashcli-desktop\settings.json` —— 主题、防火墙端口、
  停止时是否关闭 WSL；`distro.txt` —— 客户端控制的 WSL 发行版
  （`flashserver_ubuntu`，或旧 `Ubuntu`）；`api-url.txt` —— 守护进程地址
  （可能不是默认端口）。
- Linux：`~/.config/flashcli-desktop/settings.json` —— 主题、一次性数据访问决定，以及
  所选目录与只读/读写（真正的授权在文件 POSIX ACL 上，不在该文件中）；
  `~/.config/flashcli-desktop/api-url.txt` —— 可选的守护进程地址。没有该文件时
  客户端读取 `/etc/flashserver/api-url`，再回退到 `http://127.0.0.1:8790`。

### 数据访问（Linux）

`flashserver` 以独立的 `flashserver` 系统账户运行，默认读不到登录用户的文件。首次
启动会弹一次对话框：默认授权整个用户目录（**读写**）；用户可改为只读、指定目录
（每个目录可单独选择只读/读写），或暂不授权。之后可在 **设置 → 数据访问** 中修改。
桌面端以登录用户身份执行 `setfacl`；daemon 从不修改权限，只通过仅 loopback 的
`GET /api/v1/access/capabilities` 与 `POST /api/v1/access/check` 报告结果。授权仅限
本机：连接远程 daemon 的桌面端会隐藏该面板，需要改用上传文件。

已授权目录下新建的文件会继承默认 ACL；从别处移动进来的文件会保留自己的 ACL，若模型
报 `permission denied`，重新应用一次授权即可。只修改属于登录用户的条目：`sudo` 留下的
root 文件（或以 root 解压的应用）会被跳过，不会让整次授权失败。授权写在用户文件上，因此
包升级和运行时重装都不会丢失；桌面端在打开设置页时会复查并逐个显示 ✓/✗。撤销后立即失去
访问权限。ACL 需要文件系统支持（ext4/xfs/btrfs）；exFAT/NTFS 挂载不支持。授权目录后，
模型（以及任何能引用该路径的本机 API 调用方）都能读到这些内容，因此只共享必要的最小目录，
不要把密钥目录纳入授权；读写授权还会允许模型修改或删除这些文件。

主题默认深色，启动时直接应用（不受 Windows 应用主题影响）。服务状态与开机启动相互
独立：停止不会关闭开机启动，开自启也不会启停服务。

服务的启动/停止与开机启动优先走本地 `flashserver-agent`（Linux：
`/run/flashcli/control.json`，`0640`、组 `flashcli`；Windows：
`%LOCALAPPDATA%\flashcli-desktop\agent\control.json`）。Agent 每次重启都会换随机端口和
token，因此桌面端每次操作都重新读取该文件，并在连接失败或 `401` 时短暂重试。Windows
上“停止服务时同时关闭 WSL 发行版”会作为
`POST /v1/runtime/stop {"close_wsl":true|false}` 传给 Agent；停止总会结束 keepalive，
只有 `close_wsl` 才会终止发行版。Agent 缺失、停止、卡死或版本过旧时，回退到
`systemctl`（Linux 用 `pkexec`，Windows WSL 形态用 `wsl.exe -u root`）或 native
Windows 的 `flashserver-setup --start-service`/`--stop-service`；开机启动回退到
`flashserver-setup --enable-autostart`。只有 WSL 回退路径才会由桌面端自己执行
`wsl --terminate`。用户不在 `flashcli` 组时会明确提示重新登录或执行
`usermod -aG flashcli`。5 秒健康检查保证显示状态准确。
