# LLM bundle serving standard (OpenAI + Anthropic compatible)

<p align="right"><strong>English</strong> · <a href="llm_bundle_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** Generic manifest, layout, weights, runtime, and publishing
> rules live in [bundle_publish_standard.md](bundle_publish_standard.md). Host behavior
> in engine mode (standard routes, auth, concurrency, request logging, SSE transport,
> error translation) is defined in [bundle_serve_protocols.md](bundle_serve_protocols.md).
> This document adds only the LLM-specific serving contract, packaging rules, and
> acceptance criteria.

Applies to large language models (LLMs) adapted to FlashRT, published to FlashHub as a
flashcli bundle (`format_version: 4`) and served by `flashcli serve` with **OpenAI
compatible** and **Anthropic compatible** APIs.

Reference implementations (published and validated under this standard):

| Model | FlashHub ref | Notes |
| --- | --- | --- |
| Spark-X2.6-4B | `xym/spark_x26_4b:1.0.7` | Reference implementation; RTX 3060 / 4060 Ti / 5060 Ti + Iluvatar MR-V100 |
| Spark-X2.6-1.7B | `xym/spark_x26_1p7b:1.0.1` | Second model ported under this standard (glue diff < 100 lines) |

---

## 1. Goals and general requirements

An LLM bundle served by `flashcli serve` **MUST**:

1. Provide both **OpenAI compatible** (`/v1/chat/completions`, `/v1/responses`,
   `/v1/completions`, `/v1/models`) and **Anthropic compatible** (`/v1/messages`,
   `/v1/messages/count_tokens`) endpoints.
2. Support streaming (SSE), tool calls (including parallel calls and `tool_choice`), a
   reasoning channel (thinking), image input, optional API-key auth, and single-GPU FIFO
   queueing. It must be directly configurable for Claude Code, opencode, the OpenAI
   Agents SDK, and similar agents.
3. Use a **Python `serve` entry in `engine` mode**; the listen address and port are
   provided by the host's `--host` / `--port`.
4. Separate protocol from model: every LLM bundle reuses the same protocol
   implementation, and model differences live only in the “glue.”
5. Pass the acceptance tests in §10 before publishing.

End users therefore address every LLM bundle the same way:

```bash
flashcli serve <org>/<name>:<version> --host 0.0.0.0 --port 8080 --api-key <key>
# OpenAI compatible:    base_url = http://<host>:8080/v1
# Anthropic compatible: base_url = http://<host>:8080
```

`--api-key` is a bundle option declared in `serve_options` (see §4.4), not a host
option; an empty value disables auth.

## 2. Integration and ownership

```text
flashcli serve <ref> --host H --port P [--api-key K ...]
                  │  engine mode: the host builds the FastAPI app and listens
                  ▼
┌──────── protocol layer (shared by all LLM bundles, copied verbatim) ────┐
│ OpenAI routes: chat/completions, responses, completions, models         │
│ Anthropic routes: messages, messages/count_tokens                       │
│ auth, SSE, single-GPU FIFO queue, stop strings, reasoning budget,       │
│ tool-call parsing                                                       │
└───────────────────────────────┬─────────────────────────────────────────┘
                                │ ModelAdapter glue contract (§5)
┌───────────────────────────────▼──── implemented per model ──────────────┐
│ _<model>_engine.py  load / render(chat template) / generate / decode     │
│                     / encode / is_end_token; declare tool_parser, etc.   │
│ serve.py            class ServeEngine(LLMServeEngine): adapter_factory   │
│ run.py              flashcli run entry (reuses the same glue)            │
└──────────────────────────────────────────────────────────────────────────┘
```

| Layer | Owns |
|-------|------|
| flashcli host | Process/venv/weights preparation, `--host`/`--port` listening, base `/health` and `/v1/models` routes, capability gating, request logging |
| Bundle `register_routes(app)` | Mounts protocol-layer routes; registered before host routes and keeps priority |
| Protocol layer (reference: `llm_serve/`) | HTTP parsing, SSE, auth, queueing, stop/reasoning/tool parsing; model-agnostic |
| Model glue `ModelAdapter` | Weights, chat template, chunked token generation, decoding, end tokens, parser selection |

Rules:

- **MUST** use engine mode. **MUST NOT** run its own `uvicorn`/`FastAPI` server in script
  mode, and **MUST NOT** declare `ip`/`host`/`port` in `serve_options`.
- The reference implementation reuses the shared protocol layer: copy `llm_serve/`
  verbatim from the reference bundle and mount it with `register_routes(app)`; the
  `llm_serve` routes take priority over the host's same-named default routes.
- A bundle may instead declare `serve.capabilities` and implement `ServeEngine` methods
  as defined in [bundle_serve_protocols.md](bundle_serve_protocols.md), but its external
  behavior MUST match this document.
- The protocol layer depends only on `fastapi` / `uvicorn` / `pydantic`, never torch.
  When the protocol layer must change, change the reference implementation and sync it
  to every LLM bundle.

## 3. Publish layout

```text
<bundle>/                         # publish root (dist/)
├── flashcli-bundle.json          # manifest (§4)
├── serve.py                      # flashcli serve entry (ServeEngine, engine mode)
├── run.py                        # flashcli run entry (RunEngine, engine mode)
├── _<model>_engine.py            # model glue (§5)
├── llm_serve/                    # shared protocol layer, copied verbatim
│   ├── __init__.py  adapter.py  anthropic_api.py  datatypes.py  debug.py
│   └── engine.py  media.py  openai_api.py  parsers.py  server.py
├── flash_rt/                     # FlashRT Python modules reachable from entry (no .so)
├── runtime/<env>/*.so            # native libraries per environment
└── README.md  LICENSE  NOTICE
```

- The publish tree MUST be minimal: this standard, test scripts, `.gitignore`, caches,
  and `__pycache__` never enter `dist/`.
- Do not name modules `types.py` or similar stdlib names (they shadow the standard
  library and break imports).
- One bundle per model; different models never share a bundle ref.
- Copy the protocol layer verbatim from the reference bundle (never modify it):

  ```bash
  flashcli bundle sync xym/spark_x26_4b:1.0.7      # bundle files only, no weights
  cp -r ~/.flashcli/bundles/spark_x26_4b/1.0.7/llm_serve <your-bundle>/
  ```

## 4. Manifest (`flashcli-bundle.json`) rules

### 4.1 entry: serve MUST be engine mode

```json
"entry": {
  "run":   {"kind": "python", "module": "run",   "attr": "RunEngine",   "mode": "engine"},
  "serve": {"kind": "python", "module": "serve", "attr": "ServeEngine", "mode": "engine"}
}
```

- `--host` (default `0.0.0.0`) / `--port` (default `8000`) are provided by the host;
  declaring `ip` / `host` / `port` in `serve_options` is forbidden.
- The host calls `ServeEngine.register_routes(app)` before mounting its own routes, so
  protocol-layer routes keep priority.
- Script mode with its own server is forbidden: flags, help, logs, and venv behavior
  would diverge from other bundles.

### 4.2 Dependencies

```json
"python_dependencies": {
  "torch": {"package": "torch==2.14.1", "index": "cu130"},
  "pip": ["numpy==2.5.4", "transformers==5.20.2", "safetensors==0.8.0",
          "fastapi==0.162.0", "uvicorn==0.54.0", "pydantic==2.14.1"]
}
```

The protocol layer needs only `fastapi` / `uvicorn` / `pydantic`; `transformers` provides
the tokenizer and chat template. Pin exact versions (no floating `>=`).

### 4.3 Capability declaration

- The protocol layer registers its OpenAI/Anthropic routes through `register_routes`;
  those routes are not gated by `serve.capabilities`.
- `capabilities` may stay absent (legacy default `["openai.chat"]`, which requires
  `chat`/`chat_stream`; `llm_serve` provides them) or declare only protocols whose
  engine methods actually exist.
- Do not declare capabilities whose methods the glue does not implement just to “enable”
  routes (for example `anthropic.count_tokens` requires `count_tokens`). The host
  enforces declared methods and serve startup fails when one is missing.
- `/health`, `/v1/models`, and `/v1/models/{id}` always exist; same-named routes
  registered by the protocol layer keep priority.

### 4.4 Unified `serve_options`

Every LLM bundle **MUST** provide the same options with the same names and semantics:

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

- Model-specific options (such as `spec_rows`, `kv_dtype`, `weight_route`,
  `stream_chunk`, `first_token_from_decode`) are appended after these and read by the
  glue's `load(**options)`.
- `max_seq` / `prefill_cap` allocate KV at load time and can only be set at startup. The
  reference defaults are 32k (an agent's system prompt plus tool definitions is roughly
  11k tokens). Increase both together for longer contexts (for example 131072).
- `run_options` follow the publish standard (`prompt`, `max_tokens`, `temperature`,
  `top_p`, `seed`, `enable_thinking`, plus model load options).

## 5. Model glue contract

The protocol layer drives the model through `ModelAdapter`; the glue implements only
model differences. Required members:

| Member | Description |
|--------|-------------|
| `model_id` | Id reported by `/v1/models` and in responses; set from `options["model_name"]` in `load` |
| `context_length` / `max_prompt_tokens` | Total context and longest prompt, set from the KV allocation |
| `tool_parser` | `"glm45"` / `"hermes"` / `"qwen3_coder"` / `None` (§6) |
| `reasoning_parser` | `"think"` (template has `<think>…</think>`) or `None` |
| `supports_tools` / `supports_vision` | Capability flags; when `supports_vision=False`, images follow `image_input` and never reach `render` |
| `load(checkpoint, **options)` | Load once and keep weights resident |
| `render(request) -> Prompt` | Render with the checkpoint's chat template and tokenize |
| `generate(prompt, params, cancel)` | Yield new token ids in chunks; stop on an end token or when `cancel` is set |
| `decode(ids)` | `skip_special_tokens=True`; non-special tags such as `<think>` and `<tool_call>` MUST be preserved |
| `encode(text)` | Tokenize without special tokens; **required** — the reasoning budget depends on it |
| `is_end_token(id)` | EOS plus the template's end-of-turn token (for example `<\|im_end\|>`) |
| `warmup(spec)` / `info()` | Optional: capture graphs ahead of time / extra `/health` fields |

`render` requirements:

1. `request.messages` is already normalized to four roles — `system / user / assistant /
   tool` — with OpenAI `developer`, Anthropic system turns / `tool_result` / `tool_use` /
   `thinking`, and Responses `function_call` / `function_call_output` / `reasoning`
   already mapped. Convert them to the dicts the template expects: assistant
   `reasoning_content` and `tool_calls` (`arguments` as a dict or JSON string, whichever
   the template requires), and tool-message `content`.
2. `tokenizer.apply_chat_template(chat, tools=[t.as_openai() ...],
   add_generation_prompt=True, enable_thinking=..., **request.extras.get("chat_template_kwargs", {}))`.
3. **MUST** append `request.extras["assistant_prefix"]` verbatim after the rendered text
   (forced tool calls and assistant prefill), then tokenize with
   `add_special_tokens=False`.
4. `Prompt.reasoning_open`: `True` when the generation prompt already opened `<think>`;
   `False` when `assistant_prefix` is present.

`serve.py` only needs to subclass the protocol layer's base class:

```python
from llm_serve.server import LLMServeEngine

from _model_engine import ModelAdapter_


class ServeEngine(LLMServeEngine):
    adapter_factory = ModelAdapter_
```

`run.py` reuses the same glue and implements `RunEngine.load` / `predict` (one prompt in,
one answer out), extending it with model-specific benchmark options as needed.

## 6. Tool-call and reasoning formats

Open the checkpoint's `chat_template.jinja` (or the `chat_template` in
`tokenizer_config.json`) and inspect how assistant `tool_calls` are rendered:

| Tool-call form in the template | `tool_parser` | Typical models |
| --- | --- | --- |
| `<tool_call>NAME<arg_key>K</arg_key><arg_value>V</arg_value></tool_call>` | `glm45` | Spark-X2.x, GLM-4.5/4.6 |
| `<tool_call>{"name": ..., "arguments": {...}}</tool_call>` | `hermes` | Qwen2.5, Qwen3, Hermes |
| `<tool_call><function=NAME><parameter=K>V</parameter></function></tool_call>` | `qwen3_coder` | Qwen3-Coder, Qwen3.5+/3.6 |

- A template with `<think>…</think>` → `reasoning_parser = "think"`.
- Verify with the tokenizer that these tags are **non-special** tokens (they survive
  `skip_special_tokens=True`); otherwise `decode` must use `skip_special_tokens=False`
  and strip EOS itself.
- End tokens must include the template's end-of-turn token in addition to EOS.
- New formats: add an entry to `TOOL_FORMATS` in `llm_serve/parsers.py` (start/end tags,
  parser function, forced-call prefix) and cover streaming parsing at arbitrary split
  points in the offline tests. Feed the change back into the reference implementation
  and sync it to every LLM bundle.

## 7. Streaming

Each id chunk yielded by `generate` is decoded and pushed to the client by the protocol
layer; stop as soon as an end token appears or `cancel` (client disconnect) is set.
Implementation options, in priority order:

1. **The frontend supports incremental/chunked decode**: yield every 8–16 tokens.
2. **Whole-request CUDA Graph (common in FlashRT)**: keep the decode loop's end position
   in device memory, raise it by N per chunk, and replay the same graph to read that
   chunk. **Do not change kernels and reuse the original graph**; the output matches
   whole-request generation token for token, and generation stops at an end token.
   **Do not pipeline** (queue the next chunk ahead): the last chunk keeps occupying the
   GPU after the turn ends and delays the next request.
3. **Generate only in one piece**: yield all ids once — usable but not recommended.

Recommended in addition:

- Capture request graphs for all key buckets at load time so the first request does not
  pay capture cost.
- Optional: draw the first answer token from the decode path (prefill all but the last
  prompt token, then feed that token back into the decode loop) to reduce the effect of
  quantized multi-row prefill on the first token; TTFT grows by roughly one decode step.

## 8. Server behavior rules (MUST be identical)

The shared protocol layer implements the following; new models inherit them and
**MUST NOT** change them in the glue or bundle.

| Rule | Reason / basis |
| --- | --- |
| Engine mode; `--host`/`--port` provided by the host | Publish standard; consistent with other bundles |
| Serve both OpenAI (chat / responses / completions) and Anthropic (messages / count_tokens) | Claude Code speaks Anthropic; opencode and the Agents SDK speak OpenAI |
| The request `model` may be any value | Agents often hard-code a model name |
| Batch=1 FIFO queue; 503 only beyond `max_queue` | Agents often send concurrent requests |
| Reasoning is returned separately: `reasoning_content` / `thinking` block / `reasoning` item | Standard client fields; `<think>` tags MUST NOT leak into the answer |
| Reasoning budget: default 8192; `reasoning_effort=low` is 2048; never more than `max_tokens − max(256, max_tokens/4)` | Open-ended agent turns can circle in reasoning and occupy a single GPU; over-budget turns are closed by the server with `</think>` and generation continues |
| Greedy decoding for requests that carry tools and set no temperature (`tool_temperature=0`) | Low-bit models occasionally misread file paths from context when sampling |
| Other requests use the checkpoint's recommended sampling | Pure greedy decoding circles in reasoning more easily |
| Lenient tool-call parsing (missing `<arg_key>`, a value directly after the tool name, unknown tool names still returned as calls) | Common in small models; returning tags as text stalls the agent |
| A text-only model replaces images with a note by default (`image_input=reject` returns 400) | Screenshot-style tool results must not break the agent |
| Errors follow each protocol's shape; an over-long prompt is 400 `context_length_exceeded` | Clients use it to warn or compact context |
| Client disconnect cancels generation (GPU released within one chunk) | Abandoned requests must not hold the card |
| Default logging is one line per request; request archives are enabled by `LLM_SERVE_DEBUG_DIR` / `LLM_SERVE_DEBUG_ALL` | Archives contain conversation content and are off by default |

## 9. Endpoint list and agent configuration

| Method | Path | Spec | Notes |
| --- | --- | --- | --- |
| `POST` | `/v1/chat/completions` | OpenAI | Streaming (`stream_options.include_usage`), `tools`/`tool_choice`/`parallel_tool_calls` (and legacy `functions`), image parts, `response_format`, `reasoning_effort`, `stop`, `seed`, `n` |
| `POST` | `/v1/responses` | OpenAI | `input` (text / message / `function_call` / `function_call_output` / reasoning), `instructions`, function tools, `previous_response_id`, streaming events |
| `POST` | `/v1/completions` | OpenAI | Legacy text completion |
| `POST` | `/v1/messages` | Anthropic | `system` (including system turns inside messages), text/image/`tool_use`/`tool_result`/`thinking` blocks, `tools`/`tool_choice`, `thinking` (enabled/adaptive/disabled, `display: omitted`), `stop_sequences`, streaming events |
| `POST` | `/v1/messages/count_tokens` | Anthropic | Counts with the real chat template |
| `GET` | `/v1/models`, `/v1/models/{id}` | both | Returns the Anthropic shape when the `anthropic-version` header is present |
| `GET` | `/health` | — | Busy state, queue depth, GPU, load parameters |

Reasoning-channel switches: OpenAI `"reasoning_effort": "none"` or
`"chat_template_kwargs": {"enable_thinking": false}`; Anthropic
`"thinking": {"type": "disabled"}`; Responses `"reasoning": {"effort": ...}`.

Agent configuration:

| Client type | Base URL | Key | Model name |
| --- | --- | --- | --- |
| OpenAI compatible (OpenAI SDK / Agents SDK, opencode, LangChain, Dify, Cline, Continue, …) | `http://<host>:<port>/v1` | the `--api-key` value | `<model-id>` |
| Anthropic compatible (Claude Code, Anthropic SDK) | `http://<host>:<port>` (no `/v1`) | the `--api-key` value | `<model-id>` |

```bash
ANTHROPIC_BASE_URL=http://<host>:8080 ANTHROPIC_API_KEY=<key> claude --model <model-id>
```

## 10. Acceptance

All of the following MUST pass before publishing (scripts live in the reference
implementation repository under `scripts/serve/`):

| Step | Content | Pass criterion |
| --- | --- | --- |
| 1. Protocol-layer offline tests | A fake model drives the official SDKs; reasoning/tool/stop parsing at arbitrary split points | all PASS (required after any protocol-layer change) |
| 2. Streaming consistency | Chunked streaming vs. whole-request generation, token by token (greedy, several chunk sizes) | all identical |
| 3. Official SDK runs | OpenAI / Anthropic: non-streaming, streaming, tools and tool results, forced tools, JSON, stop, length, images, Responses (including `previous_response_id`), count_tokens, long prompts, concurrency | all PASS |
| 4. OpenAI Agents SDK | Responses and Chat Completions models, including parallel tools and streaming | 4/4 |
| 5. Robustness | Disconnect releases the GPU, sampling switch is reproducible, long context, over-long errors, `max_tokens` truncation | all PASS |
| 6. Agent scenarios | opencode daily scenarios / Claude Code multi-step tool tasks | no HTTP errors (outside correct 400s), no tool-tag leakage, no runaway generation |
| 7. `flashcli run` | Default flags and model-specific benchmark flags | works |

Notes:

- Tests MUST run the `dist/` publish tree through `flashcli serve`, not the development
  directory.
- Debug with `LLM_SERVE_DEBUG_DIR=<dir> LLM_SERVE_DEBUG_ALL=1 flashcli serve ...`;
  `gen-*.json` contains the actual prompt, raw output tokens, and parse events, which
  separates “model output” problems from “protocol/parsing” problems.
- Precision check: compare the first answer token on a simple question with the HF bf16
  original model (the transformers version must match the checkpoint's own code; first
  confirm both sides use identical token ids).
- Running opencode requires `--dir`, the `PWD` environment variable, and
  `OPENCODE_CONFIG`, with stdin closed; otherwise it may never call the service under
  test. Confirm requests in the server log.

## 11. Publishing

1. `pack` copies only publish files into `dist/` (including the protocol layer, excluding
   this standard and test scripts) and drops `__pycache__`.
2. Run `flashcli bundle validate dist`; then complete §10 with
   `flashcli serve dist --checkpoint ...`.
3. Upload to FlashHub and verify files and md5 following
   [bundle_builder_guide.md](bundle_builder_guide.md). Every version is an independent
   file set: a new version must still include the same `.so` files when native libraries
   are unchanged.
4. Verify once from the FlashHub ref: `flashcli serve <org>/<name>:<ver>`.

## 12. Troubleshooting

| Symptom | Cause / fix |
| --- | --- |
| `flashcli serve --ip ...` reports an unknown flag | Engine mode uses `--host`; `ip`/`port` cannot be declared in `serve_options` |
| Clients get 422, routes do not take effect | FastAPI types such as `Request` must be imported at module level (with `from __future__ import annotations`, local imports are treated as query parameters) |
| `<tool_call>…` appears in the answer text | Wrong model output format or wrong `tool_parser`; inspect the raw output in `gen-*.json` |
| A turn never ends and all requests slow down | The reasoning budget is disabled or the glue does not implement `encode` |
| Reasoning only, no answer | `max_tokens` is too small or the budget rule was changed; the protocol layer caps the budget to leave room for the answer |
| An agent occasionally sees a “missing file” with a typo in the path | Copy noise from low-bit quantization; ensure tool requests decode greedily (`tool_temperature=0`) |
| The first request is tens of ms slower | Graph capture for a new bucket / prompt length; capture at load time or use `--warmup` |
| Long prompts are rejected | Raise `--max-seq` and `--prefill-cap` together (startup only); match the client's context limit |
| Precision drops when VRAM is tight | KV storage is chosen from free VRAM at runtime (see `kv8_only` in `/health`); run with exclusive GPU access |

## Related docs

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — engine-mode host routes and capability contract
- [bundle_execution_abi.md](bundle_execution_abi.md) — `entry.kind` backends
- [bundle_builder_guide.md](bundle_builder_guide.md) — build and release workflow
- [environment.md](environment.md) — host environment variables
