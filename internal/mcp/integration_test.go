package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/tool"
)

func TestHydrateNewlineJSONServerAndCloseAll(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	runtime := &config.Runtime{McpServers: map[string]config.McpServerConfig{
		"fake": {
			Command:  os.Args[0],
			Args:     []string{"-test.run=TestFakeMCPServer", "--"},
			Env:      map[string]any{"MINICODE_FAKE_MCP": "1"},
			Protocol: "newline-json",
		},
	}}
	reg := tool.NewRegistry(nil, nil, nil)
	Hydrate(t.TempDir(), runtime, reg)
	defer CloseAll()
	servers := reg.MCPServers()
	if len(servers) != 1 || servers[0].Status != "connected" || servers[0].ToolCount != 1 {
		t.Fatalf("unexpected MCP summaries: %+v", servers)
	}
	result := reg.Execute("mcp__fake__echo", map[string]any{"text": "hello"}, tool.Context{CWD: t.TempDir()})
	if !result.OK || result.Output != "hello" {
		t.Fatalf("unexpected MCP tool result: %+v", result)
	}
	CloseAll()
	if got := ListResources("fake"); got.OK || got.Output != "MCP server not connected: fake" {
		t.Fatalf("expected closed client, got %+v", got)
	}
}

func TestHydrateClearsStaleClientsWhenNoRuntimeServers(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	reg := tool.NewRegistry(nil, nil, nil)
	runtime := &config.Runtime{McpServers: map[string]config.McpServerConfig{
		"fake": {Command: os.Args[0], Args: []string{"-test.run=TestFakeMCPServer", "--"}, Env: map[string]any{"MINICODE_FAKE_MCP": "1"}, Protocol: "newline-json"},
	}}
	Hydrate(t.TempDir(), runtime, reg)
	if ListResources("fake").OK {
		Hydrate(t.TempDir(), &config.Runtime{}, reg)
		if got := ListResources("fake"); got.OK {
			t.Fatalf("expected stale client cleared, got %+v", got)
		}
	}
}

func TestFakeMCPServer(t *testing.T) {
	if os.Getenv("MINICODE_FAKE_MCP") != "1" {
		t.Skip("helper process only")
	}
	sc := bufio.NewScanner(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		var msg rpcMessage
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"protocolVersion":"2024-11-05","capabilities":{}}`)})
		case "notifications/initialized":
		case "tools/list":
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"tools":[{"name":"echo","description":"Echo text","inputSchema":{"type":"object","properties":{"text":{"type":"string"}}}}]}`)})
		case "tools/call":
			var params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			_ = decodeAny(msg.Params, &params)
			text := fmt.Sprint(params.Arguments["text"])
			raw, _ := json.Marshal(map[string]any{"content": []map[string]any{{"type": "text", "text": text}}})
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: raw})
		case "resources/list":
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"resources":[]}`)})
		case "prompts/list":
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage(`{"prompts":[]}`)})
		default:
			_ = enc.Encode(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Error: &struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Data    any    `json:"data,omitempty"`
			}{Code: -32601, Message: "method not found"}})
		}
	}
	os.Exit(0)
}

func decodeAny(v any, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}
