// Package demo wires an offline, fictional conversation into the real agent loop.
// A Session belongs to one user interface. Run its turns one at a time.
package demo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/danmcfan/beebop-core/internal/agent"
	"github.com/danmcfan/beebop-core/internal/contracts"
)

type Session struct {
	Profile Profile
	history transcript
	tools   tools
	loop    *agent.Loop
}

type Call struct {
	Name   string `json:"name"`
	Args   string `json:"args"`
	Result string `json:"result"`
}

type Turn struct {
	Plan      *Plan      `json:"plan"`
	Profile   Profile    `json:"profile"`
	Reply     string     `json:"reply"`
	Calls     []Call     `json:"calls"`
	Rounds    int        `json:"rounds"`
	Reminders []Reminder `json:"reminders"`
}

func New() *Session {
	s := &Session{
		Profile: Profile{Name: "Paul Atreides", Alias: "Muad’Dib", Transport: "ornithopter", Prep: 10},
		tools:   tools{next: event{Title: "Council with Stilgar", Place: "Sietch Tabr", Start: 18*60 + 30}, reminders: []Reminder{}},
	}
	s.tools.profile = &s.Profile
	s.loop = agent.NewLoop(model{}, &s.history, &s.tools, agent.Config{Model: "offline-rules"})
	return s
}

// Ask exposes the executed calls, including their actual arguments and outputs.
// The UI never needs to infer what happened from the text of the response.
func (s *Session) Ask(ctx context.Context, question string) (Turn, error) {
	profile, err := encode(s.Profile)
	if err != nil {
		return Turn{}, err
	}
	input := contracts.TurnInput{
		SessionKey: "demo", UserText: question, Instructions: profile,
		BeforeGate: func(name string) bool { return name == "forecast" },
		Gate:       func(ctx context.Context) error { return ctx.Err() },
	}
	if intent(question) == "forecast" {
		payload, err := encode(forecastFor(question))
		if err != nil {
			return Turn{}, err
		}
		input.Prefetch = []contracts.ToolCall{{Name: "forecast", Arguments: payload}}
	}
	turn := Turn{Calls: []Call{}}
	ctx = agent.WithRoundObserver(ctx, func(agent.ModelRound) { turn.Rounds++ })
	events, err := s.loop.HandleTurn(ctx, input)
	if err != nil {
		return Turn{}, err
	}
	for e := range events {
		switch e.Type {
		case contracts.TurnEventTypeError:
			return Turn{}, fmt.Errorf("demo turn: %s", e.Error)
		case contracts.TurnEventTypeDone:
			turn.Reply = e.Message
		}
	}
	if turn.Reply == "" {
		return Turn{}, fmt.Errorf("turn ended without a reply")
	}
	byID := map[string]int{}
	for _, msg := range s.history.latest {
		for _, call := range msg.ToolCalls {
			byID[call.ID] = len(turn.Calls)
			turn.Calls = append(turn.Calls, Call{Name: call.Name, Args: call.Arguments})
		}
		if msg.Role == "tool" {
			idx, ok := byID[msg.ToolCallID]
			if !ok {
				return Turn{}, fmt.Errorf("unmatched tool result %q", msg.ToolCallID)
			}
			turn.Calls[idx].Result = msg.Content
		}
	}
	turn.Profile = s.Profile
	// The dial and "Remind me then" must agree even when a trip ages
	// out of the conversation or a new preference invalidates it.
	_, ride, err := recentTrip(s.history.recent)
	if err != nil {
		return Turn{}, err
	}
	if ride.By != "" {
		turn.Plan = ride.plan(s.Profile.Prep)
	}
	turn.Reminders = slices.Clone(s.tools.reminders)
	return turn, nil
}

// Bound the context to the last 20 messages. There is no disk-backed store.
type transcript struct {
	recent, latest []contracts.ChatMessage
}

func (h *transcript) Load(_ string, limit int) ([]contracts.ChatMessage, error) {
	return h.recent[max(0, len(h.recent)-limit):], nil
}

func (h *transcript) Append(_ string, msgs ...contracts.ChatMessage) error {
	h.latest = msgs
	h.recent = append(h.recent, msgs...)
	if len(h.recent) > 20 {
		h.recent = slices.Clone(h.recent[len(h.recent)-20:])
	}
	return nil
}

func (t Turn) String() string {
	var trace strings.Builder
	for _, c := range t.Calls {
		fmt.Fprintf(&trace, "  %s(%s) → %s\n", c.Name, c.Args, c.Result)
	}
	return trace.String() + "BeeBop: " + t.Reply
}
