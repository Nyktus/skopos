// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import "bytes"

// MaxParams bounds the number of query parameters and cookies that Query and
// Cookies return.
const MaxParams = 4096

// Param is a name and value pair of a query or a cookie, as received.
type Param struct {
	Name, Value []byte
	// HasValue distinguishes "a=" (an empty value) from "a" (none).
	HasValue bool
	// Start and ValueStart are the offsets of Name and Value: in the
	// target for Query, in the head for Cookies. Both are -1 for a cookie
	// of a folded Cookie field, whose value is not a piece of the head.
	Start, ValueStart int
}

// Query splits the query of a request target into its parameters, in order
// and with duplicates. The query starts after the first "?"; a "#" ends it,
// although a target should never carry a fragment. Names and values stay
// escaped; Unescape decodes them for display. Empty pieces ("a&&b") are
// skipped. More than MaxParams parameters are cut off, and dropped reports
// how many.
func Query(target []byte) (params []Param, dropped int) {
	q := bytes.IndexByte(target, '?')
	if q < 0 {
		return nil, 0
	}
	query := target[q+1:]
	if i := bytes.IndexByte(query, '#'); i >= 0 {
		query = query[:i]
	}
	return split(query, q+1, '&', false)
}

// Form splits a body of the type application/x-www-form-urlencoded into its
// parameters, like Query; the offsets count from the start of the body.
func Form(body []byte) (params []Param, dropped int) {
	return split(body, 0, '&', false)
}

// Cookies splits the values of every Cookie field of h into cookies, in
// order and with duplicates. White space around each pair is removed, as
// browsers send "a=1; b=2".
func Cookies(h *Head) (cookies []Param, dropped int) {
	for i := range h.Fields {
		f := &h.Fields[i]
		if f.NoColon || !equalFold(f.Name, "cookie") {
			continue
		}
		base := f.ValueStart
		if base < 0 {
			base = 0
		}
		c, d := split(f.Value, base, ';', true)
		if f.ValueStart < 0 {
			for j := range c {
				c[j].Start, c[j].ValueStart = -1, -1
			}
		}
		dropped += d
		if room := MaxParams - len(cookies); len(c) > room {
			dropped += len(c) - room
			c = c[:room]
		}
		cookies = append(cookies, c...)
	}
	return cookies, dropped
}

// split cuts b at sep into parameters. base is the offset of b in the
// input that the offsets of the parameters count from.
func split(b []byte, base int, sep byte, trim bool) (params []Param, dropped int) {
	for pos := 0; pos <= len(b); {
		end := bytes.IndexByte(b[pos:], sep)
		if end < 0 {
			end = len(b)
		} else {
			end += pos
		}
		start := pos
		pos = end + 1
		piece := b[start:end]
		if trim {
			lead := leadingOWS(piece)
			start += lead
			piece = trimOWS(piece)
		}
		if len(piece) == 0 {
			continue
		}
		if len(params) >= MaxParams {
			dropped++
			continue
		}
		p := Param{Name: piece, Start: base + start, ValueStart: -1}
		if i := bytes.IndexByte(piece, '='); i >= 0 {
			p.Name, p.Value, p.HasValue = piece[:i], piece[i+1:], true
			p.ValueStart = base + start + i + 1
		}
		params = append(params, p)
	}
	return params, dropped
}

// Unescape decodes percent escapes and, if plus is set, "+" as a space, as
// in a query. An invalid escape stays as it is, and valid reports whether
// there was none. The result is bytes for display; it may contain any byte,
// NUL and invalid UTF-8 included.
func Unescape(b []byte, plus bool) (out []byte, valid bool) {
	if bytes.IndexByte(b, '%') < 0 && (!plus || bytes.IndexByte(b, '+') < 0) {
		return b, true
	}
	out = make([]byte, 0, len(b))
	valid = true
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '%' && i+2 < len(b) && isHex(b[i+1]) && isHex(b[i+2]):
			out = append(out, unhex(b[i+1])<<4|unhex(b[i+2]))
			i += 2
		case c == '%':
			valid = false
			out = append(out, c)
		case c == '+' && plus:
			out = append(out, ' ')
		default:
			out = append(out, c)
		}
	}
	return out, valid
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
