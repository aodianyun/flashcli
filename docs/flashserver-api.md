# flashserver: HTTP API

<p align="right"><strong>English</strong> · <a href="flashserver-api.zh-CN.md">简体中文</a></p>

The daemon serves a local HTTP API on `127.0.0.1:8790` (the installer may choose
another port on Windows — read `%LOCALAPPDATA%\flashcli-desktop\api-url.txt`).
Two namespaces share the port:

- `/v1/*` — **OpenAI-compatible gateway**. Applications and the desktop use it
  for inference only. They never start, stop, load, unload, or receive child
  serve endpoints.
- `/api/v1/*` — **management API**: cached models, disk preload/unload, jobs,
  applications, telemetry, logs, and the management WebSocket.

[openapi.yaml](../go/internal/server/openapi.yaml) is the **authoritative** contract and is also served
at `/openapi.yaml`; `/docs` renders it with the embedded Swagger UI. The
served `info.version` always matches the running flashserver version. Gateway
and scheduler behavior is specified in
[flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md).

Authentication is off by default. With a token, every path except `/health`, `/`,
`/docs`, `/ui/*`, and `/openapi.yaml` requires `Authorization: Bearer <token>` or
`X-Flashcli-Token`.

## Gateway (`/v1`)

| Endpoints | Notes |
|---|---|
| `GET /v1/models`, `GET /v1/models/{id}` | OpenAI list/detail of FlashHub `namespace/model` ids, including locally preloaded/resident ones; Anthropic shape with `anthropic-version` |
| `POST /v1/chat/completions`, `/completions`, `/responses`, `/embeddings`, `/moderations` | Mounted when the requested bundle declares the capability |
| `GET/DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` | `openai.responses` background response lookup/cancel; select the model with `?model=` |
| `POST /v1/audio/*`, `/images/*`, `/videos`, `/audios`, `/music`, `/messages`, `/messages/count_tokens` | Capability-gated |
| `GET /v1/videos`, `GET/DELETE /v1/videos/{id}`, `GET /v1/videos/{id}/content` | `openai.videos` job metadata/download; select the model with `?model=` |
| `GET /v1/audios`, `GET/DELETE /v1/audios/{id}`, `GET /v1/audios/{id}/content` | `openai.audios` (text-to-audio) job metadata/download; select the model with `?model=` |
| `GET /v1/music`, `GET/DELETE /v1/music/{id}`, `GET /v1/music/{id}/content` | `openai.music` (text-to-music) job metadata/download; select the model with `?model=` |
| `<method> /v1/<custom-path>` | Bundle-owned `register_routes` passthrough |
| `WS /v1/realtime` | Capability-gated realtime session |

- `/v1/audios*` and `/v1/music*` are flashcli extensions, not OpenAI endpoints. They are host-owned generic extension job APIs: the qualification rule is in [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §4.1, and the OpenAPI contract marks their paths with `x-flashcli-extension: true`.
- `model` must be a FlashHub `namespace/model` id. A bundle ref
  (`flashcli-bundle/<name>:<version>` or `xym/...:version`) is an internal
  cache/routing key and is rejected; callers never provide it. flashserver
  resolves the model id internally.
- `device_id` is internal to flashserver and never appears in inference requests or
  responses. The loopback-only `GET /api/v1/device-info` returns it for the local
  desktop diagnostics dialog.
- Short names without a namespace, user aliases, and explicit `latest` are not
  supported; use a FlashHub `namespace/model`.
- The scheduler preloads missing assets and starts/stops residents internally.
  While a model is preparing or starting, the gateway returns `503` with
  `Retry-After` instead of blocking the first request. An absent model starts a
  background preload and returns `503 model_preparing` plus
  `X-Flashcli-Preload-Job`; a starting resident returns `503 model_starting`
  with a `Retry-After` that follows the remaining start budget (`1..300` s).
- `503 no_placement` and `429 queue_full` report scheduling failures; the
  response `model` field echoes the requested value, and child
  serve endpoints are never exposed.
- Multipart routes (`audio/transcriptions`, `audio/translations`,
  `images/edits`, `images/variations`, JSON-or-multipart `videos`/`audios`/`music`) read `model`
  from the form and buffer the upload up to `max_upload_bytes` (default
  256 MiB).
- `WS /v1/realtime` takes `model` as a query parameter and upgrades only after
  validation, preload, and admission. Anthropic `messages`/`count_tokens`
  follow the same ref and capability rules.
- Standard routes are capability-gated. Every other `/v1/*` path is a
  **custom path** owned by the bundle's `register_routes`: JSON/multipart bodies
  select the model with `model`; GET/DELETE/HEAD and bodies without `model` use
  `?model=<model>`. The gateway strips that query and forwards the method,
  path, remaining query, body, SSE, and binary response unchanged. Custom paths
  are not capability-gated; the bundle decides whether the route exists.
- `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, and
  `/v1/music/*` are host-owned and are
  never forwarded as custom paths. A known standard path with the wrong method
  returns `405` with `Allow`. Custom WebSocket routes are not supported; use
  `/v1/realtime`.

## Management (`/api/v1`)

| Group | Endpoints | Notes |
|---|---|---|
| Health / version | `GET /health`, `GET /api/v1/version` | `health` is unauthenticated |
| Models | `GET /api/v1/models`, `POST /api/v1/models/preload`, `POST /api/v1/models/unload`, `POST /api/v1/models/clean` | Schema in [openapi.yaml](../go/internal/server/openapi.yaml) |
| Model options | `GET/PUT/DELETE /api/v1/models/options` | `serve_options` + saved host/port, see [flashserver-desktop.md](flashserver-desktop.md#startup-parameters-and-lan-access) |
| Jobs | `GET /api/v1/jobs/{id}`, `GET /api/v1/jobs/{id}/events`, `POST /api/v1/jobs/{id}/cancel` | Async job handles for preload, install/prepare/setup; model jobs carry `model`, app jobs carry `app`; progress text names the model id (never an internal bundle ref) and also streams over `/api/v1/ws` |
| System | `GET /api/v1/system`, `GET /api/v1/gpu`, `GET /api/v1/gpu/history`, `GET /api/v1/system/history`, `GET /api/v1/resources`, `GET /api/v1/devices`, `GET /api/v1/device-info`, `GET /api/v1/scheduler`, `GET /api/v1/storage` | Telemetry, device inventory/identity, and placement answers |
| Logs | `GET /api/v1/logs`, `GET /api/v1/logs/download` | `?kind=server\|model&model=…&lines=N`; the server log keeps API calls and one line per job phase, not download/install progress |
| Catalog | `GET /api/v1/catalog`, `GET /api/v1/catalog/tags`, `GET /api/v1/catalog/{namespace}/{model}` | FlashHub proxy; flashserver applies its internal device filter; an unbound device gets an empty list |
| Settings | `GET /api/v1/settings`, `PATCH /api/v1/settings` | Typed global settings; `writable` lists mutable fields (`mirror.enabled`, `scheduler.idle_stop_seconds`, `scheduler.max_loaded`) |
| Data access | `GET /api/v1/access/capabilities`, `POST /api/v1/access/check` | Loopback-only. Reports the runtime service account and whether it can read/write an absolute path; the desktop performs the POSIX ACL grant as the logged-in user and the daemon never changes permissions |
| Apps | `GET /api/v1/apps`, `GET /api/v1/apps/installed`, `GET /api/v1/apps/{name}`, `GET .../status`, `POST .../install`, `POST .../prepare`, `POST .../setup`, `DELETE /api/v1/apps/{name}` | Install/prepare/configure apps; applications are keyed by FlashHub name (`name[:version]`); inference always goes through `/v1`; no app start/stop |
| Live / UI | `GET /api/v1/ws`, `GET /`, `GET /docs`, `GET /openapi.yaml` | WebSocket state; `models` snapshots use the same enriched view as `GET /api/v1/models` (`preload`, `resident`, `active_requests`); embedded console |

`POST /api/v1/apps/{name}/prepare` (and the model stage of `install`) prepares
models through the same preload job/state as `POST /api/v1/models/preload`: the
model appears as `preload: preloading` in `/api/v1/models`, its job is the
shared preload job, and unload/clean treat it as in progress.

The gateway list is the FlashHub `/models` catalog (filtered by flashserver's internal `device_id`) plus locally preloaded or resident model ids. When FlashHub reports the device as unbound (`organization_id: 0`), the catalog contributes no entries, but local preloaded/resident model ids are still listed; there is no public-catalog fallback. `model` must be a FlashHub `namespace/model` id from that list. The response `model` echoes the request. See [device_identity_spec.md](device_identity_spec.md).

Model objects in `GET /api/v1/models` include `model` (the normalized external
model id, `namespace/model:version`) and `bundle_ref` (the resolved internal
bundle ref, for display and diagnostics only; requests never accept it). The
local mapping identity is `(model_name, version, device_tag)`; a versionless
request means latest and a versioned request is exact. One identity has exactly
one active ref, so the list returns one row per model+version; `bundle_ref` is
the ref the daemon currently routes to (the alias-cache target, otherwise the
newest complete cached ref). `repo` is not part of the identity or cache key.
Each row also carries `requested` (the external id as originally requested) and
`version_pinned`, so a resync keeps a pinned version and only re-resolves a
versionless id to the current default version.
The list is scoped to the current device tag; legacy markers without a tag are
accepted as current, and caches from another device are hidden but remain on
disk until cleaned by model id. They also include a `capabilities`
array: `null` means the host does not own routes for that serve entry
(script/native or unknown); `[]` means host inference routes are disabled. The
same payload also contains `loaded` (resident instances, also keyed by `model`).
Application detail/status `local` payloads expose `models[].model` only; the
registry-stored bundle ref is internal. The catalog list's `model_bundles`
entries are FlashHub hints (bundle refs), not executable model ids.

`GET /api/v1/settings` is the single typed settings document. `mirror`,
`scheduler`, `server`, and `paths` are effective values; only fields listed in
`writable` may be changed with `PATCH`: `mirror.enabled`,
`scheduler.idle_stop_seconds` (0 disables idle stop, 600 is the default), and
`scheduler.max_loaded` (0 means no slot limit). The values are stored in
`$FLASHCLI_HOME/flashserver/settings.json` so they apply without root or a
daemon-config edit. A smaller `max_loaded` never stops a running model; it
applies to the next start. Other scheduler/server fields are read-only and
require editing the daemon config plus a restart.
Per-model host/port/serve options stay under `/models/options`.

## Devices and placement

- `GET /api/v1/devices` returns the visible inventory: NVIDIA dGPUs
  (`nvidia-smi`), AMD GPUs (`amd-smi`/`rocminfo` on native Linux), the CPU, RAM,
  and cgroup limits. Device payloads carry `kind` (`cuda`/`rocm`/`cpu`),
  `vendor`, `accel`, and `unified_memory`. AMD WSL and Windows-native devices
  are out of scope.
- `GET /api/v1/device-info` is loopback-only and returns the device identity
  (`device_id`, `gpu_model`, source/kind) plus the exact FlashHub device-report
  payload (including optional DMI hardware vendor/model/serial) for the desktop
  Settings → About dialog. Remote callers get `403`; inference requests and
  responses never carry these values.
- `GET /api/v1/access/capabilities` and `POST /api/v1/access/check` are
  loopback-only diagnostics for the desktop's data-access setting. Only the file
  owner (or root) can change POSIX ACLs, so the daemon cannot grant itself
  access: the desktop runs `setfacl` as the logged-in user and uses these routes
  to verify that the runtime account can read or write the granted path.
  `check` never writes to the path; a missing path returns `200` with
  `readable: false` and a reason.
- `GET /api/v1/scheduler` returns resident models, slot counts,
  queue/reservations, and one `ResourceRequirement` per cached serve bundle:
  which GPU runtime cells match, which devices satisfy `gpu_count` and the
  VRAM need (`min_vram_mib + vram_headroom_mib`, or the legacy 6144 MiB floor),
  whether a CPU runtime exists, and the no-placement reason
  (`no_compatible_runtime` / `resource_exhausted`).
- Placement is host-only. Bundles declare `min_vram_mib`, optional `gpu_count`,
  and optional `min_ram_mib`; they never select devices.
- CPU is a candidate only when no compatible GPU runtime exists, never because
  VRAM is temporarily short.

## Cached model lifecycle

- `POST /api/v1/models/preload` takes `{"model":"namespace/model[:version]"}` and
  prepares the bundle, weights, and runtime/venv without starting a serve
  process. Admission reads the bundle manifest first: a cached
  `flashcli-bundle.json` is used directly, otherwise only that file is fetched
  (the bundle tree is not synced), so VRAM/RAM/GPU-count requirements are
  rejected before a large download. It is local-first: a versioned id uses the exact cached version, a
  versionless id uses the latest cached version (repairing it if incomplete), and only a miss asks
  FlashHub. It is idempotent and returns a job while running; the preload
  response and job expose the normalized model id (`namespace/model:version`).
  `force=true` re-downloads cached bundle/weights
  (the desktop **重新同步** repair action) and is rejected with 409 while the
  model is resident. `refresh=true` re-resolves a `namespace/model` through
  FlashHub without the alias cache. `repo` is an optional **resolution hint** for
  an explicit advanced operation; it is not part of the model identity or cache
  key and normal desktop preload/resync does not send it. A resync that changes
  the ref for the same identity replaces the old ref only when it is not
  loaded/busy/preloading. Resolved aliases persist across restarts and are
  re-resolved only by `refresh=true`, a device change, removing the alias file,
  or unloading/cleaning the cached ref.
- `POST /api/v1/models/unload` takes `{"model":"namespace/model"}` and stops the
  resident process and deletes bundle, weights, runtime, and cache records. It
  returns `409 model_busy` while the model is resident, has active requests, or
  is still preloading; `wait_seconds` waits and `force` stops it first. Shared
  bundle/weights/runtime are kept while another cached bundle ref references
  them. It is local-first: refs come from the cached markers/alias (and a
  pending preload intent), FlashHub is not consulted, and a versionless id
  follows the ref it currently routes to. It also drops the aliases that point
  at the deleted ref so the next preparation resolves through FlashHub again.
  The response echoes `model`.
- `POST /api/v1/models/clean` is the multi-model cleanup variant:
  `{"models":["namespace/model[:version]", ...]}`. A versioned id removes that
  identity; a versionless id removes every cached version of the model name.
  Resident, busy, and preloading refs are skipped, but the identity's other
  refs/markers are still repaired. Aliases that point at the removed refs are
  dropped; the lookup is local-first and never calls FlashHub. Each result
  carries the requested `model`
  id; no resolved ref or `requested_model` field is returned.
- `GET/PUT/DELETE /api/v1/models/options` use `model` as the query/body key and
  return `model`.

The gateway contract adds scheduler-owned resident start/stop on top of these
disk primitives; see
[flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md).

## Examples

```bash
# preload disk assets without starting the model
curl -H 'Content-Type: application/json' \
  -d '{"model":"ibm-granite/granite-4.0-h-350m:1.0.0"}' \
  http://127.0.0.1:8790/api/v1/models/preload

# read settings / toggle domestic mirrors (scheduler idle stop and max_loaded are also writable)
curl http://127.0.0.1:8790/api/v1/settings
curl -X PATCH -H 'Content-Type: application/json' \
  -d '{"mirror":{"enabled":true}}' \
  http://127.0.0.1:8790/api/v1/settings

# inference through the gateway (the scheduler starts the resident)
curl -H 'Content-Type: application/json' \
  -d '{"model":"Qwen/Qwen3-8B:1.0.0",
       "messages":[{"role":"user","content":"Hello"}]}' \
  http://127.0.0.1:8790/v1/chat/completions
```

- When `addr` is bound to `0.0.0.0`, other devices on the LAN can reach the API
  without a token unless one is configured.

## Cleanup semantics

- **Shared cache** (`~/.flashcli/cache`, `python`, `tools`, plus cached model data
  from another device or unidentifiable legacy markers) —
  `POST /api/v1/storage/clean {"targets":["cache"]}`.
  The CLI's `flashcli cache clean` removes only `cache`/`python`/`tools`: it has
  no device identity and deliberately leaves `stale_models` to the daemon/API.
  `GET /api/v1/storage` reports that model data as its own `stale_models` rollup
  row; its bytes are already inside `bundles`/`models`/`runtimes`, so clients show
  it separately and do not add it to the total. `targets:["stale_models"]` removes
  only that model data; assets still referenced by the current device are kept.
- **Model data** (bundle, per-bundle runtime, weights) —
  `POST /api/v1/models/clean {"models":[...]}` (CLI: `flashcli bundle clean`). Shared
  weights/runtime are kept while another cached ref references them; both calls
  return freed bytes. The API is model-id based and removes every cached ref for
  that id; `flashcli bundle clean <ref>` remains a cache-internal, ref-based tool
  and does not resolve model aliases.

Disk accounting and cleanup paths come from the shared `host` layer, so the CLI
and the API always agree. Idempotency, error codes, and payloads are specified in
[openapi.yaml](../go/internal/server/openapi.yaml).
