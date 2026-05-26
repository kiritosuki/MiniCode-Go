package agent

import (
	"fmt"
	"strings"

	"github.com/kirito/minicode-go/internal/storage"
	"github.com/kirito/minicode-go/internal/tool"
)

type TurnCallbacks struct {
	OnToolStart  func(name string, input any)
	OnToolResult func(name, output string, isError bool)
	OnAssistant  func(content string)
	OnProgress   func(content string)
}

type TurnOptions struct {
	Model       ModelAdapter
	Tools       *tool.Registry
	Messages    []ChatMessage
	CWD         string
	ToolContext tool.Context
	ResultStore *storage.ReplacementState
	MaxSteps    int
	Callbacks   TurnCallbacks
}

func RunTurn(opts TurnOptions) []ChatMessage {
	maxSteps := opts.MaxSteps
	if maxSteps <= 0 {
		maxSteps = 32
	}
	messages := append([]ChatMessage{}, opts.Messages...)
	emptyRetries := 0
	recoverableThinkingRetries := 0
	toolErrors := 0
	sawToolResult := false
	appendThinking := func(blocks []ThinkingBlock) {
		if len(blocks) > 0 {
			messages = append(messages, ChatMessage{Role: "assistant_thinking", Blocks: blocks})
		}
	}
	pushUser := func(content string) { messages = append(messages, ChatMessage{Role: "user", Content: content}) }
	withUsage := func(msg ChatMessage, usage *ProviderUsage) ChatMessage {
		if usage != nil && (msg.Role == "assistant" || msg.Role == "assistant_progress" || msg.Role == "assistant_tool_call") {
			msg.ProviderUsage = usage
		}
		return msg
	}
	for step := 0; step < maxSteps; step++ {
		next, err := opts.Model.Next(messages)
		if err != nil {
			content := "请求失败: " + err.Error()
			if opts.Callbacks.OnAssistant != nil {
				opts.Callbacks.OnAssistant(content)
			}
			return append(messages, ChatMessage{Role: "assistant", Content: content})
		}
		if next.Type == "assistant" {
			content := strings.TrimSpace(next.Content)
			// 某些兼容接口在截断或暂停时可能只给 stop reason 而没有文本。
			// 这类空响应可以继续请求一次，而不是直接结束任务。
			if isRecoverableThinkingStop(content == "", next.Diagnostics) && recoverableThinkingRetries < 3 {
				recoverableThinkingRetries++
				progress := "模型返回空的可恢复响应，正在继续请求后续步骤..."
				continuation := "Resume from the previous interrupted response and continue the task immediately. Produce the next concrete tool call, code change, or an explicit <final> answer only if the task is complete."
				if next.Diagnostics.StopReason == "max_tokens" || next.Diagnostics.StopReason == "length" {
					progress = "模型响应被 token 上限截断，正在继续请求后续步骤..."
					continuation = "Your previous response hit the token limit before producing the next actionable step. Resume immediately and continue with the next concrete tool call, code change, or an explicit <final> answer only if the task is complete. Do not repeat the earlier plan."
				}
				if opts.Callbacks.OnProgress != nil {
					opts.Callbacks.OnProgress(progress)
				}
				messages = append(messages, ChatMessage{Role: "assistant_progress", Content: progress})
				pushUser(continuation)
				continue
			}
			if content == "" && emptyRetries < 2 {
				emptyRetries++
				if sawToolResult {
					pushUser("Your last response was empty after recent tool results. Continue immediately by trying the next concrete step, adapting to any tool errors, or giving an explicit <final> answer only if the task is complete.")
				} else {
					pushUser("Your last response was empty. Continue immediately with concrete tool calls, code changes, or an explicit <final> answer only if the task is complete.")
				}
				continue
			}
			if content == "" {
				content = "模型返回空响应，已停止当前回合。请重试，或要求模型继续。"
				if sawToolResult && toolErrors > 0 {
					content = fmt.Sprintf("工具执行后模型返回空响应，已停止当前回合。最近有 %d 个工具报错；请重试、调整命令，或让模型改用其他方案。", toolErrors)
				} else if sawToolResult {
					content = "工具执行后模型返回空响应，已停止当前回合。请重试，或要求模型继续完成剩余步骤。"
				}
				if diag := formatDiagnostics(next.Diagnostics); diag != "" {
					content += diag
				}
			}
			appendThinking(next.ThinkingBlocks)
			if next.Kind == "progress" {
				if opts.Callbacks.OnProgress != nil {
					opts.Callbacks.OnProgress(content)
				}
				messages = append(messages, withUsage(ChatMessage{Role: "assistant_progress", Content: content}, next.Usage))
				pushUser("Continue immediately from your <progress> update with concrete tool calls, code changes, or an explicit <final> answer only if the task is complete.")
				continue
			}
			if opts.Callbacks.OnAssistant != nil {
				opts.Callbacks.OnAssistant(content)
			}
			return append(messages, withUsage(ChatMessage{Role: "assistant", Content: content}, next.Usage))
		}
		appendThinking(next.ThinkingBlocks)
		if strings.TrimSpace(next.Content) != "" {
			if next.ContentKind == "progress" {
				if opts.Callbacks.OnProgress != nil {
					opts.Callbacks.OnProgress(next.Content)
				}
				messages = append(messages, withUsage(ChatMessage{Role: "assistant_progress", Content: next.Content}, next.Usage))
				pushUser("Continue immediately from your <progress> update with concrete tool calls, code changes, or an explicit <final> answer only if the task is complete.")
			} else {
				if opts.Callbacks.OnAssistant != nil {
					opts.Callbacks.OnAssistant(next.Content)
				}
				messages = append(messages, ChatMessage{Role: "assistant", Content: next.Content})
			}
		}
		if len(next.Calls) == 0 && next.ContentKind != "progress" {
			return messages
		}
		type executed struct {
			call   ToolCall
			result tool.Result
			msg    ChatMessage
		}
		var results []executed
		// 工具结果先执行并落盘压缩，随后再追加内部 tool_call/tool_result 事件。
		for _, call := range next.Calls {
			if opts.Callbacks.OnToolStart != nil {
				opts.Callbacks.OnToolStart(call.ToolName, call.Input)
			}
			result := opts.Tools.Execute(call.ToolName, call.Input, opts.ToolContext)
			sawToolResult = true
			if !result.OK {
				toolErrors++
			}
			if opts.Callbacks.OnToolResult != nil {
				opts.Callbacks.OnToolResult(call.ToolName, result.Output, !result.OK)
			}
			replaced := storage.ReplaceLargeToolResult(storage.ResultContent{ToolUseID: call.ID, ToolName: call.ToolName, Content: result.Output}, opts.ResultStore, 0)
			msg := ChatMessage{Role: "tool_result", ToolUseID: call.ID, ToolName: call.ToolName, Content: replaced.Content, IsError: !result.OK}
			results = append(results, executed{call: call, result: result, msg: msg})
		}
		for i, r := range results {
			usage := (*ProviderUsage)(nil)
			if i == len(results)-1 {
				usage = next.Usage
			}
			messages = append(messages, withUsage(ChatMessage{Role: "assistant_tool_call", ToolUseID: r.call.ID, ToolName: r.call.ToolName, Input: r.call.Input}, usage))
		}
		toolContents := make([]storage.ResultContent, 0, len(results))
		for _, r := range results {
			toolContents = append(toolContents, storage.ResultContent{ToolUseID: r.msg.ToolUseID, ToolName: r.msg.ToolName, Content: r.msg.Content})
		}
		toolContents = storage.ApplyToolResultBudget(toolContents, opts.ResultStore, 0)
		for i, content := range toolContents {
			msg := results[i].msg
			msg.Content = content.Content
			messages = append(messages, msg)
		}
		for _, r := range results {
			if r.result.AwaitUser {
				question := strings.TrimSpace(r.result.Output)
				if question != "" {
					if opts.Callbacks.OnAssistant != nil {
						opts.Callbacks.OnAssistant(question)
					}
					messages = append(messages, ChatMessage{Role: "assistant", Content: question})
				}
				return messages
			}
		}
	}
	content := "达到最大工具步数限制，已停止当前回合。"
	if opts.Callbacks.OnAssistant != nil {
		opts.Callbacks.OnAssistant(content)
	}
	return append(messages, ChatMessage{Role: "assistant", Content: content})
}

func isRecoverableThinkingStop(isEmpty bool, diag StepDiagnostics) bool {
	if !isEmpty {
		return false
	}
	if diag.StopReason != "pause_turn" && diag.StopReason != "max_tokens" && diag.StopReason != "length" {
		return false
	}
	if diag.StopReason == "max_tokens" || diag.StopReason == "length" {
		return true
	}
	for _, typ := range diag.BlockTypes {
		if typ == "thinking" {
			return true
		}
	}
	for _, typ := range diag.IgnoredBlockTypes {
		if typ == "thinking" {
			return true
		}
	}
	return false
}

func formatDiagnostics(diag StepDiagnostics) string {
	var parts []string
	if diag.StopReason != "" {
		parts = append(parts, "stop_reason="+diag.StopReason)
	}
	if len(diag.BlockTypes) > 0 {
		parts = append(parts, "blocks="+strings.Join(diag.BlockTypes, ","))
	}
	if len(diag.IgnoredBlockTypes) > 0 {
		parts = append(parts, "ignored="+strings.Join(diag.IgnoredBlockTypes, ","))
	}
	if len(parts) == 0 {
		return ""
	}
	return " 诊断信息: " + strings.Join(parts, "; ") + "。"
}
