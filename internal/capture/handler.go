// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package capture accepts requests on the listener that faces untrusted
// networks. It holds no code of the web UI, its API or the sign-in.
package capture

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// notFoundBody is the body of the one response for every request that is not
// recorded. It matches the default of net/http, so that it tells a sender
// nothing about Skopos.
const notFoundBody = "404 page not found\n"

// NotFound writes the identical response for every request that is not
// recorded: no group matched, the group is stopped or its limit is reached.
// It must not depend on anything in the request, so that a sender cannot
// learn the state of a group.
func NotFound(w http.ResponseWriter) {
	h := w.Header()
	for k := range h {
		delete(h, k)
	}
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Content-Length", strconv.Itoa(len(notFoundBody)))
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusNotFound)
	_, _ = w.Write([]byte(notFoundBody))
}

// Codes for requests that were recorded although Skopos could not read them
// whole. They are stored with the request; they never contain captured data.
const (
	// ErrHeadUnparsed: net/http accepted a head that the own parser did
	// not find the end of. The head holds everything read before the
	// body.
	ErrHeadUnparsed = "head_unparsed"
	// ErrParserPanic: the own parser failed. The request is matched by
	// what net/http read.
	ErrParserPanic = "parser_panic"
	// ErrChunked: the body broke the chunked framing.
	ErrChunked = "chunked_malformed"
	// ErrFramingMismatch: net/http and the own framing disagree about
	// where the body ends.
	ErrFramingMismatch = "framing_mismatch"
	// ErrBodyIncomplete: the body ended early: the client went away or
	// the read timeout passed.
	ErrBodyIncomplete = "body_incomplete"
	// ErrBodyRejected: net/http refused the framing of the body, which
	// the own framing accepted, such as a chunk line ending in LF alone.
	ErrBodyRejected = "body_rejected"
)

// handler records requests of running groups and answers them; every other
// request gets the identical 404.
type handler struct {
	router  *group.Router
	rec     *Recorder
	usage   *Usage
	drops   *Drops
	maxBody int64
	maxRead int64
	now     func() time.Time
}

// ServeHTTP decides about the request before it reads the body, so that a
// request that is not recorded costs no more than its head. The order of
// the checks makes every request that is not recorded take the same path to
// the same 404.
func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c := connFrom(r.Context())
	if c == nil {
		// Only a server that was not built by NewServer gets here.
		NotFound(w)
		return
	}
	c.markHandled()

	head, code := parseHead(c.head())
	target, host := head.Target, hostHeader(&head)
	if code == ErrParserPanic {
		target, host = []byte(r.RequestURI), []byte(r.Host)
	}
	d := h.router.Route(target, host)
	if !d.Recorded() {
		h.drops.Add(d.Drop, d.Group)
		NotFound(w)
		return
	}

	headEnd := head.End
	if headEnd == 0 {
		headEnd = len(c.head())
		if code == "" {
			code = ErrHeadUnparsed
		}
	}
	// Room in the store and the queue is reserved for the largest the
	// request can become, before the body is read: a request turned away
	// here has read nothing more than one that matched no group, and has
	// had no "100 Continue".
	reserved := int64(headEnd) + h.bodyBound(r) + store.MaxTrailingBytes
	if !h.usage.Reserve(reserved) {
		h.turnAway(w, &d, store.DropStorageFull)
		return
	}
	if !h.rec.Reserve(reserved) {
		h.usage.Cancel(reserved)
		h.turnAway(w, &d, store.DropQueueFull)
		return
	}

	c.startBody(headEnd, framerFor(r), h.bodyBound(r))
	limitHit, readErr := drain(r.Body, h.maxRead)
	rec := c.finish()

	req := newRequest(rec, &d, code)
	req.PeerAddr = r.RemoteAddr
	if req.ReceivedAt.IsZero() {
		req.ReceivedAt = h.now()
	}
	req.ParseError = bodyError(code, rec, limitHit, readErr)

	size := int64(len(req.Head) + len(req.Body) + len(req.Trailing))
	h.usage.Cancel(reserved - size)
	h.rec.Commit(req, reserved, size)
	d.Responder.Respond(w, r)
}

// newRequest builds the record of a request from what its connection
// recorded, so that a queued request holds the bytes it is counted with and
// no more. The head is copied out of the connection's head buffer, which is
// larger; the request line and the Host field are read again from the copy,
// so that they share its memory. Body and trailing bytes are handed over
// without spare capacity: after finish, the connection no longer writes to
// them.
func newRequest(rec recording, d *group.Decision, code string) store.Request {
	head := bytes.Clone(rec.head)
	parsed, _ := parseHead(head)
	host := hostHeader(&parsed)
	path := bytes.Clone(d.Path)
	if code != ErrParserPanic {
		// The same function the router used, on the same bytes.
		path, _ = group.ParseTarget(parsed.Target, host)
	}
	return store.Request{
		RequestSummary: store.RequestSummary{
			GroupID: d.Group, WindowID: d.Window, ReceivedAt: rec.first,
			Proto: parsed.Proto, Method: parsed.Method, Target: parsed.Target, Path: path, Host: host,
			HeadSize: int64(len(rec.head)), BodySize: rec.bodySize, BodySizeExact: rec.bodyDone,
			TrailingSize: rec.trailingSize, ResponseStatus: d.Responder.Status(),
		},
		Head:     head,
		Body:     fit(rec.body),
		Trailing: fit(rec.trailing),
	}
}

// fit returns b without spare capacity, never nil. A buffer that grew while
// bytes arrived has room beyond its length, which the queue would hold but
// not count.
func fit(b []byte) []byte {
	if b != nil && cap(b) == len(b) {
		return b
	}
	return append(make([]byte, 0, len(b)), b...)
}

// bodyBound is the most body bytes a request can have stored.
func (h *handler) bodyBound(r *http.Request) int64 {
	if len(r.TransferEncoding) == 0 && r.ContentLength >= 0 {
		return min(r.ContentLength, h.maxBody)
	}
	return h.maxBody
}

// turnAway answers a request that had a place in a capture window but
// cannot be stored, gives the place back and counts it.
func (h *handler) turnAway(w http.ResponseWriter, d *group.Decision, reason store.DropReason) {
	d.Release()
	h.drops.Add(reason, d.Group)
	NotFound(w)
}

// parseFunc is the own parser; tests replace it to check the guard below.
var parseFunc = rawhttp.ParseHead

// parseHead runs the own parser and turns a panic into a code, so that a
// bug in the parser costs the details of one request, not the process.
func parseHead(b []byte) (h rawhttp.Head, code string) {
	defer func() {
		if recover() != nil {
			h, code = rawhttp.Head{}, ErrParserPanic
		}
	}()
	return parseFunc(b), ""
}

// hostHeader returns the first Host field, nil if there is none.
func hostHeader(h *rawhttp.Head) []byte {
	v, _ := h.Get("Host")
	return v
}

// framerFor frames the body the way net/http reads it: net/http accepts no
// transfer coding but chunked, and lets it override Content-Length.
func framerFor(r *http.Request) framer {
	if len(r.TransferEncoding) > 0 {
		return &rawhttp.ChunkScanner{}
	}
	return &lengthFramer{remain: max(r.ContentLength, 0)}
}

// drain reads the body through net/http up to limit decoded bytes, so that
// the connection sees its bytes on the wire. It reports whether more was
// left at the limit.
func drain(body io.Reader, limit int64) (limitHit bool, err error) {
	_, err = io.CopyN(io.Discard, body, limit)
	switch {
	case errors.Is(err, io.EOF):
		return false, nil
	case err != nil:
		return false, err
	}
	var one [1]byte
	n, err := body.Read(one[:])
	if n > 0 {
		return true, nil
	}
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	return false, err
}

// bodyError returns the code to store with the request: a problem with the
// head first, then with the framing, then with reading.
func bodyError(code string, rec recording, limitHit bool, readErr error) string {
	switch {
	case code != "":
		return code
	case rec.framingErr != nil:
		return ErrChunked
	case limitHit:
		// Reading stopped on purpose; the size says "at least".
		return ""
	case readErr != nil && cutShort(readErr):
		return ErrBodyIncomplete
	case readErr != nil:
		return ErrBodyRejected
	case !rec.bodyDone:
		return ErrFramingMismatch
	default:
		return ""
	}
}

// cutShort reports whether a read failed because the connection ended or
// timed out, rather than because of the bytes that arrived.
func cutShort(err error) bool {
	var ne net.Error
	return errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.As(err, &ne)
}
