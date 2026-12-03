---
type: verification
status: active
summary: "阶段 5 TUI 的真实 PTY、流式模型输出、会话恢复和 HTTP 断线续接验收"
updated: 2026-12-03
---

# 阶段 5 · 交互 TUI 验收

在 Linux 或 WSL 的仓库根目录运行：

```sh
python3 examples/phase5-pty-e2e.py
```

脚本用 `go build` 构建实际 `jig` 二进制，通过 Python 标准库 `pty` 创建 140×40 终端，启动本地 OpenAI-compatible SSE 模型服务、真实 TUI 和 HTTP 服务。模型服务按收到的工作流节点返回对应响应，并将每段回答拆成两个带 450 ms 间隔的 SSE chunk；测试不替换 TUI Model，也不直接调用 TUI Update。

2026-12-03 实测环境为 Linux x86_64、Go 1.27.4、Python 3.13.5。TUI 丢弃游标落后的快照并从最新游标重读；回归单测覆盖旧 `ready`/revision 1 响应晚于 `paused`/revision 2 事件返回。图形区按终端高度限制行数，超出时显示隐藏边数；40×12 小终端和 25 条边的单测验证标题、会话状态、截断提示和输入行均可见。PTY 使用增量 UTF-8 解码与跨读取转义序列缓冲，两个分块测试通过。修复 40 行终端下的布局后，连续 3 次完整真实 PTY 验收通过：可见标题显示 `paused`/revision 2 和 `completed`/revision 3；真实模型流在完成前显示多个片段，HTTP 临时帧断线后游标仍为 1，最终持久状态均为 `completed`/revision 3。每次本地/HTTP 验收均处理 8 次模型调用。`make check-go`（gofmt 检查、`go vet ./...`、`go test ./...`）通过。验收覆盖：

- 本地模式创建并载入会话，终端输入消息后 revision 增至 1；界面展示绑定工作流的只读图。
- 在推进期间先观察到 `PLAN_LIVE_FRAGMENT_A`，同时断言第二片段 `PLAN_LIVE_FRAGMENT_B` 尚未到达；随后收到第二片段和完整持久响应。
- 在两个会话间切换并切回，推进到首个步骤边界得到 `paused`/revision 2，再继续得到 `completed`/revision 3；用独立 CLI 查询两个会话的持久状态。
- HTTP 模式经本地代理连接真实 Jig HTTP 服务。代理在首个临时 SSE 帧后主动断开一次；TUI 自动重连，重连游标仍为 1（初始持久事件游标），临时片段没有推进游标。最终 CLI 查询状态为 `completed`/revision 3，并从持久事件核对完整模型响应，确认断线期间推进没有重发。
- 本地延迟模型服务共处理 8 次模型调用，覆盖规划、拆分及两个步骤的 Agent 输出。

脚本自行建立和清理临时数据库、工作目录、模型服务、HTTP 服务及二进制。它验证 Eino/OpenAI-compatible 流式适配与 Jig 端到端行为，不代表调用了外部模型供应商。复跑命令只依赖 Go、Python 3 和 Linux PTY。
