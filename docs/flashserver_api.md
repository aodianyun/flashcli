# flashserver External HTTP API (OpenAI Compatible)

**English** · [简体中文](flashserver_api.zh-CN.md)

> Applies to version `1.2.5.20261224` > Audience: applications, SDKs, desktop clients, and operators that call flashserver over HTTP. > Authoritative contract: [`go/internal/server/openapi.yaml`](../go/internal/server/openapi.yaml). The running service serves that file at `/openapi.yaml` and renders it with the embedded Swagger UI at `/docs`; `info.version` always matches the running flashserver version.

This document consolidates **every public HTTP surface** of flashserver:

- OpenAI / Anthropic compatible inference gateway: `/v1/*`
- Management API: `/api/v1/*`
- Standard image/video/audio generation including the `openai.audios` and `openai.music` extension job APIs, plus five specialized category surfaces: ASR, TTS, audio separation, video erase, OCR
- Model selection, scheduling, errors, limits, and lifecycle behavior

It is written for callers. Bundle internals, manifests, packaging, and publishing rules live in the category standards.

---

## Contents

1. [Overview](#1-overview)
2. [Quick start](#2-quick-start)
3. [Common conventions](#3-common-conventions)
4. [OpenAI-compatible gateway `/v1`](#4-openai-compatible-gateway-v1)
5. [Model scheduling and lifecycle](#5-model-scheduling-and-lifecycle)
6. [Category interfaces](#6-category-interfaces)
   - [6.1 ASR](#61-asr)
   - [6.2 TTS](#62-tts)
   - [6.3 Audio separation](#63-audio-separation)
   - [6.4 Video erase](#64-video-erase)
   - [6.5 OCR](#65-ocr)
7. [Management API `/api/v1`](#7-management-api-apiv1)
8. [Error reference](#8-error-reference)
9. [Client examples](#9-client-examples)
10. [Limits and known constraints](#10-limits-and-known-constraints)
11. [Related docs](#11-related-docs)

---

## 1. Overview

flashserver is a local, single-user model scheduler daemon. The **default API base URL** is:

```text
http://127.0.0.1:8790/v1
```

The management API shares the same host and port under `http://127.0.0.1:8790/api/v1`. The Windows installer may choose a different port; it is recorded in `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`.

Two namespaces share the port:

| Namespace | Purpose | Callers |
|---|---|---|
| `/v1/*` | **OpenAI-compatible inference gateway** | Applications, OpenAI/Anthropic SDKs, desktop inference |
| `/api/v1/*` | **Management API** | Desktop, operator scripts, console |

Key boundaries:

- Applications and the desktop **call only `/v1/*` for inference**. They never start, stop, load, or unload a model, and never receive child serve endpoints.
- preload/unload are **disk operations**; resident start/stop is internal scheduling.
- Standard `/v1/*` routes are gated by the model's declared `capabilities`; every other `/v1/*` path is a bundle-owned custom route.
- `device_id` is internal to flashserver and **never appears in inference requests or responses**. Only the loopback-only `GET /api/v1/device-info` returns it for the local desktop diagnostics dialog.

### 1.1 Authentication

Authentication is off by default: without `--management-auth` or a static `token`, anyone who can reach `addr` can call every API. When `addr` is bound to `0.0.0.0`, that includes other devices on the LAN.

**Management API (`/api/v1/*`)** requires a login session when the daemon runs with `--management-auth` (config `management_auth: true`). The desktop client does not log in yet, so it cannot use a daemon with this option on. There is exactly one account, stored in SQLite at `$FLASHCLI_HOME/flashserver/auth.db`; the first login is `admin` / `888888`. Accounts cannot be added or deleted; only the password can change.

1. Log in with `POST /api/v1/auth/login`, sending `md5(password)` as 32 hex characters (never the plaintext):

   ```bash
   curl -X POST http://127.0.0.1:8790/api/v1/auth/login \
     -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"21218cca77804d2ba1922c33e0151105"}'
   # {"token":"<token>","token_type":"Bearer","expires_at":"...","expires_in":86400,"username":"admin"}
   ```

2. Send the token on every other `/api/v1/*` call:

   ```http
   Authorization: Bearer <token>
   ```

or `X-Flashcli-Token: <token>`. Browsers may pass `?token=<token>` on the `/api/v1/ws` WebSocket handshake only.

- Tokens are valid for 24 hours. A missing token returns `403 auth_required`; an invalid, revoked, or expired token returns `403 invalid_token`. This applies to every caller, local loopback included.
- The server stores the password as PBKDF2-SHA256 of the client md5 digest with a random per-account salt, and stores only SHA-256 hashes of session tokens.

| Method | Path | Notes |
|---|---|---|
| `POST` | `/api/v1/auth/login` | `{username, password: md5hex}` → `{token, token_type, expires_at, expires_in, username}`; `400 invalid_password_format`, `401 invalid_credentials` |
| `POST` | `/api/v1/auth/logout` | Revoke the current token |
| `GET` | `/api/v1/auth/account` | `{username, created_at, password_changed_at?, default_password}` |
| `PUT` | `/api/v1/auth/password` | `{old_password: md5hex, new_password: md5hex}`; revokes all other sessions; wrong old password → `400 invalid_old_password` |
| `GET` | `/api/v1/auth/logins?limit=50&offset=0` | Login history newest first: `{id, time, username, success, reason?, remote_addr, user_agent, expires_at?}` |

Every login attempt (success or failure) is recorded with its time, peer address, and user agent.

**AI gateway (`/v1/*`)** does not need a login session. If the daemon configuration sets a static `token`, `/v1/*` requires it as `Authorization: Bearer <token>` or `X-Flashcli-Token` (otherwise `401`); the static token is also accepted on `/api/v1/*`.

Exempt paths:

```text
/health
/
/docs
/ui/*
/console/*
/openapi.yaml
POST /api/v1/auth/login
```

---

## 2. Quick start

The default base URL is `http://127.0.0.1:8790/v1`; OpenAI-compatible SDKs use it as `base_url`.

```bash
# 1) List available models
curl http://127.0.0.1:8790/v1/models

# 2) Chat (the scheduler preloads and starts the resident automatically)
curl http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Hello"}]
  }'

# 3) ASR (multipart; model is a form field)
curl http://127.0.0.1:8790/v1/audio/transcriptions \
  -F model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B \
  -F file=@speech.wav \
  -F response_format=verbose_json

# 4) TTS (JSON)
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "k2-fsa/OmniVoice",
    "input": "Hello, world",
    "reference_audio": "/data/ref.wav",
    "reference_text": "Hello",
    "language": "en",
    "response_format": "wav"
  }' --output out.wav

# 5) OCR (custom route; select the model with ?model= or body model)
curl 'http://127.0.0.1:8790/v1/ocr?model=baidu/PP-OCRv6' \
  -H 'Content-Type: application/json' \
  -d '{"image": "/data/pages/page.png"}'

# 6) Audio separation (custom route)
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -F 'file=@input.wav' \
  -F 'output_directory=/data/output/'

# 7) Video erase (custom route; asynchronous job)
curl 'http://127.0.0.1:8790/v1/video/erase?model=zibojia/minimax-remover' \
  -H 'Content-Type: application/json' \
  -d '{"video": "data:video/mp4;base64,...", "mask": "data:image/png;base64,...", "async": true}'
```

On the first request for a missing model, flashserver returns `503 model_preparing` and preloads in the background; retry after `Retry-After`.

---

## 3. Common conventions

### 3.1 Model identifiers

`model` is always a FlashHub **`namespace/model`** id, optionally pinned to a version:

| Form | Example | Meaning |
|---|---|---|
| `namespace/model` | `thinkingmachines/Inkling-2-Mini` | Latest version; local cache first, otherwise resolved through the FlashHub catalog |
| `namespace/model:version` | `Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B:1.0.0` | Exact version |

Rules:

- **Not supported:** short names without a namespace, user-defined aliases, an explicit `latest`, and internal bundle refs (`flashcli-bundle/<name>:<version>` or a repository-style `owner/name:version`). Bundle refs are cache/routing keys and are rejected with `400 invalid_model`.
- A versionless id means the latest version; a versioned id is exact. flashserver resolves the id to one concrete bundle ref internally; callers never provide or need it.
- Resolution is local-first: the device-scoped alias cache and then the current device's cached bundle markers (versioned id exact, versionless id latest cached version) are checked before the FlashHub catalog; only a real miss or explicit resync asks FlashHub. Device-report failure, an unbound device, or a catalog outage does not block a locally cached model.
- The only public surface for a resolved bundle ref is the `bundle_ref` display/diagnostics field on `GET /api/v1/models` and the `/api/v1/ws` `models` snapshot; it is never returned by the gateway.
- A body/form `model` and a `?model=` query may both be present, but they **must match**, otherwise `400 model_conflict`.
- The response `model` field echoes the requested value.
- When a model has multiple publishes, send `X-Flashcli-Repo: <owner/name>` and `X-Flashcli-Version: <version>` to choose. `repo` is an optional advanced resolution hint, never part of the model identity or cache key.

### 3.2 Where each request shape reads `model`

| Request | `model` location |
|---|---|
| `POST /v1/chat/completions`, `/completions`, `/responses`, `/embeddings`, `/moderations`, `/audio/speech`, `/images/generations`, `/messages`, `/messages/count_tokens` | JSON body `model` |
| `POST /v1/audio/transcriptions`, `/audio/translations`, `/images/edits`, `/images/variations`, `/videos`, `/audios`, `/music` | multipart form field `model`; `/videos`, `/audios`, and `/music` also accept a JSON body `model` |
| `WS /v1/realtime` | `?model=<model>` |
| `GET /v1/videos`, `GET/DELETE /v1/videos/{id}`, `GET /v1/videos/{id}/content` | `?model=<model>` |
| `GET /v1/audios`, `GET/DELETE /v1/audios/{id}`, `GET /v1/audios/{id}/content` | `?model=<model>` |
| `GET /v1/music`, `GET/DELETE /v1/music/{id}`, `GET /v1/music/{id}/content` | `?model=<model>` |
| `GET/DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` | `?model=<model>` |
| Custom `/v1/*` JSON/multipart | body/form `model`; use `?model=` when the body intentionally omits it |
| Custom `/v1/*` GET/DELETE/HEAD/other body | `?model=<model>` |
| `GET /v1/models`, `GET /v1/models/{id}` | no model selection; list/detail only |

### 3.3 Headers

| Header | Direction | Meaning |
|---|---|---|
| `Authorization: Bearer <token>` | request | Management session token, or the static gateway token |
| `X-Flashcli-Token: <token>` | request | Alternative token form |
| `X-Flashcli-Repo: <owner/name>` | request | Pin the repository when `namespace/model` has multiple publishes |
| `X-Flashcli-Version: <version>` | request | Pin the version |
| `anthropic-version` | request | Return the Anthropic shape from `GET /v1/models` and `GET /v1/models/{id}` |
| `X-Flashcli-Preload-Job` | response | Background preload job id on `503 model_preparing` |
| `Retry-After` | response | Suggested retry delay in integer seconds (never 0) |
| `Allow` | response | Allowed methods on `405` |

### 3.4 Body size limits

| Type | Limit | Behavior |
|---|---|---|
| Gateway JSON request/response body | 32 MiB | Excess returns `413 request_too_large` |
| Gateway multipart upload | 256 MiB default | Controlled by `max_upload_bytes` |

### 3.5 Streaming (SSE)

- `Content-Type: text/event-stream`.
- Each event is one `data: <json>` line followed by a blank line.
- OpenAI Chat Completions and Completions streams end with `data: [DONE]`; Responses streams end with `response.completed` or `response.failed`.
- Anthropic Messages streams end with a `message_stop` event.
- The gateway forwards SSE unchanged and rewrites a string `model` field to the requested value. JSON responses above 32 MiB are streamed unchanged without buffering or rewriting.

### 3.6 Error shape

Gateway scheduling/validation errors use the OpenAI shape:

```json
{
  "error": {
    "message": "model is being preloaded",
    "type": "server_busy",
    "param": null,
    "code": "model_preparing",
    "model": "thinkingmachines/Inkling-2-Mini",
    "job_id": "job_..."
  }
}
```

| Field | Meaning |
|---|---|
| `message` | Human-readable message |
| `type` | `invalid_request_error` / `server_busy` / `server_error`, etc. |
| `param` | Always `null` on gateway-written errors: the gateway never points at one field |
| `code` | Machine-readable code; `null` when the body cannot be parsed (OpenAI's shape) |
| `model` | The request's model value (may be omitted) |
| `job_id` | Background job id (may appear with `model_preparing`) |

Bundle-owned custom routes (ASR/TTS/OCR/audio separation/video erase) produce their own error bodies; they follow their category standard's OpenAI-shaped structure and may include `param`, `details`, etc.

Management API errors are usually a string:

```json
{"error": "targets is required"}
```

A busy/admission conflict (`409`) uses a structured envelope:

```json
{"error": {"message": "...", "type": "conflict", "code": "model_busy", "model": "..."}}
```

### 3.7 Standard vs. custom routes

- **Standard routes**: OpenAI/Anthropic inference routes plus model list/detail. Inference routes are capability-gated; model list/detail are host-owned and always available. An undeclared capability on an inference route returns `400 unsupported_capability`.
- **Custom routes**: any other `/v1/*` path, owned by the bundle's `register_routes(app)`. The gateway does **not** capability-gate them; it selects the model, manages lifecycle, takes a lease, and forwards the request unchanged.
- **Gated custom routes**: `register_routes` may return `(method, path)` or `(method, path, hold)` tuples to declare inference routes. The serve host then holds the inference slot for the request (`hold=request`) or for the whole job (`hold=job`). Undeclared custom routes are bundle-owned and are not gated. Standard paths overridden by `register_routes` keep their standard gating class automatically.
- Reserved prefixes: `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, and `/v1/music/*`. Unknown paths under them are never forwarded as custom routes; a wrong method returns `405` + `Allow`, a malformed path returns `404`.
- Custom WebSocket routes are not supported; use `/v1/realtime`.

---

## 4. OpenAI-compatible gateway `/v1`

### 4.0 Route index

| Method | Path | Capability | Notes |
|---|---|---|---|
| `GET` | `/v1/models` | — | Model list |
| `GET` | `/v1/models/{id}` | — | Model detail |
| `POST` | `/v1/chat/completions` | `openai.chat` | Chat Completions |
| `POST` | `/v1/completions` | `openai.completions` | Legacy text completion |
| `POST` | `/v1/responses` | `openai.responses` | Responses API |
| `GET` | `/v1/responses/{id}` | `openai.responses` | Read a stored response (`?model=`) |
| `DELETE` | `/v1/responses/{id}` | `openai.responses` | Delete a stored response (`?model=`) |
| `POST` | `/v1/responses/{id}/cancel` | `openai.responses` | Cancel a background response (`?model=`) |
| `POST` | `/v1/embeddings` | `openai.embeddings` | Embeddings |
| `POST` | `/v1/moderations` | `openai.moderations` | Moderations |
| `POST` | `/v1/audio/transcriptions` | `openai.audio.transcriptions` | ASR (multipart) |
| `POST` | `/v1/audio/translations` | `openai.audio.translations` | Speech translation (multipart) |
| `POST` | `/v1/audio/speech` | `openai.audio.speech` | TTS |
| `POST` | `/v1/images/generations` | `openai.images.generations` | Image generation |
| `POST` | `/v1/images/edits` | `openai.images.edits` | Image edit (multipart) |
| `POST` | `/v1/images/variations` | `openai.images.variations` | Image variation (multipart) |
| `POST` | `/v1/videos` | `openai.videos` | Video generation (JSON or multipart) |
| `GET` | `/v1/videos` | `openai.videos` | Video job list (`?model=`) |
| `GET` | `/v1/videos/{id}` | `openai.videos` | Video job detail (`?model=`) |
| `DELETE` | `/v1/videos/{id}` | `openai.videos` | Delete a video job (`?model=`) |
| `GET` | `/v1/videos/{id}/content` | `openai.videos` | Download video bytes (`?model=`) |
| `POST` | `/v1/audios` | `openai.audios` | Text-to-audio job (JSON or multipart) |
| `GET` | `/v1/audios` | `openai.audios` | Audio job list (`?model=`) |
| `GET` | `/v1/audios/{id}` | `openai.audios` | Audio job detail (`?model=`) |
| `DELETE` | `/v1/audios/{id}` | `openai.audios` | Delete an audio job (`?model=`) |
| `GET` | `/v1/audios/{id}/content` | `openai.audios` | Download audio bytes (`?model=`) |
| `POST` | `/v1/music` | `openai.music` | Text-to-music job (JSON or multipart) |
| `GET` | `/v1/music` | `openai.music` | Music job list (`?model=`) |
| `GET` | `/v1/music/{id}` | `openai.music` | Music job detail (`?model=`) |
| `DELETE` | `/v1/music/{id}` | `openai.music` | Delete a music job (`?model=`) |
| `GET` | `/v1/music/{id}/content` | `openai.music` | Download music bytes (`?model=`) |
| `POST` | `/v1/messages` | `anthropic.messages` | Anthropic Messages |
| `POST` | `/v1/messages/count_tokens` | `anthropic.count_tokens` | Anthropic token count |
| `WS` | `/v1/realtime` | `openai.realtime` | Realtime session (`?model=`) |
| `*` | `/v1/<custom-path>` | — | Bundle custom route |

Every standard inference route requires an explicit `model` (a FlashHub `namespace/model` id); the gateway never infers one from the route or from the current resident. `GET /v1/models` and `GET /v1/models/{id}` take no model selector.

`/v1/audios*` and `/v1/music*` are flashcli extensions, not OpenAI endpoints. They are host-owned generic extension job APIs: the qualification rule is in [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §4.1, and the OpenAPI contract marks their paths with `x-flashcli-extension: true`.

---

### 4.1 Models

#### `GET /v1/models`

OpenAI list shape:

```json
{
  "object": "list",
  "data": [
    {
      "id": "thinkingmachines/Inkling-2-Mini",
      "object": "model",
      "created": 1760000000,
      "owned_by": "flashcli",
      "capabilities": ["openai.chat", "openai.responses"]
    }
  ]
}
```

- The list is the FlashHub `/models` catalog (filtered by flashserver's internal `device_id`) plus locally preloaded/resident model ids.
- When FlashHub reports the device as unbound (`organization_id: 0`), the catalog contributes no entries; local preloaded/resident model ids are still listed, with no public-catalog fallback.
- `capabilities` is omitted when the model declares none; otherwise it is a non-empty array of host-owned capabilities. Use `GET /api/v1/models` to distinguish `null` (script/native or unknown) from `[]` (host inference routes disabled).

With an `anthropic-version` header:

```json
{
  "data": [
    {
      "type": "model",
      "id": "thinkingmachines/Inkling-2-Mini",
      "display_name": "thinkingmachines/Inkling-2-Mini",
      "created_at": "2026-11-30T10:00:00Z"
    }
  ],
  "has_more": false,
  "first_id": "thinkingmachines/Inkling-2-Mini",
  "last_id": "thinkingmachines/Inkling-2-Mini"
}
```

Anthropic lists support `limit` (1–1000, default 20), `before_id`, and `after_id`.

#### `GET /v1/models/{id}`

- `id` may URL-encode slashes.
- Returns the OpenAI object by default; with `anthropic-version`, the Anthropic object.
- Unknown → `404 model_not_found` (Anthropic: `404 not_found_error`).

---

### 4.2 `POST /v1/chat/completions`

Capability: `openai.chat`.

#### Request fields

| Field | Type | Required | Default | Notes |
|---|---|---|---|---|
| `model` | string | yes | — | Model identifier |
| `messages` | array | yes | — | Non-empty; elements support `role`, `content`, `tool_calls`, `tool_call_id`, `name` |
| `max_tokens` / `max_completion_tokens` | integer | no | 256 | Maximum generated tokens |
| `temperature` | number | no | 0 | Sampling temperature |
| `top_p` | number | no | 1 | Nucleus sampling |
| `top_k` | integer | no | 0 | Top-k sampling (extension) |
| `stop` | string / array | no | — | Stop sequences |
| `seed` | integer | no | — | Random seed |
| `stream` | boolean | no | false | SSE streaming |
| `tools` | array | no | — | Function tools |
| `functions` | array | no | — | Legacy OpenAI functions (mapped to tools) |
| `tool_choice` | string / object | no | — | Tool choice policy |
| `parallel_tool_calls` | boolean | no | — | Allow parallel function calls |
| `reasoning_effort` | string | no | — | Reasoning effort hint |
| `stream_options` | object | no | — | `include_usage` adds usage to the final SSE chunk |
| `n` | integer | no | 1 | Number of choices, ≥ 1 |
| `response_format` | object | no | — | Passed through to the bundle; not enforced |
| `logprobs` | boolean | no | — | Passed through; not guaranteed |
| `presence_penalty` / `frequency_penalty` | number | no | — | Passed through |
| `user` | string | no | — | Passed through |

Unknown fields land in `ChatRequest.extras` for the bundle.

#### Non-streaming response

```json
{
  "id": "chatcmpl-...",
  "object": "chat.completion",
  "created": 1760000000,
  "model": "thinkingmachines/Inkling-2-Mini",
  "choices": [
    {
      "index": 0,
      "message": {
        "role": "assistant",
        "content": "Hello!",
        "reasoning_content": "...",
        "tool_calls": []
      },
      "finish_reason": "stop"
    }
  ],
  "usage": {
    "prompt_tokens": 12,
    "completion_tokens": 8,
    "total_tokens": 20
  }
}
```

- `content` may be `null` for a pure tool call.
- `reasoning_content` appears when thinking is enabled and supported; `<think>` tags never leak into the answer.
- `tool_calls` uses the OpenAI shape.

#### Streaming

- Event type: `chat.completion.chunk`.
- The first chunk carries `role` (and `reasoning_content`/`reasoning` or `content`).
- Delta chunks follow; a finish chunk (possibly with `usage`) ends the stream, then `data: [DONE]`.
- With `n > 1`, `choices[].index` distinguishes choices.

#### Example

```bash
curl http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Explain FlashRT in one sentence"}],
    "max_tokens": 256,
    "stream": false
  }'
```

---

### 4.3 `POST /v1/completions`

Capability: `openai.completions`.

| Field | Notes |
|---|---|
| `prompt` | String or string array; empty string/array → `400` |
| `max_tokens`, `temperature`, `top_p`, `stop`, `seed`, `stream`, `n`, `echo` | Mapped to the engine |
| `logprobs`, `best_of`, `suffix` | Unsupported → `400` |

Output is `text_completion` or SSE text deltas; choice count = prompts × `n`.

---

### 4.4 `POST /v1/responses`

Capability: `openai.responses`.

#### Request fields

| Field | Notes |
|---|---|
| `input` | String or item array |
| items | `message` (`input_text`/`output_text`/`text`, `input_image`, `input_file`), `function_call`, `function_call_output`, `reasoning` |
| `input_file` | `file_data` supports base64 or inline UTF-8 text; `file_id` → `501` |
| `instructions` | System message |
| `max_output_tokens`, `temperature`, `top_p` | Mapped |
| `tools`, `tool_choice` | Function tools only; other types → `400` |
| `previous_response_id` | Replays a stored conversation; unknown → `400` |
| `metadata`, `store` | In-memory storage; `store:false` disables retrieval |
| `text.format` | Mapped to `response_format` in extras |
| `reasoning`, `truncation`, `parallel_tool_calls` | Passed through to the bundle |
| `background` | Async execution; with `stream` → `400` |

#### Response

A standard `response` object:

- `status`: `completed` / `incomplete`
- `output`: `reasoning` / `message` / `function_call`
- `output_text`
- `usage`

Streaming events:

```text
response.created
response.in_progress
response.output_item.added
response.content_part.added
response.reasoning_summary_text.delta
response.reasoning_summary_text.done
response.output_text.delta
response.output_text.done
response.content_part.done
response.output_item.done
response.function_call_arguments.done
response.completed / response.failed
```

`finish_reason == "length"` produces `status: "incomplete"`.

#### Background response subroutes

| Method | Path | Notes |
|---|---|---|
| `GET` | `/v1/responses/{id}?model=<model>` | Read a stored response; unknown → `404` |
| `DELETE` | `/v1/responses/{id}?model=<model>` | Returns `{id, object:"response.deleted", deleted:true}` |
| `POST` | `/v1/responses/{id}/cancel?model=<model>` | Cancel a running background response; completed/missing → `400`/`404` |

---

### 4.5 `POST /v1/embeddings`

Capability: `openai.embeddings`.

| Field | Notes |
|---|---|
| `input` | String / string[] / token array / array of token arrays |
| `dimensions` | Output dimension |
| `encoding_format` | `float` or `base64` (little-endian float32) |

Response:

```json
{
  "object": "list",
  "data": [{"object": "embedding", "embedding": [0.1, 0.2], "index": 0}],
  "model": "acme/embedding-model",
  "usage": {"prompt_tokens": 5, "total_tokens": 5}
}
```

Mismatched engine output count → `500`.

---

### 4.6 `POST /v1/moderations`

Capability: `openai.moderations`.

| Field | Notes |
|---|---|
| `input` | String or string[] |

Response: `id`, `model`, `results[]`, `usage`.

---

### 4.7 Audio (generic OpenAI routes)

> ASR/TTS extensions are in [6.1](#61-asr) and [6.2](#62-tts). This section is the host-provided standard OpenAI subset.

#### `POST /v1/audio/transcriptions`

Capability: `openai.audio.transcriptions`. `Content-Type: multipart/form-data`.

| Field | Required | Notes |
|---|---|---|
| `file` | yes | Audio file |
| `model` | yes | Model identifier (form field) |
| `language` | no | Language hint |
| `prompt` | no | Context/terminology hint |
| `response_format` | no | `json` / `text` / `srt` / `vtt` / `verbose_json` |
| `temperature` | no | Sampling temperature |
| `timestamp_granularities[]` | no | `word` / `segment` |

Output:

- `json`: `{"text": "..."}`
- `text`: plain text
- `srt` / `vtt`: subtitles
- `verbose_json`: `task:"transcribe"`, segments, words

#### `POST /v1/audio/translations`

Capability: `openai.audio.translations`. Same fields as transcriptions; `verbose_json` uses `task:"translate"`.

#### `POST /v1/audio/speech`

Capability: `openai.audio.speech`. JSON body.

| Field | Required | Notes |
|---|---|---|
| `input` | yes | Text to synthesize |
| `model` | yes | Model identifier |
| `voice` | no | Voice (default `alloy`; bundle may ignore) |
| `response_format` | no | `mp3` (default) / `opus` / `aac` / `flac` / `wav` / `pcm` |
| `speed` | no | 0.25–4.0 (default `1.0`) |
| `instructions` | no | Style instruction (bundle may ignore) |

Output: audio bytes with the corresponding media type. TTS extensions are in [6.2](#62-tts).

---

### 4.8 Images

All three routes are host-owned and capability-gated. Bundles implement `ServeEngine.generate_images()` and must not register `/v1/images*` routes.

| Method | Path | Body | Capability |
|---|---|---|---|
| `POST` | `/v1/images/generations` | JSON | `openai.images.generations` |
| `POST` | `/v1/images/edits` | multipart | `openai.images.edits` |
| `POST` | `/v1/images/variations` | multipart | `openai.images.variations` |

#### Request fields

| Field | Required | Default | Notes |
|---|---|---|---|
| `prompt` | yes for `generations`/`edits`; must be empty for `variations` unless the bundle documents text-guided variations | — | ≤ 4000 characters |
| `model` | yes | — | FlashHub `namespace/model` id (opaque to the bundle) |
| `n` | no | `1` | 1 ≤ `n` ≤ bundle `MAX_N` |
| `size` | no | `1024x1024` | `auto` or `<width>x<height>` from the bundle's supported sizes; every bundle supports `1024x1024` |
| `quality` | no | `auto` | `auto` / `low` / `medium` / `high`; DALL·E `standard` → `medium`, `hd` → `high` |
| `style` | no | — | Only `null`, unless the bundle documents styles |
| `response_format` | no | `url` | `url` / `b64_json` |
| `image` / `image[]` | `edits`/`variations` yes | — | Multipart file parts, in order |
| `mask` | no | — | Multipart file; PNG with alpha, transparent pixels are repainted; `edits` only |

Standard extension keys in `extras`: `negative_prompt`, `seed`, `num_inference_steps`, `guidance_scale`, `strength` (`edits` only), `output_format` (`png`/`jpeg`/`webp`), `output_compression`, `user`. Unknown keys return `400 unsupported parameter: <key>`. `null` values count as omitted.

Response:

```json
{
  "created": 1760000000,
  "data": [{"url": "data:image/png;base64,...", "revised_prompt": "..."}],
  "usage": {}
}
```

`url` is a `data:image/...;base64,...` URI; `b64_json` carries the same bytes without the data-URI prefix. `data` has exactly `n` entries in request order. `usage` is `{}`.

Errors: invalid/unsupported field or extension → `400` (`invalid_request_error`); input image or mask above 20 MiB → `413 request_too_large`; inference slot busy → `429` (`rate_limit_error`, `Retry-After: 5`); other bundle failures → `500`.

---

### 4.9 Videos

Capability: `openai.videos`. Routes are host-owned; bundles implement `create_video` / `list_videos` / `get_video` / `delete_video` / `download_video`.

| Method | Path | Model selector | Notes |
|---|---|---|---|
| `POST` | `/v1/videos` | body/form `model` | JSON or multipart |
| `GET` | `/v1/videos` | `?model=` | `limit` 1–100 (default 20), newest first; `{object:"list", data:[...], has_more}` |
| `GET` | `/v1/videos/{id}` | `?model=` | Job or `404` |
| `GET` | `/v1/videos/{id}/content` | `?model=` | `video/mp4` bytes of a completed job |
| `DELETE` | `/v1/videos/{id}` | `?model=` | `{id, object:"video.deleted", deleted:bool}` |

#### `POST /v1/videos`

| Field | Notes |
|---|---|
| `prompt` | Required, non-empty, ≤ 4000 characters |
| `model` | FlashHub `namespace/model` id |
| `seconds` | Duration; must be in the bundle's supported set |
| `size` | `<width>x<height>`; must be in the bundle's supported set |
| `input_reference` | Multipart file → bytes. JSON `extras.input_reference` accepts a `data:` URL, bare base64, or `{"image_url": "<data URL>"}`; remote URLs and local paths are rejected (`400`) |

Standard extension keys: `negative_prompt`, `seed`, `num_inference_steps`, `guidance_scale`, `fps`. Unknown keys → `400`.

Task object (also each item in `GET /v1/videos`):

```json
{
  "id": "video_0123456789abcdef0123456789abcdef",
  "object": "video",
  "model": "thinkingmachines/Inkling-2-Mini",
  "status": "in_progress",
  "progress": 40,
  "created_at": 1795079000,
  "completed_at": null,
  "expires_at": 1795165400,
  "prompt": "a red fox running through snow",
  "seconds": "4",
  "size": "832x480",
  "error": null
}
```

- `status`: `in_progress` → `completed` | `failed` (no `queued`).
- `progress`: 0–100; exactly `100` only when `completed`.
- `seconds` is a string; `size` is the rendered `video.mp4` size.
- `error`: `null`, or `{"code","message"}` when `failed`.
- Metadata routes also lease/start the resident and survive a daemon restart.
- `GET /v1/videos/{id}/content` ignores `?variant=` and always returns `video/mp4`.
- `DELETE` on an `in_progress` job returns `deleted:false` without removing it.

Errors: invalid field → `400`; oversized reference → `413 request_too_large`; unknown/expired job → `404`; inference slot busy → `429` (`rate_limit_error`, `Retry-After: 5`); other bundle failures → `500`.

---

### 4.10 Audio and music generation jobs

Capabilities: `openai.audios` (text-to-audio) and `openai.music` (text-to-music). Both are flashcli extension job APIs that reuse the OpenAI video job shape; the host owns the routes and the bundle implements `create_audio` / `list_audios` / `get_audio` / `download_audio` / `delete_audio` (or the music equivalents).

| Method | Path | Model selector | Notes |
|---|---|---|---|
| `POST` | `/v1/audios` | body/form `model` | Create an audio job; JSON or multipart |
| `GET` | `/v1/audios` | `?model=` | `limit` 1–100 (default 20), newest first; `{object:"list", data:[...], has_more}` |
| `GET` | `/v1/audios/{id}` | `?model=` | Job detail or `404` |
| `DELETE` | `/v1/audios/{id}` | `?model=` | `{id, object:"audio.deleted", deleted:bool}` |
| `GET` | `/v1/audios/{id}/content` | `?model=` | Audio bytes; the bundle sets the media type |
| `POST` | `/v1/music` | body/form `model` | Create a music job; JSON or multipart |
| `GET` | `/v1/music` | `?model=` | `limit` 1–100 (default 20), newest first; `{object:"list", data:[...], has_more}` |
| `GET` | `/v1/music/{id}` | `?model=` | Job detail or `404` |
| `DELETE` | `/v1/music/{id}` | `?model=` | `{id, object:"music.deleted", deleted:bool}` |
| `GET` | `/v1/music/{id}/content` | `?model=` | Audio bytes; the bundle sets the media type |

Request fields:

| Field | Applies to | Notes |
|---|---|---|
| `prompt` | audios / music | Text description; for music it is the style prompt. The bundle validates the value it requires |
| `lyrics` | music | String, optional; lines separated by `\n`; section tags such as `[verse]` / `[chorus]` are passed through |
| `instrumental` | music | Boolean, optional; `true` requests no vocals and cannot be combined with non-empty `lyrics` |
| `seconds` | audios / music | Number > 0; the bundle validates its supported range. Music may omit it when the model chooses the length |
| `response_format` | audios / music | Bundle-owned output format (for example `wav` / `mp3`) |
| `input_reference` | audios / music | Multipart file part; a JSON value arrives in `extras.input_reference` as a data URL or bare base64. Remote URLs and local paths are rejected |

Job object: `{id, object:"audio"|"music", status, progress, created_at, completed_at, expires_at, prompt, seconds, error, ...}`.

- `status`: `in_progress` → `completed` | `failed` (no `queued`).
- Create takes an inference slot; list/get/download/delete are metadata operations and do not.
- `GET .../content` returns the encoded bytes with the bundle's media type.
- `DELETE` on an `in_progress` job returns `deleted:false` without removing it.
- Job state persists across a daemon restart; category rules (rendering, job store, output encoding) are in [bundle_audio_standard.md](bundle_audio_standard.md) and [bundle_music_standard.md](bundle_music_standard.md).

Errors: invalid field → `400`; oversized reference → `413 request_too_large`; unknown/expired job → `404`; inference slot busy → `429` (`rate_limit_error`, `Retry-After: 5`); other bundle failures → `500`.

---

### 4.11 Anthropic-compatible routes

#### `POST /v1/messages`

Capability: `anthropic.messages`.

| Input | Notes |
|---|---|
| `messages` | Required, non-empty |
| blocks | `text` (`cache_control` preserved), `image` (base64/url), `tool_use`, `tool_result`, `thinking`/`redacted_thinking`, `document` |
| `system` | String or blocks; `cache_control` preserved |
| `max_tokens`, `temperature`, `top_p`, `top_k`, `stop_sequences` | Mapped |
| `stream` | SSE |
| `tools` | `{name, description, input_schema}` → OpenAI function |
| `tool_choice` | `auto` / `any` / `none` / `tool` |
| `thinking` | `anthropic_thinking` in extras; `enable_thinking` derived from `type != "disabled"` |
| `metadata`, etc. | Passed through |

Non-streaming output:

```json
{
  "id": "msg_...",
  "type": "message",
  "role": "assistant",
  "model": "thinkingmachines/Inkling-2-Mini",
  "content": [{"type": "text", "text": "..."}],
  "stop_reason": "end_turn",
  "usage": {"input_tokens": 12, "output_tokens": 8}
}
```

Streaming events: `message_start`, `content_block_start`, `content_block_delta` (`thinking_delta`/`text_delta`/`input_json_delta`), `content_block_stop`, `message_delta`, `message_stop`, `error`.

#### `POST /v1/messages/count_tokens`

Capability: `anthropic.count_tokens`. Same validation as messages; output:

```json
{"input_tokens": 123}
```

---

### 4.12 `WS /v1/realtime`

Capability: `openai.realtime`. Select the model with `?model=<model>`.

If the bundle implements `realtime_session(websocket, model)`, it owns the full event protocol; otherwise the host provides a text state machine.

Host state-machine events:

| Direction | Events |
|---|---|
| Client → server | `session.update`, `conversation.item.create/delete/truncate`, `input_audio_buffer.append/commit/clear`, `response.create`, `response.cancel` |
| Server → client | `session.created/updated`, `conversation.item.created/deleted/truncated`, `input_audio_buffer.committed/cleared`, `response.created`, `response.output_item.added/done`, `response.content_part.added/done`, `response.output_text.delta/done`, `response.function_call_arguments.done`, `response.done`, `error` |

Limits: text state machine; no TTS/VAD/audio output; reasoning is not emitted.

---

### 4.13 Custom routes `/v1/<custom-path>`

Any `/v1/*` path that is not a standard route is forwarded to the selected model's `register_routes(app)`.

- The gateway resolves the model, manages lifecycle, holds a lease, then forwards the method, path, remaining query, body, SSE, and binary response unchanged.
- No capability gating; the bundle decides whether the route exists.
- Model selection: JSON/multipart body `model`; GET/DELETE/HEAD and bodies without `model` use `?model=`.
- The gateway strips `?model=` before forwarding but does not modify a body/form `model`; bundles must treat it as opaque.
- Custom WebSocket routes are not supported; returns `501 custom_websocket_unsupported`.

Typical custom routes:

```text
POST /v1/audio/separations
GET  /v1/audio/spec
POST /v1/ocr
POST /v1/ocr/batch
GET  /v1/ocr/info
POST /v1/video/erase
GET  /v1/video/erase/jobs
GET  /v1/video/erase/jobs/{job_id}
GET  /v1/video/erase/jobs/{job_id}/result
DELETE /v1/video/erase/jobs/{job_id}
GET  /v1/video/erase/files/{job_id}/{path}
GET  /v1/video/erase/info
```

---

## 5. Model scheduling and lifecycle

### 5.1 Request flow

```text
client -> /v1/<route> {model}
  -> auth
  -> resolve the namespace/model id to one concrete bundle ref (no bundle-ref bypass)
  -> validate the route capability
  -> if not preloaded: start/reuse a preload job
       -> return 503 model_preparing + Retry-After + X-Flashcli-Preload-Job
  -> scheduler.ensureResident(ref)
       -> ready: acquire a lease
       -> starting: wait or 503 model_starting
       -> stopped: placement / admission / possible eviction / start
       -> no placement: queue or 503
  -> proxy to the child serve endpoint (JSON / SSE / multipart / WebSocket)
  -> release the lease; update last_used
  -> idle stop later; disk assets remain
```

- `n` choices and prompt arrays inside one request are sequential; concurrency is across requests.
- Client disconnect cancels the upstream request and releases the lease.
- Standard routes validate capability; custom routes skip that check but still take a lease so the model cannot be evicted mid-request.

### 5.2 First request and auto-pull

A missing model never blocks indefinitely:

1. Start or reuse a background preload job.
2. Return `503`, `Retry-After`, and `X-Flashcli-Preload-Job`.
3. The client retries after `Retry-After`; the job continues in the background.
4. Once preloaded, the same request path starts the resident.

`Retry-After` policy (integer seconds):

| Condition | `Retry-After` |
|---|---|
| Job queued behind another preload | `5` |
| ETA known (remaining bytes/rate or progress) | `clamp(ceil(eta), 5, 60)` |
| No ETA, job age < 1 min | `5` |
| No ETA, 1–5 min | `15` |
| No ETA, 5–15 min | `30` |
| No ETA, > 15 min | `60` |
| Transient, retryable preload failure | `10` |
| Permanent failure (bad model id, validation, disk) | no `Retry-After` |

Resident start:

- Wait up to `resident_start_wait_seconds` (default 10) for health.
- If not ready, return `503 model_starting` with a `Retry-After` that follows the expected time until ready (from the model's last successful start in this daemon, else the remaining start budget; never past the budget, `1..300` s); the start continues in the scheduler.
- A permanent start failure returns `502`/`503` without a retry hint.

### 5.3 Scheduling errors

| HTTP | `code` | `type` | Scenario |
|---|---|---|---|
| 400 | `model_required` | `invalid_request_error` | No `model` provided |
| 400 | `invalid_model` | `invalid_request_error` | `model` is not a FlashHub `namespace/model` id (for example an internal bundle ref) |
| 400 | `model_conflict` | `invalid_request_error` | Body/form and query `model` differ |
| 400 | `unsupported_capability` | `invalid_request_error` | The model does not declare the route capability |
| 400 | `model_not_servable` | `invalid_request_error` | The bundle has no serve entry or its serve mode is not a Python engine |
| 404 | `model_not_found` | `invalid_request_error` | Model unavailable; or not preloaded with `auto_pull` disabled |
| 422 | `model_not_resolvable` | `invalid_request_error` | Catalog returned an incomplete/ambiguous model version or an invalid bundle identity |
| 429 | `queue_full` | `server_busy` | Placement queue full; `Retry-After: 5` |
| 429 | `queue_full` | `rate_limit_error` | Serve-host inference queue full; `Retry-After: 5` |
| 429 | `rate_limit_exceeded` | `rate_limit_error` | Inference slot wait timed out; `Retry-After: 5` |
| 499 | `client_closed` | `invalid_request_error` | Client disconnected early (non-standard status) |
| 502 | `model_start_failed` | `server_error` | Resident start failed |
| 502 | `proxy_error` | `server_error` | Child serve or realtime endpoint unreachable |
| 504 | `request_timeout` | `server_error` | A non-gated request exceeded `non_gated_timeout_seconds` |
| 503 | `model_preparing` | `server_busy` | Preloading; includes `Retry-After` and `X-Flashcli-Preload-Job` |
| 503 | `model_starting` | `server_busy` | Resident starting; `Retry-After` follows the expected time until ready, bounded by the remaining start budget (`1..300` s) |
| 503 | `no_placement` | `server_error` | No usable device/runtime or resources exhausted; may include `Retry-After: 5` |
| 503 | `catalog_unavailable` | `server_error` | FlashHub catalog unavailable |
| 413 | `request_too_large` | `invalid_request_error` | JSON/multipart limit exceeded |
| 405 | `method_not_allowed` | `invalid_request_error` | Wrong method on a standard path; includes `Allow` |
| 404 | `not_found` | `invalid_request_error` | Unknown reserved path |
| 501 | `custom_websocket_unsupported` | `invalid_request_error` | Custom WebSocket route |
| 501 | `capability_not_implemented` | — | A declared capability the host does not implement |

### 5.4 Placement and resources

- Placement is host-only. Bundles declare `min_vram_mib`, optional `gpu_count`, and optional `min_ram_mib`; they never choose devices.
- GPU is preferred when a compatible GPU runtime exists. If VRAM is temporarily short, the host does **not** fall back to CPU; it evicts idle residents, queues, or returns `503`.
- CPU is a candidate only when no compatible GPU runtime exists.
- Idle LRU eviction stops residents without deleting disk assets.
- Full rules: [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md).

---

## 6. Category interfaces

ASR, TTS, audio separation, video erase, and OCR are implemented by their bundles. flashserver:

- resolves the model, manages lifecycle, and holds a lease;
- capability-gates standard routes;
- forwards custom routes unchanged.

The shapes below come from the category standards; the actual fields depend on the bundle's `register_routes`, `/info`, or `/spec` declarations.

---

### 6.1 ASR

ASR bundles typically declare `openai.audio.transcriptions` (and `openai.audio.translations` when supported), **override** `/v1/audio/transcriptions` via `register_routes`, and expose `/v1/audio/spec`.

| Method | Path | Notes | Gateway model selection |
|---|---|---|---|
| `POST` | `/v1/audio/transcriptions` | ASR, `multipart/form-data` | Form field `model` |
| `GET` | `/v1/audio/spec` | Spec version and model capability declarations | `?model=<model>` |

> The host's default `ServeEngine.transcribe` route exposes only the standard OpenAI subset; the richer ASR contract is implemented by the bundle override.

#### Request fields

`Content-Type: multipart/form-data`. Array parameters use **repeated bracket fields**: `languages[]`, `keywords[]`, `timestamp_granularities[]`, `known_speaker_names[]`, `known_speaker_references[]`, `include[]`.

| Field | Required | Default | Notes |
|---|---|---|---|
| `file` | yes | — | Audio file; decoding is the model's responsibility |
| `model` | yes | — | Matches the model id when served directly; opaque when proxied by flashserver |
| `language` | no | `auto` | Single language hint, ISO-639-1 |
| `languages[]` | no | `[]` | Candidate language set, ISO-639-1 |
| `prompt` | no | `""` | Terminology/context hint, not an instruction |
| `response_format` | no | `json` | `json` / `text` / `srt` / `verbose_json` / `vtt` / `diarized_json` |
| `temperature` | no | `0` | Degrades per declaration when non-zero and the model decodes deterministically |
| `timestamp_granularities[]` | no | `["segment"]` | `word` / `segment`; only effective with `response_format=verbose_json` (other formats ignore it) |
| `stream` | no | `false` | Streaming is not defined by this spec; 422 when unsupported |
| `include[]` | no | `[]` | Currently only `logprobs` |
| `keywords[]` | no | `[]` | Hotword/terminology hints |
| `known_speaker_names[]` | no | `[]` | Registered speaker names |
| `known_speaker_references[]` | no | `[]` | Reference audio data URLs paired by index, 2–10 seconds |
| `chunking_strategy` | no | `auto` | `auto` / `vad` / `fixed` / `none` |
| `strict` | no | `false` | Upgrades degradable parameters to 422 |
| `x_*` | no | — | Bundle extensions declared in `/v1/audio/spec` `extensions` |

#### `GET /v1/audio/spec` response

```json
{
  "spec_version": "2026-12-03",
  "models": [
    {
      "id": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
      "object": "model",
      "description": "…",
      "parameters": {
        "file": {"support": "native"},
        "model": {"support": "native"},
        "language": {"support": "native", "values": ["*"]},
        "languages": {"support": "unsupported", "on_unsupported": "degrade", "max_items": 4},
        "prompt": {"support": "native"},
        "response_format": {
          "support": "native",
          "values": ["json", "text", "srt", "verbose_json", "vtt", "diarized_json"],
          "on_unsupported": "reject"
        },
        "temperature": {"support": "unsupported", "on_unsupported": "degrade", "values": {"min": 0, "max": 1}},
        "timestamp_granularities": {"support": "native", "values": ["segment"], "max_items": 1, "on_unsupported": "reject"},
        "stream": {"support": "unsupported", "on_unsupported": "reject"},
        "include": {"support": "unsupported", "on_unsupported": "degrade", "values": ["logprobs"], "max_items": 1},
        "keywords": {"support": "emulated", "max_items": 50},
        "known_speaker_names": {"support": "unsupported", "on_unsupported": "reject", "min_items": 1, "max_items": 4},
        "known_speaker_references": {"support": "unsupported", "on_unsupported": "reject", "min_items": 1, "max_items": 4},
        "chunking_strategy": {"support": "emulated", "values": ["auto", "none"], "on_unsupported": "reject"}
      },
      "limits": {
        "formats": ["wav", "mp3", "m4a", "flac", "ogg", "webm"],
        "max_audio_seconds": 3600,
        "max_timestamped_audio_seconds": 300
      },
      "extensions": {}
    }
  ]
}
```

`parameters[*].support`: `native` / `emulated` / `unsupported`; `on_unsupported`: `reject` / `degrade`.

#### Response formats

| `response_format` | Response type | Content-Type |
|---|---|---|
| `json` | `Transcription` | `application/json` |
| `verbose_json` | `TranscriptionVerbose` | `application/json` |
| `diarized_json` | `TranscriptionDiarized` | `application/json` |
| `text` | Plain text | `text/plain; charset=utf-8` |
| `srt` | SubRip | `text/plain; charset=utf-8` |
| `vtt` | WebVTT | `text/plain; charset=utf-8` |

**`json`:**

```json
{
  "text": "…",
  "languages": [{"code": "zh"}],
  "logprobs": null,
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {}
  }
}
```

**`verbose_json`:**

```json
{
  "duration": 193.813,
  "language": null,
  "text": "…",
  "segments": [
    {
      "id": 0,
      "seek": null,
      "start": 14.11,
      "end": 17.94,
      "text": "…",
      "tokens": null,
      "temperature": null,
      "avg_logprob": null,
      "compression_ratio": null,
      "no_speech_prob": null
    }
  ],
  "words": null,
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {"segments_source": "segments", "segmentation": "native"}
  }
}
```

**`diarized_json`:**

```json
{
  "duration": 193.813,
  "segments": [
    {
      "id": "0",
      "start": 14.11,
      "end": 17.94,
      "speaker": "A",
      "text": "…",
      "type": "transcript.text.segment"
    }
  ],
  "task": "transcribe",
  "text": "…",
  "usage": {"type": "duration", "seconds": 193.813},
  "x_gateway": {
    "model": "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
    "spec_version": "2026-12-03",
    "degraded": [],
    "provider": {"speaker_labels": {"A": "S01", "B": "S02"}}
  }
}
```

#### `null` and `[]` semantics

| Value | Meaning |
|---|---|
| `languages: null` | No language detection capability / not reported |
| `languages: []` | Capable, but no reliable detection |
| `language: null` | Not detected / not reported |
| `segments: null` (verbose) | No segment-level timestamp capability |
| `segments: []` (verbose) | Capable, but no speech in the audio |
| `segments: []` (diarized) | Speaker-capable, but no speech in the audio |
| `words: null` | Not requested, or unsupported |
| `words: []` | Requested and supported, but no alignment result |
| `logprobs: null` | Not requested, or unsupported |

#### Validation and `strict`

1. `limits` hard limits: reject immediately (`413`/`400`/`415`), regardless of `strict`.
2. Structural violations: numeric range, `min_items`/`max_items`, mismatched `known_speaker_*` lengths, invalid array format → `400 invalid_request_error`.
3. Capability/enum: `support:"unsupported"` or a value not in the enum → follow `on_unsupported`: `reject` → `422 unsupported_parameter`; `degrade` → continue and record in `x_gateway.degraded`.
4. `strict=true`: upgrades otherwise-degradable items to `422`; `reject` and hard limits are unchanged.

Output-channel parameters (`timestamp_granularities`, `response_format`, `chunking_strategy`, `stream`, `known_speaker_*`) **must declare `reject`**, never silent degradation.

#### Errors

| HTTP | `code` | Scenario |
|---|---|---|
| 400 | `invalid_request_error` | Empty file, range/count out of range, invalid array format, mismatched `known_speaker_*` lengths, unsupported audio format, multipart parse failure |
| 404 | `model_not_found` | `model` is not in the service list |
| 413 | `audio_too_long` | Exceeds `max_audio_seconds` or `max_timestamped_audio_seconds` |
| 422 | `unsupported_parameter` | Enum unsupported with `on_unsupported=reject`; `support=unsupported` with `reject`; `strict=true` upgrade; streaming request |
| 500 | `inference_failed` | Model exception; no stack trace |
| 503 | `model_overloaded` | Queue full (reserved) |

#### Examples

```bash
curl http://127.0.0.1:8790/v1/audio/transcriptions \
  -F model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B \
  -F file=@meeting.wav \
  -F response_format=diarized_json \
  -F 'timestamp_granularities[]=segment'
```

```bash
curl 'http://127.0.0.1:8790/v1/audio/spec?model=Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B'
```

---

### 6.2 TTS

TTS bundles declare `openai.audio.speech`; the host provides the standard `/v1/audio/speech` route.

| Method | Path | Notes | Gateway model selection |
|---|---|---|---|
| `POST` | `/v1/audio/speech` | TTS, JSON | Body `model` |

#### Request fields

| Field | Required | Notes |
|---|---|---|
| `input` | yes | Text to synthesize |
| `model` | yes | Model identifier |
| `voice` | no | Voice (default `alloy`); single-model bundles usually ignore it |
| `response_format` | no | `mp3` (default) / `opus` / `aac` / `flac` / `wav` / `pcm` |
| `speed` | no | 0.25–4.0 (default `1.0`), pitch-preserving time stretch |
| `instructions` | no | Style instruction; ignored when unsupported |

#### Cloning TTS extension fields

The current reference implementations (OmniVoice/Chatterbox/CosyVoice/Qwen3-TTS cloning mode) read these from `extras`:

| Extra | Required | Contract |
|---|---|---|
| `reference_audio` | yes | **Absolute path** to a reference clip; must exist, be readable, be decodable, be ≤ 10 MiB, and be ≤ 60 s |
| `reference_text` | yes | Transcript of the reference clip; non-empty, ≤ 2000 characters |
| `language` | yes | Language hint such as `zh` / `en` / `auto`; non-empty |

The bundle validates them; missing/invalid → `400`, a reference clip over 10 MiB → `413`. Non-cloning models may not use these fields; check the bundle README.

#### Response

- Success: `200`, audio bytes, `Content-Type` determined by `response_format`.
- Output is 24 kHz mono; `pcm` is headerless s16le.

#### Errors

The host renders the single OpenAI envelope `{"error": {message, type, param, code}}`; the bundle only raises `400`/`413`.

| Situation | HTTP | `code` / `param` |
|---|---|---|
| Missing extension field | 400 | `missing_required_parameter`; `param` is the first missing item, the message lists all |
| Invalid `input` / `speed` / `language` / `reference_audio` | 400 | `invalid_value` with the corresponding `param` |
| `input` / `reference_text` too long | 400 | `string_above_max_length` |
| `response_format` outside the six-value enum | 400 | `invalid_value`, `param: response_format` |
| Valid `response_format` that this host cannot encode | 400 | `unsupported_value`, `param: response_format` |
| Non-empty `instructions` / `stream_format: "sse"` | 400 | `unsupported_parameter` / `unsupported_value` |
| Reference audio above 10 MiB | 413 | `request_too_large` |
| Model/GPU failure | 500 | `server_error` with a fixed message |
| Unparseable request body | 400 | `code: null`, `param: null` (host-produced; the TTS engine never returns `422`) |
| Model resolution failure before the bundle | 422 | `model_not_resolvable` (host-produced; see §8.1) |

`429 rate_limit_error` is the host's inference-slot gate; `401`, `404 model_not_found`, and the `500` envelope are also host-produced.

#### Example

```bash
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "k2-fsa/OmniVoice",
    "input": "Hello, welcome to FlashRT.",
    "reference_audio": "/data/ref.wav",
    "reference_text": "Hello",
    "language": "en",
    "response_format": "wav",
    "speed": 1.0
  }' --output speech.wav

# Another published TTS model (standard voice fields)
curl http://127.0.0.1:8790/v1/audio/speech \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "netease-youdao/Confucius4-TTS",
    "input": "你好，世界",
    "voice": "alloy",
    "response_format": "wav"
  }' --output speech-2.wav
```

---

### 6.3 Audio separation

Audio-separation bundles expose a **bundle custom route** through `register_routes`. Any model that separates part of the sound from input audio (dialogue speech/ambience, music vocals/accompaniment, etc., whether the audio is music or anything else) belongs to audio separation and uses the default `voice` / `ambience` stems; the full contract is in [bundle_audio_separation_standard.md](bundle_audio_separation_standard.md).

| Method | Path | Notes | Gateway model selection |
|---|---|---|---|
| `POST` | `/v1/audio/separations` | Separate audio into human voice and everything else | `?model=<model>` |

- A direct `flashcli serve` deployment is the model; the request body has **no** `model` field.
- Through the flashserver gateway, select the model with the query: `POST /v1/audio/separations?model=<model>`. The gateway resolves the resident, strips the query, and forwards the path and body unchanged.
- The response **has no** `model` field.

#### Request

`Content-Type: multipart/form-data` or `application/json`.

| Parameter | Type | Required | Default | Notes |
|---|---|---|---|---|
| `stems` | array[string] | no | `["voice","ambience"]` | Stem types to produce |
| `prompt` | string | no | `""` | Text hint; models without hint support ignore it without error |
| `output_format` | string | no | `wav` | `wav` or `mp3` |
| `output_directory` | string | yes | — | Server-local output directory; stems are written directly into it |

Input source (**exactly one**):

| Parameter | Encoding | Notes |
|---|---|---|
| `file` | multipart | Uploaded audio file |
| `audio_url` | JSON | Audio URL downloaded by the server |
| `audio_path` | JSON | Server-local audio path |

Rules:

- Zero or multiple sources → `400 invalid_input`, with `param` naming the conflict.
- `audio_path` is resolved on the model process machine; missing/unreadable → `404 file_not_found`.
- `audio_url` allows only `http`/`https`, blocks loopback/private/link-local by default, and restricts ports and redirects.
- WAV/MP3 input only; video input is not supported.
- `output_directory` may be created (including parents), but **no subdirectory** may be created beneath it. Stem paths are `<output_directory>/<stem>.<ext>`.

#### Response

```json
{
  "id": "sep_123456",
  "object": "audio.separation",
  "status": "completed",
  "input": {
    "filename": "input.wav",
    "format": "wav",
    "duration": 120.5
  },
  "output": {
    "format": "wav",
    "directory": "/data/output/",
    "stems": [
      {"type": "voice", "format": "wav", "path": "/data/output/voice.wav"},
      {"type": "ambience", "format": "wav", "path": "/data/output/ambience.wav"}
    ]
  }
}
```

| Field | Notes |
|---|---|
| `id` | Request identifier; not an async job id |
| `object` | Always `audio.separation` |
| `status` | `completed` after a successful synchronous run |
| `input.filename/format/duration` | Input information |
| `output.format/directory` | Output format and directory |
| `output.stems[].type/format/path` | Actually produced stems |

Semantics:

- `voice`: human voice; includes dialogue, narration and similar speech, as well as singing, lead vocals and harmonies in music (each model outputs the voice type it supports).
- `ambience`: all remaining sound (accompaniment, background music, instruments, room tone, etc.).
- Both stems come from the same input and must stay time-aligned.
- Only **requested and successfully produced** stems are returned.
- Paths are server-local; cross-machine access needs a shared mount.

#### Errors

| HTTP | `code` | `param` | Scenario |
|---|---|---|---|
| 400 | `invalid_input` | conflicting source field | Zero or multiple input sources |
| 400 | `unsupported_audio_format` | `file`/`audio_url`/`audio_path` | Non-WAV/MP3 or undecodable |
| 400 | `unsupported_stem` | `stems` | Stem is not `voice`/`ambience` |
| 400 | `unsupported_separation_capability` | — | The model cannot separate human voice from the rest of the sound |
| 404 | `file_not_found` | `audio_path` | Local input missing/unreadable |
| 500 | `separation_failed` | — | Inference or encoding failure |

#### Examples

```bash
# multipart upload
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -F 'file=@input.wav' \
  -F 'stems=["voice","ambience"]' \
  -F 'output_format=wav' \
  -F 'output_directory=/data/output/'

# JSON + server-local path
curl -X POST 'http://127.0.0.1:8790/v1/audio/separations?model=cpadyun/melband-roformer' \
  -H 'Content-Type: application/json' \
  -d '{
    "audio_path": "/data/input/input.wav",
    "output_format": "mp3",
    "output_directory": "/data/output/"
  }'
```

---

### 6.4 Video erase

The video-erase bundle (reference: MiniMax-Remover) exposes native `/v1/video/erase*` routes through `register_routes` and **overrides** `/v1/chat/completions` and `/v1/responses` to add the `erase` extension and progress SSE. The bundle must declare `openai.chat` and `openai.responses` so the gateway routes the overridden paths; declare `openai.videos` only when the standard video routes are also implemented.

#### Endpoints

| Method | Path | Notes | Gateway model selection |
|---|---|---|---|
| `POST` | `/v1/video/erase` | `async=false` runs synchronously; `async=true` returns `202` + job | body `model` or `?model=` |
| `GET` | `/v1/video/erase/jobs` | Recent job list (`?limit=N`, default 50) | `?model=` |
| `GET` | `/v1/video/erase/jobs/{job_id}` | Job status; full result when completed | `?model=` |
| `GET` | `/v1/video/erase/jobs/{job_id}/result` | Result alias; returns the original error status on failure | `?model=` |
| `DELETE` | `/v1/video/erase/jobs/{job_id}` | Completed: delete record and output; running: request cancellation | `?model=` |
| `GET` | `/v1/video/erase/files/{job_id}/{path}` | Download frames / ZIP / MP4 / result.json | `?model=` |
| `GET` | `/v1/video/erase/info` | Capabilities, limits, defaults, runtime state | `?model=` |
| `POST` | `/v1/chat/completions` | `erase` extension + progress SSE | body `model` |
| `POST` | `/v1/responses` | `erase` extension + progress SSE | body `model` |

> Through the gateway, GET paths such as `/v1/video/erase/files/...` also need `?model=`; returned URLs are relative and the client must add the selector when accessing the gateway.

#### Media input forms

`video`, `frames`, `mask`, `masks`, `frames_archive` accept the same sources:

| Form | Example |
|---|---|
| data URL | `data:video/mp4;base64,...`, `data:image/png;base64,...`, `data:application/zip;base64,...` |
| Bare base64 | Base64 of PNG/JPEG/MP4/ZIP bytes |
| HTTP(S) | `https://example.com/clip.mp4` (private/loopback rejected by default) |
| Local path | `/data/clips/tennis/`, relative paths, `~/...` |
| `file://` | `file:///data/clips/mask.png` |

Object forms:

```json
{"url": "https://..."}
{"path": "/data/..."}
{"base64": "..."}
{"data_url": "data:video/mp4;base64,..."}
```

Video sources:

- `video`: one video container (MP4/MOV/WebM/MKV/AVI/MPEG/TS).
- `frames`: a frame list, or a single ZIP/video/image. Images inside a ZIP are sorted numerically.
- `frames_archive` / `archive`: explicit ZIP frame archive.
- `video` and `frames`/`frames_archive` are mutually exclusive.

Masks:

| Field | Semantics |
|---|---|
| `mask` | Image = static mask; video/ZIP = per-frame mask |
| `mask_video` | Explicit per-frame mask |
| `masks` | List of images/videos/ZIPs; length 1 is static; uncovered frames are all-black (no erase) |

- Masks are 8-bit grayscale; `> mask_threshold` (default 127) is the erase region.
- Size mismatch is resized to the frame size with nearest-neighbor.
- When all masks are empty, no inference runs and the source frames are returned.

#### Request

```json
{
  "model": "zibojia/minimax-remover",
  "video": "data:video/mp4;base64,...",
  "mask": "data:image/png;base64,...",
  "options": {
    "num_inference_steps": 12,
    "iterations": 6,
    "seed": 42,
    "max_frames": 0,
    "width": 0,
    "height": 0,
    "mask_threshold": 127
  },
  "output": {"format": "frames", "fps": 0, "crf": 18},
  "async": false,
  "prompt": null
}
```

Frame-sequence form:

```json
{
  "frames": ["data:image/png;base64,...", "..."],
  "masks": ["data:image/png;base64,...", "..."],
  "output": {"format": "zip"}
}
```

multipart fields: `video`, `mask`, `mask_video`, `frames` (repeatable), `masks` (repeatable), `frames_archive`, `options` (JSON string), `output` (JSON string), `async`, `model`, `prompt`.

#### Synchronous response (200)

```json
{
  "object": "video.erase.result",
  "version": 1,
  "job_id": "erase-0123456789abcdef",
  "status": "completed",
  "model": "zibojia/minimax-remover",
  "engine": "flashrt-minimax-remover",
  "route": "fp8-nvfp4-graph",
  "precision": "fp8+nvfp4",
  "device": "NVIDIA GeForce RTX 5060 Ti",
  "input": {"kind": "video", "width": 432, "height": 240, "frames": 70, "fps": 24.0, "bytes": 1234567},
  "mask": {"mode": "image", "static": true, "frames": 70, "has_region": true, "region_fraction": 1.0, "threshold": 127},
  "options": {"num_inference_steps": 12, "iterations": 6, "seed": 42, "max_frames": 0, "width": 0, "height": 0, "mask_threshold": 127},
  "output": {
    "format": "frames",
    "fps": 24.0,
    "frame_count": 70,
    "width": 432,
    "height": 240,
    "frames": [{"index": 0, "filename": "000000.png", "url": "/v1/video/erase/files/<job>/frames/000000.png"}],
    "zip_url": null,
    "mp4_url": null
  },
  "timing": {"queue_ms": 0.2, "media_ms": 380.1, "inference_ms": 3120.4, "encode_ms": 240.8, "e2e_ms": 3741.5},
  "memory": {"peak_allocated_gib": 2.78, "peak_reserved_gib": 3.10},
  "prompt": null
}
```

#### Asynchronous response (202)

```json
{
  "object": "video.erase.job",
  "id": "erase-0123456789abcdef",
  "job_id": "erase-0123456789abcdef",
  "status": "queued",
  "created_at": 1795079000,
  "queue_s": null,
  "cancel_requested": false
}
```

Then poll `GET /v1/video/erase/jobs/{job_id}`.

Job states: `queued` → `running` → `completed` | `failed` | `cancelled`.

- Cancellation: a queued job is cancelled immediately; **a running CUDA Graph cannot be interrupted mid-way**, so it runs to completion and keeps its result, with `cancel_requested=true`.
- A synchronous request exceeding `request_timeout_sec` (default 900 s) returns `504`; the job keeps running in the background.
- Completed output is retained for `output_retention_sec` (default 3600 s), and at most `max_jobs` (default 64) records are kept.

#### Output formats

| `output.format` | Artifact | Response field |
|---|---|---|
| `frames` (default) | `<job>/frames/%06d.png` | `output.frames[].url` |
| `zip` | `<job>/output.zip` | `output.zip_url` |
| `mp4` | `<job>/output.mp4` (H.264) | `output.mp4_url` |
| `base64` | No disk output; inline PNG frames | `output.frames[].content_base64` |
| `none` | Metadata only | — |

- `output.fps`: MP4 frame rate; 0 = input video fps, frame sequences default to 24.
- `output.crf`: x264 CRF (0–51, default 18).
- `base64` total size is limited by `max_inline_bytes` (default 32 MiB); exceeding it returns `413`.

#### OpenAI Chat Completions extension

`POST /v1/chat/completions` extends the standard vision message format:

- **video part**: `{"type": "video_url", "video_url": {"url": "<media source>"}}` (aliases `video`, `input_video`).
- **mask part**: `{"type": "mask_image" | "mask_url" | "video_mask", ...}`.
- **`image_url` part**: when the same request already has a video source, it is used as a mask; 1 image = static mask, multiple = per-frame masks in order.
- Text parts are accepted as `prompt` but do not take part in computation.
- `tools` / `functions` / `n>1` return `400`.

`erase` extension object:

```json
{
  "erase": {
    "mask": "<media source>",
    "mask_video": "<media source>",
    "masks": ["<media source>", "..."],
    "frames": "<ZIP or frame-list source>",
    "options": {"num_inference_steps": 12, "iterations": 6, "seed": 42, "max_frames": 0, "width": 0, "height": 0, "mask_threshold": 127},
    "output": {"format": "frames", "fps": 0, "crf": 18},
    "content_format": "text",
    "async": false
  }
}
```

`extra_body.erase` (OpenAI Python SDK style) is also accepted.

The response adds a top-level `erase` to the standard `chat.completion`:

```json
{
  "id": "chatcmpl-...",
  "object": "chat.completion",
  "model": "zibojia/minimax-remover",
  "choices": [
    {
      "index": 0,
      "message": {"role": "assistant", "content": "Erased the masked region from 70 frame(s) ..."},
      "finish_reason": "stop"
    }
  ],
  "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
  "erase": {"object": "video.erase.result", "...": "same as sync result"}
}
```

- `content` is summary text by default; with `erase.content_format=json` or `response_format={"type":"json_object"}` it is the JSON string of the `erase` object.
- The structured result is always in top-level `erase`.
- With `async=true`, a normal `chat.completion` is returned and `erase` is the job snapshot (`object: video.erase.job`).

#### OpenAI Responses extension

`POST /v1/responses`:

- `input` is a string or item list.
- `input_text` / `message.content` text is the prompt.
- `input_video` / `video_url` items (or message content parts) are the video source.
- `input_image` / `image_url` / `input_mask` items are the mask.
- The `erase` object is the same as Chat Completions.
- `previous_response_id`, `tools` return `400` (stateless, no tools).

The response is a standard `response` object plus a top-level `erase`; `output_text` matches Chat Completions `content`.

#### SSE progress

With `stream: true`:

- Chat Completions: `chat.completion.chunk` sequence; each progress chunk carries `erase: {object:"video.erase.progress", phase, ...}`; the final chunk carries `finish_reason:"stop"`, `usage` (when `stream_options.include_usage`), and the full `erase` result, followed by `data: [DONE]`.
- Responses: `response.created` / `response.in_progress` / `response.erase.progress` / `response.output_text.*` / `response.completed`.

Phases:

| `phase` | Meaning |
|---|---|
| `queued` | Enqueued |
| `running` | Worker started |
| `media` | Decoding video/frames, loading masks |
| `inference` | Calibration / graph capture / CUDA Graph replay |
| `inference_done` | Inference finished (with timing/memory) |
| `encode` | Packaging output |
| `completed` / `failed` / `cancelled` | Terminal state |

#### Errors

| HTTP | `code` | Meaning |
|---|---|---|
| 400 | `video_required` | Missing video/frame source |
| 400 | `mask_required` | Missing mask |
| 400 | `unsupported_parameter` | `tools` / `n>1` / unknown option |
| 400 | `invalid_video` / `invalid_image` / `invalid_archive` | Decode failure |
| 400 | `invalid_media_url` / `private_media_url` | Illegal URL / SSRF blocked |
| 400 | `local_media_paths_disabled` / `local_media_outside_root` | Local path policy |
| 401 | `invalid_api_key` | Authentication failure |
| 404 | `job_not_found` / `file_not_found` | Job/file not found |
| 413 | `media_too_large` / `frames_limit_exceeded` / `pixels_limit_exceeded` / `inline_limit_exceeded` | Limit exceeded |
| 503 | `server_busy` / `not_ready` | Queue full / not loaded |
| 504 | `request_timeout` | Sync wait timed out (job continues) |
| 500 | `internal_error` | Inference failure (including CUDA OOM) |

#### Example

```bash
curl 'http://127.0.0.1:8790/v1/video/erase?model=zibojia/minimax-remover' \
  -H 'Content-Type: application/json' \
  -d '{
    "video": "data:video/mp4;base64,...",
    "mask": "data:image/png;base64,...",
    "output": {"format": "mp4"}
  }'
```

---

### 6.5 OCR

OCR bundles expose native `/v1/ocr*` routes through `register_routes` and **override** `/v1/chat/completions` and `/v1/responses` to add the `ocr` extension. The bundle must declare `openai.chat` and `openai.responses` so the gateway routes the overridden paths; `/v1/ocr*` are custom paths and need no separate OCR capability.

#### Endpoints

| Method | Path | Notes | Gateway model selection |
|---|---|---|---|
| `POST` | `/v1/ocr` | Single/multi-image structured recognition | body `model` or `?model=` |
| `POST` | `/v1/ocr/batch` | JSON batch multi-output | body `model` or `?model=` |
| `GET` | `/v1/ocr/info` | Capabilities, limits, runtime state | `?model=` |
| `POST` | `/v1/chat/completions` | Image parts + `ocr` extension | body `model` |
| `POST` | `/v1/responses` | `input_image` + `ocr` extension | body `model` |

#### The `ocr` extension object

Every OpenAI response adds a top-level `ocr`:

```json
{
  "object": "ocr.result",
  "version": 1,
  "engine": "<engine-id>",
  "model": "<model-id>",
  "device": "cuda",
  "precision": "fp16",
  "image_count": 1,
  "line_count": 2,
  "text": "First line\nSecond line",
  "e2e_ms": 15.23,
  "images": [
    {
      "index": 0,
      "width": 896,
      "height": 528,
      "text": "First line\nSecond line",
      "line_count": 2,
      "lines": [
        {"text": "First line", "score": 0.9987, "polygon": [[12, 30], [220, 30], [220, 62], [12, 62]]},
        {"text": "Second line", "score": 0.9971, "polygon": [[12, 70], [300, 70], [300, 102], [12, 102]]}
      ],
      "det_scores": [0.987, 0.981],
      "e2e_ms": 15.23,
      "image_bytes": 123456
    }
  ]
}
```

Request-level OCR options:

| Option | Type/default | Notes |
|---|---|---|
| `format` | `text` | `text`: content is plain text; `json`: content is the JSON string of the `ocr` object |
| `line_separator` | string / `\n` | Line separator; non-empty, ≤ 8 characters |
| `include_polygons` | boolean / `true` | Include `lines[].polygon` |
| `include_scores` | boolean / `true` | Include recognition `score` |
| `include_det_scores` | boolean / `true` | Include `det_scores` |

Unknown `ocr` keys return `400`.

#### Chat Completions extension

- Image parts: `image_url` and `input_image`; `image_url` may be `{"url": "..."}` or a bare string.
- One message may contain several images; images from several messages are merged in appearance order.
- At least one image; otherwise `400 image_required`.
- `stream: true` is supported; `text` format streams line by line, `json` format is sent in one piece.
- The final streaming chunk carries `finish_reason:"stop"`, `usage`, and the complete `ocr`.
- `response_format: {"type":"json_object"}` is equivalent to `ocr.format=json`.
- `max_tokens` / `temperature` / `top_p` / `stop` have no effect (OCR generates no tokens); `n>1`, `tools`/`functions`, and unknown part types return `400`.

#### Responses extension

- `input` is a string or item list; items support `message` / `input_text` / `input_image`; content parts accept the `text` / `image_url` aliases.
- At least one `input_image`; otherwise `400`.
- `previous_response_id`, `tools`, `function_call` / `function_call_output` / `reasoning` items are not supported.
- Non-streaming returns `object:"response"`, `output[]`, `output_text`, `usage`, `ocr`.
- Streaming events: `response.created`, `response.in_progress`, `response.output_item.added`, `response.content_part.added`, `response.output_text.delta`, `response.output_text.done`, `response.content_part.done`, `response.output_item.done`, `response.completed` (carrying `usage` and `ocr`).
- `usage` must include `input_tokens_details.cached_tokens` / `cache_write_tokens` and `output_tokens_details.reasoning_tokens`, otherwise the official OpenAI SDK may fail to parse it.

#### `POST /v1/ocr`

```json
{
  "model": "<model-id>",
  "images": [
    "https://example.com/page.jpg",
    "/data/pages/page-1.png",
    "file:///data/pages/page-2.png",
    {"path": "/data/pages/page-3.png"},
    "data:image/png;base64,..."
  ],
  "line_separator": "\n",
  "include_polygons": true,
  "include_scores": true,
  "include_det_scores": true
}
```

- `image` and `images` may appear together; `images` comes first, `image` after it.
- `images[]` elements may be strings or objects (`url` / `path` / `file` / `file_url` / `data_url` / `base64` / `image_url` / `data`).
- The response is `ocr.result`, with an additional `created`.
- No streaming.

#### `POST /v1/ocr/batch`

```json
{
  "continue_on_error": true,
  "requests": [
    {"id": "page-1", "image": "/data/pages/1.png", "format": "json"},
    {"id": "page-2", "images": ["https://example.com/2.jpg", "/data/pages/2b.png"], "format": "text", "include_polygons": false}
  ]
}
```

- `requests` may also be written as `inputs` / `items`.
- Each item supports `image` / `images`, `format` (text/json), and an `ocr` options object; top-level `format` / `line_separator` / `include_*` provide defaults.
- The response is HTTP 200, `object:"ocr.batch"`, with `results[]` corresponding one-to-one with the input order:

```json
{
  "object": "ocr.batch",
  "batch_size": 2,
  "succeeded": 2,
  "failed": 0,
  "skipped": 0,
  "e2e_ms": 40.1,
  "results": [
    {"index": 0, "id": "page-1", "status": "ok", "format": "json", "content": "{...}", "ocr": {}, "e2e_ms": 18.2},
    {"index": 1, "id": "page-2", "status": "ok", "format": "text", "content": "First line\nSecond line", "ocr": {}, "e2e_ms": 21.9}
  ]
}
```

- `continue_on_error=true` (default): a failed item does not affect later items; the failed item gets `status:"error"` + `error`.
- `continue_on_error=false`: after the first failure, remaining items get `status:"skipped"`.
- A duplicate `id` counts as an error for that item.
- The whole batch occupies one GPU slot; items run serially.

#### `GET /v1/ocr/info`

Returns capabilities, limits, defaults, and runtime state. Through the gateway use `?model=<model>`.

#### Image input forms

1. Data URL: `data:image/png;base64,...`
2. Bare base64 (standard or URL-safe)
3. `http://` / `https://` URL
4. Local path: absolute, `./` / `../` / `~/`, or a relative path with an image extension
5. `file://` URL (empty host or `localhost`)

Rules:

- `max_image_bytes` limits the decoded byte size.
- URLs default to ports 80/443, block private/loopback addresses, re-validate every redirect hop, allow at most 4 hops, and time out after `image_url_timeout_sec`.
- Local paths are controlled by `allow_local_image_paths` (default true); when `local_image_root` is non-empty, the `resolve()`d path must lie inside it.
- A missing local file → `400 image_not_found`; non-image content → `400 unsupported_image_type`.
- JPEG / PNG / WebP / BMP / TIFF / GIF are supported; decode failure returns `400`.

#### Errors

| HTTP | `code` | Scenario |
|---|---|---|
| 400 | `image_required` | No image |
| 400 | `invalid_image` | Invalid or undecodable base64/data URL |
| 400 | `invalid_image_source` | Invalid `file:` URL / path form |
| 400 | `local_image_paths_disabled` | Local paths disabled |
| 400 | `local_image_outside_root` | Local path outside `local_image_root` |
| 400 | `image_not_found` | Local file missing/unreadable/not a regular file |
| 400 | `invalid_image_url` | Not http(s), contains credentials, port not allowed, unresolvable |
| 400 | `private_image_url` | Private/loopback address not allowed |
| 400 | `unsupported_image_type` | Non-image content |
| 400 | `image_fetch_failed` | Download failed/timed out |
| 400 | `null` | Body is not a JSON object (`param` is also `null`) |
| 400 | `unsupported_parameter` | `n`, `tools`, `response_format`, unknown part, etc. |
| 400 | `too_many_images` | Exceeds `max_images` |
| 400 | `batch_too_large` | Exceeds `max_batch` |
| 400 | `duplicate_id` | Duplicate batch item id |
| 401 | `invalid_api_key` | API key missing or mismatched |
| 413 | `image_too_large` | Exceeds `max_image_bytes` |
| 503 | `server_busy` | Queue full or wait timed out |
| 503 | `not_ready` | Model not fully loaded |
| 500 | `internal_error` | Inference/internal exception |

Per-item batch errors do not change the HTTP status code (it stays 200).

#### Examples

```bash
# Chat Completions + ocr extension
curl 'http://127.0.0.1:8790/v1/chat/completions' \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "baidu/PP-OCRv6",
    "messages": [{"role": "user", "content": [
      {"type": "image_url", "image_url": "/data/pages/page.png"}
    ]}],
    "ocr": {"format": "json"}
  }'

# Native batch
curl 'http://127.0.0.1:8790/v1/ocr/batch' \
  -H 'Content-Type: application/json' \
  -d '{
    "requests": [
      {"id": "a", "image": "/data/pages/a.png", "format": "json"},
      {"id": "b", "images": ["/data/pages/b1.png", "/data/pages/b2.png"], "format": "text"}
    ]
  }'
```

```python
from openai import OpenAI

client = OpenAI(base_url="http://127.0.0.1:8790/v1", api_key="unused")
r = client.chat.completions.create(
    model="baidu/PP-OCRv6",
    messages=[{"role": "user", "content": [
        {"type": "image_url", "image_url": "/data/pages/page.png"}
    ]}],
    extra_body={"ocr": {"format": "json"}},
)
print(r.model_extra["ocr"]["images"][0]["lines"])
```

---

## 7. Management API `/api/v1`

The management API handles cached models, disk preload/unload, jobs, applications, telemetry, logs, and settings. **Do not use it for inference.** With `--management-auth`, every route except `POST /api/v1/auth/login` needs a session token (§1.1); without one it returns `403`.

### 7.1 Route index

| Group | Method | Path | Notes |
|---|---|---|---|
| Health/version | `GET` | `/health` | Liveness probe; `{status:"ok", version:"..."}`; unauthenticated |
| Health/version | `GET` | `/api/v1/version` | Daemon version |
| Auth | `POST` | `/api/v1/auth/login` | Log in with md5 password; returns a 24-hour token (no token required) |
| Auth | `POST` | `/api/v1/auth/logout` | Revoke the current token |
| Auth | `GET` | `/api/v1/auth/account` | The single account |
| Auth | `PUT` | `/api/v1/auth/password` | Change the password (md5 old/new) |
| Auth | `GET` | `/api/v1/auth/logins` | Login history |
| Models | `GET` | `/api/v1/models` | Cached models and resident instances; `{models:[...], loaded:[...]}` |
| Models | `POST` | `/api/v1/models/preload` | Async download bundle/weights, prepare runtime and derived runtime-cache directory; `200` when already preloaded, `202` with a job |
| Models | `POST` | `/api/v1/models/unload` | Stop resident and delete disk assets; synchronous |
| Models | `POST` | `/api/v1/models/clean` | Multi-model cleanup incl. derived runtime cache (`parts`); resident/preloading/busy models are skipped |
| Model policy | `GET` | `/api/v1/models/policy?model=...` | Warm/resident policy, resident state, estimated occupancy, and affected models (full version required) |
| Model policy | `PUT` | `/api/v1/models/policy` | Persist `on_demand`/`resident` policy per full model version |
| Model policy | `POST` | `/api/v1/models/warm` | Warm a model to resident ready (`202` + `job_id`, or `200` when ready); `409` with reason/affected models on shortage |
| Model policy | `POST` | `/api/v1/models/release` | Safely stop a resident model, keeping files and policy; `409` while active requests or background work |
| Model options | `GET` | `/api/v1/models/options?model=...` | Read `serve_options` and saved host/port |
| Model options | `PUT` | `/api/v1/models/options` | Save startup parameters |
| Model options | `DELETE` | `/api/v1/models/options?model=...` | Reset to bundle/server defaults |
| Jobs | `GET` | `/api/v1/jobs` | List jobs with `state`/`type`/`model`/`app` filters, pagination and retention |
| Jobs | `GET` | `/api/v1/jobs/{id}` | Job state, structured progress, and events |
| Jobs | `GET` | `/api/v1/jobs/{id}/events` | Job progress SSE |
| Jobs | `POST` | `/api/v1/jobs/{id}/cancel` | Cancel a job (shared across all subscribers) |
| Jobs | `POST` | `/api/v1/jobs/{id}/retry` | Retry a failed/canceled job without duplicating an in-flight download |
| System | `GET` | `/api/v1/system` | System and GPU inventory |
| System | `GET` | `/api/v1/gpu` | GPU devices and CUDA processes |
| System | `GET` | `/api/v1/gpu/history?seconds=300` | Recent GPU telemetry (10–900 s) |
| System | `GET` | `/api/v1/system/history?seconds=300` | GPU + CPU telemetry (alias of `gpu/history`) |
| System | `GET` | `/api/v1/resources` | Scheduler admission view |
| System | `GET` | `/api/v1/devices` | Visible devices (NVIDIA/AMD/Intel/CPU), RAM, runtime capabilities, cgroup limits |
| System | `GET` | `/api/v1/device-info` | Loopback-only device identity and hardware diagnostics |
| System | `GET` | `/api/v1/scheduler` | Residents, slots, queue, reservations, placement answers |
| Storage | `GET` | `/api/v1/storage` | Disk usage (bundles/models/runtimes/cache, plus `stale_models` and `runtime_cache` rollups) |
| Storage | `POST` | `/api/v1/storage/clean` | Clean the shared cache |
| Catalog | `GET` | `/api/v1/catalog` | Public FlashHub catalog search |
| Catalog | `GET` | `/api/v1/catalog/tags` | FlashHub categories |
| Catalog | `GET` | `/api/v1/catalog/{namespace}/{model}` | Resolve a model to repository/version |
| Settings | `GET` | `/api/v1/settings` | Typed global settings |
| Settings | `PATCH` | `/api/v1/settings` | Update writable fields |
| Data access | `GET` | `/api/v1/access/capabilities` | Loopback-only runtime account and ACL capability |
| Data access | `POST` | `/api/v1/access/check` | Loopback-only read/write check for one absolute path |
| Apps | `GET` | `/api/v1/apps` | FlashHub apps + local state |
| Apps | `GET` | `/api/v1/apps/installed` | Installed app registry |
| Apps | `GET` | `/api/v1/apps/{name}` | App manifest + local state |
| Apps | `GET` | `/api/v1/apps/{name}/status` | App state + live health |
| Apps | `POST` | `/api/v1/apps/{name}/install` | Install an app (async job) |
| Apps | `POST` | `/api/v1/apps/{name}/prepare` | Prepare default bundles (async job) |
| Apps | `POST` | `/api/v1/apps/{name}/setup` | Configure an app (never starts a model) |
| Apps | `DELETE` | `/api/v1/apps/{name}` | Uninstall app state |
| Logs | `GET` | `/api/v1/logs?kind=server&lines=200` | Tail logs |
| Logs | `GET` | `/api/v1/logs/download` | Download the full log |
| Live | `GET` | `/api/v1/ws` | System snapshots + job progress WebSocket |
| Metrics | `GET` | `/api/v1/metrics/summary` | All-time token totals plus today's requests, output speed, and TTFT |
| Metrics | `GET` | `/api/v1/metrics/timeseries` | Zero-filled token/request trend buckets (`minute`/`hour`/`day`) |
| Metrics | `GET` | `/api/v1/metrics/apps` | Token usage by app plus `today_total_tokens` |
| Metrics | `GET` | `/api/v1/metrics/categories` | Request category distribution (QA/coding/ASR/TTS/...) |
| Metrics | `GET` | `/api/v1/metrics/outcomes` | Task results by outcome (success/rejected/no-response/failed), counts, shares, average duration |
| Requests | `GET` | `/api/v1/requests` | Recent request records with filters and pagination |
| Requests | `GET` | `/api/v1/requests/{id}` | Request phase timing and detail by correlated `request_id` |
| Diagnostics | `GET` | `/api/v1/diagnostics/events` | Structured redacted events filterable by `request_id`/`job_id`/`model`/`kind`/`event`/`level` |
| Diagnostics | `GET` | `/api/v1/diagnostics/report` | Shareable redacted report plus permission explanation |
| Docs | `GET` | `/`, `/console/`, `/docs`, `/openapi.yaml` | Embedded console, model console, Swagger UI, contract |

### 7.2 Model object

A `models[]` element from `GET /api/v1/models`:

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "requested": "thinkingmachines/Inkling-2-Mini",
  "version_pinned": false,
  "bundle_ref": "flashcli-bundle/inkling_2_mini_nvfp4:1.0.0",
  "cache_key": "...",
  "variant": "...",
  "bundle_cached": true,
  "weights_cached": true,
  "serve": true,
  "capabilities": ["openai.chat"],
  "bundle_bytes": 123456,
  "runtime_id": "...",
  "runtime_bytes": 123456,
  "weights_bytes": 123456,
  "weights_key": "...",
  "weights_source": "huggingface",
  "weights_repo": "...",
  "weights_revision": "...",
  "runtime_cache_bytes": 123456,
  "runtime_cache_capacity_bytes": 21474836480,
  "runtime_cache_over_capacity": false,
  "directory": "...",
  "preload": "preloaded",
  "resident": "ready",
  "active_requests": 0,
  "last_used": "2026-11-25T10:00:00Z"
}
```

- `model`: normalized external id (`namespace/model:version`). The cache identity is `(model_name, model_version, device_tag)`; the list returns one row per model+version.
- `runtime_cache_bytes` / `runtime_cache_capacity_bytes` / `runtime_cache_over_capacity`: actual bytes under `models/derived` for this bundle ref, the runtime-cache budget declared by the environment overlay currently selected for the host (when declared), and whether actual usage exceeds it (warning/status only, never a rejection). The list uses the current host selection, not the `env_key` recorded when the bundle was cached.
- `weights_key` / `weights_source` / `weights_repo` / `weights_revision`: the ready weights cache actually in use (a v4 manifest may declare an `alternates` hub; local cache is checked across all declared sources before choosing one to download).
- `bundle_ref`: the resolved internal ref the daemon currently routes to (display/diagnostics only; requests never accept it). When the cache holds several publishes of one identity, only this ref is shown; the others stay internal.
- `requested` / `version_pinned`: the external id as originally requested and whether it carries an explicit version. Resync uses them to keep a pinned version and re-resolve only a versionless id to the current default version. `model` and the underlying local bundle marker are always versioned; a versionless `requested` is only the display/resolution form recorded from the original request.
- `repo` is not part of the identity or cache key. The list is scoped to the current device tag; legacy markers without a tag are accepted as current, caches from another device are hidden but stay on disk until cleaned.
- `preload`: `absent` / `preloading` / `preloaded` / `unloading` (disk state).
- `resident`: `stopped` / `starting` / `ready` / `busy` / `draining` / `stopping` (scheduler state).
- `capabilities`: effective host-owned routes for the runtime cell currently selected for the host. `null` means script/native or unknown; `[]` explicitly disables host inference routes.
- `loaded[]` lists resident instances (`model`, `state`, `endpoint`, `pid`, `loaded_at`, `capabilities`, `vram_bytes`, `output_tokens_per_second`, `active_requests`); `GET /api/v1/ws` uses the same enriched view.
- `access`: `{source_type, scope, allowed_methods[], restriction_reason?}`. `source_type` is `vendor` or `third_party`; `scope` is `vendor_only` or `third_party`; `allowed_methods` lists callable capabilities. A vendor-only model rejects gateway calls even when the caller knows its id (`403 model_restricted`), and a disallowed capability returns `403 method_restricted`. Both `GET /api/v1/models` and gateway `/v1/models` expose this metadata.
- `adaptation`: `{runtime, runtime_keys[]?, min_version, download_bytes, temp_space_bytes, startup_peak_vram_bytes, startup_peak_ram_bytes, sources{}}`. `sources` tags each value as `measured`, `declared`, `estimated`, or `unknown`; unknown values stay zero instead of being invented. `download_bytes` is measured from cached bundle/weights/runtime bytes, declarations come from the manifest `adaptation` block, and staging space falls back to an estimate of the download size.
- `availability`: `{state, reason?, message?, devices[]?}` where `state` is `compatible`, `incompatible` (no matching runtime or not servable), `resource_unavailable` (temporarily insufficient GPU/RAM), or `unknown` (not cached or metadata unavailable). The same `model` key carries per-version metadata, so `namespace/model:1.0.0` and `:2.0.0` appear as separate rows with their own access/adaptation/availability.

### 7.3 preload

```http
POST /api/v1/models/preload
Content-Type: application/json
```

```json
{
  "model": "thinkingmachines/Inkling-2-Mini",
  "force": false,
  "refresh": false
}
```

| Field | Notes |
|---|---|
| `model` | FlashHub `namespace/model[:version]` id (bundle refs are internal) |
| `force` | Re-list/re-download cached bundle and weights (desktop "resync" repair); `409` while resident |
| `refresh` | Re-resolve a `namespace/model` through FlashHub without the alias cache; ignored for a local dev bundle path |
| `repo` | Optional advanced resolution hint when the model has multiple publishes; never part of the identity or cache key. Also read from `X-Flashcli-Repo`. |

Local-first: a versioned id uses the exact cached version, a versionless id uses the latest cached version (repairing it when incomplete), and only a miss asks FlashHub. Admission reads the bundle manifest first, so VRAM/RAM/GPU-count requirements are rejected before a large download. Resolved aliases persist across restarts and are re-resolved only by `refresh=true`, a device change, removing the alias file, or unloading/cleaning the cached ref.

Response:

- `200`: already preloaded.
- `202`: a job started or is being reused.

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "preload": "preloading",
  "job_id": "job_...",
  "state": "running"
}
```

A completed preload returns `200` with `{"model": "...", "preload": "preloaded"}`.

Other statuses: `400` invalid request, `409` resync while resident or admission/resource requirements not met, `501` when the bundle form does not support preparation.

### 7.4 unload

```http
POST /api/v1/models/unload
```

```json
{"model": "thinkingmachines/Inkling-2-Mini", "wait_seconds": 0, "force": false}
```

- Resident, active requests, or still preloading → `409 model_busy`.
- `wait_seconds > 0`: wait for leases and serve-host background work to drain; timeout still `409`.
- `force: true`: stop the process, cancel active requests (and an in-flight preload), then delete.
- Shared bundle/weights/runtime stay while another cached bundle ref references them; the ref's derived runtime cache is per ref/version and is removed with it.
- Local-first: refs come from the cached markers/alias (and a pending preload intent); FlashHub is not consulted, and a versionless id follows the ref it currently routes to. Aliases that point at the deleted ref are dropped.
- Synchronous response:

```json
{
  "model": "thinkingmachines/Inkling-2-Mini:1.0.0",
  "preload": "absent",
  "removed": true,
  "freed_bytes": 123456789,
  "shared_bundle": false,
  "shared_weights": false,
  "shared_runtime": false
}
```

Other statuses: `400` invalid request, `409 model_busy`, `500` cleanup failure.

### 7.5 clean

```http
POST /api/v1/models/clean
```

```json
{"models": ["thinkingmachines/Inkling-2-Mini", "Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B:1.0.0"]}
```

- Optional `parts` selects cleanup subsets (`all` default, or `runtime_cache`); `{"models":["..."],"parts":["runtime_cache"]}` removes only the derived runtime cache while keeping the bundle/weights/runtime. Invalid parts return `400`.
- A versioned id removes that identity; a versionless id removes every cached version of the model name. At most 100 ids per request.
- Resident, busy, and preloading refs are skipped (including `parts: ["runtime_cache"]`); the identity's other refs/markers are still repaired.
- By default bundle, weights, runtime, and derived runtime cache are removed. Shared weights/runtime are retained while another cached bundle ref references them.
- Aliases that point at the removed refs are dropped; the lookup is local-first and never calls FlashHub. Each result carries the requested model id; no resolved ref or `requested_model` field is returned.
- Returns `freed_bytes` and `results[]` (each with `model`, `removed`, `freed_bytes`, `skipped`, `shared_bundle`, `shared_weights`).

Model startup parameters use the same `model` key: `GET /api/v1/models/options?model=...` returns `{model, host, default_host, public_host, port, restart_required, options[]}`; `PUT /api/v1/models/options` takes `{model, host?, port?, options{}}` and returns the saved document; `DELETE /api/v1/models/options?model=...` resets to the bundle/server defaults. Saving while the model is resident does not change the running process; unload and start it again.

### 7.6 Model policy, warm, and release

Policy and lifecycle operations require a **full versioned id** (`namespace/model:version`); a versionless id returns `400`.

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/models/policy?model=<id>` | Read one version's policy view; without `model`, list all persisted policies and controlled residents |
| `PUT` | `/api/v1/models/policy` | `{"model":"<full id>","policy":"on_demand"|"resident"}`; persists per full version |
| `POST` | `/api/v1/models/warm` | `{"model":"<full id>"}`; returns `202` + `job_id` while warming, `200` when already ready |
| `POST` | `/api/v1/models/release` | `{"model":"<full id>"}`; stops the resident process, keeping cached files and policy |

- Policy views include `policy`, `policy_persisted` (true: policies survive a daemon restart), `resident_persisted` (false: resident processes do not survive a restart; call `warm` again), `state`, `preload`, `devices`, `active_requests`, `can_stop`/`stop_blocked_reason`, `estimated_occupancy` (`gpu_count`, estimated/declared VRAM and RAM, `vram_headroom_mib`), and `affected_models[]` (other controlled models with their resident state/policy/requests/protected flag).
- `resident` policy protects the model from idle/preemptive eviction; it does not start the process. `on_demand` is the default.
- `warm` starts a `warm` job. When the job reaches `done`, the model is resident and ready (`resident=ready`). If placement cannot be satisfied the request returns `409` with `code=no_placement`, `reason` (`resource_exhausted` or `no_compatible_runtime`), `model`, and `affected_models[]` so callers can see what occupies the host.
- `release` refuses while requests hold leases (`409 active_requests`) or serve-host background work is running (`409 background_busy`); otherwise it stops the process and returns `{model, released, resident, preload, files_retained}`, leaving disk assets, preload state, and saved policy untouched.
- Policy actions that start work return a job id; long operations are always observable through `/api/v1/jobs/{id}` and `/api/v1/jobs/{id}/events`.

### 7.7 Jobs

Job handles from `POST .../preload`, app install/prepare/setup:

| Method | Path | Notes |
|---|---|---|
| `GET` | `/api/v1/jobs?state=&type=&model=&app=&limit=50&offset=0` | Filtered, paginated job list with `total`, `retention_seconds`, and `capabilities` |
| `GET` | `/api/v1/jobs/{id}` | Full job snapshot with progress and events |
| `GET` | `/api/v1/jobs/{id}/events` | SSE, `event: progress` + JSON payload, then `event: done` + `{}` |
| `POST` | `/api/v1/jobs/{id}/cancel` | Cancel; returns `{job_id, state}`; `409` when it cannot be cancelled |
| `POST` | `/api/v1/jobs/{id}/retry` | `202` with a replacement job, or `200` with `reused=true`/`complete=true` |

- `type`: `preload` / `app-install` / `app-prepare` / `app-setup` / `warm`.
- `model` is present on model jobs (the external model id); `app` is present on app jobs.
- `state`: `running` / `done` / `failed` / `canceled`.
- Job fields: `phase`, `error_code` (`canceled`, `timeout`, `resource_exhausted`, `incompatible`, `network_error`, `not_found`, `job_failed`), `retryable`, `started_at`/`updated_at`/`finished_at`, `completed_bytes`, `total_bytes`/`percent` (both `null` when the expected size is unknown—progress is never invented), `files_done`/`files_total`, `speed_bps`, `source` (the actual download source), and capability flags `pause_supported` (false), `resume_supported` (true; resume/retry reuses the downloaded partial files), `shared_cancel_supported` (true; one cancel stops the job for all SSE/WebSocket subscribers).
- Each `events[]` item is `{time, phase, message?, completed_bytes, total_bytes?, percent?, files_done?, files_total?, speed_bps?, source?}`; progress text names the model id (never an internal bundle ref) and also streams over `/api/v1/ws`.
- Finished jobs remain listed for `retention_seconds` (default 24 h); running jobs are never pruned. Reloading the browser or reconnecting a job stream finds the job through `GET /api/v1/jobs`; a disconnect or restart can retry a failed/canceled job through `/retry`, which returns the already-running job for the same target instead of duplicating a download.

### 7.8 Settings

`GET /api/v1/settings` returns the single typed settings document:

```json
{
  "mirror": {"enabled": false, "pip_index_url": "...", "hf_endpoint": "...", "git_proxy": "...", "install_repo": "..."},
  "flashhub": {"license_code_set": false, "license_code_masked": ""},
  "scheduler": {
    "vram_headroom_mib": 512,
    "max_loaded": 0,
    "idle_stop_seconds": 600,
    "resident_start_wait_seconds": 10,
    "resident_start_timeout_seconds": 120,
    "queue_timeout_seconds": 120,
    "placement_wait_seconds": 120,
    "inference_wait_seconds": 30,
    "queue_max": 64,
    "inference_queue_max": 16,
    "non_gated_timeout_seconds": 30,
    "min_residency_seconds": 60,
    "starvation_seconds": 60,
    "switch_cooldown_seconds": 60,
    "auto_pull": true,
    "cpu_fallback": "no-gpu-runtime"
  },
  "server": {"addr": "...", "auth_enabled": false, "version": "..."},
  "paths": {"home": "...", "bundles": "...", "models": "..."},
  "writable": ["mirror.enabled", "flashhub.license_code", "scheduler.idle_stop_seconds", "scheduler.max_loaded"]
}
```

`PATCH /api/v1/settings` accepts only:

```json
{
  "mirror": {"enabled": true},
  "flashhub": {"license_code": "FH-XXXX-XXXX-XXXX-XXXX"},
  "scheduler": {"idle_stop_seconds": 0, "max_loaded": 0}
}
```

- `scheduler.idle_stop_seconds`: 0 disables idle stop; default 600; stored in `$FLASHCLI_HOME/flashserver/settings.json`.
- `scheduler.max_loaded`: 0 means no slot limit; a smaller value never stops a running model and applies to the next start.
- `flashhub.license_code`: persists a runtime License override in `$FLASHCLI_HOME/flashserver/settings.json` (mode 0600) and immediately re-reports the device to FlashHub asynchronously; the PATCH does not wait for the upload, and a failed report is retried up to 3 times with exponential backoff (see `device_identity_spec.md`). It takes precedence over the daemon config and `FLASHCLI_LICENSE_CODE`; an empty string clears the report code and shadows those fallback values. `GET /api/v1/settings` returns only `flashhub.license_code_set` and `flashhub.license_code_masked`; the full code is available only through the loopback-only `GET /api/v1/device-info` diagnostics payload.
- Other scheduler/server fields are read-only and require editing the daemon config plus a restart. Unknown sections or non-writable fields return `400`.

### 7.9 System, devices, scheduling, and storage

- `GET /api/v1/version`: `{version}` of the running daemon.
- `GET /api/v1/system`: `version`, protocol/runtime ABI versions, OS/arch, WSL flag, auth/autostart, host/kernel/driver, NVIDIA CUDA/SM/torch index, AMD ROCm/gfx/runtime tag, or Intel accel/runtime capabilities, start time, uptime, loaded count, `gpu[]` inventory, CPU/RAM counters, and `disk` (`path`, `total_bytes`, `used_bytes`, `free_bytes`, `used_pct`) for the data-home filesystem.
- `GET /api/v1/gpu`: GPU devices plus CUDA processes.
- `GET /api/v1/gpu/history?seconds=300` and `GET /api/v1/system/history?seconds=300`: recent telemetry samples (`seconds` 10–900; `system/history` is the GPU+CPU alias).
- `GET /api/v1/resources`: scheduler admission view (`gpu[]`, `loaded[]`, counts).
- `GET /api/v1/devices`: visible inventory from the unified GPU snapshot: NVIDIA GPUs (`nvidia-smi`/NVML, including unified-memory SoCs), AMD GPUs (`amd-smi`/`rocminfo` on native Linux), Intel GPUs (native Windows DXGI + Level Zero + WDDM counters; Windows+WSL Linux `/dev/dxg` + DXCore/D3DKMT with independently probed ZE/SYCL capabilities), the CPU, RAM, cgroup limits, and `vram_headroom_mib`. Device payloads carry `kind` (`cuda`/`rocm`/`ze`/`cpu`), `vendor`, `accel`, `form_factor`, `runtimes` (`{name, version?}`), and `unified_memory`; the inventory also exposes the host primary `runtime_tag` and `runtimes`. Memory fields represent GPU-usable memory reported by the device/runtime; Intel integrated `unified_memory: true` devices use the WDDM/DXCore shared-memory budget and usage (capped by available host/guest memory on Windows+WSL), not an unconditional host-pool view, and are not additive with the CPU/RAM row. Token and runtime rules are owned by [accelerator_runtime_standard.md](accelerator_runtime_standard.md). AMD WSL and native-Windows AMD devices are out of scope; native Linux Intel probing is follow-up work.
- `GET /api/v1/device-info`: loopback-only; returns the persistent device identity (`device_id`, `device_id_source`, `device_id_origin`, `gpu_model`, `device_kind`) plus the exact FlashHub device-report payload (including the optional `license_code` and DMI hardware vendor/model/serial) for the desktop Settings → About dialog. Hardware/runtime changes update report fields without rotating `device_id`; only an explicit refresh (`flashserver-setup refresh-device-id --yes`, or the desktop/Agent preview-then-confirm flow) changes it, and only when the derived id differs. Remote callers get `403`; inference requests and responses never carry these values.
- `GET /api/v1/access/capabilities` and `POST /api/v1/access/check`: loopback-only diagnostics for the desktop data-access setting. `capabilities` reports the runtime service account and whether the POSIX ACL workflow is available; `check` reports whether that account can read/write an absolute path without changing it. A missing path returns `200` with `readable: false` and a reason.
- `GET /api/v1/scheduler`:

```json
{
  "slots": {"used": 1, "max": 0},
  "resident": [],
  "queue": [],
  "reservations": [
    {"model": "...", "state": "ready", "devices": ["cuda:0"], "active_requests": 0, "vram_bytes": 1073741824, "output_tokens_per_second": 42.5, "started_at": "...", "last_used": "..."}
  ],
  "active_leases": 0,
  "waiters": 0,
  "vram_headroom_mib": 512,
  "requirements": [
    {"model": "...", "gpu_count": 1, "min_vram_mib": 8192, "min_ram_mib": 0, "gpu_compatible": true, "gpu_cells": ["..."], "gpus": ["cuda:0"], "cpu_compatible": false, "cpu_admitted": false, "reason": null}
  ]
}
```

- `requirements` reports, per cached serve bundle, whether a GPU runtime cell matches, which devices satisfy `gpu_count` and the VRAM need (`min_vram_mib + vram_headroom_mib`, or the legacy 6144 MiB floor), whether a CPU runtime exists, and the no-placement reason (`no_compatible_runtime` / `resource_exhausted`). On unified-memory devices the need is checked against the shared host pool (`MemTotal`/`MemAvailable`, cgroup-limited), and multiple unified GPUs consume that pool cumulatively. Placement is host-only; bundles never select devices.
- `GET /api/v1/storage`: `areas[]`, each `{name, path, bytes, rollup}`; areas are `bundles`, `models`, `runtimes`, `cache`. `stale_models` and `runtime_cache` are informational rollups (`rollup: true`) whose bytes are already inside the other areas (`runtime_cache` is part of `models`), so do not add them to the total.
- `POST /api/v1/storage/clean`: `{"targets":["cache"]}` (or `{"targets":["stale_models"]}`); returns `{freed_bytes, targets}`. `cache` removes the download cache, base Python, uv tools, and cached model data from another device or unidentifiable legacy markers; `stale_models` removes only that model data. Assets still referenced by the current device are kept; derived runtime caches are never removed by shared cache clean. `runtimes`/`all` are rejected with `400`: remove current model bundles/weights/runtimes/runtime caches per model id via `/api/v1/models/clean` (CLI: `flashcli bundle clean`). The CLI `flashcli cache clean` removes only `cache`/`python`/`tools` and deliberately leaves `stale_models` to the daemon/API.

### 7.10 Logs and WebSocket

- `GET /api/v1/logs?kind=server|model&model=<model>&lines=200&since=<unix>`: returns `{kind, model?, lines[]}`, oldest first; `kind` defaults to `server`, `model` is required when `kind=model`, and `lines` is 1–2000.
- `GET /api/v1/logs/download?kind=server|model&model=<model>`: plain-text attachment.
- `GET /api/v1/ws`: WebSocket; sends `hello`, then a `system` snapshot about every 2 seconds, model snapshots about every 2 seconds (cached), storage snapshots about every 60 seconds, `job` progress messages, mirror state, and streamed log lines. The `models` snapshot uses the same enriched view as `GET /api/v1/models`. With a token, pass `?token=`.

### 7.11 Catalog and apps

- `GET /api/v1/catalog?q=&tag=&sort=updated|downloads&page=1&page_size=20`: `{repos[], total, page, page_size, organization_id}`. flashserver applies its internal device filter; an unbound device gets an empty list (no public fallback).
- `GET /api/v1/catalog/tags`: `{tags:[{id,name,name_cn}]}`.
- `GET /api/v1/catalog/{namespace}/{model}?version=&repo=`: `{repo, versions[], total}`.
- `GET /api/v1/apps?search=&domain=&page=&page_size=` → `{apps[], total}`; `GET /api/v1/apps/installed` → `{apps: {<name>:<version>: AppState}}` (registry keyed by name/version).
- `GET /api/v1/apps/{name}[?version=]` → `{manifest, name, version, local?}`; `GET .../status` → `AppState` with live health. Applications are keyed by FlashHub name (`name[:version]`); `version` pins an exact version.
- `POST .../install` requires `{"install_command":"run|skip|client"}` and accepts `version`, `bundles`, `client_os`, `client_arch`, `force`; it returns a `202` job. It prepares every `default: true` bundle and never starts a model.
- `POST .../prepare` (and the model stage of `install`) accepts `version` and `bundles` and returns a `202` job. It prepares models through the same preload job/state as `POST /api/v1/models/preload`: the model appears as `preload: preloading` in `/api/v1/models`, its job is the shared preload job, and unload/clean treat it as in progress.
- `POST .../setup[?async=1]` accepts `setup_scripts` and `client_home`; it runs the confirmed scripts and records the gateway connection. Without `async` it returns the resulting `AppState`; `async=1` returns a `202` job.
- `DELETE /api/v1/apps/{name}[?purge_models=1]` uninstalls the app state; model caches are kept unless `purge_models=1`.
- Application detail/status `local` payloads expose `models[].model` only; the registry-stored bundle ref is internal. The catalog list's `model_bundles` entries are FlashHub hints (bundle refs), not executable model ids. Inference always goes through `/v1`; there is no app-level model start/stop.

### 7.12 Metrics and request analytics

flashserver records every gateway request (`/v1/*`) in a local SQLite database at `$FLASHCLI_HOME/flashserver/analytics.db`. Recording happens after the response completes and never blocks or fails inference; if the store cannot be opened, analytics are disabled for the process and the gateway keeps serving. Each record stores app, model, category, endpoint, method, status, error, stream flag, input/output/total tokens, TTFT, duration, output tokens/sec, and request phase timing (`queue_ms`, `load_ms`, `prefill_ms`, `decode_ms`, `cold_start`, `model_switched`, `device`, `end_reason`). Token counts come from the response `usage` object (OpenAI, Anthropic, Responses, and bundle-reported `prompt_tokens`/`completion_tokens`) when present; otherwise output tokens are estimated from the returned content. TTFT is the time to the first response byte (JSON body or first streamed SSE event). Streaming responses are parsed incrementally without buffering the whole stream; non-streaming JSON bodies are buffered up to 4 MiB for usage extraction.

- Attribution: the `X-Flashcli-App` request header names the app; when absent the User-Agent product token is used, else `unknown`.
- Category: inferred from the route (chat→`qa`, embeddings→`embedding`, speech synthesis→`tts`, transcriptions→`asr`, images→`image`, video→`video`, OCR→`ocr`, translation→`translation`, music→`music`, moderation→`moderation`, realtime→`realtime`, others→`other`); chat requests whose prompt contains code markers are `coding`. `X-Flashcli-Category: <category>` overrides it.
- Time range (timeseries/apps/categories/requests): `range=today` (default; local midnight to now) or `1h`/`6h`/`24h`/`7d`/`30d`/`all`; or explicit `from`/`to` in RFC3339, `YYYY-MM-DD`/`YYYY-MM-DDTHH:MM[:SS]`, or unix seconds/milliseconds. Invalid ranges and `to < from` return `400`.
- `GET /api/v1/metrics/summary`: `{total_input_tokens,total_output_tokens, total_tokens,today_requests,today_success_requests,today_error_requests, today_input_tokens,today_output_tokens,today_total_tokens,today_avg_ttft_ms, today_latest_ttft_ms,today_avg_output_tokens_per_second, today_latest_output_tokens_per_second}`. `total_*` covers all records since first run; `today_*` covers the current local day, where `latest` is the most recent request with a non-zero value.
- `GET /api/v1/metrics/timeseries?range=|from=&to=&interval=`: `{from,to,range, interval,points:[{time,requests,input_tokens,output_tokens,total_tokens, avg_ttft_ms,output_tokens_per_second}]}`. `interval` is `minute`, `hour`, or `day` (auto-selected when omitted); buckets are aligned in local time, zero-filled, and capped at 5000.
- `GET /api/v1/metrics/apps?range=|from=&to=`: `{from,to,range, today_total_tokens,total_requests,total_tokens,apps:[{app,requests, input_tokens,output_tokens,total_tokens,request_share,token_share,share}]}`.
- `GET /api/v1/metrics/categories?range=|from=&to=`: `{from,to,range, total_requests,total_tokens,categories:[{category,requests,tasks, input_tokens,output_tokens,total_tokens,request_share,token_share,share}]}` (`tasks` is an alias of `requests`).
- `GET /api/v1/metrics/outcomes?range=|from=&to=`: `{from,to,range,total_requests, avg_duration_ms,outcomes:[{outcome,label,requests,share,avg_duration_ms}]}`. Outcomes are always returned in the order `success` (成功), `rejected` (未采用, submission failed before reaching a model), `no_response` (未回传, submitted but no response came back), `failed` (失败, downstream returned a failure). `range` defaults to `today`.
- `GET /api/v1/requests?range=|from=&to=&app=&model=&category=&status=&request_id=&limit=50&offset=0`: `{total,limit,offset,from?,to?,requests:[{id,request_id,time,app,model, category,endpoint,method,status,outcome,error,stream,input_tokens, output_tokens,total_tokens,ttft_ms,duration_ms,output_tokens_per_second, queue_ms,load_ms,prefill_ms,decode_ms,cold_start,model_switched,device, end_reason}]}`, newest first. `limit` is 1–500; `status` is `success`, `error`, or an HTTP status code; `request_id` correlates with the gateway `X-Request-Id` response header.
- `GET /api/v1/requests/{id}` returns one record by correlated `request_id` (`404` when unknown). Phase timings: `queue_ms` is scheduler admission/eviction wait (`0` when admitted immediately); `load_ms` is cold-start/model-switch startup wait (`0` on a warm resident); `prefill_ms` is the time to the first output token and `decode_ms` is generation time after it. Overlap is possible (`queue_ms + load_ms` both occur on a cold start that waited for placement); both `prefill_ms` and `decode_ms` are `null` when the attempt ended before the phase (rejected, client closed, no response, upstream failure), and `0` is a real measurement rather than missing data. `end_reason` is `completed`, `rejected`, `client_closed`, `upstream_error`, `upstream_timeout`, or `no_response`; `device` is the runtime device (for example `cuda:0`).
- Running-model fields: `GET /api/v1/models` (`loaded[]`), `GET /api/v1/scheduler` (`resident[]`, `reservations[]`), and the WebSocket `models` snapshot include `vram_bytes` (per-PID sum from the GPU process table, cached ~2 s), `output_tokens_per_second` (recent analytics average), and `active_requests`.

### 7.13 Diagnostics and logs

Structured diagnostics are a bounded in-memory ring (newest first) written by the gateway, catalog resolver, scheduler/policy actions, and job lifecycle.

- `GET /api/v1/diagnostics/events?request_id=&job_id=&model=&kind=&event=&level=&since=&limit=100&offset=0`: `{events:[{id,time,level,kind,event,request_id?,job_id?,model?,message,details?}], total, limit, offset}`. `kind` is `catalog`, `resource`, `inference`, `permission`, `job`, or `server`; `level` is `debug`/`info`/`warning`/`error`; `since` accepts unix seconds or RFC3339. `limit` is 1–500; invalid filters return `400`.
- Traced failure categories include catalog lookup failures/timeouts (`catalog_timeout`, `catalog_unavailable`), resource shortages (`resource_shortage` with reason/model), inference failures/timeouts (`inference_failed`, `inference_timeout`, with upstream status and phase), permission denials (`permission_denied` for `model_restricted` / `method_restricted`), and job failures (`job_failed`, `job_canceled`, `job_done`).
- `GET /api/v1/diagnostics/report` accepts the same filters (capped at 200 events) and returns `{generated_at, server, permissions, counts, total_events, events, jobs, redaction}`. `permissions` explains whether token authentication is enabled, which headers are accepted, gateway vs management access, and the loopback-only routes; `redaction` states that credentials, conversation/request/response bodies, user/home paths, and device unique identifiers are excluded or redacted.
- Both endpoints are redacted at write time: `Authorization`/`Bearer`, tokens, API keys, cookies, device ids/UUIDs and serials, conversation body fields (`content`, `prompt`, `messages`, `input`, `output`, `body`, ...) are replaced with `***`, and user paths become `<path>`. The report never includes raw server logs, so sharing it does not leak conversation text. Both endpoints follow the same token policy as other `/api/v1/*` routes; event filtering by `request_id` uses the gateway `X-Request-Id` header.

### 7.14 Management examples

```bash
# preload
curl -X POST http://127.0.0.1:8790/api/v1/models/preload \
  -H 'Content-Type: application/json' \
  -d '{"model":"thinkingmachines/Inkling-2-Mini"}'

# inspect a job
curl http://127.0.0.1:8790/api/v1/jobs/<job_id>

# unload (force)
curl -X POST http://127.0.0.1:8790/api/v1/models/unload \
  -H 'Content-Type: application/json' \
  -d '{"model":"thinkingmachines/Inkling-2-Mini","force":true}'

# read/update settings
curl http://127.0.0.1:8790/api/v1/settings
curl -X PATCH http://127.0.0.1:8790/api/v1/settings \
  -H 'Content-Type: application/json' \
  -d '{"mirror":{"enabled":true},"scheduler":{"idle_stop_seconds":900}}'
```

---

## 8. Error reference

### 8.1 Gateway scheduling/validation

| HTTP | `code` | Meaning |
|---|---|---|
| 400 | `model_required` | Missing `model` |
| 400 | `invalid_model` | `model` is not a FlashHub `namespace/model` id |
| 400 | `model_conflict` | Body/form and query `model` differ |
| 400 | `unsupported_capability` | Model does not declare the route capability |
| 400 | `model_not_servable` | Bundle has no serve entry or its serve mode is not a Python engine |
| 400 | `null` | Unparsable body (`param` is also `null`; no code is invented) |
| 400 | `invalid_multipart` | Invalid multipart body |
| 403 | `model_restricted` | Model is restricted to vendor-only use (`permission_error`) |
| 403 | `method_restricted` | Capability/method is not allowed for this model (`permission_error`) |
| 404 | `model_not_found` | Model unavailable |
| 404 | `not_found` | Unknown reserved path |
| 405 | `method_not_allowed` | Wrong method on a standard path |
| 413 | `request_too_large` | Request body too large |
| 422 | `model_not_resolvable` | Catalog returned an incomplete/ambiguous version or an invalid bundle identity |
| 429 | `queue_full` | Queue full |
| 499 | `client_closed` | Client disconnected |
| 501 | `custom_websocket_unsupported` | Custom WS unsupported |
| 501 | `capability_not_implemented` | Host does not implement the declared capability |
| 502 | `model_start_failed` | Resident start failed |
| 502 | `proxy_error` | Child endpoint unreachable |
| 503 | `model_preparing` | Preloading |
| 503 | `model_starting` | Resident starting |
| 503 | `no_placement` | No placement available |
| 503 | `catalog_unavailable` | FlashHub catalog unavailable |

Bundle-owned standard routes (chat, images, videos, audio, …) can additionally return the child serve's errors, notably `429 rate_limit_exceeded` (`type: rate_limit_error`, `Retry-After: 5`) when the inference slot is busy.

### 8.2 Category interfaces

| Category | Main error codes |
|---|---|
| Image generation | `invalid_request_error` (invalid/unsupported field or extension), `request_too_large`, `rate_limit_error`, generic `500` |
| Video generation | `invalid_request_error`, `request_too_large`, `404` unknown/expired job, `rate_limit_error`, generic `500` |
| ASR | `invalid_request_error`, `model_not_found`, `audio_too_long`, `unsupported_parameter`, `inference_failed`, `model_overloaded` |
| TTS | `missing_required_parameter`, `invalid_value`, `string_above_max_length`, `request_too_large`, `unsupported_value`, `unsupported_parameter`, `server_error` (single OpenAI envelope) |
| Audio separation | `invalid_input`, `unsupported_audio_format`, `unsupported_stem`, `unsupported_separation_capability`, `file_not_found`, `separation_failed` |
| Video erase | `video_required`, `mask_required`, `unsupported_parameter`, `invalid_video`, `invalid_image`, `invalid_archive`, `invalid_media_url`, `private_media_url`, `local_media_paths_disabled`, `local_media_outside_root`, `invalid_api_key`, `job_not_found`, `file_not_found`, `media_too_large`, `frames_limit_exceeded`, `pixels_limit_exceeded`, `inline_limit_exceeded`, `server_busy`, `not_ready`, `request_timeout`, `internal_error` |
| OCR | `image_required`, `invalid_image`, `invalid_image_source`, `local_image_paths_disabled`, `local_image_outside_root`, `image_not_found`, `invalid_image_url`, `private_image_url`, `unsupported_image_type`, `image_fetch_failed`, `unsupported_parameter`, `too_many_images`, `batch_too_large`, `duplicate_id`, `invalid_api_key`, `image_too_large`, `server_busy`, `not_ready`, `internal_error` |

---

## 9. Client examples

### 9.1 OpenAI Python SDK

```python
from openai import OpenAI

client = OpenAI(
    base_url="http://127.0.0.1:8790/v1",
    api_key="unused",  # any value when no token is configured
)

# Chat
resp = client.chat.completions.create(
    model="thinkingmachines/Inkling-2-Mini",
    messages=[{"role": "user", "content": "Hello"}],
)
print(resp.choices[0].message.content)

# Translation (LLM)
tr = client.chat.completions.create(
    model="Tencent-Hunyuan/Hy-MT2-7B",
    messages=[{"role": "user", "content": "Translate to English: 你好，世界"}],
)
print(tr.choices[0].message.content)

# ASR
with open("speech.wav", "rb") as f:
    tx = client.audio.transcriptions.create(
        model="Qwen/Qwen3-ASR-1.7B-with-Qwen3-ForcedAligner-0.6B",
        file=f,
        response_format="verbose_json",
    )
print(tx.text)

# TTS
with client.audio.speech.with_streaming_response.create(
    model="k2-fsa/OmniVoice",
    voice="alloy",
    input="Hello, world",
    response_format="wav",
    extra_body={
        "reference_audio": "/data/ref.wav",
        "reference_text": "Hello",
        "language": "en",
    },
) as response:
    response.stream_to_file("out.wav")

# Another published TTS model (standard voice selection)
with client.audio.speech.with_streaming_response.create(
    model="netease-youdao/Confucius4-TTS",
    voice="alloy",
    input="你好，世界",
    response_format="wav",
) as response:
    response.stream_to_file("out-2.wav")
```

### 9.2 Anthropic SDK / Claude Code

```bash
export ANTHROPIC_BASE_URL=http://127.0.0.1:8790
export ANTHROPIC_API_KEY=<token-if-configured>
claude --model thinkingmachines/Inkling-2-Mini
```

Anthropic clients use the root URL (without `/v1`); `/v1/models` returns the Anthropic shape when `anthropic-version` is present.

### 9.3 curl streaming

```bash
curl -N http://127.0.0.1:8790/v1/chat/completions \
  -H 'Content-Type: application/json' \
  -d '{
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Write a short poem"}],
    "stream": true
  }'
```

### 9.4 Handling the first-request 503

```python
import time
import requests

resp = requests.post("http://127.0.0.1:8790/v1/chat/completions", json={
    "model": "thinkingmachines/Inkling-2-Mini",
    "messages": [{"role": "user", "content": "Hello"}],
})
while resp.status_code == 503:
    retry = int(resp.headers.get("Retry-After", "5"))
    time.sleep(retry)
    resp = requests.post(..., json=...)
```

The OpenAI SDK retries `429`/`5xx` and honors `Retry-After` by default.

---

## 10. Limits and known constraints

| Area | Limit |
|---|---|
| Chat | `logprobs`/`response_format` passed through, not produced/enforced |
| Completions | `logprobs`/`best_of`/`suffix` rejected |
| Responses | No `file_id`/non-text files; no input_items/input_tokens/include; no built-in tools; background is in-memory |
| Audio | No streaming transcription/chunking; no streaming speech |
| Images | No stream/background/output-format controls |
| Videos | No remix or cursor pagination |
| Realtime | Text state machine; no TTS/VAD/audio output; reasoning not emitted |
| Anthropic | No batches/files/MCP/container/context_management/output_config; `disable_parallel_tool_use` dropped |
| Platform APIs | OpenAI Batch/Files/Fine-tuning/Assistants/Vector Stores out of scope |
| Auth/limits | Local single-user; no multi-tenant quotas |
| Serve forms | Native `native-exec` stdio and `native-abi` serve not implemented |
| Concurrency | `serve.concurrency > 1` requires async gated methods; sync methods are rejected |
| Scheduling | Placement is host-only; bundles never choose devices |
| Video erase | A100/H100/Hopper unsupported; SM86/SM89/SM120 |
| OCR | Single GPU, single slot, host FIFO admission; `429 queue_full` / `rate_limit_exceeded` |

---

## 11. Related docs

- [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) — authoritative gateway/scheduler contract
- [bundle_serve_protocols.md](bundle_serve_protocols.md) — engine-mode standard routes and ServeEngine contract
- [bundle_llm_standard.md](bundle_llm_standard.md) — LLM bundle serving standard
- [bundle_asr_standard.md](bundle_asr_standard.md) — ASR serving standard
- [bundle_tts_standard.md](bundle_tts_standard.md) — TTS serving standard
- [bundle_audio_standard.md](bundle_audio_standard.md) — text-to-audio (`openai.audios`) job standard
- [bundle_music_standard.md](bundle_music_standard.md) — text-to-music (`openai.music`) job standard
- [bundle_audio_separation_standard.md](bundle_audio_separation_standard.md) — audio separation standard
- [bundle_image_standard.md](bundle_image_standard.md) — image generation standard
- [bundle_video_standard.md](bundle_video_standard.md) — video generation standard
- [bundle_video_erase_standard.md](bundle_video_erase_standard.md) — video erase standard
- [bundle_ocr_standard.md](bundle_ocr_standard.md) — OCR standard
- [flashserver_desktop.md](flashserver_desktop.md) — desktop client and startup parameters
- [device_identity_spec.md](device_identity_spec.md) — device identity
- [`openapi.yaml`](../go/internal/server/openapi.yaml) — authoritative OpenAPI contract
