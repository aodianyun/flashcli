# flashcli 文档

[English](README.md) · **简体中文**

本目录包含用户、集成方和维护者文档。先读根目录 [README](../README.zh-CN.md) 完成安装与 `run`/`serve`；下表列出每个文档的受众与内容。

## 文档清单

| 文档 | 受众 | 内容 |
|------|------|------|
| [../README.zh-CN.md](../README.zh-CN.md) | 用户 | 安装、`run`/`serve`、更新动态、文档入口 |
| [cli_guide.zh-CN.md](cli_guide.zh-CN.md) | 用户 / 集成方 | **权威** 命令表、参数、退出码、shell 补全与缓存语义 |
| [../CONTRIBUTING.md](../CONTRIBUTING.md) | 贡献者 | 仓库结构、开发环境、Git 流程、PR 规则、验证文档索引 |
| [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md) | 贡献者 | **权威** 文档目录、命名、镜像、索引与检查清单 |
| [development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md) | 贡献者 | **权威** 合并前验证分层、测试二进制、契约检查、PR 完成标准 |
| [testing_standard.zh-CN.md](testing_standard.zh-CN.md) | 贡献者 | **权威** 新增/修改测试：tier/module 布局、profile、零 skip、fixture、review 清单 |
| [logging_standard.zh-CN.md](logging_standard.zh-CN.md) | 贡献者 | **权威** 日志级别、关联 id、调度事件 schema、脱敏与日志契约测试 |
| [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) | 维护者 | **权威** 发布门禁、版本号、资产、发布、说明与发布后检查 |
| [images/](images/) | 所有人 | 架构图与流程图：手工排版总览 SVG、Graphviz `.dot` 流程源文件、渲染后的 SVG/PNG |
| [flashserver.zh-CN.md](flashserver.zh-CN.md) | 用户 | **从这里开始**：本地服务概览、流程图、快速开始、文档索引 |
| [flashserver_install.zh-CN.md](flashserver_install.zh-CN.md) | 用户 / 管理员 | 安装、配置、端口、磁盘、生命周期、卸载、排障 |
| [flashserver_desktop.zh-CN.md](flashserver_desktop.zh-CN.md) | 用户 | 桌面客户端功能、模型生命周期、启动参数、局域网访问 |
| [shared_runtime_agent.zh-CN.md](shared_runtime_agent.zh-CN.md) | 集成方 / 维护者 | 共享 flashserver 运行时、setup/Agent 分工、控制 API、安装包与安全 |
| [release_assets.zh-CN.md](release_assets.zh-CN.md) | 维护者 / 集成方 | 发布安装包、内嵌包、证据与上传命令 |
| [installer_usage.zh-CN.md](installer_usage.zh-CN.md) | 用户 / 集成方 | Windows/Linux 桌面端安装、宿主内嵌、控制 API、卸载 |
| [flashserver_api.zh-CN.md](flashserver_api.zh-CN.md) | 集成方 | flashserver 对外 HTTP API 完整参考：网关、管理面、图像/视频/音频生成（含 `openai.audios`/`openai.music` 任务）、ASR/TTS/音频分离/视频擦除/OCR、调度与错误；schema 见 openapi.yaml |
| [../go/internal/server/openapi.yaml](../go/internal/server/openapi.yaml) | 集成方 | **权威** HTTP 契约（嵌入并通过 `/openapi.yaml` 提供） |
| [environment.zh-CN.md](environment.zh-CN.md) | 用户 | Go host 读取的环境变量、镜像、缓存路径 |
| [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md) | 集成方 | bundle ref 语法 + 终端用户运行时流程 |
| [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) | bundle 作者 | **权威** manifest、entry、`.so`、FlashHub 布局 |
| [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md) | bundle 作者 / 贡献者 | **权威** 加速器/运行时 token、manifest 兼容约束、统一 GPU 快照、设备可见性契约 |
| [app_manifest_standard.zh-CN.md](app_manifest_standard.zh-CN.md) | 应用作者 / 集成方 | **权威** FlashHub 应用 manifest（v1）：字段、安装命令、默认模型（model id） |
| [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) | bundle 作者 | `entry.kind` 后端、原生进程/`.so` 契约、conformance |
| [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md) | bundle 作者 | **权威** OpenAI/Anthropic serve 对接：能力、`ServeEngine`、端点输入输出 |
| [bundle_asr_standard.zh-CN.md](bundle_asr_standard.zh-CN.md) | bundle 作者 | ASR 分类补充：OpenAI 形状转写、能力声明、说话人分离、限制 |
| [bundle_tts_standard.zh-CN.md](bundle_tts_standard.zh-CN.md) | bundle 作者 | TTS 分类补充：`ServeEngine.speech`、参考音频扩展、音频编码 |
| [bundle_ocr_standard.zh-CN.md](bundle_ocr_standard.zh-CN.md) | bundle 作者 | OCR 分类补充：`ocr_serve`、多图/批量、`/v1/ocr*` 路由 |
| [bundle_audio_separation_standard.zh-CN.md](bundle_audio_separation_standard.zh-CN.md) | bundle 作者 | 音频分离补充：任意音频分离场景（含音乐人声/伴奏）的 `voice`/`ambience` 音轨、文件/URL/路径输入、本地输出 |
| [bundle_image_standard.zh-CN.md](bundle_image_standard.zh-CN.md) | bundle 作者 | 图像生成分类补充：`openai.images.*`、同步生成、掩码语义、PNG/JPEG/WebP 输出 |
| [bundle_audio_standard.zh-CN.md](bundle_audio_standard.zh-CN.md) | bundle 作者 | 音频生成（非 TTS）分类补充：`openai.audios` job、音效/环境声、持久化任务存储、音频编码 |
| [bundle_music_standard.zh-CN.md](bundle_music_standard.zh-CN.md) | bundle 作者 | 音乐生成分类补充：`openai.music` job、prompt + 歌词、纯音乐、持久化任务存储 |
| [bundle_video_standard.zh-CN.md](bundle_video_standard.zh-CN.md) | bundle 作者 | 视频生成分类补充：`openai.videos`、同步渲染、持久化任务存储、MP4 输出 |
| [bundle_video_erase_standard.zh-CN.md](bundle_video_erase_standard.zh-CN.md) | bundle 作者 | 视频擦除分类补充：`/v1/video/erase*`、任务、掩码引导修复 |
| [bundle_llm_standard.zh-CN.md](bundle_llm_standard.zh-CN.md) | bundle 作者 | LLM 分类补充：capability、chat template/tool/reasoning glue、agent 配置、验收 |
| [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) | 贡献者 / 集成方 | **权威** flashserver `/v1` OpenAI 网关、`/api/v1` 管理面、preload/unload、调度与 placement |
| [device_identity_spec.zh-CN.md](device_identity_spec.zh-CN.md) | 贡献者 / 集成方 | **权威** 内部 FlashHub 设备身份与上游 model id → bundle ref 映射 |
| [plans/flashserver_gateway_scheduler_plan.zh-CN.md](plans/flashserver_gateway_scheduler_plan.zh-CN.md) | 维护者 | 网关/调度交付计划与强制遵守规则 |
| [plans/model_startup_speed_plan.zh-CN.md](plans/model_startup_speed_plan.zh-CN.md) | 维护者 / bundle 作者 | 通过 prepared checkpoint 与准备缓存降低模型启动时间的方案 |
| [plans/model_scheduling_optimization_plan.zh-CN.md](plans/model_scheduling_optimization_plan.zh-CN.md) | 维护者 | 后续模型亲和/老化调度策略（仅讨论） |
| [architecture.zh-CN.md](architecture.zh-CN.md) | 贡献者 | 运行时流程、本地服务栈、host 与 bundle、缓存、目录布局 |
| [module_layers.zh-CN.md](module_layers.zh-CN.md) | 贡献者 | host / infer / protocol 归属与 Go 包地图 |
| [plans/flashhub_download_reliability_plan.zh-CN.md](plans/flashhub_download_reliability_plan.zh-CN.md) | 贡献者 | FlashHub Bundle 校验、重试、临时文件清理及其限制 |
| [plans/intel_gpu_support_plan.zh-CN.md](plans/intel_gpu_support_plan.zh-CN.md) | 贡献者 / 维护者 | Windows 原生与 Windows+WSL Intel GPU 支持、统一 GPU 模块与 doctor 重构 |
| [plans/windows_native_bundle_plan.zh-CN.md](plans/windows_native_bundle_plan.zh-CN.md) | 贡献者 / bundle 作者 | 使用 Go CLI 运行 Windows 原生 bundle 的评估与交付方案 |
| [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md) | 维护者 | bundle 构建、多 CUDA 矩阵发布、FlashHub 上传 |
| [runtime_matrix.zh-CN.md](runtime_matrix.zh-CN.md) | 维护者 | SM × CUDA × Python 发布矩阵 |
| [archive/bundle_manifest_v3.zh-CN.md](archive/bundle_manifest_v3.zh-CN.md) | 历史 | 已归档的 v3 manifest 参考（非当前规范） |

各 bundle 的命令、参数与构建文档：[`bundles/`](../bundles/README.zh-CN.md)。交付计划在 [`plans/`](plans/)；英文文档使用同名文件（去掉 `.zh-CN` 后缀）。详见 [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md)。

## 阅读路径

- **终端用户** —— 根 README（安装、`run`/`serve`）→ [cli_guide.zh-CN.md](cli_guide.zh-CN.md) → [FlashHub](https://flashhub.top) 上对应的 bundle 页面（ref、模型参数）→ [environment.zh-CN.md](environment.zh-CN.md)（镜像与缓存位置）。
- **本地服务用户** —— 根 README → [flashserver.zh-CN.md](flashserver.zh-CN.md)（安装包、桌面客户端、API、启动参数）→ 集成时读 [openapi.yaml](../go/internal/server/openapi.yaml)。
- **集成方** —— [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)（ref）→ [openapi.yaml](../go/internal/server/openapi.yaml)（HTTP）→ [environment.zh-CN.md](environment.zh-CN.md)。
- **bundle 作者** —— [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) → [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) → [bundle_serve_protocols.zh-CN.md](bundle_serve_protocols.zh-CN.md)（LLM/音频/图像/视频 serve）→ 适用时阅读对应分类规范（[LLM](bundle_llm_standard.zh-CN.md)、[ASR](bundle_asr_standard.zh-CN.md)、[TTS](bundle_tts_standard.zh-CN.md)、[OCR](bundle_ocr_standard.zh-CN.md)、[音频分离](bundle_audio_separation_standard.zh-CN.md)、[音频生成](bundle_audio_standard.zh-CN.md)、[音乐生成](bundle_music_standard.zh-CN.md)、[图像生成](bundle_image_standard.zh-CN.md)、[视频生成](bundle_video_standard.zh-CN.md)、[视频擦除](bundle_video_erase_standard.zh-CN.md)）→ [bundle_builder_guide.zh-CN.md](bundle_builder_guide.zh-CN.md)。
- **维护者 / 贡献者** —— [architecture.zh-CN.md](architecture.zh-CN.md) → [module_layers.zh-CN.md](module_layers.zh-CN.md) → [FlashHub 下载可靠性](plans/flashhub_download_reliability_plan.zh-CN.md) → [testing_standard.zh-CN.md](testing_standard.zh-CN.md) → [development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md) → [logging_standard.zh-CN.md](logging_standard.zh-CN.md) → [../CONTRIBUTING.md](../CONTRIBUTING.md)。
