# Device identity and model mapping

**English** · [简体中文](device_identity_spec.zh-CN.md)

This document defines the internal FlashHub device identity and the public model id mapping used by flashserver. Device identity is never sent to FlashHub clients; the local desktop may read it from the loopback-only `GET /api/v1/device-info` diagnostics endpoint.

## 1. Identifiers

| Name | Visibility | Purpose |
|---|---|---|
| `device_id` | internal; local desktop only | opaque, persistent `flc_...` installation identity sent to `/devices/{id}` and the model-catalog `device_id` query; returned only by the loopback-only `GET /api/v1/device-info` |
| `device_uuid` | internal only | stable host identity material used only by first-time legacy v1 derivation and host facts; never sent to FlashHub |
| `gpu_uuid` | internal only | physical GPU UUID set used only by first-time legacy v1 derivation; never sent to FlashHub |
| `gpu_model` | reported | current normalized host GPU/runtime key, e.g. `sm89-cu130-linux-x86_64` (NVIDIA), `gfx1151-rocm102-linux-x86_64` (AMD), `xelp-ze-windows-x86_64` (native Windows Intel), or `xelp-ze-linux-x86_64` (Windows+WSL Intel) |
| `hardware` | reported; local desktop only | raw DMI vendor/model/serial sent to FlashHub; returned only by the loopback-only `GET /api/v1/device-info` diagnostics endpoint (normalized server-side, never sent in inference requests) |
| `license_code` | reported; local desktop only | optional FlashHub License code configured on this host; returned only by the loopback-only diagnostics endpoint and never sent in inference requests |

External clients never send `device_id`. The local desktop may read it from the loopback-only `GET /api/v1/device-info` diagnostics endpoint; OpenAI clients and other remote callers never receive it. Only flashserver talks to FlashHub.

## 2. Persistent identity store

`device_id` is persistent installation state, not a live hash of the current environment. It is `flc_` plus 32 hex characters and satisfies FlashHub's `^[A-Za-z0-9_-]{8,64}$`.

The store is a small JSON file with its own schema version (not the application version):

```json
{
  "version": 1,
  "device_id": "flc_...",
  "source": "legacy-v1 | random-fallback | migrated-old-daemon | migrated-unit-env | manual-refresh"
}
```

Older builds wrote `manual-reset` for the same explicit-refresh origin; it is read as a stored source like any other. The file is private (`0600`), written atomically with temporary file + fsync + rename, and initialized at most once per path via an in-process mutex plus cross-process lock. A concurrent initializer re-reads the winner's record instead of generating a second id.

Paths (one identity per host installation context):

| Context | Store path |
|---|---|
| Native Windows | `%LOCALAPPDATA%\flashcli-desktop\device-id` |
| Windows + WSL | the same Windows-side file; Windows setup/Agent injects its value into the WSL service unit |
| Native Linux systemd | `$FLASHCLI_HOME/flashserver/device-id` (default `/var/lib/flashserver/.flashcli/flashserver/device-id`) |
| Native Linux manual | `~/.flashcli/flashserver/device-id` or `$FLASHCLI_HOME/flashserver/device-id` |
| Direct WSL (no Windows injection) | `$FLASHCLI_HOME/flashserver/device-id` inside WSL |

- Normal upgrade, repair, restart, and non-purge uninstall preserve the store.
- Explicit model/data purge removes it; a later install re-initializes it (environment unchanged produces the same legacy-derived value; a changed environment may produce a new value once and then keeps it).
- A corrupt, unsupported, or unreadable existing store fails closed with a diagnostic. It is never silently regenerated.

## 3. Resolution and first-time initialization

```text
0. FLASHCLI_DEVICE_ID (explicit final override, validated, never persisted)
1. existing valid persistent store (never recomputed)
2. one-time initialization when the store is missing:
   a. exact previously used id captured during upgrade, else
   b. legacy v1 derivation from current facts, else
   c. cryptographically random flc_... fallback
```

`FLASHCLI_DEVICE_ID` overrides only the final id; it does not create or rewrite the store. Manual refresh is refused while this override is set.

First-time initialization captures the exact old id when available so an upgrade does not rotate identity:

- Native Windows/Linux setup queries the running old daemon's loopback `GET /api/v1/device-info` before stopping it when an existing config is present. The old process held its resolved id in memory even if the environment changed after it started. A fresh install (missing config) never queries an unrelated loopback service.
- Windows-managed WSL setup reads the existing unit's `Environment=FLASHCLI_DEVICE_ID=...` value and persists it to the Windows-side store before replacing the unit.
- If no old id can be recovered (for example the old daemon never ran or was already stopped, and there is no unit injection), the frozen legacy v1 algorithm is evaluated once on current facts; on failure a random id is generated. Fresh installs use the same fallback order after step (a).
- Once the store exists, GPU/driver/runtime/CPU/OS changes, restarts, upgrades, and WSL re-creation never recompute or replace `device_id`. Only the reported facts continue to follow the current environment. An explicit manual refresh (§7) re-evaluates the same frozen algorithm to preview a candidate and replaces the store only when that candidate differs.

## 4. Legacy v1 derivation (initialization and explicit refresh)

The legacy v1 material is frozen for migration/first-install compatibility; it is never evaluated automatically against an existing store. Explicit refresh computes this same derivation for the current environment without persisting it until a changed result is applied.

GPU host:

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=gpu\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "gpu_model=" + normalized_gpu_model + "\n" +
  "gpu_uuids=" + sorted(physical_gpu_uuids).join(",")
)[:16])
```

Integrated/unified-memory GPU without a stable per-GPU UUID:

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=gpu-integrated\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "gpu_model=" + normalized_gpu_model + "\n" +
  "cpu_model=" + normalized_cpu_model
)[:16])
```

CPU-only:

```text
device_id = "flc_" + hex(SHA-256(
  "flashcli-device-v1\n" +
  "kind=cpu\n" +
  "device_uuid_source=" + source + "\n" +
  "device_uuid=" + normalized(device_uuid) + "\n" +
  "cpu_model=" + normalized_cpu_model
)[:16])
```

Normalization: `device_uuid` is trimmed, stripped of surrounding braces and CR/LF, and lowercased; `device_uuid_source` is trimmed and lowercased; `gpu_model` is trimmed, lowercased, and has a trailing `-pyNNN` removed; `cpu_model` is trimmed, lowercased, and whitespace-collapsed; GPU UUIDs are trimmed, stripped of braces/CR/LF, lowercased, deduplicated, and sorted. Intel integrated GPUs use the `gpu-integrated` path with `gpu_model` set to the hardware/runtime key from [accelerator_runtime_standard.md](accelerator_runtime_standard.md).

Derivation can fail (for example a GPU without a UUID that is not marked integrated, a GPU UUID set without a model, or a CPU-only host without a host UUID or CPU model). On first-time initialization that failure falls back to a random `flc_...` id; stored identities remain usable even when current facts can no longer derive.

## 5. Hardware and runtime facts

Facts are still collected from the shared adapters for every device report and diagnostics response, but they no longer rotate `device_id`:

- Host UUID sources, when used by legacy v1 derivation: SMBIOS system UUID, then Windows MachineGuid / Linux machine-id / macOS IOPlatformUUID.
- CPU model comes from shared `cpustat` (Linux `/proc/cpuinfo`; Windows `PROCESSOR_IDENTIFIER` with `Win32_Processor.Name` fallback).
- GPU inventory, runtime capabilities, and `gpu_model` follow the unified GPU snapshot (NVIDIA/AMD/Intel/CPU). Adding, removing, or replacing a GPU changes the reported facts, not the stored id.
- `gpu_model` reported to FlashHub is the current runtime key; a CPU-only host reports `cpu-<os>-<arch>`. DMI `hardware` and `license_code` are reported independently.

FlashHub can detect hardware changes server-side under the same `device_id`; local identity and model-cache scope remain stable.

## 6. Windows-managed WSL

Windows owns the single identity for a Windows host:

```text
Windows installer/Agent
  -> read/create %LOCALAPPDATA%\flashcli-desktop\device-id
  -> inject Environment=FLASHCLI_DEVICE_ID=<id> and
     FLASHCLI_HARDWARE_{VENDOR,MODEL,SERIAL} into the WSL service unit
```

- WSL service uses the injected id without creating a second identity; it is the only identity source for Windows+WSL.
- Deleting/reinstalling the WSL distribution, re-running setup, or switching between native Windows and WSL while keeping Windows state reuses the same id.
- On upgrade from an older WSL install, the existing unit value is migrated into the Windows store first; a store that already exists wins and is injected into the rewritten unit.
- The injected `FLASHCLI_HARDWARE_*` values take precedence over WSL's virtual-machine `/sys/class/dmi/id/*`.
- Direct WSL without Windows setup has no injection and uses its local Linux store.

## 7. Manual refresh

Only an explicit refresh can change `device_id`, and it changes only when the identity derived from the current environment differs from the stored identity:

```text
flashserver-setup refresh-device-id --preview
flashserver-setup refresh-device-id --yes
# also accepted: flashserver-setup --refresh-device-id --yes
```

- Refresh evaluates the frozen legacy v1 derivation (§4) for the current environment using the same facts as first-time initialization: native Linux and native Windows use the local host facts; Windows-managed WSL uses the Linux target facts (`gpu_model` for `linux-<arch>` plus the Windows host facts). It never generates a random replacement id.
- Preview computes the candidate without writing the store, the WSL unit, the alias cache, or restarting anything. Apply compares the derived id with the stored id: when they match it skips everything (no store/unit write, no alias-cache removal, no restart) and reports unchanged. When they differ it requires explicit confirmation (`--yes`), atomically replaces the store with the derived id and `source: "manual-refresh"`, removes the alias cache, and triggers a new device report after restart. Derivation or store errors change nothing.
- Refused while `FLASHCLI_DEVICE_ID` is set.
- Native Windows: replaces the Windows store and restarts only `flashserver.exe` through the Agent.
- Windows + WSL: replaces the Windows store, rewrites the WSL unit's `FLASHCLI_DEVICE_ID`, runs `systemctl daemon-reload`, and restarts only `flashserver.service` inside WSL. It does not restart or terminate the WSL distribution.
- Native Linux: replaces `$FLASHCLI_HOME/flashserver/device-id`, keeps service-user ownership, removes the alias cache, and restarts only `flashserver.service`; the unit is unchanged so no `daemon-reload` is needed.
- The local Agent exposes preview (`GET /v1/runtime/refresh-device-id` -> `{"changed":bool}`) and apply (`POST /v1/runtime/refresh-device-id`) through the same setup paths; apply skips the adapter restart when setup reports no change. The desktop device-info dialog's **刷新设备 ID** action previews first: unchanged completes directly with a note, while a changed id shows the confirmation notes and applies only after the user confirms. The Agent never restarts WSL for a refresh.
- A changed refresh creates a new FlashHub device identity; license/runtime-group binding may need to be reapplied. Existing model cache markers still carry the old `device_tag` and appear under `stale_models` until re-preloaded/resynced or cleaned.

## 8. Direct WSL

When no `FLASHCLI_DEVICE_ID` is injected, the Linux flashserver creates and reads its own persistent store inside WSL (`$FLASHCLI_HOME/flashserver/device-id`). It follows the same persistence and explicit-refresh rules as native Linux.

## 9. Outbound behavior

- Start: asynchronous `PUT /api/v1/devices/{device_id}` with the current runtime key (`gpu_model`: GPU cell key, or `cpu-<os>-<arch>` on CPU-only hosts), `device_name`, `cli_version`, the optional `license_code`, and the optional raw DMI `hardware: {vendor, model, serial}`. Vendor and model are sent together; serial is optional. FlashHub normalizes the DMI values and matches the device to a runtime group by valid `license_code`, then whole-machine model, then GPU tag; `serial` never participates in binding. A valid license binds the device to that runtime group ahead of the other matches. An invalid, voided, or other-device license returns HTTP 400 and is retried under the failure policy below.
- Every report that is skipped is logged with its reason (catalog not configured, or device identity store unreadable/unavailable); it is never dropped silently. A failed PUT is retried up to 3 times after the initial attempt (4 attempts total) with exponential backoff of 1s, 2s, and 4s; each attempt keeps `PutDevice`'s own 8s timeout. A pending retry is abandoned when the effective `license_code` changed (a newer setting already triggered its own report) or the context is canceled. The final failure is logged with the attempt count, and reporting never blocks the gateway or fails the settings PATCH.
- Effective `license_code` precedence: runtime settings override (`PATCH /api/v1/settings` with `flashhub.license_code`, also used by desktop Settings) > flashserver config `license_code` (set by `flashserver --license-code` or `flashserver-setup --license-code`) > `FLASHCLI_LICENSE_CODE`. The runtime override is persisted in `$FLASHCLI_HOME/flashserver/settings.json` (mode 0600) and triggers a new asynchronous device report; the PATCH returns before the upload finishes, so a failed upload is only visible in the flashserver log. An empty string explicitly clears/shadows the config and environment values. Only the `license_code` field name is sent (never legacy `license`); it is trimmed and omitted when empty. Repair or upgrade preserves an existing config value when no new code is supplied. `GET /api/v1/settings` returns only `flashhub.license_code_set` and `license_code_masked`; the full code remains in the loopback-only device-info payload.
- A GPU host whose probe has no real model does not send the internal `unknown` placeholder as `gpu_model`; it can still bind through `license_code` or `hardware`.
- Catalog: `GET /api/v1/models/{namespace}/{model}?device_id=<id>` (plus optional `version`/`repo`); without an id, omit the parameter. When FlashHub reports the device as unbound (`organization_id: 0`), the model list is empty; there is no public-catalog fallback.
- Reporting is asynchronous; successful, skipped, retried, abandoned, and finally failed reports are all logged, and a report failure never blocks the gateway or prevents locally cached models from resolving and serving.
- FlashHub URLs embedded in errors/logs redact the internal `device_id` (`device_id=redacted`, `/devices/redacted`). It is never returned by inference responses; only the loopback-only `GET /api/v1/device-info` returns `device_id` and the exact device-report payload. Diagnostics also expose `device_id_source` (`configured | env | persisted`) and `device_id_origin` (the stored source, `configured`, or `env`).
- Only an explicit refresh whose derived id differs changes `device_id`; an environment change alone does not invalidate the alias cache or hide model caches.

## 10. Model mapping

Requests use a FlashHub model id:

| Request `model` | Behavior |
|---|---|
| `namespace/model[:version]` | resolve local-first from the device-scoped alias cache or cached marker (versioned exact, versionless latest cached version), otherwise via the FlashHub catalog (`GET /api/v1/catalog/{namespace}/{model}`) |
| upstream id with multiple publishes | the catalog picks the canonical publish; an explicit `repo` hint may select another publish for this resolution only. It is not part of the model identity or cache key |
| unknown | `404 model_not_found` |
| unresolved/non-bundle | `422 model_not_resolvable` |
| catalog unavailable | `503 catalog_unavailable` |
| full bundle ref | rejected; bundle refs are internal |

The response `model` echoes the requested model id. The resolved bundle ref is used for cache, scheduler, resident, lease, and preload; it is never accepted as input or returned in a response header. The model-list payloads (`GET /api/v1/models` and the `/api/v1/ws` `models` snapshot) expose it only as the display-only `bundle_ref` field.

The local mapping is `(model_name, model_version, device_tag) -> bundle_ref`. A versionless request resolves to the latest version; a versioned request is exact. `/api/v1/models` returns one normalized `namespace/model:version` row per identity. `repo`/`X-Flashcli-Repo` is an optional resolution hint for an explicit advanced operation; it never creates a second mapping for the same identity. Normal desktop preload/resync does not send it. Gateway and management resolution is local-first: the device-scoped alias cache is checked first, then the current device's cached bundle markers (versioned id exact, versionless id latest cached version), and only a real miss or explicit resync asks the FlashHub catalog. A failed device report, an unbound device, or a catalog outage never makes a locally cached model unavailable.

## 11. Caching

The gateway and app installs share one resolver and one alias cache under `$FLASHCLI_HOME/flashserver/model-aliases.json`. Only flashserver resolves model ids, so only the daemon resolves `device_id` from the persistent store (or `FLASHCLI_DEVICE_ID`) and scopes the cache; if identity is unavailable, caching and device-scoped marker resolution are disabled rather than reusing an unscoped entry, and resolution falls back to or reports the catalog error. The CLI is bundle-ref based, never resolves model ids, and neither reads nor writes this cache. The alias cache is not device identity state and can be deleted safely. It stores a non-reversible device tag, never the device id. The alias file is scoped by the device tag, and each entry preserves the requested form as its key (a versionless `namespace/model` resolution cursor or a pinned `namespace/model:version`) while its stored `model_name`, `version`, and bundle ref are always concrete and versioned; local bundle markers and preload entries are likewise versioned. A versionless alias is therefore a requested-form mapping to a concrete version, not an unversioned model cache. A repo hint is diagnostics only and never part of the key. A pre-device-tag alias file is accepted once and rewritten with the current tag; a different non-empty tag still invalidates it. Aliases persist across restarts; a `namespace/model` keeps resolving to its stored bundle ref until an explicit preload with `refresh=true` (the desktop resync option), a changed manual device-id refresh, deletion of the alias file, or unloading/cleaning the cached ref (both drop the aliases that point at the removed ref). A model version has exactly one active bundle ref. `GET /api/v1/models` returns one normalized row per `(model_name, version)`; clean with a version removes that version and clean without a version removes every cached version; resync may replace the ref for the same identity. The list is scoped to the current device tag; legacy markers without a tag are accepted as current, and another device's caches stay on disk until cleaned by model id.

## 12. Upgrade from a previous release

An upgrade of flashcli/flashserver does not re-download or expire the existing cache or rotate the device id. `bundles/`, `models/`, and `runtimes/` are kept in place and are normalized lazily:

- The first run without a persistent store initializes it from the exact old daemon/WSL-unit id when available, else from legacy v1 derivation, else from a random fallback (see §3). Normal upgrade, repair, and non-purge uninstall keep the store; explicit purge removes it.
- A marker written by the current release (`model_name`, `model_version`, `device_tag`) is used as-is, including offline.
- A legacy marker without those fields is normalized from its recorded `model_id`/`model_ids` or the alias cache, then listed and reused without a network pull. The next successful pull rewrites the marker.
- A legacy marker that cannot be identified is not shown as a model row. It is reported in the `stale_models` storage rollup and removed by `cache clean`/`stale_models`, `flashcli bundle clean --all`, or orphan cleanup.
- A cache from another device tag (for example after a changed manual device-id refresh) is hidden from the current device list, counted in `stale_models`, and removed by the same cache-clean targets. Assets still referenced by the current device are kept. Derived runtime caches (`models/derived/`) are not removed by shared cache clean; they are cleaned by model clean, targeted `bundle clean --runtime-cache` / API `parts: ["runtime_cache"]`, or `bundle clean --all`; `flashcli bundle clean --orphans` also removes them once their marker is gone.

Only an explicit preload/run miss or a resync (`refresh=true`) asks FlashHub for a new resolution. A complete cache that satisfies bundle readiness keeps working offline after the upgrade.
