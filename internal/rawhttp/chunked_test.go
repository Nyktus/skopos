// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import (
	"bufio"
	"bytes"
	"io"
	"net/http/httputil"
	"strings"
	"testing"
)

func TestChunkScanner(t *testing.T) {
	for _, tc := range []struct {
		name       string
		in         string
		end        int // -1: not done
		err        bool
		bareLF     bool
		extensions bool
		trailers   bool
	}{
		{name: "simple", in: "5\r\nhello\r\n0\r\n\r\nNEXT", end: 15},
		{name: "two chunks", in: "3\r\nabc\r\n2\r\nde\r\n0\r\n\r\n", end: 20},
		{name: "upper hex", in: "A\r\n0123456789\r\n0\r\n\r\n", end: 20},
		{name: "extension", in: "5;name=\"v\"\r\nhello\r\n0;x\r\n\r\n", end: 26, extensions: true},
		{name: "white space before extension", in: "5 \t;e\r\nhello\r\n0\r\n\r\n", end: 19, extensions: true},
		{name: "trailer", in: "1\r\na\r\n0\r\nX-T: 1\r\nY: 2\r\n\r\nrest", end: 25, trailers: true},
		{name: "bare LF", in: "1\na\n0\n\n", end: 7, bareLF: true},
		{name: "empty body", in: "0\r\n\r\n", end: 5},
		{name: "incomplete data", in: "5\r\nhel", end: -1},
		{name: "incomplete trailer", in: "0\r\nX: 1\r\n", end: -1, trailers: true},
		{name: "no hex", in: "x\r\n", end: -1, err: true},
		{name: "empty size", in: "\r\n", end: -1, err: true},
		{name: "0x prefix", in: "0x5\r\nhello\r\n0\r\n\r\n", end: -1, err: true},
		{name: "negative", in: "-1\r\n", end: -1, err: true},
		{name: "too many digits", in: "00000000000000001\r\na\r\n", end: -1, err: true},
		{name: "16 digits", in: "0000000000000001\r\na\r\n0\r\n\r\n", end: 26},
		{name: "data longer than size", in: "1\r\nab\r\n", end: -1, err: true},
		{name: "size line too long", in: "1;" + strings.Repeat("x", maxChunkLine) + "\r\n", end: -1, err: true},
		{name: "trailer line too long", in: "0\r\n" + strings.Repeat("x", maxChunkLine+1), end: -1, err: true},
		{name: "NUL in size", in: "1\x00\r\na\r\n", end: -1, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s ChunkScanner
			n, done := s.Write([]byte(tc.in))
			if tc.end >= 0 && (!done || n != tc.end) {
				t.Fatalf("Write = %d, %v; want end at %d", n, done, tc.end)
			}
			if tc.end < 0 && done {
				t.Fatalf("done at %d", n)
			}
			if (s.Err() != nil) != tc.err {
				t.Errorf("err = %v, want error %v", s.Err(), tc.err)
			}
			if s.BareLF != tc.bareLF || s.Extensions != tc.extensions || s.Trailers != tc.trailers {
				t.Errorf("flags bareLF %v extensions %v trailers %v", s.BareLF, s.Extensions, s.Trailers)
			}
			if s.Total != int64(n) {
				t.Errorf("Total %d, consumed %d", s.Total, n)
			}
			// Nothing more is consumed after the end or an error.
			if done || tc.err {
				if n2, _ := s.Write([]byte("more")); n2 != 0 {
					t.Errorf("consumed %d bytes after the end", n2)
				}
			}
		})
	}
}

func TestChunkScannerLargeSizeDoesNotAllocate(t *testing.T) {
	var s ChunkScanner
	if _, done := s.Write([]byte("ffffffffffffffff\r\n")); done || s.Err() != nil {
		t.Fatal("size line rejected")
	}
	allocs := testing.AllocsPerRun(10, func() { s.Write(make([]byte, 0)) })
	if allocs != 0 {
		t.Errorf("%v allocations", allocs)
	}
	if n, _ := s.Write(bytes.Repeat([]byte("x"), 1<<16)); n != 1<<16 {
		t.Errorf("consumed %d of the data", n)
	}
}

// encode frames data the way a Go client does.
func encode(tb testing.TB, pieces ...[]byte) []byte {
	tb.Helper()
	var b bytes.Buffer
	w := httputil.NewChunkedWriter(&b)
	for _, p := range pieces {
		if _, err := w.Write(p); err != nil {
			tb.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}
	b.WriteString("\r\n") // the empty trailer
	return b.Bytes()
}

// TestChunkScannerAgreesWithNetHTTP: the scanner ends a body exactly where
// the decoder of net/http ends it, for any data.
func TestChunkScannerAgreesWithNetHTTP(t *testing.T) {
	body := encode(t, []byte("abc"), bytes.Repeat([]byte{0, '\r', '\n'}, 1000), []byte("0\r\n\r\n"))
	in := append(bytes.Clone(body), "GET /smuggled HTTP/1.1\r\n\r\n"...)
	var s ChunkScanner
	n, done := s.Write(in)
	if !done || n != len(body) {
		t.Fatalf("end at %d (done %v), want %d", n, done, len(body))
	}
	decoded, err := io.ReadAll(httputil.NewChunkedReader(bytes.NewReader(body)))
	if err != nil || len(decoded) != 3+3000+5 {
		t.Fatalf("net/http decoded %d bytes: %v", len(decoded), err)
	}
}

func FuzzChunkScanner(f *testing.F) {
	f.Add([]byte("5\r\nhello\r\n0\r\n\r\n"), uint8(3))
	f.Add([]byte("1;e\na\n0\nT: x\n\nrest"), uint8(1))
	f.Add([]byte("ffffffffffffffff\r\n"), uint8(7))
	f.Fuzz(func(t *testing.T, in []byte, step uint8) {
		var whole ChunkScanner
		n, done := whole.Write(in)
		if n < 0 || n > len(in) || (!done && whole.Err() == nil && n != len(in)) {
			t.Fatalf("Write = %d, %v of %d bytes, err %v", n, done, len(in), whole.Err())
		}
		// Feeding the same bytes in pieces must give the same result.
		var pieces ChunkScanner
		size := int(step%17) + 1
		total, pdone := 0, false
		for i := 0; i < len(in) && !pdone && pieces.Err() == nil; i += size {
			k, d := pieces.Write(in[i:min(i+size, len(in))])
			total += k
			pdone = d
		}
		if total != n || pdone != done || (pieces.Err() == nil) != (whole.Err() == nil) {
			t.Fatalf("in pieces of %d: %d %v %v, whole: %d %v %v", size, total, pdone, pieces.Err(), n, done, whole.Err())
		}
		if whole.BareLF != pieces.BareLF || whole.Extensions != pieces.Extensions || whole.Trailers != pieces.Trailers {
			t.Fatal("flags differ in pieces")
		}
		// Where the decoder of net/http reads the last chunk without an
		// error, the scanner must not fail either.
		src := bytes.NewReader(in)
		br := bufio.NewReader(src)
		if _, err := io.ReadAll(httputil.NewChunkedReader(br)); err == nil {
			consumed := len(in) - src.Len() - br.Buffered()
			var s ChunkScanner
			if k, _ := s.Write(in[:consumed]); s.Err() != nil || k != consumed {
				t.Fatalf("net/http read %q, the scanner stopped at %d: %v", in[:consumed], k, s.Err())
			}
		}
		// Encoding the input as data must always be found whole.
		enc := encode(t, in)
		var e ChunkScanner
		if k, d := e.Write(append(enc, in...)); !d || k != len(enc) {
			t.Fatalf("encoded data: end at %d (done %v), want %d", k, d, len(enc))
		}
	})
}
