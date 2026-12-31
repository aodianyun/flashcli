# 环境变量

[English](environment.md) · **简体中文**

flashcli（Go host）读取以下变量用于缓存路径、FlashHub、GPU/原生预检、权重下载、bundle venv 与 serve。未列出的变量**无效**。布尔开关：`1`、`true`、`yes`、`on`（大小写不敏感）。

## 路径与 FlashHub

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_HOME` | `~/.flashcli`（独立安装标记或服务显式覆盖） | 数据根（`runtimes/`、`models/`、`bundles/`、`src/`、`cache/`、`tools/`、`python/`、`flashserver/`、`logs/`、`install.env`、`mirror.env`）。Windows 独立 CLI 默认安装根目录为 `%LOCALAPPDATA%\flashcli`，安装标记记录数据 home；FlashServer 服务显式设置它。 |
| `FLASHCLI_CLONE_DIR` | `$FLASHCLI_HOME/src` | `install.sh --from-source` 的源码 checkout（构建输入，不是运行数据）。 |
| `FLASHCLI_SOURCE_DIR` | 未设置 | `--from-source` 使用的已有 checkout；覆盖 `FLASHCLI_CLONE_DIR`。 |
| `FLASHCLI_SOURCE_UPDATE` | auto | 构建前更新已有 checkout（`1`/`0`）；显式 `--source-dir` 默认 `0`。 |
| `FLASHCLI_RUNTIMES_DIR` | `$FLASHCLI_HOME/runtimes` | bundle venv 与 `.runtime.json` marker。 |
| `FLASHCLI_BUNDLES_DIR` | `$FLASHCLI_HOME/bundles` | 同步后的 bundle 树与 `.flashcli_bundle.json` marker（`<dir>/<name>/<version>`，所有 environments 共享）。 |
| `FLASHCLI_MODELS_DIR` | `$FLASHCLI_HOME/models` | v4 权重 store（`<dir>/store/<source>/<repo>@<revision>-<hash>/`；extra weights 默认 `extra/<key>/`），含主机预期集 `.flashcli_download.json` 与 `.flashcli_download.incomplete` 标记。 |
| `FLASHCLI_FLASHHUB_API` | `https://flashhub-api.aodianyun.com/api/v1/repos` | 模型/bundle 解析使用的 FlashHub API 基址；浏览 [flashhub.top](https://flashhub.top)。 |
| `FLASHCLI_FLASHHUB_WEB_API` | `https://flashhub-api.aodianyun.com/api/v1` | FlashHub web API 基址，用于目录/设备/模型解析（`/models`、`/devices`、`/tags`）。只覆盖 `FLASHCLI_FLASHHUB_API` 时，会去掉 `/repos` 自动推导。 |
| `FLASHCLI_DEVICE_ID` | 未设置 | 可选的内部 FlashHub device_id 最终覆盖值（校验格式；不持久化，公开 API 不暴露）。未设置时 flashserver 使用持久化本地身份文件（Windows 为 `%LOCALAPPDATA%\flashcli-desktop\device-id`，其他平台为 `$FLASHCLI_HOME/flashserver/device-id`）；只有 `flashserver-setup refresh-device-id --yes` 可能更新它，且仅在当前环境派生的 ID 与已存储 ID 不同时更新。 |
| `FLASHCLI_WINDOWS_FLAVOR_PROBE` | `1` | 仅用于隔离的 E2E：设为 `0` 时忽略机器注册表中的 FlashServer 形态记录（此时 `LOCALAPPDATA`/`FLASHCLI_HOME` 指向临时目录）。 |
| `FLASHCLI_HARDWARE_VENDOR` / `_MODEL` / `_SERIAL` | 未设置 | 设备上报的可选原始 DMI 覆盖值。Windows 管理的 WSL 由 setup 注入 Windows 主机值；直连 WSL/Linux 读取 `/sys/class/dmi/id`。公开 API 不暴露。 |
| `FLASHCLI_LICENSE_CODE` | 未设置 | 设备上报中可选的回退 FlashHub License 码。运行时 `PATCH /api/v1/settings` 覆盖（桌面设置）或已配置的 flashserver `license_code`（来自 `--license-code` 或 setup `--license-code`）优先。不会出现在推理请求中；只有仅 loopback 的设备诊断接口会返回完整上报载荷（settings API 只返回掩码尾号）。 |
| `FLASHCLI_GO_RELEASE_BASE` | 未设置 | `install.sh` 与 `flashcli upgrade` 的 release 资产根地址（用于本地镜像或验收 HTTP 服务），需包含 `v<version>/<asset>` 与 `v<version>/sha256sums.txt`。 |
| `FLASHCLI_WSL_DISTRO` | 未设置 → `D:\WSL` 下共享专用 `flashserver_test_ubuntu24` | 所有 `--with-wsl` profile 共用的专用 WSL 测试环境。`test_env_prepare.py --with-wsl` 创建或复用它，`test.py` 只使用并保留；只有显式 `test_env_prepare.py --with-wsl --clean` 才删除。绝不选择宿主运行时发行版。 |
| `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO` | 未设置 → 共享专用 Ubuntu 22.04 测试环境 | Linux 打包和安装 smoke 使用的 Ubuntu 22.04 环境。`test_env_check.py` 校验 `VERSION_ID=22.04`；profile 持续复用到显式 `test_env_prepare.py --with-wsl --clean`，绝不使用日常发行版。 |
| `FLASHCLI_WSL_USER` | `root` | 委派 Linux 运行时使用的 WSL 用户。强制安装 smoke 需要 root 权限；自定义用户必须能够安装软件包并管理 `flashserver`。 |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_VM` | 未设置 → `dist/cache/test-harness.json` 中保存的选择 | Windows `install_smoke`/`release` 变体要求的本地 clean Hyper-V VM 名（例如 `FLASHTEST-VHD`）。`test_env_prepare.py` 会校验显式值，或自动发现唯一拥有两个 clean checkpoint 的本地 VM，并保存到 `dist/cache/test-harness.json`；`--windows-install-smoke-vm NAME` 可显式指定。`test_env_check.py`、`test.py` 及后续 shell 会自动读取已保存选择；非管理员探测使用只读 `hyperv-vm-status` / `hyperv-vm-discover` broker workflow。 |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT` | `clean-no-wsl-v3` | 原生 Windows 安装器与独立 CLI clean-VM smoke 使用的无 WSL checkpoint。 |
| `FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT` | `wsl-ready-logon` | WSL Windows 安装器 clean-VM smoke 使用的 WSL-ready checkpoint。 |
| `FLASHCLI_RELEASE_CACHE` | 未设置 → `<checkout>/dist/release-cache` | 发布会话/快照缓存根；默认位于 checkout 的 `dist/` 下，仓库位于非系统盘时大体积物化树不会占用 Windows 系统盘。 |
| `FLASHCLI_TEST_TMP` | 未设置 → checkout 旁的 `<checkout>-test-tmp` | Windows 测试临时根目录；`test.py`/pytest 子进程还会默认把 `GOCACHE` 与 `UV_CACHE_DIR` 放在 checkout 的 `dist/cache/` 下，除非显式配置。把临时目录放在仓库树外，可保证从临时目录向上查找的测试与 checkout 隔离。正式物化运行会传递 `FLASHCLI_WORKSPACE_ROOT`（原始 checkout），使内部子进程仍解析到同一套 workspace 锚定的临时/缓存/配置根，而不是临时的物化树。 |

`FLASHCLI_WSL_*` 变量由 Windows 测试 runner（`scripts/test.py`）读取，Go host 不读取。

测试专用变量见 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) §5/§9 与 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) §3。常用：`FLASHCLI_TEST_WSL_ROOT`（可复用缓存根，默认 `D:/WSL`）、`FLASHCLI_TEST_WSL_SOURCE`（`auto|clone|rootfs`）、`FLASHCLI_TEST_WSL_CREATE`、`FLASHCLI_TEST_WSL_RESET`、`FLASHCLI_TEST_WSL_ROOTFS`、`FLASHCLI_TEST_WSL_ROOTFS_SHA256`、`FLASHCLI_TEST_WSL_PACKAGE_DISTRO`、`FLASHCLI_TEST_WSL_INSTALLER_DISTRO`、`FLASHCLI_ACCEPTANCE_HOME`（可复用缓存根，默认 `dist/cache/acceptance`）、`FLASHCLI_TEST_TMP`（Windows 临时根，默认 checkout 旁的 `<checkout>-test-tmp`）、`FLASHCLI_RELEASE_CACHE`（默认 `dist/release-cache`）、`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM`（本地 clean Hyper-V VM）、`FLASHCLI_WINDOWS_INSTALL_SMOKE_NATIVE_CHECKPOINT`（默认 `clean-no-wsl-v3`）、`FLASHCLI_WINDOWS_INSTALL_SMOKE_CHECKPOINT`（默认 `wsl-ready-logon`）、`FLASHCLI_SCHEDULER_HOME`（真实 GPU 调度验收 home，默认 `<FLASHCLI_ACCEPTANCE_HOME>/scheduler`；位于 WSL `/mnt` 下的仓库默认使用发行版 ext4 内的 `~/.flashcli/scheduler-acceptance`，并转发进 WSL gate 运行）、`FLASHCLI_ALLOW_HOST_WSL`、`FLASHCLI_ALLOW_HOST_INSTALL_SMOKE`、`FLASHCLI_ALLOW_HOST_DESKTOP`、`FLASHCLI_DISPOSABLE_HOST`、`FLASHCLI_TEST_HEARTBEAT_S`。大体积固定资源（权重、准备好的 bundle/模型、工具链、rootfs/黄金镜像）可预置在缓存根中。测试自有可变状态按需要隔离和清理；共享 venv/WSL 环境在成功或失败后保留，只有显式 `test_env_prepare.py --clean` 才删除。`FLASHCLI_ALLOW_HOST_*` 覆盖是显式且可审计的非干净证据 waiver，绝不能作为 release 证据。`FLASHCLI_DISPOSABLE_HOST=1` 显式标记用于 Linux install smoke 的专用主机/VM/容器。Linux **安装包构建和安装 smoke** 必须在专用一次性 Ubuntu 22.04 发行版/VM 中进行；为 `install_smoke` 设置 `FLASHCLI_LINUX_PACKAGE_WSL_DISTRO`（或 `FLASHCLI_TEST_WSL_PACKAGE_DISTRO`，校验 Ubuntu 22.04），或在一次性 Linux 22.04 主机/快照上运行。

Desktop 测试目标变量：`FLASHCLI_DESKTOP_WSL_DISTRO`（专用一次性 daemon 发行版）和 `FLASHCLI_DESKTOP_WSL_HOME`（该发行版内 daemon 的一次性 home/缓存副本）是 `desktop` profile 与手工 UI 脚本的必需项；`FLASHCLI_ALLOW_HOST_DESKTOP=1` 是显式的非干净证据覆盖。

`~/.flashcli` 是默认的独立安装根目录：二进制位于 `<install-root>/bin/flashcli`（由受管理的 PATH 符号链接指向），数据 home 默认与根目录相同，也可用 `--home` 单独指定。安装标记会记录这两个路径；`--from-source` 的源码默认在 `~/.flashcli/src`。

## GPU / 原生预检

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_NVML_LIB` | 自动 | 覆盖 Unix 进程内 GPU 探测使用的 NVML 库路径（`libnvidia-ml.so.1`）。未设置时按平台搜索路径查找；NVML 不可用时回退到 `nvidia-smi`。原生 Windows 构建使用 `nvidia-smi` 回退，不在进程内加载 NVML。 |
| `FLASHCLI_CUDA_TAG` | 自动 | 覆盖检测到的 CUDA tag（`124`/`128`/`130`），用于 env key 匹配与 torch index。 |
| `FLASHCLI_ROCM_TAG` | 自动 | 覆盖检测到的 AMD ROCm tag（`63`/`102`/...），用于 env key 匹配与 torch index。 |
| `FLASHCLI_RUNTIME_ENV_KEY` | 自动 | 强制选中 runtime 目录（如 `sm120-cu130-linux-x86_64-py312`、`gfx1151-rocm102-linux-x86_64-py312`）。Go `run`/`serve` 会把解析结果注入 `flashcli_bundle.infer` 子进程，作为权威 runtime cell。 |
| `FLASHCLI_RUNTIME_CUDA_TAG` | 自动（内部） | 宿主选中 runtime cell 的权威 CUDA tag（`124`/`128`/`130`）。Go `run`/`serve` 对 CUDA cell（包括名字里没有 tag 语法的 v4 符号回退 key）注入该值；infer 用它选择 torch wheel index 并准备 CUDA userland。通常由宿主管理；直接执行 `python -m flashcli_bundle.infer` 且所选 CUDA cell 的 key 不带 tag 语法时，必须显式设置。 |
| `FLASHCLI_TORCH_INDEX` | 自动 | 覆盖 torch wheel index 名（`cu124`/`cu128`/`rocm10.2`）。 |
| `FLASHCLI_SKIP_CUDA_USERLAND` | `0` | 跳过 `libcublas`/`libcudart` 探测/安装。 |
| `FLASHCLI_SKIP_NATIVE_HOST_ABI` | `0` | 跳过针对所选 ELF `.so` 的 glibc/libstdc++（`GLIBC_`/`GLIBCXX_`）门禁；Windows 跳过 ELF 检查，`.pyd` 不是 ELF。 |
| `FLASHCLI_SKIP_PREFLIGHT` | `0` | 跳过 env key + native cell + host ABI + CUDA/ROCm 预检（仅调试）。 |
| `FLASHCLI_WEB_DIR` | 未设置 | `flashserver` 控制台从该目录读取静态资源，替代内嵌副本（开发/定制）；`/console/` 的资源从其 `console/` 子目录读取。 |
| `FLASHCLI_AUTO_INSTALL_SYSTEM` | `auto` | 仅 root 下安装 bundle 声明的系统能力（`c-compiler`、`cxx-compiler`、`python-headers`）；`never` 禁用。 |

`run`/`serve`/`pull`/`bundle sync` 会把本机加速器与 manifest `runtime` 匹配、校验所选 cell 的原生扩展文件（Unix 为 `.so`，Windows 为 `.pyd`）、在 Unix 上检查 host glibc/libstdc++，并确保 CUDA userland（Unix 为 `libcublas`/`libcudart`；Windows 则从 runtime cell、`torch/lib`、`nvidia/*/bin`（含 `nvidia/cu13/bin/x86_64` 等架构子目录）或 `CUDA_PATH\bin` 查找并注册 `cudart64_*`/`cublas64_*` DLL）。AMD 只在原生 Linux 上通过 `amd-smi`/`rocminfo` 检测；AMD WSL 与 Windows AMD 暂不支持。Windows+WSL 下 Intel GPU 在客户机内通过 `/dev/dxg` + DXCore/D3DKMT 读取；FlashServer 专用 WSL 的安装/修复/升级会从 Intel Ubuntu 仓库预置并验证 Intel GPU compute 与 SYCL 运行时，`doctor` 报告桥接/Level Zero/SYCL 健康状态。`doctor --json` 会输出检测到的 `vendor`/`accel`/`runtime_tag` 和最终的 `env_key`，Windows 上还会解析 `py -3.x`。Windows `native-abi`/`native-exec` 暂缓并 fail closed。

native bundle 的 host ABI 检查在进程内解析 ELF `.gnu.version_r` 段，不依赖 `readelf`/`objdump`/`binutils`，ABI 检查本身不会执行 `apt-get`（因此时钟漂移或受限的软件源不会阻塞 preload）。`FLASHCLI_AUTO_INSTALL_SYSTEM` 仍只控制 bundle 声明的构建能力（例如 C/C++ 编译器）的安装。

## 权重下载

Hugging Face：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `HF_ENDPOINT` | 官方 Hub | Hub 端点（如 `https://hf-mirror.com`）。设置后只用该端点。 |
| `HF_TOKEN` / `HUGGING_FACE_HUB_TOKEN` | 无 | gated repo 令牌。 |
| `FLASHCLI_PREFER_HF_MIRROR` | `0` | 先试 `hf-mirror.com`。 |
| `FLASHCLI_NO_MIRROR` | `0` | 关闭镜像回退。 |
| `FLASHCLI_SKIP_HF_PROBE` | `0` | 不做可达性探测，直接试官方 Hub。 |
| `FLASHCLI_HF_RETRY_DELAY` | `5` | 重试基础间隔（秒，最多 60s）。 |

ModelScope：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `MODELSCOPE_ENDPOINT` | 官方 | ModelScope API 端点（manifest `weights.endpoint` 优先）。 |
| `MODELSCOPE_API_TOKEN` | 无 | gated 模型令牌。 |

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_SKIP_WEIGHTS` | `0` | 跳过权重下载/校验（调试；需已有缓存 checkpoint）。 |
| `FLASHCLI_WEIGHTS_SOURCE` | `auto` | 多来源权重 block（声明 `alternates`）的下载来源：`auto`、`huggingface` 或 `modelscope`。`auto` 跟随 `mirror.Enabled()`（开启优先 `modelscope`，关闭优先 `huggingface`）；显式值必须匹配该 block 已声明的来源之一。单来源 block 始终使用其唯一来源。不会跨来源自动回退。 |
| `FLASHCLI_WEIGHTS_DOWNLOAD_RETRIES` | `3` | Hugging Face 与 ModelScope 下载共用的重试次数（可续传）；替代 `FLASHCLI_HF_DOWNLOAD_RETRIES` / `FLASHCLI_MS_DOWNLOAD_RETRIES`。 |

所有来源：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_DOWNLOAD_CONNECTIONS` | `16` | 每个大文件的并发 TCP 连接数（`1`–`64`）。大文件会分片，使用 HTTP/1.1 保证每片独立连接。 |
| `FLASHCLI_DOWNLOAD_CHUNK_MIB` | `4` | 大文件的分片大小；每片单独写 part 文件，便于续传。 |
| `FLASHCLI_DOWNLOAD_PARALLEL_MIN_MIB` | `32` | 达到该大小的文件使用多连接分片下载；更小的文件保持单流。 |
| `FLASHCLI_DOWNLOAD_STALL_SECONDS` | `90` | 连续无字节超过该秒数则中止；`0` 关闭 stall watchdog。 |
| `FLASHCLI_DOWNLOAD_ACCELERATOR` | `auto` | `auto`/`m314dl` 时对大文件使用可选的 m314dl 加速；`off`/`native` 强制使用内置下载器。 |
| `FLASHCLI_DOWNLOAD_ACCEL_MIN_MIB` | `33` | 可使用加速器的最小文件（保持在 m314dl 的 32 MiB 文件/清单嗅探阈值之上）。 |

### 下载加速器（m314dl）

大文件可通过 [m314dl](https://github.com/m314dev/m314dl)（MIT）下载：它的 4 MiB 自适应分片和 4–64 路 Range 连接在部分 CDN 上比固定 worker 池更快。它是可选组件，不是必需依赖：

```text
FLASHCLI_M314DL_BIN
→ PATH 中的 m314dl
→ ~/.flashcli/tools/m314dl/<version>/m314dl
→ 按需下载：国内镜像开启时 Gitee 镜像 → 上游 GitHub；
  未开启时 GitHub → Gitee 镜像
→ 内置下载器
```

host 会在 loopback 端口上启动 `m314dl -rpc`（随机 token），每个文件提交一个 job（`POST /add`），轮询 `GET /jobs` 获取进度，失败时从 `GET /jobs/{id}` 读取完整日志，取消时停止 job。输出仍写入惯用的 `.incomplete` 文件，因此取消后可用 m314dl 续传，m314dl 失败后可用内置下载器续传。任何失败都按文件回退到内置下载器。

m314dl **不会随 flashcli 发布**。按需下载固定版本，用 `go/internal/m314dl/m314dl.go` 内置的 SHA-256 校验（未知版本使用 release 的 `checksums.txt`），安装后离线可用。维护者用 `bash scripts/mirror_m314dl.sh --upload` 把版本镜像到 Gitee（独立仓库 `aodiansoft/flashcli-tools` 的 `tools-m314dl-v<version>` tag）。

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_M314DL_BIN` | 无 | 显式指定 m314dl；跳过解析和下载。 |
| `FLASHCLI_M314DL_VERSION` | `0.3.19` | 未安装时按需下载的版本。 |
| `FLASHCLI_M314DL_BASE` | 随镜像开关（Gitee↔GitHub） | 逗号分隔的 release 基地址，排在默认顺序之前；每个地址需提供对应平台压缩包和 `checksums.txt`。 |
| `FLASHCLI_M314DL_SHA256` | 内置 | 覆盖当前平台压缩包的期望 SHA-256。 |
| `FLASHCLI_M314DL_AUTO_INSTALL` | `1` | 设为 `0` 时只解析，不下载 m314dl。 |

## Bundle venv 与 Python

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_BUNDLE_PIP_SPEC` | — | 装进 bundle venv 的 `flashcli-bundle[infer]` pip spec。安装包写的是内置 `flashcli_bundle-<version>-py3-none-any.whl[infer]`；也支持本地 `…/flashcli-bundle[infer]` 源码目录（该目录必须可写：pip/uv 会在原地构建）。优先级最高。 |
| `FLASHCLI_INSTALL_REPO` / `FLASHCLI_INSTALL_REF` | 来自 `<数据 home>/install.env`（默认 `~/.flashcli/install.env`；Windows 独立安装由标记选择） | 发布安装时 `flashcli-bundle[infer]` 的 git 回退来源；发布安装会把 ref 固定到发布 tag（`v<version>`），升级后任意 `flashcli` 命令都会重新固定；源码构建改写 `FLASHCLI_BUNDLE_PIP_SPEC`。 |
| `FLASHCLI_INSTALL_COMMIT` | 来自 `<数据 home>/install.env` | 源码构建 commit（诊断用，不参与解析）。 |
| `FLASHCLI_BASE_PYTHON` | 自动 | bundle venv 的基础解释器。 |
| `FLASHCLI_PYTHON` | 自动 | `bundle validate` 的 serve 静态 AST 检查使用的解释器；回退 `python3` / `python` / `py`。 |
| `FLASHCLI_PY<abi>_BIN` | 自动 | 固定某 `python_abi` 的解释器（如 `FLASHCLI_PY312_BIN`、`FLASHCLI_PY310_BIN`）。 |
| `FLASHCLI_FORCE_VENV` | `0` | 重建 bundle venv。 |
| `FLASHCLI_SKIP_VENV_SETUP` | `0` | 跳过 venv 创建/安装（调试；用已有 venv）。 |
| `PIP_INDEX_URL` / `PIP_TRUSTED_HOST` | — | 装入 bundle venv（torch/依赖）时使用的 pip 索引。 |

uv 安装器（Python bundle venv；uv **不随包发布**，按需供给）：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_VENV_BACKEND` | `uv` | `uv`（必需）、`pip`（已弃用的逃生口）或 `auto`（有 uv 用 uv，否则 pip）。 |
| `FLASHCLI_UV_BIN` | — | 显式指定 uv 二进制（最高优先级）。 |
| `FLASHCLI_UV_VERSION` | 索引上的最新稳定版 | 要供给的 uv 版本（索引不可达时先查 GitHub latest release，再退回内置默认版本）。 |
| `FLASHCLI_UV_AUTO_INSTALL` | `1` | 允许从 PyPI 索引供给 uv。`0` 关闭。 |
| `UV_CACHE_DIR` | `$FLASHCLI_HOME/cache/uv` | uv 缓存（与 `runtimes/` 同盘，硬链接共享重层）。 |
| `UV_LINK_MODE` | `hardlink`（Unix） | uv 链接模式；保持硬链接以避免复制 torch/CUDA。Windows 上宿主不强制 `hardlink`（避免跨卷/ACL 失败）。 |
| `UV_INDEX_URL` | `PIP_INDEX_URL` | uv 使用的 PyPI 索引（未设时取 `PIP_INDEX_URL`）。 |

供给优先使用配置的 PyPI 索引（wheel：Linux 为 `manylinux`，Windows 为 `win_amd64`/`win_arm64`），失败回退 GitHub Release 的 tarball（Linux）或 zip（Windows）。已供给的 uv 位于 `$FLASHCLI_HOME/tools/uv/<version>/uv`（Windows 为 `uv.exe`）；`flashcli cache clean` 会删除整个共享缓存组（下载缓存、基础 Python 和已供给的 uv）；`flashcli cache prune` 清理未使用的缓存项。

仓库测试 extra 会在专用测试虚拟环境中安装 uv。验收测试夹具从已准备解释器的脚本目录解析该可执行文件（找不到时回退 PATH），并把它与已准备的 Python 解释器一起显式传给 CLI，使隔离发布运行复用工具链，不再重复下载副本。夹具还会忽略宿主的 `~/.flashcli/mirror.env` 与镜像环境变量，只使用显式进程环境变量（默认 PyPI），使宿主镜像状态无法改变测试结果。发布证据还会把规范化后的 uv 版本写入环境摘要，并由 `release_toolchain.lock.json` 为每个发布角色锁定版本。uv 仍仅用于测试，既不是运行时依赖，也不会随发布资产分发。

Standalone Python 自动供给（当 bundle `python_abi` 缺失）：

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_AUTO_INSTALL_BUNDLE_PYTHON` | `1` | 自动把 python-build-standalone 装到 `$FLASHCLI_HOME/python/`。`0` 关闭。 |
| `FLASHCLI_PYTHON_ROOT` | `$FLASHCLI_HOME/python` | standalone Python 前缀。 |
| `FLASHCLI_PYTHON_ENV` | `$FLASHCLI_HOME/python-runtime.env` | 写入 `FLASHCLI_PY<abi>_BIN=…` 的 env 文件。 |
| `FLASHCLI_PYTHON_MIRROR_BASE` | `https://gitee.com/aodiansoft/flashcli-tools/releases/download/tools-python-standalone-v%s` | Gitee 工具镜像（`%s` 为 python-build-standalone tag）。可指向私有镜像；该地址需在压缩包旁提供带 `sha256` 的 `python-standalone.json`。 |
| `FLASHCLI_PYTHON_STANDALONE_TAG` | `20260602` | python-build-standalone tag。 |
| `FLASHCLI_PYTHON_STANDALONE_GITHUB_API` | `https://api.github.com` | 上游 Release API。 |
| `FLASHCLI_PYTHON_STANDALONE_GITHUB_REPO` | `astral-sh/python-build-standalone` | 上游 Release 仓库。 |

bundle `python_abi` 的解析顺序：`FLASHCLI_PY<abi>_BIN` → `$FLASHCLI_HOME/python/<3.x>/bin`（Windows 为 `$FLASHCLI_HOME/python/<3.x>/python.exe`）→ PATH 中版本匹配的 `python3.12`（Windows 还会解析 `py -3.x` 启动器和 `python.exe`）→ `FLASHCLI_BASE_PYTHON` → 按需安装：国内镜像开启时 **Gitee 工具镜像 → GitHub**，未开启时 **GitHub → Gitee 工具镜像**（均校验 SHA256SUMS）。系统已有精确 minor 版本时不会下载；Ubuntu 24.04 通常可直接满足 `python_abi=312`。

## 行为与升级

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_QUIET` | `0` | 减少 `run`/`serve`/`pull`/`sync` 输出。 |
| `FLASHCLI_VRAM_HEADROOM_MIB` | `512` | flashserver 调度器在 bundle `resources.min_vram_mib` 之上额外预留的空闲显存。未声明 `min_vram_mib` 的 bundle 至少预留 6144 MiB；显式设为 `0` 可关闭预留。配置文件中正数 `vram_headroom_mib` 优先。 |
| `FLASHCLI_GO_RELEASE_API` | GitHub release API；镜像模式开启时为 Gitee | 覆盖 `flashcli upgrade` 使用的 release 元数据 API。 |

## flashserver 与应用辅助

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_BIN` | 未设置（FlashServer 已移除） | 仅遗留 launcher 覆盖项。`flashserver` 现在通过自身内部 `modelserve` 子命令重新执行来启动模型子进程，不再查找 `flashcli` 二进制。 |
| `FLASHCLI_SETUP_PYTHON` | 可用的 `python3` / `python`（或 Windows `py -3`） | 运行应用 `setup.scripts` 的解释器（Python 3.9+）；自动发现会跳过 Windows Store 别名等不可用占位解释器，显式指定不可用值会报错。默认解释器无法运行时设置。 |

## 镜像（国内友好）

`install.sh --mirror` 和 Windows/Linux FlashServer setup 默认写入 `~/.flashcli/mirror.env`；Go host 启动时加载（`mirror.Apply`），因此对 bundle venv 的 pip、HF 权重下载、多来源权重选择（`FLASHCLI_WEIGHTS_SOURCE=auto` 时开启优先 ModelScope、关闭优先 Hugging Face）、GitHub 下载一并生效。桌面开关会重写或删除同一文件。

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `FLASHCLI_USE_MIRROR` | `0` | 强制开启镜像。 |
| `FLASHCLI_NO_MIRROR` | `0` | 强制关闭（优先于 `mirror.env`）。 |
| `PIP_INDEX_URL` | （无） | bundle venv 的 pip 索引；`--mirror` 默认阿里云。 |
| `PIP_TRUSTED_HOST` | （无） | 对应 trusted host。 |
| `HF_ENDPOINT` | （无） | HF 端点；`--mirror` 默认 `https://hf-mirror.com`。 |
| `FLASHCLI_GIT_PROXY` | （无） | GitHub 代理前缀；`--mirror` 默认 `https://gh-proxy.com/`；`0` 关闭。 |
| `FLASHCLI_PREFER_HF_MIRROR` | `0` | 优先 hf-mirror。 |

`~/.flashcli/mirror.env`（`--mirror` 写入）：`FLASHCLI_USE_MIRROR=1`、`PIP_INDEX_URL`、`PIP_TRUSTED_HOST`、`HF_ENDPOINT`、`FLASHCLI_PREFER_HF_MIRROR=1`、`FLASHCLI_GIT_PROXY`。镜像模式下 PyTorch wheel 走 `https://mirror.sjtu.edu.cn/pytorch-wheels/<cu>/`（否则 `download.pytorch.org/whl`）。镜像需提供 PEP 503 索引（项目页如 `/cu128/torch/`）；阿里云 `pytorch-wheels` 是扁平文件列表，不能作为 `pip --index-url` 使用。

安装器参数：`--mirror`/`--gitee`（并用 Gitee 源）、`--pip-mirror NAME`（`tuna|aliyun|tencent|ustc|huawei|pypi`）、`--pip-probe`（PyPI 镜像测速）、`--no-mirror`/`--global`（关闭）、`--github`（GitHub 源）。

## Bundle entry 环境变量（engine / script）

在**bundle venv infer 进程**内、entry 运行前注入。第三方 entry 只应依赖下列名字；其余 `FLASHCLI_*` 为内部值。

### Script 模式（`entry.*.mode: "script"`）

| 变量 | 必填 | 说明 |
|------|------|------|
| `FLASHCLI_CHECKPOINT` | 是 | 主权重目录（绝对路径，已校验）。 |
| `FLASHCLI_BUNDLE_ROOT` | 是 | bundle 根（绝对路径）。 |
| `FLASHCLI_PRESET` | 是 | bundle ref 字符串。 |
| `FLASHCLI_EXTRA_WEIGHT_<KEY>` | 否 | 每个 manifest `extra_weights` key 一个（大写；非字母数字→`_`）。 |
| `FLASHCLI_CACHE_DIR` | 否 | 派生运行时缓存目录绝对路径；仅 manifest 声明 `runtime_cache` 时注入（旧 host 不注入）。 |
| `FLASHCLI_CACHE_CAPACITY_BYTES` | 否 | manifest `runtime_cache.capacity_bytes`（十进制字符串），声明时注入。 |

### Engine 模式（默认）

| 来源 | 说明 |
|------|------|
| manifest **`env`** | entry 运行前应用；展开 `{bundle_root}`、`{models_dir}`、`{cache_dir}`。 |
| **`FLASHCLI_CACHE_DIR`** / **`FLASHCLI_CACHE_CAPACITY_BYTES`** | manifest 声明 `runtime_cache` 时由 host 注入的派生运行时缓存目录与声明预算。 |
| **`post_pull`** | 如 `FLASH_RT_PALIGEMMA_TOKENIZER`。 |
| **`--mtp-checkpoint`** | 设置 `FLASHRT_QWEN36_MTP_CKPT_DIR`。 |

engine 模式**不**设置 `FLASHCLI_CHECKPOINT`（权重经 `RunEngine.load(...)` 传入）。

### 运行时缓存（条件 manifest 块）

当 `defaults.runtime_cache`（仅 v4）声明 `capacity_bytes` 时，host 为每个 bundle ref/版本创建 `$FLASHCLI_MODELS_DIR/derived/<bundle-cache-key>/` 并注入为 `FLASHCLI_CACHE_DIR`。其中只放可重建的模型派生预处理产物（绝不放生成结果或持久化 job 存储）；目录内所有内部文件与清理归 bundle 所有；有效缓存命中时必须跳过重新生成，声明该块时必须持久化可复用启动产物（[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §4.7）。host 只统计其大小，在准入时按 `max(0, capacity_bytes - current_bytes)` 检查空闲空间，并在实际用量超过预算时报告 `over_capacity` 警告（绝不拒绝下一次运行，也不自动淘汰）。`native-exec` 接收相同的环境变量，并在命令参数和 `native.env` 中支持 `{cache_dir}`/`{cache_capacity_bytes}` 占位符；`native-abi` 在 config 中支持 `{cache_dir}`/`{cache_capacity_bytes}`。见 [bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §3.4.3。

## Infer / serve（bundle venv）

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `HF_HUB_OFFLINE` | `1`（host 设置） | 推理期禁止 Hub 网络访问。 |
| `TRANSFORMERS_OFFLINE` | `1`（host 设置） | 同上（`transformers`）。 |
| `HF_DATASETS_OFFLINE` | `1`（host 设置） | 同上（`datasets`）。 |
| `FLASHCLI_SERVE_LOG_LEVEL` | `INFO` | `flashcli serve` 应用日志级别。 |
| `FLASHCLI_UVICORN_LOG_LEVEL` | `info` | Uvicorn 日志级别。 |
| `FLASHCLI_SERVE_BUSY_TIMEOUT_SEC` | `30` | 引擎忙时等待空闲推理槽位的最长秒数；超时返回 `429`（`0` = 忙时立即失败）。flashserver 启动 resident 时注入自己的 `inference_wait_seconds`（默认 `30`）。 |
| `FLASHCLI_SERVE_QUEUE_MAX` | `16` | 等待推理槽位的任务上限；队满返回 `429 queue_full`。flashserver 启动 resident 时注入自己的 `inference_queue_max`。 |
| `FLASHCLI_SERVE_DRAIN_SEC` | `10` | 关闭时 serve host 等待运行中门控任务结束的最长秒数。 |

## 内部（entry 代码不要依赖）

| 变量 | 说明 |
|------|------|
| `FLASHCLI_RUNTIME_ID` | re-exec 时的 runtime id。 |
| `FLASHCLI_IN_BUNDLE_VENV` | infer 子进程内为 `1`。 |
| `FLASHCLI_BUNDLE_ROOT` | re-exec 时的 bundle 根。 |
| `FLASHCLI_STARTUP_T0_MS` | host `flashcli serve` 的启动时间（Unix 毫秒）；infer 进程据此在启动行中报告 `total_ms`。 |
| `VIRTUAL_ENV` | bundle venv（Python 标准）。 |
| `LD_LIBRARY_PATH` | 追加 venv 的 nvidia lib 目录（`cuda`）。 |

## 依赖分层（pip）

| 层级 | 安装位置 | 包 / 来源 |
|------|----------|-----------|
| Host CLI | PATH | Go 二进制（`go/`、`install.sh`） |
| Protocol | 构建/开发 + bundle venv | `flashcli-bundle`（`dependencies = []`） |
| Infer runtime | bundle venv | `flashcli-bundle[infer]` |
| Model stack | bundle venv | `flashcli-bundle.json` → `python_dependencies` |

Go host 不 import Python infer 代码。Bundle venv **禁止** `pip install flashcli`。

## 相关文档

- [README.zh-CN.md](../README.zh-CN.md) — 快速开始与缓存布局
- [architecture.zh-CN.md](architecture.zh-CN.md) — host / protocol / infer 流程
- [bundle_execution_abi.zh-CN.md](bundle_execution_abi.zh-CN.md) — 执行 backend（`entry.kind`）
