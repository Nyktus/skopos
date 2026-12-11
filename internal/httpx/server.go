// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package httpx builds the HTTP servers of Skopos with limits on every input.
package httpx

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Limits bounds what one client can make a server read or wait for. Every
// field must be set; a zero value would switch the limit off.
type Limits struct {
	MaxHeaderBytes    int
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
}

// NewServer returns a server for handler with the given limits. Errors of the
// server itself, such as a failed handshake or an aborted connection, go to
// logger at warn level, quoted, because they can contain bytes that a client
// sent.
func NewServer(handler http.Handler, limits Limits, logger *slog.Logger, name string) *http.Server {
	if limits.MaxHeaderBytes <= 0 || limits.ReadHeaderTimeout <= 0 || limits.ReadTimeout <= 0 ||
		limits.WriteTimeout <= 0 || limits.IdleTimeout <= 0 {
		panic("httpx: every limit must be set")
	}
	return &http.Server{
		Handler:           handler,
		MaxHeaderBytes:    limits.MaxHeaderBytes,
		ReadHeaderTimeout: limits.ReadHeaderTimeout,
		ReadTimeout:       limits.ReadTimeout,
		WriteTimeout:      limits.WriteTimeout,
		IdleTimeout:       limits.IdleTimeout,
		// net/http answers "OPTIONS *" on its own with 200 unless this is
		// set. Every request must reach the handler, which decides the
		// response.
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     slog.NewLogLogger(quoteHandler{next: logger.Handler(), listener: name}, slog.LevelWarn),
	}
}

// quoteHandler turns a line from the standard logger of net/http into a
// record with a fixed message and the line as a quoted attribute, so that
// control characters and terminal escape sequences from clients cannot reach
// an operator's terminal.
type quoteHandler struct {
	next     slog.Handler
	listener string
}

func (h quoteHandler) Enabled(ctx context.Context, l slog.Level) bool {
	return h.next.Enabled(ctx, l)
}

func (h quoteHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, "http server error", r.PC)
	out.AddAttrs(
		slog.String("listener", h.listener),
		slog.String("detail", strconv.Quote(strings.TrimSuffix(r.Message, "\n"))),
	)
	return h.next.Handle(ctx, out)
}

func (h quoteHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return quoteHandler{next: h.next.WithAttrs(as), listener: h.listener}
}

func (h quoteHandler) WithGroup(name string) slog.Handler {
	return quoteHandler{next: h.next.WithGroup(name), listener: h.listener}
}
