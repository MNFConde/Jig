---
type: verification
status: active
summary: "阶段 8 覆盖率基线与验收记录"
updated: 2026-12-13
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


## 8-F 验收口径（2026-12-06 调整）

以三平台原生候选发布包、PTY/ConPTY 和可复现自动化场景覆盖首次启动、模型环境复用或配置、离线演示、直接任务与恢复，并结合核心测试验证缺失凭据、不可写目录、旧库迁移及并发发布；阶段覆盖率须至少 74.5%，最终提交的原生矩阵及独立审查仍须通过。真实终端人工抽查和真实模型服务验收调整为[阶段 9 后事项](../../todo.todo)，不能宣称已通过；下面历史记录保留当时范围，后续结果以新增记录为准。

## 8-F：阶段验收进行中

2026-12-06，Linux x86_64、Debian 内核 6.12.118、Go 1.27.4。`make check-coverage` 通过，整体 **75.1%**，比阶段起点 72.5% 提高 **2.6 个百分点**，超过 74.5% 目标；口径不包括单独构建的 CLI 子进程。新测试覆盖 CLI 的工作流、消息、检查点、压缩与恢复，模型 401 后的诊断及显式重试，本地 TUI 后端持久事件订阅与恢复，以及服务和编辑器停止后的监听释放。`go test -race ./cmd/jig ./tui -run 'TestCLIServerLifecycle|TestLocalBackendSessionResumeAndSubscription' -count=1` 通过。

`go test ./tests -run TestPhase8ModelRequestProcessExitRequiresExplicitResume -count=1` 使用真实 CLI 子进程及本地模拟 OpenAI 兼容服务：在模型请求进行中强制杀死进程，另一个进程读取状态和事件时请求次数仍为 1，显式 resume 后才再次请求并继续。此前 8-E 的快照隔离、凭据失效、不可达、超时和断线测试配合该验证完成 8.10；模拟服务不代表真实模型通过。

工作区所在挂载不支持 pnpm 符号链接；在 `/tmp/jig-phase8f-check` 的源码副本使用 `corepack pnpm` 11.25.0 安装依赖，并运行 `make check PNPM='corepack pnpm'` 和 `make package PNPM='corepack pnpm'`，均通过。Linux 归档解压后的程序由 PTY 驱动：空目录选择离线演示和有效环境配置复用，均显示工作目录与模型状态且测试凭据未出现在输出或数据库；另显式发布双步骤固定响应示例，输入任务进入 paused，退出后用原会话 ID 重启并空输入继续至 completed。以上为自动化 PTY，并非人工真实终端或真实模型验收。旧库迁移、不可写路径和并发发布的自动化证据分别见 8-B、8-C。

**调整前口径下当时尚未完成**：Windows/macOS 本阶段原生发布包及真实终端验证、Linux 人工真实终端抽查、可用真实模型及凭据下的完整任务验证、独立审查和最终提交的三项 CI。以下文 8-F 验收调整及最终收尾为当前状态；人工终端和真实模型仍未验收，也不计入阶段 8 的通过条件。

### 调整后的自动化验收

阶段 8 自动化按新口径继续执行，人工真实终端和真实模型补充验收已列入阶段 9 后，不表示通过。新增 `examples/phase8-pty-e2e.py` 并接入 `Native release acceptance` 的三平台候选包：在空工作目录和可执行文件旁默认数据库条件下，以缺失凭据触发引导并选择离线演示、直接输入任务；另用本机模拟 OpenAI 兼容服务和环境配置直接开始任务、暂停、退出进程、重开原会话并继续，核对绑定版本及凭据不出现在终端和数据库。配合已有原生发布包测试、核心的不可写目录、迁移和并发初始化/发布测试覆盖其余边界。模型服务为模拟服务，不证明真实服务可用。

Linux 本机运行 `python3 -B examples/phase8-pty-e2e.py --binary <解压后的候选包>/jig` 通过；`python3 -m unittest examples/test_phase5_vt.py examples/test_phase5_conpty.py` 通过，终端适配器单元测试不代替 Windows ConPTY 原生执行。`make check-coverage` 重新测得 75.1%，较 72.5% 提高 2.6 个百分点；完整检查及 Linux 发布包测试在支持符号链接的 Linux 本地副本执行。该次提交的 Windows/macOS 新场景仍待最终原生 CI 执行，后续结果见下方收尾记录。

### 8.11 完成及阶段 8 收尾（2026-12-06）

按 8-F 调整后的自动化口径，8.11 和阶段 8 已完成。Linux x86_64、Go 1.27.4、Python 3.13.5：`make check PNPM='corepack pnpm'` 通过（源码挂载不支持 pnpm 所需的符号链接，故在 `/tmp` Linux 文件系统副本执行）；`make check-coverage` 为 **75.1%**，较 72.5% 起点提高 2.6 个百分点。另运行 `python3 -B examples/phase5-pty-e2e.py --binary /tmp/jig-phase8-review`、`python3 -B examples/phase8-pty-e2e.py --binary /tmp/jig-phase8-review` 和 `python3 -B -m unittest examples/test_phase5_vt.py examples/test_phase5_conpty.py`，均通过。

最终验收代码提交 `6f5628360b72cfda2853b43e2c96dfdb98fb1928` 的三项推送工作流全部通过：[Native core regression](https://github.com/MNFConde/Jig/actions/runs/47587809447) 的 Linux、Windows、macOS 矩阵，[Native release acceptance](https://github.com/MNFConde/Jig/actions/runs/47587809442) 的三平台原生候选包及 PTY/ConPTY 场景，以及 [Cross-system TUI acceptance](https://github.com/MNFConde/Jig/actions/runs/47587809361) 的 Linux 客体和 Windows/macOS 客户端验证。首轮 Windows 运行发现并修正了阶段 5 PTY 重试验收等待瞬时状态提示的问题，以及阶段 8 Python 数据库句柄未关闭导致临时目录无法清理的问题；最终 Windows 原生作业通过。凭据泄露检查同时扫描 SQLite 主文件及 `-wal`、`-shm`、`-journal` 等侧文件。

验收只证明模拟 OpenAI 兼容服务、自动 PTY/ConPTY 和候选包覆盖的行为。真实终端显示、中文输入、快捷键及暂停退出后的人工体验，以及使用用户实际服务和凭据完成任务、模型失效/不可达/超时后的真实恢复，仍列入[阶段 9 后补验](../../todo.todo)；不得将其描述为已通过。

## 阶段 T 联合复验

2026-12-13 起以[阶段 T 验收矩阵](phase-t.md#t17-自动验收矩阵)统一跟踪本阶段补验。配置、中文粘贴、快捷键、缩放、会话重启、断线及故障恢复均有自动回归。原生 CI、真实服务和人工抽查分别记录，历史版本的通过记录不计入新候选。使用者只复核输入法组合、字体配色、键盘舒适度和系统授权弹窗，见[共用记录](phase-t.md#人工抽查)。
