package manage

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/session"
	"github.com/kirito/minicode-go/internal/skills"
)

func MaybeHandle(cwd string, argv []string) (bool, error) {
	if len(argv) == 0 {
		return false, nil
	}
	switch argv[0] {
	case "mcp":
		return true, handleMCP(cwd, argv[1:])
	case "skills":
		return true, handleSkills(cwd, argv[1:])
	case "install", "init":
		return true, handleInstall(argv[0] == "install")
	case "sessions":
		return true, handleSessions(argv[1:])
	case "help", "--help", "-h":
		printUsage()
		return true, nil
	default:
		return false, nil
	}
}

func printUsage() {
	fmt.Println(`minicode management commands

minicode mcp list [--project]
minicode mcp add <name> [--project] [--protocol <auto|content-length|newline-json|streamable-http>] [--url <endpoint>] [--header KEY=VALUE ...] [--env KEY=VALUE ...] [-- <command> [args...]]
minicode mcp login <name> --token <bearer-token>
minicode mcp logout <name>
minicode mcp remove <name> [--project]

minicode skills list
minicode skills add <path-to-skill-or-dir> [--name <name>] [--project]
minicode skills remove <name> [--project]

minicode install
minicode init
minicode sessions projects
minicode sessions cleanup <days>`)
}

func parseScope(args []string) (string, []string) {
	out := append([]string{}, args...)
	for i, a := range out {
		if a == "--project" {
			out = append(out[:i], out[i+1:]...)
			return "project", out
		}
	}
	return "user", out
}

func takeOption(args *[]string, name string) (string, error) {
	for i, a := range *args {
		if a != name {
			continue
		}
		if i+1 >= len(*args) {
			return "", fmt.Errorf("Missing value for %s", name)
		}
		value := (*args)[i+1]
		*args = append((*args)[:i], (*args)[i+2:]...)
		return value, nil
	}
	return "", nil
}

func takeRepeat(args *[]string, name string) ([]string, error) {
	var values []string
	for {
		v, err := takeOption(args, name)
		if err != nil {
			return nil, err
		}
		if v == "" {
			return values, nil
		}
		values = append(values, v)
	}
}

func parsePairs(values []string) (map[string]any, error) {
	out := map[string]any{}
	for _, entry := range values {
		i := strings.Index(entry, "=")
		if i <= 0 {
			return nil, fmt.Errorf("Invalid KEY=VALUE entry: %s", entry)
		}
		out[strings.TrimSpace(entry[:i])] = entry[i+1:]
	}
	return out, nil
}

func handleMCP(cwd string, args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	sub := args[0]
	scope, rest := parseScope(args[1:])
	switch sub {
	case "list":
		servers, err := config.LoadScopedMCPServers(scope, cwd)
		if err != nil {
			return err
		}
		if len(servers) == 0 {
			fmt.Printf("No MCP servers configured in %s.\n", config.MCPConfigPath(scope, cwd))
			return nil
		}
		for name, server := range servers {
			endpoint := strings.TrimSpace(server.URL)
			if endpoint == "" {
				endpoint = strings.TrimSpace(server.Command + " " + strings.Join(server.Args, " "))
			}
			protocol := ""
			if server.Protocol != "" {
				protocol = " protocol=" + server.Protocol
			}
			fmt.Println(strings.TrimSpace(name + ": " + endpoint + protocol))
		}
	case "add":
		sep := -1
		for i, a := range rest {
			if a == "--" {
				sep = i
				break
			}
		}
		head := rest
		var commandParts []string
		if sep >= 0 {
			head = append([]string{}, rest[:sep]...)
			commandParts = rest[sep+1:]
		}
		if len(head) == 0 {
			return fmt.Errorf("Missing MCP server name.")
		}
		name := head[0]
		head = head[1:]
		protocol, err := takeOption(&head, "--protocol")
		if err != nil {
			return err
		}
		url, err := takeOption(&head, "--url")
		if err != nil {
			return err
		}
		envValues, err := takeRepeat(&head, "--env")
		if err != nil {
			return err
		}
		headerValues, err := takeRepeat(&head, "--header")
		if err != nil {
			return err
		}
		if len(head) > 0 {
			return fmt.Errorf("Unknown arguments: %s", strings.Join(head, " "))
		}
		env, err := parsePairs(envValues)
		if err != nil {
			return err
		}
		headers, err := parsePairs(headerValues)
		if err != nil {
			return err
		}
		if url != "" && len(commandParts) > 0 {
			return fmt.Errorf("Cannot set both --url and local command. Choose one.")
		}
		if url == "" && len(commandParts) == 0 {
			return fmt.Errorf("Missing MCP command or --url.")
		}
		if protocol == "streamable-http" && url == "" {
			return fmt.Errorf("Protocol streamable-http requires --url.")
		}
		servers, err := config.LoadScopedMCPServers(scope, cwd)
		if err != nil {
			return err
		}
		server := config.McpServerConfig{URL: strings.TrimSpace(url), Protocol: protocol}
		if len(commandParts) > 0 {
			server.Command = commandParts[0]
			server.Args = commandParts[1:]
		}
		if len(env) > 0 {
			server.Env = env
		}
		if len(headers) > 0 {
			server.Headers = headers
		}
		servers[name] = server
		if err := config.SaveScopedMCPServers(scope, cwd, servers); err != nil {
			return err
		}
		fmt.Printf("Added MCP server %s to %s\n", name, config.MCPConfigPath(scope, cwd))
	case "remove":
		if len(rest) == 0 {
			return fmt.Errorf("Missing MCP server name.")
		}
		servers, err := config.LoadScopedMCPServers(scope, cwd)
		if err != nil {
			return err
		}
		if _, ok := servers[rest[0]]; !ok {
			fmt.Printf("MCP server %s not found in %s\n", rest[0], config.MCPConfigPath(scope, cwd))
			return nil
		}
		delete(servers, rest[0])
		if err := config.SaveScopedMCPServers(scope, cwd, servers); err != nil {
			return err
		}
		fmt.Printf("Removed MCP server %s from %s\n", rest[0], config.MCPConfigPath(scope, cwd))
	case "login":
		if len(rest) == 0 {
			return fmt.Errorf("Missing MCP server name.")
		}
		token, err := takeOption(&rest, "--token")
		if err != nil {
			return err
		}
		if strings.TrimSpace(token) == "" {
			return fmt.Errorf("Missing --token value.")
		}
		tokens, err := config.ReadMCPTokens()
		if err != nil {
			return err
		}
		tokens[rest[0]] = token
		if err := config.SaveMCPTokens(tokens); err != nil {
			return err
		}
		fmt.Printf("Stored MCP token for %s in %s\n", rest[0], config.MCPTokensPath())
	case "logout":
		if len(rest) == 0 {
			return fmt.Errorf("Missing MCP server name.")
		}
		tokens, err := config.ReadMCPTokens()
		if err != nil {
			return err
		}
		delete(tokens, rest[0])
		if err := config.SaveMCPTokens(tokens); err != nil {
			return err
		}
		fmt.Printf("Removed MCP token for %s from %s\n", rest[0], config.MCPTokensPath())
	default:
		printUsage()
	}
	return nil
}

func handleSkills(cwd string, args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	sub := args[0]
	scope, rest := parseScope(args[1:])
	switch sub {
	case "list":
		found := skills.Discover(cwd)
		if len(found) == 0 {
			fmt.Println("No skills discovered.")
			return nil
		}
		for _, s := range found {
			fmt.Printf("%s: %s (%s)\n", s.Name, s.Description, s.Path)
		}
	case "add":
		if len(rest) == 0 {
			return fmt.Errorf("Missing skill source path.")
		}
		name, err := takeOption(&rest, "--name")
		if err != nil {
			return err
		}
		installed, target, err := skills.Install(cwd, rest[0], name, scope)
		if err != nil {
			return err
		}
		fmt.Printf("Installed skill %s at %s\n", installed, target)
	case "remove":
		if len(rest) == 0 {
			return fmt.Errorf("Missing skill name.")
		}
		removed, target, err := skills.Remove(cwd, rest[0], scope)
		if err != nil {
			return err
		}
		if !removed {
			fmt.Printf("Skill %s not found at %s\n", rest[0], target)
			return nil
		}
		fmt.Printf("Removed skill %s from %s\n", rest[0], target)
	default:
		printUsage()
	}
	return nil
}

func handleInstall(writeLauncher bool) error {
	settings, _ := config.EffectiveSettings("")
	reader := bufio.NewReader(os.Stdin)
	fmt.Println("mini-code-go installer")
	fmt.Println("配置会写入 " + config.SettingsPath())
	fmt.Println("配置保存在独立目录中，不会影响其它本地工具配置。")
	fmt.Println("")
	env := settings.Env
	if env == nil {
		env = map[string]any{}
	}
	model, err := askRequired(reader, "Model name", firstNonEmpty(settings.Model, fmt.Sprint(env["ANTHROPIC_MODEL"])))
	if err != nil {
		return err
	}
	baseURL, err := askRequired(reader, "ANTHROPIC_BASE_URL", firstNonEmpty(fmt.Sprint(env["ANTHROPIC_BASE_URL"]), "https://api.anthropic.com"))
	if err != nil {
		return err
	}
	savedToken := strings.TrimSpace(fmt.Sprint(env["ANTHROPIC_AUTH_TOKEN"]))
	label := "ANTHROPIC_AUTH_TOKEN [not set]"
	if savedToken != "" {
		label = "ANTHROPIC_AUTH_TOKEN [saved]"
	}
	fmt.Print(label + ": ")
	tokenLine, _ := reader.ReadString('\n')
	token := strings.TrimSpace(tokenLine)
	if token == "" {
		token = savedToken
	}
	if token == "" {
		return fmt.Errorf("ANTHROPIC_AUTH_TOKEN 不能为空")
	}
	if err := config.SaveMiniCodeSettings(config.Settings{Model: model, Env: map[string]any{
		"ANTHROPIC_BASE_URL":   baseURL,
		"ANTHROPIC_AUTH_TOKEN": token,
		"ANTHROPIC_MODEL":      model,
	}}); err != nil {
		return err
	}
	fmt.Println("")
	fmt.Println("配置文件: " + config.SettingsPath())
	if !writeLauncher {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	binDir := strings.TrimSpace(os.Getenv("MINI_CODE_BIN_DIR"))
	if binDir == "" {
		binDir = filepath.Join(home, ".local", "bin")
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	launcher := filepath.Join(binDir, "minicode")
	script := "#!/usr/bin/env bash\nset -euo pipefail\nexec " + shellQuote(exe) + " \"$@\"\n"
	if err := os.WriteFile(launcher, []byte(script), 0o755); err != nil {
		return err
	}
	fmt.Println("启动命令: " + launcher)
	if !pathHas(binDir) {
		fmt.Println("")
		fmt.Println("你的 PATH 里还没有 " + binDir)
		fmt.Println("可以把下面这行加入 ~/.bashrc 或 ~/.zshrc:")
		fmt.Printf("export PATH=\"%s:$PATH\"\n", binDir)
	}
	return nil
}

func askRequired(reader *bufio.Reader, label, fallback string) (string, error) {
	for {
		suffix := ""
		if strings.TrimSpace(fallback) != "" {
			suffix = " [" + fallback + "]"
		}
		fmt.Print(label + suffix + ": ")
		line, err := reader.ReadString('\n')
		value := strings.TrimSpace(line)
		if value == "" {
			value = fallback
		}
		if value != "" {
			return value, nil
		}
		if err != nil {
			return "", err
		}
		fmt.Println("该项不能为空，请重新输入。")
	}
}

func handleSessions(args []string) error {
	if len(args) == 0 {
		printUsage()
		return nil
	}
	switch args[0] {
	case "projects":
		projects, err := session.ListAllProjects()
		if err != nil {
			return err
		}
		if len(projects) == 0 {
			fmt.Println("No saved projects.")
			return nil
		}
		for _, p := range projects {
			fmt.Printf("%s sessions=%d updated=%d\n", p.Dir, p.SessionCount, p.LatestUpdatedAt)
		}
	case "cleanup":
		if len(args) < 2 {
			return fmt.Errorf("Missing cleanup age in days.")
		}
		var days int
		if _, err := fmt.Sscanf(args[1], "%d", &days); err != nil || days < 0 {
			return fmt.Errorf("Invalid cleanup days: %s", args[1])
		}
		removed, err := session.CleanupAllExpired(int64(days) * 24 * 60 * 60 * 1000)
		if err != nil {
			return err
		}
		fmt.Printf("Removed %d expired session(s).\n", removed)
	default:
		printUsage()
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" && strings.TrimSpace(v) != "<nil>" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func pathHas(target string) bool {
	for _, entry := range filepath.SplitList(os.Getenv("PATH")) {
		if entry == target {
			return true
		}
	}
	return false
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
