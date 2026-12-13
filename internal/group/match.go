// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"bytes"
)

// Scheme is how a request arrived at the capture role: over plain HTTP or
// over TLS. It decides the default port that the host of a request loses.
type Scheme uint8

// The schemes of the capture listeners.
const (
	HTTP Scheme = iota
	HTTPS
)

// String returns "http" or "https".
func (s Scheme) String() string {
	if s == HTTPS {
		return "https"
	}
	return "http"
}

// defaultPort returns the port that a host of the scheme has when it names
// none, with its colon.
func (s Scheme) defaultPort() string {
	if s == HTTPS {
		return ":443"
	}
	return ":80"
}

// ParseTarget returns the path that a request is matched by and the host
// that counts for it, from the request target and the Host header as they
// arrived on a listener of scheme. Both inputs are hostile; ParseTarget never fails and never
// panics.
//
// The path is the target up to the query, with percent escapes decoded
// ("%2F" becomes "/"). It is not cleaned: ".." stays and "//" is not merged,
// because what matters for an analyst is where the sender aimed. A target
// with an invalid escape is matched as it arrived. A target without a path
// (the asterisk form or the authority form of CONNECT) yields nil, which only
// a group on "/" matches.
//
// In the absolute form ("http://host/path"), the host comes from the target
// instead of the Host header, as HTTP requires of servers, and the scheme of
// the target decides the default port. The host is in ASCII lower case
// without the default port: 80 for HTTP, 443 for HTTPS.
func ParseTarget(target, hostHeader []byte, scheme Scheme) (path, host []byte) {
	host = hostHeader
	var raw []byte
	switch {
	case len(target) > 0 && target[0] == '/':
		raw = target
	case hasPrefixFold(target, "http://"), hasPrefixFold(target, "https://"):
		scheme = HTTP
		if hasPrefixFold(target, "https://") {
			scheme = HTTPS
		}
		rest := target[bytes.IndexByte(target, ':')+3:]
		end := bytes.IndexAny(rest, "/?")
		if end < 0 {
			end = len(rest)
		}
		authority := rest[:end]
		host = authority[bytes.LastIndexByte(authority, '@')+1:]
		raw = rest[end:]
		if len(raw) == 0 || raw[0] == '?' {
			// An empty path in the absolute form means "/".
			raw = []byte("/")
		}
	default:
		return nil, normalizeRequestHost(host, scheme)
	}
	if q := bytes.IndexByte(raw, '?'); q >= 0 {
		raw = raw[:q]
	}
	return decode(raw), normalizeRequestHost(host, scheme)
}

func hasPrefixFold(b []byte, prefix string) bool {
	return len(b) >= len(prefix) && bytes.EqualFold(b[:len(prefix)], []byte(prefix))
}

// decode resolves percent escapes into a new slice. On an invalid escape it
// returns a copy of raw unchanged, so that the result never aliases the
// target and never mixes decoded and undecoded parts.
func decode(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '%' {
			out = append(out, c)
			continue
		}
		if i+2 >= len(raw) || !isHex(raw[i+1]) || !isHex(raw[i+2]) {
			return append(make([]byte, 0, len(raw)), raw...)
		}
		out = append(out, unhex(raw[i+1])<<4|unhex(raw[i+2]))
		i += 2
	}
	return out
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

func unhex(c byte) byte {
	switch {
	case c <= '9':
		return c - '0'
	case c <= 'F':
		return c - 'A' + 10
	default:
		return c - 'a' + 10
	}
}

// normalizeRequestHost lowers ASCII letters only, so that no Unicode case
// folding turns one byte sequence into another, and removes the default
// port of scheme. The result is a new slice.
func normalizeRequestHost(h []byte, scheme Scheme) []byte {
	out := lowerASCII(h)
	if p := bytes.LastIndexByte(out, ':'); p > 0 && string(out[p:]) == scheme.defaultPort() && out[p-1] != ':' {
		out = out[:p]
	}
	return out
}

// lowerASCII returns a copy of b with ASCII letters in lower case and every
// other byte unchanged.
func lowerASCII(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

// matches reports whether a group with prefix and host takes a request with
// path and host. A prefix matches at segment boundaries only: "/test"
// matches "/test", "/test/" and "/test/a", but not "/testx".
func matches(prefix, groupHost string, path, host []byte) bool {
	if groupHost != "" && groupHost != string(host) {
		return false
	}
	if prefix == "/" {
		return true
	}
	if path == nil || !bytes.HasPrefix(path, []byte(prefix)) {
		return false
	}
	return len(path) == len(prefix) || path[len(prefix)] == '/'
}
