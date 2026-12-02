# Device identity and model mapping

<p align="right"><strong>English</strong> · <a href="device_identity_spec.zh-CN.md">简体中文</a></p>

This document defines the internal FlashHub device identity and the public model
id mapping used by flashserver. Device identity is never exposed to clients.

## 1. Two different identifiers

| Name | Visibility | Purpose |
|---|---|---|
| `device_uuid` | internal only | stable host identity material; never sent to FlashHub |
| `device_id` | internal only | opaque `flc_...` id sent to `/devices/{id}` and `/models?device_id=` |
| `gpu_uuid` | internal only | physical GPU identity used by the device hash |
| `gpu_model` | reported | normalized host GPU model, e.g. `sm89-cu130-linux-x86_64` |

External clients never send or receive `device_id`. Desktop and OpenAI clients
call flashserver only; flashserver is the only FlashHub client.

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
Python ABI therefore does not change the device id. CUDA, platform, architecture,
compute capability, GPU UUID set, device UUID, or CPU model changes do change it.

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
the identity is the GPU set of the host.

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
  -> write FLASHCLI_DEVICE_ID into the WSL service unit environment
```

The GPU component is the same normalized runtime cell key WSL reports
(`sm<cap>-cu<tag>-linux-<arch>`), so the hash inputs match the direct-WSL path
whenever both can read the same host UUID.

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
  `device_name`, and `cli_version`.
- Catalog: `GET /api/v1/models?device_id=<id>`; without an id, call
  `GET /api/v1/models` without the parameter. When FlashHub reports the device
  as unbound (`organization_id: 0`), the result is an empty model list; there
  is no public-catalog fallback.
- A report failure never blocks the gateway.
- A device id change invalidates the model alias cache.

## 9. Model mapping

Requests may use:

| Request `model` | Behavior |
|---|---|
| `owner/name:version` | legacy bundle ref; use directly |
| `namespace/model` | resolve via the FlashHub catalog (`GET /api/v1/catalog/{namespace}/{model}`) |
| upstream id with multiple publishes | use selected/republished version; explicit repo/version via `X-Flashcli-Repo` / `X-Flashcli-Version` |
| unknown | `404 model_not_found` |
| unresolved/non-bundle | `422 model_not_resolvable` |
| catalog unavailable | `503 catalog_unavailable` |

The response `model` echoes the requested value. The resolved bundle ref is used
for cache, scheduler, resident, lease, and preload; it is available for
diagnostics as `X-Flashcli-Bundle-Ref` where applicable.

## 10. Caching

The resolver keeps an in-memory cache and a versioned alias cache under
`$FLASHCLI_HOME/flashserver/model-aliases.json`. The alias cache is not device
identity state and can be deleted safely. It stores a non-reversible device tag,
never the device id. Cache entries are keyed by requested model plus explicit
repo/version and invalidated when `device_id` changes. Aliases persist across
restarts; a `namespace/model` keeps resolving to its stored bundle ref until
an explicit preload with `refresh=true` (the desktop resync option), a device
change, or removal of the alias file.
