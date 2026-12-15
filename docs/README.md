---
type: index
status: active
summary: "Jig 的文档入口与事实来源"
updated: 2026-12-15
---

# 文档地图

使用 Jig 请先读用户手册；开发时先读需求基线和架构总纲，再按任务查阅契约、计划、决策及验收记录。

### 用户

| 文档 | 内容 |
| --- | --- |
| [用户手册](guide/README.md) | 三平台安装与上手、CLI/TUI、工作流与恢复、Linux 网页编辑器和后端、升级及排障。 |

### 上游

| 文档 | 内容 |
| --- | --- |
| [需求基线](requirements.md) | 首版用户能力与 Crush 迁移验收目标。 |

### 规范

| 文档 | 内容 |
| --- | --- |
| [架构总纲](00-architecture.md) | 当前依赖方向、Crush 原生终端与独立工作流宿主。 |
| [首版契约](10-contracts.md) | 工作流、会话、事件、CLI、HTTP 和交互 TUI 的对外行为。 |
| [模型适配设计](11-model-adapter.md) | 阶段 3 模型快照、Eino Runner、受控工具和失败观测。 |
| [会话历史检查点、回退与分叉](12-session-history.md) | 阶段 3.6 历史检查点、回退和分叉契约及验收口径。 |
| [会话上下文压缩](12-context-compression.md) | 阶段 3.7 摘要来源、检查点上下文替换与兼容契约。 |
| [可集成核心与能力插件规划](13-plugin-architecture.md) | 其他宿主可选的插件设计、权限与恢复边界。 |

### 论证

| 文档 | 内容 |
| --- | --- |
| [项目决策记录](decisions.md) | 项目决策的背景、依据、影响和规范位置；需要了解取舍时阅读。 |

### 计划与验证

| 文档 | 内容 |
| --- | --- |
| [项目计划](plan.md) | 技术栈、项目管理约定、阶段依赖和通过条件。 |
| [阶段 0 运行时验证](testing/phase0.md) | 运行时选型、复跑命令和无模型请求的时延基线。 |
| [阶段 2 CLI 验收](testing/phase2.md) | 跨进程验收和短进程性能预算。 |
| [阶段 3 旧会话基线](testing/phase3-legacy.md) | 用阶段 2 CLI 重建用于兼容验收的暂停会话。 |
| [模型适配真实验收](testing/phase3-model.md) | 本地 OpenAI-compatible 模型的跨进程步骤、工具调用与产物核对。 |
| [失败与恢复验收](testing/phase3-recovery.md) | 模型与子 Agent 失败、动作确认和显式重试。 |
| [阶段 4 HTTP 验收](testing/phase4.md) | CLI 与 HTTP 并发推进、SSE 续传及同进程配置发布版本绑定。 |
| [阶段 5 TUI 验收](testing/phase5.md) | 真实 PTY 输入、模型流式片段、暂停恢复、会话切换及 HTTP 断线续接。 |
| [阶段 6 浏览器验收](testing/phase6.md) | Chromium 中的可视化编辑、核心校验/发布、多会话版本绑定及临时服务生命周期。 |
| [阶段 7 首版交付验收](testing/phase7.md) | 三平台原生回归、安装、升级恢复、跨系统终端、性能与资源证据及自动化边界。 |
| [阶段 8 验证](testing/phase8.md) | 阶段起点覆盖率和后续验收证据。 |
| [阶段 9 验证](testing/phase9.md) | TUI 完整操作入口的阶段起点覆盖率、契约交付和后续验收证据。 |
| [Crush 集成验证](testing/crush-spike.md) | 独立分支的集成边界、故障恢复和上游升级验收。 |
| [Crush fork 固定与升级验收](testing/crush-fork.md) | 阶段 10 固定版本、许可边界、补丁预算、上游试合并与回退步骤。 |
| [阶段 11 验收](testing/phase11.md) | 独立宿主、Crush 文本能力限制、协议核对、恢复与权限验证。 |
| [阶段 12 验收](testing/phase12.md) | 单文件权限、真实与模拟模型、测试修正、用量和跨进程恢复。 |
| [阶段 13 验收](testing/phase13.md) | Crush 原生终端命令、会话隔离、一次性审批与提问。 |
| [阶段 14 验收](testing/phase14.md) | 配置发布、凭据边界、备份与历史恢复。 |
| [阶段 15 验收](testing/phase15.md) | 进程强杀、三平台回退、上游重放和真实任务。 |
| [阶段 T 验证](testing/phase-t.md) | 阶段 8、9、T 共用的验收矩阵、三平台 CI、凭据与模型复跑、覆盖率和人工抽查记录。 |
| [阶段 10 前置专项验证](testing/pre-phase10.md) | TUI 断线恢复、写入核对、临时输出、代码拆分与 Linux 验收。 |
| [代码组织重构验证](testing/refactor.md) | 包边界、覆盖率基线与重构后比较、旧会话兼容和平台验证范围。 |
| [执行清单](../todo.todo) | 当前可执行项目步骤。 |

修改时先更新所属文档，再由其他文档链接引用。环境安装与检查命令见 [README](../README.md)。
