package compact

import (
	"strings"
	"testing"

	"github.com/kirito/minicode-go/internal/agent"
)

func TestEstimateMessageTokens(t *testing.T) {
	system := agent.ChatMessage{Role: "system", Content: "You are a helpful assistant."}
	if got := EstimateMessageTokens(system); got <= 0 || got >= 100 {
		t.Fatalf("system message should be small, got %d", got)
	}
	content := strings.Repeat("a", 100)
	toolResult := agent.ChatMessage{Role: "tool_result", ToolUseID: "1", ToolName: "read_file", Content: content}
	assistant := agent.ChatMessage{Role: "assistant", Content: content}
	if EstimateMessageTokens(toolResult) <= EstimateMessageTokens(assistant) {
		t.Fatalf("tool_result should estimate more tokens than assistant for same content")
	}
}

func TestTokenCountUsesProviderUsageBoundary(t *testing.T) {
	messages := []agent.ChatMessage{
		{Role: "system", Content: "System"},
		{Role: "user", Content: "Hello"},
		{Role: "assistant", Content: "Hi", ProviderUsage: &agent.ProviderUsage{InputTokens: 100, OutputTokens: 25, TotalTokens: 125, Source: "test"}},
	}
	got := TokenCount(messages)
	if got.Source != "provider_usage" || got.TotalTokens != 125 || !got.IsExact {
		t.Fatalf("unexpected accounting: %+v", got)
	}
}

func TestTokenCountAddsTailEstimate(t *testing.T) {
	tail := agent.ChatMessage{Role: "user", Content: strings.Repeat("x", 300)}
	messages := []agent.ChatMessage{
		{Role: "system", Content: "System"},
		{Role: "assistant", Content: "Previous", ProviderUsage: &agent.ProviderUsage{InputTokens: 700, OutputTokens: 100, TotalTokens: 800, Source: "test"}},
		tail,
	}
	got := TokenCount(messages)
	wantTail := EstimateMessagesTokens([]agent.ChatMessage{tail})
	if got.Source != "provider_usage_plus_estimate" || got.TotalTokens != 800+wantTail {
		t.Fatalf("unexpected accounting: %+v want tail %d", got, wantTail)
	}
}

func TestTokenCountIgnoresStaleUsage(t *testing.T) {
	messages := []agent.ChatMessage{
		{Role: "system", Content: "System"},
		{Role: "context_summary", Content: "Earlier summary", CompressedCount: 8},
		{Role: "assistant", Content: "Old", ProviderUsage: &agent.ProviderUsage{TotalTokens: 1050, Source: "test"}, UsageStale: true, UsageStaleWhy: "conversation was compacted"},
	}
	got := TokenCount(messages)
	if got.Source != "estimate_only" || got.TotalTokens == 1050 {
		t.Fatalf("stale usage should fall back to estimate: %+v", got)
	}
}

func TestComputeStatsUsesModelSpecificContextWindows(t *testing.T) {
	messages := []agent.ChatMessage{{Role: "user", Content: strings.Repeat("x", 250000)}}
	gotGPT := ComputeStats(messages, "gpt-4.1-mini")
	if gotGPT.ContextWindow != 1047576 || gotGPT.EffectiveInput != 1031576 {
		t.Fatalf("unexpected gpt-4.1 window: %+v", gotGPT)
	}
	gotUnknown := ComputeStats(messages, "unknown-model")
	if gotUnknown.ContextWindow != 128000 || gotUnknown.EffectiveInput != 120000 {
		t.Fatalf("unexpected unknown window: %+v", gotUnknown)
	}
}
