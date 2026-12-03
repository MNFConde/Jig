// Package modeladapter adapts immutable workflow model settings to an Eino ADK agent.
package modeladapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
	"jig/workflow"
)

var (
	ErrModelTimeout = errors.New("model request timed out")
	ErrSpecialist   = errors.New("specialist agent failed")
	ErrModelRequest = errors.New("model request failed")
	ErrReadTool     = errors.New("read-only tool failed")
)

const maxReadBytes = 64 * 1024
const defaultTimeoutMS = 30_000

// ForDefinition selects the real adapter when a v2 model snapshot is present,
// and preserves the fixed v1/offline behavior otherwise.
func ForDefinition(ctx context.Context, config *workflow.ModelConfig, workDir string) (workflow.Agent, error) {
	if config == nil {
		return workflow.FixedAgent, nil
	}
	return NewAgent(ctx, *config, workDir)
}

// NewAgent resolves only the credential reference at runtime. Snapshot contains
// no secret values and is safe to include in a workflow version.
func NewAgent(ctx context.Context, snapshot workflow.ModelConfig, workDir string) (workflow.Agent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := ""
	if snapshot.APIKeyEnv != "" {
		key = os.Getenv(snapshot.APIKeyEnv)
		if key == "" {
			return nil, fmt.Errorf("model credential environment variable %q is empty", snapshot.APIKeyEnv)
		}
	}
	timeoutMS := snapshot.TimeoutMS
	if timeoutMS == 0 {
		timeoutMS = defaultTimeoutMS
	}
	if timeoutMS < 1 {
		return nil, errors.New("model timeout_ms must be positive")
	}
	chatModel, err := openai.NewChatModel(ctx, &openai.ChatModelConfig{
		APIKey: key, Model: snapshot.Model, BaseURL: snapshot.BaseURL,
		Timeout: time.Duration(timeoutMS) * time.Millisecond,
	})
	if err != nil {
		return nil, errors.New("configure OpenAI-compatible model")
	}
	reader, err := readFileTool(workDir)
	if err != nil {
		return nil, fmt.Errorf("configure read-only file tool: %w", err)
	}
	subAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: "jig_review_specialist", Description: "Reviews requested files for correctness and risks",
		Instruction: "You are a read-only code review specialist. Use read_file when needed. Return concise findings with file paths. Never propose or claim to have made edits.",
		Model:       chatModel,
		ToolsConfig: adk.ToolsConfig{ToolsNodeConfig: compose.ToolsNodeConfig{Tools: []tool.BaseTool{reader}}},
	})
	if err != nil {
		return nil, errors.New("configure review specialist")
	}
	reviewTool := observedTool{delegate: adk.NewAgentTool(ctx, subAgent), name: "jig_review_specialist"}
	mainAgent, err := adk.NewChatModelAgent(ctx, &adk.ChatModelAgentConfig{
		Name: "jig_workflow_agent", Description: "Executes one configured Jig workflow stage",
		Instruction: "Follow the current workflow stage request. Keep every response under 40 words. You may inspect only files within the assigned work directory using read_file. On the review node, first call jig_review_specialist with JSON arguments containing a request string; cite its findings in your answer. You cannot modify files, run commands, or access the network.",
		Model:       chatModel,
		ToolsConfig: adk.ToolsConfig{ToolsNodeConfig: compose.ToolsNodeConfig{Tools: []tool.BaseTool{reader, reviewTool}}, EmitInternalEvents: true},
	})
	if err != nil {
		return nil, errors.New("configure workflow agent")
	}
	runner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: mainAgent})
	streamingRunner := adk.NewRunner(ctx, adk.RunnerConfig{Agent: mainAgent, EnableStreaming: true})
	return func(runCtx context.Context, input workflow.AgentInput) (string, error) {
		started := time.Now()
		if runCtx == nil {
			runCtx = context.Background()
		}
		request := makeRequest(input)
		callCtx, cancel := context.WithTimeout(runCtx, time.Duration(timeoutMS)*time.Millisecond)
		defer cancel()
		if input.Kind == workflow.KindSplit {
			started := time.Now()
			if input.EmitOutput == nil {
				response, err := chatModel.Generate(callCtx, []*schema.Message{
					{Role: schema.System, Content: "Return only JSON with shape {\"steps\":[{\"id\":\"…\",\"title\":\"…\"}]} and no other text."},
					schema.UserMessage(request),
				})
				if err != nil {
					logObservation(input, time.Since(started), "error", "model_request_failed")
					if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
						return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
					}
					return "", fmt.Errorf("%w: transport or response error", ErrModelRequest)
				}
				logObservation(input, time.Since(started), "ok", "")
				return response.Content, nil
			}
			stream, err := chatModel.Stream(callCtx, []*schema.Message{
				{Role: schema.System, Content: "Return only JSON with shape {\"steps\":[{\"id\":\"…\",\"title\":\"…\"}]} and no other text."},
				schema.UserMessage(request),
			})
			if err != nil {
				logObservation(input, time.Since(started), "error", "model_request_failed")
				if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
					return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
				}
				return "", fmt.Errorf("%w: transport or response error", ErrModelRequest)
			}
			defer stream.Close()
			var response strings.Builder
			for {
				chunk, recvErr := stream.Recv()
				if errors.Is(recvErr, io.EOF) {
					break
				}
				if recvErr != nil {
					logObservation(input, time.Since(started), "error", "model_request_failed")
					if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
						return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
					}
					return "", fmt.Errorf("%w: streaming response error", ErrModelRequest)
				}
				if chunk == nil || chunk.Content == "" {
					continue
				}
				response.WriteString(chunk.Content)
				if input.EmitOutput != nil {
					input.EmitOutput(chunk.Content)
				}
			}
			logObservation(input, time.Since(started), "ok", "")
			return response.String(), nil
		}
		selectedRunner := runner
		if input.EmitOutput != nil {
			selectedRunner = streamingRunner
		}
		iter := selectedRunner.Query(callCtx, request, adk.WithSessionValues(map[string]any{
			"jig_node_id": input.NodeID, "jig_step_id": input.StepID,
		}))
		var answer string
		for {
			event, ok := iter.Next()
			if !ok {
				break
			}
			if event.Err != nil {
				if errors.Is(event.Err, ErrSpecialist) {
					logObservation(input, time.Since(started), "error", "specialist_failed")
					return "", fmt.Errorf("%w: node %s", ErrSpecialist, input.NodeID)
				}
				if errors.Is(event.Err, ErrReadTool) {
					logObservation(input, time.Since(started), "error", "tool_failed")
					return "", fmt.Errorf("%w: node %s", ErrReadTool, input.NodeID)
				}
				if errors.Is(callCtx.Err(), context.DeadlineExceeded) || errors.Is(event.Err, context.DeadlineExceeded) {
					logObservation(input, time.Since(started), "error", "timeout")
					return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
				}
				logObservation(input, time.Since(started), "error", "model_request_failed")
				return "", fmt.Errorf("%w: Eino agent execution failed", ErrModelRequest)
			}
			if event.Output == nil || event.Output.MessageOutput == nil {
				continue
			}
			visible := event.AgentName == "jig_workflow_agent"
			output := event.Output.MessageOutput
			if output.IsStreaming && output.MessageStream != nil {
				var chunks []*schema.Message
				for {
					chunk, recvErr := output.MessageStream.Recv()
					if errors.Is(recvErr, io.EOF) {
						break
					}
					if recvErr != nil {
						logObservation(input, time.Since(started), "error", "model_request_failed")
						if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
							return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
						}
						return "", fmt.Errorf("%w: Eino stream failed", ErrModelRequest)
					}
					if chunk == nil {
						continue
					}
					chunks = append(chunks, chunk)
					if visible && output.Role == schema.Assistant && chunk.Content != "" && input.EmitOutput != nil {
						input.EmitOutput(chunk.Content)
					}
				}
				if visible && output.Role == schema.Assistant && len(chunks) > 0 {
					message, concatErr := schema.ConcatMessages(chunks)
					if concatErr != nil {
						return "", fmt.Errorf("concatenate model response: %w", concatErr)
					}
					answer = message.Content
				}
				continue
			}
			if !visible {
				continue
			}
			message, err := output.GetMessage()
			if err == nil && message != nil && message.Role == schema.Assistant {
				answer = message.Content
			}
		}
		if err := callCtx.Err(); err != nil {
			logObservation(input, time.Since(started), "error", "timeout")
			if errors.Is(err, context.DeadlineExceeded) {
				return "", fmt.Errorf("%w: node %s", ErrModelTimeout, input.NodeID)
			}
			return "", errors.New("Eino agent execution canceled")
		}
		logObservation(input, time.Since(started), "ok", "")
		return answer, nil
	}, nil
}

func makeRequest(input workflow.AgentInput) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Node: %s\nKind: %s\n", input.NodeID, input.Kind)
	if input.StepID != "" {
		fmt.Fprintf(&b, "Step ID: %s\nStep: %d\nTitle: %s\n", input.StepID, input.Step, input.StepTitle)
	}
	if input.Prompt != "" {
		fmt.Fprintf(&b, "Stage instructions:\n%s\n", input.Prompt)
	}
	if len(input.Plan) > 0 {
		encoded, _ := json.Marshal(input.Plan)
		fmt.Fprintf(&b, "Accepted plan: %s\n", encoded)
	}
	if len(input.Messages) > 0 {
		fmt.Fprintf(&b, "Prior workflow context:\n%s\n", strings.Join(input.Messages, "\n---\n"))
	}
	if input.TestResult != nil {
		encoded, _ := json.Marshal(input.TestResult)
		fmt.Fprintf(&b, "Command result:\n%s\n", encoded)
	}
	return b.String()
}

type readInput struct {
	Path string `json:"path" jsonschema_description:"Relative path within the workflow working directory"`
}

type readOutput struct {
	Content string `json:"content"`
}

func readFileTool(rootPath string) (tool.BaseTool, error) {
	return utils.InferTool("read_file", "Read a UTF-8 text file inside the assigned workflow working directory (read-only)",
		func(ctx context.Context, input *readInput) (*readOutput, error) {
			started := time.Now()
			status, failure := "error", "file_read_failed"
			byteCount := 0
			defer func() {
				sessionValues := adk.GetSessionValues(ctx)
				slog.InfoContext(ctx, "jig tool call", "tool", "read_file", "node_id", sessionValues["jig_node_id"], "step_id", sessionValues["jig_step_id"], "path", input.Path, "bytes", byteCount, "duration_ms", time.Since(started).Milliseconds(), "status", status, "error_code", failure)
			}()
			name := filepath.Clean(input.Path)
			if name == "." || filepath.IsAbs(input.Path) || name == ".." || strings.HasPrefix(name, ".."+string(filepath.Separator)) {
				failure = "path_outside_workdir"
				return nil, fmt.Errorf("%w: path must stay inside the working directory", ErrReadTool)
			}
			root, err := os.OpenRoot(rootPath)
			if err != nil {
				return nil, fmt.Errorf("%w: working directory could not be opened", ErrReadTool)
			}
			defer root.Close()
			file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				return nil, fmt.Errorf("%w: file could not be read", ErrReadTool)
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				failure = "not_regular_file"
				return nil, fmt.Errorf("%w: path is not a regular file", ErrReadTool)
			}
			content, err := io.ReadAll(io.LimitReader(file, maxReadBytes+1))
			if err != nil {
				return nil, fmt.Errorf("%w: file could not be read", ErrReadTool)
			}
			if len(content) > maxReadBytes {
				failure = "file_too_large"
				return nil, fmt.Errorf("%w: file exceeds the %d-byte read limit", ErrReadTool, maxReadBytes)
			}
			byteCount, status, failure = len(content), "ok", ""
			return &readOutput{Content: string(content)}, nil
		})
}

type observedTool struct {
	delegate tool.BaseTool
	name     string
}

func (t observedTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	return t.delegate.Info(ctx)
}
func (t observedTool) InvokableRun(ctx context.Context, args string, opts ...tool.Option) (string, error) {
	started := time.Now()
	values := adk.GetSessionValues(ctx)
	result, err := t.delegate.(tool.InvokableTool).InvokableRun(ctx, args, opts...)
	if err != nil {
		slog.WarnContext(ctx, "jig specialist call failed", "agent", t.name, "node_id", values["jig_node_id"], "step_id", values["jig_step_id"], "duration_ms", time.Since(started).Milliseconds(), "error_code", "specialist_failed")
		return "", fmt.Errorf("%w: sub-agent callback failed", ErrSpecialist)
	}
	slog.InfoContext(ctx, "jig specialist call completed", "agent", t.name, "node_id", values["jig_node_id"], "step_id", values["jig_step_id"], "duration_ms", time.Since(started).Milliseconds(), "status", "ok")
	return result, nil
}

func logObservation(input workflow.AgentInput, duration time.Duration, status, failure string) {
	attrs := []any{"node_id", input.NodeID, "step_id", input.StepID, "agent", "jig_workflow_agent", "duration_ms", duration.Milliseconds(), "status", status}
	if failure != "" {
		attrs = append(attrs, "error_code", failure)
	}
	slog.Info("jig model call", attrs...)
}
