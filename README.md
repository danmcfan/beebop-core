# BeeBop Core

**[Try BeeBop in your browser](https://beebop.dannyobrien.dev/)** · [Run in a terminal](#run-in-a-terminal) · [Download the offline demo](https://github.com/danmcfan/beebop-core/releases/download/mentat-v2/beebop.html)

BeeBop is a voice assistant that runs on a Raspberry Pi. Core puts its Go conversation loop in your browser. Give it a new preference, ask a follow-up, then open a tool call to see exactly where the answer came from.

[![Open the live demo. BeeBop plans an ornithopter flight to Sietch Tabr and shows the departure, session memory and travel tool.](docs/demo.png)](https://beebop.dannyobrien.dev/)

## A Mentat on Arrakis

You’re Paul Atreides. Stilgar expects you at Sietch Tabr at **6:30 PM**. BeeBop, your Mentat, has already checked the calendar and worked out when to leave by ornithopter.

1. Choose **Ride a sandworm**. The trip takes 32 minutes instead of 18. Your departure moves from **6:02 PM** to **5:48 PM**. Expand `travel_time` to see what changed.
2. Choose **Allow 20 min for my stillsuit**, then **Ride a sandworm** again. The route is the same. Why did the clock move another ten minutes?
3. Choose **Remind me then**, followed by **Show reminders**. The saved note says **5:38 PM**. **Reset session** clears the note and restores the original plan.

Try asking *“What’s in the box?”* or *“Are you a thinking machine?”* if you’re curious about your adviser’s loyalties.

This unofficial *Dune* scenario uses an invented calendar, travel times and profile. A [small rule-based model](internal/demo/model.go) understands the suggested questions and some variations. Everything runs on your device after the page loads. No API key, microphone or sign-in is needed.

## Inside the loop

How does the same question take three model rounds in a fresh session and only two in the browser? The opening **“What’s next?”** has already supplied the appointment.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/tools.png">
  <img src="docs/tools.gif" alt="A fresh departure question needs a calendar lookup, a travel estimate and a reply. Asking about walking reuses the appointment and saves one model round.">
</picture>

The [agent loop](internal/agent/loop.go) sends the question and recent history to the model. Each round produces a tool request or a reply. The loop runs the requested tool and passes its result back. You can reproduce these three cases in a fresh terminal session.

| Question | Work the loop does | Model rounds |
| --- | --- | ---: |
| When should I leave? | Calls `next_event`, then `travel_time`. The flight takes 18 minutes. | 3 |
| What if I walk? | Reuses the appointment and calls `travel_time` for the 75-minute walk. | 2 |
| What’s the forecast on Caladan? | Fetches `forecast` before the first model request. | 1 |

Only the forecast can run speculatively in this demo. A cancelled turn can discard that lookup. Tools that write a preference or reminder wait for the turn to be accepted.

## What BeeBop remembers

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/memory.png">
  <img src="docs/memory.gif" alt="A 32-minute ride and a 20-minute stillsuit check move departure to 5:38 PM. BeeBop saves a reminder, then reset restores the original flight.">
</picture>

The [session](internal/demo/session.go) keeps three kinds of information. Each has a different lifetime.

- **Conversation.** The last 20 messages include tool requests and results. That’s how “then” can refer to a departure you discussed earlier. Once the trip falls out of context, the dial clears.
- **Preferences.** `remember_prep` updates the fictional profile and invalidates the old departure. The next route calculation uses the new value, even if the original request has left the conversation.
- **Reminders.** `add_reminder` saves a specific time and destination. `list_reminders` reads the saved notes back. Changing the route later leaves those notes intact.

The [seven tools](internal/demo/tools.go) operate on local data. The browser shows up to ten exchanges. Reset or reload to start over. No notification is scheduled on your device. The Pi’s live services, hardware drivers, private memories and personal configuration stay outside this repository.

## From sound to speech

The terminal walkthrough starts with a separate experiment. Can the [speech detector](internal/audio/silence.go) tell a short click from a sustained sound? Each bar represents 20 milliseconds of synthetic audio.

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/turn.png">
  <img src="docs/turn.gif" alt="One loud frame is ignored. Three consecutive loud frames start speech at 260 ms. Eight quiet frames end it at 960 ms.">
</picture>

Run `go run .` to reproduce the trace. Once the detector closes the turn, the program supplies a scripted weather question as text.

```text
260ms speech started
960ms speech ended
Reply: Sunny, 68 degrees.
```

Change `SpeechStartFrames` in [main.go](main.go) from `3` to `1`. The click now starts a turn at **60 ms**. It still ends at **960 ms** because the 140 ms pause after the click falls just short of the 160 ms silence threshold. These timestamps measure the input signal. Measuring response latency requires a separate hardware test.

## Run in a terminal

With Go 1.24 or newer installed, run the following commands. The Go code uses only the standard library.

```sh
git clone https://github.com/danmcfan/beebop-core.git
cd beebop-core
go run . -chat
```

Type `/help` for examples, `/reset` for a new session or `/quit` to leave. The terminal prints each tool’s arguments and result. Run `go run .` without flags for the speech experiment and a guided conversation.

### Build the browser demo

```sh
go run ./cmd/pack
```

Open `beebop.html` in a recent browser. The [packer](cmd/pack/main.go) compiles the [browser entry point](cmd/web/main_js.go) to WebAssembly and embeds it with the artwork, fonts and runtime in one file. It works from disk without a server or internet connection. Both the [terminal](main.go) and browser use the same Go session.

The public site serves that file through Cloudflare Workers Static Assets. To deploy your own copy, change the Worker name and custom domain in [wrangler.jsonc](wrangler.jsonc) to ones you control. Run `wrangler deploy` from the repository root with an authenticated Wrangler CLI. The build writes the page and [response headers](deploy/_headers) to `dist/`.

## Tests

```sh
go test ./...
go test -race ./...
go vet ./...
```

- [Session tests](internal/demo/session_test.go) follow routes across turns, change the calendar and check what survives a reset.
- [Prefetch tests](internal/agent/loop_prefetch_test.go) exercise failed guesses and retries. [Turn tests](internal/agent/loop_test.go) cover cancellation and side effects.
- [Audio tests](internal/audio/silence_test.go) feed in clicks, speech and pauses. [Dialer tests](internal/netdial/stale_race_test.go) simulate slow DNS and race a lookup against the last working address. The browser demo never invokes the TCP dialer.
- [Packaging tests](cmd/pack/main_test.go) verify embedded assets and the script hash that the browser checks before starting the demo.

## License

[MIT](LICENSE). The bundled [Jost](cmd/pack/assets/jost-OFL.txt) and [DM Sans](cmd/pack/assets/dm-sans-OFL.txt) fonts use the SIL Open Font License.
