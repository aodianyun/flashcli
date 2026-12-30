# flashserver OpenAI gateway and model scheduler

**English** · [简体中文](flashserver_gateway_scheduler_spec.zh-CN.md)

**Authoritative contract for the flashserver data plane and scheduling.** Any change to routes, states, admission, preload/unload, placement, or desktop/app integration must update this document and its zh-CN mirror in the same change.

## 1. Scope and invariants

- One flashserver port exposes two namespaces:
  - `/v1/*`: OpenAI-compatible gateway.
  - `/api/v1/*`: management API.
- Applications and the desktop call only `/v1/*` for inference. They do **not** start, stop, load, unload, or select a device for a model.
- `model` must be a FlashHub `namespace/model` id. Full bundle refs are internal cache/routing keys and are not accepted from external requests. flashserver resolves the model id to a concrete bundle ref internally; callers never provide `device_id` or a bundle ref. The only bundle ref a client can see is the display-only `bundle_ref` in the model-list payloads (`GET /api/v1/models` and the `/api/v1/ws` `models` snapshot). The resolved ref is only the internal cache/scheduler/lease identity.
- Preload/remove are disk operations. Resident start/stop is internal scheduling.
- Bundle manifests declare supported runtime cells and resource requirements. They never select a device, GPU ID, or placement policy.
- The host is model-agnostic: no model-specific request/response or placement logic belongs in `go/`.

### 1.1 Architecture and request flow

```mermaid
flowchart LR
  subgraph Clients
    D[Desktop]
    A[Apps / OpenAI SDK]
  end
  subgraph FS[flashserver :8790]
    C[Management API<br>/api/v1]
    G[OpenAI Gateway<br>/v1]
    S[Scheduler]
    M[Model Manager]
    V[Device Inventory]
    P[flashcli serve children<br>loopback only]
  end
  D --> C
  A --> G
  C --> S
  G --> S
  S --> M
  S --> V
  M --> P
  C -. preload / unload .-> H[(Bundle, weights, runtime)]
```

```mermaid
sequenceDiagram
  participant C as Client
  participant G as Gateway
  participant S as Scheduler
  participant M as Manager
  participant P as Serve child
  C->>G: POST /v1/... {model: namespace/model}
  G->>G: validate model id + capability
  alt not preloaded
    G-->>C: 503 model_preparing + Retry-After
    Note over G: background preload continues
  else preloaded
    G->>S: ensureResident(ref)
    S->>M: start if stopped
    M->>P: spawn + health
    S-->>G: lease
    G->>P: proxy JSON / SSE / WS
    P-->>G: response
    G-->>C: response
    G->>S: release lease
  end
```

```mermaid
stateDiagram-v2
  [*] --> Absent
  Absent --> Preloading: preload
  Preloading --> Preloaded: success
  Preloaded --> Starting: request
  Starting --> Resident: health ok
  Resident --> Busy: lease
  Busy --> Resident: release
  Resident --> Stopping: idle / evict
  Stopping --> Preloaded
  Preloaded --> Unloading: unload
  Resident --> Stopping: unload with force
  Unloading --> Absent
```

## 2. Terms

| Term | Meaning |
|---|---|
| **preload** | Download the bundle and weights, create the runtime/venv and derived runtime-cache directory, run preflight. Uses `host.Pull`. No serve process, no VRAM. |
| **unload** | Delete the bundle, weights, runtime/venv, derived runtime cache, and preload state. Requires the model to be stopped and have no active request (or `force`). |
| **resident start** | Internal: spawn `flashcli serve`, load weights into VRAM/RAM, wait for health. |
| **resident stop** | Internal: stop the serve process and free VRAM/RAM. Keeps preloaded assets. |
| **lease** | One active inference request holding a resident model. A model with leases cannot be evicted or unloaded without `force`. |
| **admission** | `max_loaded`, runtime compatibility, `min_vram_mib`/`min_ram_mib`, headroom, and device reservation. |
| **placement** | Host-only choice of device(s) and runtime cell for one resident model. |
| **queue** | Bounded wait when no placement is currently free. |

## 3. Model states

Disk state and resident state are independent.

`preloaded` is a cache claim, not a permanent fact. `POST /api/v1/models/preload` re-checks the shared cache when the source still lists the ref and starts a new preload job if the bundle, weights, or runtime are incomplete. A stored `preloaded` entry is trusted only while the ref is absent from the source view (for example during a transient inventory gap).

The desktop follows model jobs by polling `/api/v1/jobs/{id}`: a completed job clears the progress card, and a job with no new event for 300 seconds fails with a visible timeout (2 hours absolute). A lost WebSocket event can therefore never leave the client at "下载中" forever.

```text
Disk:
  absent -> preloading -> preloaded -> unloading -> absent

Resident:
  stopped -> starting -> ready <-> busy -> draining -> stopping -> stopped
```

Public management status combines both:

```json
{
  "model": "namespace/model",
  "bundle_ref": "flashcli-bundle/qwen3_8b_nvfp4:1.0.0",
  "preload": "absent|preloading|preloaded|unloading",
  "resident": "stopped|starting|ready|busy|draining|stopping",
  "active_requests": 0,
  "last_used": "2026-11-25T10:00:00Z",
  "capabilities": ["openai.chat"]
}
```

Placement devices are exposed by `GET /api/v1/scheduler` (`reservations[].devices`) and `GET /api/v1/devices`, not as a device field on each model.

Rules:

- `preloaded` means assets are present; the model is not resident.
- Only `stopped` (no active requests) can be unloaded without `force`.
- A resident stop returns to `preloaded`, not `absent`.
- `force` may stop a busy model and cancel its requests before unloading.
- Auto idle eviction only performs resident stop; it never removes disk assets.
- Daemon shutdown cancels in-flight resident starts and stops residents, so no serve child is left behind.
- A resident start is bounded by `resident_start_timeout_seconds` (default `120`). When it expires the host stops the serve process, emits `resident_start_failed`, and keeps the disk assets. The scheduler holds a second, later deadline (budget + 30 s): a start that never returns is detached, so a model cannot stay `starting` until the next restart.
- Every serve child runs in its own process group. Stopping a model signals that group only; it can never signal the daemon that supervises it.
- Shutdown order is HTTP listener, in-flight starts, then residents, bounded by a 45 s budget; each phase is logged (`shutdown: ...`). A child that cannot be reaped after SIGKILL (an uninterruptible driver call) is reported and its model ref is released instead of waiting forever; a later request can retry it.
- A termination signal is logged and the process exits with the 128+N status (130 for SIGINT, 143 for SIGTERM) instead of 0, so `systemctl show` records how it ended. The unit lists `SuccessExitStatus=130 143`, so a requested `systemctl stop` still completes successfully; recovery from an unrequested stop comes from `Restart=always` (capped by `StartLimitBurst=10`/`StartLimitIntervalSec=300`, and an explicit start/restart clears the limit with `systemctl reset-failed`). The signal line in the service log names the cause.

## 4. Routes

### 4.1 Gateway `/v1/*`

```text
GET    /v1/models
GET    /v1/models/{id}
POST   /v1/chat/completions
POST   /v1/completions
POST   /v1/responses
GET    /v1/responses/{id}
DELETE /v1/responses/{id}
POST   /v1/responses/{id}/cancel
POST   /v1/embeddings
POST   /v1/moderations
POST   /v1/audio/transcriptions
POST   /v1/audio/translations
POST   /v1/audio/speech
POST   /v1/images/generations
POST   /v1/images/edits
POST   /v1/images/variations
POST   /v1/videos
GET    /v1/videos
GET    /v1/videos/{id}
DELETE /v1/videos/{id}
GET    /v1/videos/{id}/content
POST   /v1/audios
GET    /v1/audios
GET    /v1/audios/{id}
DELETE /v1/audios/{id}
GET    /v1/audios/{id}/content
POST   /v1/music
GET    /v1/music
GET    /v1/music/{id}
DELETE /v1/music/{id}
GET    /v1/music/{id}/content
POST   /v1/messages
POST   /v1/messages/count_tokens
WS     /v1/realtime
*      /v1/<custom-path>
```

- `GET /v1/models` and `GET /v1/models/{id}` are host-owned. The list is the FlashHub `/models` catalog filtered by flashserver's internal device id, plus locally preloaded or resident model ids. An unbound device (`organization_id: 0`) gets no catalog entries, but local preloaded/resident model ids are still listed; there is no public-catalog fallback. `device_id` is never exposed. The Anthropic shape is returned when `anthropic-version` is present.
- Standard routes are available only when the model declares the corresponding capability. Unsupported standard routes return the gateway's capability error; they are never silently forwarded.
- **Host-owned extension job APIs** are standard routes that are not OpenAI/Anthropic endpoints. A route may join this class only when it has a uniform, model-agnostic job/request shape, declares no model-specific fields or defaults in the host, is capability-gated, uses a reserved namespace, is marked as an extension in `openapi.yaml`, and delegates all category/model semantics to the bundle standards. Extension routes are listed in this section and must not be overridden by `register_routes`; the bundle standards prohibit registering them. `openai.audios` and `openai.music` are the first routes in this class; their category rules are in the bundle audio/music standards.
- Any other `/v1/*` path is a **custom path** owned by the bundle's `register_routes`. The gateway forwards the method, path, remaining query, body, SSE, and binary response unchanged. Custom paths are **not** capability-gated; the bundle decides whether the route exists.
- Custom requests select the model with body `model` (JSON/multipart) or `?model=<model>` (GET/DELETE/HEAD and bodies that omit `model`). The value is a FlashHub `namespace/model` id; bundle refs are internal and rejected. The gateway resolves it, strips the `model` query before forwarding, and rejects conflicting selectors with `400 model_conflict`.
- `/v1/models*`, `/v1/responses/*`, `/v1/videos/*`, `/v1/audios/*`, and `/v1/music/*` are reserved for host routes and are never forwarded as custom paths. A known standard path with a wrong method returns `405` with `Allow`; a malformed reserved path returns `404`.
- Custom WebSocket routes are not supported; use `/v1/realtime`.
- Child serve endpoints are internal and are never returned to applications.

### 4.2 Management `/api/v1/*`

```text
GET  /api/v1/models                 all known models and their states
POST /api/v1/models/preload         {"model":"...","force":false} -> 202 job
POST /api/v1/models/unload          {"model":"...","wait_seconds":0,"force":false}
POST /api/v1/models/clean           {"models":["..."],"parts":["runtime_cache"]?}
GET/PUT/DELETE /api/v1/models/options?model=...
GET  /api/v1/devices                device inventory
GET  /api/v1/scheduler              queue, resident models, reservations
GET  /api/v1/jobs/{id}              job state/events
GET  /api/v1/ws                     management events
GET  /api/v1/settings               typed global settings
PATCH /api/v1/settings              {"mirror":{"enabled":true}}
GET/POST/DELETE /api/v1/apps/*      application install/prepare/setup/status
GET  /api/v1/logs                   logs
```

- App endpoints do **not** expose model start/stop. `app install`/`prepare` may preload default model ids; inference is always through `/v1`. App-driven preparation uses the same preload job and state as `POST /api/v1/models/preload`: the model appears with `preload: preloading` in `/api/v1/models`, its progress is the same model job, and unload/clean treat it as in progress.
- `GET /api/v1/models` returns one normalized row per `(model, version)`. A versionless id means latest, a versioned id is exact; one identity has one active ref. `bundle_ref` is the aliased/current ref and `repo` is not part of the identity or cache key. Each row also exposes the display-only `requested` (the model-id form originally requested) and `version_pinned`, so a resync keeps a pinned version and only re-resolves a versionless id. Clean with a version removes that version; clean without a version removes every cached version. Clean also drops the model aliases that point at the removed refs. Default clean removes bundle, weights, runtime, and derived runtime cache; optional `parts: ["runtime_cache"]` removes only the derived cache while keeping loaded/busy/preloading guards.
- Management API requires the flashserver token when configured.

## 5. Preload and unload

### 5.1 Preload

```http
POST /api/v1/models/preload
{"model":"<namespace>/<model>[:<version>]"}
```

- Starts an asynchronous job that invokes `host.Pull`. Pull also ensures the per-ref/version derived runtime cache directory and performs its free-space admission check (`runtime_cache`; see [bundle_publish_standard.md](bundle_publish_standard.md) §3.4.3).
- Admission checks run first: the bundle `flashcli-bundle.json` is read from the cache when present, otherwise fetched alone (without syncing the tree), so VRAM/RAM/GPU-count requirements are rejected before any large download. `min_vram_mib` applies only to a GPU runtime: when no GPU runtime cell matches this host but the bundle declares a CPU cell, placement is the CPU path (`min_ram_mib`, no VRAM requirement), so preload is not rejected for VRAM.
- Local-first: a versioned id uses the exact cached version, a versionless id uses the latest cached version (repairing it if incomplete), and only a miss asks FlashHub.
- Idempotent: `preloading` or `preloaded` returns the existing state/job.
- Duplicate concurrent preloads for the same model share one job.
- `force=true` re-lists/re-downloads the cached bundle tree and weights (cache repair). It is rejected with `409` while the model is resident.
- `refresh=true` with a FlashHub `namespace/model` re-resolves the bundle ref through the catalog without the cached alias (the desktop resync option; aliases otherwise persist). `repo` is an optional advanced resolution hint, never part of the identity or cache key, and normal desktop preload/resync does not send it. A resync that changes the ref for the same identity replaces the old ref only when it is not loaded/busy/preloading. The response and job expose the normalized model id; the resolved bundle ref stays internal (only model-list payloads return it as display-only `bundle_ref`).
- Failure leaves the job failed and keeps resumable download state.
- Preload never starts a serve process and never reserves VRAM.

### 5.2 Unload

```http
POST /api/v1/models/unload
{"model":"...","wait_seconds":0,"force":false}
```

- If the model is resident or has active requests:
  - default: `409 model_busy`, no deletion.
  - `wait_seconds > 0`: wait up to that many seconds for leases to drain.
  - timeout: `409 model_busy`.
  - `force: true`: stop the process, cancel active requests, then delete.
- If not resident and no leases: stop if needed, then `host.RemoveCachedRef` and delete preload state.
- While a preload job is still writing the cache, unload returns `409 model_busy` by default; `force` cancels the job and waits for it to stop before deleting. Multi-ref clean skips a ref whose preload is in progress.
- Shared bundle trees, weights, and runtime/venv are retained when another cached ref still uses them; the response reports `shared_bundle`, `shared_weights`, and `shared_runtime`. The ref's derived runtime cache is per ref/version and is removed with it.
- Unload is local-first: refs come from the cached markers/alias (and a pending preload intent); it never calls FlashHub. A versionless id targets the ref it currently routes to (the alias, otherwise the newest cached version). It also drops the model aliases that point at the deleted ref, so the next prepare resolves the model id through FlashHub instead of recreating the removed ref.
- Unload is synchronous: the response reports `removed` and `freed_bytes` after deletion. A large cache can make the request take a while.

## 6. Inference request flow

```text
client -> /v1/<route> {model: namespace/model}
  -> auth
  -> resolve the model id to a concrete bundle ref (no bundle-ref pass-through)
  -> validate capability for the route
  -> if not preloaded: start/reuse auto-pull job
       -> return 503 model_preparing (see Retry-After below)
  -> scheduler.ensureResident(ref)
       -> ready: lease++
       -> starting: wait/503 model_starting
       -> stopped: placement/admission/possible eviction/start
       -> no placement: queue or 503
  -> proxy to child endpoint (JSON / SSE / multipart / WebSocket)
  -> release lease; update last_used
  -> idle stop later; disk assets remain
```

- `n` choices, prompt arrays, and other work inside one request are sequential. Concurrency is across requests.
- Client disconnect cancels the upstream request and releases the lease.
- Standard routes validate the route capability; custom paths skip that check but still take a lease so the model cannot be evicted mid-request.
- A body that cannot be parsed as JSON returns `400` with `code: null` and `param: null` (OpenAI's own shape for an unparsable body); the gateway cannot select a model from it, so it stops before model resolution. Every OpenAI-envelope error the gateway writes carries the four keys (`message`/`type`/`param`/`code`, plus `model` and `job_id` when known) and never fills `param`.
- The response `model` field echoes the requested model id for JSON and SSE payloads when it is a string. The resolved bundle ref is used internally and is never returned by the gateway (no response header). `GET /api/v1/models` exposes it only as the display-only `bundle_ref`. JSON responses above the gateway body limit are streamed unchanged.

### 6.1 Model selection by request shape

The gateway never infers a model from the route or from a single resident; it always needs an explicit `model`. The resolved bundle ref is the cache and scheduler key, not a display name.

| Request | Where the gateway reads `model` |
|---|---|
| `POST /v1/chat/completions`, `/completions`, `/responses`, `/embeddings`, `/moderations`, `/audio/speech`, `/images/generations`, `/messages`, `/messages/count_tokens` | JSON body `model` |
| `POST /v1/audio/transcriptions`, `/audio/translations`, `/images/edits`, `/images/variations`, `/v1/videos`, `/v1/audios`, `/v1/music` | multipart form field `model`; `/v1/videos`, `/v1/audios`, and `/v1/music` also accept JSON body `model` |
| `WS /v1/realtime` | `?model=<model>` |
| `GET /v1/{videos,audios,music}`, `GET/DELETE /v1/{videos,audios,music}/{id}`, `GET /v1/{videos,audios,music}/{id}/content` | `?model=<model>` |
| `GET/DELETE /v1/responses/{id}`, `POST /v1/responses/{id}/cancel` | `?model=<model>` |
| custom `/v1/*` JSON/multipart | body/form `model`, or `?model=` when the body intentionally omits it |
| custom `/v1/*` GET/DELETE/HEAD/other body | `?model=<model>` |
| `GET /v1/models`, `GET /v1/models/{id}` | no model selection; list/detail only |

Rules:

- The value must be a FlashHub `namespace/model` id. Resolution is local-first and never a bundle-ref pass-through: consult the device-scoped alias cache, then the current device's cached bundle markers (versioned id exact, versionless id latest cached version), and only a real miss or explicit resync asks the FlashHub catalog. Device-report failure, an unbound FlashHub device, or a catalog outage never blocks a locally cached model; bundle refs are internal. Identifiers and responses use the model id, never `xym/...`-style bundle repositories.
- Body/form and query selectors may both be present only if they are identical; a mismatch returns `400 model_conflict`.
- The `model` query is stripped before forwarding; the path and body are forwarded unchanged, including the original body/form `model` value. The resolved ref is used only for cache, scheduler, lease, and diagnostics.
- A custom JSON body may be an array or scalar; only an object string `model` acts as a selector. If it is absent, the query selector is required.
- The child's own `model_id` is not used for routing; the gateway echoes a string response `model` back to the requested value.
- `device_id` is internal to flashserver and never appears in these requests or inference responses. The loopback-only `GET /api/v1/device-info` returns it for the local desktop diagnostics dialog.

## 7. Auto-pull and Retry-After

Auto-pull never blocks the first inference request indefinitely:

1. Start or reuse the preload job.
2. Return `503` with `Retry-After` and `X-Flashcli-Preload-Job`.
3. The client retries; the job continues in the background.
4. Once `preloaded`, the same request path starts the resident model.

Error body:

```json
{"error":{"message":"model is being preloaded","type":"server_busy",
  "code":"model_preparing","param":null,"model":"namespace/model","job_id":"..."}}
```

`Retry-After` policy (integer seconds, never `0`):

| Condition | Retry-After |
|---|---|
| Job queued behind another preload | `5` |
| ETA known (`remaining_bytes/rate` or progress) | `clamp(ceil(eta), 5, 60)` |
| No ETA, job age < 1 min | `5` |
| No ETA, 1–5 min | `15` |
| No ETA, 5–15 min | `30` |
| No ETA, > 15 min | `60` |
| Transient preload failure (retryable) | `10` |
| Permanent failure (bad ref, validation, disk) | no Retry-After |

Resident start uses the same pattern:

- Wait up to `resident_start_wait_seconds` (default `10`) for health.
- If not ready, return `503 model_starting`; the start continues in the scheduler. `Retry-After` is the expected time until ready when this daemon has started the model before (the duration of its last successful start, `2` s once the start is already slower than that), otherwise the remaining start budget. It never exceeds the remaining budget and is clamped to `1..300`, so callers retry near readiness instead of at the budget's end.
- If start fails permanently, return `502`/`503` without a retry hint.

Queue exhaustion returns `429 queue_full` with `Retry-After` from queue policy. OpenAI SDKs already retry `429`/`5xx` and honor `Retry-After`.

### 7.1 Inference admission and queue

Admission lives in the serve host (the child process), not in flashserver. flashserver takes a lease, forwards the request, and lets the child's bounded FIFO task queue schedule it through the `serve.concurrency` slots. This keeps direct `flashcli serve` and flashserver behavior identical and lets background tasks (a `responses` background run or a declared `job` route) hold a slot until the job reaches a terminal state.

- The child queue is bounded by `inference_queue_max` (default `16`) and a synchronous wait is bounded by `inference_wait_seconds` (default `30`). flashserver injects them as `FLASHCLI_SERVE_QUEUE_MAX` / `FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` when it starts the child.
- A full child queue returns `429 queue_full`; a timed-out wait returns `429 rate_limit_exceeded`; both carry `Retry-After: 5`.
- flashserver fast-fails a **gated** request when its freshest health snapshot shows the child's `queue_depth >= queue_max`; otherwise it forwards and lets the child decide. The snapshot comes from `/health` at start and is refreshed from the `X-Flashcli-Active-Tasks` / `X-Flashcli-Queue-Depth` / `X-Flashcli-Queue-Max` response headers. A stale snapshot never fast-fails.
- flashserver holds one lease per forwarded request. For gated routes the child admits at most `serve.concurrency + inference_queue_max` tasks (running plus waiting); overflow returns `429 queue_full` immediately, so flashserver does not accumulate an unbounded inference wait. The number of placement waiters is bounded by `queue_max`; each placement wait is bounded by `placement_wait_seconds`.
- Non-gated requests are not queued. flashserver caps them at `non_gated_timeout_seconds` (default `30`) and returns `504 request_timeout` when they do not finish; gated routes are exempt. Non-gated work should be short (metadata or a quick custom route).
- Only gated routes participate in the inference queue. Metadata routes (job status/list/download, `count_tokens`, `/health`, `/v1/models`) never consume a slot and are never fast-failed by it. `WS /v1/realtime` holds a scheduler lease for the connection (so idle stop does not close it) but no inference slot; each `response.create` is gated by the serve host.
- `placement_wait_seconds` bounds placement waiting; `inference_wait_seconds` bounds a synchronous inference wait. The legacy `queue_timeout_seconds` is a placement alias.
- A model waiting for placement can preempt a busy resident after `starvation_seconds` (default `60`) if no idle victim exists and the victim has been resident for at least `min_residency_seconds` (default `60`). The LRU ready/busy resident is marked draining: new requests for it wait (they are not answered with 503), its in-flight requests finish, and then it is stopped so the waiting model can start. `switch_cooldown_seconds` (default `60`) prevents two models from preempting each other in a tight loop. An in-flight request is never interrupted; if the victim cannot drain within the bounded window, the preemption is abandoned and the victim resumes.
- `min_residency_seconds` gates **busy-resident preemption only**. A ready resident with no leases is still evicted immediately by LRU when another model needs the resources, and idle stop uses `idle_stop_seconds`. The residency clock starts when the resident becomes ready, not when its process starts, so a slow startup does not consume the service window.
- `switch_cooldown_seconds` is a global cooldown between preemption switches, not an idle-eviction delay. It gives the model started by the previous switch a window before another preemption can begin.
- flashserver only starts and serves Python **engine** entries. Script and native serve entries are rejected with `400 model_not_servable`; use the CLI for those deployment shapes.
- Idle stop and LRU eviction drain the child before stopping a model. Only an idle child (`state: "idle"`, no gated task, no queued task, and no in-flight request including non-gated ones) allows a stop. The scheduler marks the resident draining, waits for scheduler leases with an event-driven wake (new requests wait and cancel the drain), then calls `POST /__flashcli/drain?wait=1&timeout_ms=<drainIdleWait>` and stops the process only when the returned snapshot is idle; if a lease appears or the host is not idle, it calls `POST /__flashcli/resume` and keeps the model. A lease release, drain cancellation, or resident state change wakes waiters immediately without a fixed polling interval. New HTTP requests that arrive while a model is draining wait for the stop call, then start the model again; they are not answered with `503`. New WebSocket sessions are closed with `1013` if they reach a child that is still draining. Force unload skips drain and the probe. A child that ignores the wait parameter (or returns the legacy drain response) falls back to bounded `/health` probes with exponential backoff, and a host without the drain endpoint falls back to the normal lease-guarded stop.
- Ready residents take the fast lease path: a request for a resident in `ready`/`busy` state increments its lease and returns without manifest inspection, GPU inventory probes, or disk/preload checks. Admission metadata is cached per bundle ref and validated against the local manifest file identity (size/mtime) and the selected GPU environment; pull/resync/clean explicitly invalidate the cache.

## 8. Resource contract

### 8.1 Bundle manifest

Required for a GPU runtime:

```json
"resources": {"min_vram_mib": 8192}
```

Optional:

```json
"resources": {
  "gpu_count": 1,
  "min_ram_mib": 16384
}
```

- `min_vram_mib`: required per GPU for a GPU runtime.
- `gpu_count`: reserved for future multi-GPU models; default `1`. One model spanning multiple GPUs must declare it.
- `min_ram_mib`: optional CPU runtime admission requirement.
- No `cpu_cores` requirement; CPU may be slower but must not fail solely because cores are few.
- No device IDs, placement lists, CUDA_VISIBLE_DEVICES, or scheduling policy in the bundle.
- The runtime matrix declares device/OS/arch/runtime compatibility. A CPU runtime cell must exist for CPU placement; a missing cell means no CPU fallback.
- Rollout: declaring a `resources` block opts into strict validation; a GPU runtime must then include `min_vram_mib` and `bundle validate` rejects it otherwise. Legacy bundles with no `resources` block validate with a warning and are admitted without a declared VRAM requirement, so already-published bundles keep running.

### 8.2 Scheduler placement (host-only)

1. Enumerate visible devices through the single unified `gpu` module: OS-native adapter enumeration first, then in-process vendor APIs only for detected vendors (NVIDIA NVML with `nvidia-smi` fallback, AMD Linux sysfs/`amd-smi`/`rocminfo`, Intel native Windows DXGI + Level Zero + WDDM counters, Windows+WSL Linux `/dev/dxg` + DXCore/D3DKMT with independently probed Level Zero and SYCL capabilities), plus CPU/RAM via host/cgroup limits. The unified snapshot owns the host memory snapshot (`gpu.HostMemory`), runtime capabilities, and GPU-usable memory fields; Intel integrated shared memory comes from the device/runtime (WDDM shared limit/usage on native Windows, DXCore adapter memory limits and memory-budget usage capped by WSL guest available memory on Windows+WSL) and is not overwritten by the host-pool fill. A device whose memory query reports unavailable/unsupported memory (for example NVIDIA GB10/Grace-class or other unified-memory SoCs) is classified as `unified_memory` and kept, instead of being dropped or falling back to CPU. Dynamic memory is read fresh for every placement decision; static GPU metadata (identity, total memory, compute capability, driver/runtime capabilities) is cached with a bounded refresh TTL where the adapter separates it from dynamic values, and invalidated when a dynamic probe sees device changes or fails. Native Windows Intel probing refreshes in-process DXGI/Level Zero metadata and WDDM counters without external vendor tools; Windows+WSL uses the guest DXCore bridge and only advertises runtime families it actually initialized. The scheduler, device API, GPU status, telemetry sampler, doctor, and preflight host-identity detection share the same snapshot. Static GPU metadata caching/invalidation lives inside that module; callers must not add another GPU cache or another host-memory probe. AMD WSL and Windows-native AMD GPU execution are out of scope; native Windows supports NVIDIA/CUDA and Intel/Level Zero runtimes, and Windows+WSL supports NVIDIA/CUDA plus setup-provisioned Intel ZE/SYCL runtimes scheduled by this host; native Linux Intel probing remains follow-up work.
2. Build runtime-compatible candidates for each device and the CPU. Manifest cells match by explicit vendor/accelerator/runtime constraints (including runtime capability sets and `runtime_min`); explicit cross-architecture compatibility must be declared in `match.accel`, and an unadapted host may still use the lowest-priority OS/ABI fallback. See [accelerator_runtime_standard.md](accelerator_runtime_standard.md).
3. Prefer a GPU placement when a compatible GPU runtime exists.
4. For `gpu_count > 1`, reserve that many GPUs each satisfying `vramNeedMiB`: `min_vram_mib + vram_headroom_mib` for declared bundles, or a conservative 6144 MiB floor when `min_vram_mib` is absent (`FLASHCLI_VRAM_HEADROOM_MIB=0` disables the reservation). Reservation is all-or-nothing.
   - Unified-memory devices (integrated SoCs/APUs such as NVIDIA GB10/Grace-class, AMD APUs, and Intel iGPUs) have no dedicated VRAM and report `unified_memory: true`. Their memory fields are the GPU-usable memory reported by the device/runtime: for Intel native Windows that is the WDDM/DXGI shared-memory budget and WDDM adapter usage, capped by available host memory; for Intel on Windows+WSL it is the DXCore adapter memory limits and memory-budget usage, capped by WSL guest available memory; for legacy NVIDIA/AMD unified devices the shared host pool remains the source. Multiple unified GPUs sharing one pool accumulate requirements; `min_vram_mib` is the usable model memory. A starting resident's reservation is subtracted once from the shared-pool views, while dedicated GPUs keep independent per-device reservations. `min_ram_mib` is only an admission requirement for CPU placement.
   - Device isolation is runtime-owned: NVIDIA `CUDA_VISIBLE_DEVICES`; AMD `HIP_VISIBLE_DEVICES`/`ROCR_VISIBLE_DEVICES`; Intel `ze` `ZE_AFFINITY_MASK`, `sycl` `ONEAPI_DEVICE_SELECTOR=level_zero:<ids>` (see [accelerator_runtime_standard.md](accelerator_runtime_standard.md)).
5. If no compatible GPU runtime exists and the bundle has a CPU runtime cell, CPU is a candidate. CPU admission uses `min_ram_mib` when declared; otherwise it is best-effort (no RAM reservation). An accelerator the host cannot probe (no vendor probe) is not enumerated; a bundle whose CPU cell is its only match therefore runs on the CPU path and is **not** VRAM-accounted. Bound concurrency with `max_loaded` when several such bundles share a card.
6. If a compatible GPU runtime exists but VRAM is temporarily insufficient, **do not** fall back to CPU. Evict idle residents, queue, or return 503.
7. No candidate: `503 no_placement` (`no_compatible_runtime` or `resource_exhausted`).
8. Idle LRU eviction stops residents with no leases; it never deletes assets and never evicts a busy model. After eviction the waiting request re-probes the fresh dynamic inventory immediately and is admitted as soon as the freed VRAM is visible, using a short bounded retry/backoff instead of a fixed grace sleep; if capacity does not appear it enters the normal placement queue. All production residents are **scheduler-owned**: apps only prepare disk assets and the model page does not start processes, so idle stop applies to every resident without a lease. There is no app/model owner that keeps a resident alive.

Telemetry is exposed at `/api/v1/devices` and `/api/v1/scheduler`.

## 9. Configuration

```json
{
  "max_loaded": 0,
  "vram_headroom_mib": 512,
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
}
```

- `max_loaded` defaults to `0` (no slot limit); placement is limited by compatible GPUs/CPU and available memory, not an arbitrary model count. It is also writable at runtime through `PATCH /api/v1/settings` (`scheduler.max_loaded`); lowering it never stops a running resident and only affects the next start.
- `vram_headroom_mib` defaults to 512 MiB and can be overridden by `FLASHCLI_VRAM_HEADROOM_MIB` (or the config file). Bundles without `resources.min_vram_mib` reserve at least 6144 MiB instead; `FLASHCLI_VRAM_HEADROOM_MIB=0` disables the reservation.
- `cpu_fallback` is `no-gpu-runtime` (default) or `disabled`; capacity never triggers CPU fallback.
- Auto-pull returns the standard 503 immediately with `Retry-After`; the gateway does not block on a preload.
- `idle_stop_seconds` defaults to 600 and is also writable at runtime through `PATCH /api/v1/settings` (`scheduler.idle_stop_seconds`; 0 disables). The override lives in `$FLASHCLI_HOME/flashserver/settings.json` and wins over the config, without a restart or root.
- `resident_start_timeout_seconds` defaults to `120` and bounds one resident start (process spawn + readiness). It also caps the gateway wait, so a request never waits longer than the start itself. Read-only at `GET /api/v1/settings` (`scheduler.resident_start_timeout_seconds`); `resident_start_wait_seconds` remains how long a single request waits before it gets a `503 model_starting`.
- `queue_max` defaults to 64 and bounds flashserver's placement waiters. `inference_queue_max` defaults to 16 and is injected into each resident as `FLASHCLI_SERVE_QUEUE_MAX`; it bounds that serve host's FIFO inference queue (`0` = unlimited). `non_gated_timeout_seconds` defaults to 30 and caps requests that do not hold an inference slot (metadata, undeclared custom paths); gated routes are exempt. `min_residency_seconds`, `starvation_seconds`, and `switch_cooldown_seconds` default to 60 and control busy-resident preemption. `placement_wait_seconds` defaults to 120 and `inference_wait_seconds` to 30; the legacy `queue_timeout_seconds` is a placement alias.
- Values are validated at startup; invalid values fail fast.

## 10. Application and desktop contract

- Applications install packages, prepare models, and run setup scripts; they never start/stop/load/unload models or receive child endpoints. The lifecycle is install -> prepare -> configure.
- Setup scripts receive `{base_url}`, `{model}` (the first app-facing model id, never the internal bundle ref) and `{api_key}` as command-line arguments; `HOME`/`USERPROFILE` point at the configured client home.
- App state does not persist `pid`/child `endpoint` as an inference entry.
- Desktop management calls use `/api/v1/*`; inference examples use `/v1/*`.
- Desktop may show preload/unload (disk) and resident status, but offers no application-level model start/stop.
- The desktop must be updated in the same change as the route split; there is no backward-compatibility requirement.

## 11. Security and observability

- The gateway and management API share the flashserver token; OpenAI clients use `Authorization: Bearer`.
- Child serve endpoints bind loopback and are never exposed.
- The gateway strips the client token before forwarding.
- Log per request: model, capability, preload/resident decision, placement, queue wait, upstream status, lease release.
- At startup, log the effective scheduler policy once as `sched config ...` lines (one per setting with a short explanation) so diagnostics do not have to infer it from the config file plus `settings.json` overrides.
- Scheduling decisions use `sched ...` lines with the external model id and the fields defined in [logging_standard.md](logging_standard.md): `id` (the forwarded or generated request id), `model`, `outcome`, `code`/`reason`, `state`, `leases`, `waiting`, `waiters`, `queue_depth`, `queue_max`, durations, `victim`, and `devices`. Events: `acquire`, `wait begin/end`, `queue`, `evict`, `preempt`, `drain`, `resume`, `stop`, `stopped`, `start`, `idle`, `fastfail`, `nongated`, `admit`, `unload`, `shutdown`, and `config`. Every `Acquire` emits exactly one `sched acquire` outcome; every drain/preemption/stop/start transition emits one line. Do not log per 50 ms retry, per lease, or duplicate the gateway request line. Never put request payloads, bundle refs, device ids/UUIDs, or secrets in these lines.
- Log the received termination signal, every shutdown phase, a failed resident start (elapsed time plus the child's last log line), and a one-time accelerator probe failure. Unhandled panics also go to the service log file (`debug.SetCrashOutput`).
- Emit preload/unload/start/stop/evict events over `/api/v1/ws`.

## 12. Validation and acceptance

Unit tests:

- Model resolution (FlashHub model id only), capability routing, error mapping.
- Custom `/v1/*` passthrough: body/query model selection, `model_conflict`, stripped selector, method/path/query/body preservation, capability bypass, lease release, and custom WebSocket rejection.
- Reserved host paths keep `405`/`Allow` semantics; `/v1/models/{id}` is host-owned and never forwarded.
- Client cancel and upstream stream cut both release the lease and preserve partial output.
- Preload/unload idempotency, active lease wait/409/force, shared asset retention.
- Auto-pull job dedupe, Retry-After policy, retry after completion.
- Scheduler admission, LRU idle stop, max_loaded, VRAM headroom, queue.
- Shutdown stops residents before the daemon returns and logs every phase; a wedged start is detached at its deadline; `model_starting` carries the expected time until ready (bounded by the remaining start budget); serve children run in their own process group.
- Multi-GPU `gpu_count` reservation and CPU runtime fallback.
- WSL device inventory and no-placement paths.

Integration/acceptance:

- Fake model child: JSON, SSE, multipart, WebSocket, client cancellation.
- Real `ServeEngine` bundle pulled through a fake FlashHub: preload → daemon restart keeps preloaded state → JSON/SSE → unload busy/force (`tests/e2e/gateway/test_gateway_server.py`).
- Request auto-pulls an absent model; retry after preload succeeds.
- Idle resident stops without deleting assets; next request reuses assets.
- `unload` while busy: 409/waits/force.
- CPU fallback only when no compatible GPU runtime exists.
- App install/preload + inference through `/v1` only; no endpoint usage.
- HTTP-only model disk flow: preload → models list (`model` + display `bundle_ref`) → options → clean; jobs/scheduler/logs use `model`, never `ref`.
- HTTP-only app lifecycle: install → status → setup (config receives the model id) → uninstall (keep caches) → reinstall → setup.

Real-GPU public acceptance (reproducible):

```bash
python scripts/test.py scheduler
```

Set `FLASHCLI_SCHEDULER_PORT` when the default `8795` is reserved (for example a Windows Hyper-V excluded port range).

The script uses `xym/hunyuan_05b_instruct_rtx:1.0.0` and `xym/ernie45_0p3b_rtx:1.0.0` by default (override with `FLASHCLI_SCHEDULER_MODEL_A/B`) and covers, on one 8 GiB GPU:

- default `max_loaded=0` with two real residents on the same device;
- idle stop keeps disk preload; the next request restarts;
- a killed serve child is replaced once on the next request;
- real free-VRAM admission rejects a start while a VRAM hog holds the card;
- `max_loaded=1`: a second model queues and returns `no_placement` on timeout;
- after the first model goes idle, LRU eviction starts the second model;
- a daemon restart with an active stream cuts the client, keeps the disk preload, and serves the next request with a fresh resident;
- busy unload returns 409, `wait_seconds` returns 409, `force` stops the stream and releases the lease.

It requires network access on the first run and keeps its home/cache so reruns are fast (`FLASHCLI_SCHEDULER_HOME`, `FLASHCLI_SCHEDULER_FRESH=1` to reset).

## 13. Out of scope

- Short names without a namespace, user-defined aliases without an explicit mapping, and unbounded `latest` drift. FlashHub `namespace/model` resolution is supported and pins the selected version; bundle refs are internal and rejected.
- AMD WSL and AMD GPU support on native Windows; native Linux Intel GPU support (follow-up adapter; keeps the `linux` key). AMD native Linux is supported (NVIDIA and AMD GPUs, CPU fallback); native Windows supports the NVIDIA/CUDA and Intel/Level Zero runtimes; Windows+WSL supports NVIDIA/CUDA and setup-provisioned Intel ZE/SYCL runtimes using `/dev/dxg` directly without a helper and keeps the `linux` key.
- Cross-GPU tensor-parallel topology requirements beyond `gpu_count`.
- Model-specific parameter schemas; future bundle specs will declare them and the gateway will apply generic schema validation.
- Application-level model start/stop or endpoint access.
