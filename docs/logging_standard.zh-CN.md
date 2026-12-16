# 日志规范

<p align="right"><a href="logging_standard.md">English</a> · <strong>简体中文</strong></p>

适用于所有宿主进程（`flashcli`、`flashserver`、`flashserver-setup`、
`flashserver-agent`），以及 bundle serve host 输出协议日志的部分。下面的调度契约
同时属于 [flashserver_gateway_scheduler_spec.zh-CN.md](flashserver_gateway_scheduler_spec.zh-CN.md) §11。

## 1. 原则

1. **每个决策或状态转换一行。** 不要按轮询、重试、lease 或 50ms 调度循环逐次打印。
   只有改变请求或 resident 行为的转换才记录一行。
2. **请求可关联。** 每个准入决策都带外部 request id。网关优先使用传入的
   `X-Request-Id`，否则生成 `gw-<time>-<seq>`，写入请求 context，转发给 serve 子进程，
   并在调度日志中使用同一个 id。
3. **稳定的 `key=value` 字段。** 固定字段名和低基数值便于 grep 和机器解析。优先使用
   外部模型 id（`namespace/model[:version]`）；绝不记录内部 bundle ref。
4. **不记录 payload 和密钥。** 不记录 prompt、消息体、token、cookie、API key、
   device id、GPU UUID、DMI 硬件身份或带凭据的下载 URL。错误文本要摘要；原始错误只在
   所属组件已完成脱敏的地方记录。
5. **必须能定位失败根因。** 准入、启动、drain 或 stop 失败时，日志必须包含模型、
   outcome、reason/code、耗时，以及相关的队列/lease/状态计数。没有 outcome 的行是缺陷。
6. **不要重复请求日志。** 网关访问日志（method、path、status、duration）与调度决策日志
   属于不同层；不要把同一份 payload 复制到两边。

## 2. 调度事件字段

所有调度行以 `sched <event>` 开头，适用时使用下列字段。

| 字段 | 含义 |
|---|---|
| `id` | 请求 id（`X-Request-Id`/自动生成），或稳定的内部执行者（`reaper`；缺省为 `-`）。 |
| `model` | 外部模型 id，绝不使用 bundle ref。 |
| `outcome` | `lease`、`error`、`starting`、`ready`、`stopped`、`stopping`、`reject`、`timeout`、`stop`、`keep`、`skip`、`none`、`abandoned`。 |
| `code` | 稳定失败码：`queue_full`、`no_placement`、`deadline_exceeded`、`canceled`、`error`。 |
| `reason` | 低基数原因：`resource_exhausted`、`queue_full`、`idle`、`preempt`、`lease_wait`、`canceled`、`not_idle`、`stop_aborted`、`background_busy`、`idle_stop`、`cooldown`、`min_residency`、`no_victim`。 |
| `state` | 决策时的 resident 状态：`starting`、`ready`、`busy`、`draining`、`stopping`、`-`。 |
| `leases` | resident 上活动的 lease 数。 |
| `waiting` | 该模型的 placement 等待者数。 |
| `waiters` | 全部 placement 等待者数。 |
| `queue_depth` | 有 placement 等待者的模型数。 |
| `queue_max` | 配置的 placement 等待者上限。 |
| `elapsed_ms`、`waited_ms` | 毫秒耗时。 |
| `waited_s`、`resident_s` | 抢占的 starvation/驻留秒数。 |
| `victim` | 被驱逐/抢占的外部模型 id。 |
| `devices` | 启动分配的 device 序号（不是 UUID）。 |
| `route` | fast-fail/非门控决策的 method 与 path。 |
| `status` | 准入错误的 HTTP 状态。 |
| `timeout_s` | 实际应用的非门控超时。 |

必须记录的事件：

| 事件 | 时机 | 必填字段 |
|---|---|---|
| `sched acquire` | 每次 `Scheduler.Acquire` 恰好一行 | `id`、`model`、`outcome`，错误时 `code`/`reason`，以及 `elapsed_ms`、`state`、`leases`、`waiting`、`waiters`、`queue_depth` |
| `sched wait begin` | 模型首次等待 placement | `id`、`model`、`reason`、`waiting`、`waiters` |
| `sched wait end` | 同一次等待结束 | `id`、`model`、`waited_ms` |
| `sched queue` | 首个等待者进入 placement 队列 | `id`、`model`、`waiters`、`queue_max`、`reason` |
| `sched evict` | 驱逐决策（每种结果一次） | `id`、`model`、`victim`、`outcome`，skip 时带 `reason` |
| `sched preempt` | 选中 busy victim | `id`、`model`、`victim`、`waited_s`、`resident_s` |
| `sched preempt defer` | 抢占被阻止（每种原因一次） | `id`、`model`、`reason`、`waited_s` |
| `sched drain` | resident 标记为 draining | `id`、`model`、`reason`、`state`、`leases` |
| `sched resume` | 放弃 drain | `id`、`model`、`reason`、`outcome=abandoned` |
| `sched stop` | 停止决策 | `id`、`model`、`reason`、`outcome=stopping` |
| `sched stopped` | resident 进程移除 | `id`、`model`、`outcome=stopped`、`elapsed_ms`（停止耗时） |
| `sched unload` | 强制卸载决策 | `id=unload`、`model`、`outcome=stopping` |
| `sched shutdown` | 调度器关闭 | `id=shutdown`、`outcome=stopping`、`starts` |
| `sched start` | 启动开始 | `id`、`model`、`outcome=starting`、`devices` |
| `sched start` | 启动结束 | `id`、`model`、`outcome=ready/error/stopped`、`elapsed_ms`、`devices` |
| `sched idle` | reaper 决策 | `id=reaper`、`model`、`outcome=keep/stop`、`reason` |
| `sched fastfail` | 网关拒绝已满的子进程队列 | `id`、`model`、`route`、`queue_depth`、`queue_max`、`outcome=reject` |
| `sched nongated` | 非门控超时 | `id`、`model`、`route`、`outcome=timeout` |
| `sched admit` | 网关准入错误 | `id`、`model`、`outcome=error`、`status`、`code` |
| `sched config` | 启动时的策略快照 | 每个 daemon 启动一次的有效配置 |

### serve 启动阶段

每次 Python engine 模式的 serve 启动会在该模型的 serve 日志中写两行（`--quiet` 时不写），无需 profiler
即可定位慢启动的阶段。script 模式的 serve 入口（`entry.serve.mode: "script"`）只写 host 行：

| 行 | 写入方 | 字段 |
|---|---|---|
| `startup phase=host_prepare` | `flashcli serve`，re-exec 之前 | `elapsed_ms`、`bundle_ms`、`preflight_ms`、`weights_ms`、`runtime_ms` |
| `startup phase=infer_prepare` | infer 进程，HTTP 服务启动之前 | `elapsed_ms`、`activate_ms`、`weights_ms`、`imports_ms`、`engine_ms`、`load_ms`、`warmup_ms`、`total_ms`（自 host 启动起） |

`load_ms` 是 bundle 的 `load()`；`activate_ms` 包含 bundle Python 依赖栈检查。daemon 的
`sched start ... outcome=ready elapsed_ms` 在 `total_ms` 之上再加上就绪轮询时间。bundle
启动缓存 hit/miss 日志行（条目路径与耗时）见
[bundle_publish_standard.zh-CN.md](bundle_publish_standard.zh-CN.md) §4.7，其耗时计入 `load_ms`。

## 3. 日志契约测试

- 新的调度分支必须新增或扩展现有测试，覆盖该分支并断言必需事件和字段（对稳定的
  `key=value` 子串断言，不要断言整行）。
- 使用线程安全的日志 sink；后台 start/drain goroutine 可能在 `Acquire` 返回后继续写日志。
- 不要断言原始错误字符串；断言 `code`/`reason`/`outcome`。
- 无法观察到必需转换的测试视为不完整，即使行覆盖率很高。

## 4. 运维处理

- `flashserver.log` 是 daemon 日志（环形缓冲 + 文件，4 MiB 轮转）；每个模型的 serve 日志
  在 `~/.flashcli/logs/serve`。调度日志写入 daemon 日志。
- 排查准入失败时，从该 request id 的 `sched acquire` 开始，再沿同一 model 的
  `sched wait`/`queue`/`evict`/`preempt`/`drain`/`stop`/`start` 跟踪；
  网关的 `sched admit`/`sched fastfail`/`sched nongated` 给出 HTTP 视图，
  serve 子进程带同一 `X-Request-Id` 的日志给出 serve-host 视图。
- 失败时保留日志，不要截断或删除。安装日志使用 `setup.log` 与归档的
  `setup-run-*.log`。

## 5. 命令行输出与服务日志

命令行控制台输出独立于服务日志契约，不会写入 `flashserver.log`。

- **共享包只发送结构化进度，不直接打印。** `progress` 通过 context sink
  （`progress.WithSink`）传递更新。存在 sink 时由消费方负责渲染：`progress.Stage`
  不再输出全局终端进度，`progress.NoteCtx` 只发送给 sink，`venv.streamRunner`
  也不会再把安装器输出同时复制到原始 stdout/stderr。
- **CLI 负责控制台渲染。** `flashcli pull` 通过同一个打印器渲染 `host.PullEvent`：
  TTY 下最多每 100 ms 用 `\r` 更新同一行进度；非 TTY 下只在 10% 里程碑或 15 秒
  心跳时输出，并保留最终状态。`--quiet` 抑制控制台进度。只有未挂 sink 的命令
  （例如没有结构化进度的 `bundle sync`）才使用全局 `progress` 渲染器。
- **flashserver 负责服务日志渲染。** daemon 把 `log` 与 `serverLogf` 统一路由到
  `server.LogWriter()`（带时间戳的 stderr/journald + 环形缓冲 + 4 MiB 轮转的
  `flashserver.log`），同时将全局控制台进度渲染器置为 quiet；pull 进度通过
  `Job.emit` 记录（每个 phase 切换一行，外加 10% / 60 秒里程碑）。进度行不得绕过
  `serverLogf` 以无时间戳形式落到 daemon stderr。
- 控制台进度行格式为不带时间戳的 `[phase] message`；服务日志行保留上述时间戳和
  稳定字段。每个模型的 serve 日志仍在 `~/.flashcli/logs/serve`。
