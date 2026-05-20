package session

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/compact"
	"github.com/kirito/minicode-go/internal/config"
)

type Event struct {
	Type              string                `json:"type"`
	Subtype           string                `json:"subtype,omitempty"`
	Message           *agent.ChatMessage    `json:"message,omitempty"`
	UUID              string                `json:"uuid"`
	Timestamp         string                `json:"timestamp"`
	SessionID         string                `json:"sessionId"`
	CWD               string                `json:"cwd"`
	ParentUUID        *string               `json:"parentUuid"`
	LogicalParentUUID *string               `json:"logicalParentUuid,omitempty"`
	Title             string                `json:"title,omitempty"`
	Compact           *CompactMetadata      `json:"compactMetadata,omitempty"`
	Snip              *SnipBoundaryMetadata `json:"snipMetadata,omitempty"`
	Collapse          *compact.CollapseSpan `json:"contextCollapseSpan,omitempty"`
}

type CompactMetadata struct {
	Trigger    string `json:"trigger"`
	PreTokens  int    `json:"preTokens"`
	PostTokens int    `json:"postTokens"`
}

type SnipBoundaryMetadata struct {
	Type              string   `json:"type"`
	RemovedMessageIDs []string `json:"removedMessageIds"`
	RemovedCount      int      `json:"removedCount"`
	TokensFreed       int      `json:"tokensFreed"`
	Timestamp         string   `json:"timestamp"`
	CreatedAt         string   `json:"createdAt"`
}

type Meta struct {
	ID           string
	Title        string
	MessageCount int
	UpdatedAt    int64
}

type ProjectMeta struct {
	Dir             string
	SessionCount    int
	LatestUpdatedAt int64
}

func NewID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])[:8]
}

func projectDirName(cwd string) string {
	name := strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(cwd)
	return strings.TrimLeft(name, "-")
}

func filePath(cwd, sessionID string) string {
	return filepath.Join(config.ProjectsDir(), projectDirName(cwd), sessionID+".jsonl")
}

func Save(cwd, sessionID string, messages []agent.ChatMessage, alreadySaved int) error {
	path := filePath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	existing := map[string]bool{}
	var parent *string
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
		for sc.Scan() {
			var e Event
			if json.Unmarshal(sc.Bytes(), &e) == nil {
				existing[e.UUID] = true
				id := e.UUID
				parent = &id
			}
		}
		_ = f.Close()
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for i := 1; i < len(messages); i++ {
		msg := messages[i]
		if msg.ID != "" && existing[msg.ID] {
			continue
		}
		if msg.ID == "" && i-1 < alreadySaved {
			continue
		}
		if msg.ID == "" {
			msg.ID = NewID()
			messages[i].ID = msg.ID
		}
		e := Event{Type: roleType(msg.Role), Message: &msg, UUID: msg.ID, Timestamp: time.Now().Format(time.RFC3339), SessionID: sessionID, CWD: cwd, ParentUUID: parent}
		if msg.Role == "snip_boundary" {
			e.Snip = snipMetadata(msg, e.Timestamp)
		}
		line, _ := json.Marshal(e)
		if _, err := f.Write(append(line, '\n')); err != nil {
			return err
		}
		id := msg.ID
		parent = &id
	}
	return nil
}

func Load(cwd, sessionID string) ([]agent.ChatMessage, int, error) {
	path := filePath(cwd, sessionID)
	events, err := readEvents(path)
	if err != nil {
		return nil, 0, err
	}
	// compact_boundary 之前的历史已经被摘要替代，恢复时只加载 active context。
	start := lastCompactBoundaryIndex(events) + 1
	var messages []agent.ChatMessage
	for _, e := range reconstructSnippedEvents(events[start:]) {
		if e.Message != nil {
			msg := *e.Message
			msg.ID = e.UUID
			messages = append(messages, msg)
		}
	}
	return messages, len(messages), nil
}

func Clear(cwd, sessionID string) error {
	err := os.Remove(filePath(cwd, sessionID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func List(cwd string) ([]Meta, error) {
	dir := filepath.Join(config.ProjectsDir(), projectDirName(cwd))
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var metas []Meta
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		title, count := extractTitle(path)
		metas = append(metas, Meta{
			ID: strings.TrimSuffix(e.Name(), ".jsonl"), Title: title,
			MessageCount: count, UpdatedAt: st.ModTime().UnixMilli(),
		})
	}
	for i := 0; i < len(metas); i++ {
		for j := i + 1; j < len(metas); j++ {
			if metas[j].UpdatedAt > metas[i].UpdatedAt {
				metas[i], metas[j] = metas[j], metas[i]
			}
		}
	}
	return metas, nil
}

func ListAllProjects() ([]ProjectMeta, error) {
	entries, err := os.ReadDir(config.ProjectsDir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []ProjectMeta
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(config.ProjectsDir(), entry.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		meta := ProjectMeta{Dir: entry.Name()}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
				continue
			}
			st, err := os.Stat(filepath.Join(dir, f.Name()))
			if err != nil {
				continue
			}
			meta.SessionCount++
			if st.ModTime().UnixMilli() > meta.LatestUpdatedAt {
				meta.LatestUpdatedAt = st.ModTime().UnixMilli()
			}
		}
		if meta.SessionCount > 0 {
			out = append(out, meta)
		}
	}
	sortProjects(out)
	return out, nil
}

func CleanupExpired(cwd string, maxAgeMs int64) (int, error) {
	dir := filepath.Join(config.ProjectsDir(), projectDirName(cwd))
	return cleanupDir(dir, maxAgeMs)
}

func CleanupAllExpired(maxAgeMs int64) (int, error) {
	entries, err := os.ReadDir(config.ProjectsDir())
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	total := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		removed, err := cleanupDir(filepath.Join(config.ProjectsDir(), entry.Name()), maxAgeMs)
		if err != nil {
			return total, err
		}
		total += removed
	}
	return total, nil
}

func cleanupDir(dir string, maxAgeMs int64) (int, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	now := time.Now().UnixMilli()
	removed := 0
	for _, f := range files {
		if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		path := filepath.Join(dir, f.Name())
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		if maxAgeMs >= 0 && now-st.ModTime().UnixMilli() > maxAgeMs {
			if err := os.Remove(path); err == nil {
				removed++
			}
		}
	}
	remaining, _ := os.ReadDir(dir)
	if len(remaining) == 0 {
		_ = os.Remove(dir)
	}
	return removed, nil
}

func Rename(cwd, sessionID, title string) (bool, error) {
	if _, err := os.Stat(filePath(cwd, sessionID)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	e := Event{Type: "rename", UUID: NewID(), Timestamp: time.Now().Format(time.RFC3339), SessionID: sessionID, CWD: cwd, Title: title}
	line, _ := json.Marshal(e)
	f, err := os.OpenFile(filePath(cwd, sessionID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return true, err
}

func Fork(cwd, sessionID string) (string, error) {
	loaded, _, err := Load(cwd, sessionID)
	if err != nil {
		return "", err
	}
	if len(loaded) == 0 {
		return "", nil
	}
	newID := NewID()
	messages := append([]agent.ChatMessage{{Role: "system", Content: ""}}, loaded...)
	if err := Save(cwd, newID, messages, 0); err != nil {
		return "", err
	}
	_, _ = Rename(cwd, newID, titleForFork(cwd, sessionID))
	return newID, nil
}

func AppendSnipBoundary(cwd, sessionID string, boundary agent.ChatMessage) error {
	path := filePath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	last := readLastEventUUID(path)
	now := time.Now().Format(time.RFC3339)
	if boundary.ID == "" {
		boundary.ID = NewID()
	}
	e := Event{
		Type:              "snip_boundary",
		Subtype:           "snip_boundary",
		Message:           &boundary,
		UUID:              boundary.ID,
		Timestamp:         now,
		SessionID:         sessionID,
		CWD:               cwd,
		LogicalParentUUID: last,
		Snip:              snipMetadata(boundary, now),
	}
	return appendEvents(path, []Event{e})
}

func AppendCompactBoundary(cwd, sessionID, summaryText, trigger string, preTokens, postTokens int, retained []agent.ChatMessage) error {
	path := filePath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	last := readLastEventUUID(path)
	now := time.Now().Format(time.RFC3339)
	boundary := Event{
		Type:              "compact_boundary",
		Subtype:           "compact_boundary",
		UUID:              NewID(),
		Timestamp:         now,
		SessionID:         sessionID,
		CWD:               cwd,
		LogicalParentUUID: last,
		Compact:           &CompactMetadata{Trigger: trigger, PreTokens: preTokens, PostTokens: postTokens},
	}
	summary := agent.ChatMessage{Role: "user", Content: summaryText}
	summaryID := NewID()
	parent := boundary.UUID
	events := []Event{boundary, {
		Type:       "user",
		Message:    &summary,
		UUID:       summaryID,
		Timestamp:  now,
		SessionID:  sessionID,
		CWD:        cwd,
		ParentUUID: &parent,
	}}
	parent = summaryID
	for _, msg := range retained {
		if msg.ID == "" {
			msg.ID = NewID()
		}
		event := Event{Type: roleType(msg.Role), Message: &msg, UUID: msg.ID, Timestamp: now, SessionID: sessionID, CWD: cwd, ParentUUID: &parent}
		if msg.Role == "snip_boundary" {
			event.Snip = snipMetadata(msg, now)
		}
		events = append(events, event)
		parent = msg.ID
	}
	return appendEvents(path, events)
}

func AppendContextCollapseSpan(cwd, sessionID string, span compact.CollapseSpan) error {
	path := filePath(cwd, sessionID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	last := readLastEventUUID(path)
	e := Event{Type: "context_collapse", Subtype: "context_collapse", UUID: span.ID, Timestamp: time.Now().Format(time.RFC3339), SessionID: sessionID, CWD: cwd, LogicalParentUUID: last, Collapse: &span}
	return appendEvents(path, []Event{e})
}

func LoadContextCollapseState(cwd, sessionID string) compact.CollapseState {
	path := filePath(cwd, sessionID)
	events, err := readEvents(path)
	if err != nil {
		return compact.NewCollapseState()
	}
	state := compact.NewCollapseState()
	start := lastCompactBoundaryIndex(events) + 1
	for _, e := range events[start:] {
		if e.Type == "context_collapse" && e.Collapse != nil && e.Collapse.Status == "committed" {
			state.Spans = append(state.Spans, *e.Collapse)
		}
	}
	return state
}

func LoadTranscript(cwd, sessionID string) []struct{ Kind, Body, ToolName, Status string } {
	events, err := readEvents(filePath(cwd, sessionID))
	if err != nil {
		return nil
	}
	var out []struct{ Kind, Body, ToolName, Status string }
	for _, e := range reconstructSnippedEvents(events) {
		switch e.Type {
		case "compact_boundary":
			body := "[Context compacted"
			if e.Compact != nil {
				body = body + ": " + intString(e.Compact.PreTokens) + " -> " + intString(e.Compact.PostTokens) + " tokens"
			}
			out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "assistant", Body: body + "]"})
		case "snip_boundary":
			body := "[Snipped earlier context"
			if e.Snip != nil {
				body = body + ": removed " + intString(e.Snip.RemovedCount) + " messages, freed ~" + intString(e.Snip.TokensFreed) + " tokens"
			}
			out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "assistant", Body: body + "]"})
		case "summary":
			out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "assistant", Body: "[Context summary]"})
		default:
			if e.Message == nil {
				continue
			}
			msg := *e.Message
			switch msg.Role {
			case "user":
				out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "user", Body: msg.Content})
			case "assistant":
				out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "assistant", Body: msg.Content})
			case "assistant_progress":
				out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "progress", Body: msg.Content})
			case "assistant_tool_call":
				body, _ := json.Marshal(msg.Input)
				out = append(out, struct{ Kind, Body, ToolName, Status string }{Kind: "tool", Body: string(body), ToolName: msg.ToolName, Status: "success"})
			}
		}
	}
	return out
}

func readEvents(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var events []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for sc.Scan() {
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) == nil {
			events = append(events, e)
		}
	}
	return events, sc.Err()
}

func appendEvents(path string, events []Event) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for _, e := range events {
		line, _ := json.Marshal(e)
		if _, err := f.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return nil
}

func readLastEventUUID(path string) *string {
	events, err := readEvents(path)
	if err != nil || len(events) == 0 {
		return nil
	}
	id := events[len(events)-1].UUID
	return &id
}

func lastCompactBoundaryIndex(events []Event) int {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Type == "compact_boundary" {
			return i
		}
	}
	return -1
}

func reconstructSnippedEvents(events []Event) []Event {
	// snip boundary 是 append-only 事件：原始被移除消息仍在文件中，
	// 这里按 removedMessageIds 把它们投影成一个 boundary，保留 transcript 语义。
	removed := map[string][]Event{}
	for _, e := range events {
		if e.Type != "snip_boundary" || e.Snip == nil || len(e.Snip.RemovedMessageIDs) == 0 {
			continue
		}
		for _, id := range e.Snip.RemovedMessageIDs {
			removed[id] = append(removed[id], e)
		}
	}
	if len(removed) == 0 {
		return events
	}
	inserted := map[string]bool{}
	var out []Event
	for _, e := range events {
		if e.Type == "snip_boundary" {
			continue
		}
		if snips := removed[e.UUID]; len(snips) > 0 {
			for _, snip := range snips {
				if !inserted[snip.UUID] {
					out = append(out, snip)
					inserted[snip.UUID] = true
				}
			}
			continue
		}
		out = append(out, e)
	}
	return out
}

func snipMetadata(msg agent.ChatMessage, now string) *SnipBoundaryMetadata {
	return &SnipBoundaryMetadata{
		Type:              "snip_boundary",
		RemovedMessageIDs: append([]string{}, msg.RemovedIDs...),
		RemovedCount:      msg.RemovedCount,
		TokensFreed:       msg.TokensFreed,
		Timestamp:         now,
		CreatedAt:         now,
	}
}

func intString(n int) string {
	return strconv.Itoa(n)
}

func extractTitle(path string) (string, int) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0
	}
	defer f.Close()
	title := ""
	count := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		count++
		var e Event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		if e.Type == "rename" && strings.TrimSpace(e.Title) != "" {
			title = e.Title
		}
		if title == "" && e.Type == "user" && e.Message != nil && strings.TrimSpace(e.Message.Content) != "" {
			title = strings.TrimSpace(e.Message.Content)
			if len(title) > 60 {
				title = title[:60] + "..."
			}
		}
	}
	return title, count
}

func titleForFork(cwd, sessionID string) string {
	metas, _ := List(cwd)
	base := "session"
	for _, m := range metas {
		if m.ID == sessionID && strings.TrimSpace(m.Title) != "" {
			base = m.Title
			break
		}
	}
	return base + "_fork1"
}

func sortProjects(projects []ProjectMeta) {
	for i := 0; i < len(projects); i++ {
		for j := i + 1; j < len(projects); j++ {
			if projects[j].LatestUpdatedAt > projects[i].LatestUpdatedAt {
				projects[i], projects[j] = projects[j], projects[i]
			}
		}
	}
}

func roleType(role string) string {
	switch role {
	case "system":
		return "system"
	case "user":
		return "user"
	case "assistant":
		return "assistant"
	case "assistant_thinking":
		return "thinking"
	case "assistant_progress":
		return "progress"
	case "assistant_tool_call":
		return "tool_call"
	case "tool_result":
		return "tool_result"
	case "context_summary":
		return "summary"
	case "snip_boundary":
		return "snip_boundary"
	default:
		return "user"
	}
}
