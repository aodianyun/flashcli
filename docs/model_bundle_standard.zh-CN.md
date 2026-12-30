# Model Bundle — bundle ref 与运行时流程

[English](model_bundle_standard.md) · **简体中文**

面向 **集成方** 对接 bundle ref 与 FlashHub。manifest、entry、`.so`/`.pyd` 完整规范 → **[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md)**。

## 从 FlashHub 发现 bundle

已发布的 Model Bundle 在 **[FlashHub](https://flashhub.top)**。在站点选择 repo/版本后，将 ref 传给 flashcli。flashcli 仓库内**无 bundled catalog 文件**。

`flashcli models list` 按 bundle ref（`namespace/bundle:version`）显示**本机已缓存**的 bundle 及其 bundle/运行时/权重磁盘占用、派生运行时缓存大小/容量（超出容量时标注）和共享权重标注（在 `run`、`serve`、`pull` 或 `bundle sync` 之后）。它是 CLI 缓存视图，不是 flashserver 的模型列表。

## Bundle ref（FlashHub）

```text
namespace/bundle:version
```

示例：

```bash
flashcli run flashcli-bundle/pi05_libero:1.0.5
flashcli run flashcli-bundle/qwen3_8b_nvfp4:1.0.0
```

| 部分 | 含义 |
|------|------|
| `namespace/bundle:version` | FlashHub repo 名 + 固定版本 |
| 完整 URL | `https://flashhub-api.aodianyun.com/api/v1/repos/flashcli-bundle/pi05_libero:1.0.5` 也可 |

**API 基址**（环境变量）：`FLASHCLI_FLASHHUB_API`（默认 `https://flashhub-api.aodianyun.com/api/v1/repos`）。在 **[flashhub.top](https://flashhub.top)** 浏览已发布 bundle（对外站点）；API 尚未迁移至该域名。拼出 repo URL：`{FLASHCLI_FLASHHUB_API}/{namespace}/{bundle}:{version}`。

**本地开发**（positional，路径下须有 `flashcli-bundle.json`）：

```bash
flashcli run bundles/pi05_libero
flashcli pull bundles/pi05_libero
```

## 环境选择

host 先匹配精确 `environments.<env>` key；没有精确匹配时，再按显式 `match` 维度（`os`、`arch`、`python_abi`，可选 `vendor`、`sm`、`cuda`、`gfx`/`rocm`、`accel`、`runtime`、`runtime_min`）选择，匹配维度越多越优先。仅含 `os`/`arch`/`python_abi` 的宽泛 fallback 仍保留，作为尚未适配平台的默认最低优先级回退。环境键的 OS 段应统一使用 `windows`；`win32` 仅作为 fallback `match.os` 别名接受。多个 environment 可共享同一 runtime 目录；没有 runtime 的 environment 是纯 Python/CPU fallback。token 与兼容规则见 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md)。


## sync 后目录

```text
{bundle_root}/
├── flashcli-bundle.json
├── run.py / serve.py            # 也可放在 runtime 目录内
├── flash_rt/                    # 可选
└── <runtime-dir>/               # 由 environments.<key>.runtime 声明
    └── *.so / *.pyd             # 直接从该目录加载
```

只下载选中 environment 声明的 runtime 目录。所有已声明 runtime 目录之外的文件都是公共文件，会为每个 environment 下载。路径任意；示例通常用 `runtime/<runtime-dir>/`。`flash_rt/` 可选；根目录的 `flash_rt/` 是公共代码且优先，runtime 目录内的版本因为选中 runtime 目录会追加到 `sys.path` 也可以 import。

> 仅原生 bundle（`defaults.entry.kind = native-abi|native-exec`）省略 `run.py`/`serve.py` 与 `flash_rt/`；C 库放在选中的 runtime 目录（例如 `runtime/<runtime-dir>/substrate/`）。

权重不在 bundle 内。v4 对每个声明的来源使用按 `source + repo + revision` 派生的独立 store（通常在 `~/.flashcli/models/store/<source>/...`）；manifest 可选声明 `alternates`（与主来源互补的另一个 `huggingface`/`modelscope` 平台）。拉取时先检查所有来源的本地缓存并复用任意可用缓存；否则按 `FLASHCLI_WEIGHTS_SOURCE` / 国内镜像开关选择来源下载。extra weights 默认在选中主 store 的 `extra/<key>/` 下。

若 manifest 声明 `runtime_cache.capacity_bytes`（仅 v4，见发布标准 §3.4.3），host 还会创建 `~/.flashcli/models/derived/<bundle-cache-key>/` 并注入为 `FLASHCLI_CACHE_DIR` / `{cache_dir}`（以及 `FLASHCLI_CACHE_CAPACITY_BYTES`）。bundle 拥有内部布局与预处理；host 只统计大小、在准入时按剩余预算检查空闲空间、将超容量报告为警告，并通过模型 clean / `bundle clean --all` 或定向 `bundle clean --runtime-cache`（API `parts: ["runtime_cache"]`）删除；`bundle clean --orphans` 也会在 marker 消失后清理它，共享缓存 clean 不会删除它。

## 终端用户运行时流程

1. 解析 REF → 若为本地目录则用 `local_root`；否则 `bundle.repo`（或已 sync 的 marker）
2. FlashHub manifest → 本机 **preflight** env key
3. 下载 manifest、公共文件，以及 **仅** 选中 environment 声明的 runtime 目录
4. `kind=python`：创建 bundle venv（`python_abi`、manifest 中的 torch）。native kind 跳过 venv。
5. `kind=python`：在 bundle venv 内 **re-exec** infer（Windows：`venv\Scripts\python.exe`）— [architecture.zh-CN.md](architecture.zh-CN.md)。`native-exec`/`native-abi`：Linux 上 host 直接 spawn / `dlopen` bundle backend；Windows native lane 暂缓并 fail closed。
6. **主机**（推理前）：确保 `weights` + `extra_weights` + `post_pull`。主机在**传输前**把远端预期文件集写入 `<weights_dir>/.flashcli_download.json`，中断后按预期集续传；完整清单可离线接受；`flashcli pull` 会重新列远端并重写清单。7. **bundle**：仅解析本地 checkpoint（`HF_HUB_OFFLINE=1`）；运行 `entry`（或原生 backend）

`flashcli pull <ref>` 执行步骤 1–6，不进入推理。首次 `flashcli run` / `serve` 在 cache 为空时也会自动执行 1–6。

`flashcli bundle sync <ref>` 预拉 FlashHub 目录树并准备运行时（不含权重）。

**环境与权重来源**（`flashcli models show <ref>`）：host 从 `flashcli-bundle.json` 中精确 environment 或 fallback 选择；weights 的 `source`/`repo`/`revision` 来自同一 manifest。多个 environment 可共享一个 runtime 目录。

## 执行 backend（`entry.kind`）

bundle 的 `entry` 决定 flashcli 如何调用推理。无论哪种，用户命令都不变：

| `entry.kind` | backend |
|--------------|---------|
| `python`（默认） | bundle venv re-exec → `python -m flashcli_bundle.infer` |
| `native-exec` | host 启动 bundle 可执行文件（NDJSON stdio / HTTP；仅 Linux，Windows fail closed） |
| `native-abi` | host `dlopen` 一个 `frt_model_runtime_v1` `.so` 并在进程内驱动（仅 Linux，Windows fail closed） |

没有 `entry.kind` 的 bundle 行为完全不变。完整契约见 [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md)。

## 快速校验

```bash
flashcli models list          # 缓存 bundle ref + 运行时缓存/运行时/权重占用
flashcli models show <ref>    # 路径、运行时缓存大小/容量/状态
flashcli du                   # bundles/models/runtimes/cache 唯一分配占用 + runtime_cache 汇总
flashcli bundle clean <ref> --runtime-cache   # 只删除该 ref 的派生运行时缓存
flashcli bundle validate /path/to/bundle
flashcli run <ref> --help
```
