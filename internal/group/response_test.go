// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

func TestCheckResponse(t *testing.T) {
	t.Parallel()
	ok := func() store.Response {
		return store.Response{Responder: store.ResponderStatic, Status: 200}
	}
	headers := func(hs ...store.Header) func(*store.Response) {
		return func(r *store.Response) { r.Headers = hs }
	}
	h := func(name, value string) store.Header { return store.Header{Name: name, Value: value} }

	many := make([]store.Header, MaxResponseHeaders)
	for i := range many {
		many[i] = h("X-A", "1")
	}
	valid := map[string]func(*store.Response){
		"default":        func(*store.Response) {},
		"status 599":     func(r *store.Response) { r.Status = 599 },
		"status 401":     func(r *store.Response) { r.Status = 401 },
		"204 empty":      func(r *store.Response) { r.Status = 204 },
		"body at limit":  func(r *store.Response) { r.Body = make([]byte, MaxResponseBodyBytes) },
		"binary body":    func(r *store.Response) { r.Body = []byte("\x00\xff") },
		"max headers":    headers(many...),
		"duplicates":     headers(h("Set-Cookie", "a=1"), h("Set-Cookie", "b=2")),
		"token chars":    headers(h("X-!#$%&'*+-.^_`|~09az", "v")),
		"name at limit":  headers(h(strings.Repeat("x", MaxHeaderNameBytes), "v")),
		"value at limit": headers(h("X-A", strings.Repeat("v", MaxHeaderValueBytes))),
		"empty value":    headers(h("X-A", "")),
		"tab inside":     headers(h("X-A", "a\tb")),
		"UTF-8 value":    headers(h("X-A", "äö")),
		"content type":   headers(h("content-type", "application/json")),
		"server":         headers(h("Server", "nginx")),
		"date":           headers(h("Date", "Thu, 01 Jan 1970 00:00:00 GMT")),
	}
	for name, mutate := range valid {
		r := ok()
		mutate(&r)
		if err := CheckResponse(r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	invalid := map[string]func(*store.Response){
		"responder":          func(r *store.Response) { r.Responder = "openapi" },
		"status 199":         func(r *store.Response) { r.Status = 199 },
		"status 600":         func(r *store.Response) { r.Status = 600 },
		"status 101":         func(r *store.Response) { r.Status = 101 },
		"body too big":       func(r *store.Response) { r.Body = make([]byte, MaxResponseBodyBytes+1) },
		"204 with body":      func(r *store.Response) { r.Status, r.Body = 204, []byte("x") },
		"304 with body":      func(r *store.Response) { r.Status, r.Body = 304, []byte("x") },
		"205 with body":      func(r *store.Response) { r.Status, r.Body = 205, []byte("x") },
		"too many headers":   headers(append(many, h("X-A", "1"))...),
		"empty name":         headers(h("", "v")),
		"name too long":      headers(h(strings.Repeat("x", MaxHeaderNameBytes+1), "v")),
		"name with space":    headers(h("X A", "v")),
		"name with colon":    headers(h("Trailer:X", "v")),
		"name with CR":       headers(h("X\rA", "v")),
		"name not ASCII":     headers(h("X-Ä", "v")),
		"value too long":     headers(h("X-A", strings.Repeat("v", MaxHeaderValueBytes+1))),
		"value with CRLF":    headers(h("X-A", "a\r\nSet-Cookie: x=1")),
		"value with LF":      headers(h("X-A", "a\nb")),
		"value with NUL":     headers(h("X-A", "a\x00b")),
		"value with ESC":     headers(h("X-A", "\x1b[31m")),
		"value with DEL":     headers(h("X-A", "a\x7f")),
		"value not UTF-8":    headers(h("X-A", "\xff")),
		"leading space":      headers(h("X-A", " a")),
		"trailing tab":       headers(h("X-A", "a\t")),
		"connection":         headers(h("Connection", "close")),
		"keep-alive":         headers(h("keep-alive", "timeout=5")),
		"proxy-connection":   headers(h("Proxy-Connection", "close")),
		"te":                 headers(h("TE", "trailers")),
		"trailer":            headers(h("Trailer", "X")),
		"transfer-encoding":  headers(h("TRANSFER-ENCODING", "chunked")),
		"upgrade":            headers(h("Upgrade", "websocket")),
		"content-length":     headers(h("Content-Length", "5")),
		"www-authenticate":   headers(h("WWW-Authenticate", "Basic")),
		"proxy-authenticate": headers(h("proxy-authenticate", "Basic")),
	}
	for name, mutate := range invalid {
		r := ok()
		mutate(&r)
		if err := CheckResponse(r); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: error %v, want ErrInvalid", name, err)
		}
		if _, err := NewResponder(r); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: NewResponder error %v, want ErrInvalid", name, err)
		}
	}
}

// rawResponse sends a request to a server that answers with resp and
// returns the response head as it came over the wire.
func rawResponse(t *testing.T, resp store.Response, method string) (head, body string) {
	t.Helper()
	r, err := NewResponder(resp)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// Something that ran before must not leak into the answer.
		w.Header().Set("X-Before", "1")
		r.Respond(w, req)
	}))
	t.Cleanup(srv.Close)

	var d net.Dialer
	conn, err := d.DialContext(t.Context(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck // test connection
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(conn, method+" / HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	all, err := io.ReadAll(bufio.NewReader(conn))
	if err != nil {
		t.Fatal(err)
	}
	head, body, found := strings.Cut(string(all), "\r\n\r\n")
	if !found {
		t.Fatalf("no end of head in %q", all)
	}
	return head, body
}

func headerLines(head string) map[string][]string {
	lines := map[string][]string{}
	for _, l := range strings.Split(head, "\r\n")[1:] {
		name, value, _ := strings.Cut(l, ": ")
		lines[name] = append(lines[name], value)
	}
	return lines
}

func TestRespondSendsExactlyTheConfiguredResponse(t *testing.T) {
	t.Parallel()
	resp := store.Response{
		Responder: store.ResponderStatic, Status: 201,
		Headers: []store.Header{
			{Name: "set-cookie", Value: "a=1"}, {Name: "X-Id", Value: "7"}, {Name: "Set-Cookie", Value: "b=2"},
		},
		// Looks like HTML: net/http would guess text/html without the
		// nil Content-Type.
		Body: []byte("<html><script>x</script>"),
	}
	head, body := rawResponse(t, resp, http.MethodPost)
	if !strings.HasPrefix(head, "HTTP/1.1 201 Created\r\n") {
		t.Errorf("status line in %q", head)
	}
	if body != string(resp.Body) {
		t.Errorf("body = %q", body)
	}
	lines := headerLines(head)
	if got := lines["Set-Cookie"]; len(got) != 2 || got[0] != "a=1" || got[1] != "b=2" {
		t.Errorf("Set-Cookie = %q, want a=1 then b=2", got)
	}
	if got := lines["Content-Length"]; len(got) != 1 || got[0] != "24" {
		t.Errorf("Content-Length = %q", got)
	}
	for _, name := range []string{"Content-Type", "Server", "X-Before", "Www-Authenticate", "WWW-Authenticate", "Transfer-Encoding"} {
		if _, ok := lines[name]; ok {
			t.Errorf("unexpected header %s in %q", name, head)
		}
	}
	want := map[string]bool{"Set-Cookie": true, "X-Id": true, "Content-Length": true, "Date": true, "Connection": true}
	for name := range lines {
		if !want[name] {
			t.Errorf("header %s was not configured: %q", name, head)
		}
	}
}

func TestRespondContentTypeAndNoBody(t *testing.T) {
	t.Parallel()
	head, _ := rawResponse(t, store.Response{
		Responder: store.ResponderStatic, Status: 200,
		Headers: []store.Header{{Name: "Content-Type", Value: "application/json"}}, Body: []byte("{}"),
	}, http.MethodGet)
	if got := headerLines(head)["Content-Type"]; len(got) != 1 || got[0] != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}

	head, body := rawResponse(t, store.Response{Responder: store.ResponderStatic, Status: 204}, http.MethodGet)
	if !strings.HasPrefix(head, "HTTP/1.1 204 No Content\r\n") || body != "" {
		t.Errorf("204: %q %q", head, body)
	}
	if _, ok := headerLines(head)["Content-Length"]; ok {
		t.Errorf("204 with Content-Length: %q", head)
	}

	head, body = rawResponse(t, store.Response{Responder: store.ResponderStatic, Status: 205}, http.MethodGet)
	if got := headerLines(head)["Content-Length"]; len(got) != 1 || got[0] != "0" || body != "" {
		t.Errorf("205: %q %q", head, body)
	}

	head, body = rawResponse(t, store.Response{Responder: store.ResponderStatic, Status: 200}, http.MethodGet)
	if got := headerLines(head)["Content-Length"]; len(got) != 1 || got[0] != "0" || body != "" {
		t.Errorf("empty 200: %q %q", head, body)
	}

	head, body = rawResponse(t, store.Response{
		Responder: store.ResponderStatic, Status: 200, Body: []byte("abc"),
	}, http.MethodHead)
	if got := headerLines(head)["Content-Length"]; len(got) != 1 || got[0] != "3" || body != "" {
		t.Errorf("HEAD: %q %q", head, body)
	}
}

func TestRespondDoesNotShareState(t *testing.T) {
	t.Parallel()
	r, err := NewResponder(store.Response{
		Responder: store.ResponderStatic, Status: 200,
		Headers: []store.Header{{Name: "X-A", Value: "1"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r.Respond(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	w.Header()["X-A"][0] = "changed"
	w2 := httptest.NewRecorder()
	r.Respond(w2, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil))
	if got := w2.Header().Get("X-A"); got != "1" {
		t.Errorf("second response X-A = %q", got)
	}
	if r.Status() != 200 {
		t.Errorf("Status = %d", r.Status())
	}
}
