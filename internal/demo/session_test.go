package demo

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func ask(t *testing.T, s *Session, q string, want ...string) Turn {
	t.Helper()
	turn, err := s.Ask(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range turn.Calls {
		names = append(names, c.Name)
		if !json.Valid([]byte(c.Args)) || c.Result == "" {
			t.Fatalf("incomplete trace: %+v", c)
		}
	}
	if !slices.Equal(names, want) {
		t.Fatalf("%q calls %v, want %v", q, names, want)
	}
	return turn
}

func TestFollowUpUsesLatestRouteAndRemindersStayInSession(t *testing.T) {
	s := New()
	ask(t, s, "What’s next?", "next_event")
	ornithopter := ask(t, s, "When should I leave?", "travel_time")
	if !strings.Contains(ornithopter.Reply, "6:02 PM") || ornithopter.Rounds != 2 {
		t.Fatal(ornithopter)
	}
	sandworm := ask(t, s, "What if I ride a sandworm?", "travel_time")
	if !strings.Contains(sandworm.Reply, "5:48 PM") || !strings.Contains(sandworm.Calls[0].Args, `"by":"sandworm"`) {
		t.Fatal(sandworm)
	}
	want := []Reminder{{At: "5:48 PM", Text: "Leave for Sietch Tabr by sandworm"}}
	for range 2 {
		saved := ask(t, s, "Remind me then.", "add_reminder")
		if !slices.Equal(saved.Reminders, want) {
			t.Fatal(saved)
		}
	}
	list := ask(t, s, "Show reminders", "list_reminders")
	if !strings.Contains(list.Reply, "5:48 PM") || strings.Contains(list.Reply, "6:02 PM") {
		t.Fatal(list)
	}
	other := ask(t, New(), "Show reminders", "list_reminders")
	if len(other.Reminders) != 0 || !strings.Contains(other.Reply, "No reminders") {
		t.Fatal(other)
	}
}

func TestProfileAndCalendarActuallyDriveTheAnswer(t *testing.T) {
	s := New()
	s.Profile = Profile{Name: "Chani", Alias: "Sihaya", Transport: "sandworm", Prep: 20}
	s.tools.next = event{Title: "Dawn watch", Place: "Arrakeen", Start: 12*60 + 10}
	about := ask(t, s, "What do you know about me?")
	if !strings.Contains(about.Reply, "Chani") || !strings.Contains(about.Reply, "20 minutes") {
		t.Fatal(about)
	}
	trip := ask(t, s, "When should I leave?", "next_event", "travel_time")
	if trip.Rounds != 3 || !strings.Contains(trip.Reply, "11:18 AM") || !strings.Contains(trip.Reply, "Arrakeen") {
		t.Fatal(trip)
	}
	walk := ask(t, s, "What if I walk?", "travel_time")
	if !strings.Contains(walk.Reply, "10:35 AM") || !strings.Contains(walk.Reply, "on foot") {
		t.Fatal(walk)
	}
	for _, m := range s.history.recent {
		if m.Role == "system" {
			t.Fatal("profile saved to history")
		}
	}
}

func TestNoAccidentalWrites(t *testing.T) {
	s := New()
	ask(t, s, "Remind me then")
	ask(t, s, "When should I leave?", "next_event", "travel_time")
	ask(t, s, "Don't remind me then")
	ask(t, s, "Remind me at 9 AM")
	ask(t, s, "What’s next?", "next_event")
	ask(t, s, "Remind me then")
	ask(t, s, "What if I fly?", "travel_time")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Ask(ctx, "Remind me then"); err == nil {
		t.Fatal("cancelled turn succeeded")
	}
	if len(s.tools.reminders) != 0 {
		t.Fatal(s.tools.reminders)
	}
}

func TestBoundedHistoryAndForecastPrefetch(t *testing.T) {
	s := New()
	ask(t, s, "When should I leave?", "next_event", "travel_time")
	for range 12 {
		x := ask(t, s, "What's the weather on Caladan?", "forecast")
		if x.Rounds != 1 || x.Reply != "Sunny, 68 degrees." {
			t.Fatal(x)
		}
	}
	if len(s.history.recent) > 20 {
		t.Fatal("history grew without bound")
	}
	if stale := ask(t, s, "Remind me then"); stale.Plan != nil {
		t.Fatal("a forgotten trip is still on the dial")
	}
	ask(t, s, "When should I leave?", "next_event", "travel_time")
}

func TestUnknownInputsNeverReachOutsideTheDemo(t *testing.T) {
	s := New()
	turn := ask(t, s, "Order a pizza")
	if turn.Reply != Help {
		t.Fatal(turn)
	}
	for _, input := range []struct{ name, args string }{
		{"web_search", "{}"}, {"travel_time", "no JSON"},
		{"travel_time", `{"to":"Other","by":"ornithopter"}`},
		{"add_reminder", `{"text":"missing time"}`},
	} {
		if _, err := s.tools.Execute(t.Context(), input.name, input.args); err == nil {
			t.Errorf("accepted %+v", input)
		}
	}
}

func TestToolsAreDiscoveredFromTheRegistry(t *testing.T) {
	s := New()
	tour := ask(t, s, "What tools can you use?")
	for _, name := range []string{"next_event", "travel_time", "forecast", "add_reminder", "list_reminders", "check_pack", "remember_prep"} {
		if !strings.Contains(tour.Reply, name) {
			t.Errorf("missing %q", name)
		}
	}
}

func TestReminderStillWorksAcrossHistoryBoundary(t *testing.T) {
	s := New()
	ask(t, s, "What's next?", "next_event")
	for range 5 {
		ask(t, s, "What if I walk?", "travel_time")
	}
	// The calendar lookup is now outside the last 20 messages.
	saved := ask(t, s, "Remind me then", "add_reminder")
	if len(saved.Reminders) != 1 || saved.Reminders[0].At != "5:05 PM" {
		t.Fatal(saved)
	}
}

func TestStillsuitMemoryChangesThePlanUntilReset(t *testing.T) {
	s := New()
	ask(t, s, "When should I leave?", "next_event", "travel_time")
	for _, q := range []string{"Remember I need 90 minutes", "Don't remember I need 18 minutes", "Remember my password"} {
		ask(t, s, q)
		if s.Profile.Prep != 10 {
			t.Fatalf("%q changed the profile", q)
		}
	}
	updated := ask(t, s, "Remember I need 20 minutes for my stillsuit", "remember_prep")
	if updated.Profile.Prep != 20 {
		t.Fatal(updated)
	}
	ask(t, s, "Remind me then")
	next := ask(t, s, "When should I leave?", "next_event", "travel_time")
	if !strings.Contains(next.Reply, "5:52 PM") {
		t.Fatal(next)
	}
	ride := ask(t, s, "What if I ride a sandworm?", "travel_time")
	if !strings.Contains(ride.Reply, "5:38 PM") {
		t.Fatal(ride)
	}
	saved := ask(t, s, "Remind me then.", "add_reminder")
	if saved.Reminders[0].At != "5:38 PM" || New().Profile.Prep != 10 {
		t.Fatal(saved)
	}
}

func TestArrakis(t *testing.T) {
	s := New()
	for _, tc := range []struct {
		q, want string
		calls   []string
	}{
		{"Who am I?", "Muad’Dib", nil},
		{"Who are you?", "Mentat", nil},
		{"Are you a thinking machine?", "Butlerian Jihad", nil},
		{"What’s in the box?", "Reverend Mother", nil},
		{"What's in my pack?", "spice coffee", []string{"check_pack"}},
		{"Forecast", "Arrakeen", []string{"forecast"}},
		{"Forecast on Caladan", "68 degrees", []string{"forecast"}},
	} {
		turn := ask(t, s, tc.q, tc.calls...)
		if !strings.Contains(turn.Reply, tc.want) {
			t.Fatal(turn)
		}
	}
}

func TestDepartureTracksTheConversation(t *testing.T) {
	s := New()
	flight := ask(t, s, "When should I leave?", "next_event", "travel_time")
	if flight.Plan == nil || flight.Plan.Leave != 18*60+2 || flight.Plan.By != "ornithopter" {
		t.Fatal(flight)
	}
	worm := ask(t, s, "What if I ride a sandworm?", "travel_time")
	if worm.Plan == nil || worm.Plan.Leave != 17*60+48 || worm.Plan.Travel != 32 || !strings.Contains(worm.Reply, clock(worm.Plan.Leave)) {
		t.Fatal(worm)
	}
	if pack := ask(t, s, "What's in my pack?", "check_pack"); pack.Plan == nil || *pack.Plan != *worm.Plan {
		t.Fatal(pack)
	}
	if changed := ask(t, s, "Remember I need 20 minutes", "remember_prep"); changed.Plan != nil {
		t.Fatal("display retained a stale departure")
	}
	walk := ask(t, s, "What if I walk?", "next_event", "travel_time")
	if walk.Plan == nil || walk.Plan.Leave != 16*60+55 {
		t.Fatal(walk)
	}
	saved := ask(t, s, "Remind me then", "add_reminder")
	if len(saved.Reminders) != 1 || saved.Reminders[0].At != clock(walk.Plan.Leave) {
		t.Fatal(saved)
	}
	if next := ask(t, s, "What's next?", "next_event"); next.Plan != nil {
		t.Fatal("new appointment retained previous route")
	}
}

func TestTypedStillsuitButtonLabel(t *testing.T) {
	s := New()
	for _, q := range []string{"Don't allow 20 min for my stillsuit", "Allow 20 min", "Allow 0 min for my stillsuit"} {
		ask(t, s, q)
	}
	if s.Profile.Prep != 10 {
		t.Fatal("unrelated text changed the profile")
	}
	ask(t, s, "Allow 20 min for my stillsuit", "remember_prep")
	ride := ask(t, s, "Ride a sandworm", "next_event", "travel_time")
	if ride.Plan == nil || clock(ride.Plan.Leave) != "5:38 PM" {
		t.Fatal(ride)
	}
}
