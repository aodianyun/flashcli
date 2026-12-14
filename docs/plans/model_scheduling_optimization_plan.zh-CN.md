# 模型调度优化计划

<p align="right"><a href="model_scheduling_optimization_plan.md">English</a> · <strong>简体中文</strong></p>

状态：**基线已实现，自适应/公平调度仍待后续**。当前基线见
[../flashserver_gateway_scheduler_spec.zh-CN.md](../flashserver_gateway_scheduler_spec.zh-CN.md)
§§7–9；§§1–6 保留原始讨论，§§7–9 记录已实现内容、
验证矩阵、真实流程和待办。权威契约仍以
[../flashserver_gateway_scheduler_spec.zh-CN.md](../flashserver_gateway_scheduler_spec.zh-CN.md)
为准。

## 1. 范围

当前调度器已经提供：

- 按需启动/停止 resident、lease、空闲停止、LRU 驱逐和显存准入；
- 有界 placement 队列（`queue_max`、`queue_timeout_seconds`）；
- serve host 内的推理准入：有界 FIFO 任务队列 + `serve.concurrency` 槽位，标准路由、覆盖路由和声明的门控 custom 路由共用。

本文新增的是 placement 队列的模型感知调度策略，目标是解决两类问题：

1. **模型抖动**：resident 模型仍有排队请求时被其他模型驱逐，之后又要重新启动。
2. **饥饿**：冷模型或小队列模型因为热模型一直有请求而永远得不到调度。

正在执行的推理请求**不可抢占**，公平性决策只发生在请求边界。

## 2. 当前差距

placement 队列并不是一个全局有序请求队列。调度器只维护每个模型的等待计数，并通过
`broadcastLocked` 唤醒所有等待者重新抢资源。因此：

- 没有全局请求位置或单请求优先级；
- 其他模型的请求可能在该 resident 自己的排队推理请求重新拿到 lease 之前就把闲置
  resident 驱逐；
- 请求被驱逐后没有保留等待年龄；
- 固定墙钟阈值无法反映模型启动和推理耗时。

所以“先服务 resident 模型自己的排队请求”目前无法直接表达。

## 3. 建议策略：resident-first + 自适应老化

### 3.1 每模型队列元数据

为每个模型记录：

```text
pending_count
oldest_enqueued_at
newest_enqueued_at
p50/p95_startup_ms
p50/p95_inference_ms
last_switch_at
switch_count
```

模型被驱逐时，请求保留原始入队时间，避免反复被排到队尾。

### 3.2 事件驱动决策

只在以下事件重新评估 placement：

- 新请求到达；
- lease 释放（请求结束）；
- resident 启动/停止完成；
- placement 资源变化。

运行中的请求不会被中断。

### 3.3 选择规则

1. resident 模型有空闲推理槽位时，优先服务它的队列（模型内 FIFO）。
2. resident 正在忙且有排队请求时，当前请求结束前不切换其他模型。
3. 非 resident 模型只有满足以下条件才允许启动：
   - 有等待请求；
   - 最老等待时间超过自适应饥饿阈值；
   - 被驱逐的 resident 没有 active lease，且空闲超过 grace 时间；
   - 切换冷却时间已过。
4. 切换时保留等待请求的年龄；新启动的模型至少服务一个 quantum 后再做公平评估。
5. 没有 resident 工作且不允许切换时，在 `queue_timeout_seconds` 内等待。
6. 如果剩余等待预算小于候选模型的预期启动时间，提前返回 `503`/`429` +
   `Retry-After`，不要启动一个已经来不及服务的模型。

### 3.4 自适应阈值

启动和推理时间不可控，单靠固定秒数不够。使用实测值加安全上下限：

```text
switch_cost  = p95_startup_ms(候选模型)
starvation   = max(starvation_floor, factor * switch_cost)
cooldown     = max(cooldown_floor, switch_cost)
quantum      = max(1, ceil(switch_cost / p95_inference_ms(候选模型)))
```

建议初始配置（后续按实测调整）：

| 配置 | 建议默认 | 说明 |
|---|---:|---|
| `queue_max` | `64` | placement 等待者 |
| `inference_queue_max` | `16` | serve host 推理等待者 |
| `queue_timeout_seconds` | `30` | 原始建议；已被 §7 取代（`placement_wait_seconds` 默认 120） |
| `starvation_floor_seconds` | `30`–`60` | 允许其他模型抢占前的最低等待时间 |
| `starvation_factor` | `1.5` | 乘以候选模型的实测启动代价 |
| `switch_cooldown_seconds` | `0` = 自适应 | `max(floor, p95_startup)` |
| `evict_idle_grace_seconds` | `5`–`10` | 避免刚空闲就被驱逐 |
| `service_quantum_requests` | `0` = 自适应 | 摊销启动成本，同时受公平上限约束 |

第一次切换没有历史数据，先用保守默认值，观察几次后用 EWMA/p95 替代。

## 4. 成熟参考

- **NVIDIA Triton Inference Server**：模型加载缓存、优先级队列、队列策略和动态 batching。
- **KServe ModelMesh**：多模型 LRU 驻留与驱逐。
- **Weighted Fair Queuing / Deficit Round Robin + aging**：按模型公平分配且避免饥饿。
- **Linux CFS / `wake_affine`**：亲和调度，避免反复迁移。
- **LRU-K / ARC / TinyLFU**：比纯 LRU 更适合保留高频模型。
- **HPC backfill / aging** 和 deadline-aware admission：适合启动时间长的任务。

完整 WFQ/DRR 或带切换代价的老虎机模型可以后续再做，第一版建议停留在 resident
affinity + 自适应老化。

## 5. 实施阶段

1. 增加每模型队列元数据和启动/推理耗时统计。
2. 在驱逐逻辑中增加 resident 保护和 idle grace。
3. 增加自适应 starvation/cooldown，并保留请求年龄。
4. 增加 service quantum 和 deadline-aware 提前拒绝。
5. 在 `/api/v1/scheduler` 暴露队列年龄、启动估算和切换次数。
6. 同步更新权威 spec（英文 + zh-CN）和验收测试。

## 6. 待确认问题

- `queue_timeout_seconds` 默认保持 `30`，还是为冷模型公平性提高？
- `starvation_floor_seconds` 用 `30` 还是 `60`？
- `queue_max` 是全局还是每模型？
- realtime 会话是否与推理 POST 使用同一套公平队列？
- 多 GPU 模型如何参与该策略？

## 7. 已实现基线（本分支）

基线刻意小于 §§3–5：只在请求边界决策，绝不打断 in-flight 请求，并使用固定下限而不是
自适应指标。

默认值：

| 配置 | 默认 | 含义 |
|---|---:|---|
| `max_loaded` | 0 | 不限制 resident 槽位，由资源决定 |
| `vram_headroom_mib` | 512 | placement 预留 |
| `idle_stop_seconds` | 600 | 空闲 resident 停止 |
| `placement_wait_seconds` | 120 | 最长 placement 等待 |
| `inference_wait_seconds` | 30 | serve host 槽位等待 |
| `queue_max` | 64 | placement 等待者上限 |
| `inference_queue_max` | 16 | serve host FIFO 上限 |
| `non_gated_timeout_seconds` | 30 | 不占槽请求上限 |
| `min_residency_seconds` | 60 | busy 抢占服务下限 |
| `starvation_seconds` | 60 | 抢占前等待 |
| `switch_cooldown_seconds` | 60 | 抢占切换全局冷却 |

### 7.1 决策清单与验证矩阵

| # | 决策 | 代码 | 规范 | 测试 |
|---|---|---|---|---|
| 1 | 门控按路径决定；覆盖标准路径保留分类，自定义路由由 `register_routes` 声明 | `serve/gating.py` | `bundle_serve_protocols` §1.3/§4 | `test_serve_gate_queue.py`、`test_serve_protocol_matrix.py` |
| 2 | 等待者是普通 FIFO，没有按客户端公平队列 | `inference.py` | §1.3/§4 | `test_serve_gate_queue.py` |
| 3 | 有界队列（16）、30s 等待、`429 queue_full`/`rate_limit_exceeded` | `inference.py`、`common.py` | §4/§6、`environment` | `test_serve_gate_queue.py`、`test_serve_error_contract.py` |
| 4 | 任务生命周期：请求/SSE/后台 job；槽位到终态释放 | `inference.py`、`openai_responses.py` | §1.3/§4 | gate/responses 测试 |
| 5 | 只有 submit 占槽；状态/列表/下载/取消不占槽 | `gating.py`、`openai_realtime.py` | §1.3/§4 | gate 测试 |
| 6 | flashserver 无推理队列；基于新鲜 health 快照 fast-fail | `gateway.go`、`manager.go` | spec §7.1 | `health_test.go` |
| 7 | placement 等待与推理等待拆分；`queue_timeout_seconds` 只是 placement 别名 | `server.go`、`config.go`、`scheduler.go` | spec §9、`environment` | `config_test.go`、`health_test.go`、`test_serve_protocol_matrix.py` |
| 8 | 只接受 Python engine；script/native 在启动前返回 `400 model_not_servable` | `manager.go`、`gateway.go` | `flashserver-api`、spec §7.1 | `gateway_errors_test.go` |
| 9 | 不占槽请求默认 30s 上限，超时 `504 request_timeout`；门控路由豁免 | `gateway.go` | `flashserver-api`、spec §7.1 | `health_test.go` |
| 10 | idle 包含除 `/health`、`/v1/models*` 外的在途 HTTP 和打开的 realtime WS；`/health` 暴露 `state`/`idle`/`in_flight_requests` | `gating.py`、`app.py` | §1.3 | `test_serve_gate_queue.py` |
| 11 | drain 握手：标记 draining、等 lease、child drain、等 idle、停止；取消时 resume | `scheduler.go` | spec §7.1 | `scheduler_drain_test.go` |
| 12 | drain 可撤销：idle 遇到新请求 resume；preempt 没有等待者 resume；新 WS 1013 | `scheduler.go`、`gating.py` | spec §7.1、§1.3 | `scheduler_drain_test.go`、gate 测试 |
| 13 | busy 抢占：60s 饥饿/冷却/最小驻留，`readyAt` 服务窗口，不打断 in-flight | `scheduler.go` | spec §7.1 | `scheduler_drain_test.go` |
| 14 | 普通 unload 等待 lease 和 serve host 后台工作；force 立即 | `preload.go` | `flashserver-api` unload | `health_test.go` |
| 15 | realtime 连接持有 lease 并计入 in-flight；只有 `response.create` 占槽；不支持自定义 WS | `serveRealtime`、`openai_realtime.py`、`gating.py` | §4、spec §7.1 | realtime/gate 测试 |
| 16 | 启动打印生效调度配置；每次决策一行日志，不按轮询/lease 刷屏 | `server.go`、`scheduler.go` | spec §11 | `server_log_test.go`、`dev` |
| 17 | `dev` + 定向集成覆盖基线 | — | `AGENTS.md`、`testing_standard` | `test.sh dev`、integration |

### 7.2 真实准入流程

```mermaid
flowchart TD
    A["客户端 / SDK<br/>POST /v1/*"] --> B["解析 FlashHub model id"]
    B --> C["prepareGatewayInfo<br/>assets、preload、capability"]
    C --> D{"serve entry 是<br/>Python engine？"}
    D -- 否 --> E["400 model_not_servable"]
    D -- 是 --> F{"新鲜 child health：<br/>门控路径且<br/>queue_depth >= queue_max？"}
    F -- 是 --> G["429 queue_full"]
    F -- 否 --> H["Scheduler.Acquire"]
    H --> I{"resident 状态"}
    I -- "ready / busy" --> J["lease++"]
    I -- "starting / stopping / draining" --> K["等待 start/stop call"]
    I -- 不存在 --> L["planLocked"]
    L -- 成功 --> M["启动 resident"]
    L -- errNeedEviction --> N["evictIdle"]
    N -- idle victim --> O["drainAndStop(idle)"]
    N -- 无 --> P{"starvation >= 60s、<br/>cooldown 已过、<br/>victim ready >= 60s？"}
    P -- 是 --> Q["drainAndStop(preempt)"]
    P -- 否 --> R["入队/重试直到<br/>placement_wait"]
    O --> S["beginStop：state=draining<br/>新请求等待 stop 结束"]
    Q --> S
    S --> T["等待 lease 归零<br/>或取消"]
    T --> U["POST /__flashcli/drain<br/>child：HTTP 503、WS 1013"]
    U --> V["等待 /health.idle"]
    V -- idle --> W["stopResident"]
    V -- "取消 / 非 idle" --> X["resumeStop + child resume"]
    W --> L
    J --> Y["proxy<br/>持有 lease/槽"]
    Y --> Z["release lease"]
```

空闲 reaper（1s tick）：

```mermaid
flowchart LR
    T["reap tick"] --> I["resident ready、leases=0、<br/>lastUsed < now-idle_stop"]
    I --> B{"InferenceBusy？<br/>active/queue/in-flight"}
    B -- 是 --> K["保留；touch lastUsed"]
    B -- 否 --> D["drainAndStop(idle)"]
    D -- "新请求到达" --> R["resume；服务新请求"]
    D -- idle --> S["停止 resident"]
```

### 7.3 基线说明

- `min_residency_seconds` 只约束 busy 抢占；idle resident 仍由 LRU 立即驱逐，idle stop 用
  `idle_stop_seconds`。
- `min_residency` 从 `readyAt` 开始，不是进程启动，所以慢启动不会吃掉服务窗口。
- `switch_cooldown_seconds` 是抢占切换的全局冷却，不是 idle 驱逐延迟；抢占被放弃时冷却
  仍保留，避免 retry storm。
- victim 永不打断；preempt drain 最多等 30s 请求边界，等不到就 resume。
- flashserver 对 draining resident 的新请求在 `Acquire` 中等待并撤销 drain，所以客户端是等待/
  重试而不是收到 `503`。child 的 drain 端点是最后一道边界：直达 child 的请求会得到 `503`，
  新的 WebSocket 以 `1013` 关闭。
- realtime 连接持有 lease 且计入 in-flight；只有每次 `response.create` 占槽。
- in-flight 统计除 `/health` 和 `/v1/models*` 元数据读取外的所有 HTTP 请求，加上打开的
  realtime WebSocket；`/v1/models*` 在 drain 期间仍可用，也不会延迟 idle stop。
- 后台工作（`responses` background、声明为 `job` 的路由）持有 serve host 槽位到终态；
  请求级状态/取消不占槽。

## 8. 待办（后续优化）

以下不在基线实现，只有真实需求出现时再做；每项都要同时更新 spec、代码和测试。

1. **自适应阈值**：用 `starvation = max(60, factor × p95_startup)`、
   `cooldown = max(60, p95_startup)` 和每模型 EWMA/p95 替代固定 60s。
2. **按工作量的 service quantum**：新启动模型先服务至少 N 个请求或一个实测时间片，
   再允许被抢，比固定 60s 更可预测。
3. **deadline-aware admission**：等待方剩余预算不足 `victim drain + candidate startup`
   时提前返回 `503`/`429`，不要先抢占再失败。
4. **保留请求年龄**：模型被驱逐后，其等待请求保留原始入队时间，避免反复被推到队尾。
5. **idle 驱逐 grace**：增加 `evict_idle_grace_seconds`（5–10s），避免刚空闲/刚启动就
   被其他 placement 驱逐。
6. **按模型/租户公平队列**：如果真有多租户公平需求，考虑 WFQ/DRR 或按应用配额；
   这与跨模型抢占是两件事，需要明确的调用方身份。
7. **队列上限粒度**：决定 `inference_queue_max` 是每 serve host 全局还是每模型，以及
   溢出返回 `queue_full` 还是 retry hint。
8. **多 GPU / co-residency**：当前 victim 选择偏单 resident；需要支持多卡模型或共享设备。
9. **抢占指标**：在 `/api/v1/scheduler` 和结构化日志暴露队列年龄、启动 p95、切换次数、
   抢占放弃次数、drain 时长；目前只有决策日志和当前状态。
10. **放弃抢占后的 cooldown**：决定 abort 时重置 `lastSwitch`（更快重试）还是保留
    （防 retry storm）；当前保留。
11. **异步 job 生命周期**：如果长后台 job 需要 host 可见的预算，增加 task lease/heartbeat，
    而不是只靠 `/health` 轮询；这也能区分 running/queued。
12. **流式媒体**：图片/TTS/ASR 增量结果属于独立计划
    `incremental_generation_protocols_plan.zh-CN.md`，不要混入调度器。

## 9. 基线验收

- `bash scripts/test.sh dev` 通过。
- `go test ./...` 通过。
- `tests/integration/server` 和 `tests/integration/serve` 用 dev 二进制通过。
- 真实 flashserver 启动会打印全部 `sched config` 行。
- §7.1 验证矩阵在合并前不能有“文档/测试缺失”的行。
