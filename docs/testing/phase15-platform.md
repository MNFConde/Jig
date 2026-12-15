---
type: verification
status: active
summary: "阶段 9、T 与阶段 15 的三平台验收范围"
updated: 2026-12-15
---

# 三平台核对

[阶段 9](phase9.md)和[阶段 T](phase-t.md)以 5a1f571 为共同基线。后续用阶段 12 的 db8c8a8 交叉核对。下表链接均为已完成的历史运行。本轮按推送的 main 提交核对同名工作流，新增检查以本轮运行结果为准。

| 范围 | 阶段 9、T | 阶段 12 | 阶段 15 检查 |
| --- | --- | --- | --- |
| 核心、权限 | [三平台通过](https://github.com/MNFConde/Jig/actions/runs/49139154743) | [通过](https://github.com/MNFConde/Jig/actions/runs/49323884191) | 原生凭据读写清理、快照脱敏、宿主与终端传输测试 |
| 打包、终端 | [三平台通过](https://github.com/MNFConde/Jig/actions/runs/49139154794) | [通过](https://github.com/MNFConde/Jig/actions/runs/49323882540) | 解包后 PTY 或 ConPTY、旧版升级、换回旧版后只读核对备份 |
| 远程连接 | [通过](https://github.com/MNFConde/Jig/actions/runs/49139154803) | [通过](https://github.com/MNFConde/Jig/actions/runs/49323882465) | Linux guest 和 Windows、macOS 客户端，覆盖断线恢复与会话隔离 |

Linux 和 macOS 验证私有 Unix 套接字及目录权限，Windows 验证宿主和客户端明确拒绝不支持的连接。Windows 可使用原发布包和远程 Jig TUI。三平台安装包仍为 Jig，原生 Crush 双终端完整演练仅在 Linux 执行。Windows 尚无等价的新宿主本地传输，不能据此切换三平台默认入口。人工体验与 real_model 留在阶段 16。
