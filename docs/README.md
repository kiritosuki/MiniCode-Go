# MiniCode-Go 学习路线

这组文档面向有后端开发基础、但没有 agent 开发经验的读者。目标不是先把每个边角代码都讲完，而是让你先理解 agent 的核心概念，再回到 MiniCode-Go 源码里看一个真实 coding agent 是怎么组织起来的。

建议按顺序阅读：

1. [01-agent-basics.md](./01-agent-basics.md)
   - 大模型、注意力机制、上下文窗口、微调、RAG、工具调用、MCP、skill 等基础概念。
   - 重点是建立正确心智模型：agent 不是一个神秘框架，而是“模型 + 工具 + 状态 + 控制循环”。

2. [02-minicode-go-architecture.md](./02-minicode-go-architecture.md)
   - MiniCode-Go 的项目结构、主流程、OpenAI-compatible API 适配、工具系统、权限、session、TUI。
   - 搭配关键源码文件讲解，适合第一次通读项目。

3. [03-advanced-design.md](./03-advanced-design.md)
   - 第二阶段内容：上下文压缩、snip、context collapse、长会话、工具结果落盘、MCP、skills、权限等亮点。
   - 这些设计来自 Claude Code / MiniCode 一类 coding agent 的成熟思想，并结合 Go 做了简化实现。

4. [04-interview-guide.md](./04-interview-guide.md)
   - 面试时如何讲这个项目。
   - 高频问题、回答模板、追问方向，包括 MCP 接入流程、工具调用、上下文管理、OpenAI 兼容、生产稳定性。

阅读源码时可以先关注这些文件：

```text
cmd/minicode/main.go              程序入口
internal/agent/types.go           agent 内部消息和模型接口
internal/agent/loop.go            model -> tool -> model 主循环
internal/model/openai.go          OpenAI-compatible Chat Completions 适配器
internal/tool/tool.go             工具协议
internal/tools/registry.go        内置工具注册
internal/config/config.go         配置和模型运行时
internal/compact/compact.go       compact / snip
internal/compact/collapse.go      context collapse
internal/session/session.go       append-only 会话
internal/mcp/mcp.go               MCP 客户端和动态工具
internal/skills/skills.go         SKILL.md 发现和加载
internal/ui/tui.go                Bubble Tea TUI
```

如果你时间有限，先读 `types.go`、`loop.go`、`openai.go`、`tool.go`，这四个文件就能理解一个最小可用 agent 的骨架。

## 快速运行

### 1. 开发模式启动

在项目根目录运行：

```bash
go run ./cmd/minicode
```

第一次没有配置真实模型时，可以先用 mock 模式验证 TUI 和主流程：

```bash
MINI_CODE_MODEL_MODE=mock go run ./cmd/minicode
```

### 2. 初始化 OpenAI / DeepSeek 配置

交互式初始化：

```bash
go run ./cmd/minicode init
```

它会写入：

```text
~/.mini-code/settings.json
```

DeepSeek 示例：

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

OpenAI 示例：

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

也可以临时用环境变量启动：

```bash
OPENAI_BASE_URL=https://api.deepseek.com/v1 \
OPENAI_API_KEY=your-token \
OPENAI_MODEL=deepseek-chat \
go run ./cmd/minicode
```

### 3. 构建和安装

构建本地二进制：

```bash
go build -o bin/minicode ./cmd/minicode
```

安装 launcher 到 `~/.local/bin/minicode`：

```bash
go run ./cmd/minicode install
```

如果你想安装到其它目录：

```bash
MINI_CODE_BIN_DIR=/usr/local/bin go run ./cmd/minicode install
```

### 4. 常用交互命令

进入 TUI 后可以输入普通自然语言任务，例如：

```text
阅读这个项目的模型适配层，解释 OpenAI tool calling 是怎么接入的
```

常用 slash command：

```text
/help                 查看命令
/status               查看模型和配置来源
/model                查看当前模型
/model deepseek-chat  切换并保存模型名
/tools                查看可用工具
/skills               查看 skills
/mcp                  查看 MCP server
/compact              手动压缩上下文
/collapse             查看上下文投影状态
/snip                 确定性裁剪上下文
/tasks                查看后台任务
/exit                 退出
```

本地工具快捷命令：

```text
/ls [path]
/grep <pattern>::[path]
/read <path>
/cmd [cwd::]<command>
```

### 5. MCP 和 Skills

列出 MCP：

```bash
go run ./cmd/minicode mcp list
```

添加 stdio MCP：

```bash
go run ./cmd/minicode mcp add filesystem -- npx -y @modelcontextprotocol/server-filesystem .
```

添加本地 skill：

```bash
go run ./cmd/minicode skills add ./my-skill --name my-skill
```

Skill 文件会被发现于：

```text
~/.mini-code/skills/<name>/SKILL.md
.mini-code/skills/<name>/SKILL.md
```

### 6. 测试和验证

建议使用项目外的 Go cache，避免在受限环境下写默认 cache：

```bash
GOCACHE=/private/tmp/minicode-go-gocache go test ./...
GOCACHE=/private/tmp/minicode-go-gocache go test -race ./...
GOCACHE=/private/tmp/minicode-go-gocache go vet ./...
GOCACHE=/private/tmp/minicode-go-gocache go build -o /private/tmp/minicode-go-build ./cmd/minicode
```
