# 文档规范

[English](documentation_standard.md) · **简体中文**

文档存放位置、命名和同步方式的权威规则。新增或移动文档时必须遵守。

## 1. 目录布局

| 位置 | 内容 |
|---|---|
| `docs/` | 权威规范、标准、用户指南和架构文档；一个文件只讲一个概念。 |
| `docs/plans/` | 交付计划与里程碑清单；计划**不是**行为契约。 |
| `docs/archive/` | 已被取代、仅保留历史参考的规范；不代表当前行为。 |
| `docs/README.md` / `docs/README.zh-CN.md` | 文档索引；每个文档都必须登记。 |
| `docs/images/` | 架构图/流程图：手工排版总览 SVG、权威 Graphviz `.dot` 流程源文件、渲染后的 `.svg`/`.png`。要求见 [CONTRIBUTING.md → Architecture and flow diagrams](../CONTRIBUTING.md#architecture-and-flow-diagrams)。 |
| 根目录 `README.md`、`AGENTS.md`、`CONTRIBUTING.md` | 项目概览与贡献规则（不是功能规范）。 |

未经本规范与索引更新，不要在 `docs/` 下新增子目录。

## 2. 命名

| 类型 | 模式 | 示例 |
|---|---|---|
| 权威契约 | `<area>_<topic>_spec.md` | `flashserver_gateway_scheduler_spec.md` |
| 交付计划 | `plans/<area>_<topic>_plan.md` | `plans/flashserver_gateway_scheduler_plan.md` |
| 标准 / 格式 | `<topic>_standard.md` | `bundle_publish_standard.md` |
| 指南 / 教程 | `<topic>_guide.md` | `bundle_builder_guide.md` |
| API 参考 | `<area>_api.md` | `flashserver_api.md` |
| 架构 / 模块图 | `architecture.md`、`module_layers.md` | — |

规则：

- `docs/` 下的文件（包括 `docs/images/` 中的文件名主干）统一使用小写 `snake_case` 和下划线 `_`；不要使用连字符、空格、日期、版本号或作者名。固定的语言后缀 `.zh-CN` 保留连字符。
- 该规则只约束文档文件名；命令、脚本、包和二进制标识符保持现有命名。
- flashserver 相关的契约、计划和 API 文档必须带 `flashserver` 前缀（`flashserver_*`）。
- 计划与其契约使用相同的 `<area>_<topic>` 主干。
- 英文为基本文件名；中文镜像在同一目录追加 `.zh-CN.md`（例如 `plans/foo_plan.zh-CN.md`）。

## 3. 权威性

- `docs/` 下的 **spec** 描述必须实现的行为；代码、测试和计划不得与之冲突。行为变更必须在同一次变更中更新权威 spec（§7）。
- `docs/plans/` 下的 **plan** 描述交付顺序、里程碑、测试和退出条件，可以在不改变契约的前提下调整；plan 与 spec 冲突时以 spec 为准。
- **标准**（`*_standard.md`）定义格式（manifest、应用、执行 ABI）和贡献流程（开发验证、测试编写、发布）。
- **指南**解释稳定契约的用法，不得自行发明规则。

## 4. 语言镜像

- 除生成文件或第三方文件外，`docs/` 下的每个英文文档以及 bundle 文档（`README.md` / `BUILD.md`）都要在同目录提供 `.zh-CN.md` 镜像。根目录 `README.md` 有 `README.zh-CN.md`。
- 根目录 `CONTRIBUTING.md`、`AGENTS.md` 和 `THIRD_PARTY_NOTICES.md` 只使用英文，不需要 `.zh-CN.md` 镜像。
- 同一次变更中同时更新两种语言。标题、表格和代码块结构保持一致；翻译正文，不翻译标识符、路径或命令输出。
- 每个有镜像的文件顶部放另一个语言的链接。

## 5. 索引与链接

- 每个文档都要登记到 `docs/README.md` 和 `docs/README.zh-CN.md`，写一行用途和读者。
- 使用相对 Markdown 链接。`docs/plans/` 中引用根目录 spec 用 `../<spec>.md`；并显式链接中文镜像。
- 不要链接生成文件、`dist/`、构建产物或外部 clone。
- 提交前运行文档链接检查（或等价检查）。

## 6. 内容规则

- 一个文档只讲一个概念；删除或修正过时内容，不要层层叠加说明。
- 先写契约，再写细节和示例。
- 模型专属行为放在 bundle 文档中，不要写进 host 文档。
- 计划必须包含：目标、工作流/里程碑、交付物、测试、退出条件、强制规则。
- 不要在计划里复制 spec；用链接引用。
- 当计划中的所有事项均已实现，且其行为已由权威 spec 或标准覆盖时，从 `docs/plans/` 删除该计划。仍有未完成工作、提案或长期强制规则的计划应保留。
- 文档使用 UTF-8 Markdown，禁止乱码、除换行/制表符外的 C0 控制字符以及 `U+FFFD` 替换字符。通过 shell 或 API 写入时，先把内容写入 UTF-8 文件并序列化（例如 JSON）；不要把 Markdown 放进 PowerShell 双引号 here-string，反引号转义会丢失字符并注入控制字符。
- 不要按固定列宽手工折行正文或列表项。每个段落和列表项在源文件中保持一行，避免渲染器把视觉换行显示成断句；代码块、表格、HTML 和嵌套列表标记保持原有结构。修改 Markdown 后运行 `python scripts/test_markdown_layout.py`；单元测试会对整个仓库执行同一检查。
- 每句话都必须相关且可理解：用平实语言把行为、契约或决策讲清楚，提供足够上下文。不要写无关琐事、未解释的内部简写、含糊填充内容或未跟踪的本地构建产物路径/哈希；本地构建或测试只写“已在本地构建/验证”，除非产物已提交或正式发布。

## 7. 行为与契约文档同步

可观察的行为变更在权威文档同步更新之前不算完成。规则适用于代码、脚本、manifest、安装器和桌面行为，不限于 HTTP。

| 变更 | 需要更新的权威文档（含 `.zh-CN.md` 镜像） |
|---|---|
| HTTP 网关/管理端点、schema、状态码、header 或限制 | `go/internal/server/openapi.yaml`（唯一来源）、`docs/flashserver_api.md`，以及所属 spec（例如 `docs/flashserver_gateway_scheduler_spec.md`） |
| CLI 命令、参数、输出、退出码或缓存语义 | `docs/cli_guide.md`；面向用户时同时更新 `README.md` |
| 调度、放置、生命周期或准入 | `docs/flashserver_gateway_scheduler_spec.md`；只有交付顺序变化时才更新 plan |
| 日志事件、级别、关联 id 或字段 schema | `docs/logging_standard.md`（以及所属 spec 的可观测性章节） |
| 桌面行为、偏好或启动参数 | `docs/flashserver_desktop.md`、`desktop/README.md` |
| Bundle 协议、serve ABI、manifest 或分类行为 | `docs/bundle_serve_protocols.md`、`docs/bundle_publish_standard.md`、对应分类标准，以及 bundle `README`/`BUILD` |
| 加速器/运行时 token、GPU 快照/显存语义、manifest 兼容匹配或设备可见性 | `docs/accelerator_runtime_standard.md`；相关契约变化时同步更新 `bundle_publish_standard.md`/调度 spec |
| 设备身份、遥测或对外上报 | `docs/device_identity_spec.md` |
| 安装/升级、端口、环境变量、安装包或发布资产 | `docs/installer_usage.md`、`docs/environment.md`、`docs/release_assets.md` |
| 架构、共享模块或职责边界 | `docs/architecture.md`、`docs/module_layers.md` |
| 其他行为 | 对应的权威 spec/标准；不存在时新增或扩展一个 |

规则：

- 行为变更没有同步权威文档就是不完整的变更；不能只带代码和测试合并。
- 同一次变更同时更新英文文档与 `.zh-CN.md` 镜像；保持标题、表格和代码块结构一致。
- 删除或改写过期内容，不要在旧内容上叠加矛盾说法。
- 不要在 API 参考或指南里复制 spec；链接到所有者文档。
- 新增公开面时，把它加入本表（或所属标准），让下一次变更知道该改哪里。
- Reviewer 必须按 diff 检查映射；文档与代码矛盾本身就是缺陷，即使本次没有改到该文档。

### 7.1 HTTP 契约

- `go/internal/server/openapi.yaml` 是 HTTP 契约的**唯一**来源，嵌入 daemon 并通过 `/openapi.yaml` 提供。不要在 `docs/` 下再存一份。
- 端点或 schema 变更还要更新 `docs/flashserver_api.md` + `.zh-CN.md`。`/docs` 使用内嵌 Swagger UI（`go/internal/server/web/swagger/`）直接渲染 `/openapi.yaml`，不再维护第二份路由表或 schema 副本。
- 删除或重命名端点时，全仓搜索旧路径，增加验收测试确认已不可用，并确认返回 404。
- 用户可见变更要写入权威 spec，不能只改 API 参考。

## 8. 文档变更检查清单

- [ ] 目录和文件名符合 §1–§2（文件名主干使用下划线；仅 `.zh-CN` 后缀保留连字符）。
- [ ] 英文与中文镜像同时更新。
- [ ] `docs/README.md` 与 `docs/README.zh-CN.md` 已更新。
- [ ] 相对链接从文件所在目录可解析。
- [ ] spec/plan 的权威性清晰（§3）。
- [ ] 行为/契约文档已按 §7 同步（权威文档、OpenAPI 来源、API 参考与中文镜像）。
- [ ] 过时内容已删除或修正。
- [ ] UTF-8 洁净：无乱码、控制字符或替换字符；内容相关且可理解（§6）。
- [ ] 链接检查通过，无断链。
