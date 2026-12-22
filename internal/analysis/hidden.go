// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"unicode/utf8"
)

// Hidden text: characters that a reader does not see but a program reads.
// The web UI marks every invisible character in the text it shows; the
// analysis reports only those that hide something, so that ordinary text in
// any language stays without a finding:
//
//   - Tag characters (U+E0000–U+E007F) mirror ASCII invisibly and smuggle
//     text past a reader, a filter or a language model. The finding carries
//     the text they spell. A flag of a subdivision, such as that of
//     Scotland, is made of tag characters after U+1F3F4 and is left out.
//   - Bidirectional overrides, embeddings and isolates reorder what a reader
//     sees (Trojan Source). The marks LRM, RLM and ALM are left out: right
//     to left text needs them.
//   - Zero-width characters between two printable ASCII characters split a
//     word such as "admin" for a filter while it reads the same. Between
//     other characters they join emoji or shape Persian or Indic text, and a
//     byte order mark at the start of text is ordinary.
//
// Unusual spaces, the soft hyphen and variation selectors are ordinary text
// and get no code; the web UI marks them.

// Codes of hidden text.
const (
	CodeTagCharacters = "tag_characters"
	CodeBidiControl   = "bidi_control"
	CodeZeroWidth     = "zero_width"
)

// maxHiddenRuns bounds the findings of one code of hidden text in one
// buffer. A body made of nothing else would otherwise fill the findings
// that are collected; beyond the bound the code still counts.
const maxHiddenRuns = 64

// blackFlag starts a flag made of tag characters.
const blackFlag = 0x1F3F4

// cancelTag ends a sequence of tag characters.
const cancelTag = 0xE007F

// hiddenClass returns the code of hidden text a code point belongs to, or "".
func hiddenClass(r rune) string {
	switch {
	case r >= 0xE0000 && r <= 0xE007F:
		return CodeTagCharacters
	case r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069:
		return CodeBidiControl
	case r >= 0x200B && r <= 0x200D, r >= 0x2060 && r <= 0x2064, r == 0xFEFF:
		return CodeZeroWidth
	}
	return ""
}

// hiddenRun is a run of hidden characters of one code. Decoded holds the
// ASCII that tag characters spell.
type hiddenRun struct {
	code       string
	start, end int
	decoded    []byte
}

// findHidden calls emit for every run of hidden characters in b, at most
// maxHiddenRuns of each code. Invalid UTF-8 ends a run.
func findHidden(b []byte, emit func(hiddenRun)) {
	counts := map[string]int{}
	for i := 0; i < len(b); {
		// Every hidden character starts with one of these bytes; the rest
		// is skipped without decoding.
		if c := b[i]; c != 0xE2 && c != 0xEF && c != 0xF3 {
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		code := hiddenClass(r)
		if code == "" {
			i += size
			continue
		}
		start := i
		if code == CodeTagCharacters && precededByFlag(b, start) {
			if n := flagTags(b[start:]); n > 0 {
				i += n
				continue
			}
		}
		end := i
		var decoded []byte
		for end < len(b) {
			r, size := utf8.DecodeRune(b[end:])
			if hiddenClass(r) != code {
				break
			}
			if code == CodeTagCharacters {
				decoded = append(decoded, byte(r-0xE0000)) //nolint:gosec // G115: a tag character is at most 0x7F above U+E0000
			}
			end += size
		}
		i = end
		if code == CodeZeroWidth && (start == 0 || !printableASCII(b[start-1]) || end == len(b) || !printableASCII(b[end])) {
			continue
		}
		if counts[code] >= maxHiddenRuns {
			continue
		}
		counts[code]++
		emit(hiddenRun{code: code, start: start, end: end, decoded: decoded})
	}
}

// precededByFlag reports U+1F3F4 right before i.
func precededByFlag(b []byte, i int) bool {
	if i < 4 {
		return false
	}
	r, size := utf8.DecodeLastRune(b[:i])
	return r == blackFlag && size == 4
}

// flagTags returns the length of the tag characters of a flag at the start
// of b, as Unicode defines them for emoji (UTS #51): two to seven tag
// letters a to z or digits, then the cancel tag. It returns 0 when b does
// not start with one.
func flagTags(b []byte) int {
	n, letters := 0, 0
	for n < len(b) {
		r, size := utf8.DecodeRune(b[n:])
		n += size
		switch {
		case r == cancelTag:
			if letters >= 2 && letters <= 7 {
				return n
			}
			return 0
		case r >= 0xE0061 && r <= 0xE007A, r >= 0xE0030 && r <= 0xE0039:
			letters++
			if letters > 7 {
				return 0
			}
		default:
			return 0
		}
	}
	return 0
}

func printableASCII(c byte) bool {
	return c > 0x20 && c < 0x7F
}

// scanHidden adds the hidden text in b: the codes that mark attacks when
// attacks is true, the others when it is false, so that a caller can search
// for attacks before tokens and for the rest after them.
func scanHidden(c *collector, list *[]*node, b []byte, in Part, attacks bool) {
	findHidden(b, func(h hiddenRun) {
		if attackCodes[h.code] != attacks {
			return
		}
		c.add(list, Finding{Code: h.code, In: in, Start: h.start, End: h.end}, h.decoded)
	})
}

// firstHidden returns the first run of each code of hidden text in b.
func firstHidden(b []byte) []hiddenRun {
	var out []hiddenRun
	seen := map[string]bool{}
	findHidden(b, func(h hiddenRun) {
		if !seen[h.code] {
			seen[h.code] = true
			out = append(out, h)
		}
	})
	return out
}
