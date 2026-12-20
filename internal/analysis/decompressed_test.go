// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package analysis

import (
	"bytes"
	"compress/gzip"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/decompress"
)

func zipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func analyzeCoded(head string, body []byte, cut bool) Result {
	return Analyze(Input{
		Head: []byte(head), Body: body, BodyIn: InBody,
		Decompressed: decompress.Body([][]byte{[]byte("gzip")}, body, cut),
	})
}

// filler makes the encoder use Huffman codes, so that no text shows in the
// compressed bytes; a short text alone is stored as it is.
var filler = strings.Repeat("the quick brown fox jumps over the lazy dog ", 8)

// partsOf returns the parts that hold a finding with code, each once.
func partsOf(r Result, code string) string {
	var out []string
	for _, f := range of(r, code) {
		if n := len(out); n == 0 || out[n-1] != string(f.In) {
			out = append(out, string(f.In))
		}
	}
	return strings.Join(out, " ")
}

func TestDecompressedBody(t *testing.T) {
	head := "POST / HTTP/1.1\r\nContent-Type: application/x-www-form-urlencoded\r\n\r\n"
	text := []byte("a=" + filler + "&q=<script>alert(1)</script>&z=%27%20OR%201%3D1")
	r := analyzeCoded(head, zipped(t, text), false)
	fs := of(r, CodeXSS)
	if partsOf(r, CodeXSS) != "body_decompressed" || !bytes.HasPrefix(text[fs[0].Start:fs[0].End], []byte("<script")) {
		t.Errorf("xss %+v", fs)
	}
	// The values of a form are percent-decoded like those of a plain body.
	if got := partsOf(r, CodeSQLInjection); got != "body_decompressed" {
		t.Errorf("sql injection in %q", got)
	}
}

// Bytes that are not compressed cannot hide behind those that are, nor the
// other way round.
func TestBothFormsAreAnalyzed(t *testing.T) {
	head := "POST / HTTP/1.1\r\n\r\n"
	body := append(zipped(t, []byte(filler+"x=../../etc/passwd")), "<script>alert(1)</script>"...)
	r := analyzeCoded(head, body, false)
	if got := partsOf(r, CodeXSS); got != "body" {
		t.Errorf("behind the data: %q", got)
	}
	if got := partsOf(r, CodePathTraversal); got != "body_decompressed" {
		t.Errorf("in the data: %q", got)
	}
	if r = analyzeCoded(head, []byte("<script>alert(1)</script>"), false); partsOf(r, CodeXSS) != "body" {
		t.Errorf("plain body with a coding: %s", codes(r))
	}
}

func TestEntropyOfACompressedBody(t *testing.T) {
	head := "POST / HTTP/1.1\r\n\r\n"
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: reproducible test data
	var text []byte
	for len(text) < 20000 {
		text = append(text, "the quick brown fox jumps over it "[rng.IntN(34)])
	}
	body := zipped(t, text)
	entropyIn := func(r Result) (in []Part) {
		for _, f := range of(r, CodeHighEntropy) {
			if f.Variant == "body" {
				in = append(in, f.In)
			}
		}
		return in
	}
	if got := entropyIn(Analyze(Input{Head: []byte(head), Body: body, BodyIn: InBody})); len(got) != 1 {
		t.Fatalf("without a coding: %v; the test needs a body of high entropy", got)
	}
	for name, tc := range map[string]struct {
		body []byte
		cut  bool
		want int
	}{
		"whole":             {body, false, 0},
		"not stored whole":  {body[:len(body)/2], true, 0},
		"cut by the sender": {body[:len(body)/2], false, 1},
		"more behind it":    {append(bytes.Clone(body), 'x'), false, 1},
	} {
		if got := entropyIn(analyzeCoded(head, tc.body, tc.cut)); len(got) != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
	// Random bytes inside are still worth a finding.
	noise := make([]byte, 4096)
	_, _ = rand.NewChaCha8([32]byte{}).Read(noise)
	if got := entropyIn(analyzeCoded(head, zipped(t, noise), false)); len(got) != 1 || got[0] != InBodyDecompressed {
		t.Errorf("random bytes inside: %v", got)
	}
}

func TestCompressionRatio(t *testing.T) {
	head := "POST / HTTP/1.1\r\n\r\n"
	for name, tc := range map[string]struct {
		size    int
		bomb    bool
		partial bool
	}{
		"short run":       {minBombOutput - 1, false, false},
		"bomb":            {minBombOutput, true, false},
		"up to the limit": {decompress.MaxOutput, true, false},
		"beyond":          {8 * decompress.MaxOutput, true, true},
	} {
		body := zipped(t, bytes.Repeat([]byte(" "), tc.size))
		r := analyzeCoded(head, body, false)
		fs := of(r, CodeCompressionRatio)
		if (len(fs) == 1) != tc.bomb {
			t.Errorf("%s: %s", name, codes(r))
		}
		if tc.bomb && (fs[0].In != InBody || fs[0].Start != 0 || fs[0].End > len(body) || !isAttack(&fs[0])) {
			t.Errorf("%s: %+v", name, fs)
		}
		partial := of(r, CodePartial)
		if (len(partial) == 1) != tc.partial {
			t.Errorf("%s, partial: %+v", name, partial)
		}
		if tc.partial && (partial[0].In != InBodyDecompressed || partial[0].Start != decompress.MaxOutput) {
			t.Errorf("%s, partial: %+v", name, partial)
		}
	}
	// Text that merely compresses well is no bomb.
	var log strings.Builder
	for i := range 4000 {
		log.WriteString(`{"level":"info","path":"/api/items/`)
		log.WriteString(strings.Repeat("7", i%9+1))
		log.WriteString("\"}\n")
	}
	if r := analyzeCoded(head, zipped(t, []byte(log.String())), false); len(of(r, CodeCompressionRatio)) != 0 {
		t.Errorf("a log: %s", codes(r))
	}
}

func FuzzAnalyzeDecompressed(f *testing.F) {
	f.Add([]byte("gzip"), []byte("\x1f\x8b\x08\x00"), false)
	f.Add([]byte("br,deflate"), []byte("\x03\x00"), true)
	head := []byte("POST / HTTP/1.1\r\nContent-Type: application/x-www-form-urlencoded\r\n\r\n")
	f.Fuzz(func(t *testing.T, field, body []byte, cut bool) {
		d := decompress.Body([][]byte{field}, body, cut)
		r := Analyze(Input{Head: head, Body: body, BodyIn: InBody, Decompressed: d})
		for _, x := range r.Findings {
			limit := len(body)
			switch x.In {
			case InBodyDecompressed:
				limit = len(d.Data)
			case InDecoded:
				limit = r.Findings[x.Parent].DecodedSize
			case InHead:
				limit = len(head)
			case InBody, InBodyDecoded, InNone:
			}
			if x.Code == CodeFailed || x.Start < 0 || x.End < x.Start || x.End > limit {
				t.Fatalf("finding %+v beyond %d", x, limit)
			}
		}
	})
}
