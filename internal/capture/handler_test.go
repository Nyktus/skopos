// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/store"
)

// requestsForNotFound cover methods, bodies and forms that net/http treats
// differently. Every request that is not recorded must get the same bytes.
var requestsForNotFound = map[string]string{
	"GET root":          "GET / HTTP/1.1\r\nHost: a\r\n\r\n",
	"POST with body":    "POST /test HTTP/1.1\r\nHost: a\r\nContent-Length: 5\r\n\r\nhello",
	"PUT with query":    "PUT /a/b?c=d&c=e HTTP/1.1\r\nHost: b.example\r\nContent-Length: 2\r\n\r\n{}",
	"DELETE":            "DELETE /x HTTP/1.1\r\nHost: a\r\n\r\n",
	"custom method":     "FROBNICATE /x HTTP/1.1\r\nHost: a\r\n\r\n",
	"OPTIONS star":      "OPTIONS * HTTP/1.1\r\nHost: a\r\n\r\n",
	"OPTIONS path":      "OPTIONS /x HTTP/1.1\r\nHost: a\r\nOrigin: http://evil.example\r\nAccess-Control-Request-Method: PUT\r\n\r\n",
	"CONNECT":           "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n",
	"absolute form":     "GET http://example.com/admin HTTP/1.1\r\nHost: example.com\r\n\r\n",
	"credentials":       "GET /api/health HTTP/1.1\r\nHost: localhost\r\nAuthorization: Basic YWRtaW46eA==\r\n\r\n",
	"encoded path":      "GET /%2e%2e/%00/%ff?x=%0d%0a HTTP/1.1\r\nHost: a\r\n\r\n",
	"chunked body":      "POST /x HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n5\r\nhello\r\n0\r\n\r\n",
	"expect continue":   "POST /x HTTP/1.1\r\nHost: a\r\nExpect: 100-continue\r\nContent-Length: 3\r\n\r\n",
	"keep-alive asked":  "GET /x HTTP/1.1\r\nHost: a\r\nConnection: keep-alive\r\n\r\n",
	"pipelined":         "GET /x HTTP/1.1\r\nHost: a\r\n\r\nGET /y HTTP/1.1\r\nHost: a\r\n\r\n",
	"accept JSON":       "GET /x HTTP/1.1\r\nHost: a\r\nAccept: application/json\r\nAccept-Encoding: gzip\r\n\r\n",
	"upgrade websocket": "GET /ws HTTP/1.1\r\nHost: a\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", // gitleaks:allow (sample nonce from RFC 6455)
	// A large unread body is where net/http would differ if connections
	// were kept alive: it closes them only when the body is too large to
	// skip.
	"large body": "POST /x HTTP/1.1\r\nHost: a\r\nContent-Length: 400000\r\n\r\n" + strings.Repeat("x", 400000),
}

func checkNotFound(t *testing.T, e *env, raw string) {
	t.Helper()
	if got := e.send(raw); got != notFound {
		t.Errorf("response\n%q\nwant\n%q", got, notFound)
	}
}

// shortReads keeps requests that announce a body they never send from
// holding a test for the default read timeout.
func shortReads(o *capture.Options) { o.ReadTimeout = 500 * time.Millisecond }

func TestIdenticalNotFoundWithoutGroups(t *testing.T) {
	e := newEnv(t, withOptions(shortReads))
	for name, raw := range requestsForNotFound {
		t.Run(name, func(t *testing.T) { checkNotFound(t, e, raw) })
	}
	// For HTTP/1.0 net/http leaves out "Connection: close", which HTTP/1.0
	// implies; the rest matches.
	got := e.send("GET /x HTTP/1.0\r\nHost: a\r\n\r\n")
	if want := strings.Replace(strings.Replace(notFound, "HTTP/1.1", "HTTP/1.0", 1), "Connection: close\r\n", "", 1); got != want {
		t.Errorf("HTTP/1.0 response %q", got)
	}
	drops := e.drops()
	if n := drops[dropKey{store.DropNoGroup, 0}]; n != int64(len(requestsForNotFound))+1 {
		t.Errorf("no_group count = %d, want %d: %v", n, len(requestsForNotFound)+1, drops)
	}
}

// TestIdenticalNotFoundForEveryState: a sender cannot tell a stopped group,
// a full window, a full queue or a full store from no group at all.
func TestIdenticalNotFoundForEveryState(t *testing.T) {
	gate := &blockingStore{entered: make(chan struct{}, 1), release: make(chan struct{})}
	e := newEnv(t,
		withOptions(func(o *capture.Options) { o.QueueSize = 1; shortReads(o) }),
		withStore(func(s store.Store) store.Store { gate.Store = s; return gate }))
	defer close(gate.release)
	storage := newEnv(t, withOptions(func(o *capture.Options) { o.MaxStorageBytes = 1; shortReads(o) }))
	storage.group("/", 25, 200, "")
	for name, raw := range requestsForNotFound {
		t.Run("/storage/"+name, func(t *testing.T) { checkNotFound(t, storage, raw) })
	}

	stopped := e.group("/stopped", 25, 200, "")
	if err := e.svc.Stop(t.Context(), stopped.ID); err != nil {
		t.Fatal(err)
	}
	e.group("/full", 1, 200, "")
	e.group("/queued", 25, 200, "")
	if got := e.send("GET /full HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) != http.StatusOK {
		t.Fatalf("first request to /full: %q", got)
	}
	// The writer takes the first request and blocks in the store; the
	// next one fills the queue of one.
	<-gate.entered
	if got := e.send("GET /queued HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) != http.StatusOK {
		t.Fatalf("request that fills the queue: %q", got)
	}

	for _, prefix := range []string{"/stopped", "/full", "/queued", "/none"} {
		for name, raw := range requestsForNotFound {
			raw = strings.Replace(raw, " /", " "+prefix+"/", 1)
			t.Run(prefix+"/"+name, func(t *testing.T) { checkNotFound(t, e, raw) })
		}
	}
}

func TestRecordsRequest(t *testing.T) {
	e := newEnv(t)
	g := e.group("/hook", 25, 201, "ok")
	head := "POST /hook/a%2Fb?x=1&x=2 HTTP/1.1\r\nHost: Example.COM:80\r\nX-Dup: 1\r\nx-dup: 2\r\nContent-Length: 7\r\nCookie: a=1; b=2\r\n\r\n"
	got := e.send(head + "{\"a\":1}")
	if status(got) != http.StatusCreated || !strings.HasSuffix(got, "\r\n\r\nok") || !strings.Contains(got, "Connection: close\r\n") {
		t.Fatalf("response %q", got)
	}
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests stored", len(reqs))
	}
	r := reqs[0]
	if string(r.Head) != head || string(r.Body) != "{\"a\":1}" || r.HeadSize != int64(len(head)) ||
		r.BodySize != 7 || !r.BodySizeExact || r.BodyStored != 7 || r.TrailingSize != 0 || len(r.Trailing) != 0 {
		t.Errorf("raw bytes: head %q body %q sizes %d/%d/%v trailing %d", r.Head, r.Body, r.HeadSize, r.BodySize, r.BodySizeExact, r.TrailingSize)
	}
	if string(r.Method) != "POST" || string(r.Target) != "/hook/a%2Fb?x=1&x=2" || string(r.Proto) != "HTTP/1.1" ||
		string(r.Path) != "/hook/a/b" || string(r.Host) != "Example.COM:80" {
		t.Errorf("request line %q %q %q path %q host %q", r.Method, r.Target, r.Proto, r.Path, r.Host)
	}
	if r.GroupID != g.ID || r.ResponseStatus != 201 || r.ParseError != "" || !strings.HasPrefix(r.PeerAddr, "127.0.0.1:") {
		t.Errorf("group %d status %d error %q peer %q", r.GroupID, r.ResponseStatus, r.ParseError, r.PeerAddr)
	}
	if r.ReceivedAt.IsZero() || time.Since(r.ReceivedAt) > time.Minute {
		t.Errorf("received at %v", r.ReceivedAt)
	}
}

func TestRecordsChunkedBodyAsOnTheWire(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	body := "5;ext=1\r\nhello\r\n6\r\n world\r\n0\r\nX-Trailer: t\r\n\r\n"
	// Content-Length together with chunked: net/http follows the chunked
	// framing, and so does Skopos, keeping both headers in the head.
	smuggled := "GET /admin HTTP/1.1\r\nHost: a\r\n\r\n"
	head := "POST /c HTTP/1.1\r\nHost: a\r\nContent-Length: 4\r\nTransfer-Encoding: chunked\r\n\r\n"
	if got := e.send(head + body + smuggled); status(got) != http.StatusOK {
		t.Fatalf("response %q", got)
	}
	r := e.requests()[0]
	if string(r.Head) != head || string(r.Body) != body || r.BodySize != int64(len(body)) || !r.BodySizeExact {
		t.Errorf("head %q body %q size %d exact %v", r.Head, r.Body, r.BodySize, r.BodySizeExact)
	}
	if string(r.Trailing) != smuggled || r.TrailingSize != int64(len(smuggled)) {
		t.Errorf("trailing %q size %d", r.Trailing, r.TrailingSize)
	}
	if r.ParseError != "" {
		t.Errorf("parse error %q", r.ParseError)
	}
}

func TestTrailingBytesAfterRequestWithoutBody(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	second := "GET /second HTTP/1.1\r\nHost: a\r\n\r\n"
	if got := e.send("GET /first HTTP/1.1\r\nHost: a\r\n\r\n" + second); status(got) != http.StatusOK {
		t.Fatalf("response %q", got)
	}
	r := e.requests()[0]
	if string(r.Target) != "/first" || string(r.Trailing) != second || len(r.Body) != 0 || r.BodySize != 0 || !r.BodySizeExact {
		t.Errorf("target %q trailing %q body %q", r.Target, r.Trailing, r.Body)
	}
}

// TestTrailingBytesAsRead: trailing bytes are what net/http read ahead
// before the answer, not everything the client sent afterwards.
func TestTrailingBytesAsRead(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	trailing := strings.Repeat("t", 3*store.MaxTrailingBytes)
	if got := e.send("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 3\r\n\r\nabc" + trailing); status(got) != http.StatusOK {
		t.Fatalf("response %q", got)
	}
	r := e.requests()[0]
	if len(r.Trailing) == 0 || len(r.Trailing) > store.MaxTrailingBytes || r.TrailingSize < int64(len(r.Trailing)) ||
		!strings.HasPrefix(trailing, string(r.Trailing)) || string(r.Body) != "abc" {
		t.Errorf("trailing %d bytes of %d, body %q", len(r.Trailing), r.TrailingSize, r.Body)
	}
}

func TestBodyTruncatedWithRealSize(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxBodyBytes = 16 }))
	e.group("/", 25, 200, "")
	body := strings.Repeat("0123456789", 100)
	if got := e.send(fmt.Sprintf("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n%s", len(body), body)); status(got) != http.StatusOK {
		t.Fatalf("response %q", got)
	}
	r := e.requests()[0]
	if string(r.Body) != body[:16] || r.BodyStored != 16 || r.BodySize != 1000 || !r.BodySizeExact {
		t.Errorf("body %q stored %d size %d exact %v", r.Body, r.BodyStored, r.BodySize, r.BodySizeExact)
	}
}

func TestReadLimitGivesLowerBound(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxBodyBytes, o.MaxReadBytes = 8, 1000 }))
	e.group("/", 25, 202, "")
	conn := e.dial()
	defer func() { _ = conn.Close() }()
	// Announce far more than the read limit and send more than it, but
	// not all: Skopos must answer without waiting for the rest.
	if _, err := fmt.Fprintf(conn, "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 1000000\r\n\r\n%s", strings.Repeat("y", 50000)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 12)
	if _, err := conn.Read(buf); err != nil || status(string(buf)) != http.StatusAccepted {
		t.Fatalf("response %q: %v", buf, err)
	}
	r := e.requests()[0]
	if r.BodySizeExact || r.BodySize < 1000 || r.BodyStored != 8 || r.ParseError != "" {
		t.Errorf("size %d exact %v stored %d error %q", r.BodySize, r.BodySizeExact, r.BodyStored, r.ParseError)
	}
}

func TestBodyCutShort(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) {
		o.ReadTimeout = 300 * time.Millisecond
		o.ReadHeaderTimeout = 300 * time.Millisecond
	}))
	e.group("/", 25, 200, "")
	conn := e.dial()
	if _, err := conn.Write([]byte("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 10\r\n\r\nabc")); err != nil {
		t.Fatal(err)
	}
	// The read timeout ends the body; the request is recorded with what
	// came.
	_, _ = conn.Read(make([]byte, 1))
	_ = conn.Close()
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	if r := reqs[0]; string(r.Body) != "abc" || r.BodySize != 3 || r.BodySizeExact || r.ParseError != capture.ErrBodyIncomplete {
		t.Errorf("body %q size %d exact %v error %q", r.Body, r.BodySize, r.BodySizeExact, r.ParseError)
	}
}

func TestChunkedRejectedByNetHTTP(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	// LF alone after a chunk size: the own scanner accepts it, net/http
	// does not.
	body := "3\nabc\r\n0\r\n\r\n"
	e.send("POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n" + body)
	r := e.requests()[0]
	if r.ParseError != capture.ErrBodyRejected || !bytes.HasPrefix([]byte(body), r.Body) {
		t.Errorf("error %q body %q", r.ParseError, r.Body)
	}
}

func TestChunkedMalformed(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	body := "zz\r\nabc\r\n0\r\n\r\n"
	e.send("POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n" + body)
	r := e.requests()[0]
	if r.ParseError != capture.ErrChunked || r.BodySizeExact || string(r.Body) != body {
		t.Errorf("error %q exact %v body %q", r.ParseError, r.BodySizeExact, r.Body)
	}
}

type outcome int

const (
	recorded     outcome = iota // answered by the group, stored unchanged
	rejected                    // answered by net/http, stored with its bytes
	rejectedLost                // answered by net/http, matches no group
	noGroup                     // reached the handler but matches no group
)

// TestHostileInput: whatever arrives, the process answers or closes, and a
// request that reaches a group keeps its bytes unchanged. What net/http
// rejects gets its answer and is recorded all the same.
func TestHostileInput(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want outcome
	}{
		"invalid UTF-8":            {"GET /h/\xff\xfe HTTP/1.1\r\nHost: a\r\nX: \xc3\x28\r\n\r\n", recorded},
		"high bytes":               {"GET /h HTTP/1.1\r\nHost: a\r\nX: \x80\xff\r\n\r\n", recorded},
		"DEL in value":             {"GET /h HTTP/1.1\r\nHost: a\r\nX: a\x7f\r\n\r\n", rejected},
		"tab in value":             {"GET /h HTTP/1.1\r\nHost: a\r\nX: a\tb\r\n\r\n", recorded},
		"duplicate Content-Length": {"POST /h HTTP/1.1\r\nHost: a\r\nContent-Length: 2\r\nContent-Length: 2\r\n\r\nab", recorded},
		"obs-fold":                 {"GET /h HTTP/1.1\r\nHost: a\r\nX: 1\r\n 2\r\n\r\n", recorded},
		"bare LF":                  {"GET /h HTTP/1.1\nHost: a\nX: y\n\n", recorded},
		"escape sequence in value": {"GET /h HTTP/1.1\r\nHost: a\r\nX: \x1b[31mred\x07\r\n\r\n", rejected},
		"NUL in value":             {"GET /h HTTP/1.1\r\nHost: a\r\nX: a\x00b\r\n\r\n", rejected},
		"NUL in target":            {"GET /h/\x00 HTTP/1.1\r\nHost: a\r\n\r\n", rejected},
		"CR in value":              {"GET /h HTTP/1.1\r\nHost: a\r\nX: a\rb\r\n\r\n", rejected},
		"space before colon":       {"GET /h HTTP/1.1\r\nHost: a\r\nX : y\r\n\r\n", rejected},
		"differing Content-Length": {"POST /h HTTP/1.1\r\nHost: a\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab", rejected},
		"two Host headers":         {"GET /h HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n", rejected},
		"gzip transfer coding":     {"POST /h HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: gzip\r\n\r\n", rejected},
		"unknown expectation":      {"POST /h HTTP/1.1\r\nHost: a\r\nExpect: x\r\nContent-Length: 1\r\n\r\nz", rejected},
		"HTTP/3.0":                 {"GET /h HTTP/3.0\r\nHost: a\r\n\r\n", rejected},
		"no Host":                  {"GET /h HTTP/1.1\r\n\r\n", rejected},
		"smuggled request":         {"POST /h HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked, identity\r\n\r\n0\r\n\r\nGET /admin HTTP/1.1\r\n\r\n", rejected},
		// Without a target, only a group on "/" matches.
		"TLS handshake": {"\x16\x03\x01\x02\x00\x01\x00\x01\xfc\x03\x03\r\n\r\n", rejectedLost},
		// net/http passes "PRI *" to the handler; "*" matches only "/".
		"h2c prior knowledge": {"PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n", noGroup},
	}
	e := newEnv(t)
	g := e.group("/h", 100, 200, "")
	want := map[outcome]int{}
	answers := map[string]int{}
	for name, tc := range cases {
		want[tc.want]++
		got := e.send(tc.raw)
		code := status(got)
		answers[tc.raw] = code
		switch tc.want {
		case recorded:
			if code != http.StatusOK {
				t.Errorf("%s: want it recorded, got %q", name, got)
			}
		case rejected, rejectedLost:
			if code < 400 || code > 505 || code == http.StatusNotFound {
				t.Errorf("%s: want net/http to reject it, got %q", name, got)
			}
		case noGroup:
			if got != notFound {
				t.Errorf("%s: want the 404, got %q", name, got)
			}
		}
	}
	reqs := e.requests()
	if len(reqs) != want[recorded]+want[rejected] {
		t.Errorf("%d recorded, want %d", len(reqs), want[recorded]+want[rejected])
	}
	for _, r := range reqs {
		found := false
		for _, tc := range cases {
			switch {
			case tc.want == recorded && tc.raw == string(r.Head)+string(r.Body) && r.ParseError == "":
				found = true
			case tc.want == rejected && tc.raw == string(r.Head)+string(r.Trailing):
				found = r.ParseError == capture.ErrRequestRejected && r.ResponseStatus == answers[tc.raw] &&
					len(r.Body) == 0 && r.BodySize == 0 && r.HeadSize == int64(len(r.Head)) &&
					r.TrailingSize == int64(len(r.Trailing)) && r.GroupID == g.ID
			}
			if found {
				break
			}
		}
		if !found {
			t.Errorf("stored %q + %q + %q (%q, status %d) matches no request as sent", r.Head, r.Body, r.Trailing, r.ParseError, r.ResponseStatus)
		}
	}
	d := e.drops()
	if d[dropKey{store.DropNoGroup, 0}] != int64(want[noGroup]+want[rejectedLost]) || d[dropKey{store.DropMalformed, 0}] != 0 {
		t.Errorf("drops %v, want %d without group", d, want[noGroup]+want[rejectedLost])
	}
}

// TestRejectedRecordedAsRead: a request that net/http rejects is matched by
// the target and Host field as the own parser read them, and stored with
// the answer net/http gave.
func TestRejectedRecordedAsRead(t *testing.T) {
	e := newEnv(t)
	e.group("/other", 25, 200, "")
	g := e.svc
	hosted, err := g.Create(t.Context(), store.GroupSpec{
		PathPrefix: "/api", Host: "shop.example", Limit: 25,
		Response: store.Response{Responder: store.ResponderStatic, Status: 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Start(t.Context(), hosted.ID); err != nil {
		t.Fatal(err)
	}
	head := "POST /api/%2e%2e/x?q=1 HTTP/1.1\r\nHost: shop.example\r\nHost: evil.example\r\nContent-Length: 4\r\n\r\n"
	got := e.send(head + "body")
	if want := "HTTP/1.1 400 Bad Request\r\nContent-Type: text/plain; charset=utf-8\r\nConnection: close\r\n\r\n400 Bad Request"; got != want {
		t.Errorf("answer %q, want the one of net/http", got)
	}
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d stored", len(reqs))
	}
	r := reqs[0]
	if r.GroupID != hosted.ID || string(r.Method) != "POST" || string(r.Target) != "/api/%2e%2e/x?q=1" || string(r.Proto) != "HTTP/1.1" ||
		string(r.Path) != "/api/../x" || string(r.Host) != "shop.example" || !strings.HasPrefix(r.PeerAddr, "127.0.0.1:") {
		t.Errorf("group %d request line %q %q %q path %q host %q peer %q", r.GroupID, r.Method, r.Target, r.Proto, r.Path, r.Host, r.PeerAddr)
	}
	if string(r.Head) != head || string(r.Trailing) != "body" || r.TrailingSize != 4 || r.BodySize != 0 || !r.BodySizeExact ||
		r.ParseError != capture.ErrRequestRejected || r.ResponseStatus != http.StatusBadRequest || r.ReceivedAt.IsZero() {
		t.Errorf("head %q trailing %q (%d) body %d/%v code %q status %d", r.Head, r.Trailing, r.TrailingSize, r.BodySize, r.BodySizeExact, r.ParseError, r.ResponseStatus)
	}
	stored, pending := e.srv.Usage()
	if stored != int64(len(head)+4) || pending != 0 {
		t.Errorf("usage %d stored, %d pending", stored, pending)
	}
}

// TestHugeHeadIsRecorded: a head beyond the limit gets the 431 of net/http
// and is recorded with the bytes that were kept and the size that arrived.
func TestHugeHeadIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	raw := "GET /big HTTP/1.1\r\nHost: a\r\nX: " + strings.Repeat("a", 64<<10) + "\r\n\r\n"
	got := e.send(raw)
	if status(got) != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("response %q", got)
	}
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d stored", len(reqs))
	}
	r := reqs[0]
	o := defaultOptions()
	if !strings.HasPrefix(raw, string(r.Head)) || len(r.Head) < o.MaxHeaderBytes || len(r.Head) > o.MaxHeaderBytes+o.HeaderSlack ||
		r.HeadSize < int64(len(r.Head)) || r.TrailingSize != 0 || string(r.Path) != "/big" ||
		r.ParseError != capture.ErrRequestRejected || r.ResponseStatus != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("head %d of %d bytes, trailing %d, path %q, code %q, status %d", len(r.Head), r.HeadSize, r.TrailingSize, r.Path, r.ParseError, r.ResponseStatus)
	}
	if d := e.drops(); len(d) != 0 {
		t.Errorf("drops %v", d)
	}
}

// TestRejectedAnswerArrives: net/http half-closes a connection with unread
// bytes before it closes it, so that the client reads the answer and the end
// of the connection instead of a reset.
func TestRejectedAnswerArrives(t *testing.T) {
	e := newEnv(t)
	conn := e.dial()
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: a\r\nX: " + strings.Repeat("a", 64<<10) + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil || status(string(got)) != http.StatusRequestHeaderFieldsTooLarge {
		t.Errorf("answer %q, error %v", got, err)
	}
}

// TestHalfClosedHeadIsRecorded: a client that stops writing in the middle
// of the head gets the 400 of net/http, and the head is recorded as far as
// it arrived.
func TestHalfClosedHeadIsRecorded(t *testing.T) {
	e := newEnv(t)
	e.group("/", 25, 200, "")
	conn := e.dial()
	defer func() { _ = conn.Close() }()
	part := "GET /half HTTP/1.1\r\nHost: a\r\nX-"
	if _, err := conn.Write([]byte(part)); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(conn)
	if err != nil && !isReset(err) {
		t.Fatal(err)
	}
	if status(string(got)) != http.StatusBadRequest {
		t.Errorf("answer %q", got)
	}
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d stored", len(reqs))
	}
	if r := reqs[0]; string(r.Head) != part || r.HeadSize != int64(len(part)) || string(r.Path) != "/half" ||
		r.ParseError != capture.ErrRequestRejected || r.ResponseStatus != http.StatusBadRequest {
		t.Errorf("head %q (%d) path %q code %q status %d", r.Head, r.HeadSize, r.Path, r.ParseError, r.ResponseStatus)
	}
}

// requestsRejected are requests that net/http answers itself, with every
// answer it has.
var requestsRejected = map[string]string{
	"control character":        "GET / HTTP/1.1\r\nHost: a\r\nX: a\x01b\r\n\r\n",
	"space before colon":       "GET / HTTP/1.1\r\nHost: a\r\nX : y\r\n\r\n",
	"two Host headers":         "GET / HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n",
	"differing Content-Length": "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 1\r\nContent-Length: 2\r\n\r\nab",
	"gzip transfer coding":     "POST / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: gzip\r\n\r\nzz",
	"unknown expectation":      "POST / HTTP/1.1\r\nHost: a\r\nExpect: x\r\nContent-Length: 1\r\n\r\nz",
	"HTTP/3.0":                 "GET / HTTP/3.0\r\nHost: a\r\n\r\n",
	"huge head":                "GET / HTTP/1.1\r\nHost: a\r\nX: " + strings.Repeat("a", 64<<10) + "\r\n\r\n",
}

// TestRejectedAnsweredAlikeForEveryState: net/http answers a rejected
// request before any group is asked, so the answer is the same whether a
// group records it, is stopped or full, or none matches, and whether the
// store or the queue is full.
func TestRejectedAnsweredAlikeForEveryState(t *testing.T) {
	base := newEnv(t)
	want := map[string]string{}
	codes := map[int]bool{}
	for name, raw := range requestsRejected {
		want[name] = base.send(raw)
		codes[status(want[name])] = true
	}
	for _, code := range []int{400, 417, 431, 501, 505} {
		if !codes[code] {
			t.Errorf("no request got %d: %v", code, codes)
		}
	}
	check := func(t *testing.T, e *env, prefix string) {
		t.Helper()
		for name, raw := range requestsRejected {
			raw = strings.Replace(raw, " /", " "+prefix+"/", 1)
			if got := e.send(raw); got != want[name] {
				t.Errorf("%s %s: answer\n%q\nwant\n%q", prefix, name, got, want[name])
			}
		}
	}

	running := newEnv(t)
	recording := running.group("/", 100, 200, "")
	check(t, running, "")

	states := newEnv(t)
	stopped := states.group("/stopped", 25, 200, "")
	if err := states.svc.Stop(t.Context(), stopped.ID); err != nil {
		t.Fatal(err)
	}
	full := states.group("/full", 1, 200, "")
	if got := states.send("GET /full HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) != http.StatusOK {
		t.Fatalf("first request to /full: %q", got)
	}
	for _, prefix := range []string{"/stopped", "/full", "/none"} {
		check(t, states, prefix)
	}

	// With a limit of one, a place that is not given back would turn the
	// next request away as limit_reached.
	storage := newEnv(t, withOptions(func(o *capture.Options) { o.MaxStorageBytes = 1 }))
	tight := storage.group("/", 1, 200, "")
	check(t, storage, "")

	gate := &blockingStore{entered: make(chan struct{}, 1), release: make(chan struct{})}
	queue := newEnv(t,
		withOptions(func(o *capture.Options) { o.QueueSize = 1 }),
		withStore(func(s store.Store) store.Store { gate.Store = s; return gate }))
	queued := queue.group("/", 25, 200, "")
	if got := queue.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) != http.StatusOK {
		t.Fatalf("first request: %q", got)
	}
	<-gate.entered
	if got := queue.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) != http.StatusOK {
		t.Fatalf("request that fills the queue: %q", got)
	}
	check(t, queue, "")
	// A rejected request is recorded when its connection closes, which
	// can be after the client read the answer: the queue must stay full
	// until every connection is closed.
	queue.closeConnections()
	close(gate.release)

	n := int64(len(requestsRejected))
	if reqs := running.requests(); int64(len(reqs)) != n {
		t.Errorf("running group recorded %d of %d", len(reqs), n)
	} else {
		for _, r := range reqs {
			if r.GroupID != recording.ID || r.ParseError != capture.ErrRequestRejected || r.ResponseStatus < 400 {
				t.Errorf("group %d code %q status %d", r.GroupID, r.ParseError, r.ResponseStatus)
			}
		}
	}
	d := states.drops()
	if d[dropKey{store.DropGroupStopped, stopped.ID}] != n || d[dropKey{store.DropLimitReached, full.ID}] != n || d[dropKey{store.DropNoGroup, 0}] != n {
		t.Errorf("drops %v, want %d each", d, n)
	}
	if d := storage.drops(); d[dropKey{store.DropStorageFull, tight.ID}] != n || len(d) != 1 {
		t.Errorf("drops %v", d)
	}
	if d := queue.drops(); d[dropKey{store.DropQueueFull, queued.ID}] != n {
		t.Errorf("drops %v", d)
	}
	for _, e := range []*env{base, running, states, storage, queue} {
		if stored, pending := e.srv.Usage(); pending != 0 {
			t.Errorf("%d bytes stay reserved (%d stored)", pending, stored)
		}
	}
}

// TestSlowlorisIsCutOff: a client that sends its head slowly is closed at
// the header timeout and counted as incomplete.
func TestSlowlorisIsCutOff(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) { o.ReadHeaderTimeout = 200 * time.Millisecond }))
	e.group("/", 25, 200, "")
	conn := e.dial()
	defer func() { _ = conn.Close() }()
	start := time.Now()
	for _, part := range []string{"GET / HT", "TP/1.1\r\n", "X-a: 1\r\n", "X-b: 2\r\n", "X-c: 3\r\n", "X-d: 4\r\n"} {
		if _, err := conn.Write([]byte(part)); err != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Error("the server answered a head it never got whole")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("connection lasted %v", d)
	}
	if d := e.drops(); d[dropKey{store.DropIncomplete, 0}] != 1 {
		t.Errorf("drops %v", d)
	}
}

func TestEmptyConnectionIsNotCounted(t *testing.T) {
	e := newEnv(t)
	_ = e.dial().Close()
	time.Sleep(50 * time.Millisecond)
	if d := e.drops(); len(d) != 0 {
		t.Errorf("drops %v", d)
	}
}

func TestConnectionLimit(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxConnections = 1 }))
	e.group("/", 25, 200, "")
	hold := e.dial()
	if _, err := hold.Write([]byte("GET / HTTP/1.1\r\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	// The second connection is accepted and closed at once.
	if got := e.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n"); got != "" {
		t.Errorf("second connection got %q", got)
	}
	// Once the first is done, connections are served again.
	if _, err := hold.Write([]byte("Host: a\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 12)
	if _, err := hold.Read(buf); err != nil || status(string(buf)) != http.StatusOK {
		t.Fatalf("held connection: %q %v", buf, err)
	}
	_ = hold.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if got := e.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n"); status(got) == http.StatusOK {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the connection slot was not given back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d := e.drops(); d[dropKey{store.DropConnectionLimit, 0}] < 1 {
		t.Errorf("drops %v", d)
	}
}

func TestQueueFullReleasesPlace(t *testing.T) {
	gate := &blockingStore{entered: make(chan struct{}, 1), release: make(chan struct{})}
	e := newEnv(t,
		withOptions(func(o *capture.Options) { o.QueueSize = 1 }),
		withStore(func(s store.Store) store.Store { gate.Store = s; return gate }))
	g := e.group("/", 3, 200, "")
	send := func() int { return status(e.send("GET / HTTP/1.1\r\nHost: a\r\n\r\n")) }
	if send() != http.StatusOK {
		t.Fatal("first request not recorded")
	}
	<-gate.entered // the writer holds the first request
	if send() != http.StatusOK {
		t.Fatal("second request not queued")
	}
	if code := send(); code != http.StatusNotFound {
		t.Fatalf("third request: %d with a full queue", code)
	}
	close(gate.release)
	// The place of the third request was given back: the window takes a
	// third request now.
	deadline := time.Now().Add(2 * time.Second)
	for send() != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("the place was not given back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	reqs := e.requests()
	if len(reqs) != 3 {
		t.Errorf("%d stored", len(reqs))
	}
	// Nothing stays reserved for the request that was turned away.
	var size int64
	for _, r := range reqs {
		size += int64(len(r.Head) + len(r.Body) + len(r.Trailing))
	}
	if stored, pending := e.srv.Usage(); stored != size || pending != 0 {
		t.Errorf("usage %d stored, %d pending; want %d, 0", stored, pending, size)
	}
	if d := e.drops(); d[dropKey{store.DropQueueFull, g.ID}] < 1 {
		t.Errorf("drops %v", d)
	}
}

func TestQueueBoundedByBytes(t *testing.T) {
	body := strings.Repeat("b", 600)
	req := fmt.Sprintf("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
	size := int64(len(req))
	// The queue holds one written request, and room for one more of the
	// largest size, but not a third.
	limit := 2*size + store.MaxTrailingBytes
	gate := &blockingStore{entered: make(chan struct{}, 1), release: make(chan struct{})}
	e := newEnv(t,
		withOptions(func(o *capture.Options) { o.QueueSize = 100; o.QueueMaxBytes = limit }),
		withStore(func(s store.Store) store.Store { gate.Store = s; return gate }))
	g := e.group("/", 100, 200, "")
	if code := status(e.send(req)); code != http.StatusOK {
		t.Fatalf("first: %d", code)
	}
	<-gate.entered
	if code := status(e.send(req)); code != http.StatusOK {
		t.Fatalf("second: %d", code)
	}
	if got := e.send(req); got != notFound {
		t.Fatalf("third: %q", got)
	}
	close(gate.release)
	if d := e.drops(); d[dropKey{store.DropQueueFull, g.ID}] != 1 {
		t.Errorf("drops %v", d)
	}
}

// TestStorageFull: a request is admitted when its largest possible size
// fits: head, stored body and trailing bytes. Once admitted, it counts with
// its real size.
func TestStorageFull(t *testing.T) {
	const head = "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 50\r\n\r\n"
	const size = int64(len(head) + 50)
	const largest = size + store.MaxTrailingBytes
	// Two requests fit with the largest size of the second; a third does
	// not.
	const limit = size + largest
	e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxStorageBytes = limit }))
	g := e.group("/", 25, 200, "")
	req := head + strings.Repeat("z", 50)
	if code := status(e.send(req)); code != http.StatusOK {
		t.Fatalf("first: %d", code)
	}
	if code := status(e.send(req)); code != http.StatusOK {
		t.Fatalf("second: %d", code)
	}
	if got := e.send(req); got != notFound {
		t.Fatalf("third: %q", got)
	}
	stored, pending := e.srv.Usage()
	if stored+pending != 2*size {
		t.Errorf("usage %d + %d, want %d", stored, pending, 2*size)
	}
	if n := len(e.requests()); n != 2 {
		t.Errorf("%d stored", n)
	}
	w, err := e.st.Groups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if w[0].Window == nil || w[0].Window.Captured != 2 {
		t.Errorf("window %+v: the turned-away request kept its place", w[0].Window)
	}
	if d := e.drops(); d[dropKey{store.DropStorageFull, g.ID}] != 1 {
		t.Errorf("drops %v", d)
	}
}

func TestChangedResumsStorage(t *testing.T) {
	req := "GET / HTTP/1.1\r\nHost: a\r\nX: " + strings.Repeat("p", 40) + "\r\n\r\n"
	// One request fits, a second does not.
	limit := 2*int64(len(req)) + store.MaxTrailingBytes - 1
	e := newEnv(t, withOptions(func(o *capture.Options) { o.MaxStorageBytes = limit }))
	g := e.group("/", 25, 200, "")
	if code := status(e.send(req)); code != http.StatusOK {
		t.Fatalf("first: %d", code)
	}
	if got := e.send(req); got != notFound {
		t.Fatalf("second: %q", got)
	}
	// Wait for the write, then delete the group: its bytes are free again.
	deadline := time.Now().Add(2 * time.Second)
	for stored, _ := e.srv.Usage(); stored == 0; stored, _ = e.srv.Usage() {
		if time.Now().After(deadline) {
			t.Fatal("not written")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := e.svc.Delete(t.Context(), g.ID); err != nil {
		t.Fatal(err)
	}
	if stored, _ := e.srv.Usage(); stored != 0 {
		t.Errorf("stored %d after deleting the group", stored)
	}
	e.group("/", 25, 200, "")
	if code := status(e.send(req)); code != http.StatusOK {
		t.Errorf("after delete: %d", code)
	}
}

// TestLimitUnderLoad: concurrent requests to a window record exactly its
// limit; every other one gets the 404 and is counted.
func TestLimitUnderLoad(t *testing.T) {
	e := newEnv(t)
	const limit, total = 10, 60
	g := e.group("/", limit, 200, "")
	var wg sync.WaitGroup
	codes := make(chan int, total)
	for range total {
		wg.Go(func() {
			codes <- status(e.send("POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 1\r\n\r\nx"))
		})
	}
	wg.Wait()
	close(codes)
	count := map[int]int{}
	for c := range codes {
		count[c]++
	}
	if count[http.StatusOK] != limit || count[http.StatusNotFound] != total-limit {
		t.Errorf("responses %v", count)
	}
	if n := len(e.requests()); n != limit {
		t.Errorf("%d stored", n)
	}
	if d := e.drops(); d[dropKey{store.DropLimitReached, g.ID}] != total-limit {
		t.Errorf("drops %v", d)
	}
}

// NotFound must not leak headers that a handler set before it gave up.
func TestNotFoundClearsHeaders(t *testing.T) {
	w := &recorder{header: http.Header{}}
	w.header.Set("X-Group", "secret")
	w.header.Set("Content-Type", "text/html")
	capture.NotFound(w)
	if w.header.Get("X-Group") != "" || w.header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("headers = %v", w.header)
	}
	if w.status != http.StatusNotFound || w.body.String() != "404 page not found\n" {
		t.Errorf("status %d, body %q", w.status, w.body.String())
	}
}

type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header         { return r.header }
func (r *recorder) WriteHeader(status int)      { r.status = status }
func (r *recorder) Write(b []byte) (int, error) { return r.body.Write(b) }
