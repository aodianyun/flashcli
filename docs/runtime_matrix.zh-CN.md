# Runtime 发布矩阵

[English](runtime_matrix.md) · **简体中文**

> **内部维护者文档** — 从 [CONTRIBUTING.md](../CONTRIBUTING.md) 和 [docs/README.zh-CN.md](README.zh-CN.md) 索引。

维护者如何构建 **多 CUDA / SM 环境** 的原生制品，并通过 **FlashHub** 发布。

## 矩阵概览

| Bundle | SM | CUDA 线 | Python ABI | Native 模块 |
|--------|-----|---------|------------|-------------|
| `pi05_libero` | **120** | **仅 cu130** | **3.12**（`python_abi: 312`） | `flash_rt_kernels`, `flash_rt_fa2` |
| `qwen3_vl_8b_nvfp4` | **120** | **仅 cu130** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4`, `flash_rt_qwen3_vl_kernels` |
| `groot_n16` | **120** | **仅 cu130** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2` |
| `higgs_audio` | **120** | **仅 cu130** | **3.10** | `flash_rt_kernels`, `flash_rt_fa2` |
| `wan22` | **120** | **仅 cu130** | **3.10** | `flash_rt_kernels` |
| `qwen3_8b_nvfp4` | **120** | **仅 cu130** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4` |
| `qwen36_27b_nvfp4` | **120** | **仅 cu130** | **3.12** | `flash_rt_kernels`, `flash_rt_fa2`, `flash_rt_fp4` |
| `pi05_libero_nexus` | **120** | **仅 cu130** | **无** | `runtime/<dir>/substrate/` C 库（native-abi） |

| `groot_n17` | **120** | **仅 cu130** | **3.10**（Isaac-GR00T） | `flash_rt_kernels`, `flash_rt_fa2` |

OS / arch：**linux-x86_64**。配置见 `bundles/<name>/release-matrix.env`。现有 bundle 仍保持 Linux-only。共享打包工具支持 Windows Python cell（OS 段 `windows`、`.pyd` 制品，例如 `sm120-cu130-windows-x86_64-py312`），需在 Windows 上用 MSVC/clang-cl 构建；本交付不计划仓库内专用 Windows bundle 示例/MSVC 构建流程，共享辅助脚本接受 Windows cell。

### AMD（ROCm）单元

AMD cell 使用 `gfx{arch}-rocm{major}{minor}-{os}-{arch}-py{PY}` 格式（例如 `gfx1151-rocm102-linux-x86_64-py312`；ROCm tag 不带小数点）。Linux AMD 原生检测使用 `amd-smi`/`rocminfo`；暂不支持 AMD WSL。新 bundle 应声明精确的 cell，或使用带 `vendor: amd`、`gfx`、`rocm` 的 fallback `match`。旧的 `match.vendor: cpu` 变通仅用于遗留场景，不得用于新 bundle。ROCm tag 使用**个位数 minor**（`102` 表示 ROCm 10.2）。minor >= 10 时无法在 key 中无歧义编码；此时请固定带小数点的 `python_dependencies.torch.index`（例如 `rocm6.11`）并显式声明 cell。

打包辅助：`flashcli doctor --json --python-abi <abi>` 会输出检测到的 `vendor`/`accel`/`runtime_tag` 和精确的 `env_key`（例如 `gfx1151-rocm102-linux-x86_64-py312`）。构建和运行时统一使用该字符串作为 runtime cell key。`pack_bundle.sh --env-key-from-host`（以及 `release_bundle.sh --env-key-from-host`）会用 bundle 的 `python_abi` 调用同一个命令；`flashcli` 不在 `PATH` 时设置 `FLASHCLI_BIN`。

### Intel 单元

Intel cell 遵循 [accelerator_runtime_standard.zh-CN.md](accelerator_runtime_standard.zh-CN.md)：`<arch>-<runtime>-{os}-{arch}-py{PY}`，例如 `xelp-ze-windows-x86_64-py312`、`xelpg-ze-windows-x86_64-py312`、`xe3-sycl-linux-x86_64-py312`。架构与运行时 token 来自集中注册表（`xelp`、`xelpg`、`xehpg`、`xehpc`、`xe2lpg`、`xe2hpg`、`xe3`；`ze`、`sycl`）。GPU 探测支持 Windows 原生（DXGI + Level Zero + WDDM 计数器）与 Windows+WSL（Linux `/dev/dxg` + DXCore/D3DKMT，并独立探测 Level Zero 与 SYCL 能力）；两者保持规范 OS 段，Windows+WSL 使用 `linux`。原生 Linux Intel 仍为后续项，同样保持 `linux` OS 段。跨架构兼容必须通过 `match.accel` 列表显式声明，主机 runtime 能力集合驱动 `match.runtime`/`runtime_min`。

## 发布目录布局（`dist/`）

构建完成后 `pack_bundle.sh` 产出：

```text
dist/
  flashcli-bundle.json    # environments: { env_key: { runtime: "<runtime-dir>" } }
  run.py, flash_rt/, ...
  runtime/                 # 常见根布局；manifest 路径任意
    sm89-cu124-linux-x86_64-py312/
      flash_rt_kernels-...-py312.so
      flash_rt_fa2-...-py312.so
    ...
```

运行时 flashcli 直接从选中 environment 声明的 runtime 目录加载 `.so`/`.pyd`（示例使用 `runtime/<runtime-dir>/`）。

每个已发布 bundle 由 **FlashHub ref**（`flashcli-bundle/<name>:<version>`）固定 — 见 [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

### Native `.so`/`.pyd` 约定与运行时加载

```text
{模块}-{FlashRT_ABI}-{build_tag}.so      # linux/macos
{模块}-{FlashRT_ABI}-{build_tag}.pyd     # windows
```

上面的格式是推荐的构建标识约定，而不是运行时文件名白名单。选中的 runtime 目录按扩展名扫描（Unix 为 `*.so`，Windows 为 `*.pyd`）；Python 导入名取文件名去掉扩展名后第一个 `.` 或 `-` 之前的前导标识符，因此 `flash_rt_kernels.cp312-win_amd64.pyd` 等 CPython ABI 标记名称同样有效；逻辑导入名仍须以 `flash_rt` 开头（native-only 辅助库放在 `substrate/`）。见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §5.3。

### FlashHub 发布

1. `bash scripts/release_bundle.sh --bundle <name> --clean`（当前环境；完整矩阵加 `--matrix`）
2. 上传 `dist/` 整棵树到 FlashHub
3. 告知用户固定新 ref（如在文档中更新 `flashcli-bundle/pi05_libero:1.0.6`）

示例 repo URL：

```text
https://flashhub-api.aodianyun.com/api/v1/repos/flashcli-bundle/pi05_libero:1.0.6
```

## pi05_libero

**GPU**：SM120（Blackwell）。**CUDA**：仅 cu130。

Host key：`sm120-cu130-linux-x86_64-py312`。检查：`flashcli models show flashcli-bundle/pi05_libero:1.0.6`。

上传 `dist/` 到 FlashHub；用户固定 `flashcli-bundle/pi05_libero:<version>`。

## 矩阵构建（通用脚本）

| 脚本 | 作用 |
|------|------|
| `scripts/release_bundle.sh` | **推荐**：默认只构建当前宿主环境；`--matrix` 走完整 Docker/多 CUDA 矩阵 |
| `scripts/build_release_matrix.sh` | 显式宿主机矩阵循环 |
| `scripts/pack_bundle.sh` | 默认打包当前 env；`--all-envs` / `--verify-matrix` 做完整矩阵 |

**推荐一键发布（当前环境）：**

```bash
cd flashcli
bash scripts/release_bundle.sh --bundle pi05_libero --clean
```

**完整矩阵（显式 opt-in）：**

```bash
bash scripts/release_bundle.sh --bundle pi05_libero --matrix --clean
```

**本地单环境开发：**

```bash
cd bundles/pi05_libero
bash build.sh --repo-root /path/to/FlashRT
```

## 运行时选择（终端用户）

| 阶段 | 行为 |
|------|------|
| `flashcli bundle sync` | FlashHub API → manifest → preflight → 下载公共文件 + 本 env 声明的 runtime 目录 |
| `flashcli run` | bundle venv 装 torch → 从声明的 runtime 目录加载 `.so`/`.pyd` → 权重 → `entry` |

不要使用与 manifest `python_abi` 不匹配的系统 Python。

## 本地调试（不经过 FlashHub）

```bash
flashcli run bundles/pi05_libero \
  --image /path/to.jpg
```

本地 dev 树需在 `environments` 声明的 runtime 目录下有 `.so`/`.pyd`（示例使用 `runtime/<runtime-dir>/`；`build.sh` 先产出到 `lib/`，再 staging 到该目录；见各 bundle `BUILD.md`）。

---
