---
type: verification
status: active
summary: "阶段 9 TUI 完整操作入口的覆盖率基线、契约交接及验收记录"
updated: 2026-12-13
---

# 阶段 9 验证

## 9.12 真实终端反馈契约交接

已更新[需求](../requirements.md#阶段-9-目标进行中)、[架构](../00-architecture.md)及[CLI/HTTP/TUI 目标契约](../10-contracts.md#阶段-9-真实终端反馈目标契约)，明确诊断脱敏、日志隔离、演示/模型切换、对话与澄清、窗口和命令提示的兼容与恢复边界。本记录不作为功能、真实终端或真实模型验收证据；后续实现进展见各项记录。

## 9.13 失败诊断与恢复

模型及审查失败使用白名单原因类别和修复建议，保留稳定失败码、节点、步骤和显式重试；未知原因不展示上游报文。配置错误关联字段及来源，缺失凭据显示引用的环境变量名。新回调事件不记录原始错误，旧模型诊断和回调失败事件在状态、历史与失败查询时进行安全投影，不修改旧数据库。模拟服务测试覆盖鉴权失败、审查失败、超时与恢复，并检查敏感文本；配置测试覆盖缺失凭据及无效地址。真实模型和人工终端体验不在本项测试范围内。

Linux x86_64、Go 1.27.4：`make check-go` 通过（格式、`go vet ./...`、`go test ./...`），使用本地模拟服务测试。网页代码未变；本次未重新执行 `make check-web`。

## 9.14 运行日志与渲染隔离

Linux x86_64、Go 1.27.4 上的 `make check-go` 通过。日志测试验证运行中模型和依赖日志不写入终端、敏感文本不进日志、退出后报告日志路径，以及临时目录不可用时给出提示。

将新构建的 `jig` 和现有 `web/dist` 放入同一临时发布目录后，运行 `python3 examples/phase9-pty-e2e.py --binary "$stage_dir/jig"` 通过。Linux PTY 覆盖本地模型失败并显式重试、远程事件流断开并续接，以及退出后两种模式的日志仍可读。脚本同时验证首次启动、工作流编辑发布和网页编辑器的租约关闭。Windows 和 macOS 原生场景由原生 CI 复跑。

## 9.15 离线演示切换模型

Linux x86_64、Go 1.27.4 上的阶段 9 PTY 脚本通过。首次启动选离线演示后，在同一 TUI 中打开模型表单、取消并返回首页。再次打开时提交缺失的凭据环境变量，检查诊断后修正并保存。取消、校验失败和保存时均未新建会话。用 `/new` 创建的会话绑定新版快照并访问本机模拟模型。随后切回原会话，用原版本的固定响应完成推进，模拟模型的请求数保持不变。脚本和运行方式沿用 9.14。

Go 回归覆盖直接打开旧演示后通过设置命令配置模型并新建会话，也检查远程 TUI 对模型表单给出服务端配置指引。Windows、macOS 原生 PTY 和真实模型服务仍按阶段验收计划执行。

## 9.16 对话、澄清与任务执行

Linux x86_64、Go 1.27.4 上的 `make check-go` 和阶段 5、8、9 的 PTY 回归通过。阶段 9 在本地与远程界面输入普通问候及不明确的请求，核对回复、等待状态、推进拒绝和模型调用次数。另用 CLI 在固定演示中验证 `session input` 返回澄清，`session step` 被拒绝，随后以 `--intent task` 提交明确任务并显式推进。

本地与 HTTP 集成用例核对模型失败、结构无效、回复关联、重开会话后恢复未答问题，以及分类和回复各自的持久边界。并发用例在模型处理期间争用同一修订，输入、旧消息接口与工作流推进按同一会话锁仲裁。回调提出澄清后，恢复用例核对用户回复仅保存消息，显式推进复用已知命令结果且只执行一次外部命令。输入响应丢失的测试确认 TUI 刷新状态与事件。测试使用本地模拟模型，三平台人工抽查按阶段验收计划执行。

## 9.17 帮助与设置弹窗

Linux x86_64、Go 1.27.4 上的 `make check-go` 和阶段 9 PTY 脚本通过，运行方式沿用 9.14。帮助、设置及模型表单居中显示，原页面和输入草稿保留；设置窗口有独立命令输入与内容滚动焦点。Go 测试覆盖中文列宽、38×10 布局、按键和窗口关闭，以及窗口打开时接收临时流式消息后返回会话。PTY 在 50×10 下输入中文草稿，通过 F1、方向键、Tab 和 Esc 验证帮助及设置的打开和返回；另在帮助打开时等待模拟模型任务运行至暂停，关闭后检查最新状态。原有本地、远程、模型切换及工作流草稿场景也通过。

模型使用本地模拟服务；Windows、macOS 原生运行与人类真实终端复核仍按阶段验收计划执行。

## 9.18 离线 Mock 演示

Linux x86_64、Go 1.27.4 上的 `make check-go`、阶段 8 和阶段 9 PTY 脚本通过。首次选择演示创建绑定 `mock-v1` 的独立快照，界面标明模拟来源。PTY 验证多轮固定回复、流式片段、模拟工具调用、第一步暂停、指定的模拟失败、退出重开、显式授权重试及继续完成；核对模拟模型服务器请求次数没有增长，工作目录没有新增文件。演示切换真实模型后，新会话使用模型，旧演示会话保持绑定并完成两步。

核心测试核对工具事件均含 `simulated: true`，模拟失败诊断可重试，重开数据库后仍可恢复；即使宿主注入 Agent，模拟会话也不会调用该 Agent。旧无模型快照继续使用固定 Agent；校验拒绝模拟快照包含真实模型或命令节点。模拟 API 在进程内返回固定数据，本地 TUI 显式选择演示时创建模拟快照；远程常规新建仍绑定服务端活跃工作流。Windows、macOS 原生运行和人类真实终端体验仍按阶段验收计划执行。

## 阶段起点覆盖率

在前置提交 `0d2b1f6e2fee3faf44167247f3b35e9582dc8917` 上，于 Linux x86_64（Debian 内核 `6.12.118+deb13-cloud-amd64`）、Go `1.27.4` `linux/amd64` 执行 `make check-coverage`，命令通过，业务包整体 Go 语句覆盖率为 **75.1%**。统计包为 `core`、`command`、`cmd/jig`、`modeladapter`、`session`、`workflow`、`tui` 和 `web`；不包含测试期间另行构建的 CLI 子进程。阶段 9 结束时须在相同 Linux 环境、相同命令口径达到至少 **77.1%**，并记录 README 对应检查和结果。

## 9-A 契约与交接

阶段 9-A 只完成 9.1 契约细化，不交付 9.2 起的界面、核心查询或 HTTP 路由实现。更新的事实来源为[需求基线](../requirements.md#阶段-9-目标进行中)、[架构总纲](../00-architecture.md)和[首版契约](../10-contracts.md#阶段-9-tui-完整操作入口目标契约)；阶段 8 的遗留人工真实终端与用户实际模型服务验收仍列在阶段 9 后补验，不计入本阶段基线或已通过范围。

阶段 9-A 完成时，后续待办包括本地/远程会话列表与历史、草稿编辑/校验/发布、适用环境中的编辑器入口、模型与运行设置及未知用量展示。9-C 已补会话列表和限量事件分页；9-D 已增加活跃工作流读取和工作流草稿校验/发布入口。安全运行配置读取、编辑器入口及其他后续功能仍按执行清单排期。HTTP 服务、网页编辑器和跨系统远程连接继续遵守 Linux 服务范围及 loopback/SSH 转发边界。

开工时的实现对照：`core.Service.RecentSessions` 委托 `session.Store.RecentSessions`，目前只返回最近创建的 20 条；TUI `/sessions` 对远程模式明确提示列表不可用。`web/http.go` 当前提供 `POST /api/v1/sessions`、按 ID 查询、会话工作流快照、消息/推进/恢复、事件批次/流及工作流校验和发布，没有会话集合、活跃工作流或安全运行配置读取路由。核心已有 `ActiveWorkflow`，CLI 的 `workflow active` 可调用，但远程适配尚未提供该查询。代码位置分别见 [`core/service.go`](../../core/service.go)、[`session/store.go`](../../session/store.go)、[`tui/tui.go`](../../tui/tui.go)、[`web/http.go`](../../web/http.go) 和 [`cmd/jig/main.go`](../../cmd/jig/main.go)。

本阶段未修改 Go 实现，因此仅测量阶段起点覆盖率；README `make check` 和阶段末覆盖率由 9-G 运行并记录。下一组为 9-B 首页、导航、帮助、返回路径及窄终端布局。

## 9-B 首页与导航

2026-12-06 完成执行清单 9.2。TUI 增加统一首页，以及会话、工作流、设置和帮助分区；`Tab` 聚焦导航，方向键选择，`1`–`3` 直达，`Enter` 打开，`Esc` 返回，`F1` 和 `/help` 打开帮助。菜单导航不会清除输入草稿，普通输入状态下左右方向键仍由文本框处理。`/new`、`/sessions`、`/switch ID` 和 `/open ID` 的 backend 调用保持原路径，并从任意分区进入会话页。

窄屏布局按终端列宽截断中文和长路径，低行数时压缩会话抬头与流程图，继续展示页面/会话、状态、滚动记录、输入及操作提示。会话初始化时明确显示读取状态，并暂不接收会被丢弃的输入。工作流管理与设置当前仅给出清晰的未开放提示，并指向现有 CLI/配置来源；没有提前声称后续步骤尚未交付的行为。

Linux x86_64、Go `1.27.4`：`go test ./tui` 通过，覆盖菜单导航、帮助返回、草稿保留、左方向键插入、文本命令和 backend 列表/切换行为，以及 48 列终端布局和帮助页 12–18 行高度。`make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过。阶段末 `make check`、覆盖率目标（至少 77.1%）及真实终端体验留给 9-G；阶段 8 人工终端和真实模型补验仍按原安排留在阶段 9 后。

## 9-C 会话列表、历史与恢复

2026-12-06 完成执行清单 9.3–9.4。核心经 `session.Store` 提供创建顺序倒序的会话摘要和稳定游标，包含 ID、状态、revision、工作目录、绑定工作流版本及 `updated_at`。schema v7 为新会话和已提交变更写 UTC 更新时间；v6 及更旧数据库的新增列保持 `NULL`，TUI 显示“未知”，不回填迁移时间。列表分页使用最后一条记录的游标，新会话在分页期间创建不会挤动后续页。

HTTP 增加 `GET /api/v1/sessions?limit=N&cursor=C`（默认 20、最大 100）以及事件批次的可选 `limit`（1–1000）；未提供事件 limit 时仍返回既有完整批次。两类查询沿用核心，事件页在同一个只读事务中返回匹配的会话状态、持久事件和独占游标。非法 limit/cursor 返回稳定的 `invalid_request` 错误。

TUI 的本地与 HTTP backend 共用摘要和事件分页接口。会话页显示短 ID、状态、revision、更新时间、工作流版本和带本地/服务端标识的路径；方向键选择，Enter 以完整稳定 ID 打开/恢复，`/sessions [next|prev]` 翻页，`/find` 跨页按摘要搜索，原有 `/switch ID`、`/open ID` 和 `/new` 保持有效。会话详情按事件序号滚动展示持久历史和当前状态；失败页只显示核心返回的可用恢复操作。临时模型输出继续独立标记，流断开时丢弃临时文本并从持久游标续接；变更响应丢失时刷新状态/事件，不重发推进、消息或副作用。

验证环境为 Linux x86_64、Go `1.27.4 linux/amd64`。`go test ./session ./core ./web ./tui` 与 `make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过；覆盖会话与事件分页、分页期间新增会话、旧库未知时间迁移、HTTP 参数边界、TUI 本地/远程路径标识、短 ID 选择、跨页查找和翻页、恢复提示、历史分页以及列表/历史查询失败重试。已有断线恢复用例确认先核对持久状态且不盲目重发。阶段末 `make check`、覆盖率门槛（至少 77.1%）及真实终端体验仍由 9-G 验收。

## 9-D 工作流查看、加载、校验与发布

2026-12-06 完成执行清单 9.5。TUI 的工作流页分别展示当前活跃定义/版本和当前会话绑定定义/版本，流程图对应活跃定义，会话流程图仍来自会话快照。`/workflow load PATH` 在客户端读取完整 JSON；远程 backend 只发送定义载荷，不发送客户端路径。可从活跃或会话快照复制为草稿，语法错误、核心校验失败、发布失败和文件读取失败均保留已有草稿，只有 `/workflow discard` 显式丢弃。发布要求当前草稿版本先通过校验；发布成功按响应版本并刷新活跃定义，显示其与当前会话绑定版本的区别。发布响应错误时仅重新读取活跃版本并与草稿版本比较，不自动重发。

HTTP 新增只读 `GET /api/v1/workflows/active`，返回活跃版本和定义；本地使用 `core.Service.ActiveWorkflow`，校验和发布继续复用 `core.ValidateWorkflow`/`PublishWorkflow`。远程旧服务没有新路由时显示不支持读取，不回退到客户端数据库。当前阶段只提供 JSON 文件加载与快照复制；终端内编辑能力属于后续 9.7。

Linux x86_64、Go `1.27.4 linux/amd64`：`go test ./tui ./web ./core ./workflow ./session` 和 README `make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过。测试覆盖活跃路由版本刷新、HTTP 请求载荷、本地/远程工作流入口、活跃与绑定定义区分、草稿原文保留、校验失败不改活跃版本、丢失发布响应后的版本核对、48×12 终端工作流入口可见及菜单进入后输入框重新聚焦，以及真实本地发布后旧会话继续绑定旧版、新会话绑定新版。阶段整体覆盖率目标和 README `make check` 仍由 9-G 验收。

## 9-E 网页编辑器入口与终端编辑路径

2026-12-06 完成执行清单 9.6–9.7。本地 Linux TUI 的 `/workflow editor` 通过隐藏的 ready-URL 握手启动独立 `jig editor` 子进程，并将相同数据库路径传给它；编辑服务仍由既有静态资源、loopback listener、HTTP server 和多页面租约控制。子进程启动失败或浏览器无法打开时，TUI 显示错误和可手动打开的 loopback 地址；编辑页全部关闭后服务按现有租约规则退出，TUI 刷新活跃工作流。并行运行的 Agent HTTP 服务在编辑器退出后保持可用。活跃定义刷新不会覆盖当前草稿或改动会话绑定的工作流版本。

`jig tui --editor-url URL` 仅接受 loopback URL（SSH 转发使用客户端 loopback 地址）；TUI 要求用户确认它对应同一服务和数据库，浏览器返回后运行 `/workflow editor returned` 刷新活跃定义。远程 TUI 不启动客户端本地编辑服务；Windows/macOS、远程以及无浏览器环境明确使用终端 JSON 路径。`/workflow set model.FIELD JSON_VALUE` 可编辑模型名、地址、超时和凭据环境变量名；`/workflow set nodes.NODE_ID.prompt JSON_STRING` 可编辑节点提示词。更新只改目标字段并保留其他原始 JSON（含未知字段），无效值不改变草稿。`/workflow save PATH` 用独占创建方式保存新文件，拒绝覆盖；未保存修改在退出时先提示，且可由用户显式丢弃或再次确认退出。

Linux x86_64、Debian 内核 `6.12.118+deb13-cloud-amd64`、Go `1.27.4 linux/amd64`：`go test ./tui ./cmd/jig ./web`、README 对应 `make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过。`GOOS=windows GOARCH=amd64 go build -o /tmp/jig-phase9e-windows.exe ./cmd/jig` 与 `GOOS=darwin GOARCH=arm64 go build -o /tmp/jig-phase9e-darwin ./cmd/jig` 交叉构建通过。新增行为覆盖未知字段保留、目标值错误、草稿保存与不覆盖、退出确认、浏览器失败时手动地址、编辑页退出后的 active 刷新、当前会话版本绑定、远程 URL 同库确认/返回刷新、loopback URL 校验、编辑器实际 ready-URL 监听以及 Agent 服务与编辑服务的独立关闭。`make check-coverage` 当前中期为 **74.7%**；阶段 9 终点目标仍为至少 **77.1%**，交由 9-G 验收，不将该中间值视为阶段结束。

## 9-F 模型与运行配置及会话模型信息

2026-12-06 完成执行清单 9.8–9.9。设置页显示本地进程当前生效的模型、服务地址、超时、凭据环境变量名和运行目录，并标注命令行参数、环境变量、默认值或本次 TUI 调整等来源。`/settings refresh` 重新读取可用设置；`/settings model JSON_OBJECT` 调整本地默认模型，`/settings model off` 清除本进程的默认模型。输入先校验，失败时保留现有值并显示诊断；可修正后再次提交或刷新。凭据只显示环境变量名，不读取或回显变量值。

模型调整通过 `core.Service` 原子更新本地默认配置，只影响本进程后续创建的默认工作流会话；每个会话绑定完整模型快照，修改设置不会改变已有会话，恢复已有会话仍使用其绑定快照。远程设置明确分开客户端配置与服务端安全投影：客户端显示服务地址和请求工作目录，服务端只读接口仅返回白名单内的模型、地址、超时、凭据变量名、监听地址及来源，不提供数据库路径或凭据值。旧服务返回 404 时标记远程设置读取不受支持，不以客户端配置伪装成服务端值，也不开放远程修改。

会话信息显示状态、绑定快照中的模型名和服务地址、超时与凭据环境变量名。当前可据已提交的 `plan`、`split`、`phase` 事件显示执行阶段计数；底层模型实际请求次数和延迟尚未采集，界面标明不可用。没有可靠来源的输入/输出 token 用量明确显示“未知”，不显示零或估算值。

Linux x86_64、Debian 内核 `6.12.118+deb13-cloud-amd64`、Go `1.27.4 linux/amd64`：`go test ./tui ./web ./core ./cmd/jig`、`go test ./tests -run TestProductionPackageDependencies -count=1`、`go test -race ./core ./tui` 和 README 对应 `make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过。覆盖本地配置来源和白名单、远程只读与旧服务不支持、配置校验失败保留和刷新恢复、环境变量凭据值不泄露、新旧会话快照隔离、并发创建时快照完整、会话模型/计数与 token 未知展示。`make check-coverage` 通过，整体覆盖率为 **75.1%**；相对 9-E 记录的 74.7% 中期值提升 0.4 个百分点。阶段 9 目标仍为至少 **77.1%**，留待 9-G 完成完整验收。

## 9-G 端到端验收与平台范围

2026-12-11 更新：完成 9.12–9.19 后，在 Linux amd64 使用 README 相同口径复测，`make check-coverage` 为 **77.1%**，达到阶段目标。`make check PNPM='corepack pnpm@11.25.0'` 在支持符号链接的临时 Linux 文件系统副本通过（Go 格式、vet、测试，TypeScript 和网页构建）；原工作区挂载的 pnpm 检查因不支持符号链接失败。新增测试覆盖模型输入响应、空响应、鉴权失败脱敏和模型超时设置边界。三平台最新 CI 及人类真实终端复核仍待完成，不勾选 9.10/9.11。

提交 `6dea265` 的 Windows 候选包终端测试发现临时目录的 8.3 短路径与进程报告的长路径字符串不同；阶段 8 脚本现先解析临时目录的真实路径，再核对界面中的工作目录。跨系统脚本中的 `/demo`、`/run` 因命令提示的首次 Enter 只补全而未执行，已按新交互补充执行按键。修正后的原生 CI 结果另行记录。

macOS 阶段 9 PTY 复核发现，测试在帮助窗口打开时只轮询数据库而不读取终端，可能填满 PTY 输出缓冲区并阻塞完成消息。脚本改为持续读取界面并等待窗口背后的暂停状态，再关闭窗口核验操作完成；Linux 阶段 9 PTY 回归通过，macOS 修复结果待 CI 验证。

提交 `f95a344` 的 macOS 终端验收已通过上述暂停场景，后续演示标签因临时工作目录过长被截断。测试改为核对始终可见的模拟演示标题和固定响应说明；原生 CI 结果待复验。

提交 `97cbb87` 的[核心回归](https://github.com/MNFConde/Jig/actions/runs/48602795272)与[跨系统 TUI 验收](https://github.com/MNFConde/Jig/actions/runs/48602795643)通过；[原生候选包验收](https://github.com/MNFConde/Jig/actions/runs/48602795191)中 Linux、Windows 通过，macOS 的模型标签因长工作目录截断导致断言失败。测试现核对会话详情中的绑定模型，并通过退出警告验证未保存草稿，避免路径遮挡造成误报。Linux 长临时路径下完整阶段 9 PTY 回归通过；新提交的原生 CI 待复验。

提交 `04b99b4` 的[核心回归](https://github.com/MNFConde/Jig/actions/runs/48681065292)和[跨系统验收](https://github.com/MNFConde/Jig/actions/runs/48681065519)通过；[原生候选包验收](https://github.com/MNFConde/Jig/actions/runs/48681065342)的 Linux、Windows 通过，macOS 缺少 TUI 正常退出日志。Unix PTY 关闭时现持续读取输出，避免缓冲区阻塞退出；新增大量退出输出的回归测试及 Linux 长路径阶段 9 PTY 均通过，macOS 待复验。

提交 `5bead8f` 的[核心回归](https://github.com/MNFConde/Jig/actions/runs/48682186461)及[跨系统验收](https://github.com/MNFConde/Jig/actions/runs/48682186055)通过；[原生候选包验收](https://github.com/MNFConde/Jig/actions/runs/48682186226)中 Linux、Windows 通过，macOS 会话已暂停，但事件同步覆盖了测试等待的短暂操作提示。阶段 9 PTY 现检查会话的持久暂停状态，Linux 长路径回归通过；macOS 和退出日志场景待新 CI 复验。

2026-12-06 完成 9.10 自动化验收及 9.11 文档和本地检查部分。新增 [phase9-pty-e2e.py](../../examples/phase9-pty-e2e.py)，将同一 PTY/ConPTY 驱动接入原生发布验收矩阵。Linux 本机完整运行通过，覆盖首次启动复用模型环境、中文任务、暂停后重启恢复、会话列表/查找/历史；本地与远程工作流草稿载入和编辑、校验失败保留、发布、旧会话版本固定及新会话采用新版本；远程连接断线后从最后持久游标续接；编辑器 lease 释放后的活跃版本刷新及 TUI 未保存草稿保留。模型请求由本地模拟 OpenAI-compatible 服务处理；这组自动验收不代表真实模型服务体验。

代理另在 Linux 真实 TTY 手动发送按键，终端尺寸为 50 列 × 10 行：检查首页/分区导航、无草稿提示、无效字段诊断、草稿校验通过、设置刷新、显式丢弃草稿和退出。TTY 使用了不可达的本地模型 URL，期间没有发起模型请求。这是代理驱动的终端检查，不是人类实际使用者的人工抽查；因此 9.10 与 9.11 继续未勾，必须完成真实终端人类复核后再勾选。该项不依赖真实模型服务。阶段 8 遗留的真实模型与三平台人工体验补验仍依[执行清单](../../todo.todo)留在阶段 9 后。网页 lease 自动用例通过 HTTP 创建、发布和释放 lease 覆盖关闭生命周期，没有把它描述成真实浏览器人工复核。

产品支持范围为 Linux amd64、Windows amd64、macOS arm64 候选包所列目标（具体归档架构见[用户手册](../guide/README.md#支持范围与获取发布包)）：三平台 CLI/TUI 支持本地会话、历史、终端 JSON 工作流编辑及远程 TUI 客户端；HTTP 服务和本地网页编辑器只随 Linux 包交付，远程 HTTP 服务也按 Linux 服务端路径工作。Windows/macOS 和无浏览器场景通过客户端终端 JSON 文件编辑、校验和发布。阶段 9 原生三平台 CI 已接入新的 PTY/ConPTY 场景，但本地记录不冒充该 CI 已运行；三平台原生 CI 与独立阶段审查由主代理另行派发。

本机环境为 Linux amd64、Go `1.27.4`。用当前代码构建后执行 `python3 examples/phase9-pty-e2e.py --binary /tmp/jig-stage9-installed-current/jig` 通过；远程场景启动真实本地 HTTP 服务并经代理断流。新增行为测试覆盖确认/重试、命令失败诊断、HTTP lease 错误恢复、编辑器资源发现/静态回退、LocalBackend 会话分页和事件历史。`make check-coverage` 通过，业务包语句覆盖率为 **77.2%**，达到 9-A 的 77.1% 阶段目标。`make check PNPM='corepack pnpm@11.25.0'` 在 Linux 本地文件系统 worktree 上完整通过（格式、vet、全量 Go 测试、TypeScript 检查及 Vite 构建）；原 `/d` 共享挂载不支持 pnpm 所需的 symlink，故检查在相同代码的本地文件系统副本执行。

## 阶段 9 独立审查与 CI 交接

2026-12-06 独立审查覆盖 `0d2b1f6..dbafa9d` 的阶段 9 改动，并复核至 `8934643`。审查对照批准计划、目录规则、架构及首版契约；检查核心/适配边界、配置与凭据投影、恢复语义、并发、编辑器 lease 生命周期和验收脚本。修正项为：TUI 终端字段编辑现在完整解析允许含点号的节点 ID；窄屏旧 PTY 标题断言改为当前紧凑布局；首次启动模型验收经 `/settings refresh` 核对 `JIG_MODEL` 值，避免长工作目录截断状态行；Windows 验收显式关闭临时 SQLite 连接，远程 `/new` 先断言命令出现在输入提示后再回车并确认新会话持久化。原生终端验收步骤新增 10 分钟超时，防止平台作业无限等待。对应审查修正提交为 `0e574ec`、`321583a`、`1693bcb`、`de5f337`、`00b0654`、`fc6cccb` 和 `8934643`。

Linux 本地文件系统 worktree 上，README 对应 `make check PNPM='corepack pnpm@11.25.0'`、`make check-coverage`（77.2%）、`go test -race ./core ./tui`、生产包依赖边界检查及阶段 5/8/9 PTY 验收均通过。原生终端 CI 最新审查提交 `89346436171f56067861b246650fadb122d11a5a` 的三项流程全部通过：[Native core regression](https://github.com/MNFConde/Jig/actions/runs/47616422759)、[Cross-system TUI acceptance](https://github.com/MNFConde/Jig/actions/runs/47616422723) 和 [Native release acceptance](https://github.com/MNFConde/Jig/actions/runs/47616422779)。

阶段 9.10/9.11 仍未完成人类使用者的真实终端复核，代理 PTY/ConPTY 和 CI 不替代人工抽查；阶段 8 真实模型及三平台人工补验仍依执行清单延后至阶段 9 后。本记录仅完成独立审查与 CI 交接，不据此勾选 9.10/9.11 或阶段 9。

## 9.19 内置命令提示

2026-12-11：主输入框按光标所在的 `/` 词筛选内置命令，方向键选择、Enter 只补全、Esc 保留草稿并关闭；无匹配时正常输入，帮助和设置弹窗及导航优先。候选来源留出函数边界，尚未接入 Skill。小窗口限制显示行数并随选择滚动。

`GOCACHE=/tmp/jig-go-cache make check-go` 通过；构建 `/tmp/jig-phase919` 后运行 `examples/phase5-pty-e2e.py`、`examples/phase8-pty-e2e.py`、`examples/phase9-pty-e2e.py` 均通过。阶段 9 在 Linux 50×10 PTY 覆盖中文草稿、筛选、方向键、Enter 只补全和 Esc，另有单元测试覆盖光标中间替换、无匹配、窗口焦点和宽度。Windows/macOS 原生终端、真实输入法组合过程及人工复核仍按 9.10–9.11 补验，PTY 输入不等同于人工输入法验收。

## 阶段 T 联合复验

2026-12-13 起以[阶段 T 验收矩阵](phase-t.md#t17-自动验收矩阵)统一跟踪本阶段补验。配置、中文粘贴、快捷键、缩放、会话重启、断线及故障恢复均有自动回归。原生 CI、真实服务和人工抽查分别记录，历史版本的通过记录不计入新候选。使用者只复核输入法组合、字体配色、键盘舒适度和系统授权弹窗，见[共用记录](phase-t.md#人工抽查)。

## 2026-12-14 阶段 9 关闭记录

同一 Jig 提交 `5a1f57173be0a253216017d1a857420896225d91` 的 [Native core regression](https://github.com/MNFConde/Jig/actions/runs/49139154743)、[Native release acceptance](https://github.com/MNFConde/Jig/actions/runs/49139154794) 和 [Cross-system TUI acceptance](https://github.com/MNFConde/Jig/actions/runs/49139154803) 三项流程均通过。核心回归 Linux、macOS、Windows jobs 通过，候选包三平台作业通过，跨系统 Linux guest 构建及 Windows、macOS 客户端 jobs 通过。结合本记录中 9.1–9.19 的实现、自动回归、README 检查和覆盖率结果，阶段 9.10、9.11 及阶段 9 自动化验收关闭。

此前“需人类复核后才能勾选”的记录反映当时尚未集中阶段 16 验收的排期，现由[执行清单](../../todo.todo)中的阶段 16.0a、16.0b 跟踪真实供应商任务与恢复、真实输入法体验和人工终端抽查。较早的跨系统运行 `49137721007` 曾因 Windows/macOS Linux guest 初始化失败，已在提交 `5a1f571` 的 `49139154803` 中修复并通过。
