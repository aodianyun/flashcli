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
| `e2e/flashhub` | live FlashHub, PyPI, ModelScope, HuggingFace | offline-only assertions |
| `e2e/desktop` | real Windows window + UI Automation | HTML console/mock API |
| `release` | real release builds, installers, install scripts | ordinary feature assertions |
| `release-windows` | real desktop release build + Inno Setup compile | mocked installers or pre-baked artifacts |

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
| Release artifact/install | `release`, `release-windows` | `scripts/test.sh release` then `python scripts/test.py release-windows` |

If a test needs two tiers (for example “real daemon + fake GPU”), put it in the
lowest tier that owns the environment and add a capability to the profile.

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

Add a capability to `tests/support/capabilities.py` when a new environment is
needed (for example a new GPU vendor or external service). Then add it to every
profile that runs the test. A missing capability fails preflight with a
remediation message.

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
  accepted for UI behavior. Every button in `desktop/src/main.rs` must be listed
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
```

Each report records `duration_s` and a `phases` array (`build`, `gofmt`,
`pytest`, `go`, and every command). A failed run still writes its report and
timing line, with `failed_phase`, so a slow broken phase is visible too.

Every profile also declares `budget_s`. Exceeding the budget prints a `WARN`
with the slowest phases; treat it as a review item and adjust the test instead of
accepting a slow profile. Inspect recent runs with:

```bash
python scripts/test.py --timings
```

**Development loop:** run only the smallest profile that owns the change, then
the module gate, and run the full `release` profile only before publishing:

```bash
bash scripts/test.sh dev --module models   # or the owning module
bash scripts/test.sh gateway               # module gate
bash scripts/test.sh scheduler
bash scripts/test.sh pr                    # integration gate, before merge
bash scripts/test.sh release               # release gate only before publishing
```

Do not rerun `release` after every edit. Use `--timings` to compare a change
against previous runs; if a simple change makes a profile much slower, find the
regressed phase before merging.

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
