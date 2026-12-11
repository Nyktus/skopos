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
}

// Query splits the query of a request target into its parameters, in order
// and with duplicates. The query starts after the first "?"; a "#" ends it,
// although a target should never carry a fragment. Names and values stay
// escaped; Unescape decodes them for display. Empty pieces ("a&&b") are
// skipped. More than MaxParams parameters are cut off, and dropped reports
// how many.
func Query(target []byte) (params []Param, dropped int) {
	_, query, ok := bytes.Cut(target, []byte("?"))
	if !ok {
		return nil, 0
	}
	if i := bytes.IndexByte(query, '#'); i >= 0 {
		query = query[:i]
	}
	return split(query, '&', false)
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
		c, d := split(f.Value, ';', true)
		dropped += d
		if room := MaxParams - len(cookies); len(c) > room {
			dropped += len(c) - room
			c = c[:room]
		}
		cookies = append(cookies, c...)
	}
	return cookies, dropped
}

func split(b []byte, sep byte, trim bool) (params []Param, dropped int) {
	for piece := range bytes.SplitSeq(b, []byte{sep}) {
		if trim {
			piece = trimOWS(piece)
		}
		if len(piece) == 0 {
			continue
		}
		if len(params) >= MaxParams {
			dropped++
			continue
		}
		name, value, ok := bytes.Cut(piece, []byte("="))
		params = append(params, Param{Name: name, Value: value, HasValue: ok})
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
