---
type: verification
status: active
summary: "阶段 9 TUI 完整操作入口的覆盖率基线、契约交接及验收记录"
updated: 2026-12-06
---

# 阶段 9 验证

## 阶段起点覆盖率

在前置提交 `0d2b1f6e2fee3faf44167247f3b35e9582dc8917` 上，于 Linux x86_64（Debian 内核 `6.12.118+deb13-cloud-amd64`）、Go `1.27.4` `linux/amd64` 执行 `make check-coverage`，命令通过，业务包整体 Go 语句覆盖率为 **75.1%**。统计包为 `core`、`command`、`cmd/jig`、`modeladapter`、`session`、`workflow`、`tui` 和 `web`；不包含测试期间另行构建的 CLI 子进程。阶段 9 结束时须在相同 Linux 环境、相同命令口径达到至少 **77.1%**，并记录 README 对应检查和结果。

## 9-A 契约与交接

阶段 9-A 只完成 9.1 契约细化，不交付 9.2 起的界面、核心查询或 HTTP 路由实现。更新的事实来源为[需求基线](../requirements.md#阶段-9-目标进行中)、[架构总纲](../00-architecture.md)和[首版契约](../10-contracts.md#阶段-9-tui-完整操作入口目标契约)；阶段 8 的遗留人工真实终端与用户实际模型服务验收仍列在阶段 9 后补验，不计入本阶段基线或已通过范围。

阶段 9 后续需按契约实现并记录统一导航、本地/远程会话列表与历史、草稿编辑/校验/发布、适用环境的编辑器入口、模型与运行设置及未知用量展示。当前 HTTP 尚无远程会话列表路由、活跃工作流读取路由或安全配置子集路由；事件查询尚未提供限量分页。这些是后续实现差距，不表示 9-A 已交付。HTTP 服务、网页编辑器和跨系统远程连接仍遵守已记录的 Linux 服务范围及 loopback/SSH 转发边界。

开工时的实现对照：`core.Service.RecentSessions` 委托 `session.Store.RecentSessions`，目前只返回最近创建的 20 条；TUI `/sessions` 对远程模式明确提示列表不可用。`web/http.go` 当前提供 `POST /api/v1/sessions`、按 ID 查询、会话工作流快照、消息/推进/恢复、事件批次/流及工作流校验和发布，没有会话集合、活跃工作流或安全运行配置读取路由。核心已有 `ActiveWorkflow`，CLI 的 `workflow active` 可调用，但远程适配尚未提供该查询。代码位置分别见 [`core/service.go`](../../core/service.go)、[`session/store.go`](../../session/store.go)、[`tui/tui.go`](../../tui/tui.go)、[`web/http.go`](../../web/http.go) 和 [`cmd/jig/main.go`](../../cmd/jig/main.go)。

本阶段未修改 Go 实现，因此仅测量阶段起点覆盖率；README `make check` 和阶段末覆盖率由 9-G 运行并记录。下一组为 9-B 首页、导航、帮助、返回路径及窄终端布局。

## 9-B 首页与导航

2026-12-06 完成执行清单 9.2。TUI 增加统一首页，以及会话、工作流、设置和帮助分区；`Tab` 聚焦导航，方向键选择，`1`–`3` 直达，`Enter` 打开，`Esc` 返回，`F1` 和 `/help` 打开帮助。菜单导航不会清除输入草稿，普通输入状态下左右方向键仍由文本框处理。`/new`、`/sessions`、`/switch ID` 和 `/open ID` 的 backend 调用保持原路径，并从任意分区进入会话页。

窄屏布局按终端列宽截断中文和长路径，低行数时压缩会话抬头与流程图，继续展示页面/会话、状态、滚动记录、输入及操作提示。会话初始化时明确显示读取状态，并暂不接收会被丢弃的输入。工作流管理与设置当前仅给出清晰的未开放提示，并指向现有 CLI/配置来源；没有提前声称后续步骤尚未交付的行为。

Linux x86_64、Go `1.27.4`：`go test ./tui` 通过，覆盖菜单导航、帮助返回、草稿保留、左方向键插入、文本命令和 backend 列表/切换行为，以及 48 列终端布局和帮助页 12–18 行高度。`make check-go`（格式检查、`go vet ./...`、`go test ./...`）通过。阶段末 `make check`、覆盖率目标（至少 77.1%）及真实终端体验留给 9-G；阶段 8 人工终端和真实模型补验仍按原安排留在阶段 9 后。
