package storage

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/kirito/minicode-go/internal/config"
)

const (
	PersistedOutputTag        = "<persisted-output>"
	PersistedOutputClosingTag = "</persisted-output>"
	DefaultMaxResultSizeChars = 50000
	MaxBatchChars             = 200000
	PreviewSizeChars          = 2000
)

type ReplacementState struct {
	SessionID    string
	SeenIDs      map[string]bool
	Replacements map[string]string
}

func NewReplacementState() *ReplacementState {
	return &ReplacementState{SessionID: randomID(), SeenIDs: map[string]bool{}, Replacements: map[string]string{}}
}

type ResultContent struct {
	ToolUseID string
	ToolName  string
	Content   string
}

func ReplaceLargeToolResult(result ResultContent, state *ReplacementState, threshold int) ResultContent {
	if state == nil {
		state = NewReplacementState()
	}
	if threshold <= 0 {
		threshold = DefaultMaxResultSizeChars
	}
	if prev, ok := state.Replacements[result.ToolUseID]; ok {
		result.Content = prev
		return result
	}
	content := result.Content
	if strings.TrimSpace(content) == "" {
		state.SeenIDs[result.ToolUseID] = true
		result.Content = "(" + result.ToolName + " completed with no output)"
		return result
	}
	if strings.HasPrefix(content, PersistedOutputTag) {
		state.SeenIDs[result.ToolUseID] = true
		state.Replacements[result.ToolUseID] = content
		return result
	}
	if len(content) <= threshold {
		return result
	}
	// 大输出不直接塞回模型上下文，只保留 preview 和磁盘路径，避免挤爆上下文窗口。
	replacement, ok := persist(content, result.ToolUseID, state.SessionID)
	if !ok {
		return result
	}
	state.SeenIDs[result.ToolUseID] = true
	state.Replacements[result.ToolUseID] = replacement
	result.Content = replacement
	return result
}

func ApplyToolResultBudget(results []ResultContent, state *ReplacementState, limit int) []ResultContent {
	if state == nil {
		state = NewReplacementState()
	}
	if limit <= 0 {
		limit = MaxBatchChars
	}
	visible := 0
	type candidate struct {
		index int
		size  int
	}
	var candidates []candidate
	for i, r := range results {
		if prev, ok := state.Replacements[r.ToolUseID]; ok {
			results[i].Content = prev
			visible += len(prev)
			continue
		}
		visible += len(r.Content)
		if !state.SeenIDs[r.ToolUseID] && strings.TrimSpace(r.Content) != "" && !strings.HasPrefix(r.Content, PersistedOutputTag) {
			candidates = append(candidates, candidate{index: i, size: len(r.Content)})
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].size > candidates[j].size })
	for _, c := range candidates {
		if visible <= limit {
			break
		}
		r := results[c.index]
		replacement, ok := persist(r.Content, r.ToolUseID, state.SessionID)
		state.SeenIDs[r.ToolUseID] = true
		if !ok {
			continue
		}
		state.Replacements[r.ToolUseID] = replacement
		results[c.index].Content = replacement
		visible = visible - c.size + len(replacement)
	}
	for _, r := range results {
		state.SeenIDs[r.ToolUseID] = true
	}
	return results
}

func persist(content, toolUseID, sessionID string) (string, bool) {
	path := filepath.Join(config.HomeDir(), "tool-results", sanitize(sessionID), sanitize(toolUseID)+".txt")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", false
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", false
	}
	preview := content
	hasMore := false
	if len(preview) > PreviewSizeChars {
		preview = preview[:PreviewSizeChars]
		if i := strings.LastIndex(preview, "\n"); i > PreviewSizeChars/2 {
			preview = preview[:i]
		}
		hasMore = true
	}
	var parts []string
	parts = append(parts, PersistedOutputTag)
	parts = append(parts, fmt.Sprintf("Output too large (%s). Full output saved to: %s", formatChars(len(content)), path))
	parts = append(parts, "", fmt.Sprintf("Preview (first %s):", formatChars(PreviewSizeChars)), preview)
	if hasMore {
		parts = append(parts, "...")
	}
	parts = append(parts, PersistedOutputClosingTag)
	return strings.Join(parts, "\n"), true
}

func sanitize(s string) string {
	re := regexp.MustCompile(`[^a-zA-Z0-9._-]`)
	out := re.ReplaceAllString(s, "_")
	if out == "" {
		return randomID()
	}
	return out
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func formatChars(n int) string {
	if n >= 1000000 {
		return fmt.Sprintf("%.1fM chars", float64(n)/1000000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dK chars", n/1000)
	}
	return fmt.Sprintf("%d chars", n)
}
