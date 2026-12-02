# Jig 项目协作规则

1. 先读 [文档地图](docs/README.md)和[执行清单](todo.todo)。进入某阶段时再细化该阶段的步骤。
2. 涉及用户行为或接口的变更，先更新需求或架构契约，再实现和验证。界面复用核心行为，Go 核心独立于 CLI、HTTP、TUI 和网页。
3. 保持工作流阶段可观察、恢复路径可验证。变更会话推进、外部命令或配置发布时，覆盖失败和重试语义。
4. 从 [README](README.md)运行对应的检查。采用 Conventional Commits，保留类型前缀，提交的标题和正文用中文。提交范围与改动目的保持一致。
5. Skill 使用 Codex 用户目录中的安装版本。若本地存在 `.cairn/config.yaml`，按已安装的知识管理 Skill 更新本地记录，项目契约以 `docs/` 为准。

目录级文档与代码约束见相应目录的 `AGENTS.md`；核心用例的架构与契约见[架构总纲](docs/00-architecture.md)和[首版契约](docs/10-contracts.md)。
