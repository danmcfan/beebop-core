# BeeBop Core

How does a voice assistant ignore a click, decide you’ve finished speaking and answer in one model call? BeeBop Core makes those decisions easy to replay in Go.

[Run the demo](#run-the-demo) · [Follow a turn](#follow-a-turn) · [Explore the tests](#explore-the-tests)

<picture>
  <source media="(prefers-reduced-motion: reduce)" srcset="docs/turn.png">
  <img src="docs/turn.gif" alt="One click is ignored. Speech starts at 260 ms and ends at 960 ms, then a fixed forecast appears.">
</picture>

*The example runs offline. Each bar represents 20 ms of simulated audio. The animation slows the sequence down so you can follow the detector.*

## Run the demo

All you need is **Go 1.24 or newer**. The example uses only the standard library.

```sh
git clone https://github.com/danmcfan/beebop-core.git
cd beebop-core
go run .
```

```text
260ms speech started
960ms speech ended
Reply: Sunny, 68 degrees.
```

The times come from the input sequence. They tell you where the detector marked the boundaries of speech. Network and device latency are measured separately on real hardware.

## Follow a turn

1. **Ignore the click.** A single loud frame passes through the [speech detector](internal/audio/silence.go). The detector needs three consecutive loud frames to declare speech.
2. **Wait through a pause.** The sustained signal begins at 200 ms. The third frame ends at 260 ms. After the signal stops at 800 ms, eight quiet frames bring the clock to 960 ms.
3. **Answer in one call.** The [demo](main.go) supplies the question “What is the forecast?” and allows the [turn loop](internal/agent/loop.go) to fetch a fixed forecast before calling the scripted model. The model streams the result back. The demo discards the turn.

**Try changing one number.** In [main.go](main.go), change `SpeechStartFrames` from `3` to `1` and run it again. The click now triggers a turn at 60 ms. The end stays at 960 ms because the gap after the click is only 140 ms, just short of the 160 ms cutoff.

## Explore the tests

```sh
go test ./...
go test -race ./...
```

| Question | Where to look |
| --- | --- |
| Can a short sound start a turn? | [Silence and onset tests](internal/audio/silence_test.go) feed in clicks, speech and quiet frames. |
| What if a tool result is unavailable? | [Prefetch tests](internal/agent/loop_prefetch_test.go) check that failed guesses are dropped and the request can proceed. |
| Can a cancelled turn change state? | [Turn tests](internal/agent/loop_test.go) check that actions with side effects wait for confirmation. |
| What if DNS stalls? | [Dialer tests](internal/netdial/stale_race_test.go) race a delayed lookup against the last working address using simulated connections. |

## Where Core fits

BeeBop is a voice assistant that runs on a Raspberry Pi. Core packages three parts of its implementation for independent study. The command above runs the detector and turn loop. The [TCP dialer](internal/netdial/netdial.go) runs separately in tests.

The hardware drivers, live service integrations and device configuration stay outside this project. The demo never opens a microphone, contacts a weather service or saves a conversation.
