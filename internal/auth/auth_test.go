// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/forwarded"
)

const (
	testUser     = "admin"
	testPassword = "correct horse battery"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func prefix(t *testing.T, s string) netip.Prefix {
	t.Helper()
	p, ok := ClientKey(s)
	if !ok {
		t.Fatalf("ClientKey(%q) failed", s)
	}
	return p
}

func TestClientKey(t *testing.T) {
	tests := map[string]string{
		"192.0.2.7:1234":               "192.0.2.7/32",
		"[2001:db8:1:2:3:4:5:6]:443":   "2001:db8:1:2::/64",
		"[2001:db8:1:2:ffff::1]:1":     "2001:db8:1:2::/64",
		"[::ffff:192.0.2.7]:80":        "192.0.2.7/32",
		"[fe80::1%en0]:80":             "fe80::/64",
		"[::1]:9090":                   "::/64",
		"127.0.0.1:9090":               "127.0.0.1/32",
		"203.0.113.250:65535":          "203.0.113.250/32",
		"[2001:db8:1:3::1]:443":        "2001:db8:1:3::/64",
		"[2001:0db8:0001:0002::7]:443": "2001:db8:1:2::/64",
	}
	for in, want := range tests {
		if got := prefix(t, in); got.String() != want {
			t.Errorf("ClientKey(%q) = %s, want %s", in, got, want)
		}
	}
	for _, in := range []string{"", "192.0.2.7", "@", "unix:/tmp/sock", "[::1]"} {
		if _, ok := ClientKey(in); ok {
			t.Errorf("ClientKey(%q) succeeded", in)
		}
	}
}

func TestThrottleBurstAndRefill(t *testing.T) {
	c := newClock()
	th := NewThrottle(3, 10*time.Second, 16, c.Now)
	a, b := prefix(t, "192.0.2.1:1"), prefix(t, "192.0.2.2:1")

	for i := range 3 {
		if _, ok := th.Take(a); !ok {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	wait, ok := th.Take(a)
	if ok || wait != 10*time.Second {
		t.Fatalf("fourth attempt: ok %v, wait %v; want refused for 10s", ok, wait)
	}
	if _, ok := th.Take(b); !ok {
		t.Fatal("another client is throttled too")
	}

	c.Advance(4 * time.Second)
	if wait, ok := th.Take(a); ok || wait != 6*time.Second {
		t.Fatalf("after 4s: ok %v, wait %v; want refused for 6s", ok, wait)
	}
	c.Advance(6 * time.Second)
	if _, ok := th.Take(a); !ok {
		t.Fatal("no attempt after the interval")
	}
	if _, ok := th.Take(a); ok {
		t.Fatal("refill gave more than one attempt per interval")
	}

	th.Reset(a)
	for i := range 3 {
		if _, ok := th.Take(a); !ok {
			t.Fatalf("after reset, attempt %d refused", i+1)
		}
	}
}

func TestThrottleTableIsBounded(t *testing.T) {
	c := newClock()
	th := NewThrottle(2, time.Minute, 4, c.Now)
	for i := range 4 {
		th.Take(prefix(t, "192.0.2."+string(rune('1'+i))+":1"))
	}
	if th.Len() != 4 {
		t.Fatalf("len = %d, want 4", th.Len())
	}
	// The table is full and no entry has refilled: new clients share the
	// overflow bucket and cannot push out the entries of earlier ones.
	for _, s := range []string{"198.51.100.1:1", "198.51.100.2:1"} {
		if _, ok := th.Take(prefix(t, s)); !ok {
			t.Fatalf("%s refused while the overflow bucket has attempts", s)
		}
	}
	if _, ok := th.Take(prefix(t, "198.51.100.3:1")); ok {
		t.Fatal("overflow bucket is not shared")
	}
	if th.Len() != 4 {
		t.Fatalf("len = %d after overflow, want 4", th.Len())
	}
	if _, ok := th.Take(prefix(t, "192.0.2.1:1")); !ok {
		t.Fatal("an entry was evicted by the overflow")
	}

	// Once entries have refilled, they carry no information and make room.
	c.Advance(3 * time.Minute)
	if _, ok := th.Take(prefix(t, "198.51.100.4:1")); !ok {
		t.Fatal("refused after pruning")
	}
	if th.Len() != 1 {
		t.Fatalf("len = %d after pruning, want 1", th.Len())
	}
}

// A full table is pruned at most once per interval, so that clients with
// ever new addresses cannot make every request walk the table.
func TestThrottlePrunesAtMostOncePerInterval(t *testing.T) {
	c := newClock()
	th := NewThrottle(2, time.Minute, 4, c.Now)
	for i := range 4 {
		// Empty each bucket, so that it takes two intervals to refill.
		p := prefix(t, "192.0.2."+string(rune('1'+i))+":1")
		th.Take(p)
		th.Take(p)
	}
	// At 1.5 intervals the entries have not refilled yet: the prune finds
	// nothing, and the new client goes to the overflow bucket.
	c.Advance(90 * time.Second)
	th.Take(prefix(t, "198.51.100.1:1"))
	if th.Len() != 4 {
		t.Fatalf("len = %d, want 4", th.Len())
	}
	// At 2 intervals the entries have refilled, but the last prune was only
	// half an interval ago.
	c.Advance(30 * time.Second)
	th.Take(prefix(t, "198.51.100.2:1"))
	if th.Len() != 4 {
		t.Fatalf("pruned again within one interval: len = %d", th.Len())
	}
	c.Advance(30 * time.Second)
	th.Take(prefix(t, "198.51.100.3:1"))
	if th.Len() != 1 {
		t.Fatalf("no prune after the interval: len = %d, want 1", th.Len())
	}
}

func TestThrottleConcurrentTakes(t *testing.T) {
	th := NewThrottle(DefaultBurst, time.Hour, 16, time.Now)
	client := prefix(t, "192.0.2.9:1")
	var granted atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if _, ok := th.Take(client); ok {
				granted.Add(1)
			}
		})
	}
	wg.Wait()
	if granted.Load() != DefaultBurst {
		t.Fatalf("granted %d attempts in parallel, want exactly %d", granted.Load(), DefaultBurst)
	}
}

type fixture struct {
	clock    *clock
	throttle *Throttle
	handler  http.Handler
	log      *bytes.Buffer
	reached  atomic.Int32
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{clock: newClock(), log: &bytes.Buffer{}}
	f.throttle = NewThrottle(3, 30*time.Second, 16, f.clock.Now)
	logger := slog.New(slog.NewTextHandler(f.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.reached.Add(1)
		w.WriteHeader(http.StatusNoContent)
	})
	f.handler = NewBasic(testUser, testPassword, f.throttle, &forwarded.Trust{
		Ranges: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, Header: forwarded.XForwardedFor,
	}, logger).Middleware(next)
	return f
}

func (f *fixture) do(remote string, setAuth func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	r.RemoteAddr = remote
	if setAuth != nil {
		setAuth(r)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func creds(user, password string) func(*http.Request) {
	return func(r *http.Request) { r.SetBasicAuth(user, password) }
}

func TestBasicAccepts(t *testing.T) {
	f := newFixture(t)
	resp := f.do("192.0.2.1:5000", creds(testUser, testPassword))
	if resp.Code != http.StatusNoContent || f.reached.Load() != 1 {
		t.Fatalf("status %d, reached %d", resp.Code, f.reached.Load())
	}
}

func TestBasicRejects(t *testing.T) {
	tests := map[string]func(*http.Request){
		"no credentials":    nil,
		"wrong password":    creds(testUser, testPassword+"x"),
		"wrong user":        creds("root", testPassword),
		"password prefix":   creds(testUser, testPassword[:len(testPassword)-1]),
		"empty":             creds("", ""),
		"swapped":           creds(testPassword, testUser),
		"case of user":      creds("Admin", testPassword),
		"not basic":         func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+testPassword) },
		"malformed base64":  func(r *http.Request) { r.Header.Set("Authorization", "Basic !!!") },
		"no colon":          func(r *http.Request) { r.Header.Set("Authorization", "Basic YWRtaW4=") },
		"password with NUL": creds(testUser, testPassword+"\x00"),
	}
	for name, setAuth := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			resp := f.do("192.0.2.1:5000", setAuth)
			if resp.Code != http.StatusUnauthorized || f.reached.Load() != 0 {
				t.Fatalf("status %d, reached %d; want 401 and not reached", resp.Code, f.reached.Load())
			}
			if got := resp.Header().Get("WWW-Authenticate"); got != challenge {
				t.Errorf("WWW-Authenticate = %q", got)
			}
		})
	}
}

func TestBasicThrottlesFailedAttempts(t *testing.T) {
	f := newFixture(t)
	const attacker, other = "192.0.2.66:4000", "198.51.100.7:4000"
	for i := range 3 {
		if resp := f.do(attacker, creds(testUser, "guess")); resp.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status %d", i+1, resp.Code)
		}
	}
	// Locked out: even the right password is refused without being checked.
	resp := f.do(attacker, creds(testUser, testPassword))
	if resp.Code != http.StatusTooManyRequests || f.reached.Load() != 0 {
		t.Fatalf("locked-out attempt: status %d, reached %d", resp.Code, f.reached.Load())
	}
	if got := resp.Header().Get("Retry-After"); got != "30" {
		t.Errorf("Retry-After = %q, want 30", got)
	}
	if resp.Header().Get("WWW-Authenticate") != "" {
		t.Error("429 carries a challenge")
	}
	// Requests without credentials make no guess and are not throttled.
	if resp := f.do(attacker, nil); resp.Code != http.StatusUnauthorized {
		t.Errorf("without credentials: status %d", resp.Code)
	}
	// Other clients are not affected.
	if resp := f.do(other, creds(testUser, testPassword)); resp.Code != http.StatusNoContent {
		t.Fatalf("other client: status %d", resp.Code)
	}

	f.clock.Advance(30 * time.Second)
	if resp := f.do(attacker, creds(testUser, testPassword)); resp.Code != http.StatusNoContent {
		t.Fatalf("after the interval: status %d", resp.Code)
	}
	// A successful sign-in restores the full burst.
	for i := range 3 {
		if resp := f.do(attacker, creds(testUser, "typo")); resp.Code != http.StatusUnauthorized {
			t.Fatalf("after success, attempt %d: status %d", i+1, resp.Code)
		}
	}
}

// Behind a trusted proxy, every client arrives from the proxy's address.
// The throttle counts the client the proxy reported, so that one attacker
// cannot lock out the analysts who come through the same proxy; from
// anyone else, the header is not believed.
func TestBasicThrottlesTheClientBehindATrustedProxy(t *testing.T) {
	f := newFixture(t)
	const proxy = "10.0.0.5:4000"
	via := func(client, password string) func(*http.Request) {
		return func(r *http.Request) {
			r.Header.Set("X-Forwarded-For", client)
			r.SetBasicAuth(testUser, password)
		}
	}
	for range 3 {
		f.do(proxy, via("192.0.2.66", "guess"))
	}
	if resp := f.do(proxy, via("192.0.2.66", testPassword)); resp.Code != http.StatusTooManyRequests {
		t.Fatalf("attacker behind the proxy: status %d", resp.Code)
	}
	if resp := f.do(proxy, via("198.51.100.7", testPassword)); resp.Code != http.StatusNoContent {
		t.Fatalf("analyst behind the same proxy: status %d", resp.Code)
	}
	// The attacker cannot escape by naming another client to the left:
	// the proxy appends the address it saw.
	if resp := f.do(proxy, via("198.51.100.7, 192.0.2.66", testPassword)); resp.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed list: status %d", resp.Code)
	}
	// A report that names no client does not reach the check and adds no
	// count: otherwise the attacker would get the proxy's share of guesses,
	// and could use it up for whoever comes without a report.
	before := f.throttle.Len()
	for _, broken := range []string{"garbage", "unknown", "192.0.2.66, x"} {
		if resp := f.do(proxy, via(broken, testPassword)); resp.Code != http.StatusUnauthorized || f.reached.Load() != 1 {
			t.Fatalf("report %q: status %d, reached %d", broken, resp.Code, f.reached.Load())
		}
	}
	if f.throttle.Len() != before {
		t.Errorf("a report without a client added a count: %d entries, before %d", f.throttle.Len(), before)
	}
	// Without any forwarding header, the trusted peer is the client.
	if resp := f.do(proxy, creds(testUser, testPassword)); resp.Code != http.StatusNoContent {
		t.Fatalf("trusted peer without a report: status %d", resp.Code)
	}
	// An untrusted peer is counted by its own address, whatever it sends.
	const direct = "203.0.113.1:4000"
	for range 3 {
		f.do(direct, via("198.51.100.1", "guess"))
	}
	if resp := f.do(direct, via("198.51.100.2", testPassword)); resp.Code != http.StatusTooManyRequests {
		t.Fatalf("untrusted peer escaped its count: status %d", resp.Code)
	}
	if !strings.Contains(f.log.String(), "192.0.2.66/32") {
		t.Errorf("log does not name the client behind the proxy: %q", f.log.String())
	}
}

func TestBasicRequestsWithoutCredentialsAreFree(t *testing.T) {
	f := newFixture(t)
	for range 10 {
		f.do("192.0.2.1:1", nil)
	}
	if resp := f.do("192.0.2.1:1", creds(testUser, testPassword)); resp.Code != http.StatusNoContent {
		t.Fatalf("sign-in after requests without credentials: status %d", resp.Code)
	}
	if f.throttle.Len() != 0 {
		t.Errorf("throttle holds %d entries", f.throttle.Len())
	}
}

func TestBasicLogsNoSecrets(t *testing.T) {
	f := newFixture(t)
	guess := "guess-\x1b[31m-" + testPassword
	f.do("192.0.2.1:1", creds("user\x1b]0;x\x07", guess))
	for range 3 {
		f.do("192.0.2.1:1", creds(testUser, guess))
	}
	out := f.log.String()
	if !strings.Contains(out, "sign-in failed") || !strings.Contains(out, "192.0.2.1/32") {
		t.Fatalf("log lacks the failure: %q", out)
	}
	for _, secret := range []string{testPassword, "guess-", "user", "\x1b", "Basic "} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q: %q", secret, out)
		}
	}
}

func TestBasicFailsClosedWithoutIP(t *testing.T) {
	f := newFixture(t)
	resp := f.do("@", creds(testUser, testPassword))
	if resp.Code != http.StatusUnauthorized || f.reached.Load() != 0 {
		t.Fatalf("status %d, reached %d", resp.Code, f.reached.Load())
	}
}
