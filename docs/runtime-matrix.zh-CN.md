# Runtime 发布矩阵

<p align="right"><a href="runtime-matrix.md">English</a> · <strong>简体中文</strong></p>

> **内部维护者文档** — 仅从 [CONTRIBUTING.md](../CONTRIBUTING.md) 索引；不在对外 README / `docs/README` 中列出。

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

OS / arch：**linux-x86_64**。配置见 `bundles/<name>/release-matrix.env`。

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
    sm89-cu130-linux-x86_64-py312/
      ...
```

运行时 flashcli 直接从选中 environment 声明的 runtime 目录加载 `.so`（示例使用 `runtime/<runtime-dir>/`）。

每个已发布 bundle 由 **FlashHub ref**（`flashcli-bundle/<name>:<version>`）固定 — 见 [model_bundle_standard.zh-CN.md](model_bundle_standard.zh-CN.md)。

### Native `.so` 命名（构建阶段）

```text
{模块}-{FlashRT_ABI}-{build_tag}.so
```

示例：`flash_rt_kernels-abc1234-sm89-cu124-linux-x86_64-py312.so`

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

FA2/kernels 按 sm120 构建，使用 per-environment 根目录。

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
bash build.sh --repo-root "$FLASHRT_REPO"
```

## 运行时选择（终端用户）

| 阶段 | 行为 |
|------|------|
| `flashcli bundle sync` | FlashHub API → manifest → preflight → 下载公共文件 + 本 env 声明的 runtime 目录 |
| `flashcli run` | bundle venv 装 torch → 从声明的 runtime 目录加载 `.so` → 权重 → `entry` |

本机环境键示例：NVIDIA `sm120-cu130-linux-x86_64-py312`；AMD `gfx1151-rocm102-linux-x86_64-py312`（`rocm{major}{minor}`，不带小数点，minor 为一位）。env key 固定尾部为 `-{os}-{arch}-py{PY}`。host 在原生 Linux 通过 `amd-smi`/`rocminfo` 检测 AMD；AMD WSL 暂不支持。新 bundle 使用精确 cell 或 `match: {vendor: amd, gfx, rocm}`，不要再用 `vendor: cpu` 的旧 workaround。调试新平台仍可设 `FLASHCLI_RUNTIME_ENV_KEY` 强制选中 manifest cell。ROCm minor >= 10 无法在 key 中无歧义编码（例如 6.11 与 61.1 都是 `611`）；届时请显式声明 cell，并在 `python_dependencies.torch.index` 使用带小数点的索引（如 `rocm6.11`）。

打包辅助：`flashcli doctor --json --python-abi <abi>` 会输出检测到的 `vendor`/`accel`/`runtime_tag` 和精确的 `env_key`（例如 `gfx1151-rocm102-linux-x86_64-py312`）。用它作为 runtime cell key，保证构建机与运行机一致。`pack_bundle.sh --env-key-from-host`（以及 `release_bundle.sh --env-key-from-host`）会用 bundle 的 `python_abi` 调用同一命令；`flashcli` 不在 `PATH` 时设置 `FLASHCLI_BIN`。

查看匹配：`flashcli models show flashcli-bundle/pi05_libero:1.0.6`

**不要**用与 manifest `python_abi` 不一致的系统 Python 跑 bundle（会在 venv / preflight 阶段失败）。

## 本地调试（不经过 FlashHub）

```bash
flashcli run bundles/pi05_libero \
  --image /path/to.jpg
```

本地 dev 树需在 `environments` 声明的 runtime 目录下有 `.so`（示例使用 `runtime/<runtime-dir>/`；`build.sh` 先产出到 `lib/`，再 staging 到该目录；见各 bundle `BUILD.md`）。

---
