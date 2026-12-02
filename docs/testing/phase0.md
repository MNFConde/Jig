---
type: decision
status: accepted
summary: "阶段 0 的运行时选型与可复现验证"
updated: 2026-12-02
---

# 阶段 0 · 运行时验证

采用 **Eino Graph 0.9.23 调度工作流**。Jig 管理配置发布、版本绑定、持久事件、检查点历史与动作日志。Eino 的检查点作为 SQLite 提交中的一段不透明数据存储。真实模型和子 Agent 的适配留到阶段 3。

## Eino 循环、分支与发布

- 两个短进程推进同一个两步骤循环。第一个推进进程完成步骤 1 后暂停，第二个进程只运行步骤 2 并直接完成。事件按规划、动作、验证、步骤完成的顺序记录。
- 两条分支各自恢复同一个历史检查点，源会话历史保持原样。用改名后的计划节点恢复得到 `channel[plan] from checkpoint is not registered`，读取绑定的原图可正常恢复。工作流版本必须同时固定拓扑和执行引用。
- 在同一进程中发布新图和新提示词，已有会话仍使用原图和原提示词，新会话使用已发布版本。无效配置与构图失败均保留当前活跃版本。[图探针复跑说明](../../tools/phase0/graph/README.md)

## SQLite 并发与故障恢复

独立进程同时按同一修订争用写入权。复跑观测到一个成功、一个冲突，外部动作总计一次。动作结果落库前向执行进程发送 `SIGKILL`，恢复返回 `pending_confirmation`，检查点未前进。结果已落库、检查点未提交时终止进程，恢复复用结果一次并推进一个检查点。旧所有权提交被数据库拒绝。[故障探针复跑说明](../../tools/phase0/faults/README.md)

探针在父进程确认旧执行进程退出后接管。产品需要同一台机器上的进程排他性与 SQLite 所有权校验，单靠超时释放所有权会允许仍存活的进程继续执行。命令结果需在会话检查点之外持久化，恢复以会话、基准检查点和动作在图中的稳定位置查找已知结果。

## 运行环境、时延与模型

使用 Go 1.27.4、Eino 0.9.23、`modernc.org/sqlite` 1.54.0 与 SQLite 3.53.3。本轮运行于 Linux 6.12、amd64、6 个 QEMU 虚拟 CPU，二进制与数据库位于 `/tmp` 的 tmpfs。首次构建需要下载固定依赖。

每项先预热 5 次，再串行测量 40 个独立进程。计时从启动进程开始，到进程退出为止。预置数据库保存在同一 tmpfs。关闭模型请求，测试使用固定输入。

| 测量命令 | p50 | p95 |
| --- | ---: | ---: |
| 图探针 `version` | 2.98 ms | 4.18 ms |
| 图探针 `step`，从 SQLite 读取检查点并完成第一步 | 4.59 ms | 5.90 ms |

以下命令从仓库根目录运行。

```sh
probe_dir=$(mktemp -d /tmp/jig-phase0.XXXXXX)
go -C tools/phase0/graph build -o "$probe_dir/graph" .
go -C tools/phase0/faults build -o "$probe_dir/faults" .
go build -o "$probe_dir/measure" ./tools/measure
"$probe_dir/graph" verify
"$probe_dir/faults"
"$probe_dir/graph" prepare-bench --db "$probe_dir/bench.db" --prefix sample --count 45 --steps 2
"$probe_dir/measure" -- "$probe_dir/graph" version 2>"$probe_dir/bench.stderr"
"$probe_dir/measure" -- "$probe_dir/graph" step --db "$probe_dir/bench.db" --session 'sample-{sample}' 2>>"$probe_dir/bench.stderr"
```

Eino 0.9.23 依赖 Sonic 1.15.0。实际构建报告 `sonic.APIKind=0`，默认检查点序列化走 Go 标准库 JSON。库初始化的回退诊断写入 stderr。更换序列化实现或升级图运行时后，需要复测已持久化的检查点。[Eino 检查点文档](https://www.cloudwego.io/docs/eino/core_modules/chain_and_graph_orchestration/checkpoint_interrupt/)

真实模型无需参与流程与持久化探针。当前环境无已配置的模型凭据，真实工具调用和特化子 Agent 冒烟由阶段 3 补验。
