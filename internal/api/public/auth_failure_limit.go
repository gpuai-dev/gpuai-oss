package public

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Failed-authentication limits. A client address that presents this many
// keys that do not authenticate within the window gets 429 for the rest of
// it, without a database lookup.
const (
	AuthFailureLimit  = 30
	AuthFailureWindow = time.Minute

	// authRecentlyValid is how long a key that authenticated stays exempt
	// from a block on the address it came from.
	authRecentlyValid = 10 * time.Minute
	// authFailureMaxEntries bounds each table. When a table is full of live
	// entries, new addresses are not tracked: the limiter then lets requests
	// through instead of growing.
	authFailureMaxEntries = 50_000
)

// DefaultTrustedProxies are the peers whose X-Forwarded-For header is
// believed when working out a client address: loopback and the private
// ranges, which is where a reverse proxy in front of gpuctl sits. A request
// that arrives straight from a public address is never believed.
var DefaultTrustedProxies = mustPrefixes(
	"127.0.0.0/8", "::1/128",
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7",
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// AuthFailureLimiter slows down guessing of API keys. It counts, per client
// address, the requests whose key did not authenticate, and once an address
// passes AuthFailureLimit within AuthFailureWindow it refuses further keys
// from that address until the window ends.
//
// It is built so that it cannot lock out a working client:
//   - a key that authenticated in the last ten minutes is never refused, so a
//     client in steady use is unaffected by what else comes from its address
//     (an office NAT, a shared proxy);
//   - only failures count, so heavy legitimate traffic never trips it;
//   - it keeps its state in memory, bounded, and when it cannot tell (no
//     usable address, tables full) it lets the request through to the normal
//     key check, which still rejects a bad key.
//
// State is per process. With several gpuctl replicas each one counts on its
// own, which multiplies the limit by the number of replicas.
type AuthFailureLimiter struct {
	trusted []netip.Prefix
	now     func() time.Time

	mu       sync.Mutex
	failures map[netip.Addr]*authFailures
	valid    map[string]time.Time // key hash -> exempt until
}

type authFailures struct {
	count       int
	windowStart time.Time
}

// NewAuthFailureLimiter builds a limiter. trusted lists the reverse proxies
// whose X-Forwarded-For is believed; nil means DefaultTrustedProxies.
func NewAuthFailureLimiter(trusted []netip.Prefix) *AuthFailureLimiter {
	if trusted == nil {
		trusted = DefaultTrustedProxies
	}
	return &AuthFailureLimiter{
		trusted:  trusted,
		now:      time.Now,
		failures: make(map[netip.Addr]*authFailures),
		valid:    make(map[string]time.Time),
	}
}

func (l *AuthFailureLimiter) isTrusted(a netip.Addr) bool {
	for _, p := range l.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientAddr works out the address a request came from. It is the peer
// address, unless the peer is a trusted proxy: then it is the last address
// in X-Forwarded-For that is not itself a trusted proxy. ok is false when no
// address can be determined.
func (l *AuthFailureLimiter) ClientAddr(r *http.Request) (addr netip.Addr, ok bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	peer = peer.Unmap().WithZone("")
	if !l.isTrusted(peer) {
		return peer, true
	}
	// Walk the forwarded chain from the nearest hop outwards. Each proxy
	// appends the address it saw, so the entries to the right are the ones
	// written by proxies we trust; the first one that is not a trusted proxy
	// is the client. Anything further left was supplied by that client.
	var hops []string
	for _, h := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(h, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		a = a.Unmap().WithZone("")
		if !l.isTrusted(a) {
			return a, true
		}
	}
	return peer, true
}

// Blocked reports whether a request from addr presenting the key with this
// hash should be refused without a lookup, and for how long.
func (l *AuthFailureLimiter) Blocked(addr netip.Addr, keyHash string) (bool, time.Duration) {
	if l == nil {
		return false, 0
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[addr]
	if !ok {
		return false, 0
	}
	end := f.windowStart.Add(AuthFailureWindow)
	if !now.Before(end) {
		delete(l.failures, addr)
		return false, 0
	}
	if f.count < AuthFailureLimit {
		return false, 0
	}
	if until, ok := l.valid[keyHash]; ok && now.Before(until) {
		return false, 0
	}
	return true, end.Sub(now)
}

// Failure records one failed authentication from addr. It reports true when
// this failure is the one that reached the limit.
func (l *AuthFailureLimiter) Failure(addr netip.Addr) bool {
	if l == nil {
		return false
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	f, ok := l.failures[addr]
	if ok && !now.Before(f.windowStart.Add(AuthFailureWindow)) {
		ok = false
	}
	if !ok {
		if len(l.failures) >= authFailureMaxEntries {
			for a, e := range l.failures {
				if !now.Before(e.windowStart.Add(AuthFailureWindow)) {
					delete(l.failures, a)
				}
			}
			if len(l.failures) >= authFailureMaxEntries {
				return false // full: do not track, let requests through
			}
		}
		f = &authFailures{windowStart: now}
		l.failures[addr] = f
	}
	f.count++
	return f.count == AuthFailureLimit
}

// Success records that the key with this hash authenticated, which exempts
// it from a block on its address for a while.
func (l *AuthFailureLimiter) Success(keyHash string) {
	if l == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.valid[keyHash]; !ok && len(l.valid) >= authFailureMaxEntries {
		for k, until := range l.valid {
			if !now.Before(until) {
				delete(l.valid, k)
			}
		}
		if len(l.valid) >= authFailureMaxEntries {
			return
		}
	}
	l.valid[keyHash] = now.Add(authRecentlyValid)
}
