---
type: plan
status: active
summary: "Jig 首版技术选型、项目管理约定与分阶段实施计划"
updated: 2026-12-04
---

# Jig 首版实施计划

## 目标与范围

Jig 是一个可通过工作流配置约束生命周期的通用 Agent。主 Agent 和特化子 Agent 在阶段内部自主选择行动，控制层负责按配置组织规划、计划拆分、步骤执行、测试、审查、知识沉淀和收尾，并在计划步骤完成后提供可停止、可恢复的边界。

首版平台范围见[需求基线](requirements.md)；CLI、TUI、后端服务和按需打开的网页编辑器的能力与边界见[首版契约](10-contracts.md)。TUI 一边与 Agent 交互，一边展示只读流程图、当前阶段和运行状态；流程编辑在网页完成。原生桌面 GUI 后续再选择原生跨平台框架，本计划不采用 WebView 作为桌面 GUI 方案。

## 技术栈

| 部分 | 首版选择 | 用途 |
| --- | --- | --- |
| 核心 | Go、Eino ADK、Eino Graph | Agent 循环、模型与工具、子 Agent、阶段控制和图执行 |
| 会话 | SQLite、`modernc.org/sqlite` | 会话、消息、检查点、分支和工作流版本的本地持久化 |
| CLI / TUI | Cobra、Bubble Tea | 面向程序集成的短进程命令与交互式终端界面 |
| 编辑器 | React、TypeScript、React Flow | 按需启动的本地网页，编辑和校验工作流 |
| 服务 | Go HTTP 服务 | 按需提供会话控制、状态查询和事件流 |

CLI 默认启动一次、读取会话、完成指定操作并退出；会话状态保存在 SQLite。常驻服务由用户主动启动。编辑器运行独立临时本地服务，正常关闭时退出，连接异常断开后以心跳超时回收；不得影响独立运行的 Agent 服务。

工作流发布、执行版本绑定和会话恢复的行为以[首版契约](10-contracts.md)为准。阶段 0 验证 Eino Graph 能否承载这些行为。

## 项目管理取舍

参考 [vibe-project-init](https://github.com/MNFConde/my-skill/tree/82b21cb771b55c5319a87773986751a4c5e14095/skills/vibe-project-init) 的跨语言约定，结合 [Project Cairn](https://github.com/iBlinkQ/project-cairn) 管理项目知识；不采用参考项目的 Rust 布局或 Rust 工具链。

### 静态规范与动态沉淀

- `vibe-project-init` 管理静态规范：文档结构、项目规则、验收口径、脚本与提交约定。Project Cairn 管理动态知识：工作记录、阶段进展、专题经验和可复用知识候选。
- 根 `AGENTS.md` 保持精简，承载项目公共规则和阅读顺序；目录专属规则按需放在相应目录。已有公共规则只追加或有依据地修改，不由单个 Skill 独占。
- 可选 Skill 采用条件加载：根规则只保留必要的导航，具体 Skill 规则和个人 provider 配置放在各自的位置。公共 `AGENTS.md` 作为项目共享资产，不因 Cairn 的隐私策略而整体忽略。
- 项目事实保持单一来源：需求和验收放需求文档，架构与契约放规范文档，设计取舍放决策记录；其他地方链接回源。Cairn 记录过程与教训，不复制维护第二份技术规范。
- `todo.todo` 作为实施期的单一可执行清单，一项一行、完成即更新；Cairn 路线图承载里程碑和进度概览，不复制细粒度清单。

### 文档与协作

- 初始化时建立 `docs/README.md` 文档地图、`docs/requirements.md` 需求基线和一个架构总纲；领域设计文档随实际设计需要增长，不预建空文件。调研结果按主题记录；决策初期可使用单文件记录。
- `docs/` 文档使用 `type`、`status`、`summary`、`updated` frontmatter。契约变更先更新文档，再更新实现；尚未验证的方案和替代方案明确标注状态。
- Cairn 已按项目选择初始化为本地存储，外部知识库暂缓对接。
- 实施时评估并按需引入参考仓库的链接、frontmatter、方案标记和提交信息检查脚本；先验证脚本适配当前项目和环境，不把未经验证的检查作为已生效门禁。采用 Conventional Commits 作为提交格式约定，具体 Git 钩子待仓库和权限可用后配置并验证。
- 重复的项目验证逻辑按需固化为脚本并登记用途；一次性排障探针保持轻量。质量检查区分机器能判断的格式和需要人工审查的语义。

## Skill 选择

本次初始化将以下 Skill 安装到当前 Codex 用户目录。项目通过文档记录用途，Skill 本体由用户目录管理。

| 类别 | 选择与使用方式 |
| --- | --- |
| 项目组织 | [vibe-project-init](https://github.com/MNFConde/my-skill/tree/82b21cb771b55c5319a87773986751a4c5e14095/skills/vibe-project-init)：选用静态规范和项目管理方法 |
| 项目知识 | [project-cairn](https://github.com/iBlinkQ/project-cairn)：负责知识沉淀，与静态项目规范分工 |
| Go | [spf13/go-skills](https://github.com/spf13/go-skills/blob/main/go/SKILL.md)：Go 风格、并发、错误处理和测试 |
| Eino | 官方 [eino-agent](https://github.com/cloudwego/eino-ext/blob/main/skills/eino-agent/SKILL.md)、[eino-compose](https://github.com/cloudwego/eino-ext/blob/main/skills/eino-compose/SKILL.md)、[eino-component](https://github.com/cloudwego/eino-ext/blob/main/skills/eino-component/SKILL.md) |
| 设计模式 | [go-design-patterns](https://github.com/eduardo-sl/go-agent-skills/blob/main/skills/%28architecture%29/go-design-patterns/SKILL.md)：针对实际问题按需采用 |
| 前端 | [React 最佳实践](https://github.com/vercel-labs/agent-skills)和 [React Flow Skill](https://github.com/framara/react-flow-skill)：实现编辑器时按需使用 |
| 开发纪律 | [ub-mode](https://github.com/unclebob/ub-mode)：务实采用行为测试、分步验证和重构原则；不默认启用全部严格指标或自动推送 |

## 实施顺序与验收

阶段 0–7 和首版发布前文档已完成。每个阶段开工时先在[首版契约](10-contracts.md)明确可观察行为，再在[执行清单](../todo.todo)拆分任务。完成时从用户入口验证正常、失败和恢复路径，把复跑命令和结果链接到对应能力。阶段 4 的复跑步骤和结果见[阶段 4 HTTP 验收](testing/phase4.md)，阶段 5 见[交互 TUI 验收](testing/phase5.md)。阶段 7 和三平台用户文档上手复验见[首版交付验收](testing/phase7.md)。

| 阶段 | 依赖 | 通过条件 |
| --- | --- | --- |
| 0. 环境与技术验证 | 可用工具链 | 用可重复探针验证 Eino Graph 的关键语义，记录证据和采用决定。 |
| 1. 项目骨架与契约 | 可用工具链和 Git | Go CLI 与网页骨架可构建，项目规范、需求、架构和首版契约可查，本地知识管理已初始化。 |
| 2. CLI 最小闭环 | 0、1 | 用固定响应跑通规划、执行、真实测试命令、步骤完成后暂停，并由新进程恢复。 |
| 3. Agent 与会话能力 | 2 | 分别验收模型生成计划与执行、失败后的确认与重试、会话历史与旧版本恢复，见下节。 |
| 4. 后端服务与热更新 | 3 | 已通过。复用核心服务实现 HTTP API、同一事务事件批次和 SSE 续传；实测 CLI 与 HTTP 同修订争用、断线接续、同进程发布、失败发布及新旧会话版本绑定。[阶段 4 验收](testing/phase4.md) |
| 5. 交互 TUI | 4 | 已通过。[阶段 5 交互 TUI 验收](testing/phase5.md)：真实 PTY 输入、模型流式输出、暂停和恢复、会话切换、只读流程图、HTTP 断线重连及已提交状态。 |
| 6. 可视化编辑器 | 4 | 在浏览器完成编辑、校验和发布，用新会话验证结果。打开多个编辑页，分别测最后一页主动关闭与异常断连的回收时限，同时验证独立 Agent 服务仍可访问。[生命周期契约](10-contracts.md#编辑器生命周期) |
| 7 前置. 三平台架构与适配 | 5、6 | 先细化平台屏蔽层契约，在 Linux、Windows、macOS 实现并验证会话锁、进程管理、受控文件读取、[路径归属与目录身份](00-architecture.md#路径归属与目录身份)和 TUI 所需平台能力。在 GitHub Actions 三平台原生环境跑通构建和核心回归，验证并发、失败恢复与路径安全语义一致。 |
| 7. 首版交付 | 7 前置 | 已通过。[发布包验收](testing/phase7.md)覆盖三平台原生安装、升级、终端及跨系统远程路径；Linux 编辑器、旧会话恢复、性能与空闲资源已有证据。WSL 暂不作为首版验收条件。 |

阶段 7 验收通过后，已按[执行清单](../todo.todo)完成[用户手册](guide/README.md)和 README，并用实际候选包复核三平台快速上手；验收通过不自动创建正式发布或标签。

### 阶段 3 的三次验收

1. **计划与执行。** 先保留一份由阶段 2 程序生成的暂停会话及复现条件。用固定响应覆盖有效和无效的拆分结果，再用真实模型生成计划、调用工具并委派特化子 Agent。在步骤边界退出 CLI，从新进程继续并完成这份计划，核对步骤顺序、测试结果、审查结论和配置要求的沉淀产物。
2. **失败与恢复。** 注入模型超时、子 Agent 回调失败，以及工具动作结果落库前后的进程中断。从新进程查询诊断，分别走通已知结果复用、未知结果确认和显式重试，用外部动作实际发生的次数验收。
3. **历史与兼容。** 从历史检查点分别回退和分叉，在独立工作目录推进写入型分支，核对原历史和分支产物。压缩后按摘要来源找回原消息并继续运行。最后用新版 CLI 恢复阶段 2 的暂停会话，核对绑定版本、剩余步骤及命令执行次数。

### 阶段 0 的通过条件

- 循环中完成计划步骤后暂停，由另一进程从 SQLite 检查点继续，阶段顺序正确。旧版本可恢复并派生独立分支。
- 同一会话基于同一修订号并发推进，只有一次成功。注入命令执行后、检查点保存前的进程终止，恢复应给出明确状态，且不得静默重跑执行结果未确认的命令。
- 同一进程验证构图、发布、版本隔离和无效发布。在环境已配置凭证时，用真实模型验证一次工具调用及子 Agent 调用。缺少凭证时记录，并在阶段 3 接入真实模型时补验。
- 记录依赖组合和性能基线，检查此前 Sonic 的标准 JSON 回退。若薄适配仍无法满足循环、恢复和状态一致性，保留 Go 与适用的 Eino ADK 组件，评估 Jig 的轻量调度器。

### 验收原则

- 自动测试覆盖配置校验、循环、阶段顺序、命令失败、步骤后暂停、跨进程恢复、历史分叉、压缩可追溯、版本隔离和同会话并发冲突。
- 端到端覆盖 CLI 集成、TUI 交互与状态同步、编辑器保存后新任务使用新版、编辑器退出及异常断连后的服务回收。
- 对可确定复现的配置或输出使用小型 fixture 与 golden；不可确定的模型输出验证可观察行为和契约，不作字节一致性要求。真实终端和浏览器按里程碑抽验。
- 阶段 0 用固定输入、关闭模型请求的 CLI 冒烟命令记录冷进程耗时和测量条件，在阶段 2 根据基线确定性能预算。编辑器回收有明确时限，见[首版契约](10-contracts.md)。

## 已有验收记录

- 阶段 0 已选定 Eino Graph，并记录了循环恢复、分支、同进程发布、并发冲突、崩溃恢复和时延基线。[阶段 0 运行时验证](testing/phase0.md)
- 阶段 2 已用固定响应 Agent 完成跨进程 CLI 闭环，并建立短进程性能预算。[阶段 2 CLI 验收](testing/phase2.md)

## 首版之后待排期

- **三平台人工抽查**：复核真实终端显示、中文输入和系统快捷键，场景来自[阶段 7 自动化验收](testing/phase7.md#发布包验收口径)记录的覆盖盲区。
- **三平台桌面 GUI**：复用现有 Go 核心，流程编辑沿用网页。Fyne 与 MyGo 的原生 UI 模式作为候选，排期时再做原型和选型。可发布版本粗估 15–30 人日。
- **Android 客户端**：优先评估连接现有后端的远程客户端，有安全接入方式时粗估 5–10 人日。Android 本地执行另行评估。

粗估用于后续排期讨论。首版验收范围见[需求基线](requirements.md)。
