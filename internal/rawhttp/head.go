// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package rawhttp reads HTTP/1.x messages from the bytes as they arrived. It
// keeps what net/http normalizes away: the order, spelling and duplicates of
// header fields, line endings, folded lines and the exact request line. It
// complements the view of net/http and never replaces it: net/http decides
// whether a request is answered, this package describes what was sent.
//
// Every function tolerates any input, bounds its work by the length of the
// input and returns subslices of it instead of copies where it can.
package rawhttp

import "bytes"

// MaxFields bounds the number of header fields that ParseHead keeps. A head
// is bounded in bytes already; this bounds the memory of the field list for
// a head made of many tiny lines.
const MaxFields = 4096

// Head is the request line and the header fields of a request.
type Head struct {
	// End is the offset right after the empty line that ends the head, 0
	// when the input holds no complete head. Fields and the request line
	// are filled as far as the input goes either way.
	End int
	// Leading counts the empty lines before the request line, which
	// RFC 9112 asks servers to ignore.
	Leading int
	// Line is the offset of the request line. The method starts there,
	// the target one byte after the method, and the protocol one byte
	// after the target.
	Line int
	// Method, Target and Proto are the parts of the request line. The
	// method ends at the first space and the protocol starts after the
	// last one; the target is what lies between, spaces included. A part
	// that is missing is nil.
	Method, Target, Proto []byte
	Fields                []Field
	// Dropped counts the fields beyond MaxFields.
	Dropped int
	// BareLF reports that at least one line ended with LF alone.
	BareLF bool
}

// Field is one header field as it arrived.
type Field struct {
	// Name is everything before the first colon, white space included, so
	// that "Host :" stays distinguishable from "Host:". A line without a
	// colon is all name.
	Name []byte
	// Value is the value without the white space around it. A folded
	// value is joined with single spaces, as RFC 9112 asks; Start and End
	// cover the original lines.
	Value []byte
	// Start and End are the offsets of the field's lines in the input,
	// line endings and continuation lines included. The name starts at
	// Start.
	Start, End int
	// ValueStart is the offset of Value in the input. It is -1 when the
	// value is not a piece of the input: for a folded value, which is
	// joined, and for a line without a colon.
	ValueStart int
	// NoColon reports a line without a colon.
	NoColon bool
	// Folded reports continuation lines (obs-fold).
	Folded bool
}

// Complete reports whether the input held the whole head.
func (h *Head) Complete() bool {
	return h.End > 0
}

// Get returns the value of the first field whose name equals name without
// regard to ASCII case, and whether there is one. Names with white space
// before the colon do not match, as for net/http.
func (h *Head) Get(name string) ([]byte, bool) {
	for i := range h.Fields {
		f := &h.Fields[i]
		if !f.NoColon && equalFold(f.Name, name) {
			return f.Value, true
		}
	}
	return nil, false
}

// ParseHead reads the head of a request from b. It never fails: what it
// cannot read is left out, and End stays 0 when the empty line that ends
// the head is missing.
func ParseHead(b []byte) Head {
	var h Head
	pos := 0
	// Empty lines before the request line.
	for {
		line, next, ok := readLine(b, pos, &h)
		if !ok {
			return h
		}
		if len(line) > 0 {
			h.Method, h.Target, h.Proto = splitRequestLine(line)
			h.Line = pos
			pos = next
			break
		}
		h.Leading++
		pos = next
	}
	for {
		start := pos
		line, next, ok := readLine(b, pos, &h)
		if !ok {
			return h
		}
		pos = next
		if len(line) == 0 {
			h.End = pos
			return h
		}
		if (line[0] == ' ' || line[0] == '\t') && len(h.Fields) > 0 {
			// A continuation line belongs to the field before it, which
			// may be one that was dropped.
			if h.Dropped == 0 {
				fold(&h.Fields[len(h.Fields)-1], line, pos)
			}
			continue
		}
		if len(h.Fields) >= MaxFields {
			h.Dropped++
			continue
		}
		f := Field{Start: start, End: pos, ValueStart: -1}
		if name, value, ok := bytes.Cut(line, []byte(":")); ok {
			f.Name, f.Value = name, trimOWS(value)
			f.ValueStart = start + len(name) + 1 + leadingOWS(value)
		} else {
			f.Name, f.NoColon = line, true
		}
		h.Fields = append(h.Fields, f)
	}
}

// readLine returns the line that starts at pos without its line ending, the
// offset after the line ending, and false if no line ending follows.
func readLine(b []byte, pos int, h *Head) (line []byte, next int, ok bool) {
	i := bytes.IndexByte(b[pos:], '\n')
	if i < 0 {
		return nil, 0, false
	}
	line = b[pos : pos+i]
	if n := len(line); n > 0 && line[n-1] == '\r' {
		line = line[:n-1]
	} else {
		h.BareLF = true
	}
	return line, pos + i + 1, true
}

func splitRequestLine(line []byte) (method, target, proto []byte) {
	first := bytes.IndexByte(line, ' ')
	if first < 0 {
		return line, nil, nil
	}
	method = line[:first]
	last := bytes.LastIndexByte(line, ' ')
	if last == first {
		return method, line[first+1:], nil
	}
	return method, line[first+1 : last], line[last+1:]
}

// fold appends a continuation line to a field. The joined value is a new
// slice, so the input stays unchanged.
func fold(f *Field, line []byte, end int) {
	part := trimOWS(line)
	if !f.Folded {
		f.Value = append([]byte(nil), f.Value...)
		f.Folded = true
		f.ValueStart = -1
	}
	if len(part) > 0 {
		if len(f.Value) > 0 {
			f.Value = append(f.Value, ' ')
		}
		f.Value = append(f.Value, part...)
	}
	f.End = end
}

// leadingOWS counts the spaces and tabs at the start of b.
func leadingOWS(b []byte) int {
	n := 0
	for n < len(b) && (b[n] == ' ' || b[n] == '\t') {
		n++
	}
	return n
}

func trimOWS(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t') {
		b = b[1:]
	}
	for len(b) > 0 && (b[len(b)-1] == ' ' || b[len(b)-1] == '\t') {
		b = b[:len(b)-1]
	}
	return b
}

// equalFold compares ASCII letters without case and every other byte
// exactly, so that no Unicode folding (the Kelvin sign K and k) applies.
func equalFold(b []byte, s string) bool {
	if len(b) != len(s) {
		return false
	}
	for i := range b {
		if lower(b[i]) != lower(s[i]) {
			return false
		}
	}
	return true
}

func lower(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
