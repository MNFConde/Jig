---
type: verification
status: active
summary: "阶段 3 模型失败、显式恢复与动作日志的验收"
updated: 2026-12-03
---

# 阶段 3 · 失败与恢复验收

在仓库根目录运行以下用例。模型故障由本机模拟的 OpenAI 兼容服务注入。进程验收从临时 SQLite 数据库和独立工作目录运行 CLI，分别核对数据库状态、事件和命令产生的文件。

```sh
go test . -run 'Test(TypedModelFailure|InvalidPlanRetry|ModelHTTPTimeout|SpecialistHTTPFailure)'
go test ./cmd/jig -run 'TestCLI/failed_and_uncertain_commands'
go test ./cmd/jig -run 'TestCLI(ConfirmAndRetryRecovery|ReusesActionResultAfterKillBeforeCheckpoint)'
go test ./session -run 'Test(ExplicitRetry|ExplicitConfirmation|CrashBeforeAction|CrashAfterAction)'
```

模型超时和审查子 Agent 回调失败会保留失败节点、步骤和基准检查点。重试请求递增修订，后续独立推进复用已接受的计划和已落库动作结果。同一修订的恢复请求仅一次生效。

独立跨进程诊断的复跑入口：

```sh
go test ./cmd/jig -run '^TestPhase3FailureDiagnosticsAcrossCLIProcesses$' -count=1 -v
```

2026-12-03 实测通过：本机 OpenAI-compatible mock 分别注入 review 模型超时和审查子 Agent HTTP 500；每种故障先由真实 CLI 子进程写入 SQLite，再由新的 `session failure` 进程查询到 `review`、步骤 1、`model_timeout` / `specialist_failed` 诊断及 `retry` 操作。用例位于 [跨进程故障诊断测试](../../cmd/jig/phase3_cli_fault_test.go)，没有修改既有 `main_test.go`。模型超时只作用于 review 请求，配置 deadline 为 180ms，注入延迟为 500ms；plan/split 正常响应保持在 deadline 内。

动作结果未知时，普通恢复返回 `pending_confirmation`。校验通过的确认结果由后续推进读取，命令仍只执行一次。显式重试授权一次新执行，日志增加到两条。已知失败命令保留终态和原来的命令结果。[失败与恢复契约](../10-contracts.md#阶段-3-失败与恢复)

在动作结果落库后的用例中，模拟模型服务阻塞命令结果的回调。进程收到 `SIGKILL` 后，新 CLI 继续并完成会话。回调到达两次，动作计数文件保留一行，证实第二进程读取了已保存的结果。
