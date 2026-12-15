---
type: verification
status: active
summary: "配置发布、宿主版本绑定和旧历史恢复"
updated: 2026-12-15
---

# 阶段 14 兼容验收

## 发布与路由

沿用[网页编辑器](phase6.md)校验、发布和导出 JSON。浏览器发布目标是所连接的 Jig 服务。给独立宿主部署时，将已审核的 JSON 交给 `jig-host -workflow`，停机后按原工作区和状态目录重启。宿主重新校验并发布，旧会话按快照恢复，每次推进仍受当前命令授权限制。启动请求使用新版本号，旧请求重发只返回原会话。

工作流只描述节点和任务。独立宿主拒绝内嵌 model、simulation 和未授权命令。提供商和密钥在可信 Crush 环境配置。原入口保留原有模型配置和凭据库，远程客户端不传本机密钥，由服务端取用其凭据。勿把密钥写进提示、命令、导出的 JSON 或工作区文件。远程 TUI 连原 Jig 服务，独立宿主沿用私有本地连接。

备份前停止推进、记录未决动作并关闭宿主及数据库连接。保留原工作区身份，在私有目录完整备份数据库和仍存在的 SQLite 辅助文件。恢复到空的 0700 状态目录，沿用原宿主及相同审批和编辑策略，重建套接字和令牌。先查状态并核对磁盘，数据库回退不会撤销外部写入。旧 CLI 使用原库，新宿主库禁止用旧 CLI 接管。

## Linux 复跑

- 按[阶段 6](phase6.md)运行 Chromium。无效图被拒绝，有效流程发布后新旧会话版本分离，编辑器关闭后后端仍可用。
- `bash examples/run-phase3-legacy-compat.sh` 从阶段 2 提交生成暂停库，换用当前 CLI 发布新版本并恢复旧快照。已发布命令的 checks.log 最终恰好两行。
- `go test -count=1 ./host ./core ./session ./web ./workflow`。TestRestoredHostKeepsPublishedVersion 在 v1 暂停后冷备恢复，旧入口拒开，发布 v2 后验证旧请求去重、过期版本拒绝及两个版本分别完成。TestCompressionRoundTripRemapsSourcesAcrossForkAndAppendedMessages 和 TestRewindPreservesEventsAndDoesNotReplayLaterMessages 核对历史来源与回退。TestCredentialValueStaysOutOfSnapshotsDatabaseAndFailureArtifacts 和 TestModelDiscoveryBoundaries 核对凭据边界。
