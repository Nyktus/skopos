// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/httpx"
)

// startServer runs the capture handler on a real listener, because the
// identical 404 must hold for the bytes on the wire, including what net/http
// adds or answers on its own.
func startServer(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httpx.NewServer(capture.Handler(), httpx.Limits{
		MaxHeaderBytes:    8 << 10,
		ReadHeaderTimeout: 2 * time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      2 * time.Second,
		IdleTimeout:       2 * time.Second,
	}, slog.New(slog.DiscardHandler), "capture")
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return ln.Addr().String()
}

// roundTrip sends raw bytes and returns everything the server sends until it
// closes the connection, with the Date header removed.
func roundTrip(t *testing.T, addr, raw string) string {
	t.Helper()
	d := net.Dialer{Timeout: 2 * time.Second}
	conn, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, raw); err != nil {
		t.Fatal(err)
	}
	// Every request asks the server to close the connection; a timeout here
	// means it did not.
	resp, err := io.ReadAll(conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var out []string
	for line := range strings.SplitSeq(string(resp), "\r\n") {
		if !strings.HasPrefix(line, "Date: ") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\r\n")
}

func TestIdenticalNotFound(t *testing.T) {
	addr := startServer(t)
	requests := map[string]string{
		"GET root":          "GET / HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n",
		"POST with body":    "POST /test HTTP/1.1\r\nHost: a\r\nContent-Length: 5\r\nConnection: close\r\n\r\nhello",
		"PUT with query":    "PUT /a/b?c=d&c=e HTTP/1.1\r\nHost: b.example\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}",
		"DELETE":            "DELETE /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n",
		"PATCH":             "PATCH /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\nContent-Length: 0\r\n\r\n",
		"custom method":     "FROBNICATE /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n",
		"OPTIONS star":      "OPTIONS * HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n",
		"OPTIONS path":      "OPTIONS /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\nOrigin: http://evil.example\r\nAccess-Control-Request-Method: PUT\r\n\r\n",
		"CONNECT":           "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\nConnection: close\r\n\r\n",
		"absolute form":     "GET http://example.com/admin HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n",
		"credentials":       "GET /api/health HTTP/1.1\r\nHost: localhost\r\nAuthorization: Basic YWRtaW46eA==\r\nConnection: close\r\n\r\n",
		"encoded path":      "GET /%2e%2e/%00/%ff?x=%0d%0a HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n",
		"chunked body":      "POST /x HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n5\r\nhello\r\n0\r\n\r\n",
		"expect continue":   "POST /x HTTP/1.1\r\nHost: a\r\nExpect: 100-continue\r\nContent-Length: 3\r\nConnection: close\r\n\r\n",
		"HTTP/1.0":          "GET /x HTTP/1.0\r\nHost: a\r\n\r\n",
		"accept JSON":       "GET /x HTTP/1.1\r\nHost: a\r\nAccept: application/json\r\nAccept-Encoding: gzip\r\nConnection: close\r\n\r\n",
		"upgrade websocket": "GET /ws HTTP/1.1\r\nHost: a\r\nUpgrade: websocket\r\nConnection: Upgrade, close\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", // gitleaks:allow (sample nonce from RFC 6455)
	}
	want := roundTrip(t, addr, requests["GET root"])
	if !strings.HasPrefix(want, "HTTP/1.1 404 Not Found\r\n") || !strings.HasSuffix(want, "\r\n\r\n404 page not found\n") {
		t.Fatalf("reference response = %q", want)
	}
	// net/http writes header names in canonical form ("Www-Authenticate"),
	// so compare without case.
	for _, forbidden := range []string{"server:", "www-authenticate:", "allow:", "access-control-"} {
		if strings.Contains(strings.ToLower(want), forbidden) {
			t.Errorf("response contains %q: %q", forbidden, want)
		}
	}
	for name, raw := range requests {
		t.Run(name, func(t *testing.T) {
			got := roundTrip(t, addr, raw)
			// HTTP/1.0 has no persistent connections by default, so net/http
			// leaves out "Connection: close"; the rest must match.
			if strings.HasSuffix(name, "HTTP/1.0") {
				got = strings.Replace(got, "HTTP/1.0 404", "HTTP/1.1 404", 1)
				want := strings.Replace(want, "Connection: close\r\n", "", 1)
				if got != want {
					t.Errorf("response\n%q\nwant\n%q", got, want)
				}
				return
			}
			if got != want {
				t.Errorf("response\n%q\nwant\n%q", got, want)
			}
		})
	}
}

func TestNotFoundHead(t *testing.T) {
	addr := startServer(t)
	get := roundTrip(t, addr, "GET /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n")
	head := roundTrip(t, addr, "HEAD /x HTTP/1.1\r\nHost: a\r\nConnection: close\r\n\r\n")
	wantHead, _, _ := strings.Cut(get, "\r\n\r\n")
	if head != wantHead+"\r\n\r\n" {
		t.Errorf("HEAD response %q, want the head of GET %q", head, wantHead)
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
