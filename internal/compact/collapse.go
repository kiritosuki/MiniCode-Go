package compact

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
)

type CollapseSpan struct {
	ID           string
	StartID      string
	EndID        string
	MessageIDs   []string
	Summary      string
	TokensBefore int
	TokensAfter  int
	Status       string
	CreatedAt    int64
	Reason       string
}

type CollapseState struct {
	Spans               []CollapseSpan
	Enabled             bool
	ConsecutiveFailures int
}

type CollapseResult struct {
	Messages  []agent.ChatMessage
	State     CollapseState
	Collapsed bool
	Spans     []CollapseSpan
}

func NewCollapseState() CollapseState {
	return CollapseState{Enabled: true}
}

func ProjectCollapsedView(messages []agent.ChatMessage, state CollapseState) []agent.ChatMessage {
	if !state.Enabled || len(state.Spans) == 0 {
		return messages
	}
	type projection struct {
		start int
		end   int
		msg   agent.ChatMessage
	}
	var projections []projection
	for _, span := range state.Spans {
		if span.Status != "committed" || len(span.MessageIDs) == 0 {
			continue
		}
		start, end, ok := findSpanRange(messages, span)
		if !ok {
			continue
		}
		projections = append(projections, projection{start: start, end: end, msg: collapseSummaryMessage(span)})
	}
	if len(projections) == 0 {
		return messages
	}
	sort.Slice(projections, func(i, j int) bool { return projections[i].start < projections[j].start })
	out := make([]agent.ChatMessage, 0, len(messages))
	cursor := 0
	for _, p := range projections {
		if p.start < cursor {
			continue
		}
		for cursor < p.start {
			out = append(out, MarkUsageStale(messages[cursor], "conversation was context-collapsed in the model-visible projection after this provider usage was recorded"))
			cursor++
		}
		out = append(out, p.msg)
		cursor = p.end
	}
	for cursor < len(messages) {
		out = append(out, MarkUsageStale(messages[cursor], "conversation was context-collapsed in the model-visible projection after this provider usage was recorded"))
		cursor++
	}
	return out
}

func ApplyCollapseIfNeeded(messages []agent.ChatMessage, model string, adapter agent.ModelAdapter, state CollapseState, manual bool) CollapseResult {
	if !state.Enabled {
		return CollapseResult{Messages: ProjectCollapsedView(messages, state), State: state}
	}
	projected := ProjectCollapsedView(messages, state)
	stats := ComputeStats(projected, model)
	if !manual && stats.Utilization < collapseThreshold {
		return CollapseResult{Messages: projected, State: state}
	}
	var newSpans []CollapseSpan
	for len(newSpans) < collapseMaxSpans {
		// collapse 是“模型可见投影”，不删除真实 transcript；新的 span 只记录在状态里。
		projected = ProjectCollapsedView(messages, state)
		stats = ComputeStats(projected, model)
		target := stats.TotalTokens - int(float64(stats.EffectiveInput)*collapseTargetUsage)
		candidate, ok := findCollapseCandidate(messages, target, state)
		if !ok {
			break
		}
		summary, err := summarizeForCollapse(candidate.messages, adapter)
		if err != nil || strings.TrimSpace(summary) == "" {
			state.ConsecutiveFailures++
			if state.ConsecutiveFailures >= 3 {
				state.Enabled = false
			}
			break
		}
		tokensBefore := EstimateMessagesTokens(candidate.messages)
		tokensAfter := EstimateMessageTokens(agent.ChatMessage{Role: "context_summary", Content: summary})
		if tokensBefore-tokensAfter < minContextFreeTokens {
			break
		}
		span := CollapseSpan{
			ID:           fmt.Sprintf("collapse-%d", time.Now().UnixNano()),
			StartID:      messageID(candidate.messages[0], candidate.start),
			EndID:        messageID(candidate.messages[len(candidate.messages)-1], candidate.end-1),
			MessageIDs:   messageIDs(candidate.messages, candidate.start),
			Summary:      summary,
			TokensBefore: tokensBefore,
			TokensAfter:  tokensAfter,
			Status:       "committed",
			CreatedAt:    time.Now().UnixMilli(),
			Reason:       "context_pressure",
		}
		state.Spans = append(state.Spans, span)
		newSpans = append(newSpans, span)
		state.ConsecutiveFailures = 0
		if manual {
			break
		}
	}
	next := ProjectCollapsedView(messages, state)
	return CollapseResult{Messages: next, State: state, Collapsed: len(newSpans) > 0, Spans: newSpans}
}

type collapseCandidate struct {
	start    int
	end      int
	messages []agent.ChatMessage
}

func findCollapseCandidate(messages []agent.ChatMessage, targetTokens int, state CollapseState) (collapseCandidate, bool) {
	if len(messages) < 40 {
		return collapseCandidate{}, false
	}
	collapsed := map[string]bool{}
	for _, span := range state.Spans {
		if span.Status != "committed" {
			continue
		}
		for _, id := range span.MessageIDs {
			collapsed[id] = true
		}
	}
	start, end, _, ok := selectSafeRange(messages, targetTokens, collapseKeepRecent, collapseMinGroups, collapsed)
	if !ok || end-start < 4 {
		return collapseCandidate{}, false
	}
	return collapseCandidate{start: start, end: end, messages: messages[start:end]}, true
}

func summarizeForCollapse(messages []agent.ChatMessage, adapter agent.ModelAdapter) (string, error) {
	text := messagesToText(messages)
	req := []agent.ChatMessage{
		{Role: "system", Content: "You summarize old conversation spans for a coding agent. Preserve file paths, decisions, errors, and current state."},
		{Role: "user", Content: buildSummaryPrompt(text)},
	}
	step, err := adapter.Next(req)
	if err != nil {
		return "", err
	}
	if step.Type != "assistant" {
		return "", nil
	}
	return parseSummary(step.Content), nil
}

func findSpanRange(messages []agent.ChatMessage, span CollapseSpan) (int, int, bool) {
	if len(span.MessageIDs) == 0 {
		return 0, 0, false
	}
	start := -1
	for i, msg := range messages {
		if messageID(msg, i) == span.MessageIDs[0] {
			start = i
			break
		}
	}
	if start < 0 || start+len(span.MessageIDs) > len(messages) {
		return 0, 0, false
	}
	for i, id := range span.MessageIDs {
		if messageID(messages[start+i], start+i) != id {
			return 0, 0, false
		}
	}
	return start, start + len(span.MessageIDs), true
}

func collapseSummaryMessage(span CollapseSpan) agent.ChatMessage {
	content := strings.Join([]string{
		"[Collapsed context summary]",
		"This summary replaces earlier messages in the model-visible context only.",
		"The original transcript is preserved in the session/UI.",
		"",
		span.Summary,
	}, "\n")
	return agent.ChatMessage{ID: "collapse-summary-" + span.ID, Role: "context_summary", Content: content, CompressedCount: len(span.MessageIDs), Timestamp: span.CreatedAt}
}

func messageIDs(messages []agent.ChatMessage, start int) []string {
	ids := make([]string, 0, len(messages))
	for i, msg := range messages {
		ids = append(ids, messageID(msg, start+i))
	}
	return ids
}

func messageID(msg agent.ChatMessage, index int) string {
	if msg.ID != "" {
		return msg.ID
	}
	return fmt.Sprintf("message-%d", index)
}
