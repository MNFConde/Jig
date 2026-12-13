---
type: verification
status: active
summary: "阶段 10 Crush fork 固定版本、补丁预算、上游试并与回退步骤"
updated: 2026-12-14
---

# Crush fork 固定与升级验收

## 当前基线

截至 2026-12-14，GitHub 仓库 `MNFConde/crush` 的默认分支是 `main`，父仓库为 `charmbracelet/crush`。检查时两个仓库的 `main` 都指向 `46995314c5553e96f72e73a48e8d2ab1cc8feb34`。阶段 10 以这个正式 fork 作为隔离试点。

[固定版本配置](../../tools/crush/lock.env)记录 fork URL、上游 URL、各自完整 SHA 和构建包。当前 fork SHA 与上游基线 SHA 相同，所以尚无集成补丁。Crush 源码不复制进 Jig 仓库。构建脚本在临时 checkout 中按 SHA 构建，产物单独写入指定路径。

版本号各自维护：

- 上游版本由选定的上游提交 SHA 表示。
- fork 集成版本由 `CRUSH_FORK_SHA` 表示。上游代码和 Jig 集成补丁须保留可追溯的提交关系，不改写上游提交。
- Jig 版本由 Jig 仓库自己的提交和发布记录表示，不用 Crush SHA 代替。

## 许可与试点范围

对固定提交执行 `git show 46995314c5553e96f72e73a48e8d2ab1cc8feb34:LICENSE.md`，文件标示 `FSL-1.1-MIT`，许可方标为 Charmbracelet, Inc. 条文列出内部使用与访问等允许目的，也定义了 `Competing Use` 限制。再分发副本、修改版或衍生作品时，须附许可文本或链接并保留版权声明。文件还写明第二周年起可适用其授予的未来 MIT 许可，具体日期取决于各版本的提供日期。

`MNFConde/crush` 是公开 fork，保留上游许可文件和版权声明。该许可不授予商标、商号、服务标志或产品名称的使用权，许可详情展示和说明软件来源除外。本阶段在内部隔离环境试用，Jig 发布物不附带 Crush 源码或二进制，也不由 Jig 发布 Crush 安装包。此处记录固定版本许可文件中的条款和本项目当前的操作边界，不构成发行场景的法律判断。任何把 Crush 与 Jig 一起打包或分发的计划，都须另行核对对应版本的许可义务和目标用途。

## 补丁预算

阶段 10 试点限制为已有文件最多 10 个，已有文件的增删行合计最多 500 行。新增文件单独列出，不计入这两个已有文件指标。数据库文件、数据库格式和数据迁移不在本阶段补丁范围内，也不复制 Crush 的 Agent 实现。

检查器将重命名拆作旧文件删除和新文件增加。被删除的旧文件仍算已有文件，删除行计入行数。任何二进制差异都无法按行准确核算，检查器会拒绝通过。超出预算或出现二进制变更时，停止试点并重新评估方案，不通过忽略文件或改名来规避门槛。

检查器命令如下。

```sh
python3 tools/crush/budget.py /path/to/Crush BASE_SHA HEAD_SHA
```

也可用 `--json` 获取供自动化读取的结果。报告列出已有文件数、已有文件增删行、新增文件和二进制文件。

## 固定构建与回归

脚本在临时目录配置 `origin` 和 `upstream`，分别验证固定提交存在，并要求上游基线是 fork 提交的祖先。构建成功后才替换目标产物。在线构建可从配置的远端获取锁定提交：

```sh
bash tools/crush/build.sh --output tmp/crush-build/crush
```

离线构建必须提供本地 Git 仓库，并且其中已有两个锁定提交及所需 Go 依赖：

```sh
bash tools/crush/build.sh --source /path/to/Crush --offline --output tmp/crush-build/crush
```

运行不访问正式上游的脚本回归：

```sh
bash tools/crush/test-build.sh
bash tools/crush/test_upgrade.sh
python3 -m unittest tools/crush/test_budget.py -v
```

这些测试覆盖临时仓库中的固定版本构建、安全保留旧产物、上游试合并不改动工作目录、冲突报告和预算计算。测试夹具通过不能替代对固定 Crush SHA 的真实编译与阶段 10 后续集成验收。实际命令、环境和结果应另行记录。

## 上游升级流程

先确认上游候选提交 SHA，并确保它与 fork 当前提交都从同一记录的上游基线派生。把候选提交准备在本地仓库，或配置名为 `upstream` 的远端并抓取提交。再在隔离克隆中试合并、核预算并执行指定回归命令：

```sh
bash tools/crush/upgrade.sh /path/to/Crush BASE_SHA FORK_HEAD_SHA UPSTREAM_CANDIDATE_SHA -- go test ./...
```

`BASE_SHA` 是当前 fork 分支和上游候选共同包含的上游提交，`FORK_HEAD_SHA` 是待试合并的 fork 提交。命令只在临时克隆中合并，不会更新原仓库分支。合并冲突会列出未合并文件并退出。预算失败或回归失败也不会自动推广试合并结果。

遇到冲突时，先检查是否只涉及预期的命令、状态或生命周期接缝。若冲突触及 Agent、数据库、持久化格式或权限边界，或者修复后超过补丁预算，暂停升级并重新评估架构，不强行合并。可在单独的升级分支上人工解决接缝冲突，随后重新运行预算检查和完整回归。只有验证通过后，才将上游提交合并到 fork，保留上游提交与集成提交的历史，并更新 `lock.env` 中的上游候选 SHA 和 fork 集成 SHA。Jig 的版本仍单独发布。

## 回退

每次更新锁文件前保留上一组已验证的 SHA 和构建产物。升级试合并脚本不会修改生产分支或 Jig 的锁文件。构建失败时，原目标产物保持不变。若新版本构建成功但集成验收失败，将两个锁定 SHA 恢复为上一组记录，再构建并切回旧的 Crush 产物。同时保留失败候选、冲突文件和回归诊断，供后续修复。

回退依据应同时记录 Crush fork SHA、上游基线 SHA、Jig 提交及对应产物位置，避免只按 Jig 版本猜测 Crush 版本。宿主与运行期的跨版本恢复契约属于后续阶段，不能由此构建回退流程替代。

## 当前验收边界

2026-12-14 已用锁定 SHA 完成在线和离线构建，并通过 `go test ./internal/server`。以上游基线 `229c5d2` 向相邻提交 `46995314` 试合并，无冲突，补丁预算检查通过。以上结果完成阶段 10 的 fork、固定构建、预算和升级演练范围。

当前记录不代表 Crush 与 Jig 宿主已经集成。真实供应商任务与恢复、跨平台运行期权限，以及人工体验仍由后续阶段验收。任何与 Jig 一起打包或分发 Crush 的工作也不在当前许可结论内。
