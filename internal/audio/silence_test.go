package audio

import (
	"math"
	"testing"
	"time"
)

func TestNewSilenceEndpointerValidation(t *testing.T) {
	_, err := NewSilenceEndpointer(SilenceEndpointConfig{})
	if err == nil {
		t.Fatal("expected validation error for empty config")
	}
}

func TestSilenceEndpointerStopsAfterSpeechThenSilence(t *testing.T) {
	endpointer, err := NewSilenceEndpointer(SilenceEndpointConfig{
		FrameDuration:         20 * time.Millisecond,
		MinDuration:           200 * time.Millisecond,
		SilenceDuration:       100 * time.Millisecond,
		NoiseFloorMarginDB:    10,
		InitialNoiseFloorDBFS: -55,
	})
	if err != nil {
		t.Fatalf("new endpointer: %v", err)
	}

	stop := false
	for range 5 { // 100ms ambient noise
		stop = endpointer.ObserveFrameDBFS(-60)
	}
	for range 10 { // 200ms speech
		stop = endpointer.ObserveFrameDBFS(-30)
	}
	if stop {
		t.Fatal("unexpected early stop before silence window")
	}
	for range 5 { // 100ms trailing silence
		stop = endpointer.ObserveFrameDBFS(-58)
	}
	if !stop {
		t.Fatal("expected stop after silence window")
	}
}

func TestSilenceEndpointerNoSpeechDoesNotStop(t *testing.T) {
	endpointer, err := NewSilenceEndpointer(SilenceEndpointConfig{
		FrameDuration:         20 * time.Millisecond,
		MinDuration:           400 * time.Millisecond,
		SilenceDuration:       200 * time.Millisecond,
		NoiseFloorMarginDB:    10,
		InitialNoiseFloorDBFS: -55,
	})
	if err != nil {
		t.Fatalf("new endpointer: %v", err)
	}

	for range 40 {
		if endpointer.ObserveFrameDBFS(-60) {
			t.Fatal("unexpected stop while never crossing speech threshold")
		}
	}
	if endpointer.SpeechStarted() {
		t.Fatal("speech should not be marked as started")
	}
}

func TestRMSDBFSBounds(t *testing.T) {
	if got := RMSDBFS(nil); got != -96 {
		t.Fatalf("unexpected empty dbfs: %f", got)
	}
	got := RMSDBFS([]int16{32767, -32768, 32767, -32768})
	if got > 0 || got < -1 {
		t.Fatalf("expected near full-scale dbfs, got %f", got)
	}
	quiet := RMSDBFS([]int16{100, -100, 100, -100})
	if !(quiet < -40 && quiet > -96) {
		t.Fatalf("unexpected quiet dbfs: %f", quiet)
	}
	if math.IsNaN(quiet) {
		t.Fatal("quiet dbfs should not be NaN")
	}
}

func TestSilenceEndpointerSpeechStartFramesIgnoresClicks(t *testing.T) {
	endpointer, err := NewSilenceEndpointer(SilenceEndpointConfig{
		FrameDuration:         20 * time.Millisecond,
		MinDuration:           20 * time.Millisecond,
		SilenceDuration:       100 * time.Millisecond,
		NoiseFloorMarginDB:    10,
		InitialNoiseFloorDBFS: -40,
		SpeechStartFrames:     3,
	})
	if err != nil {
		t.Fatalf("new endpointer: %v", err)
	}
	// Two loud frames (a click) must not start speech.
	endpointer.ObserveFrameDBFS(-10)
	endpointer.ObserveFrameDBFS(-10)
	endpointer.ObserveFrameDBFS(-45)
	if endpointer.SpeechStarted() {
		t.Fatal("click of 2 frames started speech")
	}
	for range 3 {
		endpointer.ObserveFrameDBFS(-10)
	}
	if !endpointer.SpeechStarted() {
		t.Fatal("3 loud frames did not start speech")
	}
}
