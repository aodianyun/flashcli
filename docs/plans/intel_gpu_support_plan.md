# Intel GPU support plan

**English** · [简体中文](intel_gpu_support_plan.zh-CN.md)

Delivery plan for native Windows and Windows+WSL Intel GPU support plus the unified GPU module / doctor restructuring. Behavior contracts live in [accelerator_runtime_standard.md](../accelerator_runtime_standard.md), [bundle_publish_standard.md](../bundle_publish_standard.md), [flashserver_gateway_scheduler_spec.md](../flashserver_gateway_scheduler_spec.md), and [flashserver_api.md](../flashserver_api.md); this plan only tracks delivery order, tests, and exit criteria.

## Scope

| Item | First version | Follow-up |
|------|---------------|-----------|
| Native Windows Intel iGPU | In scope: probe, GPU-usable memory, runtime capability, scheduling, doctor, API | — |
| Windows+WSL Intel | In scope: in-process Linux `/dev/dxg` + DXCore/D3DKMT probe, ZE+SYCL capability set, WSL install-time runtime provisioning/verification, scheduling, doctor, API; no Windows helper; keep `linux` OS key | — |
| Native Linux Intel | Out of scope | DRM sysfs + Level Zero adapter |
| Vendor/doctor probing | Unified snapshot; OS-native enumeration first, in-process vendor APIs only for present vendors | Additional runtime families |
| Manifest compatibility | Exact key, GPU-constrained `match` including `accel`/`runtime`/`runtime_min`, and lowest-priority OS/ABI fallback | — |

## Workstreams

| Phase | Work | Deliverables | Acceptance |
|-------|------|--------------|------------|
| 0. Specification and model | Define token registry, HostProfile runtime capabilities, unified GPU snapshot fields, memory semantics, manifest matching rules, visibility contract | `accelerator_runtime_standard.md`, this plan, index and related spec updates | English/zh-CN mirrors in sync; docs index complete; no duplicate contracts |
| 1. Unified GPU module and matching | Unified `gpu.Snapshot`/`Device`/`RuntimeCapability`; Intel token parsing and host keys; manifest `runtime`/`runtime_min` matching; frontends consume the unified model; device identity is initialized from hardware facts once and persisted | `gpu`, `preflight`, `manifest`, `device`, `host`, `server`, `venv`, `mirror` changes and tests | Shared contract tests; broad OS/ABI fallback regression; explicit cross-arch and runtime-family tests; architecture guards |
| 2. Native Windows Intel probe | One DXGI enumeration routing detected vendors; PCI ID → arch table; Level Zero loader capability probe; WDDM PDH shared-memory usage; registry driver version; authoritative GPU memory not overwritten by HostMemory; in-process probes without external CLI tools | `gpu/intel*.go` and tests | Fixture/unit tests; temporary read-only probe on Intel Windows host matches name/arch/runtime/driver/memory counters |
| 3. Scheduler, API, doctor | Intel inventory/placement using GPU-usable memory; runtime-owned visibility env; OpenAPI/API fields; grouped doctor with `--verbose`/`--json` and vendor-applicable checks | Server, scheduler, doctor, CLI, OpenAPI, docs updates | Intel placement/visibility tests; doctor display tests; Windows Go tests and doc layout/link checks |
| 4. Verification and cleanup | Run targeted Go tests and test-host read-only verification; remove temporary files; reconcile docs and tests | Verification notes in PR; no test-host state changes | Test host untouched except temporary artifacts removed; no stale tests or docs contradict behavior |
| 5. Windows+WSL Intel | Linux adapter enumerates via `/dev/dxg` + `libdxcore.so` (DXCore COM/D3DKMT bridge), maps PCI IDs/memory/driver, probes Linux Level Zero and `sycl-ls` independently, orders devices by runtime ordinals; Windows+WSL setup provisions/verifies guest Intel compute + SYCL runtime in the FlashServer-owned distro; doctor reports bridge/runtime health | `gpu/intel_wsl*`, `setup/windows_wsl_intel.go`, `doctor`, tests, docs | Unit/shared tests; dedicated WSL provisioning-script/probe/doctor validation with name/arch/ZE+SYCL/memory; existing host environments untouched; docs mirrors synced |

## Follow-up TODO

| Item | Requirement |
|------|-------------|
| Native Linux Intel | DRM sysfs vendor `0x8086`, xe/i915 mapping, Level Zero capability, unified memory semantics |

## Risks

| Risk | Mitigation |
|------|------------|
| GPU memory API semantics differ by driver | Validate values on the physical Intel Windows host and document the chosen source in the standard |
| Runtime visibility variable names are runtime-owned | Keep them in runtime adapters and verify against the shipped driver; do not hardcode in scheduler |
| Broad OS/ABI fallback can overlap specific matches | Specificity ordering plus ambiguity rejection; broad fallback remains the lowest-priority path for unadapted hosts |
| Old drivers omit fields | Adapter-internal degradation; never fabricate values |
| WSL guest lacks the Level Zero/SYCL runtime | Install/repair/upgrade provisions the FlashServer-owned distribution from Intel's Ubuntu/oneAPI repositories and verifies `libze_loader.so.1` + `sycl-ls`; network/repository failures stop install with diagnostics, and doctor reports missing components instead of advertising unsupported cells |
