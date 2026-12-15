package netdial

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeNet answers lookups from a script and accepts connections to the
// addresses in up.
type fakeNet struct {
	mu      sync.Mutex
	lookups int
	answers []func(ctx context.Context) ([]net.IPAddr, error)
	up      map[string]bool
	// hangs lists addresses whose connect never answers (until the dial's
	// context ends), like an IPv6 route that silently drops packets.
	hangs   map[string]bool
	dialed  []string
	logs    []string
	pending int // dials still hanging
}

func (f *fakeNet) lookup(ctx context.Context, _ string) ([]net.IPAddr, error) {
	f.mu.Lock()
	i := f.lookups
	f.lookups++
	f.mu.Unlock()
	if i >= len(f.answers) {
		return nil, &net.DNSError{Err: "no more answers", Name: "x"}
	}
	return f.answers[i](ctx)
}

func (f *fakeNet) dial(ctx context.Context, _, addr string) (net.Conn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dialed = append(f.dialed, addr)
	if f.hangs[addr] {
		f.pending++
		f.mu.Unlock()
		<-ctx.Done()
		f.mu.Lock()
		f.pending--
		return nil, ctx.Err()
	}
	if !f.up[addr] {
		return nil, errors.New("connection refused")
	}
	c, s := net.Pipe()
	_ = s.Close()
	return c, nil
}

func (f *fakeNet) dialer() *Dialer {
	return &Dialer{Lookup: f.lookup, Dial: f.dial, LookupWait: 50 * time.Millisecond, RetryWait: 100 * time.Millisecond,
		Logf: func(format string, args ...any) {
			f.mu.Lock()
			f.logs = append(f.logs, format)
			f.mu.Unlock()
		}}
}

func answer(ips ...string) answerFunc {
	return func(context.Context) ([]net.IPAddr, error) {
		var out []net.IPAddr
		for _, ip := range ips {
			out = append(out, net.IPAddr{IP: net.ParseIP(ip)})
		}
		return out, nil
	}
}

func timeout(context.Context) ([]net.IPAddr, error) {
	return nil, &net.DNSError{Err: "i/o timeout", Name: "voice.example.com", IsTimeout: true}
}

// hang blocks until the lookup's deadline, like a DNS server that never answers.
func hang(ctx context.Context) ([]net.IPAddr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *fakeNet) hanging() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pending
}

func (f *fakeNet) counts() (lookups int, dialed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lookups, append([]string(nil), f.dialed...)
}

func mustDial(t *testing.T, d *Dialer, addr string) {
	t.Helper()
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	_ = c.Close()
}

// RE-T5: a DNS lookup failure after an earlier success still connects.
func TestDialUsesLastGoodAddressWhenLookupFails(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), timeout}, up: map[string]bool{"203.0.113.7:443": true}}
	d := f.dialer()
	mustDial(t, d, "voice.example.com:443")
	mustDial(t, d, "voice.example.com:443")
	lookups, dialed := f.counts()
	if lookups != 2 || len(dialed) != 2 || dialed[1] != "203.0.113.7:443" {
		t.Fatalf("lookups=%d dialed=%v", lookups, dialed)
	}
	if len(f.logs) != 1 || !strings.Contains(f.logs[0], "last good") {
		t.Fatalf("logs = %v", f.logs)
	}
}

// A lookup that hangs costs LookupWait, not the resolver's 5 s.
func TestDialHungLookupFallsBackQuickly(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), hang}, up: map[string]bool{"203.0.113.7:443": true}}
	d := f.dialer()
	mustDial(t, d, "model.example.com:443")
	start := time.Now()
	mustDial(t, d, "model.example.com:443")
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("fallback took %v", took)
	}
}

// With nothing remembered, a failed lookup is retried once.
func TestDialRetriesLookupOnceWithoutLastGood(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){timeout, answer("203.0.113.7")}, up: map[string]bool{"203.0.113.7:443": true}}
	mustDial(t, f.dialer(), "voice.example.com:443")
	if lookups, _ := f.counts(); lookups != 2 {
		t.Fatalf("lookups = %d, want 2", lookups)
	}

	f = &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){timeout, timeout, answer("203.0.113.7")}}
	_, err := f.dialer().DialContext(context.Background(), "tcp", "voice.example.com:443")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !strings.Contains(err.Error(), "dial tcp") {
		t.Fatalf("err = %v, want a dial error wrapping the DNS error", err)
	}
	if lookups, _ := f.counts(); lookups != 2 {
		t.Fatalf("lookups = %d, want exactly one retry", lookups)
	}
}

// Remembered addresses that no longer connect lead to one more lookup, and
// the new addresses replace them.
func TestDialStaleLastGoodLooksUpAgain(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), timeout, answer("198.51.100.9")},
		up:      map[string]bool{"203.0.113.7:443": true, "198.51.100.9:443": true},
	}
	d := f.dialer()
	mustDial(t, d, "voice.example.com:443")
	f.mu.Lock()
	f.up["203.0.113.7:443"] = false
	f.mu.Unlock()
	mustDial(t, d, "voice.example.com:443")
	if got := d.lastGood("voice.example.com"); len(got) != 1 || got[0].IP.String() != "198.51.100.9" {
		t.Fatalf("last good = %v", got)
	}
}

// Addresses are remembered only once one of them connects.
func TestDialRemembersOnlyAddressesThatConnected(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7")}}
	d := f.dialer()
	if _, err := d.DialContext(context.Background(), "tcp", "voice.example.com:443"); err == nil {
		t.Fatal("dial to a refusing address succeeded")
	}
	if got := d.lastGood("voice.example.com"); len(got) != 0 {
		t.Fatalf("remembered %v", got)
	}
}

func TestDialTriesAddressesInOrderAndFiltersFamily(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("2001:db8::1", "203.0.113.7"), answer("2001:db8::1", "203.0.113.7")},
		up:      map[string]bool{"203.0.113.7:443": true},
	}
	d := f.dialer()
	mustDial(t, d, "model.example.com:443")
	if _, dialed := f.counts(); len(dialed) != 2 || dialed[0] != "[2001:db8::1]:443" {
		t.Fatalf("dialed = %v", dialed)
	}
	c, err := d.DialContext(context.Background(), "tcp4", "model.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if _, dialed := f.counts(); dialed[len(dialed)-1] != "203.0.113.7:443" || len(dialed) != 3 {
		t.Fatalf("tcp4 dialed = %v", dialed)
	}
}

func TestDialNumericHostSkipsLookup(t *testing.T) {
	f := &fakeNet{up: map[string]bool{"127.0.0.1:8443": true, "[::1]:8443": true}}
	d := f.dialer()
	mustDial(t, d, "127.0.0.1:8443")
	mustDial(t, d, "[::1]:8443")
	if lookups, _ := f.counts(); lookups != 0 {
		t.Fatalf("lookups = %d", lookups)
	}
}

// A cancelled dial gives up instead of falling back.
func TestDialCancelledDoesNotFallBack(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("203.0.113.7"), hang}, up: map[string]bool{"203.0.113.7:443": true}}
	d := f.dialer()
	d.LookupWait = time.Second
	mustDial(t, d, "voice.example.com:443")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := d.DialContext(ctx, "tcp", "voice.example.com:443"); err == nil {
		t.Fatal("cancelled dial connected")
	}
	if _, dialed := f.counts(); len(dialed) != 1 {
		t.Fatalf("dialed = %v", dialed)
	}
}

// End to end over real TCP with the standard dialer.
func TestDialRealListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	calls := 0
	d := New()
	d.Logf = nil
	d.Lookup = func(context.Context, string) ([]net.IPAddr, error) {
		calls++
		if calls == 1 {
			return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
		}
		return nil, &net.DNSError{Err: "i/o timeout", Name: "flux.test", IsTimeout: true}
	}
	mustDial(t, d, net.JoinHostPort("flux.test", port))
	mustDial(t, d, net.JoinHostPort("flux.test", port))
}

// When IPv6 is listed first but its connects hang, IPv4 starts racing after
// the fallback delay, as with net.Dialer, instead of after a whole connect
// timeout; on both the fresh-lookup and the last-good path, with and without
// a deadline. The hung IPv6 attempt is then cancelled.
func TestDialHungIPv6FallsBackToIPv4Quickly(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("2001:db8::1", "203.0.113.7"), timeout},
		up:      map[string]bool{"203.0.113.7:443": true},
		hangs:   map[string]bool{"[2001:db8::1]:443": true},
	}
	d := f.dialer()
	for i, deadline := range []time.Duration{0, 5 * time.Second} {
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if deadline > 0 {
			ctx, cancel = context.WithTimeout(ctx, deadline)
		}
		start := time.Now()
		c, err := d.DialContext(ctx, "tcp", "model.example.com:443")
		took := time.Since(start)
		cancel()
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		_ = c.Close()
		// fallbackDelay is 300 ms; the old one-at-a-time dial took 2.5-5 s.
		if took < fallbackDelay || took > time.Second {
			t.Fatalf("dial %d (lookup %s) took %v, want about %v", i, []string{"ok", "failed"}[i], took, fallbackDelay)
		}
	}
	lookups, dialed := f.counts()
	if lookups != 2 || len(dialed) != 4 || dialed[0] != "[2001:db8::1]:443" || dialed[1] != "203.0.113.7:443" {
		t.Fatalf("lookups=%d dialed=%v", lookups, dialed)
	}
	if len(f.logs) != 1 || !strings.Contains(f.logs[0], "last good") {
		t.Fatalf("second dial did not use the last good addresses: logs = %v", f.logs)
	}
	waitFor(t, func() bool { return f.hanging() == 0 }, "hung IPv6 dials to be cancelled")
}

// If every address of the first family fails at once, the other family is
// tried at once rather than after the fallback delay.
func TestDialRefusedIPv6TriesIPv4AtOnce(t *testing.T) {
	f := &fakeNet{
		answers: []func(context.Context) ([]net.IPAddr, error){answer("2001:db8::1", "203.0.113.7")},
		up:      map[string]bool{"203.0.113.7:443": true},
	}
	d := f.dialer()
	d.FallbackDelay = 10 * time.Second
	start := time.Now()
	mustDial(t, d, "model.example.com:443")
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("took %v", took)
	}
}

// When both families fail, the error is the first family's.
func TestDialBothFamiliesFailReturnsPrimaryError(t *testing.T) {
	f := &fakeNet{answers: []func(context.Context) ([]net.IPAddr, error){answer("2001:db8::1", "203.0.113.7")}}
	d := f.dialer()
	d.FallbackDelay = time.Millisecond
	_, err := d.DialContext(context.Background(), "tcp", "model.example.com:443")
	if err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("err = %v", err)
	}
	if _, dialed := f.counts(); len(dialed) != 2 {
		t.Fatalf("dialed = %v", dialed)
	}
}

// A connection the losing family makes after the winner returned is closed,
// not leaked.
func TestDialRaceClosesLosingConnection(t *testing.T) {
	var mu sync.Mutex
	var conns []*closeConn
	release := make(chan struct{})
	d := &Dialer{
		Lookup: answer("2001:db8::1", "203.0.113.7").lookupFunc(),
		Dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
			if addr == "[2001:db8::1]:443" {
				<-release // ignores cancellation, then connects
			}
			c, s := net.Pipe()
			_ = s.Close()
			cc := &closeConn{Conn: c}
			mu.Lock()
			conns = append(conns, cc)
			mu.Unlock()
			return cc, nil
		},
		FallbackDelay: time.Millisecond,
	}
	c, err := d.DialContext(context.Background(), "tcp", "model.example.com:443")
	if err != nil {
		t.Fatal(err)
	}
	close(release)
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(conns) == 2 && conns[1].isClosed()
	}, "the losing IPv6 connection to be closed")
	mu.Lock()
	winner := conns[0]
	mu.Unlock()
	if c != net.Conn(winner) || winner.isClosed() {
		t.Fatal("winner is not the IPv4 connection, or was closed")
	}
	_ = c.Close()
}

type answerFunc func(context.Context) ([]net.IPAddr, error)

func (a answerFunc) lookupFunc() func(context.Context, string) ([]net.IPAddr, error) {
	return func(ctx context.Context, _ string) ([]net.IPAddr, error) { return a(ctx) }
}

type closeConn struct {
	net.Conn
	mu     sync.Mutex
	closed bool
}

func (c *closeConn) Close() error {
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	return c.Conn.Close()
}

func (c *closeConn) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func waitFor(t *testing.T, ok func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		// The sleep stays: it is the poll interval of a wait with a deadline.
		time.Sleep(5 * time.Millisecond)
	}
}
