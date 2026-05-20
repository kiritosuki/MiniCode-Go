package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/compact"
	"github.com/kirito/minicode-go/internal/history"
	"github.com/kirito/minicode-go/internal/permissions"
	"github.com/kirito/minicode-go/internal/prompt"
	"github.com/kirito/minicode-go/internal/session"
	"github.com/kirito/minicode-go/internal/storage"
	"github.com/kirito/minicode-go/internal/tool"
)

type Event struct {
	Kind     string
	Name     string
	Input    any
	Output   string
	IsError  bool
	Request  permissions.Request
	Response chan permissions.PromptResult
	Messages []agent.ChatMessage
	Collapse *compact.CollapseState
	Saved    int
}

type Model struct {
	cwd          string
	sessionID    string
	model        agent.ModelAdapter
	reg          *tool.Registry
	perm         *permissions.Manager
	messages     []agent.ChatMessage
	alreadySaved int
	resultStore  *storage.ReplacementState
	modelName    string
	collapse     compact.CollapseState
	events       chan Event
	input        textarea.Model
	view         viewport.Model
	renderer     *glamour.TermRenderer
	transcript   []string
	running      bool
	pending      *Event
	feedbackMode bool
	feedbackText string
	permSelected int
	permScroll   int
	width        int
	height       int
	history      []string
	historyPos   int
}

func New(cwd, sessionID string, adapter agent.ModelAdapter, reg *tool.Registry, perm *permissions.Manager, events chan Event, resumeMessages []agent.ChatMessage, alreadySaved int, modelName string, collapseState compact.CollapseState) Model {
	ta := textarea.New()
	ta.Placeholder = "输入任务，或 /help 查看命令"
	ta.Focus()
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	historyEntries := history.Load()
	vp := viewport.New(80, 20)
	renderer, _ := glamour.NewTermRenderer(glamour.WithAutoStyle(), glamour.WithWordWrap(90))
	messages := []agent.ChatMessage{{Role: "system", Content: prompt.BuildSystemPrompt(cwd, perm.Summary(), reg.Skills(), reg.MCPServers())}}
	var transcript []string
	if len(resumeMessages) > 0 {
		messages = append(messages, resumeMessages...)
		for _, msg := range resumeMessages {
			switch msg.Role {
			case "user":
				transcript = append(transcript, fmt.Sprintf("**你**\n\n%s", msg.Content))
			case "assistant":
				transcript = append(transcript, fmt.Sprintf("**MiniCode**\n\n%s", msg.Content))
			case "assistant_progress":
				transcript = append(transcript, fmt.Sprintf("**进度**\n\n%s", msg.Content))
			case "assistant_tool_call":
				transcript = append(transcript, fmt.Sprintf("**工具**\n\n运行工具 `%s`", msg.ToolName))
			}
		}
	}
	if events == nil {
		events = make(chan Event, 64)
	}
	if !collapseState.Enabled {
		collapseState = compact.NewCollapseState()
	}
	model := Model{cwd: cwd, sessionID: sessionID, model: adapter, reg: reg, perm: perm, messages: messages, events: events, input: ta, view: vp, renderer: renderer, resultStore: storage.NewReplacementState(), transcript: transcript, alreadySaved: alreadySaved, modelName: modelName, collapse: collapseState, history: historyEntries, historyPos: len(historyEntries)}
	model.refresh()
	return model
}

func (m Model) Init() tea.Cmd { return textarea.Blink }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.input.SetWidth(msg.Width - 4)
		m.view.Width = msg.Width
		m.view.Height = msg.Height - 7
	case tea.KeyMsg:
		if m.pending != nil {
			return m.handlePermissionKey(msg)
		}
		switch msg.String() {
		case "ctrl+c":
			return m, tea.Quit
		case "up":
			if strings.TrimSpace(m.input.Value()) == "" && len(m.history) > 0 {
				if m.historyPos > 0 {
					m.historyPos--
				}
				m.input.SetValue(m.history[m.historyPos])
				return m, nil
			}
		case "down":
			if len(m.history) > 0 && m.historyPos < len(m.history) {
				m.historyPos++
				if m.historyPos >= len(m.history) {
					m.input.Reset()
				} else {
					m.input.SetValue(m.history[m.historyPos])
				}
				return m, nil
			}
		case "enter":
			if m.running {
				return m, nil
			}
			text := strings.TrimSpace(m.input.Value())
			if text == "" {
				return m, nil
			}
			if text == "/exit" {
				return m, tea.Quit
			}
			m.input.Reset()
			m.history = appendUnique(m.history, text)
			m.historyPos = len(m.history)
			_ = history.Save([]string{text}, m.cwd, m.sessionID)
			m.add("user", text)
			if out, ok := HandleLocalCommand(text, m.cwd, m.reg); ok {
				m.add("assistant", out)
				m.refresh()
				return m, nil
			}
			if handled, out := m.handleSessionCommand(text); handled {
				m.add("assistant", out)
				m.refresh()
				return m, nil
			}
			if toolName, payload, ok := parseToolShortcut(text); ok {
				m.running = true
				m.perm.BeginTurn()
				return m, tea.Batch(m.runLocalTool(toolName, payload), m.waitEvent())
			}
			m.running = true
			m.messages[0] = agent.ChatMessage{Role: "system", Content: prompt.BuildSystemPrompt(m.cwd, m.perm.Summary(), m.reg.Skills(), m.reg.MCPServers())}
			m.messages = append(m.messages, agent.ChatMessage{Role: "user", Content: text})
			m.perm.BeginTurn()
			return m, tea.Batch(m.runTurn(), m.waitEvent())
		}
	case Event:
		switch msg.Kind {
		case "progress":
			m.add("progress", msg.Output)
		case "tool_start":
			m.add("tool", fmt.Sprintf("运行工具 `%s` %v", msg.Name, msg.Input))
		case "tool_result":
			prefix := "完成"
			if msg.IsError {
				prefix = "失败"
			}
			m.add("tool", fmt.Sprintf("%s `%s`\n%s", prefix, msg.Name, summarize(msg.Output)))
		case "assistant":
			m.add("assistant", msg.Output)
		case "permission":
			m.pending = &msg
			m.permSelected = 0
			m.permScroll = 0
			m.add("permission", formatPermission(msg.Request))
		case "done":
			m.running = false
			m.pending = nil
			m.perm.EndTurn()
			if msg.Collapse != nil {
				m.collapse = *msg.Collapse
			}
			if len(msg.Messages) > 0 {
				m.messages = msg.Messages
				saveFrom := m.alreadySaved
				if msg.Saved > 0 {
					saveFrom = msg.Saved
				}
				_ = session.Save(m.cwd, m.sessionID, m.messages, saveFrom)
				m.alreadySaved = len(m.messages) - 1
			}
		}
		m.refresh()
		if m.running || m.pending != nil {
			return m, m.waitEvent()
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.view, _ = m.view.Update(msg)
	return m, cmd
}

func parseToolShortcut(input string) (string, map[string]any, bool) {
	switch {
	case input == "/ls" || strings.HasPrefix(input, "/ls "):
		path := strings.TrimSpace(strings.TrimPrefix(input, "/ls"))
		return "list_files", map[string]any{"path": path}, true
	case strings.HasPrefix(input, "/grep "):
		body := strings.TrimSpace(strings.TrimPrefix(input, "/grep "))
		parts := strings.SplitN(body, "::", 2)
		payload := map[string]any{"pattern": parts[0]}
		if len(parts) == 2 && strings.TrimSpace(parts[1]) != "" {
			payload["path"] = strings.TrimSpace(parts[1])
		}
		return "grep_files", payload, true
	case strings.HasPrefix(input, "/read "):
		return "read_file", map[string]any{"path": strings.TrimSpace(strings.TrimPrefix(input, "/read "))}, true
	case strings.HasPrefix(input, "/write "):
		parts := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(input, "/write ")), "::", 2)
		if len(parts) != 2 {
			return "", nil, false
		}
		return "write_file", map[string]any{"path": parts[0], "content": parts[1]}, true
	case strings.HasPrefix(input, "/modify "):
		parts := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(input, "/modify ")), "::", 2)
		if len(parts) != 2 {
			return "", nil, false
		}
		return "modify_file", map[string]any{"path": parts[0], "content": parts[1]}, true
	case strings.HasPrefix(input, "/edit "):
		parts := strings.SplitN(strings.TrimSpace(strings.TrimPrefix(input, "/edit ")), "::", 3)
		if len(parts) != 3 {
			return "", nil, false
		}
		return "edit_file", map[string]any{"path": parts[0], "search": parts[1], "replace": parts[2]}, true
	case strings.HasPrefix(input, "/patch "):
		parts := strings.Split(strings.TrimSpace(strings.TrimPrefix(input, "/patch ")), "::")
		if len(parts) < 3 || len(parts)%2 != 1 {
			return "", nil, false
		}
		var replacements []map[string]any
		for i := 1; i < len(parts); i += 2 {
			replacements = append(replacements, map[string]any{"search": parts[i], "replace": parts[i+1]})
		}
		return "patch_file", map[string]any{"path": parts[0], "replacements": replacements}, true
	case strings.HasPrefix(input, "/cmd "):
		body := strings.TrimSpace(strings.TrimPrefix(input, "/cmd "))
		payload := map[string]any{"command": body}
		if parts := strings.SplitN(body, "::", 2); len(parts) == 2 && strings.TrimSpace(parts[0]) != "" {
			payload["cwd"] = strings.TrimSpace(parts[0])
			payload["command"] = strings.TrimSpace(parts[1])
		}
		return "run_command", payload, true
	}
	return "", nil, false
}

func (m *Model) handleSessionCommand(input string) (bool, string) {
	switch {
	case input == "/new":
		_ = session.Clear(m.cwd, m.sessionID)
		m.sessionID = session.NewID()
		m.messages = []agent.ChatMessage{{Role: "system", Content: prompt.BuildSystemPrompt(m.cwd, m.perm.Summary(), m.reg.Skills(), m.reg.MCPServers())}}
		m.transcript = nil
		m.alreadySaved = 0
		return true, "Started a new session."
	case strings.HasPrefix(input, "/rename "):
		title := strings.TrimSpace(strings.TrimPrefix(input, "/rename "))
		if title == "" {
			return true, "用法: /rename <name>"
		}
		ok, err := session.Rename(m.cwd, m.sessionID, title)
		if err != nil {
			return true, err.Error()
		}
		if !ok {
			return true, "Current session has not been saved yet."
		}
		return true, "Renamed current session to " + title
	case input == "/fork":
		if err := session.Save(m.cwd, m.sessionID, m.messages, m.alreadySaved); err != nil {
			return true, err.Error()
		}
		id, err := session.Fork(m.cwd, m.sessionID)
		if err != nil {
			return true, err.Error()
		}
		if id == "" {
			return true, "Nothing to fork."
		}
		m.sessionID = id
		m.alreadySaved = len(m.messages) - 1
		return true, "Forked current session as " + id
	case input == "/resume":
		metas, err := session.List(m.cwd)
		if err != nil {
			return true, err.Error()
		}
		if len(metas) == 0 {
			return true, "No saved sessions for this project."
		}
		var lines []string
		for _, meta := range metas {
			lines = append(lines, fmt.Sprintf("%s  %s  messages=%d", meta.ID, meta.Title, meta.MessageCount))
		}
		return true, strings.Join(lines, "\n")
	case strings.HasPrefix(input, "/resume "):
		id := strings.TrimSpace(strings.TrimPrefix(input, "/resume "))
		loaded, saved, err := session.Load(m.cwd, id)
		if err != nil {
			return true, err.Error()
		}
		m.sessionID = id
		m.messages = append([]agent.ChatMessage{{Role: "system", Content: prompt.BuildSystemPrompt(m.cwd, m.perm.Summary(), m.reg.Skills(), m.reg.MCPServers())}}, loaded...)
		m.alreadySaved = saved
		m.transcript = nil
		for _, msg := range loaded {
			if msg.Role == "user" {
				m.add("user", msg.Content)
			} else if msg.Role == "assistant" {
				m.add("assistant", msg.Content)
			}
		}
		return true, "Resumed session " + id
	case input == "/compact":
		before := compact.TokenCount(m.messages).TotalTokens
		next, message, changed := compact.ManualCompact(m.messages)
		if changed {
			m.messages = next
			after := compact.TokenCount(next).TotalTokens
			retained := []agent.ChatMessage{}
			if len(next) > 2 {
				retained = next[2:]
			}
			_ = session.AppendCompactBoundary(m.cwd, m.sessionID, next[1].Content, "manual", before, after, retained)
			m.alreadySaved = len(m.messages) - 1
		}
		return true, message
	case input == "/snip":
		result := compact.Snip(m.messages, "")
		if !result.DidSnip {
			return true, "Nothing safe to snip: " + result.Reason
		}
		m.messages = result.Messages
		if result.BoundaryMessage != nil {
			_ = session.AppendSnipBoundary(m.cwd, m.sessionID, *result.BoundaryMessage)
		}
		m.alreadySaved = len(m.messages) - 1
		return true, fmt.Sprintf("Snipped %d messages and freed ~%d tokens.", len(result.RemovedIDs), result.TokensFreed)
	case input == "/collapse":
		result := compact.ApplyCollapseIfNeeded(m.messages, m.modelName, m.model, m.collapse, true)
		m.collapse = result.State
		if !result.Collapsed {
			stats := compact.ComputeStats(result.Messages, m.modelName)
			return true, fmt.Sprintf("Nothing safe to collapse. Context stats: %d/%d tokens (%.0f%%), level=%s", stats.TotalTokens, stats.EffectiveInput, stats.Utilization*100, stats.WarningLevel)
		}
		saved := 0
		for _, span := range result.Spans {
			saved += span.TokensBefore - span.TokensAfter
			_ = session.AppendContextCollapseSpan(m.cwd, m.sessionID, span)
		}
		return true, fmt.Sprintf("Context collapse projected %d span(s), saving ~%d tokens. Original transcript is preserved.", len(result.Spans), saved)
	}
	return false, ""
}

func (m Model) View() string {
	header := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205")).Render("MiniCode-Go") + "  " + m.cwd
	status := ""
	if m.running {
		status = lipgloss.NewStyle().Foreground(lipgloss.Color("214")).Render("running")
	}
	if m.pending != nil {
		status = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Render("permission: press choice key")
	}
	body := m.view.View()
	if m.pending != nil {
		body += "\n" + m.permissionModal()
	}
	return header + "  " + status + "\n" + body + "\n" + m.input.View() + "\n"
}

func (m *Model) add(kind, text string) {
	label := map[string]string{"user": "你", "assistant": "MiniCode", "progress": "进度", "tool": "工具", "permission": "审批"}[kind]
	if label == "" {
		label = kind
	}
	m.transcript = append(m.transcript, fmt.Sprintf("**%s**\n\n%s", label, text))
}

func (m *Model) refresh() {
	content := strings.Join(m.transcript, "\n\n---\n\n")
	if m.renderer != nil {
		if rendered, err := m.renderer.Render(content); err == nil {
			content = rendered
		}
	}
	m.view.SetContent(content)
	m.view.GotoBottom()
}

func (m Model) runTurn() tea.Cmd {
	return func() tea.Msg {
		// baseTranscript 是会话/UI 真实记录；prepared 是发给模型的上下文。
		// context-collapse 只能作用在模型可见投影层，不能覆盖真实 transcript。
		baseTranscript := append([]agent.ChatMessage{}, m.messages...)
		prepared := append([]agent.ChatMessage{}, m.messages...)
		savedBase := m.alreadySaved
		if m.modelName != "" {
			prepared = compact.Microcompact(prepared, m.modelName)
			if snip := compact.Snip(prepared, m.modelName); snip.DidSnip {
				prepared = snip.Messages
				baseTranscript = snip.Messages
				if snip.BoundaryMessage != nil {
					_ = session.AppendSnipBoundary(m.cwd, m.sessionID, *snip.BoundaryMessage)
				}
				savedBase = len(baseTranscript) - 1
			}
			if compacted, result := compact.AutoCompact(prepared, m.modelName, m.model); result != nil {
				prepared = compacted
				baseTranscript = compacted
				retained := []agent.ChatMessage{}
				if len(compacted) > 2 {
					retained = compacted[2:]
				}
				_ = session.AppendCompactBoundary(m.cwd, m.sessionID, result.Summary.Content, "auto", result.TokensBefore, result.TokensAfter, retained)
				savedBase = len(baseTranscript) - 1
			}
			collapseResult := compact.ApplyCollapseIfNeeded(prepared, m.modelName, m.model, m.collapse, false)
			m.collapse = collapseResult.State
			for _, span := range collapseResult.Spans {
				_ = session.AppendContextCollapseSpan(m.cwd, m.sessionID, span)
			}
			prepared = collapseResult.Messages
		}
		done := agent.RunTurn(agent.TurnOptions{
			Model: m.model, Tools: m.reg, Messages: prepared, CWD: m.cwd,
			ToolContext: tool.Context{CWD: m.cwd, Permission: m.perm}, ResultStore: m.resultStore,
			Callbacks: agent.TurnCallbacks{
				OnToolStart: func(name string, input any) { m.events <- Event{Kind: "tool_start", Name: name, Input: input} },
				OnToolResult: func(name, output string, isError bool) {
					m.events <- Event{Kind: "tool_result", Name: name, Output: output, IsError: isError}
				},
				OnAssistant: func(content string) { m.events <- Event{Kind: "assistant", Output: content} },
				OnProgress:  func(content string) { m.events <- Event{Kind: "progress", Output: content} },
			},
		})
		nextTranscript := append([]agent.ChatMessage{}, baseTranscript...)
		if len(done) >= len(prepared) {
			nextTranscript = append(nextTranscript, done[len(prepared):]...)
		} else {
			nextTranscript = done
		}
		m.events <- Event{Kind: "done", Messages: nextTranscript, Collapse: &m.collapse, Saved: savedBase}
		return nil
	}
}

func (m Model) runLocalTool(name string, payload map[string]any) tea.Cmd {
	return func() tea.Msg {
		m.events <- Event{Kind: "tool_start", Name: name, Input: payload}
		result := m.reg.Execute(name, payload, tool.Context{CWD: m.cwd, Permission: m.perm})
		m.events <- Event{Kind: "tool_result", Name: name, Output: result.Output, IsError: !result.OK}
		m.events <- Event{Kind: "done"}
		return nil
	}
}

func (m Model) waitEvent() tea.Cmd {
	return func() tea.Msg { return <-m.events }
}

func (m Model) handlePermissionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if m.pending == nil {
		return m, nil
	}
	if m.feedbackMode {
		switch key {
		case "enter":
			m.pending.Response <- permissions.PromptResult{Decision: permissions.DenyWithFeedback, Feedback: m.feedbackText}
			m.pending = nil
			m.feedbackMode = false
			m.feedbackText = ""
			return m, m.waitEvent()
		case "backspace":
			runes := []rune(m.feedbackText)
			if len(runes) > 0 {
				m.feedbackText = string(runes[:len(runes)-1])
			}
		case "esc":
			m.feedbackMode = false
			m.feedbackText = ""
		default:
			if len(msg.Runes) > 0 {
				m.feedbackText += string(msg.Runes)
			}
		}
		m.add("permission", "请输入拒绝原因或修正建议，Enter 确认：\n"+m.feedbackText)
		m.refresh()
		return m, nil
	}
	switch key {
	case "up":
		if m.permSelected > 0 {
			m.permSelected--
		}
		return m, nil
	case "down":
		if m.permSelected < len(m.pending.Request.Choices)-1 {
			m.permSelected++
		}
		return m, nil
	case "pgup":
		m.permScroll -= 8
		if m.permScroll < 0 {
			m.permScroll = 0
		}
		return m, nil
	case "pgdown":
		m.permScroll += 8
		return m, nil
	case "enter":
		if len(m.pending.Request.Choices) > 0 {
			choice := m.pending.Request.Choices[m.permSelected]
			if choice.Decision == permissions.DenyWithFeedback {
				m.feedbackMode = true
				m.feedbackText = ""
				return m, nil
			}
			m.pending.Response <- permissions.PromptResult{Decision: choice.Decision}
			m.pending = nil
			return m, m.waitEvent()
		}
	}
	for _, choice := range m.pending.Request.Choices {
		if key == choice.Key {
			if choice.Decision == permissions.DenyWithFeedback {
				m.feedbackMode = true
				m.feedbackText = ""
				m.add("permission", "请输入拒绝原因或修正建议，Enter 确认。")
				m.refresh()
				return m, nil
			}
			m.pending.Response <- permissions.PromptResult{Decision: choice.Decision}
			m.pending = nil
			return m, m.waitEvent()
		}
	}
	return m, nil
}

func (m Model) permissionModal() string {
	if m.pending == nil {
		return ""
	}
	if m.feedbackMode {
		return lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("196")).
			Padding(1, 2).
			Render("拒绝并给模型反馈\n\n" + m.feedbackText + "\n\nEnter 确认，Esc 返回")
	}
	req := m.pending.Request
	details := req.Details
	if m.permScroll > len(details) {
		m.permScroll = len(details)
	}
	end := m.permScroll + 14
	if end > len(details) {
		end = len(details)
	}
	var lines []string
	lines = append(lines, req.Summary, "")
	lines = append(lines, details[m.permScroll:end]...)
	if len(details) > end {
		lines = append(lines, "... PageDown 查看更多")
	}
	lines = append(lines, "")
	for i, choice := range req.Choices {
		prefix := "  "
		if i == m.permSelected {
			prefix = "> "
		}
		lines = append(lines, fmt.Sprintf("%s[%s] %s", prefix, choice.Key, choice.Label))
	}
	lines = append(lines, "", "↑/↓ 选择，Enter 确认，快捷键直接选择，PageUp/PageDown 滚动")
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("214")).
		Padding(1, 2).
		Render(strings.Join(lines, "\n"))
}

func appendUnique(items []string, value string) []string {
	if value == "" {
		return items
	}
	for _, item := range items {
		if item == value {
			return items
		}
	}
	return append(items, value)
}

func formatPermission(req permissions.Request) string {
	var b strings.Builder
	b.WriteString(req.Summary + "\n\n")
	for _, d := range req.Details {
		b.WriteString(d + "\n")
	}
	b.WriteString("\n")
	for _, c := range req.Choices {
		b.WriteString(fmt.Sprintf("[%s] %s\n", c.Key, c.Label))
	}
	return b.String()
}

func summarize(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1200 {
		return s[:1200] + "\n..."
	}
	if s == "" {
		return "(no output)"
	}
	return s
}

func SpinnerTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return nil })
}
