// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"bytes"
	"crypto/tls"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/store"
)

// hostGroup creates and starts a group on prefix for host.
func (e *env) hostGroup(prefix, host string) store.Group {
	e.t.Helper()
	g, err := e.svc.Create(e.t.Context(), store.GroupSpec{
		PathPrefix: prefix, Host: host, Limit: 100,
		Response: store.Response{Responder: store.ResponderStatic, Status: 200, Body: []byte("ok")},
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.svc.Start(e.t.Context(), g.ID); err != nil {
		e.t.Fatal(err)
	}
	return g
}

func TestTLSRecordsConnection(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	g := e.hostGroup("/", "api.example")

	// The default port of the HTTPS listener goes, as 80 does on HTTP.
	head := "GET /hook?x=1 HTTP/1.1\r\nHost: API.example:443\r\n\r\n"
	resp := e.sendTLS(&tls.Config{
		ServerName: "Api.Example", NextProtos: []string{"h2", "http/1.1", "\x00\xff"},
		MinVersion: tls.VersionTLS13,
	}, head)
	if status(resp) != 200 || !strings.HasSuffix(resp, "ok") {
		t.Fatalf("response %q", resp)
	}

	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests stored", len(reqs))
	}
	r := reqs[0]
	if r.GroupID != g.ID || string(r.Head) != head {
		t.Errorf("group %d, head %q", r.GroupID, r.Head)
	}
	if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || r.TLS.CipherSuite == 0 {
		t.Fatalf("tls = %+v", r.TLS)
	}
	// The server name as the client sent it, not as the leaf names it.
	if string(r.TLS.ServerName) != "Api.Example" {
		t.Errorf("server name %q", r.TLS.ServerName)
	}
	want := [][]byte{[]byte("h2"), []byte("http/1.1"), []byte("\x00\xff")}
	if len(r.ALPN) != len(want) || !bytes.Equal(r.ALPN[0], want[0]) || !bytes.Equal(r.ALPN[2], want[2]) {
		t.Errorf("alpn = %q", r.ALPN)
	}
}

func TestTLSNegotiatesNoProtocol(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	// A client that offers only h2 is not turned away; it learns that no
	// protocol was chosen and may speak HTTP/1.1.
	c, err := e.dialTLS(&tls.Config{NextProtos: []string{"h2"}, ServerName: "x.example", MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if p := c.ConnectionState().NegotiatedProtocol; p != "" {
		t.Errorf("negotiated %q", p)
	}
}

func TestTLSOldClients(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS10))
	e.group("/", 100, 200, "ok")
	// A client of TLS 1.0 that knows only RSA key exchange and 3DES gets
	// as far as its request.
	resp := e.sendTLS(&tls.Config{
		InsecureSkipVerify: true, //nolint:gosec // G402: an old client that checks nothing
		MinVersion:         tls.VersionTLS10, MaxVersion: tls.VersionTLS10,
		CipherSuites: []uint16{tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA},
	}, "GET / HTTP/1.0\r\n\r\n")
	if status(resp) != 200 {
		t.Fatalf("response %q", resp)
	}
	reqs := e.requests()
	if len(reqs) != 1 || reqs[0].TLS == nil {
		t.Fatalf("requests %+v", reqs)
	}
	got := reqs[0].TLS
	if got.Version != tls.VersionTLS10 || got.CipherSuite != tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA || got.ServerName != nil {
		t.Errorf("tls = %+v", got)
	}
	if reqs[0].ALPN != nil {
		t.Errorf("alpn without the extension = %q", reqs[0].ALPN)
	}
}

func TestTLSMinimumVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	//nolint:gosec // G402: an old client, which the listener must turn away
	_, err := e.dialTLS(&tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11, ServerName: "x.example"})
	if err == nil {
		t.Fatal("TLS 1.1 was accepted below the minimum version")
	}
	if n := e.drops()[dropKey{store.DropTLSHandshake, 0}]; n != 1 {
		t.Errorf("tls_handshake = %d, want 1", n)
	}
}

func TestTLSHandshakeFailures(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12), withOptions(func(o *capture.Options) {
		o.ReadHeaderTimeout = 300 * time.Millisecond
	}))
	e.group("/", 100, 200, "ok")
	raw := func(b string, read bool) {
		d := net.Dialer{Timeout: 2 * time.Second}
		c, err := d.DialContext(t.Context(), "tcp", e.tlsAddr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		if b != "" {
			if _, err := io.WriteString(c, b); err != nil {
				t.Fatal(err)
			}
		}
		if read {
			_, _ = io.ReadAll(c)
		}
	}
	// Plain HTTP on the HTTPS port.
	raw("GET / HTTP/1.1\r\nHost: x\r\n\r\n", true)
	// The start of a ClientHello, then nothing until the timeout.
	raw("\x16\x03\x01\x02\x00\x01\x00\x01\xfc\x03\x03", true)
	// Connected and closed without a byte: nothing to count, as on HTTP.
	raw("", false)

	drops := e.drops()
	if drops[dropKey{store.DropTLSHandshake, 0}] != 2 || drops[dropKey{store.DropIncomplete, 0}] != 0 ||
		drops[dropKey{store.DropNoGroup, 0}] != 0 {
		t.Errorf("drops = %v, want two failed handshakes and nothing else", drops)
	}
	if n := len(e.requests()); n != 0 {
		t.Errorf("%d requests stored", n)
	}
}

func TestTLSIdenticalNotFound(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	cfg := func() *tls.Config { return &tls.Config{ServerName: "x.example", MinVersion: tls.VersionTLS12} }
	stopped := e.group("/stopped", 100, 200, "ok")
	if err := e.svc.Stop(t.Context(), stopped.ID); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"/none", "/stopped"} {
		if resp := e.sendTLS(cfg(), "GET "+target+" HTTP/1.1\r\nHost: x\r\n\r\n"); resp != notFound {
			t.Errorf("%s over TLS: %q", target, resp)
		}
	}
}

func TestTLSRejectedRequest(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	resp := e.sendTLS(&tls.Config{ServerName: "x.example", MinVersion: tls.VersionTLS12},
		"GET / HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n")
	if status(resp) != 400 {
		t.Fatalf("response %q", resp)
	}
	reqs := e.requests()
	if len(reqs) != 1 || reqs[0].ParseError != capture.ErrRequestRejected {
		t.Fatalf("requests %+v", reqs)
	}
	if reqs[0].TLS == nil || string(reqs[0].TLS.ServerName) != "x.example" {
		t.Errorf("rejected request without its TLS details: %+v", reqs[0].TLS)
	}
}

func TestDefaultPortPerListener(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.hostGroup("/", "api.example")
	// On the HTTP listener, 443 is a port like any other.
	if resp := e.send("GET / HTTP/1.1\r\nHost: api.example:443\r\n\r\n"); resp != notFound {
		t.Errorf("port 443 on HTTP: %q", resp)
	}
	if resp := e.send("GET / HTTP/1.1\r\nHost: api.example:80\r\n\r\n"); status(resp) != 200 {
		t.Errorf("port 80 on HTTP: %q", resp)
	}
	cfg := func() *tls.Config { return &tls.Config{ServerName: "api.example", MinVersion: tls.VersionTLS12} }
	if resp := e.sendTLS(cfg(), "GET / HTTP/1.1\r\nHost: api.example:80\r\n\r\n"); resp != notFound {
		t.Errorf("port 80 on HTTPS: %q", resp)
	}
	if resp := e.sendTLS(cfg(), "GET / HTTP/1.1\r\nHost: api.example\r\n\r\n"); status(resp) != 200 {
		t.Errorf("no port on HTTPS: %q", resp)
	}
}

func TestTLSBytesCount(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	head := "GET / HTTP/1.1\r\nHost: x\r\n\r\n"
	e.sendTLS(&tls.Config{ServerName: "sni.example", NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12}, head)
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	// The server name and the protocols count, each protocol with the
	// byte of its length, and the fingerprint with its lists, two bytes a
	// value.
	h := reqs[0].Hello
	if h == nil || reqs[0].TLS.JA4 == "" {
		t.Fatalf("no fingerprint: %+v", reqs[0].TLS)
	}
	want := int64(len(head)+len("sni.example")+1+len("http/1.1")+ja4.Size) +
		2*int64(len(h.CipherSuites)+len(h.Extensions)+len(h.SignatureSchemes))
	if stored, pending := e.srv.Usage(); stored != want || pending != 0 {
		t.Errorf("usage = %d stored, %d pending; want %d", stored, pending, want)
	}
}

func TestTLSAnswerBeforeUnreadBytes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	// A head beyond the limit leaves bytes unread; the 431 must still
	// reach the client before the connection closes.
	big := "GET / HTTP/1.1\r\nHost: x\r\nX: " + strings.Repeat("a", 64<<10) + "\r\n\r\n"
	c, err := e.dialTLS(&tls.Config{ServerName: "x.example", MinVersion: tls.VersionTLS12})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := io.WriteString(c, big); err != nil {
		t.Fatal(err)
	}
	// The TLS stream ends cleanly, not with a reset.
	resp, err := io.ReadAll(c)
	if err != nil || status(string(resp)) != 431 {
		t.Fatalf("response %q, error %v", resp[:min(len(resp), 80)], err)
	}
	reqs := e.requests()
	if len(reqs) != 1 || reqs[0].ResponseStatus != 431 || reqs[0].TLS == nil {
		t.Fatalf("requests %+v", reqs)
	}
}
