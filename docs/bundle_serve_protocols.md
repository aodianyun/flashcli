# Bundle serve protocol integration (OpenAI + Anthropic)

<p align="right"><strong>English</strong> · <a href="bundle_serve_protocols.zh-CN.md">简体中文</a></p>

**Scope: Python `serve` entry in `engine` mode (`ServeEngine`).** In this mode
the host owns the HTTP/WebSocket surface and mounts OpenAI/Anthropic routes
and documented extension job routes according to `serve.capabilities`. Other
serve entry forms own the server themselves; see [§1](#1-integration-modes-read-first).

Manifest, layout, and publishing rules live in
[bundle_publish_standard.md](bundle_publish_standard.md); entry backends live in
[bundle_execution_abi.md](bundle_execution_abi.md).

## 1. Integration modes (read first)

`entry.serve` can be Python or native, and Python has `engine`/`script` modes.
Only **Python + engine** gets the host-owned protocol surface described in this
document.

| `entry.serve` | Host HTTP/WS server | Who implements OpenAI/Anthropic + extension jobs | `serve.capabilities` |
|---------------|---------------------|--------------------------------|----------------------|
| `kind:"python"`, `mode:"engine"` | Host (`build_app` + uvicorn) | Host routes + `ServeEngine` methods | **Valid; this document** |
| `kind:"python"`, `mode:"script"` | None (bundle runs its own) | Bundle `main(argv)` | Invalid |
| `kind:"native-exec"`, `transport:"http"` | None (host supervises) | Bundle process endpoint | Not applicable |
| `kind:"native-exec"`, `transport:"stdio"` | — | Serve not implemented | Not applicable |
| `kind:"native-abi"` | — | Serve not implemented | Not applicable |

**Engine mode (this document).** The host loads `ServeEngine`, calls
`load`/`warmup`, builds the FastAPI app, and mounts routes by capability.
`/health` and the model endpoints are host-owned.

**Script mode is bundle-owned.** The host only prepares the bundle/weights,
injects `FLASHCLI_CHECKPOINT` / `FLASHCLI_BUNDLE_ROOT` / `FLASHCLI_PRESET` (plus
`FLASHCLI_CACHE_DIR` / `FLASHCLI_CACHE_CAPACITY_BYTES` when the manifest declares
`runtime_cache`), and forwards the remaining argv (including `--host`/`--port`) to
`main(argv)`. The script must start and own its HTTP server, routes, SSE/WS,
auth, errors, `/health`, and model endpoints. The host does not mount
`/health`, `/v1/models`, OpenAI/Anthropic routes, or extension job routes.
`serve.capabilities` is invalid for script mode (`bundle validate` rejects it),
and `serve_options` are documentation-only.

**Native serve.** `native-exec` with `transport:"http"` is spawned, awaited for
readiness, then supervised; the host prints the bundle endpoint and does not
proxy, so the bundle owns the entire protocol. `native-exec` over stdio and
`native-abi` serve are not implemented yet.

The remainder of this document describes **only Python engine mode**.

### 1.1 Category supplements

LLM, ASR, TTS, OCR, audio-separation, audio-generation, music-generation, image-generation, video-generation, and video-erase bundles have additional serving requirements. Follow the matching supplement in addition to this document:

- [bundle_llm_standard.md](bundle_llm_standard.md)
- [bundle_asr_standard.md](bundle_asr_standard.md)
- [bundle_tts_standard.md](bundle_tts_standard.md)
- [bundle_ocr_standard.md](bundle_ocr_standard.md)
- [bundle_audio_separation_standard.md](bundle_audio_separation_standard.md)
- [bundle_audio_standard.md](bundle_audio_standard.md)
- [bundle_music_standard.md](bundle_music_standard.md)
- [bundle_image_standard.md](bundle_image_standard.md)
- [bundle_video_standard.md](bundle_video_standard.md)
- [bundle_video_erase_standard.md](bundle_video_erase_standard.md)

These categories may expose native routes through `register_routes` (for example `/v1/ocr*`, `/v1/audio/spec`, `/v1/audio/separations`, `/v1/video/erase*`). The flashserver `/v1` gateway forwards these custom paths and methods to the model's serve endpoint; no per-route gateway allowlist is required.

### 1.2 Custom paths and model selection

The host owns `GET /health`, `GET /v1/models`, `GET /v1/models/{id}`, and every standard OpenAI/Anthropic route enabled by `serve.capabilities`: chat, completions, responses (including its job subroutes), embeddings, moderations, audio, images, videos (including its job subroutes), messages, `count_tokens`, and realtime. These routes are capability-gated.

The host also owns the documented generic extension job APIs `openai.audios` and `openai.music` (`/v1/audios*`, `/v1/music*`; §5.8.1). They are host-owned only because they have a uniform, model-agnostic job shape; the qualification rule is in [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §4.1, and all category/model semantics remain in the bundle audio/music standards.

The prefixes `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, and `/v1/music/*` are additionally **reserved**: an unknown path under them is a host `404`/`405` and is never treated as a custom path.

Any other `/v1/*` path is a **custom path** and is forwarded to the selected model's serve endpoint. Custom paths are not capability-gated; the bundle's `register_routes` decides whether they exist.

The gateway is multi-model, so a custom request must select the resident model:

- if the JSON/multipart body has a `model` field, that value selects the model (a FlashHub `namespace/model` id);
- otherwise pass the selector as a query parameter: `?model=<model>` (used by GET/DELETE and by bodies that intentionally omit `model`, such as audio separation).

The gateway resolves the resident model, strips the `model` query before forwarding, and leaves the path/body unchanged. The body/form `model` value is forwarded as sent, so bundles must treat it as opaque and must not validate it against `model_id`. Direct `flashcli serve` ignores the query. The frontend/route matrix is in [bundle_publish_standard.md](bundle_publish_standard.md) §4.3.1.

### 1.3 Engine-mode defaults (host-owned)

In engine mode the host always provides the following; bundles do not implement them and category standards must link here instead of repeating them.

| Area | Provided by the host |
|---|---|
| Base routes | `GET /health`, `GET /v1/models`, `GET /v1/models/{id}` |
| Capability routes | OpenAI/Anthropic routes plus documented extension job routes enabled by `serve.capabilities` (chat, completions, responses, embeddings, moderations, audio, images, videos, audios, music, realtime) |
| Request handling | JSON/multipart parsing and validation, SSE and WebSocket transport, OpenAI/Anthropic error envelopes, request logging |
| Access control | Token/auth (when configured), capability gating, model selection |
| Concurrency | `serve.concurrency` inference slots (default `1`); sync gated methods are rejected when `N > 1` |
| Engine surface | `model_id`, `load(checkpoint, preset, **options)`, `warmup(spec)`, the capability methods in §4, and optional `register_routes(app)` |

`serve.capabilities` absent keeps the legacy `["openai.chat"]`; `[]` exposes no inference routes. `register_routes(app)` custom routes are mounted before host routes and keep priority, except the reserved host-owned routes in §1.2 (`/health`, `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, `/v1/music/*`), which bundles must not register; they do not replace the host-owned health/model/base routes. A bundle route on a reserved path is removed at startup with one warning (compatibility for older bundles), not a startup failure, so `/health` always reports the host admission snapshot. The exact request fields for each capability are in §5.

A bundle may register a standard path through `register_routes` to **override** the host default (for example OCR chat/responses with an `ocr` extension, ASR transcription with richer response shapes, or video chat/responses with an `erase` extension). The override owns that path's request parsing, SSE and error shape; host auth/logging middleware still applies. The host base routes remain host-owned. The reserved host-owned routes in §1.2 cannot be overridden; bundles must not register them.

**Gating class is decided by path, not by how the route was registered.** An overridden standard path keeps that standard route's class automatically; the host holds its slot for the request (or the whole SSE stream). A custom path is not gated unless `register_routes` declares it by returning a list of `(method, path)` or `(method, path, hold)` tuples, where `hold` is `request` (default) or `job`. `request` routes are gated by the host for the HTTP request; `job` routes are gated by the bundle's worker, which calls `app.state.inference_gate.submit_background(request_id, coro_factory)` from the create handler. `submit_background` reserves a queue position synchronously, raises `GpuQueueFullError` or `GpuBusyError` before accepting the job, and returns an `asyncio.Task` that must be awaited or retained; a background job waits in FIFO without a busy timeout. The create handler must translate those two exceptions to `429 queue_full` / `429 rate_limit_exceeded` (the host has no global handler for a bundle-owned route); do not let them become `500`. Declared routes are validated at startup: a declaration that was not registered fails the serve start. Declarations must be literal paths registered as `APIRoute` objects: path templates (`{...}`), wildcards, and routes served from a `Mount` are rejected at startup because gating is a literal `(method, path)` scope match. Only the submit method (normally `POST`) is gated; status, list, download, and cancel methods are not. A host-gated route must not call `inference_gate.acquire`/`run` or `common.chat_once`/`call_engine` for its own work: the host already holds the slot, so a second acquisition self-blocks when the slot is busy.

Error envelopes are protocol-specific: **OpenAI routes (chat/completions/responses/embeddings/images/moderations/videos/audio/audios/music) return the top-level `{"error": {"message", "type", "param", "code"}}` object**; Anthropic routes keep the Anthropic shape (`{"type": "error", "error": {"type", "message"}}`); a custom `register_routes` route owns its own error shape.

- `type` has exactly three values: `invalid_request_error` (4xx), `rate_limit_error` (429), `server_error` (5xx).
- A body that is not a JSON object (empty / array / `null` / invalid JSON) → `400` with `code: null` and `param: null` — what OpenAI itself returns for an unparsable body — **no longer FastAPI's `422 {"detail": [...]}`**, and the request body's `input` is **not** echoed back. This covers body parsing only; route-level validation of a well-formed body returns its own code and may set `param`.
- `500` messages are fixed strings: no exception text, path or traceback ever reaches the client; details go to the log.
- Every response, including `4xx`/`5xx`, carries `X-Request-ID` matching the log line.
- A busy inference slot returns `429` (`type: rate_limit_error`; `code: rate_limit_exceeded` when the wait times out, `code: queue_full` when the bounded queue is full; `Retry-After`). This is a deliberate deviation from OpenAI's own overload signal (`503 service_unavailable_error` / `server_is_overloaded`): `429` lets SDKs raise `RateLimitError` so callers can retry instead of seeing an `InternalServerError`.
- Declared-but-unimplemented host endpoints return `501` with `type: server_error` and `code: not_implemented` (`capability_not_implemented` for planned capabilities).

## 2. Ownership (engine mode)

| Layer | Owns |
|-------|------|
| Host | HTTP/WS routing, request parsing, SSE/WS transport, capability gating, `serve.concurrency` inference slots (default 1), request log, protocol-error translation |
| Bundle `ServeEngine` | Weights, chat template, tools/reasoning parsing, decoding, model-specific extras |
| `register_routes(app)` | Optional custom routes; mounted before host routes and keeps priority |

In engine mode bundles must not start their own `uvicorn`/`FastAPI` server.

**Event-loop rule.** An `async def` handler runs on the host's server event loop; a plain `def` handler is offloaded by Starlette to its threadpool. Never block the server loop inside `async def`: synchronous inference, decoding, file conversion, or a blocking lock wait in a `register_routes` override or custom route MUST be offloaded to a worker thread (`run_in_threadpool` / `asyncio.to_thread`) or implemented as non-blocking async work; a job-scoped custom route should submit its work through `app.state.inference_gate.submit_background`. The host gate already bounds admission for the routes it gates (§4), so do not add a second unbounded gate; if the handler takes an internal lock, bound that wait and return the route's documented `429` busy response instead of holding the request indefinitely. A host-gated route must not call `inference_gate.acquire`/`run` or `common.chat_once`/`call_engine` for its own work, because the host already holds its slot: a second acquisition self-blocks when the slot is busy. A blocked `async def` handler stalls `/health`, `/v1/models`, and every other route in the same serve process; a blocked `def` handler can exhaust the shared threadpool. Host-owned gated routes already satisfy the loop rule: gated engine calls and host background tasks run on a dedicated inference loop, and the HTTP handler only awaits the result. Metadata methods (`count_tokens`, job list/get/download/delete) are called directly on the server loop; keep them lightweight and non-blocking.

## 3. Capability declaration (engine mode)

```json
"entry": {
  "serve": {
    "kind": "python",
    "module": "serve",
    "attr": "ServeEngine",
    "mode": "engine",
    "capabilities": ["openai.chat", "anthropic.messages"],
    "concurrency": 1
  }
}
```

| Rule | Behavior |
|------|----------|
| `capabilities` absent | Legacy default: `["openai.chat"]` |
| `capabilities: []` | Only `/health`, `/v1/models`, `/v1/models/{id}` |
| `concurrency` absent | `1` (one host-owned inference call at a time) |
| `concurrency: N` | Up to `N` simultaneous inference calls; `N >= 1`. `N > 1` requires async gated methods; sync methods are rejected |
| Non-python or non-engine serve | `capabilities` / `concurrency` invalid |
| Unknown or duplicate ID | `bundle validate` fails |
| Declared but host-unimplemented | HTTP `501` (`capability_not_implemented`) |
| `--host` / `--port` | Provided by host; never declare `ip`/`host`/`port` in `serve_options` |

### Capability → endpoint → engine method

| Capability | Endpoint(s) | Engine method |
|------------|-------------|---------------|
| `openai.chat` | `POST /v1/chat/completions` | `chat` / `chat_stream` |
| `openai.completions` | `POST /v1/completions` | `chat` / `chat_stream` |
| `openai.responses` | `POST /v1/responses`; `GET/DELETE /v1/responses/{id}`; `POST /v1/responses/{id}/cancel` | `chat` / `chat_stream` |
| `openai.embeddings` | `POST /v1/embeddings` | `embed` |
| `openai.moderations` | `POST /v1/moderations` | `moderate` |
| `openai.audio.transcriptions` | `POST /v1/audio/transcriptions` | `transcribe(task="transcribe")` |
| `openai.audio.translations` | `POST /v1/audio/translations` | `transcribe(task="translate")` |
| `openai.audio.speech` | `POST /v1/audio/speech` | `speech` |
| `openai.images.generations` | `POST /v1/images/generations` | `generate_images(mode="generate")` |
| `openai.images.edits` | `POST /v1/images/edits` | `generate_images(mode="edit")` |
| `openai.images.variations` | `POST /v1/images/variations` | `generate_images(mode="variation")` |
| `openai.videos` | `GET/POST /v1/videos`; `GET/DELETE /v1/videos/{id}`; `GET /v1/videos/{id}/content` | `create_video` / `list_videos` / `get_video` / `download_video` / `delete_video` |
| `openai.audios` | `GET/POST /v1/audios`; `GET/DELETE /v1/audios/{id}`; `GET /v1/audios/{id}/content` | `create_audio` / `list_audios` / `get_audio` / `download_audio` / `delete_audio` |
| `openai.music` | `GET/POST /v1/music`; `GET/DELETE /v1/music/{id}`; `GET /v1/music/{id}/content` | `create_music` / `list_music` / `get_music` / `download_music` / `delete_music` |
| `openai.realtime` | `WS /v1/realtime` | `realtime_session` (optional) |
| `anthropic.messages` | `POST /v1/messages` | `chat` / `chat_stream` |
| `anthropic.count_tokens` | `POST /v1/messages/count_tokens` | `count_tokens` |
| `anthropic.models` | `GET /v1/models` (with `anthropic-version`); `GET /v1/models/{id}` | `model_id` |

`/health`, `GET /v1/models`, and `GET /v1/models/{id}` are always available in
engine mode. `/health` also reports the admission snapshot used by flashserver:
`state` (`idle`/`busy`/`draining`), `idle`, `in_flight_requests` (all HTTP
requests except `/health`, `/v1/models*`, `/__flashcli/drain`, and
`/__flashcli/resume`, plus open realtime WebSocket connections, including
non-gated work), `active_tasks`
(running gated tasks), `queue_depth` (waiting tasks, including admitted
background jobs), `queue_max`, the current `inference_busy`/holder, and
`gated_routes` (the request-scoped `{method, path}` set). `POST
/__flashcli/drain` stops accepting new requests while in-flight work finishes
(`503` for HTTP, WebSocket close `1013` after the handshake); `POST
/__flashcli/resume` clears it. `POST /__flashcli/drain?wait=1&timeout_ms=<N>`
(default `5000`, bounded to 60 s) waits until the host is idle or the timeout
expires and returns the current admission snapshot plus `"drained": true|false`;
without `wait=1` the legacy `{"status":"draining"}` response is returned
immediately so older clients and hosts remain compatible.
The same counters are returned in the `X-Flashcli-*` response headers so a
gateway can fast-fail a full queue without polling. The header value describes
the state after the current response finishes; exempt metadata/control paths
report the current counters unchanged.

Declaring a capability requires every engine method listed for it. In
particular, `openai.videos` requires `create_video`, `list_videos`,
`get_video`, `download_video`, and `delete_video`; `openai.audios` and
`openai.music` require their five job methods in the same way; the three image capabilities
all require `generate_images`; audio requires `transcribe` / `speech`; and
`anthropic.count_tokens` requires `count_tokens`. These are checked when the
engine loads.

## 4. `ServeEngine` contract (engine mode)

Always required:

```python
class ServeEngine:
    model_id: str
    def load(self, checkpoint: Path, preset: Preset, **options) -> None: ...
    def warmup(self, spec: str | None) -> None: ...
```

Every gated route shares one bounded FIFO task queue and one gate sized by
`serve.concurrency`: host-owned routes, standard routes overridden through
`register_routes`, and custom routes the bundle declares as gated. A task that
can start takes a slot immediately; otherwise it waits in FIFO order (it holds a
queue position, not a slot). `FLASHCLI_SERVE_QUEUE_MAX` (default `16`; `0` =
unlimited) bounds waiters and
`FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` (default `30`; `0` = reject immediately)
bounds a synchronous wait; a full queue returns
`429 queue_full`, and a timed-out waiter returns `429 rate_limit_exceeded`, both
with `Retry-After: 5`. A full queue is reported as `queue_full` on every gated
route, including an overridden `/v1/chat/completions`. With `N > 1`, async
engine methods can overlap.

### Concurrency requirements (`serve.concurrency > 1`)

Only async engine methods overlap. A bundle opting into `N > 1` must:

- implement `chat_async` / `chat_stream_async` for chat capabilities, and
  `async def` for `embed`, `moderate`, `transcribe`, `speech`,
  `generate_images`, and the video/audio/music job methods it declares;
- support overlapping requests and streams: no single-in-flight assumption,
  independent per-request state, and enough GPU memory / KV cache for `N`
  calls;
- keep `load` / `warmup` outside the gate (the host calls them once);
- treat `create_video` / `create_audio` / `create_music` as the gated call;
  engine-owned background rendering runs outside the gate.

Synchronous gated methods are rejected when `N > 1`; use `N = 1` for a
synchronous engine. When all `N` slots are occupied, requests wait or return
`429` with `Retry-After` according to `FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` (`code: rate_limit_exceeded`).

### Per-API concurrency behavior

The `N > 1` async-method requirement is about the engine methods declared capabilities require, not the `register_routes` handler. A standard route overridden through `register_routes`, or a custom route the bundle declares as gated, is still gated by the host; an undeclared custom route is bundle-owned. In every case the handler must follow the event-loop rule in §2 and must not add a second unbounded gate.

The gate is **per serve process**. `n` choices, prompt arrays, and other work
inside one request are sequential; `concurrency` allows different requests to
overlap.

| API | Uses an inference slot | Async method(s) | Notes |
|-----|------------------------|-----------------|-------|
| `/health`, `/v1/models`, `/v1/models/{id}` | no | — | Always available |
| `POST /v1/chat/completions` | yes | `chat_async` / `chat_stream_async` | Slot held for the request or the whole SSE stream; `n` choices are sequential |
| `POST /v1/completions` | yes | `chat_async` / `chat_stream_async` | Prompts × `n` are sequential inside one request |
| `POST /v1/responses` | yes | `chat_async` / `chat_stream_async` | Streaming holds the slot; a background response holds it while running |
| `POST /v1/messages` | yes | `chat_async` / `chat_stream_async` | Anthropic SSE holds the slot |
| `POST /v1/embeddings` | yes | `embed` | One engine call per request |
| `POST /v1/moderations` | yes | `moderate` | One engine call per request |
| `POST /v1/audio/transcriptions` / `translations` | yes | `transcribe` | One engine call per request |
| `POST /v1/audio/speech` | yes | `speech` | One engine call per request |
| `POST /v1/images/*` | yes | `generate_images` | One engine call per request; `n` is handled by the engine |
| `POST /v1/videos` | yes | `create_video` | Only the create call is gated |
| `GET/DELETE /v1/videos*`, `/v1/videos/{id}/content` | no | — | Job metadata/download; engine background work is outside the gate |
| `POST /v1/audios`, `POST /v1/music` | yes | `create_audio` / `create_music` | Only the create call is gated |
| `GET/DELETE /v1/audios*`, `/v1/music*` (including `/content`) | no | — | Job metadata/download |
| `WS /v1/realtime` | yes | `realtime_session` or `chat_async` | One slot per `response.create`; the connection itself holds no slot; `N > 1` allows multiple sessions |
| `POST /v1/messages/count_tokens` | no | `count_tokens` | Metadata operation |
| Standard path overridden via `register_routes` | yes | bundle handler | Keeps the standard route's class; the host gates the request/stream |
| Custom path declared `request` | yes | bundle handler | Declared from `register_routes`; host gates the request |
| Custom path declared `job` | yes | bundle worker | Submit returns `202`/`queued`; the worker holds the slot until the job reaches a terminal state |
| Custom path not declared | no | Bundle-owned | The bundle manages its own GPU admission |
| `load` / `warmup` | no | — | Called once by the host before serving |
`/health`, `/v1/models`, `count_tokens`, and video/audio/music
list/get/download/delete are metadata operations and do not take an inference
slot; job creation does. A realtime WebSocket connection also does not take a
slot by itself: each `response.create` acquires one and releases it when that
response finishes, so an idle session keeps the connection but not the GPU.
flashserver holds a scheduler lease for the connection, so idle stop or LRU
eviction does not close an open session. Custom WebSocket routes are not
supported; use `/v1/realtime`.

`chat` / `chat_stream` are required only when declaring a chat-based capability
(`openai.chat`, `openai.completions`, `openai.responses`, `anthropic.messages`)
or `openai.realtime` without a bundle `realtime_session` handler. Modality-only
bundles (ASR/TTS/image/video/embedding-only) do **not** need chat stubs.

```python
    def chat(self, request: ChatRequest) -> ChatResult: ...
    def chat_stream(self, request: ChatRequest) -> Iterator[ChatChunk]: ...
```

Chat capabilities require `chat` + `chat_stream`, or the async variants
`chat_async` + `chat_stream_async`. Optional async variants take precedence:
`chat_async(request) -> ChatResult`, `chat_stream_async(request) -> AsyncIterator[ChatChunk]`.

Optional capability methods (duck-typed; sync return or awaitable):

| Method | Request / result |
|--------|------------------|
| `embed(EmbeddingRequest)` | `EmbeddingResult`; one embedding per input |
| `moderate(ModerationRequest)` | `ModerationResult`; one result per input |
| `transcribe(AudioTranscriptionRequest)` | `AudioTranscriptionResult` |
| `speech(SpeechRequest)` | `SpeechResult` |
| `generate_images(ImageGenerationRequest)` | `ImageGenerationResult` |
| `create_video(VideoRequest)` | job `dict` with `id` |
| `list_videos()` | list of job `dict`s |
| `get_video(id)` | job `dict`; raise `KeyError` when unknown |
| `download_video(id)` | `bytes` |
| `delete_video(id)` | `bool` |
| `create_audio(AudioRequest)` / `create_music(MusicRequest)` | job `dict` with `id` |
| `list_audios()` / `list_music()` | list of job `dict`s |
| `get_audio(id)` / `get_music(id)` | job `dict`; raise `KeyError` when unknown |
| `download_audio(id)` / `download_music(id)` | `AudioContent(data, media_type)` |
| `delete_audio(id)` / `delete_music(id)` | `bool` |
| `count_tokens(ChatRequest)` | `int` |
| `realtime_session(websocket, model)` | async handler for the Realtime event protocol |

Declared capabilities require their methods when the engine loads; missing
members fail serve startup. The host still returns `501` defensively if a
declared method is unavailable at request time. `realtime_session` is optional:
when absent the host runs its own text state machine (session, items, audio
buffer with optional `transcribe`, response create/cancel); a present handler
takes over the full event protocol. Other exceptions surface as the endpoint's
protocol error.

### Load-time GPTQ calibration cache

Applies to every bundle category, for both `serve` and `run`, whenever `load()`
runs GPTQ calibration (the GPTQ quantization and any scales computed in the same
calibration pass). Calibration is deterministic for a given input, so repeating
it on every start only adds startup time. A category standard that forbids
startup calibration (for example [bundle_ocr_standard.md](bundle_ocr_standard.md))
still forbids it, and published pre-quantized weights
([model_startup_speed_plan.md](plans/model_startup_speed_plan.md) §4.1) avoid
calibration entirely.

1. **Cache first.** Before calibrating, `load()` looks up the entry for the
   current key. If a complete entry exists, load it and skip calibration.
2. **Calibrate, then save.** On a miss, calibrate, then save the result to the
   entry before `load()` returns.
3. **Location.** `$FLASHCLI_HOME/cache/calibration/<bundle name>/<key>/`
   (`FLASHCLI_HOME` defaults to `~/.flashcli`; Python code uses
   `flashcli_bundle.paths.FLASHCLI_HOME`). The bundle computes this path itself.
   Never write calibration output into the bundle tree, the weights store, or the
   runtime venv.
4. **Key.** A hash of everything that changes the result:
   - weights `source`, `repo`, and `revision`;
   - bundle name and version, and the quantization code version (for example
     the FlashRT commit);
   - calibration inputs and parameters: the calibration data (content hash),
     sample count, and algorithm settings such as damping, group size, act
     order, sequential mode, and target precision;
   - the accelerator target (`sm` / `gfx`) and the selected runtime env key;
   - every load option that changes which layers are calibrated or how.

   Anything outside the key must not affect the result, so a new bundle version
   always recalibrates once. Store the key material as `key.json` in the entry
   for diagnosis.
5. **Atomic, complete entries.** Write into a temporary sibling directory
   (`<key>.tmp-<pid>`), write a completeness marker last, then rename it to
   `<key>/`. If the rename finds an existing entry (another process finished
   first), discard the temporary directory and use the existing entry. An entry
   without the marker is treated as absent; stale `*.tmp-*` directories may be
   deleted.
6. **Never fail `load()` because of the cache.** An entry that cannot be loaded
   (corrupt or mismatched) is logged, deleted, and recalibrated. A failed save
   (read-only filesystem, disk full) is logged and the model serves with the
   in-memory result.
7. **Offline.** Reading and writing the cache needs no network, in line with the
   `run`/`serve` offline guarantee.
8. **Logging.** Log one line per load: a hit with the entry path and load time,
   or a miss with the calibration time and the saved path. For an engine-mode
   serve this time falls inside `load_ms` of the `startup phase=infer_prepare`
   line ([logging_standard.md](logging_standard.md)).
9. **Cleanup.** The host does not manage this directory yet: `flashcli bundle
   clean`, flashserver clean, and disk accounting do not include it, and old
   entries are not pruned. Remove entries manually with
   `rm -rf ~/.flashcli/cache/calibration/<bundle name>/`. This location is an
   interim contract until the host prepare cache
   ([model_startup_speed_plan.md](plans/model_startup_speed_plan.md) §4.2)
   replaces it.
10. **Publishing.** Cache entries never ship in a bundle
    ([bundle_publish_standard.md](bundle_publish_standard.md) §2.5).

## 5. OpenAI integration (engine mode)

### 5.0 Shared conventions

- `model` may be any value; chat/completions/responses use `engine.model_id` in responses.
- Errors: `400` invalid request (unparsable body → `code: null`), `404` unknown resource,
  `429` + `Retry-After: 5` when the inference slot is busy, `500` inference error,
  `501` host-unimplemented or defensively missing engine method. The status code never
  changes the envelope: it is always the top-level `{"error": …}` object.
- SSE streams end with `data: [DONE]`.
- Unknown request fields are collected in `ChatRequest.extras` for the bundle.

### 5.1 `POST /v1/chat/completions`

| Input | Notes |
|-------|-------|
| `messages` | Required, non-empty; `role`, `content`, `tool_calls`, `tool_call_id`, `name` |
| `max_tokens` / `max_completion_tokens` | Default 256 |
| `temperature`, `top_p`, `top_k`, `stop` (string or array), `seed` | Mapped to `ChatRequest` |
| `stream` | SSE |
| `tools` | Function tools |
| `n` | ≥ 1; multiple choices for streaming and non-streaming |
| `tool_choice`, `response_format`, `logprobs`, penalties, `user` | Passed through `extras` |

Output (non-stream): `chat.completion` with `choices[{index, message, finish_reason}]`
and `usage`. `message` carries `content`, optional `reasoning_content`, `tool_calls`.

Output (stream): `chat.completion.chunk` events; first chunk carries `role`
(`reasoning_content`/`reasoning` when thinking is enabled, else `content`), then
delta events, a finish chunk (`usage` when provided), and `[DONE]`. `choices[].index`
distinguishes `n>1` choices.

### 5.2 `POST /v1/completions`

| Input | Notes |
|-------|-------|
| `prompt` | String or string array; empty string/array → `400` |
| `max_tokens`, `temperature`, `top_p`, `stop`, `seed`, `stream`, `n`, `echo` | Mapped |
| `logprobs`, `best_of`, `suffix` | Unsupported → `400` |

Output: `text_completion` / SSE text deltas. Choice count = prompts × `n`.

### 5.3 `POST /v1/responses`

| Input | Notes |
|-------|-------|
| `input` | String or item array |
| Items | `message` (`input_text`/`output_text`/`text`, `input_image`, `input_file`), `function_call`, `function_call_output`, `reasoning` |
| `input_file` | `file_data` base64 or inline UTF-8 text; `file_id` → `501` |
| `instructions` | System message |
| `max_output_tokens`, `temperature`, `top_p` | Mapped |
| `tools`, `tool_choice` | Function tools only; other types → `400` |
| `previous_response_id` | Replays stored conversation; unknown → `400` |
| `metadata`, `store` | Stored in memory; `store:false` disables retrieval |
| `text.format` | Mapped to `response_format` in extras |
| `reasoning`, `truncation`, `parallel_tool_calls` | Passed through extras |
| `background` | Async execution; with `stream` → `400` |

Output: `response` object with `status` (`completed`/`incomplete`), `output`
(`reasoning`/`message`/`function_call`), `output_text`, `usage`. Streaming emits
`response.created`, `in_progress`, output item/content part add/done,
`output_text.delta/done`, reasoning deltas, `function_call_arguments.done`,
`response.completed`/`failed`.

| Extra endpoint | Output |
|----------------|--------|
| `GET /v1/responses/{id}` | Stored response or `404` |
| `DELETE /v1/responses/{id}` | `{id, object:"response.deleted", deleted:true}` |
| `POST /v1/responses/{id}/cancel` | Cancels a running background response; completed/missing → `400`/`404` |

`finish_reason == "length"` produces `status:"incomplete"`.

### 5.4 `POST /v1/embeddings`

Input: `input` string / string[] / token array / token-array array; `dimensions`;
`encoding_format` `float` or `base64` (little-endian float32). Output: `list` with
`data[{object:"embedding", embedding, index}]`, `model`, `usage`. Mismatched
engine output count → `500`; a declared embeddings capability without `embed`
fails startup, with a defensive `501` if the method disappears at runtime.

### 5.5 `POST /v1/moderations`

Input: `input` string/string[]. Output: `id`, `model`, `results[]`, `usage`.

### 5.6 Audio

| Endpoint | Input | Output |
|----------|-------|--------|
| `POST /v1/audio/transcriptions` | multipart `file` (required), `model`, `language`, `prompt`, `response_format` (`json`/`text`/`srt`/`vtt`/`verbose_json`), `temperature`, `timestamp_granularities[]` | JSON/text/subtitle; `verbose_json` with `task:"transcribe"`, segments, words |
| `POST /v1/audio/translations` | Same multipart fields | Same, `verbose_json` uses `task:"translate"` |
| `POST /v1/audio/speech` | JSON `input` (required), `model`, `voice`, `response_format` (mp3/opus/aac/flac/wav/pcm), `speed`, `instructions` | Audio bytes with media type |

### 5.7 Images

| Endpoint | Input | Output |
|----------|-------|--------|
| `POST /v1/images/generations` | JSON `prompt` (required), `model`, `n`, `size`, `quality`, `style`, `response_format` | `{created, data:[{url|b64_json, revised_prompt?}], usage}` |
| `POST /v1/images/edits` | multipart `image` (required), `mask`, `prompt` (required), plus common fields | Same |
| `POST /v1/images/variations` | multipart `image` (required), plus common fields | Same |

`url` output is a `data:image/...;base64,...` URI.

### 5.8 Videos

| Endpoint | Input | Output |
|----------|-------|--------|
| `POST /v1/videos` | JSON or multipart: `prompt`, `model`, `seconds`, `size`, optional `input_reference` | job `{id, object:"video", status, created_at, ...}` |
| `GET /v1/videos` | `limit` 1–100 (default 20) | `{object:"list", data:[job], has_more}` |
| `GET /v1/videos/{id}` | — | job or `404` |
| `GET /v1/videos/{id}/content` | — | `video/mp4` bytes |
| `DELETE /v1/videos/{id}` | — | `{id, object:"video.deleted", deleted:bool}` |

### 5.8.1 Audio and music generation jobs

OpenAI has no text-to-audio or text-to-music API. `openai.audios` and
`openai.music` are **flashcli extensions** that reuse the OpenAI video job
shape (§5.8): create returns a job, the job is polled, the result is
downloaded from `/content`.

They are **host-owned extension job routes**: the host may own them only because
they have a uniform, model-agnostic request/job shape, declare no model-specific
fields or defaults, are capability-gated, use a reserved namespace, and are
marked as extensions in the OpenAPI contract. The qualification rule is in
[flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md)
§4.1. Category rules (rendering, job store, validation, output encoding) are in
[bundle_audio_standard.md](bundle_audio_standard.md) and
[bundle_music_standard.md](bundle_music_standard.md).

| Capability | Use for | Example models | Not for |
|---|---|---|---|
| `openai.audio.speech` | Text-to-speech: read `input` aloud with a `voice`; synchronous | TTS models | Sound effects, music |
| `openai.audios` | Text-to-audio: sound effects, ambience, foley, loops, general audio described by `prompt` | Stable Audio | Speech, songs with lyrics |
| `openai.music` | Text-to-music: songs and instrumentals from a style `prompt` and optional `lyrics` | MiniMax Music | Speech, short sound effects |

`/v1/audios` and `/v1/music` are distinct from the `/v1/audio/*` family
(transcriptions, translations, speech, and custom `/v1/audio/*` routes).

| Endpoint | Input | Output |
|----------|-------|--------|
| `POST /v1/audios` | JSON or multipart: `prompt`, `model`, `seconds`, `response_format`, optional `input_reference` file | job `{id, object:"audio", status, created_at, ...}` |
| `POST /v1/music` | JSON or multipart: `prompt`, `lyrics`, `instrumental`, `model`, `seconds`, `response_format`, optional `input_reference` file | job `{id, object:"music", status, created_at, ...}` |
| `GET /v1/audios`, `GET /v1/music` | `limit` 1–100 (default 20) | `{object:"list", data:[job], has_more}` |
| `GET /v1/{audios,music}/{id}` | — | job or `404` |
| `GET /v1/{audios,music}/{id}/content` | — | audio bytes with the bundle's media type |
| `DELETE /v1/{audios,music}/{id}` | — | `{id, object:"audio.deleted" or "music.deleted", deleted:bool}` |

How the host fills `AudioRequest` / `MusicRequest`
(`from flashcli_bundle.protocol import AudioRequest, MusicRequest, AudioContent`):

| Field | JSON body | multipart | Host validation |
|---|---|---|---|
| `prompt` | string; non-string → `400`; missing or `null` → `""` | form `prompt` | non-string → `400`; the bundle requires it |
| `model` | `body["model"]`; non-string → `400`; `null` → `""` | form `model` | opaque; `null` never becomes the string `"None"` |
| `seconds` | number | string → `float` | non-number or `<= 0` → `400` |
| `response_format` | string or `None` | form field | non-string → `400`; supported values are bundle-owned |
| `lyrics` (music) | string or `None` | form field | non-string → `400` |
| `instrumental` (music) | boolean or `None` | `true`/`false`/`1`/`0`/`yes`/`no`/`on`/`off` | other values → `400` |
| `input_reference` | **always `None`**; a JSON value arrives in `extras` | uploaded file part → `bytes` | none |
| `extras` | every other non-null key, original JSON types | every other non-file part, as `str` | none |

Everything else — required `prompt` (or `prompt`/`lyrics` for music),
supported durations and formats, unknown `extras` — is validated by the bundle
with `HTTPException(400|413)` before a job exists.

Job and content rules (shared with videos unless stated):

- create runs behind the inference gate; list/get/download/delete do not.
- The host defaults `object` (`"audio"` / `"music"`), `status` (`"queued"`),
  and `created_at` on create and list items, and `object` on get. A create
  result without `id` is a `500`.
- `KeyError` from get/download/delete → `404`; other exceptions → `500` with
  the fixed message.
- `download_*` returns `AudioContent(data, media_type)`; the host sends
  `data` with that media type. An empty `media_type` is a `500`; returning
  plain `bytes` is tolerated and sent as `application/octet-stream`. Unlike
  videos there is no fixed container.
- Unlike videos, `seconds` in `AudioRequest`/`MusicRequest` is a float.

### 5.9 `WS /v1/realtime`

If the bundle implements `realtime_session(websocket, model)`, it owns the full
event protocol; the host only accepts, selects the model, gates the capability,
and forwards errors.

Without a handler the host serves a text state machine:

| Direction | Events |
|-----------|--------|
| Client → server | `session.update`, `conversation.item.create/delete/truncate`, `input_audio_buffer.append/commit/clear`, `response.create`, `response.cancel` |
| Server → client | `session.created/updated`, `conversation.item.created/deleted/truncated`, `input_audio_buffer.committed/cleared`, `response.created`, `response.output_item.added/done`, `response.content_part.added/done`, `response.output_text.delta/done`, `response.function_call_arguments.done`, `response.done`, `error` |

`session.update` accepts known fields only (`id`/`object`/`model` immutable).
`response.create` accepts `response` overrides (`instructions`, `tools`,
`tool_choice`, `temperature`, `max_output_tokens`). Audio appends are buffered;
`commit` creates an input item and transcribes via `transcribe` when available.

### 5.10 Models

`GET /v1/models` and `GET /v1/models/{id}` are always available in engine mode.
They return the OpenAI shape by default and the Anthropic shape when
`anthropic-version` is present and `anthropic.models` is declared. Unknown id →
`404` (`model_not_found` / `not_found_error`).

## 6. Anthropic integration (engine mode)

### 6.1 `POST /v1/messages`

| Input | Notes |
|-------|-------|
| `messages` | Required, non-empty |
| Blocks | `text` (`cache_control` preserved), `image` (base64/url, `cache_control`), `tool_use`, `tool_result` (text/image/`is_error`/`cache_control`), `thinking`/`redacted_thinking`, `document` |
| `system` | String or blocks; `cache_control` preserved |
| `max_tokens`, `temperature`, `top_p`, `top_k`, `stop_sequences` | Mapped |
| `stream` | SSE |
| `tools` | `{name, description, input_schema}` → OpenAI function |
| `tool_choice` | `auto`→`auto`, `any`→`required`, `none`→`none`, `tool`→function object |
| `thinking` | `anthropic_thinking` in extras; `enable_thinking` derived from `type != "disabled"` |
| `metadata` etc. | Extras |

Output (non-stream): `message` with `content` blocks `thinking`/`text`/`tool_use`,
`stop_reason` (`end_turn`, `max_tokens`, `tool_use`, `stop_sequence`, `refusal`),
`usage{input_tokens, output_tokens}`.

Output (stream): SSE `message_start`, `content_block_start`, `content_block_delta`
(`thinking_delta`/`text_delta`/`input_json_delta`), `content_block_stop`,
`message_delta`, `message_stop`, `error`.

`tool_result` images are kept as image parts; `cache_control` is preserved on
system, text, image, and tool-result parts.

### 6.2 `POST /v1/messages/count_tokens`

Same validation as messages. Output `{input_tokens:int}`. A declared
`anthropic.count_tokens` capability without `count_tokens` fails startup;
counter error → `500`, with a defensive `501` if the method disappears at
runtime.

### 6.3 Models

`GET /v1/models` supports `limit` (1–1000) and `before_id`/`after_id`; a
single-model host returns an empty page for any cursor. `GET /v1/models/{id}`
returns the Anthropic shape with `anthropic-version`.

## 7. Shared translation rules (engine mode)

| Area | Rule |
|------|------|
| `extras` | `tool_choice`, `response_format`, penalties, `user`, Responses control fields, Anthropic thinking parameters are forwarded to the bundle |
| `tool_choice` | Anthropic normalized to OpenAI form |
| Multimodal | Anthropic image blocks → image URL parts; tool-result images preserved |
| Reasoning | `reasoning_content` on results; `thinking` blocks / `reasoning` items on output |
| `n > 1` | Chat and completions support streaming and non-streaming; usage merged |
| Usage | Chat/responses derive from engine usage; missing keys default to 0 |
| Busy | `serve.concurrency` inference slots; `429` (`rate_limit_error`) with `Retry-After: 5` (`rate_limit_exceeded` on wait timeout, `queue_full` when the bounded queue is full) |

## 8. Compatibility and gating (engine mode)

- Legacy manifests without `serve.capabilities` keep only `openai.chat`.
- `[]` keeps only health/models; no inference routes.
- A standard path overridden by `register_routes` keeps its standard gating class.
- A custom path is gated only when `register_routes` declares it (see §1.3); undeclared custom paths are bundle-owned.
- Unknown capability IDs fail validation.
- Script and native serve entries do not use this gating model; they own their
  own endpoints.

## 9. Validation and acceptance (engine mode)

```bash
flashcli bundle validate <bundle-or-dist>
pytest tests/unit/serve/test_serve_protocol_matrix.py tests/unit/serve/test_serve_realtime.py tests/unit/serve/test_serve_concurrency.py tests/unit/serve/test_serve_gate_queue.py tests/unit/serve/test_serve_audio_music_jobs.py

# Real bundle acceptance: builds llm/code/anthropic/asr/tts/audio/image/video/audiogen/legacy fixtures,
# starts each through flashcli-bundle.infer serve, and exercises real sockets.
bash scripts/test.sh pr
```

`flashcli bundle validate` is a static manifest/file check: capability IDs,
duplicates, concurrency value, and entry module existence. When a Python
interpreter is available (no venv required), it also performs a best-effort AST
check of directly defined `ServeEngine` classes against the declared capability
methods, including async gated methods when `concurrency > 1`. Imported,
inherited, or dynamic classes and missing Python interpreters are skipped;
`flashcli serve` and `flashserver` remain authoritative. A bundle that declares
a capability without implementing its methods fails `bundle validate` when the
class is directly visible, and always fails serve startup. Use
`--skip-static-serve` to skip the AST check; set `FLASHCLI_PYTHON` to choose the
interpreter.

Before publishing, run the published tree through `flashcli serve` and verify
non-streaming + streaming chat, tools and `tool_choice`, Anthropic messages and
streaming events, `count_tokens`, and every declared non-chat capability.

## 10. Known limitations

These apply to the **engine-mode host surface**; script/native serve can
implement anything in the bundle.

| Area | Limitation |
|------|------------|
| Chat | `logprobs`/`response_format` forwarded, not produced/enforced |
| Completions | `logprobs`/`best_of`/`suffix` rejected |
| Responses | `file_id`/non-text files unsupported; no input_items/input_tokens/include; no built-in tools; background is in-memory |
| Audio | No streaming transcription/chunking; no streaming speech |
| Images | No stream/background/output format controls |
| Videos | No remix or cursor pagination |
| Audios / music | No cancel, streaming, or cursor pagination; flashcli extensions with no OpenAI SDK resource |
| Realtime | Text state machine; no TTS/VAD/audio output; reasoning not emitted |
| Anthropic | No batches/files/MCP/container/context_management/output_config; `disable_parallel_tool_use` dropped |
| Platform APIs | OpenAI Batch/Files/Fine-tuning/Assistants/Vector Stores are out of scope |
| Auth/limits | Local single-user CLI; intentionally omitted |
| Serve forms | Native `native-exec` stdio and `native-abi` serve are not implemented |
| Concurrency | `serve.concurrency > 1` requires async gated methods; sync gated methods are rejected |

## Related docs

- [bundle_publish_standard.md](bundle_publish_standard.md) — manifest, layout, publishing
- [bundle_execution_abi.md](bundle_execution_abi.md) — entry kinds and native serve behavior
- [module_layers.md](module_layers.md) — host/infer/protocol ownership
- [bundle_builder_guide.md](bundle_builder_guide.md) — build and release
