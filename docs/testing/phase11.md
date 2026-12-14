---
type: verification
status: active
summary: "独立工作流宿主的本地接入、权限与恢复验收"
updated: 2026-12-15
---

# 阶段 11 验收

## 适用范围

独立入口 `cmd/jig-host` 使用[宿主 v1 协议](../10-contracts.md#独立工作流宿主-v1阶段-11-目标)。原有 Jig 命令、工作流校验和默认会话库保持原路径。Linux 本机验证使用 Go 1.27.4、[固定 SHA](../../tools/crush/lock.env) 和[本地限制补丁](../../tools/crush/text-only.patch)。未修改远程 fork 或默认构建。补丁涉及 3 个既有文件，增加 18 行、删除 2 行，未改 Crush 数据库。升级时须重新检查两处工具装载点并运行下述黑盒用例。

## 复跑

在 Linux 文件系统的干净源码目录运行。已有固定提交的本地克隆时，构建命令可增加 `--source /绝对路径/crush-repo --offline`。

~~~sh
bash tools/crush/build.sh --text-only --output bin/crush-text
go build -o bin/jig-host ./cmd/jig-host
python3 tools/crushprobe/host_smoke.py bin/crush-text bin/jig-host
go test -race ./host/... ./core ./session
bash tools/crush/test-build.sh
bash tools/crush/test_upgrade.sh
python3 tools/crush/test_budget.py
~~~

脚本创建临时 HOME、工作区、私有套接字和 OpenAI 兼容假模型，拉起真实 Crush 与宿主进程，经认证启动 v1 单步工作流并轮询到 completed。本次模型端收到 6 个请求，均未携带工具。请求数包含 Crush 自身的后台请求，不作为节点数断言。最初只在 Agent 初始化时清空工具，黑盒用例捕获到步骤准备时再次加载了工具。补丁已让两处使用相同限制。

手动运行时，使用可信的独立 Crush 服务、工作区外的 0700 状态目录和 0600 私有 Crush 套接字。示例命令为 `bin/jig-host -dir "$PWD" -state "$HOME/.jig-host" -crush "$HOME/.crush-private/server.sock" -workflow examples/quickstart.json`。控制端从状态目录读取 `token`，通过 `host.sock` 访问。只使用受信任的完整 argv 清单启用验证命令。宿主数据库单独绑定目录身份，重启使用同一目录和数据库，切勿用旧入口接管。关闭宿主不关闭 Crush。

## 证据

| 验收项 | 本次结果 |
| --- | --- |
| 私有控制端 | [本地传输测试](../../host/local/local_unix_test.go)与[服务重启测试](../../host/serve_test.go)验证权限、令牌轮换、残留处理、认证与能力缺失。未实现等价访问控制的平台拒绝启动。 |
| 提交与核对 | [客户端测试](../../host/crush/client_test.go)覆盖先订阅、一次提交、拒绝重定向、定向取消。[完成核对](../../host/crush/completion_test.go)按会话、运行、消息 ID 和正文核对，允许消息延迟落盘。仅有持久消息无法证明 run_id，断流后保持待确认。 |
| 日志与恢复 | [宿主测试](../../host/host_test.go)和[中断测试](../../host/recovery_test.go)覆盖并发争用、重复请求、重启、确认和显式重试、旧引擎拒绝、初始检查点回退、v2 拆分及命令授权撤销。[循环回归](../../core/external_loop_test.go)先复现同一步第二次调用错误复用首次回答，再验证按序重放。 |
| 权限 | [执行策略](../../host/policy.go)默认拒绝验证命令，按命令、参数、工作区与路径复核，进程只显式设置 PATH。模型端仅开放文本，不接入实验探针的自动审批。命令程序本身及加载的工程代码属于信任边界。 |

真实供应商和可写编码任务留在阶段 12，需先扩展资源端受控工具。原生终端、真实审批、多平台、进程强杀和升级验收按[执行清单](../../todo.todo)继续。本次没有把本机模拟模型结果计为上述验收。

## 仓库检查

工作区有未跟踪的旧探针 `tmp/p2main.go` 引用缺失的 crushAgent，直接运行全仓检查会将其编入。保留这些本地文件，在 Linux 临时目录用 `git archive HEAD` 导出的基线副本复测，变更后叠加本轮文件。副本无 Git 元数据，设置 `GOFLAGS=-buildvcs=false` 后执行 README 检查。业务包统计已纳入 host、host/crush、host/local 和 cmd/jig-host。未覆盖路径主要为系统调用及数据库故障、随机源失败和平台特有分支。

2026-12-15，`make check PNPM='corepack pnpm@11.25.0'`、上述竞态检查、构建、升级脚本及 5 项补丁预算测试通过。网页构建保留既有第三方模块指令警告。按 `make check-coverage` 统计，改动前 82.8%，首次扩展范围后 82.2%，补齐客户端失败、控制拒绝、命令撤权和重启用例后为 **83.0%**，比基线提高 0.2 个百分点。
