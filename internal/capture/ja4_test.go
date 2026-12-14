// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/store"
)

// helloOf returns what a ClientHello of cfg holds, as crypto/tls hands it
// to a server, from a handshake with a server of its own that only looks.
func helloOf(t *testing.T, cfg *tls.Config) *tls.ClientHelloInfo {
	t.Helper()
	got := make(chan *tls.ClientHelloInfo, 1)
	ln := listen(t)
	defer func() { _ = ln.Close() }()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_ = tls.Server(c, &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
			got <- h
			return nil, errStop
		}}).HandshakeContext(t.Context())
	}()
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 2 * time.Second}, Config: cfg}
	c, err := d.DialContext(t.Context(), "tcp", ln.Addr().String())
	if err == nil {
		_ = c.Close()
	}
	// The handshake fails on purpose, so err says nothing; a server that
	// never saw a ClientHello must fail the test, not hang it.
	select {
	case h := <-got:
		return h
	case <-time.After(5 * time.Second):
		t.Fatalf("the server saw no ClientHello; dial: %v", err)
		return nil
	}
}

// errStop ends the handshake once the ClientHello is seen.
var errStop = errors.New("stop")

func TestTLSFingerprint(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	cfg := func() *tls.Config {
		return &tls.Config{ServerName: "fp.example", NextProtos: []string{"h2", "http/1.1"}, MinVersion: tls.VersionTLS12}
	}
	if resp := e.sendTLS(cfg(), "GET / HTTP/1.1\r\nHost: x\r\n\r\n"); status(resp) != 200 {
		t.Fatalf("response %q", resp)
	}
	reqs := e.requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.TLS == nil || !ja4.Valid(r.TLS.JA4) || r.Hello == nil {
		t.Fatalf("tls = %+v, hello = %+v", r.TLS, r.Hello)
	}

	// The same client, seen by a plain crypto/tls server, has the same
	// fingerprint, and the lists come in its order.
	cfgSeen := cfg()
	cfgSeen.RootCAs = e.roots
	info := helloOf(t, cfgSeen)
	h := &ja4.Hello{
		Lists:    ja4.Lists{CipherSuites: info.CipherSuites, Extensions: info.Extensions},
		Versions: info.SupportedVersions, ALPN: []byte(info.SupportedProtos[0]),
	}
	for _, s := range info.SignatureSchemes {
		h.SignatureSchemes = append(h.SignatureSchemes, uint16(s))
	}
	if want := ja4.Fingerprint(h); r.TLS.JA4 != want {
		t.Errorf("ja4 = %s, want %s", r.TLS.JA4, want)
	}
	if !strings.HasPrefix(r.TLS.JA4, "t13d") || r.TLS.JA4[8:10] != "h2" {
		t.Errorf("part a of %s: want TLS 1.3, a server name and h2", r.TLS.JA4)
	}
	if !slices.Equal(r.Hello.CipherSuites, info.CipherSuites) || !slices.Equal(r.Hello.SignatureSchemes, h.SignatureSchemes) {
		t.Errorf("lists = %+v, want those of %+v", *r.Hello, info)
	}
	if !slices.Contains(r.Hello.Extensions, 0x0000) || !slices.Contains(r.Hello.Extensions, 0x0010) {
		t.Errorf("extensions %x lack the server name or ALPN", r.Hello.Extensions)
	}
}

// TestTLSFingerprintSetting turns the setting off and on while the server
// runs.
func TestTLSFingerprintSetting(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	cfg := func() *tls.Config { return &tls.Config{ServerName: "fp.example", MinVersion: tls.VersionTLS12} }
	set := func(on bool) {
		t.Helper()
		if _, err := e.st.UpdateSettings(t.Context(), store.Settings{JA4: on}); err != nil {
			t.Fatal(err)
		}
		if err := e.srv.SettingsChanged(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	set(false)
	e.sendTLS(cfg(), "GET /off HTTP/1.1\r\nHost: x\r\n\r\n")
	set(true)
	e.sendTLS(cfg(), "GET /on HTTP/1.1\r\nHost: x\r\n\r\n")

	reqs := e.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	for _, r := range reqs {
		on := strings.Contains(string(r.Head), "/on")
		if r.TLS == nil || (r.TLS.JA4 != "") != on || (r.Hello != nil) != on {
			t.Errorf("%q: tls %+v, hello %+v; want a fingerprint: %v", r.Head, r.TLS, r.Hello, on)
		}
		// Off turns off the fingerprint only.
		if r.TLS == nil || string(r.TLS.ServerName) != "fp.example" {
			t.Errorf("%q: server name lost: %+v", r.Head, r.TLS)
		}
	}
	if _, pending := e.srv.Usage(); pending != 0 {
		t.Errorf("%d bytes still pending", pending)
	}
}

// TestTLSFingerprintRejected: a request that net/http rejects is recorded
// with its fingerprint as well.
func TestTLSFingerprintRejected(t *testing.T) {
	t.Parallel()
	e := newEnv(t, withTLS(tls.VersionTLS12))
	e.group("/", 100, 200, "ok")
	resp := e.sendTLS(&tls.Config{ServerName: "fp.example", MinVersion: tls.VersionTLS12},
		"GET / HTTP/1.1\r\nHost: x\r\nHost: y\r\n\r\n")
	if status(resp) != 400 {
		t.Fatalf("response %q", resp)
	}
	reqs := e.requests()
	if len(reqs) != 1 || reqs[0].TLS == nil || !ja4.Valid(reqs[0].TLS.JA4) || reqs[0].Hello == nil {
		t.Fatalf("requests = %+v", reqs)
	}
}
