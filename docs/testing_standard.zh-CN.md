# 测试规范

<p align="right"><a href="testing_standard.md">English</a> · <strong>简体中文</strong></p>

本文是**新增或修改测试**的权威规范。合并前流程见
[development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)；
发布门禁见 [release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md)。

## 1. 原则

1. **层级 + 模块 + profile。** 目录表达执行边界和归属模块；
   `tests/profiles.json` 表达环境和选中哪些模块。
2. **选中就必须执行。** 被 profile 选中的测试必须真正运行。缺硬件、网络、二进制或
   Python 依赖是 **profile 失败**，不是 skipped。
3. **不隐藏覆盖。** 不在 profile 中的测试不收集，绝不静默 skip。required profile
   必须满足 `skipped == 0`。
4. **关键边界用真实实现。** 集成/E2E 使用真实二进制、真实 HTTP socket、真实子进程。
   只有 FlashHub、PyPI 等外部服务可以用本地 fake 保证确定性。release 测试必须编译并
   打包真实产物；mock 构建、预置假二进制、没有校验和的安装都不能作为发布证据。
5. **一个测试只验证一个行为。** 失败信息要能直接指出断言的业务含义。
6. **状态隔离。** 每个测试使用自己的 home/临时目录和端口，不依赖前一个测试，也不
   依赖开发者的 `~/.flashcli`。
7. **有界且可审计。** 每个 profile 步骤都有硬超时、心跳；release 步骤还声明预期耗时
   和产物。每个运行子进程或网络调用的测试都必须设置显式超时；仓库配置的 pytest
   超时（600 秒）和 runner 的无输出 stall 上限（默认 600 秒）只是兜底，不能替代显式
   超时。镜像或子进程卡住会以可修复的超时失败，不能变成无感知等待。
   release 步骤只允许在相同 commit/工作树、且声明的产物仍存在时复用。长耗时安装器/
   setup 验收必须断言可观察的进度（例如安装器日志里的 Inno 进度追踪），不能只检查
   退出码、health 或 payload 哈希。

## 2. 目录与归属

```text
tests/
  unit/<module>/          纯 Python/协议；不启动 daemon、不联网、不用 GPU
  contract/<module>/      稳定的 CLI/API/manifest/ABI 契约
  integration/<module>/   真实 dev 二进制 + 本地 fake 服务
  e2e/<module>/           真实 daemon、bundle、GPU、网络、Windows UI
  release/                发布产物与干净安装
  bench/                  仅 benchmark 辅助
  support/                路径、能力检查、fake 服务、共享 fixture
  profiles.json           profile 与模块注册表
```

| 目录 | 可以使用 | 禁止使用 |
|---|---|---|
| `unit` | 临时文件、TestClient、纯 subprocess stub | 真实 daemon、真实网络、GPU、已拉取 bundle |
| `contract` | Go/Python 二进制、fixture bundle、本地 HTTP | GPU、live FlashHub、bundle venv |
| `integration` | 真实 `flashcli`/`flashserver`、本地 fake FlashHub | GPU、live 互联网、发布产物 |
| `e2e/gateway` | 真实 daemon + scheduler + ServeEngine 子进程 | live 外部服务 |
| `e2e/bundle` | 真实 bundle venv 与推理 | GPU（除非文件在 `e2e/scheduler`） |
| `e2e/scheduler` | 真实 GPU、真实 VRAM、真实子进程崩溃 | 假 GPU 记账 |
| `e2e/flashhub` | live FlashHub、PyPI | 仅离线断言 |
| `e2e/desktop` | 真实 Windows 窗口 + UI Automation | HTML 控制台/mock API |
| `release` | 发布构建、安装器、安装脚本 | 普通功能断言 |

Go 测试保留在对应 package。外部可选测试使用 `//go:build live`、
`//go:build bench` 或 `//go:build github`，不要用环境变量 `t.Skip`。

## 3. 测试放在哪里

| 变更 | 层级 | 常用命令 |
|---|---|---|
| 协议/infer 辅助 | `unit/bundle` 或 `unit/serve` | `scripts/test.sh dev` |
| CLI 命令面 | `contract/conformance` | `scripts/test.sh pr` |
| Manifest/ABI 规则 | `contract/conformance` + fixture | `scripts/test.sh pr` |
| CLI 行为 | `integration/cli` | `scripts/test.sh pr` |
| Server API/settings/jobs | `integration/server` | `scripts/test.sh pr` |
| 应用安装/激活 | `integration/apps` | `scripts/test.sh pr` |
| 离线同步 | `integration/sync` | `scripts/test.sh pr` |
| 网关请求/调度 | `e2e/gateway` | `scripts/test.sh gateway` |
| 真实 bundle run/serve | `e2e/bundle` | `scripts/test.sh heavy` |
| 真实 GPU 放置/淘汰 | `e2e/scheduler` | `scripts/test.sh scheduler` |
| live FlashHub/PyPI 契约 | `e2e/flashhub` | `scripts/test.sh flashhub` |
| 桌面 UI | `e2e/desktop` | `scripts/test.sh desktop` |
| 发布产物/安装 | `release` target `gate` | `scripts/test.sh release --target gate` |
| 平台安装包 | `release` target `linux`、`linux-arm64`、`windows` | `scripts/test.sh release --target <target>` |

如果一个测试同时需要两个层级（例如“真实 daemon + fake GPU”），把它放在拥有该
环境的较低层级，并给 profile 增加对应能力。

发布流程是单一 `release` profile + target。直接运行 `release` 是当前宿主上最完整的
运行：Linux 上跑完整门禁 + 原生包；amd64 主机还跑交叉 `linux-arm64`（`gate` +
`linux` + `linux-arm64`，arm64 主机省略 `linux-arm64`）；Windows 上先在 WSL 跑同样的
Linux targets，再跑本机 `windows` 打包。`--target` 收窄到
指定 target，只有包含 `gate` 时才跑门禁。`--gpu` 强制调度矩阵并要求 `gate`（Windows
会转发给 WSL 门禁）。每个 target 覆盖的模块和证据见
[release_verification_standard.zh-CN.md](release_verification_standard.zh-CN.md) §3。

### 应用安装/准备验收

任何涉及 `internal/apps`、`host.Pull`、应用管理接口或桌面应用流程的改动，都必须覆盖
真实流程，不能只测 mock 的 `Prepare`：

- 全新安装 → 准备 → 每个模型都出现在 `GET /api/v1/models`，`bundle_cached` 和
  `weights_cached` 均为 true；应用状态为 `prepared`；
- 应用状态是 `prepared` 但 bundle marker 被截断时重装：`AlreadyReady` 快捷路径必须
  落到真实准备，`host.Pull` 修复 marker，模型重新可见；
- 强制重装会重新执行 pull（不能相信之前的 `prepared` 标记）；
- 取消安装 → `canceled`（不是 `failed`），之后重试成功；
- 配置过程被中断的 `configuring` 回到 `prepared` 并提示重新配置；
- uv wheel 缓存损坏能自动恢复（无需手动清缓存）；
- Windows-only 应用可以在 Linux host 上准备；
- 卸载默认保留模型缓存（`--purge-models` 才删除）。

### flashserver 接口流程

任何新增或修改的 flashserver 端点、请求字段或响应字段，除了 Go handler 单测，还必须
通过真实 daemon 的 HTTP 接口驱动验证。验收测试放在 `integration/server` 和
`integration/apps`，推理流程放在 `e2e/gateway`。按流程覆盖：

- **模型磁盘流程**：preload → `GET /api/v1/models` → serve options → clean/unload。
  请求使用 `model`；列表行返回规范化的 `model`（`namespace/model:version`）和仅用于展示
  的 `bundle_ref`；job、调度行、日志、清理结果都使用 `model`；对外 payload 不再出现
  `ref`/`refs`/`requested_model`。覆盖带版本/不带版本 preload（不带版本 = 本地最新缓存版本（不完整则修复），否则 catalog latest）、带版本 clean（单版本）与不带版本 clean（所有版本），
  以及 catalog 不可用时的本地优先行为。用同一个 model+version 预置两个缓存 ref，断言
  列表只返回一行；再用两个版本断言两行。`repo` 是高级解析 hint，不是缓存 key，不能为
  同一 model+version 创建第二行。声明了不可能满足的 VRAM/RAM/GPU 需求的 preload 必须\n  返回 409 且不在 bundle 缓存中留下任何文件（准入只拉取 manifest）。
- **应用流程**：安装 → 状态 → 应用配置（`setup.scripts`）→ 卸载（保留缓存）→ 重装 →
  再配置。所有状态从 `/api/v1/apps*` 读取；应用模型只返回 `model`，setup 脚本收到的
  是 model id（绝不是内部 bundle ref）。安装/准备 job 事件是用户可见的：事件 message
  与应用日志行必须使用 model id，绝不包含内部 ref；用 model id 与 bundle ref 不同的
  假 catalog 断言任何事件 message（以及失败文本）都不含 ref。
- **推理流程**：用 model id 请求能到达 child 并返回同一 model id；bundle ref 被拒绝；
  网关不返回 bundle-ref 响应头。

## 4. 编写测试

- 文件名：`test_<behavior>.py`；不要 `test_utils.py`、`test_helpers.py`。
- 模块 docstring：一句话说明边界和所需 profile。
- 使用 `tests/support/paths.py` 的 `ROOT`、`TESTS_DIR`、`CONFORMANCE_FIXTURES`；
  不要重新计算 `parents[N]`。
- 使用 `tests/support/acceptance.py` 的 `run_cli`、`prepare_bundle`、`free_port`、
  `wait_json`、`http_json`；不要复制这些 helper。
- 使用 `tmp_path` / `tmp_path_factory` 保存状态；把 `FLASHCLI_HOME` 指向临时目录，
  绝不写开发者真实 home。
- 端口用 `free_port()`；不要硬编码可能落在 Windows 排除段的端口。
- 用 `wait_json`/有界循环等待就绪；不要用 `time.sleep(30)` 当同步手段。
- 失败信息必须包含命令、退出码和关键 stdout/stderr 尾部。
- 启动进程的测试必须在 `finally`/fixture teardown 中停止进程。

## 5. Profile 与能力

`tests/profiles.json` 有两个 map：

- `modules`：命名的路径 glob（`gateway`、`scheduler`、`bundle`……）
- `profiles`：环境要求 + `include`/`modules` 选择

profile 也可以执行命令或步骤。每条命令/步骤是一个对象，包含 `name`、`run`、
`timeout_s`、`expected_s`；release 步骤还必须声明 `outputs`。合并 target 后完全相同的
`run` 会去重；runner 用这些声明做心跳、慢步骤告警和硬超时。

新增环境能力时，在 `tests/support/capabilities.py` 增加检查（例如新的 GPU 厂商或
外部服务），然后加入所有运行该测试的 profile。缺能力时 preflight 直接失败并给出
修复提示。

每个能力探测都独立计时并有上限（`FLASHCLI_TEST_PROBE_TIMEOUT_S`、
`FLASHCLI_TEST_INDEX_TIMEOUT_S`）。`go` 表示 **Go >= 1.24**（解析版本，不只查
`which go`）；`python_index` 会探测实际使用的 `UV_DEFAULT_INDEX` / `UV_INDEX_URL` /
`PIP_INDEX_URL`（也读取 `~/.flashcli/mirror.env`；默认 PyPI），索引配错或不可达会在测试
开始前失败。`--check-env`
打印带耗时的完整 preflight 表后退出；`--list-steps` 打印可执行计划且不要求环境就绪。

禁止：

```python
pytest.skip("no GPU")
pytest.mark.skipif(os.environ.get("CI"), ...)
pytest.importorskip("fastapi")
```

应该：

- 把测试移到拥有该要求的模块/profile；或
- 让 profile 声明该能力并在 preflight 失败。

## 6. 新增测试检查清单

- [ ] 测试位于正确的 `tier/module` 目录。
- [ ] 没有 `pytest.skip`、`skipif`、`importorskip`。
- [ ] 使用共享 `support` 路径/helper 和 `tmp_path`。
- [ ] 新能力已加入 `support/capabilities.py` 和相关 profile。
- [ ] 新目录已加入 `tests/profiles.json` 的某个模块。
- [ ] 新 release 步骤声明 `name`、`timeout_s`、`expected_s` 和用于证明执行过的
      `outputs`；完全相同的命令会被去重。
- [ ] 所属 profile 通过且 `skipped == 0`。
- [ ] `dist/test-reports/<profile>.json` 中能看到新增测试。
- [ ] 如果测试固化了行为，相关 spec/standard 已更新。

## 7. 测试变更 review 清单

- [ ] 测试能否为它声称覆盖的 bug/行为失败？
- [ ] 风险在真实边界时，是否测了真实边界（二进制/daemon/socket/GPU）？
- [ ] 环境是否声明在 profile 中，而不是藏在 skip 里？
- [ ] 状态是否隔离（home、端口、临时目录、进程）？
- [ ] 断言是否足够具体，能定位回归？
- [ ] 修改后聚焦模块 profile 是否仍通过？
- [ ] 行为变化时，英文文档和中文镜像是否已更新？

## 8. Fake 与 live 服务

- **Fake FlashHub**：使用本地 `http.server`/`httptest` fixture，必须提供与真实
  index 相同的 JSON 形状，包括两种 CDN layout。
- **live 服务**只放在 `e2e/flashhub`，并且要便宜：只取 index/manifest；只有明确
  的拉取测试才能下载多 GiB 权重。
- **GPU** 测试使用真实设备；当断言涉及放置、淘汰或 OOM 时，不要用 fake VRAM。
  单元测试可以用 fake allocator 覆盖策略分支。
- **桌面**测试必须通过 Windows UI Automation 操作真实窗口；UI 行为不接受 mock。
  测试会修改目标 daemon（preload/unload、应用安装/配置/卸载），因此
  `FLASHCLI_DESKTOP_API_URL` 必须指向一次性运行时，绝不能指向用户的宿主安装。
  `desktop/src/main.rs` 里的每个按钮都必须登记在
  `tests/e2e/desktop/button_coverage.json`，并写明真实检查、单元/后端测试，或显式的
  `not-reachable` 原因。验收机能够产生的状态**不能**作为 `not-reachable` 理由：删除死分支，
  或驱动真实流程（应用/模型流程会执行真实安装、拉取和对话框，因此清单中 `not-reachable`
  为 0）。契约测试 `tests/e2e/desktop/test_button_coverage.py` 会在新按钮没有覆盖声明、
  或声明的检查不存在时失败。浏览器和原生对话框按钮仍然真实点击；
  `FLASHCLI_DESKTOP_TEST_LINKS` / `FLASHCLI_DESKTOP_TEST_EXPORT_DIR` 只替换外部副作用。

## 9. 报告、耗时与命令

每个 profile 写入：

```text
dist/test-reports/<profile>.xml   JUnit
dist/test-reports/<profile>.json  profile、commit、要求、计数、耗时
dist/test-reports/timings.jsonl   每次运行一行（所有 profile，成功和失败）
dist/test-state/release.json      成功的 release 步骤记录（恢复状态）
```

`release` 的 `<profile>` 是报告标签：默认运行或显式 `--target gate` 为 `release`；
显式指定 target 时为 `release-<targets>`（例如 `release-linux` 或
`release-linux-linux-arm64`）。

报告记录 `duration_s`、`steps`（名称、状态、退出码、耗时、声明产物）和 `phases`
（`dev-bins`、`gofmt`、`pytest`、`go`、cargo 以及每个打包/构建步骤）。失败运行也会写
报告和耗时行，并带上 `failed_phase`，因此慢的坏阶段同样可见；缺能力会写
`failed_phase: "preflight"` 的 preflight 报告和带耗时的探测表。`pytest` 使用
`--durations=10`；报告还保留最慢的 10 个 pytest 和 Go 测试，单个慢测试可直接定位，
不会被套件总耗时掩盖。

每个步骤声明 `timeout_s`（硬杀）以及 release 步骤的 `expected_s`（审查预算）和
`outputs`（产物）。runner 每 `FLASHCLI_TEST_HEARTBEAT_S` 秒（默认 20）打印心跳，
等待坏镜像的步骤会明显卡住；超时后杀掉整个进程树并以 124 失败。超过 `expected_s`
只打印 `WARN` 不失败。每个 profile 还声明 `budget_s`；超出预算会打印带最慢阶段的
`WARN`。二者都应作为 review 项去调整测试，而不是接受慢 profile。查看最近运行：

```bash
python scripts/test.py --timings
```

### 可恢复的 release 步骤

`release` 按步骤执行。每个成功步骤记录到 `dist/test-state/release.json`，包含
commit + 工作树指纹、解析后的命令、相关 `FLASHCLI_*` 环境、宿主平台和声明产物。
重跑时：

- 只有指纹完全匹配且所有声明产物仍存在时才 **skip**；
- 失败或中断的步骤不会被记录（执行前先删除旧记录），因此一定会重跑；
- commit、任意工作树文件、命令、产物或相关环境值变化都会使复用失效（工作树指纹是全局
  的，所以代码改动会保守地重跑已记录步骤）；
- `--fresh` 在相同工作树上也强制全部重跑（更换全局工具链/缓存后使用）；`--resume`
  让非 release profile 也启用同样行为；
- `--list-steps` 打印步骤名、超时、预期预算和产物。

因此后段安装包失败不会强制重跑整个门禁：如果门禁步骤在该工作树上已通过，重跑从失败
的打包步骤开始。证据仍会被打包脚本和 `release_go.sh` 重新校验；复用只跳过“输入未变
且产物仍在”的工作。

**开发循环：** 只运行拥有该变更的最小 profile，再跑模块门禁；完整 `release`
只在发布前运行：

```bash
bash scripts/test.sh dev --module models   # 或对应模块
bash scripts/test.sh gateway               # 模块门禁
bash scripts/test.sh scheduler
bash scripts/test.sh pr                    # 合并前集成门禁
bash scripts/test.sh release --check-env   # 只探测发布环境
bash scripts/test.sh release --list-steps  # 打印可执行发布计划
bash scripts/test.sh release               # 完整宿主发布：门禁 + 本机可用安装包
bash scripts/test.sh release --target gate # 只跑门禁
bash scripts/test.sh release --gpu         # 门禁 + 安装包，强制 GPU 矩阵
bash scripts/test.sh release --target linux
bash scripts/test.sh release --target windows
bash scripts/test.sh release --fresh       # 全部重跑，忽略已保存结果
```

不要每次改动都重跑 `release`。用 `--timings` 与之前的运行对比；如果简单改动让
profile 明显变慢，先定位回退的阶段再合并。

Windows 上要求 Linux 的 profile 会自动交给一次性 `flashserver_test_ubuntu24` WSL
发行版（见 [development_verification_standard.zh-CN.md](development_verification_standard.zh-CN.md)
→ Windows 开发执行）。`desktop` 和 `bench` 保持原生。

不带参数的 `pytest` 只运行 `tests/unit`。开发时可以用
`pytest tests/<path>` 跑单个文件，但它不能替代 profile 门禁。
`tests/unit/scripts/test_profiles.py` 会强制检查目录布局、模块 glob、pytest
严格配置，以及 Python/Go 的零 skip 规则。

覆盖率审查：

```bash
bash scripts/test.sh coverage
go tool cover -func=dist/test-reports/go-cover.out
```

`coverage` 是审查工具，本身不是通过/失败门禁。网关/调度改动合并前应检查
`internal/server` 的未覆盖分支。

## 10. 反模式

| 反模式 | 拒绝原因 |
|---|---|
| 用 `pytest.skip` 处理缺环境 | 隐藏覆盖，让 “green” 失去意义 |
| required 套件里用 `pytest.importorskip` | 把坏环境变成通过 |
| 共享 `~/.flashcli` 或固定端口 | 顺序依赖、flake、破坏性 |
| 用 `time.sleep` 等就绪 | 慢且不稳定；应使用 readiness 探测 |
| `unit` 里联网 | 不确定且慢 |
| 有结构化字段却断言日志文本 | 脆弱且难以定位 |
| 一个巨大 E2E 测试覆盖十个行为 | 失败无法定位回归 |
| 把 helper 复制进测试文件 | 与共享 host 行为漂移 |

## 11. 调度关键验收

修改 `go/internal/server/scheduler.go`、网关准入、Manager drain/health 或
serve-host 推理门控时，需要同时具备四层：

1. **分支单元测试**：每个决策和失败分支都有。
2. **流程测试**：驱动真实转换（排队后释放、drain 后 resume、抢占后重启），
   不能只调用 helper。
3. **真实 GPU 验收**：release `gate` 始终运行
   `scripts/check_scheduler_coverage.py` 和调度 Go 测试；GPU + native ABI 满足时
   还运行 `e2e/scheduler/**` 与 `tests/e2e/scheduler/scheduler_public.py`。
   `release --gpu` 把矩阵和调度模块变为硬要求。本地运行
   `bash scripts/test.sh scheduler`，包含同一覆盖率门禁和 scheduler profile。
4. **竞态与日志证明**：连续 3 次 `go test -race ./internal/server`，以及断言
   文档化 `sched` 事件/字段的测试。

### 必需分支矩阵

- **Acquire**：已有 ready/busy lease；starting/stopping/draining 等待；启动失败；
  context 取消；placement 成功；驱逐；busy 抢占；入队；队满；等待超时；启动失败；
  scheduler shutdown。
- **Placement**：max_loaded、显存不足、CPU fallback、CPU disabled、无兼容 runtime、
  无 manifest 元数据、启动中显存预留。
- **驱逐/drain**：LRU idle victim、后台 busy 跳过、drain 端点失败、非 idle resume、
  drain 中取消、stop 前 lease 竞态、stop 超时、force unload。
- **抢占**：starvation、`readyAt` 的 min residency、cooldown、无 victim、defer 原因、
  victim drain/resume、draining 计入 active。
- **重启/崩溃/idle**：持有 lease 时子进程崩溃、idle stop、按需重启、daemon shutdown、
  流被切断。
- **准入/fast-fail**：子进程队满、busy 超时、stale snapshot、非门控超时、
  `X-Request-Id` 透传。
- **日志**：每次调用一条 `sched acquire`，每次等待一条 `wait begin/end`，每次
  drain/preempt/stop/start 一条转换；不能每 50ms 重复。

### 测试机制

- 不要用 `time.Sleep` 做同步或断言；用有超时的状态/事件/日志等待。
- 使用线程安全的日志 sink；后台 start/drain goroutine 可能在调用方返回后继续写日志。
- drain/lease 等待在测试中可覆盖（包级变量），并用 `t.Cleanup` 恢复。
- 测试不能因为后台分支没跑到而“通过”；必须断言转换。

### 旧方案清理

删除调度机制（例如 host FIFO 推理队列）时，同一次变更删除其测试，并在新边界
（serve-host gate、gateway fast-fail、Manager drain）补齐替代测试。仍断言已删除机制的
旧测试属于缺陷，即使它能通过。

### 命令

```bash
bash scripts/test.sh scheduler            # 覆盖率门禁 + 真实 GPU 矩阵
go test -race -count=1 ./internal/server  # 连续运行 3 次
python scripts/check_scheduler_coverage.py
```
