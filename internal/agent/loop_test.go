package agent

import (
	"strings"
	"testing"

	"github.com/kirito/minicode-go/internal/storage"
	"github.com/kirito/minicode-go/internal/tool"
)

type sequenceModel struct {
	steps []AgentStep
	calls int
}

func (m *sequenceModel) Next(messages []ChatMessage) (AgentStep, error) {
	if m.calls >= len(m.steps) {
		return AgentStep{Type: "assistant", Content: "<final>done", Kind: "final"}, nil
	}
	step := m.steps[m.calls]
	m.calls++
	return step, nil
}

func TestRunTurnRecoversTruncatedEmptyResponse(t *testing.T) {
	model := &sequenceModel{steps: []AgentStep{
		{
			Type:        "assistant",
			Content:     "",
			Diagnostics: StepDiagnostics{StopReason: "max_tokens", BlockTypes: []string{"thinking"}},
		},
		{Type: "assistant", Content: "done", Kind: "final"},
	}}
	messages := RunTurn(TurnOptions{
		Model:       model,
		Tools:       tool.NewRegistry(nil, nil, nil),
		Messages:    []ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}},
		ResultStore: storage.NewReplacementState(),
		MaxSteps:    4,
	})
	if model.calls != 2 {
		t.Fatalf("expected retry after truncated empty response, got %d model calls", model.calls)
	}
	if messages[len(messages)-1].Role != "assistant" || messages[len(messages)-1].Content != "done" {
		t.Fatalf("expected final done message, got %+v", messages[len(messages)-1])
	}
	foundContinuation := false
	for _, msg := range messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "token limit") {
			foundContinuation = true
		}
	}
	if !foundContinuation {
		t.Fatalf("expected continuation prompt after recoverable empty stop: %+v", messages)
	}
}

func TestRunTurnEmptyFallbackIncludesDiagnostics(t *testing.T) {
	model := &sequenceModel{steps: []AgentStep{
		{Type: "assistant", Diagnostics: StepDiagnostics{StopReason: "end_turn", BlockTypes: []string{"unknown"}}},
		{Type: "assistant", Diagnostics: StepDiagnostics{StopReason: "end_turn", BlockTypes: []string{"unknown"}}},
		{Type: "assistant", Diagnostics: StepDiagnostics{StopReason: "end_turn", BlockTypes: []string{"unknown"}}},
	}}
	messages := RunTurn(TurnOptions{
		Model:       model,
		Tools:       tool.NewRegistry(nil, nil, nil),
		Messages:    []ChatMessage{{Role: "system", Content: "s"}, {Role: "user", Content: "u"}},
		ResultStore: storage.NewReplacementState(),
		MaxSteps:    4,
	})
	got := messages[len(messages)-1].Content
	if !strings.Contains(got, "stop_reason=end_turn") || !strings.Contains(got, "blocks=unknown") {
		t.Fatalf("expected diagnostics in empty fallback, got %q", got)
	}
}
