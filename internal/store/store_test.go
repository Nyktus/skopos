// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"errors"
	"strings"
	"testing"
)

// The checks in Go are a layer of their own; the schema checks again.
func TestIndexEntryCheck(t *testing.T) {
	if err := (&IndexEntry{RequestID: 1, Findings: []string{"xss", "a_1"}, HeadText: "ünï"}).Check(); err != nil {
		t.Errorf("valid entry: %v", err)
	}
	many := make([]string, MaxCodes+1)
	for i := range many {
		many[i] = "c"
	}
	for name, e := range map[string]IndexEntry{
		"no request":     {},
		"upper case":     {RequestID: 1, Findings: []string{"XSS"}},
		"quote":          {RequestID: 1, Anomalies: []string{"a'b"}},
		"space":          {RequestID: 1, Anomalies: []string{"a b"}},
		"empty":          {RequestID: 1, Findings: []string{""}},
		"long":           {RequestID: 1, Findings: []string{strings.Repeat("a", 65)}},
		"too many":       {RequestID: 1, Findings: many},
		"NUL":            {RequestID: 1, BodyText: "a\x00"},
		"invalid UTF-8":  {RequestID: 1, DecodedText: "\xff"},
		"text too large": {RequestID: 1, HeadText: strings.Repeat("a", MaxIndexTextBytes+1)},
	} {
		if err := e.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRequestFilterCheck(t *testing.T) {
	size := func(n int64) *int64 { return &n }
	for name, f := range map[string]RequestFilter{
		"plain":       {Limit: 1},
		"everything":  {Limit: 1, Search: "abc", Method: []byte("G\x00T"), MinBodySize: size(0), MaxBodySize: size(0), Finding: "xss", Anomaly: "bare_lf"},
		"unicode":     {Limit: 1, Search: "ünï"},
		"longest":     {Limit: 1, Search: strings.Repeat("a", MaxSearchBytes)},
		"max methods": {Limit: 1, Method: make([]byte, MaxListValueBytes)},
	} {
		if err := f.Check(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for name, f := range map[string]RequestFilter{
		"limit 0":        {},
		"limit too big":  {Limit: MaxListRequests + 1},
		"negative group": {Limit: 1, GroupID: -1},
		"short search":   {Limit: 1, Search: "ab"},
		"control":        {Limit: 1, Search: "ab\ncd"},
		"invalid UTF-8":  {Limit: 1, Search: "ab\xffcd"},
		"long search":    {Limit: 1, Search: strings.Repeat("a", MaxSearchBytes+1)},
		"long method":    {Limit: 1, Method: make([]byte, MaxListValueBytes+1)},
		"negative min":   {Limit: 1, MinBodySize: size(-1)},
		"negative max":   {Limit: 1, MaxBodySize: size(-1)},
		"bad finding":    {Limit: 1, Finding: "X"},
		"bad anomaly":    {Limit: 1, Anomaly: "a-b"},
	} {
		if err := f.Check(); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestValidCode(t *testing.T) {
	for _, c := range []string{"a", "xss", "sql_injection", "a1", strings.Repeat("z", 64)} {
		if !ValidCode(c) {
			t.Errorf("%q refused", c)
		}
	}
	for _, c := range []string{"", "A", "a-b", "a b", "é", "a\x00", strings.Repeat("z", 65), "%", "*"} {
		if ValidCode(c) {
			t.Errorf("%q accepted", c)
		}
	}
}

// TestProxyCheck covers the checks in Go on their own; the schema has the
// same rules as a second line, tested in package sqlite.
func TestProxyCheck(t *testing.T) {
	good := Proxy{Header: "x-forwarded-for", Proto: "https", Host: "[2001:db8::1]:8443"}
	if err := good.Check("192.0.2.1"); err != nil {
		t.Fatalf("valid report: %v", err)
	}
	if err := (&Proxy{Header: "forwarded", Problem: "too_many", Host: "shop.example_1.net"}).Check(""); err != nil {
		t.Fatalf("valid report without client: %v", err)
	}
	for name, tc := range map[string]struct {
		p      Proxy
		client string
	}{
		"empty header":       {Proxy{}, "192.0.2.1"},
		"header upper case":  {Proxy{Header: "X-Forwarded-For"}, "192.0.2.1"},
		"header with space":  {Proxy{Header: "x forwarded"}, "192.0.2.1"},
		"header separator":   {Proxy{Header: "x:forwarded"}, "192.0.2.1"},
		"header parenthesis": {Proxy{Header: "x(y"}, "192.0.2.1"},
		"header too long":    {Proxy{Header: strings.Repeat("x", 65)}, "192.0.2.1"},
		"header not ASCII":   {Proxy{Header: "x-forwarded-ä"}, "192.0.2.1"},
		"unknown problem":    {Proxy{Header: "forwarded", Problem: "spoofed"}, ""},
		"problem and client": {Proxy{Header: "forwarded", Problem: "missing"}, "192.0.2.1"},
		"neither":            {Proxy{Header: "forwarded"}, ""},
		"other scheme":       {Proxy{Header: "forwarded", Proto: "ftp"}, "192.0.2.1"},
		"host with markup":   {Proxy{Header: "forwarded", Host: "<b>"}, "192.0.2.1"},
		"host with space":    {Proxy{Header: "forwarded", Host: "a b"}, "192.0.2.1"},
		"host too long":      {Proxy{Header: "forwarded", Host: strings.Repeat("a", 260)}, "192.0.2.1"},
	} {
		if err := tc.p.Check(tc.client); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v, want ErrInvalid", name, err)
		}
	}
	for s, want := range map[string]bool{
		"192.0.2.1": true, "2001:db8::1": true, "2001:DB8::1": false, "::ffff:192.0.2.1": false,
		"fe80::1%eth0": false, "192.0.2.01": false, "": false, "example.com": false,
	} {
		if ValidClientAddr(s) != want {
			t.Errorf("ValidClientAddr(%q) = %v", s, !want)
		}
	}
}
