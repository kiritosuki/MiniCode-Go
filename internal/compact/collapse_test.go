package compact

import (
	"strings"
	"testing"

	"github.com/kirito/minicode-go/internal/agent"
)

type summaryModel struct{}

func (summaryModel) Next(messages []agent.ChatMessage) (agent.AgentStep, error) {
	return agent.AgentStep{Type: "assistant", Content: "<summary>important summary</summary>"}, nil
}

func TestProjectCollapsedViewPreservesTranscriptByProjection(t *testing.T) {
	messages := []agent.ChatMessage{
		{ID: "sys", Role: "system", Content: "s"},
		{ID: "u1", Role: "user", Content: "old"},
		{ID: "a1", Role: "assistant", Content: "answer"},
		{ID: "u2", Role: "user", Content: "recent"},
	}
	state := CollapseState{Enabled: true, Spans: []CollapseSpan{{
		ID: "1", StartID: "u1", EndID: "a1", MessageIDs: []string{"u1", "a1"},
		Summary: "summary", Status: "committed", CreatedAt: 1,
	}}}
	projected := ProjectCollapsedView(messages, state)
	if len(projected) != 3 {
		t.Fatalf("expected projected length 3, got %d", len(projected))
	}
	if projected[1].Role != "context_summary" || !strings.Contains(projected[1].Content, "summary") {
		t.Fatalf("expected collapsed summary, got %+v", projected[1])
	}
	if messages[1].Role != "user" {
		t.Fatalf("original transcript should not be mutated")
	}
}

func TestApplyCollapseIfNeededCreatesCommittedSpan(t *testing.T) {
	messages := []agent.ChatMessage{{ID: "sys", Role: "system", Content: "s"}}
	for i := 0; i < 45; i++ {
		messages = append(messages, agent.ChatMessage{ID: "m" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Role: "user", Content: strings.Repeat("x", 1000)})
	}
	result := ApplyCollapseIfNeeded(messages, "claude", summaryModel{}, NewCollapseState(), true)
	if !result.Collapsed || len(result.State.Spans) != 1 {
		t.Fatalf("expected collapse span, got %+v", result)
	}
	if result.Messages[1].Role != "context_summary" {
		t.Fatalf("expected projected context summary")
	}
}

func TestSnipProtectsMutatingToolRound(t *testing.T) {
	messages := []agent.ChatMessage{{ID: "sys", Role: "system", Content: "s"}}
	for i := 0; i < 90; i++ {
		messages = append(messages, agent.ChatMessage{ID: "before-user", Role: "user", Content: strings.Repeat("a", 2500)})
	}
	messages = append(messages,
		agent.ChatMessage{ID: "patch-call", Role: "assistant_tool_call", ToolUseID: "tool-1", ToolName: "patch_file", Input: map[string]any{"path": "main.go"}},
		agent.ChatMessage{ID: "patch-result", Role: "tool_result", ToolUseID: "tool-1", ToolName: "patch_file", Content: "patched"},
	)
	for i := 0; i < 130; i++ {
		messages = append(messages, agent.ChatMessage{ID: "after-user", Role: "user", Content: strings.Repeat("b", 2500)})
	}
	result := Snip(messages, "claude")
	if !result.DidSnip {
		t.Fatalf("expected snip, got reason=%s", result.Reason)
	}
	for _, id := range result.RemovedIDs {
		if id == "patch-call" || id == "patch-result" {
			t.Fatalf("snip removed protected mutating tool round: %v", result.RemovedIDs)
		}
	}
}

func TestSnipProtectsImportantErrorNeighbors(t *testing.T) {
	messages := []agent.ChatMessage{{ID: "sys", Role: "system", Content: "s"}}
	for i := 0; i < 45; i++ {
		messages = append(messages, agent.ChatMessage{ID: "before", Role: "user", Content: strings.Repeat("a", 2500)})
	}
	messages = append(messages,
		agent.ChatMessage{ID: "setup", Role: "assistant", Content: "I am about to run a command."},
		agent.ChatMessage{ID: "cmd-call", Role: "assistant_tool_call", ToolUseID: "tool-err", ToolName: "run_command", Input: map[string]any{"command": "go test ./..."}},
		agent.ChatMessage{ID: "cmd-result", Role: "tool_result", ToolUseID: "tool-err", ToolName: "run_command", Content: "failed: compile error"},
		agent.ChatMessage{ID: "diagnosis", Role: "assistant", Content: "The compile error points to internal/foo.go."},
	)
	for i := 0; i < 170; i++ {
		messages = append(messages, agent.ChatMessage{ID: "after", Role: "user", Content: strings.Repeat("b", 2500)})
	}
	result := Snip(messages, "claude")
	if !result.DidSnip {
		t.Fatalf("expected snip, got reason=%s", result.Reason)
	}
	protected := map[string]bool{"setup": true, "cmd-call": true, "cmd-result": true, "diagnosis": true}
	for _, id := range result.RemovedIDs {
		if protected[id] {
			t.Fatalf("snip removed error context neighbor %q: %v", id, result.RemovedIDs)
		}
	}
}
