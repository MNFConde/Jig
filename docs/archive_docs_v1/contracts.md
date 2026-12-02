---
type: spec
status: draft
summary: "版本化配置、会话恢复、事件与 CLI 的首版契约"
updated: 2026-12-02
---

# 首版契约

下文定义首版约束。阶段 2 固定本地 CLI 的命令和工作流配置，后续阶段扩充会话和服务能力。

## 工作流与发布

- 采用带 `schema_version` 的 JSON 配置。节点和 Agent 使用稳定 ID。定义包含节点、连线、明确的分支条件、循环退出条件、Agent 与子 Agent 配置、命令及计划步骤暂停点。界面布局与执行定义分开保存。
- 配置发布前解析、校验并构建执行图。编译成功后原子保存不可变快照并切换活跃版本。失败返回诊断，活跃版本保持原值。
- 会话创建时绑定执行快照。快照包含执行相关的提示词和 Agent 设置等引用内容，凭证仅记录引用。恢复时读取原版本。显式迁移的兼容性规则由支持该功能的阶段定义。

### 阶段 2 配置

`schema_version` 为 `1`，`start` 指定起始节点，`steps` 是固定响应 Agent 在拆分阶段使用的非空步骤名称数组。`nodes` 定义节点，`edges` 定义带 `from`、`to` 和 `when` 的连线。版本 ID 由规范化快照内容计算。相同内容可重复发布并激活同一版本。

| `nodes[].kind` | 行为 |
| --- | --- |
| `plan`、`split` | 使用内联 `prompt` 规划和拆分。起始路径依次经过两类节点各一次。 |
| `agent` | 以 `prompt` 配置步骤内任意阶段，按工作流顺序调用 Agent。 |
| `command` | 执行 `argv`，用 `prompt` 把结果交给 Agent。`on_failure` 可为 `stop` 或 `continue`。`timeout_ms` 省略时为 30000。 |
| `step_end` | 记录整个步骤已完成，按 `more_steps` 或 `done` 条件选择下一条边。 |
| `finish` | 记录工作流完成。 |

普通连线为 `when: "next"`。`step_end` 必须各有一条 `more_steps` 和 `done`，分别回到拆分后的第一个节点和进入 `finish`。由步骤数量决定循环次数，图在 `more_steps` 继续前保存检查点并暂停。最后一个步骤在同一次调用内完成收尾。发布拒绝未知字段、重复节点、非法连线、不可达节点及步骤循环以外的环。

## 会话与外部动作

- 默认单步推进到下一个计划步骤的完成边界。完成前处理配置要求的测试、审查、沉淀和进度更新。需要用户输入、失败策略要求停止或中断时，提前返回对应状态。
- 检查点标识一次可恢复的状态。回退从选定检查点重新推进，保留原历史以便追溯。分叉产生新会话，继承选定检查点及其工作流版本。回退和分叉覆盖会话状态，文件和其他外部副作用由调用者处理。写入型分叉需要显式指定工作目录，再进入执行。
- 同一会话同一修订号只接受一个推进请求。持久化推进所有权，提交时校验所有权及修订号。失去所有权的执行者不能发布检查点或成功状态。
- 外部动作执行前记录动作意图，结束后记录结果。遇到意图存在而结果未确认时，只有具备已声明且可验证的幂等语义的动作可自动重试。其余动作进入待确认状态，由调用者确认结果或明确重试。
- 上下文压缩产生带来源范围的摘要，原始消息仍可查阅。模型按压缩后的上下文继续运行。

阶段 2 直接执行 `argv`，配置可显式指定 shell。命令在绑定的工作目录运行，记录退出码、stdout、stderr 和截断状态。每个输出流保留前 64 KiB，启动错误或超时用退出码 `-1` 并附错误信息。结果先交给固定响应 Agent，再应用失败策略。`stop` 产生终态 `failed` 并保留之前的可恢复检查点。`pending_confirmation` 保留基准检查点，并禁止后续调用自动重试。显式确认和变更失败后的恢复策略留到阶段 3。SQLite 本地文件与按会话的系统锁用于短进程推进，连同数据库修订和所有权检查阻止并发写入。系统锁释放允许其他 Jig 进程接管，动作日志仍用于检测已经启动的外部进程。

## 事件与集成 CLI

- 持久事件至少包含可恢复的会话内序号、会话 ID、工作流版本和事件类型，节点相关事件附带节点 ID。查询可从序号继续。流式输出可包含临时片段，持久事件和检查点作为恢复依据。
- CLI 默认单次运行。当使用机器输出模式时，标准输出仅包含单个 JSON 结果或逐行 JSON 事件，标准错误用于诊断。事件流以明确的终态结束。
- 首版约定退出码 `0` 为指定操作成功（含按计划暂停），`1` 为执行或存储失败，`2` 为无效请求或不存在的资源，`3` 为并发冲突，`4` 为外部动作待确认。
- 机器调用至少能读取返回的会话 ID、当前修订、检查点、工作流版本和状态，并将这些标识用于继续或分叉。

### 阶段 2 命令

`--db PATH` 选择本地数据库，缺省使用 `$XDG_DATA_HOME/jig/state.db`，未配置时使用 `~/.local/share/jig/state.db`。默认 `--format json`，`session events` 同时支持 `--format jsonl`。可变更现有会话的命令必须提供 `--revision`。帮助和版本输出供终端阅读。

| 命令 | 参数与结果 |
| --- | --- |
| `workflow validate FILE`、`workflow publish FILE` | 校验并构图，返回 `validated` 或 `published` 及 `workflow_version`。发布另外保存并激活快照。 |
| `session create` | 可选 `--workdir DIR`，默认调用进程的工作目录。返回绑定当前版本的 `ready` 会话。 |
| `session add` | `--session ID --revision N --text TEXT`，追加一条消息。 |
| `session step`、`session resume` | `--session ID --revision N`。推进到一个完整步骤边界，返回 `paused`、`completed`、`failed` 或 `pending_confirmation`。 |
| `session status` | `--session ID`，读取最后持久状态。 |
| `session events` | `--session ID [--after N]`，按递增序号返回指定位置之后的事件。 |

会话结果包含 `session_id`、`revision`、`checkpoint_id`、`workflow_version` 和 `status`。业务失败可附 `error`，含稳定的 `code` 和可读的 `message`。不存在会话、无效输入、并发冲突和待确认分别使用 `not_found`、`invalid_request`、`conflict` 和 `pending_confirmation`，其他执行失败使用 `execution_error`。事件包含 `seq`、`session_id`、`workflow_version`、`type`，可附 `node_id`、`step` 和 `data`。JSON 查询在会话结果上附 `events` 数组，JSONL 逐条输出事件，末行以 `type: "result"` 包装会话结果。`--after` 为独占游标。

首次推进前的结果示例为 `{"session_id":"…","revision":0,"checkpoint_id":"…","workflow_version":"sha256:…","status":"ready"}`。第一次成功推进后为 `paused`，产生新修订和新检查点。第二次从该检查点推进后为 `completed`。

## 编辑器生命周期

编辑器临时服务仅监听本机。最后一个编辑页主动退出时触发服务关闭，异常断连通过心跳超时回收。阶段 6 首版验收目标为主动关闭后 2 秒内、异常断连后 15 秒内停止监听。服务关闭不得影响独立运行的 Agent 服务。
