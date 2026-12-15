---
type: verification
status: active
summary: "双进程强杀、平台回退、上游补丁重放及真实任务"
updated: 2026-12-15
---

# 阶段 15 故障和升级验收

## Linux 故障注入

按[阶段 11](phase11.md)构建，运行 `python3 -Bu tools/crushprobe/fault_smoke.py bin/crush-text bin/jig-host`。两个独立临时目录各跑一次，模型在第一步 review 屏障等待。已替换 calc.py，磁盘检查记录为 RED、GREEN。分别 SIGKILL 工作流宿主或 Crush 后重启被杀进程，重发原始启动请求仍返回同一会话。若检查点处于 ready，显式 resume 后核对未决动作。

固定版本及候选版本均保留原检查点，仅 agent:1:review 待确认。无授权恢复返回 409，重复提交同一显式重试只增加一次 review。随后进入新暂停检查点，work 调用一次、文件身份不变、检查记录仍为两行。丢失完成事件另由 TestVerifyCompletionTreatsStreamDisconnectAsUnconfirmed 和 TestInspectDoesNotConfirmUncorrelatedAnswers 覆盖。写入后记账失败由 TestEditUnknownAfterRename 覆盖。双终端并发沿用[阶段 13](phase13.md)。

## 上游升级试验

在带 tmux 和 Python 3.13 的 Linux 上运行。REPO 为含固定提交的 Crush 克隆，需有 upstream 远端。试合并和试放补丁仅在自动清理的副本中提交。原有锁文件、fork 与默认发布入口不变。

~~~sh
source tools/crush/lock.env
candidate=01c54f5b1f56127850d00e9428bddd0e080e174d
bash tools/crush/test_upgrade.sh
bash tools/crush/upgrade.sh "$REPO" "$CRUSH_UPSTREAM_SHA" "$CRUSH_FORK_SHA" "$candidate" -- bash "$PWD/tools/crush/replay.sh"
~~~

候选比固定提交多 14 个提交。两份补丁无冲突，改动既有文件 5/10、增删合计 49/500 行，另有 8 个新增文件。浅克隆只在 FETCH_HEAD 留有候选时，试合并曾误报祖先不匹配。新增用例复现后改为按候选 SHA 从本地源补取缺失对象，仍校验祖先关系。复跑包含 UI、权限、提问、传输、服务、模拟编码、原生五命令及故障注入。

真实模型另用同一候选源码和补丁构建，按[阶段 12](phase12.md)运行 coding_smoke.py 加 --codex。只发送隔离的合成任务。第一步暂停时输入/输出为 132496/234，重启后最终为 221605/352，未知尝试为零。15 次节点请求、21 条连续事件、RED GREEN GREEN GREEN，第二步文件身份不变。此项独立于阶段 16 的供应商验收。

## 平台与覆盖率

[三平台证据](phase15-platform.md)区分默认发布包和试点宿主。安装包验收在升级前制作 SQLite 备份，候选完成第二步后换回旧二进制并恢复备份。只读检查暂停版本与修订 2，磁盘副作用保持两次。禁止在已前进的工作区直接重放旧检查点。

干净 Linux 副本运行 README 的 make check、check-coverage 和 check-branch-coverage。阶段 13 到本轮语句 83.3% → 83.3%，分支 73.1% → 73.1%（3559/4866）。统计不含注入 Crush 的界面和 Python 进程脚本。Linux 本地候选包安装、升级和回退通过。
