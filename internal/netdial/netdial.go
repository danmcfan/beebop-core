// Package netdial races slow DNS lookups against previously successful TCP addresses.
// Callers must still verify TLS against the original hostname.
package netdial

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"time"
)

const (
	// lookupWait bounds the first lookup; a healthy lookup through the
	// robot's local DNS cache takes milliseconds, and the system resolver
	// would wait 5 s before giving up.
	lookupWait = time.Second
	// staleDelay is how long a lookup for a host with last good addresses
	// runs alone before those addresses start racing it (NET-2): a healthy
	// lookup answers in milliseconds, and one the router dropped would
	// otherwise hold the dial for all of lookupWait.
	staleDelay = 100 * time.Millisecond
	// retryWait bounds the one retry, made when no last good address is
	// known or none of them connects.
	retryWait = 3 * time.Second
	// maxRemembered caps the addresses kept per host.
	maxRemembered = 8
	// attemptWait caps one address's connect while others remain to try,
	// when the caller set no deadline.
	attemptWait = 5 * time.Second
	// fallbackDelay is how long the first address family gets before the
	// other one starts racing it, as in net.Dialer (FallbackDelay's default).
	fallbackDelay = 300 * time.Millisecond
)

// Dialer dials host:port addresses, falling back to the last addresses that
// worked for the host when its lookup fails.
type Dialer struct {
	// Lookup resolves a host name (net.DefaultResolver.LookupIPAddr).
	Lookup func(ctx context.Context, host string) ([]net.IPAddr, error)
	// Dial connects to one numeric address (a net.Dialer like
	// http.DefaultTransport's).
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
	// LookupWait, StaleDelay, RetryWait and FallbackDelay override
	// lookupWait, staleDelay, retryWait and fallbackDelay.
	LookupWait, StaleDelay, RetryWait, FallbackDelay time.Duration
	// Logf reports when a last good address stands in for a failed lookup.
	Logf func(format string, args ...any)

	mu   sync.Mutex
	good map[string][]net.IPAddr
}

// New returns a Dialer using the system resolver and a standard dialer.
func New() *Dialer {
	nd := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	return &Dialer{
		Lookup: net.DefaultResolver.LookupIPAddr,
		Dial:   nd.DialContext,
		Logf:   func(format string, args ...any) { fmt.Fprintf(os.Stdout, "[DNS] "+format+"\n", args...) },
	}
}

// Default is the process-wide dialer; its memory of good addresses is shared
// by every client that uses DialContext.
var Default = New()

// DialContext dials addr with Default. It has the signature of
// net.Dialer.DialContext, http.Transport.DialContext and
// websocket.Dialer.NetDialContext.
func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return Default.DialContext(ctx, network, addr)
}

// DialContext dials addr ("host:port"). A numeric host is dialed as is.
//
// The lookup gets lookupWait. If the host has last good addresses and the
// lookup has not answered within staleDelay, those addresses start racing
// it (dialRacingLookup); if it fails sooner, they are dialed at once. With
// none remembered (or if none connects) a failed lookup is retried once
// with retryWait, since a timed-out DNS query is usually a lost packet that
// a fresh query gets through.
func (d *Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || net.ParseIP(host) != nil {
		return d.Dial(ctx, network, addr)
	}
	good := d.lastGood(host)
	if len(good) > 0 {
		return d.dialRacingLookup(ctx, network, host, port, good)
	}
	ips, lerr := d.lookup(ctx, host, d.lookupWait())
	return d.afterLookup(ctx, network, host, port, ips, lerr, nil)
}

// afterLookup dials the addresses a lookup returned or, when it failed, the
// last good ones (good), and then retries the lookup once.
func (d *Dialer) afterLookup(ctx context.Context, network, host, port string, ips []net.IPAddr, lerr error, good []net.IPAddr) (net.Conn, error) {
	if lerr == nil {
		return d.dialRemembering(ctx, network, host, port, ips)
	}
	if ctx.Err() != nil {
		return nil, dialError(network, lerr)
	}
	if len(good) > 0 {
		d.logf("lookup %s failed (%v); using its last good address", host, lerr)
		conn, err := d.dialAddrs(ctx, network, port, good)
		if err == nil || ctx.Err() != nil {
			return conn, err
		}
	}
	return d.retryLookup(ctx, network, host, port)
}

// retryLookup makes the one retry of a failed lookup and dials its answer.
func (d *Dialer) retryLookup(ctx context.Context, network, host, port string) (net.Conn, error) {
	ips, lerr := d.lookup(ctx, host, d.retryWait())
	if lerr == nil {
		return d.dialRemembering(ctx, network, host, port, ips)
	}
	return nil, dialError(network, lerr)
}

// dialRacingLookup looks host up and, if the lookup has not answered within
// staleDelay, dials its last good addresses while the lookup goes on
// (stale-while-revalidate; TLS still checks the name). An answer that comes
// in meanwhile is dialed too, and the first connection wins; only an
// answer's addresses that connected replace the remembered ones. If a last
// good address wins before the lookup answers, the lookup goes on in the
// background (refreshLater), so a slow DNS cannot pin the host to an old
// address. A lookup that answers within staleDelay is used as before.
func (d *Dialer) dialRacingLookup(ctx context.Context, network, host, port string, good []net.IPAddr) (net.Conn, error) {
	// The lookup follows ctx's cancellation only until this dial returns:
	// a caller's dial context may end right after, and the background
	// refresh still needs the answer. lookup bounds it with lookupWait.
	lctx, lcancel := context.WithCancel(context.WithoutCancel(ctx))
	unfollow := context.AfterFunc(ctx, lcancel)
	refreshing := false
	defer func() {
		unfollow()
		if !refreshing {
			lcancel()
		}
	}()
	answer := make(chan looked, 1)
	go func() {
		ips, err := d.lookup(lctx, host, d.lookupWait())
		answer <- looked{ips, err}
	}()
	lookedUp := (<-chan looked)(answer) // nil once the answer is in
	wait := time.NewTimer(d.staleDelay())
	defer wait.Stop()
	select {
	case r := <-lookedUp:
		return d.afterLookup(ctx, network, host, port, r.ips, r.err, good)
	case <-wait.C:
	}
	d.logf("lookup %s slow (over %v); racing its last good address", host, d.staleDelay())

	type dialed struct {
		conn  net.Conn
		err   error
		fresh []net.IPAddr // the lookup's addresses; nil for the last good ones
	}
	returned := make(chan struct{})
	defer close(returned)
	results := make(chan dialed) // unbuffered: a racer either hands over or closes
	raceCtx, raceCancel := context.WithCancel(ctx)
	defer raceCancel()
	race := func(ips []net.IPAddr, fresh bool) {
		conn, err := d.dialAddrs(raceCtx, network, port, ips)
		res := dialed{conn: conn, err: err}
		if fresh {
			res.fresh = ips
		}
		select {
		case results <- res:
		case <-returned:
			if conn != nil {
				if fresh {
					// The lookup's answer connected after a last good
					// address won: it is still the address to remember.
					d.remember(host, ips)
				}
				_ = conn.Close()
			}
		}
	}
	go race(good, false)
	racing := 1
	var lerr, staleErr, freshErr error
	for racing > 0 || lookedUp != nil {
		select {
		case r := <-lookedUp:
			lookedUp = nil // answered; stop selecting on it
			if r.err != nil {
				lerr = r.err
				continue
			}
			racing++
			go race(r.ips, true)
		case res := <-results:
			racing--
			if res.err == nil {
				if res.fresh != nil {
					d.remember(host, res.fresh)
				} else if lookedUp != nil {
					// A last good address won before the lookup answered.
					refreshing = true
					go d.refreshLater(lookedUp, lcancel, network, host, port, good)
				}
				return res.conn, nil
			}
			if res.fresh != nil {
				freshErr = res.err
			} else {
				staleErr = res.err
			}
		}
	}
	switch {
	case freshErr != nil:
		// The lookup answered and its addresses failed too, as when no
		// last good address is raced.
		return nil, freshErr
	case ctx.Err() != nil:
		return nil, staleErr
	}
	d.logf("lookup %s failed (%v); its last good address did not connect either", host, lerr)
	return d.retryLookup(ctx, network, host, port)
}

// looked is a lookup's answer.
type looked struct {
	ips []net.IPAddr
	err error
}

// refreshLater waits for a lookup that a last good address beat and, when
// it answers with other addresses, connects to them once (closing the
// connection at once) and remembers them if one connected. So the rule that
// only addresses that connected are remembered holds, and a host whose
// lookups stay slower than staleDelay still follows its DNS. stop ends the
// lookup's context.
func (d *Dialer) refreshLater(answer <-chan looked, stop context.CancelFunc, network, host, port string, good []net.IPAddr) {
	defer stop()
	r := <-answer
	if r.err != nil || sameAddrs(r.ips, good) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), d.retryWait())
	defer cancel()
	conn, err := d.dialAddrs(ctx, network, port, r.ips)
	if err != nil {
		return
	}
	_ = conn.Close()
	d.remember(host, r.ips)
}

// sameAddrs reports whether a and b hold the same addresses in order.
func sameAddrs(a, b []net.IPAddr) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].IP.Equal(b[i].IP) || a[i].Zone != b[i].Zone {
			return false
		}
	}
	return true
}

// dialRemembering dials the looked-up addresses and keeps them as the host's
// last good ones once one connects.
func (d *Dialer) dialRemembering(ctx context.Context, network, host, port string, ips []net.IPAddr) (net.Conn, error) {
	conn, err := d.dialAddrs(ctx, network, port, ips)
	if err == nil {
		d.remember(host, ips)
	}
	return conn, err
}

func (d *Dialer) lookup(ctx context.Context, host string, wait time.Duration) ([]net.IPAddr, error) {
	lctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ips, err := d.Lookup(lctx, host)
	if err == nil && len(ips) == 0 {
		err = &net.DNSError{Err: "no addresses", Name: host, IsNotFound: true}
	}
	if err != nil {
		var dnsErr *net.DNSError
		if !errors.As(err, &dnsErr) {
			// Name the host the way the standard dialer does.
			err = &net.DNSError{Err: err.Error(), Name: host, IsTimeout: errors.Is(err, context.DeadlineExceeded)}
		}
		return nil, err
	}
	return ips, nil
}

// dialAddrs connects to one of ips, the way net.Dialer does for a looked-up
// name: when the addresses include both IPv6 and IPv4, the resolver's first
// family is tried first and the other family starts racing it after
// fallbackDelay ("Happy Eyeballs", RFC 6555), so a network whose IPv6 route
// silently drops packets costs 300 ms, not a whole connect timeout. Within
// each family the addresses are tried in order.
func (d *Dialer) dialAddrs(ctx context.Context, network, port string, ips []net.IPAddr) (net.Conn, error) {
	ips = forNetwork(network, ips)
	if len(ips) == 0 {
		return nil, dialError(network, errors.New("no suitable address"))
	}
	primaries, fallbacks := splitByFamily(ips)
	if len(fallbacks) == 0 {
		return d.dialSerial(ctx, network, port, primaries)
	}
	return d.dialParallel(ctx, network, port, primaries, fallbacks)
}

// dialParallel races primaries against fallbacks, starting the fallbacks
// after fallbackDelay or as soon as every primary has failed. The first
// connection wins; the other racer is cancelled and any connection it still
// makes is closed. Modelled on net.Dialer's dialParallel.
func (d *Dialer) dialParallel(ctx context.Context, network, port string, primaries, fallbacks []net.IPAddr) (net.Conn, error) {
	type result struct {
		conn    net.Conn
		err     error
		primary bool
		done    bool
	}
	returned := make(chan struct{})
	defer close(returned)
	results := make(chan result) // unbuffered: a racer either hands over or closes
	race := func(ctx context.Context, primary bool) {
		addrs := primaries
		if !primary {
			addrs = fallbacks
		}
		conn, err := d.dialSerial(ctx, network, port, addrs)
		select {
		case results <- result{conn: conn, err: err, primary: primary, done: true}:
		case <-returned:
			if conn != nil {
				_ = conn.Close()
			}
		}
	}

	primaryCtx, primaryCancel := context.WithCancel(ctx)
	defer primaryCancel()
	go race(primaryCtx, true)

	fallbackTimer := time.NewTimer(d.fallbackDelay())
	defer fallbackTimer.Stop()
	var primary, fallback result
	for {
		select {
		case <-fallbackTimer.C:
			fallbackCtx, fallbackCancel := context.WithCancel(ctx)
			defer fallbackCancel()
			go race(fallbackCtx, false)
		case res := <-results:
			if res.err == nil {
				return res.conn, nil
			}
			if res.primary {
				primary = res
			} else {
				fallback = res
			}
			if primary.done && fallback.done {
				return nil, primary.err
			}
			if res.primary && fallbackTimer.Stop() {
				// Every primary failed before the delay: start the
				// fallbacks now.
				fallbackTimer.Reset(0)
			}
		}
	}
}

// dialSerial tries each address in order.
func (d *Dialer) dialSerial(ctx context.Context, network, port string, ips []net.IPAddr) (net.Conn, error) {
	var firstErr error
	for i, ip := range ips {
		actx, cancel := ctx, context.CancelFunc(func() {})
		if left := len(ips) - i; left > 1 {
			actx, cancel = context.WithTimeout(ctx, attemptTimeout(ctx, left))
		}
		conn, err := d.Dial(actx, network, net.JoinHostPort(ip.String(), port))
		cancel()
		if err == nil {
			return conn, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, firstErr
}

// splitByFamily splits ips into those of the first address's family and the
// rest, keeping their order.
func splitByFamily(ips []net.IPAddr) (primaries, fallbacks []net.IPAddr) {
	firstV4 := ips[0].IP.To4() != nil
	for _, ip := range ips {
		if (ip.IP.To4() != nil) == firstV4 {
			primaries = append(primaries, ip)
		} else {
			fallbacks = append(fallbacks, ip)
		}
	}
	return primaries, fallbacks
}

// attemptTimeout splits the time left over the addresses still to try, as
// the standard dialer does, but gives each at least two seconds.
func attemptTimeout(ctx context.Context, left int) time.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return attemptWait
	}
	return max(time.Until(deadline)/time.Duration(left), 2*time.Second)
}

func forNetwork(network string, ips []net.IPAddr) []net.IPAddr {
	var out []net.IPAddr
	for _, ip := range ips {
		v4 := ip.IP.To4() != nil
		switch {
		case network == "tcp4" && !v4, network == "tcp6" && v4:
			continue
		}
		out = append(out, ip)
	}
	return out
}

func (d *Dialer) lastGood(host string) []net.IPAddr {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]net.IPAddr(nil), d.good[host]...)
}

func (d *Dialer) remember(host string, ips []net.IPAddr) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.good == nil {
		d.good = map[string][]net.IPAddr{}
	}
	d.good[host] = append([]net.IPAddr(nil), ips[:min(len(ips), maxRemembered)]...)
}

func (d *Dialer) lookupWait() time.Duration {
	if d.LookupWait > 0 {
		return d.LookupWait
	}
	return lookupWait
}

func (d *Dialer) staleDelay() time.Duration {
	if d.StaleDelay > 0 {
		return d.StaleDelay
	}
	return staleDelay
}

func (d *Dialer) retryWait() time.Duration {
	if d.RetryWait > 0 {
		return d.RetryWait
	}
	return retryWait
}

func (d *Dialer) fallbackDelay() time.Duration {
	if d.FallbackDelay > 0 {
		return d.FallbackDelay
	}
	return fallbackDelay
}

func (d *Dialer) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

func dialError(network string, err error) error {
	return &net.OpError{Op: "dial", Net: network, Err: err}
}
