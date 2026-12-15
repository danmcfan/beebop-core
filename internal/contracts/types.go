// Package contracts defines shared data structures exchanged across runtime boundaries.
package contracts

import (
	"context"
	"time"
)

// ChatMessage is a provider-agnostic chat transcript message.
type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	Name       string     `json:"name,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ToolCall describes a function call requested by the model.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Usage captures token and cost accounting for a model response.
type Usage struct {
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	TotalTokens      int     `json:"total_tokens"`
	CachedTokens     int     `json:"cached_tokens,omitempty"`
	Cost             float64 `json:"cost,omitempty"`
	// Provider is who served the request, when the router says (OpenRouter
	// picks one per request).
	Provider string `json:"provider,omitempty"`
}

// ChatRequest is the normalized request payload sent to a model client.
type ChatRequest struct {
	Model             string
	Messages          []ChatMessage
	Tools             []map[string]any
	ToolChoice        any
	ParallelToolCalls *bool
	MaxTokens         int
	Temperature       float32
	// ReasoningEffort is sent as OpenRouter reasoning.effort when set
	// ("none", "minimal", "low", "medium", "high").
	ReasoningEffort string
	// IgnoreProviders is sent as OpenRouter provider.ignore when set.
	IgnoreProviders []string
	// OnlyProviders is sent as OpenRouter provider.only when set.
	OnlyProviders []string
}

// StreamEvent is one item in a streamed model response.
type StreamEvent struct {
	Delta     string
	ToolCalls []ToolCall
	Usage     *Usage
	Done      bool
	Err       error
}

// ModelClient streams assistant output from a chat model provider.
type ModelClient interface {
	Stream(ctx context.Context, req ChatRequest) (<-chan StreamEvent, error)
}

// TurnInput is the caller-provided input for a single agent turn.
type TurnInput struct {
	SessionKey string
	UserText   string
	// Instructions is a system message sent just before UserText on this
	// turn only; it is never saved to history.
	Instructions string
	Timestamp    time.Time
	// Gate, when set, is called before the turn runs any tool or saves
	// history. It blocks until the turn may have side effects and returns an
	// error to abandon the turn. Voice uses it to start a reply while the
	// speaker might still be talking.
	Gate func(ctx context.Context) error
	// BeforeGate, when set, names the tools that may run before Gate
	// opens: tools that change nothing and read nothing from the web, so
	// a turn that is then abandoned leaves no trace. A model
	// response whose tool calls are all such tools runs them at once;
	// any other call still waits for Gate, and so does saving history.
	BeforeGate func(toolName string) bool
	// Prefetch are tool calls the loop makes before its first model call,
	// as if the model had made them, so a question the calls answer needs
	// one model call instead of two (the second waits on the first to ask
	// for the tool). They run only when BeforeGate allows every one of them
	// (read-only public data), under a context marked WithPrefetch, and are
	// dropped, all of them, if any one fails: the model can still call a
	// tool itself, exactly as without them.
	Prefetch []ToolCall
}

type prefetchKey struct{}

// WithPrefetch marks ctx for a tool call made before the model asked for it
// (TurnInput.Prefetch). The call is only a guess that it will help, so a
// tool that would have to wait on the network should fail at once instead.
func WithPrefetch(ctx context.Context) context.Context {
	return context.WithValue(ctx, prefetchKey{}, true)
}

// IsPrefetch reports whether ctx is marked by WithPrefetch.
func IsPrefetch(ctx context.Context) bool {
	on, _ := ctx.Value(prefetchKey{}).(bool)
	return on
}

// TurnEventType describes the kind of event emitted by the agent loop.
type TurnEventType string

const (
	// TurnEventTypeStatus is a non-terminal progress update.
	TurnEventTypeStatus TurnEventType = "status"
	// TurnEventTypeDelta carries incremental assistant text.
	TurnEventTypeDelta TurnEventType = "delta"
	// TurnEventTypeError is a terminal failure event.
	TurnEventTypeError TurnEventType = "error"
	// TurnEventTypeDone is a terminal success event.
	TurnEventTypeDone TurnEventType = "done"
)

// Messages of TurnEventTypeStatus events.
const (
	// TurnStatusTextDone follows the last text of the reply: no more
	// deltas come, though the turn may still wait for its gate.
	TurnStatusTextDone = "text_done"
	// TurnStatusRoundTextDone follows the text of a model round that ended
	// in tool calls: what came so far is complete, and the next round may
	// say more.
	TurnStatusRoundTextDone = "round_text_done"
)

// TurnEvent is one event emitted while processing a turn.
type TurnEvent struct {
	Type    TurnEventType
	Delta   string
	Message string
	Error   string
	Usage   *Usage
	Done    bool
}
