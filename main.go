// Run a synthetic voice turn and a short conversation, or use -chat to drive it.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/danmcfan/beebop-core/internal/audio"
	"github.com/danmcfan/beebop-core/internal/demo"
)

func main() {
	chat := flag.Bool("chat", false, "ask your own questions about the fictional schedule")
	flag.Parse()
	if err := run(os.Stdin, os.Stdout, *chat); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(in io.Reader, out io.Writer, chat bool) error {
	s := demo.New()
	ctx := context.Background()
	if !chat {
		if err := signal(out); err != nil {
			return err
		}
		weather, err := s.Ask(ctx, "What is the forecast on Caladan?")
		if err != nil {
			return err
		}
		fmt.Fprintln(out, "Reply:", weather.Reply)
	}
	fmt.Fprintf(out, "\nBeeBop Core · Mentat on Arrakis · offline mock model\n%s · %s · %s · %d minutes for stillsuit checks\n", s.Profile.Name, s.Profile.Alias, s.Profile.Transport, s.Profile.Prep)
	ask := func(q string) error {
		turn, err := s.Ask(ctx, q)
		if err == nil {
			fmt.Fprintln(out, turn)
		}
		return err
	}
	if !chat {
		for _, q := range []string{"What’s next?", "When should I leave?", "What if I ride a sandworm?", "Remind me then.", "Show reminders.", "What’s in my pack?"} {
			fmt.Fprintf(out, "\n%s: %s\n", s.Profile.Name, q)
			if err := ask(q); err != nil {
				return err
			}
		}
		fmt.Fprintln(out, "\nTry a different route with go run . -chat")
		return nil
	}
	fmt.Fprintln(out, demo.Help)
	fmt.Fprintln(out, "Use /reset to clear the session or /quit to exit. Reminders stay in memory and never send notifications.")
	scanner := bufio.NewScanner(in)
	for {
		fmt.Fprintf(out, "\n%s: ", s.Profile.Name)
		if !scanner.Scan() {
			return scanner.Err()
		}
		q := strings.TrimSpace(scanner.Text())
		switch q {
		case "":
			continue
		case "/reset":
			s = demo.New()
			fmt.Fprintln(out, "Demo reset.")
		case "/quit", "exit", "quit":
			return nil
		case "/help":
			fmt.Fprintln(out, demo.Help)
		default:
			if err := ask(q); err != nil {
				return err
			}
		}
	}
}

func signal(out io.Writer) error {
	const frame = 20 * time.Millisecond
	detector, err := audio.NewSilenceEndpointer(audio.SilenceEndpointConfig{
		FrameDuration: frame, MinDuration: 200 * time.Millisecond, SilenceDuration: 160 * time.Millisecond, SpeechStartFrames: 3,
	})
	if err != nil {
		return err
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
			fmt.Fprintln(out, elapsed, "speech started")
		}
		if !done {
			continue
		}
		fmt.Fprintln(out, elapsed, "speech ended")
		return nil
	}
	return fmt.Errorf("no endpoint")
}
