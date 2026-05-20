package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// McpServerConfig 保留当前 TS 版的配置形状，供 stdio 和 streamable HTTP MCP 连接共用。
type McpServerConfig struct {
	Command  string         `json:"command"`
	Args     []string       `json:"args,omitempty"`
	Env      map[string]any `json:"env,omitempty"`
	URL      string         `json:"url,omitempty"`
	Headers  map[string]any `json:"headers,omitempty"`
	CWD      string         `json:"cwd,omitempty"`
	Enabled  *bool          `json:"enabled,omitempty"`
	Protocol string         `json:"protocol,omitempty"`
}

type Settings struct {
	Env             map[string]any             `json:"env,omitempty"`
	Model           string                     `json:"model,omitempty"`
	MaxOutputTokens int                        `json:"maxOutputTokens,omitempty"`
	McpServers      map[string]McpServerConfig `json:"mcpServers,omitempty"`
}

type Runtime struct {
	Model           string
	BaseURL         string
	AuthToken       string
	APIKey          string
	MaxOutputTokens int
	McpServers      map[string]McpServerConfig
	SourceSummary   string
}

func HomeDir() string {
	if custom := strings.TrimSpace(os.Getenv("MINI_CODE_HOME")); custom != "" {
		abs, _ := filepath.Abs(custom)
		return abs
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".mini-code")
}

func SettingsPath() string    { return filepath.Join(HomeDir(), "settings.json") }
func HistoryPath() string     { return filepath.Join(HomeDir(), "history.jsonl") }
func PermissionsPath() string { return filepath.Join(HomeDir(), "permissions.json") }
func MCPPath() string         { return filepath.Join(HomeDir(), "mcp.json") }
func MCPTokensPath() string   { return filepath.Join(HomeDir(), "mcp-tokens.json") }
func ProjectsDir() string     { return filepath.Join(HomeDir(), "projects") }

func ClaudeSettingsPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "settings.json")
}

func ProjectMCPPath(cwd string) string { return filepath.Join(cwd, ".mcp.json") }

func readSettings(path string) (Settings, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, err
	}
	if s.McpServers == nil {
		s.McpServers = map[string]McpServerConfig{}
	}
	return s, nil
}

func readMCPConfig(path string) (map[string]McpServerConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]McpServerConfig{}, nil
	}
	if err != nil {
		return nil, err
	}
	var raw struct {
		McpServers map[string]McpServerConfig `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	if raw.McpServers == nil {
		raw.McpServers = map[string]McpServerConfig{}
	}
	return raw.McpServers, nil
}

func ReadMCPTokens() (map[string]string, error) {
	data, err := os.ReadFile(MCPTokensPath())
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	var tokens map[string]string
	if err := json.Unmarshal(data, &tokens); err != nil {
		return nil, err
	}
	if tokens == nil {
		tokens = map[string]string{}
	}
	return tokens, nil
}

func SaveMCPTokens(tokens map[string]string) error {
	if err := os.MkdirAll(HomeDir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(tokens, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(MCPTokensPath(), append(data, '\n'), 0o644)
}

func MCPConfigPath(scope, cwd string) string {
	if scope == "project" {
		return ProjectMCPPath(cwd)
	}
	return MCPPath()
}

func LoadScopedMCPServers(scope, cwd string) (map[string]McpServerConfig, error) {
	return readMCPConfig(MCPConfigPath(scope, cwd))
}

func SaveScopedMCPServers(scope string, cwd string, servers map[string]McpServerConfig) error {
	target := MCPConfigPath(scope, cwd)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(struct {
		McpServers map[string]McpServerConfig `json:"mcpServers"`
	}{McpServers: servers}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(target, append(data, '\n'), 0o644)
}

func mergeSettings(base, override Settings) Settings {
	out := base
	if out.Env == nil {
		out.Env = map[string]any{}
	}
	for k, v := range override.Env {
		out.Env[k] = v
	}
	if override.Model != "" {
		out.Model = override.Model
	}
	if override.MaxOutputTokens > 0 {
		out.MaxOutputTokens = override.MaxOutputTokens
	}
	if out.McpServers == nil {
		out.McpServers = map[string]McpServerConfig{}
	}
	for name, server := range override.McpServers {
		prev := out.McpServers[name]
		if server.Command != "" {
			prev.Command = server.Command
		}
		if len(server.Args) > 0 {
			prev.Args = server.Args
		}
		if server.Env != nil {
			if prev.Env == nil {
				prev.Env = map[string]any{}
			}
			for k, v := range server.Env {
				prev.Env[k] = v
			}
		}
		if server.Headers != nil {
			if prev.Headers == nil {
				prev.Headers = map[string]any{}
			}
			for k, v := range server.Headers {
				prev.Headers[k] = v
			}
		}
		if server.URL != "" {
			prev.URL = server.URL
		}
		if server.CWD != "" {
			prev.CWD = server.CWD
		}
		if server.Enabled != nil {
			prev.Enabled = server.Enabled
		}
		if server.Protocol != "" {
			prev.Protocol = server.Protocol
		}
		out.McpServers[name] = prev
	}
	return out
}

func EffectiveSettings(cwd string) (Settings, error) {
	claude, err := readSettings(ClaudeSettingsPath())
	if err != nil {
		return Settings{}, err
	}
	globalMCP, err := readMCPConfig(MCPPath())
	if err != nil {
		return Settings{}, err
	}
	projectMCP, err := readMCPConfig(ProjectMCPPath(cwd))
	if err != nil {
		return Settings{}, err
	}
	mini, err := readSettings(SettingsPath())
	if err != nil {
		return Settings{}, err
	}
	return mergeSettings(mergeSettings(mergeSettings(claude, Settings{McpServers: globalMCP}), Settings{McpServers: projectMCP}), mini), nil
}

func SaveMiniCodeSettings(updates Settings) error {
	if err := os.MkdirAll(HomeDir(), 0o755); err != nil {
		return err
	}
	existing, err := readSettings(SettingsPath())
	if err != nil {
		return err
	}
	next := mergeSettings(existing, updates)
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(SettingsPath(), append(data, '\n'), 0o644)
}

func envString(settings Settings, key string) string {
	if value, ok := settings.Env[key]; ok {
		return strings.TrimSpace(fmt.Sprint(value))
	}
	return strings.TrimSpace(os.Getenv(key))
}

func LoadRuntime(cwd string) (Runtime, error) {
	settings, err := EffectiveSettings(cwd)
	if err != nil {
		return Runtime{}, err
	}
	model := strings.TrimSpace(os.Getenv("MINI_CODE_MODEL"))
	if model == "" {
		model = strings.TrimSpace(settings.Model)
	}
	if model == "" {
		model = envString(settings, "ANTHROPIC_MODEL")
	}
	baseURL := envString(settings, "ANTHROPIC_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.anthropic.com"
	}
	authToken := envString(settings, "ANTHROPIC_AUTH_TOKEN")
	apiKey := envString(settings, "ANTHROPIC_API_KEY")
	maxTokens := settings.MaxOutputTokens
	if raw := strings.TrimSpace(os.Getenv("MINI_CODE_MAX_OUTPUT_TOKENS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			maxTokens = parsed
		}
	}
	if model == "" {
		return Runtime{}, errors.New("No model configured. Set ~/.mini-code/settings.json or env.ANTHROPIC_MODEL.")
	}
	if authToken == "" && apiKey == "" {
		return Runtime{}, errors.New("No auth configured. Set ANTHROPIC_AUTH_TOKEN or ANTHROPIC_API_KEY in ~/.mini-code/settings.json or process env.")
	}
	return Runtime{
		Model: model, BaseURL: baseURL, AuthToken: authToken, APIKey: apiKey,
		MaxOutputTokens: ResolveMaxOutputTokens(model, maxTokens), McpServers: settings.McpServers,
		SourceSummary: fmt.Sprintf("config: %s > %s > process.env", SettingsPath(), ClaudeSettingsPath()),
	}, nil
}

type maxOutputRule struct {
	patterns   []string
	defaultMax int
	upperLimit int
}

func ResolveMaxOutputTokens(model string, configured int) int {
	defaultMax, upperLimit := modelMaxOutputLimits(model)
	if configured > 0 {
		if configured > upperLimit {
			return upperLimit
		}
		return configured
	}
	return defaultMax
}

func modelMaxOutputLimits(model string) (int, int) {
	rules := []maxOutputRule{
		{[]string{"claude-opus-4-6", "claude opus 4.6", "opus-4-6"}, 128000, 128000},
		{[]string{"claude-sonnet-4-6", "claude sonnet 4.6", "sonnet-4-6"}, 64000, 64000},
		{[]string{"claude-haiku-4-5", "claude haiku 4.5", "haiku-4-5"}, 64000, 64000},
		{[]string{"claude-opus-4-1", "claude opus 4.1", "opus-4-1", "claude-opus-4", "claude opus 4", "opus-4"}, 32000, 32000},
		{[]string{"claude-sonnet-4", "claude sonnet 4", "sonnet-4"}, 64000, 64000},
		{[]string{"claude-3-7-sonnet", "claude 3.7 sonnet", "3-7-sonnet"}, 8192, 8192},
		{[]string{"claude-3-5-sonnet", "claude 3.5 sonnet", "3-5-sonnet", "claude-3-sonnet"}, 8192, 8192},
		{[]string{"claude-3-5-haiku", "claude 3.5 haiku", "3-5-haiku"}, 8192, 8192},
		{[]string{"claude-3-opus", "claude 3 opus"}, 4096, 4096},
		{[]string{"claude-3-haiku", "claude 3 haiku"}, 4096, 4096},
		{[]string{"gpt-5-codex", "gpt-5.4", "gpt-5.2", "gpt-5.1", "gpt-5"}, 128000, 128000},
		{[]string{"o4-mini", "o3", "o1-pro", "o1"}, 100000, 100000},
		{[]string{"gpt-4.1-mini", "gpt-4.1-nano", "gpt-4.1"}, 32768, 32768},
		{[]string{"gpt-4o-mini", "gpt-4o"}, 16384, 16384},
		{[]string{"gpt-4"}, 8192, 8192},
		{[]string{"gemini-2.5-pro", "gemini 2.5 pro", "gemini-2.5-flash-lite", "gemini 2.5 flash-lite", "gemini-2.5-flash", "gemini 2.5 flash"}, 65536, 65536},
		{[]string{"deepseek-reasoner"}, 32000, 64000},
		{[]string{"deepseek-chat"}, 4000, 8000},
	}
	normalized := strings.ToLower(strings.TrimSpace(model))
	for _, rule := range rules {
		for _, pattern := range rule.patterns {
			if strings.Contains(normalized, pattern) {
				return rule.defaultMax, rule.upperLimit
			}
		}
	}
	return 32000, 64000
}
