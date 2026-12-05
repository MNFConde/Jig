---
type: verification
status: active
summary: "阶段 8 覆盖率基线与验收记录"
updated: 2026-12-06
---

# 阶段 8 验证

## 起点覆盖率

在实现 8.2 之前、提交 `798e21c` 上执行 `make check-coverage`，Linux x86_64（Debian 内核 6.12.118）、Go 1.27.4 linux/amd64，结果通过，整体 Go 语句覆盖率 **72.5%**。该口径包括 Makefile 列出的业务包，不包括另行构建的 CLI 子进程。阶段终点须在相同 Linux 环境及命令下至少达到 **74.5%**，并记录结果。首次沙箱内运行因 Go 构建缓存只读失败；授权沙箱外重跑通过。

后续功能和三平台真实终端验收尚未执行；不得以本基线代替阶段验收。


## 8-B：统一配置与数据库迁移

Linux x86_64、Go 1.27.4：`make check-go` 通过；另运行 `go test ./config ./cmd/jig ./session ./core ./web` 的相关测试。`GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./...` 和 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./...` 通过，交叉构建不代替原生测试。

配置测试覆盖显式参数与环境优先级、无效值和凭据不泄露、错误时不创建数据库、远程工作目录及服务端默认值。数据库测试覆盖旧库单独存在、新旧库冲突、同一文件身份、显式旧路径和不可用路径提示。`jig migrate-db SOURCE DESTINATION` 使用 SQLite `VACUUM INTO` 创建一致快照并以不覆盖方式发布；测试覆盖 WAL 已提交数据、目标存在、无效源的失败清理，以及旧版暂停会话的版本绑定与后续恢复。动作结果复用测试在迁移后恢复，确认已完成的外部动作不重复执行。迁移前必须停止所有使用源库的 Jig 进程；迁移保留源库。

模型运行配置的默认工作流绑定属于 8-C/8-E，配置引导和真实模型验收尚未执行。三平台原生发布包、真实终端与阶段覆盖率终测仍由 8-F 验收；跨平台构建不证明这些场景通过。
