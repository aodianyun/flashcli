# flashcli Model Bundle 发布标准（format_version 4）

<p align="right"><a href="bundle_publish_standard.md">English</a> · <strong>简体中文</strong></p>

面向 **第三方 Bundle 构建方** 的对外规范：发布到 FlashHub 时 **必须** 满足的目录结构、`flashcli-bundle.json` 字段、entry 约定、构建溯源与 native 制品命名。

---

## 1. 概述

| 概念 | 说明 |
|------|------|
| **Model Bundle** | 一次发布的推理 runtime 制品：manifest + Python entry + 可选 `flash_rt/` + 按环境分包的 `.so` |
| **format_version** | 固定 **4** |
| **protocol_version** | `flashcli-bundle` 协议 API 版本，当前为 **1** |
| **权重** | **不** 打进 bundle；在 manifest 声明，由终端用户首次运行时拉取 |
| **版本** | 由 FlashHub ref（`flashcli-bundle/<name>:<version>`）固定，不使用版本文件 |
| **构建溯源** | 发布 manifest 的 `build.sources[]`（`name` + `source` + `commit`） |

**Python 与仅原生 bundle。** 常规 bundle 使用 Python `entry`，并可选携带 `flash_rt/` 树；`flash_rt/` 可位于 bundle 根，也可位于某个 environment 的 runtime 目录内。**仅原生** bundle 把 `entry.kind` 设为 `native-abi` 或 `native-exec`（见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) §6–7）：**不带** Python entry、**不带** `flash_rt/`，C 库放在选中的 runtime 目录（例如 `runtime/<runtime-dir>/substrate/`）。

**Windows Python 原生扩展。** Windows 环境 cell 使用 `.pyd` 作为 Python 原生扩展模块（例如 `flash_rt_kernels-{abi}-sm120-cu130-windows-x86_64-py312.pyd`）；Unix cell 使用 `.so`。两者遵循相同的布局和命名规则，扩展名与环境 OS 一致（`windows` -> `.pyd`，`linux`/`macos` -> `.so`）。环境键的 OS 段应统一使用 `windows`。runtime 目录也可以只包含 Python 源码（没有原生文件），此时它是纯 Python 环境根目录。

**v4 模型。** 一个 bundle = 一个模型 + 一个执行实现；平台差异放 `environments`。v4 不允许 `variants`、`backends`、`entries`；不同模型/后端拆成不同 bundle。

终端用户通过 inline ref（`flashcli-bundle/<name>:<version>`）获取 bundle。flashcli 先下载 `flashcli-bundle.json`，匹配宿主环境，再只下载该 environment 声明的 runtime 目录。选中 runtime 目录之外的所有文件都是公共文件，每个 environment 都会下载。

**布局契约。** 布局层面的硬要求只有：

1. bundle 根存在 `flashcli-bundle.json`，且符合本规范；
2. manifest 声明的所有相对路径都存在且不逃逸 bundle 根：entry 模块文件、environment `runtime` 目录、native `library` / `preload` glob；
3. entry 可 import 且符合执行契约；声明了的 native 库可加载；
4. 只下载选中 environment 声明的 runtime 目录；所有已声明 runtime 目录之外的文件都是公共文件，每个 environment 都会下载。
5. 派生的 `runtime_cache` 产物绝不随 bundle 发布；它们在运行时创建于 `$FLASHCLI_MODELS_DIR/derived/`（§3.4.3）。

其余都是约定或建议：目录是否叫 `runtime/`、`flash_rt/` 是共享还是 per-environment、以及各 runtime 是否共享代码。按 environment 隔离的布局见 §2.3。

### 1.1 分类规范（强制补充）

**基础契约（无单独补充）：** 非 OCR 的 VLM、embedding/rerank，以及标准 image engine-serve bundle 由本规范加 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) 覆盖。LLM bundle 还需遵循 [bundle_llm_standard.zh-CN.md](bundle_llm_standard.zh-CN.md)。下表列出所有分类补充规范。

部分模型分类有额外的服务与打包规则。属于这些分类的 bundle **必须**同时满足对应分类规范；不满足则不可发布。

| 分类 | FlashHub tag | 规范 | 常见集成方式 |
|---|---|---|---|
| LLM | `LLM` | [bundle_llm_standard.zh-CN.md](bundle_llm_standard.zh-CN.md) | engine + capability（`ServeEngine.chat`） |
| ASR | `ASR` | [bundle_asr_standard.zh-CN.md](bundle_asr_standard.zh-CN.md) | engine（`ServeEngine.transcribe`）或 script |
| TTS | `TTS` | [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md) | engine（`ServeEngine.speech`） |
| OCR | `VLM`（OCR） | [bundle_ocr_standard.zh-CN.md](bundle_ocr_standard.zh-CN.md) | engine + `register_routes` |
| 音频分离 | `audio-model` | [bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md) | engine + `register_routes` |
| 音频生成（非 TTS） | `audio-model` | [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) | engine（`openai.audios`） |
| 音乐生成 | `audio-model` | [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md) | engine（`openai.music`） |
| 图像生成 | `image-model` | [bundle_image_standard.zh-CN.md](bundle_image_standard.zh-CN.md) | engine（`openai.images.*`） |
| 视频生成 | `video-model` | [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) | engine（`openai.videos`） |
| 视频擦除 | `video-model` | [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md) | engine + `register_routes` |

这些文档只补充本规范，不覆盖本规范；它们只规定分类特有规则，通用 manifest、布局、`runtime_cache` 和启动要求仍以本规范为准，不在分类规范中重复。flashserver `/v1` 网关会把分类自定义路径（`/v1/ocr*`、`/v1/audio/spec`、`/v1/audio/separations`、`/v1/video/erase*`）透传到模型 serve 端点，因此它们与标准路由使用同一个 base URL。

### 1.2 共享运行时中的本地路径

部分 bundle 允许以**服务端本地路径**作为本地执行的便利形式（例如
`audio_path`、`output_directory`，或本地图片路径选项）。在 flashserver 共享
运行时中，daemon 以独立服务账户运行，因此这些路径只能访问登录用户通过桌面
「设置 → 数据访问」授权的目录；其他机器上的客户端没有共享文件系统。

- 接受本地路径的 bundle 必须同时支持上传（multipart、base64 或 data URL）
  或 `http(s)` URL；共享部署下应默认关闭本地路径，或要求显式配置根目录。
- 写入服务端本地目录的产物必须通过下载路由暴露，或内联返回；只返回主机路径
  的响应对远程客户端不可用。
- bundle 不负责管理 ACL：桌面端把所选目录的读（或读写）权限授予服务账户，
  bundle 只读写 host 暴露的路径。
- 分类规范保留各自的选项名、默认值与错误码；本节是适用于所有分类的共享部署
  规则。

---

## 2. FlashHub 发布目录结构

上传 **整个发布树根目录**（保持相对路径不变）。FlashHub 语义化 API 返回 `data.files[]`，每项含 `download_url`、`file_name`、`file_size`、`md5_hash`；`download_url` 路径须与下表一致。

runtime 目录由 `environments.<key>.runtime` 声明，可以是发布根下的任意相对路径；下文示例中的 `runtime/` 前缀只是约定，不是强制要求。选中 environment 的 runtime 目录之外的文件都是公共文件，每个 environment 都会下载。

### 2.1 单环境（示例：pi05_libero）

下面的根 `runtime/<runtime-dir>/` 布局是常见约定，不是强制要求。per-environment 布局见 §2.3。

```text
my_bundle/                              ← 上传根（版本目录内容）
├── flashcli-bundle.json                ← 必填；最先被拉取
├── run.py                              ← entry.run 模块
├── _pi05_compat.py                     ← bundle 内 helper（可选，随源码上传）
├── flash_rt/                           ← FlashRT Python 树（不含 .so）
│   ├── __init__.py
│   ├── api.py
│   └── …
└── runtime/
    └── sm120-cu130-linux-x86_64-py312/ ← runtime 目录名任意
        ├── flash_rt_kernels-{abi}-sm120-cu130-linux-x86_64-py312.so
        └── flash_rt_fa2-{abi}-sm120-cu130-linux-x86_64-py312.so
```

### 2.2 一个 bundle 多环境

`environments` 是唯一的平台矩阵；OS/GPU/CUDA/Python 差异放在 environments，不放在不同 ref。

```text
my_bundle/
├── flashcli-bundle.json
├── run.py
├── flash_rt/
└── runtime/
    ├── sm89-cu124-linux-x86_64-py312/
    │   ├── flash_rt_kernels-…-py312.so
    │   └── flash_rt_fa2-…-py312.so
    └── sm120-cu130-linux-x86_64-py312/
        ├── flash_rt_kernels-…-py312.so
        └── flash_rt_fa2-…-py312.so
```

### 2.3 每个 environment 独立根目录（推荐用于代码隔离）

把每个 environment 的 entry、helper、可选 `flash_rt/` 和 native 库直接放在它声明的 runtime 目录下：

```text
my_bundle/
├── flashcli-bundle.json
├── sm89-cu124-linux-x86_64-py312/
│   ├── run.py
│   ├── _helper.py
│   ├── flash_rt/
│   └── flash_rt_kernels-{abi}-sm89-cu124-linux-x86_64-py312.so
└── sm120-cu130-linux-x86_64-py312/
    ├── run.py
    ├── _helper.py
    ├── flash_rt/
    └── flash_rt_kernels-{abi}-sm120-cu130-linux-x86_64-py312.so
```

这种布局下 `environments.<key>.runtime` 指向整个 environment 目录（例如 `"runtime": "sm89-cu124-linux-x86_64-py312"`），因此整个单元只会为该 environment 下载。所有已声明 runtime 目录之外的文件都是公共文件，会为所有 environment 下载。不需要共享的文件必须放进对应 environment 的 runtime 目录。

manifest 把每个 environment 指向整个目录，并指定自己的 entry：

```json
"environments": {
  "sm89-cu124-linux-x86_64-py312": {
    "runtime": "sm89-cu124-linux-x86_64-py312",
    "entry": {
      "run": { "module": "sm89-cu124-linux-x86_64-py312.run", "attr": "RunEngine" }
    }
  },
  "sm120-cu130-linux-x86_64-py312": {
    "runtime": "sm120-cu130-linux-x86_64-py312",
    "entry": {
      "run": { "module": "sm120-cu130-linux-x86_64-py312.run", "attr": "RunEngine" }
    }
  }
}
```

native `.so` 直接从 runtime 目录查找，请直接放在该目录下，不要再嵌套一层 `runtime/`。

### 2.4 发布包必须最小（强制）

发布树**必须最小**，不能只做到“没有 build 脚本”：

- 只包含 manifest、entry 模块/helper、可选的 entry 可达 `flash_rt/` 模块，以及 `environments` 声明的 runtime 目录。
- `flash_rt/` 可选；存在时只 staging entry 可达的模块。不得携带无关模型、frontend、测试、reference、示例、文档、缓存或未使用的可选模块。
- 只有 manifest 声明的 option 或 environment 能触达的可选模块才允许保留；“以防万一”的文件不可发布。
- 当前环境发布只放当前一个 runtime 单元；完整矩阵只放 `environments` 列出的单元。

裁剪由 build/pack 负责：bundle build 脚本必须 staging 最小发布树，`pack` 只能复制 `RELEASE_PACK_FILES` + 选中的 runtime 单元。

### 2.5 不应出现在发布包中的内容

| 路径 / 文件 | 原因 |
|-------------|------|
| bundle 根目录下的 `flash_rt_*.so`/`.pyd` | native 必须位于该 environment 声明的 runtime 目录 |
| `build.sh`、`.build-*`、测试、refs、示例、文档、缓存 | 非推理必需 |
| 未使用的 `flash_rt` 模型/frontend/backend 模块 | entry 不可达，增大发布包 |
| `flash_rt/` 内 `.so` / `.pyc` / `__pycache__` | `flash_rt/` 只放 Python 源码 |
| 模型权重 checkpoint | 由 manifest `weights` / `extra_weights` 声明外部拉取 |
| 顶层 `runtime`、`variants`、`backends`、`entries` | v4 使用 `environments`；这些字段不属于 v4 |

### 2.6 Bundle ref（供集成方参考）

```text
flashcli-bundle/<name>:<version>
```

示例：

```bash
flashcli run flashcli-bundle/pi05_libero:1.0.5
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0
```

- OS/GPU/CUDA/Python 由 host 从 `environments` 选择，**不** 写进 ref。
- 本地开发：`flashcli run bundles/<name>`（目录须含 `flashcli-bundle.json`）。

完整语法：[model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

### 2.7 启动精度等级 `--accuracy-level`

`--accuracy-level` 是 bundle 级选项：`flashcli` 只原样透传，不解释该值。支持精度动态切换的 bundle 必须使用这个统一参数（`accuracy_level`，flag `--accuracy-level`）；该参数必须真正切换推理策略，不能只接收而忽略。该要求由 bundle 评审保证，host 不做运行时校验；等级到策略的映射由 bundle 定义。

| 项 | 说明 |
|----|------|
| 取值 | `0 < level <= 1.0` |
| `1.0` | bundle 选择最高精度的推理策略 |
| `< 1.0` | bundle 可选择更快或更低成本的推理策略，可能损失精度 |
| 默认 | `0.99`（由 bundle 声明为 `default`） |

透传方式：

- **engine 模式**：在 bundle 支持的 entry 对应的 `run_options` / `serve_options` 中声明该选项（有 `variants` 时写在 `variants.<name>` 下），`phase` 用 `load`；`flashcli_bundle` 推理进程会把值作为 `accuracy_level` 关键字传给 `RunEngine.load` / `ServeEngine.load`：

  ```json
  {
    "name": "accuracy_level",
    "type": "float",
    "default": 0.99,
    "phase": "load",
    "help": "Startup precision level in (0, 1.0]; 1.0 = highest accuracy."
  }
  ```

- **script 模式**：REF 之后的 bundle 参数按原样传给 `main(argv)`（`--checkpoint`、`--no-auto-install` 等宿主参数会被剥离），由 entry 自行解析 `--accuracy-level`。
- **native 模式**：`native-exec` 和 `native-abi` session 会收到未声明的 `--flags` 字符串选项；纯 `native-abi` 不转发参数。

bundle 必须自行校验取值：`<= 0`、`> 1.0`、`NaN`、`Inf` 都应拒绝；省略时使用 `0.99`。engine 模式的 argparse 已拒绝非数字输入但不校验范围，script 和 native 路径需自行校验类型与范围。

---

## 3. `flashcli-bundle.json` 配置详解

### 3.0 作者 manifest 与生成物

**源码目录中的 `flashcli-bundle.json` 是权威、完整的作者文件**，由发布者手写并在 PR 中评审。build/pack/release **不得** 修改它。

生成物（不提交）：

| 文件 | 由谁写 | 内容 |
|------|--------|------|
| `.build/manifest-overlay.json` | `build.sh` / matrix finalize | 构建元数据：`build`、扫描出的 runtime 单元、`python_abi` |
| `dist/flashcli-bundle.json` | `pack.sh` | 可发布 manifest = 作者 manifest + 选中 runtime 映射 + `build` 溯源 |

脚本契约：

- **build / matrix cell** 可把 tagged native 库加到 environment 的 runtime 目录（示例：`runtime/<env>/`，native-only 用 `runtime/<env>/substrate/`），可写 `.build/manifest-overlay.json`；**不得** 改 `flashcli-bundle.json`。
- **pack** 只读作者 manifest，把选中的 runtime 单元复制到 manifest 声明的路径，合并 overlay 的 `build`，只写 `dist/flashcli-bundle.json`。
- **pack 默认** 只处理当前宿主环境；完整矩阵用 `--all-envs` / `--verify-matrix`。
- 终端用户与 FlashHub 消费 **`dist/flashcli-bundle.json`**，不是单独 overlay。

### 3.1 全局字段

| 字段 | 必填 | 说明 |
|------|------|------|
| `format` | 是 | 固定 `"flashcli-model-bundle"` |
| `format_version` | 是 | 固定 **4** |
| `protocol_version` | 是 | 固定 **1**（与 flashcli 所带协议一致） |
| `name` | 是 | bundle 标识（仅描述）；与 FlashHub 仓库名一致只是可读性约定 |
| `description` | 建议 | 用户可读说明 |
| `defaults` | 是 | 所有环境共享的模型配置 |
| `environments` | 是 | 非空 env key → 平台覆盖；native entry 必须有 `runtime`，纯 Python/CPU 环境可省略 |
| `build` | 生成 | FlashRT/构建溯源；由 pack 写入 `dist/` |
| `system` | 可选 | 运行时需要的系统能力（见 §3.4.1） |
| `resources` | GPU runtime 必填 | 与模型无关的准入资源需求（见 §3.4.2） |
| `runtime_cache` | 条件 | bundle 自有派生运行时缓存预算（`capacity_bytes`；仅 v4；加载/启动存在可复用预处理产物时必填，见 §3.4.3、§4.7） |
| `runtime_abi_version` | 条件 | `native-abi` 必填，固定 **1** |
| `exec_protocol_version` | 条件 | `native-exec` 必填，固定 **1** |
| `variants` / `backends` / `entries` | 禁止 | v4 一个模型一个实现；拆分 bundle |

### 3.2 `defaults.entry`

`defaults.entry` 定义所有 environment 共享的 capability。也可以在 `environments.<key>.entry` 中只声明 per-environment entry；environment 还可以新增或覆盖某个 capability。`module` 始终相对 bundle 根，可以指向选中 runtime 目录内部。

```json
"entry": {
  "run": {
    "kind": "python",
    "module": "run",
    "attr": "RunEngine"
  },
  "serve": {
    "kind": "python",
    "module": "serve",
    "attr": "ServeEngine"
  }
}
```

| 子字段 | 说明 |
|--------|------|
| `run` / `serve` | capability；`run` 启用 `flashcli run`，`serve` 启用 `flashcli serve` |
| `kind` | `python`（默认）、`native-exec`、`native-abi` |
| `module` | 相对 bundle 根的 Python 模块名，可包含选中 runtime 目录内的路径（仅 Python） |
| `attr` | 类/可调用名（`RunEngine`/`ServeEngine` 或 script `main`） |
| `mode` | `engine`（默认）或 `script`（仅 Python） |
| `capabilities` | 仅 Python engine serve：要启用的 host 自有协议路由。缺省保持老行为 `["openai.chat"]`；显式 `[]` 关闭 host 推理路由。 |
| `concurrency` | 仅 Python engine serve：host 自有推理的并发数（默认 `1`）。`N > 1` 要求受门控方法为异步；同步方法会被拒绝。 |

一个 capability 只能有一个实现。native 后端使用 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) 定义的 `native` 块。

`serve.capabilities` 只控制 host 自有路由（`/health`、`/v1/models`、`/v1/models/{id}` 始终保留）。当前能力 ID 包括 `openai.chat`、`openai.responses`、`openai.completions`、`openai.embeddings`、`openai.moderations`、`openai.audio.*`、`openai.images.*`、`openai.videos`、`openai.audios`、`openai.music`、`openai.realtime`、`anthropic.messages`、`anthropic.count_tokens`、`anthropic.models`。未知或重复 ID 会使 `bundle validate` 失败。`register_routes` 仍用于自定义路由，并保持优先于 host 路由；但 host 保留路由（`/health`、`/v1/models*`、`/v1/responses/*`、`/v1/videos/*`、`/v1/audios/*`、`/v1/music/*`）除外，bundle 不得注册它们。它可返回 `(method, path)` 或 `(method, path, hold)` 元组来声明门控自定义路由（`hold` 为 `request` 或 `job`）；见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §1.3。能力行为与 `ServeEngine` 契约见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)。

`openai.*` 是 OpenAI 风格命名空间：既包含 OpenAI 兼容 ID，也包含已文档化的 flashcli 扩展 job ID（`openai.audios`、`openai.music`）。其路由归属规则见 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §4.1。

`serve.concurrency` 决定 host 共享推理门限的大小（默认 `1`）。所有 host 自有推理路由共用它，包括 chat、embedding、moderation、音频、图像以及视频/音频/音乐 job 创建。`> 1` 要求受门控方法为异步；`concurrency > 1` 时同步方法会被拒绝。

`flashcli bundle validate` 只检查该 manifest 字段、entry 文件，并对直接定义的 Python `ServeEngine` 类做 best-effort AST 方法检查（不需要 venv；导入/继承/动态类会跳过）。`concurrency > 1` 时同时检查受门控方法是否为异步；声明能力的对应方法还会在 `flashcli serve` / `flashserver` 加载引擎时强制检查；缺少方法或方法非异步会使 serve 启动失败。

### 3.3 `defaults.python_abi`

```json
"python_abi": "312"
```

- bundle venv 的 Python ABI，三位字符串。
- 必须与环境 key 的 `-py{PY}` 后缀一致。
- native-only bundle 省略；其 env key 无 Python 后缀。
- 仅当平台确实使用不同 ABI 时，environment 才覆盖它。

### 3.4 `defaults.python_dependencies`

```json
"python_dependencies": {
  "torch": { "package": "torch", "index": "auto" },
  "pip": ["numpy", "safetensors", "transformers<4.56", "pillow"]
}
```

| 键 | 说明 |
|----|------|
| `torch` | PyTorch wheel；`index: "auto"` 按宿主加速器选择。`index` 也接受 `rocm6.4`/`rocm10.2`（或 `rocm64`/`rocm102`）以及完整 index URL。不 import torch 的 bundle 设为 `false`：缺省视为安装 `torch`，因此 stub/测试 fixture 必须显式关闭。 |
| `pip` | 额外 pip 包 |

environment 定义 `python_dependencies` 时整体替换 defaults。

AMD bundle 如果 import torch，必须显式设置 ROCm `index`（或完整 wheel URL）。host 只有在能检测到 ROCm runtime tag 时才推断 `rocm*` index，不会在 AMD 上猜测 CUDA index。

### 3.4.1 `defaults.system`（可选）

声明 bundle entry 启动前需要的宿主能力。仅 v4 bundle 可以使用；host 会根据当前
操作系统把固定 capability token 映射到系统包。

```json
"system": {
  "requires": ["c-compiler", "python-headers"]
}
```

| 能力 | 用途 |
|---|---|
| `c-compiler` | C 编译，包括 Triton 运行时 C launcher |
| `cxx-compiler` | C++ extension |
| `python-headers` | bundle `python_abi` 对应的 `Python.h` |

规则：

- `requires` 是非空、无重复的字符串数组。
- `python-headers` 要求存在合法 `defaults.python_abi`。
- 未知 token 直接 validation 失败。
- 不支持 `system.optional`。
- bundle 不得提供任意包名或安装命令。
- `flashcli models show <ref>` 只显示状态，不安装。
- `run` / `serve` 在 bundle 上下文检查；缺失时给出系统包映射，或在 root 且
  `FLASHCLI_AUTO_INSTALL_SYSTEM` 允许时自动安装。

### 3.4.2 `defaults.resources`（flashserver 准入）

声明与模型无关的资源需求，供 `flashserver` placement 使用。bundle 不选择设备、
GPU id、`CUDA_VISIBLE_DEVICES` 或 placement 策略，这些由 host 决定。

```json
"resources": {
  "min_vram_mib": 12288,
  "gpu_count": 1,
  "min_ram_mib": 16384
}
```

- `min_vram_mib` — **每张 GPU** 需要的空闲显存（MiB）。按实测峰值填写；host 会额外
  预留较小的 `vram_headroom_mib` 余量（默认 512 MiB）。声明了 `resources` 块即进入严格
  校验：GPU runtime 必须包含 `min_vram_mib`，否则 `bundle validate` 失败。没有
  `resources` 块的 legacy bundle 只产生警告，并按保守的 6144 MiB placement 下限继续运行。
- `gpu_count` — 可选，默认 `1`。一个模型跨多少张 GPU；调度器按全有或全无预留。
- `min_ram_mib` — 可选，仅 CPU runtime。CPU placement 需要的空闲内存。只有不存在
  兼容 GPU runtime 时才使用 CPU。
- 只允许这三个字段。设备 id、placement 提示、策略或任何其他字段都会使
  `bundle validate` 失败。
- v4 environment overlay 可以覆盖该块。
- `resource_exhausted` 与 `no_compatible_runtime` 返回 `503`/`409` 准入语义；见
  [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)。

### 3.4.3 `defaults.runtime_cache`（条件）

声明 bundle 自有派生运行时缓存的磁盘预算。仅 `format_version: 4` bundle 可声明；v4 environment overlay 可覆盖该块。仅当 bundle 没有可复用的加载期预处理产物时可省略；存在可复用启动产物时**必须**声明并遵循 §4.7 的缓存复用要求。

```json
"runtime_cache": {
  "capacity_bytes": 21474836480
}
```

| 字段 | 规则 |
|---|---|
| `runtime_cache` | 条件对象（存在可复用启动预处理时必填，§4.7）；environment overlay 可替换 |
| `capacity_bytes` | 块存在时必填；正整数（字节）；不允许任何其他字段 |

- 未声明该块：host 不为该 bundle 创建或注入派生缓存目录。
- 声明后，host 为每个 bundle ref/版本创建并注入独立目录 `$FLASHCLI_MODELS_DIR/derived/<bundle-cache-key>/`（与 `CacheKeyFor` 相同的 key，例如 `<repo-name>/<version>/` 或 `<local-id>/local/`）。Python、`native-exec`、`native-abi` 均通过 `FLASHCLI_CACHE_DIR` / `{cache_dir}` 获得该路径，并可获得 `FLASHCLI_CACHE_CAPACITY_BYTES`。缓存目录不跨版本共享。
- **用途与允许内容。** `runtime_cache` 仅用于可复用的、由 bundle 声明的输入（bundle 文件、声明的权重、manifest 选项）派生出的模型工件；删除它只应导致重新计算。示例：量化/校准/旋转/转换后的 checkpoint tensor、由 checkpoint 派生的预处理器或 kernel 调优元数据，以及内部缓存 marker/锁/临时暂存文件。**禁止**存放：
  - 生成的推理结果或请求输出（图像、音频、视频、OCR 输出、文本响应）；
  - 持久化 job 存储或 job 元数据（例如 `job.json`、`output.mp4`、`audio.wav`）——它们属于各分类规范配置的输出/job-store 目录（音频/音乐见 [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) §10.2 与 [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md) §6；视频见 [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) §10.2）；图像和 OCR 输出内联返回，绝不缓存；
  - 用户上传、日志、密钥、下载的模型权重或 bundle 源文件。

  删除 `FLASHCLI_CACHE_DIR` 绝不能丢失用户数据、生成结果或持久化的 API 状态。
- bundle 拥有**全部**缓存内部逻辑：目录布局、entry key、schema/版本、锁、原子暂存/提交、marker、校验、旧条目清理，以及所有预处理（量化/校准/转换等）。host 不读取或修改内部文件。
- host 在 pull/preload/run/serve 准入时计算当前派生大小与 `needed = max(0, capacity_bytes - current_bytes)`，要求缓存父目录至少有 `needed` 的空闲空间。实际大小超过 `capacity_bytes` 只产生警告/状态（`over_capacity`）：host 绝不因超预算拒绝下一次运行/预加载，也绝不自动删除或做 LRU 淘汰。
- bundle 只应在 `FLASHCLI_CACHE_DIR` 内写入/删除；缺少 `FLASHCLI_CACHE_DIR` 表示旧 host 不支持持久缓存，除明确要求新版 host 外应继续无缓存运行。
- 清理是显式的并复用模型缓存清理：模型 clean / `bundle clean --all` 删除派生根目录；`bundle clean --runtime-cache` 或 API `parts: ["runtime_cache"]` 只删除派生缓存；`bundle clean --orphans` 删除没有可用 bundle marker 的派生缓存；共享缓存 clean 不会触碰它。
- host 路径检查强制 `$FLASHCLI_MODELS_DIR/derived/` 下的规范包含关系：缓存路径及其父目录必须是真实目录（不允许 symlink 逃逸或路径穿越），清理也只删除被包含的目录。bundle 代码属于可信代码；这些检查是包含/清理边界，不是 OS 沙箱。
- 可选 Python helper：`flashcli_bundle.cache.cache_dir()`（别名 `runtime_cache_dir()`）、`cache_capacity_bytes()`（别名 `runtime_cache_capacity_bytes()`）、`runtime_cache_contains()` 与 `safe_remove_runtime_cache_path()`。

### 3.5 `defaults.env`

engine 模式进入 entry 前注入的环境变量；值可用 `{models_dir}`、`{bundle_root}`，声明 `runtime_cache` 时还可用 `{cache_dir}`。environment 的 `env` 按 map 合并覆盖 defaults。script 模式不应用 `defaults.env`，只接收 §4.5 的 `FLASHCLI_*`。

### 3.6 `defaults.weights`

```json
"weights": {
  "source": "huggingface",
  "repo": "lerobot/pi05_libero_finetuned_v044",
  "revision": "0123456789abcdef0123456789abcdef01234567",
  "alternates": {
    "source": "modelscope",
    "repo": "lerobot/pi05_libero_finetuned_v044",
    "revision": "89abcdef0123456789abcdef0123456789abcdef"
  },
  "require_norm_stats": true
}
```

| 字段 | 说明 |
|------|------|
| `source` | `huggingface` 或 `modelscope`（主来源；兼容旧 host） |
| `repo` / `revision` | 模型 id + **完整 40 位 commit SHA（发布强制）** |
| `alternates` | 可选的**单个对象**，声明互补的另一个平台；仅 format_version 4 支持。存在时主来源与 `alternates` 必须恰好一个是 `huggingface`、一个是 `modelscope`（不能同 source、不能是数组）。筛选与就绪字段共享；两边各自可写 `repo`、`revision`（省略默认 `main`）和可选 `endpoint`。 |
| `allow_patterns` | 可选文件筛选；省略表示全量 |
| `require_norm_stats` | VLA 需要 norm stats 时设 `true` |
| `weights_dir` | 可选相对子目录；**默认不设置** |

主来源与 `alternates` 是同级下载来源。缓存目录按**实际选中的来源**计算（`source + repo + revision` 可读目录 + hash），位于 `~/.flashcli/models/store/<source>/...`；`extra_weights` 默认落在选中主权重 store 下的 `extra/<key>/`。拉取前会先检查所有已声明来源的本地缓存，命中任意完整可用缓存就直接使用（离线、不受镜像状态影响）；只有全部未命中才选择来源：优先 `FLASHCLI_WEIGHTS_SOURCE`（默认 `auto`；显式 `huggingface`/`modelscope` 必须匹配该多来源 block 已声明的来源，单来源 block 始终使用其唯一来源），`auto` 时看国内镜像开关（`mirror.Enabled()` 开启优先 ModelScope，关闭优先 Hugging Face）。选中的来源失败只重试，不会自动回退到另一个来源。

**发布强制：** 主来源和 `alternates` 的 `revision` 都必须是不可变的完整 commit SHA；`main`、`master`、分支名和移动 tag 都不允许用于已发布 bundle。固定用于验证的 commit，保证缓存权重与发布 bundle 可复现。`extra_weights.*.revision` 同样适用。发布方必须实际验证每个已声明来源可拉取（例如分别用 `FLASHCLI_WEIGHTS_SOURCE=huggingface` 和 `modelscope` 各 pull 一次）；`flashcli bundle validate` 只做静态格式检查。

新 v4 bundle 除非需要兼容旧布局，不要设 `weights_dir: "checkpoint"`。

### 3.7 `defaults.extra_weights`

```json
"extra_weights": {
  "tokenizer": {
    "source": "huggingface",
    "repo": "Qwen/Qwen3-1.7B",
    "revision": "0123456789abcdef",
    "allow_patterns": ["tokenizer.json", "tokenizer_config.json", "vocab.json", "merges.txt"]
  }
}
```

| 字段 | 说明 |
|------|------|
| `source` / `repo` / `revision` | sidecar 仓库坐标；`revision` 必须是完整不可变 commit SHA |
| `alternates` | 与 `weights` 相同的单个互补来源对象规则（可选，format_version 4） |
| `allow_patterns` / `require_any_patterns` | 下载/就绪筛选 |
| `weights_dir` | 可选相对路径；**默认 `extra/<key>`**（相对主 weights store） |
| `require_norm_stats` | 可选就绪条件 |

`weights_dir` 必须是相对路径，不能含 `..`。

### 3.7.1 `defaults.extra_pull`

`extra_pull` 的条目支持与 `weights` / `extra_weights` 相同的可选 `alternates` 对象；同样先检查所有声明来源的本地缓存，再按 `FLASHCLI_WEIGHTS_SOURCE` / 镜像规则选择来源。

### 3.8 `defaults.run_options` / `defaults.serve_options`

这是 bundle 专用 CLI 默认值的唯一来源，`flashcli --help` 从此生成。

| 字段 | 必填 | 说明 |
|------|------|------|
| `name` | 是 | Python keyword / CLI 名（snake_case） |
| `type` | 否 | `string`（默认）、`integer`、`float`、`boolean` |
| `default` | 否 | 用户省略时的值 |
| `help` | 是 | 帮助文本 |
| `phase` | 否 | run: `load`/`predict`；serve: `load`/`warmup` |
| `flag` | 否 | 长选项名；默认 `name` 的 `_` → `-` |

host 提供的 `--checkpoint`、`--host`、`--port` 不在这里声明。`--accuracy-level` 等 bundle 级选项在 engine 模式下需在这些选项列表中声明（见 §2.7；有 `variants` 时写在 `variants.<name>` 下）；script 模式下这些声明仅作文档用途，native 后端会直接收到未声明的 flag。environment 可整体替换选项列表。

### 3.9 `environments`

```json
"environments": {
  "sm120-cu130-linux-x86_64-py312": {
    "runtime": "runtime/sm120-cu130-linux-x86_64-py312",
    "env": { "FLASHRT_PRECISION": "fp8" }
  }
}
```

| 子字段 | 必填 | 说明 |
|--------|------|------|
| `runtime` | 条件 | 共享 runtime 目录的相对路径；纯 Python/CPU 环境可省略，native entry 必填 |
| `match` | 仅 fallback | 多维 fallback 选择器（`os`、`arch`、`python_abi`，可选 `vendor`、`sm`、`cuda`、`gfx`/`rocm`，或通用 `accel`/`runtime`） |
| `entry` | 否 | 平台 entry 覆盖 |
| `python_abi` | 否 | 平台 Python ABI 覆盖 |
| `python_dependencies` | 否 | 整体替换 defaults |
| `env` | 否 | map 合并覆盖 defaults |
| `weights` / `weights_dir` | 否 | 平台权重/布局 |
| `extra_weights` | 否 | 平台 sidecar |
| `run_options` / `serve_options` | 否 | 整体替换 |
| `post_pull` / `extra_pull` | 否 | 平台资源处理 |
| `runtime_cache` | 否 | 平台派生运行时缓存预算（按 `defaults.runtime_cache` 合并/替换） |
| `runtime_abi_version` / `exec_protocol_version` | 否 | native 版本轴 |

没有 `match` 的条目是精确 env key。多个精确 env key 可以在引用兼容环境时指向同一个 `runtime` 目录；该目录无状态，且必须使用同一 OS 扩展族（Unix 用 `.so`，Windows 用 `.pyd`）。`runtime` 缺失/为空表示纯 Python（CPU fallback），不加载 native `.so`/`.pyd`。

#### 3.9.1 fallback 匹配

```json
"nvidia-linux-py312": {
  "runtime": "runtime/rtx-fat-linux-py312",
  "match": {
    "os": "linux",
    "arch": "x86_64",
    "python_abi": "312",
    "vendor": "nvidia"
  }
},
"cpu-linux-py312": {
  "match": {
    "os": "linux",
    "arch": "x86_64",
    "python_abi": "312",
    "vendor": "cpu"
  }
}
```

- 精确 env key 优先。
- 只有没有精确 key 时才考虑 fallback。
- fallback 必须包含 `os`、`arch`、`python_abi`。
- 匹配维度越多优先级越高；没有 `priority` 字段。
- 同维度数且可能匹配同一 host 的两个 fallback 非法，必须在 `bundle validate`/`pack` 阶段失败。
- 互斥 fallback（如 `vendor: nvidia` 与 `vendor: amd`）允许。
- CPU fallback 可以省略 `runtime`。
- AMD fallback 使用 `vendor: amd` 加 `gfx`（如 `gfx1151`）和 `rocm`（如 `102`）。宽松匹配不会跨厂商或跨 gfx 架构。
- 非 CPU runtime cell 上的 `vendor: cpu` 是首批 AMD bundle 的**历史兼容 workaround**。新 bundle 必须使用精确的 `gfx...-rocm...` key 或 AMD 专用 `match` 块；`bundle validate` 会对旧写法告警，打包人员不得在新 bundle 中使用。
- 打包辅助：`flashcli doctor --json --python-abi <abi>` 会输出当前机器检测到的 `vendor`/`accel`/`runtime_tag` 和精确 `env_key`。交叉构建必须显式传目标 key。

### 3.10 构建溯源（这个 bundle 由哪些源码构建？）

发布 manifest 记录不可变的源码仓库列表，schema 可扩展到 FlashRT 之外的依赖：

```json
"build": {
  "sources": [
    {
      "name": "flashrt",
      "source": "https://github.com/flashrt-project/FlashRT.git",
      "commit": "66b18eb766e73e2fcad406bc622bd3bfd70664c1"
    },
    {
      "name": "wan",
      "source": "https://github.com/Wan-Video/Wan2.2.git",
      "commit": "0123456789abcdef0123456789abcdef01234567"
    }
  ]
}
```

- `name`：稳定标识（`flashrt`、`flashrt-nexus`、`wan` 等）；`source`：仓库 URL；`commit`：完整 40 位 commit SHA。
- 所有参与生成 Python/runtime 产物的源码都要列出；使用 FlashRT 构建的 bundle 必须包含 `flashrt`。
- 同一 bundle 的所有 `environments` 必须使用相同的 `build.sources`。如果某个 runtime 单元需要不同来源/commit，拆成独立 bundle。
- **不要**把 `runtime_version`、`build_id`、`target`、`features`、`native_artifact_tag`、tag 等生成细节写进发布 manifest；这些只保留在维护者侧的 `.build/manifest-overlay.json`。
- `pack` 从 overlay 生成这个最小对象；旧 overlay 没有 `sources` 时，用 overlay/`git remote get-url origin` + `git rev-parse HEAD` 合成 `flashrt`。
- 可读 `dist/flashcli-bundle.json` 或运行 `flashcli models show <ref>`。
- `substrate/VERSION` 仍是 bundle 自有诊断，不能替代 `build`。

### 3.11 完整示例

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "pi05_libero",
  "description": "Pi0.5 LIBERO VLA",
  "build": {
    "sources": [
      {
        "name": "flashrt",
        "source": "https://github.com/flashrt-project/FlashRT.git",
        "commit": "66b18eb766e73e2fcad406bc622bd3bfd70664c1"
      }
    ]
  },
  "defaults": {
    "entry": { "run": { "module": "run", "attr": "main", "mode": "script" } },
    "python_abi": "312",
    "resources": { "min_vram_mib": 12288 },
    "python_dependencies": {
      "torch": { "package": "torch", "index": "auto" },
      "pip": ["numpy", "pyyaml", "safetensors", "pillow"]
    },
    "run_options": [
      { "name": "prompt", "type": "string", "help": "Task instruction.", "phase": "predict" }
    ],
    "weights": {
      "source": "modelscope",
      "repo": "lerobot/pi05_libero_finetuned_v044",
      "revision": "0123456789abcdef0123456789abcdef01234567",
      "require_norm_stats": true
    }
  },
  "environments": {
    "sm120-cu130-linux-x86_64-py312": {
      "runtime": "runtime/sm120-cu130-linux-x86_64-py312"
    }
  }
}
```

---

## 4. Entry 规则

### 4.1 模块位置与 import

- `entry.*.module` 对应 bundle 根下的 `{module}.py`（或包目录）。它可以位于根目录，也可以位于选中 environment 的 runtime 目录内。
- bundle 根会先加入 `sys.path`；选中 environment 的 runtime 目录存在时会追加到 `sys.path`，因此 per-environment 的 `flash_rt/` 和 helper 无需改 entry 即可 import。根目录 `flash_rt/` 优先于 runtime 目录内的同名包。
- 模块名通过 `importlib.import_module` 加载，因此路径段可以包含 `-`（例如 `sm120-cu130-linux-x86_64-py312.run`）。源码中不能写 `import sm120-cu...` 这种字面语法；请用相对 import 或 `importlib`。
- entry 只能依赖 **`flashcli_bundle`**；不要 `import flashcli`（CLI 包）。

### 4.2 Native `.so`/`.pyd` 加载

调用 entry 前，flashcli：

1. 找到选中 environment 声明的 runtime 目录。
2. 把其中 `.so`/`.pyd` 注册为扩展模块（导入名如 `flash_rt_kernels`、`flash_rt_fa2`，不带 env 后缀）。runtime 目录没有原生文件也是合法的，此时视为纯 Python environment 根目录。Windows 上在加载 `.pyd` 前会通过 `os.add_dll_directory` 注册 runtime/torch/CUDA DLL 目录。
3. 先把 bundle 根加入 `sys.path`，再追加选中的 runtime 目录，使 `import flash_rt` 和本地 helper 可用。

script 模式不得通过环境变量或手动 `dlopen`/`LoadLibrary` 加载原生扩展。

### 4.3 Engine 模式

`RunEngine.load(checkpoint, preset, **options)` 加载权重；`RunEngine.predict(...)` 推理。`ServeEngine` 始终需要 `model_id`、`load`、`warmup`；对话类能力要求 `chat`/`chat_stream` 或 `chat_async`/`chat_stream_async`。声明能力后可增加 `embed`、`moderate`、`transcribe`、`speech`、`generate_images`、视频/音频/音乐 job 方法、`count_tokens` 和 `realtime_session`。完整契约与能力到端点的映射见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)。默认值从 manifest 读取，不要在代码里重复。

#### 4.3.1 `model` 字段处理

engine 模式下，`model` 是不透明字段：host 从不保证它等于 bundle 的 `model_id`。bundle **不得**用 `model_id` 校验它——直连 `flashcli serve` 或经 `flashserver` 代理都一样。身份与响应统一使用 `model_id`。

| 前端 | `model` 值 | bundle 行为 |
|---|---|---|
| `flashserver` host 自有标准路由（OpenAI/Anthropic + 已文档化的扩展 job API） | 任意值；host 负责解析并选择模型 | 不参与身份判断；不校验；响应使用 `model_id` |
| `flashserver` 自定义路径（`register_routes`） | 原样转发（选择值是 FlashHub `namespace/model` id）；`?model=` query 已剥离 | 视为不透明；不校验；忽略 query 选择器 |
| 直连 `flashcli serve` | 任意值；客户端可传任何内容 | 视为不透明；不校验；不返回 `model_not_found` |

协议细节见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §1.2、§5.0。

### 4.4 Script 模式

`def main(argv: list[str] | None = None) -> int | None` 接收 bundle 参数；权重从环境变量读取。script 模式下 `run_options`/`serve_options` 仅用于帮助文档。

在 `serve` 中，script 模式由 bundle 自行拥有 HTTP 服务、路由、SSE/WS 与协议；host 不挂载 `/health`、`/v1/models`、OpenAI/Anthropic 路由或扩展 job 路由，`serve.capabilities` 非法。见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) §1。

### 4.5 Entry 环境变量

| 变量 | 模式 | 说明 |
|------|------|------|
| `FLASHCLI_CHECKPOINT` | script | 主权重绝对路径 |
| `FLASHCLI_BUNDLE_ROOT` | script | bundle 根绝对路径 |
| `FLASHCLI_PRESET` | script | bundle ref 字符串 |
| `FLASHCLI_EXTRA_WEIGHT_<KEY>` | script | `extra_weights.<key>` 绝对路径 |
| `FLASHCLI_CACHE_DIR` | script + engine | 派生运行时缓存根目录绝对路径，仅在 manifest 声明 `runtime_cache` 时注入 |
| `FLASHCLI_CACHE_CAPACITY_BYTES` | script + engine | 声明的 `runtime_cache.capacity_bytes`（十进制字符串），声明时注入 |
| manifest `env` / `defaults.env` | engine | 作者定义；支持 `{models_dir}`、`{bundle_root}`、`{cache_dir}` |

`native-exec` 接收相同的 cache 环境变量，并在命令参数和 `native.env` 中支持 `{cache_dir}`（以及 `{cache_capacity_bytes}`）；`native-abi` 在 config 占位符中接收。见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)。

不要依赖 `FLASHCLI_RUNTIME_ID`、`FLASHCLI_IN_BUNDLE_VENV` 或 host 路径配置等内部变量。

### 4.6 文件对应关系

| manifest | 发布包内文件 |
|----------|----------------|
| `entry.run.module: "run"` | `run.py`，含 `RunEngine` 或 `main` |
| `entry.serve.module: "serve"` | `serve.py`，含 `ServeEngine` 或 `main` |
| 两者兼有 | 两个文件都必须存在 |

文件路径始终是 bundle 根下的 `{entry.*.module}`；可以位于根目录，也可以位于选中 environment 的 runtime 目录内（例如 `entry.run.module: "sm120-cu130-linux-x86_64-py312.run"`）。

### 4.7 启动预处理与缓存复用（强制）

bundle 必须尽量缩短加载/启动时间，并**不得**在每次加载时重复生成昂贵的确定性预处理产物。

- **可复用启动产物必须持久化。** 任何由 bundle 声明输入确定性派生、且耗时不可忽略的加载/启动步骤，都必须把产物写入 `FLASHCLI_CACHE_DIR`（`defaults.runtime_cache`，§3.4.3），并在后续运行中从缓存加载。示例：量化/校准/旋转/转换/融合/打包后的 checkpoint 权重；派生的 tokenizer/processor/索引表；昂贵的 kernel/调优选择结果；模型特有的序列化预处理产物。请求输出与持久化 job 存储不得放入该目录（§3.4.3）。
- **缓存命中必须跳过预处理。** 存在匹配缓存项且通过轻量校验时，bundle 必须直接加载派生产物，**不得**再次进入生成/预处理路径、重新计算产物或覆盖它。任一 key 输入变化时，校验必须拒绝陈旧/不兼容项。
- **完整缓存 key。** 缓存 key 材料必须覆盖所有可能改变派生产物的输入：schema/版本、来源身份（权重 `source`/`repo`/`revision`）、bundle 名/版本、预处理代码版本（产生缓存字节的代码的版本，而不是加载或服务代码的版本；§4.8.4）、相关选项/参数，以及目标硬件/runtime env key。将 key 材料（例如 `key.json`）保存在条目内用于排查。未纳入 key 的输入不得影响结果。
- **原子缓存契约。** 布局、key、marker 和校验归 bundle 所有。缓存元数据必须包含上述完整 key 材料，并能检测截断/部分写入（如大小/校验和）。写入必须在 `FLASHCLI_CACHE_DIR` 内使用临时路径暂存，最后写入完整性 marker，再原子 rename；并发写必须串行化（锁或单写者纪律），或使用 create-or-reuse 原子 rename，使竞争失败者丢弃临时副本并使用已有条目。部分/临时项绝不能被当作命中。bundle 必须清理旧 schema 与临时项。存在 `FLASHCLI_CACHE_CAPACITY_BYTES` 时通过替换/清理自身旧条目来自限写入，而不能依赖 host 淘汰；超出预算仅警告，本身不得导致启动失败。旧 host 缺少 `FLASHCLI_CACHE_DIR` 时回退到无缓存启动，除非 bundle 明确要求更新版 host（§3.4.3）。
- **缓存失败不得导致 `load()` 或启动失败。** 损坏、不可读或不兼容条目记录日志、视为未命中、从源重建并替换。新条目保存失败（只读文件系统、磁盘满、权限错误）时记录日志并继续使用内存结果提供服务。
- **启动缓存可观测性。** 每次启动缓存查询输出一行 hit/miss 日志，包含条目路径与耗时：命中包含加载路径与加载耗时；未命中包含生成/校准耗时与保存路径。engine 模式 serve 时该耗时计入 `startup phase=infer_prepare` 的 `load_ms`（[logging_standard.zh-CN.md](logging_standard.zh-CN.md)）。
- **优先发布预量化/预准备权重。** 当量化、校准或其他确定性预处理可提前完成并作为预量化/prepared 权重发布时，应优先发布；目标主机启动期缓存仅作为必须在目标主机上派生时的回退方案。
- **启动路径卫生。** 避免模块 import 时产生副作用或重工作；重/可选依赖按需延迟 import；不要重复读取 checkpoint 或冗余拷贝大 tensor；加载/启动期不得网络访问（权重由 host 离线准备）；只捕获必要的 CUDA graph/warmup，可选模态/功能延迟到请求时；可缓存的不可变启动元数据/调优结果不要在每次启动重新计算。大体积的预处理权重还需遵循 §4.8 的加载路径规则。
- **验收验证。** 发布前需在目标运行时验证：(1) 首次加载在 `FLASHCLI_CACHE_DIR` 写入派生项；(2) 缓存存在时第二次加载命中并跳过预处理路径；(3) 损坏/部分缓存可正确重建；(4) 保存失败仍可服务并记录日志；(5) 超容量仅警告；(6) 定向清理删除缓存后下次启动重建；(7) hit/miss 日志包含路径与耗时。发布方**应**在 bundle README 或验证记录中记录首次与命中加载耗时。

**GPTQ 校准缓存。** 加载期 GPTQ 校准缓存（量化及同一校准过程中计算的各类 scale）的 key 还必须包含校准数据内容哈希、样本数及校准算法设置（damping、group size、act order、sequential 模式、目标精度）；其中任一输入变化必须使条目失效。

### 4.8 大权重的加载路径与内存驻留（强制）

§4.7 保证昂贵的预处理只执行一次。本节规定缓存命中时预处理产物如何**加载**，使启动时间取决于首个请求真正需要的数据，而不是模型总大小。适用于预处理产物或缓存权重超过约 1 GB 的所有 bundle；对 MoE 模型和超出显存的模型尤为重要。

#### 4.8.1 按运行时驻留位置给张量分类

每个预处理后的张量恰好属于一类，缓存布局和加载路径都按类别处理。

| 类别 | 典型张量 | 加载规则 |
|---|---|---|
| 设备常驻 | 稠密/注意力/归一化权重、router 与共享专家、`lm_head`；全部能放进显存时的 MoE 专家 | **必须**在首个请求前位于设备；批量加载（见下） |
| 主机常驻、由设备 kernel 读取 | 放不进显存的 MoE 路由专家、offload 的层、主机侧 embedding 表 | 平台能读取可分页内存时，**不得**在每次启动时拷入锁页内存；对缓存文件做内存映射（见下） |
| 仅主机侧的小状态 | 逐专家 scale/alpha、Python 侧可能修改的小表 | 读入普通内存 |
| 超大稀疏查表 | 数十 GB、每个请求只读几行的表 | 从 checkpoint 或缓存内存映射；绝不整体加载 |

- **布局跟随驻留类别。** 每个类别存成一个（或少数几个）大文件，不使用逐张量容器：设备常驻张量至少 256 字节对齐，主机映射张量 2 MiB 对齐，并按前向读取顺序（层序）排列。张量偏移、dtype 与 shape 存在元数据文件中，完整性 marker 最后写入（§4.7）。把逐张量容器反序列化成临时 CPU 张量再拷贝一次会使内存流量翻倍，**不得**作为大权重的命中路径。
- **设备常驻张量批量加载。** 用多个线程读取文件，写入少量小的锁页中转缓冲（每个不超过约 4 MiB，每个 worker 双缓冲），再异步拷贝到一块预分配的设备 arena；各张量是 arena 的视图。不要为每个张量分配锁页内存，也不要分配与模型等大的锁页缓冲：page cache 占满内存后（缓存模型的稳态），大块锁页分配会卡在内核内存整理（compaction）中，带缓存的锁页分配器还可能把请求向上取整到 2 的幂。
- **主机常驻张量做映射，不做拷贝。** 设备能读取可分页主机内存时（NVIDIA：`CU_DEVICE_ATTRIBUTE_PAGEABLE_MEMORY_ACCESS` = 1，即 HMM 或 ATS），以只读方式映射缓存文件，把映射地址交给 kernel，页面在首次使用时缺页载入。锁页拷贝的代价与读文件相当，会在内存中多保留一份副本，并把缓存文件挤出 page cache，导致每次启动都重新读盘。不支持可分页访问时回退为拷入锁页内存，每个张量单独分配。文件映射不支持用 `cuMemHostRegister` 注册为锁页内存，不能用它替代。
- **映射只读且与进程同寿命。** 只要还有张量或已捕获的 graph 持有映射地址，就保持映射对象存活。修改主机常驻权重的代码（例如重新校准）**必须**在私有副本上进行。
- **回退路径不得触发重新生成。** 合法缓存项在快速路径上失败（映射、分配）时，**必须**先用较慢的路径（例如锁页拷贝）重试，再视为未命中；未命中会重新执行全部预处理。
- **布局迁移。** 缓存布局变化而预处理字节不变时，在缓存锁内把上一布局的已有条目一次性转换为新布局，之后删除旧条目，而不是从 checkpoint 重新预处理。

#### 4.8.2 超出设备内存的权重（MoE 与 offload）

| 模型形态 | 启动方案 |
|---|---|
| 全部权重能放进显存（稠密或 MoE） | 全部设备常驻（§4.8.1）；没有主机层 |
| 路由专家放不进显存的 MoE | 稠密层、router 与共享专家设备常驻；路由专家主机映射，前面是按需填充的设备专家缓存。首个请求只读取它路由到的专家 |
| 超出显存的稠密模型 | offload 的层主机映射，逐层流式执行并预取下一层 |
| 带超大稀疏表的模型 | 表从 checkpoint 内存映射；按请求 gather 行 |

- **就绪只要求设备常驻部分。** 设备常驻类别加载完成即可开始首个请求；主机层按需读取。
- **关键路径上不做投机性的批量工作。** 默认不要在首批请求之前或期间填满设备专家缓存，也不要为整个主机层预先建立设备映射（例如对 HMM 内存调用 `cuMemAdvise(SET_ACCESSED_BY)` + `cuMemPrefetchAsync`）。批量映射会在驱动内部与请求自身的缺页和分配竞争，并增加退出时的清理时间；只能作为可选项提供。
- **在 bundle README 中写明让主机层常驻 page cache 所需的内存**（主机层 + 进程 + 余量）；低于该值 bundle 仍可运行，但会重新读盘。

#### 4.8.3 冷启动（缓存文件不在 page cache 中）

- **后台填充。** 后台线程按文件（即层）顺序读取主机层文件中缺失的部分；先检查驻留情况（`mincore`）并跳过已缓存的范围，因此热启动没有额外开销。
- **按需预读。** 模型在使用前不久就知道需要哪些部分时（MoE 层的路由、对下一层路由的预测），先于设备精确读取这些字节范围：用线程池发起每次不超过约 1 MiB 的 buffered read，保持大量请求在途。在 NVMe 上这比对相同范围调用 `posix_fadvise(WILLNEED)` 快数倍。按需读取期间暂停后台填充。只在 eager 路径上这样做，CUDA graph 捕获期间绝不进行。
- **退出时交接。** 进程在填充完成前退出时（例如一次性的 `flashcli run`），把剩余填充交给一个脱离的低优先级读取进程（每个文件同时只有一个），使下次启动为热启动。

#### 4.8.4 启动重叠与一次性运行

- **重叠无依赖的工作。** 在导入重型框架之前，用线程启动仅 CPU 的启动工作（构建 tokenizer/processor），使其与框架导入和权重加载重叠。checkpoint 配置已确定 tokenizer 类时（例如 `auto_map`），直接加载该类，不要使用会导入所有模型包的通用自动加载器；需验证 token id 与对话模板渲染完全一致。
- **只捕获会被回放的 graph。** 按形状的 CUDA graph 在 serve warmup 或形状再次出现时捕获，不要在一次性运行的首个请求上捕获；benchmark 模式仍需测量回放。
- **后台 CUDA 工作与 graph 捕获。** 发起 CUDA 调用（stream/event 查询或同步）的后台线程**必须**与 CUDA graph 捕获串行化（例如捕获期间持有一把锁），因为其他线程的此类调用会使 global 模式的捕获失效。
- **缓存 key 与加载代码。** 缓存 key 中的“预处理代码版本”（§4.7）标识产生缓存字节的代码；它**不得**是加载或服务代码的哈希，使加载路径的修改不会让已有缓存失效。

#### 4.8.5 启动测量

- 分别报告到首次输出的时间与进程退出时间，分**热**启动（缓存文件在 page cache 中）与**冷**启动（清空 page cache，相当于重启后）两种情况，每种至少运行三次。
- 运行后检查缓存文件的 page cache 驻留情况（`mincore`/`fincore`）：热启动结束后缓存文件必须仍在缓存中。
- 证明新的加载路径没有改变其他行为：与上一版本 greedy 输出完全一致；全新预处理与布局转换得到的缓存字节完全一致；稳态吞吐没有下降。
- 把数据记录在 bundle README 中（§4.7 验收验证）。

---

## 5. Native `.so`/`.pyd` 目录与命名

### 5.1 环境键

```text
{platform_tail}-{os}-{arch}-py{PY}
```

| 段 | 含义 | 示例 |
|----|------|------|
| `platform_tail` | 不透明平台/运行时标识 | `sm120-cu130` |
| `os` | OS | `linux` / `windows`（精确键的规范 OS 段） |
| `arch` | CPU 架构 | `x86_64` |
| `PY` | Python ABI | `312` |

native-only bundle 省略 `-py{PY}`。允许非 NVIDIA platform_tail（如 `gfx942-rocm611`）。

### 5.2 目录规则

1. native `.so`/`.pyd` 直接放在 `environments.<key>.runtime` 声明的 runtime 目录下。路径任意；示例中的 `runtime/<dir>/` 只是约定。
2. 多个 environment 可以指向同一个 runtime 目录并共享同一批 `.so`/`.pyd`；该目录必须是单一 OS，混合 `.so` 与 `.pyd` 会被拒绝。
3. 禁止在 bundle 根或 `lib/` 下放 `.so`/`.pyd`。
4. `flash_rt/` 可选；存在时只放 Python 源码，不含 `.so`/`.pyd`、`.pyc`、`__pycache__`。
5. sync 时下载选中的 runtime 目录，以及所有已声明 runtime 目录之外的公共文件；其他 environment 的 runtime 目录不下载。
6. runtime 目录没有 `.so`/`.pyd` 时视为纯 Python environment 根目录；放在其中的 per-environment 代码只会为该 environment 下载。

### 5.3 运行时加载与文件名约定

```text
{module_base}-{flashrt_abi}-{build_tag}.{so|pyd}
```

- 选中的 `environments.<key>.runtime` 目录已经绑定了 OS、架构、加速器和 Python ABI。host 直接扫描该目录下所有 `*.so`/`*.pyd` 文件；**单个文件名不是兼容性或可接受性的契约**。
- Python 导入名取文件名去掉扩展名后、第一个 `.` 或 `-` 之前的前导标识符（例如 `flash_rt_fa2.cp312-win_amd64.pyd`、`flash_rt_fa2.cpython-312-x86_64-linux-gnu.so`、`flash_rt_fa2.pyd` 和 `flash_rt_fa2-{build_tag}.so` 都注册为 `flash_rt_fa2`）；扩展须导出匹配的 `PyInit_<name>` 符号。
- 直接加载的 runtime 扩展保留 FlashRT 模块命名空间：逻辑导入名必须以 `flash_rt` 开头。宿主不得自动当作 Python 扩展加载的 native-only 辅助库放在 `substrate/` 下；由 bundle Python 代码显式加载的非扩展依赖（例如通过 `ctypes` 加载的 DLL）可以留在 runtime 代码旁。`flashcli bundle validate` 会拒绝选中 cell 中直接放置的非 `flash_rt` Python 扩展。
- 上面的格式仍是 FlashRT 构建工具链推荐的构建标识约定（`{module_base}` 加可选 `flashrt_abi`/`build_tag`），但运行时不解析、不要求这些 tag，也不把它们绑定到 env key；CPython ABI 标记文件名或普通扩展名同样有效。扩展名族必须与环境 OS 一致（`linux`/`macos` -> `.so`，`windows` -> `.pyd`）。
- 每个 module 每个 runtime 目录建议只放一个 artifact。若多个文件映射到同一导入名，host 按文件名顺序尝试加载并使用第一个可加载文件；兼容性仍由发布方负责。
- 允许 fat binary（多 SM 架构/PTX）；兼容性由发布方负责。

### 5.4 矩阵说明

- 每个 `(SM, CUDA, python_abi)` 组合对应一个 environment key。
- 各单元应暴露相同的 `module_base` 集合，除非平台确实不同。
- 发布可以是当前单环境或完整矩阵，但 manifest `environments` 必须与上传的 runtime 目录严格一致。

---

## 6. 发布前自检清单

- [ ] `format_version: 4`、`protocol_version: 1`
- [ ] `defaults` 非空；`environments` 非空
- [ ] 每个 native environment 都有 `runtime`；纯 Python/CPU 环境可省略
- [ ] 无 `variants`、`backends`、`entries`、顶层 `runtime`
- [ ] native entry：按 `kind` 精确设置 `runtime_abi_version` / `exec_protocol_version`
- [ ] `flashcli-bundle.json` 位于发布根目录
- [ ] 每个 Python `entry.*.module` 都有文件与符号
- [ ] Python entry 有 `python_abi` + `python_dependencies`；env key 带 `-py` 后缀时必须与 `python_abi` 一致
- [ ] 每个非空 `environments.<key>.runtime` 目录都存在；直接位于其中的 native `.so`/`.pyd` 扩展名与环境 OS 匹配，native-only 辅助库放在 `substrate/`，显式加载的 DLL 依赖遵循 bundle loader（或纯 Python 根目录没有 native 文件）
- [ ] 不应共享的文件位于对应 environment 的 runtime 目录内；其余文件确认为公共文件
- [ ] 共享 runtime 目录的 environments 兼容；fallback 无歧义
- [ ] bundle 根、`lib/`、`flash_rt/` 内无 stray `.so`/`.pyd`
- [ ] `flash_rt/` 可选。位于 bundle 根时对所有 environment 公共；位于 runtime 目录内时属于该 environment
- [ ] `dist/flashcli-bundle.json` 有 `build.sources[]`（`name` + `source` + `commit`）；所有 environment 使用同一组 sources
- [ ] 所有 `weights` / `alternates` / `extra_weights` 的 revision 都是完整不可变 commit SHA（禁止 `main`/`master`/分支/tag）
- [ ] 若存在 `alternates`，它是单个互补平台对象（一个 `huggingface` + 一个 `modelscope`），且两个声明来源都已用 `FLASHCLI_WEIGHTS_SOURCE=<source>` 实际拉取验证
- [ ] 可复用加载期预处理已通过 `runtime_cache` 声明（仅 v4、只含 `capacity_bytes`），并验证首次写入一次、后续加载命中缓存跳过生成、损坏/过期缓存可重建、缓存失败不致命并记录日志、hit/miss 日志包含路径与耗时、缺少 `FLASHCLI_CACHE_DIR` 可回退（§4.7）
- [ ] `dist/` 不含派生 runtime-cache 产物；生成结果和 job 存储不在 `FLASHCLI_CACHE_DIR` 内（§3.4.3）
- [ ] 启动路径无 import 期重工作、重复读取 checkpoint 或网络调用；适用缓存时验证首次/命中加载耗时（§4.7）
- [ ] 超过约 1 GB 的预处理权重遵循 §4.8：缓存文件按驻留类别布局；设备常驻张量通过小的锁页中转缓冲批量加载；主机常驻张量做内存映射（只有设备不支持可分页访问时才回退为锁页拷贝）；合法条目在快速路径失败时先重试，再视为未命中
- [ ] MoE 与超出显存的模型：首个请求只等待设备常驻类别；默认不对主机层做批量预映射；冷启动使用按需预读加后台填充，并在退出时交接；测量热/冷启动（首次输出与退出时间，每种至少三次），输出与上一版本完全一致（§4.8.5）
- [ ] `flashcli bundle validate` 通过（仅静态格式检查）
- [ ] engine 模式：`model` 视为不透明字段；bundle 不得用 `model_id` 校验（见 §4.3.1）
- [ ] 支持精度动态切换的 bundle 声明 `accuracy_level` / `--accuracy-level`（见 §2.7）
- [ ] 在目标 GPU 上 smoke `flashcli run` / `serve`
- [ ] `dist/` 最小：无开发文件、测试、refs、缓存、未使用的模型/frontend 模块、权重
- [ ] `flash_rt/` 只含 entry 与 manifest 声明的 option 可触达的模块
- [ ] 上传后 `bundle.repo` 返回完整 `files[]`（含子目录 `.so`/`.pyd` URL）

---

## 7. 相关文档

| 文档 | 内容 |
|------|------|
| [bundle_publish_standard.md](bundle_publish_standard.md) | 英文版 |
| [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md) | ref 与终端用户运行时流程 |
| [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) | native entry 契约 |
| [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) | engine 模式 OpenAI/Anthropic serve 对接 |
| [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) | 维护者构建/发布流程 |
| [flashcli-bundle/README.md](../flashcli-bundle/README.md) | `flashcli_bundle` Python API |
