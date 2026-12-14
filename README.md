# Jig

Jig 用可配置的工作流组织 Agent 的规划、执行、验证和收尾。CLI 可供脚本调用，TUI 可交互推进；会话、检查点和工作流版本保存在本地 SQLite。

首版 CLI/TUI 的发布包覆盖 Linux amd64、Windows amd64 和 macOS arm64；HTTP 后端与网页编辑器的交付范围为 Linux。已验收的具体系统版本和边界见[用户手册](docs/guide/README.md#支持范围与获取发布包)。

## 快速上手

解压发布包后，在目标工作目录运行安装目录中的 `jig tui`（Windows 使用 `jig.exe tui`）。已有有效的 `JIG_MODEL` 和 `JIG_MODEL_BASE_URL` 会直接复用。也可以配置 OpenAI 兼容服务，或按 `d` 选择离线演示。直接输入可以对话或描述任务，用 `/task TEXT` 明确提交任务。工作流提出问题时，先回复，再用 `/continue` 继续。默认数据库位于可执行文件旁，可用 `--db` 或 `JIG_DB` 更改。[用户手册](docs/guide/README.md)

[阶段 8 验证](docs/testing/phase8.md)覆盖首次引导、离线演示、模型环境复用和暂停后重启恢复。常规回归使用本地模拟服务，真实模型冒烟测试需单独触发。

[阶段 9 验证](docs/testing/phase9.md)覆盖本地与远程会话、历史、工作流校验和发布、版本隔离及断线恢复。三平台候选包共用[阶段 T 验收矩阵](docs/testing/phase-t.md#t17-自动验收矩阵)，网页编辑器关闭仅在 Linux 验证。

以下保留固定响应示例，适用于显式发布和验证工作流：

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

独立工作流宿主可按[阶段 11 验收](docs/testing/phase11.md)单独构建和测试。默认使用受限文本调用。可按[阶段 12 验收](docs/testing/phase12.md)单独授权源文件、写入节点和验证命令。在 Crush 原生终端控制流程，见[阶段 13 验收](docs/testing/phase13.md)。

## 开发检查

在 Linux 或 WSL 使用 [Go 版本](go.mod)、[Node.js 版本](.node-version)及 [pnpm 版本](web/package.json)。源码应位于支持符号链接和可执行文件的 Linux 文件系统；共享挂载不支持时，在 Linux 用户目录检出源码。

```sh
pnpm --dir web install --frozen-lockfile
make check
go run ./cmd/jig --version
go build -o bin/jig ./cmd/jig
```

`make check` 执行 Go 格式、vet、测试与网页检查；只检查一侧可用 `make check-go` 或 `make check-web`。`make check-coverage` 运行 Go 测试并统计业务包语句覆盖率；它不会统计测试中另行构建的 CLI 子进程。Linux 源码包可用 `make package` 构建。文档和验收证据见[文档地图](docs/README.md)，当前步骤见[执行清单](todo.todo)。

阶段 T 源码版支持 Ctrl+P 搜索命令，在本地模型表单的凭据栏按 Ctrl+K 可以掩码输入 Key，按 Ctrl+T 测试连接并选模型。详见[本地配置](docs/guide/README.md)。

2026-12-13 [阶段 T 验证](docs/testing/phase-t.md)中，业务包语句覆盖率为 **82.7%**，TUI 包内为 **86.4%**。`make check-branch-coverage` 统计的业务包分支覆盖率为 **72.2%**，TUI 为 **79.0%**。三平台 CI 检查原生凭据库，并对解包后的程序执行终端回归。用 `python3 examples/terminal_gate.py --binary candidate/jig --reports terminal-reports` 在本地复跑，详见[复跑与证据](docs/testing/phase-t.md#复跑与证据)。

2026-12-13 阶段 10 前置专项的 `make check-coverage` 结果为 **78.9%**，比阶段 9 基线 77.1% 提高 1.8 个百分点。Linux 文件系统副本通过 `make check PNPM='corepack pnpm@11.25.0'`。详见[前置专项验证](docs/testing/pre-phase10.md)和[阶段 9 待完成人工复核](docs/testing/phase9.md#9-g-端到端验收与平台范围)。

正式发布构建在 GitHub Actions 的 **Build and release** 工作流手动触发；三平台归档通过原生检查后发布到 [Releases](https://github.com/MNFConde/Jig/releases)。更新版本时先修改 CLI 的版本号，再选择要发布的提交手动运行该工作流；已有版本标签不会被覆盖。
