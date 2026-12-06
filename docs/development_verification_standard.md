# Development verification standard

<p align="right"><strong>English</strong> · <a href="development_verification_standard.zh-CN.md">简体中文</a></p>

This is the authoritative process for verifying a change **before it is merged
to `dev`**. Release gating is separate: see
[release_verification_standard.md](release_verification_standard.md). How to add
or change tests is defined in [testing_standard.md](testing_standard.md).

The test suite has three dimensions:

| Dimension | Encodes | Lives in |
|---|---|---|
| **Tier** | execution boundary and isolation | first directory under `tests/` |
| **Module** | ownership and feature area | second directory under `tests/` |
| **Profile** | required capabilities and selected modules | `tests/profiles.json` |

A profile selects a set of `(tier, module)` paths. A selected test that cannot
run is a **failure**, not a skip. A test outside the profile is **not collected**.

## 1. Branch and commit policy

- Default: branch from `dev` (`feat/<topic>` or `fix/<topic>`), open a PR into
  `dev`.
- Local-only, unpushed maintenance explicitly requested by the maintainer may be
  committed directly on `dev`. Do not push those commits until the normal
  review/verification path is agreed.
- Never commit directly to `main`. `dev` → `main` is maintainer-approved
  **fast-forward only** — no squash and no merge commit; see
  [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow).
- One logical change per commit. Do not mix unrelated code, refactors, and docs.

## 2. Prerequisites

| Requirement | Notes |
|---|---|
| Go >= 1.24 | `GO=/path/to/go` overrides the binary for helper scripts. |
| `flashcli-bundle` editable install | `pip install -e "./flashcli-bundle[infer,test]"`. |
| Rust MSVC (desktop only) | `cargo test` from `desktop/`. |
| Linux or WSL | Integration and end-to-end tests run the real Linux binaries. |
| root / elevated shell | The release package targets install native packages for mandatory smoke; Windows release uses an elevated shell and WSL runs as root by default (`FLASHCLI_WSL_USER`). |
| NVIDIA GPU (scheduler profile) | `nvidia-smi` must see a device. |
| Network (flashhub/release) | FlashHub, ModelScope, HuggingFace, PyPI. |

Build only the binaries the tests use:

```bash
bash scripts/build_dev_bins.sh
```

This produces `dist/go/flashcli-linux-amd64` and
`dist/go/flashserver-linux-amd64`. Do **not** run `scripts/build_go.sh` for
testing: it builds release assets for Linux amd64/arm64 and Windows setup, none
of which pytest uses.

## 3. Test layout

```text
tests/
  unit/
    bundle/        bundle manifests, dependencies, infer, runtime layout
    models/        bundle-local model helpers
    runtime/       CUDA userland, native ABI, registration order
    scripts/       build-script bootstrap
    serve/         host-owned OpenAI/Anthropic protocols
  contract/
    conformance/   command surface and execution-ABI parity
  integration/
    apps/          apps API + fake FlashHub
    cli/           real CLI surface
    server/        real flashserver API
    serve/         real ServeEngine protocol matrix
    sync/          offline FlashHub sync
  e2e/
    gateway/       real daemon gateway + scheduler child
    bundle/        real bundle run/serve
    scheduler/     real GPU scheduler + host GPU reporting
    flashhub/      live FlashHub/PyPI contracts
    runtime/       install/runtime matrix
    flashrt/       real FlashRT headers and ABI echo
    desktop/       Windows UI Automation
  release/         release build, install, and artifact checks
  bench/           benchmark helper tests only
  support/         paths, capabilities, fake services
  profiles.json    profile and module registry
```

Go tests stay next to their packages (`go/internal/*`). Focused profiles use
`go test ./internal/<area>/...`; the default Go suite is `go test ./...`.

## 4. Profiles

`tests/profiles.json` is the only source of truth. Every profile declares its
required capabilities and the paths or modules it selects.

| Profile | Selects | Requires | Use |
|---|---|---|---|
| `dev` | `unit/**`, `contract/**` | Go, C compiler, test extras | Every edit |
| `pr` | unit, contract, integration | Linux, Python 3.12, dev binaries | Before PR / merge to `dev` |
| `gateway` | gateway module | Linux, dev binaries | Gateway/API changes |
| `scheduler` | scheduler module + real GPU script | GPU, dev binaries | Scheduler/gateway placement changes |
| `heavy` | unit, contract, integration, gateway, bundle | Linux, Python 3.12, test extras | Before `main` / RC |
| `flashhub` | live FlashHub, PyPI, ModelScope, HuggingFace | Network | Nightly / before release |
| `github` | uv GitHub release fallback | GitHub reachability | GitHub fallback changes |
| `runtime` | runtime matrix | root, C compiler | Install/runtime changes |
| `flashrt` | FlashRT ABI echo | FlashRT headers | Native ABI changes |
| `desktop` | real Windows UI Automation with separate preload/unload, UI, and scheduler flows (per-flow timeout) | Windows, built exe, GPU, three cached serve models | Desktop changes |
| `release` | one profile with targets `gate` (unit, contract, integration, gateway, bundle, flashhub, release, desktop `cargo test`, plus the GPU scheduler matrix when visible) and `linux` / `linux-arm64` / `windows` (platform packages). Plain `release` runs the gate plus every host-applicable package target; `--target` narrows the run | target-specific | Publish gate and platform packaging |
| `bench` | benchmark helpers | — | Manual performance work |
| `coverage` | all Go packages | Go | Coverage review before a risky change |

Run from the repository root:

```bash
bash scripts/test.sh dev
bash scripts/test.sh pr
bash scripts/test.sh gateway
bash scripts/test.sh scheduler
bash scripts/test.sh heavy
bash scripts/test.sh flashhub
bash scripts/test.sh github
bash scripts/test.sh runtime
bash scripts/test.sh desktop
bash scripts/test.sh release                       # Linux amd64: gate + linux + linux-arm64
bash scripts/test.sh release --target gate         # gate only
bash scripts/test.sh release --gpu                 # selected targets must include gate
bash scripts/test.sh release --target linux
bash scripts/test.sh release --target linux-arm64
python scripts/test.py release                     # Windows: Linux targets via WSL + native windows
python scripts/test.py release --target windows    # Windows: native package only
bash scripts/test.sh coverage
bash scripts/test.sh gateway scheduler
bash scripts/test.sh pr --module gateway
```

`release` is one profile, not a family of profiles. Plain `release` is the
**most complete run for the current host**:

- `release` (Linux amd64): `gate` + `linux` + `linux-arm64`. It runs the full
  host gate (the GPU scheduler matrix runs automatically when a GPU is visible)
  and then builds the native amd64 package plus the cross arm64 package.
- `release` (Linux arm64): `gate` + `linux`; the native `linux` target already
  builds arm64, so the cross `linux-arm64` target is omitted.
- `release` (Windows): the Linux targets (`gate` + `linux` + `linux-arm64`)
  run inside WSL, then the native `windows` package runs on Windows. A Windows
  release host must have a working WSL distribution.
- `release --target gate`: the gate only.
- `release --target linux` / `--target linux-arm64`: that Linux package only.
  Package targets do **not** run the gate unless `gate` is also selected.
- `release --target linux,linux-arm64`: both Linux packages, no gate.
- `release --target gate,linux`: the gate plus the Linux amd64 package.

`--target` overrides the default wholesale and may be repeated or comma-separated.
On Linux, host-applicable means the target has no `platform` restriction or its
`platform` is `linux`. On Windows, the Linux targets are host-applicable through
WSL; `release_target_plan` splits them into a WSL child run followed by the
native `windows` target. Set `FLASHCLI_WSL_DISTRO` to pick a specific WSL
distribution; otherwise the runner prefers an installed `Ubuntu-24.04`, then
`Ubuntu-22.04`. A missing WSL is a hard failure, never a silent skip.

`release --gpu` makes the GPU scheduler matrix **required** and fails without a
GPU. It is valid only when the selected targets include `gate`: plain `release`
on either Linux or Windows includes `gate`, so `release --gpu` works on both
(Linux uses the host GPU; Windows forwards `--gpu` to the WSL gate). To require
the matrix without running packages use `release --target gate --gpu`.

The `scheduler` / `release --gpu` matrix loads public bundles; use a GPU host
whose glibc/libstdc++ satisfy those bundles (for example Ubuntu 24.04 or an
NVIDIA PyTorch container). Ubuntu 22.04 package builds are unaffected.

`gateway scheduler` selects the union of both profiles. `--module` intersects
with the selected profile, so `pr --module gateway` runs only gateway paths that
are also part of `pr`.

`scripts/verify_e2e.sh` is a compatibility wrapper:

| Invocation | Profile |
|---|---|
| `verify_e2e.sh` | `pr` |
| `verify_e2e.sh --heavy` | `heavy` |
| `verify_e2e.sh --heavy --network` | `release` (full host) |
| `verify_e2e.sh --heavy --network --gpu` | `release --gpu` |
| `verify_e2e.sh --network` | `pr flashhub` |

## 5. Zero-skip contract

A required profile must report `skipped == 0`.

1. Missing capability is checked **before** collection and exits with
   `[test-profile] ERROR`. It never becomes a skipped test.
2. Required suites must not use `pytest.skip`, `pytest.mark.skipif`,
   `pytest.importorskip`, or environment-variable gates.
3. Platform-specific tests are excluded by directory/profile or Go build tags,
   so they are not collected.
4. Go live/benchmark/GitHub tests use `//go:build live`, `//go:build bench`, or
   `//go:build github`; the default `go test ./...` has no skips.
5. `xfail(strict=True)` is allowed only for a known bug with an issue link and
   an expiry date, never for a missing environment.
6. `--allow-skips` is a local debugging escape hatch. It is forbidden in PR and
   release runs.

Each run writes:

```text
dist/test-reports/<profile>.xml   JUnit
dist/test-reports/<profile>.json  profile, commit, requirements, counts
```

The JSON report records `passed`, `failed`, `skipped`, selected modules, and the
environment. A release gate checks the commit, heavy/network flags,
`strict=true`, and `skipped=0` in `dist/e2e-pass.json`.

## 6. Contract checks by change type

| Change | Required work |
|---|---|
| HTTP API (`/v1/*`, `/api/v1/*`) | Update `go/internal/server/openapi.yaml` (the **single** contract; embedded and served at `/openapi.yaml`). Update `docs/flashserver-api.md` + `.zh-CN.md` (`/docs` renders the contract automatically), the desktop caller, and an acceptance/unit test. Grep the old path and confirm it returns 404. |
| CLI command/flag | Command help + CLI tests; `tests/contract/conformance/test_command_parity.py` if the command surface changed. |
| Desktop behavior | `desktop/README.md`, `docs/flashserver-desktop.md` + `.zh-CN.md`, `cargo test`; run the `desktop` profile for UI changes. |
| Bundle manifest / execution ABI | Authoritative spec + `.zh-CN.md`, bundle `README`/`BUILD`, `flashcli bundle validate`, conformance fixtures. |
| Scheduler / gateway placement | `docs/flashserver_gateway_scheduler_spec.md` + `.zh-CN.md`; run `gateway` and, when hardware is available, `scheduler`. |
| Docs only | [documentation_standard.md](documentation_standard.md) checklist. |

Do not land an API change with only the handler and a unit test: the OpenAPI
contract, API index, console reference, desktop caller, and zh-CN mirror are
part of the change.

## 7. Stale-binary and environment rules

- Profiles that use `dev_bins` refuse binaries older than `go/` sources. With
  `--no-build`, `scripts/test.py` fails fast instead of silently testing old
  code.
- `FLASHCLI_GO_BIN` / `FLASHSERVER_BIN` explicitly set by the caller are
  trusted; the freshness check is skipped.
- `PYTHON_BIN=/path/to/python` selects the interpreter for the runner.
- `FLASHCLI_ACCEPTANCE_HOME` reuses the venv/uv cache between runs (default
  `/tmp/flashcli-acceptance`).
- `FLASHCLI_SCHEDULER_PORT` selects the scheduler port when the default `8795`
  is reserved (for example a Windows Hyper-V excluded range).
- `release` runs the real GPU scheduler matrix automatically when `nvidia-smi`
  sees a GPU and the selected targets include `gate`; without one it prints a
  hint and runs the non-GPU gate.
  `release --gpu` makes the GPU matrix a hard requirement and fails without a
  GPU or when the selected targets exclude `gate`.
- Desktop profile: set `FLASHCLI_DESKTOP_API_URL` and
  `FLASHCLI_DESKTOP_MODELS` to model ids from `GET /api/v1/models` (first two =
  scheduler/UI pair, third = disposable unload model; bundle refs are rejected). Flows run as `preload -> unload -> models -> request -> app ->
  ui -> [hub] -> scheduler`; each has its own
  `FLASHCLI_DESKTOP_FLOW_TIMEOUT` (default 240 s) and a timeout is a failure,
  not an infinite wait. Only preload/unload mutate the cache; the scheduler flow
  uses `-NoUnload`. Set `FLASHCLI_DESKTOP_MULTI=0` for a UI-only run.

## 8. Definition of done for a PR

- [ ] `bash scripts/test.sh dev` passes with `skipped == 0`.
- [ ] `bash scripts/test.sh pr` passes for API/CLI/daemon/cache changes.
- [ ] `bash scripts/test.sh heavy` passes before `main` or an RC.
- [ ] Scheduler/gateway changes run `gateway`; scheduler/placement changes run
      `scheduler` (or `release --gpu` on a GPU host).
- [ ] Desktop changes run `cargo test`; the `desktop` profile (including the
      default multi-model flow) needs a GPU and two cached serve models.
- [ ] Contract docs and zh-CN mirror updated; removed endpoints return 404.
- [ ] No stale `dist/go` binaries, secrets, weights, or build output committed.
- [ ] Commits are logical Conventional Commits; branch is rebased on `dev`.
- [ ] Documentation links resolve and `docs/README.md` indexes new docs.

## 9. Failure handling

| Symptom | Action |
|---|---|
| `[test-profile] ERROR: missing requirements` | Install the missing capability or select a profile that does not require it. |
| `skipped > 0` | Move the test to the module/profile that owns its environment; do not weaken it with `skipif`. |
| Stale binary | Run `scripts/build_dev_bins.sh`, then rerun. |
| New endpoint returns 405 instead of 404 | Check route ordering/catch-all patterns; add the path to an acceptance test. |
| Docs/API drift | Fix the authoritative contract first, then the index/console/mirror. |
| Flaky or environment-only failure | Reproduce with the same profile; record the command and environment in the PR. Do not mark green without a run. |
