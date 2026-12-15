// Package agent runs the conversational turn loop and tool orchestration.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danmcfan/beebop-core/internal/contracts"
)

// ToolRegistry provides tool definitions and execution for model tool calls.
type ToolRegistry interface {
	Definitions() []map[string]any
	Execute(ctx context.Context, name, rawArgs string) (string, error)
}

// turnScoper is a ToolRegistry that guards tool use per turn. The loop asks
// it for a turn before the first tool call, so every call in one turn is
// judged together even when the caller set no turn of its own.
type turnScoper interface {
	EnsureTurn(ctx context.Context) context.Context
}

type Store interface {
	Load(string, int) ([]contracts.ChatMessage, error)
	Append(string, ...contracts.ChatMessage) error
}

type Config struct {
	Model                        string
	MaxToolIterations, MaxTokens int
	Temperature                  float32
	ReasoningEffort              string
	IgnoreProviders              []string
	Logger                       *slog.Logger
}

// Loop orchestrates model streaming, tool execution, and session persistence.
type Loop struct {
	modelClient contracts.ModelClient
	store       Store
	tools       ToolRegistry

	cfgMu  sync.RWMutex
	cfg    Config
	logger *slog.Logger
}

const (
	maxPersistedToolContentRunes      = 8000
	persistedToolOutputTruncatedLabel = "\n...[tool output truncated for session history]"
)

// NewLoop builds a Loop with a default tool iteration limit.
func NewLoop(modelClient contracts.ModelClient, store Store, tools ToolRegistry, cfg Config) *Loop {
	if cfg.MaxToolIterations <= 0 {
		cfg.MaxToolIterations = 8
	}
	return &Loop{
		modelClient: modelClient,
		store:       store,
		tools:       tools,
		cfg:         cfg,
		logger:      cfg.Logger,
	}
}

// NoResponse is the message recorded when the model returned no text.
const NoResponse = "(no response)"

// HandleTurn starts processing a turn and returns a stream of turn events.
func (l *Loop) HandleTurn(ctx context.Context, input contracts.TurnInput) (<-chan contracts.TurnEvent, error) {
	ch := make(chan contracts.TurnEvent, 64)

	go func() {
		defer close(ch)
		l.runTurn(ctx, input, ch)
	}()

	return ch, nil
}

// StartTurn is a convenience wrapper around HandleTurn for direct user text input.
func (l *Loop) StartTurn(ctx context.Context, sessionKey, userText string) (<-chan contracts.TurnEvent, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return l.HandleTurn(ctx, contracts.TurnInput{
		SessionKey: sessionKey,
		UserText:   userText,
		Timestamp:  time.Now(),
	})
}

func (l *Loop) runTurn(ctx context.Context, input contracts.TurnInput, ch chan<- contracts.TurnEvent) {
	if scoper, ok := l.tools.(turnScoper); ok {
		ctx = scoper.EnsureTurn(ctx)
	}
	cfg := l.currentConfig()
	maxToolIterations := cfg.MaxToolIterations

	history, err := l.store.Load(input.SessionKey, 20)
	if err != nil {
		ch <- contracts.TurnEvent{
			Type:  contracts.TurnEventTypeError,
			Error: "failed to load session history: " + err.Error(),
			Done:  true,
		}
		return
	}

	messages := append([]contracts.ChatMessage(nil), history...)
	if input.Instructions != "" {
		messages = append(messages, contracts.ChatMessage{Role: "system", Content: input.Instructions})
	}
	messages = append(messages, contracts.ChatMessage{Role: "user", Content: input.UserText})
	persist := []contracts.ChatMessage{{Role: "user", Content: input.UserText}}
	// prefetched are the turn's prefetched calls and results, sent with the
	// first model call (see TurnInput.Prefetch).
	prefetched := l.prefetch(ctx, input)
	messages = append(messages, prefetched...)
	for _, msg := range prefetched {
		msg.Content = truncateToolContentForPersistence(msg.Content)
		persist = append(persist, msg)
	}

	var (
		finalAssistantMessage string
		usage                 *contracts.Usage
		// streamedTail is the end of the text streamed so far this turn, so
		// text from the next model call can be set apart from it.
		streamedTail string
	)

	for iteration := 0; iteration <= maxToolIterations; iteration++ {
		req := contracts.ChatRequest{
			Model:           cfg.Model,
			Messages:        messages,
			MaxTokens:       cfg.MaxTokens,
			Temperature:     cfg.Temperature,
			ReasoningEffort: cfg.ReasoningEffort,
			IgnoreProviders: cfg.IgnoreProviders,
		}
		if l.tools != nil {
			parallelToolCalls := false
			req.Tools = l.tools.Definitions()
			req.ToolChoice = "auto"
			req.ParallelToolCalls = &parallelToolCalls
		}
		if l.logger != nil {
			l.logger.Info(
				fmt.Sprintf(
					"iteration %d requesting model %s with %d messages and %d tools for session %s",
					iteration,
					cfg.Model,
					len(req.Messages),
					len(req.Tools),
					strings.TrimSpace(input.SessionKey),
				),
			)
		}

		sentAt := time.Now()
		stream, err := l.modelClient.Stream(ctx, req)
		if err != nil && len(prefetched) > 0 && ctx.Err() == nil {
			// A provider that refuses tool calls it did not write would
			// otherwise fail every turn the prefetch helps: ask again
			// without them, as before prefetching.
			if l.logger != nil {
				l.logger.Warn(fmt.Sprintf("model request with prefetched tool results failed for session %s, retrying without them: %v", strings.TrimSpace(input.SessionKey), err))
			}
			messages = messages[:len(messages)-len(prefetched)]
			persist = persist[:len(persist)-len(prefetched)]
			prefetched = nil
			req.Messages = messages
			sentAt = time.Now()
			stream, err = l.modelClient.Stream(ctx, req)
		}
		prefetched = nil // only the first request can be retried
		if err != nil {
			if l.logger != nil {
				l.logger.Warn(
					fmt.Sprintf(
						"iteration %d model request failed for session %s: %v",
						iteration,
						strings.TrimSpace(input.SessionKey),
						err,
					),
				)
			}
			ch <- contracts.TurnEvent{
				Type:  contracts.TurnEventTypeError,
				Error: "model stream failed: " + err.Error(),
				Done:  true,
			}
			return
		}

		var (
			assistantText strings.Builder
			toolCalls     []contracts.ToolCall
			deltaChars    int
			round         ModelRound
		)

		for event := range stream {
			if event.Err != nil {
				if l.logger != nil {
					l.logger.Warn(
						fmt.Sprintf(
							"iteration %d stream error for session %s: %v",
							iteration,
							strings.TrimSpace(input.SessionKey),
							event.Err,
						),
					)
				}
				ch <- contracts.TurnEvent{
					Type:  contracts.TurnEventTypeError,
					Error: "model stream error: " + event.Err.Error(),
					Done:  true,
				}
				return
			}

			if round.FirstToken == 0 && (event.Delta != "" || len(event.ToolCalls) > 0) {
				round.FirstToken = time.Since(sentAt)
			}
			if event.Delta != "" {
				if deltaChars == 0 && iteration > 0 {
					// Text written after a tool round continues what earlier
					// calls streamed; without a break the two run together
					// ("Checking.All clear").
					if sep := iterationSeparator(streamedTail, event.Delta); sep != "" {
						ch <- contracts.TurnEvent{Type: contracts.TurnEventTypeDelta, Delta: sep}
					}
				}
				assistantText.WriteString(event.Delta)
				deltaChars += len([]rune(event.Delta))
				streamedTail = lastRunes(streamedTail+event.Delta, 64)
				ch <- contracts.TurnEvent{
					Type:  contracts.TurnEventTypeDelta,
					Delta: event.Delta,
				}
			}

			if len(event.ToolCalls) > 0 {
				toolCalls = event.ToolCalls
			}

			if event.Usage != nil {
				usage = event.Usage
				round.Usage = event.Usage
			}
		}
		reportRound(ctx, round)
		if deltaChars > 0 {
			// The round's text is complete; say so before any gate below, so
			// a reader can pass on the text it holds back for the next word
			// now, not after the tool round or commit (TTS-1, MODEL-5).
			status := contracts.TurnStatusTextDone
			if len(toolCalls) > 0 {
				status = contracts.TurnStatusRoundTextDone
			}
			ch <- contracts.TurnEvent{Type: contracts.TurnEventTypeStatus, Message: status}
		}
		if l.logger != nil {
			usageSummary := ""
			if usage != nil {
				usageSummary = fmt.Sprintf(", %d total tokens", usage.TotalTokens)
			}
			l.logger.Info(
				fmt.Sprintf(
					"iteration %d model response completed for session %s with %d chars and %d tool calls%s",
					iteration,
					strings.TrimSpace(input.SessionKey),
					deltaChars,
					len(toolCalls),
					usageSummary,
				),
			)
		}

		assistantMessage := strings.TrimSpace(assistantText.String())
		if len(toolCalls) == 0 {
			if assistantMessage == "" {
				assistantMessage = NoResponse
			}
			finalAssistantMessage = assistantMessage
			persist = append(persist, contracts.ChatMessage{
				Role:    "assistant",
				Content: assistantMessage,
			})
			break
		}

		if iteration == maxToolIterations {
			ch <- contracts.TurnEvent{
				Type:  contracts.TurnEventTypeError,
				Error: fmt.Sprintf("max tool iterations reached (%d)", maxToolIterations),
				Done:  true,
			}
			return
		}

		assistantToolCallMessage := contracts.ChatMessage{
			Role:      "assistant",
			Content:   assistantMessage,
			ToolCalls: toolCalls,
		}
		messages = append(messages, assistantToolCallMessage)
		persist = append(persist, assistantToolCallMessage)

		// Read-only tools may run
		// before the gate opens, so an early reply has its answer ready at
		// commit; every other tool waits.
		if !runsBeforeGate(input, toolCalls) && !l.passGate(ctx, input, ch) {
			return
		}
		for _, call := range toolCalls {
			toolResult, execErr := l.executeTool(ctx, call)
			if execErr != nil {
				toolResult = marshalToolError(execErr)
			}

			toolMessage := contracts.ChatMessage{
				Role:       "tool",
				Name:       call.Name,
				ToolCallID: call.ID,
				Content:    toolResult,
			}
			persistToolMessage := toolMessage
			persistToolMessage.Content = truncateToolContentForPersistence(toolMessage.Content)
			messages = append(messages, toolMessage)
			persist = append(persist, persistToolMessage)
		}
	}

	if finalAssistantMessage == "" {
		finalAssistantMessage = NoResponse
	}

	if input.Timestamp.IsZero() {
		input.Timestamp = time.Now()
	}

	if !l.passGate(ctx, input, ch) {
		return
	}
	// The reply already exists (and may already be playing), so a failed
	// write, e.g. on a full disk, only loses history; it must not fail the turn.
	if err := l.store.Append(input.SessionKey, persist...); err != nil && l.logger != nil {
		l.logger.Warn(fmt.Sprintf("failed to persist session %s: %v", strings.TrimSpace(input.SessionKey), err))
	}

	ch <- contracts.TurnEvent{
		Type:    contracts.TurnEventTypeDone,
		Message: finalAssistantMessage,
		Usage:   usage,
		Done:    true,
	}
}

// iterationSeparator returns what goes between text streamed by earlier
// model calls of a turn (ending in prev) and the first text of the next call
// (starting with next): nothing when either side already has a space or
// nothing was streamed, a space after punctuation or a tag, and otherwise a
// sentence break.
func iterationSeparator(prev, next string) string {
	if prev == "" || next == "" {
		return ""
	}
	last, _ := utf8.DecodeLastRuneInString(prev)
	first, _ := utf8.DecodeRuneInString(next)
	if unicode.IsSpace(last) || unicode.IsSpace(first) {
		return ""
	}
	if unicode.IsLetter(last) || unicode.IsDigit(last) {
		return ". "
	}
	return " "
}

// lastRunes returns at most n runes from the end of s.
func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

// passGate waits for input.Gate, if any. It reports false, after sending a
// final error event, when the turn must stop without side effects.
func (l *Loop) passGate(ctx context.Context, input contracts.TurnInput, ch chan<- contracts.TurnEvent) bool {
	if input.Gate == nil {
		return true
	}
	if err := input.Gate(ctx); err != nil {
		ch <- contracts.TurnEvent{
			Type:  contracts.TurnEventTypeError,
			Error: "turn abandoned: " + err.Error(),
			Done:  true,
		}
		return false
	}
	return true
}

// prefetch runs input.Prefetch and returns the messages that put its calls
// and results before the first model call, as if the model had made them:
// one assistant message with the calls, then one tool message per call. It
// runs them only when input.BeforeGate allows every one (read-only public
// data, so they need not wait for the gate, and a turn that is then
// abandoned leaves no trace), and returns nil, dropping them all, when any
// call fails: the model can still call the tool itself.
func (l *Loop) prefetch(ctx context.Context, input contracts.TurnInput) []contracts.ChatMessage {
	if l.tools == nil || len(input.Prefetch) == 0 || input.BeforeGate == nil {
		return nil
	}
	calls := make([]contracts.ToolCall, len(input.Prefetch))
	for i, call := range input.Prefetch {
		if !input.BeforeGate(call.Name) {
			return nil
		}
		if call.ID == "" {
			call.ID = fmt.Sprintf("call_prefetch_%d", i+1)
		}
		if strings.TrimSpace(call.Arguments) == "" {
			call.Arguments = "{}"
		}
		calls[i] = call
	}
	out := []contracts.ChatMessage{{Role: "assistant", ToolCalls: calls}}
	pctx := contracts.WithPrefetch(ctx)
	for _, call := range calls {
		result, err := l.executeTool(pctx, call)
		if err != nil {
			return nil
		}
		out = append(out, contracts.ChatMessage{
			Role:       "tool",
			Name:       call.Name,
			ToolCallID: call.ID,
			Content:    result,
		})
	}
	if l.logger != nil {
		l.logger.Info(fmt.Sprintf("prefetched %d tool calls for session %s", len(calls), strings.TrimSpace(input.SessionKey)))
	}
	return out
}

// runsBeforeGate reports whether every call may run before input.Gate opens.
func runsBeforeGate(input contracts.TurnInput, calls []contracts.ToolCall) bool {
	if input.Gate == nil || input.BeforeGate == nil || len(calls) == 0 {
		return false
	}
	for _, call := range calls {
		if !input.BeforeGate(call.Name) {
			return false
		}
	}
	return true
}

func (l *Loop) executeTool(ctx context.Context, call contracts.ToolCall) (string, error) {
	if l.tools == nil {
		return "", fmt.Errorf("tool registry not configured")
	}
	startedAt := time.Now()
	if l.logger != nil {
		l.logger.Info(fmt.Sprintf("starting tool %s (%s)", call.Name, call.ID))
	}
	result, err := l.tools.Execute(ctx, call.Name, call.Arguments)
	if err != nil {
		if l.logger != nil {
			l.logger.Warn(fmt.Sprintf("tool %s (%s) failed after %s: %v", call.Name, call.ID, time.Since(startedAt).Round(time.Millisecond), err))
		}
		return "", err
	}
	if l.logger != nil {
		l.logger.Info(
			fmt.Sprintf(
				"tool %s (%s) completed in %s with %d result chars",
				call.Name,
				call.ID,
				time.Since(startedAt).Round(time.Millisecond),
				len([]rune(result)),
			),
		)
	}
	return result, nil
}

func marshalToolError(err error) string {
	payload, marshalErr := json.Marshal(map[string]string{
		"error": err.Error(),
	})
	if marshalErr != nil {
		return `{"error":"tool execution failed"}`
	}
	return string(payload)
}

func truncateToolContentForPersistence(content string) string {
	runes := []rune(content)
	if len(runes) <= maxPersistedToolContentRunes {
		return content
	}
	noticeRunes := []rune(persistedToolOutputTruncatedLabel)
	keep := maxPersistedToolContentRunes - len(noticeRunes)
	if keep <= 0 {
		return string(runes[:maxPersistedToolContentRunes])
	}
	return string(runes[:keep]) + persistedToolOutputTruncatedLabel
}

// UpdateRuntimeConfig applies hot-reloadable settings to the running loop.
func (l *Loop) UpdateRuntimeConfig(runtimeCfg Config) {
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()

	if runtimeCfg.Model != "" {
		l.cfg.Model = runtimeCfg.Model
	}
	if runtimeCfg.MaxTokens > 0 {
		l.cfg.MaxTokens = runtimeCfg.MaxTokens
	}
	l.cfg.Temperature = runtimeCfg.Temperature
	if runtimeCfg.MaxToolIterations > 0 {
		l.cfg.MaxToolIterations = runtimeCfg.MaxToolIterations
	}
}

func (l *Loop) currentConfig() Config {
	l.cfgMu.RLock()
	defer l.cfgMu.RUnlock()
	return l.cfg
}
