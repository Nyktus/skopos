// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package decompress

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"io"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
)

func written(tb testing.TB, w io.WriteCloser, out *bytes.Buffer, data []byte) []byte {
	tb.Helper()
	if _, err := w.Write(data); err != nil {
		tb.Fatal(err)
	}
	if err := w.Close(); err != nil {
		tb.Fatal(err)
	}
	return out.Bytes()
}

// compress encodes data; "raw" and "zlib" are the forms of deflate.
func compress(tb testing.TB, coding string, data []byte) []byte {
	tb.Helper()
	var b bytes.Buffer
	switch coding {
	case Gzip:
		return written(tb, gzip.NewWriter(&b), &b, data)
	case FormZlib:
		return written(tb, zlib.NewWriter(&b), &b, data)
	case FormRaw:
		w, err := flate.NewWriter(&b, flate.DefaultCompression)
		if err != nil {
			tb.Fatal(err)
		}
		return written(tb, w, &b, data)
	case Brotli:
		return written(tb, brotli.NewWriter(&b), &b, data)
	case Zstd:
		w, err := zstd.NewWriter(&b, zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true))
		if err != nil {
			tb.Fatal(err)
		}
		return written(tb, w, &b, data)
	}
	tb.Fatalf("no coding %q", coding)
	return nil
}

func field(values ...string) [][]byte {
	var out [][]byte
	for _, v := range values {
		out = append(out, []byte(v))
	}
	return out
}

// forms pairs a way to compress with the name in the field and the form
// that is reported.
var forms = []struct{ how, coding, form string }{
	{Gzip, Gzip, ""}, {FormZlib, Deflate, FormZlib}, {FormRaw, Deflate, FormRaw}, {Brotli, Brotli, ""}, {Zstd, Zstd, ""},
}

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{}).Read(b) // the same bytes every time
	return b
}

func TestEachCoding(t *testing.T) {
	text := []byte(strings.Repeat("user=admin&q=union select\n", 400))
	for _, f := range forms {
		t.Run(f.how, func(t *testing.T) {
			whole := compress(t, f.how, text)
			r := Body(field(f.coding), whole, false)
			want := Stage{Coding: f.coding, Form: f.form, In: len(whole), Out: len(text)}
			if r.Reason != None || !bytes.Equal(r.Data, text) || r.Undone != 1 || !slices.Equal(r.Stages, []Stage{want}) {
				t.Errorf("whole: %q, %d bytes, %+v", r.Reason, len(r.Data), r.Stages)
			}

			r = Body(field(f.coding), compress(t, f.how, nil), false)
			if r.Reason != None || len(r.Data) != 0 || r.Undone != 1 {
				t.Errorf("empty content: %q, %q, undone %d", r.Reason, r.Data, r.Undone)
			}

			// Random bytes come out as they went in, without a limit on
			// the input in the way.
			big := random(MaxOutput)
			r = Body(field(f.coding), compress(t, f.how, big), false)
			if r.Reason != None || !bytes.Equal(r.Data, big) {
				t.Errorf("data that does not compress: %q, %d bytes", r.Reason, len(r.Data))
			}

			// Cut off at every place: what came out is the beginning of
			// the text, and it is never taken for the whole.
			for n := 1; n < len(whole); n++ {
				r = Body(field(f.coding), whole[:n], false)
				if r.Reason != Truncated || !bytes.HasPrefix(text, r.Data) {
					t.Fatalf("cut to %d of %d: %q, %d bytes", n, len(whole), r.Reason, len(r.Data))
				}
				if r = Body(field(f.coding), whole[:n], true); r.Reason != BodyCut {
					t.Fatalf("not stored beyond %d: %q", n, r.Reason)
				}
			}
			// The stored part can end where the data could end, too.
			if r = Body(field(f.coding), whole, true); r.Reason != BodyCut || !bytes.Equal(r.Data, text) {
				t.Errorf("stored part ends with the data: %q", r.Reason)
			}

			for _, tail := range []string{"\n", "\x00\x00\x00\x00\x00", "' or 1=1 --"} {
				r = Body(field(f.coding), append(bytes.Clone(whole), tail...), false)
				if f.coding == Zstd && len(tail) < 4 {
					// Less than a magic number may be a frame cut off.
					if r.Reason != Truncated {
						t.Errorf("tail %q: %q", tail, r.Reason)
					}
				} else if r.Reason != Trailing {
					t.Errorf("tail %q: %q", tail, r.Reason)
				}
				if !bytes.Equal(r.Data, text) {
					t.Errorf("tail %q: %d bytes", tail, len(r.Data))
				}
			}

			r = Body(field(f.coding), []byte("<script>alert(1)</script>"), false)
			if !r.Reason.Broken() || r.Undone != 0 || len(r.Stages) != 1 {
				t.Errorf("plain text: %q, undone %d, %+v", r.Reason, r.Undone, r.Stages)
			}
		})
	}
}

func TestChecksums(t *testing.T) {
	text := []byte("a text with a checksum behind it")
	for _, f := range forms {
		if f.how == FormRaw || f.how == Brotli {
			continue // These formats have none.
		}
		b := compress(t, f.how, text)
		at := len(b) - 1
		if f.how == Gzip {
			at = len(b) - 8
		}
		b[at] ^= 1
		if r := Body(field(f.coding), b, false); r.Reason != Malformed {
			t.Errorf("%s: %q", f.how, r.Reason)
		}
	}
}

func TestSeveralMembers(t *testing.T) {
	for _, coding := range []string{Gzip, Zstd} {
		one, two := compress(t, coding, []byte("union ")), compress(t, coding, []byte("select"))
		both := slices.Concat(one, two)
		if r := Body(field(coding), both, false); r.Reason != None || string(r.Data) != "union select" {
			t.Errorf("%s: %q, %q", coding, r.Reason, r.Data)
		}
		if r := Body(field(coding), both[:len(both)-3], false); r.Reason != Truncated || !strings.HasPrefix(string(r.Data), "union ") {
			t.Errorf("%s, second cut off: %q, %q", coding, r.Reason, r.Data)
		}
	}
	// The other formats have no members: a second one is data after the end.
	for _, f := range forms {
		if f.coding == Gzip || f.coding == Zstd {
			continue
		}
		one := compress(t, f.how, []byte("union "))
		if r := Body(field(f.coding), slices.Concat(one, one), false); r.Reason != Trailing || string(r.Data) != "union " {
			t.Errorf("%s: %q, %q", f.how, r.Reason, r.Data)
		}
	}
}

func TestOutputLimit(t *testing.T) {
	for _, f := range forms {
		exact := bytes.Repeat([]byte{'a'}, MaxOutput)
		if r := Body(field(f.coding), compress(t, f.how, exact), false); r.Reason != None || len(r.Data) != MaxOutput {
			t.Errorf("%s, exactly the limit: %q, %d bytes", f.how, r.Reason, len(r.Data))
		}
		r := Body(field(f.coding), compress(t, f.how, bytes.Repeat([]byte{'a'}, MaxOutput+1)), false)
		if r.Reason != OutputLimit || len(r.Data) != MaxOutput {
			t.Errorf("%s, one byte more: %q, %d bytes", f.how, r.Reason, len(r.Data))
		}
		bomb := compress(t, f.how, make([]byte, 64<<20))
		r = Body(field(f.coding), bomb, false)
		if r.Reason != OutputLimit || len(r.Data) != MaxOutput || cap(r.Data) > MaxOutput+1 {
			t.Errorf("%s bomb: %q, %d bytes in %d", f.how, r.Reason, len(r.Data), cap(r.Data))
		}
		if r.Ratio() < 100 {
			t.Errorf("%s bomb: ratio %.0f, %+v", f.how, r.Ratio(), r.Stages)
		}
	}
}

// A bomb with junk behind its start has the ratio of what was decompressed,
// not of the whole body.
func TestRatioOfABombWithPadding(t *testing.T) {
	for _, f := range forms {
		b := append(compress(t, f.how, make([]byte, 64<<20)), make([]byte, 900<<10)...)
		if r := Body(field(f.coding), b, false); r.Ratio() < 100 {
			t.Errorf("%s: ratio %.0f, %+v", f.how, r.Ratio(), r.Stages)
		}
	}
}

func TestInputLimit(t *testing.T) {
	empty := compress(t, Gzip, nil)
	frame := []byte{0x50, 0x2a, 0x4d, 0x18, 0, 0, 0, 0} // skippable and empty
	stored := []byte{0, 0, 0, 0xff, 0xff}
	for name, tc := range map[string]struct {
		coding string
		body   []byte
	}{
		"gzip members":     {Gzip, repeatTo(2*MaxInput, empty)},
		"stored blocks":    {Deflate, repeatTo(2*MaxInput, stored)},
		"dynamic blocks":   {Deflate, emptyDynamicBlocks(2 * MaxInput)},
		"brotli metadata":  {Brotli, append([]byte{0x0c}, repeatTo(2*MaxInput, []byte{0x06})...)},
		"skippable frames": {Zstd, repeatTo(2*MaxInput, frame)},
	} {
		r := Body(field(tc.coding), tc.body, false)
		if r.Reason != InputLimit || len(r.Data) != 0 || r.Stages[0].In != MaxInput {
			t.Errorf("%s: %q, %d bytes, %+v", name, r.Reason, len(r.Data), r.Stages)
		}
	}
	// Without the surplus, the same data is merely without content, or cut
	// off where the format needs a last block.
	if r := Body(field(Gzip), repeatTo(MaxInput/2, empty), false); r.Reason != None || len(r.Data) != 0 {
		t.Errorf("empty members: %q", r.Reason)
	}
	if r := Body(field(Deflate), repeatTo(MaxInput/2, stored), false); r.Reason != Truncated || r.Stages[0].Form != FormRaw {
		t.Errorf("empty blocks: %q, %+v", r.Reason, r.Stages)
	}
}

func TestWindows(t *testing.T) {
	// A frame header that asks for a window of 8 MiB, the next larger one,
	// and one of 128 MiB; then a last raw block of one byte.
	for descriptor, want := range map[byte]Reason{0x68: None, 0x69: WindowTooLarge, 0x88: WindowTooLarge} {
		b := []byte{0x28, 0xb5, 0x2f, 0xfd, 0, descriptor, 9, 0, 0, 'a'}
		r := Body(field(Zstd), b, false)
		if r.Reason != want || want == None && string(r.Data) != "a" {
			t.Errorf("zstd window %#x: %q, %q", descriptor, r.Reason, r.Data)
		}
	}
	// The large window extension of Brotli, which RFC 7932 does not allow:
	// a valid stream of one byte that announces a window of 1 GiB. The
	// decoder reads it only when it is told to.
	w := &bitWriter{}
	w.put(0x11, 8)
	w.put(30, 6)
	w.put(0, 1)  // not the last meta-block
	w.put(0, 2)  // four nibbles of length
	w.put(0, 16) // one byte
	w.put(1, 1)  // not compressed
	w.b = append(w.b, 'a', 3)
	large, err := io.ReadAll(brotli.NewReaderOptions(bytes.NewReader(w.b), brotli.ReaderOptions{LargeWindow: true}))
	if err != nil || string(large) != "a" {
		t.Fatalf("the stream with a large window is not valid: %q, %v", large, err)
	}
	if r := Body(field(Brotli), w.b, false); r.Reason != Malformed || len(r.Data) != 0 {
		t.Errorf("brotli with a large window: %q, %q", r.Reason, r.Data)
	}
}

func TestDictionaries(t *testing.T) {
	var b bytes.Buffer
	w, err := zlib.NewWriterLevelDict(&b, 9, []byte("admin"))
	if err != nil {
		t.Fatal(err)
	}
	if r := Body(field(Deflate), written(t, w, &b, []byte("admin")), false); r.Reason != DictionaryNeeded {
		t.Errorf("zlib: %q", r.Reason)
	}
	// A frame with the ID of a dictionary of one byte.
	if r := Body(field(Zstd), []byte{0x28, 0xb5, 0x2f, 0xfd, 1, 0, 7, 9, 0, 0, 'a'}, false); r.Reason != DictionaryNeeded {
		t.Errorf("zstd: %q", r.Reason)
	}
}

func TestStages(t *testing.T) {
	text := []byte("<script>alert(1)</script>")
	three := compress(t, Zstd, compress(t, Brotli, compress(t, Gzip, text)))
	for name, fields := range map[string][][]byte{
		"one field":      field("gzip, br, zstd"),
		"three fields":   field("gzip", "br", "zstd"),
		"case and space": field(" GZip ,\tBR", "\tzSTD  "),
		"empty elements": field(",, gzip,", "", "br, ,zstd,"),
		"identity":       field("identity, gzip, IDENTITY, br", "zstd, identity"),
		"x-gzip":         field("X-Gzip, br, zstd"),
	} {
		r := Body(fields, three, false)
		if r.Reason != None || !bytes.Equal(r.Data, text) || r.Undone != 3 || len(r.Stages) != 3 ||
			r.Stages[0].Coding != Zstd || r.Stages[2].Coding != Gzip {
			t.Errorf("%s: %q, %q, %+v", name, r.Reason, r.Data, r.Stages)
		}
	}

	four := compress(t, Gzip, three)
	if r := Body(field("gzip, br, zstd, gzip"), four, false); r.Reason != TooManyCodings || r.Data != nil || r.Stages != nil {
		t.Errorf("four codings: %q, %d bytes, %+v", r.Reason, len(r.Data), r.Stages)
	}
	if r := Body(field(strings.Repeat("gzip,", 100000)), four, false); r.Reason != TooManyCodings {
		t.Errorf("many codings: %q", r.Reason)
	}

	for _, fields := range [][][]byte{nil, field(""), field(" , ,"), field("identity"), field("Identity", "identity")} {
		if r := Body(fields, text, false); r != nil {
			t.Errorf("%q: %+v", fields, r)
		}
	}
	if r := Body(field("gzip"), nil, false); r != nil {
		t.Errorf("no body: %+v", r)
	}
}

func TestUnknownCodings(t *testing.T) {
	b := compress(t, Gzip, []byte("text"))
	for _, name := range []string{
		"compress", "x-compress", "gzip;q=1", "\"gzip\"", "g zip", "gzip\x00", "dcb", "aws-chunked",
		"gz\u0130p", "\xff", strings.Repeat("gzip", 100), "zstd\u00a0",
	} {
		r := Body(field(name), b, false)
		if r.Reason != UnknownCoding || r.Data != nil || len(r.Stages) != 0 {
			t.Errorf("%q: %q, %+v", name, r.Reason, r.Stages)
		}
	}
	// What could be undone before is kept.
	r := Body(field("compress, gzip"), b, false)
	if r.Reason != UnknownCoding || string(r.Data) != "text" || r.Undone != 1 {
		t.Errorf("unknown below gzip: %q, %q", r.Reason, r.Data)
	}
}

func TestReasonsAcrossStages(t *testing.T) {
	text := bytes.Repeat([]byte("text "), 1000)
	inner := compress(t, Gzip, text)

	// The inner coding is not there: the data still carries its name.
	r := Body(field("br, gzip"), inner, false)
	if !r.Reason.Broken() || !bytes.Equal(r.Data, text) || r.Undone != 1 || len(r.Stages) != 2 {
		t.Errorf("no inner coding: %q, undone %d, %+v", r.Reason, r.Undone, r.Stages)
	}
	// A wrong checksum outside stays the reason when the inside is whole.
	outer := compress(t, Gzip, inner)
	outer[len(outer)-8] ^= 1
	if r = Body(field("gzip, gzip"), outer, false); r.Reason != Malformed || !bytes.Equal(r.Data, text) || r.Undone != 2 {
		t.Errorf("outer checksum: %q, %d bytes", r.Reason, len(r.Data))
	}
	// The outer stage ends at the limit, so that the inner one ends early.
	// That is the limit, not the sender.
	noise := random(3 * MaxOutput / 2)
	double := compress(t, Zstd, compress(t, Gzip, noise)[:MaxInput-1000])
	if r = Body(field("gzip, zstd"), double, false); r.Reason != OutputLimit || len(r.Data) == 0 || !bytes.HasPrefix(noise, r.Data) {
		t.Errorf("limit outside: %q, %d bytes, %+v", r.Reason, len(r.Data), r.Stages)
	}
	// A limit ends what is shown, also of a body that was not stored whole,
	// and of one whose inner stage it cuts.
	cutBomb := compress(t, Gzip, make([]byte, 4*MaxOutput))
	if r = Body(field(Gzip), cutBomb[:len(cutBomb)-100], true); r.Reason != OutputLimit {
		t.Errorf("limit in a cut body: %q", r.Reason)
	}
	cutDouble := compress(t, Zstd, compress(t, Gzip, noise))
	// zstd holds back a block of up to 128 KiB, so that here the input
	// reaches its limit when the output has just reached its own.
	if r = Body(field("gzip, zstd"), cutDouble[:len(cutDouble)-10], true); r.Reason != InputLimit || len(r.Data) == 0 {
		t.Errorf("limit outside in a cut body: %q, %+v", r.Reason, r.Stages)
	}
	// Broken data outside says more than a limit inside.
	brokenBomb := compress(t, Gzip, cutBomb)
	brokenBomb[len(brokenBomb)-8] ^= 1
	if r = Body(field("gzip, gzip"), brokenBomb, false); r.Reason != Malformed || len(r.Data) != MaxOutput {
		t.Errorf("limit inside broken data: %q, %d bytes", r.Reason, len(r.Data))
	}
	// A body that was not stored whole and ends before any limit.
	if r = Body(field("gzip, gzip"), outer[:len(outer)/2], true); r.Reason != BodyCut {
		t.Errorf("cut body: %q", r.Reason)
	}
	// Broken data inside says more than a body that was not stored whole.
	if r = Body(field("br, gzip"), compress(t, Gzip, []byte("\xff\xff\xff\xff\xff")), true); r.Reason != Malformed {
		t.Errorf("broken inside a cut body: %q", r.Reason)
	}
	// The ratio counts the largest output.
	bomb := compress(t, Gzip, compress(t, Gzip, make([]byte, MaxOutput)))
	if r = Body(field("gzip, gzip"), bomb, false); r.Largest() != MaxOutput || r.Ratio() < 1000 {
		t.Errorf("bomb in two stages: %d, ratio %.0f", r.Largest(), r.Ratio())
	}
}

func TestPanicBecomesAReason(t *testing.T) {
	decoders["test"] = func(src *source, dst *sink) (string, error) {
		_ = dst.from(io.LimitReader(src, 4))
		panic("a bug in a decoder")
	}
	t.Cleanup(func() { delete(decoders, "test") })
	o := run(decoders["test"], []byte("text and more"))
	if o.reason != Failed || string(o.out) != "text" || o.stage.Out != 4 {
		t.Errorf("%+v", o)
	}
}

// Every decoder reads in the goroutine that called it: a panic in another
// one would end the process, and this test with it.
func TestDecodersRunInTheCaller(t *testing.T) {
	for coding, d := range decoders {
		src := &source{b: []byte("text"), pos: 5} // reading beyond the end panics
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic reached the caller", coding)
				}
			}()
			_, _ = d(src, &sink{})
		}()
	}
}

// TestWorstCase bounds the time of the slowest inputs found, at the limit
// of the input: data that costs the most for each byte and yields nothing
// or little. It is a guard, not a benchmark.
func TestWorstCase(t *testing.T) {
	size := 2 * MaxInput
	if raceEnabled {
		size = MaxInput / 8
	}
	maps := brotliContextMaps(size)
	stored := compress(t, Gzip, maps)
	for name, tc := range map[string]struct {
		field string
		body  []byte
	}{
		"dynamic blocks":       {"deflate", emptyDynamicBlocks(size)},
		"context maps":         {"br", maps},
		"context maps in gzip": {"br, gzip", stored},
		"three stages":         {"br, gzip, gzip", compress(t, Gzip, stored)},
	} {
		start := time.Now()
		r := Body(field(tc.field), tc.body, false)
		elapsed := time.Since(start)
		t.Logf("%s: %v, %q, %+v", name, elapsed, r.Reason, r.Stages)
		if elapsed > 10*time.Second {
			t.Errorf("%s took %v", name, elapsed)
		}
	}
}

// The zstd decoder must not leave goroutines or wait for one.
func TestNoGoroutinesLeft(t *testing.T) {
	before := runtime.NumGoroutine()
	bomb := compress(t, Zstd, make([]byte, 8<<20))
	for range 20 {
		Body(field(Zstd), bomb, false)
		Body(field(Zstd), bomb[:len(bomb)/2], false)
	}
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("%d goroutines, %d before", after, before)
	}
}

func FuzzCodings(f *testing.F) {
	f.Add([]byte("gzip, br"), []byte(" X-GZIP ,, identity"))
	f.Add([]byte("\xff,\x00"), []byte("zstd;q=0"))
	f.Fuzz(func(t *testing.T, a, b []byte) {
		got := codingsOf([][]byte{a, b})
		if len(got) > MaxStages+1 {
			t.Fatalf("%d codings", len(got))
		}
		for _, c := range got {
			if _, ok := decoders[c]; !ok && c != "" {
				t.Fatalf("coding %q", c)
			}
		}
		// Two fields are one list.
		if joined := codingsOf([][]byte{slices.Concat(a, []byte(","), b)}); !slices.Equal(got, joined) {
			t.Fatalf("%q and %q: %q, joined %q", a, b, got, joined)
		}
	})
}

// check holds the invariants of every result.
func check(t *testing.T, r *Result) {
	t.Helper()
	if len(r.Data) > MaxOutput || len(r.Stages) > MaxStages || r.Undone > len(r.Stages) {
		t.Fatalf("%d bytes, %d stages, %d undone", len(r.Data), len(r.Stages), r.Undone)
	}
	for _, s := range r.Stages {
		if s.In < 0 || s.In > MaxInput || s.Out > MaxOutput {
			t.Fatalf("stage %+v", s)
		}
	}
	if r.Undone > 0 && r.Stages[r.Undone-1].Out != len(r.Data) {
		t.Fatalf("%d bytes after stage %+v", len(r.Data), r.Stages[r.Undone-1])
	}
	if r.Reason == Failed {
		t.Fatal("a decoder panicked")
	}
}

func fuzzDecoder(f *testing.F, coding string, hows ...string) {
	f.Helper()
	for _, how := range hows {
		b := compress(f, how, []byte(strings.Repeat("seed ", 20)))
		f.Add(b)
		f.Add(slices.Concat(b, b))
		f.Add(b[:len(b)/2])
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, fields := range []string{coding, coding + "," + coding} {
			in := bytes.Clone(b)
			r := Body(field(fields), in, false)
			if !bytes.Equal(in, b) {
				t.Fatal("the body was changed")
			}
			if len(b) == 0 {
				if r != nil {
					t.Fatal("a result without a body")
				}
				continue
			}
			check(t, r)
			if again := Body(field(fields), b, false); again.Reason != r.Reason || !bytes.Equal(again.Data, r.Data) {
				t.Fatalf("%q, then %q", r.Reason, again.Reason)
			}
		}
	})
}

func FuzzGzip(f *testing.F)    { fuzzDecoder(f, Gzip, Gzip) }
func FuzzDeflate(f *testing.F) { fuzzDecoder(f, Deflate, FormZlib, FormRaw) }
func FuzzZstd(f *testing.F)    { fuzzDecoder(f, Zstd, Zstd) }

func FuzzBrotli(f *testing.F) {
	f.Add(brotliContextMaps(200))
	fuzzDecoder(f, Brotli, Brotli)
}

// FuzzRoundTrip holds each decoder to what the encoders write.
func FuzzRoundTrip(f *testing.F) {
	f.Add([]byte("text"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, c := range forms {
			r := Body(field(c.coding), compress(t, c.how, b), false)
			if r.Reason != None || !bytes.Equal(r.Data, b) || r.Stages[0].Form != c.form {
				t.Fatalf("%s: %q, %d of %d bytes, %+v", c.how, r.Reason, len(r.Data), len(b), r.Stages)
			}
		}
	})
}
