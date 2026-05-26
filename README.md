# MiniCode-Go

MiniCode-Go 是 MiniCode TypeScript 原版的 Go 语言重写版本。目标是保留原作者的核心架构、算法和工作流，同时用 Go 的单二进制、强类型和简洁并发模型做一个轻量、长期可用的终端 coding agent。

TUI 层不追求逐像素复刻 TS/Ink 版本，但保留完整交互能力：全屏终端、消息渲染、工具状态、权限审批、会话命令和后台任务管理。

## 功能

- `model -> tool -> model` 多步 agent loop
- OpenAI-compatible Chat Completions 模型适配器
- 支持 GPT、DeepSeek 以及其它 OpenAI 规范兼容接口的 function calling
- provider usage 驱动的上下文 token accounting
- microcompact、auto compact、deterministic snip compact、context collapse projection
- oversized tool result 落盘并用 preview 替换上下文
- per-project append-only JSONL session，支持 resume / rename / fork / compact boundary / snip boundary
- 持久输入历史，跨会话保留最近 500 条输入
- 文件修改前 unified diff review
- 路径、命令、文件编辑审批和持久 allow/deny
- 本地 `SKILL.md` 发现、安装、加载
- stdio / streamable HTTP MCP，动态工具注册，resources/prompts helper
- shell 后台任务记录、查看和停止
- DuckDuckGo Lite / Sogou web search fallback
- web fetch retry、timeout、HTML redirect、title 和可读文本提取

## 安装

开发运行：

```bash
go run ./cmd/minicode
```

构建单文件：

```bash
go build -o bin/minicode ./cmd/minicode
```

初始化配置：

```bash
go run ./cmd/minicode init
```

安装 launcher 到 `~/.local/bin/minicode`：

```bash
go run ./cmd/minicode install
```

可用 `MINI_CODE_BIN_DIR` 指定 launcher 目录：

```bash
MINI_CODE_BIN_DIR=/usr/local/bin go run ./cmd/minicode install
```

离线 mock 模式：

```bash
MINI_CODE_MODEL_MODE=mock go run ./cmd/minicode
```

## 配置

MiniCode-Go 使用独立配置目录，模型接口采用 OpenAI-compatible `/chat/completions` 规范：

- `~/.mini-code/settings.json`
- `~/.mini-code/mcp.json`
- `~/.mini-code/mcp-tokens.json`
- `~/.mini-code/history.jsonl`
- project `.mcp.json`

示例：

```json
{
  "model": "deepseek-chat",
  "maxOutputTokens": 8000,
  "env": {
    "OPENAI_BASE_URL": "https://api.deepseek.com/v1",
    "OPENAI_API_KEY": "your-token",
    "OPENAI_MODEL": "deepseek-chat"
  }
}
```

OpenAI 官方接口示例：

```json
{
  "model": "gpt-4.1",
  "env": {
    "OPENAI_BASE_URL": "https://api.openai.com/v1",
    "OPENAI_API_KEY": "your-token",
    "OPENAI_MODEL": "gpt-4.1"
  }
}
```

环境变量覆盖：

- `MINI_CODE_HOME`
- `MINI_CODE_MODEL`
- `MINI_CODE_MODEL_MODE=mock`
- `MINI_CODE_MAX_OUTPUT_TOKENS`
- `MINI_CODE_OPENAI_MAX_TOKENS_FIELD`
- `MINI_CODE_MAX_RETRIES`
- `MINI_CODE_COMMAND_TIMEOUT_MS`
- `OPENAI_BASE_URL`
- `OPENAI_API_KEY`
- `OPENAI_AUTH_TOKEN`

## 内置工具

- `list_files`
- `grep_files`
- `read_file`
- `write_file`
- `modify_file`
- `edit_file`
- `patch_file`
- `run_command`
- `web_fetch`
- `web_search`
- `ask_user`
- `load_skill`
- `list_mcp_resources`
- `read_mcp_resource`
- `list_mcp_prompts`
- `get_mcp_prompt`

## Slash 命令

常用命令：

```text
/help
/tools
/status
/model
/model <model-name>
/skills
/mcp
/tasks
/task <id>
/task-stop <id>
/resume
/resume <id>
/rename <name>
/new
/fork
/compact
/collapse
/snip
/permissions
/history
/exit
```

本地工具快捷命令：

```text
/ls [path]
/grep <pattern>::[path]
/read <path>
/write <path>::<content>
/modify <path>::<content>
/edit <path>::<search>::<replace>
/patch <path>::<search1>::<replace1>...
/cmd [cwd::]<command>
```

## MCP

列出配置：

```bash
minicode mcp list
minicode mcp list --project
```

添加 stdio MCP：

```bash
minicode mcp add filesystem -- npx -y @modelcontextprotocol/server-filesystem .
```

添加 streamable HTTP MCP：

```bash
minicode mcp add remote --protocol streamable-http --url https://example.com/mcp
```

添加 header / env：

```bash
minicode mcp add srv --header Authorization='Bearer $TOKEN' --env NODE_ENV=production -- node server.js
```

登录/登出 bearer token：

```bash
minicode mcp login remote --token <bearer-token>
minicode mcp logout remote
```

删除：

```bash
minicode mcp remove filesystem
```

MCP 配置支持：

- `command`
- `args`
- `env`
- `url`
- `headers`
- `cwd`
- `enabled`
- `protocol`: `auto` / `content-length` / `newline-json` / `streamable-http`

## Skills

MiniCode-Go 会发现这些目录里的 `SKILL.md`：

- `~/.mini-code/skills/<name>/SKILL.md`
- `.mini-code/skills/<name>/SKILL.md`

命令：

```bash
minicode skills list
minicode skills add ./my-skill --name my-skill
minicode skills add ./my-skill --project
minicode skills remove my-skill
```

模型可通过 `load_skill` 工具读取完整 skill 内容。

## 长会话与上下文管理

MiniCode-Go 对齐 TS 原版的长会话策略：

- provider usage 是 token accounting 的优先来源
- local estimator 只用于缺失 usage 或 usage boundary 后的 tail messages
- microcompact 清理早期可压缩工具输出
- oversized tool result 保存到 `~/.mini-code/tool-results/`
- snip compact 删除安全的中段历史，并保护文件编辑、错误和近期上下文
- auto compact 用模型摘要旧上下文，保留近期 tail
- context collapse projection 只改变模型可见上下文，不破坏真实 transcript
- session JSONL 使用 compact boundary / snip boundary / context collapse event 保留恢复语义

会话维护：

```bash
minicode sessions projects
minicode sessions cleanup 30
```

## 安全边界

默认允许当前 cwd 内读写，cwd 外路径需要审批。危险命令、shell snippet、未知命令和所有文件修改都会触发审批。

审批支持：

- allow once
- allow this directory / file
- allow this file in this turn
- allow all edits in this turn
- deny once
- deny always
- reject with guidance

权限持久化在：

```text
~/.mini-code/permissions.json
```

## 测试

```bash
go test ./...
```

如果本机 Go build cache 权限受限：

```bash
GOCACHE=/private/tmp/minicode-go-gocache go test ./...
```

## 项目结构

```text
cmd/minicode          CLI entry
internal/agent        model -> tool -> model loop
internal/model        OpenAI-compatible adapter and mock model
internal/tool         unified tool protocol
internal/tools        built-in tools
internal/permissions  path / command / edit approvals
internal/session      append-only per-project session history
internal/history      persistent input history
internal/compact      token accounting, compact, snip, context collapse
internal/storage      large tool-result replacement
internal/mcp          stdio / HTTP MCP client and tool wrapping
internal/skills       local skill discovery/install/load
internal/ui           Bubble Tea TUI
internal/manage       install, MCP, skills, session management commands
```

## 对齐范围

MiniCode-Go 的核心后端能力按 MiniCode TS 版实现：agent loop、工具协议、权限、文件 review、skills、MCP、session、token accounting、large result storage、compact/snip/collapse、web tools 和管理命令。

TUI 没有逐像素复刻 TS/Ink 组件，但保留基本终端工作流和审批体验，目标是简约、稳定、易用。
