// Run a voice turn using synthetic audio and a scripted model.
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/danmcfan/beebop-core/internal/agent"
	"github.com/danmcfan/beebop-core/internal/audio"
	"github.com/danmcfan/beebop-core/internal/contracts"
)

type forecast struct{}

func (forecast) Definitions() []map[string]any { return nil }
func (forecast) Execute(_ context.Context, name, _ string) (string, error) {
	if name != "forecast" {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	return "Sunny, 68 degrees.", nil
}

type model struct{}

func (model) Stream(_ context.Context, req contracts.ChatRequest) (<-chan contracts.StreamEvent, error) {
	last := req.Messages[len(req.Messages)-1]
	if last.Role != "tool" {
		return nil, fmt.Errorf("expected a prefetched forecast")
	}
	events := make(chan contracts.StreamEvent, 2)
	events <- contracts.StreamEvent{Delta: last.Content}
	events <- contracts.StreamEvent{Done: true}
	close(events)
	return events, nil
}

type discard struct{}

func (discard) Load(string, int) ([]contracts.ChatMessage, error) { return nil, nil }
func (discard) Append(string, ...contracts.ChatMessage) error     { return nil }

func main() {
	const frame = 20 * time.Millisecond
	detector, err := audio.NewSilenceEndpointer(audio.SilenceEndpointConfig{
		FrameDuration: frame, MinDuration: 200 * time.Millisecond, SilenceDuration: 160 * time.Millisecond, SpeechStartFrames: 3,
	})
	if err != nil {
		panic(err)
	}
	// A click, a pause, a sustained signal, then silence.
	for i := range 60 {
		level := -60.0
		if i == 2 || (i >= 10 && i < 40) {
			level = -24
		}
		started := detector.SpeechStarted()
		done := detector.ObserveFrameDBFS(level)
		elapsed := time.Duration(i+1) * frame
		if !started && detector.SpeechStarted() {
			fmt.Println(elapsed, "speech started")
		}
		if !done {
			continue
		}
		fmt.Println(elapsed, "speech ended")
		loop := agent.NewLoop(model{}, discard{}, forecast{}, agent.Config{Model: "scripted"})
		events, err := loop.HandleTurn(context.Background(), contracts.TurnInput{
			SessionKey: "demo", UserText: "What is the forecast?",
			BeforeGate: func(tool string) bool { return tool == "forecast" },
			Prefetch:   []contracts.ToolCall{{Name: "forecast"}},
		})
		if err != nil {
			panic(err)
		}
		for e := range events {
			if e.Type == contracts.TurnEventTypeError {
				panic(e.Error)
			}
			if e.Type == contracts.TurnEventTypeDone {
				fmt.Println("Reply:", e.Message)
			}
		}
		return
	}
	panic("no endpoint")
}
