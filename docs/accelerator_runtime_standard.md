# Accelerator and runtime standard

**English** · [简体中文](accelerator_runtime_standard.zh-CN.md)

This is the authoritative standard for accelerator identity, runtime capability tokens, bundle environment compatibility, and the unified GPU snapshot consumed by preflight, doctor, flashserver inventory, and scheduling. Manifest syntax lives in [bundle_publish_standard.md](bundle_publish_standard.md); end-user environment selection lives in [model_bundle_standard.md](model_bundle_standard.md).

## 1. Layers

Accelerator support has three independent layers; they must not be collapsed into one token.

| Layer | Meaning | Examples | Compatibility rule |
|-------|---------|----------|--------------------|
| Hardware identity | Accelerator vendor and architecture token | `sm120`, `gfx1151`, `xelp`, `xelpg`, `xe3` | Not binary compatible across architectures; bundle support is declared explicitly |
| Runtime | Execution API family and optional version | `cu130`, `rocm102`, `ze`, `sycl`, `sycl20262` | API/version contract; device features still apply |
| Platform facts | OS, CPU arch, Python ABI, form factor, memory model | `windows`, `linux`, `x86_64`, `312`, integrated/discrete | Selects binary format and memory accounting |

A device may expose multiple runtimes (for example Intel `ze` and `sycl`); hosts report a capability set, not a single runtime string.

## 2. Token registry

### 2.1 Accelerator architecture tokens

| Vendor | Accel tokens | Notes |
|--------|--------------|-------|
| `nvidia` | `sm{cap}` (for example `sm120`) | CUDA compute capability without a dot |
| `amd` | `gfx{arch}` (for example `gfx1151`) | ROCm target architecture |
| `iluvatar` | `ivcore{ver}` (for example `ivcore11`) | CoreX target |
| `intel` | `xelp`, `xelpg`, `xehpg`, `xehpc`, `xe2lpg`, `xe2hpg`, `xe3`, `xe` | `xe` is the conservative generic token for an unclassified Intel device, never a guess for a specific architecture |
| `cpu` | no accel segment | CPU-only key |

Intel architecture tokens are derived from a single PCI device-ID table in `go/internal/gpu/intel.go`; new devices extend the table and its tests rather than matching marketing names.

### 2.2 Runtime tokens

Runtime tokens are lowercase and match `<family>[<version>]`:

| Family | Vendor | Meaning |
|--------|--------|---------|
| `cuda` (`cu130`, `cu124`) | NVIDIA | CUDA runtime tag |
| `rocm` (`rocm102`) | AMD | ROCm runtime tag |
| `corex` | Iluvatar | CoreX runtime tag |
| `ze` | Intel | Intel oneAPI Level Zero driver API |
| `sycl` (`sycl20262` or `sycl2026.2`) | Intel | Intel oneAPI SYCL runtime; version may be omitted when unconstrained |

Future vendor runtimes extend the registry; unknown tokens must not be inferred as another vendor.

### 2.3 Environment keys

```text
<accel>-<runtime>-<os>-<arch>-py<abi>
```

Examples: `sm120-cu130-windows-x86_64-py312`, `gfx1151-rocm102-linux-x86_64-py312`, `xelp-ze-windows-x86_64-py312`, `xe3-sycl-linux-x86_64-py312`, `cpu-windows-x86_64-py312`.

Rules:

- Canonical OS segments are `windows` and `linux`; do not introduce `wsl-linux` or similar platform segments. Windows+WSL is internally a Linux adapter and uses the same `linux` key.
- Native-only bundles omit `-py<abi>`.
- For Intel runtimes (`ze`/`sycl`), host keys use the unversioned family token; version constraints belong to manifest `match.runtime_min`. NVIDIA/AMD host keys keep their existing versioned runtime tokens (`cu130`, `rocm102`).
- Shared host-key helpers (`preflight.HostEnvKeyForInfoTarget`, `preflight.DeviceEnvKeys`) centralize device/target key generation; frontends (`server`, `device`, `cli`) consume them instead of duplicating vendor-specific key branches.

## 3. Unified GPU snapshot

`go/internal/gpu` is the single source of accelerator facts. Platform/vendor adapters implement detection internally; callers consume the unified `Device` and `Snapshot` model and must not branch on the host OS or vendor tools.

| Field | Meaning |
|-------|---------|
| `Index` | Runtime-visible device ordinal; selection/env mapping uses this order |
| `Name` | Device name |
| `Vendor` | `nvidia`, `amd`, `intel`, ... |
| `Kind` | Runtime family of the primary device path (`cuda`, `rocm`, `ze`) |
| `Accel` | Concrete architecture token |
| `FormFactor` | `integrated` or `discrete` |
| `UnifiedMemory` | Device uses shared system memory rather than dedicated VRAM |
| `Runtimes` | Available runtime capabilities and optional versions |
| `MemoryTotalBytes`, `MemoryUsedBytes`, `MemoryFreeBytes` | GPU-usable memory reported by the device/runtime; not blindly replaced by host memory |
| `DriverVersion` | Driver version when available |
| Telemetry (`UtilizationGPU`, `TemperatureC`, `PowerDrawW`, clocks) | Optional; omitted when the platform does not provide the value |
| `UUID` | Stable hardware UUID only; Intel GPUs currently omit it (integrated Intel uses `gpu-integrated` identity; discrete Intel is follow-up work and falls back to random identity) |

Memory semantics: memory fields always mean memory the GPU can actually use. For an Intel integrated GPU on native Windows, the adapter reports the WDDM/DXGI shared-memory limit as total, WDDM adapter shared usage as used, and the remaining GPU-usable budget capped by currently available host memory as free. On Windows+WSL, the Linux adapter uses the DXCore shared/dedicated adapter limits and the DXCore adapter memory-budget usage, with free memory capped by the WSL guest's currently available memory (`gpu.HostMemory`); the guest RAM limit still bounds allocatable memory. Providers that supply authoritative GPU memory must not be overwritten by the legacy unified-memory host-pool fill. Host memory remains the source for the CPU row, `min_ram_mib`, and an adapter-internal fallback when the GPU API cannot report memory.

### 3.1 Native Windows Intel adapter

- Static enumeration: DXGI adapter enumeration in one pass; PCI vendor/device ID mapped through the central table.
- Runtime discovery: Level Zero loader (`ze_loader.dll`) must initialize and enumerate at least one device before the `ze` capability is advertised.
- Dynamic memory: WDDM PDH counters (`GPU Adapter Memory`) keyed by adapter LUID; device ordering follows the runtime enumeration order.
- Driver version comes from the Windows display-class registry entry matching the adapter description.
- No helper process or PowerShell probe is used by the host.

### 3.2 Windows+WSL Intel adapter

- The Linux process reads the host GPU directly through `/dev/dxg`, `/usr/lib/wsl/lib/libdxcore.so` (`DXCoreCreateAdapterFactory` / DXCore COM and D3DKMT), using an in-process adapter; it does not call a Windows helper, PowerShell, or `wsl.exe`. The OS segment remains `linux`.
- Adapter enumeration maps PCI vendor/device IDs through the same central Intel table, reports `DXCoreAdapterProperty::IsIntegrated`/memory limits and `DXCoreAdapterState::AdapterMemoryBudget`, and reads the driver version directly from the DXCore property. No LUID is exposed as a hardware UUID.
- Both runtime families are probed independently and only advertised when usable: `ze` requires the guest Linux `libze_loader.so.1` to initialize and enumerate at least one GPU; `sycl` requires the guest `sycl-ls` to enumerate at least one Level Zero GPU. The capability set contains both when both succeed. Device ordering follows Level Zero enumeration when `ze` is available, so `ZE_AFFINITY_MASK` and `ONEAPI_DEVICE_SELECTOR` ordinals match the host snapshot.
- The FlashServer-owned WSL distribution is provisioned during Windows+WSL install/repair/upgrade: the installer detects an Intel GPU on Windows, verifies `/dev/dxg` + `libdxcore.so`, installs the guest Intel GPU compute runtime and oneAPI SYCL runtime/probe from Intel's Ubuntu repositories, and fails the install if the guest runtime cannot be verified. Provisioning is idempotent and never targets a user's own WSL distribution.
- Native Linux Intel probing (DRM sysfs + Level Zero adapter) remains follow-up work and also keeps the `linux` OS segment.

## 4. Manifest compatibility constraints

Bundle environments declare compatibility in `environments.<key>.match`. A GPU cell is compatible only when the host satisfies every declared dimension.

| Dimension | Matching semantics |
|-----------|--------------------|
| `os`, `arch`, `python_abi` | Required for every fallback `match` |
| `vendor` | Exact host vendor match |
| `accel` / `gfx` | Host architecture must equal one of the declared values (string or list) |
| `runtime` | Host must expose the runtime family (or family+version token) |
| `runtime_min` | Required runtime version string; host runtime version must be at least this value |
| `sm`, `cuda`, `rocm` | Legacy vendor-specific exact dimensions retained for NVIDIA/AMD |

Resolution order:

1. Exact environment key match.
2. Explicit `match` blocks whose GPU constraints match, highest specificity (number of dimensions) first.
3. Pure OS/ABI fallback (`os`, `arch`, `python_abi` only) remains allowed as the default fallback for GPUs whose platform is not yet adapted; it has the lowest specificity and must not be rejected by validation.
4. Ties with the same specificity that can match the same host are ambiguous and fail validation/resolution.

Compatibility rules:

- Cross-architecture compatibility is explicit: a `xelpg` bundle runs on `xelp` only when its `match.accel` lists both (after validation). Shared runtime alone never implies cross-architecture compatibility.
- Cross-runtime compatibility never crosses families: a `ze` cell does not match a host that only exposes `sycl`, and vice versa. Within a family, `runtime_min` uses version comparison and is evaluated only against host capabilities of the requested runtime family.
- A bundle may declare multiple environments (for example `ze` and `sycl`) that share a runtime directory when the code is source-only and runtime-neutral.
- Broad fallback is a compatibility fallback, not a reason to omit GPU constraints on a specifically targeted bundle; validated GPU cells SHOULD declare `vendor`, `accel`, and `runtime`.

## 5. Device selection and visibility

The scheduler selects device ordinals; the runtime adapter owns the environment variable contract. The scheduler must not hardcode one runtime's variable name.

| Runtime family | Visibility contract |
|----------------|---------------------|
| `ze` | `ZE_AFFINITY_MASK=<comma-separated ordinals>` |
| `sycl` | `ONEAPI_DEVICE_SELECTOR=level_zero:<comma-separated ordinals>` |
| NVIDIA CUDA / AMD ROCm | Existing `CUDA_VISIBLE_DEVICES` / `HIP_VISIBLE_DEVICES`+`ROCR_VISIBLE_DEVICES` |

`ZE_AFFINITY_MASK` is recognized by the shipped Intel Level Zero driver; future runtime families extend this table in the standard and tests.

## 6. Doctor and probing

- Default `flashcli doctor` output is grouped into host, accelerator, checks, warnings (only when present), mirror, and tools sections. Only checks applicable to the detected host are emitted; unrelated vendor tools are not listed as `not found`.
- On native Windows the fallback starts with one DXGI adapter enumeration and probes only detected vendors (NVIDIA vendor `0x10DE` via the existing `nvidia-smi` fallback, Intel vendor `0x8086` via in-process DXGI + Level Zero + WDDM counters); software adapters and Microsoft Basic Render are ignored. Existing Linux NVIDIA/AMD paths retain their compatibility probes. On Windows+WSL, a detected `/dev/dxg` routes Linux Intel detection to the DXCore adapter; the `sycl-ls` runtime probe is used only as the guest SYCL capability check.
- Intel WSL doctor checks report `wsl-gpu-bridge` (`/dev/dxg` + `libdxcore.so`), `level-zero`, and `sycl` status alongside the accelerator row; missing guest runtime checks are actionable warnings. When `/dev/dxg` or `libdxcore.so` is missing altogether, no Intel device is detected and doctor reports no supported accelerator instead of an Intel row. Windows+WSL setup provisions the Intel runtime only when Intel is the selected accelerator (no NVIDIA/AMD adapter present).
- Static metadata caching and invalidation are owned by the shared GPU module (TTL cache for adapters that separate static metadata from dynamic values); dynamic memory/telemetry is refreshed on each probe. Native Windows Intel probing uses in-process DXGI/Level Zero enumeration plus WDDM counters without spawning external CLI tools.
- `flashcli doctor --verbose` shows probe details; `--json` stays structured and preserves the host/accelerator/env-key fields.

## 7. Verification requirements

- Shared contract tests use injected GPU snapshots and must not branch on the test host OS.
- Native Windows Intel tests cover architecture mapping, memory calculation, PDH LUID parsing, adapter/runtime ordering helpers, manifest compatibility, placement, visibility env, and doctor output.
- Windows+WSL Intel tests cover DXCore property/driver-version decoding, shared Intel memory semantics capped by WSL guest memory, Level Zero/SYCL capability gating, runtime ordering, manifest compatibility, doctor checks, and setup provisioning script/runner behavior. Live validation uses a dedicated disposable WSL distribution and removes its temporary state afterward.
- Live validation on an Intel Windows machine runs temporary read-only probes and removes temporary artifacts; it must not install persistent services or alter the machine configuration.
