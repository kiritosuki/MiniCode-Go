package agent

// ProviderUsage 保存模型供应商返回的 token 用量。
// Go 版沿用 TS 版的设计：如果 provider 返回 usage，就把它作为上下文记账的事实来源。
type ProviderUsage struct {
	InputTokens  int    `json:"inputTokens"`
	OutputTokens int    `json:"outputTokens"`
	TotalTokens  int    `json:"totalTokens"`
	Source       string `json:"source"`
}

// ThinkingBlock 用于保留 Anthropic thinking/redacted_thinking block。
// 当前 Go 版不主动展示 thinking，但会在跨工具调用时原样回传给模型。
type ThinkingBlock map[string]any

// ChatMessage 是 MiniCode 的结构化消息模型。
// 不把 transcript 当作字符串数组，是这个项目最重要的设计点之一。
type ChatMessage struct {
	ID              string          `json:"id,omitempty"`
	Role            string          `json:"role"`
	Content         string          `json:"content,omitempty"`
	Blocks          []ThinkingBlock `json:"blocks,omitempty"`
	ToolUseID       string          `json:"toolUseId,omitempty"`
	ToolName        string          `json:"toolName,omitempty"`
	Input           any             `json:"input,omitempty"`
	IsError         bool            `json:"isError,omitempty"`
	ProviderUsage   *ProviderUsage  `json:"providerUsage,omitempty"`
	UsageStale      bool            `json:"usageStale,omitempty"`
	UsageStaleWhy   string          `json:"usageStaleReason,omitempty"`
	CompressedCount int             `json:"compressedCount,omitempty"`
	RemovedIDs      []string        `json:"removedMessageIds,omitempty"`
	RemovedCount    int             `json:"removedCount,omitempty"`
	TokensFreed     int             `json:"tokensFreed,omitempty"`
	Timestamp       int64           `json:"timestamp,omitempty"`
}

// ToolCall 是模型请求执行工具时的标准结构。
type ToolCall struct {
	ID       string `json:"id"`
	ToolName string `json:"toolName"`
	Input    any    `json:"input"`
}

// StepDiagnostics 保存 provider stop_reason 和 content block 信息，便于空响应恢复。
type StepDiagnostics struct {
	StopReason        string   `json:"stopReason,omitempty"`
	BlockTypes        []string `json:"blockTypes,omitempty"`
	IgnoredBlockTypes []string `json:"ignoredBlockTypes,omitempty"`
}

// AgentStep 是模型的一步输出：要么是 assistant 文本，要么是一批工具调用。
type AgentStep struct {
	Type           string
	Content        string
	Kind           string
	Calls          []ToolCall
	ContentKind    string
	ThinkingBlocks []ThinkingBlock
	Diagnostics    StepDiagnostics
	Usage          *ProviderUsage
}

// ModelAdapter 是模型适配器接口。Anthropic 兼容 API 和 mock model 都实现它。
type ModelAdapter interface {
	Next(messages []ChatMessage) (AgentStep, error)
}
