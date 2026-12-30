# Documentation standard

**English** · [简体中文](documentation_standard.zh-CN.md)

Authoritative rules for where documentation lives, how it is named, and how it is kept in sync. Follow this standard for every new or moved document.

## 1. Directory layout

| Location | Contents |
|---|---|
| `docs/` | Authoritative specifications, standards, user guides, and architecture. One concept per file. |
| `docs/plans/` | Delivery plans and milestone checklists. Plans are **not** behavior contracts. |
| `docs/archive/` | Superseded contracts kept for history; not current behavior. |
| `docs/README.md` / `docs/README.zh-CN.md` | Documentation index; every document must be listed. |
| `docs/images/` | Architecture/flow diagrams: hand-laid overview SVG, authoritative Graphviz `.dot` flow sources, and rendered `.svg`/`.png` files. Requirements: [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams). |
| Root `README.md`, `AGENTS.md`, `CONTRIBUTING.md` | Project overview and contributor rules (not feature specs). |

Do not create new subdirectories under `docs/` without updating this standard and the index.

## 2. Naming

| Kind | Pattern | Example |
|---|---|---|
| Authoritative contract | `<area>_<topic>_spec.md` | `flashserver_gateway_scheduler_spec.md` |
| Delivery plan | `plans/<area>_<topic>_plan.md` | `plans/flashserver_gateway_scheduler_plan.md` |
| Standard / format | `<topic>_standard.md` | `bundle_publish_standard.md` |
| Guide / tutorial | `<topic>_guide.md` | `bundle_builder_guide.md` |
| API reference | `<area>_api.md` | `flashserver_api.md` |
| Architecture / module map | `architecture.md`, `module_layers.md` | — |

Rules:

- For files under `docs/` (including `docs/images/` stems), use lowercase `snake_case` with underscores (`_`); no hyphens, spaces, dates, versions, or author names. The fixed `.zh-CN` locale suffix keeps its hyphen.
- This rule applies to documentation file names only. Command, script, package, and binary identifiers keep their existing names.
- The `flashserver` area prefix is required for flashserver contracts, plans, and API docs (`flashserver_*`).
- A plan and its contract share the same `<area>_<topic>` stem.
- English is the base name; the Chinese mirror appends `.zh-CN.md` **in the same directory** (for example `plans/foo_plan.zh-CN.md`).

## 3. Authority

- **Specs** in `docs/` describe required behavior. Code, tests, and plans must not contradict them. A behavior change requires the authoritative spec update in the same change (§7).
- **Plans** in `docs/plans/` describe delivery order, milestones, tests, and exit criteria. They may be adjusted without changing the contract; when a plan and a spec disagree, the spec wins.
- **Standards** (`*_standard.md`) define formats (manifest, app, execution ABI) and contributor process (development verification, test authoring, release).
- **Guides** explain how to use a stable contract; they must not invent rules.

## 4. Language mirrors

- Every English document under `docs/` and the bundle docs (`README.md` / `BUILD.md`) has a `.zh-CN.md` mirror in the same directory unless it is generated or a third-party file. Root `README.md` has `README.zh-CN.md`.
- Root `CONTRIBUTING.md`, `AGENTS.md`, and `THIRD_PARTY_NOTICES.md` are English-only and do not need a `.zh-CN.md` mirror.
- Update both versions in the same change. Keep headings, tables, and code blocks structurally aligned; translate prose, not identifiers, paths, or command output.
- The top of each mirrored file links to its mirror.

## 5. Index and links

- Add every document to `docs/README.md` and `docs/README.zh-CN.md` with a one-line purpose and audience.
- Use relative Markdown links. From `docs/plans/`, refer to a root spec as `../<spec>.md`; link the zh mirror explicitly.
- Do not link to generated files, `dist/`, build output, or external clones.
- Run the documentation link check (or an equivalent) before committing.

## 6. Content rules

- One concept per document; delete or fix outdated content instead of layering caveats.
- Lead with the contract, then details, then examples.
- Keep model-specific behavior in bundle docs, not host docs.
- Plans include: goal, workstreams/milestones, deliverables, tests, exit criteria, and compliance rules.
- Do not duplicate a spec inside a plan; link to it.
- Delete a plan from `docs/plans/` once every item is implemented and its behavior is covered by the authoritative spec or standard. Keep plans with open work, proposals, or ongoing compliance rules.
- Write UTF-8 Markdown with no mojibake, no C0 control characters other than newline/tab, and no `U+FFFD` replacement characters. When authoring through a shell or API, write a UTF-8 file and serialize it (for example as JSON); never interpolate Markdown through a double-quoted PowerShell here-string, where backtick escapes drop characters and inject control characters.
- Do not hard-wrap prose or list items at a fixed column width. Keep each paragraph or list item on one source line so renderers cannot turn a visual wrap into a broken sentence; preserve code blocks, tables, HTML, and nested list markers. Run `python scripts/test_markdown_layout.py` after editing Markdown; the unit suite enforces the same rule repository-wide.
- Keep every statement relevant and intelligible: explain behavior, contracts, and decisions in plain language with enough context. Do not include unrelated trivia, unexplained internal shorthand, opaque filler, or untracked local artifact paths/hashes; state that something was built or tested locally unless the artifact is committed or published.

## 7. Behavior and contract documentation sync

An observable behavior change is not complete until its authoritative documentation is updated in the same PR. This applies to code, scripts, manifests, installers, and desktop behavior, not only HTTP.

| Change | Authoritative docs to update (with `.zh-CN.md` mirrors) |
|---|---|
| HTTP gateway/management endpoint, schema, status code, header, or limit | `go/internal/server/openapi.yaml` (single source), `docs/flashserver_api.md`, and the owning spec (for example `docs/flashserver_gateway_scheduler_spec.md`) |
| CLI command, flag, output, exit code, or cache semantics | `docs/cli_guide.md`, plus `README.md` when user-facing |
| Scheduler, placement, lifecycle, or admission | `docs/flashserver_gateway_scheduler_spec.md`; update the plan only when delivery order changes |
| Log event, level, correlation id, or field schema | `docs/logging_standard.md` (plus the owning spec's observability section) |
| Desktop behavior, preferences, or startup parameters | `docs/flashserver_desktop.md`, `desktop/README.md` |
| Bundle protocol, serve ABI, manifest, or category behavior | `docs/bundle_serve_protocols.md`, `docs/bundle_publish_standard.md`, the category standard, and bundle `README`/`BUILD` |
| Accelerator/runtime tokens, GPU snapshot/memory semantics, manifest compatibility matching, or device visibility | `docs/accelerator_runtime_standard.md`; update `bundle_publish_standard.md`/scheduler spec when their contracts reference it |
| Device identity, telemetry, or outbound reports | `docs/device_identity_spec.md` |
| Install/upgrade, port, env var, package, or release asset | `docs/installer_usage.md`, `docs/environment.md`, `docs/release_assets.md` |
| Architecture, shared modules, or ownership boundary | `docs/architecture.md`, `docs/module_layers.md` |
| Any other behavior | Its authoritative spec/standard; if none exists, add or extend one |

Rules:

- A behavior change with no authoritative doc update is an incomplete change; do not merge it with only code and tests.
- Update the English document and its `.zh-CN.md` mirror in the same change; keep headings, tables, and code blocks aligned.
- Remove or rewrite outdated text instead of layering a contradiction.
- Do not duplicate a spec in an API reference or guide; link to the owner.
- When a new public surface is added, add it to this table (or the owning standard) so the next change has an obvious target.
- Reviewers must check the mapping against the diff; a doc claim that contradicts code is a defect even if the doc was not touched.

### 7.1 HTTP contract

- `go/internal/server/openapi.yaml` is the **single** source of truth for the HTTP contract. It is embedded in the daemon and served at `/openapi.yaml`. Do not keep a second copy under `docs/`.
- An endpoint or schema change also updates `docs/flashserver_api.md` + `.zh-CN.md`. `/docs` serves the embedded Swagger UI (`go/internal/server/web/swagger/`), which renders `/openapi.yaml` directly; there is no second route list or schema copy to maintain.
- When removing or renaming an endpoint, search the repository for the old path, add an acceptance check that it is gone, and confirm it returns 404.
- Mention the user-visible change in the authoritative spec, not only in the API reference.

## 8. Checklist for a documentation change

- [ ] Correct directory and file name per §1–§2 (underscore stems; only the `.zh-CN` suffix keeps its hyphen).
- [ ] English + zh-CN mirror updated together.
- [ ] `docs/README.md` and `docs/README.zh-CN.md` updated.
- [ ] Relative links resolve from the file's directory.
- [ ] Spec/plan authority is clear (§3).
- [ ] Behavior/contract docs synced per §7 (authoritative doc, OpenAPI source, API reference, and zh-CN mirror).
- [ ] Outdated content removed or corrected.
- [ ] UTF-8 clean: no mojibake, control, or replacement characters; content is relevant and intelligible (§6).
- [ ] Links checked; no broken paths.
