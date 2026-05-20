package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/kirito/minicode-go/internal/background"
	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/tool"
	"github.com/kirito/minicode-go/internal/tools"
)

var slashCommands = []struct{ Usage, Description string }{
	{"/help", "Show available slash commands."},
	{"/tools", "List tools available to the coding agent."},
	{"/status", "Show current model and config source."},
	{"/model", "Show the current model."},
	{"/model <model-name>", "Persist a model override into ~/.mini-code/settings.json."},
	{"/config-paths", "Show mini-code and Claude fallback settings paths."},
	{"/skills", "List discovered SKILL.md workflows."},
	{"/mcp", "Show configured MCP servers and connection state."},
	{"/tasks", "Show background shell tasks started by run_command."},
	{"/task <id>", "Show one background shell task."},
	{"/task-stop <id>", "Stop one background shell task."},
	{"/resume", "Resume a saved session (use /resume <id> after listing)."},
	{"/rename <name>", "Rename the current session."},
	{"/new", "Clear saved session and start fresh."},
	{"/fork", "Fork current session into a new independent session."},
	{"/compact", "Compress conversation context to free up context window space."},
	{"/collapse", "Show context accounting and projection stats."},
	{"/snip", "Remove a safe middle segment of conversation context without calling the model."},
	{"/permissions", "Show mini-code permission storage path."},
	{"/history", "Show input history storage path."},
	{"/ls [path]", "List files in a directory."},
	{"/grep <pattern>::[path]", "Search text in files."},
	{"/read <path>", "Read a file directly."},
	{"/write <path>::<content>", "Write a file directly."},
	{"/modify <path>::<content>", "Replace a file with reviewed content."},
	{"/edit <path>::<search>::<replace>", "Edit a file by exact replacement."},
	{"/patch <path>::<search1>::<replace1>...", "Apply multiple replacements to one file."},
	{"/cmd [cwd::]<command> [args...]", "Run an allowed development command directly."},
	{"/exit", "Exit mini-code."},
}

func formatSlashCommands() string {
	var lines []string
	for _, c := range slashCommands {
		lines = append(lines, c.Usage+"  "+c.Description)
	}
	return strings.Join(lines, "\n")
}

func HandleLocalCommand(input, cwd string, reg *tool.Registry) (string, bool) {
	switch {
	case input == "/" || input == "/help":
		return formatSlashCommands(), true
	case input == "/tools":
		return tools.FormatTools(reg), true
	case input == "/config-paths":
		return strings.Join([]string{
			"mini-code settings: " + config.SettingsPath(),
			"mini-code permissions: " + config.PermissionsPath(),
			"mini-code mcp: " + config.MCPPath(),
			"compat fallback: " + config.ClaudeSettingsPath(),
		}, "\n"), true
	case input == "/permissions":
		return "permission store: " + config.PermissionsPath(), true
	case input == "/history":
		return "history store: " + config.HistoryPath(), true
	case input == "/skills":
		skills := reg.Skills()
		if len(skills) == 0 {
			return "No skills discovered. Add skills under ~/.mini-code/skills/<name>/SKILL.md, .mini-code/skills/<name>/SKILL.md, .claude/skills/<name>/SKILL.md, or ~/.claude/skills/<name>/SKILL.md.", true
		}
		var lines []string
		for _, s := range skills {
			lines = append(lines, fmt.Sprintf("%s  %s  [%s]", s.Name, s.Description, s.Source))
		}
		return strings.Join(lines, "\n"), true
	case input == "/mcp":
		servers := reg.MCPServers()
		if len(servers) == 0 {
			return "No MCP servers configured. Add mcpServers to ~/.mini-code/settings.json, ~/.mini-code/mcp.json, or project .mcp.json.", true
		}
		var lines []string
		for _, s := range servers {
			suffix := ""
			if s.ResourceCount != nil {
				suffix += fmt.Sprintf("  resources=%d", *s.ResourceCount)
			}
			if s.PromptCount != nil {
				suffix += fmt.Sprintf("  prompts=%d", *s.PromptCount)
			}
			if s.Protocol != "" {
				suffix += "  protocol=" + s.Protocol
			}
			if s.Error != "" {
				suffix += "  error=" + s.Error
			}
			lines = append(lines, fmt.Sprintf("%s  status=%s  tools=%d%s", s.Name, s.Status, s.ToolCount, suffix))
		}
		return strings.Join(lines, "\n"), true
	case input == "/tasks":
		tasks := background.List()
		if len(tasks) == 0 {
			return "No background tasks.", true
		}
		var lines []string
		for _, t := range tasks {
			started := time.UnixMilli(t.StartedAt).Format("15:04:05")
			lines = append(lines, fmt.Sprintf("%s  pid=%d  status=%s  started=%s  %s", t.TaskID, t.PID, t.Status, started, t.Command))
		}
		return strings.Join(lines, "\n"), true
	case strings.HasPrefix(input, "/task-stop "):
		id := strings.TrimSpace(strings.TrimPrefix(input, "/task-stop "))
		task, ok, err := background.Stop(id)
		if err != nil {
			return err.Error(), true
		}
		if !ok {
			return "Task not found: " + id, true
		}
		return fmt.Sprintf("%s  pid=%d  status=%s  %s", task.TaskID, task.PID, task.Status, task.Command), true
	case strings.HasPrefix(input, "/task "):
		id := strings.TrimSpace(strings.TrimPrefix(input, "/task "))
		task, ok := background.Get(id)
		if !ok {
			return "Task not found: " + id, true
		}
		started := time.UnixMilli(task.StartedAt).Format("15:04:05")
		return fmt.Sprintf("%s  pid=%d  status=%s  started=%s  %s", task.TaskID, task.PID, task.Status, started, task.Command), true
	case input == "/status":
		runtime, err := config.LoadRuntime(cwd)
		if err != nil {
			return err.Error(), true
		}
		auth := "ANTHROPIC_API_KEY"
		if runtime.AuthToken != "" {
			auth = "ANTHROPIC_AUTH_TOKEN"
		}
		return strings.Join([]string{
			"model: " + runtime.Model,
			"baseUrl: " + runtime.BaseURL,
			"auth: " + auth,
			fmt.Sprintf("mcp servers: %d", len(runtime.McpServers)),
			runtime.SourceSummary,
		}, "\n"), true
	case input == "/model":
		runtime, err := config.LoadRuntime(cwd)
		if err != nil {
			return err.Error(), true
		}
		return "current model: " + runtime.Model, true
	case strings.HasPrefix(input, "/model "):
		model := strings.TrimSpace(strings.TrimPrefix(input, "/model "))
		if model == "" {
			return "用法: /model <model-name>", true
		}
		if err := config.SaveMiniCodeSettings(config.Settings{Model: model}); err != nil {
			return err.Error(), true
		}
		return "saved model=" + model + " to " + config.SettingsPath(), true
	}
	return "", false
}
