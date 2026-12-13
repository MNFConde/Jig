---
type: guide
status: active
summary: "Jig 三平台发布包的安装、上手、工作流和恢复指南"
updated: 2026-12-13
---

# Jig 用户手册

Jig 用工作流组织 Agent 的规划、步骤执行和验证，CLI 每次调用完成一项操作，TUI 提供交互界面。会话、工作流版本和检查点保存在本地 SQLite 数据库中。

## 支持范围与获取发布包

首版交付 CLI 和 TUI；HTTP 后端与网页编辑器的首版交付范围为 Linux。已验证的候选包及原生运行环境如下，具体覆盖和人工抽查边界见[阶段 7 验收](../testing/phase7.md)：

| 系统 | 候选包 | 原生验收环境 |
| --- | --- | --- |
| Linux amd64 | `jig-linux-amd64.tar.gz`，包含程序和网页资源 | Ubuntu 26.04.1 LTS amd64 |
| Windows amd64 | `jig-windows-amd64.zip`，包含 `jig.exe` | Windows Server 2025 `10.0.26100` amd64，CI |
| macOS arm64 | `jig-darwin-arm64.tar.gz`，包含 `jig` | macOS 26.7.2 arm64 |

这些结果只覆盖所列系统与架构。从 [GitHub Releases](https://github.com/MNFConde/Jig/releases) 下载对应归档及 `SHA256SUMS.txt`；当前版本为 `v0.1.0`。需要从源码构建时见[开发检查](../../README.md#开发检查)。

CLI 与交互 TUI 随上述三平台归档交付。本地会话和终端 JSON 工作流编辑适用于三平台；远程 TUI 可连接 Linux HTTP 服务并使用服务端会话列表、历史和版本化工作流。HTTP 服务和本地网页编辑器仅随 Linux 资源包交付；Windows/macOS 客户端及无浏览器环境通过终端命令编辑客户端 JSON 文件，再校验并发布。阶段 9 的 Linux 实际验收和三平台原生复核状态见[阶段 9 验证](../testing/phase9.md#9-g-端到端验收与平台范围)。

下面示例从归档所在目录执行。若示例安装目录已有 Jig，请先停止使用该目录的进程，并改用新的安装目录；升级时先按[升级说明](#升级与常见问题)备份数据。快速上手使用确定性的固定响应 Agent，不需要模型服务，也不会执行外部命令；示例工作流从仓库下载，需能访问 GitHub。演示数据库位于临时目录，系统可能清理它。长期使用时为数据库和工作目录选择持久位置，并放在安装目录之外。

## 默认工作流快速上手

进入目标工作目录后运行安装目录的 `jig tui`（Windows 使用 `jig.exe tui`）。首次无有效模型配置时，按 `r` 填写 OpenAI 兼容模型名、服务地址、凭据来源和超时。按 `d` 选择离线模拟演示，界面标识固定 Mock API 和预设工具结果。也可预先设置 `JIG_MODEL`、`JIG_MODEL_BASE_URL` 和可选的 `JIG_API_KEY_ENV`；配置有效时直接复用。

直接输入问题或描述任务并按 Enter。普通问题会得到回答，任务表达不清时会收到澄清问题。用 `/task TEXT` 明确提交任务，也可用它在固定响应演示中开始任务。用 `/sessions` 浏览本地或远程会话，`/find QUERY` 跨页查找，`/history` 查看持久事件，`/switch ID` 重新打开，`/new` 新建，`/help` 查看其他命令。

模拟演示可以多轮输入固定回复，`/task TEXT` 开始两步演示，观察流式片段和模拟工具调用，暂停后用 `/continue` 继续。要体验失败恢复，输入 `/task 模拟失败`，第一步暂停后用 `/continue` 触发模拟失败，再用 `/retry` 授权、`/continue` 完成。模拟结果不访问工作目录，重启后仍可打开该会话恢复。

F1 或 `/help` 打开居中帮助窗口，导航中的设置或 `/settings` 打开设置窗口。Esc 关闭并返回原界面，输入草稿保留；方向键和 Page Up/Down 滚动窗口内容，设置窗口用 Tab 切换内容和命令输入。

从源码构建的阶段 T 版本支持 **Ctrl+P** 打开命令面板。输入命令片段或中文关键词，按 ↑↓ 选择，Enter 替换输入框内容，再按 Enter 执行。Esc 取消并保留原草稿和光标。用 `/latest` 回到最新消息，切换会话时分别保留本次运行的输入草稿。

在主输入框开头或空格后输入 `/`，可在输入框上方查看并筛选内置命令；用上下方向键选择，Enter 补全，再按 Enter 提交。Esc 关闭提示并保留输入。候选只补全光标所在的词，不改变其他文字；没有匹配项时仍可正常输入。

在本地离线演示中，输入 `/settings model` 即可在窗口中填写真实模型设置。Enter 继续，Shift+Tab 返回上一项，Esc 取消。保存后回到原界面，用 `/new` 创建使用新模型的默认工作流会话。原演示会话仍可用 `/switch ID` 打开并继续。

### 本地模型凭据与连接测试（阶段 T 源码版）

1. 首次启动按 `r` 或在本地会话输入 `/settings model`。填入模型名和服务地址，例如 `https://provider.example/v1`。不确定模型名时可以先留空，在后续字段用 Ctrl+T 选择。
2. 凭据栏可以填写环境变量名，无鉴权则留空。直接输入 Key 时先按 **Ctrl+K**，选 `1` 仅本次使用或 `2` 保存至系统凭据库，看到掩码提示再输入。选 `3` 复用该地址的系统凭据，`4` 删除，`5` 切回环境变量，`6` 无鉴权。不要将 Key 写进命令或工作流。
3. **Ctrl+T** 向所填地址请求 `GET /models`。带凭据时请先核对地址。方向键选择模型，Enter 确认，Esc 返回手填。列表不可用时仍可手动指定模型。该测试不发起推理。
4. 在超时栏按 Enter 确认。系统凭据按服务地址共享，替换或删除会影响使用同一引用的旧会话。系统库不可用时，可改用环境变量或仅本次使用。临时 Key 在进程退出后失效，重启后需重新配置并创建新会话。保存 Key 不会同时保存模型名和地址。

远程 TUI 只查看服务端提供的配置，不将本地 Key 交给服务端。旧服务器缺少设置接口时，其他会话操作仍然可用。

阶段 8 的首次配置、离线演示、有效模型环境复用、任务及暂停后重启恢复已用三平台原生候选包的 PTY/ConPTY 自动验收；模型端点为本地模拟服务。真实终端人工显示/中文/快捷键抽查及真实模型服务任务与故障恢复安排在阶段 9 后补验，范围和复跑证据见[阶段 8 验证](../testing/phase8.md)。

默认数据库为可执行文件旁的 `state.db`；用 `--db PATH` 或 `JIG_DB` 指定持久位置。已有会话保持原模型快照，凭据按快照中的引用在运行时读取。失败时查看界面诊断，修正服务或凭据后显式重试；断线或退出后先查看状态，不要盲目重新发送。

以下旧版 CLI 示例展示显式发布工作流与逐进程恢复，仍可使用。

## Linux 与 macOS 快速上手

在终端运行，自动按系统选择已下载的归档。需要 `tar`、`sed` 和 `curl`；缺少时先安装相应工具。

<!-- quickstart-unix -->
```sh
case "$(uname -s):$(uname -m)" in
  Linux:x86_64) archive=jig-linux-amd64.tar.gz ;;
  Darwin:arm64) archive=jig-darwin-arm64.tar.gz ;;
  *) echo 'No verified candidate for this system' >&2; exit 1 ;;
esac
install_dir="$HOME/.local/opt/jig"
mkdir -p "$install_dir"
tar -xzf "$archive" -C "$install_dir"
work=$(mktemp -d "${TMPDIR:-/tmp}/jig-quickstart.XXXXXX")
db="$work/state.db"
curl -fsSL https://raw.githubusercontent.com/MNFConde/Jig/main/examples/quickstart.json -o "$work/quickstart.json"
"$install_dir/jig" --version
"$install_dir/jig" --db "$db" workflow validate "$work/quickstart.json"
"$install_dir/jig" --db "$db" workflow publish "$work/quickstart.json"
session=$("$install_dir/jig" --db "$db" session create --workdir "$work")
id=$(printf '%s\n' "$session" | sed -n 's/.*"session_id":"\([^"]*\)".*/\1/p')
printf 'Session: %s\nDatabase: %s\n' "$id" "$db"
"$install_dir/jig" --db "$db" session add --session "$id" --revision 0 --text 'Run the example'
"$install_dir/jig" --db "$db" session step --session "$id" --revision 1
"$install_dir/jig" --db "$db" session resume --session "$id" --revision 2
```

## Windows PowerShell 快速上手

在 PowerShell 中从 ZIP 所在目录运行。示例将程序安装到当前用户的 `%LOCALAPPDATA%\Jig`。

<!-- quickstart-windows -->
```powershell
$install = Join-Path $env:LOCALAPPDATA 'Jig'
New-Item -ItemType Directory -Force -Path $install | Out-Null
Expand-Archive .\jig-windows-amd64.zip -DestinationPath $install -Force
$work = Join-Path ([System.IO.Path]::GetTempPath()) ("jig-quickstart-" + [guid]::NewGuid())
New-Item -ItemType Directory -Force -Path $work | Out-Null
$db = Join-Path $work 'state.db'
$workflow = Join-Path $work 'quickstart.json'
Invoke-WebRequest -UseBasicParsing -Uri 'https://raw.githubusercontent.com/MNFConde/Jig/main/examples/quickstart.json' -OutFile $workflow
& "$install\jig.exe" --version
& "$install\jig.exe" --db $db workflow validate $workflow
& "$install\jig.exe" --db $db workflow publish $workflow
$session = & "$install\jig.exe" --db $db session create --workdir $work | ConvertFrom-Json
$id = $session.session_id
Write-Output "Session: $id`nDatabase: $db"
& "$install\jig.exe" --db $db session add --session $id --revision 0 --text 'Run the example'
& "$install\jig.exe" --db $db session step --session $id --revision 1
& "$install\jig.exe" --db $db session resume --session $id --revision 2
```

两种方式中，追加消息后修订为 `1`，首次推进返回 `paused`、修订 `2`，继续后返回 `completed`、修订 `3`。每次执行命令都是独立进程。结果中的 `session_id`、`revision`、`checkpoint_id` 和 `workflow_version` 可用于查询和恢复；演示中打印的数据库路径与会话 ID 应一起保存。

## 使用交互 TUI

在完成上述快速上手的同一终端中，启动新会话：

```sh
"$install_dir/jig" --db "$db" tui --workdir "$work"
```

Windows PowerShell 使用：

```powershell
& "$install\jig.exe" --db $db tui --workdir $work
```

会话显示「等待澄清」时，直接输入回复。如果工作流已启动，回复保存后用 `/continue` 显式继续。普通步骤暂停时可按 Enter 或输入 `/continue`。`/failure` 查看失败及恢复选项，Ctrl+C 退出。可将 `--workdir` 换成 `--session SESSION_ID` 打开已有会话，包括重开尚待回复的问题。

集成调用方可以使用 `session input --session ID --revision N --text TEXT` 分类并记录输入，或用 `--intent task` 显式记录任务。工作流由独立的 `session step` 调用推进。连接旧服务时，TUI 可用 `/add TEXT` 追加消息，再用 `/run` 显式推进。

界面显示会话、工作流版本、状态和只读流程图。模型生成期间的文本片段是临时显示，成功提交后的持久事件才是恢复依据。事件流断线后会按持久游标续接；如果推进请求断线，先查状态和事件，再决定下一步，界面不会盲目重发推进。

事件流断开后，终端会自动续接已提交的事件，未提交的生成文字可能消失。如果发送或推进后提示结果未知，请先等待状态核对。读取失败时用 `/status` 重新核对，不要重复发送任务。核对完成后，按 `/failure` 显示的恢复选项操作。

退出时终端会显示本次运行的日志路径。日志位于系统临时目录，排障时可按该路径查阅。本地运行会记录模型调用状态，远程运行的模型日志由服务器管理。会话失败时可在界面用 `/failure` 查看原因和恢复选项。

工作流页可运行 `/workflow load PATH` 从客户端载入 JSON 草稿，`/workflow use active|session` 复制现有定义，`/workflow set model.FIELD JSON_VALUE` 或 `/workflow set nodes.NODE_ID.prompt JSON_STRING` 编辑字段，`/workflow validate` 校验，`/workflow publish` 发布。发布失败保留草稿；已有会话固定原版本，新会话使用发布时活跃版本。`/workflow save PATH` 以不覆盖方式保存草稿，`/workflow discard` 显式丢弃。

## 工作流与模型

工作流是版本化 JSON，先用 `workflow validate FILE` 检查，再用 `workflow publish FILE` 发布。发布失败不会替换当前活跃版本；新建会话绑定当时活跃的版本，已有会话继续使用原版本。上面的[快速示例](../../examples/quickstart.json)使用 v1 的固定两步；原有的[命令节点示例](../../examples/two-step.json)在工作目录调用 `sh`，Windows 使用它之前须自行准备可用的 shell 或改为本机命令。

要连接 OpenAI 兼容模型，使用 v2 工作流的 `model` 配置，提供模型名和服务 `base_url`，按需用 `api_key_env` 指向保存凭据的环境变量。凭据值不写入工作流文件；模型配置、工具与边界见[模型适配设计](../11-model-adapter.md)。[模型工作流示例](../../examples/model-two-step.json)及[模型验收步骤](../testing/phase3-model.md)说明本地服务、工具调用和产物核对；模型服务地址和凭据需按自己的环境调整。

命令节点直接执行配置中的 `argv`，不会自动套用 shell，命令从会话绑定的工作目录运行。运行前应检查工作流中的命令、工作目录和可能产生的文件变更。各节点、连线和配置格式见[首版契约](../10-contracts.md#配置格式)。

## 会话状态与恢复

以下命令中的 `jig` 表示安装的可执行文件；Windows PowerShell 可用 `& "$install\jig.exe"`。将 `DB`、`SESSION_ID`、`CURRENT_REVISION` 等替换为实际值。

```text
jig --db DB session status --session SESSION_ID
jig --db DB session events --session SESSION_ID --format jsonl
jig --db DB session failure --session SESSION_ID
```

每次会话变更都要使用最新 `revision`；遇到 `conflict` 先重新读取状态，再判断是否执行。`paused` 表示一个完整步骤已提交，可用 `session resume --session SESSION_ID --revision CURRENT_REVISION` 继续。也可退出 TUI，之后用相同数据库和会话 ID 重新打开。

失败时查看 `session failure` 返回的诊断与 `failure.recovery`。模型或只读工具等可恢复失败可以显式执行 `session retry --session SESSION_ID --revision CURRENT_REVISION`，再用返回的新修订执行 `session resume`。如果显示 `pending_confirmation`，先核实外部动作是否已经发生：结果已知时，用 `session confirm --session SESSION_ID --revision CURRENT_REVISION --action ACTION_KEY --result RESULT.json` 记录真实结果；确认需要重跑时，使用 `session retry --session SESSION_ID --revision CURRENT_REVISION --action ACTION_KEY` 授权一次重试。确认或重试只更新状态，不会自动推进；再用返回的新修订继续。`RESULT.json` 的格式见[失败与恢复契约](../10-contracts.md#阶段-3-失败与恢复)。按 `on_failure: stop` 结束的命令失败是终态，不可用上述重试恢复。

历史检查点的查询、回退与分叉见[会话历史](../12-session-history.md)，上下文摘要与来源查询见[上下文压缩](../12-context-compression.md)。检查点不会撤销工作目录中已经发生的外部副作用。

## Linux 网页编辑器与 HTTP 后端

Linux 归档中的 `web/dist` 必须保留在 `jig` 旁边的相对位置。使用与 CLI 相同的数据库启动临时编辑器：

```sh
"$install_dir/jig" --db "$db" editor
```

命令默认只在本机 loopback 随机端口监听，尝试打开浏览器。可在网页编辑图或 JSON、校验并发布；最后一个页面主动关闭后服务会回收，也可按 Ctrl+C 停止。资源缺失时恢复归档的 `web/dist`，或传入 `--assets DIR`。网页开发时可在源码目录运行 `pnpm --dir web run dev`；交付时使用打包的同源编辑服务。独立后端另行启动和停止：

```sh
"$install_dir/jig" --db "$db" serve
```

后端默认地址为 `127.0.0.1:8080`，Ctrl+C 停止。在另一个终端可用 `curl -fsS http://127.0.0.1:8080/healthz` 检查服务。TUI 可用 `jig tui --server http://127.0.0.1:8080 --workdir /path/on/linux` 连接；跨机器连接可将 Linux 服务的 loopback 端口经 SSH 转发到客户端本机。远程新会话的 `--workdir` 按 Linux 服务端路径解释；省略时采用服务端启动目录。非 loopback 暴露不属于首版承诺。HTTP 路由、JSON 调用与事件续传见[HTTP 服务契约](../10-contracts.md#阶段-4-http-服务)。

## 升级与常见问题

升级前停止正在使用该安装目录的 Jig 进程，备份数据库和会话工作目录，再将新归档解压到独立的新程序目录，保持 Linux `jig` 与 `web/dist` 的相对位置。切换到新程序后使用原来的 `--db` 路径及会话 ID 查询、恢复；不要把数据库放进待替换的程序目录。已保存会话继续绑定原工作流版本。三平台候选包的安装替换和旧会话恢复证据见[阶段 7 验收](../testing/phase7.md#三平台原生发布包结果)。

- `not_found` 或没有活跃工作流：检查 `--db` 是否指向原数据库、会话 ID 是否正确，默认工作流会在首次创建时初始化；自定义工作流需先发布。
- `conflict`：另一操作已使用该修订或持有推进锁。先查最新状态、事件和失败信息，再以最新修订决定是否操作。
- `pending_confirmation`：动作结果未知；按上面的确认或显式重试流程处理，避免误重跑已有副作用。
- 找不到编辑器资源：确认使用 Linux 包且 `web/dist` 与程序相邻，或通过 `--assets` 指向资源；恢复资源后重新启动。
- 模型请求失败：检查模型服务、地址和凭据环境变量，再查询失败诊断并按可用恢复操作处理。默认固定响应示例不依赖模型。
- 默认数据库位于可执行文件旁的 `state.db`；可使用 `--db PATH` 或 `JIG_DB` 选择持久位置。旧版默认库位于 `$XDG_DATA_HOME/jig/state.db`，未设置时为用户主目录下 `.local/share/jig/state.db`。检测到旧库时 Jig 会要求显式选择，避免误建空库。停止所有使用该库的 Jig 进程后，可运行 `jig migrate-db OLD_PATH NEW_PATH` 创建 SQLite 一致性备份；目标必须不存在，源库会保留。之后通过 `--db NEW_PATH` 或 `JIG_DB` 使用它。替换程序目录前应备份库或将其迁到持久目录。数据库应使用具有本机锁和文件身份语义的文件系统。
- `jig config` 显示运行配置及来源，优先级为显式参数、`JIG_` 环境变量、默认值。模型配置用于默认工作流的新会话；自定义工作流仍以发布的模型设置为准。

更完整的命令、退出码与事件格式见[首版契约](../10-contracts.md#事件与集成-cli)；项目文档从[文档地图](../README.md)进入。
