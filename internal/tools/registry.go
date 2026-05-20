package tools

import (
	"fmt"
	"strings"

	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/mcp"
	"github.com/kirito/minicode-go/internal/skills"
	"github.com/kirito/minicode-go/internal/tool"
)

func DefaultRegistry(cwd string, runtime *config.Runtime) *tool.Registry {
	discovered := skills.Discover(cwd)
	servers := connectingMCP(runtime)
	reg := tool.NewRegistry([]tool.Definition{
		AskUser(),
		ListFiles(),
		GrepFiles(),
		ReadFile(),
		WriteFile(),
		ModifyFile(),
		EditFile(),
		PatchFile(),
		RunCommand(),
		LoadSkill(cwd),
		WebFetch(),
		WebSearch(),
	}, discovered, servers)
	reg.AddTools(MCPHelpers(reg))
	mcp.Hydrate(cwd, runtime, reg)
	return reg
}

func connectingMCP(runtime *config.Runtime) []tool.McpServerSummary {
	if runtime == nil {
		return nil
	}
	var out []tool.McpServerSummary
	for name, server := range runtime.McpServers {
		status := "connecting"
		if server.Enabled != nil && !*server.Enabled {
			status = "disabled"
		}
		endpoint := strings.TrimSpace(server.URL)
		if endpoint == "" {
			endpoint = strings.TrimSpace(server.Command + " " + strings.Join(server.Args, " "))
		}
		out = append(out, tool.McpServerSummary{Name: name, Command: endpoint, Status: status, ToolCount: 0, Protocol: server.Protocol})
	}
	return out
}

func FormatTools(reg *tool.Registry) string {
	var lines []string
	for _, t := range reg.List() {
		lines = append(lines, fmt.Sprintf("%s: %s", t.Name, t.Description))
	}
	return strings.Join(lines, "\n")
}
