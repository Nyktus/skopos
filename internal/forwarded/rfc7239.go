// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package forwarded

import "bytes"

// parseForwarded reads one value of the Forwarded field (RFC 7239) and calls
// emit for each element. White space around separators is allowed, as some
// proxies write it. An element may name each parameter once; a second one
// makes it bad, because which one a proxy meant cannot be known. Parameters
// other than for, proto and host are read and left alone.
//
// An element that does not parse is emitted as bad, and where the rest of
// the value starts cannot be known. A proxy may have appended its element to
// the value the client sent, though, so that a client could hide the
// proxy's element behind an open quote. After a bad element, the right end
// of the value is therefore read again: from the last comma leftwards, as
// long as what follows a comma parses whole. Those elements stand right of
// the bad one, where the proxies wrote them.
func parseForwarded(v []byte, emit func(element)) {
	bad := elements(v, emit)
	if bad < 0 {
		return
	}
	emit(element{bad: true})
	if tail := cleanTail(v[bad:]); tail != nil {
		elements(tail, emit)
	}
}

// Bounds of reading the right end again: proxies write short elements, so
// a few of them fit into the last bytes of a value; a client must not make
// each request parse its long value many times.
const (
	tailBytes  = 16 << 10
	tailCommas = 2*MaxHops + 2
)

// cleanTail returns the longest end of v that starts after a comma and
// parses whole, nil if there is none, within the bounds above.
func cleanTail(v []byte) []byte {
	var tail []byte
	end := len(v)
	for range tailCommas {
		i := bytes.LastIndexByte(v[:end], ',')
		if i < 0 || len(v)-i > tailBytes {
			break
		}
		if elements(v[i+1:], func(element) {}) >= 0 {
			if tail != nil {
				break
			}
		} else {
			tail = v[i+1:]
		}
		end = i
	}
	return tail
}

// elements emits the elements of v up to the first that does not parse,
// and returns its offset in v, or -1 when all of v parsed.
func elements(v []byte, emit func(element)) int {
	p := v
	for {
		p = skipOWS(p)
		if len(p) == 0 {
			return -1
		}
		if p[0] == ',' {
			// An empty element of the list.
			p = p[1:]
			continue
		}
		at := len(v) - len(p)
		var e element
		var seen uint8
		for {
			p = skipOWS(p)
			if len(p) == 0 || p[0] == ',' {
				break
			}
			if p[0] == ';' {
				p = p[1:]
				continue
			}
			name, value, rest, ok := pair(p)
			if !ok {
				return at
			}
			p = rest
			var bit uint8
			switch {
			case bytes.EqualFold(name, []byte("for")):
				bit, e.node, e.hasFor = 1, value, true
			case bytes.EqualFold(name, []byte("proto")):
				bit, e.proto = 2, value
			case bytes.EqualFold(name, []byte("host")):
				bit, e.host = 4, value
			case bytes.EqualFold(name, []byte("by")):
				bit = 8
			}
			if bit != 0 && seen&bit != 0 {
				return at
			}
			seen |= bit
			p = skipOWS(p)
			if len(p) > 0 && p[0] != ';' && p[0] != ',' {
				return at
			}
		}
		emit(e)
	}
}

// pair reads token "=" ( token / quoted-string ). The value of a quoted
// string is unescaped; it points into p unless it held an escape.
func pair(p []byte) (name, value, rest []byte, ok bool) {
	n := tokenLen(p)
	if n == 0 || n >= len(p) || p[n] != '=' {
		return nil, nil, nil, false
	}
	name, p = p[:n], p[n+1:]
	if len(p) > 0 && p[0] == '"' {
		value, rest, ok = quoted(p)
		return name, value, rest, ok
	}
	n = tokenLen(p)
	if n == 0 {
		return nil, nil, nil, false
	}
	return name, p[:n], p[n:], true
}

// quoted reads a quoted string at the start of p (RFC 9110, section 5.6.4).
func quoted(p []byte) (value, rest []byte, ok bool) {
	var copied []byte
	escaped := false
	for i := 1; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '"':
			if escaped {
				return copied, p[i+1:], true
			}
			return p[1:i], p[i+1:], true
		case c == '\\':
			if i+1 >= len(p) || !qdtext(p[i+1]) && p[i+1] != '"' && p[i+1] != '\\' {
				return nil, nil, false
			}
			if !escaped {
				escaped = true
				// Grown as needed, never sized by what follows: a field
				// of many escaped elements must not allocate its own
				// length for each of them.
				copied = append([]byte(nil), p[1:i]...)
			}
			i++
			copied = append(copied, p[i])
		case qdtext(c):
			if escaped {
				copied = append(copied, c)
			}
		default:
			return nil, nil, false
		}
	}
	return nil, nil, false
}

// qdtext reports a byte allowed in a quoted string without an escape:
// HTAB, SP and visible characters other than '"' and '\', and obs-text.
func qdtext(c byte) bool {
	return c == '\t' || c == ' ' || c == 0x21 || 0x23 <= c && c <= 0x5b || 0x5d <= c && c <= 0x7e || c >= 0x80
}

func skipOWS(p []byte) []byte {
	for len(p) > 0 && (p[0] == ' ' || p[0] == '\t') {
		p = p[1:]
	}
	return p
}

// tokenLen returns the length of the token at the start of p.
func tokenLen(p []byte) int {
	for i, c := range p {
		if !tchar(c) {
			return i
		}
	}
	return len(p)
}

// tchar reports a character of a token (RFC 9110, section 5.6.2).
func tchar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return bytes.IndexByte([]byte("!#$%&'*+-.^_`|~"), c) >= 0
}
