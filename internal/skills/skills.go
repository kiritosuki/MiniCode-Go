package skills

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/kirito/minicode-go/internal/tool"
)

type Loaded struct {
	tool.SkillSummary
	Content string
}

func roots(cwd string) []struct{ root, source string } {
	home, _ := os.UserHomeDir()
	return []struct{ root, source string }{
		{filepath.Join(cwd, ".mini-code", "skills"), "project"},
		{filepath.Join(home, ".mini-code", "skills"), "user"},
		{filepath.Join(cwd, ".claude", "skills"), "compat_project"},
		{filepath.Join(home, ".claude", "skills"), "compat_user"},
	}
}

func description(markdown string) string {
	normalized := strings.ReplaceAll(markdown, "\r\n", "\n")
	for _, block := range strings.Split(normalized, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" || strings.HasPrefix(block, "#") {
			continue
		}
		for _, line := range strings.Split(block, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				return strings.ReplaceAll(line, "`", "")
			}
		}
	}
	return "No description provided."
}

func Discover(cwd string) []tool.SkillSummary {
	seen := map[string]bool{}
	var out []tool.SkillSummary
	for _, r := range roots(cwd) {
		entries, err := os.ReadDir(r.root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] {
				continue
			}
			path := filepath.Join(r.root, e.Name(), "SKILL.md")
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			seen[e.Name()] = true
			out = append(out, tool.SkillSummary{Name: e.Name(), Description: description(string(data)), Path: path, Source: r.source})
		}
	}
	return out
}

func Load(cwd, name string) (*Loaded, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, false
	}
	for _, r := range roots(cwd) {
		path := filepath.Join(r.root, name, "SKILL.md")
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		return &Loaded{SkillSummary: tool.SkillSummary{Name: name, Description: description(string(data)), Path: path, Source: r.source}, Content: string(data)}, true
	}
	return nil, false
}

func managedRoot(scope, cwd string) string {
	if scope == "project" {
		return filepath.Join(cwd, ".mini-code", "skills")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mini-code", "skills")
}

func Install(cwd, sourcePath, name, scope string) (string, string, error) {
	source, err := filepath.Abs(filepath.Join(cwd, sourcePath))
	if err != nil {
		return "", "", err
	}
	filePath := source
	if st, err := os.Stat(source); err == nil && st.IsDir() {
		filePath = filepath.Join(source, "SKILL.md")
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(name) == "" {
		name = filepath.Base(filepath.Dir(filePath))
	}
	targetDir := filepath.Join(managedRoot(scope, cwd), name)
	targetPath := filepath.Join(targetDir, "SKILL.md")
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(targetPath, data, 0o644); err != nil {
		return "", "", err
	}
	return name, targetPath, nil
}

func Remove(cwd, name, scope string) (bool, string, error) {
	target := filepath.Join(managedRoot(scope, cwd), name)
	if err := os.RemoveAll(target); err != nil {
		return false, target, err
	}
	return true, target, nil
}
