package agent

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/danmcfan/beebop-core/internal/contracts"
)

// prefetchRegistry records each call and whether it was marked as a prefetch.
type prefetchRegistry struct {
	mu       sync.Mutex
	results  map[string]string
	calls    []string
	marked   []bool
	failWith error
}

func (r *prefetchRegistry) Definitions() []map[string]any { return nil }

func (r *prefetchRegistry) Execute(ctx context.Context, name, _ string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, name)
	r.marked = append(r.marked, contracts.IsPrefetch(ctx))
	if r.failWith != nil {
		return "", r.failWith
	}
	if out, ok := r.results[name]; ok {
		return out, nil
	}
	return "", errors.New("unknown tool")
}

func newPrefetchLoop(t *testing.T, model *scriptedModelClient, reg *prefetchRegistry) (*Loop, *fakeStore) {
	t.Helper()
	store := &fakeStore{}
	return NewLoop(model, store, reg, Config{Model: "m", MaxTokens: 100, MaxToolIterations: 4}), store
}

func publicOnly(name string) bool { return name == "get_weather" || name == "get_sunset" }

// TestPrefetchAnswersInOneModelCall: prefetched calls go to the first model
// request as the model's own tool round, so the answer needs one model call
// instead of two, and the turn saves them like any tool round.
func TestPrefetchAnswersInOneModelCall(t *testing.T) {
	model := &scriptedModelClient{responses: [][]contracts.StreamEvent{{{Delta: "Sunny, 68."}, {Done: true}}}}
	reg := &prefetchRegistry{results: map[string]string{"get_weather": `{"temp":68}`, "get_sunset": `{"sunset":"6:55 PM"}`}}
	loop, store := newPrefetchLoop(t, model, reg)
	events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "s", UserText: "weather and sunset?", BeforeGate: publicOnly,
		Prefetch: []contracts.ToolCall{{Name: "get_weather", Arguments: `{"when":"tonight"}`}, {Name: "get_sunset"}},
	})
	all := collectTurnEvents(t, events)
	if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeDone || last.Message != "Sunny, 68." {
		t.Fatalf("last event = %+v", last)
	}
	if model.calls != 1 {
		t.Fatalf("model calls = %d, want 1", model.calls)
	}
	if len(reg.calls) != 2 || !reg.marked[0] || !reg.marked[1] {
		t.Fatalf("tool calls = %v marked = %v, want both, marked as prefetch", reg.calls, reg.marked)
	}
	msgs := model.requests[0].Messages
	if len(msgs) < 4 {
		t.Fatalf("first request has %d messages", len(msgs))
	}
	tail := msgs[len(msgs)-4:]
	if tail[0].Role != "user" || tail[1].Role != "assistant" || len(tail[1].ToolCalls) != 2 ||
		tail[2].Role != "tool" || tail[2].Content != `{"temp":68}` || tail[3].Role != "tool" || tail[3].Content != `{"sunset":"6:55 PM"}` {
		t.Fatalf("first request ends %+v, want user, the calls, then both results", tail)
	}
	calls := tail[1].ToolCalls
	if calls[0].ID == "" || calls[0].ID == calls[1].ID || tail[2].ToolCallID != calls[0].ID || tail[3].ToolCallID != calls[1].ID {
		t.Fatalf("call ids %+v do not match results %q %q", calls, tail[2].ToolCallID, tail[3].ToolCallID)
	}
	if calls[0].Arguments != `{"when":"tonight"}` || calls[1].Arguments != "{}" {
		t.Fatalf("arguments = %q, %q", calls[0].Arguments, calls[1].Arguments)
	}
	if len(store.appended) != 5 {
		t.Fatalf("appended %d messages, want user, calls, two results, answer", len(store.appended))
	}
}

// TestPrefetchDoesNotWaitForGate: prefetched public reads run, and the answer
// streams, while a speculative turn's gate is still shut; history waits.
func TestPrefetchDoesNotWaitForGate(t *testing.T) {
	model := &scriptedModelClient{responses: [][]contracts.StreamEvent{{{Delta: "Sunny."}, {Done: true}}}}
	reg := &prefetchRegistry{results: map[string]string{"get_weather": `{"temp":68}`}}
	loop, store := newPrefetchLoop(t, model, reg)
	open := make(chan struct{})
	events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "s", UserText: "weather?", BeforeGate: publicOnly,
		Gate: func(ctx context.Context) error {
			select {
			case <-open:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		Prefetch: []contracts.ToolCall{{Name: "get_weather"}},
	})
	select {
	case ev := <-events:
		if ev.Type != contracts.TurnEventTypeDelta || ev.Delta != "Sunny." {
			t.Fatalf("first event = %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the answer did not stream before commit")
	}
	if len(store.appended) != 0 {
		t.Fatalf("saved %d messages before commit", len(store.appended))
	}
	close(open)
	collectTurnEvents(t, events)
	if len(store.appended) != 4 {
		t.Fatalf("appended %d after commit, want 4", len(store.appended))
	}
}

// TestPrefetchSkipsToolsThatWaitForCommit: a prefetch list holding any tool
// BeforeGate does not allow (private, web or changing) runs nothing at all,
// and neither does a turn with no BeforeGate.
func TestPrefetchSkipsToolsThatWaitForCommit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before func(string) bool
		calls  []contracts.ToolCall
	}{
		{"private tool listed", publicOnly, []contracts.ToolCall{{Name: "get_weather"}, {Name: "save_file"}}},
		{"no BeforeGate", nil, []contracts.ToolCall{{Name: "get_weather"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &scriptedModelClient{responses: [][]contracts.StreamEvent{{{Delta: "Hi."}, {Done: true}}}}
			reg := &prefetchRegistry{results: map[string]string{"get_weather": `{}`, "save_file": `{}`}}
			loop, _ := newPrefetchLoop(t, model, reg)
			events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
				SessionKey: "s", UserText: "hi", BeforeGate: tc.before, Prefetch: tc.calls,
			})
			collectTurnEvents(t, events)
			if len(reg.calls) != 0 {
				t.Fatalf("ran %v before the model asked", reg.calls)
			}
			last := model.requests[0].Messages[len(model.requests[0].Messages)-1]
			if last.Role != "user" {
				t.Fatalf("first request ends with %+v, want the user message", last)
			}
		})
	}
}

// TestPrefetchDroppedWhenACallFails: a failed prefetch (no fresh cache) is
// left out entirely, so the model asks for the tool itself as before.
func TestPrefetchDroppedWhenACallFails(t *testing.T) {
	model := &scriptedModelClient{responses: [][]contracts.StreamEvent{{{Delta: "Hi."}, {Done: true}}}}
	reg := &prefetchRegistry{failWith: errors.New("live data not cached")}
	loop, store := newPrefetchLoop(t, model, reg)
	events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "s", UserText: "weather?", BeforeGate: publicOnly, Prefetch: []contracts.ToolCall{{Name: "get_weather"}},
	})
	collectTurnEvents(t, events)
	msgs := model.requests[0].Messages
	if last := msgs[len(msgs)-1]; last.Role != "user" {
		t.Fatalf("first request ends with %+v, want the user message", last)
	}
	if len(store.appended) != 2 {
		t.Fatalf("appended %d, want the user message and the answer", len(store.appended))
	}
}

// TestPrefetchRetriedWithoutWhenRequestRefused: if the provider refuses the
// first request with prefetched calls in it, the loop asks again without
// them instead of failing the turn.
func TestPrefetchRetriedWithoutWhenRequestRefused(t *testing.T) {
	model := &scriptedModelClient{
		errs:      []error{errors.New("status 400: tool call not recognised")},
		responses: [][]contracts.StreamEvent{nil, {{Delta: "Sunny."}, {Done: true}}},
	}
	reg := &prefetchRegistry{results: map[string]string{"get_weather": `{"temp":68}`}}
	loop, store := newPrefetchLoop(t, model, reg)
	events, _ := loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "s", UserText: "weather?", BeforeGate: publicOnly, Prefetch: []contracts.ToolCall{{Name: "get_weather"}},
	})
	all := collectTurnEvents(t, events)
	if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeDone {
		t.Fatalf("last event = %+v", last)
	}
	if model.calls != 2 {
		t.Fatalf("model calls = %d, want 2", model.calls)
	}
	if n0, n1 := len(model.requests[0].Messages), len(model.requests[1].Messages); n1 != n0-2 {
		t.Fatalf("retry sent %d messages, first request %d: want the prefetch left out", n1, n0)
	}
	if len(store.appended) != 2 {
		t.Fatalf("appended %d, want user and answer only", len(store.appended))
	}

	// A later failure is not retried: the turn fails as before.
	model = &scriptedModelClient{errs: []error{errors.New("down"), errors.New("down")}}
	loop, _ = newPrefetchLoop(t, model, reg)
	events, _ = loop.HandleTurn(context.Background(), contracts.TurnInput{
		SessionKey: "s", UserText: "weather?", BeforeGate: publicOnly, Prefetch: []contracts.ToolCall{{Name: "get_weather"}},
	})
	all = collectTurnEvents(t, events)
	if last := all[len(all)-1]; last.Type != contracts.TurnEventTypeError || model.calls != 2 {
		t.Fatalf("last event = %+v after %d calls, want an error after the one retry", last, model.calls)
	}
}
