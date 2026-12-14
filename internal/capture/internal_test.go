// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package capture

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// pipeConn returns a recording connection whose peer writes into it.
func pipeConn(t *testing.T, limits connLimits) (*Conn, net.Conn, *Drops) {
	t.Helper()
	server, client := net.Pipe()
	drops := NewDrops(nil)
	c := &Conn{Conn: server, limits: limits, drops: drops, now: time.Now, release: func() {}, reject: func(c *Conn) { c.rejected() }}
	t.Cleanup(func() { _ = c.Close(); _ = client.Close() })
	return c, client, drops
}

// feed sends b through the connection in pieces of size step.
func feed(t *testing.T, c *Conn, peer net.Conn, b []byte, step int) {
	t.Helper()
	go func() {
		for i := 0; i < len(b); i += step {
			if _, err := peer.Write(b[i:min(i+step, len(b))]); err != nil {
				return
			}
		}
	}()
	buf := make([]byte, 7)
	for read := 0; read < len(b); {
		n, err := c.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		read += n
	}
}

func TestConnSortsBytes(t *testing.T) {
	head := "POST / HTTP/1.1\r\nTransfer-Encoding: chunked\r\n\r\n"
	body := "3\r\nabc\r\n0\r\n\r\n"
	tail := "GET /next HTTP/1.1\r\n\r\n"
	for _, step := range []int{1, 3, 64} {
		c, peer, _ := pipeConn(t, connLimits{head: 1024, body: 1024})
		feed(t, c, peer, []byte(head+body[:4]), step)
		h := rawhttp.ParseHead(c.head())
		c.startBody(h.End, &rawhttp.ChunkScanner{}, 1024)
		feed(t, c, peer, []byte(body[4:]+tail), step)
		rec := c.finish()
		if string(rec.head) != head || string(rec.body) != body || rec.bodySize != int64(len(body)) || !rec.bodyDone ||
			string(rec.trailing) != tail || rec.trailingSize != int64(len(tail)) || rec.first.IsZero() {
			t.Errorf("step %d: %+v", step, rec)
		}
	}
}

func TestConnHeadLimit(t *testing.T) {
	c, peer, _ := pipeConn(t, connLimits{head: 20, body: 0})
	in := strings.Repeat("h", 25)
	feed(t, c, peer, []byte(in), 4)
	c.mu.Lock()
	total := c.total
	c.mu.Unlock()
	if got := string(c.head()); got != in[:20] || total != 25 {
		t.Errorf("head %q, total %d", got, total)
	}
}

func TestConnBodyAndTrailingLimits(t *testing.T) {
	c, peer, _ := pipeConn(t, connLimits{head: 1024, body: 5})
	head := "POST / HTTP/1.1\r\n\r\n"
	feed(t, c, peer, []byte(head), 64)
	c.startBody(len(head), &lengthFramer{remain: 10}, 10)
	trailing := strings.Repeat("t", store.MaxTrailingBytes+10)
	feed(t, c, peer, []byte("0123456789"+trailing), 100)
	rec := c.finish()
	if string(rec.body) != "01234" || rec.bodySize != 10 || !rec.bodyDone ||
		string(rec.trailing) != trailing[:store.MaxTrailingBytes] || rec.trailingSize != int64(len(trailing)) {
		t.Errorf("body %q size %d done %v, trailing %d of %d", rec.body, rec.bodySize, rec.bodyDone, len(rec.trailing), rec.trailingSize)
	}
	// After finish, bytes are counted only.
	feed(t, c, peer, []byte("late"), 4)
	if again := c.finish(); len(again.trailing) != len(rec.trailing) || again.trailingSize != rec.trailingSize {
		t.Error("bytes after finish were kept")
	}
}

func TestConnBrokenFramingTakesEverything(t *testing.T) {
	c, peer, _ := pipeConn(t, connLimits{head: 1024, body: 1024})
	head := "POST / HTTP/1.1\r\n\r\n"
	feed(t, c, peer, []byte(head), 64)
	c.startBody(len(head), &rawhttp.ChunkScanner{}, 1024)
	rest := "zz\r\nabc\r\n0\r\n\r\nGET / HTTP/1.1\r\n\r\n"
	feed(t, c, peer, []byte(rest), 3)
	rec := c.finish()
	if rec.framingErr == nil || rec.bodyDone || string(rec.body) != rest || rec.bodySize != int64(len(rest)) || len(rec.trailing) != 0 {
		t.Errorf("%+v", rec)
	}
}

func TestConnHandsOverRejectedConnections(t *testing.T) {
	for _, tc := range []struct {
		name     string
		send     string
		answer   string
		handled  bool
		drop     store.DropReason
		rejected bool
		status   int
	}{
		{name: "nothing sent"},
		{name: "head cut off", send: "GET / HT", drop: store.DropIncomplete},
		{name: "answered by net/http", send: "BAD\r\n\r\n", answer: "HTTP/1.1 400 Bad Request\r\n\r\n", rejected: true, status: 400},
		{name: "answer without status", send: "BAD\r\n\r\n", answer: "junk", rejected: true},
		{name: "handled", send: "GET / HTTP/1.1\r\n\r\n", answer: "HTTP/1.1 200 OK\r\n\r\n", handled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, peer, drops := pipeConn(t, connLimits{head: 1024, body: 0})
			var got []rejection
			c.reject = func(c *Conn) { got = append(got, c.rejected()) }
			if tc.send != "" {
				feed(t, c, peer, []byte(tc.send), 64)
			}
			if tc.handled {
				c.markHandled()
			}
			if tc.answer != "" {
				// net.Pipe is synchronous: someone must read the answer.
				go func() { _, _ = peer.Read(make([]byte, 64)) }()
				if _, err := c.Write([]byte(tc.answer)); err != nil {
					t.Fatal(err)
				}
				// A second write does not change the status.
				go func() { _, _ = peer.Read(make([]byte, 64)) }()
				if _, err := c.Write([]byte("HTTP/1.1 500 x")); err != nil {
					t.Fatal(err)
				}
			}
			_ = c.Close()
			_ = c.Close() // handled once
			counts := drops.Take()
			switch {
			case tc.drop == "" && len(counts) != 0:
				t.Errorf("counted %+v", counts)
			case tc.drop != "" && (len(counts) != 1 || counts[0].Reason != tc.drop || counts[0].Count != 1 || counts[0].GroupID != 0):
				t.Errorf("counted %+v, want one %s", counts, tc.drop)
			}
			switch {
			case !tc.rejected && len(got) != 0:
				t.Errorf("handed over %+v", got)
			case tc.rejected && (len(got) != 1 || string(got[0].kept) != tc.send || got[0].total != int64(len(tc.send)) ||
				got[0].status != tc.status || got[0].first.IsZero()):
				t.Errorf("handed over %+v, want %q with status %d", got, tc.send, tc.status)
			}
		})
	}
}

func TestAnswerStatus(t *testing.T) {
	for in, want := range map[string]int{
		"HTTP/1.1 400 Bad Request: x":       400,
		"HTTP/1.1 431 Request Header Fi...": 431,
		"HTTP/1.0 417 Expectation Failed":   417,
		"HTTP/1.1 505":                      505,
		"HTTP/1.1 099 x":                    0,
		"HTTP/1.1 4x0 x":                    0,
		"HTTP/2.0 400 x":                    0,
		"HTTP/1.1  400":                     0,
		"HTTP/1.1 40":                       0,
		"":                                  0,
	} {
		if got := answerStatus([]byte(in)); got != want {
			t.Errorf("%q: %d, want %d", in, got, want)
		}
	}
}

func TestSplitRejected(t *testing.T) {
	at := time.Unix(5, 0)
	head := "GET / HTTP/1.1\r\nX : y\r\n\r\n"
	tail := strings.Repeat("t", store.MaxTrailingBytes+10)
	for _, tc := range []struct {
		name                   string
		kept                   string
		total                  int64
		end                    int
		head, trailing         string
		headSize, trailingSize int64
	}{
		{name: "head alone", kept: head, total: int64(len(head)), end: len(head), head: head, headSize: int64(len(head))},
		{
			name: "bytes after the head", kept: head + "abc", total: int64(len(head)) + 10, end: len(head),
			head: head, trailing: "abc", headSize: int64(len(head)), trailingSize: 10,
		},
		{
			name: "many bytes after the head", kept: head + tail, total: int64(len(head) + len(tail)), end: len(head),
			head: head, trailing: tail[:store.MaxTrailingBytes], headSize: int64(len(head)), trailingSize: int64(len(tail)),
		},
		{
			name: "no end of head", kept: "GET / HTTP/1.1\r\nX: " + "aaaa", total: 1 << 20,
			head: "GET / HTTP/1.1\r\nX: aaaa", headSize: 1 << 20,
		},
		{name: "end beyond the kept bytes", kept: "GET", total: 3, end: 10, head: "GET", headSize: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, headSize := splitRejected(rejection{first: at, kept: []byte(tc.kept), total: tc.total}, tc.end)
			if string(rec.head) != tc.head || string(rec.trailing) != tc.trailing || headSize != tc.headSize ||
				rec.trailingSize != tc.trailingSize || len(rec.body) != 0 || rec.bodySize != 0 || !rec.bodyDone || !rec.first.Equal(at) {
				t.Errorf("head %q (%d) trailing %q (%d) body %q", rec.head, headSize, rec.trailing, rec.trailingSize, rec.body)
			}
		})
	}
}

// FuzzSplitRejected: whatever the bytes and the end of the head, the parts
// are pieces of the kept bytes in order, and the sizes are never smaller
// than what is kept, as the store requires.
func FuzzSplitRejected(f *testing.F) {
	f.Add([]byte("GET / HTTP/1.1\r\nX : y\r\n\r\nabc"), int64(40), 0)
	f.Add([]byte("\x16\x03\x01\x00"), int64(4), 2)
	f.Fuzz(func(t *testing.T, kept []byte, total int64, end int) {
		parsed := rawhttp.ParseHead(kept)
		for _, e := range []int{end, parsed.End} {
			rec, headSize := splitRejected(rejection{kept: kept, total: total}, e)
			joined := append(append([]byte(nil), rec.head...), rec.trailing...)
			if !bytes.HasPrefix(kept, joined) || !bytes.HasPrefix(kept, rec.head) {
				t.Fatalf("parts %q + %q are not a prefix of %q", rec.head, rec.trailing, kept)
			}
			if headSize < int64(len(rec.head)) || rec.trailingSize < int64(len(rec.trailing)) ||
				len(rec.trailing) > store.MaxTrailingBytes || rec.bodySize != 0 || len(rec.body) != 0 {
				t.Fatalf("sizes: head %d/%d trailing %d/%d", len(rec.head), headSize, len(rec.trailing), rec.trailingSize)
			}
			if e == parsed.End && e > 0 && len(rec.head)+min(len(kept)-e, store.MaxTrailingBytes) != len(joined) {
				t.Fatalf("bytes after the head of %q were lost", kept)
			}
		}
	})
}

// TestRejectedParserPanic: when the own parser fails on a request that
// net/http rejected, there is nothing to match it by; it is counted as
// malformed.
func TestRejectedParserPanic(t *testing.T) {
	orig := parseFunc
	t.Cleanup(func() { parseFunc = orig })
	parseFunc = func([]byte) rawhttp.Head { panic("parser bug") }
	c, peer, drops := pipeConn(t, connLimits{head: 1024, body: 0})
	h := &handler{drops: drops}
	c.reject = h.recordRejected
	feed(t, c, peer, []byte("GET / HTTP/1.1\r\nX : y\r\n\r\n"), 64)
	go func() { _, _ = peer.Read(make([]byte, 64)) }()
	if _, err := c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if got := drops.Take(); len(got) != 1 || got[0].Reason != store.DropMalformed || got[0].GroupID != 0 {
		t.Errorf("counted %+v", got)
	}
}

// TestRejectedRecoversFromPanic: recording a rejected request runs outside
// the recovery of net/http; a panic in matching costs the request, which is
// counted as malformed, and the connection still gives its slot back.
func TestRejectedRecoversFromPanic(t *testing.T) {
	c, peer, drops := pipeConn(t, connLimits{head: 1024, body: 0})
	released := 0
	c.release = func() { released++ }
	h := &handler{drops: drops} // no router: matching panics
	c.reject = h.recordRejected
	feed(t, c, peer, []byte("GET / HTTP/1.1\r\nX : y\r\n\r\n"), 64)
	go func() { _, _ = peer.Read(make([]byte, 64)) }()
	if _, err := c.Write([]byte("HTTP/1.1 400 Bad Request\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if got := drops.Take(); len(got) != 1 || got[0].Reason != store.DropMalformed || got[0].GroupID != 0 {
		t.Errorf("counted %+v", got)
	}
	if released != 1 {
		t.Errorf("released %d times", released)
	}
}

func TestDrops(t *testing.T) {
	now := time.Unix(100, 0)
	d := NewDrops(func() time.Time { return now })
	d.Add(store.DropNoGroup, 0)
	now = now.Add(time.Second)
	d.Add(store.DropNoGroup, 0)
	d.Add(store.DropGroupStopped, 7)
	got := d.Take()
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	for _, x := range got {
		switch x.Reason {
		case store.DropNoGroup:
			if x.Count != 2 || !x.At.Equal(time.Unix(101, 0)) {
				t.Errorf("%+v", x)
			}
		case store.DropGroupStopped:
			if x.Count != 1 || x.GroupID != 7 {
				t.Errorf("%+v", x)
			}
		default:
			t.Errorf("unexpected %+v", x)
		}
	}
	if d.Take() != nil {
		t.Error("counts not reset")
	}
	d.Restore(got)
	d.Add(store.DropNoGroup, 0)
	for _, x := range d.Take() {
		if x.Reason == store.DropNoGroup && x.Count != 3 {
			t.Errorf("restored count %d", x.Count)
		}
	}
}

func TestUsage(t *testing.T) {
	u := NewUsage(100)
	if !u.Reserve(60) || u.Reserve(41) || !u.Reserve(40) {
		t.Fatal("reservations do not add up to the limit")
	}
	u.Cancel(30)     // the second needed only 10
	u.Commit(60, 60) // the first was written
	if s, p := u.Used(); s != 60 || p != 10 {
		t.Errorf("stored %d pending %d", s, p)
	}
	u.Commit(0, 10) // the second was discarded by the store
	u.SetStored(5)
	if s, p := u.Used(); s != 5 || p != 0 || !u.Reserve(95) || u.Reserve(1) {
		t.Errorf("stored %d pending %d", s, p)
	}
}

type fakeWriter struct {
	mu     sync.Mutex
	fail   error
	ids    func(store.Batch) []int64
	stored int64
	got    []store.Batch
}

func (f *fakeWriter) WriteBatch(_ context.Context, b store.Batch) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, b)
	if f.fail != nil {
		return nil, f.fail
	}
	if f.ids != nil {
		return f.ids(b), nil
	}
	ids := make([]int64, len(b.Requests))
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	return ids, nil
}

func (f *fakeWriter) StoredBytes(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stored, f.fail
}

func newTestRecorder(t *testing.T, w *fakeWriter, size int, maxBytes int64, logs *bytes.Buffer) (*Recorder, *Usage, *Drops) {
	t.Helper()
	usage, drops := NewUsage(1<<30), NewDrops(nil)
	logger := slog.New(slog.DiscardHandler)
	if logs != nil {
		logger = slog.New(slog.NewTextHandler(logs, nil))
	}
	r, err := NewRecorder(t.Context(), w, usage, drops,
		RecorderOptions{QueueSize: size, QueueMaxBytes: maxBytes, FlushInterval: time.Hour}, logger)
	if err != nil {
		t.Fatal(err)
	}
	return r, usage, drops
}

func TestRecorderReserve(t *testing.T) {
	r, _, _ := newTestRecorder(t, &fakeWriter{}, 2, 100, nil)
	if !r.Reserve(60) || r.Reserve(41) || !r.Reserve(40) || r.Reserve(0) {
		t.Fatal("reservations exceed count or bytes")
	}
	r.Cancel(40)
	if !r.Reserve(40) {
		t.Fatal("a canceled reservation was not given back")
	}
	// Committing at a smaller size frees the difference.
	r.Commit(store.Request{}, 60, 10)
	r.Commit(store.Request{}, 40, 10)
	if r.queued.Load() != 20 || r.places.Load() != 2 {
		t.Errorf("queued %d places %d", r.queued.Load(), r.places.Load())
	}
}

func TestRecorderWritesOnCloseAndCountsDiscarded(t *testing.T) {
	w := &fakeWriter{stored: 7, ids: func(b store.Batch) []int64 {
		ids := make([]int64, len(b.Requests))
		for i := range ids {
			if i%2 == 0 {
				ids[i] = int64(i + 1)
			}
		}
		return ids
	}}
	r, usage, drops := newTestRecorder(t, w, 300, 1<<20, nil)
	if s, _ := usage.Used(); s != 7 {
		t.Fatalf("initial sum %d", s)
	}
	go r.Run(t.Context())
	for range 250 {
		if !usage.Reserve(10) || !r.Reserve(10) {
			t.Fatal("reserve")
		}
		r.Commit(store.Request{}, 10, 10)
	}
	drops.Add(store.DropNoGroup, 0)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if r.Reserve(1) {
		t.Error("reserve after close")
	}
	var reqs, counts int
	for _, b := range w.got {
		if len(b.Requests) > batchSize {
			t.Errorf("batch of %d", len(b.Requests))
		}
		reqs += len(b.Requests)
		counts += len(b.Drops)
	}
	// Every other request was discarded by the store: its bytes do not
	// count as stored.
	if s, p := usage.Used(); reqs != 250 || counts != 1 || s != 7+125*10 || p != 0 || r.queued.Load() != 0 {
		t.Errorf("%d requests, %d counts, stored %d, pending %d, queued %d", reqs, counts, s, p, r.queued.Load())
	}
}

func TestRecorderWriteFailure(t *testing.T) {
	w := &fakeWriter{}
	var logs bytes.Buffer
	r, usage, drops := newTestRecorder(t, w, 10, 1<<20, &logs)
	w.fail = errors.New("disk full")
	usage.Reserve(10)
	r.Reserve(10)
	at := time.Unix(1000, 0)
	r.Commit(store.Request{RequestSummary: store.RequestSummary{GroupID: 7, ReceivedAt: at}}, 10, 10)
	usage.Reserve(10)
	r.Reserve(10)
	r.Commit(store.Request{RequestSummary: store.RequestSummary{GroupID: 7, ReceivedAt: at.Add(time.Second)}}, 10, 10)
	drops.Add(store.DropNoGroup, 0)
	go r.Run(t.Context())
	if err := r.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if s, p := usage.Used(); s != 0 || p != 0 {
		t.Errorf("stored %d pending %d after a failed write", s, p)
	}
	// The counts go into the next batch, and the lost requests are counted
	// for their group.
	got := map[store.DropReason]store.Drop{}
	for _, d := range drops.Take() {
		got[d.Reason] = d
	}
	if d := got[store.DropNoGroup]; len(got) != 2 || d.Count != 1 {
		t.Errorf("counts not kept for the next batch: %+v", got)
	}
	if d := got[store.DropStoreError]; d.Count != 2 || d.GroupID != 7 || !d.At.Equal(at.Add(time.Second)) {
		t.Errorf("lost requests counted as %+v", d)
	}
	if !strings.Contains(logs.String(), "lost=2") || !strings.Contains(logs.String(), "disk full") {
		t.Errorf("log %q", logs.String())
	}
}

// TestRecorderLostWithoutGroupBlocksNothing: a lost request without a group
// or a time is not counted, so that the store does not refuse the counts
// of every later batch.
func TestRecorderLostWithoutGroupBlocksNothing(t *testing.T) {
	w := &fakeWriter{}
	r, usage, drops := newTestRecorder(t, w, 10, 1<<20, nil)
	w.fail = errors.New("disk full")
	for _, req := range []store.Request{{}, {RequestSummary: store.RequestSummary{GroupID: 3}}, {RequestSummary: store.RequestSummary{ReceivedAt: time.Unix(1, 0)}}} {
		usage.Reserve(10)
		r.Reserve(10)
		r.Commit(req, 10, 10)
	}
	go r.Run(t.Context())
	if err := r.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := drops.Take(); len(got) != 0 {
		t.Errorf("counts of requests without group or time: %+v", got)
	}
}

func TestRecorderCloseGivesUp(t *testing.T) {
	r, _, _ := newTestRecorder(t, &fakeWriter{}, 1, 100, nil)
	// Run never started: Close must not wait forever.
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := r.Close(ctx); err == nil {
		t.Error("Close returned without the writer")
	}
}

func TestParseHeadRecoversFromPanic(t *testing.T) {
	orig := parseFunc
	t.Cleanup(func() { parseFunc = orig })
	parseFunc = func([]byte) rawhttp.Head { panic("parser bug") }
	h, code := parseHead([]byte("GET / HTTP/1.1\r\n\r\n"))
	if code != ErrParserPanic || h.Complete() || h.Method != nil {
		t.Errorf("code %q, head %+v", code, h)
	}
}

func TestBodyError(t *testing.T) {
	timeout := &net.OpError{Op: "read", Err: errors.New("i/o timeout")}
	for _, tc := range []struct {
		code     string
		rec      recording
		limitHit bool
		err      error
		want     string
	}{
		{rec: recording{bodyDone: true}, want: ""},
		{code: ErrHeadUnparsed, rec: recording{framingErr: rawhttp.ErrChunked}, want: ErrHeadUnparsed},
		{rec: recording{framingErr: rawhttp.ErrChunked}, err: errors.New("x"), want: ErrChunked},
		{rec: recording{}, limitHit: true, want: ""},
		{rec: recording{}, err: timeout, want: ErrBodyIncomplete},
		{rec: recording{}, err: errors.New("chunked line ends with bare LF"), want: ErrBodyRejected},
		{rec: recording{}, want: ErrFramingMismatch},
	} {
		if got := bodyError(tc.code, tc.rec, tc.limitHit, tc.err); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc, got, tc.want)
		}
	}
}

// TestRequestOwnsItsBytes: a queued request must not keep the buffers of its
// connection alive, and must not change when they do.
func TestRequestOwnsItsBytes(t *testing.T) {
	for _, framing := range []string{"length", "chunked"} {
		t.Run(framing, func(t *testing.T) {
			c, peer, _ := pipeConn(t, connLimits{head: 1024, body: 1024})
			head := "POST /a%2Fb?x=1 HTTP/1.1\r\nHost: h.example\r\nContent-Length: 3\r\n\r\n"
			body, f, bound := "abc", framer(&lengthFramer{remain: 3}), int64(3)
			if framing == "chunked" {
				head = "POST /a%2Fb?x=1 HTTP/1.1\r\nHost: h.example\r\nTransfer-Encoding: chunked\r\n\r\n"
				body, f, bound = "3\r\nabc\r\n0\r\n\r\n", &rawhttp.ChunkScanner{}, 1024
			}
			feed(t, c, peer, []byte(head), 64)
			parsed := rawhttp.ParseHead(c.head())
			path, _ := group.ParseTarget(parsed.Target, nil, group.HTTP)
			d := group.Decision{Path: path, Group: 1, Window: 2, Responder: staticOK(t)}
			c.startBody(parsed.End, f, bound)
			feed(t, c, peer, []byte(body+"tail"), 2)
			rec := c.finish()
			req := newRequest(rec, &d, "", group.HTTP, "192.0.2.1:4711", nil)

			want := []string{"POST", "/a%2Fb?x=1", "HTTP/1.1", "h.example", "/a/b", head, body, "tail"}
			got := func() []string {
				return []string{
					string(req.Method), string(req.Target), string(req.Proto), string(req.Host),
					string(req.Path), string(req.Head), string(req.Body), string(req.Trailing),
				}
			}
			if strings.Join(got(), "|") != strings.Join(want, "|") {
				t.Fatalf("request %q", got())
			}
			// The head buffer of the connection is larger than the head and
			// stays with the connection: overwrite it.
			c.mu.Lock()
			pre := c.pre[:cap(c.pre)]
			for i := range pre {
				pre[i] = 'X'
			}
			c.mu.Unlock()
			// Body and trailing buffers are handed over; the connection
			// keeps counting but never writes to them again.
			feed(t, c, peer, []byte("late"), 4)
			if strings.Join(got(), "|") != strings.Join(want, "|") {
				t.Errorf("request changed with the connection: %q", got())
			}
			if cap(req.Body) != len(req.Body) || cap(req.Trailing) != len(req.Trailing) {
				t.Errorf("spare capacity: body %d/%d, trailing %d/%d", len(req.Body), cap(req.Body), len(req.Trailing), cap(req.Trailing))
			}
		})
	}
}

func staticOK(t *testing.T) group.Responder {
	t.Helper()
	r, err := group.NewResponder(store.Response{Responder: store.ResponderStatic, Status: 200})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRecorderTellsWhatItWrote: after every batch the store took, the
// recorder says whether requests were stored and whether counts changed;
// a failed or empty write says nothing.
func TestRecorderTellsWhatItWrote(t *testing.T) {
	type call struct{ stored, counted bool }
	var calls []call
	keep := true
	w := &fakeWriter{ids: func(b store.Batch) []int64 {
		ids := make([]int64, len(b.Requests))
		for i := range ids {
			if keep || i > 0 {
				ids[i] = int64(i + 1)
			}
		}
		return ids
	}}
	usage, drops := NewUsage(1<<30), NewDrops(nil)
	r, err := NewRecorder(t.Context(), w, usage, drops, RecorderOptions{
		QueueSize: 10, QueueMaxBytes: 1 << 20, FlushInterval: time.Hour,
		Written: func(stored, counted bool) { calls = append(calls, call{stored, counted}) },
	}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	two := []entry{{size: 1}, {size: 1}}
	r.write(t.Context(), two)
	keep = false // the store keeps the second only; the first was beyond its limit
	r.write(t.Context(), []entry{{size: 1}, {size: 1}})
	keep = true
	r.write(t.Context(), []entry{{size: 1}})
	drops.Add(store.DropNoGroup, 0)
	r.write(t.Context(), nil)
	r.write(t.Context(), nil) // nothing to write
	w.fail = errors.New("disk full")
	r.write(t.Context(), []entry{{size: 1}})
	want := []call{{true, false}, {true, true}, {true, false}, {false, true}}
	if !slices.Equal(calls, want) {
		t.Errorf("calls %+v, want %+v", calls, want)
	}
}
