// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func params(ps []Param) string {
	var parts []string
	for _, p := range ps {
		if p.HasValue {
			parts = append(parts, fmt.Sprintf("%q=%q", p.Name, p.Value))
		} else {
			parts = append(parts, fmt.Sprintf("%q", p.Name))
		}
	}
	return strings.Join(parts, " ")
}

func TestQuery(t *testing.T) {
	for in, want := range map[string]string{
		"/":                       ``,
		"/?":                      ``,
		"/?a=1&b=2&a=3":           `"a"="1" "b"="2" "a"="3"`,
		"/?a&b=&=c":               `"a" "b"="" ""="c"`,
		"/?a=1=2":                 `"a"="1=2"`,
		"/?a&&b":                  `"a" "b"`,
		"/?x=%00%ff+y":            `"x"="%00%ff+y"`,
		"/p?q=1#frag":             `"q"="1"`,
		"/p?q=1?r=2":              `"q"="1?r=2"`,
		"http://h/p?a=\x00\xff":   `"a"="\x00\xff"`,
		"/?a=1;b=2":               `"a"="1;b=2"`,
		"/?%61=%62&%zz=%":         `"%61"="%62" "%zz"="%"`,
		"/?a=1&\x1b[31m=\x1b[0m&": `"a"="1" "\x1b[31m"="\x1b[0m"`,
	} {
		ps, dropped := Query([]byte(in))
		if got := params(ps); got != want || dropped != 0 {
			t.Errorf("Query(%q) = %s (dropped %d), want %s", in, got, dropped, want)
		}
	}
}

func TestQueryMaxParams(t *testing.T) {
	ps, dropped := Query([]byte("/?" + strings.Repeat("a&", MaxParams+5)))
	if len(ps) != MaxParams || dropped != 5 {
		t.Errorf("%d params, %d dropped", len(ps), dropped)
	}
}

func TestCookies(t *testing.T) {
	h := ParseHead([]byte("GET / HTTP/1.1\r\nCookie: a=1; b=2;c\r\nX: y\r\ncookie: a=3 ;  ; d=\"q;\"\r\nCookie2: no=1\r\nCookie : no=2\r\n\r\n"))
	cs, dropped := Cookies(&h)
	if got, want := params(cs), `"a"="1" "b"="2" "c" "a"="3" "d"="\"q" "\""`; got != want || dropped != 0 {
		t.Errorf("Cookies = %s (dropped %d), want %s", got, dropped, want)
	}
}

func TestCookiesMaxParams(t *testing.T) {
	line := "Cookie: " + strings.Repeat("a=1;", MaxParams-1) + "\r\n"
	h := ParseHead([]byte("GET / HTTP/1.1\r\n" + line + "Cookie: b=1; c=2; d=3\r\n\r\n"))
	cs, dropped := Cookies(&h)
	if len(cs) != MaxParams || dropped != 2 || string(cs[MaxParams-1].Name) != "b" {
		t.Errorf("%d cookies, %d dropped", len(cs), dropped)
	}
}

func TestUnescape(t *testing.T) {
	for _, tc := range []struct {
		in, out string
		plus    bool
		valid   bool
	}{
		{"abc", "abc", true, true},
		{"a%20b", "a b", false, true},
		{"a+b", "a+b", false, true},
		{"a+b", "a b", true, true},
		{"%00%FF%fF", "\x00\xff\xff", false, true},
		{"%", "%", false, false},
		{"%4", "%4", false, false},
		{"%zz%41", "%zzA", false, false},
		{"%%41", "%A", false, false},
		{"%2541", "%41", false, true},
	} {
		out, valid := Unescape([]byte(tc.in), tc.plus)
		if string(out) != tc.out || valid != tc.valid {
			t.Errorf("Unescape(%q, %v) = %q, %v; want %q, %v", tc.in, tc.plus, out, valid, tc.out, tc.valid)
		}
	}
}

func FuzzQuery(f *testing.F) {
	f.Add([]byte("/?a=1&b=%zz&&c#d"))
	f.Fuzz(func(t *testing.T, in []byte) {
		ps, dropped := Query(in)
		if len(ps) > MaxParams || dropped < 0 {
			t.Fatalf("%d params, %d dropped", len(ps), dropped)
		}
		for _, p := range ps {
			if !bytes.Contains(in, p.Name) || !bytes.Contains(in, p.Value) {
				t.Fatalf("param %q=%q not in the input", p.Name, p.Value)
			}
		}
	})
}

func FuzzUnescape(f *testing.F) {
	f.Add([]byte("a%20b+%zz%"), true)
	f.Fuzz(func(t *testing.T, in []byte, plus bool) {
		orig := bytes.Clone(in)
		out, valid := Unescape(in, plus)
		if !bytes.Equal(in, orig) {
			t.Fatal("input changed")
		}
		if len(out) > len(in) {
			t.Fatalf("output %d bytes from %d", len(out), len(in))
		}
		// Every "%" of a valid input starts an escape of three bytes that
		// becomes one byte.
		if pct := bytes.Count(in, []byte("%")); valid && len(in)-len(out) != 2*pct {
			t.Fatalf("%q: %d bytes from %d with %d escapes", in, len(out), len(in), pct)
		}
	})
}
