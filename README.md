# Jig

Jig 通过可配置的工作流组织通用 Agent 的规划、执行、验证和收尾。当前 CLI 使用固定响应 Agent 执行工作流，在本地 SQLite 保存会话和检查点。每次 CLI 调用单独启动并退出。

在 Linux 或 WSL 中使用 `go.mod` 指定的 Go 版本、`.node-version` 指定的 Node.js 版本以及 `web/package.json` 指定的 pnpm 版本。

请在支持符号链接和可执行文件的 Linux 文件系统内运行这些命令。如果共享挂载限制了这两项能力，先把源码检出到 Linux 用户目录。

```sh
pnpm --dir web install --frozen-lockfile
make check
go run ./cmd/jig --version
go build -o bin/jig ./cmd/jig
```

## 跑一次两步骤工作流

下面的示例用 `jq` 从 JSON 中读取会话 ID。在新建的临时目录中执行验证命令，并把验证次数追加到该目录的 `checks.log`。

```sh
work=$(mktemp -d)
db="$work/state.db"
bin/jig --db "$db" workflow validate examples/two-step.json
bin/jig --db "$db" workflow publish examples/two-step.json
bin/jig --db "$db" session create --workdir "$work" > "$work/session.json"
id=$(jq -r .session_id "$work/session.json")
bin/jig --db "$db" session add --session "$id" --revision 0 --text 'Run the example'
bin/jig --db "$db" session step --session "$id" --revision 1
bin/jig --db "$db" session resume --session "$id" --revision 2
bin/jig --db "$db" session events --session "$id" --format jsonl
```

第一次推进返回 `paused`，第二次返回 `completed`。用 `session status --session ID` 查询状态，用最近返回的 `revision` 提交下一次变更。配置格式、稳定的错误码和事件序号见[首版契约](docs/10-contracts.md)。

`make check-go` 通过实际 CLI 二进制验证跨进程暂停、恢复、发布版本隔离和命令失败。图和进程故障探针的独立命令见[阶段 0 验证](docs/testing/phase0.md)。用 `pnpm --dir web run dev` 启动编辑器开发预览，按 Ctrl+C 停止。

从[文档地图](docs/README.md)进入需求、架构和阶段计划。当前项目步骤见[执行清单](todo.todo)。
