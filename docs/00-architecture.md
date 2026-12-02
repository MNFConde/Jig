---
type: architecture
status: draft
summary: "Jig 核心、运行适配与各界面的依赖方向"
updated: 2026-12-02
---

# 架构总纲

CLI 和 HTTP 服务调用同一核心用例。TUI 可以调用本地用例或通过 HTTP 连接已有服务。浏览器编辑器通过独立临时服务读取、校验、发布配置。原生 GUI 后续可沿用服务边界。

~~~mermaid
flowchart LR
    CLI --> Core[Go 核心]
    TUI --> Core
    TUI --> HTTP[可选 HTTP 服务]
    HTTP --> Core
    Browser[网页编辑器] --> Editor[临时编辑服务]
    Editor --> Core
    Core --> Graph[阶段调度适配]
    Core --> Agent[Agent 和模型适配]
    Core --> Store[SQLite 适配]
~~~

- 核心拥有工作流定义、计划步骤、会话修订和事件。核心契约采用 Jig 自己的数据类型。
- 调度适配根据已校验的配置和 Agent 定义构建 Eino Graph。Jig 持有会话和检查点的持久化边界。Eino ADK 计划在阶段 3 接入模型、工具和子 Agent。[阶段 0 运行时验证](testing/phase0.md)
- SQLite 适配负责会话历史、分支、检查点、执行状态与发布版本。一次成功推进的状态和持久事件作为一个提交边界。
- CLI 默认打开本地存储并直接执行单次请求。若已有服务同时访问同一存储，双方遵守相同的写入规则。HTTP 服务负责长连接与事件流。
- 编辑器和运行方共用配置格式与核心校验逻辑。临时编辑服务及正式后端分别管理自己的监听器与生命周期。

阶段 2 的 `cmd/jig` 通过根包 `jig.Service` 调用用例。`workflow/` 负责配置校验、构图和步骤调度，`session/` 负责 SQLite 事务、检查点、事件和动作日志。`web/` 当前提供编辑器预览骨架。阶段 3 的模型适配沿用核心调用边界，后续 HTTP 和 TUI 复用同一组会话用例。各能力的交付状态见[首版契约](10-contracts.md#能力与交付阶段)。
