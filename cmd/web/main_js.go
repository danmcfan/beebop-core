// Compile the same session used by the CLI to a standalone browser demo.
package main

import (
	"context"
	"encoding/json"
	"syscall/js"

	"github.com/danmcfan/beebop-core/internal/demo"
)

func main() {
	session := demo.New()
	js.Global().Set("resetBeeBop", js.FuncOf(func(_ js.Value, _ []js.Value) any {
		session = demo.New()
		return nil
	}))
	js.Global().Set("askBeeBop", js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) != 1 {
			return asJSON(map[string]string{"error": "Reset the demo to begin."})
		}
		turn, err := session.Ask(context.Background(), args[0].String())
		if err != nil {
			return asJSON(map[string]string{"error": err.Error()})
		}
		return asJSON(turn)
	}))
	select {}
}

func asJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return `{"error":"Could not encode the demo response."}`
	}
	return string(data)
}
