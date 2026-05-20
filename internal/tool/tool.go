package tool

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/kirito/minicode-go/internal/permissions"
)

type Context struct {
	CWD        string
	Permission *permissions.Manager
}

type BackgroundTask struct {
	TaskID    string `json:"taskId"`
	Type      string `json:"type"`
	Command   string `json:"command"`
	PID       int    `json:"pid"`
	Status    string `json:"status"`
	StartedAt int64  `json:"startedAt"`
}

type Result struct {
	OK             bool
	Output         string
	BackgroundTask *BackgroundTask
	AwaitUser      bool
}

// Definition 是所有本地工具和未来 MCP 工具共享的协议形状。
type Definition struct {
	Name        string
	Description string
	InputSchema map[string]any
	Run         func(input json.RawMessage, ctx Context) Result
}

type SkillSummary struct {
	Name        string
	Description string
	Path        string
	Source      string
}

type McpServerSummary struct {
	Name          string
	Command       string
	Status        string
	ToolCount     int
	ResourceCount *int
	PromptCount   *int
	Protocol      string
	Error         string
}

type Registry struct {
	mu         sync.RWMutex
	tools      []Definition
	skills     []SkillSummary
	mcpServers []McpServerSummary
	disposers  []func() error
}

func NewRegistry(tools []Definition, skills []SkillSummary, servers []McpServerSummary) *Registry {
	return &Registry{tools: append([]Definition{}, tools...), skills: skills, mcpServers: servers}
}

func (r *Registry) List() []Definition {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Definition{}, r.tools...)
}

func (r *Registry) Skills() []SkillSummary {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]SkillSummary{}, r.skills...)
}

func (r *Registry) MCPServers() []McpServerSummary {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]McpServerSummary{}, r.mcpServers...)
}

func (r *Registry) SetMCPServers(servers []McpServerSummary) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mcpServers = append([]McpServerSummary{}, servers...)
}

func (r *Registry) AddTools(next []Definition) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]bool{}
	for _, t := range r.tools {
		seen[t.Name] = true
	}
	for _, t := range next {
		if !seen[t.Name] {
			r.tools = append(r.tools, t)
			seen[t.Name] = true
		}
	}
}

func (r *Registry) Find(name string) (Definition, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, t := range r.tools {
		if t.Name == name {
			return t, true
		}
	}
	return Definition{}, false
}

func (r *Registry) Execute(name string, input any, ctx Context) (result Result) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = Result{OK: false, Output: fmt.Sprintf("Tool panic: %v", recovered)}
		}
	}()
	t, ok := r.Find(name)
	if !ok {
		return Result{OK: false, Output: "Unknown tool: " + name}
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return Result{OK: false, Output: err.Error()}
	}
	return t.Run(raw, ctx)
}

func Decode[T any](raw json.RawMessage, out *T) error {
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("missing tool input")
	}
	return json.Unmarshal(raw, out)
}

func ObjectSchema(properties map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": properties, "required": required}
}
