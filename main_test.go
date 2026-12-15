package main

import (
	"strings"
	"testing"
)

func TestWalkthrough(t *testing.T) {
	var stdout strings.Builder
	if err := run(strings.NewReader(""), &stdout, false); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stdout.String(), "260ms speech started\n960ms speech ended\nReply: Sunny, 68 degrees.\n") {
		t.Fatal(stdout.String())
	}
	for _, phrase := range []string{"next_event(", "travel_time(", "add_reminder(", "list_reminders(", "5:48 PM · Leave for Sietch Tabr by sandworm"} {
		if !strings.Contains(stdout.String(), phrase) {
			t.Errorf("missing %q", phrase)
		}
	}
}

func TestChatReset(t *testing.T) {
	var stdout strings.Builder
	input := "What if I walk?\nRemind me then\n/reset\nShow reminders\n/quit\n"
	if err := run(strings.NewReader(input), &stdout, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "Saved for 5:05 PM") || !strings.Contains(stdout.String(), "No reminders yet") {
		t.Fatal(stdout.String())
	}
}
