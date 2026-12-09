# flashcli 1.1.3.20261209

**AMD ROCm support on native Linux, audio/music generation job APIs, name-keyed FlashHub applications, and host-derived runtime keys.**

## Features

- **AMD ROCm (native Linux)**: `flashcli` and `flashserver` detect AMD GPUs through `amd-smi`/`rocminfo`/sysfs, select `gfx...-rocm...` runtime cells without crossing vendors or gfx architectures, install from the matching ROCm PyTorch index, and isolate residents with `HIP_VISIBLE_DEVICES`/`ROCR_VISIBLE_DEVICES`. AMD APUs budget unified memory (VRAM + GTT), and an integrated GPU without a per-GPU UUID derives a stable `device_id`. `GET /api/v1/devices`, the system snapshot, and the desktop show the vendor, accelerator, and runtime tag. AMD WSL is not supported.
- **Audio and music job APIs**: `openai.audios` and `openai.music` add host-owned, capability-gated `/v1/audios*` and `/v1/music*` job routes (create/list/get/delete/download) with JSON or multipart input and bundle-owned media types.
- **Doctor JSON and host-derived env keys**: `flashcli doctor --json` prints `vendor`, `accel`, `runtime_tag`, and `env_key`; `--python-abi` overrides the suffix for cross-target packaging, and `pack_bundle.sh --env-key-from-host` / `release_bundle.sh --env-key-from-host` use it to select the build host's cell. Optional tool probes are bounded and no longer fail `doctor`.
- **Legacy AMD manifest warning**: `bundle validate` warns when a non-CPU runtime cell still uses the first-generation `match.vendor: cpu` workaround.

## Fixes

- **FlashHub applications**: FlashHub now serves applications by name (`apps/{name}[:version]`), and namespaced refs return 400. Application APIs, registry keys, job keys, and the desktop now use `name[:version]`; `user.username` is display-only publisher metadata. Existing namespaced registry entries are migrated on load.
- **Annotated release tags**: the tag body keeps Markdown headings instead of stripping the leading `#` line.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.1.2.20261208...v1.1.3.20261209
