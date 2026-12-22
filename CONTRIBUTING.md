# Contributing to flashcli

Thank you for contributing. This project is intended for open source on GitHub. The audience includes third-party integrators, bundle authors, and maintainers.

**Language policy**

| Location | Language |
|----------|----------|
| Code, shell scripts, YAML/JSON comments | **English** |
| User-facing docs (`README.md`, `docs/*.md`, `bundles/*/README.md`, …) | **English** (with optional `*.zh-CN.md` translations) |
| Explicit Chinese docs (`*.zh-CN.md`, `docs/*zh-CN*`) | 简体中文 |

## Repository layout

```text
flashcli/
├── flashcli-bundle/        # Bundle protocol + infer package (flashcli_bundle)
├── go/                     # Host CLI (Go binary; no model forward passes)
├── desktop/                # egui/eframe desktop client + Windows installer source
├── installer/windows/      # Inno Setup installer source
├── bundles/                  # Model bundle sources + release-matrix.env
├── scripts/                  # Shared release pipeline
└── docs/                     # User-facing documentation (maintainer docs: see CONTRIBUTING)

FlashRT/                      # Sibling clone — inference kernels (build input only)
```

flashcli **distributes and loads** Model Bundles; inference lives in bundle `entry` modules and FlashRT.

**Maintainers:** build/release workflow → [docs/bundle_builder_guide.md](docs/bundle_builder_guide.md) · [docs/runtime_matrix.md](docs/runtime_matrix.md). Full index: [docs/README.md](docs/README.md).

## Workflow at a glance

| Phase | Steps |
|---|---|
| **Develop** | Branch off `dev` → code → `bash scripts/test.sh dev` (unit + contract) → apply the contract and cross-platform checklists → PR into `dev`. |
| **Integrate** | Review (including the cross-platform contract boundary) → `bash scripts/test.sh pr` (offline integration) → rebase/squash into `dev`; run `bash scripts/test.sh heavy` before `main` or a release candidate. |
| **Release** | Bump versions on a release branch and merge them into `dev` by PR → `bash scripts/test.sh flashhub` → `bash scripts/test.sh release` on the final `dev` tip (full host gate + clean-VM package evidence; the runner refuses a commit that is not on `origin/dev`; on a Windows host it runs native Windows first, then the Linux variants in WSL) → fast-forward `main` to the gate-validated `dev` commit (maintainer approval) → write the release notes to an untracked file → `release_go.sh --upload --notes-file <file>` (creates/pushes the annotated tag) → `verify_release.sh`. |

**`dev` is PR-only.** Never commit or push directly to `dev`, including maintenance work, version bumps, and release notes; do the work on a local branch and merge it through a reviewed PR. A commit that is not on `origin/dev` cannot be the release tip, and the release runner refuses to start the gate for it.

Details: [development_verification_standard.md](docs/development_verification_standard.md) · [testing_standard.md](docs/testing_standard.md) · [logging_standard.md](docs/logging_standard.md) · [release_verification_standard.md](docs/release_verification_standard.md) · [Git workflow](#git-workflow).

**Cross-platform contract first.** A shared functional module has one caller-visible API and behavior on every supported OS; callers do not know which OS they run on. OS mechanics stay behind build-tagged platform adapters, while business/feature tests stay OS-independent. Follow [architecture.md → Cross-platform module boundary](docs/architecture.md#cross-platform-module-boundary-required-reading) and [testing_standard.md → Platform-independent contract tests](docs/testing_standard.md#platform-independent-contract-tests) for every change.

## Development setup

```bash
cd flashcli
./install.sh --from-source          # build+install the Go host
bash scripts/build_dev_bins.sh      # local test binaries (see "Test binaries")
pip install -e "./flashcli-bundle"   # protocol (for pytest)
# To run infer module and HTTP protocol tests locally (pytest/httpx/httpx2/numpy):
pip install -e "./flashcli-bundle[infer,test]"
flashcli doctor
```

On Windows, install Git for Windows (Bash) or set `FLASHCLI_BASH`; Windows
profiles that run `bash` build/test steps check the `git_bash` preflight and
reject the WindowsApps WSL alias.

Verification has two authoritative process documents:

- [development_verification_standard.md](docs/development_verification_standard.md) — test tiers, modules, profiles, zero-skip contract, contract checks, PR definition of done.
- [testing_standard.md](docs/testing_standard.md) — **authoritative** for adding/changing tests: layout, profiles, fixtures, review checklist, anti-patterns.
- [release_verification_standard.md](docs/release_verification_standard.md) — release gate, versioning, release sequence, artifacts, notes, post-release checks.

Quick commands:

```bash
bash scripts/test.sh dev                # fast unit + contract
bash scripts/test.sh pr                 # offline unit + contract + integration
bash scripts/test.sh gateway            # gateway module only
bash scripts/test.sh scheduler          # scheduler coverage gate + real GPU matrix
bash scripts/test.sh heavy              # + real gateway/bundle E2E
bash scripts/test.sh flashhub           # live FlashHub/PyPI contracts
bash scripts/test.sh github             # uv GitHub release fallback
python scripts/test.py gate             # current-OS correctness gate (GPU required by default)
python scripts/test.py gate --skip-gpu  # explicit, recorded GPU waiver
python scripts/test.py gate --with-wsl  # Windows: native Windows + WSL Linux gate
python scripts/test.py install_smoke    # package + real install/startup smoke
python scripts/test.py release          # all platforms (Windows + WSL; Linux host fails closed)
python scripts/test.py release --platform linux   # Linux host explicit partial release
python scripts/test.py release --platform windows
bash scripts/test.sh coverage           # Go coverage report for review
bash scripts/test.sh desktop            # Linux cargo test; Windows cargo test + real UI Automation
```

`tests/profiles.json` is the single source of truth for profile scenarios and
their `platforms.linux` / `platforms.windows` variants. A selected test that
cannot run fails the profile; it is never silently skipped. Linux evidence never
substitutes for Windows evidence, and on Windows `--with-wsl` explicitly adds
the Linux variant. `scripts/verify_e2e.sh` remains a compatibility wrapper
(`pr`, `--heavy` → `heavy`, `--heavy --network` → `release --platform linux`).
The old `--target`, `--gpu`, and `windows-python` forms were removed; use
`gate`/`install_smoke`/`release --platform`, `--skip-gpu`, and the profile
Windows variants respectively. Tests must isolate or run mutating flows in a
disposable environment, reuse prepared environments and large fixed resources
from cache directories such as `dist/` instead of rebuilding/redownloading per
test, and clean up (link-safely, on success/failure/timeout) without deleting
reusable caches; see [docs/testing_standard.md](docs/testing_standard.md).

`scripts/build_go.sh` is **release-only** (Linux amd64/arm64 + Windows assets for `flashcli`, `flashserver`, `flashserver-agent`, and `flashserver-setup`);
do not use it just to run tests. Profiles that use dev binaries refuse `dist/go`
binaries older than `go/` sources.

### Binaries and the desktop client

Release artifacts, naming, and the publish sequence are defined in
[release_verification_standard.md](docs/release_verification_standard.md) §6.
Local tests use `scripts/build_dev_bins.sh`; release assets use
`scripts/build_go.sh`.

The desktop client lives in `desktop/` (Rust, egui/eframe) and only uses the
daemon's HTTP API; see [desktop/README.md](desktop/README.md). Build the Windows
package (client + Go assets + Inno Setup, requires Rust MSVC and Inno Setup 6.6+):

```bash
powershell -ExecutionPolicy Bypass -File scripts/build_windows_package.ps1
# reuse already-built Go assets: add -SkipGo
```

Layout: `go/cmd/{flashcli,flashserver,flashserver-setup,flashserver-agent}` (entrypoints),
`go/internal/server` (daemon API + embedded console), `go/internal/runtimecontrol`
(Agent control API), `go/internal/setup` (installers), `installer/windows/` (Inno Setup script).

### Shared host code (CLI + flashserver)

`flashcli` and `flashserver` are frontends over the same cache. Cache discovery, weights key/readiness, runtime IDs/paths, disk accounting, ref-path resolution, and cleanup **must** live in `go/internal/host` and be reused by both.

- Do **not** add a second marker walker, weights-readiness check, directory-size walker, or cleanup path resolver under `go/internal/cli` or `go/internal/server`.
- Implement new behavior in `host`, then call it from both frontends. Keep only presentation (flags, tables, prompts, HTTP handlers) in the frontend.
- Add/extend tests in `go/internal/host` and the relevant CLI command tests (`du`, `models list`, `bundle clean`). `go test ./...` must pass.
- `flashcli cache clean` removes only the shared tooling group (downloads, base Python, uv/m314dl). The API target `cache` additionally cleans device-scoped `stale_models`; shared cache clean never removes derived runtime caches (`models/derived`), which are model data. The CLI has no device identity, so model bundles/weights/runtimes/derived caches belong to `flashcli bundle clean` / `/v1/models/clean`; shared weights/runtime stay while another cached ref references them, while runtime caches are per bundle ref/version.

Architecture rule: [docs/architecture.md](docs/architecture.md) → Shared host and service modules; placement checklist: [docs/module_layers.md](docs/module_layers.md).

## Git workflow

### Branches

| Branch | Purpose |
|--------|---------|
| `main` | Release line (default). Only advances by fast-forward to a validated `dev` commit. |
| `dev` | Integration + validation branch. Direct pushes are disabled; day-to-day work lands here as reviewed PRs, and the release gate runs on its tip. |
| `feat/<topic>`, `fix/<topic>` | Short-lived work branches off `dev`; PR back into `dev`. |

Rules:

- Branch work off `dev`; open PRs **into `dev`**. Do not open PRs against `main`.
- **Never commit or push directly to `dev`** — it is PR-only. This includes "local-only" maintenance, version bumps, and release notes: do the work on a local branch and merge it through a reviewed PR. A commit that has not been merged into `origin/dev` cannot be the release tip; `scripts/test.py release` refuses to start unless HEAD is reachable from `origin/dev`.
- **Never rewrite pushed history** — no force-push to `main`/`dev`; fix forward with new commits.
- Rebase your branch on `dev` before merging; resolve conflicts locally (do not merge `main` into a feature branch just to update it).
- `main` advances only by **fast-forward** to a `dev` commit that passed the full gate:

  ```bash
  # on the final dev tip, with the release bump already merged by PR and the gate green
  bash scripts/test.sh release   # writes dist/e2e-pass.json for dev HEAD
  git switch main && git pull --ff-only origin main
  git merge --ff-only dev
  git push origin main
  # release_go.sh --upload creates and pushes the annotated tag from --notes-file
  ```

  Never squash into `main`, never create a merge commit on `main`, and never push
  `main` without explicit maintainer approval. If a hotfix lands on `main`, bring
  it back into `dev` (merge `main` into `dev` or cherry-pick) before the next
  fast-forward so the two branches never diverge.

- Because `main` fast-forwards, the history on `dev` is the published history:
  keep it attributable. Rebase merges preserve the original author; squash
  merges must add `Co-authored-by: Name <email>`.

### Commit messages (Conventional Commits)

```
type(scope): imperative summary
```

- **type** ∈ `feat | fix | refactor | perf | docs | test | build | ci | chore`.
- **scope** is optional but preferred: `host`, `install`, `weights`, `venv`, `manifest`, `native`, `cli`, `flashhub`, `bundle`, `docs`, `go`, `python`.
- **summary**: imperative mood ("add", not "added"), ≤ ~72 chars, no trailing period.
- **body** (optional): *why* + notable changes, wrapped at ~72 cols.
- **breaking changes**: add a `BREAKING CHANGE:` footer describing the impact.
- **issue refs**: add `Refs: #123` / `Closes: #123` in the footer.

Rules:

- **One logical change per commit.** Don't mix unrelated code, refactors, and docs. A pure docs change is `docs: …` (or `docs(scope): …`); a bug fix is `fix(…)` even when it also touches a doc.
- Don't mix pure formatting/renames with behavior changes in one commit.
- Don't commit secrets/tokens, `dist/`, `build/`, `.native-cache/`, `logs/`, model weights, or FlashRT source.
- Keep subjects/bodies in **English** (see Language policy).

Examples:

```
feat(install): add --branch alias for --ref (default main)
fix(cuda): use host loader before pip-installing CUDA userland
docs(environment): document only variables the Go host reads
refactor(weights): share cache-key resolution between pull and run
```

### Commit hygiene

A PR should read as a short series where every commit has one reason to exist — not one commit per file or per edit, and not the fewest commits at any cost.

- **Split by reason, not by file.** Implementation, its tests, and the docs that change with it belong in one commit; unrelated fixes, refactors, and formatting stay in their own commits.
- **Do not over-split one change.** A commit that only adds the test, the doc line, or the version bump for the previous commit is folded into that commit before review.
- **Do not stack self-corrections.** WIP, fixup, "address review", and "fix typo" commits must not reach `dev`: fold them into the commit they correct with `git rebase -i dev` or `git commit --amend` while the branch is unpushed.
- **Keep the series self-consistent.** Each commit should build and pass tests where practical, so `dev` stays bisectable and no later commit exists only to repair an earlier one.
- **Clean up before review.** Rebase on `dev` and squash leftovers before opening or updating a PR; once pushed, fix forward instead of rewriting shared history.

### Merging

- PRs target `dev` and must pass `bash scripts/test.sh pr` (or at least `dev` for docs-only changes), with `skipped == 0`, and be `gofmt` clean.
- Feature branch → `dev`: choose by commit quality.
  - **Rebase and merge (default)** when the branch is already a series of logical Conventional Commits: GitHub "Rebase and merge", or `git rebase dev` + fast-forward. Authorship and messages are preserved and history stays linear, so the original author stays visible after `main` fast-forwards.
  - **Squash** only for exploratory branches (WIP/fixup commits, repeated rewrites). Keep the author visible with `Co-authored-by: Name <email>` in the squash message.
  - Do **not** create `--no-ff` merge commits on `dev` (no merge bubbles).
  - Do not force-push `dev` once it is shared; replace a commit you just pushed by mistake only with `--force-with-lease`.
- `dev` → `main`: **fast-forward only** (see Branches). No squash, no `-s ours` record, no merge commit.

### Branch protection

The repository rulesets enforce the rules above; do not rely on convention alone:

- `dev` accepts changes only through a pull request. Force pushes, deletion, and
  merge commits are rejected; squash and rebase merges are allowed. The two
  maintainers can merge without a second approval through the ruleset bypass,
  including their own pull requests.
- `main` accepts only fast-forward updates; force pushes and deletion are
  rejected, and pull requests targeting `main` are closed. `release_go.sh
  --upload` also refuses to publish unless `origin/main` equals `origin/dev`,
  so a divergent `main` cannot become a release.
- Tags matching `v*` cannot be deleted or moved.
- `.github/CODEOWNERS` lists `@linivivi0` and `@aodianyun`; an approval from
  either one satisfies the code-owner requirement. GitHub does not allow a pull
  request author to approve their own pull request.

### Contract changes

Before committing, follow the change-impact table in
[development_verification_standard.md](docs/development_verification_standard.md#6-contract-checks-by-change-type).
Every HTTP/API change updates the single OpenAPI contract, the API index, the
console reference, the desktop caller, and the zh-CN mirror in the same change.

### Releases

Releases are cut from **`main`**, and `main` only ever points at a `dev` commit that passed the full gate. Do not publish from `dev`, and do not move `main` to an unvalidated commit. The version bump and every other change reach `dev` through a PR; release notes are **not committed** (they are a file passed to the release script).

Validate host changes on `dev` by building from source — `bash install.sh --from-source --branch dev`, or `bash scripts/build_go.sh` + install the binary. Note `install.sh --branch dev` **without** `--from-source` still installs the latest *published* release, so it does **not** exercise dev host code.

Host releases are **incremental**: keep every published release and tag; remove only unpublished test/draft releases.

**Host (Go) release checklist:**

1. Bump `[project].version` in `pyproject.toml` (the single source), `version` in `desktop/Cargo.toml` (three-part prefix, e.g. `1.0.9`), and `info.version` in `go/internal/server/openapi.yaml` on a release branch; commit (`chore(release): bump version to X`) and merge it into `dev` through a PR. The bump must be on `origin/dev` before the gate. Packaging fails if the desktop prefix diverges, and `tests/unit/server/test_version_sync.py` fails if the OpenAPI version does. The host version is `X.Y.Z.YYYYMMDD` (no dots in the date); the release tag is `v<version>` (e.g. `v1.0.9.20261120`).
2. Check the live FlashHub/PyPI contracts on `dev`: `bash scripts/test.sh flashhub`.
3. **Gate on the `dev` tip.** On a Windows release host with WSL run `python scripts/test.py release` (all platforms). On a Linux host, plain `release` fails closed; run the explicit partial command `python scripts/test.py release --platform linux` (the compatibility wrapper `bash scripts/verify_e2e.sh --heavy --network` maps to this Linux-only form; it cannot replace Windows evidence). The gate must be green and `dist/e2e-pass.json` must record the `dev` HEAD commit with `heavy=true`, `network=true`, `strict=true`, `skipped=0`, and strict zero-skip gate entries for both `linux` and `windows`. The runner fetches `origin/dev` first and refuses to start unless the gate commit is reachable from it: a local or unpushed tip must be merged through a PR first. `gate` and `install_smoke` are standalone profiles with Linux and Windows variants; `release` composes both across platforms. The Linux `gate` variant covers unit/contract/integration, `e2e/gateway`, `e2e/bundle`, `e2e/flashhub`, `tests/release`, all Go packages, **always runs `scripts/check_scheduler_coverage.py`** (100% scheduler-critical coverage), and requires its declared `gpu_block` (real GPU scheduler matrix plus `e2e/scheduler`). Every GPU-dependent profile fails closed when the GPU/native ABI is missing; pass `--skip-gpu` only as an explicit, recorded waiver (never as GPU evidence). The Windows `gate` variant runs the same shared contract tests and Go `./...` entry as Linux, plus native Windows adapter/E2E acceptance (Python infer, fail-closed lanes) and `cargo test`; thin real-OS adapter tests remain platform-tagged, not business-test copies. If the gate fails, fix on `dev` through a PR and repeat — `main` must never point at an unvalidated commit. Run the checked-in command unchanged: do not inject environment variables, alternate git remotes, test selectors, pre-seeded gate outputs/results, or host-specific overrides to make the gate pass; pre-prepared immutable resource caches (weights, toolchains, rootfs/golden VM images) are environment prerequisites used through disposable copies/links, not injected results; fix the host or the test instead.
4. **Fast-forward `main`** to that commit: `git switch main && git pull --ff-only origin main && git merge --ff-only dev && git push origin main`. Do not create the tag here: `release_go.sh --upload` (step 7) creates and pushes the annotated tag from `--notes-file`. Never squash or merge-commit into `main`.
5. From `main`, verify packaging and build the installers.
   On Windows, plain `python scripts/test.py release` runs both platforms' `gate` and `install_smoke`; `python scripts/test.py install_smoke` builds/verifies packages without re-running the gate.
   On a Linux 22.04 host run `python scripts/test.py install_smoke` for Linux packages only.
   Windows `install_smoke` builds both Inno installers (native default and WSL) and the host-embed zip, and writes `dist/windows-package.json` plus `dist/windows-wsl-package.json`; Linux `install_smoke` writes `dist/linux-package.json` and, on amd64, `dist/linux-package-arm64.json` for the cross arm64 package.
   Install smoke is mandatory: Linux amd64 and both Windows flavors install/verify the packages in disposable environments (root / elevated clean VM with Hyper-V; Windows uses `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` and both clean checkpoints). The arm64 cross package records package inspection only because it cannot install on an amd64 host.
   To embed exactly the published binaries (or when Go is not installed on Windows), build them first with
   `bash scripts/build_go.sh` and pass `-SkipGo`; Go builds are reproducible (`-buildvcs=false`).
6. Write the release notes to an **untracked file** (for example `dist/release-notes.md`) per the standard below; never commit them. `release_go.sh --upload --notes-file <file>` uses the same text for the annotated tag body, GitHub, and Gitee.
7. On Linux/macOS (or Windows Git Bash) from `main`, publish both hosts in one command:

   ```bash
   FLASHCLI_LINUX_EVIDENCE=dist/linux-package.json:dist/linux-package-arm64.json \
   bash scripts/release_go.sh --upload \
     --notes-file <notes.md> \
     --linux-package dist/linux/flashcli-desktop-linux-amd64.deb \
     --linux-package dist/linux/flashserver-embed-linux-amd64.tar.gz \
     --linux-package dist/linux/flashcli-desktop-linux-arm64.deb \
     --linux-package dist/linux/flashserver-embed-linux-arm64.tar.gz \
     --windows-installer dist/windows/flashcli-desktop-setup-windows-amd64.exe \
     --windows-wsl-installer dist/windows/flashcli-desktop-setup-windows-wsl-amd64.exe \
     --windows-embed dist/windows-embed/flashserver-embed-windows-amd64.zip
   ```

   The script requires a clean `main` equal to `origin/main`, creates/pushes tag `vX` at HEAD, uploads the published asset set (CLI binaries, Linux desktop `.deb`/embed packages, both Windows installers and the embed zip), and fails if either GitHub or Gitee upload fails. Use `FLASHCLI_RELEASE_TARGET` only for a different release branch; `--allow-non-target` is for tests only.
   The Linux assets are reproducible; the Inno Setup installer is **not** byte-reproducible, so build it once and do not rebuild it after uploading — GitHub/Gitee display the uploaded asset SHA256.
   If the pinned **m314dl** version (or its release assets) changed, mirror it to the Gitee tools tag first: `GITEE_TOKEN=... bash scripts/mirror_m314dl.sh --upload` (tag `tools-m314dl-v<version>`). The host tries Gitee and GitHub in mirror-aware order, then falls back to the built-in downloader; CN users need this mirror for acceleration.
8. Verify the published assets in a clean environment: `bash scripts/verify_release.sh --version X` (isolated prefix; add `--mirror` for Gitee). `release_go.sh --upload` refuses without the matching `dist/e2e-pass.json`.
9. Sanity-check the published installer/package names and SHA256, and that
   `flashcli-linux-{amd64,arm64}`, the Linux desktop `.deb`/embed packages,
   both Windows desktop installers (native and WSL), and the Windows embed zip
   are present on both hosts.
10. Published asset names are **stable and unversioned** (the release tag carries the version). Share stable links: `https://github.com/aodianyun/flashcli/releases/latest/download/<name>` and `https://gitee.com/aodiansoft/flashcli/releases/download/latest/<name>`. Do not add `-v<version>` to published asset names.

#### Release notes standard

Concise; **Features** and **Fixes** only. Bold the key terms. Same text on GitHub and Gitee; host releases are **incremental** (keep previous releases/tags).

```markdown
# flashcli <version>

<one-line overview; bold the headline>

## Features
- **<area>**: <what changed, user-visible>

## Fixes
<!-- optional: only behavior broken in vPREV; omit this section when empty -->
- **<area>**: <what was broken → fixed>

**Full Changelog**: <compare or commits link>
```

Rules: short bullets, no raw commit dump, no extra sections; **English only** — no Chinese UI labels or translated summary lines; use English action names (Install, Start, Re-sync, Logs, Settings). Do not repeat the asset list or sha256: GitHub/Gitee render the uploaded assets automatically.

The notes are **release metadata, not repository content**. Keep them in an untracked file (for example `dist/release-notes.md`) and pass that file to `release_go.sh --notes-file`; do not add or update a `release-notes/` file in the tree.

**Write against the previous release, not against the commits.** The body is a
comparison: every bullet must be traceable to a difference between the previous
published tag (`vPREV`) and the new one (`vNEW`). Commit messages are raw
material only. **Omit `## Fixes` entirely when no `vPREV` behavior was broken**;
fixes made while building a feature introduced in `vNEW` belong inside that
Feature bullet.

Procedure:

1. `git log --oneline vPREV..vNEW` — understand what happened (do not copy it).
2. `git diff --stat vPREV..vNEW` and review the user-visible surface (commands,
   flags, APIs, manifests, installers). For each bullet ask: *could a user of
   `vPREV` have done this before?*
3. Classify honestly:
   - **Features** — capabilities that did not exist in `vPREV` (new commands,
     new components, changed defaults, new asset/format contracts).
   - **Fixes** — behavior that was **broken in `vPREV`** and now works. Include
     the observed failure (error text / symptom), not the internal commit.
   - Drop internal churn from developing unreleased code (fixes made while
     building a brand-new component are part of that feature, not fixes for
     `vPREV` users), refactors with no visible effect, and test/doc-only work.
4. Verify each claim against the diff or a real run; remove anything you cannot
   demonstrate. Prefer concrete user outcomes ("`du` counted hardlinked layers
   per runtime") over internal names.
5. End with the compare link `.../compare/vPREV...vNEW`. Do not repeat the asset
   list or sha256 — GitHub/Gitee render the uploaded assets automatically.

## Pull request guidelines

1. **Scope** — Keep changes in `flashcli/`. Do not commit FlashRT source changes inside flashcli PRs.
2. **No inference in CLI** — Do not add model-specific forward logic under `go/`. Use bundle `entry` modules.
3. **Host CLI vs bundle venv (invariants)** — See [docs/architecture.md](docs/architecture.md#host-cli-vs-bundle-infer-important).

   | Allowed in bundle venv | Host only (never bundle venv) |
   |--------------------------|-----------------------------------------------------------|
   | ``flashcli-bundle[infer]`` | ``flashcli`` (Go binary — never pip) |
   | ``python_dependencies`` from manifest (torch, transformers, …) | weight download / Hub clients (Go) |

   Bundle re-exec runs ``python -m flashcli_bundle.infer`` inside the bundle venv. Tests: ``tests/contract/conformance/`` and ``tests/unit/runtime/``. **Do not** prepend host ``site-packages`` or pip-install ``flashcli`` into bundle venvs.

4. **Bundle refs** — Upload to [FlashHub](https://flashhub.top); document the ref in the bundle README (and BUILD for maintainers). No bundled catalog file.
5. **Docs** — Update English docs when behavior or release workflow changes. Mirror important changes in `*.zh-CN.md` when applicable. Verification is defined by [development_verification_standard.md](docs/development_verification_standard.md) and [release_verification_standard.md](docs/release_verification_standard.md); do not duplicate their tiers or checklists elsewhere.
6. **Comments** — New code comments and script headers in English.
7. **Commits** — Follow the [Git workflow](#git-workflow) section: Conventional Commits (`type(scope): imperative`), **one logical change per commit**, no pushed-history rewrites.
8. **flashserver gateway/scheduler** — Follow [docs/flashserver_gateway_scheduler_spec.md](docs/flashserver_gateway_scheduler_spec.md) and [docs/plans/flashserver_gateway_scheduler_plan.md](docs/plans/flashserver_gateway_scheduler_plan.md). `/v1/*` is the OpenAI gateway, `/api/v1/*` is management; applications and the desktop must never start/stop/load/unload models or use child endpoints. Preload/unload are disk operations, resident start/stop is scheduler-owned, and placement is host-only. Update the spec and its zh-CN mirror for every behavior change.
9. **PR base branch** — PRs must target `dev`. `.github/workflows/pr-target-dev.yml` comments on and closes any PR whose base is not `dev`; recreate the PR against `dev` instead of retargeting long-lived branches.
10. **PR descriptions, docs, and release reports** — Treat PR descriptions, documentation/specs, and release notes/reports as UTF-8 Markdown. When creating or editing them through a shell or API, write the content to a UTF-8 file and encode it with a JSON serializer; never interpolate Markdown through a double-quoted PowerShell here-string, where backtick escapes inject control characters (for example `` `bash `` drops the leading `b`). Before committing or publishing, verify the content has no mojibake, no C0 control characters except newline/tab, and no `U+FFFD` replacement characters. Keep every statement relevant and intelligible: describe the change, contract, behavior, or verification in plain language, with no unrelated trivia, unexplained internal shorthand, or opaque filler. Do not paste untracked local artifact paths or hashes (such as a locally built installer under `dist/`); state that it was built and verified locally unless the artifact is part of the PR or an official release. Release notes follow the pure-English rules under [Releases](#releases), and docs follow [docs/documentation_standard.md](docs/documentation_standard.md).

### Cross-platform contracts and tests

Platform differences are implementation details of a shared functional module, never part of its caller contract or business tests.

- **One module contract.** Shared functions, types, stable error codes, CLI behavior, and HTTP schemas are the same on every supported OS. Do not make callers or shared tests read `runtime.GOOS`, `platform.system()`, `os.name`, or `sys.platform`. Unsupported capabilities use the same call shape and return a stable fail-closed/unsupported result.
- **Adapters own OS mechanics.** Path layout and separators, `.exe` suffixes, file permissions, signals/process/job control, service/elevation, package provisioning, and GPU/ABI probes belong behind platform adapters (build-tagged files or narrow capability interfaces). Thin host-default entry points/constructors may read the host OS to select an adapter or construct explicit platform facts/capabilities; core policy and caller-visible logic receive explicit facts or injected capabilities. Do not leak host-specific values or error wording into core policy.
- **Write tests as callers.** Business/feature/contract tests are identical code and assertions on Linux and Windows. Do not create `*_windows_test.go`/`*_linux_test.go` copies, platform-only fixtures, or profile exclusions for business rules or feature flows. Inject explicit platform facts or fake adapters so both Windows and Linux cases can run on any host; if a business expectation changes by OS, fix the abstraction rather than branching in the test.
- **Only thin real-OS adapter tests are platform-specific.** A build-tagged integration test is allowed only to prove a real syscall/facility works (for example Job Objects, WSL, systemd, POSIX signals, ELF/NVML probes). It uses the same adapter contract expectations as the shared suite, does not contain business policy, and never replaces shared contract coverage. Keep these tests narrow and clearly separated.
- **Profiles follow the contract.** Paired Linux/Windows profile variants use the same Go package entry (`./...` by default), the same shared Python tests, and the same tags where the test is portable. Platform variants may differ only in required environment capabilities, real adapter steps, and declared GPU/installer steps. Do not add a host-OS package/test allowlist for a shared module.
- **No new platform exceptions.** Host-OS checks in shared tests, duplicate platform business tests, POSIX assumptions in shared `live` tests, and platform-only profile exclusions are defects. Shared modules use one contract with explicit facts/fakes; only thin genuine real-OS adapter integration tests may remain tagged. A new exception requires an architecture-boundary decision, not a local test conditional.

Reviewers should reject a PR that makes a business test OS-aware, changes assertions by host OS, adds a platform-only package/test allowlist for a shared module, or calls a platform API directly from shared policy code. See [architecture.md](docs/architecture.md#cross-platform-module-boundary-required-reading), [testing_standard.md](docs/testing_standard.md#platform-independent-contract-tests), and [development_verification_standard.md](docs/development_verification_standard.md#platform-neutral-functional-contracts).

### Shared code (CLI + flashserver)

Any behavior needed by both `go/internal/cli` and `go/internal/server` **must be implemented once in a shared package** and called from both. Do not copy a helper, orchestration sequence, path derivation, or state predicate into a frontend "for now".

| Shared concern | Canonical implementation |
|---|---|
| Pull / runtime+venv preparation / weights / readiness | `host.Pull`, `host.EnsureRuntime`, `host.EnsureRuntimeForRun`, `host.ResolveWeights`, `host.ModelReady` |
| Cache discovery, keys, sizes, cleanup | `host.*` |
| Serve log name / tail / readiness (flashserver-only) | `modelrun.LogName`, `modelrun.TailLines`, `modelrun.WaitHealthy` |
| App manifest / installed list / install / setup / state (flashserver-only) | `apps.Service` (`Manifest`, `Installed`, `Install`, `Setup`, `Status`, `Uninstall`), `apps.Registry` |
| Model-id view / cached refs / alias routing (flashserver-only) | `modelview.ListModels`, `modelview.ModelRefs`, `modelview.PreferredModelRef`, `modelview.PublicModelID` |
| Manifest/env/variant/entry resolution | `manifest.*`, `host.ApplyEnv` |
| GPU probes (single authoritative interface; internal static cache only) | `gpu.Monitor`, `gpu.ProbeHost`, `preflight.DetectGPU` (adapter only) |
| System requirements | `host.EnsureSystemRequirements` |

Before adding code, search for an existing shared function; if the behavior is missing, add it to the shared package first. `go test ./internal/architecture/...` fails on the mechanical re-introductions (direct `nvidia-smi`/`amd-smi`/`rocm-smi`/`rocminfo`, log-name `NewReplacer`, `filepath.Walk*`, `.flashcli_download.incomplete`). Full rules: [docs/architecture.md → Shared host and service modules](docs/architecture.md#shared-host-and-service-modules-cli--flashserver).

App management is part of this contract:

- App management is a **flashserver/desktop** surface: there is no CLI `app` command. `flashserver`'s `/api/v1/apps*` handlers are thin adapters over `apps.Service`: manifest fetch/validation, installed-list state, install, prepare, setup, status, and uninstall all call the shared methods. Do not fetch/parse manifests or read the registry for a decision in `go/internal/server`.
- `host.Pull` is the only model preparation and readiness pipeline. It enforces `host.ModelReady` (bundle + weights visible in the same cache view as `/api/v1/models`). App install/preload must call pull and must not add a second readiness check or skip it because app state says "prepared".
- A crash is a normal failure mode: `host.Pull` must repair an invalid `.flashcli_bundle.json` / `.runtime.json` and a corrupt uv wheel cache must recover automatically (uv `--no-cache` retry). Marker writes are atomic.
- The desktop is a pure HTTP client. flashserver is authoritative for apps, models, installs, and jobs; the desktop may keep them in memory for display but must not persist or re-derive them. It keeps only client-side connection/UI preferences (`settings.json`, `api-url.txt`, `distro.txt`), never an app/model/install/job database.

**External model identity is one rule:**

- Every flashserver public request field, response field, app manifest entry, app configuration value, job target, scheduler row, and log selector uses the FlashHub **model id** (`namespace/model[:version]`). Never add a `ref`/`refs` request field or a `requested_model` response field for model identity.
- A resolved **bundle ref** is an internal cache/routing key. It is rejected by `/v1` and by management model operations. The model-list payloads (`GET /api/v1/models` and the `/api/v1/ws` `models` snapshot) are the only API exception: they expose it as the display-only `bundle_ref` field. Do not accept it as input or expose it in any other API or response header. The CLI is bundle-ref based: `run`/`serve`/`pull`/`bundle sync`/`bundle clean` take bundle refs or local paths, `models list`/`models show` display only `bundle_ref`, and the CLI neither resolves model ids nor exposes an app command.
- The local cache identity is `(model_name, model_version, device_tag)`: `/api/v1/models` returns one normalized `namespace/model:version` row per identity, versionless means latest, and one identity has one active ref. `repo`/`X-Flashcli-Repo` is an optional resolution hint for an explicit advanced operation, never part of the identity or a parallel cache key; normal desktop preload/resync must not send it. Preload is local-first; clean with a version removes that version, clean without a version removes every cached version; resync may replace the ref for the same identity.
- Add or change a flow only with an HTTP-level test that drives it through flashserver (see [docs/testing_standard.md → flashserver API flows](docs/testing_standard.md#flashserver-api-flows)); a shared-function unit test alone is not acceptance.

**Not shared (keep it in the frontend):** HTTP/auth/jobs/websocket, CLI flags/prompts/output formatting, Manager slot/VRAM/owner admission vs. the CLI's single-process launch, daemon restore scheduling/telemetry, desktop UI, and any other frontend-specific orchestration. The test is simple: if both sides must make the *same decision about the same on-disk state or model readiness*, share it; if it is UX, scheduling policy, or presentation, do not force it into a shared package. Adapters (Launcher/Stopper/Log hooks) may differ.

## Adding a new bundle / bundle ref

1. Copy structure from `bundles/pi05_libero/`, `bundles/groot_n16/`, `bundles/groot_n17/`, or `bundles/higgs_audio/`.
2. Add a v4 `flashcli-bundle.json` (`format_version: 4`, **protocol_version 1**) with `defaults` + `environments`, entry modules, `release-matrix.env`, `_bundle_build.sh`.
3. Declare bundle CLI flags in manifest **`run_options`** / **`serve_options`**. Entry modules import protocol/helpers from **`flashcli_bundle`** (installed via git `flashcli-bundle` subdirectory or `pip install -e ./flashcli-bundle`), not from the full `flashcli` CLI package.
4. Follow [docs/bundle_publish_standard.md](docs/bundle_publish_standard.md) (manifest / entry spec).
5. Build on **Linux + NVIDIA GPU** (see release checklist below).
6. `flashcli bundle validate bundles/<name>`
7. Smoke-test `flashcli run <ref> --help`, `flashcli run` / `flashcli serve` as applicable.
8. Upload to [FlashHub](https://flashhub.top); document the ref (e.g. `flashcli-bundle/my_model:1.0.0`).
9. Update bundle README / BUILD (and README supported-examples table if applicable).

## Release bundle checklist (maintainers)

**Full steps:** [docs/bundle_builder_guide.md](docs/bundle_builder_guide.md) (English, complete) · [docs/bundle_builder_guide.zh-CN.md](docs/bundle_builder_guide.zh-CN.md) (中文) · matrix reference [docs/runtime_matrix.md](docs/runtime_matrix.md).

After uploading `dist/` to FlashHub:

- [ ] `bash scripts/release_bundle.sh --bundle <name> --clean` → upload `dist/` to FlashHub
- [ ] `flashcli bundle validate bundles/<name>` and smoke `run` / `serve` on target GPU
- [ ] Document the v4 ref string in README / BUILD

Matrix constraints: v4 bundles declare supported environments in `flashcli-bundle.json`; see the bundle BUILD docs and runtime_matrix reference.

## Documentation

Docs are part of the product and this is a **public repository** — treat them as code. Every doc must be **clear, concise, accurate, and complete**: no verbosity, no redundancy, no stale content.

- **Audience first.** User-facing docs live in root `README` / `bundles/<name>/README.md`; contracts/specs in `docs/`; delivery plans in `docs/plans/`; maintainer workflows in `docs/bundle_builder_guide.md`. Keep `docs/README.md` as the index. Follow [docs/documentation_standard.md](docs/documentation_standard.md) for directories and naming (`*_spec.md`, `plans/*_plan.md`, `*_standard.md`, `*_guide.md`).
- **Process docs have one home.** Development verification is [docs/development_verification_standard.md](docs/development_verification_standard.md); test authoring is [docs/testing_standard.md](docs/testing_standard.md); log levels/events/correlation are [docs/logging_standard.md](docs/logging_standard.md); release verification is [docs/release_verification_standard.md](docs/release_verification_standard.md). Link to them instead of copying their tables into CONTRIBUTING or other docs.
- **English is authoritative; keep the `*.zh-CN.md` mirror in sync** in the same change (same directory). Missing/outdated zh mirrors are a bug.
- **Delete or fix outdated content** instead of appending. Prefer editing the authoritative doc over creating a new one; avoid doc proliferation.
- **One concept, one home.** Do not duplicate a spec across docs — link to the authoritative one. A plan must not redefine behavior; the spec wins.
- **Prefer tables and small diagrams** over prose when clearer.
- **Encoding and clarity** — Write UTF-8 Markdown with no mojibake, C0 control characters (other than newline/tab), or `U+FFFD` replacement characters; author through a UTF-8 file plus JSON serialization rather than a PowerShell here-string with backticks. Every sentence must be relevant and intelligible: no unrelated trivia, unexplained internal shorthand, or untracked local artifact paths/hashes. See [docs/documentation_standard.md §6](docs/documentation_standard.md#6-content-rules).
- **Verify relative links** after moving/renaming files (plans refer to root specs as `../<spec>.md`).
- **When behavior changes**, update the authoritative doc and its `.zh-CN.md` mirror in the same change, using the mapping in [docs/documentation_standard.md §7](docs/documentation_standard.md#7-behavior-and-contract-documentation-sync); also update the affected bundle `README`/`BUILD` and `docs/environment.md` when env vars changed. Code and tests alone are an incomplete change.

### Architecture and flow diagrams

`docs/images/` is the only home for diagrams. A stale or inconsistent diagram is a documentation bug, not decoration.

- **Pairing and naming.** Every diagram ships as `<name>.en.svg` + `<name>.en.png` and `<name>.zh-CN.svg` + `<name>.zh-CN.png`. Flow diagrams also ship their Graphviz source `<name>.<lang>.dot`. Both languages must show the same nodes, arrows, and labels; only the text changes. Update [docs/architecture.md](docs/architecture.md) and its zh-CN mirror in the same change.
- **Two layouts.** Only the system overview uses the card layout: 1600×900, white group cards (16 px radius, soft shadow, `#E2E8F0` border), `#F8FAFC` item cards, and a 4 px accent dot. Every flow/detail diagram is a **Graphviz flowchart**: clusters by phase or role, process boxes, decision diamonds, store cylinders, notes, and directed edges. Do not wrap a detailed flow in one large card or nest cards inside cards.
- **Flow content.** Keep five diagrams only: the system overview, flashcli model inference, application install/setup, flashserver gateway + model scheduling, and FlashHub bundle/weights fetch + cache. Match the implementation and the authoritative spec; do not invent routes, states, or ordering.
- **Overview vs detail.** The overview is the only coarse view. The four flows are **step-level**: show the main path, the key decisions, and the component each step touches. Put secondary entry points, failure codes, and offline rules in a side note instead of adding more full-width lanes. If a flow grows past roughly 18 nodes, summarize a group in one node rather than shrinking the text.
- **Graphviz layout.** Use a `rankdir=TB` main path: one vertical chain from input to result. Put side branches and notes beside the chain, not below a distant error catalog. Do not draw every failure to one shared box; keep the failure code on the branch or in a note. Label branches (`yes`/`no`, `ready`/`failed`) and use dashed edges only for retry or optional paths. One edge direction per phase.
- **Palette and shapes.** Background `#F7F9FC`; process fill/border blue `#DBEAFE`/`#3B82F6`, green `#DCFCE7`/`#22C55E`, amber `#FEF3C7`/`#F59E0B`, violet `#EDE9FE`/`#8B5CF6`, cyan `#E0F2FE`/`#38BDF8`, red failure `#FEE2E2`/`#EF4444`. Use diamonds only for short yes/no questions; put multi-line detail in a process box. Stores are cylinders, external/legacy notes are notes. No gradients.
- **Source and rendering.** Flow `.dot` files are authoritative; never hand-edit a generated SVG or PNG. The overview remains a hand-laid SVG. Regenerate flows with `python scripts/gen_architecture_diagrams.py`, then `dot -Tsvg <name>.<lang>.dot -o <name>.<lang>.svg` and `dot -Tpng -Gdpi=110 <name>.<lang>.dot -o <name>.<lang>.png`. Check both languages for clipped CJK text, unreadable nodes at fit-to-width, and arrow labels before committing.
- **No second source of truth.** Keep exactly one source per diagram: hand-laid SVG for the overview, `.dot` for every flow. Delete stale `.dot`/`.svg` variants instead of keeping both layouts.

## Reporting issues

Include:

- `flashcli doctor` output
- `flashcli models show <preset>` when native selection fails
- GPU model, driver / CUDA userland, Python version
- For bundle build failures: relevant log excerpt from `scripts/run_bg.sh` or Docker matrix build

## License

Contributions are accepted under the project license (Apache-2.0, see `pyproject.toml`).
