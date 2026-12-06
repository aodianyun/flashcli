# FlashHub 应用 manifest 规范（v1）

<p align="right"><a href="app_manifest_standard.md">English</a> · <strong>简体中文</strong></p>

**应用 manifest**（`flashcli-application`）描述一个 FlashHub 应用如何安装、需要哪些模型
bundle。它只是声明式数据：FlashHub 拥有 manifest，`flashcli` 按下面的规则执行。

本文档是 `app_format_version: 1` 的权威定义，与 FlashHub 当前实际下发的内容一致；由
[plans/application_install_plan.zh-CN.md](plans/application_install_plan.zh-CN.md) 引用。

## 流程

```mermaid
flowchart LR
  K["app key"] --> M["manifest"]
  M --> P{"平台是否支持?"}
  P -- 否 --> S["结束"]
  P -- 是 --> I["执行安装命令"]
  I --> B["准备默认模型"]
  B --> C["执行应用配置（setup.scripts）"]
  C --> D["就绪（模型由网关按需启动）"]
```

## 格式与版本

| 字段 | 含义 |
|---|---|
| `format` | 固定 `flashcli-application` |
| `app_format_version` | manifest 规范版本。当前 `1` 并冻结；破坏性变更才升版本，旧 host 必须拒绝 |
| `protocol_version` | FlashHub ↔ flashcli 协议版本。当前 `1`，与应用版本无关 |
| `version` | 应用版本。**不可变**：同一版本不得以不同内容重新发布 |

未知的**顶层**字段忽略（向前兼容）；必填字段缺失或非法时拒绝，并指出字段名；
`app_format_version` 不支持时拒绝并提示升级。

## App key

```text
[namespace/]name[:version]
```

- `namespace` 是 FlashHub 组织（`xym`、`YaomuAI` 等）
- 省略 `version` 解析最新版本；安装应固定版本
- `GET /api/v1/apps/{namespace}/{name}` 与
  `GET /api/v1/apps/{namespace}/{name}:{version}` 返回 manifest

## 字段

| 字段 | 必填 | 语义 |
|---|---|---|
| `format` | 是 | `flashcli-application` |
| `app_format_version` | 是 | `1` |
| `protocol_version` | 是 | `1` |
| `name` | 是 | 应用名，必须与 app key 的 name 一致 |
| `version` | 是 | 不可变的应用版本 |
| `display_name` | 否 | 客户端展示名 |
| `supported.os` | 是 | `windows`、`linux`、`darwin` |
| `supported.arch` | 是 | `x86_64`、`arm64`（`amd64` 归一化为 `x86_64`） |
| `install.commands` | 是 | `<os>` 或 `<os>/<arch>` → 下载 URL **或** shell 命令 |
| `model.bundles[]` | 是 | 应用使用的模型 |
| `model.bundles[].model` | 是 | 规范写法为**模型 id** `namespace/name[:version]`（例如 `google/gemma-4-E2B-it:1.0.1` 或 `google/gemma-4-E2B-it`）；namespace 必填，版本可省略（默认最新版本）。`model.bundles[].bundle` 是废弃别名，语义完全相同 |
| `model.bundles[].default` | 否 | 默认准备该模型（缺省 `false`） |
| `model.bundles[].serve.options` | 否 | 传给 `flashcli serve` 的选项（必须由 bundle 声明） |
| `config[]` | 否 | 预留的配置规则；v1 为空数组 |
| `setup.scripts[]` | 否 | 客户端配置脚本（模型就绪后写入应用配置） |

## install.commands

- 键为 `<os>`（`windows`/`linux`/`darwin`）或 `<os>/<arch>`（如 `darwin/arm64`）；
  host 优先使用更具体的键，找不到再回退 `<os>`
- 值要么是 **URL**（下载页或安装包），要么是 **shell 命令**（`curl … | bash`、
  `irm … | iex`）
- URL **不会自动下载**：host 打印（可选打开），安装记录为 `manual`
- shell 命令必须显式确认（`[y/N]`）；非交互且没有 `--yes` 时**跳过**并记录
  `skipped`，绝不静默执行
- 命令失败立即终止安装（不再准备模型）

## model.bundles

- `model.bundles[].model` 是**模型 id** `namespace/name[:version]`。namespace
  必填，裸名直接拒绝（不搜索、不猜测）。版本可省略：`google/gemma-4-E2B-it`
  解析到最新版本，`google/gemma-4-E2B-it:1.0.1` 则锁定该版本。host 会通过
  FlashHub 模型接口解析为具体的 bundle 仓库（`organization/name:version`，例如
  `xym/gemma4_e2b_it:1.0.1`），再准备 bundle
- `model.bundles[].bundle` 是 `model` 的**废弃别名**，两者内容相同，都是模型 id；
  新 manifest 必须写 `model`；两者同时存在时以 `model` 为准
- 无论写在 `model` 还是旧 `bundle` 键下，每个模型 id **必须**经 FlashHub catalog
  解析；版本可省略，默认解析到最新版本。不存在单独的 bundle ref 透传路径：解析
  失败就报错，不会猜测或当作原始 bundle ref 使用
- host 逐个**串行**准备**所有** `default: true` 的模型（bundle 树、venv、权重）；
  `--bundle` 可覆盖选择，若没有任何 default 则使用第一个。安装到此为止，
  **不会启动**模型
- setup 脚本的 `{model}` 使用应用层可见的**模型 id**（例如
  `google/gemma-4-E2B-it:1.0.1`），绝不能使用内部解析后的 bundle ref。网关会用
  设备别名缓存把模型 id 解析到已安装的 bundle；应用及其配置永远看不到
  `xym/...` 这类 bundle 仓库
- 推理由 flashserver 网关按需启动，resident start/stop 由调度器负责。应用没有模型端口、
  child endpoint，也没有 `app start` 命令
- `serve.options` 以 `--flag value` 形式转发；选项名与默认值仍由 bundle 的
  `serve_options` 决定

## 更新模型 bundle

bundle 版本是**不可变**的：cache key、marker 和权重 store 都由版本/revision 派生，
因此在同一版本下替换 bundle 内容不会被 `run`/`serve`/`pull` 识别（缓存视为完整）。

更新步骤：

1. 发布新的 bundle 版本（例如 `xym/demo:1.0.2`），包含新内容/权重 revision。
2. 把应用 manifest 的 `model.bundles[].model` 改成新的模型 id；如果流程要求应用
   版本不可变，同时发布新的应用版本。
3. 重新安装应用（桌面端「重新安装」，或 `flashcli app install <app> --force`）。

重新安装会重新拉取 manifest、保留缓存、准备新 bundle；安装**不会启动**模型。随后点
「应用配置」（或 `flashcli app setup`）针对新的接入地址执行已确认的 setup 脚本；模型
由调度器按需启动。旧缓存不会自动删除，确认不再需要时用
`flashcli bundle clean --all <old-ref>` 清理。

新的**应用**版本是一个新的 app key：安装新版本并卸载旧版本。同一应用版本下直接
更新 model id 也支持重新安装，但发布新应用版本才是符合不可变约定的路径。

如果确实需要在**同一版本**下刷新缓存（例如可变的 `main` revision 或缓存修复），模型页
提供 **更多 → 重新同步**，仅在模型未运行时可用。它调用
`POST /api/v1/models/preload {"model": "...", "force": true}`（CLI：`flashcli pull <model> --force`），
重新下载 bundle 树/manifest 并重新校验权重。这是修复路径；正常内容更新应发布新的 bundle
版本。

## config（预留）

`config` 属于 schema，但 v1 应用全部发布空数组。host 必须接受并忽略未知条目；
通过 `config` 的配置改写待格式定稿后单独规范。v1 的客户端配置钩子请使用
`setup.scripts`。

## setup.scripts（客户端配置）

可选的客户端脚本列表，在应用模型就绪后配置已安装的应用。脚本会拿到应用的连接
信息，写入应用自己的配置文件（例如新增一个 OpenAI 兼容的自定义模型）。

| 字段 | 必填 | 语义 |
|---|---|---|
| `key` | 是 | 应用内唯一标识；用于确认记忆和日志 |
| `kind` | 是 | `python`（v1） |
| `url` | 是 | 脚本的 HTTPS 地址，由客户端下载 |
| `sha256` | 是 | 64 位十六进制；必须与下载内容一致，否则不执行 |
| `args` | 否 | 显式 argv 模板；每一项都会追加 |

```json
"setup": {
  "scripts": [{
    "key": "workbuddy",
    "kind": "python",
    "url": "https://flashhub-cdn.aodianyun.com/tools/model-setup/model_setup_workbuddy.py",
    "sha256": "…64 位…",
    "args": ["{base_url}", "{model}", "--api-key {api_key}"]
  }]
}
```

规则：

- 占位符仅 `{base_url}`、`{model}`、`{api_key}`（已安装应用的连接信息）；未知占位符非法
- `args` 每一项替换后追加；可以包含空格，替换后按空格拆成 argv token
  （v1 中值不能含空格）。写成 `"--api-key {api_key}"`，不要写 `"--api-key={api_key}"`
- 脚本在**客户端 home 上下文**中、应用模型准备完成后执行；桌面端负责确认，flashserver
  在 WSL 中运行时会把 `HOME` 映射到客户端 home，从而写入应用的真实配置。网关连接地址稳定，
  daemon 重启恢复时会重放已保存的脚本，因此脚本必须可重复执行
- 在 setup/配置时确认选择（桌面端确认框；CLI 对每个脚本提示）。确认的脚本定义
  （URL/`sha256`/args）、key 和客户端 home 都会持久化，daemon 重启恢复应用后会在激活后
  重放同一组脚本（无需重新拉取 manifest；脚本仍会拿到当前
  `{base_url}`/`{model}`/`{api_key}`）。全部不选则清空保存的选择。
- 脚本按 manifest 顺序执行；第一个失败会停止后续脚本并写入应用日志，运行中的应用
  保持 `ready`
- 执行前下载并校验 `sha256`；不匹配会重试一次（CDN 边缘可能短暂返回旧版本），仍不匹配
  则只写入应用日志、绝不执行，也不把运行中的应用标成失败。校验通过的脚本按 `sha256`
  缓存在 `~/.flashcli/setup-cache/`，恢复时可离线重放
- 脚本只能修改应用自身的配置
- 应用版本不可变：新增/修改 `setup` 脚本时发布新的应用版本

## 由 host 决定的行为

manifest 刻意**不**定义：

- **模型端口/端点** —— 应用没有模型端口、PID 或 child endpoint；调度器在内部启动
  resident，并通过网关转发流量
- **健康检查** —— 调度器探测 resident 的 `/health`（native 后端同时接受 `/healthz`）
- **服务生命周期** —— resident start/stop 由常驻 `flashserver` 调度器负责；应用不监管、
  也不启动模型进程
- **配置文件** —— `config[]` 在 v1 不涉及；`setup.scripts` 是客户端钩子
  （host 提供连接信息并校验脚本）
- **系统能力** —— 由模型 bundle 预检
- **下载完整性** —— 安装命令无校验和（由用户确认）；`setup.scripts` 必须提供 `sha256`

## 示例

### GUI 应用（URL 安装）

```json
{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "YaomuStudio",
  "version": "1.0.0",
  "display_name": "YaomuStudio",
  "supported": {"os": ["windows", "linux"], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {
    "windows": "https://example.com/YaoMuStudio-win-x64.exe",
    "linux": "https://example.com/YaoMuStudio-linux-x64.AppImage"
  }},
  "model": {"bundles": [
    {"model": "YaomuAI/melband-roformer:1.0.11", "default": true, "serve": {"options": {}}},
    {"model": "YaomuAI/qwen3_asr:1.0.1", "default": true, "serve": {"options": {}}}
  ]},
  "config": []
}
```

### CLI 应用（shell 安装）

```json
{
  "format": "flashcli-application",
  "app_format_version": 1,
  "protocol_version": 1,
  "name": "grok",
  "version": "1.0.0",
  "display_name": "Grok CLI",
  "supported": {"os": ["linux", "darwin", "windows"], "arch": ["x86_64", "arm64"]},
  "install": {"commands": {
    "darwin/arm64": "curl -fsSL https://x.ai/cli/install.sh | bash",
    "linux": "curl -fsSL https://x.ai/cli/install.sh | bash",
    "windows": "irm https://x.ai/cli/install.ps1 | iex"
  }},
  "model": {"bundles": [
    {"model": "google/gemma-4-E2B-it:1.0.1", "default": true, "serve": {"options": {}}}
  ]},
  "config": []
}
```

## 兼容规则

- 新增可选字段保持 `app_format_version: 1`
- `model.bundles[].model` 是规范字段，接受模型 id（`namespace/name` 或
  `namespace/name:version`）；旧 `bundle` 键作为同义别名继续可读。host 通过
  FlashHub 模型接口解析所有模型 id（省略版本时取最新），无法解析即报错
  （不搜索、不猜测、不原样透传）
- `app_format_version` 对这种新增字段保持 `1`。只设置 `model` 的 manifest 需要
  支持该标准的 host；在仍需兼容旧 host 时请同时保留 `bundle`
- 删除字段或新增必填字段必须升到 `2`；host 拒绝更高版本而不是猜测
- host 回显 manifest 时必须保留未知顶层字段与未知 `config[]` 条目
