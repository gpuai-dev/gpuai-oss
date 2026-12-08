package public

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/gpuai-dev/gpuai-oss/internal/db"
)

// countingLookup knows one valid key per entry and counts lookups.
type countingLookup struct {
	rows    map[string]*db.APIKey // by key hash
	lookups int
}

func (c *countingLookup) LookupAPIKeyByHash(_ context.Context, hash string) (*db.APIKey, error) {
	c.lookups++
	if row, ok := c.rows[hash]; ok {
		return row, nil
	}
	return nil, db.ErrNotFound
}
func (c *countingLookup) TouchAPIKeyLastUsed(context.Context, string) error { return nil }
func (c *countingLookup) GetUserRoleByUserID(context.Context, string) (string, error) {
	return "admin", nil
}

// limiterHarness is the auth middleware with a failure limiter on a clock
// the test controls.
type limiterHarness struct {
	t       *testing.T
	limiter *AuthFailureLimiter
	lookup  *countingLookup
	handler http.Handler
	now     time.Time
}

func newLimiterHarness(t *testing.T, trusted []netip.Prefix, validKeys ...string) *limiterHarness {
	h := &limiterHarness{t: t, now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	h.limiter = NewAuthFailureLimiter(trusted)
	h.limiter.now = func() time.Time { return h.now }
	h.lookup = &countingLookup{rows: map[string]*db.APIKey{}}
	now := time.Now()
	for i, k := range validKeys {
		h.lookup.rows[HashKey(k)] = &db.APIKey{
			APIKeyID: fmt.Sprintf("ak-%d", i), OrgID: "org", UserID: "user",
			Scopes: json.RawMessage(`{"full_access":true}`), LastUsedAt: &now,
		}
	}
	h.handler = ApiKeyAuthMiddlewareWithLimiter(h.lookup, h.limiter)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	return h
}

// do sends one request with the given key from peer, with an optional
// X-Forwarded-For header.
func (h *limiterHarness) do(peer, key, forwardedFor string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/v1/instances", nil)
	req.RemoteAddr = peer
	req.Header.Set("Authorization", "Bearer "+key)
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func testKey(n int) string { return KeyPrefixLive + fmt.Sprintf("%0*d", keyBodyLen, n) }

const publicPeer = "203.0.113.7:40000"

func TestAuthFailureLimit_BlocksAfterTheLimit(t *testing.T) {
	h := newLimiterHarness(t, nil)
	for i := 0; i < AuthFailureLimit; i++ {
		if rec := h.do(publicPeer, testKey(i), ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401", i+1, rec.Code)
		}
	}
	lookups := h.lookup.lookups
	rec := h.do(publicPeer, testKey(999), "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("attempt after the limit: status %d, want 429", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"code":"rate_limited"`) {
		t.Errorf("429 body is not a rate_limited problem: %s", rec.Body.String())
	}
	if ra := rec.Header().Get("Retry-After"); ra == "" || ra == "0" {
		t.Errorf("Retry-After = %q, want a positive number of seconds", ra)
	}
	if h.lookup.lookups != lookups {
		t.Errorf("a refused request still reached the key lookup (%d lookups, was %d)", h.lookup.lookups, lookups)
	}

	// Another address is not affected.
	if rec := h.do("198.51.100.9:40000", testKey(1000), ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("other address: status %d, want 401", rec.Code)
	}

	// The block ends with the window.
	h.now = h.now.Add(AuthFailureWindow + time.Second)
	if rec := h.do(publicPeer, testKey(1001), ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("after the window: status %d, want 401", rec.Code)
	}
}

// A malformed key counts as a failed attempt too.
func TestAuthFailureLimit_MalformedKeysCount(t *testing.T) {
	h := newLimiterHarness(t, nil)
	for i := 0; i < AuthFailureLimit; i++ {
		h.do(publicPeer, fmt.Sprintf("not-a-key-%d", i), "")
	}
	if rec := h.do(publicPeer, "not-a-key", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status %d, want 429", rec.Code)
	}
	if h.lookup.lookups != 0 {
		t.Errorf("malformed keys reached the lookup %d times", h.lookup.lookups)
	}
}

// A client in steady use is never locked out by failures from its address,
// and successful requests never count towards the limit.
func TestAuthFailureLimit_WorkingKeysKeepWorking(t *testing.T) {
	good, idle := testKey(1), testKey(2)
	h := newLimiterHarness(t, nil, good, idle)

	for i := 0; i < 10*AuthFailureLimit; i++ {
		if rec := h.do(publicPeer, good, ""); rec.Code != http.StatusOK {
			t.Fatalf("valid request %d: status %d, want 200", i+1, rec.Code)
		}
	}
	// Someone else at the same address burns through the limit.
	for i := 0; i < AuthFailureLimit+5; i++ {
		h.do(publicPeer, testKey(100+i), "")
	}
	if rec := h.do(publicPeer, testKey(999), ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("invalid key while blocked: status %d, want 429", rec.Code)
	}
	// The key that was in use still works throughout the block.
	if rec := h.do(publicPeer, good, ""); rec.Code != http.StatusOK {
		t.Errorf("key in recent use while its address is blocked: status %d, want 200", rec.Code)
	}
	// A valid key that has not been seen recently waits out the window, then works.
	if rec := h.do(publicPeer, idle, ""); rec.Code != http.StatusTooManyRequests {
		t.Errorf("idle valid key while blocked: status %d, want 429", rec.Code)
	}
	h.now = h.now.Add(AuthFailureWindow + time.Second)
	if rec := h.do(publicPeer, idle, ""); rec.Code != http.StatusOK {
		t.Errorf("idle valid key after the window: status %d, want 200", rec.Code)
	}
}

func TestAuthFailureLimit_NilLimiterLimitsNothing(t *testing.T) {
	lookup := &countingLookup{rows: map[string]*db.APIKey{}}
	handler := ApiKeyAuthMiddleware(lookup)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for i := 0; i < 3*AuthFailureLimit; i++ {
		req := httptest.NewRequest(http.MethodGet, "/v1/instances", nil)
		req.Header.Set("Authorization", "Bearer "+testKey(i))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d, want 401", i+1, rec.Code)
		}
	}
}

func TestAuthFailureLimit_ClientAddr(t *testing.T) {
	def := NewAuthFailureLimiter(nil)
	none := NewAuthFailureLimiter([]netip.Prefix{})
	only := NewAuthFailureLimiter([]netip.Prefix{netip.MustParsePrefix("192.0.2.10/32")})
	for _, tc := range []struct {
		name    string
		l       *AuthFailureLimiter
		peer    string
		xff     string
		want    string
		wantNot bool
	}{
		{"public peer, no header", def, "203.0.113.7:1", "", "203.0.113.7", false},
		{"public peer cannot name another address", def, "203.0.113.7:1", "198.51.100.1", "203.0.113.7", false},
		{"loopback proxy, one hop", def, "127.0.0.1:1", "203.0.113.7", "203.0.113.7", false},
		{"private proxy, one hop", def, "172.18.0.1:1", "203.0.113.7", "203.0.113.7", false},
		{"client-supplied entries to the left are ignored", def, "127.0.0.1:1", "198.51.100.1, 203.0.113.7", "203.0.113.7", false},
		{"two trusted proxies", def, "127.0.0.1:1", "203.0.113.7, 10.0.0.5", "203.0.113.7", false},
		{"trusted proxy, no header", def, "127.0.0.1:1", "", "127.0.0.1", false},
		{"trusted proxy, header is not an address", def, "127.0.0.1:1", "unknown", "127.0.0.1", false},
		{"IPv6 loopback proxy", def, "[::1]:1", "2001:db8::7", "2001:db8::7", false},
		{"IPv4-mapped peer", def, "[::ffff:203.0.113.7]:1", "", "203.0.113.7", false},
		{"none: a private peer is not believed", none, "172.18.0.1:1", "203.0.113.7", "172.18.0.1", false},
		{"explicit list: listed proxy is believed", only, "192.0.2.10:1", "203.0.113.7", "203.0.113.7", false},
		{"explicit list: loopback is not believed", only, "127.0.0.1:1", "203.0.113.7", "127.0.0.1", false},
		{"unparseable peer", def, "not-an-address", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = tc.peer
			if tc.xff != "" {
				req.Header.Set("X-Forwarded-For", tc.xff)
			}
			got, ok := tc.l.ClientAddr(req)
			if tc.wantNot {
				if ok {
					t.Fatalf("ClientAddr = %v, want no address", got)
				}
				return
			}
			if !ok || got.String() != tc.want {
				t.Errorf("ClientAddr = %v (ok %v), want %s", got, ok, tc.want)
			}
		})
	}
}

// Behind a trusted proxy, failures are counted per forwarded client and not
// against the proxy's own address, so one client cannot use up the limit for
// everyone else.
func TestAuthFailureLimit_CountsPerForwardedClient(t *testing.T) {
	h := newLimiterHarness(t, nil)
	const proxy = "127.0.0.1:5000"
	for i := 0; i < AuthFailureLimit; i++ {
		h.do(proxy, testKey(i), "203.0.113.7")
	}
	if rec := h.do(proxy, testKey(500), "203.0.113.7"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("same forwarded client: status %d, want 429", rec.Code)
	}
	if rec := h.do(proxy, testKey(501), "198.51.100.9"); rec.Code != http.StatusUnauthorized {
		t.Errorf("another forwarded client: status %d, want 401", rec.Code)
	}
}

// When the table is full the limiter stops tracking new addresses and lets
// requests through to the normal key check.
func TestAuthFailureLimit_FullTableLetsRequestsThrough(t *testing.T) {
	l := NewAuthFailureLimiter(nil)
	now := time.Now()
	l.now = func() time.Time { return now }
	for i := 0; i < authFailureMaxEntries; i++ {
		a := netip.AddrFrom4([4]byte{11, byte(i >> 16), byte(i >> 8), byte(i)})
		l.failures[a] = &authFailures{count: 1, windowStart: now}
	}
	fresh := netip.MustParseAddr("203.0.113.7")
	for i := 0; i < 2*AuthFailureLimit; i++ {
		l.Failure(fresh)
	}
	if blocked, _ := l.Blocked(fresh, "h"); blocked {
		t.Error("an untracked address was blocked")
	}
	if len(l.failures) > authFailureMaxEntries {
		t.Errorf("table grew to %d entries, limit %d", len(l.failures), authFailureMaxEntries)
	}
	// Once the old entries expire there is room again.
	now = now.Add(AuthFailureWindow + time.Second)
	for i := 0; i < AuthFailureLimit; i++ {
		l.Failure(fresh)
	}
	if blocked, _ := l.Blocked(fresh, "h"); !blocked {
		t.Error("address was not tracked after expired entries were cleared")
	}
}
