# Jig

Jig 用可配置的工作流组织 Agent 的规划、执行、验证和收尾。CLI 可供脚本调用，TUI 可交互推进；会话、检查点和工作流版本保存在本地 SQLite。

首版 CLI/TUI 的发布包覆盖 Linux amd64、Windows amd64 和 macOS arm64；HTTP 后端与网页编辑器的交付范围为 Linux。已验收的具体系统版本和边界见[用户手册](docs/guide/README.md#支持范围与获取发布包)。

## 快速上手

从[发布包下载说明](docs/guide/README.md#支持范围与获取发布包)取得对应包并解压到独立目录，在该目录中运行。以下示例下载固定响应工作流，不需要模型服务；数据库和工作目录是临时的。

Linux/macOS：

<!-- readme-unix -->
```sh
work=$(mktemp -d "${TMPDIR:-/tmp}/jig-quickstart.XXXXXX")
curl -fsSL https://raw.githubusercontent.com/MNFConde/Jig/main/examples/quickstart.json -o "$work/workflow.json"
./jig --db "$work/state.db" workflow publish "$work/workflow.json"
./jig --db "$work/state.db" tui --workdir "$work"
```

Windows PowerShell：

<!-- readme-windows -->
```powershell
$work = Join-Path ([System.IO.Path]::GetTempPath()) ("jig-quickstart-" + [guid]::NewGuid())
New-Item -ItemType Directory -Force -Path $work | Out-Null
Invoke-WebRequest -UseBasicParsing -Uri 'https://raw.githubusercontent.com/MNFConde/Jig/main/examples/quickstart.json' -OutFile "$work\workflow.json"
& .\jig.exe --db "$work\state.db" workflow publish "$work\workflow.json"
& .\jig.exe --db "$work\state.db" tui --workdir $work
```

进入 TUI 后输入 `/run` 推进，显示 `paused` 后输入 `/continue`；显示 `completed` 后按 Ctrl+C 退出。安装升级、CLI、真实模型、恢复、网页编辑器和排障见[用户手册](docs/guide/README.md)。

## 开发检查

在 Linux 或 WSL 使用 [Go 版本](go.mod)、[Node.js 版本](.node-version)及 [pnpm 版本](web/package.json)。源码应位于支持符号链接和可执行文件的 Linux 文件系统；共享挂载不支持时，在 Linux 用户目录检出源码。

```sh
pnpm --dir web install --frozen-lockfile
make check
go run ./cmd/jig --version
go build -o bin/jig ./cmd/jig
```

`make check` 执行 Go 格式、vet、测试与网页检查；只检查一侧可用 `make check-go` 或 `make check-web`。`make check-coverage` 运行 Go 测试并统计业务包语句覆盖率；它不会统计测试中另行构建的 CLI 子进程。Linux 源码包可用 `make package` 构建。文档和验收证据见[文档地图](docs/README.md)，当前步骤见[执行清单](todo.todo)。

正式发布构建在 GitHub Actions 的 **Build and release** 工作流手动触发；三平台归档通过原生检查后发布到 [Releases](https://github.com/MNFConde/Jig/releases)。更新版本时先修改 CLI 的版本号，再选择要发布的提交手动运行该工作流；已有版本标签不会被覆盖。
