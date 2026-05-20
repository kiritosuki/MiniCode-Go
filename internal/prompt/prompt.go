package prompt

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/kirito/minicode-go/internal/tool"
)

func maybeRead(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// BuildSystemPrompt 复刻 TS 版的核心系统提示。
// 它把权限、skills、MCP 状态和 CLAUDE.md 统一投射给模型。
func BuildSystemPrompt(cwd string, permissionSummary []string, skills []tool.SkillSummary, mcpServers []tool.McpServerSummary) string {
	home, _ := os.UserHomeDir()
	parts := []string{
		"You are mini-code, a terminal coding assistant.",
		"Default behavior: inspect the repository, use tools, make code changes when appropriate, and explain results clearly.",
		"Prefer reading files, searching code, editing files, and running verification commands over giving purely theoretical advice.",
		"Current cwd: " + cwd,
		"You can inspect or modify paths outside the current cwd when the user asks, but tool permissions may pause for approval first.",
		"When making code changes, keep them minimal, practical, and working-oriented.",
		"If the user clearly asked you to build, modify, optimize, or generate something, do the work instead of stopping at a plan.",
		"If you need user clarification, call the ask_user tool with one concise question and wait for the user reply. Do not ask clarifying questions as plain assistant text.",
		"When using read_file, pay attention to the header fields. If it says TRUNCATED: yes, continue reading with a larger offset before concluding that the file itself is cut off.",
		"If the user names a skill or clearly asks for a workflow that matches a listed skill, call load_skill before following it.",
		"Structured response protocol:\n- When you are still working and will continue with more tool calls, start your text with <progress>.\n- Only when the task is actually complete and you are ready to hand control back, start your text with <final>.\n- Use ask_user when clarification is required; that tool ends the turn and waits for user input.\n- Do not stop after a progress update. After a <progress> message, continue the task in the next step.\n- Plain assistant text without <progress> is treated as a completed assistant message for this turn.",
	}
	if len(permissionSummary) > 0 {
		parts = append(parts, "Permission context:\n"+strings.Join(permissionSummary, "\n"))
	}
	if len(skills) == 0 {
		parts = append(parts, "Available skills:\n- none discovered")
	} else {
		var lines []string
		for _, s := range skills {
			lines = append(lines, "- "+s.Name+": "+s.Description)
		}
		parts = append(parts, "Available skills:\n"+strings.Join(lines, "\n"))
	}
	if len(mcpServers) > 0 {
		var lines []string
		for _, s := range mcpServers {
			line := "- " + s.Name + ": " + s.Status
			if s.Protocol != "" {
				line += ", protocol=" + s.Protocol
			}
			if s.Error != "" {
				line += " (" + s.Error + ")"
			}
			lines = append(lines, line)
		}
		parts = append(parts, "Configured MCP servers:\n"+strings.Join(lines, "\n"))
	}
	if text := maybeRead(filepath.Join(home, ".claude", "CLAUDE.md")); text != "" {
		parts = append(parts, "Global instructions from ~/.claude/CLAUDE.md:\n"+text)
	}
	if text := maybeRead(filepath.Join(cwd, "CLAUDE.md")); text != "" {
		parts = append(parts, "Project instructions from "+filepath.Join(cwd, "CLAUDE.md")+":\n"+text)
	}
	return strings.Join(parts, "\n\n")
}
