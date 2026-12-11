// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import (
	"bufio"
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

type wantField struct {
	name, value      string
	noColon, folded  bool
	rawStart, rawEnd int
}

func TestParseHead(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		in                    string
		end                   int
		method, target, proto string
		fields                []wantField
		leading               int
		bareLF                bool
	}{
		{
			name: "simple", in: "GET /a?b=c HTTP/1.1\r\nHost: x\r\n\r\nbody",
			end: 32, method: "GET", target: "/a?b=c", proto: "HTTP/1.1",
			fields: []wantField{{name: "Host", value: "x", rawStart: 21, rawEnd: 30}},
		},
		{
			name: "order, case and duplicates stay", in: "GET / HTTP/1.1\r\nhost: a\r\nX-A: 1\r\nx-a: 2\r\nHOST: b\r\n\r\n",
			end: 52, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{
				{name: "host", value: "a", rawStart: 16, rawEnd: 25},
				{name: "X-A", value: "1", rawStart: 25, rawEnd: 33},
				{name: "x-a", value: "2", rawStart: 33, rawEnd: 41},
				{name: "HOST", value: "b", rawStart: 41, rawEnd: 50},
			},
		},
		{
			name: "bare LF", in: "GET / HTTP/1.1\nA: 1\n\n",
			end: 21, method: "GET", target: "/", proto: "HTTP/1.1", bareLF: true,
			fields: []wantField{{name: "A", value: "1", rawStart: 15, rawEnd: 20}},
		},
		{
			name: "mixed line endings", in: "GET / HTTP/1.1\r\nA: 1\n\r\n",
			end: 23, method: "GET", target: "/", proto: "HTTP/1.1", bareLF: true,
			fields: []wantField{{name: "A", value: "1", rawStart: 16, rawEnd: 21}},
		},
		{
			name: "obs-fold", in: "GET / HTTP/1.1\r\nA: 1\r\n  2\r\n\t3 \r\nB: x\r\n\r\n",
			end: 40, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{
				{name: "A", value: "1 2 3", folded: true, rawStart: 16, rawEnd: 32},
				{name: "B", value: "x", rawStart: 32, rawEnd: 38},
			},
		},
		{
			name: "space before colon and empty value", in: "GET / HTTP/1.1\r\nHost : a\r\nX:\r\n\r\n",
			end: 32, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{
				{name: "Host ", value: "a", rawStart: 16, rawEnd: 26},
				{name: "X", value: "", rawStart: 26, rawEnd: 30},
			},
		},
		{
			name: "line without colon", in: "GET / HTTP/1.1\r\nnonsense\r\n\r\n",
			end: 28, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{{name: "nonsense", noColon: true, rawStart: 16, rawEnd: 26}},
		},
		{
			name: "leading empty lines", in: "\r\n\nGET / HTTP/1.1\r\n\r\n",
			end: 21, leading: 2, method: "GET", target: "/", proto: "HTTP/1.1", bareLF: true,
		},
		{
			name: "space in target", in: "GET /a b HTTP/1.1\r\n\r\n",
			end: 21, method: "GET", target: "/a b", proto: "HTTP/1.1",
		},
		{
			name: "HTTP/0.9", in: "GET /\r\n\r\n",
			end: 9, method: "GET", target: "/",
		},
		{
			name: "no space", in: "GARBAGE\r\n\r\n",
			end: 11, method: "GARBAGE",
		},
		{
			name: "hostile bytes", in: "G\x00T /\x1b[31m\xff HTTP/1.1\r\nX-\xfe: \x00\x7f\r\n\r\n",
			end: 33, method: "G\x00T", target: "/\x1b[31m\xff", proto: "HTTP/1.1",
			fields: []wantField{{name: "X-\xfe", value: "\x00\x7f", rawStart: 22, rawEnd: 31}},
		},
		{
			name: "CR inside a value stays", in: "GET / HTTP/1.1\r\nA: 1\r2\r\n\r\n",
			end: 26, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{{name: "A", value: "1\r2", rawStart: 16, rawEnd: 24}},
		},
		{
			name: "incomplete", in: "GET / HTTP/1.1\r\nHost: a\r\nX: partial",
			end: 0, method: "GET", target: "/", proto: "HTTP/1.1",
			fields: []wantField{{name: "Host", value: "a", rawStart: 16, rawEnd: 25}},
		},
		{name: "empty", in: ""},
		{name: "only line endings", in: "\r\n\r\n\n", leading: 3, bareLF: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := ParseHead([]byte(tc.in))
			if h.End != tc.end || h.Leading != tc.leading || h.BareLF != tc.bareLF {
				t.Errorf("end %d leading %d bareLF %v, want %d %d %v", h.End, h.Leading, h.BareLF, tc.end, tc.leading, tc.bareLF)
			}
			for name, pair := range map[string][2]string{
				"method": {string(h.Method), tc.method}, "target": {string(h.Target), tc.target}, "proto": {string(h.Proto), tc.proto},
			} {
				if pair[0] != pair[1] {
					t.Errorf("%s = %q, want %q", name, pair[0], pair[1])
				}
			}
			if len(h.Fields) != len(tc.fields) {
				t.Fatalf("fields = %d, want %d: %+v", len(h.Fields), len(tc.fields), h.Fields)
			}
			for i, f := range h.Fields {
				w := tc.fields[i]
				if string(f.Name) != w.name || string(f.Value) != w.value || f.NoColon != w.noColon ||
					f.Folded != w.folded || f.Start != w.rawStart || f.End != w.rawEnd {
					t.Errorf("field %d = {%q %q noColon=%v folded=%v %d..%d}, want %+v",
						i, f.Name, f.Value, f.NoColon, f.Folded, f.Start, f.End, w)
				}
			}
		})
	}
}

func TestParseHeadMissingPartsAreNil(t *testing.T) {
	h := ParseHead([]byte("GET\r\n\r\n"))
	if h.Target != nil || h.Proto != nil {
		t.Errorf("target %q proto %q, want nil", h.Target, h.Proto)
	}
	h = ParseHead([]byte("GET  HTTP/1.1\r\n\r\n"))
	if h.Target == nil || len(h.Target) != 0 {
		t.Errorf("empty target = %#v, want empty and not nil", h.Target)
	}
}

func TestParseHeadFoldKeepsInput(t *testing.T) {
	in := []byte("GET / HTTP/1.1\r\nA: 1\r\n 2\r\n\r\n")
	orig := bytes.Clone(in)
	_ = ParseHead(in)
	if !bytes.Equal(in, orig) {
		t.Errorf("input changed to %q", in)
	}
}

func TestParseHeadMaxFields(t *testing.T) {
	var b strings.Builder
	b.WriteString("GET / HTTP/1.1\r\n")
	for i := range MaxFields + 3 {
		fmt.Fprintf(&b, "A%d: x\r\n", i)
	}
	// A continuation line after the cut belongs to a dropped field and must
	// not extend the last kept one.
	b.WriteString(" more\r\n\r\n")
	h := ParseHead([]byte(b.String()))
	if len(h.Fields) != MaxFields || h.Dropped != 3 || !h.Complete() {
		t.Fatalf("fields %d, dropped %d, complete %v", len(h.Fields), h.Dropped, h.Complete())
	}
	if last := h.Fields[MaxFields-1]; last.Folded || string(last.Value) != "x" {
		t.Errorf("last kept field = %q folded %v", last.Value, last.Folded)
	}
}

func TestGet(t *testing.T) {
	h := ParseHead([]byte("GET / HTTP/1.1\r\nHost : wrong\r\nhOsT: a\r\nHost: b\r\nKey: kelvin\r\n\r\n"))
	if v, ok := h.Get("Host"); !ok || string(v) != "a" {
		t.Errorf("Get(Host) = %q, %v", v, ok)
	}
	if _, ok := h.Get("Key"); ok {
		t.Error("the Kelvin sign matched K")
	}
	if _, ok := h.Get("X"); ok {
		t.Error("missing field found")
	}
}

// TestParseHeadAgreesWithNetHTTP checks that for heads net/http accepts, the
// head ends where net/http stopped reading and the request line agrees, so
// that a request is matched to the same group whichever view is used.
func TestParseHeadAgreesWithNetHTTP(t *testing.T) {
	for _, in := range headCorpus {
		checkAgainstNetHTTP(t, []byte(in))
	}
}

var headCorpus = []string{
	"GET / HTTP/1.1\r\nHost: a\r\n\r\n",
	"POST /x?y=z HTTP/1.1\r\nHost: a\r\nContent-Length: 3\r\n\r\nabc",
	"GET / HTTP/1.1\nHost: a\n\n",
	"GET / HTTP/1.1\r\nHost: a\r\nX: 1\r\n 2\r\n\r\n",
	"GET http://h/p HTTP/1.1\r\nHost: other\r\n\r\n",
	"OPTIONS * HTTP/1.1\r\nHost: a\r\n\r\n",
	"GET / HTTP/1.0\r\n\r\n",
	"\r\nGET / HTTP/1.1\r\nHost: a\r\n\r\n",
	"GET /\x00 HTTP/1.1\r\nHost: a\r\n\r\n",
	"GET / HTTP/1.1\r\nHost: a\r\nX: \xff\x00\r\n\r\n",
	"GET / HTTP/1.1\r\nHost: a\r\n\r\nGET /second HTTP/1.1\r\n\r\n",
}

func checkAgainstNetHTTP(t *testing.T, in []byte) {
	t.Helper()
	src := bytes.NewReader(in)
	br := bufio.NewReader(src)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	consumed := len(in) - src.Len() - br.Buffered()
	h := ParseHead(in)
	if h.End != consumed {
		t.Fatalf("%q: head ends at %d, net/http read %d", in, h.End, consumed)
	}
	if string(h.Method) != req.Method || string(h.Target) != req.RequestURI {
		t.Fatalf("%q: request line %q %q, net/http %q %q", in, h.Method, h.Target, req.Method, req.RequestURI)
	}
}

func FuzzParseHead(f *testing.F) {
	for _, in := range headCorpus {
		f.Add([]byte(in))
	}
	f.Add([]byte("GET / HTTP/1.1\r\nA: 1\r\n\t2\r\nB\r\n\r\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		orig := bytes.Clone(in)
		h := ParseHead(in)
		if !bytes.Equal(in, orig) {
			t.Fatal("input changed")
		}
		if h.End < 0 || h.End > len(in) {
			t.Fatalf("end %d of %d bytes", h.End, len(in))
		}
		if h.Complete() && !bytes.HasSuffix(in[:h.End], []byte("\n")) {
			t.Fatalf("head does not end with a line ending: %q", in[:h.End])
		}
		if len(h.Fields) > MaxFields {
			t.Fatalf("%d fields", len(h.Fields))
		}
		prev := 0
		for _, fl := range h.Fields {
			if fl.Start < prev || fl.End <= fl.Start || fl.End > len(in) || (h.Complete() && fl.End > h.End) {
				t.Fatalf("field range %d..%d after %d, end %d", fl.Start, fl.End, prev, h.End)
			}
			if !bytes.HasPrefix(in[fl.Start:fl.End], fl.Name) {
				t.Fatalf("name %q does not start its lines %q", fl.Name, in[fl.Start:fl.End])
			}
			if (fl.ValueStart < 0) != (fl.Folded || fl.NoColon) ||
				fl.ValueStart >= 0 && !bytes.Equal(in[fl.ValueStart:fl.ValueStart+len(fl.Value)], fl.Value) {
				t.Fatalf("value %q not at offset %d of %q", fl.Value, fl.ValueStart, in[fl.Start:fl.End])
			}
			prev = fl.End
		}
		if h.Method != nil && !bytes.HasPrefix(in[h.Line:], h.Method) ||
			h.Target != nil && !bytes.HasPrefix(in[h.Line+len(h.Method)+1:], h.Target) ||
			h.Proto != nil && !bytes.HasPrefix(in[h.Line+len(h.Method)+1+len(h.Target)+1:], h.Proto) {
			t.Fatalf("request line not at offset %d: %q %q %q", h.Line, h.Method, h.Target, h.Proto)
		}
		checkAgainstNetHTTP(t, in)
		cookies, _ := Cookies(&h)
		for _, c := range cookies {
			if c.Start >= 0 && !bytes.Equal(in[c.Start:c.Start+len(c.Name)], c.Name) ||
				c.ValueStart >= 0 && !bytes.Equal(in[c.ValueStart:c.ValueStart+len(c.Value)], c.Value) ||
				(c.ValueStart >= 0) != (c.HasValue && c.Start >= 0) {
				t.Fatalf("cookie %+v not at its offsets", c)
			}
		}
	})
}
