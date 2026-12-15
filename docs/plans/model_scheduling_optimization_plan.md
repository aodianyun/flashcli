# Model scheduling optimization plan

<p align="right"><strong>English</strong> · <a href="model_scheduling_optimization_plan.zh-CN.md">简体中文</a></p>

Status: **baseline implemented; adaptive/fair-share work remains**. The current
baseline is described by
[../flashserver_gateway_scheduler_spec.md](../flashserver_gateway_scheduler_spec.md)
§§7–9; §§1–6 remain the original
discussion, §§7–9 record what is implemented, the verification matrix, the
actual flow and the backlog. The authoritative contract is still
[../flashserver_gateway_scheduler_spec.md](../flashserver_gateway_scheduler_spec.md).

## 1. Scope

The current scheduler already provides:

- demand-driven resident start/stop, leases, idle stop, LRU eviction and VRAM
  admission;
- a bounded placement queue (`queue_max`, `queue_timeout_seconds`);
- inference admission in the serve host: a bounded FIFO task queue and
  `serve.concurrency` slots, shared by standard, overridden, and declared gated
  routes.

This plan adds a model-aware scheduling policy for the placement queue. It
targets two failure modes:

1. **Model thrash**: a resident model is evicted for another model while it still
   has queued requests, then must be started again.
2. **Starvation**: a model with a small or cold request queue is never scheduled
   because a hot resident model always has more work.

The in-flight request itself is **not preemptible**. Fairness decisions happen at
request boundaries only.

## 2. Current gap

The placement queue is not a single ordered request queue. The scheduler keeps a
per-model waiter count and wakes all waiters through `broadcastLocked`; each
waiter retries placement. As a result:

- there is no global request position or per-request priority;
- a request for another model can evict an idle resident before that resident's
  own queued inference request re-acquires a lease;
- queued requests have no preserved age across evictions;
- fixed wall-clock thresholds cannot reflect model start or inference duration.

This is why "serve the resident model's queued request first" is not currently
expressible.

## 3. Proposed policy: resident-first + adaptive aging

### 3.1 Per-model queue metadata

Track for every model:

```text
pending_count
oldest_enqueued_at
newest_enqueued_at
p50/p95_startup_ms
p50/p95_inference_ms
last_switch_at
switch_count
```

Requests keep their original enqueue time when a model is evicted, so a model
cannot be pushed to the back repeatedly.

### 3.2 Event-driven decisions

Re-evaluate placement only on:

- a new request;
- lease release (request finished);
- resident started/stopped;
- placement resources changed.

An active request is never interrupted.

### 3.3 Selection rules

1. If a resident model has a free inference slot, serve its queue first
   (per-model FIFO).
2. If a resident model is busy and has queued requests, do not switch to another
   model until the current request finishes.
3. A non-resident model may be started only when:
   - it has waiting requests;
   - its oldest wait exceeds the adaptive starvation threshold;
   - the victim resident has no active lease and has been idle for the grace
     period;
   - the switch cooldown has elapsed.
4. When switching, keep the waiting requests' ages. The newly started model gets
   a service quantum before another fairness decision.
5. If no resident work and no switch is allowed, wait within
   `queue_timeout_seconds`.
6. If the remaining wait budget is smaller than the candidate's expected startup
   time, return `503`/`429` with `Retry-After` instead of starting a model that
   cannot serve the request in time.

### 3.4 Adaptive thresholds

Fixed seconds alone are insufficient because startup and inference durations are
uncontrolled. Use measured values with safety floors:

```text
switch_cost  = p95_startup_ms(candidate)
starvation   = max(starvation_floor, factor * switch_cost)
cooldown     = max(cooldown_floor, switch_cost)
quantum      = max(1, ceil(switch_cost / p95_inference_ms(candidate)))
```

Suggested initial configuration (to be tuned with measurements):

| Setting | Suggested default | Notes |
|---|---:|---|
| `queue_max` | `64` | placement waiters |
| `inference_queue_max` | `16` | serve-host inference waiters |
| `queue_timeout_seconds` | `30` | original suggestion; superseded by §7 (`placement_wait_seconds` defaults to 120) |
| `starvation_floor_seconds` | `30`–`60` | lower bound before a competing model may preempt |
| `starvation_factor` | `1.5` | multiply the candidate's measured startup cost |
| `switch_cooldown_seconds` | `0` = adaptive | `max(floor, p95_startup)` |
| `evict_idle_grace_seconds` | `5`–`10` | avoid evicting a model that just went idle |
| `service_quantum_requests` | `0` = adaptive | amortize startup; cap by fairness |

The first switch has no history; use conservative defaults and replace them with
EWMA/p95 values after a few observations.

## 4. Mature references

- **NVIDIA Triton Inference Server**: model loading cache, priority queues, queue
  policies and dynamic batching.
- **KServe ModelMesh**: multi-model LRU residency and eviction.
- **Weighted Fair Queuing / Deficit Round Robin + aging**: per-model fairness
  without starvation.
- **Linux CFS / `wake_affine`**: affinity scheduling to avoid repeated migration.
- **LRU-K / ARC / TinyLFU**: cache policies that retain frequently used models
  better than plain LRU.
- **HPC backfill / aging** and deadline-aware admission for long startup jobs.

Full WFQ/DRR or a switching-cost bandit is possible later, but the first version
should stay with resident affinity + adaptive aging.

## 5. Implementation stages

1. Add per-model queue metadata and startup/inference timing metrics.
2. Add resident protection and idle grace to eviction.
3. Add adaptive starvation/cooldown and preserved request age.
4. Add service quantum and deadline-aware early rejection.
5. Expose queue age, startup estimate and switch count in `/api/v1/scheduler`.
6. Update the authoritative spec (English + zh-CN) and acceptance tests.

## 6. Open questions

- Default `queue_timeout_seconds`: keep `30`, or raise for cold-model fairness?
- `starvation_floor_seconds`: `30` or `60`?
- Should `queue_max` be global or per model?
- Should realtime sessions use the same fairness queue as inference POSTs?
- How should multi-GPU models participate in the policy?

## 7. Implemented baseline (this branch)

The baseline is intentionally smaller than §§3–5. It keeps request boundaries,
never interrupts an in-flight request, and uses fixed floors instead of adaptive
metrics.

Defaults:

| Setting | Default | Meaning |
|---|---:|---|
| `max_loaded` | 0 | no resident slot limit; resources decide |
| `vram_headroom_mib` | 512 | placement reserve |
| `idle_stop_seconds` | 600 | stop an idle resident |
| `placement_wait_seconds` | 120 | max placement wait |
| `inference_wait_seconds` | 30 | serve-host slot wait |
| `queue_max` | 64 | placement waiter bound |
| `inference_queue_max` | 16 | serve-host FIFO bound |
| `non_gated_timeout_seconds` | 30 | non-gated request cap |
| `min_residency_seconds` | 60 | busy-preemption service floor |
| `starvation_seconds` | 60 | placement wait before preemption |
| `switch_cooldown_seconds` | 60 | global preemption-switch cooldown |

### 7.1 Decision checklist and verification matrix

| # | Decision | Code | Spec | Tests |
|---|---|---|---|---|
| 1 | Gating is decided by path; a standard override keeps its class, custom routes are declared by `register_routes` | `flashcli-bundle/.../serve/gating.py` | `bundle_serve_protocols.md` §1.3/§4 | `tests/unit/serve/test_serve_gate_queue.py`, `test_serve_protocol_matrix.py` |
| 2 | Waiters are plain FIFO; no per-client fair queue | `inference.py` (`_reserve`, `_grant_waiters`) | `bundle_serve_protocols.md` §1.3/§4 | `test_serve_gate_queue.py` |
| 3 | Bounded queue (`inference_queue_max=16`), 30 s wait, `429 queue_full` / `rate_limit_exceeded` | `inference.py`, `protocols/common.py` | `bundle_serve_protocols.md` §4/§6, `environment.md` | `test_serve_gate_queue.py`, `test_serve_error_contract.py` |
| 4 | Task lifetime: request/SSE stream/background job; slot ends at terminal state | `inference.py`, `protocols/openai_responses.py` | `bundle_serve_protocols.md` §1.3/§4 | `test_serve_gate_queue.py`, `test_serve_responses.py` |
| 5 | Only the submit method is gated; status/list/download/cancel are not | `gating.py`, `openai_realtime.py` | `bundle_serve_protocols.md` §1.3/§4 | `test_serve_gate_queue.py` |
| 6 | flashserver has no inference queue; it fast-fails from a fresh child health snapshot | `go/internal/server/gateway.go`, `manager.go` | `flashserver_gateway_scheduler_spec.md` §7.1 | `go/internal/server/health_test.go` |
| 7 | Placement wait and inference wait are separate; `queue_timeout_seconds` is a placement alias | `go/internal/server/server.go`, `config.go`, `scheduler.go` | spec §9, `environment.md` | `config_test.go`, `health_test.go`, `test_serve_protocol_matrix.py` |
| 8 | Only Python engine serve is accepted; script/native return `400 model_not_servable` before start | `manager.go` (`EngineServe`), `gateway.go` | `flashserver_api.md`, spec §7.1 | `go/internal/server/gateway_errors_test.go` |
| 9 | Non-gated requests are capped (default 30 s) and return `504 request_timeout`; gated routes are exempt | `gateway.go` (`nonGatedTimeout`, `proxyGateway`) | `flashserver_api.md`, spec §7.1 | `go/internal/server/health_test.go` |
| 10 | Idle state includes in-flight HTTP requests (except `/health` and `/v1/models*`) and open realtime WebSocket connections; `/health` exposes `state`, `idle`, `in_flight_requests` | `gating.py` (`InFlightMiddleware`), `serve/app.py` | `bundle_serve_protocols.md` §1.3 | `test_serve_gate_queue.py` |
| 11 | Drain handshake: mark draining, wait leases, child drain, wait idle, stop; resume on cancel | `scheduler.go` (`beginStop`, `drainAndStop`, `waitLeasesZeroCancelable`) | spec §7.1 | `scheduler_drain_test.go` |
| 12 | Drain is reversible: idle drain resumes on a new request; preempt drain resumes when no model waits; new WS closes `1013` | `scheduler.go`, `gating.py` | spec §7.1, `bundle_serve_protocols.md` §1.3 | `scheduler_drain_test.go`, `test_serve_gate_queue.py` |
| 13 | Busy preemption: 60 s starvation/cooldown/min-residency, `readyAt` service window, in-flight never interrupted | `scheduler.go` (`maybePreemptBusy`) | spec §7.1 | `scheduler_drain_test.go` |
| 14 | Normal unload waits for leases and serve-host background work; force is immediate | `go/internal/server/preload.go` (`waitDrained`) | `flashserver_api.md` unload | `health_test.go` (`TestWaitDrainedWaitsForBackgroundWork`) |
| 15 | Realtime holds a scheduler lease and counts as in-flight, but only `response.create` takes a slot; custom WS unsupported | `serveRealtime`, `openai_realtime.py`, `gating.py` | `bundle_serve_protocols.md` §4, spec §7.1 | `test_serve_realtime.py`, `test_serve_gate_queue.py` |
| 16 | Effective scheduler config and decisions are logged once per decision, without per-poll or per-lease noise | `go/internal/server/server.go` (`logSchedulerConfig`), `scheduler.go` | spec §11 | `server_log_test.go`, `dev` |
| 17 | Profiles: `dev` and the targeted integration suites cover the baseline | — | `AGENTS.md`, `docs/testing_standard.md` | `bash scripts/test.sh dev`, `tests/integration/server`, `tests/integration/serve` |

### 7.2 Actual admission flow

```mermaid
flowchart TD
    A["Client / SDK<br/>POST /v1/*"] --> B["Resolve FlashHub model id"]
    B --> C["prepareGatewayInfo<br/>assets, preload, capability"]
    C --> D{"serve entry is<br/>Python engine?"}
    D -- no --> E["400 model_not_servable"]
    D -- yes --> F{"fresh child health:<br/>gated path and<br/>queue_depth >= queue_max?"}
    F -- yes --> G["429 queue_full"]
    F -- no --> H["Scheduler.Acquire"]
    H --> I{"resident state"}
    I -- "ready / busy" --> J["lease++"]
    I -- "starting / stopping / draining" --> K["wait start/stop call"]
    I -- absent --> L["planLocked"]
    L -- ok --> M["start resident"]
    L -- errNeedEviction --> N["evictIdle"]
    N -- idle victim --> O["drainAndStop(idle)"]
    N -- none --> P{"starvation >= 60 s,<br/>cooldown elapsed,<br/>victim ready >= 60 s?"}
    P -- yes --> Q["drainAndStop(preempt)"]
    P -- no --> R["queue / retry until<br/>placement_wait"]
    O --> S["beginStop: state=draining<br/>new requests wait on the stop"]
    Q --> S
    S --> T["wait leases zero<br/>or cancel"]
    T --> U["POST /__flashcli/drain<br/>child: HTTP 503, WS 1013"]
    U --> V["wait /health.idle"]
    V -- idle --> W["stopResident"]
    V -- "cancel / not idle" --> X["resumeStop + child resume"]
    W --> L
    J --> Y["proxy<br/>hold lease/slot"]
    Y --> Z["release lease"]
```

Idle reaper (1 s tick):

```mermaid
flowchart LR
    T["reap tick"] --> I["resident ready, leases=0,<br/>lastUsed < now-idle_stop"]
    I --> B{"InferenceBusy?<br/>active/queue/in-flight"}
    B -- yes --> K["keep; touch lastUsed"]
    B -- no --> D["drainAndStop(idle)"]
    D -- "new request arrives" --> R["resume; serve request"]
    D -- idle --> S["stop resident"]
```

### 7.3 Notes on the baseline

- `min_residency_seconds` applies to busy preemption only. An idle resident is
  evicted immediately by LRU; idle stop uses `idle_stop_seconds`.
- `min_residency` starts at `readyAt`, not process start, so a slow startup does
  not consume the service window.
- `switch_cooldown_seconds` is a global preemption-switch cooldown, not an idle
  eviction delay. It is set when a preemption starts; an aborted preemption
  leaves the cooldown in place to avoid retry storms.
- The victim is never interrupted; preemption waits for a request boundary
  (30 s for a preempt drain) and resumes if it cannot reach one.
- flashserver holds a new request for a draining resident in `Acquire` and
  cancels the drain, so the client waits/retries instead of receiving `503`.
  The child's drain endpoint is the last-resort boundary: a request that reaches
  the child while it is draining gets `503`, and a new WebSocket is closed with
  `1013`.
- A realtime connection holds a lease and counts as in-flight; only each
  `response.create` takes a slot.
- In-flight counts every HTTP request except `/health` and the `/v1/models*`
  metadata reads, plus open realtime WebSocket connections. `/v1/models*` stays
  available during drain and does not delay idle stop.
- Background work (`responses` background, declared `job` routes) holds the
  serve-host slot until terminal; request-scoped status/cancel never takes one.

## 8. Backlog (future optimizations)

Do not implement these in the baseline. Revisit only when a real workload needs
them; each item must update the spec, code and tests together.

1. **Adaptive thresholds.** Replace fixed 60 s floors with
   `starvation = max(60, factor × p95_startup(victim/waiter))`,
   `cooldown = max(60, p95_startup)`, and an EWMA/p95 history per model.
2. **Service quantum by work, not just time.** Require the newly started model
   to serve a minimum number of requests or a measured time slice before it can
   be preempted again; amortize startup more predictably than a fixed 60 s.
3. **Deadline-aware admission.** If the waiting request's remaining budget is
   smaller than `victim drain + candidate startup`, return `503`/`429` early
   instead of starting a preemption that cannot finish in time.
4. **Preserve request age across eviction.** Keep the original enqueue time for a
   model's waiting requests so a repeatedly evicted model cannot be pushed to the
   back indefinitely.
5. **Idle eviction grace.** Add `evict_idle_grace_seconds` (5–10 s) so a model
   that just became idle is not immediately evicted by another placement,
   especially after a cold start.
6. **Per-model/per-tenant fair queuing.** If multi-tenant fairness becomes a
   requirement, consider WFQ/DRR or per-application quotas. This is different
   from cross-model preemption and needs an explicit caller identity.
7. **Queue bounds per model.** Decide whether `inference_queue_max` stays global
   per serve host or becomes per-model, and whether overflows return
   `queue_full` or a retry hint.
8. **Multi-GPU and co-residency.** Extend placement/preemption to models that
   need multiple GPUs or can share a device; the current victim selection is
   single-resident oriented.
9. **Preemption metrics.** Expose queue age, startup p95, switch count,
   preemption aborts and drain durations in `/api/v1/scheduler` and structured
   logs; today only the decision lines and current state are available.
10. **Cooldown on aborted preemption.** Decide whether an aborted preemption
    should reset `lastSwitch` (faster retry) or keep it (retry-storm
    protection). Current behavior keeps it.
11. **Async job lifetime.** If long background jobs need host-visible budgets,
    add a task-lease/heartbeat rather than only `/health` polling; this also lets
    idle eviction distinguish “running” from “queued”.
12. **Streaming media.** Image/TTS/ASR incremental results are a separate plan
    (`incremental_generation_protocols_plan.md`); do not fold that work into the
    scheduler.

## 9. Acceptance for this baseline

- `bash scripts/test.sh dev` passes.
- `go test ./...` passes.
- `tests/integration/server` and `tests/integration/serve` pass with the dev
  binaries.
- A real flashserver startup prints all `sched config` lines.
- The verification matrix in §7.1 has no “docs/test missing” row before merge.
