---
type: spec
status: active
summary: "版本化配置、会话恢复、事件与 CLI 的首版契约"
updated: 2026-12-04
---

# 首版契约

## 能力与交付阶段

| 阶段 | 契约范围 | 交付状态与依据 |
| --- | --- | --- |
| 2 | JSON 配置、快照发布与绑定、固定响应 Agent、命令执行、步骤后暂停、跨进程恢复、CLI 事件游标 | 已交付。[CLI 验收](testing/phase2.md)、[跨进程用例](../cmd/jig/main_test.go)、[动作结果复用用例](../jig_test.go) |
| 3 | 模型生成计划、工具与子 Agent、失败后的确认或重试、回退、分叉和压缩 | 已交付。[计划与执行验收](testing/phase3-model.md)、[失败与恢复验收](testing/phase3-recovery.md)、[历史与兼容验收](testing/phase3-legacy.md#阶段-38--新版恢复兼容验收) |
| 4 | HTTP 会话控制、持久事件续传、常驻服务热更新 | 已交付。[阶段 4 验收](testing/phase4.md) |
| 5 | 交互 TUI、本地/HTTP 会话操作、实时文本流及断线续接 | 已交付；见[阶段 5 验收](testing/phase5.md)。 |
| 6 | 网页编辑与临时服务回收 | 已交付；见[阶段 6 验收](testing/phase6.md)。 |
| 7 | Linux、Windows、macOS 的 CLI/TUI 交付，Linux 编辑器资源交付，旧会话兼容恢复和性能复测 | 平台适配为前置事项，三平台验收未完成；见[阶段 7 验收](testing/phase7.md)。 |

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

### 阶段 4 HTTP 服务

服务仅通过显式启动命令运行，默认绑定 loopback；监听地址可配置，非 loopback 暴露不属于首版承诺。HTTP 层是 `jig.Service` 的适配器，不复制工作流规则或绕过核心。所有 JSON 请求和响应使用 UTF-8，路由前缀为 `/api/v1`。浏览器请求必须通过同源校验：`Host` 只能是 `localhost` 或 loopback IP；带 `Origin` 时，其 scheme 与 Host 必须和请求一致。无 `Origin` 的非浏览器本地调用允许通过，但仍校验 loopback Host。带请求体的 API 必须使用 `Content-Type: application/json`（可带 UTF-8 charset）。未知路由返回标准 `not_found` 错误；不支持的方法返回 `invalid_request`。请求体必须是单个合法 JSON 对象，拒绝未知字段、尾随 JSON、超过配置上限的请求体；请求上下文取消时停止等待和执行。

资源路由映射到既有核心用例：

| 方法与路径 | 行为与输入 |
| --- | --- |
| `GET /healthz` | 返回服务存活状态，不访问会话。 |
| `POST /api/v1/workflows/validate` | 请求体为工作流定义，返回 `workflow_version` 和 `validated`。 |
| `POST /api/v1/workflows/publish` | 请求体为工作流定义；校验、构图并原子保存及激活，返回 `published`。 |
| `POST /api/v1/sessions` | `{ "workdir": "..." }`，创建绑定当前活跃版本的会话。 |
| `GET /api/v1/sessions/{id}` | 返回持久会话状态。 |
| `GET /api/v1/sessions/{id}/workflow` | 返回该会话绑定的不可变工作流定义和版本，供 TUI 绘制只读流程图；不返回凭证值。 |
| `POST /api/v1/sessions/{id}/messages` | `{ "revision": N, "text": "..." }`，追加消息。 |
| `POST /api/v1/sessions/{id}/step` | `{ "revision": N }`，推进至步骤边界或终态。 |
| `POST /api/v1/sessions/{id}/confirm` | `{ "revision": N, "action": "...", "result": { ... } }`，确认未知外部动作结果。 |
| `POST /api/v1/sessions/{id}/retry` | `{ "revision": N, "action": "..." }`，显式授权重试；纯模型失败可省略 action。 |
| `GET /api/v1/sessions/{id}/failure` | 返回失败事件、动作结果状态及可执行恢复操作。 |
| `GET /api/v1/sessions/{id}/events?after=N` | 返回 `seq > N` 的持久事件批次及同一读取视图的状态。 |
| `GET /api/v1/sessions/{id}/events/stream?after=N` | SSE 事件续传；支持 `Last-Event-ID`。 |

变更会话的请求必须携带当前 `revision`。推进、消息追加、确认和重试复用现有核心的修订检查、会话锁及数据库事务；同一修订最多一个请求成功。成功响应包含会话标识、修订、检查点、工作流版本和状态。执行产生的业务失败即使返回错误 HTTP 状态，也应带已提交的会话状态和诊断，客户端可据此查询续接。

所有错误使用统一 JSON：`{"error":{"code":"...","message":"..."},"session":{...}}`；无已提交会话时省略 `session`。错误映射如下：

| 核心结果 | HTTP | `error.code` | 说明 |
| --- | ---: | --- | --- |
| 请求格式、字段、参数或工作目录无效 (`invalid_request`) | 400 | `invalid_request` | 请求可修正后重发。 |
| 会话或资源不存在 (`not_found`) | 404 | `not_found` | 不泄露其他资源信息。 |
| 修订冲突或推进所有权冲突 (`conflict`) | 409 | `conflict` | 重新读取状态后由调用方决定是否重试。 |
| 未知外部动作待确认 (`pending_confirmation`) | 409 | `pending_confirmation` | 不自动重跑动作；须确认或显式授权重试。 |
| 非法模型计划 (`invalid_plan`) | 422 | `invalid_plan` | 失败状态及诊断已提交，可显式重试。 |
| 已提交的工作流失败 (`execution_error`) | 422 | `execution_error` | 包含已提交状态和诊断。 |
| 存储、内部或未分类错误 | 500 | `internal_error` | 消息不得包含凭证；请求可安全重试性未知。 |

服务不得将内部错误伪装为成功。HTTP 响应头 `Content-Type` 对 JSON 为 `application/json`，SSE 为 `text/event-stream`；错误消息供人阅读，稳定分支逻辑只依赖 `code`。

### 阶段 4 事件游标与一致读取

游标是会话内持久事件 `seq`，从 0 开始且每会话单调递增；`after` 和 SSE `id` 均为独占游标，即只返回 `seq > cursor`。HTTP 事件批次必须从 SQLite 的同一个只读事务读取状态与事件，并返回 `session`、`events`、`next_cursor`。`next_cursor` 是批次末事件序号；空批次时等于输入游标。响应中的状态 revision、状态和 `next_cursor` 必须描述同一已提交视图。`Service.ReadEventBatch` 提供该原子快照读取能力，不能先后独立读取事件和状态。

SSE 首次游标取 `Last-Event-ID`（存在时优先）否则取 `after`，无游标按 0 处理。每个持久事件用其 `seq` 作为 SSE `id`，事件数据携带完整持久事件；服务按序发送，客户端断线后以最后收到的 `id` 重连，不漏掉或重复应用游标之前的事件。服务可用通知减少延迟，但必须周期性重读持久事件，不能依赖易丢失的内存通知。心跳使用 SSE comment，不带 id；连接建立、心跳或临时输出均不得推进游标。阶段 4 仅发送持久事件；阶段 5 在不改变上述游标规则的前提下增加临时输出帧，详见[阶段 5 交互 TUI](#阶段-5-交互-tui)。慢客户端断开后可用同一游标恢复；服务关闭和请求取消应结束流，不更改会话。

### 阶段 4 配置热更新与恢复

服务进程内发布沿用 `PublishWorkflow`：先完整解析、校验并构图，之后在存储事务中保存不可变版本并切换活跃版本。成功响应的版本 ID 即新活跃版本；失败不得改变此前活跃版本，也不得留下可见的半发布快照。相同定义重复发布幂等地激活同版本。发布与创建会话并发时，数据库提交顺序确定其绑定版本：会话绑定创建事务读取到的活跃版本，之后恢复始终加载该版本快照；已存在会话不因发布改变。

进程启动时打开共享 SQLite 存储；发布失败、请求取消或进程崩溃不会使配置处于半切换状态。进程重启后以数据库中最后一次成功激活版本为准。HTTP 推进与独立 CLI 并发访问同一数据库时仍由核心会话锁及修订/所有权检查仲裁，仅一方能提交推进；冲突方不得执行外部动作。客户端收到断线或 500 时先读取状态和事件游标，再判断是否重发：不得盲目重发带副作用操作；事件使用游标续传，推进使用新的状态 revision 和用户决策。

### 阶段 5 交互 TUI

TUI 是核心会话能力的终端适配器，不在界面复制计划、修订、恢复或流程调度规则。默认直接打开本地 SQLite 并调用 `jig.Service`；可用 `--server URL` 连接已有 HTTP 服务。两种模式使用同一组用户操作和展示状态。`jig tui` 可创建新会话或打开已有会话；当前会话可通过会话切换操作改为输入/选择另一个会话 ID。TUI 展示会话 ID、工作流版本、状态、当前计划步骤、只读工作流图和最近消息/事件。流程图根据会话绑定的工作流快照绘制，标明当前节点及已完成步骤，不提供编辑或发布操作。服务端模式需提供读取会话绑定快照的能力，不能用当前活跃版本替代旧会话版本。

用户可在输入区追加消息，启动一次步骤推进，或在 `paused` 状态继续下一步骤。追加的用户文本通过核心 `Append`/HTTP messages 用例持久化，并进入后续 Agent 上下文。TUI 发送变更时使用当前 `revision`；推进到一个完整步骤边界后显示 `paused`，最后一步后显示 `completed`。执行失败和 `pending_confirmation` 必须显式展示稳定错误码、诊断及可用恢复操作；确认未知外部动作结果或授权重试必须由用户作出明确选择，不自动重复推进。会话切换先停止当前会话的界面订阅，不取消已经由核心接纳的动作；切回时先读取持久状态和事件，再按游标接续。

推进期间 UI 必须能看到模型生成中的真实文本片段，而不是只在请求完成后回放完整事件。Agent/模型适配向观察者发出临时 `output_delta`，至少携带本次 `operation_id`、节点 ID、步骤位置和文本片段；顺序按单次操作内生成顺序。计划/拆分及步骤内 Agent 的文本生成均可显示，命令输出等已有持久事件在提交后展示。临时片段及活动提示不写 SQLite、不分配事件 `seq`、不更改 revision/checkpoint，也不作为模型上下文或恢复输入。成功提交仍保存原有完整持久事件，UI 用它替代对应的临时文本，避免重复显示；失败或取消时将临时文本标为未提交/中断，持久诊断及最后检查点决定真实状态。无模型的固定 Agent 可在完成时一次性输出，不伪装为逐字流式生成。

本地模式通过推进 goroutine 和进程内只读观察通道显示临时数据，界面刷新不得阻塞模型或事务。HTTP 模式在现有 `events/stream` SSE 连接复用同一条连接承载两类帧：持久事件继续带持久 `seq` 作为 `id` 并可续传；临时帧使用独立 `event: transient`，不带 SSE `id`，数据包含 `kind` 和 `operation_id`。既有持久事件的 `after`、`Last-Event-ID` 独占游标语义不变；心跳和临时帧都不推进游标。临时帧只保证在线连接期间有序传递，不保证重放或恰好一次。

SSE 断开时，TUI 自动用最后收到的持久事件 ID 重连；显示当前订阅已中断，并丢弃或标记未完成的临时文本。连接恢复后读取状态和事件批次以同一已提交视图核对 revision、状态和游标，再继续观察在线临时流。丢失的临时片段不从模型续生成、不因此重发推进；成功提交的完整事件可补齐最终文本。推进请求本身若出现断线/超时，先查询状态、事件和失败诊断；只有在确认当前修订和动作状态后，才由用户决定后续推进、确认或重试。任何恢复操作遵循阶段 3 动作日志及阶段 4 客户端重发语义。

只读工作流快照的 HTTP 查询为 `GET /api/v1/sessions/{id}/workflow`，返回该会话绑定版本的定义及 `workflow_version`。快照不可变，查询不暴露凭证值。既有会话状态和持久事件查询继续使用阶段 4 路由；TUI 不直接读写数据库。TUI 终端输入、状态更新和流输出均不会改变工作流配置。

## 阶段 6 可视化编辑器

编辑器是按需启动的本地网页和独立临时服务，调用 `jig.Service` 的工作流校验/发布用例，不实现第二套工作流规则，也不操作会话。编辑器入口启动一个临时服务并打开浏览器；服务仅绑定 loopback，并使用独立的 HTTP server、监听器和关闭上下文，不得复用或关闭用户另行启动的 Agent HTTP 服务。服务启动失败时返回可读错误并退出，不留下后台进程。

编辑器提供图视图和 JSON 源视图，两者编辑同一份内存中的工作流定义，切换视图不丢失未保存修改。图视图支持增加、选择、修改、删除节点及连线；连线条件可选 `next`、`more_steps`、`done`。节点类型为 `plan`、`split`、`agent`、`command`、`step_end`、`finish`。字段编辑范围严格对应当前配置格式：`schema_version`、`start`、v1 的 `steps`、v2 的 `model`，节点 `id`、`kind`、`prompt`，命令节点的 `argv`、`timeout_ms`、`on_failure`，以及边的 `from`、`to`、`when`。节点 ID 输入可逐字编辑，按 Enter 或失焦时提交；提交空 ID 或已存在的 ID 时显示诊断并保留原有效 ID 及其所有引用。提交唯一非空 ID 时同步更新 `start` 和所有对应边端点。编辑器不得静默丢弃未知字段；载入不受支持或格式错误的 JSON 时保留原文并显示解析诊断，用户修正或显式新建后才能进入图视图。

图结构可暂时处于不完整或非法状态，以便逐步编辑；编辑器显示结构/字段问题，但只有核心 `ValidateWorkflow` 返回成功时才可发布。校验和发布均提交当前完整 JSON 到现有 `/api/v1/workflows/validate`、`/api/v1/workflows/publish`，以核心返回的稳定版本号和错误为准。校验不改变活跃版本；发布前显示当前校验结果，成功后显示 `workflow_version`，失败保留草稿且不得改变活跃版本。发布同一规范化定义幂等；多标签页并发发布遵循服务收到请求的提交顺序，最后成功提交者成为新会话默认版本。编辑器在发布后不得自动改写或保存本地草稿；新建会话验证通过返回的版本与刚发布版本相同，已存在会话继续使用原绑定版本。

配置中的 `model.api_key_env` 只允许编辑环境变量名称；编辑器不读取、不回传、不显示环境变量的值。界面应清楚标示命令节点的 `argv` 会在会话工作目录执行，以及工作流版本只影响新建会话。编辑器不提供创建/推进会话或修改 Agent 服务设置的控件。

## 编辑器生命周期

临时服务沿用阶段 4 HTTP 的 loopback Host、Origin 同源校验、JSON 请求限制和稳定错误格式。仅本机访问不是跳过校验的理由。页面通过服务端分配的不透明 `editor_session` 租约登记；每个打开页独立登记并每 5 秒续租，租约在 14 秒无续期后失效，为调度和关闭留出余量，异常断连后服务须在 15 秒内停止监听。一个页异常退出不影响其他仍续租的页面。页面主动关闭时通过 `sendBeacon`/等效 keepalive 请求释放自己的租约；只有所有租约释放后服务才进入关闭流程。若主动释放请求丢失，仍按租约期限回收。服务不因单个请求失败或浏览器 SSE/静态资源连接断开而立即退出。

最后一个编辑页主动关闭后 2 秒内停止监听；没有任何有效页面租约时，异常断连后 15 秒内停止监听。新页面在关闭流程开始前成功登记可取消空闲回收；关闭流程一旦开始则拒绝新租约并完成退出。服务关闭应停止接受新请求、结束在途长连接，并在有限关闭期限内清理资源；超时后强制关闭。退出前不自动发布草稿、不写配置文件。用户可重新启动编辑器并从文件显式载入草稿。阶段 6 验收须覆盖多个编辑页、校验/发布成功与失败、用新会话确认发布版本、单页关闭仍保留服务、末页主动关闭、异常断连超时，以及并行 Agent 服务持续可访问。

## 阶段 7 首版交付

Linux 发布包由 `make package` 生成，包含可执行文件 `jig` 和前端构建目录 `web/dist`。用户可将包解压到任意安装目录后直接运行 CLI；运行 `jig editor` 时默认先查当前目录的 `web/dist`，再查可执行文件同目录及其相邻 `web/dist`。包内目录布局必须使二进制旁的 `web/dist` 可被找到，因此编辑器可在没有源码树的目录启动。用户也可用 `--assets DIR` 指定静态资源位置。

若编辑器资源缺失或不含 `index.html`，`jig editor` 必须在打开监听端口前返回明确错误，不启动后台服务。补齐完整的 `web/dist` 后重新运行命令即可恢复；失败不得损坏 SQLite 数据或已有暂停会话。安装和升级只替换程序及静态资源，不迁移、覆盖或删除用户数据库；既有会话仍按绑定的工作流版本和检查点恢复。三平台 CLI/TUI 与 Linux 编辑器的交付验收见[阶段 7 验收](testing/phase7.md)；WSL 暂不作为首版验收条件。
