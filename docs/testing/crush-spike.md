---
type: verification
status: active
summary: "Crush 原生终端与 Jig 工作流的集成验证、移植证据和迁移建议"
updated: 2026-12-14
---

# Crush 集成验证

以 Jig 9199380 和 Crush 46995314 为基线。实验仅在隔离的 Linux 配置、数据库与样例项目中运行。上游 LICENSE 标注 FSL-1.1-MIT，试验限内部使用。对外发行另行评估。本文不改变正式接口。

## 实验契约

Jig 持有流程状态、检查点、验证命令和恢复决策。Crush 原生终端负责交互、模型和工具，通过 HTTP v1 和 SSE 连接。使用 OpenWithAgent 注入，禁用模拟配置覆盖。发出请求前持久记录流程、节点、尝试、操作、会话和运行标识。回退时分离后续上下文。每个执行会话只能有一个活跃请求，避免取消影响普通聊天。

202 仅表示已接收。事件流断开后先查持久结果，无法确定副作用时进入 pending_confirmation。禁止凭 run_id 重发。对已知无副作用的失败，记录诊断后允许显式重试。权限和提问由原生终端处理，适配器不抢答。

## 验收矩阵

| 阶段 | 操作 | 通过条件 |
| --- | --- | --- |
| P0 | 构建、检查和覆盖率 | 记录固定版本、环境及各命令结果 |
| P1 | 创建工作区和会话，提交任务，接入终端，拒绝工具并回答问题 | 两端看到同一会话，事件与持久结果一致，拒绝后无写入 |
| P2 | 修改小型 Go 项目并测试，审查暂停，重启继续总结 | 两步均可追踪，验证通过，已完成节点不重复。模拟与真实模型分列 |
| P3 | 写后断流、丢完成事件、分别终止两进程、重复提交、并发、取消和回退 | 核对写入次数与诊断，未知结果阻止自动推进，回退无未来消息 |
| P4 | 在终端逐项执行 /jig start、status、continue、cancel、resume | 每次只触发一次控制调用，控制分发零模型请求，显示阶段、审批与恢复选项，聊天独立 |
| P5 | 原版有缺口才试本地命令、状态与生命周期补丁，并移植到相邻上游 | 已有文件最多 10 个，增改最多 500 行，新模块单列，数据库零改动，无 Agent 复制，冲突限接缝 |
| P6 | 复跑、比较覆盖率并提交证据 | 说明各模块取舍及升级成本，缺失的真实验证单列 |

优先原版。仅交互缺口且薄补丁达标时建议 fork。需要深改或恢复不安全时暂停迁移。

## P1 原版联合验证

Linux，Crush 46995314。上游运行 `go test -count=1 -v ./internal/server`，108 个顶层测试通过。用 `go build -o /绝对路径/crush .` 构建，在 Jig 实验分支运行 `python3 tools/crushprobe/probe.py /绝对路径/crush`。需要 Python 3.10+、curl 和 tmux。探针创建临时 HOME、项目、Unix socket 与本地模拟模型，启动原版服务和真实 TUI。仅使用测试文件，退出时清理。

| 验证 | 实测 |
| --- | --- |
| HTTP 与原生终端共享 | POST 返回 202，终端显示输入与回答。终端反向发送后 HTTP 读到同一会话的消息 |
| 工具及审批 | view 读回样例。终端按 Escape 拒绝 write，文件未创建。HTTP 回答 yes_no 后收到回复 |
| 取消 | 模型请求已开始后取消，匹配会话和 run_id 的完成事件标记 cancelled |
| 恢复 | SSE 重连后可读取已持久化回答。服务重启并重新打开工作区，17 条消息 ID 和顺序一致 |

初始化必须显式传 `{"interactive":true}` 才能在本次配置下启用 question。模拟 Chat Completions 使用 openai-compat。运行标识位于 `run_complete.payload.payload`。一次观察中完成事件早于消息更新，拒绝写入也收到无正文且未标记取消的完成事件。适配器应核对持久消息和工具结果。

本轮没有验证真实模型、终端手动回答提问、在途写入崩溃或工作流命令注册。上述探针是传输与交互验证，不能据此决定 fork。

## P2 隔离实验约束

探针只在临时样例项目运行，不注册生产命令。每个节点调用独占一个 Crush 会话，提示携带步骤、上下文与测试结果。按 Jig 会话、步骤和节点独占创建运行记录，记录操作 ID、尝试 ID、上游会话和工作区。提交前落盘，断流或完成证据不全时保留未确认记录，禁止同一节点再次提交。实验不支持回退和人工解除，正式恢复状态映射留待 P3。

测试夹具代替人工仅同意第一步 implement 在空白样例写入约定的 add.go，路径、内容及会话均须匹配。其他权限不批准。此例外仅供固定本地模拟服务。要求 Jig 自行执行 Go 测试，首次推进暂停，换进程继续，最终完成且写入仅一次。

### P2 实测结果

在 Jig 实验工作树中使用 Go 1.27.4、Python 3 和 P1 的原版二进制复跑。

```sh
go test ./tools/crushprobe/bridge
go vet ./tools/crushprobe/bridge
go build -o tmp/p2bridge ./tools/crushprobe/bridge
python3 tools/crushprobe/p2model.py tmp/crush tmp/p2bridge
```

以上均通过。模型为本地脚本，Crush 服务、write 工具、Jig 核心和 Go 测试实际执行。初次推进执行计划、拆分、实现、测试、审查及总结，revision 2 暂停。独立进程从同一数据库继续第二步，最终完成，共 17 条事件。两次 go test ./... 均成功，第二次命中缓存。10 个节点调用对应 10 个独立上游会话和运行标识，分属两次推进。模型仅发出一次写入，最终文件逐字匹配。审查与总结仅验证流程，未评估模型质量。

联调时误按相对路径校验审批，原版实际传入绝对路径，回调报错后核心仍为 ready。现已按样例绝对路径精确核对。独占记录能阻止相同节点重复提交，仍未把未知结果映射到核心 pending_confirmation。P3 需先回归此缺口，再验证写后中断。样例授权逻辑不适用于真实项目。

## P3 外部调用恢复契约

实验宿主显式选用 OpenWithExternalAgent，已有 OpenWithAgent 语义不变。每次推进按基准检查点、步骤和节点保存外部调用意图，动作键为 agent:步骤:节点。发送前写意图，成功后持久化非空文本。未拿到可靠结果时保留原检查点并进入 pending_confirmation。进程突然退出时下次推进遇到未决意图必须停止，不得重发。已知结果仅在原检查点内复用。

同一动作只能显式授权一次重试或确认已核实的结果。外部 Agent 确认值是非空 JSON 字符串，命令结果格式保持不变。确认不推进流程。此实验只覆盖固定图与独立宿主，不承诺普通客户端能恢复实验数据库。

回退至已执行过后续步骤的检查点时，原分支调用文本不能作为新分支回答。对该检查点后续步骤的外部 Agent 动作只继承待确认意图，需逐项显式确认或授权再执行。已经持久化的计划不重复拆分。P3 由核心日志控制重放，探针文件只按 run 记录证据。

### P3 Linux 复跑与证据

按 P2 重新编译探针，运行以下检查。后两条命令只终止各自临时目录启动的子进程。

```sh
go test ./core -run '^TestExternal' -count=1
python3 tools/crushprobe/p2model.py tmp/crush tmp/p2bridge jig
python3 tools/crushprobe/p2model.py tmp/crush tmp/p2bridge crush
```

| 情形 | 结果 |
| --- | --- |
| 写入后回调 EOF | 修复前为 ready，修复后待确认。拒绝无效确认，确认已验证文本后推进，回调只执行一次 |
| 写入后终止 Jig | 模型第二次请求时文件已存在，终止宿主。新进程首次推进识别未决动作，再推进仍被阻止 |
| 同一时点终止 Crush | Jig 收到断流并提交 pending_confirmation，重开后未重新提交 |
| 并发、回退与重试 | 重入推进返回冲突。修复前回退会复用未来回答，修复后暂停等待明确授权，旧修订不能重复授权 |
| 无故障对照 | 两次推进、10 次上游调用、一次写入，结果与 P2 相同 |

进程中断探针使用原版服务、本地模拟模型与真实写工具。并发、回退和显式恢复用核心测试替身验证。拒绝和取消只在 P1 验证了传输行为。进程退出后仍需下一次推进检测未决意图。实验要求通过同一专用宿主恢复，尚无跨客户端的强制绑定。未验证真实模型、整机掉电或多轮人工澄清。

全量检查使用 make check PNPM='corepack pnpm@11.25.0'（环境无独立 pnpm）。make check-coverage 得到业务语句 82.8%，基线 82.7%。make check-branch-coverage 得到业务分支 3055/4225，即 72.3%，基线 72.2%。覆盖范围沿用 Makefile，实验工具不在业务包统计内。

### P3 拒绝与取消补测契约

deny 在首次写入审批时明确拒绝，要求服务确认审批已解决且文件不存在。cancel 在文件已写入、后续模型响应仍被阻塞时按会话取消，要求收到匹配的取消事件、文件保留。两者均须重开 Jig，除非已确认结果或明确授权，连续两次推进不得重发。

复用上述构建命令，将最后一个参数换成 deny 和 cancel。Linux 两项通过。模型各发出一次 write 请求，前者文件不存在，后者收到与 run_id 匹配的取消事件且文件保留。两次重开检测均未产生第二个 implement 记录。拒绝场景仍保守待确认，不能由拒绝某个工具推断整个回合没有其他副作用。

### P4 原版命令验收条件

使用真实 TUI 的用户命令面板选择五个工作流动作。用不同标记检查本地模型收到的请求及普通会话历史。任一动作进入模型或污染聊天即不满足确定性控制要求。另用终端回答交互问题。

### P4 实测结论

固定上游 46995314，运行 `python3 tools/crushprobe/probe.py tmp/crush --commands`。探针在隔离项目中创建五个带不同标记的 Markdown 命令，通过 tmux 在空输入按 /、Tab、输入 jig-动作名并回车。探针成功表示复现了原版行为。下表中的动作是命令面板条目，尚未实现 /jig 子命令。

| 动作 | 带该标记的模型请求 | 普通会话出现标记 |
| --- | ---: | --- |
| start | 1 | 是 |
| status | 1 | 是 |
| continue | 1 | 是 |
| cancel | 1 | 是 |
| resume | 1 | 是 |

从上游 internal/commands/commands.go 的 buildCommandSources 到 internal/ui/model/ui.go 的 ActionRunCustomCommand，命令内容最终传给 sendMessage。插件可增加 provider 和工具，PreToolUse 在工具执行前运行。MCP prompt 能触发服务端处理，但当前入口仍把内容交给模型。对这些路径的判断来自源码审查，实际终端测试覆盖 Markdown 命令。五项均未达到零模型请求和聊天隔离要求，转入 P5 本地薄补丁试验。工作流引擎、权限与模型执行仍可沿用既有边界，暂不决定正式 fork。

另有独立上游问题。在默认选中否时，追加 `--yes-key` 用 y 回答，模型输入为 User answered: no，探针按预期报错。internal/ui/dialog/question_yesno.go 的 HandleKey 记录 lastResponse，QuestionForm 随后读取的 Response 却取自 selectedNo。用 Left 再 Enter 选择是，以及 HTTP 发送 yes=true 均验证模型确实收到肯定回答。不要依赖 y 快捷键完成本实验的交互验收。

## P5 本地接缝验收契约

仅在 TUI 进程显式设置 JIG_CONTROL_SOCKET 为绝对 Unix 套接字路径时启用。编辑框直接提交 /jig start、status、continue、cancel 或 resume。每次向该套接字 POST /v1/<动作> 一次，响应为一行可打印 ASCII 阶段摘要，显示于原生状态栏。无效参数、连接中断或超时不得回落到聊天，不自动重发。宿主持有流程与状态，TUI 重连后显式 status 查询。普通聊天保持原行为。用隔离假宿主验证分发次数、模型请求差值、状态回显和重连，再单独检验真实流程与审批。假宿主通过不代表真实生命周期通过。

P5 生命周期样例只服务于临时项目。start 启动第一步，status 查询子进程结果，暂停后 continue 或 resume 启动第二步。退出终端不终止宿主。仅在写后阻塞样例中允许 cancel，按已持久化的执行会话取消，待确认后禁止继续。审批沿用 P2 限定样例，原生审批另测。

启用 JIG_CONTROL_SOCKET 时空编辑器的 / 直接输入，命令面板仍可用 Ctrl+P 打开。未启用时保留原快捷键。

### P5 验证结果（Linux，2026-12-14）

Crush 本地分支 codex/jig-workflow-spike 提交 9b96960，基线 46995314c5553e96f72e73a48e8d2ab1cc8feb34。已有文件仅 internal/ui/model/ui.go 增 4 删 1，新增 jig.go 65 行、jig_test.go 48 行。未动数据库和 Agent。HTTP 控制超时 3 秒，状态最多 256 字节，重定向或异常响应提示核对状态。控制处理使用 tea.Cmd，当前状态栏是短时提示。未设置环境变量的 --commands 仍通过原版面板、权限拒绝和提问回归。原版直接 --control 负对照在 start 进入聊天时失败。

移植对照为 d0d0fc1859cf2fe8f1392d1b50029a5aed2ac1dc，距基线 8 个提交，是最近更改 ui.go 的 1aa942d 的父提交。直接父版本只改 CLA。用 git diff 4699531 9b96960 导出补丁，在对照源码归档根目录执行 patch -p1 --fuzz=0。两个修改块均偏移一行，无冲突，新增文件逐字节一致。两版均通过 go test -count=1 ./internal/ui/model。旧版需在首次模型选择弹窗确认本地模拟提供商，可能另开聊天会话，探针遍查临时工作区全部会话。此次为向较早版本移植，尚无未来升级保证。

在实验 Jig 根目录分别令 bin 为 tmp/crush-spike、tmp/crush-port，先按 P2 构建 tmp/p2bridge，再执行以下命令。

```sh
python3 -B tools/crushprobe/probe.py "$bin" --control
python3 -B tools/crushprobe/p2model.py "$bin" tmp/p2bridge tui
python3 -B tools/crushprobe/p2model.py "$bin" tmp/p2bridge tui-cancel
```

两版三项均通过。假宿主五动作各一次，均零模型请求，状态可见，断开后无自动重试，重连显式查询，普通聊天有回复且历史无控制文本。真实 Jig 与模拟模型组合直接键入 start，关闭终端后首步暂停，重连 status、resume、status 完成，10 个独立运行与会话、2 次推进、1 次写入。写后取消进入 pending_confirmation，自动重跑被阻止。日志在 tmp/p5-crush-{spike,port}-{control,tui,tui-cancel}.log。

限制包括单流程样例宿主只在内存中跟踪子进程，continue 与 resume 共用暂停恢复分支，真实流程实测 resume。终端退出与宿主退出分别由 P5 和 P3 覆盖。原生审批在独立探针验证，工作流写入仍用限定样例审批。未验收真实模型、工作流跨会话审批或生产宿主。

## P6 集成决策与演示

**建议保留一个小型 Crush fork 做下一轮内部试点，暂缓正式迁移。** 原版能执行工具和模型任务，但五个面板命令都会进入聊天。补丁把工作流控制放在编辑器提交前，启用后只让控制动作走本地套接字。Jig 继续独立运行。将来的上游若提供模型调用前可拦截的命令注册、状态提示和断线处理，可用同一套探针验收后移除补丁。

### 模块处置

| 模块 | 下一轮建议 | 交接条件 |
| --- | --- | --- |
| Jig core、workflow、session、command | 保留为独立 Go 核心，继续负责流程、验证命令、检查点、并发和未知结果确认 | 先持久化宿主类型与运行关联，防止普通客户端误用实验会话。动作键需覆盖循环内同一节点的多次合法调用 |
| Jig config、web | 保留流程配置发布、校验及图编辑 | 区分流程配置和 Crush 提供商配置，避免重复保存凭据 |
| Jig modeladapter、tui、cmd/jig | 试点把模型、工具、聊天和人机交互交给 Crush；原有入口保留作兼容和回退 | 完成跨会话审批、历史读取和回退验收后再决定哪些入口退役 |
| tools/crushprobe/bridge | 提取 HTTP/SSE 适配和运行核对逻辑，由独立宿主管理 | 隔离样例自动审批、固定任务、临时文件和 Python 进程状态仅用于测试，禁止带入生产 |
| Crush internal/ui/model | 维持单独补丁，不迁入 Jig 核心，不复制 Agent 或改数据库 | 保持显式启用，核对工作区和宿主绑定。补齐状态常驻展示、待确认操作及权限路由 |

### 演示与回退

两个源码目录同级，分别检出 Jig c4535b3 和 Crush 9b96960，在 Jig 实验目录执行。示例启动临时服务和真实终端，由 tmux 驱动，不需要模型密钥。

```sh
mkdir -p tmp
(cd ../Crush && go build -o ../Jig/tmp/p6-crush .)
go build -o tmp/p6-bridge ./tools/crushprobe/bridge
python3 -B tools/crushprobe/probe.py tmp/p6-crush --control
python3 -B tools/crushprobe/p2model.py tmp/p6-crush tmp/p6-bridge tui
python3 -B tools/crushprobe/p2model.py tmp/p6-crush tmp/p6-bridge tui-cancel
```

第一项查看五次独立控制和聊天隔离。第二项从终端启动，首步写入并验证 Add，关闭终端后重新连接，查询暂停状态，恢复第二步并完成。第三项在写入后取消，检查重开后仍阻止自动重发。不要在真实项目运行样例宿主。关闭实验入口时先核对未决动作，保留专用数据库和关联记录，用原宿主恢复。取消设置 JIG_CONTROL_SOCKET 可还原默认键位及聊天路径，此后不要把工作流指令粘贴到聊天中。

### 更新成本和放行条件

维护一个可单独移植的提交。每次更新先固定两端 SHA，在隔离目录应用补丁，核对修改文件和实际二进制，再跑服务、UI、上述三项和 P3 故障用例。若编辑器处理链变化，重点检查斜杠、Ctrl+P、输入历史和附件。服务端需复核 202 排队、事件结构、当前会话归属和取消范围。此次旧版模型选择窗口已表明源码无冲突也可能改变运行结果。单次反向移植无法估算长期升级工时。

正式切换前需用真实模型重跑两步流程，验证目标执行会话的原生权限和提问只答一次、普通聊天不受影响，并在宿主重启后恢复同一流程。还需验证不可信工作区无法控制其他项目、跨平台连接和发布条件。若必须侵入 Agent 或存储层、无法可靠隔离会话，或未知写入会自动重发，则暂停迁移，保留现有 Jig 入口。

### P6 复测结果（2026-12-14）

Linux，Go 1.27.4。Jig c4535b3 执行 `make check PNPM='corepack pnpm@11.25.0'`、`make check-coverage`、`make check-branch-coverage` 均退出 0。网页构建仍有基线已存在的 @xyflow/react 模块级 use client 指令警告。

| 业务包 | P0 | P3 | P6 |
| --- | ---: | ---: | ---: |
| 语句 | 82.7% | 82.8% | 82.8% |
| 分支 | 3036/4203（72.2%） | 3055/4225（72.3%） | 3055/4225（72.3%） |

各业务包分支统计与 P3 一致，无下降。分支工具排除循环和布尔短路。Makefile 的业务包范围不含 tools、Python 终端脚本及独立的 Crush 仓库，另行构建的 CLI 进程也不计入语句覆盖率。不能从这两个百分比推断跨进程路径覆盖率。

从干净的 Crush 9b96960 重建，核对 go version -m 的 vcs.modified=false，执行 `go test -count=1 ./internal/server ./internal/ui/model` 通过。上述演示三项通过。另将最后一条命令的模式分别换成 jig、crush、deny，写后终止任一进程均阻止盲重试，拒绝写入后目标文件不存在。原始输出保存在实验工作树 tmp/p6-*.log。模拟服务只验证协议和控制路径，未测真实模型质量或成本。
