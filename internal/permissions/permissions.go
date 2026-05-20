package permissions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kirito/minicode-go/internal/config"
)

type Decision string

const (
	AllowOnce        Decision = "allow_once"
	AllowAlways      Decision = "allow_always"
	AllowTurn        Decision = "allow_turn"
	AllowAllTurn     Decision = "allow_all_turn"
	DenyOnce         Decision = "deny_once"
	DenyAlways       Decision = "deny_always"
	DenyWithFeedback Decision = "deny_with_feedback"
)

type Choice struct {
	Key      string
	Label    string
	Decision Decision
}

type Request struct {
	Kind    string
	Summary string
	Details []string
	Scope   string
	Choices []Choice
}

type PromptResult struct {
	Decision Decision
	Feedback string
}

type PromptHandler func(Request) PromptResult

type store struct {
	AllowedDirectoryPrefixes []string `json:"allowedDirectoryPrefixes,omitempty"`
	DeniedDirectoryPrefixes  []string `json:"deniedDirectoryPrefixes,omitempty"`
	AllowedCommandPatterns   []string `json:"allowedCommandPatterns,omitempty"`
	DeniedCommandPatterns    []string `json:"deniedCommandPatterns,omitempty"`
	AllowedEditPatterns      []string `json:"allowedEditPatterns,omitempty"`
	DeniedEditPatterns       []string `json:"deniedEditPatterns,omitempty"`
}

type Manager struct {
	mu sync.Mutex

	workspaceRoot string
	prompt        PromptHandler

	allowedDirs         map[string]bool
	deniedDirs          map[string]bool
	sessionAllowedPaths map[string]bool
	sessionDeniedPaths  map[string]bool

	allowedCommands        map[string]bool
	deniedCommands         map[string]bool
	sessionAllowedCommands map[string]bool
	sessionDeniedCommands  map[string]bool

	allowedEdits        map[string]bool
	deniedEdits         map[string]bool
	sessionAllowedEdits map[string]bool
	sessionDeniedEdits  map[string]bool
	turnAllowedEdits    map[string]bool
	turnAllowAllEdits   bool
}

func NewManager(workspaceRoot string, prompt PromptHandler) (*Manager, error) {
	root, _ := filepath.Abs(workspaceRoot)
	m := &Manager{
		workspaceRoot: root, prompt: prompt,
		allowedDirs: map[string]bool{}, deniedDirs: map[string]bool{},
		sessionAllowedPaths: map[string]bool{}, sessionDeniedPaths: map[string]bool{},
		allowedCommands: map[string]bool{}, deniedCommands: map[string]bool{},
		sessionAllowedCommands: map[string]bool{}, sessionDeniedCommands: map[string]bool{},
		allowedEdits: map[string]bool{}, deniedEdits: map[string]bool{},
		sessionAllowedEdits: map[string]bool{}, sessionDeniedEdits: map[string]bool{},
		turnAllowedEdits: map[string]bool{},
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) load() error {
	data, err := os.ReadFile(config.PermissionsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var s store
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	for _, p := range s.AllowedDirectoryPrefixes {
		m.allowedDirs[abs(p)] = true
	}
	for _, p := range s.DeniedDirectoryPrefixes {
		m.deniedDirs[abs(p)] = true
	}
	for _, p := range s.AllowedCommandPatterns {
		m.allowedCommands[p] = true
	}
	for _, p := range s.DeniedCommandPatterns {
		m.deniedCommands[p] = true
	}
	for _, p := range s.AllowedEditPatterns {
		m.allowedEdits[abs(p)] = true
	}
	for _, p := range s.DeniedEditPatterns {
		m.deniedEdits[abs(p)] = true
	}
	return nil
}

func (m *Manager) persist() error {
	if err := os.MkdirAll(config.HomeDir(), 0o755); err != nil {
		return err
	}
	s := store{
		AllowedDirectoryPrefixes: keys(m.allowedDirs), DeniedDirectoryPrefixes: keys(m.deniedDirs),
		AllowedCommandPatterns: keys(m.allowedCommands), DeniedCommandPatterns: keys(m.deniedCommands),
		AllowedEditPatterns: keys(m.allowedEdits), DeniedEditPatterns: keys(m.deniedEdits),
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(config.PermissionsPath(), append(data, '\n'), 0o644)
}

func (m *Manager) BeginTurn() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnAllowedEdits = map[string]bool{}
	m.turnAllowAllEdits = false
}

func (m *Manager) EndTurn() { m.BeginTurn() }

func (m *Manager) Summary() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []string{"cwd: " + m.workspaceRoot}
	if len(m.allowedDirs) == 0 {
		out = append(out, "extra allowed dirs: none")
	} else {
		out = append(out, "extra allowed dirs: "+strings.Join(limit(keys(m.allowedDirs), 4), ", "))
	}
	if len(m.allowedCommands) == 0 {
		out = append(out, "dangerous allowlist: none")
	} else {
		out = append(out, "dangerous allowlist: "+strings.Join(limit(keys(m.allowedCommands), 4), ", "))
	}
	return out
}

func (m *Manager) EnsurePath(targetPath, intent string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := abs(targetPath)
	if within(m.workspaceRoot, target) {
		return nil
	}
	if m.sessionDeniedPaths[target] || matchDir(target, m.deniedDirs) {
		return fmt.Errorf("Access denied for path outside cwd: %s", target)
	}
	if m.sessionAllowedPaths[target] || matchDir(target, m.allowedDirs) {
		return nil
	}
	if m.prompt == nil {
		return fmt.Errorf("Path %s is outside cwd %s. Start minicode in TTY mode to approve it.", target, m.workspaceRoot)
	}
	scope := filepath.Dir(target)
	if intent == "list" || intent == "command_cwd" {
		scope = target
	}
	result := m.prompt(Request{
		Kind: "path", Summary: "mini-code wants " + strings.ReplaceAll(intent, "_", " ") + " access outside the current cwd",
		Details: []string{"cwd: " + m.workspaceRoot, "target: " + target, "scope directory: " + scope},
		Scope:   scope,
		Choices: []Choice{{"y", "allow once", AllowOnce}, {"a", "allow this directory", AllowAlways}, {"n", "deny once", DenyOnce}, {"d", "deny this directory", DenyAlways}},
	})
	switch result.Decision {
	case AllowOnce:
		m.sessionAllowedPaths[target] = true
		return nil
	case AllowAlways:
		m.allowedDirs[scope] = true
		return m.persist()
	case DenyAlways:
		m.deniedDirs[scope] = true
		_ = m.persist()
	default:
		m.sessionDeniedPaths[target] = true
	}
	return fmt.Errorf("Access denied for path outside cwd: %s", target)
}

func (m *Manager) EnsureCommand(command string, args []string, cwd string, forceReason string) error {
	if err := m.EnsurePath(cwd, "command_cwd"); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	reason := strings.TrimSpace(forceReason)
	if reason == "" {
		reason = dangerousReason(command, args)
	}
	if reason == "" {
		return nil
	}
	signature := strings.TrimSpace(strings.Join(append([]string{command}, args...), " "))
	if m.sessionDeniedCommands[signature] || m.deniedCommands[signature] {
		return fmt.Errorf("Command denied: %s", signature)
	}
	if m.sessionAllowedCommands[signature] || m.allowedCommands[signature] {
		return nil
	}
	if m.prompt == nil {
		return fmt.Errorf("Command requires approval: %s. Start minicode in TTY mode to approve it.", signature)
	}
	result := m.prompt(Request{
		Kind: "command", Summary: "mini-code wants approval for this command",
		Details: []string{"cwd: " + cwd, "command: " + signature, "reason: " + reason},
		Scope:   signature,
		Choices: []Choice{{"y", "allow once", AllowOnce}, {"a", "always allow this command", AllowAlways}, {"n", "deny once", DenyOnce}, {"d", "always deny this command", DenyAlways}},
	})
	switch result.Decision {
	case AllowOnce:
		m.sessionAllowedCommands[signature] = true
		return nil
	case AllowAlways:
		m.allowedCommands[signature] = true
		return m.persist()
	case DenyAlways:
		m.deniedCommands[signature] = true
		_ = m.persist()
	default:
		m.sessionDeniedCommands[signature] = true
	}
	return fmt.Errorf("Command denied: %s", signature)
}

func (m *Manager) EnsureEdit(targetPath, diffPreview string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	target := abs(targetPath)
	if m.sessionDeniedEdits[target] || m.deniedEdits[target] {
		return fmt.Errorf("Edit denied: %s", target)
	}
	if m.sessionAllowedEdits[target] || m.turnAllowedEdits[target] || m.turnAllowAllEdits || m.allowedEdits[target] {
		return nil
	}
	if m.prompt == nil {
		return fmt.Errorf("Edit requires approval: %s. Start minicode in TTY mode to review it.", target)
	}
	result := m.prompt(Request{
		Kind: "edit", Summary: "mini-code wants to apply a file modification",
		Details: []string{"target: " + target, "", diffPreview},
		Scope:   target,
		Choices: []Choice{{"1", "apply once", AllowOnce}, {"2", "allow this file in this turn", AllowTurn}, {"3", "allow all edits in this turn", AllowAllTurn}, {"4", "always allow this file", AllowAlways}, {"5", "reject once", DenyOnce}, {"6", "reject and send guidance to model", DenyWithFeedback}, {"7", "always reject this file", DenyAlways}},
	})
	switch result.Decision {
	case AllowOnce:
		m.sessionAllowedEdits[target] = true
		return nil
	case AllowTurn:
		m.turnAllowedEdits[target] = true
		return nil
	case AllowAllTurn:
		m.turnAllowAllEdits = true
		return nil
	case AllowAlways:
		m.allowedEdits[target] = true
		return m.persist()
	case DenyWithFeedback:
		if strings.TrimSpace(result.Feedback) != "" {
			return fmt.Errorf("Edit denied: %s\nUser guidance: %s", target, strings.TrimSpace(result.Feedback))
		}
	case DenyAlways:
		m.deniedEdits[target] = true
		_ = m.persist()
	default:
		m.sessionDeniedEdits[target] = true
	}
	return fmt.Errorf("Edit denied: %s", target)
}

func abs(p string) string { a, _ := filepath.Abs(p); return a }

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func limit(xs []string, n int) []string {
	if len(xs) > n {
		return xs[:n]
	}
	return xs
}

func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && (rel == "." || (!strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && rel != ".." && !filepath.IsAbs(rel)))
}

func matchDir(target string, dirs map[string]bool) bool {
	for dir := range dirs {
		if within(dir, target) {
			return true
		}
	}
	return false
}

func dangerousReason(command string, args []string) string {
	has := func(s string) bool {
		for _, a := range args {
			if a == s {
				return true
			}
		}
		return false
	}
	signature := strings.TrimSpace(strings.Join(append([]string{command}, args...), " "))
	if command == "git" {
		if has("reset") && has("--hard") {
			return "git reset --hard can discard local changes (" + signature + ")"
		}
		if has("clean") {
			return "git clean can delete untracked files (" + signature + ")"
		}
		if has("checkout") && has("--") {
			return "git checkout -- can overwrite working tree files (" + signature + ")"
		}
		if has("push") && (has("--force") || has("-f")) {
			return "git push --force rewrites remote history (" + signature + ")"
		}
	}
	if command == "npm" && has("publish") {
		return "npm publish affects a registry outside this machine (" + signature + ")"
	}
	if command == "node" || command == "python3" || command == "bun" || command == "bash" || command == "sh" {
		return command + " can execute arbitrary local code (" + signature + ")"
	}
	return ""
}
