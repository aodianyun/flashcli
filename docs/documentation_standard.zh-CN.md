# 文档规范

<p align="right"><a href="documentation_standard.md">English</a> · <strong>简体中文</strong></p>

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
| API 参考 | `<area>-api.md` | `flashserver-api.md` |
| 架构 / 模块图 | `architecture.md`、`module_layers.md` | — |

规则：

- 使用小写 `snake_case`；不要空格、日期、版本号或作者名。
- flashserver 相关的契约、计划和 API 文档必须带 `flashserver` 前缀
  （`flashserver_*`）。
- 计划与其契约使用相同的 `<area>_<topic>` 主干。
- 英文为基本文件名；中文镜像在同一目录追加 `.zh-CN.md`
  （例如 `plans/foo_plan.zh-CN.md`）。

## 3. 权威性

- `docs/` 下的 **spec** 描述必须实现的行为；代码、测试和计划不得与之冲突。
  行为变更必须在同一次变更中更新权威 spec（§7）。
- `docs/plans/` 下的 **plan** 描述交付顺序、里程碑、测试和退出条件，可以在不改变
  契约的前提下调整；plan 与 spec 冲突时以 spec 为准。
- **标准**（`*_standard.md`）定义格式（manifest、应用、执行 ABI）和贡献流程
  （开发验证、测试编写、发布）。
- **指南**解释稳定契约的用法，不得自行发明规则。

## 4. 语言镜像

- 除生成文件或第三方文件外，每个英文文档都要在同目录提供 `.zh-CN.md` 镜像。
- 同一次变更中同时更新两种语言。标题、表格和代码块结构保持一致；翻译正文，
  不翻译标识符、路径或命令输出。
- 每个文件顶部放另一个语言的链接。

## 5. 索引与链接

- 每个文档都要登记到 `docs/README.md` 和 `docs/README.zh-CN.md`，写一行用途和读者。
- 使用相对 Markdown 链接。`docs/plans/` 中引用根目录 spec 用 `../<spec>.md`；
  并显式链接中文镜像。
- 不要链接生成文件、`dist/`、构建产物或外部 clone。
- 提交前运行文档链接检查（或等价检查）。

## 6. 内容规则

- 一个文档只讲一个概念；删除或修正过时内容，不要层层叠加说明。
- 先写契约，再写细节和示例。
- 模型专属行为放在 bundle 文档中，不要写进 host 文档。
- 计划必须包含：目标、工作流/里程碑、交付物、测试、退出条件、强制规则。
- 不要在计划里复制 spec；用链接引用。

## 7. 行为与契约文档同步

可观察的行为变更在权威文档同步更新之前不算完成。规则适用于代码、脚本、manifest、
安装器和桌面行为，不限于 HTTP。

| 变更 | 需要更新的权威文档（含 `.zh-CN.md` 镜像） |
|---|---|
| HTTP 网关/管理端点、schema、状态码、header 或限制 | `go/internal/server/openapi.yaml`（唯一来源）、`docs/flashserver-api.md`，以及所属 spec（例如 `docs/flashserver_gateway_scheduler_spec.md`） |
| CLI 命令、参数、输出、退出码或缓存语义 | `docs/cli_guide.md`；面向用户时同时更新 `README.md` |
| 调度、放置、生命周期或准入 | `docs/flashserver_gateway_scheduler_spec.md`；只有交付顺序变化时才更新 plan |
| 日志事件、级别、关联 id 或字段 schema | `docs/logging_standard.md`（以及所属 spec 的可观测性章节） |
| 桌面行为、偏好或启动参数 | `docs/flashserver-desktop.md`、`desktop/README.md` |
| Bundle 协议、serve ABI、manifest 或分类行为 | `docs/bundle_serve_protocols.md`、`docs/bundle_publish_standard.md`、对应分类标准，以及 bundle `README`/`BUILD` |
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

- `go/internal/server/openapi.yaml` 是 HTTP 契约的**唯一**来源，嵌入 daemon 并通过
  `/openapi.yaml` 提供。不要在 `docs/` 下再存一份。
- 端点或 schema 变更还要更新 `docs/flashserver-api.md` + `.zh-CN.md`。`/docs` 使用
  内嵌 Swagger UI（`go/internal/server/web/swagger/`）直接渲染 `/openapi.yaml`，
  不再维护第二份路由表或 schema 副本。
- 删除或重命名端点时，全仓搜索旧路径，增加验收测试确认已不可用，并确认返回 404。
- 用户可见变更要写入权威 spec，不能只改 API 参考。

## 8. 文档变更检查清单

- [ ] 目录和文件名符合 §1–§2。
- [ ] 英文与中文镜像同时更新。
- [ ] `docs/README.md` 与 `docs/README.zh-CN.md` 已更新。
- [ ] 相对链接从文件所在目录可解析。
- [ ] spec/plan 的权威性清晰（§3）。
- [ ] 行为/契约文档已按 §7 同步（权威文档、OpenAPI 来源、API 参考与中文镜像）。
- [ ] 过时内容已删除或修正。
- [ ] 链接检查通过，无断链。
