// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package forwarded reads what a trusted proxy reports about the client of a
// request: its address, the scheme and the host it asked for. Forwarding
// headers are believed only when the direct peer lies in a trusted range,
// and only from the one header the configuration names; every other
// forwarding header stays captured data.
//
// A proxy appends what it knows to a list that the client may have started,
// so the client can write anything to the left of it. The list is therefore
// read from the right: entries of trusted proxies are skipped, and the first
// entry that is not one is the client. Nothing left of it is read.
package forwarded

import (
	"bytes"
	"net/http"
	"net/netip"
)

// Header names that select how a proxy reports the client. Any other field
// name holds the address of the client alone, such as X-Real-IP.
const (
	// XForwardedFor reads the client from X-Forwarded-For.
	XForwardedFor = "x-forwarded-for"
	// Forwarded reads the client, the scheme and the host from the
	// Forwarded field of RFC 7239, from the element that names the client.
	Forwarded = "forwarded"

	// XForwardedProto and XForwardedHost hold the scheme and the host with
	// any header but Forwarded, read only where Trust says so.
	XForwardedProto = "x-forwarded-proto"
	XForwardedHost  = "x-forwarded-host"
)

// Problems: why a trusted proxy's report gave no client address. They never
// contain captured data.
const (
	// ProblemMissing: the header is not there.
	ProblemMissing = "missing"
	// ProblemInvalid: an entry that had to be read is no address, or the
	// header does not parse.
	ProblemInvalid = "invalid"
	// ProblemHidden: the entry of the client is "unknown" or an
	// obfuscated identifier, or the element of Forwarded has no "for".
	ProblemHidden = "hidden"
	// ProblemRepeated: a header that holds one address appears more than
	// once or holds a list.
	ProblemRepeated = "repeated"
	// ProblemTooMany: more than MaxHops entries from the right are trusted
	// proxies.
	ProblemTooMany = "too_many"
	// ProblemIncomplete: the head was not read whole, or some of its
	// fields were left out. The field the proxy wrote may be among what is
	// missing, and what is left may have been written by the client alone.
	ProblemIncomplete = "incomplete"
)

// Problems lists every problem, for the checks of the store.
var Problems = []string{ProblemMissing, ProblemInvalid, ProblemHidden, ProblemRepeated, ProblemTooMany, ProblemIncomplete}

// MaxHops bounds the trusted proxies read from the right of a list, so
// that the work and memory per request do not grow with what a client
// writes to the left.
const MaxHops = 32

// MaxRanges bounds the trusted ranges of a listener, which each request is
// checked against.
const MaxRanges = 64

// MaxHostBytes bounds a host the proxy reports: a DNS name of 253 bytes
// with a port.
const MaxHostBytes = 253 + len(":65535")

// Trust is the configuration of one listener.
type Trust struct {
	// Ranges are the trusted proxies. An empty list trusts none.
	Ranges []netip.Prefix
	// Header is the lower-case name of the field that reports the client:
	// XForwardedFor, Forwarded or a field with one address.
	Header string
	// Proto and Host read X-Forwarded-Proto and X-Forwarded-Host with any
	// Header but Forwarded. They are off unless configured: Skopos cannot
	// tell whether a proxy set them or passed on what the client sent, and
	// many proxies set the field of the client but not these.
	Proto, Host bool
}

// Enabled reports whether any peer is trusted.
func (t *Trust) Enabled() bool {
	return t != nil && len(t.Ranges) > 0
}

// Trusts reports whether a lies in a trusted range.
func (t *Trust) Trusts(a netip.Addr) bool {
	if !t.Enabled() || !a.IsValid() {
		return false
	}
	a = a.Unmap()
	for _, p := range t.Ranges {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Report is what a trusted proxy reported. Client is valid exactly when
// Problem is empty. Proto and Host are empty when the proxy reported none
// that is valid; they never decide anything, they are shown.
type Report struct {
	// Header is Trust.Header at the time of the request.
	Header  string
	Client  netip.Addr
	Problem string
	// Proto is "http" or "https".
	Proto string
	// Host is a host name or IP address with an optional port, checked to
	// hold nothing else.
	Host string
}

// Values returns the values of every field named name (lower case), in the
// order of the head. A caller must not let names with white space before
// the colon match.
type Values func(name string) [][]byte

// Resolve reads the report of a trusted proxy. It returns nil when no range
// is configured or peer is not in one: then every forwarding header is
// captured data only.
func (t *Trust) Resolve(peer netip.Addr, values Values) *Report {
	if !t.Trusts(peer) {
		return nil
	}
	r := &Report{Header: t.Header}
	switch t.Header {
	case XForwardedFor:
		w := walk{}
		for _, v := range values(XForwardedFor) {
			splitList(v, func(entry []byte) bool {
				w.add(element{node: entry, hasFor: true})
				return true
			})
		}
		t.client(&w, r)
		t.schemeAndHost(r, values)
	case Forwarded:
		w := walk{}
		for _, v := range values(Forwarded) {
			parseForwarded(v, w.add)
		}
		if e := t.client(&w, r); e != nil {
			r.Proto = proto(e.proto)
			r.Host = host(e.host)
		}
	default:
		vs := values(t.Header)
		switch {
		case len(vs) == 0:
			r.Problem = ProblemMissing
		case len(vs) > 1 || bytes.IndexByte(vs[0], ',') >= 0:
			r.Problem = ProblemRepeated
		default:
			a, kind := parseNode(bytes.Trim(vs[0], " \t"))
			switch kind {
			case nodeAddr:
				r.Client = a
			case nodeHidden:
				r.Problem = ProblemHidden
			default:
				r.Problem = ProblemInvalid
			}
		}
		t.schemeAndHost(r, values)
	}
	return r
}

// schemeAndHost reads X-Forwarded-Proto and X-Forwarded-Host where t says
// so, each from its rightmost entry, which the nearest proxy wrote.
func (t *Trust) schemeAndHost(r *Report, values Values) {
	if t.Proto {
		r.Proto = proto(last(values(XForwardedProto)))
	}
	if t.Host {
		r.Host = host(last(values(XForwardedHost)))
	}
}

// client walks w from the right and sets the client or the problem of r.
// It returns the element of the client, nil without one.
func (t *Trust) client(w *walk, r *Report) *element {
	if w.n == 0 {
		r.Problem = ProblemMissing
		return nil
	}
	var e *element
	for i := w.n - 1; i >= 0 && i >= w.n-len(w.ring); i-- {
		e = &w.ring[i%len(w.ring)]
		if e.bad {
			r.Problem = ProblemInvalid
			return nil
		}
		if !e.hasFor {
			r.Problem = ProblemHidden
			return nil
		}
		a, kind := parseNode(e.node)
		switch kind {
		case nodeHidden:
			r.Problem = ProblemHidden
			return nil
		case nodeInvalid:
			r.Problem = ProblemInvalid
			return nil
		}
		if !t.Trusts(a) {
			r.Client = a
			return e
		}
	}
	if w.n > len(w.ring) {
		r.Problem = ProblemTooMany
		return nil
	}
	// Every entry is a trusted proxy: the leftmost one sent the request,
	// such as a client inside the trusted network.
	r.Client, _ = parseNode(e.node)
	return e
}

// element is one entry of a list: an address of X-Forwarded-For or an
// element of Forwarded. Its slices point into the head, or into a copy of
// a quoted string.
type element struct {
	node        []byte
	proto, host []byte
	hasFor      bool
	// bad marks a part of Forwarded that does not parse. Parsing of that
	// field stops there.
	bad bool
}

// walk keeps the last entries of a list, enough to read MaxHops trusted
// proxies and the client before them, however long the list is.
type walk struct {
	ring [MaxHops + 1]element
	n    int
}

func (w *walk) add(e element) {
	w.ring[w.n%len(w.ring)] = e
	w.n++
}

// splitList calls f for each element of a comma-separated list, without
// the white space around it. Empty elements are skipped, as RFC 9110 asks.
// f returns false to stop.
func splitList(v []byte, f func([]byte) bool) {
	for len(v) > 0 {
		var entry []byte
		if i := bytes.IndexByte(v, ','); i >= 0 {
			entry, v = v[:i], v[i+1:]
		} else {
			entry, v = v, nil
		}
		entry = bytes.Trim(entry, " \t")
		if len(entry) > 0 && !f(entry) {
			return
		}
	}
}

// last returns the rightmost element of all the lists in vs, nil if there
// is none: the one the nearest proxy wrote.
func last(vs [][]byte) []byte {
	for i := len(vs) - 1; i >= 0; i-- {
		var l []byte
		splitList(vs[i], func(e []byte) bool {
			l = e
			return true
		})
		if l != nil {
			return l
		}
	}
	return nil
}

func proto(b []byte) string {
	switch {
	case bytes.EqualFold(b, []byte("http")):
		return "http"
	case bytes.EqualFold(b, []byte("https")):
		return "https"
	}
	return ""
}

// host returns b if it is a host name or IP address with an optional port,
// "" otherwise. The name allows letters, digits, hyphens, dots and
// underscores, so that it holds nothing a reader cannot see.
func host(b []byte) string {
	if len(b) == 0 || len(b) > MaxHostBytes {
		return ""
	}
	name := b
	if b[0] == '[' {
		end := bytes.IndexByte(b, ']')
		if end < 0 {
			return ""
		}
		a, err := netip.ParseAddr(string(b[1:end]))
		if err != nil || !a.Is6() || a.Zone() != "" {
			return ""
		}
		if rest := b[end+1:]; len(rest) > 0 && (rest[0] != ':' || !validPort(rest[1:])) {
			return ""
		}
		return string(b)
	}
	if i := bytes.LastIndexByte(b, ':'); i >= 0 {
		if !validPort(b[i+1:]) {
			return ""
		}
		name = b[:i]
	}
	if len(name) == 0 || len(name) > 253 {
		return ""
	}
	for _, c := range name {
		if !alnum(c) && c != '-' && c != '.' && c != '_' {
			return ""
		}
	}
	return string(b)
}

// validPort reports whether p is a port number of 1 to 5 digits up to 65535.
func validPort(p []byte) bool {
	if len(p) == 0 || len(p) > 5 {
		return false
	}
	n := 0
	for _, c := range p {
		if c < '0' || c > '9' {
			return false
		}
		n = n*10 + int(c-'0')
	}
	return n <= 65535
}

// Kinds of a node.
const (
	nodeAddr = iota
	nodeHidden
	nodeInvalid
)

// parseNode reads an address with an optional port, as in X-Forwarded-For
// and the "for" of Forwarded: 192.0.2.1, 192.0.2.1:4711, 2001:db8::1,
// [2001:db8::1] or [2001:db8::1]:4711. "unknown" and identifiers that start
// with an underscore, each with an optional port, are hidden. Zones are
// invalid: they name an interface of the proxy, not a client.
func parseNode(b []byte) (netip.Addr, int) {
	name := b
	if len(b) > 0 && b[0] == '[' {
		end := bytes.IndexByte(b, ']')
		if end < 0 {
			return netip.Addr{}, nodeInvalid
		}
		if rest := b[end+1:]; len(rest) > 0 && (rest[0] != ':' || !validNodePort(rest[1:])) {
			return netip.Addr{}, nodeInvalid
		}
		a, err := netip.ParseAddr(string(b[1:end]))
		if err != nil || !a.Is6() || a.Zone() != "" {
			return netip.Addr{}, nodeInvalid
		}
		return a.Unmap(), nodeAddr
	}
	if a, err := netip.ParseAddr(string(b)); err == nil {
		if a.Zone() != "" {
			return netip.Addr{}, nodeInvalid
		}
		return a.Unmap(), nodeAddr
	}
	// IPv4 or a hidden name with a port; an IPv6 address without brackets
	// was read above.
	if i := bytes.LastIndexByte(b, ':'); i >= 0 {
		if !validNodePort(b[i+1:]) {
			return netip.Addr{}, nodeInvalid
		}
		name = b[:i]
	}
	if bytes.EqualFold(name, []byte("unknown")) || obfuscated(name) {
		return netip.Addr{}, nodeHidden
	}
	a, err := netip.ParseAddr(string(name))
	if err != nil || !a.Is4() {
		return netip.Addr{}, nodeInvalid
	}
	return a, nodeAddr
}

// validNodePort accepts a port number or an obfuscated port (RFC 7239,
// section 6.3).
func validNodePort(p []byte) bool {
	return validPort(p) || obfuscated(p)
}

// obfuscated reports an identifier of RFC 7239, section 6.3: an underscore
// and then letters, digits, dots, underscores and hyphens.
func obfuscated(b []byte) bool {
	if len(b) < 2 || b[0] != '_' {
		return false
	}
	for _, c := range b[1:] {
		if !alnum(c) && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// alnum reports an ASCII letter or digit.
func alnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// ClientOf returns the address of the client of r as the listener believes
// it: what a trusted proxy reported, otherwise the direct peer. A trusted
// peer that sent no forwarding header at all is the client itself, such as
// an analyst on the machine of the proxy. ok is false when the peer has no
// IP address, and when a trusted proxy's report names no client for any
// other reason: such a request did not come through the proxy as
// configured, and whoever sent it must not be counted as the proxy, which
// would give it the proxy's share of whatever is counted per client.
func (t *Trust) ClientOf(r *http.Request) (netip.Addr, bool) {
	peer, ok := PeerAddr(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	rep := t.Resolve(peer, HeaderValues(r.Header))
	switch {
	case rep == nil, rep.Problem == ProblemMissing:
		return peer, true
	case rep.Problem == "":
		return rep.Client, true
	default:
		return netip.Addr{}, false
	}
}

// PeerAddr reads the address of a peer as net/http gives it, "host:port".
func PeerAddr(remoteAddr string) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap().WithZone(""), true
}

// HeaderValues reads fields from a header that net/http parsed.
func HeaderValues(h http.Header) Values {
	return func(name string) [][]byte {
		vs := h.Values(name)
		out := make([][]byte, len(vs))
		for i, v := range vs {
			out[i] = []byte(v)
		}
		return out
	}
}
