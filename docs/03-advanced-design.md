# 03. 进阶设计和项目亮点

这一篇是第二阶段内容：MiniCode-Go 相比普通 agent demo 做了哪些增强，为什么这些增强对长期使用很重要。

## 1. 普通 Agent Demo 的问题

很多入门 demo 是这样的：

```text
用户输入 -> 模型 -> 工具 -> 模型 -> 输出
```

短任务可以跑，但长期使用会遇到问题：

- 工具输出太大，挤爆上下文
- 长会话越来越慢
- 模型忘记早期任务目标
- 工具调用和工具结果被压缩时断裂
- 文件修改没有审查，容易误写
- shell 命令危险
- 会话无法恢复
- 外部工具接入困难
- API 报错或空响应后直接失败

MiniCode-Go 的价值就在于把这些问题工程化处理。

## 2. Claude Code / MiniCode 的设计思想

虽然当前 MiniCode-Go 已改为 OpenAI-compatible API，但它继承了 Claude Code / MiniCode 一类 coding agent 的核心设计思想：

- agent loop 是中心，不是 UI
- transcript 必须结构化
- 工具调用和工具结果是一组不可拆的语义单元
- 文件修改必须可审查
- 长上下文不能只靠硬塞，需要压缩和投影
- 大工具结果要从热上下文移出
- session 应该 append-only，避免破坏历史
- 外部能力通过 MCP / skill 扩展，而不是写死在主循环

这些思想和具体模型协议无关。模型协议可以从 Claude 换成 OpenAI，但 agent 工程结构仍然成立。

## 3. 上下文 token accounting

文件：

```text
internal/compact/token.go
```

MiniCode-Go 优先使用 provider usage：

```go
type ProviderUsage struct {
    InputTokens  int
    OutputTokens int
    TotalTokens  int
    Source       string
}
```

如果模型返回 usage，就比本地估算更准。没有 usage 时再估算。

为什么重要：

- 判断什么时候 compact
- 判断什么时候 snip
- 判断上下文是否接近模型窗口
- 避免每次都等 API 报错才处理

## 4. Microcompact

文件：

```text
internal/compact/compact.go
```

microcompact 处理单条过大的工具结果。例如 `read_file` 读取了很长文件，或者 `run_command` 输出很多日志。

思路：

```text
保留 preview + 关键信息
移除大量重复/冗余内容
必要时把完整内容落盘
```

这类似后端日志系统里的“热路径只保留摘要，完整日志放对象存储”。

## 5. Snip Compact

snip 是不调用模型的确定性裁剪。

它会选择安全的中间区间移除，并插入 `snip_boundary`：

```text
[Snipped earlier conversation segment]
A middle portion of the earlier conversation was removed...
```

关键点不是“删除旧消息”，而是“只删除安全区间”。

安全区间要避免破坏：

- assistant tool call
- tool result
- 正在进行的文件修改上下文
- 最近错误诊断
- 最近用户目标

对应源码：

```text
internal/compact/compact.go
```

重点看：

- `buildMessageGroups`
- `Snip`
- `BuildSnipBoundaryText`

## 6. Model Compact

model compact 会调用模型生成结构化摘要，把较早历史压缩成 `context_summary`。

优势：

- 比简单删除更保留语义
- 可以保留任务目标、已做决策、文件状态、测试结果
- 最近上下文仍然保留原文

风险：

- 摘要可能丢信息
- 摘要质量依赖模型
- compact 失败时必须降级，不应破坏 transcript

MiniCode-Go 的策略是：失败时保留原上下文，不让 compact 成为单点故障。

## 7. Context Collapse Projection

文件：

```text
internal/compact/collapse.go
```

collapse 和普通 compact 的区别在于：它更像“模型可见投影”。

真实 transcript 仍然 append-only 保存，但传给模型时，可以把某些历史 span 替换成摘要。

这样做的好处：

- 不破坏原始会话
- 可以多次调整可见上下文
- 恢复时能知道哪些 span 被 collapse
- 降低长会话成本

你可以把它类比成数据库的物化视图：底层数据还在，但查询路径看到的是优化后的投影。

## 8. 大工具结果落盘

文件：

```text
internal/storage/tool_results.go
```

如果工具输出很大，直接塞回模型会很浪费。MiniCode-Go 会：

1. 把完整结果保存到本地文件。
2. 在上下文里只放 preview。
3. 告诉模型完整内容存放位置。

这解决了两个问题：

- 模型还能知道工具确实执行过
- 大内容不会挤占上下文窗口

## 9. Append-only Session

文件：

```text
internal/session/session.go
```

会话不是简单 JSON 数组，而是 JSONL 事件流。

append-only 的设计价值：

- 每次只追加，减少写坏文件概率
- compact/snip 可以作为事件存在
- rename/fork/resume 更自然
- 未来可以做审计和回放

这和后端里的 event sourcing 很像。

## 10. 文件修改前 Review

文件：

```text
internal/tools/review.go
internal/tools/files.go
```

模型不能直接静默改文件。MiniCode-Go 会生成 unified diff 给用户审批。

好处：

- 用户能看到具体改动
- 降低误改风险
- 权限系统可以持久 allow/deny
- 更符合 coding agent 的安全边界

## 11. 命令执行策略

文件：

```text
internal/tools/misc.go
internal/background/background.go
```

`run_command` 不只是 `exec.Command`：

- 有超时
- 有输出限制
- 支持后台任务
- 记录任务状态
- 权限审批
- cwd 处理
- 环境变量隔离

对 coding agent 来说，shell 是最强也是最危险的工具，所以必须加边界。

## 12. MCP 动态工具

文件：

```text
internal/mcp/mcp.go
```

MCP 接入流程：

1. 读取 MCP server 配置。
2. 启动 stdio server 或连接 streamable HTTP server。
3. 执行 JSON-RPC initialize。
4. 获取 tools/list。
5. 把远端 tool 动态包装成本地 `tool.Definition`。
6. 模型请求该工具时，转成 tools/call。
7. 把远端返回内容转成 MiniCode-Go 的 tool result。

MiniCode-Go 还支持：

- resources/list
- resources/read
- prompts/list
- prompts/get
- server crash cleanup
- 多协议解析

这让 agent 能接入外部生态，而不是只能使用内置工具。

## 13. Skills：把流程知识交给模型

文件：

```text
internal/skills/skills.go
```

MCP 更像“可执行能力”，skill 更像“流程知识”。

比如团队有一个发布流程：

```text
1. 检查 changelog
2. 跑 go test ./...
3. 更新版本号
4. 创建 tag
5. 调用内部发布命令
```

你可以写成 `SKILL.md`。模型在需要时加载并遵循。

## 14. 为什么这些优化重要

如果只做简单 tool calling，这个项目很快就能跑。但要长期高可用，需要解决：

- 状态如何保存
- 上下文如何控制
- 外部能力如何扩展
- 文件和命令如何安全执行
- 错误如何恢复
- 大输出如何处理
- 会话如何恢复

MiniCode-Go 的亮点不是某一个算法，而是把这些工程问题组合成一个清晰的本地 coding agent。
