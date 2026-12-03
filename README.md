# Jig

Jig 通过可配置的工作流组织通用 Agent 的规划、执行、验证和收尾。CLI 可使用固定响应 Agent 或 OpenAI 兼容模型执行工作流，在本地 SQLite 保存会话和检查点。每次 CLI 调用单独启动并退出。

在 Linux 或 WSL 中使用 `go.mod` 指定的 Go 版本、`.node-version` 指定的 Node.js 版本以及 `web/package.json` 指定的 pnpm 版本。

请在支持符号链接和可执行文件的 Linux 文件系统内运行这些命令。如果共享挂载限制了这两项能力，先把源码检出到 Linux 用户目录。

```sh
pnpm --dir web install --frozen-lockfile
make check
go run ./cmd/jig --version
go build -o bin/jig ./cmd/jig
```

## 构建和安装 Linux 发布包

在 Linux 源码目录运行 `make package`。默认生成 `dist/jig-linux-amd64.tar.gz`；可用 `TARGET_ARCH=arm64` 生成 Linux ARM64 包。归档包含 `jig` 和 `web/dist`，不依赖源码树。解压时保留两者的相对位置，并把用户数据库放在安装目录之外；升级时替换程序目录即可保留会话数据。

```sh
make package
install_dir="$HOME/.local/opt/jig"
mkdir -p "$install_dir"
tar -xzf dist/jig-linux-amd64.tar.gz -C "$install_dir"
"$install_dir/jig" --version
"$install_dir/jig" --db "$HOME/.local/share/jig/state.db" editor
```

从任意当前目录运行时，`jig editor` 会查找二进制旁的 `web/dist`。如果部署时漏掉静态资源，命令会在打开监听端口前报错；将归档中的 `web/dist` 恢复到二进制旁后重新运行即可。也可用 `--assets DIR` 指向资源目录。打包与干净安装的复跑证据见[阶段 7 验收](docs/testing/phase7.md)。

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

`make check-go` 通过实际 CLI 二进制验证跨进程暂停、恢复、发布版本隔离和命令失败。图和进程故障探针的独立命令见[阶段 0 验证](docs/testing/phase0.md)。

## 启动可视化编辑器

先构建浏览器静态资源，再启动独立的临时编辑服务。服务默认只监听 loopback 随机端口；CLI 会尝试打开浏览器，末页主动关闭后自动回收。按 Ctrl+C 可随时停止。

```sh
pnpm --dir web build
go run ./cmd/jig --db ./state.db editor
```

编辑器需要 `web/dist/index.html` 和同目录构建资源。`jig editor` 会在当前项目目录查找 `web/dist`，也会检查可执行文件旁边的 `web/dist`；使用其他目录时传入 `--assets DIR`。部署独立二进制时可将构建输出复制为二进制同目录的 `web/dist`，或通过 `--assets` 指定绝对路径。启动前找不到构建产物会明确报错，不会启动后台监听器。开发 HMR 可用 `pnpm --dir web run dev`；生命周期和发布验收应使用 `jig editor` 提供的同源临时服务。

## 启动 HTTP 服务

服务由显式命令启动，默认监听本机 `127.0.0.1:8080`，按 Ctrl+C 停止。用 `--listen` 指定其他监听地址；数据库路径与 CLI 共用。

```sh
go run ./cmd/jig --db ./state.db serve
```

在另一个终端发布工作流并创建会话：

```sh
base=http://127.0.0.1:8080
curl -sS -X POST "$base/api/v1/workflows/publish" \
  -H 'Content-Type: application/json' --data-binary @examples/two-step.json
session=$(curl -sS -X POST "$base/api/v1/sessions" \
  -H 'Content-Type: application/json' \
  --data "$(jq -n --arg workdir "$PWD" '{workdir:$workdir}')")
id=$(printf '%s' "$session" | jq -r .session_id)
curl -sS "$base/api/v1/sessions/$id"
curl -sS -X POST "$base/api/v1/sessions/$id/messages" \
  -H 'Content-Type: application/json' -d '{"revision":0,"text":"Run the example"}'
curl -sS -X POST "$base/api/v1/sessions/$id/step" \
  -H 'Content-Type: application/json' -d '{"revision":1}'
curl -sS "$base/api/v1/sessions/$id/events?after=0"
```

事件查询返回同一读取视图中的会话状态、事件数组和 `next_cursor`；用该游标调用事件流可续传。完整路由、错误码及 SSE 行为见[首版契约](docs/10-contracts.md#阶段-4-http-服务)，复跑阶段 4 的并发、续传和发布验收见[阶段 4 HTTP 验收](docs/testing/phase4.md)。

## 使用交互 TUI

默认直接打开本地 SQLite，创建会话并显示绑定工作流的只读流程图。输入普通文本后按 Enter 将消息加入会话；输入 `/run` 推进一步，按步骤暂停后用 `/continue` 恢复。输入 `/switch SESSION_ID` 切换到已有会话，`/new` 创建另一个会话，`/failure` 查看失败及恢复选项。未知外部动作需由用户明确输入 `/confirm ACTION_KEY JSON_RESULT` 或 `/retry [ACTION_KEY]`；界面不会自动重跑动作。按 Ctrl+C 退出。

```sh
go run ./cmd/jig --db ./state.db tui --workdir "$PWD"
go run ./cmd/jig --db ./state.db tui --session SESSION_ID
```

也可连接已启动的 HTTP 服务；工作流须已发布，服务端会为新会话绑定当前版本。远程模式下 `--workdir` 是服务端的路径，省略时使用服务端启动时的工作目录；无效路径由服务端报告：

```sh
go run ./cmd/jig tui --server http://127.0.0.1:8080 --workdir /path/on/server
go run ./cmd/jig tui --server http://127.0.0.1:8080 --session SESSION_ID
```

模型生成时，Agent 文本会逐段显示；成功提交后以持久事件为准。事件流断开会按最后持久事件游标重连，并核对会话状态；推进请求不会因断线被自动重发。输入 `/help` 查看交互命令。

阶段 5 的真实 PTY、实时输出、恢复和 HTTP 续接验收命令及结果见[阶段 5 TUI 验收](docs/testing/phase5.md)。

## 跑真实模型验收

启动本地 OpenAI-compatible 模型服务后，先构建 CLI，再用示例从临时数据库和工作目录运行两步计划。每个推进命令都运行在独立 CLI 进程中。脚本检查实际 `read_file`、审查子 Agent 调用、测试输出和沉淀文件。

```sh
go build -o bin/jig ./cmd/jig
bash examples/run-model-two-step.sh ./bin/jig
```

示例默认连接 `http://127.0.0.1:18127/v1` 的 `jig-local`。通过示例配置可以切换到其他 OpenAI 兼容服务。[模型示例](examples/model-two-step.json)、[阶段 3 模型验收](docs/testing/phase3-model.md)

从[文档地图](docs/README.md)进入需求、架构和阶段计划。当前项目步骤见[执行清单](todo.todo)。
