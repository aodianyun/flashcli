# LLM bundle serving standard (OpenAI + Anthropic compatible)

<p align="right"><strong>English</strong> · <a href="bundle_llm_standard.zh-CN.md">简体中文</a></p>

> **Category supplement.** Generic manifest, layout, weights, runtime, and publishing
> rules live in [bundle_publish_standard.md](bundle_publish_standard.md). Host behavior
> in engine mode (standard routes, auth, concurrency, request logging, SSE transport,
> error translation) is defined in [bundle_serve_protocols.md](bundle_serve_protocols.md).
> This document adds only the LLM-specific serving contract, packaging rules, and
> acceptance criteria.
>
> **Audience:** bundle authors and agents packaging an LLM bundle; use §10 as the
> release gate.

Applies to large language models (LLMs) adapted to FlashRT, published to FlashHub as a
flashcli bundle (`format_version: 4`) and served by `flashcli serve` with **OpenAI
compatible** and **Anthropic compatible** APIs.

Reference implementations (published and validated under this standard):

| Model | FlashHub ref | Notes |
| --- | --- | --- |
| Spark-X2.6-4B | `xym/spark_x26_4b:1.0.7` | Reference implementation; RTX 3060 / 4060 Ti / 5060 Ti + Iluvatar MR-V100 |
| Spark-X2.6-1.7B | `xym/spark_x26_1p7b:1.0.1` | Second model ported under this standard |

These are model-behavior references. Their old `llm_serve/` protocol layer is retired;
use their model glue and serving behavior as examples, not their protocol code.

---

## 1. Goals and general requirements

An LLM bundle served by `flashcli serve` or the flashserver gateway **MUST**:

1. Provide both **OpenAI compatible** (`/v1/chat/completions`, `/v1/responses`,
   `/v1/completions`, `/v1/models`) and **Anthropic compatible** (`/v1/messages`,
   `/v1/messages/count_tokens`) endpoints by declaring the capabilities in §4.3; the
   host owns the routes.
2. Support streaming (SSE), tool calls (including parallel calls and `tool_choice`), a
   reasoning channel (thinking), and image input. It must be directly configurable for
   Claude Code, opencode, the OpenAI Agents SDK, and similar agents. Auth and queueing
   are host-owned: use the flashserver token and `serve.concurrency`/busy timeout.
3. Use a **Python `serve` entry in `engine` mode** with a `ServeEngine`; the listen
   address and port are provided by the host's `--host` / `--port`.
4. Separate protocol from model: the host owns the OpenAI/Anthropic HTTP surface, and
   model differences live only in `ServeEngine` and its internal glue.
5. Pass the acceptance tests in §10 before publishing.

End users therefore address every LLM bundle the same way:

```bash
flashcli serve <org>/<name>:<version> --host 0.0.0.0 --port 8080
# OpenAI compatible:    base_url = http://<host>:8080/v1
# Anthropic compatible: base_url = http://<host>:8080
```

Direct `flashcli serve` is a local single-user surface with no built-in auth; use the
flashserver gateway token when auth is required.

## 2. Integration and ownership

```text
flashcli serve <ref> --host H --port P
                  │  engine mode: the host builds the FastAPI app and mounts routes
                  ▼
┌──────── host-owned HTTP surface (shared by all LLM bundles) ────────────┐
│ OpenAI routes: chat/completions, responses, completions, models         │
│ Anthropic routes: messages, messages/count_tokens                       │
│ auth, SSE, concurrency/queue, error shapes, request logging             │
└───────────────────────────────┬─────────────────────────────────────────┘
                                │ ServeEngine methods (§5)
┌───────────────────────────────▼──── implemented per model ──────────────┐
│ serve.py            class ServeEngine: load / chat / chat_stream /       │
│                     count_tokens; optional async variants                │
│ _<model>_engine.py  internal glue: load / render(chat template) /        │
│                     generate / decode / encode / is_end_token; parsers  │
│ run.py              flashcli run entry (reuses the same glue)            │
└──────────────────────────────────────────────────────────────────────────┘
```

| Layer | Owns |
|-------|------|
| flashcli host | Process/venv/weights preparation, `--host`/`--port` listening, standard OpenAI/Anthropic routes, capability gating, auth, SSE, concurrency/queue, error shapes, request logging |
| Bundle `ServeEngine` | Weights, chat template, chunked token generation, decoding, end tokens, tool/reasoning parsing, `count_tokens` |
| Internal model glue | Model-specific load/render/generate/decode/encode helper called by `ServeEngine`; not a host contract |
| Bundle `register_routes(app)` | Optional custom routes only; standard routes stay host-owned |

Rules:

- **MUST** use engine mode. **MUST NOT** run its own `uvicorn`/`FastAPI` server in script
  mode, and **MUST NOT** declare `ip`/`host`/`port` in `serve_options`.
- The host owns the standard routes. Do not copy `llm_serve/` or re-mount same-named
  standard routes through `register_routes`; use `register_routes` only for custom
  endpoints the host does not provide.
- Declare `serve.capabilities` and implement the matching `ServeEngine` methods as
  defined in [bundle_serve_protocols.md](bundle_serve_protocols.md). The external
  behavior MUST match this document.
- The bundle needs its model runtime, tokenizer/chat-template libraries, and inference
  dependencies. `fastapi` / `uvicorn` / `pydantic` are host-owned; do not duplicate the
  HTTP stack or the old protocol layer.

## 3. Publish layout

```text
<bundle>/                         # publish root (dist/)
├── flashcli-bundle.json          # manifest (§4)
├── serve.py                      # flashcli serve entry (ServeEngine, engine mode)
├── run.py                        # flashcli run entry (RunEngine, engine mode)
├── _<model>_engine.py            # internal model glue (§5)
├── flash_rt/                     # FlashRT Python modules reachable from entry (no .so)
├── runtime/<env>/*.so            # native libraries per environment
└── README.md  LICENSE  NOTICE
```

- The publish tree MUST be minimal: this standard, test scripts, `.gitignore`, caches,
  and `__pycache__` never enter `dist/`.
- Do not name modules `types.py` or similar stdlib names (they shadow the standard
  library and break imports).
- One bundle per model; different models never share a bundle ref.
- `serve.py` exposes `ServeEngine` and the host mounts the standard routes; there is no
  `llm_serve/` directory and no protocol layer to copy.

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
- The host mounts the standard routes and calls `ServeEngine.register_routes(app)` only
  for optional custom routes; standard routes are host-owned.
- Script mode with its own server is forbidden: flags, help, logs, and venv behavior
  would diverge from other bundles.

### 4.2 Dependencies

```json
"python_dependencies": {
  "torch": {"package": "torch==2.14.1", "index": "cu130"},
  "pip": ["numpy==2.5.4", "transformers==5.20.2", "safetensors==0.8.0"]
}
```

`transformers` provides the tokenizer and chat template; the host provides
`fastapi` / `uvicorn` / `pydantic`. Do not install a second HTTP stack. Pin exact
versions (no floating `>=`).

### 4.3 Capability declaration

- Declare the host-owned routes you need in `entry.serve.capabilities`. An LLM bundle
  must declare at least `openai.chat`, `openai.responses`, `openai.completions`,
  `anthropic.messages`, and `anthropic.count_tokens`.
- `capabilities` may be absent only for a legacy chat-only bundle (legacy default
  `["openai.chat"]`, which requires `chat`/`chat_stream`). New LLM bundles should declare
  the full set.
- Do not declare capabilities whose methods the bundle does not implement (for example
  `anthropic.count_tokens` requires `count_tokens`). The host enforces declared methods
  and serve startup fails when one is missing.
- `/health`, `/v1/models`, and `/v1/models/{id}` always exist. `register_routes` is for
  custom paths only and does not replace the host standard routes.

### 4.4 Unified `serve_options`

Every LLM bundle **MUST** provide the same options with the same names and semantics:

```json
[
  {"name": "model_name", "type": "string", "default": "<model-id>", "phase": "load",
   "help": "Model id reported by /v1/models and in responses (requests may name any model)."},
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
  {"name": "max_seq", "type": "integer", "default": 32768, "phase": "load",
   "help": "KV/context budget in tokens (prompt + generation)."},
  {"name": "prefill_cap", "type": "integer", "default": 32768, "phase": "load",
   "help": "Largest prompt accepted by the request path."},
  {"name": "warmup", "type": "string", "default": "", "phase": "warmup",
   "help": "Capture graphs before serving: prompt_tokens:new_tokens[,..]."}
]
```

Host-owned auth and queueing are not bundle options: use the flashserver token and
`serve.concurrency` / the host busy timeout. The bundle options are:

- Model-specific options (such as `spec_rows`, `kv_dtype`, `weight_route`,
  `stream_chunk`, `first_token_from_decode`) are appended after these and read by the
  glue's `load(**options)`.
- `max_seq` / `prefill_cap` allocate KV at load time and can only be set at startup. The
  reference defaults are 32k (an agent's system prompt plus tool definitions is roughly
  11k tokens). Increase both together for longer contexts (for example 131072).
- `run_options` follow the publish standard (`prompt`, `max_tokens`, `temperature`,
  `top_p`, `seed`, `enable_thinking`, plus model load options).

## 5. Model glue contract

The host calls `ServeEngine`; the bundle may keep a `ModelAdapter`-style helper
internally, but the host does not call `ModelAdapter` directly. The glue implements only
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

`serve.py` exposes `ServeEngine`; a common pattern is a thin delegate to the internal
model glue:

```python
from _model_engine import ModelAdapter_


class ServeEngine:
    def load(self, checkpoint, preset, **options):
        self.adapter = ModelAdapter_(checkpoint, preset, **options)
        self.model_id = self.adapter.model_id

    def chat(self, request):
        return self.adapter.chat(request)

    def chat_stream(self, request):
        yield from self.adapter.chat_stream(request)

    def count_tokens(self, request):
        return self.adapter.count_tokens(request)
```

The host calls `load`/`chat`/`chat_stream`/`count_tokens`; the adapter method names are
an internal convention, not a host API.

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
- New formats: add a parser to your bundle (start/end tags, parser function, forced-call
  prefix) and cover streaming parsing at arbitrary token split points in your offline
  tests. There is no shared `llm_serve/parsers.py` to sync.

## 7. Streaming

Each id chunk yielded by `chat_stream` is decoded and pushed to the client by the host;
stop as soon as an end token appears or `cancel` (client disconnect) is set.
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

## 8. Server behavior rules

The host owns the HTTP surface. Your bundle owns model behavior; the following table
assigns each rule to the layer that must implement it.

| Rule | Owner | Requirement / reason |
| --- | --- | --- |
| Engine mode; `--host`/`--port` provided by the host | Host + bundle | Publish standard; consistent with other bundles |
| Serve both OpenAI (chat / responses / completions) and Anthropic (messages / count_tokens) | Host routes + bundle capabilities | Claude Code speaks Anthropic; opencode and the Agents SDK speak OpenAI |
| The request `model` may be any value; responses use `engine.model_id` (see `bundle_publish_standard.md` §4.3.1) | Host | Agents often hard-code a model name |
| Concurrency/queueing | Host | `serve.concurrency` inference slots; requests beyond those slots wait in the serve host's FIFO queue (`FLASHCLI_SERVE_QUEUE_MAX`, default 16; full → `429 queue_full`/`Retry-After`). There is no bundle `max_queue`. |
| Reasoning is returned separately: `reasoning_content` / `thinking` block / `reasoning` item | Bundle | Standard client fields; `<think>` tags MUST NOT leak into the answer |
| Reasoning budget: default 8192; `reasoning_effort=low` is 2048; never more than `max_tokens − max(256, max_tokens/4)` | Bundle | Open-ended agent turns can circle in reasoning and occupy a single GPU; over-budget turns are closed with `</think>` and generation continues |
| Greedy decoding for requests that carry tools and set no temperature (`tool_temperature=0`) | Bundle | Low-bit models occasionally misread file paths from context when sampling |
| Other requests use the checkpoint's recommended sampling | Bundle | Pure greedy decoding circles in reasoning more easily |
| Lenient tool-call parsing (missing `<arg_key>`, a value directly after the tool name, unknown tool names still returned as calls) | Bundle | Common in small models; returning tags as text stalls the agent |
| A text-only model replaces images with a note by default; `image_input=reject` refuses the request | Bundle | Screenshot-style tool results must not break the agent |
| Errors follow each protocol's shape; over-long prompts use the host error path | Host | Clients use it to warn or compact context |
| Client disconnect cancels generation and releases the slot | Host + bundle | Abandoned requests must not hold the card; `chat_stream` must stop on cancel |
| Request logging | Host | One line per request; no bundle-owned protocol logger |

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
| OpenAI compatible (OpenAI SDK / Agents SDK, opencode, LangChain, Dify, Cline, Continue, …) | `http://<host>:<port>/v1` | host token, if configured | `<model-id>` |
| Anthropic compatible (Claude Code, Anthropic SDK) | `http://<host>:<port>` (no `/v1`) | host token, if configured | `<model-id>` |

```bash
ANTHROPIC_BASE_URL=http://<host>:8080 ANTHROPIC_API_KEY=<token-if-configured> claude --model <model-id>
```

## 10. Acceptance

Run every **MUST** item against the published `dist/` tree through `flashcli serve`,
not the development directory. Record the command, the response (or SSE tail), and the
server log line for each row. A failed MUST row blocks publishing.

```bash
flashcli serve ./dist --host 127.0.0.1 --port 8080
export BASE=http://127.0.0.1:8080
export MODEL=<model-id>
```

| Step | Content | Pass criterion |
| --- | --- | --- |
| 1. Host protocol tests + glue tests | `pytest tests/unit/serve/test_serve_protocols.py tests/unit/serve/test_serve_protocol_matrix.py`; your own parser/stream tests with a fake model | all PASS |
| 2. Streaming consistency | Chunked streaming vs. whole-request generation, token by token (greedy, several chunk sizes) | all identical |
| 3. Official SDK runs | OpenAI / Anthropic: non-streaming, streaming, tools and tool results, forced tools, JSON, stop, length, images, Responses (including `previous_response_id`), count_tokens, long prompts, concurrency | all PASS |
| 4. OpenAI Agents SDK | Responses and Chat Completions models, including parallel tools and streaming | 4/4 |
| 5. Robustness | Disconnect releases the GPU/slot, sampling switch is reproducible, long context, over-long errors, `max_tokens` truncation | all PASS |
| 6. Agent scenarios | opencode daily scenarios / Claude Code multi-step tool tasks | no HTTP errors (outside correct 400s), no tool-tag leakage, no runaway generation |
| 7. `flashcli run` | Default flags and model-specific benchmark flags | works |
| 8. Startup | One-shot `flashcli run` and `flashcli serve` startup, warm and cold, following [bundle_publish_standard.md](bundle_publish_standard.md) §4.8.5 | numbers recorded in the bundle README; outputs identical to the previous release |

Notes:

- Tests MUST run the `dist/` publish tree through `flashcli serve`, not the development
  directory.
- Debug with the host request log and your own model/parser logs; the host does not
  provide a bundle-level `LLM_SERVE_DEBUG_DIR`.
- Precision check: compare the first answer token on a simple question with the HF bf16
  original model (the transformers version must match the checkpoint's own code; first
  confirm both sides use identical token ids).
- MoE LLMs: when the routed experts do not fit in VRAM, follow
  [bundle_publish_standard.md](bundle_publish_standard.md) §4.8.2: dense layers, router and
  shared experts are device-resident; routed experts stay memory-mapped behind a device
  expert cache and are read when a request routes to them, so the first request does not wait
  for all experts. When all experts fit in VRAM, load everything to the device (§4.8.1).
- Running opencode requires `--dir`, the `PWD` environment variable, and
  `OPENCODE_CONFIG`, with stdin closed; otherwise it may never call the service under
  test. Confirm requests in the server log.

## 11. Publishing

1. `pack` copies only publish files into `dist/` (excluding this standard and test
   scripts) and drops `__pycache__`; there is no `llm_serve/` directory.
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
| `<tool_call>…` appears in the answer text | Wrong model output format or wrong `tool_parser`; inspect the raw output in your logs |
| A turn never ends and all requests slow down | The reasoning budget is disabled, or the glue does not implement `encode` / end-token handling |
| Reasoning only, no answer | `max_tokens` is too small or the budget rule was changed; the bundle must cap the budget to leave room for the answer |
| An agent occasionally sees a “missing file” with a typo in the path | Copy noise from low-bit quantization; ensure tool requests decode greedily (`tool_temperature=0`) |
| The first request is tens of ms slower | Graph capture for a new bucket / prompt length; capture at load time or use `--warmup` |
| Long prompts are rejected | Raise `--max-seq` and `--prefill-cap` together (startup only); match the client's context limit |
| Precision drops when VRAM is tight | KV storage is chosen from free VRAM at runtime (see `kv8_only` in `/health`); run with exclusive GPU access |

## History

This page is the pre-1.0.13 LLM contract with host-owned HTTP routes replacing the old
`llm_serve/` + `ModelAdapter` protocol layer. The original full text is kept in the
[b02651a commit](https://github.com/aodianyun/flashcli/blob/b02651a8cac54db65932edc44e22fc407974439b/docs/llm_bundle_standard.md)
for comparison.

## Related docs

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, publishing
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — engine-mode host routes and capability contract
- [bundle_execution_abi.md](bundle_execution_abi.md) — `entry.kind` backends
- [bundle_builder_guide.md](bundle_builder_guide.md) — build and release workflow
- [environment.md](environment.md) — host environment variables
