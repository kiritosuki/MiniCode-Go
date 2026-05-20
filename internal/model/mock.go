package model

import (
	"strings"

	"github.com/kirito/minicode-go/internal/agent"
)

type Mock struct{}

func (Mock) Next(messages []agent.ChatMessage) (agent.AgentStep, error) {
	var last string
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			last = messages[i].Content
			break
		}
	}
	if strings.Contains(last, "list") || strings.Contains(last, "文件") {
		return agent.AgentStep{Type: "tool_calls", Calls: []agent.ToolCall{{ID: "mock-list", ToolName: "list_files", Input: map[string]any{"path": "."}}}, Content: "我先查看当前目录。", ContentKind: "progress"}, nil
	}
	return agent.AgentStep{Type: "assistant", Content: "Mock 模式已收到请求。配置真实 Anthropic 兼容接口后即可执行完整 agent loop。", Kind: "final"}, nil
}
