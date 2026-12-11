// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package rawhttp

import (
	"bufio"
	"bytes"
	"io"
	"net/http/httputil"
	"slices"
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

func TestDecodeChunked(t *testing.T) {
	for _, tc := range []struct {
		name, in, data  string
		complete, err   bool
		chunks, trailer int
		ext, bareLF     bool
	}{
		{name: "two chunks", in: "3\r\nabc\r\n2\r\nde\r\n0\r\n\r\n", data: "abcde", complete: true, chunks: 3},
		{name: "extension and trailer", in: "3;x=1\r\nabc\r\n0\r\nT: 1\r\nU\r\n\r\nrest", data: "abc", complete: true, chunks: 2, trailer: 2, ext: true},
		{name: "bare LF", in: "3\nabc\n0\n\n", data: "abc", complete: true, chunks: 2, bareLF: true},
		{name: "cut in data", in: "5\r\nab", data: "ab", chunks: 1},
		{name: "cut after data", in: "2\r\nab\r", data: "ab", chunks: 1},
		{name: "cut in trailer", in: "0\r\nT: 1\r\n", chunks: 1, trailer: 1},
		{name: "bad size", in: "2\r\nab\r\nzz\r\n", data: "ab", err: true, chunks: 1},
		{name: "data too long", in: "2\r\nabc\r\n", data: "ab", err: true, chunks: 1},
		{name: "CR CR after data", in: "1\r\na\r\r\n", data: "a", err: true, chunks: 1},
		{name: "size too large digits", in: "10000000000000000\r\n", err: true},
		{name: "huge size, short body", in: "ffffffffffffffff\r\nxy", data: "xy", chunks: 1},
		{name: "empty", in: ""},
		{name: "size line too long", in: strings.Repeat("0", maxChunkLine+1), err: true},
		{name: "NUL and markup in data", in: "6\r\n\x00<b>\xff\x1b\r\n0\r\n\r\n", data: "\x00<b>\xff\x1b", complete: true, chunks: 2},
	} {
		c := DecodeChunked([]byte(tc.in))
		if string(c.Data) != tc.data || c.Complete() != tc.complete || (c.Err != nil) != tc.err ||
			len(c.Chunks) != tc.chunks || len(c.Trailers) != tc.trailer || (c.BareLFCount > 0) != tc.bareLF {
			t.Errorf("%s: data %q complete %v err %v chunks %d trailers %d bareLF %v", tc.name,
				c.Data, c.Complete(), c.Err, len(c.Chunks), len(c.Trailers), c.BareLFCount)
		}
		if tc.ext && !c.Chunks[0].Extension {
			t.Errorf("%s: extension not reported", tc.name)
		}
	}
}

func TestDecodeChunkedOffsets(t *testing.T) {
	in := []byte("3;e\r\nabc\r\n0\r\nName:  v \r\n\r\n")
	c := DecodeChunked(in)
	if ch := c.Chunks[0]; ch.Start != 0 || string(in[ch.Data:ch.End]) != "abc" || ch.Size != 3 {
		t.Errorf("chunk %+v", ch)
	}
	if ch := c.Chunks[1]; ch.Start != 10 || ch.Size != 0 {
		t.Errorf("last chunk %+v", ch)
	}
	tr := c.Trailers[0]
	if string(in[tr.Start:tr.End]) != "Name:  v \r\n" || string(in[tr.ValueStart:tr.ValueStart+len(tr.Value)]) != "v" {
		t.Errorf("trailer %+v", tr)
	}
	if c.End != len(in) {
		t.Errorf("end %d of %d", c.End, len(in))
	}
}

func TestDecodeChunkedBareLF(t *testing.T) {
	in := []byte("5\nhel\nl\r\n0\r\nT: 1\n\n")
	c := DecodeChunked(in)
	// The LF inside the data is data, not framing.
	if !slices.Equal(c.BareLFs, []int{1, 16, 17}) || c.BareLFCount != 3 || string(c.Data) != "hel\nl" {
		t.Errorf("bare LFs %v (%d), data %q", c.BareLFs, c.BareLFCount, c.Data)
	}
	// After chunk data.
	c = DecodeChunked([]byte("1\r\na\n0\r\n\r\n"))
	if !slices.Equal(c.BareLFs, []int{4}) || !c.Complete() {
		t.Errorf("bare LF after data: %v", c.BareLFs)
	}
	// After chunk data that ends with a CR.
	c = DecodeChunked([]byte("2\r\na\r\n0\r\n\r\n"))
	if !slices.Equal(c.BareLFs, []int{5}) || string(c.Data) != "a\r" {
		t.Errorf("bare LF after a CR of data: %v %q", c.BareLFs, c.Data)
	}
}

func TestDecodeChunkedBounds(t *testing.T) {
	in := strings.Repeat("1;x\r\na\n", MaxChunks+3) + "0\r\n" + strings.Repeat("T: 1\r\n", MaxFields+2) + "\r\n"
	c := DecodeChunked([]byte(in))
	if len(c.Chunks) != MaxChunks || c.ChunksDropped != 4 || len(c.Data) != MaxChunks+3 || c.Extensions != MaxChunks+3 {
		t.Errorf("%d chunks, %d dropped, %d bytes, %d extensions", len(c.Chunks), c.ChunksDropped, len(c.Data), c.Extensions)
	}
	if len(c.BareLFs) != MaxChunks || c.BareLFCount != MaxChunks+3 {
		t.Errorf("%d bare LFs kept of %d", len(c.BareLFs), c.BareLFCount)
	}
	if len(c.Trailers) != MaxFields || c.TrailersDropped != 2 || !c.Complete() {
		t.Errorf("%d trailers, %d dropped, complete %v", len(c.Trailers), c.TrailersDropped, c.Complete())
	}
}

func FuzzDecodeChunked(f *testing.F) {
	f.Add([]byte("5\r\nhello\r\n0\r\n\r\n"))
	f.Add([]byte("1;e\na\n0\nT: x\n\nrest"))
	f.Add([]byte("ffffffffffffffff\r\n"))
	f.Add([]byte("2\r\nab\r\r\n"))
	f.Fuzz(func(t *testing.T, in []byte) {
		orig := bytes.Clone(in)
		c := DecodeChunked(in)
		if !bytes.Equal(in, orig) {
			t.Fatal("input changed")
		}
		if len(c.Data) > len(in) || c.End < 0 || c.End > len(in) || (c.Err != nil && c.Complete()) {
			t.Fatalf("data %d of %d bytes, end %d, err %v", len(c.Data), len(in), c.End, c.Err)
		}
		// The decoder and the scanner agree where a body ends and whether
		// it is broken.
		var s ChunkScanner
		n, done := s.Write(in)
		if done != c.Complete() || (done && n != c.End) || (s.Err() != nil) != (c.Err != nil) {
			t.Fatalf("scanner: end %d done %v err %v; decoder: end %d err %v", n, done, s.Err(), c.End, c.Err)
		}
		// A size line that breaks the framing is not a chunk, but the
		// scanner may have seen its extension.
		if c.Err == nil && c.ChunksDropped == 0 &&
			s.Extensions != slices.ContainsFunc(c.Chunks, func(ch Chunk) bool { return ch.Extension }) {
			t.Fatal("extensions differ from the scanner")
		}
		if done && s.Trailers != (len(c.Trailers)+c.TrailersDropped > 0) {
			t.Fatal("trailers differ from the scanner")
		}
		// Offsets point into the input.
		var data []byte
		for _, ch := range c.Chunks {
			if ch.Start < 0 || ch.Start >= ch.Data || ch.Data > ch.End || ch.End > len(in) {
				t.Fatalf("chunk %+v of %d bytes", ch, len(in))
			}
			data = append(data, in[ch.Data:ch.End]...)
		}
		if c.ChunksDropped == 0 && !bytes.Equal(data, c.Data) {
			t.Fatalf("chunks hold %q, data %q", data, c.Data)
		}
		if len(c.BareLFs) > c.BareLFCount || len(c.BareLFs) > MaxChunks {
			t.Fatalf("%d bare LFs of %d", len(c.BareLFs), c.BareLFCount)
		}
		// The byte before a bare LF may be a CR of the chunk data.
		for _, at := range c.BareLFs {
			if in[at] != '\n' {
				t.Fatalf("bare LF at %d in %q", at, in)
			}
		}
		if c.Err == nil && c.ChunksDropped == 0 && c.Extensions != len(slices.DeleteFunc(slices.Clone(c.Chunks), func(ch Chunk) bool { return !ch.Extension })) {
			t.Fatalf("%d extensions counted", c.Extensions)
		}
		for _, tr := range c.Trailers {
			if !bytes.HasPrefix(in[tr.Start:tr.End], tr.Name) ||
				(tr.ValueStart >= 0 && !bytes.Equal(in[tr.ValueStart:tr.ValueStart+len(tr.Value)], tr.Value)) {
				t.Fatalf("trailer %+v not at its offsets", tr)
			}
		}
		// Where the decoder of net/http reads the data without an error,
		// the same data comes out.
		if want, err := io.ReadAll(httputil.NewChunkedReader(bytes.NewReader(in))); err == nil {
			if c.Err != nil || !bytes.Equal(c.Data, want) {
				t.Fatalf("net/http decoded %q, the decoder %q (%v)", want, c.Data, c.Err)
			}
		}
	})
}
