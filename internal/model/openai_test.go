package model

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/tool"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Fatalf("expected 2s, got %v", got)
	}
	if got := parseRetryAfter(""); got >= 0 {
		t.Fatalf("expected negative duration for empty retry-after, got %v", got)
	}
}

func TestOpenAISnipBoundaryText(t *testing.T) {
	messages := toOpenAIMessages([]agent.ChatMessage{{Role: "snip_boundary", Content: "local detailed content"}})
	if len(messages) != 1 {
		t.Fatalf("unexpected messages: %+v", messages)
	}
	text := messages[0].Content
	if !strings.Contains(text, "[Snipped earlier conversation segment]") || strings.Contains(text, "local detailed content") {
		t.Fatalf("unexpected snip boundary text: %q", text)
	}
}

func TestOpenAIToolCallMapping(t *testing.T) {
	messages := toOpenAIMessages([]agent.ChatMessage{
		{Role: "system", Content: "s"},
		{Role: "user", Content: "u"},
		{Role: "assistant_tool_call", ToolUseID: "call_1", ToolName: "read_file", Input: map[string]any{"path": "a.go"}},
		{Role: "tool_result", ToolUseID: "call_1", ToolName: "read_file", Content: "content"},
	})
	if len(messages) != 4 {
		t.Fatalf("unexpected message count: %+v", messages)
	}
	if messages[2].Role != "assistant" || len(messages[2].ToolCalls) != 1 {
		t.Fatalf("expected assistant tool_calls message, got %+v", messages[2])
	}
	if messages[2].ToolCalls[0].Function.Name != "read_file" || !strings.Contains(messages[2].ToolCalls[0].Function.Arguments, "a.go") {
		t.Fatalf("unexpected tool call: %+v", messages[2].ToolCalls[0])
	}
	if messages[3].Role != "tool" || messages[3].ToolCallID != "call_1" || messages[3].Content != "content" {
		t.Fatalf("expected tool result message, got %+v", messages[3])
	}
}

func TestOpenAINextParsesToolCallsAndSendsFunctionSchema(t *testing.T) {
	var gotPath, gotAuth string
	var gotBody map[string]any
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			return nil, err
		}
		body := `{
			"choices": [{
				"finish_reason": "tool_calls",
				"message": {
					"tool_calls": [{
						"id": "call_1",
						"type": "function",
						"function": {"name": "read_file", "arguments": "{\"path\":\"main.go\"}"}
					}]
				}
			}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13}
		}`
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"content-type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewBufferString(body)),
			Request:    r,
		}, nil
	})}

	reg := tool.NewRegistry([]tool.Definition{{
		Name:        "read_file",
		Description: "read file",
		InputSchema: map[string]any{
			"type":       "object",
			"properties": map[string]any{"path": map[string]any{"type": "string"}},
		},
	}}, nil, nil)
	adapter := &OpenAI{
		Tools:  reg,
		Client: client,
		LoadConfig: func() (config.Runtime, error) {
			return config.Runtime{Model: "deepseek-chat", BaseURL: "https://example.test/v1", APIKey: "key", MaxOutputTokens: 1000}, nil
		},
	}
	step, err := adapter.Next([]agent.ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}})
	if err != nil {
		t.Fatalf("Next returned error: %v", err)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer key" {
		t.Fatalf("unexpected request path/auth: %s %s", gotPath, gotAuth)
	}
	if gotBody["model"] != "deepseek-chat" || gotBody["tool_choice"] != "auto" {
		t.Fatalf("unexpected request body: %+v", gotBody)
	}
	if step.Type != "tool_calls" || len(step.Calls) != 1 {
		t.Fatalf("expected one tool call, got %+v", step)
	}
	if step.Calls[0].ToolName != "read_file" {
		t.Fatalf("unexpected tool call: %+v", step.Calls[0])
	}
	args, ok := step.Calls[0].Input.(map[string]any)
	if !ok || args["path"] != "main.go" {
		t.Fatalf("unexpected parsed args: %#v", step.Calls[0].Input)
	}
	if step.Usage == nil || step.Usage.TotalTokens != 13 || step.Usage.Source != "openai" {
		t.Fatalf("unexpected usage: %+v", step.Usage)
	}
}

func TestChatCompletionsEndpoint(t *testing.T) {
	cases := map[string]string{
		"":                                     "https://api.openai.com/v1/chat/completions",
		"https://api.openai.com/v1":            "https://api.openai.com/v1/chat/completions",
		"https://api.deepseek.com":             "https://api.deepseek.com/chat/completions",
		"https://host/v1/chat/completions":     "https://host/v1/chat/completions",
		"https://host/v1/chat/completions////": "https://host/v1/chat/completions",
	}
	for input, want := range cases {
		if got := chatCompletionsEndpoint(input); got != want {
			t.Fatalf("endpoint(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMaxTokensField(t *testing.T) {
	t.Setenv("MINI_CODE_OPENAI_MAX_TOKENS_FIELD", "")
	if got := maxTokensField("gpt-5"); got != "max_completion_tokens" {
		t.Fatalf("expected max_completion_tokens for gpt-5, got %q", got)
	}
	if got := maxTokensField("deepseek-chat"); got != "max_tokens" {
		t.Fatalf("expected max_tokens for deepseek-chat, got %q", got)
	}
	t.Setenv("MINI_CODE_OPENAI_MAX_TOKENS_FIELD", "max_tokens")
	if got := maxTokensField("gpt-5"); got != "max_tokens" {
		t.Fatalf("expected override to win, got %q", got)
	}
}

func TestOpenAIUsesAuthTokenBeforeAPIKey(t *testing.T) {
	var gotAuth string
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		gotAuth = r.Header.Get("authorization")
		body := `{"choices": [{"finish_reason": "stop", "message": {"content": "<final>ok"}}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewBufferString(body)), Request: r}, nil
	})}
	adapter := &OpenAI{
		Tools:  tool.NewRegistry(nil, nil, nil),
		Client: client,
		LoadConfig: func() (config.Runtime, error) {
			return config.Runtime{Model: "gpt-4.1", BaseURL: "https://example.test/v1", APIKey: "api-key", AuthToken: "auth-token"}, nil
		},
	}
	step, err := adapter.Next([]agent.ChatMessage{{Role: "user", Content: "hi"}})
	if err != nil {
		t.Fatalf("Next returned error: %v", err)
	}
	if gotAuth != "Bearer auth-token" {
		t.Fatalf("expected auth token to win, got %q", gotAuth)
	}
	if step.Type != "assistant" || step.Content != "ok" {
		t.Fatalf("unexpected step: %+v", step)
	}
}
