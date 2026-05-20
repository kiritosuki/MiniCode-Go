package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/compact"
	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/tool"
)

type Anthropic struct {
	Tools      *tool.Registry
	LoadConfig func() (config.Runtime, error)
	Client     *http.Client
}

type contentBlock map[string]any

type anthropicMessage struct {
	Role    string         `json:"role"`
	Content []contentBlock `json:"content"`
}

func (a *Anthropic) Next(messages []agent.ChatMessage) (agent.AgentStep, error) {
	runtime, err := a.LoadConfig()
	if err != nil {
		return agent.AgentStep{}, err
	}
	system, payloadMessages := toAnthropicMessages(messages)
	tools := make([]map[string]any, 0, len(a.Tools.List()))
	for _, t := range a.Tools.List() {
		tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.InputSchema})
	}
	maxTokens := runtime.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = config.ResolveMaxOutputTokens(runtime.Model, 0)
	}
	body := map[string]any{
		"model": runtime.Model, "system": system, "messages": payloadMessages,
		"tools": tools, "max_tokens": maxTokens,
	}
	bodyJSON, _ := json.Marshal(body)
	endpoint := strings.TrimRight(runtime.BaseURL, "/") + "/v1/messages"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(bodyJSON))
	if err != nil {
		return agent.AgentStep{}, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	if runtime.AuthToken != "" {
		req.Header.Set("authorization", "Bearer "+runtime.AuthToken)
	} else {
		req.Header.Set("x-api-key", runtime.APIKey)
	}
	resp, err := a.doWithRetry(req)
	if err != nil {
		return agent.AgentStep{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var parsed struct {
		StopReason string         `json:"stop_reason"`
		Content    []contentBlock `json:"content"`
		Usage      struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		} `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &parsed)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := parsed.Error.Message
		if msg == "" {
			msg = parsed.Message
		}
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		if msg == "" {
			msg = fmt.Sprintf("Model request failed: %d", resp.StatusCode)
		}
		return agent.AgentStep{}, fmt.Errorf("%s", msg)
	}
	var textParts []string
	var calls []agent.ToolCall
	var thinking []agent.ThinkingBlock
	var blockTypes []string
	var ignored []string
	for _, block := range parsed.Content {
		typ, _ := block["type"].(string)
		blockTypes = append(blockTypes, typ)
		switch typ {
		case "text":
			if text, ok := block["text"].(string); ok {
				textParts = append(textParts, text)
			}
		case "tool_use":
			id, _ := block["id"].(string)
			name, _ := block["name"].(string)
			calls = append(calls, agent.ToolCall{ID: id, ToolName: name, Input: block["input"]})
		case "thinking", "redacted_thinking":
			thinking = append(thinking, agent.ThinkingBlock(block))
		default:
			if typ != "" {
				ignored = append(ignored, typ)
			}
		}
	}
	content, kind := parseAssistantText(strings.TrimSpace(strings.Join(textParts, "\n")))
	usage := normalizeUsage(parsed.Usage.InputTokens+parsed.Usage.CacheCreationInputTokens+parsed.Usage.CacheReadInputTokens, parsed.Usage.OutputTokens)
	diag := agent.StepDiagnostics{StopReason: parsed.StopReason, BlockTypes: blockTypes, IgnoredBlockTypes: ignored}
	if len(calls) > 0 {
		contentKind := ""
		if kind == "progress" {
			contentKind = "progress"
		}
		return agent.AgentStep{Type: "tool_calls", Calls: calls, Content: content, ContentKind: contentKind, ThinkingBlocks: thinking, Diagnostics: diag, Usage: usage}, nil
	}
	return agent.AgentStep{Type: "assistant", Content: content, Kind: kind, ThinkingBlocks: thinking, Diagnostics: diag, Usage: usage}, nil
}

func (a *Anthropic) doWithRetry(req *http.Request) (*http.Response, error) {
	client := a.Client
	if client == nil {
		client = http.DefaultClient
	}
	maxRetries := 4
	if raw := strings.TrimSpace(os.Getenv("MINI_CODE_MAX_RETRIES")); raw != "" {
		var parsed int
		if _, err := fmt.Sscanf(raw, "%d", &parsed); err == nil && parsed >= 0 {
			maxRetries = parsed
		}
	}
	var last *http.Response
	for attempt := 0; attempt <= maxRetries; attempt++ {
		cloned := req.Clone(req.Context())
		if req.GetBody != nil {
			body, _ := req.GetBody()
			cloned.Body = body
		} else {
			// http.NewRequest 对 bytes.Reader 会自动设置 GetBody；这里是防御性处理。
			cloned.Body = req.Body
		}
		resp, err := client.Do(cloned)
		if err != nil {
			return nil, err
		}
		last = resp
		if resp.StatusCode < 500 && resp.StatusCode != 429 {
			return resp, nil
		}
		if attempt >= maxRetries {
			return resp, nil
		}
		_ = resp.Body.Close()
		delay := retryDelay(attempt+1, resp.Header.Get("retry-after"))
		time.Sleep(delay)
	}
	return last, nil
}

func retryDelay(attempt int, retryAfter string) time.Duration {
	if parsed := parseRetryAfter(retryAfter); parsed >= 0 {
		return parsed
	}
	base := time.Duration(math.Min(8000, 500*math.Pow(2, float64(max(0, attempt-1))))) * time.Millisecond
	jitter := time.Duration(rand.Float64() * 0.25 * float64(base))
	return base + jitter
}

func parseRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return -1
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil && seconds >= 0 {
		return time.Duration(seconds * float64(time.Second))
	}
	if at, err := http.ParseTime(value); err == nil {
		delay := time.Until(at)
		if delay < 0 {
			return 0
		}
		return delay
	}
	return -1
}

func toAnthropicMessages(messages []agent.ChatMessage) (string, []anthropicMessage) {
	var systemParts []string
	var out []anthropicMessage
	push := func(role string, block contentBlock) {
		if len(out) > 0 && out[len(out)-1].Role == role {
			out[len(out)-1].Content = append(out[len(out)-1].Content, block)
			return
		}
		out = append(out, anthropicMessage{Role: role, Content: []contentBlock{block}})
	}
	for _, msg := range messages {
		switch msg.Role {
		case "system":
			systemParts = append(systemParts, msg.Content)
		case "user":
			push("user", contentBlock{"type": "text", "text": msg.Content})
		case "assistant_thinking":
			// thinking block 必须原样回传给 Anthropic，才能跨 tool call 保持推理连续性。
			for _, b := range msg.Blocks {
				push("assistant", contentBlock(b))
			}
		case "assistant":
			push("assistant", contentBlock{"type": "text", "text": msg.Content})
		case "assistant_progress":
			push("assistant", contentBlock{"type": "text", "text": "<progress>\n" + msg.Content + "\n</progress>"})
		case "assistant_tool_call":
			push("assistant", contentBlock{"type": "tool_use", "id": msg.ToolUseID, "name": msg.ToolName, "input": msg.Input})
		case "tool_result":
			push("user", contentBlock{"type": "tool_result", "tool_use_id": msg.ToolUseID, "content": msg.Content, "is_error": msg.IsError})
		case "context_summary":
			push("user", contentBlock{"type": "text", "text": "[Context Summary from earlier conversation]\n" + msg.Content})
		case "snip_boundary":
			push("user", contentBlock{"type": "text", "text": compact.BuildAnthropicSnipBoundaryText()})
		}
	}
	return strings.Join(systemParts, "\n\n"), out
}

func parseAssistantText(content string) (string, string) {
	trimmed := strings.TrimSpace(content)
	markers := []struct{ prefix, kind string }{{"<final>", "final"}, {"[FINAL]", "final"}, {"<progress>", "progress"}, {"[PROGRESS]", "progress"}}
	for _, m := range markers {
		if strings.HasPrefix(trimmed, m.prefix) {
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, m.prefix))
			raw = strings.ReplaceAll(raw, "</progress>", "")
			raw = strings.ReplaceAll(raw, "</final>", "")
			return strings.TrimSpace(raw), m.kind
		}
	}
	return trimmed, ""
}

func normalizeUsage(input, output int) *agent.ProviderUsage {
	total := input + output
	if total <= 0 {
		return nil
	}
	return &agent.ProviderUsage{InputTokens: input, OutputTokens: output, TotalTokens: total, Source: "anthropic"}
}
