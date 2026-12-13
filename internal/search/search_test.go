// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package search

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestParseTerm(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		err  error
	}{
		{in: "UNION Select", want: "union select"},
		{in: "../", want: "../"},
		{in: `" OR 1=1 --`, want: `" or 1=1 --`},
		{in: "NEAR(a b)*", want: "near(a b)*"},
		{in: "Ünï", want: "Ünï"}, // only A to Z change case
		{in: "\u202ex", err: ErrTermShort},
		{in: "a\u202eb", want: "a\u202eb"},
		{in: "���", want: "���"},
		{in: "ab", err: ErrTermShort},
		{in: "éé", err: ErrTermShort},
		{in: "", err: ErrTermShort},
		{in: "ab\x00c", err: ErrTermText},
		{in: "line\r\nnext", err: ErrTermText},
		{in: "tab\there", err: ErrTermText},
		{in: "del\x7f!", err: ErrTermText},
		{in: "c1\u0085x", err: ErrTermText},
		{in: "bad\xffutf8", err: ErrTermText},
		{in: strings.Repeat("a", MaxTermBytes), want: strings.Repeat("a", MaxTermBytes)},
		{in: strings.Repeat("a", MaxTermBytes+1), err: ErrTermLong},
	} {
		got, err := ParseTerm(tc.in)
		if !errors.Is(err, tc.err) {
			t.Errorf("ParseTerm(%q) error %v, want %v", tc.in, err, tc.err)
			continue
		}
		if err == nil && got.String() != tc.want {
			t.Errorf("ParseTerm(%q) = %q, want %q", tc.in, got.String(), tc.want)
		}
		if err != nil && !got.IsZero() {
			t.Errorf("ParseTerm(%q) returned a term with an error", tc.in)
		}
	}
}

func TestText(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"GET /Index HTTP/1.1\r\nHost: X\r\n\r\n", "get /index http/1.1\nhost: x"},
		{"ab\x00abc\x00de", "abc"},
		{"\xff\xfeHello\xc3", "hello"},
		{"a\tbcd", "bcd"},
		{"ÄÖÜ\x1bxyz", "ÄÖÜ\nxyz"},
		{"\u0085zzz", "zzz"},
		{"", ""},
		{"\x00\x01\x02", ""},
		{"\xef\xbf\xbd\xef\xbf\xbd\xef\xbf\xbd", "���"},
	} {
		if got := Text([]byte(tc.in)); got != tc.want {
			t.Errorf("Text(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFind(t *testing.T) {
	term := func(s string) Term {
		tt, err := ParseTerm(s)
		if err != nil {
			t.Fatal(err)
		}
		return tt
	}
	b := []byte("Select x; SELECT y; seLect\x00select")
	places, n := Find(b, term("SELECT"), 2)
	if n != 4 || len(places) != 2 || places[0] != [2]int{0, 6} || places[1] != [2]int{10, 16} {
		t.Errorf("Find = %v, %d", places, n)
	}
	// Offsets count in the bytes as given, also after invalid UTF-8.
	places, n = Find([]byte("\xff\xffabc"), term("ABC"), 10)
	if n != 1 || places[0] != [2]int{2, 5} {
		t.Errorf("Find after invalid bytes = %v, %d", places, n)
	}
	// Matches do not overlap.
	if _, n := Find([]byte("aaaaa"), term("aaa"), 10); n != 1 {
		t.Errorf("overlapping matches counted: %d", n)
	}
	// Only A to Z fold.
	if _, n := Find([]byte("ÄBC"), term("äbc"), 10); n != 0 {
		t.Errorf("non-ASCII letters folded")
	}
	if _, n := Find([]byte("ab"), term("abc"), 10); n != 0 {
		t.Error("found in shorter bytes")
	}
	if _, n := Find([]byte("abc"), Term{}, 10); n != 0 {
		t.Error("zero term found something")
	}
}

// The index finds a request exactly when Find finds the term in its bytes:
// this is what makes a search by index complete and exact.
func TestTextAgreesWithFind(t *testing.T) {
	b := []byte("x\xc3\xc3\xa9t\xe9\x00ab\xe0\xc3\xa9t\xc3\xa9\xc3\xa9")
	for _, s := range []string{"ét", "éé", "\xc3\xa9t\xc3", "ab"} {
		check(t, b, s)
	}
}

func check(t *testing.T, b []byte, s string) {
	t.Helper()
	term, err := ParseTerm(s)
	if err != nil {
		return
	}
	_, n := Find(b, term, 1)
	inIndex := strings.Contains(Text(b), term.String())
	if (n > 0) != inIndex {
		t.Errorf("term %q in %q: Find %d, index %v", s, b, n, inIndex)
	}
}

func FuzzText(f *testing.F) {
	for _, s := range []string{"GET / HTTP/1.1\r\n", "\xff\xfeab\x00cdé\u202e", "ÄÖÜ\x85abc"} {
		f.Add([]byte(s), 0, 3)
	}
	f.Fuzz(func(t *testing.T, b []byte, from, n int) {
		text := Text(b)
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			t.Fatalf("Text(%q) = %q is not text", b, text)
		}
		for _, line := range strings.Split(text, "\n") {
			if line != "" && !IsText(line) {
				t.Fatalf("Text(%q) holds %q", b, line)
			}
		}
		if len(b) == 0 {
			return
		}
		start := int(uint(from) % uint(len(b)))
		end := min(len(b), start+int(uint(n)%32))
		check(t, b, string(b[start:end]))
		// A term made of the text itself is always found.
		for _, line := range strings.Split(text, "\n") {
			if utf8.RuneCountInString(line) >= MinTermRunes && len(line) <= MaxTermBytes {
				term, err := ParseTerm(line)
				if err != nil {
					t.Fatalf("a run of the index %q is no term: %v", line, err)
				}
				if _, n := Find(b, term, 1); n == 0 {
					t.Fatalf("run %q of the index not found in %q", line, b)
				}
			}
		}
		if bytes.Contains(b, []byte{0}) && strings.ContainsRune(text, 0) {
			t.Fatal("NUL in the index")
		}
	})
}
