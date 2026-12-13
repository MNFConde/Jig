---
type: verification
status: active
summary: "阶段 T 的范围、基线、自动化证据和待验项目"
updated: 2026-12-13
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
- [阶段 8](phase8.md) 和 [阶段 9](phase9.md) 的人工复核继续独立跟踪。代理操作 PTY 不计为人工抽查。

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

Windows amd64 和 macOS arm64 仅通过交叉编译。本次没有在这两个系统上运行原生 PTY/ConPTY，也没有进行三平台人工终端复核、真实凭据库或真实模型服务验收。需在各平台检查中文输入、粘贴、窄屏焦点、系统库锁定和重启复用。当前组件仍处于同一个 Go 包内，根模型通过嵌入字段协调跨页状态，编译器不会阻止直接访问。后续增删组件须复跑注册移除和迟到消息用例。
