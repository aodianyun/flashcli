# flashcli 1.1.3.20261209

**AMD ROCm support on native Linux, audio and music job APIs, local Agent runtime control, and name-keyed FlashHub applications.**

## Features

- **AMD ROCm (native Linux)**: `flashcli` and `flashserver` detect AMD GPUs through `amd-smi`/`rocminfo`/sysfs, select `gfx...-rocm...` runtime cells without crossing vendors or gfx architectures, install from the matching ROCm PyTorch index, and isolate residents with `HIP_VISIBLE_DEVICES`/`ROCR_VISIBLE_DEVICES`. AMD APUs budget unified memory (VRAM + GTT), and an integrated GPU without a per-GPU UUID derives a stable `device_id`. `GET /api/v1/devices`, the system snapshot, and the desktop show the vendor, accelerator, and runtime tag. AMD WSL is not supported.
- **Audio and music job APIs**: `openai.audios` and `openai.music` add host-owned, capability-gated `/v1/audios*` and `/v1/music*` job routes (create/list/get/delete/download) with JSON or multipart input and bundle-owned media types.
- **Local Agent runtime control**: the desktop starts, stops, restarts, and toggles auto-start through the loopback `flashserver-agent` first, with no polkit prompt on Linux and the same flow on Windows, and falls back to the platform service command when the Agent is unavailable. The Agent adds an unauthenticated `/health`, reports `autostart`, runs under a systemd watchdog on Linux and a `/health`-supervised wrapper on Windows, and writes its token file `0640` group `flashcli` on Linux. On Windows, stopping the service can also terminate the WSL distribution.
- **Runtime scheduler settings**: `scheduler.max_loaded` is writable at runtime through `PATCH /api/v1/settings` and desktop Settings, where `0` means no slot limit; lowering it never stops a running model.
- **Resync keeps the requested model form**: model rows expose display-only `requested` and `version_pinned` fields; resync re-resolves a versionless model id to the current default version, keeps a pinned version, and offers to clean the superseded version after a version move.
- **Doctor JSON and host-derived env keys**: `flashcli doctor --json` prints `vendor`, `accel`, `runtime_tag`, and `env_key`; `--python-abi` overrides the suffix for cross-target packaging, and `pack_bundle.sh --env-key-from-host` / `release_bundle.sh --env-key-from-host` use it to select the build host's cell. Optional tool probes are bounded and no longer fail `doctor`.
- **Legacy AMD manifest warning**: `bundle validate` warns when a non-CPU runtime cell still uses the first-generation `match.vendor: cpu` workaround.

## Fixes

- **FlashHub applications**: FlashHub now serves applications by name (`apps/{name}[:version]`), and namespaced refs return 400. Application APIs, registry keys, job keys, and the desktop now use `name[:version]`; `user.username` is display-only publisher metadata. Existing namespaced registry entries are migrated on load.
- **Shared model preparation**: app install preparation uses the same preload job and state as the model page, so progress and `preload` status match. Unload and clean resolve refs locally, so a version that is no longer published still unloads; a versionless id removes every cached version, and aliases that point at the removed refs are dropped.
- **Preload admission**: a bundle with no matching GPU runtime cell but a declared CPU cell (for example an accelerator the host cannot probe) is admitted instead of failing the preload VRAM check.
- **Annotated release tags**: the tag body keeps Markdown headings instead of stripping the leading `#` line.

**Full Changelog**: https://github.com/aodianyun/flashcli/compare/v1.1.2.20261208...v1.1.3.20261209
