# Model scheduling optimization plan

<p align="right"><strong>English</strong> · <a href="model_scheduling_optimization_plan.zh-CN.md">简体中文</a></p>

Status: **discussion only — not implemented**. The current contract remains
[../flashserver_gateway_scheduler_spec.md](../flashserver_gateway_scheduler_spec.md).
This plan records the model-affinity/fairness work discussed for a later change.

## 1. Scope

The current scheduler already provides:

- demand-driven resident start/stop, leases, idle stop, LRU eviction and VRAM
  admission;
- a bounded placement queue (`queue_max`, `queue_timeout_seconds`);
- a host inference queue for Python engine `serve.concurrency == 1`; models with
  `serve.concurrency > 1` go directly to the bundle's own gate.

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
| `queue_max` | `64` | placement + `concurrency == 1` inference waiters |
| `queue_timeout_seconds` | `30` | existing; must exceed expected startup + inference for cold models |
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
