# LLM bundle serving standard (OpenAI + Anthropic)

<p align="right"><strong>English</strong> · <a href="bundle_llm_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** Generic manifest, layout, weights, runtime, and
> publishing rules remain authoritative in
> [bundle_publish_standard.md](bundle_publish_standard.md). Engine-mode host
> behavior (standard routes, auth, concurrency, request logging, SSE transport,
> error translation) is defined in
> [bundle_serve_protocols.md](bundle_serve_protocols.md). This page adds only the
> LLM-specific capability set, model glue, tool/reasoning behavior, agent
> configuration, and acceptance.
>
> **Architecture note.** The host owns the HTTP surface. An LLM bundle implements
> `ServeEngine` and declares capabilities; it does **not** copy an `llm_serve/`
> protocol layer, run its own `uvicorn`/FastAPI server, or expose child
> endpoints.

## 1. Scope and requirements

Applies to text LLMs served by `flashcli serve` or the flashserver gateway in
engine mode.

An LLM bundle **MUST**:

1. Use a Python `serve` entry in engine mode with a `ServeEngine`; the host
   provides `--host`/`--port` and mounts the HTTP routes.
2. Declare these capabilities (the host owns their routes):

   | Capability | Host route | Engine method |
   |---|---|---|
   | `openai.chat` | `POST /v1/chat/completions` | `chat` / `chat_stream` |
   | `openai.responses` | `POST /v1/responses` + job subroutes | `chat` / `chat_stream` |
   | `openai.completions` | `POST /v1/completions` | `chat` / `chat_stream` |
   | `anthropic.messages` | `POST /v1/messages` | `chat` / `chat_stream` |
   | `anthropic.count_tokens` | `POST /v1/messages/count_tokens` | `count_tokens` |

   `openai.responses` and `openai.completions` are required for the full LLM
   contract; `anthropic.count_tokens` is required with `anthropic.messages`.
3. Implement `chat`, `chat_stream`, and `count_tokens` (plus optional async
   variants). A declared capability without its engine method fails validation
   or startup.
4. Return reasoning and tool calls as structured fields; never leave `<think>`,
   `<tool_call>`, or parser tags in the answer text.
5. Keep the chat template, tokenization, tool/reasoning parsing, decoding, and
   end-token logic in the bundle.
6. Use `serve.concurrency: 1` for synchronous engines. A value greater than `1`
   requires async gated methods and independent per-request state; see
   [bundle_serve_protocols.md](bundle_serve_protocols.md) §3–§4.
7. Not declare `ip`/`host`/`port` in `serve_options`, start its own HTTP server,
   or write HTTP status codes itself.

The host owns HTTP parsing, SSE/WebSocket transport, auth, concurrency slots,
queueing, request logging, protocol error shapes, and `/v1/models`.

## 2. Manifest and options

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

Recommended LLM `serve_options` (model-specific options may be appended):

| Option | Type | Default | Purpose |
|---|---|---|---|
| `model_name` | string | model id | Value reported by `/v1/models` and in responses |
| `default_max_tokens` | integer | `8192` | `max_tokens` when the request omits it; still capped by context left |
| `enable_thinking` | boolean | `true` | Default reasoning channel when the request does not choose |
| `max_thinking_tokens` | integer | `8192` | Reasoning budget before the bundle closes the thinking channel; `0` disables |
| `tool_temperature` | float | `0.0` | Temperature for tool requests that set none; `0` = greedy |
| `image_input` | string | `placeholder` | Text-only model: `placeholder` replaces images with a note; `reject` refuses the request |
| `max_seq` | integer | `32768` | KV/context budget in tokens (prompt + generation) |
| `prefill_cap` | integer | `32768` | Largest accepted prompt |
| `warmup` | string | empty | Graph-capture spec, for example `prompt_tokens:new_tokens` |

`max_queue` and API-key auth are host-owned, not bundle options. When using the
flashserver gateway, configure its token; direct `flashcli serve` is a local
single-user surface and has no built-in auth.

## 3. `ServeEngine` and model glue

Required members:

```python
class ServeEngine:
    model_id: str
    def load(self, checkpoint: Path, preset: Preset, **options) -> None: ...
    def warmup(self, spec: str | None) -> None: ...
    def chat(self, request: ChatRequest) -> ChatResult: ...
    def chat_stream(self, request: ChatRequest) -> Iterator[ChatChunk]: ...
```

`count_tokens(request) -> int` is required when `anthropic.count_tokens` is
declared. Optional async variants (`chat_async`, `chat_stream_async`) take
precedence and are required when `concurrency > 1`.

The bundle owns:

- weights loading and device placement chosen from the preset/runtime;
- chat-template rendering with the checkpoint's own template;
- tokenization, generation, incremental decoding, stop/end-token detection;
- tool-call and reasoning parsing;
- image preprocessing or the `image_input` policy;
- `count_tokens` using the real template.

`ChatRequest` already carries normalized `system` / `user` / `assistant` /
`tool` messages, tools, and uninterpreted protocol fields in `extras`. The
bundle must apply `extras`, not silently ignore them:

- `tool_choice`, `response_format`, sampling penalties, `user`;
- Responses `reasoning`, `truncation`, `parallel_tool_calls`;
- Anthropic thinking parameters (`anthropic_thinking`, `enable_thinking`);
- `assistant_prefix` (forced tool calls and assistant prefill);
- `chat_template_kwargs`.

### Chat-template rules

1. Render with
   `tokenizer.apply_chat_template(messages, tools=[...], add_generation_prompt=True, enable_thinking=..., **request.extras.get("chat_template_kwargs", {}))`.
2. Append `request.extras["assistant_prefix"]` verbatim after the rendered text,
   then tokenize with `add_special_tokens=False`.
3. Report `Prompt.reasoning_open=True` when the rendered prompt already opened
   the thinking channel (for example `<think>`), and `False` when an
   `assistant_prefix` is present.
4. End tokens must include EOS **and** the template's end-of-turn token.
5. Decode with `skip_special_tokens=True`; non-special markers such as
   `<think>`/`<tool_call>` must survive so the parser can see them.

## 4. Tools and reasoning

Identify the model's tool-call format from its chat template. Common patterns:

| Template form | Parser family | Typical models |
|---|---|---|
| `<tool_call>NAME<arg_key>K</arg_key><arg_value>V</arg_value></tool_call>` | GLM-style | GLM-4.5/4.6 and derivatives |
| `<tool_call>{"name": ..., "arguments": {...}}</tool_call>` | Hermes-style | Qwen2.5/3, Hermes |
| `<tool_call><function=NAME><parameter=K>V</parameter></function></tool_call>` | Qwen-Coder style | Qwen3-Coder, Qwen3.5+ |

Rules:

- `reasoning_parser = "think"` when the template uses `<think>…</think>`.
- Parse tool calls into structured `tool_calls`; never return the tags as
  content. Lenient parsing is preferred: missing tags, values directly after the
  tool name, and unknown tool names should still produce a call instead of
  stalling the agent.
- A request with tools and no temperature uses `tool_temperature` (default
  `0.0`, greedy). Other requests use the checkpoint's recommended sampling.
- Return reasoning separately: OpenAI `reasoning_content`, Anthropic `thinking`
  blocks, Responses `reasoning` items. Close an over-budget reasoning channel
  with `</think>` and continue generating the answer.
- Honor `"reasoning_effort": "none"`, `"thinking": {"type": "disabled"}`, and
  `chat_template_kwargs.enable_thinking=false`.
- Verify tags are non-special tokens; if they do not survive
  `skip_special_tokens=True`, decode without skipping and strip EOS yourself.
- New formats belong in the bundle's parser and tests, including streaming
  splits at arbitrary token boundaries.

## 5. Streaming

`chat_stream` yields `ChatChunk`s; the host turns them into SSE. The bundle must:

- stop at an end token or when the request is cancelled (client disconnect);
- decode incremental chunks without dropping non-special markers;
- avoid pipelining the next chunk ahead of the client acknowledgement: the last
  chunk must not keep the GPU busy after the turn ends;
- prefer chunked decode when the frontend supports it; for whole-request CUDA
  graphs, replay the captured graph with a growing end position rather than
  changing kernels;
- warm up capture buckets at load time so the first request does not pay the
  capture cost;
- keep `n > 1` choices and prompt arrays sequential inside one request; the host
  gate provides cross-request concurrency.

## 6. Host behavior and limits

The host owns and the bundle **MUST NOT** reimplement:

- standard route parsing and response shaping;
- SSE/WebSocket framing and `[DONE]`/event names;
- auth, concurrency slots, queueing, `503`/`Retry-After`;
- protocol error shapes and request logging.

The bundle must reject invalid inputs before generation and surface failures as
exceptions; do not write HTTP status codes or JSON responses directly.

Limits:

- `max_seq` / `prefill_cap` allocate KV at load time and can only change at
  startup. Reject a prompt beyond the limit before generation and surface a
  descriptive error through the host error path.
- A text-only model must follow `image_input`: replace images with a note
  (`placeholder`) or refuse the request (`reject`). Never pass unsupported
  images to the template.
- When all host inference slots are busy, the host decides whether to wait or
  return 503; the bundle does not queue.

## 7. Endpoints and agent configuration

These paths are host-owned and enabled by the capabilities above:

| Method | Path | Spec |
|---|---|---|
| `POST` | `/v1/chat/completions` | OpenAI chat, streaming, tools, images, reasoning |
| `POST` | `/v1/responses` | OpenAI Responses, including background jobs |
| `POST` | `/v1/completions` | Legacy OpenAI completions |
| `POST` | `/v1/messages` | Anthropic messages, streaming, thinking, tools |
| `POST` | `/v1/messages/count_tokens` | Anthropic token count with the real template |
| `GET` | `/v1/models`, `/v1/models/{id}` | OpenAI shape, or Anthropic with `anthropic-version` |

Agent configuration:

| Client | Base URL | Model | Key |
|---|---|---|---|
| OpenAI SDK / Agents SDK / opencode / LangChain / Dify / Cline / Continue | `http://<host>:<port>/v1` | `<model-id>` | host token, if configured |
| Claude Code / Anthropic SDK | `http://<host>:<port>` (no `/v1`) | `<model-id>` | host token, if configured |

```bash
# Direct bundle serve
flashcli serve <org>/<name>:<version> --host 0.0.0.0 --port 8080

# Through the flashserver gateway
# OpenAI base:      http://<host>:<port>/v1
# Anthropic base:   http://<host>:<port>
```

Through flashserver, `model` is the FlashHub `namespace/model` or a legacy full
bundle ref; the gateway resolves it internally and never exposes a child
endpoint.

## 8. Acceptance

Before publishing:

1. `flashcli bundle validate <bundle-or-dist>`.
2. Run the protocol tests:
   `pytest tests/unit/serve/test_serve_protocols.py tests/unit/serve/test_serve_protocol_matrix.py`.
3. Run the published `dist/` tree through `flashcli serve` (not the development
   directory) and verify:
   - non-streaming and streaming chat;
   - tools, `tool_choice`, parallel tool calls, and tool results;
   - Anthropic messages, streaming events, and `count_tokens`;
   - reasoning/thinking, image input, `n > 1`, stop sequences, long prompts,
     `max_tokens` truncation, and client disconnect;
   - Responses input items, `previous_response_id`, and background mode;
   - `serve.concurrency > 1` with async methods, if declared.
4. Exercise at least one real agent client (opencode, Claude Code, or the OpenAI
   Agents SDK) and confirm no tool-tag leakage, no runaway reasoning, and no
   unexpected HTTP errors.
5. Verify `flashcli run` with the bundle's default and model-specific flags.

## 9. Troubleshooting

| Symptom | Cause / fix |
|---|---|
| `<tool_call>…` appears in the answer | Wrong `tool_parser`/template or tags were stripped by decode; inspect raw output and set the parser |
| Reasoning only, no answer | `max_thinking_tokens`/`max_tokens` too small, or the budget close-out is missing |
| A turn never ends | End-token set does not include the template's turn token, or the reasoning budget is disabled |
| First request is slow | Graph capture for a new bucket; capture at load time or use `warmup` |
| Long prompts are rejected | Raise `max_seq` and `prefill_cap` together at startup |
| Tool calls contain path typos | Low-bit sampling noise; keep `tool_temperature=0` for tool requests |
| Images break a text-only model | Set `image_input=placeholder` or `reject`; do not pass images to the template |

## History

The pre-1.0.13 text (the retired `llm_serve/` + `ModelAdapter` contract) is kept
in the [b02651a commit](https://github.com/aodianyun/flashcli/blob/b02651a8cac54db65932edc44e22fc407974439b/docs/llm_bundle_standard.md)
for historical reference only. This page is the current contract.

## Related docs

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — engine-mode host routes and capability contract
- [bundle_execution_abi.md](bundle_execution_abi.md) — `entry.kind` backends
- [bundle_builder_guide.md](bundle_builder_guide.md) — build and release workflow
- [environment.md](environment.md) — host environment variables
