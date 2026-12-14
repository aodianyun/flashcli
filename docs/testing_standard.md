# Testing standard

<p align="right"><strong>English</strong> · <a href="testing_standard.zh-CN.md">简体中文</a></p>

This is the authoritative standard for **adding or changing tests**. The
pre-merge process is in
[development_verification_standard.md](development_verification_standard.md);
release gating is in
[release_verification_standard.md](release_verification_standard.md).

## 1. Principles

1. **Tier + module + profile.** Directories encode the execution boundary and
   the owning module. `tests/profiles.json` encodes the environment and which
   modules run.
2. **Selected means executed.** A test selected by a profile must run. Missing
   hardware, network, binaries, or Python extras is a **profile failure**, not a
   skipped test.
3. **No hidden coverage.** A test outside the profile is not collected; it is
   never silently skipped. Required profiles report `skipped == 0`.
4. **Real boundaries where they matter.** Use real binaries, real HTTP sockets,
   and real subprocesses for integration/E2E. Use local fakes only for external
   services (FlashHub, PyPI) that would make the test non-deterministic. Release
   tests must compile and package the real artifacts; a mocked build, a
   pre-baked binary, or a checksum-free install never counts as release evidence.
5. **One behavior per test.** Prefer a focused test with an explicit failure
   message over a large flow that hides which assertion failed.
6. **Isolated state.** Every test gets its own home/temp directory and ports.
   Tests must not depend on a previous test or on the developer's `~/.flashcli`.
7. **Bounded and auditable.** Every profile step has a hard timeout, a heartbeat,
   and, for release steps, an expected duration and declared outputs. Every test
   that runs a subprocess or network call sets an explicit timeout; the committed
   pytest timeout (600 s) and the runner no-output stall bound (default 600 s)
   are backstops, not substitutes. A stalled mirror or subprocess is a
   timed failure with a remediation message, never an invisible wait. Release
   steps are resumable only for the same commit/tree and only when their declared
   outputs still exist. Long-running installer/setup acceptance must assert
   observable progress (for example the Inno progress trace in the installer
   log), not only exit code, health, or payload hashes.

## 2. Layout and ownership

```text
tests/
  unit/<module>/          pure Python/protocol; no daemon, no network, no GPU
  contract/<module>/      stable CLI/API/manifest/ABI contracts
  integration/<module>/   real dev binaries and local fake services
  e2e/<module>/           real daemon, bundle, GPU, network, Windows UI
  release/                release artifacts and clean install
  bench/                  benchmark helpers only
  support/                paths, capabilities, fake services, shared fixtures
  profiles.json           profile and module registry
```

| Directory | May use | Must not use |
|---|---|---|
| `unit` | temp files, TestClient, pure subprocess stubs | real daemon, real network, GPU, pulled bundles |
| `contract` | Go/Python binaries, fixture bundles, local HTTP | GPU, live FlashHub, bundle venv |
| `integration` | real `flashcli`/`flashserver`, local fake FlashHub | GPU, live internet, release artifacts |
| `e2e/gateway` | real daemon + scheduler + ServeEngine child | live external services |
| `e2e/bundle` | real bundle venv and inference | GPU unless the file is in `e2e/scheduler` |
| `e2e/scheduler` | real GPU, real VRAM, real child crash | fake GPU accounting |
| `e2e/flashhub` | live FlashHub, PyPI | offline-only assertions |
| `e2e/desktop` | real Windows window + UI Automation | HTML console/mock API |
| `release` | real release builds, installers, install scripts | ordinary feature assertions |

Go tests stay in the package they cover. Use `//go:build live`,
`//go:build bench`, or `//go:build github` for opt-in external tests; never an
environment-variable `t.Skip`.

## 3. Where to add a test

| Change | Tier | Typical command |
|---|---|---|
| Protocol/infer helper | `unit/bundle` or `unit/serve` | `scripts/test.sh dev` |
| CLI command surface | `contract/conformance` | `scripts/test.sh pr` |
| Manifest/ABI rule | `contract/conformance` + fixture | `scripts/test.sh pr` |
| CLI behavior | `integration/cli` | `scripts/test.sh pr` |
| Server API/settings/jobs | `integration/server` | `scripts/test.sh pr` |
| App install/activation | `integration/apps` | `scripts/test.sh pr` |
| Offline sync | `integration/sync` | `scripts/test.sh pr` |
| Gateway request/scheduling | `e2e/gateway` | `scripts/test.sh gateway` |
| Real bundle run/serve | `e2e/bundle` | `scripts/test.sh heavy` |
| Real GPU placement/eviction | `e2e/scheduler` | `scripts/test.sh scheduler` |
| Live FlashHub/PyPI contract | `e2e/flashhub` | `scripts/test.sh flashhub` |
| Desktop UI | `e2e/desktop` | `scripts/test.sh desktop` |
| Release artifact/install | `release` target `gate` | `scripts/test.sh release --target gate` |
| Platform package | `release` target `linux`, `linux-arm64`, `windows` | `scripts/test.sh release --target <target>` |

If a test needs two tiers (for example “real daemon + fake GPU”), put it in the
lowest tier that owns the environment and add a capability to the profile.

The release workflow is one `release` profile with targets. Plain `release` is
the most complete run for the current host: on Linux it runs the full gate plus
the native package and, on an amd64 host, the cross arm64 package (`gate` +
`linux` + `linux-arm64`; arm64 hosts omit `linux-arm64`); on Windows it runs the
same Linux targets inside WSL, then the native `windows` package. `--target`
narrows to exactly the named target(s) and runs the gate only when `gate` is
included. `--gpu` makes the scheduler matrix mandatory and requires `gate` (on
Windows it is forwarded to the WSL gate). See
[release_verification_standard.md](release_verification_standard.md) §3 for the
exact modules and evidence each target produces.

### App install/prepare acceptance

Any change to `internal/apps`, `host.Pull`, app management endpoints, or the
desktop app flow must cover the real flow, not only a mocked `Prepare`:

- fresh install → prepare → each model appears in `GET /api/v1/models` with
  `bundle_cached` and `weights_cached` true; app state is `prepared`;
- reinstall when app state says `prepared` but the bundle marker is truncated:
  the `AlreadyReady` shortcut must fall through, `host.Pull` repairs the marker,
  and the model becomes visible;
- force reinstall re-runs pull (it must not trust the previous `prepared` flag);
- cancel install → `canceled` (not `failed`), and a retry succeeds;
- interrupted `configuring` returns to `prepared` with a retry hint;
- a corrupted uv wheel cache recovers automatically (no manual cache clean);
- a Windows-only app can be prepared on the Linux host;
- uninstall keeps model caches unless `--purge-models` is set.

### flashserver API flows

Any new or changed flashserver endpoint, request field, or response field must
also be driven through the real daemon over HTTP (not only a Go handler unit
test). The acceptance tests live in `integration/server` and `integration/apps`;
inference belongs in `e2e/gateway`. Cover each changed flow:

- **Model disk:** preload → `GET /api/v1/models` → serve options → clean/unload.
  Requests use `model`; the list row exposes normalized `model`
  (`namespace/model:version`) plus the display-only `bundle_ref`; jobs, scheduler
  rows, logs, and clean results use `model`; no `ref`/`refs`/`requested_model`
  appears in an external payload. Cover versioned and versionless preload
  (versionless = latest cached version, repaired if incomplete, else catalog latest), versioned clean
  (one version) and versionless clean (all versions), and local-first behavior
  when the catalog is unavailable. Seed two cached refs with the same
  model+version and assert the list returns one row; reseed two versions and
  assert two rows. `repo` is an advanced resolution hint, not a cache key; a
  hint must not create a second row for the same model+version. A preload whose\n  manifest declares an impossible VRAM/RAM/GPU requirement must return 409 and\n  leave the bundle cache empty (the manifest is fetched alone for admission).
- **App lifecycle:** install → status → run configuration (`setup.scripts`) →
  uninstall (keep caches) → reinstall → configure. All state is read from
  `/api/v1/apps*`; app models expose `model` only, and the setup script receives
  the model id (never the internal bundle ref). Install/prepare job events are
  user-facing: their message text and app log lines name the model id and never
  the internal ref. Use a fake catalog where the model id differs from the
  bundle ref, then assert no event message (or failure text) contains the ref.
- **Inference:** a request by model id reaches the child and returns the model
  id; a bundle ref is rejected; the gateway returns no bundle-ref header.

## 4. Writing a test

- File name: `test_<behavior>.py`; no `test_utils.py`, no `test_helpers.py`.
- Module docstring: one sentence explaining the boundary and required profile.
- Use `tests/support/paths.py` for `ROOT`, `TESTS_DIR`, `CONFORMANCE_FIXTURES`;
  never recompute `parents[N]`.
- Use `tests/support/acceptance.py` for `run_cli`, `prepare_bundle`, `free_port`,
  `wait_json`, `http_json`; never duplicate these helpers.
- Use `tmp_path` / `tmp_path_factory` for state. Set `FLASHCLI_HOME` to a temp
  directory; never write to the developer's real home.
- Allocate ports with `free_port()`; never hardcode a port that may be in a
  Windows excluded range.
- Wait for readiness with `wait_json`/bounded loops; never `time.sleep(30)` as a
  synchronization primitive.
- Failure messages must include the command, exit code, and relevant
  stdout/stderr tail.
- A test that starts a process must stop it in `finally`/fixture teardown.

## 5. Profiles and capabilities

`tests/profiles.json` has two maps:

- `modules`: named path globs (`gateway`, `scheduler`, `bundle`, ...)
- `profiles`: environment requirements plus `include`/`modules` selection

Profiles may also run commands or steps. Each command/step is an object with
`name`, `run`, `timeout_s`, and `expected_s`; release steps additionally declare
`outputs`. Identical `run` commands across merged targets are deduplicated, and
the runner uses the declared limits for heartbeats, slow-step warnings, and the
hard timeout.

Add a capability to `tests/support/capabilities.py` when a new environment is
needed (for example a new GPU vendor or external service). Then add it to every
profile that runs the test. A missing capability fails preflight with a
remediation message.

Every capability probe is independently timed and bounded (`FLASHCLI_TEST_PROBE_TIMEOUT_S`,
`FLASHCLI_TEST_INDEX_TIMEOUT_S`). `go` means **Go >= 1.24** (the version is
parsed, not just `which go`), and `python_index` probes the configured
`UV_DEFAULT_INDEX` / `UV_INDEX_URL` / `PIP_INDEX_URL` (also
`~/.flashcli/mirror.env`; default PyPI) so a wrong or unresponsive mirror fails
before the suite starts. `--check-env` prints the full preflight table with
durations and exits without collecting tests; `--list-steps` prints the
executable plan without requiring its environment.

Do **not** add:

```python
pytest.skip("no GPU")
pytest.mark.skipif(os.environ.get("CI"), ...)
pytest.importorskip("fastapi")
```

Instead:

- move the test to the module/profile that owns the requirement, or
- make the profile require the capability and fail preflight.

## 6. Adding a test: checklist

- [ ] The test is in the correct `tier/module` directory.
- [ ] It has no `pytest.skip`, `skipif`, or `importorskip`.
- [ ] It uses shared `support` paths/helpers and `tmp_path`.
- [ ] New capability is in `support/capabilities.py` and relevant profiles.
- [ ] New directory is added to a module in `tests/profiles.json`.
- [ ] New release step declares `name`, `timeout_s`, `expected_s`, and the
      `outputs` that prove it ran; an identical command is deduplicated.
- [ ] The owning profile passes with `skipped == 0`.
- [ ] The report `dist/test-reports/<profile>.json` shows the new tests.
- [ ] The test is mentioned in the relevant spec/standard if it pins behavior.

## 7. Review checklist for test changes

- [ ] Does the test fail for the bug/behavior it claims to cover?
- [ ] Does it test the real boundary (binary/daemon/socket/GPU) when the risk is
      at that boundary?
- [ ] Is the environment declared in a profile instead of hidden in a skip?
- [ ] Is state isolated (home, ports, temp dirs, processes)?
- [ ] Is the assertion specific enough to diagnose a regression?
- [ ] Does a focused module profile still pass after the change?
- [ ] Are English docs and the zh-CN mirror updated when behavior changes?

## 8. Fakes and live services

- **Fake FlashHub**: use a local `http.server`/`httptest` fixture. It must serve
  the same JSON shape as the real index, including both CDN layouts.
- **Live services** belong in `e2e/flashhub` and must be cheap: index/manifest
  fetch, no multi-GiB download unless the test is explicitly a pull test.
- **GPU** tests use the real device; do not model VRAM with a fake when the
  claim is about placement, eviction, or OOM behavior. Unit tests may use a fake
  allocator for policy branches.
- **Desktop** tests use the real window via Windows UI Automation; mocks are not
  accepted for UI behavior. They mutate the target daemon (preload/unload and
  app install/config/uninstall), so `FLASHCLI_DESKTOP_API_URL` must point at a
  disposable runtime, never the user's host installation. Every button in
  `desktop/src/main.rs` must be listed
  in `tests/e2e/desktop/button_coverage.json` with a real check, a unit/backend
  test, or an explicit `not-reachable` reason. A state the acceptance host can
  produce is **not** a valid `not-reachable` reason: remove the dead branch or
  drive the real flow (the app/model flows above run real installs, pulls, and
  dialogs, so the manifest has zero `not-reachable` entries). The contract test
  `tests/e2e/desktop/test_button_coverage.py` fails when a new button has no
  declared coverage or a manifest check does not exist. Browser and native-dialog
  buttons are still clicked for real; `FLASHCLI_DESKTOP_TEST_LINKS` and
  `FLASHCLI_DESKTOP_TEST_EXPORT_DIR` only replace the external side effect.

## 9. Reports, timing, and commands

Every profile writes:

```text
dist/test-reports/<profile>.xml   JUnit
dist/test-reports/<profile>.json  profile, commit, requirements, counts, timings
dist/test-reports/timings.jsonl   one line per run (all profiles, both outcomes)
dist/test-state/release.json      successful release step records (resume state)
```

For `release`, `<profile>` is the report label: `release` for a default run or an
explicit `--target gate`; `release-<targets>` for explicit target selections
(for example `release-linux` or `release-linux-linux-arm64`).

Each report records `duration_s`, a `steps` array (name, status, exit,
duration, declared outputs), and a `phases` array (`dev-bins`, `gofmt`,
`pytest`, `go`, cargo, and every package/build step). A failed run still writes
its report and timing line, with `failed_phase`, so a slow broken phase is
visible too; a missing capability writes a preflight report with
`failed_phase: "preflight"` and the timed probe table. `pytest` runs with
`--durations=10`; the report also keeps the ten slowest pytest and Go tests, so a
single slow test is attributable instead of being buried in a suite total.

Every step declares `timeout_s` (hard kill) and, for release steps,
`expected_s` (review budget) plus the artifacts in `outputs`. The runner prints
a heartbeat every `FLASHCLI_TEST_HEARTBEAT_S` seconds (default 20), so a step
waiting on a broken mirror is visibly stuck; when the timeout fires the whole
process tree is killed and the step fails with 124. Exceeding `expected_s`
prints a `WARN` without failing. Every profile also declares `budget_s`;
exceeding it prints a `WARN` with the slowest phases. Treat both as review items
and adjust the test instead of accepting a slow profile. Inspect recent runs:

```bash
python scripts/test.py --timings
```

### Resumable release steps

`release` is step-based. Each successful step is recorded in
`dist/test-state/release.json` with its commit + working-tree fingerprint,
resolved command, relevant `FLASHCLI_*` environment, platform, and declared
outputs. On a rerun:

- a step is **skipped** only when the fingerprint matches exactly and every
  declared output still exists;
- a failed or interrupted step is never recorded (its record is deleted before
  execution), so it always reruns;
- changing the commit, any working-tree file, the command, a declared output, or
  a relevant environment value invalidates reuse (the tree fingerprint is
  global, so a code change conservatively reruns the recorded steps);
- `--fresh` executes every step again even on the same tree (use it after
  changing a global toolchain or cache); `--resume` enables the same behavior
  for non-release profiles;
- `--list-steps` prints the step names, timeouts, expected budgets, and outputs.

This is why a late package failure does not force a full gate rerun: if the
gate steps passed on this exact tree, the rerun starts at the failed package
step. Evidence is still re-validated by the packaging scripts and by
`release_go.sh`; resumption only skips work whose artifact is present and whose
inputs are unchanged.

**Development loop:** run only the smallest profile that owns the change, then
the module gate, and run the full `release` profile only before publishing:

```bash
bash scripts/test.sh dev --module models   # or the owning module
bash scripts/test.sh gateway               # module gate
bash scripts/test.sh scheduler
bash scripts/test.sh pr                    # integration gate, before merge
bash scripts/test.sh release --check-env   # probe the release environment only
bash scripts/test.sh release --list-steps  # print the executable release plan
bash scripts/test.sh release               # full host release: gate + host packages
bash scripts/test.sh release --target gate # gate only
bash scripts/test.sh release --gpu         # gate + packages, GPU matrix required
bash scripts/test.sh release --target linux
bash scripts/test.sh release --target windows
bash scripts/test.sh release --fresh       # rerun every step; ignore saved results
```

Do not rerun `release` after every edit. Use `--timings` to compare a change
against previous runs; if a simple change makes a profile much slower, find the
regressed phase before merging.

On Windows, profiles that require Linux are automatically delegated to the
disposable `flashserver_test_ubuntu24` WSL distro (see
[development_verification_standard.md](development_verification_standard.md) →
Windows development execution). `desktop` and `bench` stay native.

`pytest` with no arguments runs `tests/unit` only. `pytest tests/<path>` is fine
for a single file during development, but it does not replace the profile gate.
`tests/unit/scripts/test_profiles.py` enforces the layout, module globs, strict
pytest config, and the no-skip rule for both Python and Go.

For a coverage review, run:

```bash
bash scripts/test.sh coverage
go tool cover -func=dist/test-reports/go-cover.out
```

`coverage` is a review tool, not a pass/fail gate by itself. Gateway/scheduler
changes should inspect uncovered branches in `internal/server` before merging.

## 10. Anti-patterns

| Anti-pattern | Why it is rejected |
|---|---|
| `pytest.skip` for a missing environment | Hides coverage and makes “green” meaningless |
| `pytest.importorskip` in a required suite | Turns a broken setup into a passing run |
| Shared `~/.flashcli` or fixed port | Order-dependent, flaky, destructive |
| `time.sleep` for readiness | Slow and racy; use readiness probes |
| Network call in `unit` | Non-deterministic and slow |
| Asserting on log text when a structured field exists | Brittle and hard to diagnose |
| One giant E2E test covering ten behaviors | A failure does not identify the regression |
| Copying helpers into a test file | Diverges from the shared host behavior |

## 11. Scheduler-critical acceptance

A change to `go/internal/server/scheduler.go`, gateway admission, Manager
drain/health, or the serve-host inference gate needs all four layers:

1. **Branch unit tests** for every decision and failure branch.
2. **Flow tests** that drive the real transition (queue then release, drain then
   resume, preempt then restart) rather than only calling helpers.
3. **Real GPU acceptance**: the release `gate` always runs
   `scripts/check_scheduler_coverage.py` and the scheduler Go tests; when GPU +
   native ABI are present it also runs `e2e/scheduler/**` and
   `tests/e2e/scheduler/scheduler_public.py`. `release --gpu` makes the matrix and
   scheduler module mandatory. Locally, `bash scripts/test.sh scheduler` runs the
   same coverage gate plus the scheduler profile.
4. **Race and log proof**: `go test -race ./internal/server` three consecutive
   runs, plus tests that assert the documented `sched` event/fields.

### Required branch matrix

- **Acquire**: existing ready/busy lease; starting/stopping/draining wait; start
  error; context cancel; placement success; eviction; busy preemption; enqueue;
  queue full; wait timeout; start failure; scheduler shutdown.
- **Placement**: max_loaded, VRAM shortage, CPU fallback, CPU disabled, no
  compatible runtime, no manifest metadata, reserved inventory.
- **Eviction/drain**: LRU idle victim, background-busy skip, drain endpoint
  error, not-idle resume, cancel during drain, lease race before stop, stop
  timeout, force unload.
- **Preemption**: starvation, min residency from `readyAt`, cooldown, no victim,
  defer reasons, victim drain/resume, draining counted as active.
- **Restart/crash/idle**: child crash with a lease, idle stop, restart on demand,
  daemon shutdown, stream cut.
- **Admission/fast-fail**: child queue full, busy timeout, stale snapshot,
  non-gated timeout, `X-Request-Id` propagation.
- **Logs**: one `sched acquire` per call, one `wait begin/end` per wait, one
  transition per drain/preempt/stop/start, no 50 ms repetition.

### Mechanics

- Do not use `time.Sleep` as the synchronization or assertion. Wait on state,
  an event, or a log line with a bounded timeout.
- Use thread-safe log sinks; background start/drain goroutines may log after the
  caller returns.
- Make drain/lease waits overridable in tests (they are package variables) and
  restore them with `t.Cleanup`.
- A test that passes only because a background branch did not run is not
  coverage; assert the transition.

### Old-scheme cleanup

When a scheduler mechanism is removed (for example the host FIFO inference
queue), delete its tests in the same change and add replacement tests at the
new boundary (serve-host gate, gateway fast-fail, Manager drain). A stale test
that still asserts the removed mechanism is a defect, even if it passes.

### Commands

```bash
bash scripts/test.sh scheduler            # coverage gate + real GPU matrix
go test -race -count=1 ./internal/server  # run three times
python scripts/check_scheduler_coverage.py
```
