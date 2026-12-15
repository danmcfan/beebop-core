# BeeBop Core

BeeBop is a Raspberry Pi voice assistant. This standalone Go project extracts three pieces of its response pipeline. The example runs offline with generated signal levels, a scripted model and a fixed forecast. It needs only Go 1.24 or newer.

```sh
go run .
go test -race ./...
```

The example feeds the detector a short click, a pause and a sustained signal. A click alone should never start a turn. After the signal ends, the loop fetches a forecast before calling the model, so the response takes one model request.

```text
260ms speech started
960ms speech ended
Reply: Sunny, 68 degrees.
```

These times come from the simulated input clock. They measure the detection thresholds in this example.

## Code tour

- [Speech detection](internal/audio/silence.go) tracks the ambient noise floor, requires consecutive loud frames and waits through brief pauses before ending an utterance. [Tests](internal/audio/silence_test.go) exercise the thresholds.
- [Turn loop](internal/agent/loop.go) streams model output, handles tool calls and defers side effects until a turn is confirmed. [Prefetch tests](internal/agent/loop_prefetch_test.go) cover failed lookups, rejected requests and tools that must wait.
- [TCP dialer](internal/netdial/netdial.go) races slow DNS lookups against the last working addresses. [Race tests](internal/netdial/stale_race_test.go) use injected resolvers and connections. The offline example does no networking.

The demo discards each turn. Hardware drivers, live services and device configuration are outside this repository.
