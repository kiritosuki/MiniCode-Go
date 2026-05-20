# MiniCode-Go 开发学习指南

这份文档写给想通过 MiniCode-Go 学习 agent 开发的人。假设你只知道“agent 会调用工具完成任务”这个基本概念，还不熟悉一个终端 coding agent 应该如何组织代码、如何保护用户文件、如何管理长上下文、如何接入 MCP。

MiniCode-Go 的目标不是做一个庞大的平台，而是复刻 MiniCode TS 版的核心思想：用最少的模块把一个能长期使用的本地 coding agent 搭起来。

## 1. Agent 到底是什么

一个 coding agent 的核心循环很简单：

```text
用户输入任务
  -> 模型读上下文
  -> 模型决定是否调用工具
  -> 程序执行工具
  -> 工具结果回填给模型
  -> 模型继续推理或给最终答案
```

MiniCode-Go 里这个循环在：

```text
internal/agent/loop.go
```

你可以把它当成整个项目的心脏。

关键结构在：

```text
internal/agent/types.go
```

最重要的类型：

- `ChatMessage`：内部统一消息格式
- `ToolCall`：模型请求调用的工具
- `AgentStep`：模型的一步输出，可能是文本，也可能是工具调用
- `ModelAdapter`：模型适配器接口

核心设计原则：不要把对话历史拼成一个大字符串。所有消息都结构化保存，这样工具调用、工具结果、thinking block、provider usage、context summary 都能被准确处理。

## 2. 第一阶段：先做最小 agent loop

如果你要从零复现，可以先写这几个东西：

```go
type ModelAdapter interface {
    Next(messages []ChatMessage) (AgentStep, error)
}

type Registry struct {
    tools []Definition
}

func RunTurn(opts TurnOptions) []ChatMessage
```

最小流程：

1. 把用户输入追加成 `user` message。
2. 调 `model.Next(messages)`。
3. 如果模型返回普通文本，输出并结束。
4. 如果模型返回 tool calls，就执行工具。
5. 把 `assistant_tool_call` 和 `tool_result` 追加回 messages。
6. 继续循环。

MiniCode-Go 的 `RunTurn` 还做了几件生产级处理：

- 空响应重试
- Anthropic `pause_turn` / thinking `max_tokens` 恢复
- 工具异常保护
- 大工具结果替换
- 最大工具步数限制
- `ask_user` 这类需要暂停等待用户输入的工具

这就是从练习级 agent 到可用 agent 的第一道分水岭。

## 3. 模型适配器：把内部消息转换成供应商协议

MiniCode-Go 的 Anthropic 适配器在：

```text
internal/model/anthropic.go
```

它做三件事：

1. 把内部 `ChatMessage` 转成 Anthropic Messages API 格式。
2. 把本地工具注册成 Anthropic tool schema。
3. 把 Anthropic 响应解析回 `AgentStep`。

需要特别注意的点：

- `system` 单独放到 system 字段。
- `assistant_tool_call` 转成 `tool_use` block。
- `tool_result` 转成 user role 的 `tool_result` block。
- `assistant_thinking` 里的 thinking/redacted_thinking block 要原样回传。
- provider usage 要记录到 assistant 侧消息，后续做 token accounting。

如果你换成 OpenAI、Gemini 或其他模型，只需要实现同一个 `ModelAdapter` 接口，agent loop 不需要改。

## 4. 工具系统：统一协议比工具本身更重要

工具协议在：

```text
internal/tool/tool.go
```

工具定义：

```go
type Definition struct {
    Name        string
    Description string
    InputSchema map[string]any
    Run         func(input json.RawMessage, ctx Context) Result
}
```

这个设计对应 TS 版的 `ToolDefinition`。核心思想：

- 每个工具都有名称、描述、JSON schema。
- 模型看到的是 schema，不直接看到 Go 函数。
- 工具执行时拿到 `tool.Context`，里面有 cwd 和权限管理器。
- 所有工具都返回统一 `tool.Result`。

内置工具在：

```text
internal/tools/
```

建议阅读顺序：

1. `registry.go`：工具如何集中注册
2. `files.go`：文件工具
3. `review.go`：写文件前 diff review
4. `misc.go`：命令、web、ask_user、load_skill
5. `mcp_helpers.go`：MCP resources/prompts helper

## 5. 文件修改为什么必须 review

coding agent 最危险的能力是写文件。MiniCode-Go 的策略是：

```text
模型提出修改
  -> 工具生成 nextContent
  -> 读取旧文件
  -> 生成 unified diff
  -> 请求用户审批
  -> 审批通过才写入磁盘
```

对应代码：

```text
internal/tools/review.go
internal/permissions/permissions.go
```

这就是“review-before-write flow”。它让 agent 能修改代码，但不会悄悄改文件。

审批支持：

- apply once
- allow this file in this turn
- allow all edits in this turn
- always allow this file
- reject once
- reject and send guidance to model
- always reject this file

如果用户拒绝并给 feedback，错误会进入工具结果，模型下一轮能根据反馈调整方案。

## 6. 权限系统：路径、命令、编辑分开管

权限系统在：

```text
internal/permissions/permissions.go
```

它分三类：

- path access：cwd 外路径是否允许读/写/搜索
- command：危险命令是否允许执行
- edit：某个文件修改是否允许应用

持久化文件：

```text
~/.mini-code/permissions.json
```

为什么要分开？

- 读 cwd 外文件和写 cwd 外文件风险不同。
- `git status` 和 `git reset --hard` 风险不同。
- 允许读取某目录，不代表允许修改里面所有文件。

这是本地 coding agent 的安全边界。

## 7. run_command 的生产级细节

命令工具在：

```text
internal/tools/misc.go
```

一个 naive 实现可能直接：

```go
exec.Command(...).CombinedOutput()
```

但长期使用会有问题：

- 命令可能卡死。
- 输出可能非常大。
- shell 后台任务可能需要跟踪。
- 超时后子进程可能还活着。

MiniCode-Go 做了这些处理：

- 默认 120 秒超时。
- `MINI_CODE_COMMAND_TIMEOUT_MS` 可配置。
- 输出最多保留 1MB。
- 超时 kill process group。
- shell snippet 支持 `bash -lc`。
- 结尾 `&` 的 shell snippet 注册为后台任务。
- `/tasks`、`/task <id>`、`/task-stop <id>` 管理后台任务。

## 8. 长上下文：为什么需要 compact / snip / collapse

真实 coding task 经常会产生大量上下文：

- 多轮对话
- 文件内容
- grep 结果
- 测试输出
- 命令日志

如果不管理上下文，模型很快会超出 context window，或者把 token 浪费在旧输出上。

MiniCode-Go 的上下文模块在：

```text
internal/compact/
```

核心文件：

- `token.go`：token accounting
- `compact.go`：microcompact、snip、manual/auto compact
- `collapse.go`：context collapse projection

### provider usage 优先

模型返回的 usage 比本地估算准，所以 MiniCode-Go 优先使用 provider usage。

如果最近 usage 后又追加了消息，就用：

```text
provider usage + tail estimate
```

如果 usage 被 compact/snip/collapse 改旧了，就标记 stale，回退本地估算。

### microcompact

当上下文压力上来时，把较早的可压缩工具结果清成：

```text
[Output cleared for context space]
```

它适合处理 `read_file`、`grep_files`、`run_command` 这类可重复获取的输出。

### deterministic snip compact

snip 删除中间一段安全历史，但要保护：

- system / summary / boundary
- 未闭合 tool call
- 文件编辑工具
- 错误和错误附近上下文
- 最近消息

删除后插入 `snip_boundary`，说明删了多少消息、节省多少 token。

### auto compact

当上下文非常紧张时，让模型把旧上下文总结成结构化 summary，替代旧消息，同时保留最近 tail。

### context collapse projection

collapse 不删除真实 transcript，只改变“发给模型的投影视图”：

```text
真实 transcript: 原始消息都保留
模型可见 context: 某些旧 span 替换成 summary
```

这能兼顾可恢复性和上下文预算。

## 9. 大工具结果为什么要落盘

模块：

```text
internal/storage/tool_results.go
```

如果 `go test ./...` 或 `npm test` 打出几十万字符，直接塞回模型会浪费上下文。

MiniCode-Go 会把大结果写到：

```text
~/.mini-code/tool-results/<session>/<toolUseId>.txt
```

上下文里只留：

- 文件路径
- 前 2000 字符 preview
- persisted-output 标签

这样模型知道“完整输出在哪里”，但不会被超大日志挤爆上下文。

## 10. Session：append-only JSONL

会话模块：

```text
internal/session/session.go
```

为什么不用一个 JSON 文件反复覆盖？

append-only JSONL 更适合 agent：

- 每条消息一个事件。
- 可以保留 parentUuid 链。
- compact/snip/collapse 都能追加 boundary event。
- 即使程序中断，已有事件还在。

重要事件：

- `user`
- `assistant`
- `tool_call`
- `tool_result`
- `compact_boundary`
- `snip_boundary`
- `context_collapse`
- `rename`

恢复会话时：

1. 找最后一个 `compact_boundary`。
2. 只加载 boundary 后的 active context。
3. 对 snipped events 做 transcript projection。
4. context collapse state 从 boundary 后的 collapse events 恢复。

这就是长会话能可靠恢复的关键。

## 11. MCP：把外部能力变成本地工具

MCP 模块：

```text
internal/mcp/mcp.go
```

MiniCode-Go 支持：

- stdio MCP
- content-length framing
- newline-json framing
- streamable HTTP
- SSE 响应解析
- tools/list
- tools/call
- resources/list
- resources/read
- prompts/list
- prompts/get

MCP 的设计思想：

```text
MCP server 发布工具
  -> MiniCode-Go hydrate
  -> 转成本地 tool.Definition
  -> 模型像调用普通工具一样调用 MCP 工具
```

本地工具名格式：

```text
mcp__<server>__<tool>
```

重新 hydrate 会关闭旧 client，避免 stale client 泄漏。

## 12. Skills：给模型加载流程知识

模块：

```text
internal/skills/skills.go
```

skills 是本地 `SKILL.md` 工作流文档。

搜索目录：

- `~/.mini-code/skills/<name>/SKILL.md`
- `.mini-code/skills/<name>/SKILL.md`
- `~/.claude/skills/<name>/SKILL.md`
- `.claude/skills/<name>/SKILL.md`

模型先看到 skill summary，需要完整内容时调用：

```text
load_skill
```

这个设计很重要：不要一开始就把所有 skill 内容塞进 system prompt，否则浪费上下文。

## 13. Web 工具

web 工具在：

```text
internal/tools/misc.go
```

实现了：

- DuckDuckGo Lite 搜索
- Sogou fallback
- allowed/blocked domains
- fetch retry
- timeout
- HTML redirect
- title 提取
- readable text 提取

Web 工具不是 agent 的核心，但它让模型能查询当前信息和文档。

## 14. 配置和安装

配置模块：

```text
internal/config/config.go
internal/manage/manage.go
```

配置目录：

```text
~/.mini-code
```

支持：

- `minicode init`
- `minicode install`
- `minicode mcp ...`
- `minicode skills ...`
- `minicode sessions ...`

配置读取顺序兼容 MiniCode TS 版：

1. Claude fallback settings
2. global MCP config
3. project MCP config
4. MiniCode settings
5. process env override

## 15. TUI 如何理解

TUI 在：

```text
internal/ui/tui.go
internal/ui/commands.go
```

这部分没有完全复刻 TS/Ink，因为用户界面不是核心算法。

但它保留了 coding agent 必需功能：

- 输入任务
- 渲染 transcript
- 展示工具执行
- 展示 progress
- 权限审批
- 本地 slash commands
- session resume / compact / snip / collapse
- 后台任务管理
- 输入历史

如果你想学习 agent 开发，可以先少看 TUI，多看 agent loop、tool、permissions、compact、session。

## 16. 推荐阅读顺序

从最核心到外围：

1. `internal/agent/types.go`
2. `internal/tool/tool.go`
3. `internal/agent/loop.go`
4. `internal/model/mock.go`
5. `internal/tools/registry.go`
6. `internal/tools/files.go`
7. `internal/permissions/permissions.go`
8. `internal/tools/review.go`
9. `internal/model/anthropic.go`
10. `internal/storage/tool_results.go`
11. `internal/compact/token.go`
12. `internal/compact/compact.go`
13. `internal/compact/collapse.go`
14. `internal/session/session.go`
15. `internal/mcp/mcp.go`
16. `internal/skills/skills.go`
17. `internal/ui/tui.go`
18. `cmd/minicode/main.go`

## 17. 从零复现 MiniCode-Go 的路线

### Step 1：定义消息模型

先写 `ChatMessage`，不要急着写 UI。

你需要支持：

- system
- user
- assistant
- assistant_progress
- assistant_tool_call
- tool_result
- context_summary
- snip_boundary
- assistant_thinking

### Step 2：定义工具协议

写 `tool.Definition` 和 `tool.Registry`。

先实现三个工具：

- `list_files`
- `read_file`
- `run_command`

### Step 3：写 mock model

mock model 不调用真实 API，只返回固定 tool call 或答案。

这样你可以在没有 API key 的情况下测试 agent loop。

### Step 4：写 RunTurn

让 model、tool、messages 串起来。

这是第一个里程碑：你已经有 agent 了。

### Step 5：接真实模型

实现 Anthropic adapter。

重点是消息转换和 tool schema。

### Step 6：补权限系统

没有权限系统的 coding agent 不适合本地使用。

先做：

- cwd 外路径拦截
- 危险命令审批
- 文件 diff review

### Step 7：补 session

把消息保存成 JSONL。

先支持：

- save
- load
- list
- rename
- fork

### Step 8：补长上下文

依次实现：

- token estimator
- provider usage accounting
- large tool result storage
- microcompact
- snip compact
- auto compact
- context collapse

### Step 9：补 MCP 和 skills

这两个是扩展点：

- MCP 扩展工具能力
- skills 扩展流程知识

### Step 10：补 TUI 和管理命令

最后再做 UI。UI 不应该决定核心架构。

## 18. 测试策略

MiniCode-Go 的测试覆盖重点：

- agent loop 空响应恢复
- compact/snip/collapse 安全边界
- token accounting
- session boundary 和恢复
- MCP fake server 集成
- web parser
- tool result storage
- TUI shortcuts

常用命令：

```bash
GOCACHE=/private/tmp/minicode-go-gocache go test ./...
GOCACHE=/private/tmp/minicode-go-gocache go test -race ./...
GOCACHE=/private/tmp/minicode-go-gocache go build -o /private/tmp/minicode-go-build ./cmd/minicode
```

`go test -race` 很重要。agent 程序有 goroutine、MCP client、TUI event channel，race test 可以提前发现并发读写问题。

## 19. 这个项目的核心设计总结

MiniCode-Go 的关键不是某个 API，而是这些架构原则：

1. 消息结构化，不拼大字符串。
2. 模型适配器和 agent loop 解耦。
3. 所有工具走统一协议。
4. 写文件必须 review。
5. 路径、命令、编辑分别审批。
6. provider usage 是上下文记账事实来源。
7. 大输出落盘，不挤占上下文。
8. 长会话需要 compact/snip/collapse 三层策略。
9. session append-only，恢复时按 boundary 重建 active context。
10. MCP 和 skills 是扩展能力，不污染主循环。
11. TUI 是交互层，不应该绑死核心逻辑。

掌握这些原则，你就能从 MiniCode-Go 出发，写出自己的 coding agent。

## 20. 下一步可以怎么练习

建议做几个小实验：

1. 新增一个 `json_query` 工具，读取 JSON 并按 path 查询字段。
2. 新增一个 OpenAI-compatible adapter，实现同一个 `ModelAdapter`。
3. 给 `run_command` 增加 cancel current foreground command。
4. 给 TUI 增加 context badge。
5. 写一个简单 MCP server，让 MiniCode-Go 动态加载它的工具。
6. 改造 `web_search`，接入你喜欢的搜索 API。

做完这些，你对 agent 开发的理解会从“知道概念”变成“能独立设计和实现”。
