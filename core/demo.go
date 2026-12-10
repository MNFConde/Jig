package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"jig/session"
	"jig/workflow"
)

var errMockFailure = errors.New("simulated demo failure")

// mockInputResponse is the deterministic in-process response to a demo input request.
func mockInputResponse(state session.Session, turns []session.InputTurn, text string) session.InputDecision {
	if state.Clarification != nil {
		return session.InputDecision{Kind: "conversation", Text: "[模拟] 已收到补充信息。这是固定演示回复；用 /task 描述任务可体验执行。"}
	}
	if strings.Contains(text, "处理一下") || strings.Contains(text, "不清楚") {
		return session.InputDecision{Kind: "clarification", Text: "[模拟] 请说明想了解什么，或用 /task 写明要演示的任务。"}
	}
	if len(turns) > 0 {
		return session.InputDecision{Kind: "conversation", Text: "[模拟] 已收到这一轮输入。演示使用固定回复，可以继续对话或用 /task 启动任务。"}
	}
	return session.InputDecision{Kind: "conversation", Text: "[模拟] 你好！这是固定回复。可以继续对话，或用 /task 启动演示任务。"}
}

// mockAgent supplies fixed API-style responses and emits only simulated tool events.
func mockAgent(failedBefore bool) workflow.Agent {
	return func(ctx context.Context, input workflow.AgentInput) (string, error) {
		if input.Kind == workflow.KindSplit {
			return `{"steps":[{"id":"inspect","title":"模拟检查"},{"id":"review","title":"模拟复核"}]}`, nil
		}
		if input.Kind == workflow.KindPlan {
			return "[模拟] 已生成固定的两步演示计划。", nil
		}
		if input.NodeID == "work" {
			for _, fragment := range []string{"[模拟] 正在生成演示结果…", "这是预设的流式片段。"} {
				if input.EmitOutput != nil {
					input.EmitOutput(fragment)
				}
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-time.After(80 * time.Millisecond):
				}
			}
			if input.EmitEvent != nil {
				if err := input.EmitEvent("mock_tool_call", map[string]any{"simulated": true, "tool": "sample_lookup", "arguments": "固定演示数据"}); err != nil {
					return "", err
				}
				if err := input.EmitEvent("mock_tool_result", map[string]any{"simulated": true, "tool": "sample_lookup", "result": "预设结果：示例检查完成"}); err != nil {
					return "", err
				}
			}
			if input.Step == 2 && !failedBefore && strings.Contains(strings.Join(input.Messages, "\n"), "模拟失败") {
				return "", errMockFailure
			}
			return "[模拟] 示例检查完成，工具结果为预设数据。", nil
		}
		return "[模拟] 复核完成，以上内容均为固定演示。", nil
	}
}
