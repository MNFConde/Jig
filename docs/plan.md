---
type: plan
status: draft
summary: "Jig 首版技术选型、项目管理约定与分阶段实施计划"
updated: 2026-12-02
---

# Jig 初步实施计划

## 目标与范围

Jig 是一个可通过工作流配置约束生命周期的通用 Agent。主 Agent 和特化子 Agent 在阶段内部自主选择行动，控制层负责按配置组织规划、计划拆分、步骤执行、测试、审查、知识沉淀和收尾，并在计划步骤完成后提供可停止、可恢复的边界。

首版优先支持 Linux / WSL、短进程 CLI、有状态后端服务、可交互 TUI 和按需打开的网页工作流编辑器。TUI 一边与 Agent 交互，一边展示只读流程图、当前阶段和运行状态；流程编辑在网页完成。原生桌面 GUI 后续再选择原生跨平台框架，本计划不采用 WebView 作为桌面 GUI 方案。

## 技术栈

| 部分 | 首版选择 | 用途 |
| --- | --- | --- |
| 核心 | Go、Eino ADK、Eino Graph | Agent 循环、模型与工具、子 Agent、阶段控制和图执行 |
| 会话 | SQLite、`modernc.org/sqlite` | 会话、消息、检查点、分支和工作流版本的本地持久化 |
| CLI / TUI | Cobra、Bubble Tea | 面向程序集成的短进程命令与交互式终端界面 |
| 编辑器 | React、TypeScript、React Flow | 按需启动的本地网页，编辑和校验工作流 |
| 服务 | Go HTTP 服务 | 按需提供会话控制、状态查询和事件流 |

CLI 默认启动一次、读取会话、完成指定操作并退出；会话状态保存在 SQLite。常驻服务由用户主动启动。编辑器运行独立临时本地服务，正常关闭时退出，连接异常断开后以心跳超时回收；不得影响独立运行的 Agent 服务。

工作流发布、执行版本绑定和会话恢复的行为以[首版契约](contracts.md)为准。阶段 0 验证 Eino Graph 能否承载这些行为。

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

执行顺序见[清单](../todo.todo)。项目骨架作为阶段 0 探针的运行基础。阶段 0 是首个技术验证步骤，通过后进入阶段 2。每个阶段开工时再拆分具体任务。

| 阶段 | 依赖 | 通过条件 |
| --- | --- | --- |
| 0. 环境与技术验证 | 可用工具链 | 用可重复探针验证 Eino Graph 的关键语义，记录证据和采用决定。 |
| 1. 项目骨架与契约 | 可用工具链和 Git | Go CLI 与网页骨架可构建，项目规范、需求、架构和首版契约可查，本地知识管理已初始化。 |
| 2. CLI 最小闭环 | 0、1 | 用固定响应跑通规划、执行、真实测试命令、步骤完成后暂停，并由新进程恢复。 |
| 3. Agent 与会话能力 | 2 | 接入真实模型和特化子 Agent，验收审查、沉淀、回退、分叉、压缩和恢复异常处理。 |
| 4. 后端服务与热更新 | 3 | 同进程中新会话读取新版、旧会话能按原版恢复，拒绝发布时保留当前版本。 |
| 5. 交互 TUI | 4 | 同一界面可对话、控制执行、切换会话并查看只读流程图和当前阶段。 |
| 6. 可视化编辑器 | 4 | 浏览器可编辑、校验并发布工作流，最后一个编辑页面退出后回收临时服务。 |
| 7. 首版交付 | 5、6 | 在 Linux 和 WSL 上从干净环境安装并验收关键流程，记录冷启动、单步和空闲资源基线。 |

### 阶段 0 的通过条件

- 循环中完成计划步骤后暂停，由另一进程从 SQLite 检查点继续，阶段顺序正确。旧版本可恢复并派生独立分支。
- 同一会话基于同一修订号并发推进，只有一次成功。注入命令执行后、检查点保存前的进程终止，恢复应给出明确状态，且不得静默重跑执行结果未确认的命令。
- 同一进程验证构图、发布、版本隔离和无效发布；用真实模型做一次工具调用及子 Agent 冒烟验证。真实模型凭证通过环境提供。
- 记录依赖组合和性能基线，检查此前 Sonic 的标准 JSON 回退。若薄适配仍无法满足循环、恢复和状态一致性，保留 Go 与适用的 Eino ADK 组件，评估 Jig 的轻量调度器。

### 验收原则

- 自动测试覆盖配置校验、循环、阶段顺序、命令失败、步骤后暂停、跨进程恢复、历史分叉、压缩可追溯、版本隔离和同会话并发冲突。
- 端到端覆盖 CLI 集成、TUI 交互与状态同步、编辑器保存后新任务使用新版、编辑器退出及异常断连后的服务回收。
- 对可确定复现的配置或输出使用小型 fixture 与 golden；不可确定的模型输出验证可观察行为和契约，不作字节一致性要求。真实终端和浏览器按里程碑抽验。
- 阶段 0 用固定输入、关闭模型请求的 CLI 冒烟命令记录冷进程耗时和测量条件，在阶段 2 根据基线确定性能预算。编辑器回收有明确时限，见[首版契约](contracts.md)。

## 已知验证与未决事项

- 此前临时原型使用 Go 1.27.4、Eino 0.9.23 和 SQLite，验证了跨进程恢复、从同一检查点派生两个分支及新进程读取新版配置；更改待执行节点名称后恢复失败。
- 同进程配置更新、图循环、真实模型调用、崩溃恢复、同会话并发、性能及跨平台打包尚未完成实测，不应视为已验证。
- 当前 Jig 目录已初始化为本地 Git 仓库。阶段 1 搭建的骨架可用于复测，临时原型须按上述通过条件重建。
