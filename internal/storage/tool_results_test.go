package storage

import (
	"os"
	"strings"
	"testing"
)

func TestReplaceLargeToolResultPersistsOutput(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	state := NewReplacementState()
	original := strings.Repeat("x", DefaultMaxResultSizeChars+1)
	result := ReplaceLargeToolResult(ResultContent{ToolUseID: "single-large", ToolName: "run_command", Content: original}, state, 0)
	if !strings.HasPrefix(result.Content, PersistedOutputTag) {
		t.Fatalf("expected persisted output, got %q", result.Content[:50])
	}
	path := extractPath(t, result.Content)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != original {
		t.Fatalf("saved content mismatch")
	}
	if state.Replacements["single-large"] != result.Content {
		t.Fatalf("replacement should be stable in state")
	}
}

func TestReplaceLargeToolResultBoundary(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	exact := strings.Repeat("x", DefaultMaxResultSizeChars)
	over := strings.Repeat("y", DefaultMaxResultSizeChars+1)
	if got := ReplaceLargeToolResult(ResultContent{ToolUseID: "exact", ToolName: "run_command", Content: exact}, NewReplacementState(), 0); got.Content != exact {
		t.Fatalf("exact boundary should not persist")
	}
	if got := ReplaceLargeToolResult(ResultContent{ToolUseID: "over", ToolName: "run_command", Content: over}, NewReplacementState(), 0); !strings.HasPrefix(got.Content, PersistedOutputTag) {
		t.Fatalf("over boundary should persist")
	}
}

func TestApplyToolResultBudgetReplacesLargest(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	state := NewReplacementState()
	results := []ResultContent{
		{ToolUseID: "a", ToolName: "run_command", Content: strings.Repeat("a", 100000)},
		{ToolUseID: "b", ToolName: "run_command", Content: strings.Repeat("b", 100000)},
		{ToolUseID: "c", ToolName: "run_command", Content: strings.Repeat("c", 100000)},
	}
	out := ApplyToolResultBudget(results, state, 0)
	count := 0
	total := 0
	for _, item := range out {
		total += len(item.Content)
		if strings.HasPrefix(item.Content, PersistedOutputTag) {
			count++
		}
	}
	if count != 2 || total > MaxBatchChars {
		t.Fatalf("expected two replacements and total under budget, count=%d total=%d", count, total)
	}
}

func extractPath(t *testing.T, content string) string {
	t.Helper()
	const marker = "Full output saved to: "
	start := strings.Index(content, marker)
	if start < 0 {
		t.Fatalf("missing saved path")
	}
	start += len(marker)
	end := strings.Index(content[start:], "\n")
	if end < 0 {
		t.Fatalf("missing path newline")
	}
	return content[start : start+end]
}
