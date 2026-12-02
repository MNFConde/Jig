---
type: verification
status: active
summary: "阶段 2 的短进程 CLI 验收和性能预算"
updated: 2026-12-02
---

# 阶段 2 · CLI 验收

从空数据库发布[两步骤工作流](../../examples/two-step.json)，追加输入后用两个独立进程推进。第一个进程暂停在步骤 1 结束处。另一个从相同会话和已提交检查点继续，完成步骤 2 并收尾。测试核对阶段事件、事件续查游标、快照版本和文件中的命令执行记录。发布新配置后，旧会话仍使用原提示词。

进程验收还覆盖非零退出、同修订冲突及 `SIGKILL` 后的待确认状态。已落库的动作结果由恢复路径复用。用 `make check-go` 复跑。

## 性能预算

与[阶段 0](phase0.md)使用相同的 Linux amd64 环境。二进制及数据库位于 `/tmp` 的 tmpfs。每项预热 5 次，串行测量 40 个独立进程。单步使用固定响应 Agent，包含 SQLite 读写和一次 `/usr/bin/true` 调用。命令本身的执行时长和模型网络时延会影响真实工作流的耗时。

| 项目 | p50 | p95 | 同条件 p95 预算 |
| --- | ---: | ---: | ---: |
| `jig --version` | 4.47 ms | 8.34 ms | 20 ms |
| `jig session step` 完成第一个计划步骤 | 7.77 ms | 12.07 ms | 50 ms |

以下命令从仓库根目录运行。用 `jq` 生成固定测试配置并读取新建会话 ID。每个样本使用一份独立数据库，以相同初始检查点运行。

```sh
work=$(mktemp -d /tmp/jig-cli-baseline.XXXXXX)
go build -o "$work/jig" ./cmd/jig
go build -o "$work/measure" ./tools/measure
jq '(.nodes[] | select(.kind == "command") | .argv) = ["/usr/bin/true"]' \
  examples/two-step.json > "$work/workflow.json"
"$work/jig" --db "$work/seed.db" workflow publish "$work/workflow.json" 2>"$work/bench.stderr"
id=$("$work/jig" --db "$work/seed.db" session create --workdir "$work" \
  2>>"$work/bench.stderr" | jq -er .session_id)
for i in $(seq 1 45); do cp "$work/seed.db" "$work/step-$i.db"; done
"$work/measure" -- "$work/jig" --version 2>>"$work/bench.stderr"
"$work/measure" -- "$work/jig" --db "$work/step-{sample}.db" \
  session step --session "$id" --revision 0 2>>"$work/bench.stderr"
```
