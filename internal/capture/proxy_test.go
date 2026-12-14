// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture_test

import (
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/capture"
	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// trustLoopback makes the test client, which connects from loopback, a
// trusted proxy.
func trustLoopback(header string) func(*capture.Options) {
	return func(o *capture.Options) {
		o.Proxies = forwarded.Trust{Ranges: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}, Header: header}
	}
}

const forwardedHead = "GET /hook HTTP/1.1\r\nHost: a\r\nX-Forwarded-For: 1.2.3.4, 203.0.113.9\r\n" +
	"X-Forwarded-Proto: https\r\nX-Forwarded-Host: shop.example\r\nForwarded: for=198.51.100.1\r\n\r\n"

func TestForwardingHeadersOfAnUntrustedPeerAreData(t *testing.T) {
	e := newEnv(t, withOptions(func(o *capture.Options) {
		o.Proxies = forwarded.Trust{Ranges: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, Header: forwarded.XForwardedFor}
	}))
	e.group("/hook", 25, 200, "")
	e.send(forwardedHead)
	r := e.requests()[0]
	if r.ClientAddr != "127.0.0.1" || r.Proxy != nil || string(r.Head) != forwardedHead {
		t.Errorf("client %q, proxy %+v", r.ClientAddr, r.Proxy)
	}
}

func TestClientFromTrustedProxy(t *testing.T) {
	for _, tt := range []struct {
		name, header string
		fields       bool
		client       string
		proxy        store.Proxy
	}{
		// X-Forwarded-Proto and -Host are data unless configured.
		{"x-forwarded-for", forwarded.XForwardedFor, false, "203.0.113.9", store.Proxy{Header: forwarded.XForwardedFor}},
		{
			"x-forwarded-for with fields", forwarded.XForwardedFor, true, "203.0.113.9",
			store.Proxy{Header: forwarded.XForwardedFor, Proto: "https", Host: "shop.example"},
		},
		{"forwarded", forwarded.Forwarded, false, "198.51.100.1", store.Proxy{Header: forwarded.Forwarded}},
		{"x-real-ip", "x-real-ip", true, "", store.Proxy{Header: "x-real-ip", Problem: forwarded.ProblemMissing, Proto: "https", Host: "shop.example"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, withOptions(func(o *capture.Options) {
				trustLoopback(tt.header)(o)
				o.Proxies.Proto, o.Proxies.Host = tt.fields, tt.fields
			}))
			e.group("/hook", 25, 200, "")
			e.send(forwardedHead)
			r := e.requests()[0]
			if r.ClientAddr != tt.client || r.Proxy == nil || *r.Proxy != tt.proxy {
				t.Errorf("client %q, proxy %+v; want %q, %+v", r.ClientAddr, r.Proxy, tt.client, tt.proxy)
			}
		})
	}
}

// What a proxy reports is recorded; it never decides which group takes a
// request or what the answer is.
func TestProxyReportDecidesNothing(t *testing.T) {
	e := newEnv(t, withOptions(trustLoopback(forwarded.XForwardedFor)))
	hosted, err := e.svc.Create(t.Context(), store.GroupSpec{
		PathPrefix: "/", Host: "shop.example", Limit: 25,
		Response: store.Response{Responder: store.ResponderStatic, Status: 200},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Start(t.Context(), hosted.ID); err != nil {
		t.Fatal(err)
	}
	checkNotFound(t, e, forwardedHead)
	if n := len(e.requests()); n != 0 {
		t.Errorf("%d recorded by the host the proxy reported", n)
	}
}

// A proxy that adds its field on a line of its own adds it last. When the
// head has more fields than the parser keeps, or was cut off by the limit,
// that line can be lost while the client's own stays: nothing is believed.
func TestIncompleteHeadFromTrustedProxyIsNotBelieved(t *testing.T) {
	spoof := "GET /hook HTTP/1.1\r\nHost: a\r\nX-Forwarded-For: 6.6.6.6\r\n"
	for _, tt := range []struct {
		name, raw string
	}{
		{"fields left out", spoof + strings.Repeat("a:\r\n", rawhttp.MaxFields) + "X-Forwarded-For: 203.0.113.9\r\n\r\n"},
		{"head cut off", spoof + "X: " + strings.Repeat("a", 64<<10) + "\r\nX-Forwarded-For: 203.0.113.9\r\n\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, withOptions(func(o *capture.Options) {
				trustLoopback(forwarded.XForwardedFor)(o)
				o.MaxHeaderBytes = 32 << 10
			}))
			e.group("/hook", 25, 200, "")
			e.send(tt.raw)
			r := e.requests()[0]
			if r.ClientAddr != "" || r.Proxy == nil || r.Proxy.Problem != forwarded.ProblemIncomplete {
				t.Errorf("client %q, proxy %+v", r.ClientAddr, r.Proxy)
			}
		})
	}
}

func TestRejectedRequestFromTrustedProxy(t *testing.T) {
	e := newEnv(t, withOptions(trustLoopback(forwarded.XForwardedFor)))
	e.group("/hook", 25, 200, "")
	got := e.send("GET /hook HTTP/1.1\r\nHost: a\r\nHost: b\r\nX-Forwarded-For: 203.0.113.9\r\n\r\n")
	if status(got) != http.StatusBadRequest {
		t.Fatalf("answer %q", got)
	}
	r := e.requests()[0]
	if r.ParseError != capture.ErrRequestRejected || r.ClientAddr != "203.0.113.9" || r.Proxy == nil ||
		r.Proxy.Header != forwarded.XForwardedFor {
		t.Errorf("code %q client %q proxy %+v", r.ParseError, r.ClientAddr, r.Proxy)
	}
}
