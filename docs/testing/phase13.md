---
type: verification
status: active
summary: "Crush 原生终端控制、一次性审批与会话隔离"
updated: 2026-12-17
---

# 阶段 13 原生终端验收

## 在本地启用

沿用[阶段 11](phase11.md)的固定版本构建、可信工作区和私有 Unix 套接字。使用补丁版 Crush 启动服务，设置好可信的提供商及模型，确认服务套接字权限为 0600。另开两个终端，在同一工作目录分别运行下列两条命令。替换示例路径，给交互模式使用独立的工作区外 0700 状态目录。仅在终端客户端设置 JIG_HOST_STATE。

~~~sh
bin/jig-host -interactive -dir "$PWD" -state "$HOME/.jig-interactive" -crush "$HOME/.crush-private/server.sock" -workflow examples/quickstart.json
JIG_HOST_STATE="$HOME/.jig-interactive" bin/crush-text --host "unix://$HOME/.crush-private/server.sock"
~~~

工作流需要验证命令或写入源文件时，按[阶段 12](phase12.md)显式授权。命令完整参数会显示给审批人，配置中不要写入凭据。命令仍以当前用户身份执行，只批准受信任的程序、脚本和工作区。交互状态库不能关闭审批后直接重开。

## 阶段 16.0c 面板操作

空输入框按 `/`，或保留草稿按 `Ctrl+P`，搜索 `Jig` 并回车。首次直接输入任务，已有流程时显示上次选中项，新客户端默认最近创建的流程。面板按工作区共享，两个聊天可分别选择流程。底栏简示进度和其他待办，不自动打开审批。

| 面板操作 | 结果 |
| --- | --- |
| Ctrl+N | 输入新任务，回车启动 |
| Ctrl+← / Ctrl+→ | 切换流程。没有确认按钮时也可用 Tab |
| ↑ / ↓、Ctrl+O | 滚动、收起或展开已完成步骤 |
| ← / →、Enter | 先选择拒绝或允许一次，再确认。未选择时回车无效 |
| 输入回答、Enter | 仅向当前问题提交。暂停时 Enter 继续，可恢复时 Enter 恢复 |
| Ctrl+X | 打开取消确认，需再次选择并确认 |
| Ctrl+R、Ctrl+D | 只读刷新、在非输入状态切换标识和版本详情 |
| Esc | 关闭并返回原草稿，未处理的问题可重开 |

结果未知时先核对实际文件或命令结果。确认未执行才按 R 选择单次重试。已执行则按 C 输入宿主所需的已核实 JSON 结果。不要凭观察值猜测。文本命令继续兼容。

| 普通输入框 | 结果 |
| --- | --- |
| `/jig start 检查当前方案` | 受理后显示流程会话 ID，也可从面板切换找回。 |
| `/jig status <ID>` | 刷新快照。可查看工作区、工作流版本、步骤、节点、最近验证摘要、一次性请求和恢复选项。 |
| `/jig answer <ID> <请求ID> allow` 或 `deny` | 仅允许或拒绝这一次文件替换或命令执行。提问时将最后一项换为回答，回答会发送给模型。 |
| `/jig continue <ID>` | 推进一个暂停步骤。 |
| `/jig cancel <ID>` | 仅取消当前可取消的模型调用或等待答复的请求。已启动的验证命令受命令超时约束。 |
| `/jig resume <ID>` | 接续可恢复的流程。遇到 pending_confirmation 时，先查实实际结果，再按[宿主协议](../10-contracts.md#阶段-11-本地执行范围)显式确认或授权重试。 |

用上下键滚动面板，Esc 关闭，Ctrl+P 打开普通命令面板。未设置 JIG_HOST_STATE 时仍使用 Crush 原有快捷键。工作流审批由原生终端面板向宿主提交，普通 Crush 工具继续使用原有弹窗。授权只在宿主进程内有效。模型节点的十分钟预算包含等待提问及文件审批的时间。一次提问后新建执行会话继续该节点。控制请求本身不产生模型调用，启动与推进获准的工作流会调用模型。

## Linux 复跑

需要 Go 1.27.4、Python 3、tmux 和 curl。使用本地模拟模型，真实运行终端、Crush 服务与 Jig 宿主。仓库的默认入口及远程 fork 保持原样。

~~~sh
bash tools/crush/build.sh --text-only --output bin/crush-text
go build -o bin/jig-host ./cmd/jig-host
(cd tools/crush/overlay && go test -race ./internal/jigwire)
go test -race ./host/... ./core ./session ./cmd/jig-host
python3 -B tools/crushprobe/native_smoke.py bin/crush-text bin/jig-host
python3 -B tools/crushprobe/probe.py bin/crush-text --commands
python3 -B tools/crushprobe/coding_smoke.py bin/crush-text bin/jig-host
~~~

[原生补丁](../../tools/crush/native.patch)改动两个既有文件，新增实现放在[独立目录](../../tools/crush/overlay/internal)。该目录的 go.mod 用于单独测试传输包。界面代码依赖固定版本 Crush 的 internal 包，构建时复制到临时检出。在已应用两个补丁和新增文件的 Crush 源码目录运行 `go test -run 'TestJig|TestPermission|TestQuestion' ./internal/ui/model`。连同阶段 11 补丁共涉及五个既有文件，增加 44 行，删除 5 行。

## 验证范围

- [宿主交互回归](../../host/interaction_test.go)并行启动两个流程，验证交叉答复被拒绝、同一问题并发首答只有一个 202、其他答复 409、过期审批失效、取消后旧请求失效。核实拒绝不写文件、命令执行前等待批准、命令摘要隐藏自由文本和状态目录拒绝降级。
- [传输回归](../../tools/crush/overlay/internal/jigwire/connect_unix_test.go)覆盖工作区身份、目录与端点权限、协议与能力不匹配、断线不重试和重定向拒绝。Windows 连接仍关闭。
- 未启用集成时，原生面板、工具拒绝、提问和取消通过。普通自定义命令对照仍进入模型。阶段 12 模拟回归保留 21 条事件和 RED、GREEN、GREEN、GREEN 的检查顺序。

## 2026-12-15 Linux 结果

[原生终端脚本](../../tools/crushprobe/native_smoke.py)连续通过两轮。分别验证逐键输入与粘贴，启动后重开终端取得相同问题 ID，重复回答返回 409。第一步批准替换与命令后暂停，断开宿主时查询仅给本地诊断。重启宿主后标记文件仍只有一条记录，continue 后增加到两条，resume 后拒绝第三次执行，记录仍为两条。

两个终端使用不同聊天会话，两个工作流同时等待审批。跨流程答复返回 409，定向取消后另一个审批仍可见。第二个终端拒绝后首个终端的迟到授权返回 409，文件不变，状态列出 confirm 和 retry。普通对话可用，两份聊天历史均无控制指令，模拟模型未收到控制文本。模型节点产生工作流请求，普通聊天可携带原生工具。

初次联调复现逐键斜杠打开上游面板、首次初始化引导阻塞、模拟标题请求抢先消耗提问和后续步骤重复提问。修复快捷键路由，为隔离工作区预置 AGENTS.md，模拟提问限定为第一步未澄清的工作节点流式请求。验证摘要回归先复现自由文本泄漏，现仅保留固定标记或计数。

干净 Linux 源码副本运行 `make check`、`make check-coverage`、`make check-branch-coverage` 通过。业务语句覆盖率 83.2% → 83.3%，分支 73.0% → 73.1%（3559/4866）。宿主、核心、会话、宿主命令和独立传输包竞态测试通过。固定 Crush 源码内的界面定向测试、构建与升级脚本测试通过。覆盖率统计沿用 README 口径，不含注入上游的界面。未验证其他系统的终端行为、真实模型交互、进程强杀和平台升级故障。默认发布入口未切换。

## 阶段 16.0c 集成包验证

2026-12-16 在 Linux amd64 使用固定版本 46995314 的离线补丁构建。旧版逐键输入斜杠未显示命令列表。新版通过原生终端脚本，覆盖斜杠和 Ctrl+P 搜索、聊天草稿、中文任务、底栏、Esc 重开、键盘回答、无默认授权、文件替换、命令执行、暂停继续、切换流程、拒绝、取消、宿主重连、双端冲突和聊天隔离。固定源码内的面板测试覆盖 Rose Pine 与 Rose Pine Dawn、46×18 和 130×42、长中文换行、过期选择与草稿隔离。补丁用 git apply --check --whitespace=error 核验。

测试包解压后直接运行 ./start，在独立 HOME 的模拟工作区从 104×32 缩至 54×19，完成三步，commands.log 恰有三条记录。替换前后各显示最多 256 字节预览，需查看完整文件时请在测试工作区核对。新包与旧版状态分离。真实模型模式、其他平台与人工视觉及输入体验待验。请将原生命令面板与工作流面板并排对照，记录主题、终端、尺寸、当前步骤和下一操作能否快速辨认。

隔离源码副本执行 make check、make check-coverage 和 make check-branch-coverage 通过。业务语句 83.3% → 83.4%，分支 73.2% → 73.3%（3592/4900）。补测生成计划、损坏事件、查询失败及多字节截断。未专门注入数据库驱动关闭游标失败。覆盖率不含注入 Crush 的界面。

## 阶段 16.0d.1 最小接入验证

2026-12-16，Linux amd64，固定 Crush 46995314。16.0c 面板与自动回归按原范围收尾。人工反馈为任务发起和推进集中在面板，正常聊天没有参与。16.0d 处理该反馈，16.0e 单独人工验收，后续问题在 16.0 中顺序追加。

### 接入点与边界

- 在现有编辑器提交入口解析已明确绑定的调用。提交前检查聊天、工作区、工作流版本、待办及附件，避免重置草稿后才发现歧义。普通聊天仍走原生路径。命令注册继续集中于现有命令列表。
- 复用 UI.Update 的 Jig 结果分发，按聊天和运行实例绑定显示。用 Chat.AppendMessages 和原生 Agent 卡片展示可展开内容。执行权限、动作与恢复仍由 Jig 宿主控制。不能将 UI 卡片作为模型工具调用写回聊天数据库。
- 完整补丁预算为已有文件 6/10、增删 62/500 行，新增文件 12 个（含本次测试）。其中原生 UI 与启动入口 3 个文件 42 行，其余 20 行来自已有文本服务补丁，包含既有 Agent 限制。本次仅加测试文件，未新增上游生产改动。把完整补丁应用于 229c5d2 后用 upgrade.sh 试合并 46995314，无冲突且预算通过。仅验证本地相邻版本。

### 复跑与证据

在按构建脚本叠加两份补丁及 overlay 的固定源码根目录执行。JIG_ROOT 指向 Jig 仓库绝对路径。

```bash
out=$(mktemp -d)
go build -o "$out/crush" .
go test -c -o "$out/ui.test" ./internal/ui/model
"$out/ui.test" -test.run TestJig -test.bench JigProjection -test.benchmem
cd "$JIG_ROOT"
go build -o "$out/host" ./cmd/jig-host
python3 -B tools/crushprobe/host_smoke.py "$out/crush" "$out/host" "$out/ui.test"
```

原双参数冒烟通过。第三个参数启用隔离交互宿主并追加一次调用。测试在原生输入框写入中文任务，模拟已选定义后的提交，真实宿主经本地模拟模型完成单步流程。UI 接收状态消息，测试把完成快照映射为可展开的原生 Agent 卡片并检查任务和结果。两次流程合计 12 次模型请求，携带工具的请求为零。

100 列下新建、展开并渲染一张短卡片约 256 µs、136326 B、11566 次分配。该数值不含网络和终端绘制。沿用活动时 600 ms、空闲 2 s、故障 4 s 的既有刷新节奏。后续只更新变化项，按事件标识去重，避免轮询时重建历史。

这里只验证接入可行性。测试直接调用提交适配器和展开方法。真实 Enter 路由与焦点在 16.0d.3 验证。当前状态快照缺少子代理事件，16.0d.4 须提供父子关联、事件标识与可展示结果，并验证真实子代理执行及重连。测试卡片不代表已执行子代理。

隔离副本运行 make check-go 通过。make check-coverage 改动前后均为 83.4%，业务口径不含 Crush 覆盖层及 Python 脚本，另用上述探针验证。

## 阶段 16.0d.2 工作流命令与版本绑定

在本地集成客户端按 Ctrl+P，三项命令都可直接搜索。选中版本只影响当前聊天后续发起的调用。关闭客户端会清除选择和未发布草稿，已发布版本与实例保存在宿主状态库中。

| 命令 | 操作 |
| --- | --- |
| 定义工作流（jig define） | 以所选版本或启动默认版本为模板编辑 JSON。Ctrl+G 全选，Ctrl+T 校验，Ctrl+S 发布。失败后保留草稿，修改后再次发布。 |
| 选择工作流（jig select） | 按步骤摘要和版本前缀区分定义，↑↓ 选择，Enter 返回原聊天草稿，首项解除选择。底栏显示短版本，启动时发送完整版本。 |
| Jig Status | 查看已有实例。继续兼容面板新建和 `/jig start <任务>`，未选择时使用启动默认版本。 |

2026-12-17 在 Linux 固定版 Crush 上运行 `python3 tools/crushprobe/native_smoke.py <crush> <jig-host>`。真实终端搭配本地模拟模型通过三项命令、错误草稿重开、校验发布、选择不执行、聊天草稿保留、版本提示与实际绑定检查。原有审批、跨客户端隔离、恢复和普通聊天回归通过。覆盖层 TestJig 用例另查长定义、过期响应与解除选择。Crush 原有文件仍改动 6 个，累计增删 65 行，编辑和选择逻辑集中在覆盖层，无新增轮询。

宿主回归注入数据库事务失败，确认失败版本不可见，重试及重复发布只产生一个版本。发布第三版并重启后，已暂停的第二版实例按原快照完成。撤销命令授权后旧定义从列表隐藏，显式启动也被拒绝。普通聊天 Enter 发起和推进留到 16.0d.3，人工验收留到 16.0e。

Linux 隔离副本运行 make check-go 和 make check-coverage 通过，业务包覆盖率改动前后均为 83.4%。临时目录内 CLI 子构建偶发 Git 状态读取错误，最终复跑设置 GOFLAGS=-buildvcs=false。首轮 83.3% 后补测存储失败、重试、显式绑定与授权撤销。仍未模拟数据库读行中断和扫描损坏等底层故障。Crush 覆盖层与终端脚本另测。

## 阶段 16.0d.3 普通输入框推进

1. Ctrl+P 选择工作流后，Enter 仍发送普通聊天，可先与 AI 澄清输入。Ctrl+Y 循环切换聊天、启动和本聊天通过输入框发起的实例。切换不提交，编辑器下方显示目标。
2. 切到启动，填写首步任务并按 Enter。宿主只收到这段文本。成功后自动绑定该实例。出现提问时在原输入框回答，暂停时空 Enter 或输入“继续”并回车。
3. 等待审批时空 Enter 展示一次性审批，左右选择再确认。输入 allow 不授权。Ctrl+P 重新选择或解除工作流回到聊天。保留已有实例，可用 Ctrl+Y 切回。
4. 输入框仅提交文本。目标过期或提交未确认时保留草稿，先核对 Jig Status，再显式切换目标。客户端重启后当前输入目标不持久化，已有实例仍可从 Jig Status 找回。长问题在输入框旁截断，完整内容可在状态视图查阅。

2026-12-17 在 Linux 运行 native_smoke.py，使用真实补丁版 Crush、tmux 按键、交互宿主与本地模拟模型。通过正常聊天澄清、仅首步文本启动、两个同时提问的实例间切换、回答、显式审批、暂停继续、解除选择及既有 /jig 回归。调用文本和回答未写入普通聊天历史。TestJig 覆盖跨聊天延迟回执、完成解绑、过期提问与审批、断线草稿保护。真实供应商、子代理事件与最终输出尚未在此步骤验收。

固定版本 4699531 重新应用两份补丁及覆盖层，与测试构建源码一致。budget.py 通过，已有文件 6/10，增删 76/500 行，较上一步增加 11 行。补丁文本的上下文保留 Git 空格前缀和上游缩进，应用后的源码通过 git diff --check。隔离副本沿用 GOFLAGS=-buildvcs=false，make check-go 和 make check-coverage 通过，业务覆盖率前后均为 83.4%，不统计 Crush 覆盖层和 Python 终端脚本。

## 阶段 16.0d.4 至 16.0d.6 分层回归

2026-12-17 在 Linux、Go 1.27.4、Crush `46995314` 上分层验证。以下**不是**原生终端与真实模型的联合验收；三个步骤继续保留待办。接口、凭据与展示范围见[对话事件契约](../10-contracts.md#160d4-对话事件)。

- **宿主和执行记录**：`TestChatChildAttemptAndRecovery` 阻塞实际分发入口，检查运行标识、失败待核对和显式重试的新标识。`TestChatChildApprovedFileWithOptionalReply` 验证澄清、单次授权、受控文件和可选后续回复。另测仅回复、缺失分发证据、错误页、跨实例凭据和重启分页。模型调用使用替身，未让模型自行派生子代理。
- **原生 UI 模型**：`TestJigTimeline` 组检查延迟回执、前后台切换、重连重放、卡片原位更新及重载。按原刷新节奏每次至多多读一页，无变化不读。修复了相同状态下后台修订号变化漏读、重复回执重复绑定两个问题。`TestJigStatus` 组通过真实按键处理函数测试 Ctrl+P 叠放、Esc 退层、焦点及草稿，Ctrl+↓ 只读轮转待办。宿主响应使用测试数据。
- **双定义**：`TestChatTwoDefinitionsAcrossRestart` 不依赖状态面板，进程内调用与编辑器相同的宿主 HTTP 接口。工作区同时运行 quickstart 和 two-step，后者把示例命令替换为白名单内的绝对路径 echo。真实引擎、SQLite、命令、宿主重启，模型替身。验证两步循环、完成分支、命令并发审批首答生效、错实例拒绝、重发启动不分叉、重启后按各自游标补读、命令原文不外发。与独立的 `TestTimelineRequiresSingleBearer` 一起连续通过十轮。
- **预算**：既有上游文件仍为 6/10、累计增删 76/500 行。相对 Jig `f11db7f` 未改两份补丁、上游原文件、Agent 或数据库。Jig 覆盖层生产代码 +284/-6，测试 +265；统计不计入既有上游文件预算。

### 复跑本轮分层检查

在 Jig 仓库根目录执行。正式验收仍需不带跳过条件的 `make check-go` 及 `make check-coverage`。

```bash
export GOFLAGS=-buildvcs=false
go vet ./...
go test -race -count=1 ./host ./host/local -run 'Test(Chat|SessionIndex|TimelineRequiresSingleBearer|InteractionIsolation|DurableRecovery|InteractiveCommand)'
skip='^(TestServeRestart|TestListenAuthenticatesAndCleansUp|TestDialTransportUsesOnlyValidatedUnixSocket|TestDialTransportRejectsSymlinkAndUnprivateDirectory)$'
packages=$(go list $(sed -n 's/^BUSINESS_PACKAGE_PATTERNS ?= //p' Makefile) | paste -sd, -)
out=$(mktemp -d)
go test -count=1 -coverpkg="$packages" -coverprofile="$out/jig.out" -skip "$skip" ./...
go tool cover -func="$out/jig.out" | tail -1
```

在按构建脚本应用补丁及覆盖层的固定版本 Crush 根目录执行：

```bash
out=$(mktemp -d)
go test -count=3 -run '^TestJig|^TestPermission|^TestQuestion' ./internal/ui/model
go test -count=1 -run '^TestJig' -coverprofile="$out/ui.out" ./internal/ui/model
awk '$1 ~ /\/model\/jig[^/]*.go:/ {n+=$2;if($3>0)c+=$2}END{print c,n,100*c/n}' "$out/ui.out"
go vet ./internal/ui/model
go build -o "$out/crush" .
```

在基线与本轮末次完整 `make check-coverage` 中，以上四个用例均报 `listen unix ... socket: operation not permitted`，无其他失败。测试和默认门禁未放宽。相同业务包、相同四项排除、去重语句块统计，基线 7450/9081（82.0394%），本轮 7550/9165（82.3786%）。新宿主 child.go、timeline.go 语句均覆盖。独立的覆盖层口径只统计 UI model 下的 jig*.go，396/777（50.9653%）提升至 560/922（60.7375%），不是整个 Crush 的覆盖率。

**尚待验证**：可用 Unix socket 和 tmux 的主机上重跑完整检查、host_smoke.py 与 native_smoke.py，联调两种定义从真实 Enter 到原聊天的展示、断线恢复、真实供应商及更多受支持定义。尚未产出或发布集成安装包，不切换默认入口。
