# 模型启动速度方案

<p align="right"><a href="model_startup_speed_plan.md">English</a> · <strong>简体中文</strong></p>

状态：方案稿。本文只描述方案、职责边界和落地顺序，不展开模型特定实现细节。

## 1. 问题

启动时间大致由以下部分组成：

```text
读权重 + 量化/校准 + 格式转换/布局 + H2D 拷贝
  + Python/CUDA 初始化 + CUDA graph 捕获 + 编译/autotune
```

当前主要有两类问题：

1. **校准重的 bundle 每次启动都重复量化/校准。**
   例如 `rsi-flashrt/qwen35_4b_nvfp4:1.0.3` 文档写明每次启动约 **13 分钟内存校准**。
2. **已经预量化的 bundle 仍然要花几十秒加载。**
   例如 `thinkingmachines/Inkling-2-Mini` 是 NVFP4/MXFP8、启动不校准，但本机
   RTX 4060 8GB 实测 `flashcli run` **热 49.9 秒 / 冷 54.8 秒**（19GB 权重，
   推理只有约 1.3 秒）。

`flashserver` 的 keep-warm/prewarm 只能隐藏或挪走成本，不能降低单次首次 load。
因此方案分为 **产物层、加载器层、编排层** 三层。

## 2. 依据

| 样例                                | 观察                                                                                       |
| ----------------------------------- | ------------------------------------------------------------------------------------------ |
| `rsi-flashrt/qwen35_4b_nvfp4:1.0.1` | 2.64GB bundle，内置离线 GPTQ NVFP4 权重（2.36GB）+ ViT GPTQ（170MB），没有 13 分钟校准     |
| `rsi-flashrt/qwen35_4b_nvfp4:1.0.3` | 111MB bundle；192 张 COCO 校准图；load 时 `calibrate(...)`；约 13 分钟/次，校准期约 15.1GB |
| `thinkingmachines/Inkling-2-Mini`   | 已预量化、不校准；19GB 权重；约 48 秒 load（扣除约 2 秒 import、1.3 秒推理）               |

## 3. 三层方案

| 层       | 方案                                  | 负责方                            |
| -------- | ------------------------------------- | --------------------------------- |
| 产物层   | prepared checkpoint + 通用准备缓存    | bundle / HF·ModelScope / flashcli |
| 加载器层 | 产物就绪后的首次 load 优化            | FlashRT / bundle                  |
| 编排层   | keep-warm、预启动、提前就绪、快速切换 | flashserver                       |

## 4. 方向一：避免/复用启动时的量化与校准（产物层）

### 4.1 发布 FlashRT 原生布局的 prepared checkpoint

- 上传到 HF/ModelScope，由我们维护对应仓库。
- 内容：预量化权重、预校准 scales、融合后的 qkv/gate_up、kernel-native 布局、
  expert placement、可选 draft tokens。
- 按 **SM / 精度 / FlashRT 布局版本** 出产物。
- bundle manifest 引用仓库和 revision；`load` 直接消费 prepared 形态。
- 默认不把 GB 级权重放进 FlashHub；FlashHub 只保留小 runtime 和 metadata。
- 发布前做精度验收，并附带 `prepare_manifest.json`：源 revision、converter 版本、
  FlashRT commit、ABI/SM、精度、文件大小与 hash。

### 4.2 flashcli 提供通用 bundle 准备缓存

- bundle 在 manifest 声明 `prepare`：入口、输出、key 材料、校准数据、是否必需、
  体积上限。
- flashcli 提供共享的 `host.EnsurePrepared`：
  - 确定性缓存目录（例如权重 store 下的 `derived/<prepare-key>/`）；
  - key 来自 manifest 字段 + host 事实（SM/ABI）+ 选项 hash；
  - 锁、tmp+rename 原子写入、完整性 marker；
  - CLI 进度和 flashserver job 进度；
  - 失败恢复、清理、磁盘统计、引用计数。
- 缓存什么由 bundle 决定；flashcli 不理解模型格式。
- 触发点：`pull`、`preload`、首次 `load`。
- 默认 `required=false`：缓存缺失时 `load` 回退到现场准备；bundle 可声明
  `required=true` 表示 prepared 是正确性必需。

### 4.3 两者关系

发布优先、本地兜底：有 prepared 仓库就直接下载；没有就用同一套 key/格式在本地
准备并缓存。

在 `host.EnsurePrepared` 实现之前，加载时执行 GPTQ 校准的 bundle 遵循
[bundle_serve_protocols.zh-CN.md](../bundle_serve_protocols.zh-CN.md) §4 的过渡性
bundle 自管缓存（先加载缓存，否则校准后保存）。host prepare cache 将取代该位置，并补上
清理与磁盘统计。

## 5. 方向二：产物就绪后优化首次 load（加载器层）

属于 FlashRT/bundle 的工作：

- **少读**：已校准的 projection 不再读 BF16；只加载需要的层、hot experts、
  MTP/vision；KV 延迟分配。
- **少转**：预融合、预生成 prefill 格式、预计算 scale/布局；`load` 只拷贝不转换。
- **少拷**：预分配 arena、pinned host buffer、异步 H2D、多 stream。
- **并行/重叠**：多 shard 并行读，读权重与拷贝、初始化、图捕获重叠。
- **缓存编译/图工作**：持久化 autotune、Triton/Inductor/CUDA 缓存；减少或延后
  CUDA graph 捕获。
- **初始化**：可选持久 worker 复用 Python/CUDA context；复杂度和显存碎片风险较高，
  优先级较低。

## 6. 方向三：运行时编排

属于 flashserver模型调度 的工作：

- keep-warm / pinned resident；
- preload 后 warm、daemon 启动 warm；
- 调大 `resident_start_wait_seconds`、提前 `/health`、显示进度；
- 快速 stop、并行 stop/start、避免不必要驱逐；
- per-model idle 策略。

这一层只能避免或隐藏冷启动，不能替代方向一、二。

## 7. 边界与规范

- flashcli 保持通用、模型无关：只做缓存路径/key/锁/marker/清理/进度。
- 量化、校准、融合、布局、模型形状全部留在 bundle / FlashRT。
- `go/` 中不出现模型名、张量名、量化格式、模型常量。
- prepared 生成后本地优先，`run`/`serve` 保持离线。
- 不完整产物不信任；必须有原子 marker。
- 清理和磁盘统计包含 derived 产物。
- 默认不把 GB 级权重通过 FlashHub 分发。
- 不把“启动时校准”作为设计选择；不序列化 CUDA graph。

## 8. 基准计划

- **主 A/B**：`rsi-flashrt/qwen35_4b_nvfp4:1.0.1`（预量化）vs `:1.0.3`
  （运行时校准），在 SM120 16GB 机器上测。
  - 变体：`--calib-images 192/1`、`--spec-k 0/3`、`--max-seq` 变化；
  - 记录校准时间、frontend build 时间、`loaded in`、总启动、峰值显存。
- **本机残余成本**：Inkling 在 RTX 4060 8GB 上，用 `--expert-counts`、
  `--expert-cache-mb`、`--max-seq` 变体；增加读权重/拷贝/布局/图捕获的分阶段计时。
- **指标**：总启动、load/校准/build 各阶段、缓存命中/未命中、峰值显存、首次 TTFT、
  decode 吞吐。
- **验收**：prepared 命中后不再重复校准；精度不退化；host 阶段回退不超过约定预算。

## 9. 落地顺序

1. 测基线（qwen35 A/B；Inkling 分阶段）。
2. 实现通用准备缓存契约（`prepare` manifest 块、`host.EnsurePrepared`、
   `pull/preload --prepare`），先在一个模型上验证。
3. 做高 ROI 的加载器优化（冗余 BF16 读取、每层 `empty_cache`、重复格式拷贝）。
4. 用 CI 矩阵批量生成 prepared，上传 HF/ModelScope。
5. 补编排兜底（keep-warm、prewarm、提前就绪、快速切换）。

## 10. 待定问题

- 第一批 prepared 产物覆盖哪些模型族？
- 每个 prepared HF/ModelScope 仓库由谁维护和验收？
- 哪些 SM/精度变体发布，哪些只本地生成？
- 每个模型的 derived 体积预算是多少？
- prepared 产物的精度门禁是什么？
- 多个模型共享权重 store 时，derived 缓存的保留/驱逐策略是什么？

## 相关文档

- [architecture.zh-CN.md](../architecture.zh-CN.md)
- [flashserver_gateway_scheduler_spec.zh-CN.md](../flashserver_gateway_scheduler_spec.zh-CN.md)
- [bundle_publish_standard.zh-CN.md](../bundle_publish_standard.zh-CN.md)
- [bundle_llm_standard.zh-CN.md](../bundle_llm_standard.zh-CN.md)
