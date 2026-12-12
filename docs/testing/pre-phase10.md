---
type: verification
status: active
summary: "阶段 10 前置专项的断线恢复、临时输出、职责拆分与 Linux 回归证据"
updated: 2026-12-13
---

# 阶段 10 前置专项验证

## 环境与复跑

2026-12-13 在 Linux amd64（内核 `6.12.121+deb13-cloud-amd64`）、Go 1.27.4、Node.js 24.22.3 上验证。为支持 pnpm 符号链接，将工作区按 `git ls-files -co --exclude-standard` 同步到 Linux 临时目录并逐文件核对 SHA-256。Go 与网页检查对应 `ea2c85e` 的源码。副本不含仓库元数据，关闭 Go 构建时的 VCS 信息采集。依赖按网页锁文件安装。

```sh
export GOFLAGS=-buildvcs=false
corepack pnpm@11.25.0 --dir web install --frozen-lockfile
make check PNPM='corepack pnpm@11.25.0'
make check-coverage
go test -race ./tui ./web ./core ./session
go build -o bin/jig ./cmd/jig
python3 examples/phase5-pty-e2e.py --binary bin/jig
python3 examples/phase8-pty-e2e.py --binary bin/jig
python3 examples/phase9-pty-e2e.py --binary bin/jig
```

Go 格式、vet、全量 Go 测试、TypeScript 检查、Vite 构建和四包竞态测试均通过。Vite 对 `@xyflow/react` 的 `"use client"` 指令发出非阻断警告。沿用 [阶段 9 的覆盖率口径](phase9.md#阶段起点覆盖率)，`make check-coverage` 从 `6d33a1b` 对应的 **77.1%** 升至 **78.9%**，增加 1.8 个百分点。统计仍覆盖 Makefile 指定的八个业务包，未计另行构建的 CLI 子进程。

## 故障与恢复

[四个回归用例](../../tui/recovery_regression_test.go)固定了原先的重复刷新、失败查询提前解除写入限制、HTTP 失败快照丢失及刷新先到时临时文本未清理。以下验证与[恢复契约](../10-contracts.md)配套。

| 场景 | 复跑结果 |
| --- | --- |
| [连续读错](../../tui/refresh_test.go) | 从 revision 3、游标 7 开始，连续两次 503 均保留状态，等待显式重查。共 3 次读取，恢复至 revision 4、游标 9，事件 8 和 9 各展示一次。 |
| [结果未知与过期诊断](../../tui/write_recovery_test.go) | 超时、响应丢失、500 各只推进一次。两次事件读取后，仍须取得当前修订的动作诊断，才能用 revision 4 显式确认。重试成功后迟到的旧诊断无法重新开放重试。 |
| [本地与 HTTP 失败](../../tui/http_failure_test.go) | 本地和 HTTP 使用同一模拟失败流程，核对状态、修订、脱敏诊断和重试选项。远程推进 1 次，事件读取 2 次，首次 503 后保留失败快照。旧服务无快照时保留原状态，显式重查后恢复。异会话、旧修订及畸形快照均未采用。 |
| [SSE](../../tui/http_stream_test.go) 与[本地订阅](../../tui/local_stream_test.go) | SSE 首次 503、仅返回响应头、仅发心跳和临时帧后断开，直至收到事件 8。共 4 次 GET，均从游标 7 续接，无写请求。虚拟时钟验证本地连续读错退避、慢观察者重订阅及取消后停止。 |
| [临时输出](../../tui/events_test.go)与[事务边界](../../core/output_test.go) | 刷新和订阅两种顺序都只处理一次终态。旧操作收尾不清除新操作输出。SQLite 触发器拒绝提交后重启，revision 和游标不变，未新增事件。请求澄清时仅新增 1 条澄清事件。 |
| [写请求断线，观察者仍在线](../../tests/tui_observation_test.go) | 收到首片段后取消 HTTP 推进，观察者收到同一操作的结束通知，Agent 调用 1 次，持久事件增量为 0。 |
| [会话切换与提示清理](../../tui/view_recovery_test.go) | 切换失败或收到其他会话的快照时不显示旧对话，写入仍受限。连续查询两次只显示一份诊断，重试后保留持久事件并移除旧操作提示。连续三次断线仅显示一条提示，重连后消失。 |
| [外部命令副作用](../../tests/cli_integration_test.go) | `TestCLIReusesActionResultAfterKillBeforeCheckpoint` 在结果写入后、检查点提交前终止进程，恢复前后计数文件均仅 1 行。模型审查调用 2 次，命令仅执行 1 次。 |

## 代码组织

以 `6d33a1b` 为基线，按文件换行数和 Go 语法树统计。函数含首尾行，计入函数内嵌套的 `IfStmt` 和 `CaseClause`（含 default）。统计只比较原入口承担的工作，不代表整个包的分支总数。

| 入口 | 行数变化 | if 数量变化 | case 数量变化 |
| --- | ---: | ---: | ---: |
| [tui.go](../../tui/tui.go) | 1854 → 212 | — | — |
| `Update` | 494 → 41 | 90 → 3 | 25 → 10 |
| [submit](../../tui/input.go) | 270 → 55 | 45 → 5 | 26 → 15 |

导航、输入、请求调度、事件、刷新、失败恢复和视图在 `tui` 包内按职责拆分。请求捕获会话 ID 和 revision，调用 Backend。两种适配共用事件和恢复逻辑。[生产包依赖检查](../../tests/architecture_test.go)通过，核心不引用界面，TUI 生产代码不依赖 web 包。

## 终端验收范围

旧版远程 PTY 验收曾超时，等待断线提示时屏幕已经显示暂停状态。为区分界面未显示断线与快速重连后提示消失，[代理](../../examples/phase5-pty-e2e.py)等 PTY 看到临时片段再断开 SSE，看到断线提示后才放行重连。此同步只约束测试代理。

- [阶段 5](../../examples/phase5-pty-e2e.py)通过。本地验证流式输出、切换、暂停继续和模型失败后显式重试。远程在首个临时片段后断线，从游标 1 续接，最终持久状态为 `completed`、revision 3。三组场景共调用模拟模型 15 次。
- [阶段 8](../../examples/phase8-pty-e2e.py)通过。覆盖缺少凭据、离线演示、默认数据库、环境配置复用、暂停后重启续用和凭据保护。
- [阶段 9](../../examples/phase9-pty-e2e.py)首次运行在帮助窗口尚未关闭时发送会话列表命令，等待列表超时。修改脚本，等被帮助窗口遮住的计划文本重新出现，并确认输入框已显示命令后再提交。复跑通过，运行前后均以 SHA-256 核对脚本与 `64f4e94` 一致。本地覆盖中文任务、历史、工作流校验发布及版本隔离，Linux 编辑器租约释放和返回刷新通过。远程从发送中文任务到断线重连、暂停并显式继续至完成，代理只记录到依次调用 `input`、`step`、`step` 三次写入，共调用模拟模型 5 次，用户输入出现在持久历史中。

本轮仅在 Linux PTY 和本地模拟模型服务上自动验证。未复跑 Windows ConPTY、macOS PTY，未验证真实模型或人工终端体验。阶段 9.10、9.11 与阶段 8 补验仍按[执行清单](../../todo.todo)保留。
