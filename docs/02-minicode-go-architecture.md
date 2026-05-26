# 02. MiniCode-Go 项目结构和主流程

## 1. 先看整体结构

```text
cmd/minicode          CLI 入口
internal/agent        agent 内部消息、模型接口、主循环
internal/model        OpenAI-compatible 模型适配器
internal/tool         工具协议
internal/tools        内置工具
internal/permissions  权限审批
internal/session      会话持久化
internal/compact      上下文压缩
internal/storage      大工具结果落盘
internal/mcp          MCP 客户端
internal/skills       SKILL.md 发现和加载
internal/ui           Bubble Tea TUI
internal/manage       install/init/mcp/skills/session 管理命令
internal/config       配置读取
```

从后端视角看，这个项目像一个本地单体服务：

- `cmd/minicode` 是 main
- `internal/agent` 是业务编排层
- `internal/model` 是外部模型 API client
- `internal/tools` 是 use case / service
- `internal/session` 是本地存储
- `internal/ui` 是展示层

## 2. 如何运行这个项目

### 开发启动

```bash
go run ./cmd/minicode
```

如果你只是想先验证程序能跑，不想配置 API key：

```bash
MINI_CODE_MODEL_MODE=mock go run ./cmd/minicode
```

mock 模式不会访问真实模型，只返回固定响应，适合看 TUI、命令和 session 行为。

### 初始化配置

```bash
go run ./cmd/minicode init
```

配置文件位置：

```text
~/.mini-code/settings.json
```

DeepSeek 配置：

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

OpenAI 配置：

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

临时环境变量方式：

```bash
OPENAI_BASE_URL=https://api.deepseek.com/v1 \
OPENAI_API_KEY=your-token \
OPENAI_MODEL=deepseek-chat \
go run ./cmd/minicode
```

### 构建和安装

```bash
go build -o bin/minicode ./cmd/minicode
go run ./cmd/minicode install
```

安装后可以直接运行：

```bash
minicode
```

### 常用用法

进入 TUI 后直接输入自然语言任务，例如：

```text
帮我阅读 internal/model/openai.go，说明 OpenAI tool calling 的请求和响应转换
```

常用 slash command：

```text
/help
/status
/model
/model <model-name>
/tools
/mcp
/skills
/compact
/collapse
/snip
/tasks
/exit
```

管理命令：

```bash
minicode mcp list
minicode mcp add filesystem -- npx -y @modelcontextprotocol/server-filesystem .
minicode skills list
minicode sessions projects
minicode sessions cleanup 30
```

### 测试

```bash
GOCACHE=/private/tmp/minicode-go-gocache go test ./...
GOCACHE=/private/tmp/minicode-go-gocache go test -race ./...
GOCACHE=/private/tmp/minicode-go-gocache go vet ./...
```

## 3. 程序入口

入口文件：

```text
cmd/minicode/main.go
```

它做几件事：

1. 解析 `--resume`、`--fork` 等启动参数。
2. 判断是否是管理命令，例如 `minicode init`、`minicode mcp list`。
3. 加载运行时配置。
4. 注册工具。
5. 初始化权限管理器。
6. 创建模型适配器。
7. 加载或创建 session。
8. 如果是终端，启动 Bubble Tea TUI；否则进入 line mode。

关键代码：

```go
if os.Getenv("MINI_CODE_MODEL_MODE") == "mock" || runtimeErr != nil {
    adapter = model.Mock{}
} else {
    adapter = &model.OpenAI{Tools: reg, LoadConfig: func() (config.Runtime, error) {
        return config.LoadRuntime(cwd)
    }}
}
```

这里体现了一个重要设计：主程序只依赖 `agent.ModelAdapter` 接口，不直接依赖具体模型协议。

## 4. 内部消息模型

文件：

```text
internal/agent/types.go
```

核心结构：

```go
type ChatMessage struct {
    Role          string
    Content       string
    ToolUseID     string
    ToolName      string
    Input         any
    ProviderUsage *ProviderUsage
}
```

MiniCode-Go 没有把历史对话拼成字符串，而是保存结构化消息。这样才能准确表示：

- 用户消息
- assistant 普通回复
- assistant 进度消息
- assistant 工具调用
- 工具结果
- 上下文摘要
- snip boundary
- provider usage

这是 agent 项目非常重要的工程习惯。字符串 transcript 看起来简单，但做工具调用、恢复会话、压缩上下文时会很痛苦。

## 5. Agent 主循环

文件：

```text
internal/agent/loop.go
```

简化逻辑：

```text
for step := 0; step < maxSteps; step++ {
    next := model.Next(messages)

    if next 是最终文本:
        保存 assistant message
        结束

    if next 是工具调用:
        执行工具
        保存 assistant_tool_call
        保存 tool_result
        继续循环
}
```

真实代码还处理：

- 空响应重试
- token limit 截断恢复
- `<progress>` 和 `<final>` 协议
- 工具错误计数
- 大工具结果替换
- `ask_user` 暂停
- 最大步数限制

你可以把 `RunTurn` 理解成 agent 的“事件循环”。

## 6. OpenAI-compatible 模型适配器

文件：

```text
internal/model/openai.go
```

它的职责是边界转换：

```text
MiniCode-Go ChatMessage <-> OpenAI Chat Completions API
```

### 请求侧

`toOpenAIMessages` 把内部消息转成 OpenAI messages：

- `system` -> role=`system`
- `user` -> role=`user`
- `assistant` -> role=`assistant`
- `assistant_tool_call` -> assistant `tool_calls`
- `tool_result` -> role=`tool`
- `context_summary` -> role=`user` 的摘要消息
- `snip_boundary` -> role=`user` 的边界说明

`toOpenAITools` 把本地工具转成 OpenAI function schema：

```json
{
  "type": "function",
  "function": {
    "name": "read_file",
    "description": "...",
    "parameters": {
      "type": "object",
      "properties": {}
    }
  }
}
```

### 响应侧

`openAIToolCallsToAgent` 把 OpenAI 返回的 `tool_calls` 转回内部结构：

```go
type ToolCall struct {
    ID       string
    ToolName string
    Input    any
}
```

然后 `RunTurn` 会真正执行工具。

## 7. 配置如何接入 OpenAI 和 DeepSeek

文件：

```text
internal/config/config.go
```

读取顺序：

1. `~/.mini-code/settings.json`
2. process env override

常用配置：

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

DeepSeek：

```json
{
  "model": "deepseek-chat",
  "env": {
    "OPENAI_BASE_URL": "https://api.deepseek.com/v1",
    "OPENAI_API_KEY": "your-token",
    "OPENAI_MODEL": "deepseek-chat"
  }
}
```

`OPENAI_AUTH_TOKEN` 也支持，优先级高于 `OPENAI_API_KEY`，适合某些网关或中转服务。

## 8. 工具系统

工具协议：

```text
internal/tool/tool.go
```

工具注册：

```text
internal/tools/registry.go
```

常见工具：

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
- MCP resources/prompts helper

所有工具都实现同一种协议：

```go
Run func(input json.RawMessage, ctx Context) Result
```

这样模型层不需要知道工具内部怎么实现，工具层也不需要知道具体模型供应商。

## 9. 权限系统

文件：

```text
internal/permissions/permissions.go
```

coding agent 有危险操作：

- 写文件
- 修改文件
- 执行 shell 命令
- 访问 cwd 外路径

MiniCode-Go 会在这些操作前进入审批流程。TUI 收到 permission event 后展示给用户，用户可以 allow/deny。

这类似后端系统中的鉴权中间件，只不过审批对象是模型发起的本地操作。

## 10. Session 和恢复

文件：

```text
internal/session/session.go
```

MiniCode-Go 使用 append-only JSONL 保存会话。append-only 的好处：

- 不容易损坏历史
- 方便恢复
- 方便 fork
- compact/snip 可以用 boundary 事件表达
- 原始 transcript 不需要频繁重写

恢复时不是简单读全量历史，而是根据 compact boundary、snip boundary、collapse state 重建 active context。

## 11. TUI 层

文件：

```text
internal/ui/tui.go
internal/ui/commands.go
```

TUI 使用 Bubble Tea。它不是项目的核心算法，主要负责：

- 输入框
- 消息渲染
- 工具执行状态
- 权限审批
- slash command
- session 操作
- 后台任务展示

学习时可以先跳过 TUI，优先理解 `agent`、`model`、`tool`、`compact`。

## 12. 第一次阅读源码的建议

按这个顺序读：

1. `internal/agent/types.go`
2. `internal/tool/tool.go`
3. `internal/agent/loop.go`
4. `internal/model/openai.go`
5. `internal/tools/registry.go`
6. `internal/tools/files.go`
7. `internal/tools/misc.go`
8. `internal/config/config.go`
9. `internal/session/session.go`
10. `internal/compact/compact.go`

读完这些，你基本就理解了 MiniCode-Go 的主体。
