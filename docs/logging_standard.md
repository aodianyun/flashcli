# Logging standard

<p align="right"><strong>English</strong> · <a href="logging_standard.zh-CN.md">简体中文</a></p>

Applies to every host process (`flashcli`, `flashserver`, `flashserver-setup`,
`flashserver-agent`) and to the bundle serve host where it emits protocol logs.
The scheduler contract below is also part of
[flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) §11.

## 1. Principles

1. **One line per decision or state transition.** Do not log every poll, retry,
   lease, or 50 ms scheduler loop. A transition that changes what a request or a
   resident does gets one line.
2. **Correlate the request.** Every admission decision carries the external
   request id. The gateway uses the incoming `X-Request-Id`, otherwise generates
   `gw-<time>-<seq>`, stores it in the request context, forwards it to the serve
   child, and uses it in scheduler lines.
3. **Use stable `key=value` fields.** Fixed names and low-cardinality values make
   logs grep-able and machine-parseable. Prefer the external model id
   (`namespace/model[:version]`); never log an internal bundle ref.
4. **Never log payloads or secrets.** No prompts, message bodies, tokens,
   cookies, API keys, device ids, GPU UUIDs, DMI hardware identity, or downloaded
   URLs with credentials. Error text is summarized; raw errors go only where the
   owning component already redacts them.
5. **Keep failure diagnosis possible.** A failed admission, start, drain, or stop
   must leave the model, outcome, reason/code, elapsed time, and the relevant
   queue/lease/state counters. A log line without an outcome is a defect.
6. **Do not duplicate the request log.** The gateway access log (method, path,
   status, duration) and the scheduler decision log are different layers; do not
   copy the same payload into both.

## 2. Scheduler event schema

All scheduler lines start with `sched <event>` and use these fields when they
apply.

| Field | Meaning |
|---|---|
| `id` | Request id (`X-Request-Id`/generated) or a stable internal actor (`reaper`, `-` when absent). |
| `model` | External model id. Never a bundle ref. |
| `outcome` | `lease`, `error`, `starting`, `ready`, `stopped`, `stopping`, `reject`, `timeout`, `stop`, `keep`, `skip`, `none`, `abandoned`. |
| `code` | Stable failure code: `queue_full`, `no_placement`, `deadline_exceeded`, `canceled`, `error`. |
| `reason` | Low-cardinality cause: `resource_exhausted`, `queue_full`, `idle`, `preempt`, `lease_wait`, `canceled`, `not_idle`, `stop_aborted`, `background_busy`, `idle_stop`, `cooldown`, `min_residency`, `no_victim`. |
| `state` | Resident state at the decision: `starting`, `ready`, `busy`, `draining`, `stopping`, `-`. |
| `leases` | Active leases on the resident. |
| `waiting` | Placement waiters for this model. |
| `waiters` | All placement waiters. |
| `queue_depth` | Distinct models with placement waiters. |
| `queue_max` | Configured placement waiter bound. |
| `elapsed_ms`, `waited_ms` | Durations in milliseconds. |
| `waited_s`, `resident_s` | Preemption starvation/residency durations in seconds. |
| `victim` | External model id selected for eviction/preemption. |
| `devices` | Device indexes assigned for a start (not UUIDs). |
| `route` | Method and path for fast-fail/non-gated decisions. |
| `status` | HTTP status for admission errors. |
| `timeout_s` | Applied non-gated timeout. |

Required events:

| Event | When | Required fields |
|---|---|---|
| `sched acquire` | Exactly once per `Scheduler.Acquire` | `id`, `model`, `outcome`, `code`/`reason` on error, `elapsed_ms`, `state`, `leases`, `waiting`, `waiters`, `queue_depth` |
| `sched wait begin` | First placement wait for a model | `id`, `model`, `reason`, `waiting`, `waiters` |
| `sched wait end` | The same wait ends | `id`, `model`, `waited_ms` |
| `sched queue` | First waiter enters the placement queue | `id`, `model`, `waiters`, `queue_max`, `reason` |
| `sched evict` | Eviction decision (once per outcome) | `id`, `model`, `victim`, `outcome`, `reason` on skip |
| `sched preempt` | Busy victim selected | `id`, `model`, `victim`, `waited_s`, `resident_s` |
| `sched preempt defer` | Preemption blocked (once per reason) | `id`, `model`, `reason`, `waited_s` |
| `sched drain` | Resident marked draining | `id`, `model`, `reason`, `state`, `leases` |
| `sched resume` | Drain abandoned | `id`, `model`, `reason`, `outcome=abandoned` |
| `sched stop` | Stop decision | `id`, `model`, `reason`, `outcome=stopping` |
| `sched stopped` | Resident process removed | `id`, `model`, `outcome=stopped`, `elapsed_ms` (stop duration) |
| `sched unload` | Force unload decision | `id=unload`, `model`, `outcome=stopping` |
| `sched shutdown` | Scheduler shutdown | `id=shutdown`, `outcome=stopping`, `starts` |
| `sched start` | Start begins | `id`, `model`, `outcome=starting`, `devices` |
| `sched start` | Start finishes | `id`, `model`, `outcome=ready/error/stopped`, `elapsed_ms`, `devices` |
| `sched idle` | Reaper decision | `id=reaper`, `model`, `outcome=keep/stop`, `reason` |
| `sched fastfail` | Gateway rejects a full child queue | `id`, `model`, `route`, `queue_depth`, `queue_max`, `outcome=reject` |
| `sched nongated` | Non-gated timeout | `id`, `model`, `route`, `outcome=timeout` |
| `sched admit` | Gateway admission error | `id`, `model`, `outcome=error`, `status`, `code` |
| `sched config` | Startup policy snapshot | The effective values, once per daemon start |

### Serve start phases

Each Python engine-mode serve start writes two lines to the per-model serve log
(unless `--quiet`), so a slow start can be attributed without a profiler.
Script-mode serve entries (`entry.serve.mode: "script"`) only write the host
line:

| Line | Writer | Fields |
|---|---|---|
| `startup phase=host_prepare` | `flashcli serve`, before re-exec | `elapsed_ms`, `bundle_ms`, `preflight_ms`, `weights_ms`, `runtime_ms` |
| `startup phase=infer_prepare` | infer process, before the HTTP server starts | `elapsed_ms`, `activate_ms`, `weights_ms`, `imports_ms`, `engine_ms`, `load_ms`, `warmup_ms`, `total_ms` (since the host start) |

`load_ms` is the bundle's `load()`; `activate_ms` includes the bundle Python
stack check. The daemon's `sched start ... outcome=ready elapsed_ms` adds the
readiness poll on top of `total_ms`. Bundle startup-cache hit/miss log lines
(entry path and timing) are specified in
[bundle_publish_standard.md](bundle_publish_standard.md) §4.7; their time is
included in `load_ms`.

## 3. Testing the log contract

- New scheduler branches must add or extend a test that exercises the branch and
  asserts the required event and fields (substring assertions on the stable
  `key=value` pairs, not the whole line).
- Use a thread-safe log sink; background start/drain goroutines may log after an
  `Acquire` returns.
- Do not assert on raw error strings; assert `code`/`reason`/`outcome`.
- A test that cannot observe a required transition is incomplete, even if the
  branch coverage is high.

## 4. Operational handling

- `flashserver.log` is the daemon log (ring buffer + file, rotated at 4 MiB);
  per-model serve logs live under `~/.flashcli/logs/serve`. The scheduler lines
  go to the daemon log.
- When investigating an admission failure, start from `sched acquire` for the
  request id, then follow `sched wait`/`queue`/`evict`/`preempt`/`drain`/`stop`/
  `start` lines for the same model. The gateway `sched admit`/`sched fastfail`/
  `sched nongated` lines give the HTTP view, and the child's `X-Request-Id` log
  line gives the serve-host view.
- Keep the logs on failure; do not truncate or delete them during recovery.
  Setup logs use `setup.log` plus archived `setup-run-*.log` files.

## 5. Console output and service logs

CLI console output is separate from the service log contract and is not
persisted to `flashserver.log`.

- **Shared packages emit structured progress, they do not print.** `progress`
  carries updates through the context sink (`progress.WithSink`). When a sink
  is attached, the sink consumer owns rendering: `progress.Stage` suppresses
  its global terminal renderer, `progress.NoteCtx` sends the note only to the
  sink, and `venv.streamRunner` does not also copy installer output to raw
  stdout/stderr.
- **CLI owns console rendering.** `flashcli pull` renders `host.PullEvent`
  through one printer: a TTY updates a single `\r` progress line at most every
  100 ms; a non-TTY prints 10% milestones or a 15 s heartbeat plus the final
  state. `--quiet` suppresses console progress. The global `progress` renderer
  is used only by commands that do not attach a sink (for example `bundle sync`
  without structured progress).
- **flashserver owns service-log rendering.** The daemon routes `log` and
  `serverLogf` through `server.LogWriter()` (timestamped stderr/journald plus
  the ring buffer and rotated `flashserver.log`), keeps the global console
  progress renderer quiet, and sends pull progress through `Job.emit` (one line
  per phase transition plus 10% / 60 s milestones). Progress lines must never
  bypass `serverLogf` and land unstamped on daemon stderr.
- Console progress lines use `[phase] message` with no timestamp; service log
  lines keep their timestamp and stable fields from the sections above.
  Per-model serve logs remain under `~/.flashcli/logs/serve`.
