# BeeBop Core

BeeBop is a voice assistant that runs on a Raspberry Pi. Core lets you try its Go conversation loop on your own machine, inspect every tool call and change what the assistant remembers.

**[Download the offline demo](https://github.com/danmcfan/beebop-core/releases/download/mentat-v1/beebop.html)** · [Run in a terminal](#run-in-a-terminal) · [Trace a turn](#inside-the-loop) · [Speech detector](#from-sound-to-speech)

Open `beebop.html` in a recent browser. The file includes the Go program compiled to WebAssembly. It runs from disk without a server, API key or internet connection.

[![BeeBop's Mentat demo comparing an ornithopter flight with a sandworm ride and showing the travel_time tool result](docs/demo.png)](https://github.com/danmcfan/beebop-core/releases/download/mentat-v1/beebop.html)

## A Mentat on Arrakis

You’re Paul Atreides. Stilgar expects you at Sietch Tabr at **6:30 PM**. BeeBop, your Mentat, knows you prefer an ornithopter and allow ten minutes to check your stillsuit.

1. **“What if I ride a sandworm?”** The trip takes 32 minutes instead of 18. Your departure moves from **6:02 PM** to **5:48 PM**. Expand **Arguments and result** to see exactly what the travel tool returned.
2. **“Remember I need 20 minutes for my stillsuit.”** The profile changes for this session. Ask about the sandworm again. The new departure is **5:38 PM**.
3. **“Remind me then.”** BeeBop uses the most recent trip to save a note. **“Show reminders”** reads it back. Nothing is scheduled on your device.

Try **“What’s in my pack?”** or ask whether BeeBop is a thinking machine.

This unofficial *Dune* scenario uses an invented schedule, travel times and preferences. The model is a small set of [readable rules](internal/demo/model.go) that recognizes the suggested questions and some variations. The model gets its information through the messages and tools supplied by the loop. An unfamiliar question brings up examples.

## Run in a terminal

With **Go 1.24+** installed, clone the repository and start a conversation.

```sh
git clone https://github.com/danmcfan/beebop-core.git
cd beebop-core
go run . -chat
```

Type `/help` for examples, `/reset` to start over and `/quit` to leave. The terminal prints the arguments and result of each call. The project uses only the Go standard library.

| Command | What it runs |
| --- | --- |
| `go run .` | The speech detector, a prefetched weather report and a guided conversation |
| `go run . -chat` | A fresh session where you choose the questions |
| `go run ./cmd/pack` | [Build the standalone browser file](cmd/pack/main.go) as `beebop.html` in this directory |

## Inside the loop

The [browser](cmd/web/main_js.go) and [terminal](main.go) share a [session](internal/demo/session.go). Each question passes through the same [agent loop](internal/agent/loop.go). The turn inspector shows how much work a follow-up saves.

| Ask | Tools executed | Model rounds |
| --- | --- | ---: |
| “When should I leave?” in a fresh session | `next_event`, then `travel_time` | 3 |
| “What if I walk?” immediately afterward | `travel_time`, using the earlier destination | 2 |
| “What’s the forecast on Caladan?” | `forecast`, prefetched before the first model request | 1 |

The [seven local tools](internal/demo/tools.go) read the calendar, estimate travel, check the pack, look up weather, update a preference, and save or list reminders. A cancelled turn can discard a speculative lookup. Tools that change state wait for the turn to be accepted.

**Privacy.** The demo keeps up to 20 messages of context in memory. The browser shows up to ten exchanges. Reset or close the demo to clear the session. It never opens a microphone or connects to a model provider. The Pi’s hardware drivers, live integrations, personal settings and stored conversations stay outside this repository.

## From sound to speech

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/turn.png">
  <img src="docs/turn.gif" alt="A click is ignored, speech starts at 260 ms and ends at 960 ms, then the scripted Caladan forecast appears.">
</picture>

Run `go run .` to reproduce the first three lines below. Each bar represents 20 ms of simulated audio. The question itself is supplied as text.

```text
260ms speech started
960ms speech ended
Reply: Sunny, 68 degrees.
```

The [detector](internal/audio/silence.go) needs three consecutive loud frames to start speech and eight quiet frames to end it. Try changing `SpeechStartFrames` in [main.go](main.go) from `3` to `1`. The click now starts a turn at 60 ms. The turn still ends at 960 ms because the 140 ms pause after the click falls just short of the 160 ms cutoff. These times describe the input signal. Measuring response latency requires a separate hardware test.

## Tests

```sh
go test ./...
go test -race ./...
go vet ./...
```

- [Conversation tests](internal/demo/session_test.go) change the profile and calendar, follow a trip across turns and check that a new session starts clean.
- [Prefetch tests](internal/agent/loop_prefetch_test.go) exercise failed guesses and retries. [Turn tests](internal/agent/loop_test.go) check cancellation and side effects.
- [Audio tests](internal/audio/silence_test.go) feed in clicks, speech and pauses. [Dialer tests](internal/netdial/stale_race_test.go) simulate slow DNS and race a lookup against the last working address. The browser demo never invokes the TCP dialer.
