package compact

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/kirito/minicode-go/internal/agent"
)

type Accounting struct {
	TotalTokens         int
	ProviderUsageTokens int
	EstimatedTokens     int
	Source              string
	IsExact             bool
	Stale               bool
	Reason              string
}

type Stats struct {
	EstimatedTokens     int
	TotalTokens         int
	ProviderUsageTokens int
	ContextWindow       int
	EffectiveInput      int
	Utilization         float64
	WarningLevel        string
	Accounting          Accounting
}

func EstimateMessageTokens(msg agent.ChatMessage) int {
	ratio := map[string]float64{
		"system": 3.5, "user": 3.0, "assistant_thinking": 3.0,
		"assistant": 3.5, "assistant_progress": 3.5,
		"assistant_tool_call": 2.5, "tool_result": 2.0,
		"context_summary": 3.5, "snip_boundary": 3.5,
	}[msg.Role]
	if ratio == 0 {
		ratio = 3.0
	}
	return int(math.Ceil(float64(contentLength(msg)) / ratio))
}

func EstimateMessagesTokens(messages []agent.ChatMessage) int {
	total := 0
	for _, msg := range messages {
		total += EstimateMessageTokens(msg)
	}
	return total
}

func TokenCount(messages []agent.ChatMessage) Accounting {
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.ProviderUsage == nil || msg.UsageStale {
			continue
		}
		if msg.Role != "assistant" && msg.Role != "assistant_progress" && msg.Role != "assistant_tool_call" {
			continue
		}
		tail := EstimateMessagesTokens(messages[i+1:])
		source := "provider_usage"
		if tail > 0 {
			source = "provider_usage_plus_estimate"
		}
		return Accounting{TotalTokens: msg.ProviderUsage.TotalTokens + tail, ProviderUsageTokens: msg.ProviderUsage.TotalTokens, EstimatedTokens: tail, Source: source, IsExact: tail == 0}
	}
	estimated := EstimateMessagesTokens(messages)
	return Accounting{TotalTokens: estimated, EstimatedTokens: estimated, Source: "estimate_only", Reason: "no provider usage available"}
}

func ComputeStats(messages []agent.ChatMessage, model string) Stats {
	window := modelContextWindow(model)
	accounting := TokenCount(messages)
	util := math.Min(1, float64(accounting.TotalTokens)/float64(window.effectiveInput))
	level := "normal"
	switch {
	case util >= 0.95:
		level = "blocked"
	case util >= 0.85:
		level = "critical"
	case util >= 0.50:
		level = "warning"
	}
	return Stats{EstimatedTokens: accounting.EstimatedTokens, TotalTokens: accounting.TotalTokens, ProviderUsageTokens: accounting.ProviderUsageTokens, ContextWindow: window.contextWindow, EffectiveInput: window.effectiveInput, Utilization: util, WarningLevel: level, Accounting: accounting}
}

func MarkUsageStale(msg agent.ChatMessage, reason string) agent.ChatMessage {
	if msg.ProviderUsage != nil && (msg.Role == "assistant" || msg.Role == "assistant_progress" || msg.Role == "assistant_tool_call") {
		msg.UsageStale = true
		msg.UsageStaleWhy = reason
	}
	return msg
}

func contentLength(msg agent.ChatMessage) int {
	switch msg.Role {
	case "system", "user", "assistant", "assistant_progress", "tool_result", "context_summary", "snip_boundary":
		return len(msg.Content)
	case "assistant_thinking":
		data, _ := json.Marshal(msg.Blocks)
		return len(data)
	case "assistant_tool_call":
		data, _ := json.Marshal(msg.Input)
		return len(data)
	default:
		return 0
	}
}

type windowInfo struct{ contextWindow, outputReserve, effectiveInput int }

func modelContextWindow(model string) windowInfo {
	type rule struct {
		patterns      []string
		contextWindow int
		outputReserve int
	}
	rules := []rule{
		{[]string{"claude-opus-4-6", "claude opus 4.6", "opus-4-6"}, 200000, 16000},
		{[]string{"claude-sonnet-4-6", "claude sonnet 4.6", "sonnet-4-6"}, 200000, 16000},
		{[]string{"claude-haiku-4-5", "claude haiku 4.5", "haiku-4-5"}, 200000, 16000},
		{[]string{"claude-opus-4-1", "claude opus 4.1", "opus-4-1", "claude-opus-4", "claude opus 4", "opus-4"}, 200000, 16000},
		{[]string{"claude-sonnet-4", "claude sonnet 4", "sonnet-4"}, 200000, 16000},
		{[]string{"claude-3-7-sonnet", "claude 3.7 sonnet", "3-7-sonnet"}, 200000, 8192},
		{[]string{"claude-3-5-sonnet", "claude 3.5 sonnet", "3-5-sonnet", "claude-3-sonnet"}, 200000, 8192},
		{[]string{"claude-3-5-haiku", "claude 3.5 haiku", "3-5-haiku"}, 200000, 8192},
		{[]string{"claude-3-opus", "claude 3 opus"}, 200000, 4096},
		{[]string{"claude-3-haiku", "claude 3 haiku"}, 200000, 4096},
		{[]string{"gpt-5-codex", "gpt-5.4", "gpt-5.2", "gpt-5.1", "gpt-5"}, 128000, 16000},
		{[]string{"o4-mini", "o3", "o1-pro", "o1"}, 200000, 16000},
		{[]string{"gpt-4.1-mini", "gpt-4.1-nano", "gpt-4.1"}, 1047576, 16000},
		{[]string{"gpt-4o-mini", "gpt-4o"}, 128000, 16384},
		{[]string{"gpt-4"}, 128000, 8192},
		{[]string{"gemini-2.5-pro", "gemini 2.5 pro"}, 1048576, 16000},
		{[]string{"gemini-2.5-flash-lite", "gemini 2.5 flash-lite"}, 1048576, 16000},
		{[]string{"gemini-2.5-flash", "gemini 2.5 flash"}, 1048576, 16000},
		{[]string{"deepseek-reasoner"}, 128000, 16000},
		{[]string{"deepseek-chat"}, 128000, 4000},
	}
	normalized := strings.ToLower(strings.TrimSpace(model))
	for _, r := range rules {
		for _, pattern := range r.patterns {
			if strings.Contains(normalized, pattern) {
				return windowInfo{contextWindow: r.contextWindow, outputReserve: r.outputReserve, effectiveInput: r.contextWindow - r.outputReserve}
			}
		}
	}
	return windowInfo{contextWindow: 128000, outputReserve: 8000, effectiveInput: 120000}
}
