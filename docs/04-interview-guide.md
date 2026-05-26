# 04. 面试问答：如何讲 MiniCode-Go

这份文档帮你把项目讲成一个完整的工程故事。面试时不要只说“我接了大模型 API”，要强调你做的是一个可长期使用的 coding agent。

## 1. 项目一句话介绍

可以这样说：

> MiniCode-Go 是一个用 Go 实现的本地终端 coding agent，使用 OpenAI-compatible Chat Completions API 接入 GPT、DeepSeek 等模型，通过 model-tool-model 循环完成代码阅读、文件修改、命令执行、MCP 扩展、上下文压缩和会话恢复。

## 2. 你为什么用 Go 重写

回答要点：

- Go 单二进制部署简单，适合终端工具。
- 强类型让工具协议、session、MCP 消息结构更清晰。
- goroutine/channel 适合 TUI event、后台任务、MCP 连接。
- 标准库足够强，HTTP、JSON、exec、文件系统都能轻量实现。
- 项目结构可以保持后端服务式分层，适合长期维护。

## 3. 面试官：Agent 的核心循环是什么

回答：

> 核心是 `model -> tool -> model`。用户输入先进入结构化 messages，模型返回普通文本或 tool calls。如果是工具调用，程序执行本地工具，把结果作为 `tool_result` 追加回消息，再让模型继续决策，直到模型输出 final answer 或达到步数上限。

可以指源码：

```text
internal/agent/loop.go
```

补充亮点：

- 空响应重试
- token limit 截断恢复
- `<progress>` / `<final>` 协议
- 工具错误保护
- 大工具结果压缩
- `ask_user` 暂停

## 4. 面试官：OpenAI 规范是怎么接入的

回答：

> 我没有把 OpenAI API 逻辑写进 agent loop，而是实现了 `ModelAdapter`。OpenAI adapter 负责把内部 `ChatMessage` 转成 Chat Completions messages，把本地工具转成 `tools[].function`，再把响应里的 `tool_calls` 解析回内部 `ToolCall`。

源码：

```text
internal/model/openai.go
```

关键映射：

```text
assistant_tool_call -> assistant.tool_calls
tool_result         -> role=tool + tool_call_id
tool schema         -> tools[].function.parameters
usage               -> ProviderUsage
```

可以强调：

- 支持 `OPENAI_BASE_URL`
- 支持 `OPENAI_API_KEY`
- 支持 `OPENAI_AUTH_TOKEN`
- 可接 OpenAI、DeepSeek 或其它兼容网关
- 不联网的单元测试覆盖请求体和响应解析

## 5. 面试官：工具调用如何保证安全

回答：

> 工具层有统一协议，所有工具都通过 `tool.Definition` 注册。危险工具不会直接执行，而是进入权限系统，例如写文件、改文件、执行命令、访问 cwd 外路径，都需要审批。文件修改前会生成 unified diff，让用户看到具体变更。

源码：

```text
internal/tool/tool.go
internal/permissions/permissions.go
internal/tools/review.go
```

追问：为什么不让模型直接改文件？

回答：

> 因为模型可能误解路径或任务，diff review 是安全边界。coding agent 的生产可用性不只看能不能改代码，还要看出错时能不能被用户发现和阻止。

## 6. 面试官：MCP 的完整接入流程是什么

回答：

> MCP 是 JSON-RPC 协议。MiniCode-Go 先读取 MCP server 配置，连接 stdio 或 streamable HTTP server，发送 initialize，然后调用 tools/list 获取远端工具列表，再把每个远端工具包装成内部 `tool.Definition`。模型调用这些工具时，本地 wrapper 把请求转成 MCP tools/call，最后把 MCP 返回内容转成普通 tool result。

流程：

```text
配置 -> 连接 server -> initialize -> tools/list -> 动态注册工具 -> tools/call -> 返回结果
```

源码：

```text
internal/mcp/mcp.go
```

可以补充遇到的问题：

- stdio 有 content-length 和 newline-json 两种常见传输风格。
- HTTP/SSE 会返回多段 event，需要提取有效 JSON-RPC data。
- server crash 时要清理旧 client，避免 stale connection。
- 动态工具注册要避免重名。
- resources/prompts 不是普通工具，但需要通过 helper tool 暴露给模型。

## 7. 面试官：上下文压缩怎么做

回答：

> 我把上下文管理分成三层。第一层 microcompact 处理单条过大的工具结果；第二层 snip 做确定性安全裁剪，不调用模型；第三层 context collapse 把早期 span 投影成摘要，真实 transcript 仍然保留。

源码：

```text
internal/compact/token.go
internal/compact/compact.go
internal/compact/collapse.go
internal/storage/tool_results.go
```

重点：

- provider usage 优先，估算兜底
- tool call 和 tool result 不能切断
- 最近任务上下文要保留
- 错误诊断附近消息要保护
- 大工具结果落盘，只把 preview 放进上下文
- compact 失败不能破坏真实 transcript

## 8. 面试官：session 为什么用 append-only JSONL

回答：

> 因为 agent 会话是事件流。append-only 能减少写坏历史的风险，也方便 resume、fork、rename、compact boundary、snip boundary。恢复时可以根据 boundary 重建 active context，而不是每次重写整个 JSON。

源码：

```text
internal/session/session.go
```

可以类比：

> 这有点像 event sourcing，原始事件保留，读取时做投影。

## 9. 面试官：这个项目和普通 ChatBot 有什么区别

回答：

普通 ChatBot：

```text
用户 -> 模型 -> 回复
```

MiniCode-Go：

```text
用户目标 -> 模型规划 -> 工具执行 -> 结果反馈 -> 模型继续 -> 修改代码/跑测试/总结
```

差异：

- 有工具协议
- 有权限系统
- 有 session
- 有上下文压缩
- 有 MCP/skill 扩展
- 有文件 diff review
- 有后台任务
- 有 OpenAI-compatible 模型边界适配

## 10. 面试官：你如何保证 OpenAI 和 DeepSeek 都能用

回答：

> 两者都支持 OpenAI-compatible Chat Completions 格式，所以项目只依赖通用字段：`messages`、`tools`、`tool_choice`、`tool_calls`、`usage`。通过 `OPENAI_BASE_URL` 切换 endpoint，通过 `OPENAI_API_KEY` 或 `OPENAI_AUTH_TOKEN` 鉴权。模型差异主要体现在 max token 字段和上下文窗口，所以代码里做了 `max_tokens` / `max_completion_tokens` 选择，并允许环境变量覆盖。

源码：

```text
internal/model/openai.go
internal/config/config.go
```

## 11. 面试官：如果模型返回错误或空响应怎么办

回答：

> HTTP 429 和 5xx 会按 retry-after 或指数退避重试。模型返回空响应时，agent loop 会有限重试。如果 stop reason 是 length/max_tokens，会追加 continuation prompt 继续任务，而不是直接失败。

源码：

```text
internal/model/openai.go
internal/agent/loop.go
```

## 12. 面试官：为什么 Skill 和 MCP 都需要

回答：

> MCP 解决“外部可执行能力”接入，例如数据库、浏览器、GitHub。Skill 解决“流程知识”沉淀，例如团队发布流程、排障步骤、代码规范。一个偏工具，一个偏知识和工作流，两者互补。

源码：

```text
internal/mcp/mcp.go
internal/skills/skills.go
```

## 13. 面试官：项目里最有技术含量的部分是什么

可以回答：

1. OpenAI-compatible tool calling adapter，把内部消息协议和模型 API 解耦。
2. 上下文管理：usage accounting、compact、snip、collapse、大结果落盘。
3. MCP 动态工具注册，多协议连接和 JSON-RPC 包装。
4. 权限和 diff review，保证 coding agent 可控。
5. append-only session，支持长期会话恢复。

## 14. 面试官：如果继续优化，你会做什么

回答方向：

- 增加 streaming 输出，提高交互体验。
- 增加更多真实 OpenAI-compatible provider 的集成测试。
- 给 foreground command 增加取消能力。
- 增加更精细的 token tokenizer。
- 给 MCP 增加更完善的 reconnect/backoff 策略。
- 增加 metrics 和 trace，方便调试 agent loop。
- 增加 tool call sandbox，进一步隔离危险命令。

## 15. 30 秒项目介绍模板

> 我做了一个 Go 版本地 coding agent，核心是 model-tool-model 循环。模型层使用 OpenAI-compatible Chat Completions，所以可以接 GPT、DeepSeek 或兼容网关。工具层用统一协议封装文件、命令、web、MCP 和 skills。为了让它不是 demo，我实现了权限审批、diff review、append-only session、上下文压缩、snip、context collapse、大工具结果落盘和 race 测试。项目重点是把大模型能力工程化成一个可长期使用、可恢复、可扩展、可控的终端开发工具。

## 16. 高频追问速查

**Q: tool call 和普通函数调用有什么区别？**

A: tool call 是模型输出的结构化意图，程序解析后再执行真实函数。模型不能直接执行代码。

**Q: 为什么工具参数要有 JSON schema？**

A: schema 告诉模型参数结构，也方便服务端校验和转换。

**Q: 为什么 tool result 要带 tool_call_id？**

A: OpenAI 规范要求用它关联某次 tool call，否则多工具并发或连续调用时无法对应。

**Q: provider usage 为什么重要？**

A: 它是上下文 token accounting 的事实来源，比本地估算更准确。

**Q: snip 和 compact 区别？**

A: snip 是确定性裁剪，不调用模型；compact 是模型生成摘要。snip 更稳定，compact 信息保留更好。

**Q: context collapse 为什么不直接删除 transcript？**

A: 删除会破坏恢复和审计。collapse 只是模型可见投影，真实会话仍然保留。

**Q: MCP 接入最大难点是什么？**

A: 传输协议差异、server 生命周期、动态工具包装、错误恢复和 resources/prompts 的语义映射。

**Q: 这个项目如何体现后端能力？**

A: 协议设计、状态管理、权限控制、错误恢复、长上下文资源治理、动态插件接入、测试覆盖，都是后端工程能力。
