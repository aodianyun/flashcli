# 开发验证规范

<p align="right"><a href="development_verification_standard.md">English</a> · <strong>简体中文</strong></p>

本文是**合并到 `dev` 之前**验证变更的权威流程。发布门禁是另一套流程，见
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md)。
新增或修改测试的规范见 [testing_standard.zh-CN.md](testing_standard.zh-CN.md)。

测试体系有三个维度：

| 维度 | 表达 | 位置 |
|---|---|---|
| **层级 tier** | 执行边界与隔离 | `tests/` 下第一层目录 |
| **模块 module** | 归属与功能域 | `tests/` 下第二层目录 |
| **Profile** | 所需能力与选中的模块 | `tests/profiles.json` |

Profile 选择一组 `(tier, module)` 路径。被选中但无法运行的测试是**失败**，不是
skip；不在 profile 中的测试**不收集**。

## 1. 分支与提交规则

- 默认从 `dev` 拉 `feat/<topic>` 或 `fix/<topic>` 分支，PR 回 `dev`。
- **绝不直接提交或推送 `dev`。** `dev` 只接受 PR，包括所谓“本地”维护、版本号
  变更和 release notes。请在本地分支完成改动，经评审后由 PR 合入。不在
  `origin/dev` 上的提交不能作为发布 tip：`scripts/test.py release` 会拒绝启动
  门禁，除非 HEAD 可从 `origin/dev` 到达。
- 绝不直接提交 `main`。`dev` → `main` 由维护者批准并**只做 fast-forward**，
  不 squash、不生成 merge commit；见
  [CONTRIBUTING.md](../CONTRIBUTING.md#git-workflow)。
- 一个提交只做一个逻辑变更，不要把无关代码、重构和文档混在一起。

## 2. 前置条件

| 要求 | 说明 |
|---|---|
| Go >= 1.24 | 辅助脚本可用 `GO=/path/to/go` 指定二进制。 |
| `flashcli-bundle` 可编辑安装 | `pip install -e "./flashcli-bundle[infer,test]"`。 |
| Rust MSVC（仅桌面端） | 在 `desktop/` 执行 `cargo test`。 |
| Linux 或 WSL | 集成和端到端测试运行真实 Linux 二进制。 |
| root / 管理员 shell | release 打包 target 会安装原生包做强制 smoke；Windows release 使用管理员 shell，WSL 默认以 root 运行（`FLASHCLI_WSL_USER` 可覆盖）。 |
| NVIDIA GPU（scheduler profile） | `nvidia-smi` 必须能看到设备。 |
| 网络（flashhub/release） | FlashHub、ModelScope、HuggingFace、PyPI。 |

只构建测试用二进制：

```bash
bash scripts/build_dev_bins.sh
```

产出 `dist/go/flashcli-linux-amd64` 和 `dist/go/flashserver-linux-amd64`。
**不要**为了测试运行 `scripts/build_go.sh`：它构建 Linux amd64/arm64 和 Windows
setup 发布资产，pytest 一个都用不到。

## 3. 测试目录

```text
tests/
  unit/
    bundle/        bundle manifest、依赖、infer、runtime layout
    models/        bundle 内模型辅助逻辑
    runtime/       CUDA userland、native ABI、注册顺序
    scripts/       构建脚本 bootstrap
    serve/         host 自有的 OpenAI/Anthropic 协议
  contract/
    conformance/   命令面与 execution-ABI 对等
  integration/
    apps/          apps API + fake FlashHub
    cli/           真实 CLI 接口
    server/        真实 flashserver API
    serve/         真实 ServeEngine 协议矩阵
    sync/          离线 FlashHub 同步
  e2e/
    gateway/       真实 daemon 网关 + scheduler 子进程
    bundle/        真实 bundle run/serve
    scheduler/     真实 GPU 调度 + host GPU 上报
    flashhub/      live FlashHub/PyPI 契约
    runtime/       install/runtime 矩阵
    flashrt/       真实 FlashRT 头文件与 ABI echo
    desktop/       Windows UI Automation
  release/         发布构建、安装与产物检查
  bench/           仅 benchmark 辅助测试
  support/         路径、能力检查、fake 服务
  profiles.json    profile 与模块注册表
```

Go 测试保留在对应 package 下（`go/internal/*`）。聚焦 profile 使用
`go test ./internal/<area>/...`；默认 Go 套件是 `go test ./...`。

## 4. Profiles

`tests/profiles.json` 是唯一事实来源。每个 profile 声明所需能力和选中的路径或模块。

| Profile | 选择 | 要求 | 用途 |
|---|---|---|---|
| `dev` | `unit/**`、`contract/**` | Linux/WSL、Go、C 编译器、test extras | 每次修改 |
| `pr` | unit、contract、integration | Linux、Python 3.12、dev 二进制 | PR / 合并 `dev` 前 |
| `gateway` | gateway 模块 | Linux、dev 二进制 | 网关/API 改动 |
| `scheduler` | scheduler 模块 + 真实 GPU 脚本 | GPU、网络、宿主 ABI、dev 二进制 | 调度/网关放置改动 |
| `heavy` | unit、contract、integration、gateway、bundle | Linux、Python 3.12、PyPI 索引、test extras | 合并 `main` / RC 前 |
| `flashhub` | live FlashHub、PyPI | 网络、PyPI 索引 | nightly / 发布前 |
| `github` | uv GitHub release fallback | GitHub 可达 | GitHub fallback 改动 |
| `runtime` | runtime 矩阵 | root、C 编译器 | 安装/runtime 改动 |
| `flashrt` | FlashRT ABI echo | FlashRT 头文件 | native ABI 改动 |
| `desktop` | 真实 Windows UI Automation，拆分为 preload/unload、UI、scheduler 流程（每流程超时） | Windows、已构建 exe、桌面 API + 三个已缓存 model id、GPU | 桌面端改动 |
| `release` | 单一 profile + target：`gate`（unit、contract、integration、gateway、bundle、flashhub、release、桌面 `cargo test`，检测到 GPU 时自动加入调度矩阵）；`linux` / `linux-arm64` / `windows`（平台打包）。直接运行 `release` 会跑门禁 + 当前宿主的全部适用打包 target；`--target` 收窄运行范围 | 按 target 决定 | 发布门禁与平台打包 |
| `bench` | benchmark 辅助 | — | 手动性能工作 |
| `coverage` | 所有 Go 包 | Go | 高风险改动前的覆盖率审查 |

在仓库根目录运行：

```bash
bash scripts/test.sh dev
bash scripts/test.sh pr
bash scripts/test.sh gateway
bash scripts/test.sh scheduler
bash scripts/test.sh heavy
bash scripts/test.sh flashhub
bash scripts/test.sh github
bash scripts/test.sh runtime
bash scripts/test.sh desktop
bash scripts/test.sh release                       # Linux amd64：gate + linux + linux-arm64
bash scripts/test.sh release --check-env           # 只探测发布环境
bash scripts/test.sh release --list-steps          # 打印可执行发布计划
bash scripts/test.sh release --target gate         # 只跑门禁
bash scripts/test.sh release --gpu                 # 选中 target 必须包含 gate
bash scripts/test.sh release --target linux
bash scripts/test.sh release --target linux-arm64
python scripts/test.py release                     # Windows：WSL 跑 Linux target + 本机 windows
python scripts/test.py release --target windows    # Windows：只跑本机打包
bash scripts/test.sh coverage
bash scripts/test.sh gateway scheduler
bash scripts/test.sh pr --module gateway
```

`release` 是一个 profile，不是一组 profile。直接运行 `release` 是**当前宿主上最完整的
运行**：

- `release`（Linux amd64）：`gate` + `linux` + `linux-arm64`。先跑完整宿主门禁
  （检测到 GPU 时自动运行调度矩阵），再构建原生 amd64 包和交叉 arm64 包。
- `release`（Linux arm64）：`gate` + `linux`；原生 `linux` target 已构建 arm64，
  因此省略交叉 `linux-arm64` target。
- `release`（Windows）：先在 WSL 中运行 Linux 的 `gate` + `linux` + `linux-arm64`，
  再在本机运行 `windows` 打包。Windows 发布机必须有可用的 WSL。`FLASHCLI_WSL_DISTRO`
  可指定发行版；否则运行器在 `D:\WSL` 下创建/复用一次性
  `flashserver_test_ubuntu24`（见“Windows 开发执行”）。缺少 WSL 是硬失败，不会
  静默跳过 Linux。Linux **安装包**构建仍要求 Ubuntu 22.04 构建机/发行版。
- `release --target gate`：只跑门禁。
- `release --target linux` / `--target linux-arm64`：只构建对应 Linux 安装包。除非同时
  选中 `gate`，打包 target **不包含**门禁。
- `release --target linux,linux-arm64`：两个 Linux 包，不含门禁。
- `release --target gate,linux`：门禁 + Linux amd64 包。

`--target` 会整体覆盖默认选择，可重复或逗号分隔。Linux 上，target 没有 `platform`
限制、或 `platform` 为 `linux` 时即为宿主适用；Windows 上 Linux target 通过 WSL
适用，runner 会拆成 WSL 子进程 + 本机 Windows target。默认选择全部宿主适用的 target。

`release --gpu` 把 GPU 调度矩阵变为**硬要求**，无 GPU 直接失败；且只有选中 target 包含
`gate` 时才有效。Linux 和 Windows 的直接 `release` 都包含 `gate`（Windows 会把
`--gpu` 转发给 WSL 门禁），所以两边 `release --gpu` 都可用。若只想强制矩阵而不打包，
用 `release --target gate --gpu`。

`scheduler` / `release --gpu` 矩阵会加载公共 bundle；GPU 宿主需提供它们要求的
glibc/libstdc++ 版本（例如 Ubuntu 24.04 或 NVIDIA PyTorch 容器）。构建 Ubuntu
22.04 安装包不受影响。

`gateway scheduler` 取两个 profile 的并集。`--module` 与当前 profile 取交集，因此
`pr --module gateway` 只运行既属于 `pr` 又属于 gateway 的路径。

### Windows 开发执行

Windows 上，所有要求 Linux 的 profile（`dev`、`pr`、`gateway`、`scheduler`、
`heavy`、`flashhub`、`runtime`、`flashrt`、`github`、`coverage`）都会交给 release
使用的同一个一次性测试发行版（`flashserver_test_ubuntu24`，见 §7）。`desktop`
（Windows UI Automation）和 `bench` 保持原生运行。`--list`/`--list-steps` 只查看计划，
不创建发行版。`FLASHCLI_TEST_WSL_DISABLE=1` 可强制原生执行用于调试；通常会因
`linux` 能力检查失败。runner 会把 PyPI/代理/HuggingFace 和测试超时变量转发进 WSL；
路径类变量（`FLASHCLI_ACCEPTANCE_HOME`、`FLASHCLI_TEST_PY312`、
`FLASHRT_INCLUDE_DIRS`）必须已经是 WSL 路径。发行版内的
`~/.flashcli/mirror.env` 同样生效。

`scripts/verify_e2e.sh` 是兼容包装：

| 调用 | Profile |
|---|---|
| `verify_e2e.sh` | `pr` |
| `verify_e2e.sh --heavy` | `heavy` |
| `verify_e2e.sh --heavy --network` | `release`（完整宿主） |
| `verify_e2e.sh --heavy --network --gpu` | `release --gpu` |
| `verify_e2e.sh --network` | `pr flashhub` |

## 5. 零 skip 契约

required profile 必须满足 `skipped == 0`。

1. 缺少能力在**收集前**检查，并以 `[test-profile] ERROR` 退出，绝不变成 skipped。
2. required 套件禁止使用 `pytest.skip`、`pytest.mark.skipif`、
   `pytest.importorskip` 或环境变量门控。
3. 平台相关测试通过目录/profile 或 Go build tag 排除，因此不会被收集。
4. Go live/benchmark/GitHub 测试使用 `//go:build live`、`//go:build bench` 或
   `//go:build github`；默认 `go test ./...` 没有 skip。
5. `xfail(strict=True)` 只允许用于有 issue 链接和到期时间的已知 bug，不能用于
   缺环境。
6. `--allow-skips` 只是本地调试逃生口，PR 和发布运行禁止使用。

每次运行写入：

```text
dist/test-reports/<profile>.xml   JUnit
dist/test-reports/<profile>.json  profile、commit、要求、计数
```

JSON 报告记录 `passed`、`failed`、`skipped`、选中模块和环境。发布门禁检查 commit、
heavy/network 标志，以及 `dist/e2e-pass.json` 中的 `strict=true` 与 `skipped=0`。
release profile 还要求 HEAD 在 `origin/dev` 上（`dev` 只接受 PR）才会启动；见
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) §3。

## 6. 按变更类型检查契约

| 变更 | 必须处理 |
|---|---|
| 任何可观察的行为变更 | 在同一次变更中按 [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md#7-行为与契约文档同步) 的映射更新权威文档与 `.zh-CN.md` 镜像；只带代码和测试是不完整的变更。 |
| HTTP API（`/v1/*`、`/api/v1/*`） | 更新 `go/internal/server/openapi.yaml`（**唯一**契约，嵌入并通过 `/openapi.yaml` 提供）；更新 `docs/flashserver-api.md` + `.zh-CN.md`（`/docs` 会自动渲染契约）、桌面调用方和验收/单元测试；grep 旧路径并确认返回 404。 |
| CLI 命令/参数 | 命令帮助 + CLI 测试；命令面变化时更新 `tests/contract/conformance/test_command_parity.py`。 |
| 桌面行为 | `desktop/README.md`、`docs/flashserver-desktop.md` + `.zh-CN.md`、`cargo test`；UI 变化运行 `desktop` profile。 |
| Bundle manifest / 执行 ABI | 权威 spec + `.zh-CN.md`、bundle `README`/`BUILD`、`flashcli bundle validate`、conformance fixtures。 |
| 调度 / 网关放置 | `docs/flashserver_gateway_scheduler_spec.md` + `.zh-CN.md`；运行 `gateway`，有硬件时运行 `scheduler`。 |
| 纯文档 | [documentation_standard.zh-CN.md](documentation_standard.zh-CN.md) 检查清单。 |

不要只带代码和测试提交行为变更：权威文档与中文镜像都属于同一次变更。映射见
[documentation_standard.zh-CN.md §7](documentation_standard.zh-CN.md#7-行为与契约文档同步)；例如
CLI 变更更新 `docs/cli_guide.md`，调度/放置/生命周期变更更新调度 spec，桌面行为更新
`docs/flashserver-desktop.md`。Reviewer 必须把文档描述与实现对照（状态码、默认值、限制、
路径和错误码）；文档与代码矛盾本身就是缺陷，即使本次没有改到该文档。

不要只改 handler 和单元测试就提交 API 变更：OpenAPI 契约、API 索引、控制台参考页、
桌面调用方和中文镜像都属于同一次变更。

## 7. 过期二进制与环境规则

- 使用 `dev_bins` 的 profile 要么自行构建（`dev-bins` 步骤），要么在复用
  （`--no-build` 或本身不构建的 target）时拒绝比 `go/` 源码旧的二进制。runner 在收集
  前检查并给出重建命令；单文件 pytest 运行时 fixture 会重复该检查。
- 显式设置 `FLASHCLI_GO_BIN` / `FLASHSERVER_BIN` 时视为调用方信任该二进制，跳过
  新鲜度检查。
- `PYTHON_BIN=/path/to/python` 指定 runner 的解释器。
- `FLASHCLI_ACCEPTANCE_HOME` 复用 venv/uv 缓存（默认 `/tmp/flashcli-acceptance`）。
- `FLASHCLI_TEST_PROBE_TIMEOUT_S`、`FLASHCLI_TEST_INDEX_TIMEOUT_S`、
  `FLASHCLI_TEST_SLOW_PROBE_S`、`FLASHCLI_TEST_HEARTBEAT_S` 调整 preflight 与步骤
  可见性。`python_index` 探测实际使用的 PyPI 索引，镜像配错会在 preflight 失败，
  而不是卡住套件。
- `release --check-env` 探测选中环境后退出；直接 `release` 也会在任何构建前 preflight。
  `release --list-steps` 打印步骤计划与预算，且不要求环境就绪。
- `release` 在相同 commit/工作树/命令/产物上复用成功步骤；`--fresh` 强制全部重跑，
  `--resume` 让其他 profile 也启用同样行为。
- Windows 上 release Linux target 使用专用 `flashserver_test_ubuntu24`（默认从已准备好的
  `Ubuntu-24.04` 模板克隆一次；`FLASHCLI_TEST_WSL_SOURCE=rootfs` 使用干净镜像；
  `FLASHCLI_WSL_DISTRO` 可覆盖）。其磁盘和缓存默认位于 `D:\WSL`（可用
  `FLASHCLI_TEST_WSL_ROOT` 覆盖）。runner 拒绝宿主运行时发行版
  `flashserver_ubuntu`；请使用一次性发行版，或设置 `FLASHCLI_ALLOW_HOST_WSL=1`
  接受影响。Windows 安装器 smoke 使用 `flashserver_test_win_ubuntu24`，在已安装
  flashcli-desktop/server 时拒绝运行；请使用一次性主机/VM，或设置
  `FLASHCLI_ALLOW_HOST_INSTALL_SMOKE=1`。
- 默认 `8795` 被占用（例如 Windows Hyper-V 排除端口段）时，用
  `FLASHCLI_SCHEDULER_PORT` 指定调度端口。
- 每次 `gate` 都会运行调度覆盖率门禁；`nvidia-smi` 检测到 GPU 且选中的 target
  包含 `gate` 时，还会自动运行真实 GPU 调度矩阵和 `e2e/scheduler`；没有 GPU 时打印
  提示并回退到非 GPU 门禁。`release --gpu` 把矩阵和调度模块作为硬要求，无 GPU、
  native ABI 不兼容或选中 target 不含 `gate` 时直接失败。
- Desktop profile：设置 `FLASHCLI_DESKTOP_API_URL`、`FLASHCLI_DESKTOP_MODELS`
  为 `GET /api/v1/models` 返回的 model id（前两个用于调度/UI，第三个用于一次性卸载
  模型；bundle ref 会被拒绝）。流程顺序为
  `preload -> unload -> models -> request -> app -> ui -> [hub] -> scheduler`；
  每个流程有独立 `FLASHCLI_DESKTOP_FLOW_TIMEOUT`（默认 240 秒），超时即失败，
  不会无限等待。只有 preload/unload 修改缓存；scheduler 流程带 `-NoUnload`。
  设置 `FLASHCLI_DESKTOP_MULTI=0` 可只跑 UI。

## 8. PR 完成标准

- [ ] `bash scripts/test.sh dev` 通过且 `skipped == 0`。
- [ ] API/CLI/daemon/缓存变更通过 `bash scripts/test.sh pr`。
- [ ] 合并 `main` 或 RC 前通过 `bash scripts/test.sh heavy`。
- [ ] 调度/网关变更运行 `gateway`；调度/放置变更运行 `scheduler`（GPU 机器上
      可运行 `release --gpu`）。`scheduler` profile 包含
      `scripts/check_scheduler_coverage.py` 与真实 GPU 矩阵。
- [ ] 调度关键变更连续 3 次通过 `go test -race ./internal/server`；偶发的时序/等待
      测试要修复，不能靠重试。
- [ ] 新的调度状态转换遵循 [logging_standard.zh-CN.md](logging_standard.zh-CN.md)，
      并有断言稳定事件/字段的测试。
- [ ] 删除调度机制时，同一次变更删除其旧测试，并在新边界补齐替代覆盖。
- [ ] 桌面端变更运行 `cargo test`；`desktop` profile（含默认多模型流程）需要
      GPU 和两个已缓存 serve 模型。
- [ ] 每个行为变更都更新了权威文档与中文镜像（documentation_standard §7）；删除的端点返回 404。
- [ ] 没有提交过期的 `dist/go` 二进制、密钥、权重或构建产物。
- [ ] 提交是按逻辑拆分的 Conventional Commits；分支已 rebase 到 `dev`。
- [ ] 文档链接可解析，新文档已加入 `docs/README.md` 索引。

## 9. 失败处理

| 现象 | 处理 |
|---|---|
| `[test-profile] ERROR: missing requirements` | 安装缺失能力，或选择不要求它的 profile。 |
| `skipped > 0` | 把测试移到拥有该环境的模块/profile；不要用 `skipif` 削弱它。 |
| 二进制过期 | 运行 `scripts/build_dev_bins.sh` 后重跑。 |
| 新端点返回 405 而不是 404 | 检查路由顺序/兜底 pattern；把该路径加入验收测试。 |
| 文档/API 不一致 | 先改权威契约，再改索引、控制台和中文镜像。 |
| 偶发或仅环境相关的失败 | 用同一 profile 复现；在 PR 中记录命令和环境。没有实际通过就不得标记为 green。 |

## 10. 调度关键变更

`go/internal/server/scheduler.go`、网关准入路径（`serveModelRequest`、
`acquireForRequest`、`fastFailInferenceQueue`、`nonGatedTimeout`）、Manager 的
drain/health 路径，以及 serve-host 推理门控属于**调度关键**代码。变更必须同时满足：

1. **流程清单。** PR 列出受影响的全部流程：acquire → wait/queue →
   evict/preempt → drain/resume → stop/start；fast-fail；非门控超时；客户端取消；
   子进程崩溃；idle stop；shutdown。
2. **验证。** 按 [testing_standard.zh-CN.md](testing_standard.zh-CN.md) §11 执行：
   每个决策分支的单元测试、流程测试、真实 GPU/scheduler profile、连续 3 次
   `go test -race ./internal/server`，以及日志契约测试。release `gate` 始终运行覆盖率
   门禁；`release --gpu` 把矩阵和调度模块变为硬要求。
3. **覆盖率门禁。** `bash scripts/test.sh scheduler` 必须保持绿色：`scheduler.go`、
   `scheduler_log.go` 以及所列准入/drain/启动/驱逐/抢占函数达到 100% 语句覆盖。
   新分支必须有确定性测试或文档化的测试 seam。
4. **日志契约。** 新状态转换遵循 [logging_standard.zh-CN.md](logging_standard.zh-CN.md)
   的 `sched` schema；测试断言事件和稳定的 `key=value` 字段，而不是原始错误文本。
5. **旧方案清理。** 删除或替换调度机制时，同一次变更删除其测试，并在新边界补齐
   替代覆盖。host FIFO 删除后不得保留 host FIFO 测试。
6. **契约同步。** 每个行为变更更新
   [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md)
   以及 OpenAPI/API 契约。

`scheduler` profile 的 `scheduler-coverage` 步骤强制 `scheduler.go`、
`scheduler_log.go` 以及所列准入、drain、驱逐、抢占、启动函数达到 100% 语句覆盖。
缺少这些步骤的绿色结果不构成调度验收。
