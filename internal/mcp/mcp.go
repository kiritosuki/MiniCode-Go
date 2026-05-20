package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/tool"
)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    any    `json:"data,omitempty"`
	} `json:"error,omitempty"`
}

type descriptor struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type stdioClient struct {
	name     string
	cfg      config.McpServerConfig
	cwd      string
	protocol string
	prefer   string
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	pending  sync.Map
	nextID   int64
}

type rpcClient interface {
	start() error
	listTools() ([]descriptor, error)
	toolDefinitions([]descriptor) []tool.Definition
	request(method string, params any, timeout time.Duration) (json.RawMessage, error)
	close() error
	protocolName() string
	serverName() string
}

type httpClient struct {
	name      string
	cfg       config.McpServerConfig
	nextID    int64
	authToken string
}

type pending struct {
	ch chan rpcMessage
}

var clients sync.Map // map[string]rpcClient

func Hydrate(cwd string, runtime *config.Runtime, reg *tool.Registry) {
	// MCP 工具是动态注册的；重新 hydrate 时先清理旧连接，防止 stale client 泄漏。
	CloseAll()
	if runtime == nil || len(runtime.McpServers) == 0 {
		if reg != nil {
			reg.SetMCPServers(nil)
		}
		return
	}
	var summaries []tool.McpServerSummary
	protocolCache := readProtocolCache()
	for name, cfg := range runtime.McpServers {
		if cfg.Enabled != nil && !*cfg.Enabled {
			summaries = append(summaries, tool.McpServerSummary{Name: name, Command: endpoint(cfg), Status: "disabled"})
			continue
		}
		var client rpcClient
		if strings.TrimSpace(cfg.URL) != "" {
			client = &httpClient{name: name, cfg: cfg}
		} else {
			client = &stdioClient{name: name, cfg: cfg, cwd: cwd, prefer: protocolCache[protocolCacheKey(name, cfg)]}
		}
		if err := client.start(); err != nil {
			summaries = append(summaries, tool.McpServerSummary{Name: name, Command: endpoint(cfg), Status: "error", Error: err.Error(), Protocol: client.protocolName()})
			continue
		}
		if strings.TrimSpace(cfg.URL) == "" && client.protocolName() != "" {
			protocolCache[protocolCacheKey(name, cfg)] = client.protocolName()
			_ = writeProtocolCache(protocolCache)
		}
		tools, err := client.listTools()
		if err != nil {
			summaries = append(summaries, tool.McpServerSummary{Name: name, Command: endpoint(cfg), Status: "error", Error: err.Error(), Protocol: client.protocolName()})
			_ = client.close()
			continue
		}
		clients.Store(name, client)
		reg.AddTools(client.toolDefinitions(tools))
		resourcesRaw, _ := client.request("resources/list", map[string]any{}, 3*time.Second)
		promptsRaw, _ := client.request("prompts/list", map[string]any{}, 3*time.Second)
		summaries = append(summaries, tool.McpServerSummary{Name: name, Command: endpoint(cfg), Status: "connected", ToolCount: len(tools), ResourceCount: countListResult(resourcesRaw, "resources"), PromptCount: countListResult(promptsRaw, "prompts"), Protocol: client.protocolName()})
	}
	reg.SetMCPServers(summaries)
}

func CloseAll() {
	clients.Range(func(key, value any) bool {
		if c, ok := value.(rpcClient); ok {
			_ = c.close()
		}
		clients.Delete(key)
		return true
	})
}

func ListResources(server string) tool.Result {
	return withClient(server, func(c rpcClient) (tool.Result, error) {
		raw, err := c.request("resources/list", map[string]any{}, 5*time.Second)
		if err != nil {
			return tool.Result{}, err
		}
		return tool.Result{OK: true, Output: formatResourceList(c.serverName(), raw)}, nil
	})
}

func ReadResource(server, uri string) tool.Result {
	return withClient(server, func(c rpcClient) (tool.Result, error) {
		raw, err := c.request("resources/read", map[string]any{"uri": uri}, 5*time.Second)
		if err != nil {
			return tool.Result{}, err
		}
		return formatReadResourceResult(raw), nil
	})
}

func ListPrompts(server string) tool.Result {
	return withClient(server, func(c rpcClient) (tool.Result, error) {
		raw, err := c.request("prompts/list", map[string]any{}, 5*time.Second)
		if err != nil {
			return tool.Result{}, err
		}
		return tool.Result{OK: true, Output: formatPromptList(c.serverName(), raw)}, nil
	})
}

func GetPrompt(server, name string, args map[string]any) tool.Result {
	return withClient(server, func(c rpcClient) (tool.Result, error) {
		raw, err := c.request("prompts/get", map[string]any{"name": name, "arguments": args}, 5*time.Second)
		if err != nil {
			return tool.Result{}, err
		}
		return formatPromptResult(raw), nil
	})
}

func withClient(server string, fn func(rpcClient) (tool.Result, error)) tool.Result {
	server = strings.TrimSpace(server)
	if server == "" {
		var names []string
		clients.Range(func(key, value any) bool {
			names = append(names, fmt.Sprint(key))
			return true
		})
		if len(names) == 0 {
			return tool.Result{OK: false, Output: "No connected MCP servers."}
		}
		server = names[0]
	}
	value, ok := clients.Load(server)
	if !ok {
		return tool.Result{OK: false, Output: "MCP server not connected: " + server}
	}
	result, err := fn(value.(rpcClient))
	if err != nil {
		return tool.Result{OK: false, Output: err.Error()}
	}
	return result
}

func (c *stdioClient) protocolName() string { return c.protocol }
func (c *stdioClient) serverName() string   { return c.name }

func (c *stdioClient) start() error {
	protocols := []string{"content-length", "newline-json"}
	if c.cfg.Protocol == "newline-json" || c.cfg.Protocol == "content-length" {
		protocols = []string{c.cfg.Protocol}
	} else if c.prefer == "newline-json" || c.prefer == "content-length" {
		protocols = preferProtocol(protocols, c.prefer)
	}
	var last error
	for _, proto := range protocols {
		c.protocol = proto
		if err := c.spawn(); err != nil {
			last = err
			continue
		}
		if _, err := c.request("initialize", map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "mini-code-go", "version": "0.1.0"}}, 10*time.Second); err != nil {
			last = err
			_ = c.close()
			continue
		}
		_ = c.notify("notifications/initialized", map[string]any{})
		return nil
	}
	return last
}

func (c *stdioClient) spawn() error {
	command := strings.TrimSpace(c.cfg.Command)
	if command == "" {
		return fmt.Errorf("MCP server %q has no command configured", c.name)
	}
	cmd := exec.Command(command, c.cfg.Args...)
	cmd.Dir = c.cwd
	if c.cfg.CWD != "" {
		cmd.Dir = filepath.Join(c.cwd, c.cfg.CWD)
	}
	cmd.Env = os.Environ()
	for k, v := range c.cfg.Env {
		cmd.Env = append(cmd.Env, fmt.Sprintf("%s=%v", k, v))
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("Failed to start MCP server %q using command %q: %w", c.name, command, err)
	}
	c.cmd = cmd
	c.stdin = stdin
	go c.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		c.pending.Range(func(key, value any) bool {
			if p, ok := value.(pending); ok {
				p.ch <- rpcMessage{Error: &struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
					Data    any    `json:"data,omitempty"`
				}{Message: "MCP server exited: " + strings.TrimSpace(stderr.String())}}
			}
			return true
		})
	}()
	return nil
}

func (c *stdioClient) listTools() ([]descriptor, error) {
	raw, err := c.request("tools/list", map[string]any{}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Tools []descriptor `json:"tools"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	return parsed.Tools, nil
}

func (c *stdioClient) toolDefinitions(descs []descriptor) []tool.Definition {
	defs := make([]tool.Definition, 0, len(descs))
	for _, d := range descs {
		remoteName := d.Name
		localName := "mcp__" + sanitize(c.name) + "__" + sanitize(remoteName)
		schema := d.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "additionalProperties": true}
		}
		defs = append(defs, tool.Definition{Name: localName, Description: d.Description, InputSchema: schema, Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var input any = map[string]any{}
			_ = json.Unmarshal(raw, &input)
			output, err := c.callTool(remoteName, input)
			if err != nil {
				return tool.Result{OK: false, Output: err.Error()}
			}
			return output
		}})
	}
	return defs
}

func (c *stdioClient) callTool(name string, input any) (tool.Result, error) {
	raw, err := c.request("tools/call", map[string]any{"name": name, "arguments": input}, 30*time.Second)
	if err != nil {
		return tool.Result{}, err
	}
	return formatToolResult(raw), nil
}

func (c *stdioClient) notify(method string, params any) error {
	return c.send(rpcMessage{JSONRPC: "2.0", Method: method, Params: params})
}

func (c *stdioClient) request(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	id := atomic.AddInt64(&c.nextID, 1)
	ch := make(chan rpcMessage, 1)
	c.pending.Store(id, pending{ch: ch})
	defer c.pending.Delete(id)
	if err := c.send(rpcMessage{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
		return nil, err
	}
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return nil, fmt.Errorf("MCP %s: %s", c.name, msg.Error.Message)
		}
		return msg.Result, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("MCP %s: request timed out for %s", c.name, method)
	}
}

func (c *stdioClient) send(msg rpcMessage) error {
	if c.stdin == nil {
		return fmt.Errorf("MCP server %q is not running", c.name)
	}
	body, _ := json.Marshal(msg)
	if c.protocol == "newline-json" {
		_, err := c.stdin.Write(append(body, '\n'))
		return err
	}
	header := []byte(fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))
	_, err := c.stdin.Write(append(header, body...))
	return err
}

func (c *stdioClient) readLoop(r io.Reader) {
	if c.protocol == "newline-json" {
		sc := bufio.NewScanner(r)
		for sc.Scan() {
			c.handle(sc.Bytes())
		}
		return
	}
	br := bufio.NewReader(r)
	for {
		header, err := readHeader(br)
		if err != nil {
			return
		}
		body := make([]byte, header)
		if _, err := io.ReadFull(br, body); err != nil {
			return
		}
		c.handle(body)
	}
}

func readHeader(r *bufio.Reader) (int, error) {
	length := 0
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return 0, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return length, nil
		}
		if strings.HasPrefix(strings.ToLower(line), "content-length:") {
			_, _ = fmt.Sscanf(line, "Content-Length: %d", &length)
			if length == 0 {
				_, _ = fmt.Sscanf(strings.ToLower(line), "content-length: %d", &length)
			}
		}
	}
}

func (c *stdioClient) handle(data []byte) {
	var msg rpcMessage
	if json.Unmarshal(bytes.TrimSpace(data), &msg) != nil || msg.ID == 0 {
		return
	}
	if value, ok := c.pending.Load(msg.ID); ok {
		value.(pending).ch <- msg
	}
}

func (c *stdioClient) close() error {
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	return nil
}

func (c *httpClient) protocolName() string { return "streamable-http" }
func (c *httpClient) serverName() string   { return c.name }

func (c *httpClient) start() error {
	tokens, _ := config.ReadMCPTokens()
	c.authToken = strings.TrimSpace(tokens[c.name])
	if _, err := c.request("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "mini-code-go", "version": "0.1.0"},
	}, 10*time.Second); err != nil {
		return err
	}
	_, _ = c.request("notifications/initialized", map[string]any{}, 2*time.Second)
	return nil
}

func (c *httpClient) listTools() ([]descriptor, error) {
	raw, err := c.request("tools/list", map[string]any{}, 5*time.Second)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Tools []descriptor `json:"tools"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	return parsed.Tools, nil
}

func (c *httpClient) toolDefinitions(descs []descriptor) []tool.Definition {
	defs := make([]tool.Definition, 0, len(descs))
	for _, d := range descs {
		remoteName := d.Name
		localName := "mcp__" + sanitize(c.name) + "__" + sanitize(remoteName)
		schema := d.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "additionalProperties": true}
		}
		defs = append(defs, tool.Definition{Name: localName, Description: d.Description, InputSchema: schema, Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var input any = map[string]any{}
			_ = json.Unmarshal(raw, &input)
			output, err := c.callTool(remoteName, input)
			if err != nil {
				return tool.Result{OK: false, Output: err.Error()}
			}
			return output
		}})
	}
	return defs
}

func (c *httpClient) callTool(name string, input any) (tool.Result, error) {
	raw, err := c.request("tools/call", map[string]any{"name": name, "arguments": input}, 30*time.Second)
	if err != nil {
		return tool.Result{}, err
	}
	return formatToolResult(raw), nil
}

func (c *httpClient) request(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	id := atomic.AddInt64(&c.nextID, 1)
	msg := rpcMessage{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	if strings.HasPrefix(method, "notifications/") {
		msg.ID = 0
	}
	body, _ := json.Marshal(msg)
	req, err := http.NewRequest(http.MethodPost, strings.TrimSpace(c.cfg.URL), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("accept", "application/json, text/event-stream")
	for k, v := range c.cfg.Headers {
		req.Header.Set(k, interpolateEnv(fmt.Sprint(v)))
	}
	if c.authToken != "" {
		req.Header.Set("authorization", "Bearer "+c.authToken)
	}
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, fmt.Errorf("MCP %s: %w", c.name, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		detail := strings.TrimSpace(string(data))
		if len(detail) > 1200 {
			detail = detail[:1200] + "..."
		}
		if auth := strings.TrimSpace(resp.Header.Get("www-authenticate")); auth != "" {
			detail = strings.TrimSpace(detail + "\nWWW-Authenticate: " + auth)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			detail = strings.TrimSpace(detail + "\nHint: configure MCP bearer tokens with `minicode mcp auth <server>` or set the server Authorization header.")
		}
		return nil, fmt.Errorf("MCP %s: HTTP %d %s\n%s", c.name, resp.StatusCode, resp.Status, detail)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("event:")) || bytes.Contains(data, []byte("\ndata:")) {
		data = extractSSEData(data)
	}
	var parsed rpcMessage
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("MCP %s: expected JSON response but received non-JSON payload", c.name)
	}
	if parsed.Error != nil {
		return nil, fmt.Errorf("MCP %s: %s", c.name, parsed.Error.Message)
	}
	if parsed.Result == nil {
		return json.RawMessage(`{}`), nil
	}
	return parsed.Result, nil
}

func (c *httpClient) close() error { return nil }

func formatToolResult(raw json.RawMessage) tool.Result {
	var parsed struct {
		Content           []any `json:"content"`
		StructuredContent any   `json:"structuredContent"`
		IsError           bool  `json:"isError"`
	}
	_ = json.Unmarshal(raw, &parsed)
	var parts []string
	for _, block := range parsed.Content {
		if m, ok := block.(map[string]any); ok && m["type"] == "text" {
			parts = append(parts, fmt.Sprint(m["text"]))
		} else {
			data, _ := json.MarshalIndent(block, "", "  ")
			parts = append(parts, string(data))
		}
	}
	if parsed.StructuredContent != nil {
		data, _ := json.MarshalIndent(parsed.StructuredContent, "", "  ")
		parts = append(parts, "STRUCTURED_CONTENT:\n"+string(data))
	}
	if len(parts) == 0 {
		parts = append(parts, string(raw))
	}
	return tool.Result{OK: !parsed.IsError, Output: strings.TrimSpace(strings.Join(parts, "\n\n"))}
}

func formatResourceList(server string, raw json.RawMessage) string {
	var parsed struct {
		Resources []struct {
			URI         string `json:"uri"`
			Name        string `json:"name"`
			Description string `json:"description"`
			MimeType    string `json:"mimeType"`
		} `json:"resources"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Resources) == 0 {
		return "Connected MCP servers did not publish any MCP resources. This does not mean MCP tools are unavailable."
	}
	var lines []string
	for _, r := range parsed.Resources {
		line := server + ": " + r.URI
		if r.Name != "" {
			line += " (" + r.Name + ")"
		}
		if r.Description != "" {
			line += " - " + r.Description
		}
		if r.MimeType != "" {
			line += " [" + r.MimeType + "]"
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func formatReadResourceResult(raw json.RawMessage) tool.Result {
	var parsed struct {
		Contents []struct {
			URI      string `json:"uri"`
			MimeType string `json:"mimeType"`
			Text     string `json:"text"`
			Blob     string `json:"blob"`
		} `json:"contents"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return tool.Result{OK: false, Output: string(raw)}
	}
	if len(parsed.Contents) == 0 {
		return tool.Result{OK: true, Output: "No resource contents returned."}
	}
	var parts []string
	for _, item := range parsed.Contents {
		var header []string
		if item.URI != "" {
			header = append(header, "URI: "+item.URI)
		} else {
			header = append(header, "URI: (unknown)")
		}
		if item.MimeType != "" {
			header = append(header, "MIME: "+item.MimeType)
		}
		body := item.Text
		if body == "" && item.Blob != "" {
			body = "BLOB:\n" + item.Blob
		}
		parts = append(parts, strings.Join(header, "\n")+"\n\n"+body)
	}
	return tool.Result{OK: true, Output: strings.Join(parts, "\n\n")}
}

func formatPromptList(server string, raw json.RawMessage) string {
	var parsed struct {
		Prompts []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Arguments   []struct {
				Name     string `json:"name"`
				Required bool   `json:"required"`
			} `json:"arguments"`
		} `json:"prompts"`
	}
	if json.Unmarshal(raw, &parsed) != nil || len(parsed.Prompts) == 0 {
		return "Connected MCP servers did not publish any MCP prompts. This does not mean MCP tools are unavailable."
	}
	var lines []string
	for _, p := range parsed.Prompts {
		var args []string
		for _, a := range p.Arguments {
			name := a.Name
			if a.Required {
				name += "*"
			}
			args = append(args, name)
		}
		line := server + ": " + p.Name
		if len(args) > 0 {
			line += " args=[" + strings.Join(args, ", ") + "]"
		}
		if p.Description != "" {
			line += " - " + p.Description
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func formatPromptResult(raw json.RawMessage) tool.Result {
	var parsed struct {
		Description string `json:"description"`
		Messages    []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(raw, &parsed) != nil {
		return tool.Result{OK: false, Output: string(raw)}
	}
	var parts []string
	if parsed.Description != "" {
		parts = append(parts, "DESCRIPTION: "+parsed.Description)
	}
	for _, msg := range parsed.Messages {
		role := msg.Role
		if role == "" {
			role = "unknown"
		}
		parts = append(parts, "["+role+"]\n"+formatPromptContent(msg.Content))
	}
	if len(parts) == 0 {
		return tool.Result{OK: true, Output: string(raw)}
	}
	return tool.Result{OK: true, Output: strings.TrimSpace(strings.Join(parts, "\n\n"))}
}

func formatPromptContent(content any) string {
	switch value := content.(type) {
	case string:
		return value
	case []any:
		var parts []string
		for _, item := range value {
			if m, ok := item.(map[string]any); ok {
				if text, ok := m["text"].(string); ok {
					parts = append(parts, text)
					continue
				}
			}
			data, _ := json.MarshalIndent(item, "", "  ")
			parts = append(parts, string(data))
		}
		return strings.Join(parts, "\n")
	default:
		data, _ := json.MarshalIndent(content, "", "  ")
		return string(data)
	}
}

func countListResult(raw json.RawMessage, field string) *int {
	if len(raw) == 0 {
		return nil
	}
	var parsed map[string][]any
	if json.Unmarshal(raw, &parsed) != nil {
		return nil
	}
	items, ok := parsed[field]
	if !ok {
		return nil
	}
	count := len(items)
	return &count
}

func protocolCachePath() string {
	return filepath.Join(config.HomeDir(), "mcp-protocol-cache.json")
}

func readProtocolCache() map[string]string {
	data, err := os.ReadFile(protocolCachePath())
	if err != nil {
		return map[string]string{}
	}
	var cache map[string]string
	if json.Unmarshal(data, &cache) != nil || cache == nil {
		return map[string]string{}
	}
	return cache
}

func writeProtocolCache(cache map[string]string) error {
	if err := os.MkdirAll(config.HomeDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(protocolCachePath(), append(data, '\n'), 0o644)
}

func protocolCacheKey(name string, cfg config.McpServerConfig) string {
	return name + "::" + endpoint(cfg)
}

func preferProtocol(protocols []string, preferred string) []string {
	out := []string{preferred}
	for _, proto := range protocols {
		if proto != preferred {
			out = append(out, proto)
		}
	}
	return out
}

func endpoint(cfg config.McpServerConfig) string {
	if strings.TrimSpace(cfg.URL) != "" {
		return strings.TrimSpace(cfg.URL)
	}
	return strings.TrimSpace(cfg.Command + " " + strings.Join(cfg.Args, " "))
}

func interpolateEnv(value string) string {
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		if value[i] != '$' {
			out.WriteByte(value[i])
			continue
		}
		if i+1 < len(value) && value[i+1] == '{' {
			end := strings.IndexByte(value[i+2:], '}')
			if end >= 0 {
				key := value[i+2 : i+2+end]
				out.WriteString(os.Getenv(key))
				i += end + 2
				continue
			}
		}
		j := i + 1
		for j < len(value) && ((value[j] >= 'a' && value[j] <= 'z') || (value[j] >= 'A' && value[j] <= 'Z') || (value[j] >= '0' && value[j] <= '9') || value[j] == '_') {
			j++
		}
		if j > i+1 {
			out.WriteString(os.Getenv(value[i+1 : j]))
			i = j - 1
			continue
		}
		out.WriteByte(value[i])
	}
	return out.String()
}

func extractSSEData(data []byte) []byte {
	// streamable HTTP 可能返回多段 SSE，这里取最后一个非 [DONE] data event 作为 JSON-RPC 响应。
	sc := bufio.NewScanner(bytes.NewReader(data))
	var event []string
	var last []string
	flush := func() {
		if len(event) > 0 {
			last = append([]string{}, event...)
			event = nil
		}
	}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			part := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if part != "" && part != "[DONE]" {
				event = append(event, part)
			}
		}
	}
	flush()
	if len(last) == 0 {
		return data
	}
	return []byte(strings.Join(last, "\n"))
}

func sanitize(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return "tool"
	}
	return out
}
