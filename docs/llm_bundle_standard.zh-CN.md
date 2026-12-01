# LLM 类模型 Bundle 服务规范（OpenAI + Anthropic 兼容）

<p align="right"><a href="llm_bundle_standard.md">English</a> · <strong>简体中文</strong></p>

> **类别补充。** 通用 manifest、目录结构、权重、运行时与发布规则仍以
> [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) 为准；engine
> 模式的 host 行为（标准路由、鉴权、并发、请求日志、SSE 传输、错误转换）见
> [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)；本文只补充 LLM
> 专有的服务契约、打包要求和验收。

适用：FlashRT 适配的大语言模型（LLM）以 flashcli bundle（`format_version: 4`）发布到
FlashHub，并通过 `flashcli serve` 对外提供 **OpenAI 兼容**与 **Anthropic 兼容**接口。

参考实现（均已按本规范发布并实测）：

| 模型 | FlashHub 引用 | 说明 |
| --- | --- | --- |
| Spark-X2.6-4B | `xym/spark_x26_4b:1.0.7` | 参考实现；RTX 3060 / 4060 Ti / 5060 Ti + 天数 MR-V100 |
| Spark-X2.6-1.7B | `xym/spark_x26_1p7b:1.0.1` | 按本规范移植的第二个模型（胶水差异 < 100 行） |

---

## 1. 目标与总体要求

一个 LLM bundle 的 `flashcli serve` **必须**：

1. 同时提供 **OpenAI 兼容**（`/v1/chat/completions`、`/v1/responses`、
   `/v1/completions`、`/v1/models`）与 **Anthropic 兼容**（`/v1/messages`、
   `/v1/messages/count_tokens`）接口；
2. 支持流式（SSE）、工具调用（含并行与 `tool_choice`）、推理通道（thinking）、
   图片输入、可选的 API key 鉴权与单卡 FIFO 排队；可直接配置给 Claude Code、
   opencode、OpenAI Agents SDK 等智能体；
3. 使用 **engine 模式**的 `ServeEngine`；监听地址与端口由 host 的 `--host` /
   `--port` 提供；
4. 协议与模型分离：所有 LLM bundle 复用同一套协议实现，模型差异只写在“胶水”里；
5. 通过第 10 节的验收后再发布。

用户侧的使用方式因此对所有 LLM bundle 一致：

```bash
flashcli serve <org>/<name>:<version> --host 0.0.0.0 --port 8080 --api-key <key>
# OpenAI 兼容：    base_url = http://<host>:8080/v1
# Anthropic 兼容： base_url = http://<host>:8080
```

`--api-key` 是 bundle 在 `serve_options` 中声明的选项（见 §4.4），不是 host 选项；
留空表示不鉴权。

## 2. 集成方式与职责

```text
flashcli serve <ref> --host H --port P [--api-key K ...]
                  │  engine 模式：host 建立 FastAPI app、监听端口
                  ▼
┌──────── 协议层（所有 LLM bundle 共用，原样复制，禁止按模型修改）────────┐
│ OpenAI 路由：chat/completions、responses、completions、models        │
│ Anthropic 路由：messages、messages/count_tokens                       │
│ 鉴权、SSE、单 GPU FIFO 队列、stop 字符串、推理预算、工具调用解析       │
└───────────────────────────────┬───────────────────────────────────────┘
                                │ ModelAdapter 胶水契约（§5）
┌───────────────────────────────▼──── 每个模型自己实现 ─────────────────┐
│ _<model>_engine.py  load / render(chat template) / generate / decode   │
│                     / encode / is_end_token；声明 tool_parser 等       │
│ serve.py            class ServeEngine(LLMServeEngine): adapter_factory │
│ run.py              flashcli run 入口（复用同一胶水）                   │
└───────────────────────────────────────────────────────────────────────┘
```

| 层 | 负责 |
|----|------|
| flashcli host | 进程/venv/权重准备、`--host`/`--port` 监听、`/health` 与 `/v1/models` 基础路由、能力门控、请求日志 |
| Bundle `register_routes(app)` | 挂载协议层路由；先于 host 路由挂载并保持优先 |
| 协议层（参考实现：`llm_serve/`） | HTTP 解析、SSE、鉴权、排队、stop/推理/工具解析；不认识具体模型 |
| 模型胶水 `ModelAdapter` | 权重、chat template、按块生成 token、解码、结束符、parser 选择 |

规则：

- **必须**使用 engine 模式；**禁止** script 模式自起 `uvicorn`/`FastAPI`，也**禁止**在
  `serve_options` 中声明 `ip`/`host`/`port`。
- 推荐沿用参考实现的统一协议层：从参考 bundle 原样复制 `llm_serve/`，用
  `register_routes(app)` 挂载；`llm_serve` 路由优先于 host 同名默认路由。
- 不使用统一协议层时，也可以按
  [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) 声明
  `serve.capabilities` 并实现 `ServeEngine` 方法，但对外行为必须与本文一致。
- 协议层只依赖 `fastapi` / `uvicorn` / `pydantic`，不得依赖 torch；需要改协议层时改
  参考实现，并同步到所有 LLM bundle。

## 3. 发布目录结构

```text
<bundle>/                         # 发布根（dist/）
├── flashcli-bundle.json          # manifest（§4）
├── serve.py                      # flashcli serve 入口（ServeEngine，engine 模式）
├── run.py                        # flashcli run 入口（RunEngine，engine 模式）
├── _<model>_engine.py            # 模型胶水（§5）
├── llm_serve/                    # 统一协议层，原样复制
│   ├── __init__.py  adapter.py  anthropic_api.py  datatypes.py  debug.py
│   └── engine.py  media.py  openai_api.py  parsers.py  server.py
├── flash_rt/                     # entry 可达的 FlashRT Python 模块（无 .so）
├── runtime/<env>/*.so            # 每个 environment 的原生库
└── README.md  LICENSE  NOTICE
```

- 发布树必须最小：本规范、测试脚本、`.gitignore`、缓存、`__pycache__` 不进 `dist/`。
- 不要把模块命名为 `types.py` 等与标准库重名的名字（会遮蔽 stdlib，导致导入失败）。
- 每个模型一个 bundle；不同模型不共享 bundle ref。
- 协议层从参考 bundle 原样复制（不得修改）：

  ```bash
  flashcli bundle sync xym/spark_x26_4b:1.0.7      # 只拉 bundle 文件，不含权重
  cp -r ~/.flashcli/bundles/spark_x26_4b/1.0.7/llm_serve <your-bundle>/
  ```

## 4. Manifest（`flashcli-bundle.json`）规则

### 4.1 entry：serve 必须是 engine 模式

```json
"entry": {
  "run":   {"kind": "python", "module": "run",   "attr": "RunEngine",   "mode": "engine"},
  "serve": {"kind": "python", "module": "serve", "attr": "ServeEngine", "mode": "engine"}
}
```

- `--host`（默认 `0.0.0.0`）/ `--port`（默认 `8000`）由 host 提供；禁止在
  `serve_options` 中声明 `ip` / `host` / `port`。
- host 先调用 `ServeEngine.register_routes(app)` 再挂自带路由，因此协议层路由优先。
- **禁止** script 模式自起服务：参数、帮助、日志与 venv 行为会与其它 bundle 不一致。

### 4.2 依赖

```json
"python_dependencies": {
  "torch": {"package": "torch==2.14.1", "index": "cu130"},
  "pip": ["numpy==2.5.4", "transformers==5.20.2", "safetensors==0.8.0",
          "fastapi==0.162.0", "uvicorn==0.54.0", "pydantic==2.14.1"]
}
```

协议层只需要 `fastapi` / `uvicorn` / `pydantic`；`transformers` 用于 tokenizer 与 chat
template。版本必须固定（完整提交/版本号，不用浮动的 `>=`）。

### 4.3 能力声明

- 协议层通过 `register_routes` 自行注册 OpenAI/Anthropic 路由，这些路由不受
  `serve.capabilities` 门控。
- `capabilities` 可保持缺省（等价于 `["openai.chat"]`，要求 `chat`/`chat_stream`，
  `llm_serve` 已提供）；也可以只声明引擎确实实现方法的协议。
- 不要为了“开启”路由而声明 host 会强制检查、但胶水未实现的方法（例如
  `anthropic.count_tokens` 要求 `count_tokens`）；否则 serve 启动失败。
- `/health`、`/v1/models`、`/v1/models/{id}` 始终存在；协议层注册的同名路由优先。

### 4.4 统一 `serve_options`

所有 LLM bundle **必须**提供同名、同语义的选项：

```json
[
  {"name": "model_name", "type": "string", "default": "<model-id>", "phase": "load",
   "help": "Model id reported by /v1/models and in responses (requests may name any model)."},
  {"name": "api_key", "type": "string", "default": "", "phase": "load",
   "help": "Require this key as 'Authorization: Bearer <key>' or 'x-api-key: <key>' (empty: no auth)."},
  {"name": "default_max_tokens", "type": "integer", "default": 8192, "phase": "load",
   "help": "max_tokens for OpenAI requests that omit it (always capped by the context left)."},
  {"name": "enable_thinking", "type": "boolean", "default": true, "phase": "load",
   "help": "Default for the reasoning channel when a request does not choose."},
  {"name": "max_thinking_tokens", "type": "integer", "default": 8192, "phase": "load",
   "help": "Reasoning tokens before the server closes the thinking channel and lets the model answer (requests may set a budget; reasoning_effort=low caps it at 2048; 0 disables)."},
  {"name": "tool_temperature", "type": "float", "default": 0.0, "phase": "load",
   "help": "Temperature for requests that carry tools and set none (0 = greedy; negative = the model's default sampling)."},
  {"name": "image_input", "type": "string", "default": "placeholder", "phase": "load",
   "help": "Image parts on a text-only model: placeholder (replace with a note) | reject (HTTP 400)."},
  {"name": "max_queue", "type": "integer", "default": 32, "phase": "load",
   "help": "Requests allowed to wait for the GPU (batch 1, FIFO); beyond it the server answers 503."},
  {"name": "max_seq", "type": "integer", "default": 32768, "phase": "load",
   "help": "KV/context budget in tokens (prompt + generation)."},
  {"name": "prefill_cap", "type": "integer", "default": 32768, "phase": "load",
   "help": "Largest prompt accepted by the request path."},
  {"name": "warmup", "type": "string", "default": "", "phase": "warmup",
   "help": "Capture graphs before serving: prompt_tokens:new_tokens[,..]."}
]
```

- 模型专有参数（如 `spec_rows`、`kv_dtype`、`weight_route`、`stream_chunk`、
  `first_token_from_decode`）接在后面，由胶水 `load(**options)` 读取。
- `max_seq` / `prefill_cap` 在加载时分配 KV，只能启动时设置；参考实现默认 32k
  （智能体的系统提示 + 工具定义约 11k token）。需要更长时两者一起调大（如 131072）。
- `run_options` 按发布标准声明（`prompt`、`max_tokens`、`temperature`、`top_p`、
  `seed`、`enable_thinking` + 模型加载参数）。

## 5. 模型胶水契约

协议层通过 `ModelAdapter` 调用模型；胶水只实现模型差异。必需成员：

| 成员 | 说明 |
|------|------|
| `model_id` | `/v1/models` 与响应中的 id；`load` 时取 `options["model_name"]` |
| `context_length` / `max_prompt_tokens` | 上下文总长度与最长 prompt（按 KV 分配设置） |
| `tool_parser` | `"glm45"` / `"hermes"` / `"qwen3_coder"` / `None`（§6） |
| `reasoning_parser` | `"think"`（模板有 `<think>…</think>`）或 `None` |
| `supports_tools` / `supports_vision` | 能力声明；`supports_vision=False` 时图片按 `image_input` 处理，不进入 `render` |
| `load(checkpoint, **options)` | 加载一次、常驻显存 |
| `render(request) -> Prompt` | 按 checkpoint 的 chat template 渲染并分词 |
| `generate(prompt, params, cancel)` | 按块 yield 新 token id；遇结束符或 `cancel` 置位即停 |
| `decode(ids)` | `skip_special_tokens=True`；`<think>`、`<tool_call>` 等非 special 标签必须保留 |
| `encode(text)` | 不加特殊符号分词；**必须实现**，推理预算依赖它 |
| `is_end_token(id)` | EOS 与模板的轮次结束符（如 `<\|im_end\|>`） |
| `warmup(spec)` / `info()` | 可选：预捕获图 / 附加 `/health` 字段 |

`render` 的要求：

1. `request.messages` 已统一为 `system / user / assistant / tool` 四种角色（OpenAI
   `developer`、Anthropic `system` 轮 / `tool_result` / `tool_use` / `thinking`、
   Responses `function_call` / `function_call_output` / `reasoning` 均已映射）；转成
   模板需要的 dict：assistant 的 `reasoning_content`、`tool_calls`（`arguments` 按模板
   要求给 dict 或 JSON 字符串），tool 消息的 `content`。
2. `tokenizer.apply_chat_template(chat, tools=[t.as_openai() ...],
   add_generation_prompt=True, enable_thinking=..., **request.extras.get("chat_template_kwargs", {}))`。
3. **必须**在结果后原样拼接 `request.extras["assistant_prefix"]`（强制工具调用、助手
   预填用），再以 `add_special_tokens=False` 分词。
4. `Prompt.reasoning_open`：生成提示已打开 `<think>` 时为 `True`；有
   `assistant_prefix` 时为 `False`。

入口 `serve.py` 只需继承协议层基类：

```python
from llm_serve.server import LLMServeEngine

from _model_engine import ModelAdapter_


class ServeEngine(LLMServeEngine):
    adapter_factory = ModelAdapter_
```

`run.py` 复用同一胶水，实现 `RunEngine.load` / `predict`（单 prompt 进、单答案出），
按需扩展模型专有测速参数。

## 6. 工具调用与推理格式

打开 checkpoint 的 `chat_template.jinja`（或 `tokenizer_config.json` 的
`chat_template`），看 assistant 的 `tool_calls` 如何渲染：

| 模板里的工具调用 | `tool_parser` | 典型模型 |
| --- | --- | --- |
| `<tool_call>NAME<arg_key>K</arg_key><arg_value>V</arg_value></tool_call>` | `glm45` | Spark-X2.x、GLM-4.5/4.6 |
| `<tool_call>{"name": ..., "arguments": {...}}</tool_call>` | `hermes` | Qwen2.5、Qwen3、Hermes |
| `<tool_call><function=NAME><parameter=K>V</parameter></function></tool_call>` | `qwen3_coder` | Qwen3-Coder、Qwen3.5+/3.6 |

- 模板有 `<think>…</think>` → `reasoning_parser = "think"`。
- 用 tokenizer 确认这些标签为 **非 special token**（`skip_special_tokens=True` 解码后
  仍在）；否则 `decode` 需改用 `skip_special_tokens=False` 并自行去掉 EOS。
- 结束符除 EOS 外还要包含模板的轮次结束 token。
- 新格式：在 `llm_serve/parsers.py` 的 `TOOL_FORMATS` 增加一项（起止标签、解析函数、
  强制调用前缀），并在离线测试中覆盖“任意切分点”的流式解析；该改动回写参考实现并同步
  所有 LLM bundle。

## 7. 流式

`generate` 每 yield 一块 id，协议层就解码并推给客户端；遇结束符或 `cancel`（客户端
断开）应尽快停止。实现方式按优先级：

1. **frontend 支持逐步/分块 decode**：每 8~16 个 token yield 一次。
2. **整请求 CUDA Graph（FlashRT 常见）**：把 decode 循环的终止位置放在设备内存，每块
   只把它抬高 N 再重放同一张图，读出这一块 token。**不改 kernel、复用原图**，与整段
   生成逐 token 一致；遇到结束符即停。**不要流水线化**（提前排下一块）：最后一块会在
   轮次结束后继续占 GPU，推迟下一个请求。
3. **只能一次生成**：一次 yield 全部 id——可用但不推荐。

建议同时做：

- 加载时预捕获所有 key 桶的请求图，避免首个请求付捕获开销。
- 可选：首个答案 token 走 decode 路径（prefill 除最后一个 prompt token 外的全部，再把
  最后一个 token 放回 decode 循环），减少多行 prefill 量化对首 token 的影响；TTFT 多
  约一次 decode 步。

## 8. 服务端行为规则（必须一致）

以下行为由统一协议层实现，新模型自动获得；**不得**在胶水或 bundle 中改变。

| 规则 | 原因 / 依据 |
| --- | --- |
| engine 模式；`--host`/`--port` 由 host 提供 | 发布标准；与其它 bundle 一致 |
| 同时提供 OpenAI（chat / responses / completions）与 Anthropic（messages / count_tokens） | Claude Code 走 Anthropic；opencode、Agents SDK 走 OpenAI |
| 请求中的 `model` 可为任意值 | 智能体常写死模型名 |
| batch=1 FIFO 排队，超过 `max_queue` 才 503 | 智能体常并发发请求 |
| 推理内容单独返回：`reasoning_content` / `thinking` 块 / `reasoning` 项 | 各客户端标准字段；`<think>` 标签不得漏进正文 |
| 推理预算：默认 8192；`reasoning_effort=low` 为 2048；不超过 `max_tokens − max(256, max_tokens/4)` | 开放式 agent 轮次会在推理里绕圈，单卡被长时间占用；超预算由服务端收尾 `</think>` 并继续作答 |
| 带工具且未指定 temperature 的请求贪心解码（`tool_temperature=0`） | 低比特模型采样时会偶尔抄错上下文里的文件路径 |
| 其它请求用 checkpoint 推荐采样 | 纯贪心更容易在推理里绕圈 |
| 工具调用宽容解析（缺 `<arg_key>`、工具名后直接写值、未知工具名仍作为调用返回） | 小模型常见；把标签当正文返回会让 agent 卡住 |
| 文本模型收到图片默认替换为提示文字（`image_input=reject` 改为 400） | 截图类工具结果不应让 agent 中断 |
| 错误按各协议格式返回；超长 prompt 为 400 `context_length_exceeded` | 客户端据此提示或压缩上下文 |
| 客户端断开即取消生成（一块之内释放 GPU） | 不让被放弃的请求占卡 |
| 默认日志每请求一行；调试存档由 `LLM_SERVE_DEBUG_DIR` / `LLM_SERVE_DEBUG_ALL` 开启 | 存档含对话内容，默认关闭 |

## 9. 接口清单与智能体配置

| 方法 | 路径 | 规范 | 说明 |
| --- | --- | --- | --- |
| `POST` | `/v1/chat/completions` | OpenAI | 流式（`stream_options.include_usage`）、`tools`/`tool_choice`/`parallel_tool_calls`（及旧 `functions`）、图片 part、`response_format`、`reasoning_effort`、`stop`、`seed`、`n` |
| `POST` | `/v1/responses` | OpenAI | `input`（文本 / message / `function_call` / `function_call_output` / reasoning）、`instructions`、function tools、`previous_response_id`、流式事件 |
| `POST` | `/v1/completions` | OpenAI | 旧版文本补全 |
| `POST` | `/v1/messages` | Anthropic | `system`（含 messages 内 system 轮）、text/image/`tool_use`/`tool_result`/`thinking` 块、`tools`/`tool_choice`、`thinking`（enabled/adaptive/disabled、`display: omitted`）、`stop_sequences`、流式事件 |
| `POST` | `/v1/messages/count_tokens` | Anthropic | 按真实 chat template 计数 |
| `GET` | `/v1/models`、`/v1/models/{id}` | 两者 | 带 `anthropic-version` 头返回 Anthropic 格式 |
| `GET` | `/health` | — | 忙闲、排队数、GPU、加载参数 |

推理通道开关：OpenAI `"reasoning_effort": "none"` 或
`"chat_template_kwargs": {"enable_thinking": false}`；Anthropic
`"thinking": {"type": "disabled"}`；Responses `"reasoning": {"effort": ...}`。

智能体配置：

| 类型 | Base URL | Key | 模型名 |
| --- | --- | --- | --- |
| OpenAI 兼容（OpenAI SDK / Agents SDK、opencode、LangChain、Dify、Cline、Continue 等） | `http://<host>:<port>/v1` | `--api-key` 的值 | `<model-id>` |
| Anthropic 兼容（Claude Code、Anthropic SDK） | `http://<host>:<port>`（不带 `/v1`） | `--api-key` 的值 | `<model-id>` |

```bash
ANTHROPIC_BASE_URL=http://<host>:8080 ANTHROPIC_API_KEY=<key> claude --model <model-id>
```

## 10. 验收

发布前必须全部完成（脚本位于参考实现仓库的 `scripts/serve/`）：

| 步骤 | 内容 | 验收 |
| --- | --- | --- |
| 1. 协议层离线测试 | 假模型驱动官方 SDK；推理/工具/stop 解析在任意切分点 | 全部 PASS（改过协议层必跑） |
| 2. 流式一致性 | 分块流式与整段生成逐 token 对比（贪心，多种块大小） | 全部一致 |
| 3. 官方 SDK 实测 | OpenAI / Anthropic：非流式、流式、工具与回填、强制工具、JSON、stop、长度、图片、Responses（含 `previous_response_id`）、count_tokens、长 prompt、并发 | 全部 PASS |
| 4. OpenAI Agents SDK | Responses 与 Chat Completions 两种模型，含并行工具与流式 | 4/4 |
| 5. 鲁棒性 | 断连释放 GPU、采样切换后可复现、长上下文、超长报错、`max_tokens` 截断 | 全部 PASS |
| 6. 智能体场景 | opencode 日常场景 / Claude Code 多步工具任务 | 无 HTTP 错误（除正确 400）、无工具标签泄漏、无失控生成 |
| 7. `flashcli run` | 默认参数与模型专有测速参数 | 正常 |

注意：

- 测试必须用 `dist/` 发布树经 `flashcli serve` 运行，而不是开发目录。
- 排查用调试日志：`LLM_SERVE_DEBUG_DIR=<dir> LLM_SERVE_DEBUG_ALL=1 flashcli serve ...`，
  `gen-*.json` 含实际 prompt、原始输出 token 与解析事件，可区分“模型输出”与
  “协议/解析”问题。
- 精度参考：用简单一问一答对比首个答案 token 与 HF bf16 原模型（transformers 版本需
  与 checkpoint 自带代码匹配；先确认两边 token id 完全一致）。
- 跑 opencode 必须同时设置 `--dir`、环境变量 `PWD` 与 `OPENCODE_CONFIG`，并关闭 stdin，
  否则它可能根本没有请求被测服务；以服务端日志中确有请求为准。

## 11. 发布

1. `pack` 只复制发布所需文件到 `dist/`（含协议层，不含本规范与测试脚本），去掉
   `__pycache__`。
2. `flashcli bundle validate dist`；用 `flashcli serve dist --checkpoint ...` 完成
   第 10 节。
3. 按 [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) 上传 FlashHub 并
   核对文件与 md5；每个版本是独立文件集合，原生库未变时新版本仍要包含同样的 `.so`。
4. 从 FlashHub 引用实际执行 `flashcli serve <org>/<name>:<ver>` 验证一次。

## 12. 常见问题

| 现象 | 原因 / 处理 |
| --- | --- |
| `flashcli serve --ip ...` 报参数错误 | engine 模式用 `--host`；`ip`/`port` 不能声明在 `serve_options` |
| 客户端 422、路由不生效 | FastAPI 的 `Request` 等类型必须模块级 import（`from __future__ import annotations` 下局部 import 会被当成 query 参数） |
| 正文里出现 `<tool_call>…` 原文 | 模型输出格式错误或 `tool_parser` 选错；看 `gen-*.json` 的原始输出 |
| 一轮推理不结束、所有请求变慢 | 推理预算被关闭或胶水未实现 `encode` |
| 只有推理、没有回答 | `max_tokens` 太小或预算规则被改；协议层会把预算限制在给回答留空间的范围内 |
| 智能体偶尔“文件不存在”，路径里有错字 | 低比特量化的复制噪声；确认带工具请求为贪心（`tool_temperature=0`） |
| 首个请求慢几十 ms | 新 bucket / 新 prompt 长度的图捕获；加载时预捕获或 `--warmup` |
| 长 prompt 被拒 | `--max-seq` 与 `--prefill-cap` 一起调大（只能启动时设置）；客户端上下文上限与之一致 |
| 显存不足时精度下降 | 运行时按剩余显存选择 KV 存储（见 `/health` 的 `kv8_only`），独占 GPU 运行 |

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、发布
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) —— engine 模式 host 路由与能力契约
- [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) —— `entry.kind` 后端
- [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) —— 构建与发布流程
- [environment.zh-CN.md](environment.zh-CN.md) —— host 环境变量
