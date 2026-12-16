# Device identity and model mapping

<p align="right"><strong>English</strong> · <a href="device_identity_spec.zh-CN.md">简体中文</a></p>

This document defines the internal FlashHub device identity and the public model
id mapping used by flashserver. Device identity is never sent to FlashHub
clients; the local desktop may read it from the loopback-only
`GET /api/v1/device-info` diagnostics endpoint.

## 1. Two different identifiers

| Name | Visibility | Purpose |
|---|---|---|
| `device_uuid` | internal only | stable host identity material; never sent to FlashHub |
| `device_id` | internal; local desktop only | opaque `flc_...` id sent to `/devices/{id}` and the model-catalog `device_id` query; returned only by the loopback-only `GET /api/v1/device-info` |
| `gpu_uuid` | internal only | physical GPU identity used by the device hash |
| `gpu_model` | reported | normalized host GPU model, e.g. `sm89-cu130-linux-x86_64` (NVIDIA) or `gfx1151-rocm102-linux-x86_64` (AMD) |
| `hardware` | reported; local desktop only | raw DMI vendor/model/serial sent to FlashHub; returned only by the loopback-only `GET /api/v1/device-info` diagnostics endpoint (normalized server-side, never sent in inference requests) |

External clients never send `device_id`. The local desktop may read it from the
loopback-only `GET /api/v1/device-info` diagnostics endpoint; OpenAI clients and
other remote callers never receive it. Only flashserver talks to FlashHub.

## 2. device_id derivation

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

Integrated/unified-memory GPU without a stable per-GPU UUID (for example an AMD APU or another unified-memory SoC):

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

`normalized_gpu_model` removes the trailing `-pyNNN` suffix. Changing only the
Python ABI therefore does not change the device id. CUDA/ROCm, platform,
architecture (SM or gfx), GPU UUID set, device UUID, or CPU model changes do
change it. An integrated GPU uses the host UUID, `gpu_model`, and CPU model
because the driver exposes no stable per-GPU UUID.

The id is 36 characters (`flc_` + 32 hex) and satisfies FlashHub's
`^[A-Za-z0-9_-]{8,64}$`.

## 3. Input priority

```text
0. FLASHCLI_DEVICE_ID (final override, validated, never persisted)
1. SMBIOS system UUID
2. Windows MachineGuid / Linux machine-id / macOS IOPlatformUUID
3. GPU UUID set (GPU hosts without a host UUID)
4. unavailable (device catalog without device_id)
```

`FLASHCLI_DEVICE_ID` overrides only the final id; it does not redefine
`device_uuid`.

## 4. Multi-GPU

Use every physical GPU UUID:

- normalize whitespace/case
- remove duplicates
- sort by UUID, never by index
- use parent GPU UUIDs, not MIG instance UUIDs

Adding, removing, or replacing a GPU changes `device_id`. This is intentional:
the identity is the GPU set of the host. For AMD, read `unique_id` from sysfs
(`/sys/class/drm/card*/device/unique_id`); placeholder values such as `0x0` and
`GPU-XX` (some drivers mask the id) are not stable UUIDs, so an APU without one
uses the `gpu-integrated` derivation above.

## 5. CPU-only

`gpu_model` and `gpu_uuids` are empty for derivation. The FlashHub report still
sends a `gpu_model` value: the host CPU runtime key `cpu-<os>-<arch>` (for
example `cpu-linux-x86_64`), not a CPU marketing name. `device_uuid` and
`cpu_model` are required for the hash; the reported key does not change the
derived id. If no stable device UUID is available, device identity is
unavailable; flashserver does not invent a random id or use hostname/MAC.

## 6. Windows-managed WSL

Windows owns the host facts and computes the final id:

```text
Windows installer/launcher
  -> read SMBIOS UUID + GPU facts (the linux runtime cell key + physical GPU UUIDs)
  -> derive device_id
  -> read Windows DMI vendor/model/serial
  -> write FLASHCLI_DEVICE_ID and FLASHCLI_HARDWARE_{VENDOR,MODEL,SERIAL}
     into the WSL service unit environment
```

The GPU component is the same normalized runtime cell key WSL reports
(`sm<cap>-cu<tag>-linux-<arch>`), so the hash inputs match the direct-WSL path
whenever both can read the same host UUID.

WSL's own `/sys/class/dmi/id/*` is virtual-machine data, not the Windows host.
The injected `FLASHCLI_HARDWARE_*` values take precedence in the Linux reader;
direct WSL and native Linux read their local DMI instead.

flashserver uses the injected id without recomputing. Deleting and reinstalling
the WSL distribution therefore keeps the same id. The id is a service environment
value, not a device-id file. Re-run setup after replacing a GPU or changing host
hardware so the injected id follows the new facts. When derivation is
unavailable, the unit omits the variable and WSL derives the id locally.

## 7. Direct WSL (no desktop)

When no `FLASHCLI_DEVICE_ID` is injected, flashserver uses WSL-local facts:
SMBIOS if available, otherwise `/etc/machine-id`, otherwise GPU UUIDs. Deleting
the WSL distribution may change the identity; this is an accepted limitation of
the direct-WSL path.

## 8. Outbound behavior

- Start: asynchronous `PUT /api/v1/devices/{device_id}` with the runtime key
  (`gpu_model`: GPU cell key, or `cpu-<os>-<arch>` on CPU-only hosts),
  `device_name`, `cli_version`, and the optional raw DMI
  `hardware: {vendor, model, serial}`. Vendor and model are sent together;
  serial is optional. FlashHub normalizes the values and uses the whole-machine
  model before the GPU tag for organization matching.
- Catalog: `GET /api/v1/models/{namespace}/{model}?device_id=<id>` (plus
  optional `version`/`repo`); without an id, omit the parameter. When FlashHub
  reports the device as unbound (`organization_id: 0`), the model list is
  empty; there is no public-catalog fallback.
- A report failure never blocks the gateway.
- FlashHub URLs embedded in errors/logs redact the internal `device_id`
  (`device_id=redacted`, `/devices/redacted`). It is never returned by inference
  responses; only the loopback-only `GET /api/v1/device-info` returns `device_id`
  and the exact device-report payload (including optional DMI hardware fields)
  for the local desktop's diagnostics dialog.
- A device id change invalidates the model alias cache.

## 9. Model mapping

Requests use a FlashHub model id:

| Request `model` | Behavior |
|---|---|
| `namespace/model[:version]` | resolve via the FlashHub catalog (`GET /api/v1/catalog/{namespace}/{model}`) |
| upstream id with multiple publishes | the catalog picks the canonical publish; an explicit `repo` hint may select another publish for this resolution only. It is not part of the model identity or cache key |
| unknown | `404 model_not_found` |
| unresolved/non-bundle | `422 model_not_resolvable` |
| catalog unavailable | `503 catalog_unavailable` |
| full bundle ref | rejected; bundle refs are internal |

The response `model` echoes the requested model id. The resolved bundle ref is
used for cache, scheduler, resident, lease, and preload; it is never accepted as
input or returned in a response header. The model-list payloads (`GET /api/v1/models`
and the `/api/v1/ws` `models` snapshot) expose it only as the display-only
`bundle_ref` field.

The local mapping is `(model_name, model_version, device_tag) -> bundle_ref`.
A versionless request resolves to the latest version; a versioned request is
exact. `/api/v1/models` returns one normalized `namespace/model:version` row per
identity. `repo`/`X-Flashcli-Repo` is an optional resolution hint for an explicit
advanced operation; it never creates a second mapping for the same identity.
Normal desktop preload/resync does not send it.

## 10. Caching

The gateway and app installs share one resolver and one alias cache under
`$FLASHCLI_HOME/flashserver/model-aliases.json`. Only flashserver resolves model
ids, so only the daemon derives `device_id` (or uses `FLASHCLI_DEVICE_ID`) and
scopes the cache; if no device id is available, caching is disabled rather than
reusing an unscoped entry. The CLI is bundle-ref based, never resolves model
ids, and neither reads nor writes this cache. The alias cache is not device
identity state and can be deleted safely. It stores a non-reversible device
tag, never the device id.
Cache entries are keyed by the normalized model name, version, and device tag.
A repo hint is diagnostics only and never part of the key. A pre-device-tag
alias file is accepted once and rewritten with the current tag; a different
non-empty tag still invalidates it. Aliases persist across restarts; a
`namespace/model` keeps resolving to its stored bundle ref until an explicit
preload with `refresh=true` (the desktop resync option), a device id change,
deletion of the alias file, or unloading/cleaning the cached ref (both drop the
aliases that point at the removed ref). A model version has exactly one active
bundle ref.
`GET /api/v1/models` returns one normalized row per `(model_name, version)`;
clean with a version removes that version and clean without a version removes
every cached version; resync may replace the ref for the same identity. The
list is scoped to the current device tag; legacy markers without a tag are
accepted as current, and another device's caches stay on disk until cleaned by
model id.

## 11. Upgrade from a previous release

An upgrade of flashcli/flashserver does not re-download or expire the existing
cache. `bundles/`, `models/`, and `runtimes/` are kept in place and are
normalized lazily:

- A marker written by the current release (`model_name`, `model_version`,
  `device_tag`) is used as-is, including offline.
- A legacy marker without those fields is normalized from its recorded
  `model_id`/`model_ids` or the alias cache, then listed and reused without a
  network pull. The next successful pull rewrites the marker.
- A legacy marker that cannot be identified is not shown as a model row. It is
  reported in the `stale_models` storage rollup and removed by
  `cache clean`/`stale_models`, `flashcli bundle clean --all`, or orphan cleanup.
- A cache from another device tag is hidden from the current device list, counted
  in `stale_models`, and removed by the same cache-clean targets. Assets still
  referenced by the current device are kept. Derived runtime caches
  (`models/derived/`) are not removed by shared cache clean; they are cleaned by
  model clean, targeted `bundle clean --runtime-cache` / API
  `parts: ["runtime_cache"]`, or `bundle clean --all`; `flashcli bundle clean
  --orphans` also removes them once their marker is gone.

Only an explicit preload/run miss or a resync (`refresh=true`) asks FlashHub for
a new resolution. A complete cache that satisfies bundle readiness keeps working
offline after the upgrade.
