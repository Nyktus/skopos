// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/decompress"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/search"
	"github.com/Koebes26/skopos/internal/store"
)

func zipped(t *testing.T, s string) string {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	if _, err := io.WriteString(w, s); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// inChunks frames s as a chunked body of small chunks.
func inChunks(s string) string {
	var b strings.Builder
	for c := range slices.Chunk([]byte(s), 7) {
		fmt.Fprintf(&b, "%x\r\n%s\r\n", len(c), c)
	}
	return b.String() + "0\r\n\r\n"
}

func codesIn(as []anomalyJSON) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.Code)
	}
	return out
}

const xss = "<script>alert(1)</script>"

func TestDecompressedDetail(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	if _, err := io.WriteString(zw, xss); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	gz := zipped(t, xss)
	for name, tc := range map[string]struct {
		fields, body string
		stages       []string
		reason       string
		data         string
		anomalies    []string
	}{
		"gzip":           {"Content-Encoding: gzip\r\n", gz, []string{"gzip"}, "", xss, []string{}},
		"deflate":        {"content-encoding: Deflate\r\n", z.String(), []string{"deflate/zlib"}, "", xss, []string{}},
		"chunked":        {"Content-Encoding: gzip\r\nTransfer-Encoding: chunked\r\n", inChunks(gz), []string{"gzip"}, "", xss, []string{}},
		"two fields":     {"Content-Encoding: gzip\r\nX: y\r\nContent-Encoding: gzip\r\n", zipped(t, gz), []string{"gzip", "gzip"}, "", xss, []string{}},
		"folded":         {"Content-Encoding: gzip,\r\n gzip\r\n", zipped(t, gz), []string{"gzip", "gzip"}, "", xss, []string{"obs_fold"}},
		"more behind it": {"Content-Encoding: gzip\r\n", gz + "tail", []string{"gzip"}, "trailing_data", xss, []string{"content_encoding_malformed"}},
		"plain text":     {"Content-Encoding: gzip\r\n", xss, []string{"gzip"}, "malformed", "", []string{"content_encoding_malformed"}},
		"unknown":        {"Content-Encoding: aws-chunked\r\n", xss, nil, "unknown_coding", "", []string{"content_encoding_unsupported"}},
		"four codings":   {"Content-Encoding: gzip, gzip\r\nContent-Encoding: br, br\r\n", gz, nil, "too_many_codings", "", []string{"content_encoding_unsupported"}},
	} {
		t.Run(name, func(t *testing.T) {
			e.t = t
			ids := e.writeBodies(w, [2]string{"POST / HTTP/1.1\r\n" + tc.fields + "\r\n", tc.body})
			d, _ := e.detail(ids[0])
			got := d.Body.Decompressed
			if got == nil {
				t.Fatal("nothing about the coding")
			}
			var stages []string
			for _, s := range got.Stages {
				name := s.Coding
				if s.Form != nil {
					name += "/" + *s.Form
				}
				stages = append(stages, name)
			}
			reason := ""
			if got.Reason != nil {
				reason = *got.Reason
			}
			if !slices.Equal(stages, tc.stages) || reason != tc.reason || got.Size != len(tc.data) || (got.Ratio != nil) != (tc.data != "") {
				t.Errorf("stages %v, reason %q, %+v", stages, reason, got)
			}
			if as := codesIn(d.Anomalies); !slices.Equal(as, tc.anomalies) {
				t.Errorf("anomalies %v", as)
			}
			path := fmt.Sprintf("/api/requests/%d/body/decompressed", ids[0])
			if tc.data == "" {
				e.wantError(http.StatusConflict, "conflict", http.MethodGet, path, "")
				return
			}
			resp := e.do(http.MethodGet, path, "")
			h := resp.Header()
			if resp.Code != http.StatusOK || resp.Body.String() != tc.data || h.Get("Content-Type") != "application/octet-stream" ||
				h.Get("Content-Disposition") != fmt.Sprintf(`attachment; filename="request-%d-body-decompressed.bin"`, ids[0]) || h.Get("Accept-Ranges") != "bytes" {
				t.Errorf("download: %d %q %v", resp.Code, resp.Body, h)
			}
			found := false
			for _, f := range d.Findings {
				found = found || f.Code == "xss" && f.In == "body_decompressed" && strings.HasPrefix(tc.data[f.Range[0]:], "<script")
			}
			if !found {
				t.Errorf("findings %+v", d.Findings)
			}
		})
	}
	e.t = t

	// The anomaly marks every field that names a coding.
	ids := e.writeBodies(w, [2]string{"POST / HTTP/1.1\r\nContent-Encoding: compress\r\nHost: h\r\ncontent-encoding: gzip\r\n\r\n", gz})
	d, _ := e.detail(ids[0])
	if a := d.Anomalies[0]; a.Count != 2 || a.In != "head" || at(d.Head, &a.Ranges[1]) != "content-encoding: gzip\r\n" {
		t.Errorf("unsupported %+v", a)
	}

	// Without a body or a coding, there is nothing to say.
	for _, r := range [][2]string{
		{"GET / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", ""},
		{"POST / HTTP/1.1\r\nContent-Encoding: identity\r\n\r\n", "x"},
		{"POST / HTTP/1.1\r\nContent-Encoding : gzip\r\n\r\n", gz},
		{"POST / HTTP/1.1\r\n\r\n", gz},
	} {
		ids = e.writeBodies(w, r)
		if d, _ = e.detail(ids[0]); d.Body.Decompressed != nil || slices.Contains(codesIn(d.Anomalies), "content_encoding_unsupported") {
			t.Errorf("%q: %+v, %v", r[0], d.Body.Decompressed, codesIn(d.Anomalies))
		}
		e.wantError(http.StatusConflict, "conflict", http.MethodGet, fmt.Sprintf("/api/requests/%d/body/decompressed", ids[0]), "")
	}
}

// What Skopos did not store is not the fault of the sender.
func TestDecompressedBodyCut(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	gz := zipped(t, strings.Repeat("some text ", 100))
	req := request(w, []byte("POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n"), []byte(gz[:len(gz)-9]))
	req.BodySize = int64(len(gz))
	ids, err := e.st.WriteBatch(t.Context(), store.Batch{Requests: []store.Request{req}})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := e.detail(ids[0])
	if r := d.Body.Decompressed; r.Reason == nil || *r.Reason != "body_cut" || r.Size == 0 {
		t.Errorf("%+v", r)
	}
	if got := codesIn(d.Anomalies); !slices.Equal(got, []string{"body_truncated"}) {
		t.Errorf("anomalies %v", got)
	}
}

func TestSearchInDecompressedBodies(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	// Enough text for Huffman codes, so that the term does not show in the
	// compressed bytes.
	gz := zipped(t, "name=Needle&a="+strings.Repeat("the quick brown fox jumps over the lazy dog ", 8))
	ids := e.writeBodies(w,
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", gz},
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\nTransfer-Encoding: chunked\r\n\r\n", inChunks(gz)},
		[2]string{"POST / HTTP/1.1\r\n\r\n", gz},
	)
	e.indexAll()
	if got := e.listIDs("q=needle"); !slices.Equal(got, []int64{ids[1], ids[0]}) {
		t.Errorf("found %v, want the two with a coding of %v", got, ids)
	}
	var out struct {
		Matches []matchJSON `json:"matches"`
		Count   int         `json:"count"`
	}
	for _, id := range ids[:2] {
		e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=NEEDLE", id), "", &out)
		if out.Count != 1 || out.Matches[0].In != "body_decompressed" || out.Matches[0].Range != (span{5, 11}) {
			t.Errorf("matches %+v", out)
		}
	}
}

// A body that expands without end must not fill the index: what is searched
// grows with the stored body, and the marks agree with the list.
func TestSearchBoundsWhatABombAdds(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	filler := strings.Repeat("attack at dawn, ", 4000)
	body := zipped(t, "FIRST "+filler+" BEYOND")
	ids := e.writeBodies(w, [2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", body})
	r, _ := e.st.Request(t.Context(), ids[0])
	if n := len(IndexEntryOf(r).DecompressedText); n != search.MaxIndexRatio*len(body) || n >= len(filler) {
		t.Errorf("%d bytes of text for a body of %d", n, len(body))
	}
	e.indexAll()
	for term, want := range map[string]int{"first": 1, "beyond": 0} {
		if got := e.listIDs("q=" + term); len(got) != want {
			t.Errorf("%s: list %v", term, got)
		}
		var out struct {
			Matches []matchJSON `json:"matches"`
			Count   int         `json:"count"`
		}
		e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=%s", ids[0], term), "", &out)
		if out.Count != want {
			t.Errorf("%s: %+v", term, out)
		}
	}
	// Text as it compresses in practice is searched as far as any body.
	rng := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: reproducible test data
	var log strings.Builder
	for log.Len() < 80<<10 {
		fmt.Fprintf(&log, `{"ts":"2026-12-19T10:%02d:%02dZ","user":%d,"path":"/api/v1/items/%d"},`, rng.IntN(60), rng.IntN(60), rng.IntN(5000), rng.IntN(100000))
	}
	ids = e.writeBodies(w, [2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", zipped(t, log.String())})
	r, _ = e.st.Request(t.Context(), ids[0])
	if n := len(IndexEntryOf(r).DecompressedText); n != search.IndexedBodyBytes {
		t.Errorf("%d bytes of a log", n)
	}
}

func TestIndexOfCodedBodies(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	ids := e.writeBodies(w,
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", zipped(t, strings.Repeat("0", 1<<20))},
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: nope\r\n\r\n", "x"},
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: br\r\n\r\n", "\xff\xff\xff\xff"},
	)
	for i, want := range []struct {
		finding, anomaly string
	}{{"compression_ratio", ""}, {"", "content_encoding_unsupported"}, {"", "content_encoding_malformed"}} {
		r, _ := e.st.Request(t.Context(), ids[i])
		entry := IndexEntryOf(r)
		if want.finding != "" && !slices.Contains(entry.Findings, want.finding) || want.anomaly != "" && !slices.Equal(entry.Anomalies, []string{want.anomaly}) {
			t.Errorf("%d: %v, %v", i, entry.Findings, entry.Anomalies)
		}
	}
}

// The API decompresses two bodies at a time. The others wait, and one whose
// client leaves gives up its place.
func TestDecompressionsAtATime(t *testing.T) {
	e := newEnv(t)
	w, _ := e.st.StartGroup(t.Context(), e.createGroup("/a").ID)
	ids := e.writeBodies(w,
		[2]string{"POST / HTTP/1.1\r\nContent-Encoding: gzip\r\n\r\n", zipped(t, "text")},
		[2]string{"POST / HTTP/1.1\r\n\r\n", "text"},
	)
	a := newAPI(Options{
		Store: e.st, Groups: group.NewService(e.st, func(context.Context) error { return nil }), Logger: slog.New(slog.DiscardHandler),
		Usage: func(context.Context) (int64, *int64, error) { return 0, nil, nil },
	})
	h := a.handler(nil)
	get := func(ctx context.Context, id int64, what string) int {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("/api/requests/%d%s", id, what), nil))
		return rec.Code
	}
	for range 2 {
		select {
		case a.decompressions <- struct{}{}:
		default:
			t.Fatal("fewer than two places")
		}
	}
	for _, what := range []string{"", "/body/decompressed", "/matches?q=text"} {
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if code := get(ctx, ids[0], what); code != http.StatusServiceUnavailable {
			t.Errorf("%q with every place taken: %d", what, code)
		}
		cancel()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if code := get(ctx, ids[1], ""); code != http.StatusOK {
		t.Errorf("a body without a coding waited: %d", code)
	}
	<-a.decompressions
	for range 3 {
		if code := get(ctx, ids[0], ""); code != http.StatusOK {
			t.Errorf("with a free place: %d", code)
		}
	}
	if n := len(a.decompressions); n != 1 {
		t.Errorf("%d places taken after the answers, want the one of the test", n)
	}
}

func TestRatioOfLittleOutput(t *testing.T) {
	for _, tc := range []struct {
		in, out int
		want    string
	}{{1 << 20, 1, "null"}, {1000, 5, "0.01"}, {100, 0, "null"}, {10, 1000, "100"}} {
		r := &decompress.Result{Stages: []decompress.Stage{{Coding: decompress.Gzip, In: tc.in, Out: tc.out}}}
		got := "null"
		if d := decompressedOf(r); d.Ratio != nil {
			got = fmt.Sprint(*d.Ratio)
		}
		if got != tc.want {
			t.Errorf("%d to %d: ratio %s, want %s", tc.in, tc.out, got, tc.want)
		}
	}
}
