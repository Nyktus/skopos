// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package search defines what the search over captured requests finds and
// where: text, as strings(1) finds it, in the head, in the first
// IndexedBodyBytes of the body as received and of the decoded data of a
// chunked body, and in the beginning of a decompressed body. Letters A to Z
// match in either case; every other byte matches exactly.
//
// Text is every run of characters that are valid UTF-8 and not control
// characters. A search term is text itself, so every place it occurs in the
// bytes lies within one run, and an index of the runs finds exactly the
// requests that contain the term. Indexing only the runs keeps random bytes,
// which make the largest index for their size, out of it.
package search

import (
	"bytes"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Version changes whenever Text or the parts that are searched change, so
// that the index of stored requests is built again.
const Version = 2

// Limits of the search.
const (
	// MinTermRunes is the shortest term: the index holds sequences of three
	// characters.
	MinTermRunes = 3
	// MaxTermBytes bounds a term.
	MaxTermBytes = 256
	// IndexedBodyBytes of a body, as received and decoded, are searched:
	// what the detail of a request shows of it.
	IndexedBodyBytes = 64 << 10
	// MaxIndexRatio bounds the decompressed bytes that are searched to this
	// many times the stored body. 30 stored bytes can expand to 64 KiB, so
	// without it a sender could fill the disk with the index while the
	// limit of stored bytes is far away. Text and JSON shrink to a tenth or
	// so and stay searchable.
	MaxIndexRatio = 16
)

// BodyPart returns the part of a body that is searched, as received or
// decoded from its chunks.
func BodyPart(b []byte) []byte {
	return b[:min(len(b), IndexedBodyBytes)]
}

// DecompressedPart returns the part of a decompressed body that is searched;
// stored is the size of the stored body it comes from.
func DecompressedPart(b []byte, stored int) []byte {
	return b[:min(len(b), IndexedBodyBytes, MaxIndexRatio*stored)]
}

// Errors of ParseTerm. Their texts are fixed sentences.
var (
	ErrTermShort = errors.New("the search term must have at least 3 characters")
	ErrTermLong  = errors.New("the search term must not be longer than 256 bytes")
	ErrTermText  = errors.New("the search term must be text without control characters")
)

// Term is a checked search term with the letters A to Z in lower case.
type Term struct {
	lower string
}

// ParseTerm checks a term as an analyst typed it.
func ParseTerm(s string) (Term, error) {
	switch {
	case len(s) > MaxTermBytes:
		return Term{}, ErrTermLong
	case !IsText(s):
		return Term{}, ErrTermText
	case utf8.RuneCountInString(s) < MinTermRunes:
		return Term{}, ErrTermShort
	}
	return Term{lower: lowerASCII(s)}, nil
}

// String returns the term with the letters A to Z in lower case, the form
// in which Text writes the index.
func (t Term) String() string {
	return t.lower
}

// IsZero reports a term that ParseTerm did not make.
func (t Term) IsZero() bool {
	return t.lower == ""
}

// IsText reports whether s holds text only: valid UTF-8 without control
// characters.
func IsText(s string) bool {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !textRune(r, size) {
			return false
		}
		i += size
	}
	return true
}

// textRune reports whether a rune decoded with the given size belongs to
// text; utf8.RuneError of size 1 is invalid UTF-8.
func textRune(r rune, size int) bool {
	return (r != utf8.RuneError || size > 1) && !unicode.IsControl(r)
}

func lowerASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// Text returns what the index holds of b: every run of text of at least
// MinTermRunes characters, the letters A to Z in lower case, separated by
// line feeds. A line feed is a control character, so no term spans two runs.
// The result is valid UTF-8 without NUL, so that every store keeps it as
// text.
func Text(b []byte) string {
	var out strings.Builder
	start, runes := -1, 0
	flush := func(end int) {
		if start >= 0 && runes >= MinTermRunes {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(lowerASCII(string(b[start:end])))
		}
		start, runes = -1, 0
	}
	for i := 0; i < len(b); {
		r, size := utf8.DecodeRune(b[i:])
		if !textRune(r, size) {
			flush(i)
		} else {
			if start < 0 {
				start = i
			}
			runes++
		}
		i += size
	}
	flush(len(b))
	return out.String()
}

// Find returns where t occurs in b, at most limit places, and how many there
// are. Places do not overlap: the search goes on after the end of a match.
func Find(b []byte, t Term, limit int) (places [][2]int, count int) {
	if t.IsZero() || len(b) < len(t.lower) {
		return nil, 0
	}
	hay := lowerBytes(b)
	needle := []byte(t.lower)
	for at := 0; at <= len(hay)-len(needle); {
		i := bytes.Index(hay[at:], needle)
		if i < 0 {
			break
		}
		start := at + i
		count++
		if len(places) < limit {
			places = append(places, [2]int{start, start + len(needle)})
		}
		at = start + len(needle)
	}
	return places, count
}

// lowerBytes copies b with the letters A to Z in lower case, byte by byte.
func lowerBytes(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}
