# LLM bundle 服务标准（OpenAI + Anthropic）

<p align="right"><a href="bundle_llm_standard.md">English</a> · <strong>简体中文</strong></p>

> **分类补充规范。** 通用 manifest、目录、权重、运行时和发布规则以
> [bundle_publish_standard.md](bundle_publish_standard.md) 为准。engine 模式的 host
> 行为（标准路由、认证、并发、请求日志、SSE 传输、错误转换）见
> [bundle_serve_protocols.md](bundle_serve_protocols.md)。本文只补充 LLM 专属的
> capability 集合、模型 glue、tool/reasoning 行为、agent 配置和验收。
>
> **架构说明。** HTTP 面由 host 拥有。LLM bundle 实现 `ServeEngine` 并声明 capability；
> **不要**复制 `llm_serve/` 协议层、自己启动 `uvicorn`/FastAPI，或暴露 child endpoint。

## 1. 范围与要求

适用于以 engine 模式运行在 `flashcli serve` 或 flashserver 网关上的文本 LLM。

LLM bundle **必须**：

1. 使用 Python `serve` engine 模式和 `ServeEngine`；`--host`/`--port` 由 host 提供，
   路由由 host 挂载。
2. 声明以下 capability（路由由 host 拥有）：

   | Capability | Host 路由 | Engine 方法 |
   |---|---|---|
   | `openai.chat` | `POST /v1/chat/completions` | `chat` / `chat_stream` |
   | `openai.responses` | `POST /v1/responses` + job 子路由 | `chat` / `chat_stream` |
   | `openai.completions` | `POST /v1/completions` | `chat` / `chat_stream` |
   | `anthropic.messages` | `POST /v1/messages` | `chat` / `chat_stream` |
   | `anthropic.count_tokens` | `POST /v1/messages/count_tokens` | `count_tokens` |

   `openai.responses` 和 `openai.completions` 是完整 LLM 契约的必选项；
   `anthropic.messages` 必须同时声明 `anthropic.count_tokens`。
3. 实现 `chat`、`chat_stream` 和 `count_tokens`（以及可选异步变体）。声明了
   capability 却没有对应 engine 方法会在校验或启动时失败。
4. reasoning 和 tool call 必须作为结构化字段返回；答案文本中绝不能残留 `<think>`、
   `<tool_call>` 或解析标签。
5. chat template、tokenize、tool/reasoning 解析、decode 和 end token 逻辑由 bundle 负责。
6. 同步 engine 使用 `serve.concurrency: 1`；大于 `1` 时必须提供异步 gated 方法并支持
   独立请求状态，见 [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§4。
7. 不得在 `serve_options` 中声明 `ip`/`host`/`port`，不得自己启动 HTTP server，也不得
   自己写 HTTP 状态码。

HTTP 解析、SSE/WebSocket 传输、认证、并发槽、队列、请求日志、协议错误结构和
`/v1/models` 都由 host 负责。

## 2. Manifest 与选项

```json
"entry": {
  "serve": {
    "kind": "python",
    "module": "serve",
    "attr": "ServeEngine",
    "mode": "engine",
    "capabilities": [
      "openai.chat",
      "openai.responses",
      "openai.completions",
      "anthropic.messages",
      "anthropic.count_tokens"
    ],
    "concurrency": 1
  }
}
```

推荐的 LLM `serve_options`（可在后面追加模型专属选项）：

| 选项 | 类型 | 默认 | 作用 |
|---|---|---|---|
| `model_name` | string | model id | `/v1/models` 和响应中报告的模型名 |
| `default_max_tokens` | integer | `8192` | 请求未给 `max_tokens` 时的默认值；仍受剩余上下文限制 |
| `enable_thinking` | boolean | `true` | 请求未选择时的 reasoning 默认开关 |
| `max_thinking_tokens` | integer | `8192` | reasoning 预算；bundle 到达预算后关闭 thinking 通道；`0` 关闭 |
| `tool_temperature` | float | `0.0` | 带 tools 且未给 temperature 时的温度；`0` = 贪心 |
| `image_input` | string | `placeholder` | 纯文本模型：`placeholder` 用提示替代图片；`reject` 拒绝请求 |
| `max_seq` | integer | `32768` | KV/上下文预算（prompt + generation） |
| `prefill_cap` | integer | `32768` | 允许的最长 prompt |
| `warmup` | string | 空 | 图捕获规格，例如 `prompt_tokens:new_tokens` |

`max_queue` 和 API key 认证由 host 拥有，不是 bundle 选项。使用 flashserver 网关时
配置网关 token；直接 `flashcli serve` 是本地单用户面，没有内置认证。

## 3. `ServeEngine` 与模型 glue

必须成员：

```python
class ServeEngine:
    model_id: str
    def load(self, checkpoint: Path, preset: Preset, **options) -> None: ...
    def warmup(self, spec: str | None) -> None: ...
    def chat(self, request: ChatRequest) -> ChatResult: ...
    def chat_stream(self, request: ChatRequest) -> Iterator[ChatChunk]: ...
```

声明 `anthropic.count_tokens` 时必须实现 `count_tokens(request) -> int`。可选异步变体
（`chat_async`、`chat_stream_async`）优先，并在 `concurrency > 1` 时必需。

bundle 负责：

- 权重加载，以及按 preset/runtime 选择设备放置；
- 用 checkpoint 自带的 chat template 渲染；
- tokenize、generation、增量 decode、stop/end-token 判断；
- tool-call 和 reasoning 解析；
- 图片预处理或 `image_input` 策略；
- 使用真实 template 的 `count_tokens`。

`ChatRequest` 已经带有归一化的 `system` / `user` / `assistant` / `tool` 消息、tools 和
未解释的协议字段 `extras`。bundle 必须应用 `extras`，不能静默忽略：

- `tool_choice`、`response_format`、采样惩罚、`user`；
- Responses 的 `reasoning`、`truncation`、`parallel_tool_calls`；
- Anthropic thinking 参数（`anthropic_thinking`、`enable_thinking`）；
- `assistant_prefix`（强制 tool call 和 assistant prefill）；
- `chat_template_kwargs`。

### Chat template 规则

1. 使用
   `tokenizer.apply_chat_template(messages, tools=[...], add_generation_prompt=True, enable_thinking=..., **request.extras.get("chat_template_kwargs", {}))`
   渲染。
2. 在渲染文本后原样追加 `request.extras["assistant_prefix"]`，再用
   `add_special_tokens=False` tokenize。
3. 当渲染结果已经打开 thinking 通道（例如 `<think>`）时
   `Prompt.reasoning_open=True`；存在 `assistant_prefix` 时为 `False`。
4. End token 必须同时包含 EOS **和** template 的 end-of-turn token。
5. 使用 `skip_special_tokens=True` decode；`<think>`/`<tool_call>` 等非特殊标记必须
   保留，供解析器识别。

## 4. Tools 与 reasoning

从模型的 chat template 判断 tool-call 格式。常见模式：

| Template 形式 | 解析器族 | 典型模型 |
|---|---|---|
| `<tool_call>NAME<arg_key>K</arg_key><arg_value>V</arg_value></tool_call>` | GLM 风格 | GLM-4.5/4.6 及衍生模型 |
| `<tool_call>{"name": ..., "arguments": {...}}</tool_call>` | Hermes 风格 | Qwen2.5/3、Hermes |
| `<tool_call><function=NAME><parameter=K>V</parameter></function></tool_call>` | Qwen-Coder 风格 | Qwen3-Coder、Qwen3.5+ |

规则：

- template 使用 `<think>…</think>` 时 `reasoning_parser = "think"`。
- 把 tool call 解析成结构化 `tool_calls`；绝不能把标签当作 content 返回。解析应尽量
  宽松：缺少标签、工具名后直接跟值、未知工具名仍应产生 call，避免 agent 卡住。
- 带 tools 且未给 temperature 的请求使用 `tool_temperature`（默认 `0.0`，贪心）；
  其他请求使用 checkpoint 推荐的采样。
- reasoning 单独返回：OpenAI `reasoning_content`、Anthropic `thinking` block、
  Responses `reasoning` item。超过预算时用 `</think>` 关闭 thinking 通道并继续生成答案。
- 支持 `"reasoning_effort": "none"`、`"thinking": {"type": "disabled"}` 和
  `chat_template_kwargs.enable_thinking=false`。
- 确认标签是非特殊 token；如果无法通过 `skip_special_tokens=True` 保留，则 decode 时
  不跳过特殊 token，并自行去掉 EOS。
- 新格式放进 bundle 的解析器和测试，覆盖任意 token 切分点的 streaming。

## 5. Streaming

`chat_stream` 产出 `ChatChunk`；host 转成 SSE。bundle 必须：

- 遇到 end token 或请求取消（客户端断开）时停止；
- 增量 decode 时保留非特殊标记；
- 不要把下一块提前流水线化：回合结束后最后一块不能继续占用 GPU；
- 前端支持时优先分块 decode；whole-request CUDA Graph 场景用递增的 end 位置重放同一
  graph，不要改 kernel；
- 在 load 时预热 capture bucket，避免首个请求承担 capture 成本；
- `n > 1` 和 prompt 数组在单个请求内串行；跨请求并发由 host gate 提供。

## 6. Host 行为与限制

host 拥有、bundle **不得**重新实现：

- 标准路由解析和响应结构；
- SSE/WebSocket framing、`[DONE]`/event 名称；
- 认证、并发槽、队列、`503`/`Retry-After`；
- 协议错误结构和请求日志。

bundle 必须在生成前拒绝非法输入，并用异常上报失败；不要直接写 HTTP 状态码或 JSON
响应。

限制：

- `max_seq` / `prefill_cap` 在 load 时分配 KV，只能在启动时修改。超过限制的 prompt
  在生成前拒绝，并通过 host 错误路径返回可读的错误。
- 纯文本模型必须遵守 `image_input`：用提示替代图片（`placeholder`）或拒绝请求
  （`reject`）。不要在不支持图片时把图片传给 template。
- 所有 host 推理槽都忙时，由 host 决定等待还是返回 503；bundle 不排队。

## 7. 端点与 agent 配置

以下路径由 host 拥有，并按上面的 capability 启用：

| Method | Path | 规范 |
|---|---|---|
| `POST` | `/v1/chat/completions` | OpenAI chat、streaming、tools、images、reasoning |
| `POST` | `/v1/responses` | OpenAI Responses，含 background job |
| `POST` | `/v1/completions` | 旧版 OpenAI completions |
| `POST` | `/v1/messages` | Anthropic messages、streaming、thinking、tools |
| `POST` | `/v1/messages/count_tokens` | 用真实 template 的 Anthropic token 计数 |
| `GET` | `/v1/models`、`/v1/models/{id}` | OpenAI 结构，带 `anthropic-version` 时返回 Anthropic 结构 |

Agent 配置：

| 客户端 | Base URL | Model | Key |
|---|---|---|---|
| OpenAI SDK / Agents SDK / opencode / LangChain / Dify / Cline / Continue | `http://<host>:<port>/v1` | `<model-id>` | 配置了 host token 时使用 |
| Claude Code / Anthropic SDK | `http://<host>:<port>`（没有 `/v1`） | `<model-id>` | 配置了 host token 时使用 |

```bash
# 直接运行 bundle
flashcli serve <org>/<name>:<version> --host 0.0.0.0 --port 8080

# 通过 flashserver 网关
# OpenAI base:      http://<host>:<port>/v1
# Anthropic base:   http://<host>:<port>
```

通过 flashserver 时，`model` 是 FlashHub `namespace/model` 或旧完整 bundle ref；网关
内部解析，绝不暴露 child endpoint。

## 8. 验收

发布前：

1. `flashcli bundle validate <bundle-or-dist>`。
2. 运行协议测试：
   `pytest tests/unit/serve/test_serve_protocols.py tests/unit/serve/test_serve_protocol_matrix.py`。
3. 用 `flashcli serve` 跑 `dist/` 发布树（不是开发目录），验证：
   - 非流式和流式 chat；
   - tools、`tool_choice`、parallel tool calls、tool results；
   - Anthropic messages、streaming events、`count_tokens`；
   - reasoning/thinking、图片输入、`n > 1`、stop sequences、长 prompt、
     `max_tokens` 截断、客户端断开；
   - Responses input items、`previous_response_id`、background 模式；
   - 如声明 `serve.concurrency > 1`，验证异步方法。
4. 至少用一个真实 agent 客户端（opencode、Claude Code 或 OpenAI Agents SDK），确认
   没有 tool 标签泄漏、reasoning 失控或意外 HTTP 错误。
5. 验证 `flashcli run` 的默认参数和模型专属参数。

## 9. 排障

| 现象 | 原因 / 修复 |
|---|---|
| 答案中出现 `<tool_call>…` | `tool_parser`/template 不匹配，或 decode 把标签过滤了；检查原始输出并修正解析器 |
| 只有 reasoning，没有答案 | `max_thinking_tokens`/`max_tokens` 太小，或缺少预算关闭逻辑 |
| 回合不结束 | end token 没有包含 template 的 turn token，或 reasoning 预算被关闭 |
| 首个请求很慢 | 新 bucket 的 graph capture；在 load 时捕获或使用 `warmup` |
| 长 prompt 被拒绝 | 启动时同时提高 `max_seq` 和 `prefill_cap` |
| tool call 中路径有拼写错误 | 低位量化采样噪声；tool 请求保持 `tool_temperature=0` |
| 纯文本模型遇到图片报错 | 设置 `image_input=placeholder` 或 `reject`；不要把图片传给 template |

## 历史

1.0.13 之前的旧文本（已退役的 `llm_serve/` + `ModelAdapter` 契约）保留在
[b02651a 提交](https://github.com/aodianyun/flashcli/blob/b02651a8cac54db65932edc44e22fc407974439b/docs/llm_bundle_standard.zh-CN.md)
中，仅供历史参考。当前契约以本页为准。

## 相关文档

- [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) —— manifest、目录、发布
- [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) —— engine 模式 host 路由与 capability 契约
- [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) —— `entry.kind` 后端
- [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) —— 构建与发布流程
- [environment.zh-CN.md](environment.zh-CN.md) —— host 环境变量
