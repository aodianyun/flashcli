# TTS Bundle 标准（OpenAI 兼容语音合成，format_version 4，engine 模式）

<p align="right"><a href="bundle_tts_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充规范。** 通用 manifest、目录、entry、运行时、权重与发布规则仍以 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准（英文：[bundle_publish_standard.md](bundle_publish_standard.md)）。本文只补充 TTS 特有要求。
>
> **宿主负责的服务行为。** engine 模式下，host 基础路由（health、models）、鉴权、并发门控、请求解析、错误封装以及 HTTP/SSE 传输均由宿主负责，定义见 [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)（英文：[bundle_serve_protocols.md](bundle_serve_protocols.md)）。bundle 不得重新实现宿主路由；本文只规定 TTS 引擎文件与 `ServeEngine.speech()` 必须完成的工作。
>
> **你需要生成代码。** 已拿到的 script 模式 bundle 或自带 HTTP 层只能作为模型数学的参考；请丢弃它们，只生成本文描述的 engine 模式文件。

本规范是面向任意 TTS 模型从零构建可发布 FlashCLI TTS bundle 的验收契约。`model` 为单值：一个 bundle 通过一套执行实现服务一个 TTS 模型。§12（附录 A）给出完整参考实现；§10 是权威清单，也是验收标准的唯一定义处。若其他文字与 §10 冲突，以 §10 为准。

---

## 0. 构建目标

**engine 模式**下，FlashCLI 宿主负责 HTTP：

| 宿主负责 | bundle 负责 |
|---|---|
| FastAPI 应用、uvicorn、路由 | 模型加载 + 推理 |
| `POST /v1/audio/speech` 解析 | `ServeEngine.speech()` |
| `/v1/models`、`/v1/models/{id}` | `ServeEngine.model_id` |
| 超出 `serve.concurrency` 槽位的推理队列（仅队列满时 `429 queue_full`）+ `Retry-After: 5` | （无 —— 不加锁） |
| 协议错误、响应头 | 以 `HTTPException` 抛出 4xx |
| 权重下载（按 manifest） | 使用传入 `load()` 的 `checkpoint` 路径 |

因此一个 TTS bundle 就是：**manifest + `serve.py`（ServeEngine）+ `engine.py`（模型数学）+ `audio_encode.py`**。

---

## 1. 输出目录树（严格一致）

```
<bundle>/
├── flashcli-bundle.json      # manifest, format_version 4      (§6)
├── serve.py                  # class ServeEngine                (§3; code in §12)
├── audio_encode.py           # response_format encoding         (§4; code in §12)
├── engine.py                 # model adapter                    (§5)
├── flash_rt/                 # optional, Python only, no .so/.pyd
└── runtime/<env-key>/        # native .so (Unix) or .pyd (Windows), one dir per environment
```

通用规范 [bundle_publish_standard.md](bundle_publish_standard.md) §2.3 的按环境根目录布局同样有效：`serve.py`、`engine.py`、`audio_encode.py`、`flash_rt/` 和原生产物可以直接放在 `runtime/<env-key>/` 下，而不必放在 bundle 根目录。

规则：

- 位于 bundle 根目录的文件是**公开的**：每个环境都会下载。请保持体积小。
- 原生 `.so`（Unix）或 `.pyd`（Windows）只能放在某个环境的 `runtime` 目录内。不得放在根目录，也不得放入 `flash_rt/`。
- **不要**打包：测试、文档、`*.md`（可留一个简短 README）、样例音频、缓存、权重、构建脚本、`__pycache__`、`.pyc`。
- 若来源目录已含自建 HTTP 层（自有 FastAPI 路由、`main()` + uvicorn、读取 `FLASHCLI_CHECKPOINT`、响应计时头、`format_version: 3` 的 manifest），应丢弃并按上述文件重新生成，只保留模型数学部分。
- **不要**写：`run.py`（除非同时声明 `run` 能力）、`openai_compat.py`、uvicorn 启动代码、自定义路由。

---

## 2. 硬性禁止项（完成前自检）

| # | 禁止项 |
|---|------------|
| 1 | bundle 自建 HTTP —— 不得出现 `uvicorn`、`FastAPI(` |
| 2 | bundle 声明路由 —— 不得出现 `@app.`、`@router.` |
| 3 | 读取宿主内部环境变量 —— `FLASHCLI_RUNTIME_ID`、`FLASHCLI_IN_BUNDLE_VENV`、宿主路径 |
| 4 | 自行加载原生库 —— 不得对本 bundle 的 `.so`/`.pyd` 使用 `ctypes`/`dlopen` |
| 5 | 打包权重或 checkpoint 文件 |
| 6 | 旧版 manifest 形状 —— `variants`/`backends`/`entries`/顶层 `runtime`/`format_version: 3` |
| 7 | 依赖中出现 `python-multipart` —— 只有 JSON，音频以路径形式传入 |
| 8 | `flash_rt/` 内出现二进制 —— 只允许 Python 源码 |
| 9 | 权重 revision 可漂移 —— `weights.revision` 必须是完整 40 位十六进制提交 SHA |

每一行的机械检查都在 **§10.2**（只有一份，可执行）。

---

## 3. `ServeEngine` 契约（唯一面向宿主的接口）

```python
class ServeEngine:
    model_id: str                                                  # attribute or property
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None: ...
    def warmup(self, spec: Optional[str] = None) -> None: ...
    def speech(self, request: SpeechRequest) -> SpeechResult: ...
```

平台类型（从 bundle 包导入，不得重新定义）：

```python
from flashcli_bundle.protocol import SpeechRequest, SpeechResult
# SpeechRequest(input, model, voice, response_format, speed, instructions, extras)
# SpeechResult(audio: bytes, media_type: str = "", usage: dict = {})
```

### 3.1 客户端能观察到什么

这张表就是契约。表外的一切都属于实现选择。

| 请求字段 | 必填 | 规则 | 客户端看到 |
|---|---|---|---|
| `input` | **是** | 1–4096 码点，不能为空白 | `400 invalid_value` / `string_above_max_length`，`param: input` |
| `reference_audio` | **是** | 服务端绝对路径，≤10 MiB，可解码，≤60 秒 | `400 missing_required_parameter`，`param: reference_audio`（与其他缺失项聚合）· `413 request_too_large` · `400 invalid_value` |
| `reference_text` | **是** | 1–2000 码点，与音频逐字一致 | `400 missing_required_parameter`，`param: reference_text`（聚合）/ `string_above_max_length` |
| `language` | **是** | 在模型声明的集合内 | `400 missing_required_parameter`，`param: language`（聚合）/ `invalid_value` |
| `model` | OpenAI：是 | 接受，但从不读取、从不校验 | 始终 `200` |
| `voice` | OpenAI：是 | 接受并**丢弃**（字符串或对象；不得 `str()`，不得按值记日志） | 始终 `200` |
| `response_format` | 否（`mp3`） | 六种取值之一（§4） | `400 invalid_value`（不在枚举里）/ `400 unsupported_value`（合法但本机不可编码），`param: response_format` |
| `speed` | 否（`1.0`） | 0.25–4.0，且为有限数 | `400 invalid_value`，`param: speed` |
| `instructions` | 否 | 非空 → 拒绝 | `400 unsupported_parameter`，`param: instructions` |
| `stream_format` | 否（`audio`） | `"sse"` → 拒绝 | `400 unsupported_value`，`param: stream_format` |
| 其它任何字段 | — | 忽略，永不返回 `400` | — |

规则

1. **必填 = 不可省略**：`input` 与三个扩展字段。`model`/`voice` 虽为 OpenAI 必填，但本服务接受并忽略 —— 对它们严格会让所有标准客户端失败。
2. **扩展字段是 JSON 顶层成员**；`extra_body` 是 SDK 的参数名，永远不是线上字段。嵌套的 `extras`/`extra_body` 对象会被拒绝，`400` 并指出该键。扩展字段缺失时只返回**一条聚合的** `400 missing_required_parameter`：`param` 为固定顺序 `reference_audio` → `reference_text` → `language` 中的**首个**缺失字段，`message` 列出全部缺失字段。
3. **绝不能静默忽略“要求了我们不具备的行为”的取值**（`instructions: "nervous"`、`stream_format: "sse"`），必须拒绝。只有当取值与我们的固定行为等价时才可忽略（`stream_format: "audio"`）。
4. **所有校验都在 `engine.synthesize()` 之前完成**，顺序自便 —— 一个拼写错误不应付出一次生成的代价。

### 3.2 拒绝词汇表（支持或拒绝）

| 取值 | 原因 | `code` / `param` |
|---|---|---|
| `instructions` 非空 | 无风格控制能力 | `unsupported_parameter` / `instructions` |
| `stream_format: "sse"` | 协议 1 只能返回完整音频 | `unsupported_value` / `stream_format` |
| `response_format` 不在六个取值内 | 属于拼错，不是能力缺失 | `invalid_value` / `response_format` |
| `response_format` 合法但本机不可编码（无 `ffmpeg`） | 部署限制 | `unsupported_value` / `response_format` |
| `speed` 超出 0.25–4.0，或 `NaN`/`±Inf` | 按设计不做夹取 | `invalid_value` / `speed` |
| `language` 不在声明集合内 | 引擎需要封闭集合 | `invalid_value` / `language` |

`unsupported_parameter` = 该参数完全不被支持；`unsupported_value` = 参数认识，但这个取值不支持。两者不可互换。

我们的行为等价于 OpenAI 的 **`tts-1` / `tts-1-hd`**（它们同样拒绝 `sse` 与 `instructions`）—— 客户端文档应这样表述，而不是把它说成我们自己的限制。`stream`（布尔）不是 `audio.speech` 的字段：属于未知字段，忽略。

### 3.3 错误：只抛出，不渲染

宿主负责渲染 `{"error":{message,type,param,code}}`；bundle 只负责抛出。

| bundle 抛出 | 宿主返回 |
|---|---|
| `HTTPException(400, "…")` | `400` + `type: invalid_request_error`，`code: null` |
| `HTTPException(413, "…")` | `413` + `code: request_too_large` |
| `HTTPException(400, {"message","code","param"})` | 使用该 `code`/`param` 的 `400` |
| 其它任何异常 | `500` + 固定文案 + `X-Request-ID` |

1. `speech()` 只能抛 `400`/`413`；准入由宿主负责——请求在宿主 FIFO 队列中等待，队列满时返回 `429 queue_full` 与 `Retry-After: 5`。
2. 可归因于请求的失败必须是 `400`，不能是 `500`（不可解码/超大的参考音频、错误格式、错误 `speed`）。不要用笼统的 `except` 掩盖真实 bug。
3. 消息中不得出现异常文本、路径、checkpoint 路径或二进制名 —— 记日志代替。
4. `speech()` 只能附带**以下六个 `code`**，不得使用其它取值：

   | HTTP | `code` | `param` | 何时 |
   |---|---|---|---|
   | 400 | `missing_required_parameter` | `reference_audio` · `reference_text` · `language` 中首个缺失项 | 任一扩展字段缺失（**一条**聚合错误，列出全部） |
   | 400 | `invalid_value` | `input` · `speed` · `language` · `reference_audio` | `input` 为空白；`speed` 越界或非有限数；语种未声明；参考音频路径不可用 |
   | 400 | `string_above_max_length` | `input` · `reference_text` | > 4096 / > 2000 码点 |
   | 413 | `request_too_large` | `reference_audio` | 参考音频 > 10 MiB |
   | 400 | `invalid_value` | `response_format` | 取值不在六值枚举内 |
   | 400 | `unsupported_value` | `response_format` · `stream_format` | 取值合法但本机不可编码；`sse` |
   | 400 | `unsupported_parameter` | `instructions` | 非空 |

   其余 —— `401`、`404 model_not_found`、`429`、`500 server_error`，以及请求体无法解析时的 `400`（`code: null`）—— 都由宿主产生，bundle 不产生。两份文档在上表六个 `code` 上重叠，必须保持一致（`TTS_API_REFERENCE.md` §3.4）。
5. `/v1/*` 永不返回 `422`；宿主把请求体解析失败映射为 `400`，且 `code: null`、`param: null`（OpenAI 对无法解析 body 的原始形状）。

---

## 4. `response_format` 编码

bundle 必须为六种取值分别返回字节与精确的 MIME 类型。源波形**始终是 24 kHz 单声道 `float32`**；二维数组属于引擎 bug → 抛出（`500`）。不得使用 `reshape(-1)`：那会把立体声交织，并静默地把有效采样率翻倍。

### 4.1 MIME 类型（规范：必须与 OpenAI 逐字节一致）

| `response_format` | `media_type` | 编码 |
|---|---|---|
| `mp3`  | `audio/mpeg` | MP3 128 kbps |
| `opus` | `audio/opus` | Opus 48 kbps，**Ogg 封装** |
| `aac`  | `audio/aac`  | AAC 128 kbps（ADTS） |
| `flac` | `audio/flac` | FLAC，24 kHz 单声道 |
| `wav`  | `audio/wav`  | PCM 16-bit，24 kHz 单声道 |
| `pcm`  | `audio/pcm`  | 无头 s16le，24 kHz 单声道 |

`opus` 声明 `audio/opus`：Ogg 容器只是实现细节，写成 `audio/ogg` 是兼容性破坏，不是修正。

### 4.2 规则

- `wav`/`flac`/`pcm` 只需 `soundfile`。`mp3`/`opus`/`aac` 需要 `ffmpeg` —— 这是**第三方**依赖：不得随 bundle 携带二进制、不得 `apt-get`、不得 `import ffmpeg`。用 `shutil.which("ffmpeg")` 解析。
- 没有 `ffmpeg` → 这三种返回 `400 unsupported_value` 并列出可用格式。**绝不**退回 `wav`：否则客户端会把 wav 字节写进 `.mp3` 文件。
- 两种不同结果，因为客户端要做的动作不同：名称未知 → `400 invalid_value` + `response_format 'x' is not supported. Valid values: …`（改拼写）；名称合法但本机不可用 → `400 unsupported_value` + `response_format 'mp3' is not available on this server. Available: …`（换格式）。两者都不得出现 `ffmpeg`、路径或二进制名。
- 可用性在**启动时一次性判定**（记一行日志）；`encode()` 不得每个请求都去 shell 询问。
- `speed`（保持音高的时间伸缩）在此处应用，绝不在 `engine.py` 中。它只在 `speech()` 里校验一次；`encode()` 信任其输入。
- 参考音频必须可解码：在 `synthesize()` **之前**探测。不可解码 → `400`，绝不是 `500`（按扩展名/MIME 判断不算校验 —— 要解码内容）。

---

## 5. `engine.py`（唯一的模型相关文件）

```python
def load(checkpoint: Path, **options) -> None: ...
def synthesize(text: str, *, ref_audio: str, ref_text: str | None,
               language: str) -> "np.ndarray": ...    # 24 kHz mono float32
```

1. `synthesize()` 返回 24 kHz 单声道的一维 `float32`，**不得**编码、不得应用 `speed`、不得涉及 HTTP。若本文件中出现 `response_format`、`ffmpeg`、`base64`、`soundfile.write` 或 `fastapi`，说明分层已被破坏。
2. 每次调用重置随机种子，使相同请求产生相同音频。模型失败时抛出普通异常（宿主 → `500`）。
3. 固定解码参数是 bundle 常量，永不作为请求字段：

```
mode=clone · seed=42 · num_step=32 · guidance_scale=2.0 · position_temperature=5.0
denoise=True · preprocess_prompt=True · postprocess_output=True
```

---

## 6. `flashcli-bundle.json`（format_version 4）

```json
{
  "format": "flashcli-model-bundle",
  "format_version": 4,
  "protocol_version": 1,
  "name": "<model>_flashrt",
  "description": "<model> TTS on FlashRT (<precision/engine>); GPU range; measured RTF <x>",
  "defaults": {
    "entry": {
      "serve": {
        "kind": "python",
        "module": "serve",
        "attr": "ServeEngine",
        "mode": "engine",
        "capabilities": ["openai.audio.speech"],
        "concurrency": 1
      }
    },
    "python_abi": "312",
    "python_dependencies": {
      "torch": { "package": "torch==<ver>", "index": "<130>" },
      "pip": ["numpy", "soundfile", "librosa", "fastapi", "<model-package>"]
    },
    "env": { "FLASHRT_EAGER_CODEC": "1" },
    "resources": { "min_vram_mib": 12288 },
    "weights": {
      "source": "huggingface",
      "repo": "<org>/<model>",
      "revision": "<40-hex commit sha>"
    }
  },
  "environments": {
    "sm86-cu130-linux-x86_64-py312":  { "runtime": "runtime/sm86-cu130-linux-x86_64-py312" },
    "sm89-cu130-linux-x86_64-py312":  { "runtime": "runtime/sm89-cu130-linux-x86_64-py312" },
    "sm120-cu130-linux-x86_64-py312": { "runtime": "runtime/sm120-cu130-linux-x86_64-py312" }
  }
}
```

规则

1. `format_version` 为 **4**，`protocol_version` 为 **1**。
2. `entry.serve`：`kind: "python"`、`mode: "engine"`、`attr: "ServeEngine"`，且模块文件必须存在。
3. `capabilities`：恰好 `["openai.audio.speech"]`。不得加入 chat 能力（那需要 `chat`/`chat_stream`）。写成 `[]` 则完全不会暴露语音路由。
4. 同步 `speech()` 使用 `concurrency: 1`；`N>1` 需要异步门控方法。
5. `weights.revision`（以及 `extra_weights.*.revision`）必须是完整 40 位 SHA —— 分支名/标签会被拒绝。
6. `python_abi` 必须与每个环境键的 `-py{PY}` 后缀一致。
7. engine 模式下，`env` 是声明 bundle 级环境变量的唯一方式（永不读取 `FLASHCLI_CHECKPOINT` —— 那是 script 模式）。
8. 不要把 `flashcli-bundle`（或 `flashcli`）写进 `pip`：宿主自己安装平台包。`pydantic`/`uvicorn` 也不需要 —— 请求模型与服务器都由宿主提供。
9. `resources.min_vram_mib`：实测峰值留少量余量（峰值 11.4 GiB → `12288`）。
10. `build.sources[]` 由 `pack` 写入 `dist/flashcli-bundle.json`；不要手写。
11. `runtime` 目录：原生产物必须匹配环境 OS（Linux/macOS 用 `.so`，Windows 用 `.pyd`）；允许纯 Python 的 runtime 目录；多个环境可以共用一个。

---

## 7. Native 产物

```
runtime/<env-key>/
└── {module_base}-{flashrt_abi}-{build_tag}.{so|pyd}  # Unix 用 .so，Windows 用 .pyd
```

- 宿主在导入入口**之前**，按 `module_base` 把每个 `.so`/`.pyd` 注册为扩展模块。
- 不要在文件名里硬编码环境键；不要把 `.so`/`.pyd` 放在根目录或 `flash_rt/` 内。
- `flash_rt/`（若随包提供）只含 Python：要么是公开的（根目录），要么属于某个环境（在 runtime 目录内）。

---

## 8. 构建 → 打包 → 校验（要执行的命令）

```bash
# 1) author tree: manifest + serve.py + audio_encode.py + engine.py (+ flash_rt/ + runtime/)
# 2) static validation
flashcli bundle validate <bundle-root-or-dist>

# 3) host smoke (host runs HTTP; the bundle only supplies the engine)
flashcli serve <bundle-root> &        # or: flashcli serve flashcli-bundle/<name>:<version>
until curl -sf localhost:8000/v1/models >/dev/null; do sleep 1; done
# standard OpenAI client shape: model+voice are sent and MUST be accepted-and-ignored
curl -s -X POST localhost:8000/v1/audio/speech -H 'Content-Type: application/json' -d '{
  "model":"tts-1",
  "voice":"alloy",
  "input":"hello",
  "reference_audio":"/abs/ref.wav",
  "reference_text":"hello",
  "language":"en",
  "response_format":"wav"}' -o /tmp/t.wav -w '%{http_code}\n'
file /tmp/t.wav                    # RIFF, 24000 Hz, mono
```

错误路径**不在此重复列出**：执行 §10.1 的八条断言（每条一个 `curl`）。

`pack`（维护方）只把发布集与选中的 runtime 单元复制进 `dist/`，并把 `build.sources[]` 合并进 `dist/flashcli-bundle.json`。把 `dist/` 上传为新的 FlashHub 版本，然后确认版本接口返回完整的 `files[]` —— 包括 `runtime/` 子目录下的 `.so`/`.pyd` URL。

---

## 9. 参考实现

三个文件是 `serve.py`（`ServeEngine`）、`audio_encode.py`（六种格式）与 `engine.py`（模型数学）。它们的强制行为见 §3–§5；完整可用的代码见**附录 A（§12）**。请从附录出发，替换模型相关部分，然后执行 §10。

## 10. 验收清单（权威）

- [ ] 目录树 = §1 或通用规范 §2.3 的按环境根目录布局；无测试/文档/缓存/权重/构建脚本
- [ ] 根目录有 `flashcli-bundle.json`；`format_version: 4`、`protocol_version: 1`
- [ ] 存在 `defaults`；`environments` 非空；无 `variants`/`backends`/`entries`/顶层 `runtime`
- [ ] `entry.serve`：`kind: python`、`mode: engine`、`module: serve`、`attr: ServeEngine`
- [ ] `capabilities` = `["openai.audio.speech"]`；`concurrency: 1`
- [ ] `python_abi` 与每个环境键的 `-py{PY}` 后缀一致
- [ ] `python_dependencies.pip` 含 `fastapi`/`soundfile`/`librosa` 与模型包；不含 `python-multipart`
- [ ] `.so`（Unix）/`.pyd`（Windows）只在 runtime 目录内；`flash_rt/` 只含 Python，且无 `.pyc`/`__pycache__`
- [ ] `weights.revision`（以及任何 `extra_weights.*.revision`）= 40 位十六进制 SHA
- [ ] `resources.min_vram_mib` 按实测峰值设置（推荐）
- [ ] 每个非空 `environments.<key>.runtime` 目录都存在；**纯 Python/CPU 环境可以省略 `runtime`**
- [ ] 若 runtime 目录含原生产物，文件名可辨认出扩展模块且后缀匹配服务端 OS（Unix 用 `{module_base}-….so`，Windows 用 `.pyd`）
- [ ] 无歧义的 fallback 条目：精确环境键优先；fallback（如有）必须在 `os`/`arch`/`python_abi`/`vendor`/`sm`/`cuda` 上可区分
- [ ] 不可共享的文件位于所属环境的 runtime 目录内；其余皆为公开
- [ ] `flash_rt/`（若随包）只包含**从入口可达的模块**（无未使用的模型/前端代码）
- [ ] 上传后的版本返回完整 `files[]`，包含子目录下的 `.so`/`.pyd` URL
- [ ] `ServeEngine` 实现 `model_id`、`load`、`warmup`、`speech`
- [ ] `speech()` 从 `request.extras` 读取 `reference_audio` / `reference_text` / `language`
- [ ] `speech()` 校验：绝对路径、普通文件、≤10 MiB、可解码（探测）、时长上限、
      `reference_text` ≤2000、`language` 在声明集合内（不仅是非空）
- [ ] `speech()` 拒绝越界 `speed`（`400`）并把 `speed` 原样传出；
      时间伸缩在 `audio_encode.encode()` 中应用，绝不在 `engine.py` 中
- [ ] bundle 中无 `uvicorn`/`FastAPI(`/`@app.`/`@router.`/`ctypes`
- [ ] `flashcli bundle validate <tree>` 通过
- [ ] 冒烟：`/v1/models` 返回 200 → speech 返回 200 → `wav` 为 24 kHz 单声道
- [ ] `dist/flashcli-bundle.json` 含 `build.sources[]`，且对所有环境一致

### 10.1 bundle 侧负向断言（必须失败）

只通过正向清单的 bundle **不可接受**：上一轮 45/45 正向用例全过，却仍带出四个缺陷。每行一个 `curl`。

- [ ] `speed: 0.1`、`speed: 10`、`speed: NaN` → **`400 invalid_value`**，无音频，且响应明显快于
      一次生成（证明没有发生 GPU 计算）
- [ ] `instructions: "cheerful"` → `400 unsupported_parameter`；`stream_format: "sse"` →
      `400 unsupported_value`（两者均带 `param`）；`stream_format: "audio"` → `200`
- [ ] 三个扩展字段全部缺失 → **一条** `400 missing_required_parameter`，`param: reference_audio`
      （首个缺失项），`message` 列出全部三个
- [ ] 多余未知顶层键（`"foo": 1`）→ `200`（未知键正是扩展字段的传输通道）
- [ ] `response_format: "ogg"` → `400 invalid_value` + `is not supported. Valid values: …`；无
      `ffmpeg` 时 `"mp3"` → `400 unsupported_value` + `is not available on this server. Available: …`，
      且**绝不**在 `200` 下返回 wav 内容
- [ ] `response_format: "opus"` → `Content-Type: audio/opus`（不是 `audio/ogg`）；`wav`/`pcm`
      为 24 kHz 单声道
- [ ] 错误的 `reference_audio`（相对路径 / `~` / URL / 目录 / FIFO / 不可解码 / >60 秒）→ 在任何
      GPU 计算之前返回 `400`；`language: "xx"` → `400`

### 10.2 机械自检（上传前执行）

```bash
cd /path/to/bundle            # the unpacked bundle root
FILES="serve.py engine.py audio_encode.py flashcli-bundle.json"

# 1) no HTTP layer, no error rendering, no `detail` envelopes
grep -rnE '@(app|router)\.|FastAPI\(|JSONResponse|StreamingResponse|add_exception_handler|"detail"' $FILES >/dev/null \
  && echo "FAIL: http/error layer" || echo "OK: no http layer"

# 2) no fallbacks, no clamping, no wrong MIME, no vendored binaries
grep -rnE 'or "mp3"|min\(4\.0, max\(0\.25|reshape\(-1\)|audio/ogg|apt-get' $FILES >/dev/null \
  && echo "FAIL: fallback/clamp/mime" || echo "OK: no fallbacks"

# 3) layering: engine.py must not encode or speak HTTP
grep -nE 'soundfile|ffmpeg|base64|response_format|fastapi' engine.py >/dev/null \
  && echo "FAIL: engine.py encodes" || echo "OK: layering"

# 4) no invented error vocabulary
grep -rnE 'server_busy|gpu_busy|model_not_loaded|service_unavailable_error|server_is_overloaded' $FILES >/dev/null \
  && echo "FAIL: invented code" || echo "OK: vocabulary"

# 5) required entry points exist
grep -q 'class ServeEngine' serve.py && grep -q 'def speech' serve.py \
  && echo "OK: symbols" || echo "FAIL: missing ServeEngine.speech"
```

四条无法用 grep 表达的正向断言（事件顺序、包络形状、MIME、500 固定文案）由 §10.1 各用一条
`curl` 覆盖 —— 不要用增加说明文字代替。

### 10.3 宿主侧行为不在本文范围内

错误包络、`422`→`400` 映射、并发状态码（`429`）、`X-Request-ID`，以及 `media_type` 兜底规则
都属于**宿主**行为，见 `bundle_serve_protocols.md`。其中任一项不正确，缺陷都在 `flashcli`（或网关），
**重新打多少次 bundle 都不会修好** —— 请不要把它记为模型或 bundle 的缺陷。

## 11. 模型适配表

| 模型 | `load()` | `synthesize()` 说明 |
|---|---|---|
| OmniVoice | `from_pretrained` fp16 + FlashRT inject | `create_voice_clone_prompt(ref_audio, ref_text)` → `generate(voice_clone_prompt=…)` |
| Chatterbox | 多语言权重 | 参考片段作为 speaker prompt |
| CosyVoice | CosyVoice + vocoder | `inference_zero_shot(text, ref_text, ref_audio)` |
| Qwen3-TTS | Base 与 CustomVoice | 克隆走 Base；风格走 CustomVoice |
| Piper / Kokoro | onnx + voice config | 不支持克隆 → 传 `reference_audio` 即 `400`；`voice` **必填**并按音色表校验 |

以上全部：`synthesize()` 输出 24 kHz 单声道 `float32`；`speed` 与编码始终在 `engine.py` 之外。

---

## 12. 附录 A —— 参考实现（复制后填入 TODO）

> 本附录让单份文档即可作为产包的完整输入。它是**参考代码，不是额外要求**：若与 §3、§4 或
> §10 冲突，以正文为准，并应修正附录。

### 12.1 `serve.py`

```python
"""ServeEngine for <model>. The host owns HTTP; this module only implements the engine contract."""
from __future__ import annotations

import math
from pathlib import Path
from typing import Any, Optional

from fastapi import HTTPException
from flashcli_bundle.protocol import SpeechRequest, SpeechResult

import audio_encode
import engine

MAX_INPUT_CHARS = 4096
REF_TEXT_MAX = 2000
REF_MAX_MB = 10
REF_MAX_SECONDS = 60

#: Languages this model accepts (keep in sync with the bundle doc, §3.1).
LANGUAGES = ("zh", "en", "ja", "ko", "auto")


def _error(status: int, code: str, param: Optional[str], message: str) -> HTTPException:
    """Error carrying the machine-readable code plus the offending field."""
    return HTTPException(status, {"message": message, "code": code, "param": param})


class ServeEngine:
    """Host-loaded engine: load → warmup → speech()."""

    model_id = "<model>_flashrt"

    # -- lifecycle -------------------------------------------------------
    def load(self, checkpoint: Path, preset: Any = None, **options: Any) -> None:
        audio_encode.probe_formats()          # one log line about available response formats
        engine.load(checkpoint, **options)

    def warmup(self, spec: Optional[str] = None) -> None:
        warm = getattr(engine, "warmup", None)
        if callable(warm):
            warm()

    # -- inference -------------------------------------------------------
    def speech(self, request: SpeechRequest) -> SpeechResult:
        text = request.input
        if not text.strip():
            raise _error(400, "invalid_value", "input", "input is required")
        if len(text) > MAX_INPUT_CHARS:
            raise _error(400, "string_above_max_length", "input",
                         f"input exceeds {MAX_INPUT_CHARS} characters")

        speed = float(request.speed)
        if not math.isfinite(speed) or not 0.25 <= speed <= 4.0:
            raise _error(400, "invalid_value", "speed",
                         f"speed must be within 0.25-4.0, got {speed}")

        extras = request.extras or {}
        ref_audio = str(extras.get("reference_audio") or "").strip()
        ref_text = str(extras.get("reference_text") or "").strip()
        language = str(extras.get("language") or "").strip().lower()

        # One aggregated error, but `param` names the first missing field so that a
        # client keying on e.param still gets something actionable.
        missing = [name for name, value in (
            ("reference_audio", ref_audio),
            ("reference_text", ref_text),
            ("language", language),
        ) if not value]
        if missing:
            raise _error(400, "missing_required_parameter", missing[0],
                         "missing required field(s): " + ", ".join(missing))

        path = Path(ref_audio)
        if not path.is_absolute():
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio must be an absolute path")
        if not path.is_file():
            raise _error(400, "invalid_value", "reference_audio",
                         f"reference_audio not found: {path}")
        try:
            size = path.stat().st_size
        except OSError:
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio is unreadable") from None
        if size > REF_MAX_MB * 1024 * 1024:
            raise _error(413, "request_too_large", "reference_audio",
                         f"reference_audio exceeds {REF_MAX_MB} MiB")

        if len(ref_text) > REF_TEXT_MAX:
            raise _error(400, "string_above_max_length", "reference_text",
                         f"reference_text must be at most {REF_TEXT_MAX} characters")
        if language not in LANGUAGES:
            raise _error(400, "invalid_value", "language",
                         f"language '{language}' is not supported; "
                         f"use one of {', '.join(LANGUAGES)}")

        try:
            seconds = audio_encode.probe(str(path))
        except ValueError:
            raise _error(400, "invalid_value", "reference_audio",
                         "reference_audio is not decodable") from None
        if seconds > REF_MAX_SECONDS:
            raise _error(400, "invalid_value", "reference_audio",
                         f"reference_audio is {seconds:.1f}s, "
                         f"max {REF_MAX_SECONDS:.0f}s")

        wav = engine.synthesize(text, ref_audio=str(path), ref_text=ref_text,
                                language=language)
        audio, media_type = audio_encode.encode(wav, request.response_format, speed)
        return SpeechResult(audio=audio, media_type=media_type)
```

### 12.2 `audio_encode.py`

```python
"""Encode a 24 kHz mono float32 waveform into an OpenAI response_format."""
from __future__ import annotations

import io
import json
import logging
import math
import shutil
import subprocess
from typing import Any

import numpy as np
import soundfile as sf
from fastapi import HTTPException

log = logging.getLogger(__name__)

SAMPLE_RATE = 24000
VALID_FORMATS = ("mp3", "opus", "aac", "flac", "wav", "pcm")

_FFMPEG_FORMATS = {
    "mp3": (["-c:a", "libmp3lame", "-b:a", "128k", "-f", "mp3"], "audio/mpeg"),
    "opus": (["-c:a", "libopus", "-b:a", "48k", "-f", "ogg"], "audio/opus"),
    "aac": (["-c:a", "aac", "-b:a", "128k", "-f", "adts"], "audio/aac"),
}

_AVAILABLE: list[str] | None = None


def _ffmpeg() -> str | None:
    return shutil.which("ffmpeg")


def available_formats() -> list[str]:
    global _AVAILABLE
    if _AVAILABLE is None:
        _AVAILABLE = ["wav", "flac", "pcm"] + (list(_FFMPEG_FORMATS) if _ffmpeg() else [])
    return list(_AVAILABLE)


def probe_formats() -> list[str]:
    """Called once from load()/warmup(): detect capabilities and log one actionable line."""
    formats = available_formats()
    missing = [f for f in VALID_FORMATS if f not in formats]
    if missing:
        log.warning(
            "ffmpeg not found - %s disabled; available: %s. Install ffmpeg in the image "
            "(mp3 is the OpenAI default), or always send response_format=wav",
            "/".join(missing), ", ".join(formats))
    else:
        log.info("audio formats: %s", ", ".join(formats))
    return list(formats)


def probe(path: str) -> float:
    """Duration in seconds of a reference clip; ValueError when it does not decode."""
    try:
        info = sf.info(path)
        if info.frames > 0 and info.samplerate > 0:
            return info.frames / float(info.samplerate)
    except Exception:
        pass

    ffprobe = shutil.which("ffprobe")
    if ffprobe:
        proc = subprocess.run(
            [ffprobe, "-v", "error", "-select_streams", "a:0",
             "-show_entries", "stream=sample_rate,duration_ts", "-of", "json", str(path)],
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=60, check=False)
        if proc.returncode == 0:
            try:
                stream = json.loads(proc.stdout)["streams"][0]
                rate, frames = int(stream["sample_rate"]), int(stream.get("duration_ts") or 0)
                if rate > 0 and frames > 0:
                    return frames / float(rate)
            except Exception:
                pass

    raise ValueError("not decodable by soundfile or ffprobe")


def _mono(audio: Any) -> np.ndarray:
    a = np.asarray(audio, dtype=np.float32)
    if a.ndim != 1:
        raise RuntimeError(f"engine must return 1-D float32, got shape {a.shape}")
    peak = float(np.max(np.abs(a))) if a.size else 0.0
    if peak > 1.0:
        a = a / peak
    return np.clip(a, -1.0, 1.0)


def _stretch(audio: np.ndarray, speed: float) -> np.ndarray:
    if abs(speed - 1.0) < 1e-3 or audio.size == 0:
        return audio
    import librosa

    if not math.isfinite(speed) or not 0.25 <= speed <= 4.0:
        raise RuntimeError(f"speed {speed!r} reached encode() — speech() must reject it first")
    return librosa.effects.time_stretch(audio, rate=float(speed)).astype(np.float32, copy=False)


def encode(wav: Any, response_format: str = "mp3",
           speed: float = 1.0) -> tuple[bytes, str]:
    a = _stretch(_mono(wav), speed)
    fmt = str(response_format or "").strip().lower()

    if fmt == "pcm":
        return (a * 32767.0).astype("<i2").tobytes(), "audio/pcm"

    if fmt in ("wav", "flac"):
        buf = io.BytesIO()
        sf.write(buf, a, SAMPLE_RATE, format=fmt.upper(), subtype="PCM_16")
        return buf.getvalue(), f"audio/{fmt}"

    if fmt not in VALID_FORMATS:
        raise HTTPException(400, {
            "message": f"response_format '{fmt}' is not supported. "
                       f"Valid values: {', '.join(VALID_FORMATS)}",
            "code": "invalid_value", "param": "response_format"})
    if fmt not in available_formats():
        raise HTTPException(400, {
            "message": f"response_format '{fmt}' is not available on this server. "
                       f"Available: {', '.join(available_formats())}",
            "code": "unsupported_value", "param": "response_format"})

    args, media_type = _FFMPEG_FORMATS[fmt]
    wav_bytes = io.BytesIO()
    sf.write(wav_bytes, a, SAMPLE_RATE, format="WAV", subtype="PCM_16")
    proc = subprocess.run(
        [ffmpeg, "-hide_banner", "-loglevel", "error", "-i", "pipe:0", *args, "pipe:1"],
        input=wav_bytes.getvalue(), stdout=subprocess.PIPE, stderr=subprocess.PIPE,
        timeout=300, check=False)
    if proc.returncode != 0:
        raise RuntimeError("ffmpeg failed: " + proc.stderr.decode(errors="replace")[:400])
    return proc.stdout, media_type
```

### 12.3 `engine.py`

```python
"""Model adapter. The only model-specific module of the bundle."""
from __future__ import annotations

from pathlib import Path
from typing import Optional

import numpy as np

_model = None

NUM_STEPS = 32
GUIDANCE_SCALE = 2.0
POSITION_TEMPERATURE = 5.0
DEFAULT_SEED = 42


def load(checkpoint: Path, **options) -> None:
    global _model
    if _model is not None:
        return
    # TODO(1): build the model in fp16 on cuda:0 and inject the native runtime, e.g.
    #   import torch
    #   from mymodel import Model
    #   m = Model.from_pretrained(str(checkpoint), device_map="cuda:0", dtype=torch.float16).eval()
    #   import flash_rt; flash_rt.inject(m)
    #   _model = m
    raise NotImplementedError


def synthesize(text: str, *, ref_audio: str, ref_text: Optional[str],
               language: str) -> np.ndarray:
    if _model is None:
        raise RuntimeError("engine not loaded")
    # TODO(2): build conditioning from ref_audio / ref_text
    # TODO(3): generate and return a 24 kHz mono float32 waveform
    raise NotImplementedError
```
