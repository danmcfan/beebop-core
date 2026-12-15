package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danmcfan/beebop-core/internal/contracts"
)

type fakeStore struct {
	loadMessages []contracts.ChatMessage
	loadErr      error
	appendErr    error
	appended     []contracts.ChatMessage
}

func (s *fakeStore) Load(_ string, _ int) ([]contracts.ChatMessage, error) {
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	return append([]contracts.ChatMessage(nil), s.loadMessages...), nil
}

func (s *fakeStore) Append(_ string, msgs ...contracts.ChatMessage) error {
	if s.appendErr != nil {
		return s.appendErr
	}
	s.appended = append(s.appended, msgs...)
	return nil
}

type scriptedModelClient struct {
	mu        sync.Mutex
	calls     int
	responses [][]contracts.StreamEvent
	errs      []error
	requests  []contracts.ChatRequest
}

func (p *scriptedModelClient) Stream(_ context.Context, req contracts.ChatRequest) (<-chan contracts.StreamEvent, error) {
	p.mu.Lock()
	index := p.calls
	p.calls++
	p.requests = append(p.requests, req)
	var events []contracts.StreamEvent
	var err error
	if index < len(p.responses) {
		events = p.responses[index]
	}
	if index < len(p.errs) {
		err = p.errs[index]
	}
	p.mu.Unlock()

	if err != nil {
		return nil, err
	}

	ch := make(chan contracts.StreamEvent, len(events))
	for _, event := range events {
		ch <- event
	}
	close(ch)
	return ch, nil
}

type fakeToolRegistry struct {
	mu         sync.Mutex
	defs       []map[string]any
	resultByID map[string]string
	callNames  []string
}

func (r *fakeToolRegistry) Definitions() []map[string]any {
	return append([]map[string]any(nil), r.defs...)
}

func (r *fakeToolRegistry) Execute(_ context.Context, name, _ string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.callNames = append(r.callNames, name)
	if out, ok := r.resultByID[name]; ok {
		return out, nil
	}
	return "", errors.New("unknown tool")
}

func TestHandleTurnPersistsUserAndAssistant(t *testing.T) {
	modelClient := &scriptedModelClient{
		responses: [][]contracts.StreamEvent{
			{
				{Delta: "Hello from BeeBop"},
				{Usage: &contracts.Usage{PromptTokens: 10, CompletionTokens: 3, TotalTokens: 13}},
				{Done: true},
			},
		},
	}
	store := &fakeStore{}

	loop := NewLoop(modelClient, store, nil, Config{
		Model:     "openrouter/test",
		MaxTokens: 1000,
	})

	events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "session-1",
		UserText:   "hi",
	})
	if err != nil {
		t.Fatalf("handle turn: %v", err)
	}

	all := collectTurnEvents(t, events)
	if len(all) == 0 {
		t.Fatal("expected events, got none")
	}
	last := all[len(all)-1]
	if last.Type != contracts.TurnEventTypeDone {
		t.Fatalf("expected final done event, got %q", last.Type)
	}
	if last.Message != "Hello from BeeBop" {
		t.Fatalf("unexpected final message: %q", last.Message)
	}
	if last.Usage == nil || last.Usage.TotalTokens != 13 {
		t.Fatalf("unexpected usage payload: %+v", last.Usage)
	}

	if len(store.appended) != 2 {
		t.Fatalf("unexpected persisted message count: got %d, want 2", len(store.appended))
	}
	if store.appended[0].Role != "user" || store.appended[0].Content != "hi" {
		t.Fatalf("unexpected first persisted message: %+v", store.appended[0])
	}
	if store.appended[1].Role != "assistant" || store.appended[1].Content != "Hello from BeeBop" {
		t.Fatalf("unexpected second persisted message: %+v", store.appended[1])
	}
}

func TestHandleTurnExecutesToolCalls(t *testing.T) {
	modelClient := &scriptedModelClient{
		responses: [][]contracts.StreamEvent{
			{
				{
					ToolCalls: []contracts.ToolCall{
						{ID: "call-1", Name: "read_file_in_current_directory", Arguments: `{"path":"README.md"}`},
					},
				},
				{Done: true},
			},
			{
				{Delta: "Tool output received"},
				{Done: true},
			},
		},
	}
	store := &fakeStore{}
	tools := &fakeToolRegistry{
		defs: []map[string]any{
			{"type": "function", "function": map[string]any{"name": "read_file_in_current_directory"}},
		},
		resultByID: map[string]string{
			"read_file_in_current_directory": `{"ok":true}`,
		},
	}

	loop := NewLoop(modelClient, store, tools, Config{
		Model:             "openrouter/test",
		MaxTokens:         1000,
		MaxToolIterations: 4,
	})

	events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "session-2",
		UserText:   "summarize readme",
	})
	if err != nil {
		t.Fatalf("handle turn: %v", err)
	}
	all := collectTurnEvents(t, events)
	last := all[len(all)-1]
	if last.Type != contracts.TurnEventTypeDone {
		t.Fatalf("expected final done event, got %q", last.Type)
	}
	if last.Message != "Tool output received" {
		t.Fatalf("unexpected final message: %q", last.Message)
	}

	tools.mu.Lock()
	toolCalls := append([]string(nil), tools.callNames...)
	tools.mu.Unlock()
	if len(toolCalls) != 1 || toolCalls[0] != "read_file_in_current_directory" {
		t.Fatalf("unexpected tool invocations: %+v", toolCalls)
	}

	if modelClient.calls != 2 {
		t.Fatalf("expected model client to be called twice, got %d", modelClient.calls)
	}

	if len(store.appended) != 4 {
		t.Fatalf("unexpected persisted message count: got %d, want 4", len(store.appended))
	}
	if store.appended[1].Role != "assistant" || len(store.appended[1].ToolCalls) != 1 {
		t.Fatalf("expected assistant tool-call message at index 1, got %+v", store.appended[1])
	}
	if store.appended[2].Role != "tool" {
		t.Fatalf("expected tool message at index 2, got %+v", store.appended[2])
	}
	if store.appended[3].Role != "assistant" || store.appended[3].Content != "Tool output received" {
		t.Fatalf("unexpected final assistant message: %+v", store.appended[3])
	}
}

func TestHandleTurnTruncatesPersistedToolOutput(t *testing.T) {
	longToolResult := strings.Repeat("a", maxPersistedToolContentRunes+500)
	modelClient := &scriptedModelClient{
		responses: [][]contracts.StreamEvent{
			{
				{
					ToolCalls: []contracts.ToolCall{
						{ID: "call-1", Name: "web_fetch", Arguments: `{"url":"https://example.com"}`},
					},
				},
				{Done: true},
			},
			{
				{Delta: "done"},
				{Done: true},
			},
		},
	}
	store := &fakeStore{}
	tools := &fakeToolRegistry{
		defs: []map[string]any{
			{"type": "function", "function": map[string]any{"name": "web_fetch"}},
		},
		resultByID: map[string]string{
			"web_fetch": longToolResult,
		},
	}

	loop := NewLoop(modelClient, store, tools, Config{
		Model:             "openrouter/test",
		MaxTokens:         1000,
		MaxToolIterations: 4,
	})

	events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "session-3",
		UserText:   "fetch example.com",
	})
	if err != nil {
		t.Fatalf("handle turn: %v", err)
	}
	_ = collectTurnEvents(t, events)

	if len(store.appended) < 3 {
		t.Fatalf("unexpected persisted message count: got %d, want at least 3", len(store.appended))
	}
	persistedToolMessage := store.appended[2]
	if persistedToolMessage.Role != "tool" {
		t.Fatalf("expected tool message at index 2, got %+v", persistedToolMessage)
	}
	if len([]rune(persistedToolMessage.Content)) != maxPersistedToolContentRunes {
		t.Fatalf(
			"unexpected persisted tool content length: got %d, want %d",
			len([]rune(persistedToolMessage.Content)),
			maxPersistedToolContentRunes,
		)
	}
	if !strings.Contains(persistedToolMessage.Content, persistedToolOutputTruncatedLabel) {
		t.Fatalf("expected persisted tool content to include truncation label")
	}

	if len(modelClient.requests) < 2 {
		t.Fatalf("expected at least two model requests, got %d", len(modelClient.requests))
	}
	foundFullToolMessage := false
	for _, msg := range modelClient.requests[1].Messages {
		if msg.Role == "tool" && msg.ToolCallID == "call-1" && msg.Content == longToolResult {
			foundFullToolMessage = true
			break
		}
	}
	if !foundFullToolMessage {
		t.Fatal("expected second model request to include full tool output")
	}
}

func collectTurnEvents(t *testing.T, ch <-chan contracts.TurnEvent) []contracts.TurnEvent {
	t.Helper()
	var out []contracts.TurnEvent
	timeout := time.After(2 * time.Second)
	for {
		select {
		case event, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, event)
		case <-timeout:
			t.Fatal("timed out waiting for turn events")
		}
	}
}

func TestHandleTurnGateBlocksToolsAndHistoryUntilPassed(t *testing.T) {
	newLoop := func() (*Loop, *fakeStore, *fakeToolRegistry) {
		modelClient := &scriptedModelClient{
			responses: [][]contracts.StreamEvent{
				{{ToolCalls: []contracts.ToolCall{{ID: "c1", Name: "set_volume", Arguments: `{}`}}}, {Done: true}},
				{{Delta: "Done."}, {Done: true}},
			},
		}
		store := &fakeStore{}
		tools := &fakeToolRegistry{
			defs:       []map[string]any{{"type": "function", "function": map[string]any{"name": "set_volume"}}},
			resultByID: map[string]string{"set_volume": `{"ok":true}`},
		}
		loop := NewLoop(modelClient, store, tools, Config{Model: "m", MaxTokens: 100, MaxToolIterations: 4})
		return loop, store, tools
	}

	t.Run("rejected", func(t *testing.T) {
		loop, store, tools := newLoop()
		events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s",
			UserText:   "louder",
			Gate:       func(context.Context) error { return errors.New("speaker kept talking") },
		})
		all := collectTurnEvents(t, events)
		if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeError || !strings.Contains(last.Error, "abandoned") {
			t.Fatalf("last event = %+v", last)
		}
		if len(tools.callNames) != 0 || len(store.appended) != 0 {
			t.Fatalf("side effects ran: tools=%v appended=%d", tools.callNames, len(store.appended))
		}
	})

	t.Run("passed late", func(t *testing.T) {
		loop, store, tools := newLoop()
		open := make(chan struct{})
		entered := make(chan struct{}, 2)
		gateCalls := 0
		events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s",
			UserText:   "louder",
			Gate: func(ctx context.Context) error {
				gateCalls++
				select {
				case entered <- struct{}{}:
				default:
				}
				select {
				case <-open:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			},
		})
		// The turn waits in the gate: anything it ran before the gate has run.
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("the turn never reached the gate")
		}
		tools.mu.Lock()
		early := len(tools.callNames)
		tools.mu.Unlock()
		if early != 0 {
			t.Fatal("tool ran before the gate opened")
		}
		close(open)
		all := collectTurnEvents(t, events)
		if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeDone {
			t.Fatalf("last event = %+v", last)
		}
		if len(tools.callNames) != 1 || len(store.appended) != 4 || gateCalls != 2 {
			t.Fatalf("tools=%v appended=%d gateCalls=%d", tools.callNames, len(store.appended), gateCalls)
		}
	})
}

func TestHandleTurnCompletesWhenSessionAppendFails(t *testing.T) {
	modelClient := &scriptedModelClient{
		responses: [][]contracts.StreamEvent{{{Delta: "Already speaking"}, {Done: true}}},
	}
	store := &fakeStore{appendErr: errors.New("write sessions/x.jsonl: no space left on device")}
	loop := NewLoop(modelClient, store, nil, Config{Model: "m"})

	events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{SessionKey: "s", UserText: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	all := collectTurnEvents(t, events)
	last := all[len(all)-1]
	if last.Type != contracts.TurnEventTypeDone || last.Message != "Already speaking" {
		t.Fatalf("final event = %+v, want done with the reply", last)
	}
	for _, ev := range all {
		if ev.Type == contracts.TurnEventTypeError {
			t.Fatalf("unexpected error event: %+v", ev)
		}
	}
}

func TestHandleTurnRunsBeforeGateToolsEarly(t *testing.T) {
	type rig struct {
		loop  *Loop
		model *scriptedModelClient
		store *fakeStore
		tools *fakeToolRegistry
	}
	call := func(id, name string) contracts.StreamEvent {
		return contracts.StreamEvent{ToolCalls: []contracts.ToolCall{{ID: id, Name: name, Arguments: `{}`}}}
	}
	newRig := func(responses ...[]contracts.StreamEvent) rig {
		model := &scriptedModelClient{responses: responses}
		store := &fakeStore{}
		tools := &fakeToolRegistry{resultByID: map[string]string{"get_weather": `{"temp":68}`, "remember": `{"ok":true}`}}
		loop := NewLoop(model, store, tools, Config{Model: "m", MaxTokens: 100, MaxToolIterations: 4})
		return rig{loop, model, store, tools}
	}
	readOnly := func(name string) bool { return name == "get_weather" }
	gated := func(open <-chan struct{}, entered chan<- struct{}, passed *bool, mu *sync.Mutex) func(context.Context) error {
		return func(ctx context.Context) error {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-open:
				mu.Lock()
				*passed = true
				mu.Unlock()
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	toolNames := func(r rig) []string {
		r.tools.mu.Lock()
		defer r.tools.mu.Unlock()
		return append([]string(nil), r.tools.callNames...)
	}
	// waitGate returns once the turn waits in the gate: whatever the turn
	// runs before the gate has run by then.
	waitGate := func(t *testing.T, entered <-chan struct{}) {
		t.Helper()
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			t.Fatal("the turn never reached the gate")
		}
	}

	t.Run("read-only tool and answer before commit", func(t *testing.T) {
		r := newRig([]contracts.StreamEvent{call("c1", "get_weather"), {Done: true}}, []contracts.StreamEvent{{Delta: "Sunny, 68."}, {Done: true}})
		open := make(chan struct{})
		entered := make(chan struct{}, 2)
		var mu sync.Mutex
		passed := false
		events, _ := r.loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s", UserText: "weather?", Gate: gated(open, entered, &passed, &mu), BeforeGate: readOnly,
		})
		// The answer text streams while the gate is still shut.
		select {
		case ev := <-events:
			if ev.Type != contracts.TurnEventTypeDelta || ev.Delta != "Sunny, 68." {
				t.Fatalf("first event = %+v, want the answer text", ev)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the answer did not stream before commit: the read-only tool waited for the gate")
		}
		if got := toolNames(r); len(got) != 1 || got[0] != "get_weather" {
			t.Fatalf("tools = %v", got)
		}
		mu.Lock()
		early := passed
		mu.Unlock()
		if early || len(r.store.appended) != 0 {
			t.Fatalf("passed=%t appended=%d before commit", early, len(r.store.appended))
		}
		close(open)
		all := collectTurnEvents(t, events)
		if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeDone {
			t.Fatalf("last event = %+v", last)
		}
		if len(r.store.appended) != 4 {
			t.Fatalf("appended = %d, want user, tool call, tool result, answer", len(r.store.appended))
		}
	})

	t.Run("abandoned after a read-only tool saves nothing", func(t *testing.T) {
		r := newRig([]contracts.StreamEvent{call("c1", "get_weather"), {Done: true}}, []contracts.StreamEvent{{Delta: "Sunny."}, {Done: true}})
		events, _ := r.loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s", UserText: "weather?", BeforeGate: readOnly,
			Gate: func(context.Context) error { return errors.New("speaker kept talking") },
		})
		all := collectTurnEvents(t, events)
		if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeError || !strings.Contains(last.Error, "abandoned") {
			t.Fatalf("last event = %+v", last)
		}
		if len(r.store.appended) != 0 {
			t.Fatalf("an abandoned turn saved %d messages", len(r.store.appended))
		}
	})

	t.Run("mutating tool waits even after a read-only one", func(t *testing.T) {
		r := newRig(
			[]contracts.StreamEvent{call("c1", "get_weather"), {Done: true}},
			[]contracts.StreamEvent{call("c2", "remember"), {Done: true}},
			[]contracts.StreamEvent{{Delta: "Saved."}, {Done: true}},
		)
		open := make(chan struct{})
		entered := make(chan struct{}, 2)
		var mu sync.Mutex
		passed := false
		events, _ := r.loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s", UserText: "remember it's sunny", Gate: gated(open, entered, &passed, &mu), BeforeGate: readOnly,
		})
		waitGate(t, entered)
		if got := toolNames(r); len(got) != 1 || got[0] != "get_weather" {
			t.Fatalf("tools before commit = %v, want only get_weather", got)
		}
		close(open)
		collectTurnEvents(t, events)
		if got := toolNames(r); len(got) != 2 || got[1] != "remember" {
			t.Fatalf("tools after commit = %v", got)
		}
	})

	t.Run("mixed calls in one response wait", func(t *testing.T) {
		r := newRig(
			[]contracts.StreamEvent{{ToolCalls: []contracts.ToolCall{{ID: "c1", Name: "get_weather"}, {ID: "c2", Name: "remember"}}}, {Done: true}},
			[]contracts.StreamEvent{{Delta: "Done."}, {Done: true}},
		)
		open := make(chan struct{})
		entered := make(chan struct{}, 2)
		var mu sync.Mutex
		passed := false
		events, _ := r.loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s", UserText: "x", Gate: gated(open, entered, &passed, &mu), BeforeGate: readOnly,
		})
		waitGate(t, entered)
		if got := toolNames(r); len(got) != 0 {
			t.Fatalf("tools ran before commit: %v", got)
		}
		close(open)
		collectTurnEvents(t, events)
		if got := toolNames(r); len(got) != 2 {
			t.Fatalf("tools after commit = %v", got)
		}
	})

	t.Run("no BeforeGate keeps every tool gated", func(t *testing.T) {
		r := newRig([]contracts.StreamEvent{call("c1", "get_weather"), {Done: true}}, []contracts.StreamEvent{{Delta: "Sunny."}, {Done: true}})
		open := make(chan struct{})
		entered := make(chan struct{}, 2)
		var mu sync.Mutex
		passed := false
		events, _ := r.loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "s", UserText: "weather?", Gate: gated(open, entered, &passed, &mu),
		})
		waitGate(t, entered)
		if got := toolNames(r); len(got) != 0 {
			t.Fatalf("tools ran before commit: %v", got)
		}
		close(open)
		collectTurnEvents(t, events)
	})
}

// Text streamed after a tool round must not run into the text streamed
// before it: "Checking.I can't delete it" was spoken as
// one garbled sentence.
func TestHandleTurnSeparatesTextAcrossToolRounds(t *testing.T) {
	for _, tc := range []struct {
		name, before, after, want string
	}{
		{"after a full stop", "Checking.", "All clear.", "Checking. All clear."},
		{"after a word", "Let me check", "It's 54 tonight.", "Let me check. It's 54 tonight."},
		{"after a mark", `<mark name="section:two"/>`, "Done.", `<mark name="section:two"/> Done.`},
		{"space already there", "One moment. ", "Done.", "One moment. Done."},
		{"nothing before", "", "Done.", "Done."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := []contracts.StreamEvent{}
			if tc.before != "" {
				first = append(first, contracts.StreamEvent{Delta: tc.before})
			}
			first = append(first,
				contracts.StreamEvent{ToolCalls: []contracts.ToolCall{{ID: "call-1", Name: "list_jobs", Arguments: `{}`}}},
				contracts.StreamEvent{Done: true})
			modelClient := &scriptedModelClient{responses: [][]contracts.StreamEvent{
				first,
				{{Delta: tc.after[:2]}, {Delta: tc.after[2:]}, {Done: true}},
			}}
			tools := &fakeToolRegistry{
				defs:       []map[string]any{{"type": "function", "function": map[string]any{"name": "list_jobs"}}},
				resultByID: map[string]string{"list_jobs": "no jobs"},
			}
			loop := NewLoop(modelClient, &fakeStore{}, tools, Config{Model: "test", MaxTokens: 100, MaxToolIterations: 4})
			events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{SessionKey: "s", UserText: "check the queue"})
			if err != nil {
				t.Fatal(err)
			}
			var streamed strings.Builder
			var final string
			for _, ev := range collectTurnEvents(t, events) {
				switch ev.Type {
				case contracts.TurnEventTypeDelta:
					streamed.WriteString(ev.Delta)
				case contracts.TurnEventTypeDone:
					final = ev.Message
				case contracts.TurnEventTypeError:
					t.Fatalf("turn error: %s", ev.Error)
				}
			}
			if got := streamed.String(); got != tc.want {
				t.Fatalf("streamed %q, want %q", got, tc.want)
			}
			if final != tc.after {
				t.Fatalf("final message %q, want only the last call's text %q", final, tc.after)
			}
		})
	}
}
