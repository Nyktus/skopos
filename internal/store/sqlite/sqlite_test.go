// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"bytes"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Nyktus/skopos/internal/store"
	"github.com/Nyktus/skopos/internal/store/migrate"
	"github.com/Nyktus/skopos/internal/store/storetest"
)

func TestConformance(t *testing.T) {
	storetest.Run(t, func(t *testing.T, now func() time.Time) store.Store {
		t.Helper()
		s, err := Open(t.Context(), Options{Dir: t.TempDir(), Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return s
	})
}

func openDir(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(t.Context(), Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestMigrateFreshAndReopen(t *testing.T) {
	dir := t.TempDir()
	s := openDir(t, dir)
	g, err := s.CreateGroup(t.Context(), storetest.Spec("/a"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = openDir(t, dir)
	defer s.Close() //nolint:errcheck // test cleanup
	var n int
	if err := s.r.QueryRowContext(t.Context(), "SELECT count(*) FROM schema_migrations").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("%d migrations recorded after reopening, want 1", n)
	}
	gs, err := s.Groups(t.Context())
	if err != nil || len(gs) != 1 || gs[0].ID != g.ID {
		t.Errorf("groups after reopening = %+v, %v", gs, err)
	}
}

// tamper changes the recorded migrations of the database in dir.
func tamper(t *testing.T, dir, stmt string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close() //nolint:errcheck // test cleanup
	if _, err := db.ExecContext(t.Context(), stmt); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesForeignSchema(t *testing.T) {
	for name, tc := range map[string]struct {
		stmt string
		want error
	}{
		"changed migration": {"UPDATE schema_migrations SET checksum = x'00' WHERE version = 1", migrate.ErrChanged},
		"newer schema":      {"INSERT INTO schema_migrations VALUES (2, x'00', 0)", migrate.ErrNewer},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := openDir(t, dir).Close(); err != nil {
				t.Fatal(err)
			}
			tamper(t, dir, tc.stmt)
			s, err := Open(t.Context(), Options{Dir: dir})
			if err == nil {
				_ = s.Close()
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("Open = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestPermissions checks that the database, its write-ahead log and its
// index are readable by the owner only, whatever the umask.
func TestPermissions(t *testing.T) {
	old := syscall.Umask(0)
	t.Cleanup(func() { syscall.Umask(old) })

	dir := filepath.Join(t.TempDir(), "data", "nested")
	s := openDir(t, dir)
	defer s.Close() //nolint:errcheck // test cleanup
	if _, err := s.CreateGroup(t.Context(), storetest.Spec("/a")); err != nil {
		t.Fatal(err)
	}
	// A read keeps the write-ahead log and its index open.
	if _, err := s.Groups(t.Context()); err != nil {
		t.Fatal(err)
	}

	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm != 0o700 {
		t.Errorf("data directory mode %v, want 0700", perm)
	}
	for _, name := range []string{FileName, FileName + "-wal", FileName + "-shm"} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s mode %v, want 0600", name, perm)
		}
	}
}

func TestWarnsAboutOpenDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // G302: the test needs a directory others can read
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s, err := Open(t.Context(), Options{Dir: dir, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	if !strings.Contains(logs.String(), "data directory is accessible to other users") {
		t.Errorf("no warning in %q", logs.String())
	}
	// The directory may be a mount point; Skopos leaves it alone.
	if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("directory changed: %v, %v", fi.Mode(), err)
	}
}

func TestConnectionSettings(t *testing.T) {
	s := openDir(t, t.TempDir())
	defer s.Close() //nolint:errcheck // test cleanup
	for _, db := range []struct {
		name string
		db   *sql.DB
		want map[string]string
	}{
		{"writer", s.w, map[string]string{
			"journal_mode": "wal", "foreign_keys": "1", "synchronous": "1", "temp_store": "2",
			"trusted_schema": "0", "busy_timeout": "5000", "query_only": "0", "secure_delete": "1",
		}},
		{"reader", s.r, map[string]string{
			"journal_mode": "wal", "foreign_keys": "1", "synchronous": "1", "temp_store": "2",
			"trusted_schema": "0", "busy_timeout": "5000", "query_only": "1",
		}},
	} {
		for pragma, want := range db.want {
			var got string
			if err := db.db.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil {
				t.Fatalf("%s: PRAGMA %s: %v", db.name, pragma, err)
			}
			if got != want {
				t.Errorf("%s: %s = %s, want %s", db.name, pragma, got, want)
			}
		}
	}
	if _, err := s.r.ExecContext(t.Context(), "DELETE FROM groups"); err == nil {
		t.Error("the reader pool can write")
	}
	// With its default, FTS5 merges inside the transaction that deletes.
	var deletemerge int
	if err := s.r.QueryRowContext(t.Context(), "SELECT v FROM request_text_config WHERE k = 'deletemerge'").Scan(&deletemerge); err != nil || deletemerge != 0 {
		t.Errorf("deletemerge = %d, %v, want 0", deletemerge, err)
	}
}

// TestDirectoryNames checks that characters with a meaning in a URI stay
// part of the path and cannot add parameters.
func TestDirectoryNames(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a?_query_only=0&mode=ro#x %41")
	s := openDir(t, dir)
	defer s.Close() //nolint:errcheck // test cleanup
	if _, err := s.CreateGroup(t.Context(), storetest.Spec("/a")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Errorf("database not in the named directory: %v", err)
	}
}

func TestRejectsBadDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	notDB := t.TempDir()
	if err := os.WriteFile(filepath.Join(notDB, FileName), []byte("not a database, but long enough to look like one"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"relative":       "data",
		"a file":         file,
		"not a database": notDB,
	} {
		t.Run(name, func(t *testing.T) {
			s, err := Open(t.Context(), Options{Dir: dir})
			if err == nil {
				_ = s.Close()
				t.Fatal("Open succeeded")
			}
		})
	}
}

func TestCheckJournalMode(t *testing.T) {
	if err := checkJournalMode("wal"); err != nil {
		t.Errorf("wal: %v", err)
	}
	for _, mode := range []string{"delete", "truncate", "memory", "off", ""} {
		if checkJournalMode(mode) == nil {
			t.Errorf("%q accepted", mode)
		}
	}
}

// TestCheckRequest covers the checks before a batch is written. The schema
// has its own checks for some of them; each layer is tested on its own.
func TestCheckRequest(t *testing.T) {
	w := store.Window{ID: 1, GroupID: 1}
	at := time.Unix(1, 0)
	if err := checkRequest(new(storetest.Req(w, at, 1))); err != nil {
		t.Fatalf("valid request: %v", err)
	}
	for name, mutate := range map[string]func(*store.Request){
		"no group":                  func(r *store.Request) { r.GroupID = 0 },
		"no window":                 func(r *store.Request) { r.WindowID = 0 },
		"no time":                   func(r *store.Request) { r.ReceivedAt = time.Time{} },
		"no peer":                   func(r *store.Request) { r.PeerAddr = "" },
		"peer not UTF-8":            func(r *store.Request) { r.PeerAddr = "\xff" },
		"peer with NUL":             func(r *store.Request) { r.PeerAddr = "a\x00" },
		"peer too long":             func(r *store.Request) { r.PeerAddr = strings.Repeat("a", 129) },
		"parse error not UTF-8":     func(r *store.Request) { r.ParseError = "\xff" },
		"head larger than its size": func(r *store.Request) { r.HeadSize = int64(len(r.Head)) - 1 },
		"body larger than its size": func(r *store.Request) { r.Body = []byte("abc"); r.BodySize = 2 },
		"long parse error":          func(r *store.Request) { r.ParseError = strings.Repeat("x", 65) },
		"status 99":                 func(r *store.Request) { r.ResponseStatus = 99 },
		"status 600":                func(r *store.Request) { r.ResponseStatus = 600 },
		"trailing over its size":    func(r *store.Request) { r.Trailing = []byte("ab"); r.TrailingSize = 1 },
		"trailing too long": func(r *store.Request) {
			r.Trailing = make([]byte, store.MaxTrailingBytes+1)
			r.TrailingSize = int64(len(r.Trailing))
		},
		"client not canonical":  func(r *store.Request) { r.ClientAddr = "2001:DB8::1" },
		"proxy without client":  func(r *store.Request) { r.Proxy = &store.Proxy{Header: "forwarded"} },
		"proxy with bad header": func(r *store.Request) { r.ClientAddr = "192.0.2.1"; r.Proxy = &store.Proxy{Header: "X"} },
	} {
		r := storetest.Req(w, at, 1)
		mutate(&r)
		if err := checkRequest(&r); !errors.Is(err, store.ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
}

// TestCheckDrop covers the checks in Go on their own; the schema has the
// same rules as a second line, tested in TestSchemaConstraints.
func TestCheckDrop(t *testing.T) {
	at := time.Unix(1, 0)
	for reason, rule := range map[store.DropReason]string{
		store.DropGroupStopped:    "required",
		store.DropLimitReached:    "required",
		store.DropQueueFull:       "optional",
		store.DropStorageFull:     "optional",
		store.DropNoGroup:         "never",
		store.DropConnectionLimit: "never",
		store.DropMalformed:       "never",
		store.DropIncomplete:      "never",
		store.DropStoreError:      "required",
	} {
		withGroup := checkDrop(store.Drop{Reason: reason, GroupID: 1, Count: 1, At: at})
		without := checkDrop(store.Drop{Reason: reason, Count: 1, At: at})
		if (withGroup == nil) != (rule != "never") || (without == nil) != (rule != "required") {
			t.Errorf("%s: with group %v, without %v; group %s", reason, withGroup, without, rule)
		}
	}
	if err := checkDrop(store.Drop{Reason: "other", Count: 1, At: at}); !errors.Is(err, store.ErrInvalid) {
		t.Errorf("unknown reason: %v", err)
	}
}

// TestSchemaConstraints writes past the store's own checks, so that the
// constraints of the schema are tested on their own.
func TestSchemaConstraints(t *testing.T) {
	s := openDir(t, t.TempDir())
	defer s.Close() //nolint:errcheck // test cleanup
	ctx := t.Context()
	g, err := s.CreateGroup(ctx, storetest.Spec("/a"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.StartGroup(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var rid int64
	if err := s.w.QueryRowContext(ctx, `INSERT INTO requests (group_id, window_id, received_at, peer_addr, head,
		head_size, body_size, body_size_exact, body_stored) VALUES (?, ?, 1, 'p', x'00', 1, 0, 1, 0) RETURNING id`,
		g.ID, w.ID).Scan(&rid); err != nil {
		t.Fatal(err)
	}
	insertRequest := `INSERT INTO requests (group_id, window_id, received_at, peer_addr, head, head_size,
		body_size, body_size_exact, body_stored, parse_error, response_status) VALUES (?, ?, 1, 'p', ?, ?, ?, 1, ?, ?, ?)`
	const fp = "t13d1516h2_8daaf6152771_e5627efa2ab1"
	setJA4 := `UPDATE requests SET tls_version = 772, tls_cipher = 4865, tls_ja4 = ?, tls_cipher_suites = ?,
		tls_extensions = ?, tls_signature_schemes = ? WHERE id = ?`
	setJA4Plain := `UPDATE requests SET tls_ja4 = ?, tls_cipher_suites = ?, tls_extensions = ?, tls_signature_schemes = ?
		WHERE id = ?`
	list := []byte{0x13, 0x01}
	setProxy := `UPDATE requests SET client_addr = ?, proxy_header = ?, proxy_problem = ?, proxy_proto = ?, proxy_host = ?
		WHERE id = ?`
	for name, tc := range map[string]struct {
		stmt string
		args []any
	}{
		"captured over limit":          {"UPDATE capture_windows SET captured = capture_limit + 1 WHERE id = ?", []any{w.ID}},
		"negative captured":            {"UPDATE capture_windows SET captured = -1 WHERE id = ?", []any{w.ID}},
		"second open window":           {"INSERT INTO capture_windows (group_id, started_at, capture_limit) VALUES (?, 1, 5)", []any{g.ID}},
		"reason without stop":          {"UPDATE capture_windows SET stop_reason = 'manual' WHERE id = ?", []any{w.ID}},
		"stop without reason":          {"UPDATE capture_windows SET stopped_at = 1 WHERE id = ?", []any{w.ID}},
		"stop reason not a code":       {"UPDATE capture_windows SET stopped_at = 1, stop_reason = 'by hand' WHERE id = ?", []any{w.ID}},
		"window limit 0":               {"INSERT INTO capture_windows (group_id, started_at, stopped_at, stop_reason, capture_limit) VALUES (?, 1, 2, 'manual', 0)", []any{g.ID}},
		"group limit 0":                {"UPDATE groups SET capture_limit = 0", nil},
		"group limit over max":         {"UPDATE groups SET capture_limit = 10001", nil},
		"negative position":            {"UPDATE groups SET position = -1", nil},
		"empty prefix":                 {"UPDATE groups SET path_prefix = ''", nil},
		"status 199":                   {"UPDATE groups SET response_status = 199", nil},
		"responder not a code":         {"UPDATE groups SET responder = 'Static'", nil},
		"empty responder":              {"UPDATE groups SET responder = ''", nil},
		"response body too large":      {"UPDATE groups SET response_body = zeroblob(65537)", nil},
		"text in a blob column":        {"UPDATE groups SET response_body = 'text'", nil},
		"head larger than size":        {insertRequest, []any{g.ID, w.ID, []byte("abc"), 2, 0, 0, nil, nil}},
		"stored more than size":        {insertRequest, []any{g.ID, w.ID, []byte("a"), 1, 1, 2, nil, nil}},
		"empty parse error":            {insertRequest, []any{g.ID, w.ID, []byte("a"), 1, 0, 0, "", nil}},
		"response status 99":           {insertRequest, []any{g.ID, w.ID, []byte("a"), 1, 0, 0, nil, 99}},
		"window of other group":        {insertRequest, []any{g.ID + 1, w.ID, []byte("a"), 1, 0, 0, nil, nil}},
		"drop without group":           {"INSERT INTO drop_counters VALUES ('group_stopped', NULL, 1, 1)", nil},
		"no group with group":          {"INSERT INTO drop_counters VALUES ('no_group', ?, 1, 1)", []any{g.ID}},
		"drop count 0":                 {"INSERT INTO drop_counters VALUES ('no_group', NULL, 0, 1)", nil},
		"drop reason not a code":       {"INSERT INTO drop_counters VALUES ('no group', NULL, 1, 1)", nil},
		"negative trailing size":       {"UPDATE requests SET trailing_size = -1 WHERE id = ?", []any{rid}},
		"trailing too long":            {"INSERT INTO request_bodies VALUES (?, x'', zeroblob(4097))", []any{rid}},
		"connection with group":        {"INSERT INTO drop_counters VALUES ('connection_limit', ?, 1, 1)", []any{g.ID}},
		"malformed with group":         {"INSERT INTO drop_counters VALUES ('malformed', ?, 1, 1)", []any{g.ID}},
		"incomplete with group":        {"INSERT INTO drop_counters VALUES ('incomplete', ?, 1, 1)", []any{g.ID}},
		"store error no group":         {"INSERT INTO drop_counters VALUES ('store_error', NULL, 1, 1)", nil},
		"index version 0":              {"INSERT INTO request_index VALUES (?, 0)", []any{rid}},
		"index of no request":          {"INSERT INTO request_index VALUES (?, 1)", []any{rid + 100}},
		"code without index":           {"INSERT INTO request_codes VALUES (?, 'finding', 'xss')", []any{rid + 100}},
		"code of unknown kind":         {"INSERT INTO request_codes VALUES (?, 'other', 'xss')", []any{rid}},
		"code with upper case":         {"INSERT INTO request_codes VALUES (?, 'finding', 'XSS')", []any{rid}},
		"code with a quote":            {"INSERT INTO request_codes VALUES (?, 'finding', 'a''b')", []any{rid}},
		"empty code":                   {"INSERT INTO request_codes VALUES (?, 'finding', '')", []any{rid}},
		"ja4 without TLS":              {setJA4Plain, []any{fp, list, list, list, rid}},
		"ja4 too short":                {setJA4, []any{fp[:35], list, list, list, rid}},
		"ja4 with a quote":             {setJA4, []any{fp[:35] + "'", list, list, list, rid}},
		"ja4 with NUL":                 {setJA4, []any{fp[:35] + "\x00", list, list, list, rid}},
		"ja4 as a blob":                {setJA4, []any{[]byte(fp), list, list, list, rid}},
		"ja4 without lists":            {setJA4, []any{fp, nil, nil, nil, rid}},
		"ja4 without one list":         {setJA4, []any{fp, list, list, nil, rid}},
		"lists without ja4":            {setJA4, []any{nil, list, list, list, rid}},
		"list of odd length":           {setJA4, []any{fp, []byte{1, 2, 3}, list, list, rid}},
		"ClientHello too large":        {setJA4, []any{fp, make([]byte, 65500), list, list, rid}},
		"ClientHello too large in sum": {setJA4, []any{fp, make([]byte, 32768), list, make([]byte, 32768), rid}},
		"client upper case":            {setProxy, []any{"2001:DB8::1", nil, nil, nil, nil, rid}},
		"client with zone":             {setProxy, []any{"fe80::1%eth0", nil, nil, nil, nil, rid}},
		"client too long":              {setProxy, []any{strings.Repeat("1", 40), nil, nil, nil, nil, rid}},
		"proxy header upper case":      {setProxy, []any{"192.0.2.1", "X-Forwarded-For", nil, nil, nil, rid}},
		"proxy header with space":      {setProxy, []any{"192.0.2.1", "x forwarded", nil, nil, nil, rid}},
		"proxy problem not a code":     {setProxy, []any{nil, "forwarded", "Spoofed", nil, nil, rid}},
		"problem and client":           {setProxy, []any{"192.0.2.1", "forwarded", "missing", nil, nil, rid}},
		"neither problem nor client":   {setProxy, []any{nil, "forwarded", nil, nil, nil, rid}},
		"proxy values without header":  {setProxy, []any{"192.0.2.1", nil, nil, "https", nil, rid}},
		"other proxy scheme":           {setProxy, []any{"192.0.2.1", "forwarded", nil, "ftp", nil, rid}},
		"proxy host with markup":       {setProxy, []any{"192.0.2.1", "forwarded", nil, nil, "<b>", rid}},
		"proxy host with a quote":      {setProxy, []any{"192.0.2.1", "forwarded", nil, nil, "a'b", rid}},
		"proxy host empty":             {setProxy, []any{"192.0.2.1", "forwarded", nil, nil, "", rid}},
		"proxy host too long":          {setProxy, []any{"192.0.2.1", "forwarded", nil, nil, strings.Repeat("a", 260), rid}},
		"second settings row":          {"INSERT INTO settings (id) VALUES (2)", nil},
		"settings ja4 2":               {"UPDATE settings SET ja4 = 2", nil},
	} {
		if _, err := s.w.ExecContext(ctx, tc.stmt, tc.args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := s.w.ExecContext(ctx, setJA4, fp, list, []byte{}, list, rid); err != nil {
		t.Errorf("valid fingerprint with an empty list: %v", err)
	}
	for _, args := range [][]any{
		{"2001:db8::1", "x-forwarded-for", nil, "https", "[2001:db8::1]:8443", rid},
		{nil, "forwarded", "too_many", nil, "shop.example_1.net", rid},
		{"192.0.2.1", nil, nil, nil, nil, rid},
	} {
		if _, err := s.w.ExecContext(ctx, setProxy, args...); err != nil {
			t.Errorf("valid proxy values %v: %v", args, err)
		}
	}
	if _, err := s.w.ExecContext(ctx, "INSERT INTO drop_counters VALUES ('no_group', NULL, 1, 1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.ExecContext(ctx, "INSERT INTO drop_counters VALUES ('no_group', NULL, 1, 1)"); err == nil {
		t.Error("second count for the same reason without group: accepted")
	}
	// A responder or a reason that a later version adds fits the schema
	// as it is, because a CHECK changes only with a new table.
	for _, c := range []struct {
		stmt string
		args []any
	}{
		{"UPDATE groups SET responder = 'openapi'", nil},
		{"INSERT INTO drop_counters VALUES ('head_incomplete', NULL, 1, 1)", nil},
		{"UPDATE capture_windows SET stopped_at = 1, stop_reason = 'expired' WHERE id = ?", []any{w.ID}},
		{setProxy, []any{nil, "forwarded", "spoofed", nil, nil, rid}},
	} {
		if _, err := s.w.ExecContext(ctx, c.stmt, c.args...); err != nil {
			t.Errorf("%s: %v", c.stmt, err)
		}
	}
}

// TestTextFollowsRequest checks the trigger that removes the search text of
// a request with it: the text table keeps no content of its own, so a stale
// entry would match without the request.
func TestTextFollowsRequest(t *testing.T) {
	s := openDir(t, t.TempDir())
	defer s.Close() //nolint:errcheck // test cleanup
	ctx := t.Context()
	g, err := s.CreateGroup(ctx, storetest.Spec("/a"))
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.StartGroup(ctx, g.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.WriteBatch(ctx, store.Batch{Requests: []store.Request{storetest.Req(w, time.Now(), 1), storetest.Req(w, time.Now(), 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.WriteIndex(ctx, 1, []store.IndexEntry{{RequestID: ids[0], HeadText: "needle"}, {RequestID: ids[1], BodyText: "needle"}}); err != nil {
		t.Fatal(err)
	}
	matches := func() int {
		var n int
		if err := s.r.QueryRowContext(ctx, `SELECT count(*) FROM request_text WHERE request_text MATCH '"needle"'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := matches(); n != 2 {
		t.Fatalf("text entries = %d, want 2", n)
	}
	// Writing the entry again replaces it instead of adding one.
	if err := s.WriteIndex(ctx, 2, []store.IndexEntry{{RequestID: ids[0], HeadText: "needle"}}); err != nil {
		t.Fatal(err)
	}
	if n := matches(); n != 2 {
		t.Errorf("text entries after a new version = %d, want 2", n)
	}
	if _, err := s.DeleteGroup(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	if n := matches(); n != 0 {
		t.Errorf("text entries after deleting the group = %d, want 0", n)
	}
}

// TestWarnsAboutOpenLog covers a write-ahead log that exists before the
// start, for example from a copy: SQLite keeps its mode.
func TestWarnsAboutOpenLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName+"-wal"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, FileName+"-wal"), 0o644); err != nil { //nolint:gosec // G302: the test needs a file others can read
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s, err := Open(t.Context(), Options{Dir: dir, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close() //nolint:errcheck // test cleanup
	if !strings.Contains(logs.String(), FileName+"-wal") {
		t.Errorf("no warning about the write-ahead log in %q", logs.String())
	}
}
