package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/kirito/minicode-go/internal/agent"
	"github.com/kirito/minicode-go/internal/compact"
	"github.com/kirito/minicode-go/internal/config"
	"github.com/kirito/minicode-go/internal/history"
	"github.com/kirito/minicode-go/internal/manage"
	"github.com/kirito/minicode-go/internal/model"
	"github.com/kirito/minicode-go/internal/permissions"
	"github.com/kirito/minicode-go/internal/prompt"
	"github.com/kirito/minicode-go/internal/session"
	"github.com/kirito/minicode-go/internal/storage"
	"github.com/kirito/minicode-go/internal/tool"
	"github.com/kirito/minicode-go/internal/tools"
	"github.com/kirito/minicode-go/internal/ui"
)

func main() {
	cwd, _ := os.Getwd()
	argv := append([]string{}, os.Args[1:]...)
	resumeTarget := ""
	if idx := indexOf(argv, "--resume"); idx >= 0 {
		argv = append(argv[:idx], argv[idx+1:]...)
		if idx < len(argv) && !strings.HasPrefix(argv[idx], "-") {
			resumeTarget = argv[idx]
			argv = append(argv[:idx], argv[idx+1:]...)
		}
	}
	forkTarget := ""
	if idx := indexOf(argv, "--fork"); idx >= 0 {
		argv = append(argv[:idx], argv[idx+1:]...)
		if idx < len(argv) && !strings.HasPrefix(argv[idx], "-") {
			forkTarget = argv[idx]
			argv = append(argv[:idx], argv[idx+1:]...)
		}
	}
	if handled, err := manage.MaybeHandle(cwd, argv); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	runtime, runtimeErr := config.LoadRuntime(cwd)
	var runtimePtr *config.Runtime
	if runtimeErr == nil {
		runtimePtr = &runtime
	}
	reg := tools.DefaultRegistry(cwd, runtimePtr)
	events := make(chan ui.Event, 64)
	perm, err := permissions.NewManager(cwd, func(req permissions.Request) permissions.PromptResult {
		resp := make(chan permissions.PromptResult)
		events <- ui.Event{Kind: "permission", Request: req, Response: resp}
		return <-resp
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	var adapter agent.ModelAdapter
	if os.Getenv("MINI_CODE_MODEL_MODE") == "mock" || runtimeErr != nil {
		adapter = model.Mock{}
	} else {
		adapter = &model.Anthropic{Tools: reg, LoadConfig: func() (config.Runtime, error) { return config.LoadRuntime(cwd) }}
	}
	sessionID := session.NewID()
	var resumeMessages []agent.ChatMessage
	alreadySaved := 0
	if forkTarget != "" {
		if forked, err := session.Fork(cwd, forkTarget); err == nil && forked != "" {
			sessionID = forked
			resumeTarget = forked
		}
	}
	if resumeTarget != "" {
		if loaded, saved, err := session.Load(cwd, resumeTarget); err == nil && len(loaded) > 0 {
			sessionID = resumeTarget
			resumeMessages = loaded
			alreadySaved = saved
		}
	}
	if isTerminal() {
		modelName := ""
		if runtimeErr == nil {
			modelName = runtime.Model
		}
		collapseState := compact.NewCollapseState()
		if resumeTarget != "" {
			collapseState = session.LoadContextCollapseState(cwd, sessionID)
		}
		m := ui.New(cwd, sessionID, adapter, reg, perm, events, resumeMessages, alreadySaved, modelName, collapseState)
		if _, err := tea.NewProgram(m, tea.WithAltScreen()).Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	runLineMode(cwd, adapter, reg, perm)
}

func indexOf(args []string, value string) int {
	for i, arg := range args {
		if arg == value {
			return i
		}
	}
	return -1
}

func isTerminal() bool {
	stat, err := os.Stdin.Stat()
	return err == nil && (stat.Mode()&os.ModeCharDevice) != 0
}

func runLineMode(cwd string, adapter agent.ModelAdapter, reg *tool.Registry, perm *permissions.Manager) {
	messages := []agent.ChatMessage{{Role: "system", Content: prompt.BuildSystemPrompt(cwd, perm.Summary(), reg.Skills(), reg.MCPServers())}}
	resultStore := storage.NewReplacementState()
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		input := strings.TrimSpace(sc.Text())
		if input == "" {
			continue
		}
		_ = history.Save([]string{input}, cwd, "")
		if input == "/exit" {
			return
		}
		if out, ok := ui.HandleLocalCommand(input, cwd, reg); ok {
			fmt.Println("\n" + out + "\n")
			continue
		}
		messages[0] = agent.ChatMessage{Role: "system", Content: prompt.BuildSystemPrompt(cwd, perm.Summary(), reg.Skills(), reg.MCPServers())}
		messages = append(messages, agent.ChatMessage{Role: "user", Content: input})
		perm.BeginTurn()
		if runtime, err := config.LoadRuntime(cwd); err == nil {
			messages = compact.Microcompact(messages, runtime.Model)
			if snip := compact.Snip(messages, runtime.Model); snip.DidSnip {
				messages = snip.Messages
			}
			if compacted, result := compact.AutoCompact(messages, runtime.Model, adapter); result != nil {
				messages = compacted
			}
		}
		messages = agent.RunTurn(agent.TurnOptions{
			Model: adapter, Tools: reg, Messages: messages, CWD: cwd,
			ToolContext: tool.Context{CWD: cwd, Permission: perm}, ResultStore: resultStore,
			Callbacks: agent.TurnCallbacks{
				OnToolStart: func(name string, input any) { fmt.Printf("\n[tool] %s %v\n", name, input) },
				OnToolResult: func(name, output string, isError bool) {
					fmt.Printf("[tool-result] %s error=%v\n%s\n", name, isError, output)
				},
				OnProgress: func(content string) { fmt.Printf("\n[progress]\n%s\n", content) },
			},
		})
		perm.EndTurn()
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "assistant" {
				fmt.Println("\n" + messages[i].Content + "\n")
				break
			}
		}
	}
}
