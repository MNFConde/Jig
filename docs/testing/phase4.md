---
type: verification
status: active
summary: "阶段 4 HTTP 服务、事件续传与热发布的复跑入口和实测结果"
updated: 2026-12-03
---

# 阶段 4 · HTTP 服务与热更新验收

在仓库根目录运行：

```sh
go test ./cmd/jig -run '^TestPhase4' -count=1 -v
go test ./...
```

阶段 4 端到端用例位于 [独立 HTTP 验收](../../cmd/jig/phase4_http_e2e_test.go)。测试构建真实 `jig` 二进制并启动 `jig --db PATH serve --listen 127.0.0.1:PORT` 子进程；HTTP 服务与独立 CLI 子进程共享临时 SQLite 数据库。

2026-12-03 实测通过：CLI 和 HTTP 基于同一会话修订并发推进，恰有一方成功，另一方收到 `conflict`，工作目录中的命令计数文件只写入一行。HTTP 事件批次返回会话快照、持久事件及 `next_cursor`；客户端断开后使用最后收到的事件序号重连，后续 SSE ID 与持久事件序号逐项一致。另验证 `Last-Event-ID` 优先于 `after`。

HTTP 单元测试另覆盖 JSON 对象与 Content-Type 校验、loopback Host 和同源 Origin、防止已有 failed 状态误分类内部错误，以及空事件批次游标。

同一服务进程先后发布两个有效定义和一个无效定义。有效更新产生不同版本；无效发布返回 `invalid_request`，随后创建的会话仍绑定最近一次成功版本。发布前创建的旧会话继续使用原版本，执行事件也保留该版本 ID。

另外，测试在 HTTP 创建会话并追加消息后，停止真实服务进程并用同一 SQLite 数据库重新启动。重启后的 HTTP 状态保留会话 ID、revision 和原工作流版本；推进继续使用该版本，命令动作只产生一次副作用。重启后新建的会话仍绑定数据库中最后激活的版本。

2026-12-03 按 README 将当前源码复制到 Linux 原生临时目录 `/tmp/jig-linux-check.WbQVNr`（排除 `.git`、`node_modules` 和二进制文件）后复验。环境为 Linux x86_64、Go 1.27.4、Node.js 24.22.3、pnpm 11.25.0。依赖安装使用 `corepack pnpm@11.25.0 --dir web install --frozen-lockfile`，随后完整 `make check` 通过：gofmt 检查、`go vet ./...`、`go test ./...`、`pnpm --dir web run check`（TypeScript 检查及 Vite 生产构建）均成功。

该环境的 `corepack pnpm` 默认选择了 v12.25.1，与 `web/package.json` 锁定的 v11.25.0 不符；此外 Makefile 子进程需要 PATH 中存在 `pnpm`。因此复验时用 `corepack pnpm@11.25.0` 安装，并在临时副本中放置转发到该固定版本的 `pnpm` 命令供 `make check` 调用。源码仓库未安装依赖或生成构建产物。
