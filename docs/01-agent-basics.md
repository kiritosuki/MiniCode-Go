# 01. Agent 基础概念

## 1. 什么是 Agent

普通 LLM 应用通常是：

```text
用户输入 -> 模型回答
```

Agent 应用多了一层控制循环：

```text
用户输入 -> 模型判断下一步 -> 调工具 -> 把工具结果交回模型 -> 模型继续判断 -> 最终回答
```

也就是说，agent 的核心不是“模型更聪明”，而是让模型能：

- 读外部信息
- 执行动作
- 记住过程状态
- 根据工具反馈调整下一步
- 在任务完成后停止

MiniCode-Go 的主循环在：

```text
internal/agent/loop.go
```

最重要的接口在：

```go
type ModelAdapter interface {
    Next(messages []ChatMessage) (AgentStep, error)
}
```

这说明 MiniCode-Go 把“模型供应商协议”和“agent 主循环”隔离开了。只要某个模型适配器能把消息转成 `AgentStep`，主循环不需要关心它是 OpenAI、DeepSeek 还是其它兼容服务。

## 2. 大模型为什么能理解文本：注意力机制

你不需要先掌握 Transformer 数学细节，但要理解注意力机制解决了什么问题。

传统程序处理文本时，经常按顺序读取字符串；大模型处理文本时，会把输入拆成 token，然后在每一层计算“当前 token 应该关注哪些其它 token”。

例如这句话：

```text
把 main.go 里的 parseConfig 函数改成支持 OPENAI_API_KEY
```

模型需要知道：

- `main.go` 是文件
- `parseConfig` 是函数
- `OPENAI_API_KEY` 是配置变量
- “改成支持”意味着可能要读文件、编辑代码、运行测试

注意力机制让模型在生成下一个 token 时，不只是看前一个 token，而是能关注整段上下文中相关的位置。

在 agent 项目里，这带来一个直接问题：上下文越长，模型能参考的信息越多，但成本和延迟越高，而且会触发上下文窗口上限。所以后面会有 compact、snip、context collapse。

## 3. 上下文窗口

上下文窗口是模型一次请求最多能看到的 token 数量。MiniCode-Go 每次调用模型时，会把当前系统提示、历史消息、工具调用、工具结果等都放进请求。

如果上下文太大，可能出现：

- 请求失败
- 模型遗忘早期需求
- 成本变高
- 响应变慢
- 工具结果挤占真正重要的任务信息

MiniCode-Go 用这些模块处理上下文：

```text
internal/compact/token.go
internal/compact/compact.go
internal/compact/collapse.go
internal/storage/tool_results.go
```

你可以把上下文管理理解成后端系统里的缓存淘汰和日志压缩：不是什么都永久塞进热路径，而是保留必要状态，把历史压缩成可恢复的摘要。

## 4. 微调是什么，和 Agent 有什么关系

微调是用训练数据继续训练模型，让模型在特定任务上表现更稳定。

但 coding agent 不一定需要微调。很多能力可以通过以下方式实现：

- 好的系统提示
- 工具调用
- 项目上下文
- 结构化消息
- 失败重试
- 长上下文压缩
- MCP / skill 扩展

微调更适合解决“模型行为风格或知识模式长期稳定偏差”的问题；agent 工程更关注“如何让模型可靠地使用外部能力完成任务”。

在 MiniCode-Go 中，没有做模型微调，而是通过工程方式增强模型：

- 把工具定义传给 OpenAI-compatible API
- 把工具结果放回消息流
- 用权限系统控制危险操作
- 用 compact/snip/collapse 管理上下文
- 用 session 保存长期过程

## 5. RAG 和 Agent 的区别

RAG 通常是：

```text
用户问题 -> 检索相关文档 -> 拼进 prompt -> 模型回答
```

Agent 是：

```text
用户目标 -> 模型决定是否检索/读文件/运行命令/改代码 -> 工具反馈 -> 继续
```

RAG 更像“问答增强”，agent 更像“任务执行器”。MiniCode-Go 里 `read_file`、`grep_files`、`web_search`、`MCP resources` 都可以看成动态检索能力，但它们由模型按需调用，而不是固定流水线。

## 6. 工具调用

工具调用是 agent 的关键能力。模型不会真的读文件或执行命令，它只会输出结构化请求，例如：

```json
{
  "name": "read_file",
  "arguments": {
    "path": "internal/model/openai.go"
  }
}
```

程序收到后执行本地函数，再把结果返回给模型。

MiniCode-Go 的工具协议在：

```text
internal/tool/tool.go
```

核心结构：

```go
type Definition struct {
    Name        string
    Description string
    InputSchema map[string]any
    Run         func(input json.RawMessage, ctx Context) Result
}
```

这和普通后端里的 handler 很像：

- `Name` 是路由名
- `InputSchema` 是参数协议
- `Run` 是处理函数
- `Result` 是响应

不同的是，调用者不是人类或者 HTTP client，而是模型。

## 7. OpenAI-compatible API

MiniCode-Go 当前使用 OpenAI Chat Completions 兼容协议：

```text
POST {OPENAI_BASE_URL}/chat/completions
```

关键字段：

```json
{
  "model": "deepseek-chat",
  "messages": [],
  "tools": [],
  "tool_choice": "auto",
  "max_tokens": 8000
}
```

工具调用返回在 assistant message 的 `tool_calls` 中。程序执行工具后，再追加 role 为 `tool` 的消息：

```json
{
  "role": "tool",
  "tool_call_id": "call_1",
  "content": "file content..."
}
```

对应源码：

```text
internal/model/openai.go
```

重点看：

- `Next`
- `toOpenAIMessages`
- `toOpenAITools`
- `openAIToolCallsToAgent`

## 8. MCP 是什么

MCP，全称 Model Context Protocol，可以理解成“给 agent 用的标准化外部工具协议”。

没有 MCP 时，你要为每个外部系统手写工具：

```text
GitHub tool
Database tool
Browser tool
Internal API tool
```

有 MCP 后，外部服务可以自己暴露 tools/resources/prompts，agent 客户端动态发现并注册。

MiniCode-Go 的 MCP 实现在：

```text
internal/mcp/mcp.go
```

它支持：

- stdio server
- newline-json
- content-length JSON-RPC
- streamable HTTP
- tools/list
- tools/call
- resources/list
- resources/read
- prompts/list
- prompts/get

你可以把 MCP 理解成 agent 世界里的“插件 RPC 协议”。

## 9. Skill 是什么

Skill 是本地工作流说明文档，通常是 `SKILL.md`。它不是代码插件，而是给模型看的“操作手册”。

MiniCode-Go 会发现：

```text
~/.mini-code/skills/<name>/SKILL.md
.mini-code/skills/<name>/SKILL.md
```

模型先看到 skill 摘要，需要完整内容时调用 `load_skill` 工具。

对应源码：

```text
internal/skills/skills.go
internal/tools/registry.go
```

Skill 适合沉淀团队流程，例如：

- 如何发布服务
- 如何写迁移脚本
- 如何排查线上问题
- 如何提交符合规范的 PR

## 10. 一个最小 Agent 需要什么

从工程角度，一个最小可用 agent 需要：

1. 消息模型
2. 模型适配器
3. 工具协议
4. 主循环
5. 状态保存
6. 错误处理
7. 权限控制

MiniCode-Go 正是按这个思路组织的。下一篇会进入项目结构和源码。
