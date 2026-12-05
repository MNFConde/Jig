---
type: verification
status: active
summary: "代码组织重构的覆盖率和兼容性验证"
updated: 2026-12-05
---

# 代码组织重构验证

## 覆盖率

在 Linux amd64、Go 1.27.4、允许本地回环监听的环境，使用同一组生产能力包及 Go 语句覆盖口径。重构前从提交 `28daf24` 的归档副本执行：

```sh
GOFLAGS=-buildvcs=false go test -count=1 -coverpkg=jig,jig/cmd/jig,jig/modeladapter,jig/session,jig/workflow,jig/tui,jig/web -coverprofile=/tmp/jig-before.out ./...
go tool cover -func=/tmp/jig-before.out | tail -1
```

重构后在仓库根目录执行 `make check-coverage`；该目标将原根包对应为 `core` 和 `command`，其余被测生产包不变。按覆盖文件去重并合并命中块计算，重构前命中 2625/4206 条语句（**62.41%**），重构后命中 3071/4240 条语句（**72.43%**），提高约 **10.02 个百分点**；Go 工具默认分别显示 62.4% 和 72.4%。`-coverpkg` 合并测试进程中跨包调用的覆盖；测试另行构建并运行的 CLI 子进程没有插桩，不计入该百分比。系统专用文件按 Linux 构建条件计入，不能将此数字视为 Windows 或 macOS 的覆盖率。

## 行为与平台

- 先用已有测试固定行为，再提取命令契约及平台实现；为结果校验、未知结果错误、会话失败恢复和包依赖补充测试。跨进程及 HTTP 集成测试位于 `tests/`；需要包内状态的测试保留在所属包。
- 在支持符号链接的 Linux 临时源码副本运行 `GOFLAGS=-buildvcs=false make check PNPM='corepack pnpm@11.25.0'`，Go 格式、vet、全量测试、TypeScript 和 Vite 构建通过。Vite 输出既有 React Flow `use client` 提示，构建成功。
- 运行 `examples/run-phase3-legacy-compat.sh`，阶段 2 暂停会话在当前代码下恢复，版本绑定不变且动作总数为两次。
- 命令取消、会话事件批次和慢观察者等选定场景以 `go test -race` 通过；Windows amd64 和 macOS arm64 的 CLI 及命令包测试二进制交叉编译通过。交叉编译不代表原生运行。重构提交 `c6f56c8` 的 [GitHub Actions 原生核心回归](https://github.com/MNFConde/Jig/actions/runs/47460761805)已在 Linux、Windows 和 macOS 全部通过。
