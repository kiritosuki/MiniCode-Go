package compact

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
)

const clearMarker = "[Output cleared for context space]"

var compactableTools = map[string]bool{
	"list_files": true, "grep_files": true, "read_file": true,
	"run_command": true, "web_fetch": true, "web_search": true,
}

const (
	snipThreshold          = 0.70
	snipTargetUtilization  = 0.60
	snipKeepRecentMessages = 12
	snipMinGroups          = 6
	minContextFreeTokens   = 2000
	collapseKeepRecent     = 12
	collapseMinGroups      = 4
	collapseThreshold      = 0.75
	collapseTargetUsage    = 0.65
	collapseMaxSpans       = 2
	microcompactThreshold  = 0.50
	keepRecentToolResults  = 3
)

func Microcompact(messages []agent.ChatMessage, model string) []agent.ChatMessage {
	stats := ComputeStats(messages, model)
	if stats.Utilization < microcompactThreshold {
		return messages
	}
	var indices []int
	for i, msg := range messages {
		if msg.Role == "tool_result" && compactableTools[msg.ToolName] {
			indices = append(indices, i)
		}
	}
	if len(indices) <= keepRecentToolResults {
		return messages
	}
	out := append([]agent.ChatMessage{}, messages...)
	for _, idx := range indices[:len(indices)-keepRecentToolResults] {
		out[idx].Content = clearMarker
	}
	return out
}

type SnipResult struct {
	Messages        []agent.ChatMessage
	DidSnip         bool
	TokensBefore    int
	TokensAfter     int
	TokensFreed     int
	RemovedIDs      []string
	BoundaryMessage *agent.ChatMessage
	Reason          string
}

func Snip(messages []agent.ChatMessage, model string) SnipResult {
	before := TokenCount(messages).TotalTokens
	if len(messages) <= snipKeepRecentMessages+snipMinGroups {
		return SnipResult{Messages: messages, TokensBefore: before, TokensAfter: before, Reason: "too_few_messages"}
	}
	stats := ComputeStats(messages, model)
	if stats.Utilization < snipThreshold {
		return SnipResult{Messages: messages, TokensBefore: before, TokensAfter: before, Reason: "below_threshold"}
	}
	target := before - int(float64(stats.EffectiveInput)*snipTargetUtilization)
	start, end, tokens, ok := selectSafeRange(messages, target, snipKeepRecentMessages, snipMinGroups, nil)
	if !ok {
		return SnipResult{Messages: messages, TokensBefore: before, TokensAfter: before, Reason: "no_safe_range"}
	}
	removed := messages[start:end]
	removedIDs := make([]string, 0, len(removed))
	for i, msg := range removed {
		if msg.ID != "" {
			removedIDs = append(removedIDs, msg.ID)
		} else {
			removedIDs = append(removedIDs, fmt.Sprintf("message-%d", start+i))
		}
	}
	boundary := buildSnipBoundary(removedIDs, len(removed), tokens)
	out := append([]agent.ChatMessage{}, messages[:start]...)
	out = append(out, boundary)
	out = append(out, messages[end:]...)
	for i := range out {
		out[i] = MarkUsageStale(out[i], "conversation was snipped after this provider usage was recorded")
	}
	after := TokenCount(out).TotalTokens
	if after >= before || before-after < minContextFreeTokens {
		return SnipResult{Messages: messages, TokensBefore: before, TokensAfter: before, Reason: "below_min_tokens"}
	}
	out[start].TokensFreed = before - after
	out[start].Content = snipBoundaryContent(len(removed), before-after)
	boundary = out[start]
	return SnipResult{Messages: out, DidSnip: true, TokensBefore: before, TokensAfter: after, TokensFreed: before - after, RemovedIDs: removedIDs, BoundaryMessage: &boundary, Reason: "snipped_safe_middle_interval"}
}

type messageGroup struct {
	start     int
	end       int
	tokens    int
	protected bool
}

// buildMessageGroups 把 assistant tool_use 与紧随其后的 tool_result 绑定为一组。
// 这是上下文裁剪的安全边界：任何压缩/裁剪都不能把一次工具调用拆成半截。
func buildMessageGroups(messages []agent.ChatMessage) []messageGroup {
	groups := make([]messageGroup, 0, len(messages))
	for i := 0; i < len(messages); {
		end := i + 1
		if messages[i].Role == "assistant_tool_call" {
			if end < len(messages) && messages[end].Role == "tool_result" && sameToolUse(messages[i], messages[end]) {
				end++
			}
		}
		group := messageGroup{start: i, end: end, tokens: EstimateMessagesTokens(messages[i:end])}
		for _, msg := range messages[i:end] {
			if protected(msg) {
				group.protected = true
				break
			}
		}
		if messages[i].Role == "tool_result" {
			group.protected = true
		}
		if messages[i].Role == "assistant_tool_call" && end == i+1 {
			group.protected = true
		}
		groups = append(groups, group)
		i = end
	}
	protectImportantNeighbors(groups, messages)
	return groups
}

func sameToolUse(call, result agent.ChatMessage) bool {
	if call.ToolUseID == "" || result.ToolUseID == "" {
		return true
	}
	return call.ToolUseID == result.ToolUseID
}

func selectSafeRange(messages []agent.ChatMessage, targetTokens, keepRecent, minGroups int, collapsed map[string]bool) (int, int, int, bool) {
	if targetTokens < minContextFreeTokens {
		targetTokens = minContextFreeTokens
	}
	maxEnd := len(messages) - keepRecent
	if last := lastUserIndex(messages); last >= 0 && last < maxEnd {
		maxEnd = last
	}
	if maxEnd <= 1 {
		return 0, 0, 0, false
	}
	startAfterBoundary := 1
	for i := 0; i < maxEnd; i++ {
		if isBoundary(messages[i]) {
			startAfterBoundary = i + 1
		}
	}
	if maxEnd-startAfterBoundary < minGroups {
		return 0, 0, 0, false
	}
	groups := buildMessageGroups(messages)
	type candidate struct {
		startGroup int
		endGroup   int
		tokens     int
	}
	best := candidate{startGroup: -1}
	runStart := -1
	runTokens := 0
	// 只选择连续安全区间，避免把一次工具调用、编辑上下文或错误诊断切成半截。
	evaluate := func(endGroup int) bool {
		if runStart < 0 || endGroup-runStart < minGroups {
			return false
		}
		if runTokens >= targetTokens {
			best = candidate{startGroup: runStart, endGroup: endGroup, tokens: runTokens}
			return true
		}
		if runTokens > best.tokens {
			best = candidate{startGroup: runStart, endGroup: endGroup, tokens: runTokens}
		}
		return false
	}
	for idx, group := range groups {
		eligible := group.start >= startAfterBoundary && group.end <= maxEnd && !group.protected && !containsCollapsed(messages[group.start:group.end], group.start, collapsed)
		if !eligible {
			if evaluate(idx) {
				break
			}
			runStart = -1
			runTokens = 0
			continue
		}
		if runStart < 0 {
			runStart = idx
		}
		runTokens += group.tokens
	}
	evaluate(len(groups))
	if best.startGroup < 0 || best.tokens < minContextFreeTokens {
		return 0, 0, 0, false
	}
	return groups[best.startGroup].start, groups[best.endGroup-1].end, best.tokens, true
}

func buildSnipBoundary(removedIDs []string, removedCount, tokensFreed int) agent.ChatMessage {
	ts := time.Now().UnixMilli()
	first := "none"
	if len(removedIDs) > 0 {
		first = removedIDs[0]
	}
	return agent.ChatMessage{
		ID:           fmt.Sprintf("snip-%d-%s", ts, first),
		Role:         "snip_boundary",
		Content:      snipBoundaryContent(removedCount, tokensFreed),
		RemovedIDs:   removedIDs,
		RemovedCount: removedCount,
		TokensFreed:  tokensFreed,
		Timestamp:    ts,
	}
}

func snipBoundaryContent(removedCount, tokensFreed int) string {
	return strings.Join([]string{
		"[Snipped earlier conversation segment]",
		"",
		"A middle portion of the earlier conversation was removed to preserve context space.",
		"",
		"Removed range:",
		fmt.Sprintf("- messages: %d", removedCount),
		fmt.Sprintf("- approximate tokens freed: %d", max(0, tokensFreed)),
		"",
		"The recent conversation and active task context are preserved.",
	}, "\n")
}

func BuildAnthropicSnipBoundaryText() string {
	return strings.Join([]string{
		"[Snipped earlier conversation segment]",
		"",
		"A middle portion of the earlier conversation was removed to preserve context space.",
		"The recent conversation and active task context are preserved.",
	}, "\n")
}

func protectImportantNeighbors(groups []messageGroup, messages []agent.ChatMessage) {
	for i := range groups {
		if groupHasProtectedTool(messages[groups[i].start:groups[i].end]) {
			protectNeighborGroups(groups, i)
		}
		if groupHasImportantError(messages[groups[i].start:groups[i].end]) {
			protectNeighborGroups(groups, i)
		}
	}
}

func protectNeighborGroups(groups []messageGroup, idx int) {
	for i := idx - 1; i <= idx+1; i++ {
		if i >= 0 && i < len(groups) {
			groups[i].protected = true
		}
	}
}

func groupHasProtectedTool(messages []agent.ChatMessage) bool {
	for _, msg := range messages {
		if isProtectedToolName(msg.ToolName) {
			return true
		}
	}
	return false
}

func groupHasImportantError(messages []agent.ChatMessage) bool {
	for _, msg := range messages {
		if msg.IsError {
			return true
		}
		text := strings.ToLower(msg.Content)
		for _, marker := range []string{"error", "failed", "failure", "exception", "traceback", "permission denied"} {
			if strings.Contains(text, marker) {
				return true
			}
		}
	}
	return false
}

func containsCollapsed(messages []agent.ChatMessage, start int, collapsed map[string]bool) bool {
	if len(collapsed) == 0 {
		return false
	}
	for i, msg := range messages {
		if collapsed[messageID(msg, start+i)] {
			return true
		}
		if msg.ID != "" && collapsed[msg.ID] {
			return true
		}
	}
	return false
}

func lastUserIndex(messages []agent.ChatMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" {
			return i
		}
	}
	return -1
}

func ManualCompact(messages []agent.ChatMessage) ([]agent.ChatMessage, string, bool) {
	if len(messages) <= 12 {
		return messages, "Nothing to compact.", false
	}
	boundary := len(messages) - 10
	compressed := messages[1:boundary]
	keep := messages[boundary:]
	var lines []string
	for _, msg := range compressed {
		switch msg.Role {
		case "user":
			lines = append(lines, "User: "+truncate(msg.Content, 300))
		case "assistant", "assistant_progress":
			lines = append(lines, "Assistant: "+truncate(msg.Content, 300))
		case "assistant_tool_call":
			lines = append(lines, "Tool call: "+msg.ToolName)
		case "tool_result":
			lines = append(lines, "Tool result: "+msg.ToolName+" "+truncate(msg.Content, 300))
		}
	}
	summary := agent.ChatMessage{Role: "context_summary", Content: strings.Join(lines, "\n"), CompressedCount: len(compressed), Timestamp: time.Now().UnixMilli()}
	out := []agent.ChatMessage{messages[0], summary}
	for _, msg := range keep {
		out = append(out, MarkUsageStale(msg, "conversation was compacted after this provider usage was recorded"))
	}
	return out, fmt.Sprintf("Compacted %d messages into a context summary.", len(compressed)), true
}

type CompressionResult struct {
	Messages     []agent.ChatMessage
	Summary      agent.ChatMessage
	RemovedCount int
	TokensBefore int
	TokensAfter  int
}

// CompactConversation 使用模型生成结构化摘要，替换较早上下文并保留最近 tail。
// 这是 TS 版 auto/manual compact 的核心思想：不是简单删除旧消息，而是把可继续工作的事实压缩成 summary。
func CompactConversation(messages []agent.ChatMessage, adapter agent.ModelAdapter) (*CompressionResult, error) {
	if len(messages) <= 12 {
		return nil, nil
	}
	before := TokenCount(messages).TotalTokens
	boundary := findRetentionBoundary(messages)
	if boundary <= 1 {
		return nil, nil
	}
	toCompress := messages[1:boundary]
	keep := messages[boundary:]
	conversation := messagesToText(toCompress)
	request := []agent.ChatMessage{
		{Role: "system", Content: "You are a helpful assistant that summarizes conversations concisely."},
		{Role: "user", Content: buildSummaryPrompt(conversation)},
	}
	step, err := adapter.Next(request)
	if err != nil {
		return nil, err
	}
	if step.Type != "assistant" || strings.TrimSpace(step.Content) == "" {
		return nil, nil
	}
	summaryText := parseSummary(step.Content)
	if summaryText == "" {
		return nil, nil
	}
	summary := agent.ChatMessage{Role: "context_summary", Content: summaryText, CompressedCount: len(toCompress), Timestamp: time.Now().UnixMilli()}
	out := []agent.ChatMessage{messages[0], summary}
	for _, msg := range keep {
		out = append(out, MarkUsageStale(msg, "conversation was compacted after this provider usage was recorded"))
	}
	after := TokenCount(out).TotalTokens
	return &CompressionResult{Messages: out, Summary: summary, RemovedCount: len(toCompress), TokensBefore: before, TokensAfter: after}, nil
}

func AutoCompact(messages []agent.ChatMessage, model string, adapter agent.ModelAdapter) ([]agent.ChatMessage, *CompressionResult) {
	stats := ComputeStats(messages, model)
	if stats.Utilization < 0.85 {
		return messages, nil
	}
	result, err := CompactConversation(messages, adapter)
	if err != nil || result == nil {
		return messages, nil
	}
	return result.Messages, result
}

func findRetentionBoundary(messages []agent.ChatMessage) int {
	tokenSum := 0
	boundary := len(messages)
	for i := len(messages) - 1; i >= 1; i-- {
		tokens := EstimateMessageTokens(messages[i])
		if tokenSum+tokens > 24000 {
			break
		}
		tokenSum += tokens
		boundary = i
	}
	minBoundary := len(messages) - 12
	if minBoundary < 1 {
		minBoundary = 1
	}
	if boundary > minBoundary {
		boundary = minBoundary
	}
	return boundary
}

func messagesToText(messages []agent.ChatMessage) string {
	var parts []string
	for _, msg := range messages {
		switch msg.Role {
		case "user":
			parts = append(parts, "[User]: "+msg.Content)
		case "assistant", "assistant_progress":
			parts = append(parts, "[Assistant]: "+msg.Content)
		case "assistant_tool_call":
			parts = append(parts, "[Tool Call: "+msg.ToolName+"]: "+fmt.Sprint(msg.Input))
		case "tool_result":
			parts = append(parts, "[Tool Result: "+msg.ToolName+"]: "+truncate(msg.Content, 500))
		case "context_summary":
			parts = append(parts, "[Previous Summary]: "+msg.Content)
		}
	}
	return strings.Join(parts, "\n\n")
}

func buildSummaryPrompt(conversationText string) string {
	return `You are summarizing a conversation for context compression.
Produce a structured summary in <summary> tags.

Sections:
1. Primary Request
2. Key Decisions
3. Files Modified
4. Errors Encountered
5. Current State
6. Pending Tasks

Rules:
- Be concise but preserve actionable details such as file paths, command outputs, and errors.
- Use <summary> tags for the final output.
- The summary will replace all messages before the recent tail.

Conversation to summarize:

` + conversationText
}

func parseSummary(response string) string {
	re := regexp.MustCompile(`(?s)<summary>(.*?)</summary>`)
	if match := re.FindStringSubmatch(response); len(match) > 1 {
		return strings.TrimSpace(match[1])
	}
	analysis := regexp.MustCompile(`(?s)<analysis>.*?</analysis>`)
	cleaned := strings.TrimSpace(analysis.ReplaceAllString(response, ""))
	return cleaned
}

func protected(msg agent.ChatMessage) bool {
	if isBoundary(msg) {
		return true
	}
	if isProtectedToolName(msg.ToolName) {
		return true
	}
	if groupHasImportantError([]agent.ChatMessage{msg}) {
		return true
	}
	return false
}

func isBoundary(msg agent.ChatMessage) bool {
	return msg.Role == "system" || msg.Role == "context_summary" || msg.Role == "snip_boundary"
}

func isProtectedToolName(toolName string) bool {
	name := strings.TrimSpace(strings.ToLower(toolName))
	if name == "" {
		return false
	}
	return strings.Contains(name, "edit") || strings.Contains(name, "write") || strings.Contains(name, "patch") || strings.Contains(name, "modify")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
