package demo

import (
	"context"
	"encoding/json"
	"fmt"
)

// This is the entire setting. All times are minutes after midnight on the
// same fictional day. Neither the host clock nor any device data is needed.
type Profile struct {
	Name      string `json:"name"`
	Alias     string `json:"alias"`
	Transport string `json:"transport"`
	Prep      int    `json:"prepMinutes"`
}

type event struct {
	Title string `json:"title"`
	Place string `json:"place"`
	Start int    `json:"startMinutes"`
}

type weather struct {
	Planet string `json:"planet"`
}
type preference struct {
	Minutes int `json:"minutes"`
}

type route struct {
	To string `json:"to"`
	By string `json:"by"`
}

type trip struct {
	route
	Minutes int `json:"minutes"`
	Start   int `json:"startMinutes"`
}

// Plan is the same calculation used by the model, reminders and dial.
// Minutes are measured from midnight on the fictional day.
type Plan struct {
	Leave  int    `json:"leave"`
	Travel int    `json:"travel"`
	By     string `json:"by"`
}

func (r trip) plan(prep int) *Plan {
	return &Plan{Leave: r.Start - r.Minutes - prep, Travel: r.Minutes, By: r.By}
}

type Reminder struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

type tools struct {
	profile   *Profile
	next      event
	reminders []Reminder
}

// Definitions describes the same tool surface a model client would see.
func (*tools) Definitions() []map[string]any {
	return []map[string]any{
		function("next_event", "Look up the next appointment."),
		function("travel_time", "Compare flights, sandworm rides and walks.", "to", "by"),
		function("add_reminder", "Save a departure time in memory.", "at", "text"),
		function("list_reminders", "List this session's departure notes."),
		function("forecast", "Read the forecast for Arrakis or Caladan.", "planet"),
		function("check_pack", "Check your desert gear."),
		function("remember_prep", "Set your stillsuit check time for this session.", "minutes"),
	}
}

func function(name, description string, args ...string) map[string]any {
	props := map[string]any{}
	for _, key := range args {
		props[key] = map[string]string{"type": "string"}
		if key == "minutes" {
			props[key] = map[string]any{"type": "integer", "minimum": 1, "maximum": 60}
		}
	}
	return map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": description,
		"parameters": map[string]any{"type": "object", "properties": props, "required": append([]string{}, args...), "additionalProperties": false},
	}}
}

func (t *tools) Execute(ctx context.Context, name, raw string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch name {
	case "next_event":
		return encode(t.next)
	case "travel_time":
		var r route
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return "", err
		}
		minutes, ok := map[string]int{"ornithopter": 18, "sandworm": 32, "foot": 75}[r.By]
		if r.To != t.next.Place || !ok {
			return "", fmt.Errorf("no demo route for that trip")
		}
		return encode(trip{r, minutes, t.next.Start})
	case "add_reminder":
		var note Reminder
		if err := json.Unmarshal([]byte(raw), &note); err != nil {
			return "", err
		}
		if note.At == "" || note.Text == "" {
			return "", fmt.Errorf("a time and note are required")
		}
		for _, existing := range t.reminders {
			if existing == note {
				return encode(existing)
			}
		}
		t.reminders = append(t.reminders, note)
		return encode(note)
	case "list_reminders":
		return encode(t.reminders)
	case "forecast":
		var w weather
		if err := json.Unmarshal([]byte(raw), &w); err != nil {
			return "", err
		}
		switch w.Planet {
		case "Caladan":
			return "Sunny, 68 degrees.", nil
		case "Arrakis":
			return "Dust over Arrakeen. Clear skies at Sietch Tabr until sunset.", nil
		default:
			return "", fmt.Errorf("no local forecast for that planet")
		}
	case "check_pack":
		return encode([]string{"water rings", "two spare stillsuit filters", "a flask of spice coffee"})
	case "remember_prep":
		var prep preference
		if err := json.Unmarshal([]byte(raw), &prep); err != nil {
			return "", err
		}
		if prep.Minutes < 1 || prep.Minutes > 60 {
			return "", fmt.Errorf("choose 1 to 60 minutes")
		}
		t.profile.Prep = prep.Minutes
		return encode(prep)
	default:
		return "", fmt.Errorf("unknown demo tool %q", name)
	}
}

func encode(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}
