package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/compact"
)

func TestSaveLoadSessionRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MINI_CODE_HOME", home)
	cwd := filepath.Join(t.TempDir(), "project")
	messages := []agent.ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: "hi"},
		{Role: "assistant_tool_call", ToolUseID: "c1", ToolName: "read_file", Input: map[string]any{"path": "a.go"}},
		{Role: "tool_result", ToolUseID: "c1", ToolName: "read_file", Content: "content"},
	}
	if err := Save(cwd, "abc123", messages, 0); err != nil {
		t.Fatal(err)
	}
	loaded, count, err := Load(cwd, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if count != 4 || len(loaded) != 4 {
		t.Fatalf("system prompt should not be persisted, count=%d len=%d", count, len(loaded))
	}
	if loaded[2].Role != "assistant_tool_call" || loaded[3].Role != "tool_result" {
		t.Fatalf("tool call/result not preserved: %+v", loaded)
	}
}

func TestListRenameForkAndClear(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	cwd := filepath.Join(t.TempDir(), "project")
	messages := []agent.ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "title"}, {Role: "assistant", Content: "answer"}}
	if err := Save(cwd, "sess1", messages, 0); err != nil {
		t.Fatal(err)
	}
	if ok, err := Rename(cwd, "sess1", "renamed"); err != nil || !ok {
		t.Fatalf("rename failed ok=%v err=%v", ok, err)
	}
	metas, err := List(cwd)
	if err != nil || len(metas) != 1 || metas[0].Title != "renamed" {
		t.Fatalf("unexpected metas=%+v err=%v", metas, err)
	}
	forked, err := Fork(cwd, "sess1")
	if err != nil || forked == "" {
		t.Fatalf("fork failed id=%q err=%v", forked, err)
	}
	if err := Clear(cwd, "sess1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(cwd, "sess1"); !os.IsNotExist(err) {
		t.Fatalf("expected cleared session missing, got %v", err)
	}
}

func TestContextCollapseStatePersistence(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	cwd := filepath.Join(t.TempDir(), "project")
	span := compact.CollapseSpan{ID: "span1", StartID: "a", EndID: "b", MessageIDs: []string{"a", "b"}, Summary: "summary", Status: "committed"}
	if err := AppendContextCollapseSpan(cwd, "sess", span); err != nil {
		t.Fatal(err)
	}
	state := LoadContextCollapseState(cwd, "sess")
	if len(state.Spans) != 1 || state.Spans[0].ID != "span1" {
		t.Fatalf("collapse state not loaded: %+v", state)
	}
}

func TestLoadStartsAfterLastCompactBoundary(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	cwd := filepath.Join(t.TempDir(), "project")
	original := []agent.ChatMessage{{Role: "system", Content: "sys"}, {ID: "old-user", Role: "user", Content: "old"}, {ID: "old-assistant", Role: "assistant", Content: "old answer"}}
	if err := Save(cwd, "sess", original, 0); err != nil {
		t.Fatal(err)
	}
	retained := []agent.ChatMessage{{ID: "recent-user", Role: "user", Content: "recent"}}
	if err := AppendCompactBoundary(cwd, "sess", "[summary]", "manual", 1000, 200, retained); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := Load(cwd, "sess")
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || loaded[0].Content != "[summary]" || loaded[1].ID != "recent-user" {
		t.Fatalf("expected active messages after compact boundary, got %+v", loaded)
	}
}

func TestSnipBoundaryReconstructsRemovedEvents(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	cwd := filepath.Join(t.TempDir(), "project")
	messages := []agent.ChatMessage{
		{Role: "system", Content: "sys"},
		{ID: "keep-1", Role: "user", Content: "keep"},
		{ID: "remove-1", Role: "assistant", Content: "remove me"},
		{ID: "keep-2", Role: "user", Content: "keep2"},
	}
	if err := Save(cwd, "sess", messages, 0); err != nil {
		t.Fatal(err)
	}
	boundary := agent.ChatMessage{ID: "snip-1", Role: "snip_boundary", Content: "snipped", RemovedIDs: []string{"remove-1"}, RemovedCount: 1, TokensFreed: 10}
	if err := AppendSnipBoundary(cwd, "sess", boundary); err != nil {
		t.Fatal(err)
	}
	transcript := LoadTranscript(cwd, "sess")
	foundBoundary := false
	for _, entry := range transcript {
		if entry.Kind == "assistant" && strings.Contains(entry.Body, "Snipped earlier context") {
			foundBoundary = true
		}
		if strings.Contains(entry.Body, "remove me") {
			t.Fatalf("removed event leaked into transcript: %+v", transcript)
		}
	}
	if !foundBoundary {
		t.Fatalf("expected snip boundary in transcript: %+v", transcript)
	}
}

func TestListAllProjectsAndCleanupExpired(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	cwd1 := filepath.Join(t.TempDir(), "project1")
	cwd2 := filepath.Join(t.TempDir(), "project2")
	if err := Save(cwd1, "a", []agent.ChatMessage{{Role: "system"}, {Role: "user", Content: "a"}}, 0); err != nil {
		t.Fatal(err)
	}
	if err := Save(cwd2, "b", []agent.ChatMessage{{Role: "system"}, {Role: "user", Content: "b"}}, 0); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, meta := range []struct{ cwd, id string }{{cwd1, "a"}, {cwd2, "b"}} {
		if err := os.Chtimes(filePath(meta.cwd, meta.id), old, old); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := ListAllProjects()
	if err != nil || len(projects) != 2 {
		t.Fatalf("unexpected projects=%+v err=%v", projects, err)
	}
	removed, err := CleanupAllExpired(24 * 60 * 60 * 1000)
	if err != nil || removed != 2 {
		t.Fatalf("unexpected cleanup removed=%d err=%v", removed, err)
	}
	projects, _ = ListAllProjects()
	if len(projects) != 0 {
		t.Fatalf("expected cleanup to remove all sessions, got %+v", projects)
	}
}
