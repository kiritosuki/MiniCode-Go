package model

import (
	"strings"
	"testing"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
)

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Fatalf("expected 2s, got %v", got)
	}
	if got := parseRetryAfter(""); got >= 0 {
		t.Fatalf("expected negative duration for empty retry-after, got %v", got)
	}
}

func TestAnthropicSnipBoundaryText(t *testing.T) {
	_, messages := toAnthropicMessages([]agent.ChatMessage{{Role: "snip_boundary", Content: "local detailed content"}})
	if len(messages) != 1 || len(messages[0].Content) != 1 {
		t.Fatalf("unexpected messages: %+v", messages)
	}
	text, _ := messages[0].Content[0]["text"].(string)
	if !strings.Contains(text, "[Snipped earlier conversation segment]") || strings.Contains(text, "local detailed content") {
		t.Fatalf("unexpected snip boundary text: %q", text)
	}
}
