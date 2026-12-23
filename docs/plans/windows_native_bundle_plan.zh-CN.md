# Windows 原生 bundle 支持评估

<p align="right"><strong>简体中文</strong> · <a href="windows_native_bundle_plan.md">English</a></p>

状态：**原生 Windows 全栈已在分支 `docs/windows-native-bundle-assessment` 实现
（2026-12-18，见第 12 节）；clean-VM 安装 smoke 与原生 Windows gateway/scheduler
测试现已通过；第 12 节列出的审查后续项已在本分支修复。** 通过原生 `flashserver` daemon 的真实模型请求 E2E 与原生桌面
UI Automation 仍待完成（第 12 节）。Python infer（`entry.kind = python`）是受支持的
Windows 推理路径（第 10 节）；native-abi/native-exec 的 Windows 支持仍暂缓并
fail closed（第 8 节）。Windows 原生 `flashserver` 守护进程、Agent、Setup、桌面模式
以及原生/WSL 双安装器均已实现；Windows + WSL 形态保留为显式可选的形态。第 1–7 节
保留作为 native lane 参考。

> 历史说明：下方检查表中提到 Python `detect_gpu`、`detect_gpu_or_raise`、
> `runtime/detect.py` 探测或 Python runtime key 评分的条目记录的是原始交付背景。
> 这些辅助已移除；GPU 探测和 runtime cell 选择由 Go 宿主负责。当前契约见
> [architecture.zh-CN.md](../architecture.zh-CN.md) 与
> [module_layers.zh-CN.md](../module_layers.zh-CN.md)。

范围（修正）：**原生 Windows 是默认 Windows 交付形态**，不得探测或调用 WSL。
Python bundle（`entry.kind = python`）仍为受支持执行路径；第 1–7 节保留作为
**暂缓的**实验性 native lane（`native-abi` / `native-exec`）参考。Windows + WSL
安装器/运行时为显式选择的既有形态。

## 1. 结论

目前连推理都还没启动就会被以下问题阻塞：

1. **Go CLI 目前无法为 Windows 编译。** `GOOS=windows GOARCH=amd64 go build
   ./cmd/flashcli` 会在 `go/internal/nativeabi` 和 `go/internal/cuda` 失败，因为
   `purego v0.9.0` 在 Windows 上没有 `Dlopen`/`Dlclose`/`RTLD_*`。同时发布产物中也没有
   Windows 版 `flashcli` CLI（`scripts/build_go.sh` 默认只构建 Linux；`scripts/release_go.sh`
   刻意只复制 Linux CLI 二进制）。
2. **native-abi 加载器是 Unix 专用的。** `nativeabi.Open` / `OpenSession` 直接调用
   `purego.Dlopen`。Windows 需要 `LoadLibraryExW`、`GetProcAddress`、`FreeLibrary`，需要把
   `runtime/<cell>/substrate/` 加入 DLL 搜索目录，并且需要规范 DLL 文件名，因为 Windows 导入表
   按 DLL 基础名解析依赖。
3. **native-exec 主机在 Windows 上有三处缺陷。** `argv[0]` 只要包含 `/` 就被当作绝对路径
   （对 Windows 盘符/UNC 路径和反斜杠路径是错的）；HTTP serve 关闭时调用
   `Process.Signal(os.Interrupt)`，Windows 不支持；manifest 的 `cwd` 校验只接受 `/` 开头的
   绝对路径。
4. **原生构件校验只认 `.so`。** Go `internal/native`、`host.PreflightBundle`，以及 Python
   `flashcli_bundle/native_naming.py` + `native_validate.py` 都不识别 `.dll` 或
   `substrate/*.dll`；`flashcli bundle validate` 会拒绝 native-abi 的 Windows cell，preflight
   也不会校验它。
5. **bundle/构建/打包脚本是 Linux 专用的**（只 stage `.so`、`uname` 把 `MINGW*` 映射成
   `win` 而不是 `windows`、`ldd`、bundle 自带的 native-exec 服务端按 Linux 构建、
   `pack_bundle.sh` 只删除 `.so`）。

已经可用或基本可移植的部分：

- 权重存储/下载（`weights`，`m314dl` 有 Windows 版本）、FlashHub bundle 同步
  （`flashhub.SyncBundle`）、缓存路径以及 post-pull tokenizer 下载已经使用路径分隔符抽象；
  bundle/权重路径不依赖符号链接。
- GPU 环境键探测在 Windows 上通过 `nvidia-smi` 回退可用：`gpu/nvml_windows.go` 有意返回
  不可用，`gpu.Probe` 调用 `nvidia-smi`，`gpu.ParseCUDAVersion` 能解析 `CUDA UMD Version:`，
  `preflight.HostEnvKey` 生成 `sm<SM>-cu<CUDA>-windows-x86_64`（native-only 键没有 `-pyNNN`
  后缀）。CLI 不需要 NVML 进程内遥测快路径。
- native-only bundle 不需要 Python venv：`Manifest.NeedsPythonVenv()` 返回 false，
  `runNativeExec` / `runNativeSession` 跳过 venv 创建，`host.Pull` 也跳过 venv 步骤。
- 如果 FlashRT 按相同 ABI 导出 C 符号（`extern "C"` / `__declspec(dllexport)`；x64/arm64
  默认调用约定一致），`frt_model_runtime_v1` 结构布局（64 位下 `V1BaseSize == 128`）与
  Windows amd64/arm64 兼容。`purego.RegisterLibFunc` 支持 Windows amd64/arm64，只需要为
  loader 调用补 Windows 实现。

## 2. 主机改动

### 2.1 让 Windows CLI 可编译、可分发

| 区域 | 现有代码 | 需要的改动 |
|---|---|---|
| 动态加载器抽象 | `go/internal/nativeabi/nativeabi.go`（`Open`、`Close`、`resolveGlob`）、`go/internal/nativeabi/session.go`（`OpenSession`、`Close`、`providerErr`）、`go/internal/cuda/cuda.go`（`loadable`、`loadableBare`） | 新增一个按平台 build tag 拆分的小型加载器包（或平台文件），提供 `Open(path, global) (handle, error)` 和 `Close(handle) error`。Unix 保持 `purego.Dlopen(..., RTLD_NOW\|RTLD_GLOBAL)` / `purego.Dlclose`。Windows 使用 `LoadLibraryExW(path, 0, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR\|LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)`（或等价方式）、`purego.RegisterLibFunc`（底层 `GetProcAddress`）和 `FreeLibrary`。 |
| CUDA 包在 Windows 上编译 | `go/internal/cuda/cuda.go` 使用 `LD_LIBRARY_PATH`、`.so.N` 名称和 Unix 符号链接 | 先让包在 Windows 上可编译（拆分 loader，或把 Unix 专用逻辑放到 build tag 后面）；不要在 Windows 运行 Unix CUDA userland 逻辑。如果 Windows 需要自动准备 CUDA DLL，再单独实现 Windows 版本。 |
| Windows CLI 产物 | `scripts/build_go.sh` 默认目标是 `linux/amd64 linux/arm64`；`scripts/release_go.sh` 跳过非 Linux CLI 产物；`selfupdate.AssetName` 没有 `.exe`；`selfupdate.Replace` 会覆盖正在运行的 `.exe` | 要么明确开发者通过本地 `go build -o flashcli.exe ./cmd/flashcli` 使用，要么发布 `flashcli-windows-amd64.exe`（增加 Windows target、release 暂存、校验和和安装说明）。`flashcli upgrade` 在 Windows 上需要处理 `.exe` 文件名以及 Windows 无法直接替换运行中可执行文件的限制（辅助进程/改名重启，或明确报错拒绝）。 |
| 安装路径 | `install.sh` 只有 POSIX shell | 明确 Windows CLI 走源码构建或单独的 Windows 二进制分发；不要假设可以用 `install.sh`。 |

必须通过的检查是 `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli`（如果声称支持
arm64 也要测）；目前会在 `internal/cuda` 和 `internal/nativeabi` 报
`undefined: purego.Dlopen`。

### 2.2 Windows 上的 native-abi 加载

1. **加载器/搜索路径。** 按顺序加载 `preload`，再加载 session/producer DLL。由于
   `substrate/` 不在默认 Windows 搜索路径中，用
   `SetDefaultDllDirectories(LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)` +
   `AddDllDirectory(runtimeDir)`（或 `SetDllDirectory`）加入运行时目录，并用
   `LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR` 加载。对于 `native-exec` 子进程，把运行时目录加入
   子进程 `PATH`，或把 DLL 放在 `.exe` 同目录；Windows 会搜索可执行文件所在目录，但不会
   自动搜索 `substrate/`。
2. **DLL 基础名解析。** Linux 上 `RTLD_GLOBAL` 允许后续加载的库解析预加载库的符号，
   只要已加载；Windows 导入表按 DLL 基础名引用（例如 `flashrt_exec.dll`）。仅预加载一个
   带 tag 的 `libflashrt_exec-<abi>-<env>.dll` 无法满足对 `flashrt_exec.dll` 的导入。
   因此 Windows 打包应让 `substrate/` 中的 DLL 使用规范的导入基础名（例如
   `flashrt_exec.dll`、`flashrt_runtime.dll`、`flashrt_fa2_raw.dll`、
   `flashrt_cpp_<model>.dll`、`capsule_nexus_flashrt.dll`），或附带完全同名的别名副本。
   如果 Windows 仍保留带 tag 文件名，构建侧必须显式匹配导入名或提供别名。
3. **Glob 和占位符。** `resolveGlob` 替换 `{runtime_dir}`（Windows 路径含反斜杠）后调用
   `filepath.Glob`；需要先用 `filepath.FromSlash` 规范化解析后的 pattern（并清理混合分隔符），
   并确保 pattern 能匹配 Windows DLL 名。manifest 的环境 overlay 负责提供 `.dll` glob；
   主机不要做超出平台加载器范围的硬编码扩名转换。
4. **单 exec/session 保护。** `loadedExec` 按路径 key，并检查 basename 是否包含
   `libflashrt_exec`；还需要覆盖 `flashrt_exec.dll`，并把 Windows 路径按大小写不敏感方式
   规范化。保持每进程一个 session 的规则。
5. **ABI/探测。** `OpenSession` 和 `Open` 调用 `purego.RegisterLibFunc`；Windows 上它通过
   `GetProcAddress` 解析符号，支持 amd64/arm64。保留结构镜像和 `V1BaseSize` 探测；增加
   Windows 编译/运行测试断言 `V1BaseSize == 128`。FlashRT 必须用 C 符号导出 factory/session
   函数（不能有 C++ 名字修饰）。
6. **硬编码 provider 错误清理。** `session.go` 的 `providerErr` 硬编码了
   `frt_pi05_native_open_last_error`，这是模型相关的 host 代码（既有的架构违规），并且
   仍用 `purego.Dlopen` 重新加载 producer。借此次改 loader 一并改成通用错误路径（或去掉该
   模型符号）。
7. **Host ABI 和 CUDA 门禁。** `host.PreflightBundle` 对识别到的原生构件调用
   `hostabi.Ensure`；`hostabi` 只解析 ELF 的 `GLIBC_*`/`GLIBCXX_*`，在 Windows 上必须跳过
   （如需要可换成显式 PE import 检查）。不要把 `.dll` 送进 ELF 解析器。native-only 运行时
   `venvPython == ""`，因此 `cuda.Ensure` 已被跳过；需要决定 Windows bundle 是在 `substrate/`
   内自带 CUDA runtime DLL（推荐，自包含），还是要求安装 CUDA Toolkit，并写入规范。

### 2.3 Windows 上的 native-exec 进程处理

1. **`argv[0]` 解析。** 在 `go/internal/nativeexec/nativeexec.go` 的 `Start` 中，把
   `!strings.ContainsRune(argv[0], '/')` 改成基于 `filepath.IsAbs` 判断，并把相对路径
   与 bundle root 拼接；Windows 上把 `/` 规范化为 `\`。Windows manifest 必须用 `.exe`
   命名可执行文件（例如 `{runtime_dir}/bin/pi05_exec_server.exe`）；需要校验或显式解析
   `.exe` 查找。不要在 Windows 上执行 Unix `chmod` 式的 `ensureExecutable`（build tag
   no-op 即可）。
2. **Manifest `cwd` 校验。** Go `manifest.validateNativeExec` 和 Python
   `_validate_native_exec_native` 只接受 `/` 开头的绝对路径。应接受平台无关的绝对路径
   （Windows 盘符 `C:\...`、UNC `\\server\share`、根路径 `/...`），或只校验 "bundle"
   和绝对路径形式；两个校验器保持行为一致。
3. **关闭与信号。** `nativeexec.Close` 对 HTTP transport 调用
   `cmd.Process.Signal(os.Interrupt)`，在 Windows 上失败；随后它会等满关闭超时并且只杀直接
   子进程。需要定义 Windows 停止路径：在新进程/控制台组启动后发送 `CTRL_BREAK_EVENT`（或
   新增 bundle 声明的 HTTP 优雅关闭），等待 `shutdown_timeout_sec` 后 `TerminateProcess`；
   使用带 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` 的 Job Object（或等价进程树终止方式）避免
   孤儿子进程。stdio 路径（发送 `shutdown`、关闭 stdin）是可移植的，但超时后同样要终止整个
   进程树。
4. **Serve 信号。** `waitForSignal` / `waitForSignalOrError` 注册了
   `syscall.SIGINT, SIGTERM`；Windows 只会投递 `os.Interrupt`（Ctrl+C）。保持 Ctrl+C 可用，
   并在契约中明确 `SIGTERM` 仅适用于 Unix（或在可行时映射控制台关闭事件）。
5. **基本可移植部分。** NDJSON stdio 帧、HTTP transport、`FLASHCLI_*` 中的 Windows 路径
   环境变量、`cmd.Dir` 设为 bundle root、JSON payload 都不需要改变格式。需要验证 Windows
   的 `\r\n` 行尾能被现有 `strings.TrimSpace` / JSON 解码处理，并增加 Windows fixture 测试。

### 2.4 环境键选择与校验

1. **环境键的 OS 段使用 `windows`。** `preflight.HostEnvKey` 使用 `runtime.GOOS`，
   因此主机键是 `sm<SM>-cu<CUDA>-windows-x86_64`（native-only 没有 `-pyNNN`）。精确键比较
   是字面比较；`win32` 只在 `match.os`（`preflight.matchHost`）里作为别名，精确键和
   `ScoreEnvKeyMatch` 都不接受 `win32`。bundle manifest、构建脚本和文档应统一使用 `windows`；
   如果希望 bundle 可以使用两种写法，则应在 `ParseEnvKey`/scoring 中一致地规范化
   `win32`/`windows`。
2. **Native-only 回退 match。** `manifest/env_fallback.go`
   （`validateEnvironmentFallbacks`）和 `preflight.matchHost` 要求每个 `match` 块包含非空
   `python_abi` 维度，因此 native-only bundle 不能使用 fallback match（精确环境键可用）。
   如果 native-only 需要支持 fallback 声明，应允许其省略 `python_abi`（与主机空 Python
   minor 匹配）。
3. **识别 Windows 构件。** 两个主机实现都要更新：
   - Go `go/internal/native/native.go`：扩展名扫描从 `.so` 扩展到 `.dll`（native-only
     库；如果 Python Windows 扩展在范围内，再加 `.pyd`），包括 `substrate/*.dll`；更新
     `ParseFilename`、`ValidateRuntimeCell`、`HasNativeArtifacts`、`DiscoverModuleBases`、
     `NativeSOPaths` 和 `ProbeRuntimeABI`（只在匹配平台上探测带 Python tag 的 `.pyd`；
     不要把普通 native-only `.dll` 当作 Python 扩展探测）。
   - `go/internal/host/bundle.go`：`PreflightBundle` 的提示信息和 `hasSubstrateSO` 要识别
     `.dll`；Windows 上跳过 ELF `hostabi`。
   - `go/internal/cli/root.go`（`bundle validate`）随后才能接受 Windows native-abi cell，
     而不是报 `has no recognized native .so artifacts`。需要决定 cell 的扩展名是否必须与其
     OS 环境键段一致（`windows` -> `.dll`，Linux/macOS -> `.so`），还是允许任一扩展名；
     拒绝不匹配的构件能给出更好的诊断。
   - Python 镜像 `flashcli-bundle/src/flashcli_bundle/native_naming.py` 和
     `native_validate.py` 必须与 Go 校验/命名一致（`native_host_abi.py` 仅支持 ELF，在
     Windows 上跳过；`runtime/detect.py` 目前在 `detect_gpu_or_raise` 里对非 Linux 抛
     "Unsupported OS"，如果有 Windows 工具链调用它需要更新）。
4. **Doctor/打包环境键。** `doctor.ReportHostWithPython` 总是拼接主机 Python ABI
   （`python3`/`python`），且可选检查即使没找到也显示 `[ok]`；在 Windows 上会打印
   `...-py312`，与 native-only cell 不匹配（`run`/`serve` 的 `host.ResolveEnvKey` 使用
   `Manifest.PythonABIOrEmpty()`，所以运行时选择是正确的键）。应增加 native/无 Python 模式，
   或让 `doctor` 明确标注 Python ABI 后缀；`pack_bundle.sh --env-key-from-host` 默认
   `PYTHON_ABI=312`，对 native-only Windows cell 不能加上 `-py312`。
5. **本地 Windows 路径（加固）。** `ref.Parse` 会把 `C:\bundles\x` 这样的 Windows 路径
   标记为本地，但它的 `Name` 拆分使用 `/`；`models show` / 缓存辅助函数推导出的 local id
   可能与 `run` 不一致。需要测试并修复盘符/UNC 路径和反斜杠的本地路径解析；如果本地 `run`
   直接传入路径，这不是推理阻塞项。

### 2.5 Windows 原生运行相关的 GPU/运行时说明

- `gpu/nvml_windows.go` 返回 "NVML probe unavailable"；`gpu.ProbeHost` 回退到
  `nvidia-smi`。`SMIPath` 查找 `PATH` 以及 `C:\Windows\System32\nvidia-smi.exe`
  （硬编码系统盘符，可考虑 `%SystemRoot%`）。如果找到 `nvidia-smi`，`preflight` 会给出正确
  的 Windows GPU cell；否则 run 会以现有的 "No supported GPU" 错误失败，除非设置
  `FLASHCLI_SKIP_PREFLIGHT=1` / 显式 `FLASHCLI_RUNTIME_ENV_KEY`。
- AMD 探测在非 Linux 上返回 nil（`gpu/amd.go`）；本次评估不覆盖 Windows AMD（只考虑
  NVIDIA/CUDA）。
- native-only 运行不会调用 `cuda.Ensure`；Windows 也没有与 `LD_LIBRARY_PATH`/兼容符号链接
  对应的机制。Windows FlashRT 运行时必须在 runtime cell 内自带 CUDA runtime DLL
  （`cudart`、`cublas` 等），否则部署环境必须安装匹配的 CUDA Toolkit 并把 DLL 目录暴露到
  搜索路径。需要在 bundle 规范中明确采用的规则。
- `postpull.DefaultPaligemmaPath` 在 Windows 上同样使用 `~/.cache/flash_rt/...`；普通路径
  可以工作，但需要确认这是预期缓存位置（或统一改成 Windows 合适的默认路径）。

## 3. Bundle、构建与打包改动

### 3.1 Bundle manifest（以 `pi05_libero_nexus` 为例）

在 v4 manifest 中为 Linux cell 增加 Windows 环境：

- `environments.<key>` 的 `<key>` 使用规范的 `windows` OS 段，例如
  `sm120-cu130-windows-x86_64`，并声明
  `runtime: "runtime/sm120-cu130-windows-x86_64"`。
- 环境级 `entry` 覆盖（v4 会把 `defaults.entry` 与环境 overlay 递归合并）提供 Windows
  native 配置：
  - `native.library` / `native.session_library` / `native.preload` glob 指向使用规范 Windows
    导入名的 `.dll` 文件（不是 `.so`）。
  - 对 `native-exec`，`native.command` 指向 `.exe` 服务端（例如
    `{runtime_dir}/bin/pi05_exec_server.exe`）；bundle 需要携带 Windows 构建的服务端。
- 保持 Linux `.so` 环境不变；不向主机添加模型特定逻辑。主机只需要通用的 Windows
  loader/扩展名支持。

### 3.2 构建与打包流水线

当前脚本和 bundle 构建代码是 Linux 专用的，需要 Windows 适配（与主机改动分开，但产出可运行
的 Windows bundle 必须做）：

- `bundles/pi05_libero_nexus/_bundle_build.sh`：`detect_platform` 把
  `MINGW*|MSYS*|CYGWIN*` 映射为 `win`；必须改为 `windows`（或要求显式 `--os windows`），
  否则生成的键永远无法匹配主机。staging 硬编码了 `libflashrt_exec.so`、
  `libflashrt_cpp_pi05_c.so`、`libcapsule_nexus_flashrt.so`、`libflashrt_runtime.so`、
  `libflashrt_fa2_raw.so`、`ldd`，并按构建主机编译 native-exec 服务端。需要新增 Windows
  构建/stage 路径生成 `.dll` + `.exe`（以及对应的 manifest overlay）。
- `bundles/pi05_libero_nexus/native_exec/abi.go` 也使用 `purego.Dlopen`，因此
  `GOOS=windows` 无法编译；需要把该 bundle 自带的驱动改成同样的 Windows loader 方式（或
  bundle 本地 Windows loader），并构建 `pi05_exec_server.exe`。
- Windows DLL 导出/导入：FlashRT/FlashRT-Nexus 的 CMake target 必须导出所需 C 符号，
  生成与 manifest glob 和导入表一致的 DLL 名；链接 Windows CUDA runtime DLL 或随 bundle
  打包。
- `scripts/lib/native_naming.sh`（`native_so_filename`、tag）和 `scripts/pack_bundle.sh`
  （硬编码 `OS_NAME=linux`、`find ... -name '*.so' -delete`、`.so` ABI 校验/列表）、
  `scripts/generate_runtime_manifest.py`（`*.so`）、
  `scripts/lib/verify_native_matrix.sh`/`verify_native_abi.sh` 假设 `.so`/ELF/Linux。
  需要增加扩展名感知的 Windows 处理，在发布树中保留 `.dll`/`.exe`，并校验 Windows
  cell/key。
- `scripts/lib/probe_native_abi.sh`、`verify_native_abi.sh` 和 `native_validate` 使用
  `importlib` 探测 Python 扩展 ABI；Windows 上的 Python 包/扩展属于另一个范围。native-only
  Windows cell 没有 `-pyNNN` tag，也不需要 Python importlib 探测。

## 4. 契约、文档与测试

### 4.1 需要更新的权威文档

实现改动时同步更新英文与 `.zh-CN.md` 镜像：

- `docs/bundle_execution_abi.md`：Windows 构件名称/扩展名（native-abi substrate 用
  `.dll`；只有新增 Windows Python 扩展时才讨论 `.pyd`）、DLL 搜索/依赖/导入名规则、
  `LoadLibrary` ABI/导出规则、Windows native-exec 可执行文件与停止/信号契约、`cwd`
  绝对路径。
- `docs/bundle_publish_standard.md`：Windows 环境键 OS 段（`windows`）、Windows runtime
  cell 布局/命名、各 OS 允许的扩展名；构建 provenance 不变。
- `docs/runtime_matrix.md` / `docs/model_bundle_standard.md`：当前列出 `.so`/
  `linux-x86_64` 的矩阵；记录 Windows cell 或明确新的支持矩阵。
- 如果发布 Windows CLI 二进制/安装/升级路径，更新 `docs/cli_guide.md`、
  `docs/environment.md`、`docs/release_assets.md` 和 `docs/installer_usage.md`；在相关位置
  说明 `FLASHCLI_RUNTIME_ENV_KEY` 行为和 Windows 缓存路径。
- 把本文加入 `docs/README.md` 和 `docs/README.zh-CN.md`。

### 4.2 必须的测试与验收门禁

| 测试 | 证明内容 |
|---|---|
| 门禁/CI 中执行 `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli`（以及适用的 `./...`） | CLI 确实可以为 Windows 编译；捕获后续新增的 Unix 专用 `purego`/`syscall` 用法。 |
| Windows `native-exec` e2e：fixture `.exe`（stdio 和 HTTP），覆盖 `{runtime_dir}` 与相对 `bin/...exe` 命令路径 | 路径解析、就绪握手、run payload、Windows 优雅停止/超时终止、Ctrl+C 退出 serve。 |
| Windows `native-abi` 一致性测试：编译 `abi_echo.dll`（MSVC/clang-cl 或 CI Windows 编译器），用 `FLASHCLI_RUNTIME_ENV_KEY`/本地 bundle 运行 `flashcli run`；检查 `kind`、`abi_version`、`struct_size` | Windows loader、DLL 搜索路径、C 符号解析、`V1BaseSize`、跳过 glibc 门禁。 |
| Native-abi session lane Windows 测试（小型 fixture DLL 或 FlashRT 测试构建） | `session_library` + `loader_symbol`、preload 顺序、单 exec 保护、provider 错误路径。 |
| 校验测试：`substrate/` 中的 `.dll` cell、带 tag 的 `.dll` 命名、`windows` 环境键、native-only fallback（如果启用）、Windows 绝对路径 `cwd`；Go/Python 一致性测试 | `flashcli bundle validate` 接受合法 Windows cell 并拒绝错误命名；`.so` cell 无回归。 |
| Windows target 或 fixture 树上的 bundle 构建/打包测试 | `pack` 保留 `.dll`/`.exe`，生成 `windows` 环境键，manifest 环境 overlay 与 staged 文件一致。 |
| 现有 Linux 单元/契约/e2e 套件 | 两平台行为一致；扩展名改动不破坏 Linux `.so` 处理。 |

如果 Windows CLI 构建/测试在原生 `windows` target 下运行而不是像 Linux 测试那样委托给 WSL，
需要更新 `tests/profiles.json` / `docs/development_verification_standard.md`（以及测试 runner）。

## 5. 建议交付顺序

**M0 — 可编译、可启动（尝试运行 Windows bundle 的最小集合）：**

1. 增加按平台 build tag 的 Windows 动态加载器，修复 `internal/nativeabi` +
   `internal/cuda` 的 Windows 编译。
2. 产出本地/CI `flashcli.exe`（并决定发布产物/升级路径）。
3. 给测试用 native bundle 增加 Windows 环境（manifest `.dll`/`.exe` 环境覆盖），修复
   native-exec 路径/cwd 处理与关闭流程。

**M1 — 两种 native lane 的主机正确性：**

4. Go/Python 原生校验、preflight 和 `bundle validate` 识别 `.dll`；Windows 跳过 ELF host
   ABI；规范 `windows` 环境键和 native-only fallback 行为；doctor/env-key 清理。
5. Windows loader 的 DLL 目录/导入名处理和单 exec 保护；bundle 自带 native-exec 驱动的
   Windows 构建。

**M2 — 生产支持：**

6. Windows bundle 构建/stage/pack 流水线和 manifest 矩阵发布。
7. Windows CLI 发布/安装/升级路径（如果分发）、文档与 zh-CN 镜像、Windows CI/一致性
   覆盖、可选的 NVML/PATH 加固。

## 6. 合规规则

- 主机保持模型无关：`go/` 中只放通用 loader、扩展名、路径、生命周期和校验逻辑；模型名/
  符号/DLL 列表留在 bundle manifest/构建脚本中（同时借 `nativeabi` 改动移除现有的硬编码
  provider 错误符号）。
- 绝不能把 Windows `.dll`/`.exe` cell 静默当作 Python 运行，也不能静默接受错误 OS/错误
  扩展名的构件；失败时要给出清晰错误并 fail closed。
- Go 与 Python 协议校验/命名保持一致；英文文档与 `.zh-CN.md` 镜像在同一次改动中更新。
- 任何行为改动都必须让现有 Linux release gate 保持不变地通过；Windows 支持声明需要
  Windows 原生构建和 Windows 原生验收测试，不能用 WSL 代理。

## 7. 详细实施清单

| ID | 优先级 | 工作项 | 主要位置 | 做法 | 备选方案 / 推荐 | 验收标准 |
|---|---|---|---|---|---|---|
| P0-1 | M0 | 让 Go CLI 可在 Windows 编译 | `go/internal/nativeabi/*.go`、`go/internal/cuda/cuda.go`、新增共享 loader 包 | 增加按 build tag 拆分的 `dl` 辅助函数：Unix 包装 `purego.Dlopen`/`Dlclose`；Windows 包装 `LoadLibraryExW`/`FreeLibrary`，符号通过 `GetProcAddress` 解析（调用仍用 `purego.RegisterLibFunc`/`SyscallN`）。`cuda.go` 的 Unix 专用调用放到 build tag 后。 | 仅升级 purego 不能解决（Windows 无 `Dlopen`）；用 `golang.org/x/sys/windows` 比裸 `syscall` 封装更清晰，建议作为默认。不要引入 cgo。 | `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli` 通过；Linux 构建不变。 |
| P0-2 | M0 | 产出并在 Windows 运行 `flashcli` 二进制 | `scripts/build_go.sh`、`scripts/release_go.sh`、`go/internal/selfupdate/selfupdate.go` | 增加 Windows 构建目标和 `.exe` 命名。M0 先支持本地 `go build -o flashcli.exe ./cmd/flashcli`；M2 再增加发布产物与升级支持。 | 可选方案：(A) 仅源码构建（最快），(B) 发布 `flashcli-windows-amd64.exe` 产物（推荐给最终用户），(C) 放进 Windows 桌面安装包。自更新要么加 Windows 安全替换辅助进程，要么让 `upgrade` 拒绝/下次启动替换；直接覆盖运行中的 `.exe` 不可靠。 | 二进制可在 Windows 运行，`flashcli version`/`doctor` 正常。 |
| P0-3 | M0 | 修复 native-exec 路径与 `cwd` 处理 | `go/internal/nativeexec/nativeexec.go`（`Start`，195-200）、`go/internal/manifest/manifest.go`（`validateNativeExec`）、`flashcli-bundle/src/flashcli_bundle/manifest.py` | 用 `filepath.IsAbs` + 拼接 bundle root 代替“包含 `/`”判断；Windows 上把 `/` 规范化为 `\`。Windows manifest 要求显式 `.exe`（可选：仅对 bundle 相对命令缺失扩展名时自动补 `.exe`）。`cwd` 校验在 Go 和 Python 两端都接受盘符/UNC/根绝对路径。 | 备选：宿主自动给无扩展名命令补 `.exe`；建议 manifest 显式写 `.exe` 并在缺失时给出清晰错误。`ensureExecutable` 在 Windows 上是 no-op。 | Windows native-exec fixture 从 `bin/foo.exe` 和 `{runtime_dir}/bin/foo.exe` 都能启动；`bundle validate` 接受 Windows 绝对 `cwd`。 |
| P0-4 | M0 | 实现 Windows native-abi loader | `go/internal/nativeabi/nativeabi.go`、`session.go` | 让 `Open`、`OpenSession`、`Close`、`providerErr` 走平台 loader；保留 preload 顺序、单 exec 保护、ABI 前缀探测和错误处理。用编译出的 fixture DLL 验证 Windows amd64/arm64 上 `purego.RegisterLibFunc`；增加 Windows 下 `V1BaseSize == 128` 测试。 | loader 包装给 `nativeabi` 和 `cuda` 共用；不要在调用方各写一套。若 `RegisterLibFunc` 在 Windows 有问题，退回 `windows.GetProcAddress` + `SyscallN` 直接调用。同时移除/通用化 `providerErr` 中硬编码的 `frt_pi05_native_open_last_error`（模型相关 host 代码）。 | 编译出的 `abi_echo.dll` 能打开并返回正确 `kind`/`abi_version`/`struct_size`；session lane 能用 `session_library`/`loader_symbol` 打开。 |
| P0-5 | M0 | Windows DLL 搜索路径与导入名 | `go/internal/nativeabi/*.go`、manifest `native` glob、bundle 打包 | 加载前调用 `SetDefaultDllDirectories` + `AddDllDirectory(runtimeDir)`，并以 `LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR` 加载；对 `native-exec` 子进程把 runtime dir 加到子进程 `PATH` 或把 DLL 放到 `.exe` 同目录。Windows DLL 使用规范导入基础名（如 `flashrt_exec.dll`、`capsule_nexus_flashrt.dll`）或精确同名别名副本。`resolveGlob` 用 `filepath.FromSlash` 规范化；exec 保护覆盖 `flashrt_exec.dll` 并使用大小写不敏感路径。 | 可选方案：(A) `substrate/` 中使用无 tag 的规范 DLL 名（推荐，最简单且匹配 Windows 导入），(B) 保留带 tag 名并在 pack/sync 时生成别名副本（更复杂），(C) 只设置进程 `PATH`（搜索顺序不可靠）。不要依赖 `RTLD_GLOBAL` 语义。 | Windows session 能从 `runtime/<cell>/substrate/` 加载所有 preload + producer + Nexus DLL，无需额外手工配置 PATH。 |
| P1-1 | M1 | Windows native-exec 关闭与信号 | `go/internal/nativeexec/nativeexec.go`（`Close`）、`go/internal/cli/runserve.go`、`go/internal/cli/native_session.go` | 用带 `KILL_ON_JOB_CLOSE` 的 Job Object 管理子进程及后代；如需 `CTRL_BREAK_EVENT` 则以 `CREATE_NEW_PROCESS_GROUP` 启动；等待 `shutdown_timeout_sec` 后终止整个 Job/进程树。stdio 保持发送 shutdown JSON + 关闭 stdin。serve 信号处理在 Windows 上依赖 `os.Interrupt`/Ctrl+C，并在契约中说明 `SIGTERM` 仅 Unix 有效。 | HTTP 优雅停止可选方案：(A) `CTRL_BREAK_EVENT`（推荐的 CLI 兼容方式），(B) 新增 bundle 声明的 HTTP 优雅关闭端点（协议扩展；bundle 支持时更可靠），(C) 仅超时后 kill（可作 M0 回退，但可能丢失未落盘状态）。推荐 A + Job Object，C 作为兜底。 | Windows serve 可按 Ctrl+C 退出；HTTP 子进程在可行时收到优雅停止信号；超时不挂起且无孤儿子进程。 |
| P1-2 | M1 | 校验中识别 `.dll`/Windows 构件 | `go/internal/native/native.go`（`soFiles`、`ParseFilename`、`HasNativeArtifacts`、`ValidateRuntimeCell`、`NativeSOPaths`、`ProbeRuntimeABI`）、`go/internal/host/bundle.go`、`go/internal/cli/root.go`、`flashcli-bundle/src/flashcli_bundle/native_naming.py`、`native_validate.py` | 按环境键 OS 段选择构件扩展名（或接受 `.so`/`.dll` 并警告）；native-only 支持 `substrate/*.dll`；native-only DLL 不做 Python ABI 探测；`.pyd` 仅在新增 Python Windows cell 时做 importlib 探测。同步更新 `PreflightBundle`/`hasSubstrateSO` 及 `.so` 文案。 | 可选方案：(A) 严格按环境键 OS 匹配扩展名（推荐：`windows` -> `.dll`、`linux` -> `.so`；在 Linux 上校验多环境 bundle 时能发现错文件），(B) 宽松接受任一扩展名（更简单但校验弱）。只有需要模块发现/探测的 native 库才定义 tagged DLL 命名；native-only `substrate/*.dll` 可以不带 tag。 | `flashcli bundle validate` 接受合法 Windows native cell 并拒绝混用/错误扩展名；现有 `.so` 测试保持通过；Go/Python 一致性测试通过。 |
| P1-3 | M1 | Windows host-ABI 与 CUDA 门禁 | `go/internal/host/bundle.go`（`PreflightBundle`）、`go/internal/hostabi/*`、`go/internal/cuda/cuda.go`、`flashcli-bundle/src/flashcli_bundle/native_host_abi.py` | Windows 上跳过 ELF `hostabi`（只对 ELF `.so` 运行）；可从 `LoadLibraryEx` 错误中补充缺失 DLL 提示。保留 `cuda.Ensure` 为 Unix/Python 专用；在规范中明确 Windows bundle 在 runtime cell 内自带 CUDA runtime DLL，或要求安装匹配的 CUDA Toolkit。 | 可选方案：(A) 跳过 host ABI + 依赖 loader 错误（推荐最小实现），(B) 增加 PE import/VC++ runtime 检查（诊断更好但代码更多），(C) 只依赖用户安装 CUDA Toolkit（自包含性最差）。推荐 A + 自包含 CUDA DLL 策略。 | Windows 运行不调用 `readelf`/glibc 逻辑；缺少 DLL 时给出可操作加载错误；Linux preflight 不变。 |
| P1-4 | M1 | 规范 Windows 环境键、fallback、doctor/pack | `go/internal/preflight/preflight.go`、`go/internal/manifest/env_fallback.go`、`go/internal/doctor/doctor.go`、`scripts/pack_bundle.sh` | 统一环境键 OS 段为 `windows`（`sm<SM>-cu<CUDA>-windows-x86_64`，native-only 无 `-py`）。如需兼容旧 manifest，在解析/匹配中规范化 `win32`，或在发布校验中拒绝。允许 native-only `match` 块省略 `python_abi`（与主机空 minor 匹配）。为 `doctor` 增加 native/无 Python 模式；`pack_bundle.sh --env-key-from-host` 对 native-only cell 不追加 `-pyNNN`。 | 可选方案：环境键 (A) 规范 `windows` + 查找时兼容 `win32` 别名（推荐兼容旧数据），(B) 严格只接受规范值（更简单清晰）。fallback：(A) native-only 允许省略 `python_abi`（推荐），(B) native-only 强制精确键、禁用 fallback（最小改动）。 | Windows 主机选中 `...-windows-x86_64` cell；`doctor --json` 与 pack 输出同一键；启用时 native-only fallback 测试通过。 |
| P1-5 | M1 | Python 协议对齐与 Windows 探测 | `flashcli-bundle/src/flashcli_bundle/native_naming.py`、`native_validate.py`、`native_host_abi.py`、`runtime/detect.py`、`manifest.py` | 与 Go 对齐扩展名校验/命名和 Windows `cwd` 规则；Windows 上跳过 ELF host ABI；如 Python 工具链会调用 `detect_gpu_or_raise`，允许 `windows`；保持 `platform.system().lower()`（`windows`）与 Go `runtime.GOOS` 一致。 | 备选：只改 Go host、保持 Python 协议 Linux-only（不推荐：Python 协议有 parity 门禁且打包脚本会使用 `flashcli_bundle`）。更新两端；native-only 不需要在 Windows 执行 Python infer。 | 增加 Windows fixture 后 `test_go_parity.py` / `test_execution_abi.py` 在两端通过。 |
| P2-1 | M2 | 给原生 bundle 增加 Windows 环境 | `bundles/pi05_libero_nexus/flashcli-bundle.json`（及其他原生 bundle） | 增加 `environments.sm120-cu130-windows-x86_64`，包含 `runtime` 及环境级 `entry` 覆盖：`.dll` glob、`session_library`/`preload`、`.exe` native-exec 命令；保持 Linux cell 不变。 | 可选方案：(A) 同一 v4 bundle 用 environments（推荐；匹配分环境下载和环境选择），(B) 单独 Windows bundle（重复 manifest/权重，未利用 v4 environments）。推荐 A。 | `flashcli bundle validate` 接受 manifest；Windows 选中 `.dll`/`.exe` cell，Linux 仍选中 `.so`。 |
| P2-2 | M2 | 构建 bundle 的 Windows DLL 和 `.exe` 服务端 | `bundles/pi05_libero_nexus/_bundle_build.sh`、`native_exec/abi.go`、FlashRT/Nexus CMake | 修复 `detect_platform` 输出 `windows`（不是 `win`）；增加 CMake MSVC/clang-cl Windows 构建并 stage 规范 `.dll`；用 `GOOS=windows` 构建 `pi05_exec_server.exe`；让 bundle 自带的 `native_exec/abi.go` 使用 Windows loader（bundle 本地实现，不 import 宿主 internal 包）。 | 可选方案：(A) Windows Git Bash 下保留 bash + CMake/MSVC（改动更小），(B) 增加 PowerShell 构建脚本（Windows 体验更好）。建议脚本支持显式 `--os windows`；不要试图从 WSL/Linux 交叉产出 Windows DLL。 | Windows runtime cell 包含 `.dll` + `.exe` 并能在 Windows 运行；Linux 输出不变。 |
| P2-3 | M2 | 打包/校验脚本支持扩展名 | `scripts/pack_bundle.sh`、`scripts/lib/native_naming.sh`、`scripts/generate_runtime_manifest.py`、`scripts/lib/verify_native_matrix.sh`、`verify_native_abi.sh` | 用识别扩展名（`so`/`dll`，可选 `pyd`）和 OS 段的共享 helper 替换硬编码 `OS_NAME=linux` 及 `.so` 专属 glob/删除/校验；`dist/` 保留 `.dll`/`.exe`；Windows cell 校验不依赖 ELF 工具。 | 可选方案：单独写 Windows pack 脚本（短期较快但有漂移风险）。推荐重构两端共享的 shell/Python helper。 | `pack_bundle.sh --all-envs` 同时产出 Linux 与 Windows cell；两者校验通过。 |
| P2-4 | M2 | GPU/CUDA/NVML Windows 加固 | `go/internal/gpu/gpu.go`、`nvml_windows.go`、`cuda/cuda.go`、docs/environment | M0 保留 `nvidia-smi` 回退；把硬编码的 `C:\Windows\System32` 改成基于 `%SystemRoot%` 查找；可选地用共享 Windows loader 实现 NVML（对 flashserver/遥测收益更大，CLI 环境键探测不急需）。文档明确 CUDA DLL 要求和无 GPU 行为。 | 可选方案：(A) 保留 nvidia-smi 回退（CLI 推荐），(B) 用共享 `dl` 包实现 Windows NVML（后续可选），(C) 不自动准备 CUDA runtime（bundle 自包含策略）。 | 有 `nvidia-smi` 的 Windows 主机输出正确 `windows` 环境键；测试覆盖回退和无 GPU 错误。 |
| P2-5 | M2 | Windows CLI 升级/本地路径加固 | `go/internal/selfupdate/selfupdate.go`、`go/internal/cli/upgrade.go`、`go/internal/ref/ref.go` | 为 Windows 的 `AssetName` 增加 `.exe`，增加安全替换路径（辅助进程或下次启动替换；否则给出清晰手动更新提示）。让本地路径解析支持 `C:\...`/UNC 路径，覆盖 `ref.Parse` 及展示/清理 helper。 | 可选：Windows 升级只文档说明手动替换（可接受的最小方案）；若作为正式产品发布 CLI，推荐安全辅助进程。本地路径解析改动风险低，能改善 `models show`/缓存诊断。 | Windows 上 `flashcli upgrade` 要么安全成功，要么明确拒绝；本地 Windows 路径与 `run` 使用相同缓存身份。 |
| P2-6 | M2 | 测试、CI 与文档 | `tests/contract/conformance`、`tests/e2e`、`tests/profiles.json`、`scripts/test*`、`docs/*`、`docs/plans/*.zh-CN.md` | 增加 Windows 编译门禁；Windows 原生 e2e fixture `.exe`（stdio/HTTP）和编译 DLL（`abi_echo.dll`）；校验/parity 测试；Windows CI runner 或 native profile；同步更新权威文档和 zh-CN 镜像（execution ABI、publish standard、runtime matrix，以及适用的 CLI/release 文档）。 | 可选：仅手工 Windows smoke 脚本（更快但易回归）。推荐每个 profile 都有交叉编译门禁 + 独立的 Windows 原生验收 profile；WSL 不能替代 Windows 原生 DLL/EXE 测试。 | 门禁能捕获 Windows 编译破坏；Windows 原生 e2e 通过；文档与行为一致。 |

## 8. 修正：Python infer 是 Windows 的首要目标

上面的 native-abi/native-exec 章节保留作为实验性 native lane 的参考。实际生产推理路径是
`entry.kind = python`（bundle venv 重新执行 `python -m flashcli_bundle.infer`），因此只有当
这条路径在 Windows 上端到端可用时 Windows 版 flashcli 才有意义。**优先级因此调整为：
native-abi / native-exec 的 Windows 支持暂缓（明确 fail closed 报错）；Windows 上的
Python infer 是首要交付目标。**

### 8.1 Python infer 在 Windows 上的具体阻塞点

| 区域 | 现有代码 | 观察到的阻塞 |
|---|---|---|
| CLI 二进制编译 | `go/internal/nativeabi/*.go`、`go/internal/cuda/cuda.go` | `GOOS=windows go build ./cmd/flashcli` 因 Unix 专用 `purego.Dlopen` 失败；native 暂不支持时可用 Windows stub 让 CLI 编译通过。 |
| 重新执行 infer | `go/internal/inferexec/exec.go` | `Exec` 调用 `syscall.Exec`，Windows 上运行时未实现，Python 根本不会启动；需要 Windows 子进程实现。 |
| venv 解释器路径 | `go/internal/runtime/runtime.go`（`VenvPython`）、`flashcli-bundle/src/flashcli_bundle/infer/runtime/bundle_venv.py`（`venv_python`） | 硬编码 `venv/bin/python3` / `venv/bin/python`；Windows venv 使用 `venv/Scripts/python.exe`。 |
| 基础 Python 查找 | `go/internal/venv/venv.go`（`ResolveBasePython`）、`go/internal/pythonprovision/pythonprovision.go`（`Resolve`、`Triplet`、`isExecutable`、`installedBin`） | 只搜索 PATH 中的 `python3.12`/`python3`；`Triplet()` 始终返回 `*-unknown-linux-gnu`；provision 布局假设 `bin/python`；`isExecutable` 检查 Unix mode 位；`InstallStandalone` 创建 Unix 符号链接；mirror 脚本只发布 Linux 资产。 |
| `uv` 准备 | `go/internal/uv/uv.go`（`platformMatch`、`extractBinary`、`provisioned`、`githubArch`） | `platformMatch` 只接受 `manylinux` wheel；解压/provisioned 路径期待裸 `uv` 而不是 `uv.exe`；GitHub 回退拒绝非 Linux。默认 venv 后端 `uv` 在干净的 Windows 机器上会失败。 |
| infer 中的 GPU 探测 | `flashcli-bundle/src/flashcli_bundle/runtime/detect.py` | `detect_gpu_or_raise()` 对非 Linux 抛错；`nvidia-smi` 查找没有 Go host 的 `%SystemRoot%\System32` 回退；CUDA tag 解析不识别 Windows `CUDA UMD Version:`。 |
| Python 原生扩展 | `flashcli-bundle/src/flashcli_bundle/native_naming.py`、`native.py`、`native_validate.py`、`native_host_abi.py`；Go `internal/native` | 只发现/解析/加载 `.so`；Windows CPython 扩展是 `.pyd`。`runtime_has_native_artifacts` 对 `.pyd` 返回 false，导致 `ensure_bundle_importable` 跳过原生注册；ELF host-ABI 探测仅 Linux。 |
| CUDA DLL 加载 | `flashcli-bundle/src/flashcli_bundle/cuda_userland.py`、`go/internal/cuda/cuda.go`、`go/internal/host/bundle.go` | 硬编码 `libcublas.so.*`/`LD_LIBRARY_PATH`/`nvidia/*/lib` pip 布局。Windows 需要 `os.add_dll_directory`（保持 handle 存活）和用于子进程的 `PATH`，覆盖 `torch/lib`、`nvidia/*/bin`、runtime cell 和/或 `CUDA_PATH\bin`；Go `cuda.Ensure` 必须 Windows 安全（no-op 或实现相同策略）。 |
| Torch index 选择 | `go/internal/venv/venv.go`（`TorchIndex`、`detectCudaTag`）、`flashcli-bundle/src/flashcli_bundle/runtime/mirror.py` | `detectCudaTag` 回退到 `nvcc` 再回退到 `124`，忽略 Windows 驱动通过 nvidia-smi 报告的 CUDA tag；需要确认 `cu128`/`cu130` 的 PyTorch Windows wheel index 与镜像覆盖；支持按环境 `python_dependencies.torch.index` 覆盖。 |
| Python bundle 产物 | bundle manifest/构建（`bundles/<name>`、`scripts/lib/native_naming.sh`、`scripts/pack_bundle.sh`、`scripts/generate_runtime_manifest.py`、`scripts/lib/verify_native_abi.sh`） | 构建/打包假设 `.so`、Linux OS 键和 `OS_NAME=linux`；Windows cell 需要 `sm<SM>-cu<CUDA>-windows-x86_64-py<P>`、`.pyd` 构件（如 `flash_rt_kernels-{abi}-sm<SM>-cu<CUDA>-windows-x86_64-py312.pyd`）以及 Windows FlashRT pybind 构建。 |
| CLI 分发 | `scripts/build_go.sh`、`scripts/release_go.sh`、`selfupdate` | 没有发布 Windows `flashcli.exe`；`AssetName` 缺少 `.exe`；替换运行中 exe 需要 Windows 处理。 |

该表记录 2026-12-17 的基线阻塞项；第 10、12 节记录已解决项与仍未闭合的验证。

Python 路径中已基本兼容 Windows 的部分：

- `flashcli_bundle.infer.deps._venv_root_from_python` 已识别 `Scripts`；`venv_purelib`
  使用 `sysconfig`（Windows 可用）。
- `flashcli_bundle` infer 依赖（`typer`、`fastapi`、`uvicorn[standard]`、`pyyaml`、
  `packaging`、`python-multipart`、`tqdm`）有 Windows wheel；Windows 上 `uvicorn`
  使用 Proactor/asyncio loop（无 `uvloop`）。
- FlashHub 同步、权重/`m314dl` 下载、post-pull tokenizer、缓存路径、`paths.py` 和新的
  `host/runtime_cache` 使用 `pathlib`/`filepath`；bundle 不依赖符号链接。
- Go `preflight.HostEnvKey` 在声明 `python_abi` 时已经生成
  `sm<SM>-cu<CUDA>-windows-x86_64-py<P>`；`gpu` 通过 `nvidia-smi` 回退并解析
  `CUDA UMD Version`。

### 8.2 修正后的实施清单（Python 优先）

| ID | 优先级 | 工作项 | 做法 | 备选方案 / 推荐 | 验收标准 |
|---|---|---|---|---|---|
| PY-0 | M0 | 让 `flashcli` 可在 Windows 编译 | 为 `internal/nativeabi` 和 `internal/cuda` 增加 build tag stub/平台 loader；native lane 在 Windows 返回明确的“本版本不支持”错误；保持 Linux 行为不变。 | native 暂缓时 stub 足够；以后可在同一接口后补真实 loader（section 2–7）。即使暂不支持 native，也要拆 build tag。 | `GOOS=windows GOARCH=amd64 go build ./cmd/flashcli` 通过。 |
| PY-1 | M0 | Windows infer 进程执行 | 拆分 `inferexec.Exec`：Unix 保持 `syscall.Exec`；Windows 用 `exec.Command(argv[0], argv[1:]...)` 继承 stdio/env，等待并透传子进程退出码（处理 Ctrl+C，避免父进程提前退出）。`BuildEnv` 同时清理 `PYTHONHOME`。 | 可选把子进程放入 Job Object 便于清理；不需要额外启动器。测试 `run` 退出码和 `serve` Ctrl+C。 | Windows 上 `flashcli run` 能进入 `python -m flashcli_bundle.infer` 并返回输出/退出码；serve 可按 Ctrl+C 退出。 |
| PY-2 | M0 | Windows venv 路径和基础 Python 查找 | `runtime.VenvPython` 和 `bundle_venv.venv_python` 检查 `Scripts/python.exe`；`ResolveBasePython` 和 `pythonprovision.Resolve` 搜索 `python`、`py -3.12`（解析真实 executable）、`FLASHCLI_PY312_BIN`/`FLASHCLI_BASE_PYTHON`；`isExecutable` 在 Windows 用文件存在/`.exe` 判断而不是 Unix mode 位。 | M0 可要求系统已装 Python 3.12 或显式 `FLASHCLI_PY312_BIN`，暂缓 standalone 自动安装；完整支持需修 `pythonprovision.Triplet`（`x86_64-pc-windows-msvc`）、`installedBin` 布局（prefix 根下 `python.exe`）、跳过 Unix symlink，并给 `scripts/mirror_python_standalone.sh` 增加 Windows 资产。备选：用 `uv python install` 获取 standalone Python（复用 uv 镜像，但改变 provisioning 归属）。 | Windows bundle 能创建/复用 `venv/Scripts/python.exe`，通过 `pythonMatches` 并运行 infer。 |
| PY-3 | M0 | Windows `uv` 准备 | 修复 `uv.platformMatch` 支持 `win_amd64`/`win_arm64`；从 Windows wheel 加载 `uv.exe` 并写入 `uv.exe`；`provisioned()` 检查 `uv.exe`；增加 Windows GitHub zip 回退或清晰错误。保留 `FLASHCLI_VENV_BACKEND=pip` 逃生口。 | 可选：(A) 修 PyPI wheel 准备（推荐，改动小），(B) M0 要求 PATH/`FLASHCLI_UV_BIN` 提供 uv，M1 再修自动准备，(C) Windows 包内置 `uv.exe`。长期用 A，首次 smoke 可用 B。 | 干净 Windows 机器可以用 uv 创建 bundle venv；复用 venv 可检测；测试覆盖 `win_amd64` wheel 解压。 |
| PY-4 | M0 | infer 和 host 的 Windows GPU/环境键检测 | Python `detect_gpu_or_raise` 接受 `windows`；通过 PATH 和 `%SystemRoot%\System32` 查找 `nvidia-smi`；同时解析 `CUDA Version:` 和 `CUDA UMD Version:`；`platform.system().lower()` 与 Go 对齐。`venv.TorchIndex` 应使用 `preflight.DetectGPU().CudaTag`（而不是只靠 nvcc/124 回退）；允许 manifest 按环境覆盖 `python_dependencies.torch.index`。 | 验证目标 index（`cu124`/`cu128`/`cu130`）存在 PyTorch Windows wheel 且镜像有覆盖；若镜像缺少 Windows wheel，回退官方 PyTorch index 或让 bundle 按环境固定 `torch.index`。 | Windows 主机选中 `sm<SM>-cu<CUDA>-windows-x86_64-py312`；Python infer 检测到相同 GPU/CUDA tag；torch 安装使用 Windows 可用 wheel。 |
| PY-5 | M0 | 原生 `.pyd` 构件与 Windows DLL 目录 | Go `internal/native` 和 Python `native_naming.py`/`native_validate.py`/`native.py` 支持 `.pyd`（剥离后缀、glob/list/parse/probe；Windows 跳过 ELF host-ABI）；`runtime_has_native_artifacts` 和 `ensure_bundle_importable` 必须识别/注册 `.pyd`；必要时用 `ExtensionFileLoader` 加载。探测/导入前对 runtime dir、`torch/lib`、`nvidia/*/bin`、venv `Scripts`/`DLLs` 调 `os.add_dll_directory()`（保持 handle 存活），并把同样目录加入子进程 `PATH`。 | 可选方案：A. 在选中的 env cell 中使用带 tag 的 `.pyd` 文件名（与 `.so` 命名一致，推荐）；B. 用 Python `.pth`/import hook 做模块发现（更魔法）。跨 OS 的 `bundle validate` 在非 Windows 主机跳过 `.pyd` ABI 探测。 | Windows Python bundle 能导入 `.pyd` kernel；`flashcli bundle validate` 接受 Windows `.pyd` cell；Linux `.so` 行为不变。 |
| PY-6 | M1 | Windows CUDA userland/DLL 策略 | 把只有 Linux 的 `cuda_userland.py` 逻辑扩展为 Windows DLL 发现/预加载（`cudart64_*.dll`、`cublas64_*.dll`、`cublasLt64_*.dll`）；搜索 runtime cell/substrate、`torch/lib`、`nvidia/*/bin`、`CUDA_PATH\bin`；注册 DLL 目录；用 `ctypes.WinDLL`/绝对路径预加载；缺失时给清晰错误。Go `cuda.Ensure` 要 Windows 安全（no-op 或一致检查；不要调用 `libcublas.so`/symlink）。 | 可选：(A) Windows bundle 在 runtime cell 内自带匹配 CUDA runtime DLL（推荐：自包含，避免 torch/CUDA 版本错配），(B) 依赖 PyTorch Windows wheel 的 `torch/lib` DLL（只有 CUDA major/minor 与 FlashRT tag 匹配时才安全），(C) 要求系统安装 CUDA Toolkit `CUDA_PATH`（体验最差）。同时确认 `cu130` 与 PyTorch Windows index 的映射，允许按环境覆盖。 | Windows infer 能用匹配 CUDA DLL 加载 FlashRT `.pyd`；缺少 DLL 时错误可操作；Linux 路径不变。 |
| PY-7 | M1 | Windows Python cell 的 manifest/构建/打包支持 | 为 Python bundle 增加 Windows 环境键 `sm<SM>-cu<CUDA>-windows-x86_64-py<P>`（v4 环境 overlay 可按需覆盖 `runtime`、`python_dependencies`、entry）；`flash_rt/` Python 源码保持公共。把 FlashRT pybind 输出构建为 `.pyd` 并命名 `{module}-{abi}-{env_key}.pyd`；修 `scripts/lib/native_naming.sh`、`pack_bundle.sh`（保留 `.pyd`，不要随 `.so` 删掉）、`generate_runtime_manifest.py`、`verify_native_abi.sh`、`scripts/lib/bundle_build_python.sh`/`cmake_python.sh` 和 bundle 的 `detect_platform`（输出 `windows` 而不是 `win`）。Windows 上 `pack --env-key-from-host --python-abi 312` 必须生成 Windows 键。校验各目标 bundle 的 Windows `python_dependencies`/entry 代码（见 9.1）。 | 可选：A. 同一 v4 bundle 增加 Linux/Windows 环境（推荐）；B. 单独 Windows bundle（重复 manifest/权重，仅当 Windows 依赖完全不同时）。Windows `.pyd` 要在 Windows 上用 MSVC/clang-cl 构建；WSL 不能产出 Windows PE。 | 两个 cell 都能通过 `flashcli bundle validate`；`pack --all-envs` 同时产出 Linux `.so` 和 Windows `.pyd` cell；Windows 运行能加载 `.pyd` cell。 |
| PY-8 | M1 | Python 测试与 Windows 验收 | 把硬编码 `venv/bin/python` 的测试改成平台感知（`test_bundle_requirement_import.py`、`test_deps_torch_wheel_index.py` 等）；增加 `uv`、`pythonprovision`、`venv`、`inferexec`、`native_naming`/`native_validate` `.pyd` 的 Windows 测试；增加 Windows 原生 e2e：用系统/uv Python 运行 `v4_python_echo` 的 `flashcli run`/`serve`、简单 Windows Python bundle，以及有 C 编译器时编译 `.pyd` fixture 测试。 | 可选：A. 原生 Windows CI runner/profile（推荐；必须证明 `.exe`、`Scripts\python.exe`、DLL 搜索、Ctrl+C）；B. 只做手工 Windows smoke（不足以声明发布支持）。WSL/Linux 交叉编译能捕获编译错误但无法验证运行时行为。 | Windows 编译门禁 + Windows Python e2e 通过；Linux `.so` 无回归。 |
| PY-9 | M2 | Windows CLI 发布/安装与文档 | 发布 `flashcli-windows-amd64.exe`（或文档说明源码构建）；增加 `.exe` 产物命名/selfupdate 处理；更新 `docs/architecture.md`（Windows venv 重新执行路径）、`docs/bundle_publish_standard.md`/`runtime_matrix.md`（Windows `-py312` key 与 `.pyd` 命名）、适用的 `cli_guide.md`/`environment.md`/`release_assets.md`/`installer_usage.md` 及 zh-CN 镜像。 | 可选：M0/M1 仅源码构建，M2 发布给最终用户。`install.sh` 保持 Linux-only，Windows 路径单独文档化。 | 用户能获得 `flashcli.exe`；文档与 Windows 行为一致。 |
| PY-10 | M2 | 暂缓的 native lane | Windows native-abi/native-exec 保持 fail closed 并给出清晰错误；manifest/env 校验不要把 Windows 上的它们标为已支持。等 Python infer 稳定后再考虑 loader/进程相关工作（第 2–7 节）。 | 不要让 Python infer 的 Windows 支持被 Windows loader/进程树工作阻塞；目前只需要编译 stub。 | CLI 可编译，选中 Windows native cell 时明确报不支持。 |

### 8.3 推荐的最小实施顺序

1. **PY-0 → PY-1 → PY-2（M0 用系统 Python / `FLASHCLI_PY312_BIN`）→ PY-3（或先要求 uv 在 PATH）→ PY-4 → PY-5**，先让简单 Python bundle 在 Windows 上用本地 venv 执行 `python -m flashcli_bundle.infer`。
2. 增加 **PY-6** CUDA DLL 处理，并用真实 FlashRT Windows `.pyd` 测试 cell（**PY-7**）运行生产 Python bundle。
3. 增加 **PY-8** Windows CI/e2e 和 **PY-9** 发布/文档；**PY-10** native 支持继续暂缓。

## 9. 全项目审计与计划修正（2026-12-17）

审计基线：`dev` 位于 `057807af22969ba63ac87aa81bbc927d977fd852`
（`origin/dev`、`gitee/dev` 与本地 `dev` 一致；分支已从该提交重建）。本次审计覆盖
Go CLI/host/venv/ provisioning 包、Python `flashcli_bundle` 协议/infer 代码、bundle
构建/打包/校验脚本、测试 profile/能力探测以及权威文档。下表记录已确认的事实、对前一版
计划的修正，以及重新补回计划的遗漏项。

### 9.1 已确认事实与修正

| 项目 | 审计发现 | 计划修正 |
|---|---|---|
| Windows 上的 `syscall.Exec` | Go Windows syscall 包中 `Exec` 可编译，但运行时会返回 `EWINDOWS`。因此 `inferexec` 能编译，但 Windows 上所有 `flashcli run/serve` 都会在 Python 启动前失败。 | PY-1 保留为运行时阻塞点；明确这不是编译错误。Windows 包装必须设置 `Stdin`/`Stdout`/`Stderr`、等待并透传子进程退出码，并处理 Ctrl+C 避免父进程提前退出。 |
| `inferexec.BuildEnv`  env 过滤 | 目前按大小写敏感比较父环境键；Windows 环境变量大小写不敏感。`requirements_spec.py` 的探测已清理 `PYTHONHOME`，但 `BuildEnv` 没有。Go `os/exec` 在 Windows 上按大小写不敏感去重 env。 | Windows 上按大小写不敏感清理 `PYTHONPATH`、`PYTHONSAFEPATH`、`PYTHONHOME`、`PYTHONSTARTUP`、`PYTHONUSERBASE`、`VIRTUAL_ENV` 及每个启动的 `FLASHCLI_*` 键；保持后者覆盖前者的语义。 |
| venv `Scripts` 支持 | `flashcli_bundle/infer/deps.py::_venv_root_from_python` 已同时支持 `bin` 和 `Scripts`；`venv_purelib` 使用 `sysconfig.get_path('purelib')`（Windows 正确）。只有 `go/internal/runtime.VenvPython` 和 `infer/runtime/bundle_venv.py::venv_python` 硬编码 `bin`。 | 不要重复实现 purelib 探测；只修两个解释器路径解析器以及 `ResolveBasePython`/`pythonprovision`。 |
| Windows standalone Python 资产 | GitHub `astral-sh/python-build-standalone` tag `20260602` 发布 `cpython-3.12.13+20260602-x86_64-pc-windows-msvc-install_only.tar.gz` 和 `...-aarch64-pc-windows-msvc-install_only.tar.gz`（plain 和 `_stripped` 都有）。`go/internal/pythonprovision` 的 GitHub 回退已按 `-<triplet>-install_only.tar.gz` 选择并剥离顶层 `python/` 前缀；但 `Triplet()`/`Resolve`/`installedBin`/`isExecutable`/符号链接仍是 Linux-only。 | `Triplet()` 使用 `x86_64-pc-windows-msvc`/`aarch64-pc-windows-msvc`；用测试确认归档布局（`python/python.exe`）；`Resolve` 检查 `Root()/3.12/python.exe`、`installedBin` 检查前缀根下 `python.exe`；跳过 Unix 符号链接；扩展 `scripts/mirror_python_standalone.sh` 正则/数量/manifest（当前固定期待 10 个 Linux 资产），或明确文档说明 Gitee 镜像没有 Windows 资产。 |
| `uv` Windows 准备 | `uv.platformMatch` 只接受 `manylinux`；`extractBinary` 查找裸 `uv`；`provisioned()` 检查 `tools/uv/<version>/uv`；`githubArch` 拒绝非 Linux；本次网络超时无法确认 `win_amd64` wheel 内路径，必须用真实 wheel/已知 digest 测试。`uv.Env()` 设置的 `UV_LINK_MODE=hardlink` 在跨卷/Windows ACL 下可能失败。 | 实现 `win_amd64`/`win_arm64` 匹配，解压/写入 `uv.exe`（测试真实 wheel 条目路径，例如 `.data/scripts/uv.exe`），`provisioned()` 检查 `uv.exe`，增加 Windows GitHub zip 回退或清晰错误，并让 `UV_LINK_MODE` 在 Windows 上安全（省略或从 hardlink 回退）。 |
| CUDA/PyTorch 映射 | `preflight.TorchIndexForTag`、`venv.torchIndexForTag` 和 Python `runtime/detect.py::torch_index_for_cuda_tag` 都把 CUDA tag `130` 映射为 PyTorch index `cu128`。`venv.TorchIndex` 使用只依赖 `nvcc` 的 `detectCudaTag()`（回退 `124`），忽略驱动报告的 CUDA tag。`flashcli_bundle/cuda_userland.py` 和 `go/internal/cuda` 维护两套 Unix CUDA 检查。 | PY-4 不能假设 Windows 上 `cu130` → `cu128` 一定有效：确认 Windows FlashRT `cu130` `.pyd` 是否需要 CUDA 13 DLL、以及是否存在匹配的 PyTorch Windows wheel index；优先按环境声明 `python_dependencies.torch.index` 和自包含 CUDA DLL 策略。Go preflight 与 Python activation 的 Windows DLL 策略必须一致（Go no-op + Python 检查，或共享行为）。 |
| Windows `nvidia-smi` 查询 | Go `gpu.Probe` 查询 18 个字段（含 `persistence_mode,compute_mode,compute_cap,uuid`）；Windows `nvidia-smi` 是否支持全部字段必须实测，`SMIPath` 回退硬编码 `C:\Windows\System32\nvidia-smi.exe`。Python `detect_cuda_tag_from_nvidia_smi` 只匹配 `CUDA Version:`，`shutil.which("nvidia-smi")` 无 System32 回退。`doctor.ReportHostWithPython`/`pythonDetail`/`pythonABI` 只查找 `python3`/`python`（不查找 `py`），且 Python 检查在缺失时仍显示 `OK`。 | 增加 Windows nvidia-smi smoke 测试（字段不支持时回退到精简查询）；Go/Python 都用 `%SystemRoot%\System32\nvidia-smi.exe`；Python 同时解析 `CUDA Version:` 和 `CUDA UMD Version:`。让 `doctor` 能发现 `py -3.x`/`python.exe`，如实报告缺失 Python，并输出与 `run`/`pack` 一致的 `-pyNNN` 环境键。 |
| `.pyd` 探测/失败行为 | `native.py::_load_extension_from_path` 使用 `spec_from_file_location`（`.pyd` 可能可用，但应加显式 `ExtensionFileLoader` 回退）；`_cuda_runtime_load_error` 的 token 和提示是 Linux-only（`libcublas`、`LD_LIBRARY_PATH`、`<venv>/bin/pip`）。Go `native.ProbeRuntimeABI` 用 Python 子进程运行 `importlib`，但没有调用 `os.add_dll_directory`，且忽略通用错误（包含 Windows DLL 加载失败）。 | PY-5/PY-6 必须在 Go 探测脚本和 Python 校验中都注册 DLL 目录，匹配 Windows 错误文本（`DLL load failed`、`cudart64_`、`cublas64_`、`cublasLt64_`、`cuda*.dll`），更新 Python 提示，并避免非 Windows 主机探测 Windows `.pyd`。 |
| `host.PreflightBundle` 顺序 | `HasNativeArtifacts` 为 false 时 `PreflightBundle` 提前返回；加入 `.pyd` 识别后，当 `venvPython != ""` 会调用 `hostabi.Ensure` 再调用 `cuda.Ensure`。`hostabi` 只支持 ELF，`cuda.Ensure` 当前使用 `LD_LIBRARY_PATH`/符号链接/pip `nvidia` 布局。 | `.pyd` 识别必须在同一改动中加入 Windows 保护；否则 Windows preflight 会死在 ELF/CUDA 代码中。 |
| 新的 `runtime_cache` 在 Windows | `host/runtime_cache.go` 使用 `filepath.EvalSymlinks`、拒绝符号链接、`safeUnder` 相对路径检查、`diskfree.Free`（Windows `GetDiskFreeSpaceExW` 取 `VolumeName(path)`，为空时默认 `C:`），并通过 `ResolveWeights`/`PrepareBundle` 注入 `FLASHCLI_CACHE_DIR`/`FLASHCLI_CACHE_CAPACITY_BYTES`。`ResolveWeights` 现在会调用 `EnsureRuntimeCache`。 | 增加 Windows 测试：runtime cache 创建、符号链接/junction 拒绝、非 C: 盘/UNC 路径、key 校验、磁盘空间准入、`models show` 显示、env 传递到 Python infer；确认 `flashcli_bundle` runtime cache 接受带反斜杠的 `FLASHCLI_CACHE_DIR`。 |
| Go ↔ Python 本地路径/cache 一致性 | Go `runtime.IDFromPath` 哈希 `filepath.Abs`/`EvalSymlinks` 结果；Python `preset_ref.local_bundle_id` 哈希 `Path.resolve()` 结果；Go `ref.Parse` 用 `/` 拆本地名，因此 Windows `C:\...` 本地 ref 的显示/名称与 Python 不同。v4 权重使用按源区分的 `weights_store_keys`，但 v3/本地 cache key 和 runtime-cache key 使用 `CacheKeyFor`/local ID。 | 增加 Windows 上 Go↔Python 本地 bundle ID/cache key 一致性测试（盘符大小写、反斜杠、UNC、符号链接），并修正 `ref.Parse` 本地名称处理/路径规范化，使 `models show`、权重查找和 runtime-cache key 一致。 |
| `system.requires` 在 Windows | 当前 bundle 都没有声明 `system.requires`，所以目前不阻塞。`system.Check` 查找 `cc/gcc/clang`、`c++/g++/clang++`，不认 MSVC `cl`；`system.Install` 使用 Unix 包管理器和 `os.Geteuid`。 | 对当前 bundle 保持在 M0 之外，但计划必须明确 Windows 行为：手动检查 MSVC/Windows SDK/Python headers，或给出清晰的“不支持”错误，而不是声称缺少某个 Unix 包。 |
| Windows 上的 `flashcli-bundle[infer]` 来源 | 源码 checkout 解析本地 `flashcli-bundle` 路径；独立安装的 CLI 否则回退到 `flashcli-bundle[infer] @ git+https://github.com/aodianyun/flashcli.git@...`，这要求 Windows 机器安装 `git`。`flashcli_bundle/infer/deps.py` 有同样的回退，本地路径用 `-e`；Go 传 `dir[infer]` 给 `uv`/pip。 | 修正 Windows 分发计划：随 Windows CLI 打包 `flashcli-bundle` wheel/sdist（或设置 `FLASHCLI_BUNDLE_PIP_SPEC`/install.env），或明确要求并文档化 Git for Windows。用带空格/反斜杠的本地路径测试 Go 与 Python 安装器。 |
| 测试套件可移植性 | profile 现在显式提供 `platforms.linux` / `platforms.windows` 变体；runner 默认按宿主 OS 选择，`--with-wsl` 才显式追加 Linux/WSL 覆盖。共享单测在两个平台原生运行；可运行的 Windows Go 包进入 `dev`/`pr`/`heavy`/`runtime`/`gate` 的 Windows 变体。POSIX-only conformance/integration fixture 留在 Linux 变体。 | 继续让共享测试双平台原生执行，并移植剩余平台无关 fixture，不能用 skip 隐藏。见 `docs/development_verification_standard.md`、`docs/testing_standard.md` 与 AGENTS 测试说明。 |
| bundle 自身的 Windows Python 兼容性 | 现有 Python bundle 的 `python_dependencies` 和 runtime cell 都面向 Linux（`bundles/*/release-matrix.env` 都列 `linux`/Docker 镜像）；部分固定版本包/VCS 依赖（如 GR00T、`av`、`dm-tree`、`opencv-python-headless`、`torchvision`）或 bundle 的 `run.py`/`serve.py` 可能没有 Windows wheel 或使用 POSIX-only 行为。构建辅助脚本（`scripts/lib/bundle_build_python.sh`、`cmake_python.sh`、bundle `build.sh`）在 Linux 上解析 Python headers、`id -u`/`HOME` 和 `cmake`。 | 在 PY-7/PY-8 增加逐 bundle 的 Windows 审计：声明 Windows 环境 overlay 并使用 Windows 兼容的 `python_dependencies`（或证明每个包都有 wheel），验证 entry 模块能在 Windows 导入，并给 FlashRT Python 扩展提供 Windows 构建支持与 `.pyd` staging。不要假设只加一个 `runtime` 环境就能让所有现有 Python bundle 在 Windows 工作。 |
| 文档矛盾 | `docs/architecture.md` 把重新执行命令写成 `bundle_venv/bin/python`；`docs/bundle_publish_standard.md` §5 是 `.so`/Linux-only；`docs/runtime_matrix.md` 写 OS 为 `linux-x86_64`；`docs/release_assets.md` 只发布 Linux CLI 二进制，没有 Windows 独立 CLI；`install.sh` 只支持 POSIX。 | 纳入 PY-9 文档/发布工作流，并同步英文与 `.zh-CN.md` 镜像；更新计划索引。 |

### 9.2 审计新增工作项

| ID | 优先级 | 工作项 | 详情 |
|---|---|---|---|
| PY-11 | M1 | cache/路径一致性与 Windows runtime-cache 覆盖 | 增加并修复 Windows 上 Go/Python 本地 bundle ID、`ref.Parse` Windows 路径、`runtime_cache` 路径/符号链接或 junction 检查/磁盘空间/UNC/盘符行为、`FLASHCLI_CACHE_DIR` 传递的测试。覆盖 `host/models show`、`bundle clean`、`pull` 路径。 |
| PY-12 | M1 | Windows `flashcli-bundle[infer]` 来源与安装契约 | 明确并实现 Windows CLI 安装如何获得 `flashcli-bundle[infer]`：随包 wheel/sdist、本地 checkout/`FLASHCLI_BUNDLE_PIP_SPEC`，或 Git 依赖。验证 Windows 上 `uv`/pip 本地路径引号处理；如果 CLI 随 Windows 包分发，更新 `build_windows_package.ps1`/release assets/`install.env`；文档化所选路线。 |
| PY-13 | M2 | Windows 系统能力行为（`system.requires`） | 为 `c-compiler`、`cxx-compiler`、`python-headers` 定义 Windows 语义（MSVC/Windows SDK/Python headers）或清晰 fail-closed 诊断；当前 bundle 都未声明这些，放在 Python smoke 路径之后。补测试/文档。 |
| PY-14 | M1 | 原生 Windows 平台变体、fixture 和文档 | 为 profile 增加显式 `platforms.windows` 变体（不新增 OS+语言 profile），包含共享测试、Go 包、`e2e/windows` run/serve 与 fail-closed lane、能力探测，并同步测试/验证文档与 `AGENTS.md`。 |

### 9.3 实现 ↔ 测试 ↔ 文档对应关系（必须一起交付）

| 实现区域 | 必须的测试 | 必须的文档 |
|---|---|---|
| CLI Windows 编译 stub/loader 拆分、`inferexec` Windows 进程包装 | `GOOS=windows go build ./cmd/flashcli`；Windows 单测覆盖 stdout/stderr/退出码/Ctrl+C；Windows 与 Linux 的 `inferexec` 测试 | `docs/architecture.md`（重新执行流程 + Windows venv 路径）、`docs/cli_guide.md`（Windows 用法/错误语义） |
| `runtime.VenvPython`、`bundle_venv.venv_python`、`ResolveBasePython`、`pythonprovision`、`uv` | Windows 测试覆盖 `Scripts\python.exe`、`py`/`python` 发现、`uv.exe` 解压/provisioned 路径、Windows standalone triplet/布局、`UV_LINK_MODE`；Linux 回归测试 | `docs/environment.md`、`docs/cli_guide.md`、`docs/bundle_builder_guide.md`（构建/provision 环境）、`docs/plans/windows_native_bundle_plan.*` |
| GPU 探测、环境键选择、`venv.TorchIndex` | Windows nvidia-smi fixture/单测（UMD 版本行、System32 回退、不支持的查询字段）、Windows 环境键（`-windows-x86_64-py312`）选择、按环境 torch-index 测试 | `docs/architecture.md`、`docs/runtime_matrix.md`、`docs/environment.md` |
| `.pyd` 命名/校验/加载、Windows DLL 目录、CUDA DLL 处理 | `.pyd` 命名/校验 Go+Python 测试、跨 OS 跳过测试、带 DLL 目录的 Windows `.pyd` 加载测试、CUDA 错误分类测试、Linux `.so` 回归 | `docs/bundle_publish_standard.md` §4.2/§5/§6、`docs/bundle_execution_abi.md`（构件/扩展名）、`docs/runtime_matrix.md` |
| Windows Python bundle manifest/构建/打包 | 两个 cell 的 `bundle validate`、含 `.so` + `.pyd` 的 `pack --all-envs` fixture、校验脚本测试、manifest 环境选择测试、`.pyd` 命名 pytest 单测 | `docs/bundle_publish_standard.md`、`docs/runtime_matrix.md`、`docs/bundle_builder_guide.md`、bundle `README.md`/`BUILD.md` 及 zh-CN |
| Windows CLI 发布/安装/分发（`flashcli.exe`、`flashcli-bundle[infer]` 来源） | release/evidence/checksum 测试、Windows 打包 smoke（`flashcli version`、`run`/`serve`、`upgrade` 安全拒绝/替换）、如打包则测试安装器 | `docs/release_assets.md`、`docs/installer_usage.md`、`docs/cli_guide.md`、`docs/release_verification_standard.md`、安装/README 文档及 zh-CN |
| 仅测试 profile/文档改动 | `scripts/test.py --list-steps` / profile 能力测试、Windows profile e2e | `docs/development_verification_standard.md`、`docs/testing_standard.md`、`AGENTS.md` Windows 测试说明 |

### 9.4 审计结论

Python 优先的方向正确，但实施前应按 **PY-0…PY-14 + 上述修正** 执行，而不只是
PY-0…PY-10。最高风险的遗漏包括：Windows `inferexec` 运行时语义（不是编译问题）、
`uv`/standalone Python 的 Windows 准备细节、CUDA tag 与 PyTorch index/DLL 对齐、
两个实现中的 `.pyd` 探测/DLL 目录处理、新的 `runtime_cache` 路径规则、Windows 上
`flashcli-bundle[infer]` 的分发来源，以及缺少原生 Windows 测试 profile。以上都已纳入
修订后的清单和映射表。


## 10. 实现状态（2026-12-18）

Python 优先的 Windows 路径已实现，并在原生 Windows 主机（RTX 4060 / Python 3.11 /
CUDA 130 与 RTX 3060 / Python 3.12 / CUDA 130）上验证：`dev`、`heavy`、`gate` 的
Windows 变体均原生通过（共享 unit/contract 测试、Windows Go 包、原生 Python infer
E2E 与 cargo 测试）；Linux 变体保留 GPU 门禁。Windows `native-abi`/`native-exec`
仍暂缓并 fail closed。旧的 `windows-python` profile 已取消，改用显式平台变体；
`--gpu` 已删除（GPU block 默认必需，`--skip-gpu` 为显式、记录的豁免）。

| ID | 状态 | 已落地 / 剩余 |
|---|---|---|
| PY-0 | 完成 | `nativeabi`、`cuda` 使用 build-tagged loader；Windows 上 `cuda.Ensure` 为 no-op；native lane 返回明确不支持错误；`GOOS=windows go build ./cmd/flashcli` 通过。 |
| PY-1 | 完成 | `inferexec` 拆分 Unix `syscall.Exec` 与 Windows 子进程（继承 stdio/env、透传退出码、处理 Ctrl+C）；`BuildEnv` 在 Windows 忽略大小写剥离键，并剥离 `PYTHONHOME`/`PYTHONSTARTUP`/`PYTHONUSERBASE`；Windows 测试覆盖退出码 0/7。 |
| PY-2 | 完成 | bundle venv 使用 `Scripts\python.exe`；优先 `py -3.x` 再 `python` 发现；`pythonprovision` 支持 Windows triplet、根目录布局、文件存在即视为可执行、跳过符号链接；镜像脚本要求 10 个 Linux + Windows x86_64 资产（tag `20260602` 实际有 9 个 Windows 资产：上游未发布 3.10 aarch64 Windows）。 |
| PY-3 | 完成 | uv 支持 `win_amd64`/`win_arm64` wheel、写入 `uv.exe`、Windows GitHub zip 回退，且 Windows 不强制 `UV_LINK_MODE=hardlink`。真实 Windows 运行已从 PyPI 索引准备 uv 0.13.15。 |
| PY-4 | 完成 | Python infer 接受 `windows`，通过 `%SystemRoot%\System32` 查找 `nvidia-smi`，解析 `CUDA UMD Version:`/`CUDA Version:`；Go `doctor` 解析 `py -3.x`；`venv.TorchIndex` 使用检测到的 CUDA tag。Windows 上验证 host key `sm89-cu130-windows-x86_64-py311`。 |
| PY-5 | 完成 | Go + Python 支持 `.pyd` 命名/校验/探测/加载，注册 Windows DLL 目录（`os.add_dll_directory` + 子进程 `PATH`），Windows 跳过 ELF host ABI 检查，跨 OS 跳过扩展探测；`bundle validate` 现在拒绝 Windows cell 中的 `.so` 与 Unix cell 中的 `.pyd`；已补测试。 |
| PY-6 | 完成（已在 RTX 3060 验证并修正打包） | Python activation 发现/预加载 Windows CUDA DLL（`cudart64_*`/`cublas64_*`/`cublasLt64_*`，runtime/substrate、`torch/lib`、`nvidia/*/bin`、`CUDA_PATH\bin`）并给出可操作错误；Go `cuda.Ensure` 在 Windows no-op。2026-12-18 已在原生 Windows RTX 3060 主机（SM86、Python 3.12、CUDA 130）验证。打包审计发现初始 `xym/OmniVoice:1.0.3` 的 Windows cell 使用 `.so` 文件名的 PE 映像（不符合 Windows 必须用 `.pyd` 的规则），工作副本还含 `__pycache__`；修正后的 48 文件完整 bundle（4 个环境 cell、Windows `.pyd` 命名、`flash_rt/` 仅 Python 源码、无 `__pycache__`/`.pyc`）通过完整 `bundle validate`、`run`（10.40 s 24 kHz WAV，accuracy 0.99/seed 42，RTF 0.168，峰值分配 2564 MiB）与 `serve` `/health` + `/v1/audio/speech`（WAV SHA256 完全相同）以及 TTS 负向检查。证据：`dist/acceptance/omnivoice-3060-compliant-20261218/`。FlashHub `1.0.3` 仍需 bundle 维护者重新上传修正后的目录树。 |
| PY-7 | 暂缓（共享部分已完成） | 共享 pack/verify/manifest 脚本已支持 `.pyd`/Windows（`pack_bundle.sh` 支持 `--os-name/--arch`）；共享校验器现在强制 `.so`/`.pyd` 扩展名与 OS 匹配；现有 `bundles/` 保持 Linux-only 与原有 POSIX 构建脚本。专用 Windows bundle 示例与 MSVC/clang-cl FlashRT `.pyd` 构建流程明确**不做**（维护者决定，2026-12-18）。 |
| PY-8 | 完成 | 单测平台化，增加 Windows `.pyd`/DLL/uv/provision/venv 测试，以及原生 Windows E2E（`e2e/windows`：真实 `Scripts\python.exe` 的 `flashcli run` + `serve`、本地 bundle venv、`/health`），通过 `dev`/`heavy`/`gate` 的 Windows 变体运行。 |
| PY-9 | 完成 | `scripts/build_go.sh` 构建 `flashcli-windows-amd64.exe`；`scripts/release_go.sh` 在完整 release 中打包上传该资产；`selfupdate.AssetName` 使用 `.exe`；`flashcli upgrade` 通过 `.old` 备份替换运行中的 Windows `.exe` 并在下次启动清理；文档与发布测试已更新。 |
| PY-10 | 完成 | Windows `native-abi`（loader/CLI 错误）与 `native-exec`（`nativeexec.Start`）明确 fail closed 并返回不支持错误；已加测试。 |
| PY-11 | 完成 | `ref.Parse` 处理 Windows 盘符/混合分隔符路径；Go/Python local bundle ID 测试；`runtime_cache` 拒绝 Windows junction/reparse link（`isLinkLike`），Windows runtime-cache/路径/env 传递测试通过（E2E 断言 `FLASHCLI_CACHE_DIR` 位于 `models/derived`）。 |
| PY-12 | 完成 | 独立 `flashcli-windows-amd64.exe` 按 `FLASHCLI_BUNDLE_PIP_SPEC`、本地 checkout、exe 同目录或 `FLASHCLI_HOME/lib` 下的预构建 `flashcli_bundle-*.whl`、已配置 git fallback 的顺序解析 `flashcli-bundle[infer]`。桌面安装包和 Windows embed zip 已在 `payload/` 内附带 wheel。已验证脱离源码 checkout 的独立副本（exe 同目录带 wheel）可执行 `version`、`doctor`、`run`；单测覆盖两处 wheel 查找位置。 |
| PY-13 | 完成 | Windows 系统能力检查 `cl`/`clang-cl`/`clang`/`gcc`，给出 Visual Studio Build Tools 提示，自动安装明确 fail closed；已加测试。 |
| PY-14 | 完成（`.pyd` fixture 可选） | 新增显式 Windows 平台变体、平台感知能力探测、`e2e/windows` 模块/E2E、测试/验证文档与 `AGENTS.md`；编译 `.pyd` fixture 在具备 C 工具链时可选。 |

验证命令：

```bash
python scripts/test.py dev
python scripts/test.py heavy
python scripts/test.py gate
```

当前验证状态：Windows `gate` 变体运行共享 unit/contract/parity 测试、CLI 集成与离线
sync、原生 `run`/`serve`/`upgrade` E2E、真实 GPU doctor 验收、Windows 可运行 Go 包及
cargo 测试。Linux `dev` 变体通过显式 WSL 执行验证。默认阶段复用已通过重跑 `gate` 验证；
`--with-wsl` 聚合和 Linux release fail-closed 行为由 runner 测试与 WSL 验证覆盖。已完成
Ubuntu 22.04 包构建（amd64 + arm64）及 Linux amd64 安装 smoke 验证；新测试规范要求
构建/安装 smoke 在专用一次性 22.04 测试发行版/VM 中运行并完整清理。3060 OmniVoice
打包审计与修正后复测见上方 `PY-6`（`dist/acceptance/omnivoice-3060-compliant-20261218/compliance.json`
与 `summary.json`）；FlashHub pull 缓存只下载当前选中的环境，因此对缓存目录执行
`bundle validate` 会把其他声明环境报为缺少 entry 文件，应校验完整 bundle 源目录。
干净 Windows VM 矩阵（FLASHTEST-VHD 的 `clean-no-wsl-v2`/`clean-no-wsl-v3`/
`installed-logon`/`wsl-ready-logon` checkpoint）已于 2026-12-18 通过 01-08 场景。
Windows `install_smoke` 构建两种安装器并写入 `dist/windows-package.json` 与
`dist/windows-wsl-package.json`；clean-VM 验证使用两个 checkpoint（native 为
`clean-no-wsl-v3`，WSL 为 `wsl-ready-logon`），要求带 Hyper-V 访问的管理员 shell 和
`FLASHCLI_WINDOWS_INSTALL_SMOKE_VM=FLASHTEST-VHD`。2026-12-21 两种形态均已在
`FLASHTEST-VHD` 的最终审查树上通过：native 使用 `clean-no-wsl-v3`，WSL 使用
`wsl-ready-logon`；两份 evidence 均记录 `install_smoke=true`、`cleanup_ok=true`、
`host_install_override=false` 与 `clean_vm.cleanup_ok=true`。宿主 smoke 仍是开发回退
且不是 release 证据。`desktop` profile 通过 `tests/e2e/desktop/run_desktop_acceptance.py` 自动准备
一次性 `windows-wsl` daemon（当前 Linux 二进制、在 `flashserver_test_ubuntu24` 的只读
基础 home 上用 overlay 创建本次 home、仅 WSL 无法直连 FlashHub 时自动起宿主回环代理、
开始前清理残留状态、退出时完整卸载并终止发行版；原生 Windows/Linux 自动目标预留）。
单模型 UI 流程（preload/models/request/app/ui）可重跑通过，无需手工启动 daemon。
原生 Windows 实现在第 12 节。Windows `gate` 已原生运行平台感知的 `internal/server`
gateway/scheduler/API 测试；通过原生 `flashserver` daemon 的真实模型请求 E2E 仍未闭合。
桌面 UI Automation 仍默认 `windows-wsl`。新 HEAD 的最终全平台 fresh
`release`（`scripts/test.py` 要求 commit 已在 `origin/dev` 上）以及向 `dev` 的 PR
仍是后续项。

## 11. 仓库内 bundle 的 Windows 支持矩阵（2026-12-18）

决策：本版本中签入 `bundles/` 的 bundle 保持 **Linux-only**。它们只声明 Linux
环境键，使用 POSIX shell/CMake 脚本构建 FlashRT `.so` cell，且对应的 Windows 依赖与
运行时 cell 尚未构建或验证。共享 pack/manifest 辅助脚本已经支持 Windows（`.pyd` 或
PE `.so` cell、`--os-name/--arch`），因此后续可在不向 Go host 添加模型专属逻辑的前提下
逐 bundle 推进。

| Bundle | 入口 / 声明环境 | Windows 状态 | 支持 Windows 前的主要缺口 |
|---|---|---|---|
| `groot_n16` | Python script，`sm120-cu130-linux-x86_64-py312` | Linux-only（未宣称支持） | 缺少 Windows FlashRT cell、MSVC 构建产物、GR00T 依赖的 Windows wheel 审计 |
| `groot_n17` | Python script，`sm120-cu130-linux-x86_64-py310` | Linux-only（未宣称支持） | 同上，另需 `dm-tree`/`av`/OpenCV Windows wheel 审计与 POSIX 构建脚本改造 |
| `higgs_audio` | Python engine，`sm120-cu130-linux-x86_64-py310` | Linux-only（未宣称支持） | 缺少 Windows FlashRT cell 与 Windows bundle 构建流程 |
| `pi05_libero` | Python engine，`sm120-cu130-linux-x86_64-py312` | Linux-only（未宣称支持） | 缺少 Windows FlashRT cell、MSVC 产物与 POSIX 构建脚本改造 |
| `pi05_libero_nexus` | native-abi，`sm120-cu130-linux-x86_64` | Windows 上 fail-closed | Windows `native-abi` lane 明确暂缓并 fail closed |
| `qwen36_27b_nvfp4` | Python engine，`sm120-cu130-linux-x86_64-py312` | Linux-only（未宣称支持） | 缺少 Windows FlashRT kernel/DLL cell 与 MSVC 构建流程 |
| `qwen3_8b_nvfp4` | Python engine，`sm120-cu130-linux-x86_64-py312` | Linux-only（未宣称支持） | 同 `qwen36_27b_nvfp4` |
| `qwen3_vl_8b_nvfp4` | Python engine，`sm120-cu130-linux-x86_64-py312` | Linux-only（未宣称支持） | 同上，另需视觉依赖 wheel 审计 |
| `wan22` | Python engine，`sm120-cu130-linux-x86_64-py310` | Linux-only（未宣称支持） | 缺少 Windows FlashRT cell、Python 3.10/3.12 wheel 审计与 POSIX 构建脚本改造 |
| `xym/OmniVoice:1.0.3`（外部，不在 `bundles/`） | Python engine，`sm86-cu130-windows-x86_64-py312`（另有 Linux 环境） | **修正打包后已在 RTX 3060 Windows 验证**（2026-12-18） | Windows SM86 cell 现已使用 `.pyd` 名称且无 pycache；FlashHub `1.0.3` 仍需维护者重新上传修正后的目录树 |

外部 OmniVoice Windows cell 的验证结果见第 10 节；修正后的目录树通过通用/TTS
打包清单以及共享 `bundle validate` 的 OS 扩展名规则。

## 12. 原生 Windows 全栈实现状态（2026-12-18）

原生 Windows 运行时/Agent/Setup/桌面/安装器路径已在分支
`docs/windows-native-bundle-assessment` 实现，同时保留既有 WSL 形态：

- **原生守护进程**：`flashserver-windows-amd64.exe` 成为 Go 发布构建目标
  （`build_go.sh`、`build_windows_package.ps1`），在
  `FLASHCLI_HOME/flashserver/instance.lock` 获取每用户单实例锁，直接在 Windows
  提供 `/health`、`/api/v1/*`、`/v1/*`，并把模型子进程放入 kill-on-close Job Object
  （`go/internal/winjob`、`go/internal/modelrun/process_windows.go`）；不探测、不调用
  WSL。
- **原生 Agent**：`flashserver-agent --backend native` 在 kill-on-close Job Object
  中持有每用户唯一 `flashserver.exe`，读取一次性
  `FLASHCLI_HOME/flashserver/start-once` 标记用于安装/修复启动，读取独立自启动标记
  （`FLASHCLI_HOME/flashserver/autostart`），提供原生状态/启动/停止/重启/自启动/日志。
  Agent 存活期间不会持续监控并自动重启崩溃的 daemon。
  `--backend wsl` 保留 WSL/systemd 适配器。
- **原生 setup**：`flashserver-setup --backend native` 是 Windows 默认后端：当前用户
  安装到 `%LOCALAPPDATA%\Programs\flashcli-server`，配置/客户端状态在
  `%LOCALAPPDATA%\flashcli-desktop`，`FLASHCLI_HOME` 在 `%USERPROFILE%\.flashcli`，
  协议 wheel 复制到 `FLASHCLI_HOME/lib`，隐藏的 `wscript.exe` 包装脚本注册到当前用户
  `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 登录项（`ONLOGON` 计划任务需要
  管理员权限，会破坏免管理员约定），服务控制不触发 UAC，支持 `--no-service`、
  `--start-service`、`--stop-service`、`--enable-autostart`/`--disable-autostart`、
  `--uninstall --purge-*`。`Detect` 不再探测 WSL。
- **桌面端**：Windows 原生模式由 `%LOCALAPPDATA%\flashcli-desktop\config.json` 存在或
  Agent 报告 `backend: native` 判定；隐藏 WSL 资源面板/复选框，不再调用 `wsl.exe`，
  启停/自启动走 Agent/setup 原生路径。WSL 模式保留。
- **安装器**：构建两个互斥的 Inno 安装器：
  `flashcli-desktop-setup-windows-amd64.exe`（默认原生、最低权限、
  `%LOCALAPPDATA%\Programs\flashcli-server`）和
  `flashcli-desktop-setup-windows-wsl-amd64.exe`（管理员、WSL）。两者都会检测另一种
  形态并提示先卸载，且可选择清理旧数据。clean-VM 冒烟
  （`tests/release/windows-vm/scenarios/11-installer-smoke.ps1`）按形态分支：原生在无
  WSL checkpoint 验证不调用 `wsl.exe`、无计划任务、HKCU 登录项、Agent/daemon 健康与
  清理；WSL 保留一次性发行版流程。证据拆分为 `dist/windows-package.json`（原生，含
  embed 哈希）与 `dist/windows-wsl-package.json`（WSL）；`release_go.sh` 同时校验两者，
  host-embed zip 同时包含原生 Windows 与 Linux（WSL）payload。
- **新增测试**：Windows 原生适配器测试（`runtimecontrol`）、原生 setup 的
  no-service/资产/清理测试（`setup`）、Windows Job Object 测试（`winjob`）、扩展的
  Windows setup 包测试脚本、安装器/发布静态策略测试，以及真实非管理员原生生命周期
  E2E（`tests/e2e/windows/test_native_runtime_lifecycle.py`），覆盖安装、HKCU 登录项、
  自启动切换、经 Agent API 启停、Agent 崩溃后 Job Object 清理和卸载 purge。该 E2E 已在
  Windows 主机通过且未影响宿主已有 Agent；两个安装器均已用 Inno Setup 6.7.3 编译并包含
  预期 payload 资产。
- **最新本地验证（2026-12-21）**：
  `tests/e2e/windows/test_native_runtime_lifecycle.py` 及 unit/script 策略与 profile
  测试通过；`desktop` cargo 测试通过（84 passed）。生命周期 E2E 还覆盖自启动禁用时的
  修复启动、VBS 监督循环清理与 Agent 单实例行为。`internal/server` 的
  gateway/scheduler/API 测试已改为平台感知夹具并纳入 Windows `dev`/`pr`/`heavy`/`gate`；
  `flow_linux_test.go` 仍为 Linux-only 进程启动覆盖。最终 Windows gate 已通过
  （480 个 pytest、含 `internal/server` 的全部 Windows Go 包、84 个 cargo 测试）；
  改动 Go 包的 `go vet` 也通过。clean-VM `install_smoke` 在最终审查树通过两种形态：
  native 使用 `clean-no-wsl-v3`，WSL 使用 `wsl-ready-logon`，`cleanup_ok=true`、
  `host_install_override=false`。native clean-VM 运行暴露并修复了两个缺陷：
  `Start-Process -Wait` 会等待 Agent/daemon 子孙进程；native Inno 进度解析把 PHASE
  消息文本也计入了百分比字段。完整 `dev` profile 未重跑。
- **审查后续修复（2026-12-21，仅 feature 分支）**：将 `venv`/`pythonprovision`
  中可移植测试移出 `!windows` 标签；Windows 现在复用或终止 PID 记录前校验预期可执行
  文件（`go/internal/winproc`，并覆盖 stale/复用 PID 测试）；`flashserver-setup` CLI
  通过已安装产品登记、已安装形态标记和磁盘安装状态，拒绝会混装 native 与 WSL 形态的
  Windows 安装/修复；原生生命周期 E2E 新增
  Agent-managed `/v1/runtime/ensure` 覆盖（setup 以 `--agent-managed` 运行、不替换
  正在运行的 Agent、由 Agent 启动 daemon，第二次 ensure 幂等）。定向测试通过：
  `go test ./internal/venv ./internal/pythonprovision ./internal/winproc
  ./internal/runtimecontrol ./internal/setup ./cmd/flashserver-setup`，以及
  `tests/e2e/windows/test_native_runtime_lifecycle.py` 中两个聚焦 E2E 测试。这些代码
  改动之后没有重新运行完整 `gate` 或 clean-VM；上文的完整 Windows gate/clean-VM
  证据是在本次审查后续之前（合并历史之前）采集的，记录在 `dist/test-reports/` 与
  `dist/windows*-package.json` 证据文件中。
- **Linux/WSL 补验（2026-12-21）**：在 WSL（`flashserver_test_ubuntu24`，Linux amd64，
  Go 1.24.5）运行受影响包时，发现可移植测试拆分造成的纯测试编译问题：
  `protocol_test.go` 与 `installer_test.go` 重复声明 `captureRunner`，且 Unix
  `venv_test.go` 缺少 `failRunner`。已在合并历史前修复；现在 WSL 中
  `go test -count=1 ./internal/venv ./internal/pythonprovision
  ./internal/runtimecontrol ./internal/setup ./internal/winproc` 通过。Linux
  生产代码未改，Linux stub 构建仍通过。
- **剩余验证**：通过原生 Windows `flashserver` daemon 发起真实模型请求的 E2E 以及
  原生桌面 UI Automation 目标仍未完成。当前主机为 RTX 4060（SM89），本地 OmniVoice
  bundle 的 Windows cell 只有 SM86 且没有缓存权重；RTX 3060（SM86）测试主机已有缓存
  的 Windows OmniVoice bundle/运行时/权重，但该主机正被同事使用，真实模型请求验证
  已暂停。仍需通过原生 daemon 成功发起真实请求。桌面 UI Automation 仍默认
  `windows-wsl`；native 自动目标尚未实现，需要原生 provisioning 和缓存 serve 模型。
  完整全平台 `release`（含 Linux/WSL 半边）仍需通过批准的 PR 合入 `origin/dev`；
  未发布，未修改 `main`/`dev`；合并后的审查后续历史仅推送到远程 feature 分支。
