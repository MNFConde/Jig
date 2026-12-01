# Jig

Jig 通过可配置的工作流组织通用 Agent 的规划、执行、验证和收尾。当前仓库包含 Go 命令行入口、网页编辑器骨架和首版设计契约。

在 Linux 或 WSL 中使用 `go.mod` 指定的 Go 版本、`.node-version` 指定的 Node.js 版本以及 `web/package.json` 指定的 pnpm 版本。

请在支持符号链接和可执行文件的 Linux 文件系统内运行这些命令。如果共享挂载限制了这两项能力，先把源码检出到 Linux 用户目录。

```sh
pnpm --dir web install --frozen-lockfile
make check
go run ./cmd/jig --version
go build -o bin/jig ./cmd/jig
```

用 `bin/jig --help` 查看当前 CLI。用 `pnpm --dir web run dev` 手动启动编辑器开发预览，按 Ctrl+C 停止；产品中的临时编辑服务将在阶段 6 实现。

从[文档地图](docs/README.md)进入需求、架构和阶段计划。当前项目步骤见[执行清单](todo.todo)。
