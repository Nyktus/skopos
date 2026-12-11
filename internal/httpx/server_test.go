// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package httpx

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"
)

var testLimits = Limits{
	MaxHeaderBytes:    4096,
	ReadHeaderTimeout: time.Second,
	ReadTimeout:       2 * time.Second,
	WriteTimeout:      3 * time.Second,
	IdleTimeout:       4 * time.Second,
}

func TestNewServerSetsLimits(t *testing.T) {
	s := NewServer(http.NotFoundHandler(), testLimits, slog.New(slog.DiscardHandler), "capture")
	if s.MaxHeaderBytes != 4096 || s.ReadHeaderTimeout != time.Second || s.ReadTimeout != 2*time.Second ||
		s.WriteTimeout != 3*time.Second || s.IdleTimeout != 4*time.Second {
		t.Errorf("limits not applied: %+v", s)
	}
	if !s.DisableGeneralOptionsHandler {
		t.Error("net/http would answer OPTIONS * on its own")
	}
	if s.ErrorLog == nil {
		t.Error("no error log")
	}
}

func TestNewServerRefusesMissingLimits(t *testing.T) {
	for _, mutate := range []func(*Limits){
		func(l *Limits) { l.MaxHeaderBytes = 0 },
		func(l *Limits) { l.ReadHeaderTimeout = 0 },
		func(l *Limits) { l.ReadTimeout = 0 },
		func(l *Limits) { l.WriteTimeout = 0 },
		func(l *Limits) { l.IdleTimeout = -1 },
	} {
		l := testLimits
		mutate(&l)
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("no panic for %+v", l)
				}
			}()
			NewServer(http.NotFoundHandler(), l, slog.New(slog.DiscardHandler), "x")
		}()
	}
}

func TestErrorLogQuotesClientBytes(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	s := NewServer(http.NotFoundHandler(), testLimits, logger, "capture")
	s.ErrorLog.Printf("http: TLS handshake error from 192.0.2.1:1: \x1b]0;pwned\x07 tls: bad record\n")

	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log line %q: %v", buf.String(), err)
	}
	if rec["msg"] != "http server error" || rec["level"] != "WARN" || rec["listener"] != "capture" {
		t.Errorf("record = %v", rec)
	}
	detail, _ := rec["detail"].(string)
	want := `"http: TLS handshake error from 192.0.2.1:1: \x1b]0;pwned\a tls: bad record"`
	if detail != want {
		t.Errorf("detail = %q, want %q", detail, want)
	}
	if strings.ContainsAny(buf.String(), "\x1b\x07") {
		t.Errorf("raw control characters in the log: %q", buf.String())
	}
}
