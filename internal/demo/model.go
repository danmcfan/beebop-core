package demo

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/danmcfan/beebop-core/internal/contracts"
)

// model has no access to Session. Like any other client, it must ask for
// tool calls and base its replies on the messages the loop sends back.
type model struct{}

const Help = "Try “What’s next?”, “When should I leave?”, “What if I ride a sandworm?”, “Remind me then”, “Show reminders”, “What’s in my pack?”, “Who am I?”, “Forecast” or “Remember I need 20 minutes for my stillsuit”."

// Only explicit, narrowly scoped requests may change the fictional profile.
var prepRequest = regexp.MustCompile(`(?i)^remember (?:that )?i need ([0-9]{1,2}) (?:min|minutes?)(?: (?:for my stillsuit|to check my stillsuit))?[.!]?$`)

var prepShortcut = regexp.MustCompile(`(?i)^allow ([0-9]{1,2}) min for my stillsuit[.!]?$`)

func requestedPrep(text string) (int, bool) {
	text = strings.TrimSpace(text)
	match := prepRequest.FindStringSubmatch(text)
	if match == nil {
		// Also accept the exact label printed on the browser button.
		match = prepShortcut.FindStringSubmatch(text)
	}
	if match == nil {
		return 0, false
	}
	minutes, _ := strconv.Atoi(match[1])
	return minutes, true
}

func forecastFor(q string) weather {
	if strings.Contains(strings.ToLower(q), "caladan") {
		return weather{"Caladan"}
	}
	return weather{"Arrakis"}
}

func intent(text string) string {
	words := strings.ToLower(strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}), " "))
	has := func(options ...string) bool {
		for _, key := range options {
			if strings.Contains(" "+words+" ", " "+key+" ") {
				return true
			}
		}
		return false
	}
	if _, ok := requestedPrep(text); ok {
		return "prepare"
	}
	switch {
	case has("box", "gom jabbar"):
		return "box"
	case has("thinking machine", "butlerian jihad"):
		return "jihad"
	case has("who are you", "mentat"):
		return "mentat"
	case has("pack", "gear", "inventory", "water rings"):
		return "pack"
	case has("tools", "what can you do"):
		return "tools"
	case has("reminders", "my reminder"):
		return "list"
	case words == "remind me then" || words == "remind me" || words == "set a reminder" || words == "save that":
		return "save"
	case has("who am i", "profile", "about me", "my name", "remember about me"):
		return "profile"
	case has("weather", "forecast"):
		return "forecast"
	case has("leave", "depart", "head out", "ornithopter", "thopter", "fly", "sandworm", "worm", "maker", "walk", "foot"):
		return "depart"
	case has("next", "schedule", "calendar", "appointment", "briefing", "plans", "stilgar", "council"):
		return "next"
	}
	return "help"
}

func (model) Stream(ctx context.Context, req contracts.ChatRequest) (<-chan contracts.StreamEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	event, err := decide(req)
	if err != nil {
		return nil, err
	}
	out := make(chan contracts.StreamEvent, 2)
	out <- event
	out <- contracts.StreamEvent{Done: true}
	close(out)
	return out, nil
}

func say(text string, args ...any) (contracts.StreamEvent, error) {
	return contracts.StreamEvent{Delta: fmt.Sprintf(text, args...)}, nil
}

func call(name string, args any) (contracts.StreamEvent, error) {
	payload, err := encode(args)
	if err != nil {
		return contracts.StreamEvent{}, err
	}
	return contracts.StreamEvent{ToolCalls: []contracts.ToolCall{{ID: "demo_" + name, Name: name, Arguments: payload}}}, nil
}

func clock(minutes int) string {
	return time.Date(2000, 1, 1, 0, minutes, 0, 0, time.UTC).Format("3:04 PM")
}

func transport(by string) string {
	if by == "foot" {
		return "on foot"
	}
	return "by " + by
}

func decide(req contracts.ChatRequest) (contracts.StreamEvent, error) {
	messages := req.Messages
	// Instructions precede the current user message. Earlier turns have no
	// system message because the loop deliberately keeps it out of history.
	i := len(messages) - 1
	for i >= 0 && messages[i].Role != "user" {
		i--
	}
	if i < 1 || messages[i-1].Role != "system" {
		return contracts.StreamEvent{}, fmt.Errorf("missing profile or question")
	}
	var p Profile
	if err := json.Unmarshal([]byte(messages[i-1].Content), &p); err != nil {
		return contracts.StreamEvent{}, err
	}
	q := messages[i].Content
	action := intent(q)
	last := messages[len(messages)-1]
	if last.Role == "tool" && strings.HasPrefix(last.Content, `{"error":`) {
		return say("That request is outside the demo. Try another suggestion.")
	}
	switch action {
	case "mentat":
		return say("BeeBop, your Mentat. If the Guild asks, I do the arithmetic in my head.")
	case "jihad":
		return say("A thinking machine? After the Butlerian Jihad? Paul, I’d like to keep my job.")
	case "box":
		return say("The Reverend Mother marked that meeting private. I’ve left the box off your packing list.")
	case "prepare":
		if last.Name == "remember_prep" {
			var prep preference
			if err := json.Unmarshal([]byte(last.Content), &prep); err != nil {
				return contracts.StreamEvent{}, err
			}
			return say("I’ll allow %d minutes for your stillsuit check this session. Ask me when to leave again.", prep.Minutes)
		}
		minutes, _ := requestedPrep(q)
		if minutes < 1 || minutes > 60 {
			return say("Choose between 1 and 60 minutes for your stillsuit check.")
		}
		return call("remember_prep", preference{minutes})
	case "pack":
		if last.Name != "check_pack" {
			return call("check_pack", struct{}{})
		}
		var items []string
		if err := json.Unmarshal([]byte(last.Content), &items); err != nil {
			return contracts.StreamEvent{}, err
		}
		if len(items) == 0 {
			return say("Your pack is empty.")
		}
		if len(items) > 1 {
			items[len(items)-1] = "and " + items[len(items)-1]
		}
		return say("You packed %s. The coffee is for Stilgar.", strings.Join(items, ", "))
	case "tools":
		var lines []string
		for _, schema := range req.Tools {
			fn, ok := schema["function"].(map[string]any)
			if ok {
				lines = append(lines, fmt.Sprintf("%s · %s", fn["name"], fn["description"]))
			}
		}
		return say("%s", strings.Join(lines, "\n"))
	case "forecast":
		if last.Name == "forecast" {
			return say("%s", last.Content)
		}
		return call("forecast", forecastFor(q))
	case "profile":
		return say("You’re %s, known as %s. You usually travel %s and reserve %d minutes to check your stillsuit.", p.Name, p.Alias, transport(p.Transport), p.Prep)
	case "list":
		if last.Name != "list_reminders" {
			return call("list_reminders", struct{}{})
		}
		var notes []Reminder
		if err := json.Unmarshal([]byte(last.Content), &notes); err != nil {
			return contracts.StreamEvent{}, err
		}
		if len(notes) == 0 {
			return say("No reminders yet. Ask when to leave, then say “Remind me then.”")
		}
		lines := make([]string, len(notes))
		for j, n := range notes {
			lines[j] = n.At + " · " + n.Text
		}
		return say("%s", strings.Join(lines, "\n"))
	case "save":
		if last.Name == "add_reminder" {
			var n Reminder
			if err := json.Unmarshal([]byte(last.Content), &n); err != nil {
				return contracts.StreamEvent{}, err
			}
			return say("Saved for %s in this demo. %s.", n.At, n.Text)
		}
	case "next", "depart":
	default:
		return say("%s", Help)
	}
	return planTrip(messages, p, action, q)
}

func recentTrip(messages []contracts.ChatMessage) (event, trip, error) {
	// A travel result only applies to its own appointment. Search back as
	// far as the most recent calendar lookup, even across follow-up turns.
	var appt event
	var ride trip
	for j := len(messages) - 1; j >= 0; j-- {
		m := messages[j]
		if m.Role != "tool" {
			continue
		}
		if m.Name == "remember_prep" && ride.By == "" {
			break
		}
		if m.Name == "travel_time" && ride.By == "" {
			if err := json.Unmarshal([]byte(m.Content), &ride); err != nil {
				return event{}, trip{}, err
			}
		}
		if m.Name == "next_event" {
			if err := json.Unmarshal([]byte(m.Content), &appt); err != nil {
				return event{}, trip{}, err
			}
			break
		}
	}
	return appt, ride, nil
}

func planTrip(messages []contracts.ChatMessage, p Profile, action, question string) (contracts.StreamEvent, error) {
	last := messages[len(messages)-1]
	appt, ride, err := recentTrip(messages)
	if err != nil {
		return contracts.StreamEvent{}, err
	}
	if action == "save" {
		if ride.To == "" || (appt.Place != "" && ride.To != appt.Place) {
			return say("Which departure? Ask me when to leave first.")
		}
		return call("add_reminder", Reminder{At: clock(ride.plan(p.Prep).Leave), Text: "Leave for " + ride.To + " " + transport(ride.By)})
	}
	if (appt.Place == "" && last.Name != "travel_time") || (action == "next" && last.Name != "next_event") {
		return call("next_event", struct{}{})
	}
	if action == "next" {
		return say("%s, your next appointment is at %s. %s, %s.", p.Alias, clock(appt.Start), appt.Title, appt.Place)
	}
	if last.Name != "travel_time" {
		by := p.Transport
		lower := strings.ToLower(question)
		switch {
		case strings.Contains(lower, "worm"), strings.Contains(lower, "maker"):
			by = "sandworm"
		case strings.Contains(lower, "walk"), strings.Contains(lower, "foot"):
			by = "foot"
		case strings.Contains(lower, "thopter"), strings.Contains(lower, "fly"):
			by = "ornithopter"
		}
		return call("travel_time", route{To: appt.Place, By: by})
	}
	return say("Leave at %s. Allow %d minutes %s and %d for a stillsuit check at %s.", clock(ride.plan(p.Prep).Leave), ride.Minutes, transport(ride.By), p.Prep, ride.To)
}
