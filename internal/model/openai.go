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

type OpenAI struct {
	Tools      *tool.Registry
	LoadConfig func() (config.Runtime, error)
	Client     *http.Client
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIToolCall struct {
	ID       string         `json:"id,omitempty"`
	Type     string         `json:"type"`
	Function openAIFunction `json:"function"`
}

type openAIFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIResponse struct {
	Choices []openAIChoice `json:"choices"`
	Usage   openAIUsage    `json:"usage"`
	Error   struct {
		Message string `json:"message"`
	} `json:"error"`
}

type openAIChoice struct {
	FinishReason string        `json:"finish_reason"`
	Message      openAIContent `json:"message"`
}

type openAIContent struct {
	Content      any                  `json:"content"`
	ToolCalls    []openAIToolCallWire `json:"tool_calls"`
	FunctionCall *openAIFunctionWire  `json:"function_call"`
}

type openAIToolCallWire struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionWire `json:"function"`
}

type openAIFunctionWire struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (o *OpenAI) Next(messages []agent.ChatMessage) (agent.AgentStep, error) {
	runtime, err := o.LoadConfig()
	if err != nil {
		return agent.AgentStep{}, err
	}
	payloadMessages := toOpenAIMessages(messages)
	tools := toOpenAITools(o.Tools)
	maxTokens := runtime.MaxOutputTokens
	if maxTokens <= 0 {
		maxTokens = config.ResolveMaxOutputTokens(runtime.Model, 0)
	}
	body := map[string]any{
		"model":    runtime.Model,
		"messages": payloadMessages,
	}
	if len(tools) > 0 {
		body["tools"] = tools
		body["tool_choice"] = "auto"
	}
	if maxTokens > 0 {
		body[maxTokensField(runtime.Model)] = maxTokens
	}
	bodyJSON, _ := json.Marshal(body)
	req, err := http.NewRequest(http.MethodPost, chatCompletionsEndpoint(runtime.BaseURL), bytes.NewReader(bodyJSON))
	if err != nil {
		return agent.AgentStep{}, err
	}
	req.Header.Set("content-type", "application/json")
	if runtime.AuthToken != "" {
		req.Header.Set("authorization", "Bearer "+runtime.AuthToken)
	} else {
		req.Header.Set("authorization", "Bearer "+runtime.APIKey)
	}
	resp, err := o.doWithRetry(req)
	if err != nil {
		return agent.AgentStep{}, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var parsed openAIResponse
	_ = json.Unmarshal(data, &parsed)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := parsed.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		if msg == "" {
			msg = fmt.Sprintf("model request failed: %d", resp.StatusCode)
		}
		return agent.AgentStep{}, fmt.Errorf("%s", msg)
	}
	if len(parsed.Choices) == 0 {
		return agent.AgentStep{Type: "assistant", Diagnostics: agent.StepDiagnostics{StopReason: "empty_choices"}}, nil
	}
	choice := parsed.Choices[0]
	content, kind := parseAssistantText(stringContent(choice.Message.Content))
	calls := openAIToolCallsToAgent(choice.Message.ToolCalls, choice.Message.FunctionCall)
	diag := agent.StepDiagnostics{StopReason: choice.FinishReason, BlockTypes: openAIBlockTypes(choice)}
	usage := normalizeUsage(parsed.Usage.PromptTokens, parsed.Usage.CompletionTokens, parsed.Usage.TotalTokens)
	if len(calls) > 0 {
		contentKind := ""
		if kind == "progress" {
			contentKind = "progress"
		}
		return agent.AgentStep{Type: "tool_calls", Calls: calls, Content: content, ContentKind: contentKind, Diagnostics: diag, Usage: usage}, nil
	}
	return agent.AgentStep{Type: "assistant", Content: content, Kind: kind, Diagnostics: diag, Usage: usage}, nil
}

func (o *OpenAI) doWithRetry(req *http.Request) (*http.Response, error) {
	client := o.Client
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

func toOpenAITools(reg *tool.Registry) []map[string]any {
	if reg == nil {
		return nil
	}
	tools := make([]map[string]any, 0, len(reg.List()))
	for _, t := range reg.List() {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  schema,
			},
		})
	}
	return tools
}

func toOpenAIMessages(messages []agent.ChatMessage) []openAIMessage {
	var out []openAIMessage
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		switch msg.Role {
		case "system", "user", "assistant":
			out = append(out, openAIMessage{Role: msg.Role, Content: msg.Content})
		case "assistant_progress":
			out = append(out, openAIMessage{Role: "assistant", Content: "<progress>\n" + msg.Content + "\n</progress>"})
		case "assistant_tool_call":
			calls := []agent.ChatMessage{msg}
			j := i + 1
			for j < len(messages) && messages[j].Role == "assistant_tool_call" {
				calls = append(calls, messages[j])
				j++
			}
			toolCalls := make([]openAIToolCall, 0, len(calls))
			for _, call := range calls {
				toolCalls = append(toolCalls, openAIToolCall{
					ID:       call.ToolUseID,
					Type:     "function",
					Function: openAIFunction{Name: call.ToolName, Arguments: marshalArguments(call.Input)},
				})
			}
			out = append(out, openAIMessage{Role: "assistant", ToolCalls: toolCalls})
			next := consumeMatchingToolResults(messages, j, calls)
			out = appendToolResults(out, messages[j:next])
			i = next - 1
		case "tool_result":
			if msg.ToolUseID != "" {
				out = append(out, openAIMessage{Role: "tool", ToolCallID: msg.ToolUseID, Content: msg.Content})
			} else {
				out = append(out, openAIMessage{Role: "user", Content: "[Tool result]\n" + msg.Content})
			}
		case "context_summary":
			out = append(out, openAIMessage{Role: "user", Content: "[Context Summary from earlier conversation]\n" + msg.Content})
		case "snip_boundary":
			out = append(out, openAIMessage{Role: "user", Content: compact.BuildSnipBoundaryText()})
		}
	}
	return out
}

func consumeMatchingToolResults(messages []agent.ChatMessage, start int, calls []agent.ChatMessage) int {
	callIDs := map[string]bool{}
	for _, call := range calls {
		callIDs[call.ToolUseID] = true
	}
	i := start
	for i < len(messages) && messages[i].Role == "tool_result" && callIDs[messages[i].ToolUseID] {
		i++
	}
	return i
}

func appendToolResults(out []openAIMessage, results []agent.ChatMessage) []openAIMessage {
	for _, msg := range results {
		out = append(out, openAIMessage{Role: "tool", ToolCallID: msg.ToolUseID, Content: msg.Content})
	}
	return out
}

func marshalArguments(input any) string {
	if input == nil {
		return "{}"
	}
	data, err := json.Marshal(input)
	if err != nil || len(data) == 0 {
		return "{}"
	}
	return string(data)
}

func openAIToolCallsToAgent(toolCalls []openAIToolCallWire, legacy *openAIFunctionWire) []agent.ToolCall {
	calls := make([]agent.ToolCall, 0, len(toolCalls))
	for i, call := range toolCalls {
		id := call.ID
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		calls = append(calls, agent.ToolCall{ID: id, ToolName: call.Function.Name, Input: parseArguments(call.Function.Arguments)})
	}
	if len(calls) == 0 && legacy != nil {
		calls = append(calls, agent.ToolCall{ID: "call_1", ToolName: legacy.Name, Input: parseArguments(legacy.Arguments)})
	}
	return calls
}

func parseArguments(raw string) any {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return map[string]any{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return map[string]any{"arguments": raw}
	}
	return parsed
}

func stringContent(value any) string {
	switch v := value.(type) {
	case string:
		return strings.TrimSpace(v)
	case nil:
		return ""
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					parts = append(parts, text)
				}
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func openAIBlockTypes(choice openAIChoice) []string {
	var out []string
	if stringContent(choice.Message.Content) != "" {
		out = append(out, "text")
	}
	if len(choice.Message.ToolCalls) > 0 || choice.Message.FunctionCall != nil {
		out = append(out, "tool_calls")
	}
	return out
}

func chatCompletionsEndpoint(baseURL string) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	if strings.HasSuffix(baseURL, "/chat/completions") {
		return baseURL
	}
	return baseURL + "/chat/completions"
}

func maxTokensField(model string) string {
	if override := strings.TrimSpace(os.Getenv("MINI_CODE_OPENAI_MAX_TOKENS_FIELD")); override != "" {
		return override
	}
	normalized := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(normalized, "o1") || strings.HasPrefix(normalized, "o3") || strings.HasPrefix(normalized, "o4") || strings.HasPrefix(normalized, "gpt-5") {
		return "max_completion_tokens"
	}
	return "max_tokens"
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

func normalizeUsage(input, output, total int) *agent.ProviderUsage {
	if total <= 0 {
		total = input + output
	}
	if total <= 0 {
		return nil
	}
	return &agent.ProviderUsage{InputTokens: input, OutputTokens: output, TotalTokens: total, Source: "openai"}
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
