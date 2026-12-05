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

模型运行配置的默认工作流绑定在 8-C 实现；配置引导和真实模型验收尚未执行。三平台原生发布包、真实终端与阶段覆盖率终测仍由 8-F 验收；跨平台构建不证明这些场景通过。


## 8-C：默认工作流与版本绑定

核心内置 v2 规划、拆分、只读调查和审查流程；首次创建在同一 SQLite 事务中校验后条件初始化并创建会话，自定义发布不会被初始化覆盖。`jig workflow default`、`active`、`restore-default` 分别查看内置定义、活跃定义和显式发布内置定义。默认定义会在新会话绑定模型配置时生成独立快照，活跃定义不变；自定义工作流不受运行模型配置覆盖。模型地址拒绝用户信息、查询和片段。

`go test -race ./core ./session ./config` 通过；专项测试覆盖并发初始化与自定义发布、模型变更后的旧会话隔离、重开数据库读取及恢复默认；CLI 测试覆盖三个命令。`make check-go` 通过（Go 格式、vet 和全仓测试）。尚未完成 TUI 对无模型固定响应的显式演示选择与清晰标识，8.5 暂不勾选，交由 8-D 完成；真实模型与终端验收仍属后续组。


## 8-D：TUI 启动与模型选择

本地新会话在模型配置缺失或无效时进入引导；有效环境配置直接复用。表单使用共享配置校验，只接受凭据环境变量名；选择离线演示后固定响应明确标记。自定义或远程新会话实际绑定固定响应时，在追加或推进前还须输入 `/demo`；选离线后若自定义工作流实际绑定真实模型，必须输入 `/model` 才可使用该模型；旧会话直接恢复。界面显示绑定的模型和工作目录，远程未返回目录时显示未知。打开已有本地会话但未选择新模型时，`/new` 提示重新启动以配置。

Linux x86_64、Go 1.27.4：`go test ./tui ./cmd/jig ./tests -run 'TestSetup|TestModelSetup|TestSessionShows|TestNewFixed|TestProductionPackageDependencies'` 覆盖明确选择、缺失凭据与修正、地址检查、目录及固定响应保护和包依赖；`make check-go` 通过。本机 PTY 驱动构建后的 CLI：空目录选择离线演示、配置有效环境变量直接进入模型会话，均显示目录与模型状态；检查终端输出和 SQLite 文件未包含测试凭据。以上不证明真实模型服务可达，也不代替阶段 8-F 的三平台原生发布包、真实终端和覆盖率验收。模型不可达、会话快照变更及重试的完整场景仍由 8-E/8-F 验收。

## 8-E：任务输入、恢复与故障验证

本地 TUI 在 ready 会话输入任务后，只有追加成功才以返回的 revision 推进一步；暂停时空输入 Enter 继续。失败或待确认时自动查询诊断及允许的恢复操作；本地 `/sessions` 显示最近创建的 20 个会话，可用 `/switch ID` 续用。远程后端没有会话列表接口，仍须自行提供 ID；完整远程发现尚未实现。

Linux x86_64、Go 1.27.4：`make check-go` 通过；`go test ./tui ./core -run 'TestAdvanceConnectionLossRefreshesWithoutResending|TestTaskAppendConnectionLossDoesNotResendOrAdvance|TestModelCredentialFailureRequiresExplicitRetry|TestModelHTTPTimeoutPersistsFailureThenRetryReusesPlan|TestDefaultWorkflowInitializationAndModelBinding' -count=1` 通过。新增测试还覆盖重开数据库列出会话、暂停继续、自动显示失败诊断、不可达模型及取消模型请求不产生完成状态。模型服务使用本地 HTTP 模拟：401 后修正凭据，必须显式重试；追加和推进响应断线均只刷新状态，没有重发。既有超时测试核对显式重试及模型调用次数；快照测试核对新旧会话绑定不同配置。

真实模型、真实终端中的退出/重启及三平台原生行为尚未验证；远程会话发现尚未实现。8.9 的本地日常交互已实现；8.10 的真实进程退出恢复尚未验证，保持未完成，不能以局部测试代替完整验收。
