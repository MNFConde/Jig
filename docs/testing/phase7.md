---
type: verification
status: active
summary: "首版交付的安装、兼容恢复、性能与资源验收"
updated: 2026-12-04
---

# 阶段 7 · 首版交付验收

通过条件见[项目计划](../plan.md#实施顺序与验收)。三平台 CLI/TUI 须分别从干净环境安装并自动验收；Linux 编辑器须检查可分发程序及资源脱离源码树可用，并验证缺失资源的错误和修复后的恢复。旧会话由阶段 2 程序生成并由首版程序恢复；性能按[阶段 2 测量条件](phase2.md#性能预算)复测，另记录服务空闲资源。WSL 暂不作为首版验收条件，范围调整依据见[决策记录 D-01](../decisions.md#d-01-首版桌面平台与验收)。

## 当前状态

阶段 7 已通过：提交 `00cf37990d08aff472e75178618211ce830c6a46` 的三平台发布包、原生 PTY/ConPTY、核心回归及 Windows/macOS 客户端连接真实 Linux 客体均通过。具体环境、覆盖范围与复跑入口见下文；此前 Linux 安装、旧会话恢复和性能复测的证据也保留在下文。真实终端体验的人工抽查按 D-02 留待首版后，WSL 未验收且不作为首版条件。

## 首版用户文档快速上手复验

2026-12-04（Asia/Tokyo）手动运行[文档原文重放 47277572589](https://github.com/MNFConde/Jig/actions/runs/47277572589)，被测文档提交为 `653f278fd1e97e61b7a46878e102670e229581b3`。各作业从[原发布包运行 47241541407](https://github.com/MNFConde/Jig/actions/runs/47241541407)下载相应平台的实际候选归档，提取[用户手册](../guide/README.md)和[根目录 README](../../README.md)中的完整命令块并逐字执行。

| 原生作业 | 实际系统与架构 | 结果 |
| --- | --- | --- |
| [Linux](https://github.com/MNFConde/Jig/actions/runs/47277572589/job/144854964308) | Linux `7.0.0-1020-azure`、glibc `2.43`，x86-64 | 手册 CLI 与 README TUI 通过 |
| [Windows](https://github.com/MNFConde/Jig/actions/runs/47277572589/job/144854964097) | Windows Server 2025 `10.0.26100`，AMD64 | PowerShell 手册 CLI 与 README TUI 通过 |
| [macOS](https://github.com/MNFConde/Jig/actions/runs/47277572589/job/144854964710) | macOS 26.7.2，arm64 | 手册 CLI 与 README TUI 通过 |

手册命令的工作流校验、发布和会话变更依次得到 `validated`、`published`、`ready`（修订 1）、`paused`（修订 2）和 `completed`（修订 3），并核对各结果属于同一会话和工作流版本。README 命令在实际候选程序上启动 TUI，由 Linux/macOS PTY 或 Windows ConPTY 输入 `/run`、`/continue`，分别观察 `ready`、`paused`、`completed`。Windows 使用项目既有的固定版本 ConPTY 依赖。工作流从公开 GitHub 下载示例；Actions 的产物通过 `gh run download` 取得，未模拟浏览器下载操作。安装目录覆盖提示仅修改说明文字，未改变经过验证的命令块。

在 Debian 13 Linux amd64 本机另使用原始 Linux 包和公开 GitHub 示例，将安装目录与工作目录放入临时目录，复跑手册命令及 README PTY 场景，结果一致。向状态校验器输入错误终态时，校验以非零退出。文档地图和用户手册的本地链接、锚点与 frontmatter 检查通过。真实终端的显示、输入法和快捷键留待首版后抽查。见[自动化盲区](#自动化覆盖与待人工抽查)。

## 阶段 7 前置本地适配与检查

2026-12-04 在 Linux amd64（内核 `6.12.118+deb13-cloud-amd64`、Go `1.27.4`）完成本地适配检查。会话锁、数据库别名、命令进程组或作业对象、受控读取与目录身份的共同目标见[三平台行为契约](../10-contracts.md#阶段-7-前置三平台行为)。

- 在工作区运行 `GOCACHE=/tmp/jig-gocache make check-go`，格式、`go vet ./...` 和 `go test ./...` 均通过。测试的临时数据库、进程和符号链接位于 Linux 原生 `/tmp`。另外用 `go test -count=1 -run '^(TestCommand|TestForkChecksDirectoryIdentity)' ./command ./core` 复跑命令取消、后代清理、截断和目录身份用例，通过；会话包另覆盖包含空格、`#` 和 `%` 的数据库路径与重开。Windows 文件 URI 及其原生回归见下节。
- 在排除 `.git`、本地知识目录和依赖目录的 `/tmp` 原生源码快照中，用 `corepack pnpm@11.25.0 --dir web install --frozen-lockfile --offline --store-dir /tmp/jig-pnpm-store` 安装，再运行 `make check-web PNPM='corepack pnpm@11.25.0'`，TypeScript 检查与 Vite 构建通过。共享挂载不支持 pnpm 所需的符号链接。
- 在 Linux 上使用 `GOOS=windows GOARCH=amd64 go build -o /tmp/jig-prereq-windows.exe ./cmd/jig` 和 `GOOS=darwin GOARCH=arm64 go build -o /tmp/jig-prereq-macos ./cmd/jig` 交叉构建 CLI，均通过。两个目标的核心、会话、CLI、模型适配、TUI 和 Web 测试包也分别以 `go test -c` 交叉编译；这些仅验证编译，不代表非 Linux 运行时通过。
- [原生核心矩阵](../../.github/workflows/core.yml)配置 Linux、Windows 和 macOS runner：各系统构建 CLI、检查格式和指定包的 vet，运行会话/工作流/读取/TUI/Web 以及命令、目录身份、远程路径回归；Linux 另运行完整 `make check-go`。该矩阵不替代阶段 7 的实际发布包、跨平台远程 TUI 和 PTY/ConPTY 验收。
- 命令清理复核后，Unix 先通过 `waitid(WNOWAIT)` 观察但不回收 leader，在 PID 仍被占用时清理进程组，再调用 `Wait`；macOS 适配的 `waitid` 参数和 `WNOWAIT` 行为对照 [Apple XNU 实现](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/kern/kern_exit.c)。监测或清理无法确认时保留未完成的动作意图，要求显式确认或重试。Linux 定向测试覆盖清理次序和未知结果，三平台原生结果见下节。

## 阶段 7 前置三平台原生矩阵

2026-12-04（Asia/Tokyo）对提交 `96ce118cd4011501d764b0b3b62f2e14197307da` 运行 [GitHub Actions 矩阵 47192734422](https://github.com/MNFConde/Jig/actions/runs/47192734422)，三项均成功；Go 版本为 `1.27.4`。

| 原生 runner | 环境与架构 | 结果 |
| --- | --- | --- |
| [ubuntu-latest](https://github.com/MNFConde/Jig/actions/runs/47192734422/job/144562375768) | Ubuntu 26.04.1 LTS，x64；镜像 `ubuntu-26.04` 版本 `20261129.15.1` | CLI 构建、平台回归和完整 `make check-go` 通过 |
| [windows-latest](https://github.com/MNFConde/Jig/actions/runs/47192734422/job/144562376360) | Windows Server 2025 Datacenter `10.0.26100`，x64；镜像 `windows-2025-vs2026` 版本 `20261129.326.1` | CLI 构建与平台回归通过 |
| [macos-latest](https://github.com/MNFConde/Jig/actions/runs/47192734422/job/144562376146) | macOS 26.7.2 `25G332`，arm64；镜像 `macos-26-arm64` 版本 `20261130.0538.1` | CLI 构建与平台回归通过 |

复跑范围以[工作流](../../.github/workflows/core.yml)为准：三平台均构建 CLI、检查 Go 格式和指定包的 `go vet`，运行模型适配、会话、工作流、TUI、Web 测试，以及命令、分叉目录身份、已知命令结果恢复复用和远程 TUI 路径转发测试。Linux 另运行全仓 `make check-go`。回归包括会话锁争用与崩溃释放、数据库别名和并发打开、命令超时/取消与普通后代清理、未知动作确认或显式重试、受控读取；Windows 另以真实目录联接验证越界读取被拒绝。依赖创建符号链接权限或文件系统大小写特性的测试按实际平台能力执行，目录联接用例不以符号链接权限不足为跳过条件。

原生验证中曾依次暴露 Windows 检出换行、目录联接解析和 SQLite 并发初始化问题，分别由 `a3c35e9`、`b8df802`、`6fa3c56` 修复。macOS 进程组清理的 `EPERM` 在[运行 47187697673](https://github.com/MNFConde/Jig/actions/runs/47187697673)中暴露；`ce43c6b` 加入进程组状态检查后，[运行 47190044671](https://github.com/MNFConde/Jig/actions/runs/47190044671)又发现取消后的退出竞态，最终由 `96ce118` 加入有界复查并在上述最终矩阵通过。对 `EPERM` 无法确认成员均已退出、进程状态不可获得或检查失败的情况，仍保留未知动作；macOS 的进程组规则对照 [XNU 信号处理](https://github.com/apple-oss-distributions/xnu/blob/main/bsd/kern/kern_sig.c)。

这些是指定 runner 的核心回归，不是实际发布包验收，也不覆盖真实跨系统远程 TUI 连接或 PTY/ConPTY 交互。支持的最低系统版本、CPU 架构和发行包格式须由阶段 7 的干净安装及升级验收确定。

## 发布包验收口径

- 先列候选交付表，逐平台记录最低系统版本、CPU 架构、安装包格式、默认数据目录、`--db` 覆盖方式与升级步骤。具体支持组合以实际验收结果确定。
- 在各支持组合的干净环境用实际发布包脱离源码树安装，跑通 CLI/TUI 上手流程，并验证升级后原数据目录和旧会话可继续使用。Windows 检查原生终端上手示例无需 `sh`。依据自动化实测确认最低支持版本、CPU 架构和包格式，记录系统、架构、包版本、命令及结果。
- 沿用前置的原生 GitHub Actions 矩阵跑发布包验收。TUI 复用[阶段 5 验收场景](phase5.md)，在 Linux 和 macOS 接入 Unix PTY、在 Windows 接入 ConPTY，验证输入、显示、窗口大小变化、流式输出、会话切换和失败恢复。另实测 Windows/macOS TUI 连接 Linux 后端创建会话，核对工作目录按服务端解释。
- 核查测试用例和自动化验收框架，三平台原生自动化验收全部通过后完成阶段 7。记录真实终端显示、中文输入和快捷键等自动化盲区，供首版后的人工抽查复用。见[决策 D-02](../decisions.md#d-02-首版自动化验收与人工抽查延期)。

### 候选交付组合

以下组合已在对应原生 runner 上通过候选包验收，不外推到更早版本或其他架构。系统版本是实际验收环境，并非对其他版本的兼容性证明。候选包供验收使用，不自动创建正式版本或标签。格式选择见[决策 D-04](../decisions.md#d-04-首版候选发布包与自动验收)。

| 系统及拟验证版本 | CPU | 包格式与内容 | 默认数据库 |
| --- | --- | --- | --- |
| Ubuntu 26.04.1 LTS | x86-64 | `jig-linux-amd64.tar.gz`：`jig` 和 `web/dist/` | `$XDG_DATA_HOME/jig/state.db`，未设置时为 `$HOME/.local/share/jig/state.db` |
| Windows Server 2025 `10.0.26100` | x86-64 | `jig-windows-amd64.zip`：`jig.exe` | `%XDG_DATA_HOME%\\jig\\state.db`，未设置时为 `%USERPROFILE%\\.local\\share\\jig\\state.db` |
| macOS 26.7.2 | arm64 | `jig-darwin-arm64.tar.gz`：`jig` | `$XDG_DATA_HOME/jig/state.db`，未设置时为 `$HOME/.local/share/jig/state.db` |

所有组合可用 `--db PATH` 指定数据库。将归档解压到独立程序目录；升级时用新归档替换程序和相邻资源，保留程序目录外的数据库及会话工作目录。Linux 编辑器必须与归档内的 `web/dist/` 保持相对位置；Windows 和 macOS 包的首版范围是 CLI/TUI。自动验收用已通过前置矩阵的 `96ce118` 原生构建建立暂停会话，再用候选归档实际替换安装目录并以原数据库继续。当前版本号仍为开发版，此检查按提交和二进制来源区分先后版本。Linux 另由阶段 2 程序建立更早的暂停会话，并用解压后的候选程序恢复。

Windows 原生 PowerShell 上手示例（`workflow.json` 是用户准备的工作流）：

```powershell
$install = Join-Path $env:LOCALAPPDATA 'Jig'
New-Item -ItemType Directory -Force $install | Out-Null
Expand-Archive .\jig-windows-amd64.zip -DestinationPath $install -Force
$db = Join-Path $env:LOCALAPPDATA 'JigData\state.db'
& "$install\jig.exe" --version
& "$install\jig.exe" --db $db workflow publish .\workflow.json
$session = & "$install\jig.exe" --db $db session create --workdir (Get-Location).Path | ConvertFrom-Json
& "$install\jig.exe" --db $db session step --session $session.session_id --revision 0
```

远程路径的跨平台验收必须由 Windows 和 macOS 的实际 TUI 连接真实 Linux Jig 服务并创建新会话，以 Linux 数据库和路径核对服务端工作目录；同系统模拟 HTTP 或静态检查请求不足以证明这一点。自动终端测试必须作用于解压安装的程序，使用 Unix PTY 或 Windows ConPTY，并记录窗口变化、会话操作、流式片段、失败与恢复和断线续接的实际范围。测试中的本地模型服务用于可控流式及故障注入，不代替 Jig 后端。

### 三平台原生发布包结果

2026-12-04（Asia/Tokyo）对提交 `00cf379` 的[发布包矩阵 47241541407](https://github.com/MNFConde/Jig/actions/runs/47241541407)运行三个原生作业，候选归档的干净安装、跨进程及同修订争用、未知动作显式重试、安装替换、旧版程序暂停会话升级恢复和原生终端交互均通过。Linux 另以候选归档恢复阶段 2 会话并检查编辑器资源。Windows 原生 ConPTY 的 `cmd.exe`、候选程序输出探针及交互场景均通过。三平台[核心回归 47241558992](https://github.com/MNFConde/Jig/actions/runs/47241558992)同样全部通过。远程终端的结果见[跨系统自动验收](#跨系统自动验收)。各作业使用 Go 1.27.4，Python 为 Linux 3.13.18、Windows/macOS 3.13.17。

| 原生候选包作业 | 环境与架构 | 验收结果 |
| --- | --- | --- |
| [Linux](https://github.com/MNFConde/Jig/actions/runs/47241541407/job/144733780569) | Ubuntu 26.04.1 LTS，内核 `7.0.0-1020-azure`，amd64 | 归档、CLI、升级恢复、Unix PTY、编辑器资源及阶段 2 会话恢复通过 |
| [Windows](https://github.com/MNFConde/Jig/actions/runs/47241541407/job/144733781106) | Windows Server 2025 `10.0.26100`，amd64 | ZIP、CLI、升级恢复与原生 ConPTY 交互通过 |
| [macOS](https://github.com/MNFConde/Jig/actions/runs/47241541407/job/144733781101) | macOS 26.7.2，arm64 | 归档、CLI、升级恢复与 Unix PTY 交互通过 |

同提交核心回归作业：[Linux](https://github.com/MNFConde/Jig/actions/runs/47241558992/job/144733827343)、[Windows](https://github.com/MNFConde/Jig/actions/runs/47241558992/job/144733827374)、[macOS](https://github.com/MNFConde/Jig/actions/runs/47241558992/job/144733826912)。上述记录只证明列出的具体 runner 和架构，不外推其他系统版本或 CPU。

### 跨系统自动验收

按[决策 D-05](../decisions.md#d-05-跨系统终端验收使用隔离-linux-客体)，[跨系统工作流](../../.github/workflows/mixed-os-acceptance.yml)先从实际 Linux 归档构造启动内核、BusyBox 和真实 Jig 服务的 QEMU 客体，并用 Linux 客户端验证客体可工作；随后 Windows/macOS 原生 runner 各自解压候选程序，使用 ConPTY/PTY 连接该客体的 loopback 端口转发。每个平台分别测试省略 `--workdir` 和指定相对目录 `remote-sub`，从持久 `command` 事件检查客体中 `uname -s` 为 `Linux`，工作目录分别为 `/jig-ci` 和 `/jig-ci/remote-sub`。客户进程的当前目录是独立临时目录，不能用其路径冒充服务端路径。

Linux 客体构建入口为 `bash tools/release-guest/build.sh dist/jig-linux-amd64.tar.gz guest`；它要求静态 Linux 候选包、可用的 Linux 内核及相应模块、`busybox-static`、`cpio`、`zstd` 和创建临时 console 节点的权限。运行入口为 `python tools/release-guest/remote.py --archive CANDIDATE --guest guest`；Windows 上另用 `--qemu` 指向 `qemu-system-x86_64.exe`。脚本会终止临时虚拟机并清理客户端安装目录。QEMU 转发仅绑定宿主 loopback；客体是测试辅助，不对外发布，也不替代真实 Windows/macOS 客户端及原生终端。

本地已用 Linux 6.12.118 客体、QEMU 10.0.13 和 Linux PTY 客户端验证客体链路及两种路径。该试验使用按发布构建方式生成的静态 Jig 测试归档，不能作为 Windows/macOS 跨系统通过证据。提交 `00cf379` 的[跨系统工作流 47241550078](https://github.com/MNFConde/Jig/actions/runs/47241550078)中，[Linux 客体构建和本机客户端自验作业 144733801591](https://github.com/MNFConde/Jig/actions/runs/47241550078/job/144733801591)、[Windows 原生客户端作业 144738383438](https://github.com/MNFConde/Jig/actions/runs/47241550078/job/144738383438)及 [macOS 原生客户端作业 144738383476](https://github.com/MNFConde/Jig/actions/runs/47241550078/job/144738383476)均通过。构建作业使用 Linux `7.0.0-44-generic` 客体和 QEMU 10.2.1；Windows Server 2025 amd64 运行 QEMU 11.1.0，macOS 26.7.2 arm64 运行 QEMU 11.1.3。两个实际终端客户端均连接 Linux 客体，持久命令事件核对了 `Linux` 及省略、相对路径分别解析为 `/jig-ci`、`/jig-ci/remote-sub`。

2026-12-04 在 Linux 原生临时源码副本复跑提交 `95bc90d` 的 README `make check`：使用 pnpm 11.25.0 的冻结离线依赖存储，`gofmt`、`go vet ./...`、`go test ./...`、TypeScript 检查和 Vite 构建均通过。测试目录和副本随后清理；Vite 的 React Flow `use client` 提示未影响构建。后续 `00cf379` 仅修改验收脚本输出、工作流环境及测试记录，没有修改 Go 或网页产品代码。

### 自动化覆盖与待人工抽查

自动验收框架在独立临时目录解压实际归档并运行程序，使用单独数据库与工作目录；受控模型服务用于重复触发流式响应和失败，QEMU 客体运行真实 Linux 服务。发布包检查核对两进程同修订争用、命令副作用、未知结果提示及显式重试、程序替换和旧会话版本绑定；平台锁、进程清理、受控读取及目录身份另由[前置核心矩阵](#阶段-7-前置三平台原生矩阵)覆盖。终端脚本通过实际 PTY/ConPTY 发送输入，检查模型分片、会话切换、窗口变化、失败恢复和 HTTP 续接；跨系统路径以客体命令的持久结果核对。这些是测试设计与已覆盖范围，最终是否通过仍以对应原生作业为准。

Windows 终端测试使用 [pywinpty 3.1.2](https://pypi.org/project/pywinpty/3.1.2/) 的原生 ConPTY 后端，版本固定于 `tools/release/requirements-windows.txt`；两条原生工作流在 Python 3.13 下安装对应的预编译 wheel。手工复跑时先执行 `python -m pip install --only-binary=:all: -r tools/release/requirements-windows.txt`。脚本明确指定 ConPTY，并在完整交互前分别检查 `cmd.exe` 和候选 Jig 的终端输出，避免将启动或适配器故障误判为应用交互回归。会话切回检查同时要求目标状态出现在操作后的新输出和当前屏幕，避免旧画面造成假通过。`95bc90d` 的 [Windows 原生作业 144731032426](https://github.com/MNFConde/Jig/actions/runs/47240636810/job/144731032426)通过两项输出探针和本地、HTTP、重试全部交互场景，但最后中文成功提示写入 cp1252 标准输出时报编码错误，作业未通过。CI 随后显式使用 UTF-8，成功及失败提示改为 ASCII；`00cf379` 的 Windows 完整发布包作业已通过。

自动检查使用简化的终端屏幕解析器和受控的英文输入、模型服务，不能判断真实终端的字体、颜色、复杂转义序列与布局，也不能替代中文输入法、系统快捷键、复制粘贴及辅助技术的人工体验。上述场景按 D-02 留待首版后在三个系统的实际终端抽查；真实外部模型服务的可用性也不由这些受控模型测试证明。

# 阶段 7 验收证据（Linux）

## 2026-12-04 前置通过后复核

在提交 `2d7016a`（产品代码与已通过原生矩阵的 `96ce118` 相同）、Debian 13 Linux 原生临时文件系统及 Go 1.27.4 下重跑 `bash examples/run-phase3-legacy-compat.sh`，旧阶段 2 会话绑定原版本并恢复，命令副作用恰好两次，旧 revision 被拒绝。原始产物为 `/tmp/jig-phase3-compat.NGVUxx`。该检查仍是源码构建，不代替候选发布包升级验收。

按阶段 2 相同的 5 次预热、40 次串行独立进程、固定 `/usr/bin/true` 条件复测：`--version` p50 4.0234 ms、p95 5.1575 ms，单步 p50 15.2728 ms、p95 16.541 ms，分别低于 20 ms 和 50 ms 的 p95 预算。空闲 HTTP 服务启动后 5 秒和 35 秒的 RSS 均为 26508 KiB、VSZ 1728676 KiB、7 线程、10 个文件描述符；区间 CPU tick 增量为 0，SIGTERM 返回 `stopped`。原始输出保存在 `/tmp/jig-stage7-recheck.xNqAqU`。服务资源仍是单台 Linux 主机的单次短时样本。

在 Linux amd64 原生临时文件系统，从 `2d7016a` 的产品源码和新增的候选打包/验收脚本构建 `jig-linux-amd64.tar.gz`，将归档解压到源码树外并运行包验收；工作目录、数据库与安装目录均为临时目录。通过项目实际 `make package` 构建，pnpm 11.25.0 使用本地冻结依赖存储，Go 1.27.4 构建时设 `GOFLAGS=-buildvcs=false` 以避免沙箱临时目录的 VCS 占位。编辑器资源缺失报错、恢复后的 loopback 首页和静态资源、跨进程推进、同修订并发、未知命令结果的显式重试、数据库路径及程序替换后恢复均通过；先前程序输入为 `2d7016a` 的独立本机构建（其产品代码与 `96ce118` 相同），先前会话与原版本绑定，命令副作用共两次。此本机结果不代替 Actions 三平台实际候选包、阶段 2 会话由候选包恢复或跨系统终端验收。

真实 Linux PTY 的自动化脚本已本地复跑：安装程序入口、本地输入、模型流、会话切换、窗口缩小后恢复、暂停继续、HTTP 临时帧断线续接，以及模型故障后的查询、显式重试与再次推进均通过；使用受控本地模型服务，不代表外部模型供应商验收。macOS 的[原生作业 144723699228](https://github.com/MNFConde/Jig/actions/runs/47238498592/job/144723699228)在提交 `1afc3c8` 上通过候选包 CLI 安装、升级与 PTY；Windows 首轮候选包 CLI 安装与升级通过，但原 ConPTY 适配器无输出。替换适配器后的最终三平台结果见[原生发布包结果](#三平台原生发布包结果)。

日期：2026-12-03（Asia/Tokyo）

## 环境与范围

- 内核：`Linux 6.12.118+deb13-cloud-amd64 x86_64`；发行环境 Debian 13 cloud。
- Go：`go1.27.4 linux/amd64`。Node：`v24.22.3`；`pnpm` 未安装，本次 Go 验收不依赖它。
- 二进制、SQLite 数据库及恢复工作目录均在 Linux `/tmp`。Sonic 对 Go 1.27.4 打印不支持警告，回退 `encoding/json`；与阶段 2 的 Go 版本一致。
- 本次只验 Linux。WSL 的干净环境安装未在此执行，不能据此推断 WSL 通过。

## 冷启动和单步性能

按 `docs/testing/phase2.md` 同条件：在 `/tmp` 编译当前 CLI 和 `tools/measure`；固定命令节点为 `/usr/bin/true`；每项预热 5 次、串行测量 40 个独立进程。单步样本各自复制同一初始 seed DB，固定 Agent，无模型网络请求。

执行命令（在仓库根目录）：

```sh
work=$(mktemp -d /tmp/jig-phase7-bench.XXXXXX)
go build -o "$work/jig" ./cmd/jig
go build -o "$work/measure" ./tools/measure
jq '(.nodes[] | select(.kind == "command") | .argv) = ["/usr/bin/true"]' examples/two-step.json > "$work/workflow.json"
"$work/jig" --db "$work/seed.db" workflow publish "$work/workflow.json"
id=$("$work/jig" --db "$work/seed.db" session create --workdir "$work" | jq -er .session_id)
for i in $(seq 1 45); do cp "$work/seed.db" "$work/step-$i.db"; done
"$work/measure" -- "$work/jig" --version
"$work/measure" -- "$work/jig" --db "$work/step-{sample}.db" session step --session "$id" --revision 0
```

实测原始输出：

```text
n=40 warmup=5 p50=3.7095ms p95=4.606ms
n=40 warmup=5 p50=8.4163ms p95=13.3432ms
```

对照阶段 2 p95 预算：`--version` 20 ms、单步 50 ms；两项均通过。性能目录及原始输出：`/tmp/jig-phase7-bench.sLOPqQ/`（`version-bench.stdout`、`step-bench.stdout`、`bench.stderr`、工作流和数据库均保留）。

## 阶段 2 暂停会话升级恢复

从仓库根执行：

```sh
bash examples/run-phase3-legacy-compat.sh
```

原脚本结果：`phase 3.8 compatibility check passed`。阶段 2 旧 CLI 重建并暂停会话，新 CLI 在同一 DB 发布不同活跃工作流后恢复旧会话。会话 `58b182c066e3fa2b0c8d7baf9bbbb317` 起点 revision 2 / `paused`，恢复后 revision 3 / `completed`；两次均绑定旧版本 `sha256:9580828396007ea7cfee27fb1e14743c6e47ffd0907eaa35a451acdd7307c54a`，不受新活跃版本 `sha256:1d3b1bd099b00513bf3775c9f0882663313a315cb8f54378ae9fb44cce56d3e9` 影响。最终 `checks.log` 两行，持久 command 事件两条，代表第一步动作没有重跑且第二步只执行一次；旧 revision 2 再推进以 conflict / exit 3 拒绝。

恢复产物：`/tmp/jig-phase3-compat.o4LVJv/`，含旧/新版 CLI、DB、前后状态、事件、动作日志和断言输出。

## HTTP 服务空闲资源

使用当前构建的 CLI、空数据库，在 loopback 随机实验端口 18767 启动 `serve`；不发送 API 请求，启动约 5 秒后取首个样本，空闲 30 秒后取第二个样本。原始采样命令：

```sh
jig --db "$work/state.db" serve --listen 127.0.0.1:18767
ps -p "$pid" -o pid=,rss=,vsz=,nlwp=,etimes=,stat=,comm=
cat "/proc/$pid/stat"
find "/proc/$pid/fd" -maxdepth 1 -type l | wc -l
# sleep 30 后重复 ps 与 /proc/$pid/stat
```

原始 `ps`（列为 PID、RSS KiB、VSZ KiB、线程数、运行秒、状态、命令）：

```text
2172376 25252 1802396   8       5 SNl  jig
2172376 25252 1802396   8      35 SNl  jig
```

文件描述符数：`10`。`/proc/PID/stat` 的 utime/stime 从 `0/3` tick 到 `0/3` tick，30 秒窗口内观测到 0 CPU tick 增量（系统时钟 tick 粒度限制）。服务正常退出并报告 `{"status":"stopped"}`。完整原始采样在 `/tmp/jig-phase7-idle.EuEHSM/run/`。

局限：单次 Linux 主机空闲样本、进程刚启动后的 30 秒观测，不包含请求负载、多个会话、数据库增长或 WSL；RSS 是进程级 RSS，不是 PSS，也没有拆出 Go runtime 堆与映射页。数值用于交付时空闲基线，不构成容量或生产负载承诺。
# 阶段 7：Linux 打包与编辑器静态资源证据

本记录对应仓库 `make package`、源码树外安装和资源失败恢复检查。检查源副本位于 Linux 原生 `/tmp/jig-package-src.3G78oV`，由当前工作树拷贝建立，并排除了 `.git`、`web/node_modules` 和 `.pnpm-store`。

## 环境

- Debian GNU/Linux 13 (trixie)，Linux amd64，内核 `6.12.118+deb13-cloud-amd64`
- Go `go1.27.4 linux/amd64`
- Node.js `v24.22.3`
- pnpm `11.25.0`（通过 Corepack 调用）
- `/d/Code/Project/Jig` 是不支持符号链接的 `fuse.sshfs` 共享挂载；pnpm 在该挂载上报 `ENOTSUP`。因此构建和完整检查在 `/tmp` 原生 Linux tmpfs 副本完成，不把挂载失败当作项目失败。

## 打包与归档内容

在源码副本运行：

```sh
make package PNPM='corepack pnpm@11.25.0'
tar -tzf dist/jig-linux-amd64.tar.gz
```

结果：成功。归档包含：

```text
jig
web/
web/dist/
web/dist/index.html
web/dist/assets/index-BZfAQxf_.css
web/dist/assets/index-C4feAShd.js
```

## 源码树外安装和资源失败恢复

安装检查使用解压后的 `/tmp/jig-install.KdG55M`；运行工作目录为 `/tmp`，可执行文件与编辑器资源来自归档，不访问源码树。

1. 解压 `dist/jig-linux-amd64.tar.gz` 到临时安装目录。
2. 将 `web/dist` 临时改名为 `web/dist.missing`，运行：

   ```sh
   /tmp/jig-install.KdG55M/jig --db /tmp/jig-install.KdG55M/state.db editor --no-browser
   ```

   命令非零退出，stderr 报 `editor assets not found`，没有启动编辑服务。

3. 恢复目录名后从 `/tmp` 运行同一命令。服务成功启动于 `http://127.0.0.1:33217`；`GET /` 返回编辑器 HTML，HTML 引用的 `/assets/index-C4feAShd.js` 返回成功且非空。
4. 检查结束后停止编辑器进程。测试数据库在临时安装目录内，未触碰用户数据。

## 打包失败保护

在副本 `dist/` 中放入既有目标 `jig-linux-invalid.tar.gz`，内容为 `previous-valid-artifact`，然后运行：

```sh
make package TARGET_ARCH=invalid PNPM='corepack pnpm@11.25.0'
```

Go 构建因无效目标架构失败。命令非零退出；既有归档内容仍为 `previous-valid-artifact`，以 `.jig-linux-invalid.*` 开头的临时归档已清理。

## README 检查

在 `/tmp/jig-package-src.3G78oV` 运行：

```sh
make check PNPM='corepack pnpm@11.25.0'
```

结果：`go vet ./...`、`go test ./...`、TypeScript `tsc --noEmit` 和 Vite production build 全部通过。Vite 打印一条 React Flow 的 `use client` module-level directive 提示，不影响构建退出状态。
## Go 格式检查范围补全后的复验

`Makefile` 的 `check-go` 已将 `tui` 与 `web` 目录纳入 `gofmt -l` 路径。未格式化文件列表为空，随后在 Linux 原生副本执行：

```sh
gofmt -l cmd command core modeladapter session workflow tools tui web tests
make check PNPM='corepack pnpm@11.25.0'
```

结果：格式列表为空；`go vet ./...`、`go test ./...`、TypeScript 检查和 Vite 构建通过。共享挂载上复验的 Go 部分通过，但 pnpm 仍因挂载不支持符号链接失败；上述完整通过结果来自原生 `/tmp` 副本。
