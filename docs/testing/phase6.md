---
type: test-record
status: active
summary: "阶段 6 浏览器编辑器、发布和临时服务回收验收"
updated: 2026-12-03
---

# 阶段 6 浏览器验收

使用 Chromium headless 和 Playwright 连接真实编辑器 HTTP 服务；没有使用 DOM 模拟器。浏览器通过 CDP 建立独立 Chromium 进程，并在异常断连场景用 `SIGKILL` 终止进程，确保不发送页面关闭信号。

## 复跑

在支持可执行文件和符号链接的 Linux 文件系统检出项目，安装网页依赖并构建静态资源。`PLAYWRIGHT_CORE` 可指定临时安装的 Playwright Core ESM 入口，Chromium 路径可用 `CHROMIUM_BIN` 覆盖。

```sh
cd web
pnpm install --frozen-lockfile
pnpm run check
cd ..
go build -o /tmp/jig-phase6 ./cmd/jig
npm install --prefix /tmp/jig-browser playwright-core
PLAYWRIGHT_CORE=/tmp/jig-browser/node_modules/playwright-core/index.mjs \
  JIG_BIN=/tmp/jig-phase6 \
  node docs/testing/phase6-browser.mjs
```

验收脚本通过 `mkdtemp` 在系统临时目录下创建本次运行专属目录，数据库和 Chromium profile 都放在该目录中；不接受用户指定的数据库删除路径。退出时只清理这次创建的目录。脚本先发布 `examples/two-step.json` 并创建旧会话，再启动独立 Agent HTTP 服务及两个临时编辑服务。脚本结束时会停止 Agent 服务；断言失败时退出码非零。默认 Chromium 路径为 `/usr/bin/chromium`。

## 已验证行为

| 验收项 | 实际结果 |
| --- | --- |
| 初始图与节点选择、改名 | 画布显示 5 个节点；节点 ID 修改同步更新 JSON。 |
| ID 编辑中清空和提交 | 真 Chromium 中 Ctrl+A/Backspace 后画布和原 ID 仍保留；空值提交显示诊断。逐字重新输入后按 Enter，节点、`start` 和对应边引用一起更新。点击校验前的失焦也会提交待编辑 ID。 |
| ID 重名处理 | 改为已有 ID 时显示诊断并恢复原 ID；节点、`start` 和边引用保持有效且未被误改。 |
| 节点及参数编辑 | 可新增节点、改成 `command`、逐项修改 argv。 |
| 图连线交互 | 从节点 handle 拖动创建连线；选择连线后修改目标节点，JSON 保持更新。 |
| JSON 文件与扩展字段 | 通过文件选择加载 JSON；不支持的 schema 原文保留且图视图显示诊断；有效定义中的未知字段在图编辑后仍保留。 |
| v2 模型字段 | `model`、`base_url`、`timeout_ms`、`api_key_env` 均在真实表单中正确显示。 |
| 校验和发布 | 缺失起始节点的定义被核心校验拒绝；校验成功前发布按钮禁用；修正后校验成功并发布。 |
| 新旧会话版本 | 发布的新会话绑定新版本；发布前创建的旧会话仍绑定原版本。 |
| 多页主动关闭 | 两个页面分别登记；关闭一页后服务继续提供页面；关闭末页后 **1.58 秒**内停止监听。 |
| 异常断连 | 强制杀死 Chromium 进程后，未续租页面在 **14.03 秒**内被回收且编辑服务停止。 |
| Agent 服务隔离 | 编辑服务停止后，独立 Agent 服务的 `/healthz` 仍返回 200。 |

本次实测的旧会话版本为 `sha256:9580828396007ea7cfee27fb1e14743c6e47ffd0907eaa35a451acdd7307c54a`；发布版本为 `sha256:bdb25f1a18e7a3811f67b128cc0ab7957719cff6356b7b426b15f70c96b5b95c`，CLI 创建的新会话版本与发布版本一致。

## 环境和结果

- Linux amd64，Go `go1.27.4`，Node.js `v24.22.3`，Chromium `156.0.8078.114`，项目 pnpm `11.25.0`，React Flow `12.12.0`。
- `web` 的 TypeScript 检查和 Vite build 通过。Vite 提示 React Flow 的 `use client` 模块指令不会保留；本项目是纯客户端 Vite 应用，该提示不影响构建或运行。
- 浏览器控制台有一次预期的 HTTP 400（故意提交无效工作流的校验响应）和一次 favicon 404；编辑器操作、租约请求和关闭均按预期完成。

完整可复跑浏览器步骤见 [phase6-browser.mjs](phase6-browser.mjs)。
