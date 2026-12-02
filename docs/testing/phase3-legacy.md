---
type: verification
status: active
summary: "由阶段 2 CLI 建立的阶段 3 旧会话基线与重建方法"
updated: 2026-12-02
---

# 阶段 3.1 · 阶段 2 暂停会话

## 基线

使用阶段 2 CLI 提交 `b7b77048ed6abce7c3a058fdd4242fb5114d8e66`（`feat: add checkpointed workflow CLI`）生成。该提交的 CLI 版本输出为 `jig version 0.0.0-dev`；验收环境为 Linux amd64、Go `go1.27.4`。阶段 2 示例工作流 `examples/two-step.json` 的发布版本为 `sha256:9580828396007ea7cfee27fb1e14743c6e47ffd0907eaa35a451acdd7307c54a`。

数据库和命令工作目录都放在 Linux 原生 `/tmp`，没有把二进制或数据库写进仓库。以下从仓库根目录执行的命令重建一份等价会话；会话 ID、检查点 ID 和临时目录名由程序生成，不作为固定值。需要恢复完全相同的会话时，保留生成的整个临时目录（尤其是 `state.db`、`jig` 和 `workdir/`）；需要重新生成时，删除该目录并重新执行。

```sh
set -eu
root=$(mktemp -d /tmp/jig-phase3-legacy.XXXXXX)
git archive b7b77048ed6abce7c3a058fdd4242fb5114d8e66 | tar -x -C "$root"
(cd "$root" && go build -o "$root/jig" ./cmd/jig)
mkdir -p "$root/workdir"
db="$root/state.db"
jig="$root/jig"
"$jig" --version
"$jig" --db "$db" workflow publish "$root/examples/two-step.json"
"$jig" --db "$db" session create --workdir "$root/workdir" > "$root/session.json"
id=$(jq -er .session_id "$root/session.json")
"$jig" --db "$db" session add --session "$id" --revision 0 --text 'Prepare a small verified change'
"$jig" --db "$db" session step --session "$id" --revision 1
"$jig" --db "$db" session status --session "$id"
"$jig" --db "$db" session events --session "$id" --format jsonl > "$root/events.jsonl"
cat "$root/workdir/checks.log"
```

## 实际结果与剩余动作

2026-12-02 在 `/tmp/jig-phase3-legacy.tCoGRG` 执行上述流程。CLI 返回 `jig version 0.0.0-dev`；会话 `9e3ae8b66b4a845f057e7315e57b3635` 在 revision `2` 状态为 `paused`，checkpoint 为 `102ea308b471011d899cc10f947b52c9`，仍绑定上述工作流版本。状态查询与推进结果一致。事件流含 12 条持久事件和 1 行查询结果，包含完整的第一步路径：`First change` 的 explore、execute、command、review、record、progress 和 `step_end`。

暂停时已完成 1/2 个计划步骤。`workdir/checks.log` 含一行 `verified`，第一步的命令结果为退出码 0、stdout `1`。剩余计划步骤为 `Second change`，预期再运行一次配置中的命令（`checks.log` 总计应为 2 行）；阶段 3.8 用新 CLI 从 revision 2 恢复并核对版本和副作用。这里不预先恢复，以保留旧会话起点。

构建和执行时 Sonic 因 Go 1.27.4 超出其支持版本范围发出兼容性警告，并回退到 `encoding/json`；CLI 构建与会话生成均成功。验证产物仅在临时目录，仓库中不保留生成的二进制、数据库、事件或工作目录。
