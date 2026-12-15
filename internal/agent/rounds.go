package agent

import (
	"context"
	"time"

	"github.com/danmcfan/beebop-core/internal/contracts"
)

// ModelRound is what one model request of a turn reported.
type ModelRound struct {
	// FirstToken is the time from sending the request to its first text or
	// tool call (the client delivers a tool call whole, at its end).
	FirstToken time.Duration
	// Usage is the request's usage report, with the provider that served
	// it, or nil when none came.
	Usage *contracts.Usage
}

type roundObserverKey struct{}

// WithRoundObserver returns ctx under which a turn passes each model round
// it finished to f, in order. f runs on the turn's goroutine.
func WithRoundObserver(ctx context.Context, f func(ModelRound)) context.Context {
	return context.WithValue(ctx, roundObserverKey{}, f)
}

func reportRound(ctx context.Context, r ModelRound) {
	if f, _ := ctx.Value(roundObserverKey{}).(func(ModelRound)); f != nil {
		f(r)
	}
}
