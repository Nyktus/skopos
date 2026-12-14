// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package forwarded

import (
	"net/http"
	"net/netip"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fields builds Values from "Name: value" lines, as a head would hold them.
func fields(lines ...string) Values {
	return func(name string) [][]byte {
		var out [][]byte
		for _, l := range lines {
			n, v, _ := strings.Cut(l, ":")
			if strings.EqualFold(n, name) {
				out = append(out, []byte(strings.TrimSpace(v)))
			}
		}
		return out
	}
}

func trust(header string, ranges ...string) *Trust {
	t := &Trust{Header: header}
	for _, r := range ranges {
		t.Ranges = append(t.Ranges, netip.MustParsePrefix(r))
	}
	return t
}

var (
	proxy    = netip.MustParseAddr("10.0.0.5")
	outsider = netip.MustParseAddr("198.51.100.7")
)

func TestUntrustedPeerIsNotBelieved(t *testing.T) {
	v := fields("X-Forwarded-For: 203.0.113.9", "X-Forwarded-Proto: https")
	for name, tr := range map[string]*Trust{
		"no ranges":       trust(XForwardedFor),
		"nil":             nil,
		"peer not in one": trust(XForwardedFor, "10.0.0.0/8"),
	} {
		if r := tr.Resolve(outsider, v); r != nil {
			t.Errorf("%s: believed %+v", name, r)
		}
	}
	if r := trust(XForwardedFor, "10.0.0.0/8").Resolve(netip.Addr{}, v); r != nil {
		t.Errorf("peer without address: believed %+v", r)
	}
}

func TestXForwardedFor(t *testing.T) {
	tr := trust(XForwardedFor, "10.0.0.0/8", "2001:db8:ffff::/48")
	tr.Proto, tr.Host = true, true
	tests := []struct {
		name    string
		lines   []string
		client  string
		problem string
		proto   string
		host    string
	}{
		{name: "one", lines: []string{"X-Forwarded-For: 203.0.113.9"}, client: "203.0.113.9"},
		{
			name:   "spoofed on the left, rightmost untrusted wins",
			lines:  []string{"X-Forwarded-For: 1.2.3.4, 203.0.113.9"},
			client: "203.0.113.9",
		},
		{
			name:   "trusted proxies skipped",
			lines:  []string{"X-Forwarded-For: 1.2.3.4, 203.0.113.9, 10.1.1.1, 10.2.2.2"},
			client: "203.0.113.9",
		},
		{
			name:   "several fields in order",
			lines:  []string{"X-Forwarded-For: 1.2.3.4", "x-forwarded-for: 203.0.113.9 , 10.1.1.1"},
			client: "203.0.113.9",
		},
		{name: "empty elements", lines: []string{"X-Forwarded-For: ,203.0.113.9,, "}, client: "203.0.113.9"},
		{name: "port as Application Gateway sends it", lines: []string{"X-Forwarded-For: 203.0.113.9:51544"}, client: "203.0.113.9"},
		{name: "IPv6", lines: []string{"X-Forwarded-For: 2001:db8::1"}, client: "2001:db8::1"},
		{name: "IPv6 with port", lines: []string{"X-Forwarded-For: [2001:db8::1]:443"}, client: "2001:db8::1"},
		{name: "IPv4-mapped", lines: []string{"X-Forwarded-For: ::ffff:203.0.113.9"}, client: "203.0.113.9"},
		{name: "trusted IPv6 proxy", lines: []string{"X-Forwarded-For: 203.0.113.9, 2001:db8:ffff::2"}, client: "203.0.113.9"},
		{name: "all trusted: leftmost", lines: []string{"X-Forwarded-For: 10.9.9.9, 10.1.1.1"}, client: "10.9.9.9"},
		{name: "missing", lines: []string{"Forwarded: for=203.0.113.9"}, problem: ProblemMissing},
		{name: "only empty elements", lines: []string{"X-Forwarded-For: , ,"}, problem: ProblemMissing},
		{name: "garbage on the right", lines: []string{"X-Forwarded-For: 203.0.113.9, evil"}, problem: ProblemInvalid},
		{
			name:   "garbage left of the client is not read",
			lines:  []string{"X-Forwarded-For: <script>, \x00, 203.0.113.9"},
			client: "203.0.113.9",
		},
		{name: "zone", lines: []string{"X-Forwarded-For: fe80::1%eth0"}, problem: ProblemInvalid},
		{name: "leading zeros", lines: []string{"X-Forwarded-For: 203.0.113.09"}, problem: ProblemInvalid},
		{name: "host name", lines: []string{"X-Forwarded-For: example.com"}, problem: ProblemInvalid},
		{name: "unknown", lines: []string{"X-Forwarded-For: unknown"}, problem: ProblemHidden},
		{name: "port too large", lines: []string{"X-Forwarded-For: 203.0.113.9:65536"}, problem: ProblemInvalid},
		{name: "brackets without IPv6", lines: []string{"X-Forwarded-For: [203.0.113.9]"}, problem: ProblemInvalid},
		{
			name:   "proto and host from the rightmost entry",
			lines:  []string{"X-Forwarded-For: 203.0.113.9", "X-Forwarded-Proto: http", "X-Forwarded-Proto: HTTPS", "X-Forwarded-Host: evil.example, shop.example.net:8443"},
			client: "203.0.113.9", proto: "https", host: "shop.example.net:8443",
		},
		{
			name:   "invalid proto and host are left out",
			lines:  []string{"X-Forwarded-For: 203.0.113.9", "X-Forwarded-Proto: javascript", "X-Forwarded-Host: a b"},
			client: "203.0.113.9",
		},
		{
			name:   "IPv6 host",
			lines:  []string{"X-Forwarded-For: 203.0.113.9", "X-Forwarded-Host: [2001:db8::1]:8443"},
			client: "203.0.113.9", host: "[2001:db8::1]:8443",
		},
		{
			name:   "host with control character",
			lines:  []string{"X-Forwarded-For: 203.0.113.9", "X-Forwarded-Host: shop.example\x1b[2J"},
			client: "203.0.113.9",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := tr.Resolve(proxy, fields(tt.lines...))
			check(t, r, XForwardedFor, tt.client, tt.problem, tt.proto, tt.host)
		})
	}
}

func check(t *testing.T, r *Report, header, client, problem, proto, host string) {
	t.Helper()
	if r == nil {
		t.Fatal("not believed")
	}
	if r.Header != header || r.Problem != problem || r.Proto != proto || r.Host != host {
		t.Errorf("got %+v, want header %q problem %q proto %q host %q", r, header, problem, proto, host)
	}
	switch {
	case client == "" && r.Client.IsValid():
		t.Errorf("client %v, want none", r.Client)
	case client != "" && r.Client != netip.MustParseAddr(client):
		t.Errorf("client %v, want %s", r.Client, client)
	}
}

func TestTooManyTrustedHops(t *testing.T) {
	tr := trust(XForwardedFor, "10.0.0.0/8")
	hops := make([]string, MaxHops)
	for i := range hops {
		hops[i] = "10.0.0.1"
	}
	at := strings.Join(hops, ",")
	check(t, tr.Resolve(proxy, fields("X-Forwarded-For: 203.0.113.9,"+at)), XForwardedFor, "203.0.113.9", "", "", "")
	check(t, tr.Resolve(proxy, fields("X-Forwarded-For: 203.0.113.9,10.0.0.2,"+at)), XForwardedFor, "", ProblemTooMany, "", "")
	check(t, tr.Resolve(proxy, fields("X-Forwarded-For: "+at)), XForwardedFor, "10.0.0.1", "", "", "")
}

// A long list that a client writes to the left costs time in its length
// and no memory: only the right end is kept.
func TestLongListFromTheClient(t *testing.T) {
	tr := trust(XForwardedFor, "10.0.0.0/8")
	long := strings.Repeat("1.2.3.4,", 100_000) + "203.0.113.9"
	allocs := testing.AllocsPerRun(5, func() {
		tr.Resolve(proxy, fields("X-Forwarded-For: "+long))
	})
	// fields itself copies the value once.
	if allocs > 10 {
		t.Errorf("%v allocations", allocs)
	}
	check(t, tr.Resolve(proxy, fields("X-Forwarded-For: "+long)), XForwardedFor, "203.0.113.9", "", "", "")
}

func TestForwarded(t *testing.T) {
	tr := trust(Forwarded, "10.0.0.0/8")
	tests := []struct {
		name    string
		lines   []string
		client  string
		problem string
		proto   string
		host    string
	}{
		{name: "simple", lines: []string{"Forwarded: for=203.0.113.9"}, client: "203.0.113.9"},
		{
			name:   "RFC 7239 example",
			lines:  []string{`Forwarded: for=192.0.2.43, for="[2001:db8:cafe::17]";proto=https;host=shop.example, for=10.1.1.1;proto=http`},
			client: "2001:db8:cafe::17", proto: "https", host: "shop.example",
		},
		{
			name:   "parameters of the client's element only",
			lines:  []string{`Forwarded: for=203.0.113.9;proto=http;host=a.example`, `Forwarded: for=10.1.1.1;proto=https;host=b.example`},
			client: "203.0.113.9", proto: "http", host: "a.example",
		},
		{name: "case and white space", lines: []string{`Forwarded: FOR=203.0.113.9 ; Proto=HTTPS ;by=10.0.0.5`}, client: "203.0.113.9", proto: "https"},
		{name: "quoted with port", lines: []string{`Forwarded: for="203.0.113.9:4711"`}, client: "203.0.113.9"},
		{name: "escape in quoted string", lines: []string{`Forwarded: for="203.0.113.\9"`}, client: "203.0.113.9"},
		{name: "unknown", lines: []string{`Forwarded: for=unknown`}, problem: ProblemHidden},
		{name: "obfuscated", lines: []string{`Forwarded: for=_hidden`}, problem: ProblemHidden},
		{name: "obfuscated port", lines: []string{`Forwarded: for="203.0.113.9:_p1"`}, client: "203.0.113.9"},
		{name: "without for", lines: []string{`Forwarded: proto=https`}, problem: ProblemHidden},
		{name: "IPv6 without quotes", lines: []string{`Forwarded: for=[2001:db8::1]`}, problem: ProblemInvalid},
		{name: "unterminated quote", lines: []string{`Forwarded: for="203.0.113.9`}, problem: ProblemInvalid},
		{name: "repeated parameter", lines: []string{`Forwarded: for=203.0.113.9;for=1.2.3.4`}, problem: ProblemInvalid},
		{name: "missing", lines: []string{`X-Forwarded-For: 203.0.113.9`}, problem: ProblemMissing},
		{
			name:   "broken field of the client, element of the proxy in its own field",
			lines:  []string{`Forwarded: for="1.2.3.4`, `Forwarded: for=203.0.113.9`},
			client: "203.0.113.9",
		},
		{
			name:  "broken field reached",
			lines: []string{`Forwarded: for=203.0.113.9`, `Forwarded: for=10.1.1.1, for="x`}, problem: ProblemInvalid,
		},
		{
			name:   "comma in a quoted string",
			lines:  []string{`Forwarded: for=203.0.113.9;host="a,b", for=10.1.1.1`},
			client: "203.0.113.9",
		},
		{name: "control character", lines: []string{"Forwarded: for=\"203.0.113.9\x01\""}, problem: ProblemInvalid},
		{
			name:   "proxy appended to an open quote of the client",
			lines:  []string{`Forwarded: for=", for=203.0.113.9`},
			client: "203.0.113.9",
		},
		{
			name:   "elements the client hid behind its open quote stay left of the proxy's",
			lines:  []string{`Forwarded: for="x, for=1.1.1.1, for=203.0.113.9;proto=https, for=10.1.1.1`},
			client: "203.0.113.9", proto: "https",
		},
		{
			name:  "recovered elements all trusted, then the bad one",
			lines: []string{`Forwarded: for=", for=10.1.1.1`}, problem: ProblemInvalid,
		},
		{
			// Read leftwards only while each end parses: a longer end
			// that parses again after one that did not is the client's.
			name:  "recovery stops at the first end that does not parse",
			lines: []string{`Forwarded: for=", a="z, for=6.6.6.6;c=", for=10.1.1.1`}, problem: ProblemInvalid,
		},
		{
			name:   "comma in a quoted string of the proxy's element",
			lines:  []string{`Forwarded: for=", for=203.0.113.9;host="a,b"`},
			client: "203.0.113.9",
		},
		{name: "garbage after a value", lines: []string{`Forwarded: for=203.0.113.9 x`}, problem: ProblemInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check(t, tr.Resolve(proxy, fields(tt.lines...)), Forwarded, tt.client, tt.problem, tt.proto, tt.host)
		})
	}
}

// Reading the right end again after a bad element is bounded: by the last
// bytes of the value and by the number of commas tried.
func TestForwardedRecoveryIsBounded(t *testing.T) {
	tr := trust(Forwarded, "10.0.0.0/8")
	far := `Forwarded: for=", for=203.0.113.9;host="` + strings.Repeat("a", 20<<10) + `"`
	check(t, tr.Resolve(proxy, fields(far)), Forwarded, "", ProblemInvalid, "", "")
	commas := `Forwarded: for="` + strings.Repeat(",x", 500_000)
	start := time.Now()
	check(t, tr.Resolve(proxy, fields(commas)), Forwarded, "", ProblemInvalid, "", "")
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v", d)
	}
	var before, after runtime.MemStats
	v := []byte(`for="` + strings.Repeat(`, for="\1`, 100_000) + ", for=203.0.113.9")
	runtime.GC()
	runtime.ReadMemStats(&before)
	r := tr.Resolve(proxy, func(string) [][]byte { return [][]byte{v} })
	runtime.ReadMemStats(&after)
	if r.Client != netip.MustParseAddr("203.0.113.9") {
		t.Errorf("report %+v", r)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 64*uint64(len(v)) {
		t.Errorf("%d bytes allocated for a field of %d", n, len(v))
	}
}

// Scheme and host from X-Forwarded-Proto and X-Forwarded-Host are read
// only where configured: a proxy that does not set them passes on what the
// client sent. Forwarded reads them from its own element regardless.
func TestSchemeAndHostOnlyWhereConfigured(t *testing.T) {
	v := fields("X-Forwarded-For: 203.0.113.9", "X-Real-IP: 203.0.113.9", "X-Forwarded-Proto: https", "X-Forwarded-Host: bank.example",
		`Forwarded: for=203.0.113.9;proto=http;host=shop.example`)
	for _, tt := range []struct {
		header      string
		proto, host bool
		wantProto   string
		wantHost    string
	}{
		{header: XForwardedFor},
		{header: "x-real-ip"},
		{header: XForwardedFor, proto: true, wantProto: "https"},
		{header: "x-real-ip", host: true, wantHost: "bank.example"},
		{header: XForwardedFor, proto: true, host: true, wantProto: "https", wantHost: "bank.example"},
		{header: Forwarded, wantProto: "http", wantHost: "shop.example"},
	} {
		tr := trust(tt.header, "10.0.0.0/8")
		tr.Proto, tr.Host = tt.proto, tt.host
		check(t, tr.Resolve(proxy, v), tt.header, "203.0.113.9", "", tt.wantProto, tt.wantHost)
	}
}

func TestSingleAddressHeader(t *testing.T) {
	tr := trust("x-real-ip", "10.0.0.0/8")
	tr.Proto = true
	check(t, tr.Resolve(proxy, fields("X-Real-IP: 203.0.113.9", "X-Forwarded-Proto: https")), "x-real-ip", "203.0.113.9", "", "https", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: 10.1.1.1")), "x-real-ip", "10.1.1.1", "", "", "")
	check(t, tr.Resolve(proxy, fields("X-Forwarded-For: 203.0.113.9")), "x-real-ip", "", ProblemMissing, "", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: 1.2.3.4", "X-Real-IP: 203.0.113.9")), "x-real-ip", "", ProblemRepeated, "", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: 1.2.3.4, 203.0.113.9")), "x-real-ip", "", ProblemRepeated, "", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: unknown")), "x-real-ip", "", ProblemHidden, "", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: _hidden:_p")), "x-real-ip", "", ProblemHidden, "", "")
	check(t, tr.Resolve(proxy, fields("X-Real-IP: example.com")), "x-real-ip", "", ProblemInvalid, "", "")
}

func TestTrustsIPv4MappedPeer(t *testing.T) {
	tr := trust(XForwardedFor, "10.0.0.0/8")
	if !tr.Trusts(netip.MustParseAddr("::ffff:10.0.0.5")) {
		t.Error("an IPv4-mapped peer in the range is not trusted")
	}
}

func TestClientOf(t *testing.T) {
	tr := trust(XForwardedFor, "10.0.0.0/8")
	r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	r.Header.Add("X-Forwarded-For", "1.2.3.4, 203.0.113.9")
	for remote, want := range map[string]string{
		"10.0.0.5:4711":     "203.0.113.9",
		"198.51.100.7:4711": "198.51.100.7",
	} {
		r.RemoteAddr = remote
		got, ok := tr.ClientOf(r)
		if !ok || got != netip.MustParseAddr(want) {
			t.Errorf("%s: got %v, %v; want %s", remote, got, ok, want)
		}
	}
	// A trusted peer without any forwarding header is the client.
	r.Header.Del("X-Forwarded-For")
	r.RemoteAddr = "10.0.0.5:4711"
	if got, ok := tr.ClientOf(r); !ok || got != proxy {
		t.Errorf("a trusted peer without a report gives %v, %v; want the peer", got, ok)
	}
	// A report that names no client for any other reason gives none: the
	// sender must not be counted as the proxy.
	for _, v := range []string{"garbage", "unknown", "1.2.3.4, " + strings.Repeat("10.0.0.1,", MaxHops+1)} {
		r.Header.Set("X-Forwarded-For", v)
		if got, ok := tr.ClientOf(r); ok {
			t.Errorf("%q gives client %v", v, got)
		}
	}
	r.RemoteAddr = "pipe"
	if _, ok := tr.ClientOf(r); ok {
		t.Error("a peer without an address has a client")
	}
}

// Each escaped quoted string is copied, never with room for all that
// follows it: a field of many of them would otherwise allocate its length
// once per element.
func TestQuotedEscapesAllocateLittle(t *testing.T) {
	tr := trust(Forwarded, "10.0.0.0/8")
	v := strings.Repeat(`for="1.2.3.\4", `, 20_000) + "for=203.0.113.9"
	line := []byte(v)
	values := func(string) [][]byte { return [][]byte{line} }
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	r := tr.Resolve(proxy, values)
	runtime.ReadMemStats(&after)
	if r == nil || r.Client != netip.MustParseAddr("203.0.113.9") {
		t.Fatalf("report %+v", r)
	}
	if n := after.TotalAlloc - before.TotalAlloc; n > 64*uint64(len(v)) {
		t.Errorf("%d bytes allocated for a field of %d", n, len(v))
	}
}

func FuzzResolve(f *testing.F) {
	f.Add("1.2.3.4, 203.0.113.9, 10.0.0.1", `for=203.0.113.9;proto=https;host="a.example"`, "https", "a.example:80")
	f.Add("[2001:db8::1]:80", `for="[2001:db8::1]:_x", for=unknown`, "HTTP", "[::1]")
	f.Add("\x00,\xff", "for=\"\\", ",", ":")
	f.Fuzz(func(t *testing.T, xff, fwd, proto, host string) {
		values := fields("X-Forwarded-For:"+xff, "Forwarded:"+fwd, "X-Forwarded-Proto:"+proto, "X-Forwarded-Host:"+host, "X-Real-IP:"+xff)
		for _, h := range []string{XForwardedFor, Forwarded, "x-real-ip"} {
			tr := trust(h, "10.0.0.0/8", "2001:db8::/32")
			tr.Proto, tr.Host = true, true
			r := tr.Resolve(proxy, values)
			if r == nil {
				t.Fatal("trusted peer not believed")
			}
			if (r.Problem == "") != r.Client.IsValid() {
				t.Fatalf("%s: problem %q with client %v", h, r.Problem, r.Client)
			}
			if r.Client.IsValid() && (r.Client.Zone() != "" || r.Client.Is4In6()) {
				t.Fatalf("%s: client %v not plain", h, r.Client)
			}
			if r.Proto != "" && r.Proto != "http" && r.Proto != "https" {
				t.Fatalf("proto %q", r.Proto)
			}
			if len(r.Host) > MaxHostBytes || strings.ContainsFunc(r.Host, func(c rune) bool { return c <= ' ' || c >= 0x7f }) {
				t.Fatalf("host %q", r.Host)
			}
		}
	})
}

// Whatever a client sends in Forwarded, a proxy that appends its element to
// the value is read as the client's address.
func FuzzForwardedAppended(f *testing.F) {
	f.Add(`for="`)
	f.Add(`for=1.1.1.1;host="a,b`)
	f.Add(`for="\`)
	f.Add(`for=_x;by`)
	f.Fuzz(func(t *testing.T, client string) {
		v := []byte(client + ", for=203.0.113.9")
		r := trust(Forwarded, "10.0.0.0/8").Resolve(proxy, func(string) [][]byte { return [][]byte{v} })
		if r.Client != netip.MustParseAddr("203.0.113.9") {
			t.Fatalf("client sent %q: report %+v", client, r)
		}
	})
}
