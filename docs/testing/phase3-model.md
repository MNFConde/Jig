---
type: verification
status: active
summary: "阶段 3 计划、真实模型、工具和审查子 Agent 的验收"
updated: 2026-12-03
---

# 阶段 3 · 计划与执行验收

## 复跑

验收使用 llama.cpp v1.1.0 的本地 OpenAI 兼容服务和 Qwen3-1.7B 的 Q8_0 权重。[llama.cpp 源码版本](https://github.com/ggml-org/llama.cpp/tree/v1.1.0)、[模型权重版本](https://huggingface.co/Qwen/Qwen3-1.7B-GGUF/tree/90862c4b9d2787eaed51d12237eafdfe7c5f6077)

用已构建的 `llama-server` 启动模型，将 `MODEL_FILE` 指向该权重文件。

```sh
llama-server --host 127.0.0.1 --port 18127 --alias jig-local \
  --model "$MODEL_FILE" --jinja --reasoning off --threads 4 \
  --ctx-size 4096 --parallel 1 --n-predict 256 --temp 0 --no-webui
```

在仓库根目录运行。

```sh
go test ./workflow . ./modeladapter
go build -o bin/jig ./cmd/jig
bash examples/run-model-two-step.sh ./bin/jig
```

脚本生成独立的临时数据库和工作目录，在不同 CLI 进程中推进两步。它核对第一次返回 `paused`，第二次返回 `completed`，规划与拆分各一次，两次成功的测试命令以及每步的沉淀事件。运行目录保留模型调用日志、事件流和测试产物。[验收脚本](../../examples/run-model-two-step.sh)

## 结果

2026-12-03 完成 Linux amd64 实测。模型生成 `inspect_source`、`verify_summary` 两个步骤。工作流版本为 `sha256:d0d974409e6949989e5ee66139b672be8dd642be137f4cba9f3c0d951ed8aa79`。第一进程以 revision 2 暂停，第二进程保持同一绑定版本并以 revision 3 完成。

- 事件中规划、拆分各一次，两个步骤都完成。两次配置命令退出码均为 0，输出含 `TEST_OK: Acceptance marker: JIG_MODEL_TOOL_OK`。
- 跟踪中 `read_file` 成功 5 次，特化审查子 Agent 成功 4 次，其中一次由 `review` 节点发起。两步都保存了沉淀摘要事件，工作目录的 `acceptance-artifact.txt` 内容为 `MODEL_ACCEPTANCE`。
- Go 检查、网页检查及 Go 竞态测试通过。OpenAI 兼容协议的自动测试另覆盖单次拆分、工具往返、超时、凭据脱敏和文件路径隔离。
