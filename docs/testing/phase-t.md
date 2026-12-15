---
type: verification
status: active
summary: "阶段 T 的范围、基线、自动化证据和待验项目"
updated: 2026-12-15
---

# 阶段 T 验证

## 起点和流程对照

起点为 `3110c8d`。在 Linux 原生文件系统上解出 Git 快照，设置 `GOFLAGS=-buildvcs=false`，用同一 Go 工具链和八个业务包对照。命令字数和粘贴长度不计，下表计按键或提交动作。服务响应后的等待不计按键。

| 场景 | 起点 | 阶段 T 的预期行为与验证入口 |
| --- | --- | --- |
| 本地首次配置 | r 加四次 Enter，需要提前准备环境变量或无鉴权 | 原路径保留。临时 Key 增加 Ctrl+K 和 1，掩码输入后 Enter，超时栏 Enter 确认。Ctrl+T 可另选模型 |
| 提交任务、暂停和恢复 | 提交一次，重启后显式继续 | 维持显式推进，检查会话 ID、revision 和已提交历史 |
| 切换会话 | /find 提交后 Enter 打开，原主输入框共用 | 保持两步，按 ID 恢复草稿、光标。空搜索结果与后端读取错误分别提示 |
| 编辑工作流 | 载入、修改、校验和发布各一次 | 四次操作保持，发布响应丢失时核对活跃版本，保留未保存草稿 |
| 断线恢复 | 重连后按持久游标续传 | 维持自动续读，写入结果未知时显式核对，禁止自动重放 |

## 组件和测试边界

原根模型同时保存设置读写代次、会话列表、工作流草稿、输入框、弹窗焦点和历史滚动。设置读取经 RuntimeSettingsBackend，写入仅由本地 RuntimeModelBackend 提供。设置页接收带代次的结果，关闭弹窗撤销读取归属，已有写请求由原会话和请求 ID 核对。会话列表负责分页和选择，工作流组件持有草稿与校验状态，历史区根据滚动位置决定是否追随新输出。根模型仍装配组件、调度异步命令和切换焦点。

- `go test ./tui ./core ./cmd/jig` 检查组件、凭据、HTTP 与本地修订冲突、旧服务、编辑器子进程握手及失败路径。凭据库测试使用 go-keyring 的内存提供方，模型发现用本地模拟端点。
- `python3 examples/phase9-pty-e2e.py --binary bin/jig` 在原生 PTY 或 ConPTY 上验证。Linux 需先构建 web/dist 并放在程序目录或其上一级。使用模拟 Key，检查输出、数据库及日志，禁止用真实凭据录制测试。
- [阶段 8](phase8.md) 和 [阶段 9](phase9.md) 的人工复核统一安排在阶段 16 切换前，与真实供应商验证一同跟踪。代理操作 PTY 不计为人工抽查。

## 2026-12-13 Linux 验收

代码与测试对应 `9ecc541`。在 Linux 文件系统副本逐文件核对 SHA-256。Go 1.27.4，基线用同一版分支工具指定 `--root` 指向 `3110c8d` 的源码副本。TUI 语句覆盖率单独用包内测试统计，不混用跨包 profile 的结果。

| 指标 | 起点 | 本次 |
| --- | ---: | ---: |
| 八组业务包语句 | 78.9% | 82.5% |
| TUI 包内语句 | 79.1% | 85.9% |
| 业务包分支结果 | 2692/3934（68.4%） | 3026/4201（72.0%） |
| TUI 分支结果 | 937/1307（71.7%） | 1194/1522（78.4%） |

```sh
export GOFLAGS=-buildvcs=false
corepack pnpm@11.25.0 --dir web install --frozen-lockfile
make check PNPM='corepack pnpm@11.25.0'
make check-coverage
go test -count=1 -cover ./tui
make check-branch-coverage
go test -race ./tui ./web ./core ./session
go build -o bin/jig ./cmd/jig
for phase in 5 8 9; do
  python3 "examples/phase${phase}-pty-e2e.py" --binary bin/jig
done
```

以上检查通过。Linux PTY 覆盖本地和远程流程、模拟模型发现与掩码 Key、数据库及日志检查、50×10 中文补全、命令面板取消、会话重启、工作流发布、断线续读以及网页编辑器关闭后的草稿保留。失败记录包含步骤说明、界面标记与遮盖后的布局。组件测试另验证移除 /latest 后候选、帮助、分发同步消失，原有 /run 仍能发起请求。

语句与分支的统计对象为 Makefile 的 BUSINESS_PACKAGE_PATTERNS 及对应子包。分支工具通过 Go overlay 插桩，不修改源码。按 if 真/假、switch 与类型 switch 的各分支及无匹配路径、select 各分支计数。多个值共用一个 case 只计一个结果。不统计循环条件、布尔短路、另行构建的 CLI 进程；已有 TestMain 的包及提前退出未写回的计数存在限制。异步调度会造成小幅波动。查看未命中行可在 Makefile 的分支命令后追加 `--show-uncovered`。剩余缺口包括平台相关入口、编辑器启动超时、工作流文件系统异常及会话存储故障路径，本次没有注入全部操作系统级错误。

## 视觉回归与剩余验收

核心 CI 的三平台 Go 测试会运行五个视觉用例。固定终端尺寸、色彩模式和内容，按 JSON 逐行比较文字、留白及 ANSI 样式。设计变更后先检查测试报告的首处差异，确认无越界、焦点丢失或误截断，再执行 `UPDATE_TUI_GOLDENS=1 go test ./tui -run '^TestTUIVisualRegressionBaselines$' -count=1`。审阅 `git diff -- tui/testdata`，去掉更新变量后复跑测试。CI 不自动更新快照。

## T.17 自动验收矩阵

验收候选为 `0dd2ba4`。表中“核心”指 [Native core regression](../../.github/workflows/core.yml)，“终端”指 [Native release acceptance](../../.github/workflows/release-acceptance.yml)。两者均在 push、pull_request 和手动触发时运行 Linux amd64、Windows amd64、macOS arm64 原生矩阵。下表列出用例或脚本完成标记。三平台指配置范围，本次本地结果只覆盖 Linux。

| 验收项 | 自动证据 | 平台及限制 |
| --- | --- | --- |
| T.1 基线 | 本文起点、按键对照和两次覆盖率表 | Linux 同口径，主观体验另记 |
| T.2 契约 | `TestLocalKeyNeverAppearsInSnapshotOrRemoteSettings`、`TestSettingsViewDistinguishesUnreadLoadingFailureAndOldRemote` | 核心三平台，含旧服务 |
| T.3 核心独立 | `TestCoreDoesNotImportTerminalUI` 检查传递依赖，`TestLocalAndHTTPAppendStateAndConflictContractMatch` 对照冲突、无效输入及提交后状态 | 核心三平台 |
| T.4 状态边界 | `TestComponentOperationsStayWithinTheirOwnedState` 经根模型路由，比较独立构造的状态 | 核心三平台，覆盖指定消息，Go 同包仍允许直接访问 |
| T.5 请求归属 | `TestOldRefreshCannotOverwriteSwitchedSession`、`TestRecoveryUnknownWriteNeedsEventsAndCurrentDiagnosis` | 核心三平台 |
| T.6 注册与移除 | `TestRegisteringAndRemovingCommandKeepsSharedSubscription`、`TestFooterTracksRegisteredShortcuts` | 核心三平台，临时命令共用会话订阅，新增和删除都不得重订阅 |
| T.7 输入 | `TestDoubleEnterWhilePausedIssuesOneWrite`、`TestCredentialPasteIsOwnedByOneField` | 核心三平台，延后交付回执 |
| T.8 集成与故障 | `TestCredentialValueStaysOutOfSnapshotsDatabaseAndFailureArtifacts`、`TestModelCredentialFailureRequiresExplicitRetry`、`TestModelHTTPTimeoutPersistsFailureThenRetryReusesPlan` | 脱敏检查三平台，完整核心故障集 Linux |
| T.9 终端 | `5/local`、`5/reconnect`、`5/retry`，以及下列阶段 8、9 场景 | 三平台 PTY 或 ConPTY |
| T.10 视觉 | `TestTUIVisualRegressionBaselines` 的五份快照 | 核心三平台，ANSI 和纯文本 |
| T.11 布局 | `TestRepeatedResizeKeepsWideDraftFocusedAndWithinTerminal`、`TestSetupDialogKeepsSelectedCJKModelWithinNarrowViewport` | 核心三平台，含 50×10 |
| T.12 凭据 | `TestLocalCredentialIsolation`、`TestSetupCredentialStorageFailureKeepsFormOpenForTemporaryUse`、`TestNativeCredentialStoreOptIn` | 核心三平台，模拟锁定和写失败，原生单独跑 |
| T.13 引导与设置 | `9/masked`、`9/first-start`、`9/switch`、`TestSetupConnectListsModelsPreservesManualCorrectionAndDropsStaleResults` | 三平台模拟服务，真实服务按需运行 |
| T.14 命令面板 | `TestCommandPaletteKeepsSelectionFocusAndInputVisibleAcrossResizes`、`TestCommandPaletteFilterCancelSelectionAndLatest` | 核心三平台 |
| T.15 会话与历史 | `TestSessionInputDraftsAreIsolatedBySession`、`TestHistoryViewportPageKeysScrollAndReturnToLatest`、`TestSessionSearchExhaustionFailureAndRecovery` | 核心三平台 |
| T.16 输出和恢复 | `9/demo`、`TestObserverRetiresOutputOnceInEitherOrder`、`TestRefreshHTTPFailurePausesUntilStatus` | 三平台，核对请求次数与持久游标 |
| 阶段 8 补验 | `8/offline` 和 `8/restart` 检查空目录启动、任务、暂停、重启、版本与凭据 | 终端三平台，真实服务范围见下文 |
| 9.10 | `9/local`、`9/remote` 验证历史、工作流发布、断线和版本隔离，`9/editor` 验证关闭和草稿保留 | 终端三平台，网页编辑器仅 Linux 包含 |
| 9.11 | 本文、用户手册、`make check`、覆盖率 | 文档与 Linux 检查已完成 |

### Linux 复验结果

2026-12-13，Linux x86_64，Go 1.27.4。对照上一轮阶段 T，按本文相同口径复跑 `make check`、`make check-coverage`、`make check-branch-coverage`、`go test -count=1 -cover ./tui` 和 `go test -race ./tui ./web ./core ./session`，全部通过。用 SHA-256 核对临时副本的 Go、网页和构建输入与候选一致。未覆盖范围沿用上文，另有平台相关的原生凭据访问不计入默认覆盖率。

| 指标 | 上一轮 | 本次 |
| --- | ---: | ---: |
| 业务包语句 | 82.5% | 82.7% |
| TUI 包内语句 | 85.9% | 86.4% |
| 业务包分支 | 72.0% | 3036/4203（72.2%） |
| TUI 分支 | 78.4% | 1204/1524（79.0%） |

`3182c8a` 修复移除或重绑命令面板后页脚仍显示 Ctrl+P 的问题。首次从提交归档复跑时阶段 9 在首次对话等待处失败，脱敏布局仍有设置弹窗。`0dd2ba4` 增加背景标题误判的回归用例，打开后检查弹窗内的模型行，关闭后同时等待目标页面可见与弹窗消失。该修正只改变 Python 验收脚本及测试，沿用同一候选归档内的程序，SHA-256 为 `a7a07c64f5bd6688796304c037be1a92abe9c65ef008d76ba0f8cc25aeed3a11`。

最终复跑通过 11 项 Python 单元测试、全部 12 个 Linux 候选包终端场景和隔离的原生凭据库测试。

2026-12-14 复核 GitHub Actions，最近通过的同一提交为 `71916e9`，见[核心回归](https://github.com/MNFConde/Jig/actions/runs/49019967200)、[原生发布验收](https://github.com/MNFConde/Jig/actions/runs/49019967196)和[跨系统 TUI](https://github.com/MNFConde/Jig/actions/runs/49019967177)。该提交早于阶段 T，之后 TUI、终端验收脚本及两条原生工作流均有变更。

按 `0dd2ba4` 完整提交查询 GitHub Actions 返回空列表，尚无该候选的运行链接。提交仅保存在本地。后续在[核心工作流](https://github.com/MNFConde/Jig/actions/workflows/core.yml)和[原生候选包工作流](https://github.com/MNFConde/Jig/actions/workflows/release-acceptance.yml)按同一 SHA 核对三个平台，再登记各运行链接。未运行真实供应商请求，未验证 Windows、macOS 的原生凭据库或终端结果。

### 复跑与证据

在独立目录解压候选包，保留 Linux 包内的 `web/dist`。Windows 安装 `tools/release/requirements-windows.txt` 并将程序名改为 `jig.exe`。每次选择新的报告目录。

```sh
python3 -B -m unittest examples/test_terminal_gate.py examples/test_phase5_vt.py examples/test_phase5_conpty.py
python3 -B examples/terminal_gate.py --binary candidate/jig --reports terminal-reports
bash tools/release/native-credentials.sh
```

终端脚本按可见状态推进，每阶段限时 300 秒，逐项核对顺序和完成标记。必测场景缺失、重复、跳过、超时或进程失败均使作业失败。Linux 要求 12 项，Windows 和 macOS 要求 11 项。CI 保留 `terminal-平台-架构` 产物 14 天。`summary.json` 包含提交、运行链接、平台和已通过的场景，失败时标明进行中的阶段。每阶段只保留最近终端的等待步骤、固定标签和遮盖布局，不上传按键、原始屏幕或数据库。

Linux 原生库测试需 D-Bus 和 gnome-keyring，在私有会话和临时数据目录运行。Windows 和 macOS 使用一次性托管账户。每次生成随机测试地址，保存后由新进程读取，再替换、删除和确认不可读。只在隔离账户运行该脚本。缺测试或跳过会导致原生作业失败。

真实模型仅从 `main` 手动运行 Native core regression 并勾选 `real_model`。在 `stage-t-model` 环境配置同名 secrets `JIG_REAL_MODEL_BASE_URL`、`JIG_REAL_MODEL_NAME` 和 `JIG_REAL_MODEL_API_KEY`。只向指定 HTTPS 源发送固定算术问题，检查结构化对话回复，可能产生推理费用。普通推送和 PR 不读取这些值。模拟 TLS 测试另验证跨源重定向被拒绝。真实模型冒烟仅验证一次对话，任务暂停恢复和故障重试由模拟服务覆盖，不能据此认定真实供应商的任务与恢复已经通过。

### 人工抽查

阶段 8、9、T 共用本表。只记录真实使用者对输入法候选窗与组合输入、字体与配色可读性、键盘操作舒适度和必须交互的凭据授权弹窗的判断。发现可稳定复现的问题，先补失败用例，再修复。

| 系统与版本 | 终端、字体和输入法 | 组合输入与可读性 | 键盘及授权弹窗 | 结论 |
| --- | --- | --- | --- | --- |
| Linux | 待记录 | 待验 | 待验 | 未验 |
| macOS | 待记录 | 待验 | 待验 | 未验 |
| Windows | 待记录 | 待验 | 待验 | 未验 |

### 2026-12-14 同一候选三平台 CI

较早的 Jig 提交 `5a65c5542739e61721e88de92b0042780f301e1b` 上，[Native core regression](https://github.com/MNFConde/Jig/actions/runs/49137721102) 在 Linux、macOS 和 Windows 三个原生 job 均通过，[Native release acceptance](https://github.com/MNFConde/Jig/actions/runs/49137721100) 的三个候选包 job 也均通过。

该提交的 [Cross-system TUI acceptance](https://github.com/MNFConde/Jig/actions/runs/49137721007) 中，Linux guest 构建及 Linux 客户端 job 通过，macOS 和 Windows 客户端 job 启动 Linux guest 时报告 `Initramfs unpacking failed: write error`，未完成远程 TUI 验收。

随后提交 `5a1f57173be0a253216017d1a857420896225d91` 的三项流程全部通过：[Native core regression](https://github.com/MNFConde/Jig/actions/runs/49139154743) 的 Linux、macOS 和 Windows jobs 通过，[Native release acceptance](https://github.com/MNFConde/Jig/actions/runs/49139154794) 的三平台候选包 jobs 通过，[Cross-system TUI acceptance](https://github.com/MNFConde/Jig/actions/runs/49139154803) 的 Linux guest 构建、Windows 和 macOS 远程客户端 jobs 通过。由此关闭阶段 9 和 T 的自动化及三平台验收。`real-model` job 本次仍为跳过状态。

真实供应商交互、任务恢复及人工终端体验仍留待[阶段 16](../../todo.todo)验收，三平台自动化结果不代表这些人工或真实服务验收已完成。

### 阶段 16 切换前复核

手动对话作业缺少任一必需配置时应明确失败，只报告缺失的变量名。不得通过跳过测试放行。任务与中断单独验证，使用阶段 12 的合成任务和 Codex 登录态。在阶段 15 的故障探针后加 `--codex` 才会发送合成节点请求并产生真实用量。默认仍使用模拟响应。中断点在收到真实审查结果之后、交给 Crush 之前，检查显式重试和副作用次数。

2026-12-15 在 main 的 `9d18572` 上[手动运行](https://github.com/MNFConde/Jig/actions/runs/49564916130/job/152614381557)。模型测试编译成功，请求步骤失败。环境与仓库均未列出上述三项密钥，不能认定已发出有效请求。管理员在 GitHub 的 `stage-t-model` 环境补齐后，运行 `gh workflow run core.yml --ref main -f real_model=true`，单独核对 real-model 作业成功。禁止将密钥写入验收记录。

复跑任务时，`CRUSH` 指向阶段 13 的固定补丁二进制，`HOST` 指向同版 jig-host。在已登录 Codex 的 Linux 上执行：

```sh
python3 -Bu tools/crushprobe/coding_smoke.py "$CRUSH" "$HOST" --codex
python3 -Bu tools/crushprobe/fault_smoke.py "$CRUSH" "$HOST" --codex
```

2026-12-15 Linux 固定补丁版通过上述两条命令。两步任务在暂停后重启并完成，共 21 条事件，测试依次为 RED、GREEN、GREEN、GREEN。累计输入和输出分别为 220264、325，未知用量次数为 0。分别终止 Jig 宿主和 Crush 后，原检查点保留，盲重试返回 409，显式重试只重做审查，写入一次，测试记录仍为 RED、GREEN。默认模拟故障也通过。这些结果来自本地 Codex 合成任务，GitHub 供应商对话仍待验。

严格权限掩码 077 会把初始文件和目录分别收紧为 0600、0700，使权限保留和拒绝宽松目录两个测试失去原有前提。测试创建后显式设定 0640 和 0755，分别在 077 和 022 下复测通过。Linux 隔离副本运行 README 检查通过，业务语句覆盖率 83.3% 持平，分支 3562/4866（73.2%，此前 73.1%）。未调整生产权限逻辑。

人工抽查沿用上表。解压对应平台候选包，在独立目录用新库启动离线演示，检查中文选词时 Enter 是否误发送，调整窗口宽度查看中英文对齐与焦点，带草稿打开 F1 帮助并按 Esc 返回，在 `/settings` 用 Tab 切换。授权弹窗按[凭据操作](../guide/README.md#本地模型凭据与连接测试阶段-t-源码版)用独立测试地址复核。未完成前保留 Jig 默认入口。
