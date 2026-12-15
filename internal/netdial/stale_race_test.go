package netdial

import (
	"context"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// NET-2 fix 1: a stalled lookup for a host with a last good address no
// longer holds the dial for the whole lookup wait; that address starts
// racing the lookup after staleDelay.

// timedDials wraps d.Dial to record when each connect started.
func timedDials(d *Dialer) func() []time.Time {
	var mu sync.Mutex
	var at []time.Time
	dial := d.Dial
	d.Dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		at = append(at, time.Now())
		mu.Unlock()
		return dial(ctx, network, addr)
	}
	return func() []time.Time {
		mu.Lock()
		defer mu.Unlock()
		return append([]time.Time(nil), at...)
	}
}

func (f *fakeNet) logged(substr string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, l := range f.logs {
		if strings.Contains(l, substr) {
			return true
		}
	}
	return false
}

// answerAfter answers with ips after delay, like a slow DNS server.
func answerAfter(delay time.Duration, ips ...string) func(context.Context) ([]net.IPAddr, error) {
	return func(ctx context.Context) ([]net.IPAddr, error) {
		select {
		case <-time.After(delay):
			return answer(ips...)(ctx)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// A stalled lookup with a remembered address: the address is dialed after
// about staleDelay, not after the lookup wait, and connects.
func TestDialStalledLookupRacesLastGood(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), hang}, up: map[string]bool{"203.0.113.7:443": true}}
	d := f.dialer()
	d.LookupWait = 5 * time.Second
	dials := timedDials(d)
	mustDial(t, d, "voice.example.com:443")

	start := time.Now()
	mustDial(t, d, "voice.example.com:443")
	took := time.Since(start)
	at := dials()
	if len(at) != 2 {
		t.Fatalf("dials = %d, want 2", len(at))
	}
	if began := at[1].Sub(start); began < staleDelay-10*time.Millisecond || began > staleDelay+200*time.Millisecond {
		t.Fatalf("last good address dialed %v after the dial began, want about %v", began, staleDelay)
	}
	if took > time.Second {
		t.Fatalf("dial took %v with the lookup stalled", took)
	}
	if _, dialed := f.counts(); dialed[1] != "203.0.113.7:443" {
		t.Fatalf("dialed = %v", dialed)
	}
	if !f.logged("racing its last good address") {
		t.Fatalf("logs = %v", f.logs)
	}
}

// With nothing remembered, a stalled lookup still waits the lookup wait and
// is retried once, as before.
func TestDialStalledLookupWithoutLastGoodUnchanged(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){hang, answer("203.0.113.7")}, up: map[string]bool{"203.0.113.7:443": true}}
	d := f.dialer()
	d.LookupWait = 300 * time.Millisecond
	start := time.Now()
	mustDial(t, d, "voice.example.com:443")
	if took := time.Since(start); took < d.LookupWait {
		t.Fatalf("dial took %v, want the %v lookup wait first", took, d.LookupWait)
	}
	if lookups, dialed := f.counts(); lookups != 2 || len(dialed) != 1 {
		t.Fatalf("lookups=%d dialed=%v, want a retried lookup and one dial", lookups, dialed)
	}
	if f.logged("racing") {
		t.Fatalf("logs = %v", f.logs)
	}
}

// A lookup that answers within staleDelay is used as before, with no race,
// and its address replaces the remembered one.
func TestDialFastLookupRefreshesLastGood(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), answer("198.51.100.9")},
		up:      map[string]bool{"203.0.113.7:443": true, "198.51.100.9:443": true},
	}
	d := f.dialer()
	mustDial(t, d, "voice.example.com:443")
	mustDial(t, d, "voice.example.com:443")
	if _, dialed := f.counts(); len(dialed) != 2 || dialed[1] != "198.51.100.9:443" {
		t.Fatalf("dialed = %v, want only the new address on the second dial", dialed)
	}
	if got := d.lastGood("voice.example.com"); len(got) != 1 || got[0].IP.String() != "198.51.100.9" {
		t.Fatalf("last good = %v", got)
	}
	if f.logged("racing") {
		t.Fatalf("logs = %v", f.logs)
	}
}

// The remembered address no longer answers and the slow lookup comes in
// during the race: its address connects and is remembered.
func TestDialSlowLookupWinsWhenLastGoodHangs(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), answerAfter(300*time.Millisecond, "198.51.100.9")},
		up:      map[string]bool{"203.0.113.7:443": true, "198.51.100.9:443": true},
		hangs:   map[string]bool{},
	}
	d := f.dialer()
	d.LookupWait = 5 * time.Second
	mustDial(t, d, "voice.example.com:443")
	f.mu.Lock()
	f.hangs["203.0.113.7:443"] = true
	f.mu.Unlock()

	start := time.Now()
	mustDial(t, d, "voice.example.com:443")
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("dial took %v", took)
	}
	if got := d.lastGood("voice.example.com"); len(got) != 1 || got[0].IP.String() != "198.51.100.9" {
		t.Fatalf("last good = %v", got)
	}
	waitFor(t, func() bool { return f.hanging() == 0 }, "the losing dial to stop")
}

// Reviewer's finding on NET-2: while lookups stay slow and the remembered
// address still connects, the race must not pin the host to it; each slow
// lookup's answer still replaces the remembered address once it connects.
func TestSlowLookupStillRefreshesLastGood(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){
			answer("203.0.113.7"),
			answerAfter(150*time.Millisecond, "203.0.113.9"),
			answerAfter(150*time.Millisecond, "203.0.113.9"),
			answerAfter(150*time.Millisecond, "203.0.113.9"),
		},
		up: map[string]bool{"203.0.113.7:443": true, "203.0.113.9:443": true},
	}
	d := f.dialer()
	d.LookupWait = time.Second
	for range 4 {
		mustDial(t, d, "voice.example.com:443")
	}
	if got := d.lastGood("voice.example.com"); len(got) == 0 || got[0].IP.String() != "203.0.113.9" {
		_, dialed := f.counts()
		t.Fatalf("last good = %v (dialed %v), want the lookup's answer", got, dialed)
	}
}

// The remembered address fails and the stalled lookup fails too: the
// lookup is retried once, as before.
func TestDialStalledLookupAndDeadLastGoodRetries(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), hang, answer("198.51.100.9")},
		up:      map[string]bool{"203.0.113.7:443": true, "198.51.100.9:443": true},
	}
	d := f.dialer()
	d.LookupWait = 300 * time.Millisecond
	mustDial(t, d, "voice.example.com:443")
	f.mu.Lock()
	f.up["203.0.113.7:443"] = false
	f.mu.Unlock()
	mustDial(t, d, "voice.example.com:443")
	if lookups, _ := f.counts(); lookups != 3 {
		t.Fatalf("lookups = %d, want the stalled one and one retry", lookups)
	}
	if got := d.lastGood("voice.example.com"); len(got) != 1 || got[0].IP.String() != "198.51.100.9" {
		t.Fatalf("last good = %v", got)
	}
}
