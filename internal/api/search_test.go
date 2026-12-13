// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/store"
)

type listPage struct {
	Requests   []summaryJSON `json:"requests"`
	NextBefore *int64        `json:"next_before"`
}

// indexAll stores the index entries of every request, as the indexer does.
func (e *env) indexAll() {
	e.t.Helper()
	ids, err := e.st.IndexBacklog(e.t.Context(), IndexVersion, 0, 1000)
	if err != nil {
		e.t.Fatal(err)
	}
	var entries []store.IndexEntry
	for _, id := range ids {
		r, err := e.st.Request(e.t.Context(), id)
		if err != nil {
			e.t.Fatal(err)
		}
		entries = append(entries, IndexEntryOf(r))
	}
	if err := e.st.WriteIndex(e.t.Context(), IndexVersion, entries); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) listIDs(query string) []int64 {
	e.t.Helper()
	var page listPage
	e.want(http.StatusOK, http.MethodGet, "/api/requests?"+query, "", &page)
	ids := []int64{}
	for _, r := range page.Requests {
		ids = append(ids, r.ID)
	}
	return ids
}

func (e *env) writeBodies(w store.Window, reqs ...[2]string) []int64 {
	e.t.Helper()
	b := store.Batch{}
	for _, r := range reqs {
		req := request(w, []byte(r[0]), []byte(r[1]))
		method, _, _ := strings.Cut(r[0], " ")
		req.Method = []byte(method)
		b.Requests = append(b.Requests, req)
	}
	ids, err := e.st.WriteBatch(e.t.Context(), b)
	if err != nil {
		e.t.Fatal(err)
	}
	return ids
}

func TestIndexEntryOf(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	big := strings.Repeat("x", 70<<10) + "BEYOND"
	ids := e.writeBodies(w,
		[2]string{"GET /?q=%27%20OR%201=1 HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n", "<script>Alert(1)</script>\x00tail"},
		[2]string{"POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", "3\r\nUNI\r\n2\r\nON\r\n0\r\n\r\n"},
		[2]string{"POST / HTTP/1.1\r\n\r\n", big},
	)
	r, _ := e.st.Request(t.Context(), ids[0])
	entry := IndexEntryOf(r)
	if entry.RequestID != ids[0] || !slices.Contains(entry.Findings, "xss") || !slices.Contains(entry.Findings, "sql_injection") ||
		!slices.Equal(entry.Anomalies, []string{"duplicate_host"}) {
		t.Errorf("entry = %+v", entry)
	}
	if !slices.IsSorted(entry.Findings) || len(slices.Compact(slices.Clone(entry.Findings))) != len(entry.Findings) {
		t.Errorf("findings not sorted once: %v", entry.Findings)
	}
	if entry.HeadText != "get /?q=%27%20or%201=1 http/1.1\nhost: a\nhost: b" || entry.BodyText != "<script>alert(1)</script>\ntail" || entry.DecodedText != "" {
		t.Errorf("text = %q, %q, %q", entry.HeadText, entry.BodyText, entry.DecodedText)
	}
	// A chunked body is searched as received and decoded: the framing can
	// split a term.
	r, _ = e.st.Request(t.Context(), ids[1])
	entry = IndexEntryOf(r)
	if entry.DecodedText != "union" || strings.Contains(entry.BodyText, "union") {
		t.Errorf("chunked text = %q, %q", entry.BodyText, entry.DecodedText)
	}
	// A marker behind more harmless findings than the detail reports is
	// still a code of the request.
	hashes := strings.Repeat("X-H: 0123456789abcdef0123456789abcdef\r\n", 210)
	buried := e.writeBodies(w, [2]string{"GET / HTTP/1.1\r\n" + hashes + "\r\n", "' OR 1=1 --"})
	r, _ = e.st.Request(t.Context(), buried[0])
	if entry = IndexEntryOf(r); !slices.Contains(entry.Findings, "sql_injection") {
		t.Errorf("buried marker lost: %v", entry.Findings)
	}

	// So is a marker behind more attack markers than the detail reports.
	crowded := e.writeBodies(w, [2]string{"POST / HTTP/1.1\r\n\r\n", strings.Repeat("../", 250) + "<script>alert(1)</script>"})
	r, _ = e.st.Request(t.Context(), crowded[0])
	if entry = IndexEntryOf(r); !slices.Contains(entry.Findings, "xss") {
		t.Errorf("crowded marker lost: %v", entry.Findings)
	}

	// Only the first part of a body is indexed.
	r, _ = e.st.Request(t.Context(), ids[2])
	entry = IndexEntryOf(r)
	if strings.Contains(entry.BodyText, "beyond") || len(entry.BodyText) != 64<<10 {
		t.Errorf("long body indexed %d bytes", len(entry.BodyText))
	}
}

func TestSearchAndFilters(t *testing.T) {
	e := newEnv(t)
	a, b := e.createGroup("/a"), e.createGroup("/b")
	wa, _ := e.st.StartGroup(t.Context(), a.ID)
	wb, _ := e.st.StartGroup(t.Context(), b.ID)
	ids := e.writeBodies(wa,
		[2]string{"GET /?id=1%27 HTTP/1.1\r\nHost: x\r\n\r\n", ""},
		[2]string{"POST /login HTTP/1.1\r\nHost: x\r\n\r\n", `{"user":"Admin' OR 1=1 --"}`},
	)
	ids = append(ids, e.writeBodies(wb,
		[2]string{"POST /up HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", "5\r\nUNION\r\n7\r\n SELECT\r\n0\r\n\r\n"},
	)...)
	// Before the analysis ran, nothing is found and the list says so.
	if got := e.listIDs("q=union+select"); len(got) != 0 {
		t.Errorf("found before indexing: %v", got)
	}
	var page listPage
	e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &page)
	if page.Requests[0].Analyzed || page.Requests[0].Findings == nil || len(page.Requests[0].Findings) != 0 {
		t.Errorf("summary before indexing = %+v", page.Requests[0])
	}
	e.indexAll()
	e.want(http.StatusOK, http.MethodGet, "/api/requests", "", &page)
	if !page.Requests[1].Analyzed || !slices.Contains(page.Requests[1].Findings, "sql_injection") {
		t.Errorf("summary after indexing = %+v", page.Requests[1])
	}

	for query, want := range map[string][]int64{
		"q=UNION+SELECT":                 {ids[2]},
		"q=" + url.QueryEscape("' or 1"): {ids[1]},
		"q=" + url.QueryEscape(`"user"`): {ids[1]},
		"q=host%3A+x":                    {ids[1], ids[0]},
		"q=host%3A+x&group=" + strconv.FormatInt(a.ID, 10) + "&before=" + strconv.FormatInt(ids[1], 10): {ids[0]},
		"q=nothing+here":        {},
		"method=POST":           {ids[2], ids[1]},
		"method=post":           {},
		"finding=sql_injection": {ids[2], ids[1]},
		"anomaly=content_length_with_transfer_encoding": {},
		"body_min=1":                        {ids[2], ids[1]},
		"body_max=0":                        {ids[0]},
		"since=2025-12-06T05:46:40.123456Z": {ids[2], ids[1], ids[0]},
		"until=2025-12-06T05:46:40.123456Z": {},
		"since=2025-12-06T06:46:40%2B01:00": {ids[2], ids[1], ids[0]},
	} {
		if got := e.listIDs(query); !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", query, got, want)
		}
	}

	for _, query := range []string{
		"q=ab", "q=a%00bc", "q=" + url.QueryEscape("ab\ncd"), "q=%FF%FE%FD", "q=" + strings.Repeat("a", 257),
		"q=abc&q=def", "method=", "method=" + strings.Repeat("A", store.MaxListValueBytes+1),
		"since=yesterday", "until=2025-12-06", "body_min=-1", "body_max=01", "body_min=1.5",
		"finding=XSS", "anomaly=" + url.QueryEscape("a'b"), "finding=", "unknown=1", "group=0",
	} {
		msg := e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, "/api/requests?"+query, "")
		for _, bad := range []string{"\x00", "\xff", "XSS", "a'b", "yesterday"} {
			if strings.Contains(msg, bad) {
				t.Errorf("%s: message %q repeats the input", query, msg)
			}
		}
	}
}

func TestMatches(t *testing.T) {
	e := newEnv(t)
	g := e.createGroup("/a")
	w, _ := e.st.StartGroup(t.Context(), g.ID)
	body := strings.Repeat("Select ", 3) + strings.Repeat("y", 64<<10) + "select"
	ids := e.writeBodies(w,
		[2]string{"GET /?q=SELECT HTTP/1.1\r\n\r\n", body},
		[2]string{"POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n", "3\r\nuni\r\n2\r\non\r\n0\r\n\r\n"},
		[2]string{"GET / HTTP/1.1\r\n\r\n", strings.Repeat("select", 300)},
	)
	var out struct {
		Matches []matchJSON `json:"matches"`
		Count   int         `json:"count"`
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=SeLeCt", ids[0]), "", &out)
	want := []matchJSON{{"head", span{8, 14}}, {"body", span{0, 6}}, {"body", span{7, 13}}, {"body", span{14, 20}}}
	if !slices.Equal(out.Matches, want) || out.Count != 4 {
		// The match beyond the searched part of the body is not reported.
		t.Errorf("matches = %+v, count %d", out, out.Count)
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=union", ids[1]), "", &out)
	if !slices.Equal(out.Matches, []matchJSON{{"body_decoded", span{0, 5}}}) || out.Count != 1 {
		t.Errorf("chunked matches = %+v", out)
	}
	e.want(http.StatusOK, http.MethodGet, fmt.Sprintf("/api/requests/%d/matches?q=select", ids[2]), "", &out)
	if len(out.Matches) != maxMatches || out.Count != 300 {
		t.Errorf("many matches: %d listed, count %d", len(out.Matches), out.Count)
	}
	for _, q := range []string{"", "?q=ab", "?q=a%00bc", "?q=abc&q=def", "?q=abc&x=1"} {
		e.wantError(http.StatusBadRequest, "invalid", http.MethodGet, fmt.Sprintf("/api/requests/%d/matches%s", ids[0], q), "")
	}
	e.wantError(http.StatusNotFound, "not_found", http.MethodGet, "/api/requests/999/matches?q=abc", "")
}

func TestStatusIndex(t *testing.T) {
	e := newEnv(t)
	var out struct {
		Index *struct {
			Pending int64 `json:"pending"`
		} `json:"index"`
	}
	e.want(http.StatusOK, http.MethodGet, "/api/status", "", &out)
	if out.Index != nil {
		t.Errorf("index without an indexer = %+v", out.Index)
	}
	e.h = Handler(Options{
		Store: e.st, Groups: group.NewService(e.st, nil), StorageLimit: 1, Logger: slog.New(slog.DiscardHandler),
		Usage:        func(context.Context) (int64, *int64, error) { return 0, nil, nil },
		IndexPending: func(context.Context) (int64, error) { return 7, nil },
	})
	e.want(http.StatusOK, http.MethodGet, "/api/status", "", &out)
	if out.Index == nil || out.Index.Pending != 7 {
		t.Errorf("index = %+v", out.Index)
	}
}
