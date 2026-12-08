# 模型调度优化计划

<p align="right"><a href="model_scheduling_optimization_plan.md">English</a> · <strong>简体中文</strong></p>

状态：**仅讨论，尚未实施**。当前契约仍以
[../flashserver_gateway_scheduler_spec.zh-CN.md](../flashserver_gateway_scheduler_spec.zh-CN.md)
为准。本文记录后续要做的模型亲和/公平调度方案。

## 1. 范围

当前调度器已经提供：

- 按需启动/停止 resident、lease、空闲停止、LRU 驱逐和显存准入；
- 有界 placement 队列（`queue_max`、`queue_timeout_seconds`）；
- Python engine `serve.concurrency == 1` 时的 host 推理队列；`serve.concurrency > 1`
  的模型直接交给 bundle 自己的 gate。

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
| `queue_max` | `64` | placement + `concurrency == 1` 推理等待者 |
| `queue_timeout_seconds` | `30` | 现有配置；冷模型场景应大于预期启动 + 推理时间 |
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
