// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package storetest

import (
	"slices"
	"strings"
	"time"

	"github.com/Koebes26/skopos/internal/store"
)

func (e *env) ids(list []store.RequestSummary) []int64 {
	out := []int64{}
	for _, r := range list {
		out = append(out, r.ID)
	}
	return out
}

func (e *env) backlog(version int, after int64) []int64 {
	e.t.Helper()
	ids, err := e.s.IndexBacklog(e.ctx(), version, after, 100)
	if err != nil {
		e.t.Fatalf("IndexBacklog: %v", err)
	}
	return ids
}

func (e *env) index(version int, entries ...store.IndexEntry) {
	e.t.Helper()
	if err := e.s.WriteIndex(e.ctx(), version, entries); err != nil {
		e.t.Fatalf("WriteIndex: %v", err)
	}
}

// writeN stores n requests in one group and returns their IDs.
func (e *env) writeN(n int) []int64 {
	g := e.create("/a")
	w := e.start(g.ID)
	var reqs []store.Request
	for i := range n {
		reqs = append(reqs, Req(w, e.clock.Advance(time.Second), i))
	}
	return e.write(store.Batch{Requests: reqs})
}

func testIndexBacklog(e *env) {
	t := e.t
	ids := e.writeN(4)
	if got := e.backlog(1, 0); !slices.Equal(got, ids) {
		t.Fatalf("backlog = %v, want %v", got, ids)
	}
	e.index(1, store.IndexEntry{RequestID: ids[1]}, store.IndexEntry{RequestID: ids[2]})
	if got, want := e.backlog(1, 0), []int64{ids[0], ids[3]}; !slices.Equal(got, want) {
		t.Errorf("backlog after indexing two = %v, want %v", got, want)
	}
	if got, want := e.backlog(1, ids[0]), []int64{ids[3]}; !slices.Equal(got, want) {
		t.Errorf("backlog after %d = %v, want %v", ids[0], got, want)
	}
	// A new version makes every request due again.
	if got := e.backlog(2, 0); !slices.Equal(got, ids) {
		t.Errorf("backlog of a new version = %v, want %v", got, ids)
	}
	got, err := e.s.IndexBacklog(e.ctx(), 1, 0, 1)
	if err != nil || !slices.Equal(got, ids[:1]) {
		t.Errorf("backlog with limit 1 = %v, %v", got, err)
	}
	for name, call := range map[string]func() error{
		"version 0":      func() error { _, err := e.s.IndexBacklog(e.ctx(), 0, 0, 1); return err },
		"negative after": func() error { _, err := e.s.IndexBacklog(e.ctx(), 1, -1, 1); return err },
		"limit 0":        func() error { _, err := e.s.IndexBacklog(e.ctx(), 1, 0, 0); return err },
		"limit too big":  func() error { _, err := e.s.IndexBacklog(e.ctx(), 1, 0, store.MaxListRequests+1); return err },
	} {
		wantErr(t, call(), store.ErrInvalid, name)
	}

	if n, err := e.s.CountRequests(e.ctx(), 0); err != nil || n != 4 {
		t.Errorf("CountRequests(0) = %d, %v", n, err)
	}
	if n, err := e.s.CountRequests(e.ctx(), ids[2]); err != nil || n != 1 {
		t.Errorf("CountRequests(%d) = %d, %v", ids[2], n, err)
	}
}

func testWriteIndex(e *env) {
	t := e.t
	ids := e.writeN(2)
	e.index(3, store.IndexEntry{
		RequestID: ids[0], Findings: []string{"xss", "base64", "xss"}, Anomalies: []string{"obs_fold"},
		HeadText: "get /r0 http/1.1",
	})
	r, err := e.s.Request(e.ctx(), ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if r.IndexVersion != 3 || !slices.Equal(r.Findings, []string{"base64", "xss"}) || !slices.Equal(r.Anomalies, []string{"obs_fold"}) {
		t.Errorf("request = version %d, findings %v, anomalies %v", r.IndexVersion, r.Findings, r.Anomalies)
	}
	list := e.list(store.RequestFilter{Limit: 10})
	if list[1].IndexVersion != 3 || !slices.Equal(list[1].Findings, []string{"base64", "xss"}) {
		t.Errorf("summary = version %d, findings %v", list[1].IndexVersion, list[1].Findings)
	}
	if list[0].IndexVersion != 0 || list[0].Findings == nil || len(list[0].Findings) != 0 || list[0].Anomalies == nil {
		t.Errorf("summary without index = version %d, findings %#v, anomalies %#v", list[0].IndexVersion, list[0].Findings, list[0].Anomalies)
	}

	// A newer entry replaces codes and text.
	e.index(4, store.IndexEntry{RequestID: ids[0], Findings: []string{"hash"}, BodyText: "fresh text"})
	r, _ = e.s.Request(e.ctx(), ids[0])
	if r.IndexVersion != 4 || !slices.Equal(r.Findings, []string{"hash"}) || len(r.Anomalies) != 0 {
		t.Errorf("replaced = version %d, findings %v, anomalies %v", r.IndexVersion, r.Findings, r.Anomalies)
	}
	if got := e.ids(e.list(store.RequestFilter{Limit: 10, Search: "get /r0"})); len(got) != 0 {
		t.Errorf("old text still found: %v", got)
	}
	if got := e.ids(e.list(store.RequestFilter{Limit: 10, Search: "fresh"})); !slices.Equal(got, ids[:1]) {
		t.Errorf("new text = %v, want %v", got, ids[:1])
	}

	// An entry of a request that is gone is discarded; the others stay.
	e.index(4, store.IndexEntry{RequestID: ids[1] + 1000, Findings: []string{"xss"}}, store.IndexEntry{RequestID: ids[1], Findings: []string{"xss"}})
	if got := e.ids(e.list(store.RequestFilter{Limit: 10, Finding: "xss"})); !slices.Equal(got, ids[1:]) {
		t.Errorf("finding xss = %v, want %v", got, ids[1:])
	}

	tooMany := make([]string, store.MaxCodes+1)
	for i := range tooMany {
		tooMany[i] = "c"
	}
	for name, entry := range map[string]store.IndexEntry{
		"no request":        {},
		"upper case code":   {RequestID: ids[0], Findings: []string{"XSS"}},
		"code with a quote": {RequestID: ids[0], Anomalies: []string{"a'b"}},
		"empty code":        {RequestID: ids[0], Findings: []string{""}},
		"long code":         {RequestID: ids[0], Findings: []string{strings.Repeat("a", 65)}},
		"too many codes":    {RequestID: ids[0], Findings: tooMany},
		"NUL in text":       {RequestID: ids[0], HeadText: "a\x00b"},
		"invalid UTF-8":     {RequestID: ids[0], BodyText: "\xff"},
		"NUL decompressed":  {RequestID: ids[0], DecompressedText: "a\x00b"},
		"long text":         {RequestID: ids[0], DecodedText: strings.Repeat("a", store.MaxIndexTextBytes+1)},
	} {
		err := e.s.WriteIndex(e.ctx(), 5, []store.IndexEntry{{RequestID: ids[1]}, entry})
		wantErr(t, err, store.ErrInvalid, name)
	}
	wantErr(t, e.s.WriteIndex(e.ctx(), 0, nil), store.ErrInvalid, "version 0")
	// A refused batch changes nothing.
	if r, _ := e.s.Request(e.ctx(), ids[1]); r.IndexVersion != 4 {
		t.Errorf("refused batch changed version to %d", r.IndexVersion)
	}
}

func testSearch(e *env) {
	t := e.t
	ids := e.writeN(5)
	e.index(1,
		store.IndexEntry{RequestID: ids[0], HeadText: "get /a?q=1' or 1=1 -- http/1.1\nhost: x"},
		store.IndexEntry{RequestID: ids[1], BodyText: `{"user":"admin" near(a b) or x*}`},
		store.IndexEntry{RequestID: ids[2], DecodedText: "union select ünïcode"},
		store.IndexEntry{RequestID: ids[3], HeadText: "abc\ndef", DecompressedText: "packed needle\nghi"},
	)
	// ids[4] has no index entry and is never found. Every character of a
	// term stands for itself, also those of the query syntax of a store.
	for term, want := range map[string][]int64{
		"or 1=1":          {ids[0]},
		"1' or":           {ids[0]},
		"-- http":         {ids[0]},
		"a?q=1":           {ids[0]},
		"host: x":         {ids[0]},
		"http/1.1":        {ids[0]},
		`"user":"admin"`:  {ids[1]},
		`{"user"`:         {ids[1]},
		"near(a b)":       {ids[1]},
		"or x*":           {ids[1]},
		"near(a b) or x*": {ids[1]},
		"union select":    {ids[2]},
		"selec":           {ids[2]},
		"ünï":             {ids[2]},
		"select ünïcode":  {ids[2]},
		"abc":             {ids[3]},
		"c d":             {},
		"packed needle":   {ids[3]},
		"def packed":      {},
		"get /r4":         {},
		`admin" OR "x`:    {},
		"UNION":           {},
		"host AND x":      {},
		"x:*":             {},
		"^ho":             {},
		"%_%":             {},
	} {
		if got := e.ids(e.list(store.RequestFilter{Limit: 10, Search: term})); !slices.Equal(got, want) {
			t.Errorf("search %q = %v, want %v", term, got, want)
		}
	}
	// Search combines with the other conditions.
	if got := e.ids(e.list(store.RequestFilter{Limit: 10, Search: "http/1.1", BeforeID: ids[0]})); len(got) != 0 {
		t.Errorf("search before the match = %v", got)
	}

	for name, term := range map[string]string{
		"two characters":    "ab",
		"control character": "ab\ncd",
		"NUL":               "ab\x00cd",
		"invalid UTF-8":     "ab\xffcd",
		"too long":          strings.Repeat("a", store.MaxSearchBytes+1),
	} {
		_, err := e.s.Requests(e.ctx(), store.RequestFilter{Limit: 10, Search: term})
		wantErr(t, err, store.ErrInvalid, name)
	}
}

func testListFilters(e *env) {
	t := e.t
	a, b := e.create("/a"), e.create("/b")
	wa, wb := e.start(a.ID), e.start(b.ID)
	start := e.clock.Now()
	var reqs []store.Request
	for i := range 6 {
		w := wa
		if i%2 == 1 {
			w = wb
		}
		r := Req(w, e.clock.Advance(time.Minute), i)
		r.BodySize = int64(i * 100)
		if i >= 3 {
			r.Method = []byte("POST")
		}
		reqs = append(reqs, r)
	}
	reqs[5].Method = []byte("p\x00st")
	ids := e.write(store.Batch{Requests: reqs})
	e.index(1,
		store.IndexEntry{RequestID: ids[0], Findings: []string{"xss"}},
		store.IndexEntry{RequestID: ids[2], Findings: []string{"xss", "sql_injection"}, Anomalies: []string{"bare_lf"}},
		store.IndexEntry{RequestID: ids[3], Anomalies: []string{"xss"}},
	)
	at := func(i int) time.Time { return start.Add(time.Duration(i+1) * time.Minute) }
	size := func(n int64) *int64 { return &n }
	for name, tc := range map[string]struct {
		f    store.RequestFilter
		want []int64
	}{
		"method":                {store.RequestFilter{Method: []byte("POST")}, []int64{ids[4], ids[3]}},
		"method bytes":          {store.RequestFilter{Method: []byte("p\x00st")}, []int64{ids[5]}},
		"method case":           {store.RequestFilter{Method: []byte("post")}, []int64{}},
		"empty method":          {store.RequestFilter{Method: []byte{}}, []int64{}},
		"since":                 {store.RequestFilter{Since: at(4)}, []int64{ids[5], ids[4]}},
		"until":                 {store.RequestFilter{Until: at(1)}, []int64{ids[0]}},
		"since and until":       {store.RequestFilter{Since: at(1), Until: at(3)}, []int64{ids[2], ids[1]}},
		"min body":              {store.RequestFilter{MinBodySize: size(400)}, []int64{ids[5], ids[4]}},
		"max body":              {store.RequestFilter{MaxBodySize: size(100)}, []int64{ids[1], ids[0]}},
		"body 0":                {store.RequestFilter{MaxBodySize: size(0)}, []int64{ids[0]}},
		"finding":               {store.RequestFilter{Finding: "xss"}, []int64{ids[2], ids[0]}},
		"finding of other kind": {store.RequestFilter{Anomaly: "xss"}, []int64{ids[3]}},
		"anomaly":               {store.RequestFilter{Anomaly: "bare_lf"}, []int64{ids[2]}},
		"unknown code":          {store.RequestFilter{Finding: "hash"}, []int64{}},
		"finding and group":     {store.RequestFilter{Finding: "xss", GroupID: a.ID, BeforeID: ids[2]}, []int64{ids[0]}},
		"all together": {store.RequestFilter{
			GroupID: a.ID, AfterID: ids[0], Method: []byte("GET"), Since: at(0), Until: at(5),
			MinBodySize: size(200), MaxBodySize: size(200), Finding: "sql_injection", Anomaly: "bare_lf",
		}, []int64{ids[2]}},
	} {
		tc.f.Limit = 10
		if got := e.ids(e.list(tc.f)); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
	for name, f := range map[string]store.RequestFilter{
		"negative min":   {MinBodySize: size(-1)},
		"negative max":   {MaxBodySize: size(-1)},
		"bad finding":    {Finding: "X'"},
		"bad anomaly":    {Anomaly: "a b"},
		"long method":    {Method: make([]byte, store.MaxListValueBytes+1)},
		"long code":      {Finding: strings.Repeat("a", 65)},
		"upper finding":  {Finding: "XSS"},
		"percent filter": {Anomaly: "%"},
	} {
		f.Limit = 10
		_, err := e.s.Requests(e.ctx(), f)
		wantErr(t, err, store.ErrInvalid, name)
	}
}

// testCodeSets: a request matches a set when it has at least one of its
// codes, of the right kind, and must match every set.
func testCodeSets(e *env) {
	t := e.t
	a, b := e.create("/a"), e.create("/b")
	wa, wb := e.start(a.ID), e.start(b.ID)
	var reqs []store.Request
	for i := range 5 {
		w := wa
		if i%2 == 1 {
			w = wb
		}
		reqs = append(reqs, Req(w, e.clock.Advance(time.Minute), i))
	}
	ids := e.write(store.Batch{Requests: reqs})
	e.index(1,
		store.IndexEntry{RequestID: ids[0], Findings: []string{"xss"}, HeadText: "needle"},
		store.IndexEntry{RequestID: ids[1], Findings: []string{"sql_injection", "hash"}, Anomalies: []string{"bare_lf"}},
		store.IndexEntry{RequestID: ids[2], Findings: []string{"hash"}, Anomalies: []string{"obs_fold"}, HeadText: "needle"},
		// A code of the other kind does not match.
		store.IndexEntry{RequestID: ids[3], Anomalies: []string{"xss", "hash"}},
	)
	// ids[4] has no index entry and matches no set.
	attack := store.CodeSet{Findings: []string{"xss", "sql_injection"}}
	encoded := store.CodeSet{Findings: []string{"hash", "base64"}}
	odd := store.CodeSet{Anomalies: []string{"bare_lf", "obs_fold"}}
	mixed := store.CodeSet{Findings: []string{"xss"}, Anomalies: []string{"obs_fold"}}
	for name, tc := range map[string]struct {
		f    store.RequestFilter
		want []int64
	}{
		"one set":            {store.RequestFilter{CodeSets: []store.CodeSet{attack}}, []int64{ids[1], ids[0]}},
		"anomalies":          {store.RequestFilter{CodeSets: []store.CodeSet{odd}}, []int64{ids[2], ids[1]}},
		"both kinds":         {store.RequestFilter{CodeSets: []store.CodeSet{mixed}}, []int64{ids[2], ids[0]}},
		"two sets, all hold": {store.RequestFilter{CodeSets: []store.CodeSet{attack, encoded}}, []int64{ids[1]}},
		"three sets":         {store.RequestFilter{CodeSets: []store.CodeSet{attack, encoded, odd}}, []int64{ids[1]}},
		"no request has all": {store.RequestFilter{CodeSets: []store.CodeSet{mixed, attack, odd, encoded, {Findings: []string{"jwt"}}}}, []int64{}},
		"with group":         {store.RequestFilter{CodeSets: []store.CodeSet{encoded}, GroupID: a.ID}, []int64{ids[2]}},
		"with search":        {store.RequestFilter{CodeSets: []store.CodeSet{attack}, Search: "needle"}, []int64{ids[0]}},
		"with code":          {store.RequestFilter{CodeSets: []store.CodeSet{encoded}, Anomaly: "bare_lf"}, []int64{ids[1]}},
		"with before":        {store.RequestFilter{CodeSets: []store.CodeSet{attack}, BeforeID: ids[1]}, []int64{ids[0]}},
	} {
		tc.f.Limit = 10
		if got := e.ids(e.list(tc.f)); !slices.Equal(got, tc.want) {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
	tooMany := make([]string, store.MaxCodes+1)
	for i := range tooMany {
		tooMany[i] = "c"
	}
	for name, sets := range map[string][]store.CodeSet{
		"empty set":       {{}},
		"bad code":        {{Findings: []string{"x'y"}}},
		"upper case":      {{Anomalies: []string{"XSS"}}},
		"empty code":      {{Findings: []string{""}}},
		"too many codes":  {{Findings: tooMany}},
		"too many sets":   slices.Repeat([]store.CodeSet{attack}, store.MaxCodeSets+1),
		"one bad of many": {attack, {Findings: []string{"%"}}},
	} {
		_, err := e.s.Requests(e.ctx(), store.RequestFilter{Limit: 10, CodeSets: sets})
		wantErr(t, err, store.ErrInvalid, name)
	}
}

// testIndexFollowsDelete: deleting a group takes the index of its requests
// along, so that they leave every filtered list.
func testIndexFollowsDelete(e *env) {
	t := e.t
	ids := e.writeN(1)
	g := e.groups()[0]
	e.index(1, store.IndexEntry{RequestID: ids[0], Findings: []string{"xss"}, HeadText: "needle"})
	if _, err := e.s.DeleteGroup(e.ctx(), g.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.list(store.RequestFilter{Limit: 10, Search: "needle"}); len(got) != 0 {
		t.Errorf("search after delete = %v", e.ids(got))
	}
	if got := e.list(store.RequestFilter{Limit: 10, Finding: "xss"}); len(got) != 0 {
		t.Errorf("finding after delete = %v", e.ids(got))
	}
	// An entry for the deleted request is discarded.
	e.index(1, store.IndexEntry{RequestID: ids[0], HeadText: "needle"})
	if got := e.backlog(1, 0); len(got) != 0 {
		t.Errorf("backlog after delete = %v", got)
	}
}
