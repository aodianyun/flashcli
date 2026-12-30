# flashcli documentation

**English** · [简体中文](README.zh-CN.md)

This directory holds the user, integrator, and maintainer docs. Start with the root [README](../README.md) for install + `run`/`serve`; the table below maps every file to its audience and content.

## Doc map

| File | Audience | Content |
|------|----------|---------|
| [../README.md](../README.md) | users | Install, `run`/`serve`, news, doc entry points |
| [cli_guide.md](cli_guide.md) | users / integrators | **Authoritative** command map, flags, exit codes, shell completion, cache semantics |
| [../CONTRIBUTING.md](../CONTRIBUTING.md) | contributors | Layout, dev setup, git workflow, PR rules, verification doc index |
| [documentation_standard.md](documentation_standard.md) | contributors | **Authoritative** doc directories, naming, mirrors, index, and review checklist |
| [development_verification_standard.md](development_verification_standard.md) | contributors | **Authoritative** pre-merge tiers, test binaries, contract checks, PR definition of done |
| [testing_standard.md](testing_standard.md) | contributors | **Authoritative** adding/changing tests: tier/module layout, profiles, zero-skip, fixtures, review checklist |
| [logging_standard.md](logging_standard.md) | contributors | **Authoritative** log levels, correlation ids, scheduler event schema, redaction, and log-contract tests |
| [release_verification_standard.md](release_verification_standard.md) | maintainers | **Authoritative** release gate, versioning, artifacts, publish, notes, post-release checks |
| [images/](images/) | everyone | Architecture and flow diagrams: hand-laid overview SVG, Graphviz `.dot` flow sources, rendered SVG/PNG |
| [flashserver.md](flashserver.md) | users | **Start here** for the local service: overview, diagram, quick start, doc index |
| [flashserver_install.md](flashserver_install.md) | users / admins | Install, config, ports, disk, lifecycle, uninstall, troubleshooting |
| [flashserver_desktop.md](flashserver_desktop.md) | users | Desktop client features, model lifecycle, startup parameters, LAN access |
| [shared_runtime_agent.md](shared_runtime_agent.md) | integrators / maintainers | Shared flashserver runtime, setup/Agent split, control API, packages, security |
| [release_assets.md](release_assets.md) | maintainers / integrators | Published installers, embed packages, evidence, upload commands |
| [installer_usage.md](installer_usage.md) | users / integrators | Windows/Linux desktop installs, host embedding, control API, uninstall |
| [flashserver_api.md](flashserver_api.md) | integrators | Complete external HTTP API reference: gateway, management, image/video/audio generation (including `openai.audios`/`openai.music` jobs), ASR/TTS/audio separation/video erase/OCR, scheduling and errors; schema in [openapi.yaml](../go/internal/server/openapi.yaml) |
| [../go/internal/server/openapi.yaml](../go/internal/server/openapi.yaml) | integrators | **Authoritative** HTTP contract (embedded; served at `/openapi.yaml`) |
| [environment.md](environment.md) | users | Environment variables the Go host reads, mirrors, cache paths |
| [model_bundle_standard.md](model_bundle_standard.md) | integrators | Bundle ref syntax + end-user runtime flow |
| [bundle_publish_standard.md](bundle_publish_standard.md) | bundle authors | **Authoritative** manifest, entry, `.so`, FlashHub layout |
| [accelerator_runtime_standard.md](accelerator_runtime_standard.md) | bundle authors / contributors | **Authoritative** accelerator/runtime tokens, manifest compatibility, unified GPU snapshot, visibility contracts |
| [app_manifest_standard.md](app_manifest_standard.md) | app authors / integrators | **Authoritative** FlashHub application manifest (v1): fields, install commands, default models (model ids) |
| [bundle_execution_abi.md](bundle_execution_abi.md) | bundle authors | `entry.kind` backends, native process / `.so` contracts, conformance |
| [bundle_serve_protocols.md](bundle_serve_protocols.md) | bundle authors | **Authoritative** OpenAI/Anthropic serve integration: capabilities, `ServeEngine`, endpoint I/O |
| [bundle_asr_standard.md](bundle_asr_standard.md) | bundle authors | ASR category supplement: OpenAI-shaped transcription, capability declarations, diarization, limits |
| [bundle_tts_standard.md](bundle_tts_standard.md) | bundle authors | TTS category supplement: `ServeEngine.speech`, reference-audio extras, audio encoding |
| [bundle_ocr_standard.md](bundle_ocr_standard.md) | bundle authors | OCR category supplement: `ocr_serve`, multi-image/batch, `/v1/ocr*` routes |
| [bundle_audio_separation_standard.md](bundle_audio_separation_standard.md) | bundle authors | Audio-separation supplement: `voice`/`ambience` stems for any audio-separation scenario (including music vocals/accompaniment), file/URL/path input, local outputs |
| [bundle_image_standard.md](bundle_image_standard.md) | bundle authors | Image-generation category supplement: `openai.images.*`, synchronous generation, mask semantics, PNG/JPEG/WebP output |
| [bundle_audio_standard.md](bundle_audio_standard.md) | bundle authors | Audio-generation (non-TTS) category supplement: `openai.audios` jobs, sound effects/ambience, persistent job store, audio encoding |
| [bundle_music_standard.md](bundle_music_standard.md) | bundle authors | Music-generation category supplement: `openai.music` jobs, prompt + lyrics, instrumental, persistent job store |
| [bundle_video_standard.md](bundle_video_standard.md) | bundle authors | Video-generation category supplement: `openai.videos`, synchronous render, persistent job store, MP4 output |
| [bundle_video_erase_standard.md](bundle_video_erase_standard.md) | bundle authors | Video-erase category supplement: `/v1/video/erase*`, jobs, mask-guided inpainting |
| [bundle_llm_standard.md](bundle_llm_standard.md) | bundle authors | LLM category supplement: capabilities, chat template/tool/reasoning glue, agent configuration, acceptance |
| [flashserver_gateway_scheduler_spec.md](flashserver_gateway_scheduler_spec.md) | contributors / integrators | **Authoritative** flashserver `/v1` OpenAI gateway, `/api/v1` management, preload/unload, scheduler, placement |
| [device_identity_spec.md](device_identity_spec.md) | contributors / integrators | **Authoritative** internal FlashHub device identity and upstream model-id to bundle-ref mapping |
| [plans/flashserver_gateway_scheduler_plan.md](plans/flashserver_gateway_scheduler_plan.md) | maintainers | Delivery plan and mandatory compliance rules for the gateway/scheduler |
| [plans/model_startup_speed_plan.md](plans/model_startup_speed_plan.md) | maintainers / bundle authors | Prepared-checkpoint and prepare-cache scheme for reducing model startup time |
| [plans/model_scheduling_optimization_plan.md](plans/model_scheduling_optimization_plan.md) | maintainers | Future resident-affinity/aging model scheduling policy (discussion only) |
| [architecture.md](architecture.md) | contributors | Runtime flow, local service stack, host vs bundle, caches, directory layout |
| [module_layers.md](module_layers.md) | contributors | Host / infer / protocol ownership and the Go package map |
| [plans/flashhub_download_reliability_plan.md](plans/flashhub_download_reliability_plan.md) | contributors | FlashHub Bundle validation, retries, temporary-file cleanup, and limitations |
| [plans/intel_gpu_support_plan.md](plans/intel_gpu_support_plan.md) | contributors / maintainers | Native Windows and Windows+WSL Intel GPU support, unified GPU module and doctor restructuring |
| [plans/windows_native_bundle_plan.md](plans/windows_native_bundle_plan.md) | contributors / bundle authors | Assessment and delivery plan for running Windows-native bundles with the Go CLI |
| [bundle_builder_guide.md](bundle_builder_guide.md) | maintainers | Bundle build, multi-CUDA matrix release, FlashHub upload |
| [runtime_matrix.md](runtime_matrix.md) | maintainers | SM × CUDA × Python release matrix |
| [archive/bundle_manifest_v3.md](archive/bundle_manifest_v3.md) | historical | Archived v3 manifest reference (not current) |

Per-bundle commands, options, and build docs: [`bundles/`](../bundles/README.md). Delivery plans live in [`plans/`](plans/); Chinese mirrors use the same name plus `.zh-CN.md`. See [documentation_standard.md](documentation_standard.md).

## Reading paths

- **End user** — root README (install, `run`/`serve`) → [cli_guide.md](cli_guide.md) → the bundle page on [FlashHub](https://flashhub.top) (ref, model options) → [environment.md](environment.md) for mirrors and cache locations.
- **Local-service user** — root README → [flashserver.md](flashserver.md) → [flashserver_install.md](flashserver_install.md) (deployment) /[flashserver_desktop.md](flashserver_desktop.md) (client) → [flashserver_api.md](flashserver_api.md) + [openapi.yaml](../go/internal/server/openapi.yaml) when integrating.
- **Integrator** — [model_bundle_standard.md](model_bundle_standard.md) (refs) → [openapi.yaml](../go/internal/server/openapi.yaml) (HTTP) → [environment.md](environment.md).
- **Bundle author** — [bundle_publish_standard.md](bundle_publish_standard.md) → [bundle_execution_abi.md](bundle_execution_abi.md) → [bundle_serve_protocols.md](bundle_serve_protocols.md) (LLM/audio/image/video serve) → the matching category standard ([LLM](bundle_llm_standard.md), [ASR](bundle_asr_standard.md), [TTS](bundle_tts_standard.md), [OCR](bundle_ocr_standard.md), [audio separation](bundle_audio_separation_standard.md), [audio generation](bundle_audio_standard.md), [music generation](bundle_music_standard.md), [image generation](bundle_image_standard.md), [video generation](bundle_video_standard.md), [video erase](bundle_video_erase_standard.md)) when applicable → [bundle_builder_guide.md](bundle_builder_guide.md).
- **Maintainer / contributor** — [architecture.md](architecture.md) → [module_layers.md](module_layers.md) → [FlashHub download reliability](plans/flashhub_download_reliability_plan.md) → [testing_standard.md](testing_standard.md) → [development_verification_standard.md](development_verification_standard.md) → [logging_standard.md](logging_standard.md) → [../CONTRIBUTING.md](../CONTRIBUTING.md).
