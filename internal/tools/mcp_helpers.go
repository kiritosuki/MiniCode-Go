package tools

import (
	"encoding/json"

	"github.com/kirito/minicode-go/internal/mcp"
	"github.com/kirito/minicode-go/internal/tool"
)

// MCPHelpers 暴露与 TS 版一致的 MCP resource/prompt helper tool 名称。
func MCPHelpers(reg *tool.Registry) []tool.Definition {
	return []tool.Definition{
		{
			Name:        "list_mcp_resources",
			Description: "List resources published by configured MCP servers.",
			InputSchema: tool.ObjectSchema(map[string]any{"server": map[string]any{"type": "string"}}),
			Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
				var in struct {
					Server string `json:"server"`
				}
				_ = json.Unmarshal(raw, &in)
				return mcp.ListResources(in.Server)
			},
		},
		{
			Name:        "read_mcp_resource",
			Description: "Read one resource from a configured MCP server.",
			InputSchema: tool.ObjectSchema(map[string]any{"server": map[string]any{"type": "string"}, "uri": map[string]any{"type": "string"}}, "server", "uri"),
			Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
				var in struct{ Server, URI string }
				var obj map[string]any
				_ = json.Unmarshal(raw, &obj)
				in.Server, _ = obj["server"].(string)
				in.URI, _ = obj["uri"].(string)
				return mcp.ReadResource(in.Server, in.URI)
			},
		},
		{
			Name:        "list_mcp_prompts",
			Description: "List prompts published by configured MCP servers.",
			InputSchema: tool.ObjectSchema(map[string]any{"server": map[string]any{"type": "string"}}),
			Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
				var in struct {
					Server string `json:"server"`
				}
				_ = json.Unmarshal(raw, &in)
				return mcp.ListPrompts(in.Server)
			},
		},
		{
			Name:        "get_mcp_prompt",
			Description: "Get one prompt from a configured MCP server.",
			InputSchema: tool.ObjectSchema(map[string]any{"server": map[string]any{"type": "string"}, "name": map[string]any{"type": "string"}, "arguments": map[string]any{"type": "object"}}, "server", "name"),
			Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
				var in struct {
					Server    string         `json:"server"`
					Name      string         `json:"name"`
					Arguments map[string]any `json:"arguments"`
				}
				_ = json.Unmarshal(raw, &in)
				return mcp.GetPrompt(in.Server, in.Name, in.Arguments)
			},
		},
	}
}
