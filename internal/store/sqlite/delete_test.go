// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Koebes26/skopos/internal/store"
	"github.com/Koebes26/skopos/internal/store/storetest"
)

// files reads the database and its write-ahead log as they are on disk.
func files(t *testing.T, dir string) []byte {
	t.Helper()
	var all []byte
	for _, name := range []string{FileName, FileName + "-wal"} {
		b, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: the directory of the test
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		all = append(all, b...)
	}
	return all
}

// trigram returns three rare characters that stand for n, up to 1000.
func trigram(n int) string {
	r := rune(n) //nolint:gosec // G115: at most 1000
	return string([]rune{0x13000 + r, 0x12000 + r, 0x12000 + r})
}

// trace is what the index must hold of trigram(n). The index leaves out what
// a term shares with the one before it; the first character differs for every
// n, so the other two are always written, and nothing else has them.
func trace(n int) string {
	return trigram(n)[4:]
}

type deleteFixture struct {
	t   *testing.T
	dir string
	s   *Store
	g   store.Group
	w   store.Window
}

func newDeleteFixture(t *testing.T) *deleteFixture {
	t.Helper()
	f := &deleteFixture{t: t, dir: t.TempDir()}
	f.s = openDir(t, f.dir)
	t.Cleanup(func() { _ = f.s.Close() })
	spec := storetest.Spec("/a")
	spec.Limit = store.MaxLimit
	var err error
	if f.g, err = f.s.CreateGroup(t.Context(), spec); err != nil {
		t.Fatal(err)
	}
	if f.w, err = f.s.StartGroup(t.Context(), f.g.ID); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *deleteFixture) write(reqs ...store.Request) []int64 {
	f.t.Helper()
	ids, err := f.s.WriteBatch(f.t.Context(), store.Batch{Requests: reqs})
	if err != nil {
		f.t.Fatal(err)
	}
	return ids
}

func (f *deleteFixture) index(entries ...store.IndexEntry) {
	f.t.Helper()
	if err := f.s.WriteIndex(f.t.Context(), 1, entries); err != nil {
		f.t.Fatal(err)
	}
}

func (f *deleteFixture) delete(ids ...int64) {
	f.t.Helper()
	if _, err := f.s.DeleteRequests(f.t.Context(), ids); err != nil {
		f.t.Fatal(err)
	}
}

// TestDeletedBytesLeaveTheFiles looks for what a request held in the files
// themselves: in its head, its body, its trailing bytes and the index of the
// search.
func TestDeletedBytesLeaveTheFiles(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other int // requests that stay
	}{{"others stay", 300}, {"nothing is left", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteFixture(t)
			for i := range tc.other {
				id := f.write(storetest.Req(f.w, time.Now(), i))[0]
				f.index(store.IndexEntry{RequestID: id, HeadText: fmt.Sprintf("get /r%d http/1.1", i), BodyText: strings.Repeat("filler ", 40)})
			}
			r := storetest.Req(f.w, time.Now(), 1)
			r.Head = []byte("GET /SECRET-IN-HEAD HTTP/1.1\r\n\r\n")
			r.Target = []byte("/SECRET-IN-TARGET")
			r.HeadSize = int64(len(r.Head))
			r.Body = append([]byte("SECRET-IN-BODY"), bytes.Repeat([]byte("SECRET-ON-PAGE "), 2000)...)
			r.BodySize, r.BodyStored = int64(len(r.Body)), int64(len(r.Body))
			r.Trailing = []byte("SECRET-TRAILING")
			r.TrailingSize = int64(len(r.Trailing))
			id := f.write(r)[0]
			f.index(store.IndexEntry{RequestID: id, HeadText: trigram(1), BodyText: trigram(2), DecodedText: trigram(3)})
			secrets := []string{
				"SECRET-IN-HEAD", "SECRET-IN-TARGET", "SECRET-IN-BODY", "SECRET-ON-PAGE", "SECRET-TRAILING",
				trace(1), trace(2), trace(3),
			}
			all := files(t, f.dir)
			for _, s := range secrets {
				if !bytes.Contains(all, []byte(s)) {
					t.Fatalf("%q is not in the files before the request is deleted; the test shows nothing", s)
				}
			}
			f.delete(id)
			storetest.PurgeAll(t, f.s)
			all = files(t, f.dir)
			for _, s := range secrets {
				if n := bytes.Count(all, []byte(s)); n > 0 {
					t.Errorf("%q is still in the files %d times", s, n)
				}
			}
		})
	}
}

// TestPurgeAgainstTheFile mixes writing, indexing, deleting, purging and
// opening the store again in random order. Whenever Purge says that nothing
// is left, the files must hold the text of exactly the requests that are.
func TestPurgeAgainstTheFile(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			rnd := rand.New(rand.NewPCG(seed, 7)) //nolint:gosec // G404: random order of a test
			f := newDeleteFixture(t)
			var (
				live  = map[int64]int{} // ID to the number of its text
				next  int
				done  int
				check = func() {
					done++
					all := files(t, f.dir)
					texts := map[int]bool{}
					for _, n := range live {
						texts[n] = true
					}
					for n := range next {
						if got := bytes.Contains(all, []byte(trace(n))); got != texts[n] {
							t.Fatalf("text %d is in the files: %v, want %v", n, got, texts[n])
						}
					}
				}
			)
			for range 250 {
				switch k := rnd.IntN(20); {
				case k < 8 && next < 1000:
					// Text of very different sizes, so that merges take one
					// step or many.
					var reqs []store.Request
					n := 1 + rnd.IntN(4)
					for range n {
						reqs = append(reqs, storetest.Req(f.w, time.Now(), next))
					}
					var entries []store.IndexEntry
					for _, id := range f.write(reqs...) {
						var filler strings.Builder
						for range rnd.IntN(1200) {
							filler.WriteByte(byte('!' + rnd.IntN(90))) //nolint:gosec // G115: at most 122
						}
						entries = append(entries, store.IndexEntry{RequestID: id, HeadText: trigram(next), BodyText: filler.String()})
						live[id] = next
						next++
					}
					f.index(entries...)
				case k < 11 && len(live) > 0:
					ids := make([]int64, 0, len(live))
					for id := range live {
						ids = append(ids, id)
					}
					slices.Sort(ids)
					rnd.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
					ids = ids[:1+rnd.IntN(min(len(ids), 1+rnd.IntN(30)))]
					f.delete(ids...)
					for _, id := range ids {
						delete(live, id)
					}
				case k < 19:
					state, err := f.s.Purge(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if state == store.PurgeDone {
						check()
					}
				case rnd.IntN(4) == 0:
					// A restart in the middle of a purge.
					if err := f.s.Close(); err != nil {
						t.Fatal(err)
					}
					f.s = openDir(t, f.dir)
				}
			}
			storetest.PurgeAll(t, f.s)
			check()
			if done < 2 {
				t.Errorf("Purge came to an end %d times; the test shows little", done)
			}
		})
	}
}

// TestDeleteLeavesNoRow deletes everything and looks at every table the
// schema has, so that one added later cannot be forgotten.
func TestDeleteLeavesNoRow(t *testing.T) {
	// What does not belong to a request.
	stays := []string{"groups", "capture_windows", "drop_counters", "settings", "schema_migrations", "sqlite_sequence"}
	f := newDeleteFixture(t)
	r := storetest.Req(f.w, time.Now(), 1)
	r.Body, r.BodySize, r.BodyStored = []byte("body"), 4, 4
	ids := f.write(r, r)
	for _, id := range ids {
		f.index(store.IndexEntry{RequestID: id, Findings: []string{"xss"}, Anomalies: []string{"bare_lf"}, HeadText: "needle"})
	}
	tables := func() map[string]int {
		rows, err := f.s.r.QueryContext(t.Context(), "SELECT name FROM sqlite_schema WHERE type = 'table'")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close() //nolint:errcheck // rows.Err is checked below
		out := map[string]int{}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			out[name] = 0
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}()
	count := func(name string) (n int) {
		if err := f.s.r.QueryRowContext(t.Context(), `SELECT count(*) FROM "`+name+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name := range tables {
		tables[name] = count(name)
	}
	if tables["requests"] != 2 || tables["request_bodies"] != 2 || tables["request_index"] != 2 || tables["request_codes"] != 4 {
		t.Fatalf("rows before = %v", tables)
	}
	f.delete(ids...)
	storetest.PurgeAll(t, f.s)
	for name, before := range tables {
		switch {
		case slices.Contains(stays, name):
			if got := count(name); got != before {
				t.Errorf("%s has %d rows, had %d", name, got, before)
			}
		case strings.HasPrefix(name, "request_text"):
			// The tables of FTS5 keep a frame of their own; the bytes are
			// checked in the file.
		default:
			if got := count(name); got != 0 {
				t.Errorf("%s still has %d rows", name, got)
			}
		}
	}
}

// TestPurgeDoesNotWaitForReaders: the writer would wait with it.
func TestPurgeDoesNotWaitForReaders(t *testing.T) {
	f := newDeleteFixture(t)
	id := f.write(storetest.Req(f.w, time.Now(), 1))[0]
	// A reader keeps its view of the database until it ends.
	tx, err := f.s.r.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback() //nolint:errcheck // ended below
	var n int
	if err := tx.QueryRowContext(t.Context(), "SELECT count(*) FROM requests").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	f.delete(id)
	start := time.Now()
	state, err := f.s.Purge(t.Context())
	if err != nil || state != store.PurgeBlocked {
		t.Fatalf("Purge with a reader = %v, %v, want blocked", state, err)
	}
	if d := time.Since(start); d >= busyTimeout {
		t.Errorf("Purge waited %s for a reader", d)
	}
	var timeout int64
	if err := f.s.w.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&timeout); err != nil || timeout != busyTimeout.Milliseconds() {
		t.Errorf("busy timeout of the writer = %d, %v", timeout, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if state, err := f.s.Purge(t.Context()); err != nil || state != store.PurgeDone {
		t.Errorf("Purge after the reader ended = %v, %v", state, err)
	}
}

// TestDeleteStepsAreBounded: one transaction holds few rows and few bytes,
// but always at least one request.
func TestDeleteStepsAreBounded(t *testing.T) {
	f := newDeleteFixture(t)
	large := func(size int) store.Request {
		r := storetest.Req(f.w, time.Now(), 1)
		r.Body = make([]byte, size)
		r.BodySize, r.BodyStored = int64(size), int64(size)
		return r
	}
	f.write(large(deleteStepBytes+1), large(deleteStepBytes/2), large(deleteStepBytes/2), large(1))
	small := make([]store.Request, deleteStepRequests+1)
	for i := range small {
		small[i] = storetest.Req(f.w, time.Now(), i)
	}
	f.write(small...)
	var got []int
	for {
		tx, err := f.s.w.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ids, err := deleteStep(t.Context(), tx, "group_id = ?", f.g.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if _, err := tx.ExecContext(t.Context(), "DELETE FROM requests WHERE id = ?", id); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if len(ids) == 0 {
			break
		}
		got = append(got, len(ids))
	}
	if want := []int{1, 2, deleteStepRequests, 2}; !slices.Equal(got, want) {
		t.Errorf("requests per transaction = %v, want %v", got, want)
	}
}

// TestEmptyGroupEndsUnderLoad: requests that arrive while a group is emptied
// stay, so that a busy sender cannot keep the deletion going. Here, another
// one arrives for each that goes.
func TestEmptyGroupEndsUnderLoad(t *testing.T) {
	f := newDeleteFixture(t)
	f.write(storetest.Req(f.w, time.Now(), 1), storetest.Req(f.w, time.Now(), 2))
	if _, err := f.s.w.ExecContext(t.Context(), `CREATE TRIGGER arrive AFTER DELETE ON requests BEGIN
		INSERT INTO requests (group_id, window_id, received_at, peer_addr, head, head_size, body_size, body_size_exact, body_stored)
		VALUES (old.group_id, old.window_id, old.received_at, old.peer_addr, old.head, old.head_size, 0, 1, 0);
		END`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if n, err := f.s.EmptyGroup(ctx, f.g.ID); err != nil || n != 2 {
		t.Errorf("EmptyGroup = %d, %v, want the 2 it held", n, err)
	}
	if n, err := f.s.CountRequests(t.Context(), 0); err != nil || n != 2 {
		t.Errorf("%d requests left, %v, want the 2 that arrived", n, err)
	}
}

// TestDeleteReportsWhatIsGone: a deletion that fails on the way says how
// many requests it removed until then.
func TestDeleteReportsWhatIsGone(t *testing.T) {
	f := newDeleteFixture(t)
	reqs := make([]store.Request, deleteStepRequests+10)
	for i := range reqs {
		reqs[i] = storetest.Req(f.w, time.Now(), i)
	}
	ids := f.write(reqs...)
	// The last request cannot be deleted.
	if _, err := f.s.w.ExecContext(t.Context(), fmt.Sprintf(`CREATE TRIGGER refuse BEFORE DELETE ON requests WHEN old.id = %d
		BEGIN SELECT raise(ABORT, 'refused'); END`, ids[len(ids)-1])); err != nil {
		t.Fatal(err)
	}
	for what, del := range map[string]func(context.Context, int64) (int64, error){"EmptyGroup": f.s.EmptyGroup, "DeleteGroup": f.s.DeleteGroup} {
		n, err := del(t.Context(), f.g.ID)
		if err == nil {
			t.Fatalf("%s succeeded", what)
		}
		left, cerr := f.s.CountRequests(t.Context(), 0)
		if cerr != nil || n+left != int64(len(reqs)) {
			t.Errorf("%s removed %d, but %d are left of %d (%v)", what, n, left, len(reqs), cerr)
		}
		reqs = reqs[:left]
	}
	if groups, err := f.s.Groups(t.Context()); err != nil || len(groups) != 1 {
		t.Errorf("groups = %v, %v; the group must stay until it can go whole", groups, err)
	}
}
