// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package migrate

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

func files(names ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, n := range names {
		fsys["m/"+n] = &fstest.MapFile{Data: []byte("-- " + n + "\n")}
	}
	return fsys
}

func TestLoad(t *testing.T) {
	ms, err := Load(files("0001_initial.sql", "0002_more.sql"), "m")
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 2 || ms[0].Version != 1 || ms[0].Name != "initial" || ms[1].Version != 2 {
		t.Fatalf("Load = %+v", ms)
	}
	if string(ms[1].Checksum) != string(Checksum([]byte("-- 0002_more.sql\n"))) {
		t.Error("checksum does not cover the content")
	}
}

func TestLoadRejects(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"empty":         {"m": &fstest.MapFile{Mode: fs.ModeDir}},
		"gap":           files("0001_a.sql", "0003_c.sql"),
		"not from one":  files("0002_b.sql"),
		"zero":          files("0000_a.sql"),
		"short version": files("001_a.sql"),
		"no name":       files("0001_.sql"),
		"no underscore": files("0001.sql"),
		"other file":    files("0001_a.sql", "0002_b.txt"),
		"letters":       files("000a_a.sql"),
	} {
		t.Run(name, func(t *testing.T) {
			if ms, err := Load(fsys, "m"); err == nil {
				t.Fatalf("Load = %+v, want an error", ms)
			}
		})
	}
}

func TestChecksumIgnoresLineEndings(t *testing.T) {
	if string(Checksum([]byte("a\r\nb\r\n"))) != string(Checksum([]byte("a\nb\n"))) {
		t.Error("CRLF and LF differ")
	}
	if string(Checksum([]byte("a\nb\n"))) == string(Checksum([]byte("a\nc\n"))) {
		t.Error("different content has the same checksum")
	}
}

func TestPending(t *testing.T) {
	all, err := Load(files("0001_a.sql", "0002_b.sql", "0003_c.sql"), "m")
	if err != nil {
		t.Fatal(err)
	}
	applied := func(versions ...int) []Applied {
		var as []Applied
		for _, v := range versions {
			as = append(as, Applied{Version: v, Checksum: all[v-1].Checksum})
		}
		return as
	}

	for name, tc := range map[string]struct {
		applied []Applied
		want    int
	}{
		"fresh":   {nil, 3},
		"partial": {applied(1), 2},
		"current": {applied(1, 2, 3), 0},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := Pending(all, tc.applied)
			if err != nil {
				t.Fatal(err)
			}
			if len(p) != tc.want || len(p) > 0 && p[0].Version != 4-tc.want {
				t.Fatalf("Pending = %+v, want the last %d", p, tc.want)
			}
		})
	}

	changed := applied(1, 2)
	changed[1].Checksum = Checksum([]byte("something else"))
	for name, tc := range map[string]struct {
		applied []Applied
		want    error
		text    string
	}{
		"changed":   {changed, ErrChanged, "0002 (b)"},
		"newer":     {append(applied(1, 2, 3), Applied{Version: 4}), ErrNewer, "version 4"},
		"gap":       {applied(1, 3), ErrGap, ""},
		"duplicate": {append(applied(1), applied(1)...), ErrGap, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Pending(all, tc.applied)
			if !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("Pending = %v, want %v containing %q", err, tc.want, tc.text)
			}
		})
	}
}
