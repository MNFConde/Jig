---
type: spec
status: active
summary: "版本化配置、会话恢复、事件与 CLI 的首版契约"
updated: 2026-12-02
---

# 首版契约

## 能力与交付阶段

| 阶段 | 契约范围 | 交付状态与依据 |
| --- | --- | --- |
| 2 | JSON 配置、快照发布与绑定、固定响应 Agent、命令执行、步骤后暂停、跨进程恢复、CLI 事件游标 | 已交付。[CLI 验收](testing/phase2.md)、[跨进程用例](../cmd/jig/main_test.go)、[动作结果复用用例](../jig_test.go) |
| 3 | 模型生成计划、工具与子 Agent、失败后的确认或重试、回退、分叉和压缩 | 已交付。[计划与执行验收](testing/phase3-model.md)、[失败与恢复验收](testing/phase3-recovery.md)、[历史与兼容验收](testing/phase3-legacy.md#阶段-38--新版恢复兼容验收) |
| 4 | HTTP 会话控制、事件续传、常驻服务热更新 | 待实现。 |
| 5、6 | 交互 TUI、网页编辑与临时服务回收 | 待实现。 |

## 工作流与发布

- 采用带 `schema_version` 的 JSON 配置。节点和 Agent 使用稳定 ID。定义包含节点、连线、明确的分支条件、循环退出条件、Agent 与子 Agent 配置、命令及计划步骤暂停点。界面布局与执行定义分开保存。
- 配置发布前解析、校验并构建执行图。编译成功后原子保存不可变快照并切换活跃版本。失败返回诊断，活跃版本保持原值。
- 会话创建时绑定执行快照。快照包含执行相关的提示词和 Agent 设置等引用内容，凭证仅记录引用。恢复时读取原版本。显式迁移的兼容性规则由支持该功能的阶段定义。

### 配置格式

阶段 2 首版支持 v1；阶段 3 增加 v2 生成计划。

`schema_version` 为 `1` 或 `2`，`start` 指定起始节点。v1 的 `steps` 是固定响应 Agent 使用的非空步骤名称数组；v2 不带 `steps`，由拆分 Agent 生成计划。`nodes` 定义节点，`edges` 定义带 `from`、`to` 和 `when` 的连线。版本 ID 由对应 schema 的规范化快照内容计算。v1 的规范化方式和既有版本 ID 保持兼容。相同内容可重复发布并激活同一版本。

v2 可选 `model` 配置，含 `model`、`base_url`、`timeout_ms` 和 `api_key_env`。省略该配置时采用确定性固定 Agent，保留离线验收路径。提供配置时 `model` 与 `base_url` 必填，`timeout_ms` 为零时适配器采用默认超时，`api_key_env` 可省略以允许本机无鉴权服务。快照通过环境变量名引用凭据。v1 必须省略 `model`，以保持既有规范化 hash。[模型适配设计](11-model-adapter.md)

| `nodes[].kind` | 行为 |
| --- | --- |
| `plan`、`split` | 使用内联 `prompt` 规划和拆分。起始路径依次经过两类节点各一次。 |
| `agent` | 以 `prompt` 配置步骤内任意阶段，按工作流顺序调用 Agent。 |
| `command` | 执行 `argv`，用 `prompt` 把结果交给 Agent。`on_failure` 可为 `stop` 或 `continue`。`timeout_ms` 省略时为 30000。 |
| `step_end` | 记录整个步骤已完成，按 `more_steps` 或 `done` 条件选择下一条边。 |
| `finish` | 记录工作流完成。 |

普通连线为 `when: "next"`。`step_end` 必须各有一条 `more_steps` 和 `done`，分别回到拆分后的第一个节点和进入 `finish`。由步骤数量决定循环次数，图在 `more_steps` 继续前保存检查点并暂停。最后一个步骤在同一次调用内完成收尾。发布拒绝未知字段、重复节点、非法连线、不可达节点及步骤循环以外的环。

### 阶段 3 生成的计划

v2 的模型拆分结果是有序的步骤列表，例如 `{"steps":[{"id":"inspect","title":"核查输入"},{"id":"verify","title":"验证结果"}]}`。核心校验列表非空、步骤 ID 非空且唯一、标题非空；多余字段、非法 JSON 和 NUL 字符也作为 `invalid_plan` 诊断。v1 继续按配置中的标题列表执行，分配确定性 ID `step-1`、`step-2` 等。

核心在执行首个步骤前，将已接受的计划、原规划响应和拆分响应与会话及工作流版本一起独立持久化。保存计划后崩溃时，新进程复用该计划和响应，不重新调用规划 Agent；因此计划落库后首个检查点尚未生成也不会改变计划。循环按保存列表的顺序和长度推进，检查点记录步骤位置和当前步骤 ID。新进程继续同一份计划。阶段 2 的旧会话仍从绑定的 v1 快照读取固定 `steps`，历史 v1 规范化 hash、Eino 检查点注册名和旧检查点字段保持兼容。

非法计划在执行任何步骤 Agent 或外部命令前产生 `invalid_plan` 事件，并与 `failed` 状态在同一事务提交；事件包含实际拆分节点 ID、稳定错误码和校验原因，状态查询从该事件返回诊断。CLI 错误码为 `invalid_plan`。非法计划不会存入已接受计划表，也不会作为已接受计划复用。后续显式重试可以重新拆分；普通继续调用不得隐式重试。

核心服务提供 `OpenWithAgent(ctx, path, workflow.Agent)` 注入入口，Agent 接收包含当前步骤 ID、标题和已接受计划的 `AgentInput`。`Open` 根据会话绑定快照选择模型适配器。未配置模型时继续用固定 Agent。显式注入的 Agent 覆盖配置适配器。

## 会话与外部动作

- 默认单步推进到下一个计划步骤的完成边界。完成前处理配置要求的测试、审查、沉淀和进度更新。需要用户输入、失败策略要求停止或中断时，提前返回对应状态。
- 检查点标识一次可恢复的状态。检查点查询、回退、分叉及其并发与历史消息边界按[会话历史契约](12-session-history.md)执行。文件和其他外部副作用由调用者处理。
- 同一会话同一修订号只接受一个推进请求。持久化推进所有权，提交时校验所有权及修订号。失去所有权的执行者不能发布检查点或成功状态。
- 外部动作执行前记录动作意图，结束后记录结果。遇到意图存在而结果未确认时，只有具备已声明且可验证的幂等语义的动作可自动重试。其余动作进入待确认状态，由调用者确认结果或明确重试。
- 上下文压缩产生带精确来源消息序号的摘要，原始消息仍可查阅。模型按压缩后的上下文继续运行。

阶段 3.7 的具体来源标识、摘要生成、检查点替换、迁移和验收契约见[会话上下文压缩](12-context-compression.md)。

阶段 2 直接执行 `argv`，配置可显式指定 shell。命令在绑定的工作目录运行，记录退出码、stdout、stderr 和截断状态。每个输出流保留前 64 KiB，启动错误或超时用退出码 `-1` 并附错误信息。结果先交给固定响应 Agent，再应用失败策略。`stop` 产生终态 `failed` 并保留之前的可恢复检查点。`pending_confirmation` 保留基准检查点，并禁止后续调用自动重试。显式确认和变更失败后的恢复策略留到阶段 3。SQLite 本地文件与按会话的系统锁用于短进程推进，连同数据库修订和所有权检查阻止并发写入。系统锁释放允许其他 Jig 进程接管，动作日志仍用于检测已经启动的外部进程。

### 阶段 3 失败与恢复

模型超时或工具、子 Agent 回调失败时，后续进程能查到失败节点、关联步骤、原因和可执行的恢复操作。失败记录与最近一次已提交的检查点可分别查询，调用者可区分失败尝试和已完成的步骤。

恢复时复用已接受的拆分计划和已落库动作结果。会产生外部写入的工具及子 Agent 遵守同一动作日志规则。结果未知且无法验证幂等性的动作进入 `pending_confirmation`。

`session failure --session ID` 从同一已提交视图返回会话、失败节点和步骤、诊断事件、动作键及结果状态。`failure.recovery` 给出当前可执行的恢复操作。模型超时、模型请求失败、审查子 Agent 或只读工具失败，以及非法计划均可显式重试，诊断事件分别记录 `model_timeout`、`model_request_failed`、`specialist_failed`、`tool_failed` 或 `invalid_plan`。

`session confirm --session ID --revision N --action KEY --result FILE` 接收校验通过的 `CommandResult` JSON。例如 `{"exit_code":0,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false}`。`session retry --session ID --revision N [--action KEY]` 可重试无外部副作用的模型及回调失败，或用动作键授权一次未知外部动作重跑。已知命令结果继续复用。按照 `on_failure: stop` 产生的命令失败保持终态。

确认或重试递增修订，并恢复到初始检查点的 `ready` 或既有图检查点的 `paused`。后续 `session resume` 执行推进。同一修订上的确认或重试最多一个成功，过期修订返回 `conflict`。未知动作在确认结果或获得新执行授权后才可恢复。

## 事件与集成 CLI

- 持久事件至少包含可恢复的会话内序号、会话 ID、工作流版本和事件类型，节点相关事件附带节点 ID。查询可从序号继续。流式输出可包含临时片段，持久事件和检查点作为恢复依据。
- CLI 默认单次运行。当使用机器输出模式时，标准输出仅包含单个 JSON 结果或逐行 JSON 事件，标准错误用于诊断。事件流以明确的终态结束。
- 首版约定退出码 `0` 为指定操作成功（含按计划暂停），`1` 为执行或存储失败，`2` 为无效请求或不存在的资源，`3` 为并发冲突，`4` 为外部动作待确认。
- 机器调用至少能读取返回的会话 ID、当前修订、检查点、工作流版本和状态，并将这些标识用于继续或分叉。

### CLI 命令

`--db PATH` 选择本地数据库，缺省使用 `$XDG_DATA_HOME/jig/state.db`，未配置时使用 `~/.local/share/jig/state.db`。默认 `--format json`，`session events` 同时支持 `--format jsonl`。可变更现有会话的命令必须提供 `--revision`。帮助和版本输出供终端阅读。

| 命令 | 参数与结果 |
| --- | --- |
| `workflow validate FILE`、`workflow publish FILE` | 校验并构图，返回 `validated` 或 `published` 及 `workflow_version`。发布另外保存并激活快照。 |
| `session create` | 可选 `--workdir DIR`，默认调用进程的工作目录。返回绑定当前版本的 `ready` 会话。 |
| `session add` | `--session ID --revision N --text TEXT`，追加一条消息。 |
| `session step`、`session resume` | `--session ID --revision N`。推进到一个完整步骤边界，返回 `paused`、`completed`、`failed` 或 `pending_confirmation`。 |
| `session status` | `--session ID`，读取最后持久状态。 |
| `session events` | `--session ID [--after N]`，按递增序号返回指定位置之后的事件。 |
| `session failure` | `--session ID`，查询最近失败诊断、相关节点与步骤，以及动作结果状态。 |
| `session confirm` | `--session ID --revision N --action KEY --result FILE`，记录校验通过的 `CommandResult` 并递增修订，不推进工作流。 |
| `session retry` | `--session ID --revision N [--action KEY]`，授权纯模型失败重试，或显式授权未知外部动作重跑；不推进工作流。 |
| `session compress` | `--session ID --revision N --text SUMMARY`，保存调用者提供的摘要和原始消息来源，返回 `summary_id` 及新 revision；不推进工作流。 |
| `session sources` | `--session ID --summary ID`，递归返回摘要对应的原始消息事件序号和文本。 |

会话结果包含 `session_id`、`revision`、`checkpoint_id`、`workflow_version` 和 `status`。业务失败可附 `error`，含稳定的 `code` 和可读的 `message`。不存在会话、无效输入、并发冲突和待确认分别使用 `not_found`、`invalid_request`、`conflict` 和 `pending_confirmation`，其他执行失败使用 `execution_error`。事件包含 `seq`、`session_id`、`workflow_version`、`type`，可附 `node_id`、`step` 和 `data`。JSON 查询在会话结果上附 `events` 数组，JSONL 逐条输出事件，末行以 `type: "result"` 包装会话结果。`--after` 为独占游标。

首次推进前的结果示例为 `{"session_id":"…","revision":0,"checkpoint_id":"…","workflow_version":"sha256:…","status":"ready"}`。第一次成功推进后为 `paused`，产生新修订和新检查点。第二次从该检查点推进后为 `completed`。

### 阶段 4 事件续传（待实现）

阶段 2 的 CLI 先读事件，再读会话状态。并发推进时，返回的状态可能比本批事件更新。阶段 4 的 HTTP 查询和断线续传以会话内的持久事件序号为游标。每批响应的状态、修订和末尾事件序号对应同一已提交视图。客户端从最后收到的持久序号继续，临时流式片段不推进游标。

## 编辑器生命周期

编辑器临时服务仅监听本机。最后一个编辑页主动退出时触发服务关闭，异常断连通过心跳超时回收。阶段 6 首版验收目标为主动关闭后 2 秒内、异常断连后 15 秒内停止监听。服务关闭不得影响独立运行的 Agent 服务。
