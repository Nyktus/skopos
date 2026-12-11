// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package group

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Koebes26/skopos/internal/store"
)

// Limits of a configured response.
const (
	MaxResponseHeaders   = 32
	MaxHeaderNameBytes   = 128
	MaxHeaderValueBytes  = 4 << 10
	MaxResponseBodyBytes = store.MaxResponseBodyBytes
	minStatus, maxStatus = 200, 599
)

// forbiddenHeaders are header fields that a group must not send. The
// hop-by-hop fields and Content-Length belong to the connection, which
// net/http manages; a configured value would contradict it and could split
// the response. The capture listener never asks a client for credentials,
// so WWW-Authenticate and Proxy-Authenticate are refused too.
var forbiddenHeaders = map[string]bool{
	"Connection":         true,
	"Keep-Alive":         true,
	"Proxy-Connection":   true,
	"Te":                 true,
	"Trailer":            true,
	"Transfer-Encoding":  true,
	"Upgrade":            true,
	"Content-Length":     true,
	"Www-Authenticate":   true,
	"Proxy-Authenticate": true,
}

// CheckResponse checks a configured response. Every error wraps
// store.ErrInvalid.
func CheckResponse(r store.Response) error {
	if r.Responder != store.ResponderStatic {
		return invalid("unknown responder %q", r.Responder)
	}
	if r.Status < minStatus || r.Status > maxStatus {
		return invalid("response status must be from %d to %d", minStatus, maxStatus)
	}
	if len(r.Body) > MaxResponseBodyBytes {
		return invalid("response body must not be longer than %d bytes", MaxResponseBodyBytes)
	}
	if !contentAllowed(r.Status) && len(r.Body) > 0 {
		return invalid("a response with status %d has no body", r.Status)
	}
	if len(r.Headers) > MaxResponseHeaders {
		return invalid("at most %d response headers", MaxResponseHeaders)
	}
	for _, h := range r.Headers {
		if err := checkHeader(h); err != nil {
			return err
		}
	}
	return nil
}

// contentAllowed reports whether a response with status may carry content
// (RFC 9110, section 15). net/http enforces this for 204 and 304 only and
// would send a body with 205. Without a configured length, net/http sends
// "Content-Length: 0" with a 205, which is what HTTP asks for.
func contentAllowed(status int) bool {
	return status != http.StatusNoContent && status != http.StatusResetContent && status != http.StatusNotModified
}

func checkHeader(h store.Header) error {
	switch {
	case h.Name == "" || len(h.Name) > MaxHeaderNameBytes:
		return invalid("header name must have 1 to %d bytes", MaxHeaderNameBytes)
	case !token(h.Name):
		return invalid("header name %q must be a token", h.Name)
	case forbiddenHeaders[http.CanonicalHeaderKey(h.Name)]:
		return invalid("header %s must not be set", http.CanonicalHeaderKey(h.Name))
	case len(h.Value) > MaxHeaderValueBytes:
		return invalid("header value must not be longer than %d bytes", MaxHeaderValueBytes)
	case !utf8.ValidString(h.Value):
		return invalid("header value must be valid UTF-8")
	case strings.TrimFunc(h.Value, func(r rune) bool { return r == ' ' || r == '\t' }) != h.Value:
		// net/http trims a value when it writes it; refusing the
		// whitespace keeps what is stored and what is sent the same.
		return invalid("header value must not start or end with white space")
	}
	for i := range len(h.Value) {
		if c := h.Value[i]; c < ' ' && c != '\t' || c == 0x7f {
			return invalid("header value must not contain control characters")
		}
	}
	return nil
}

// token reports whether s consists of token characters only. Bytes of
// non-ASCII characters are never token characters.
func token(s string) bool {
	for i := range len(s) {
		if !tchar(s[i]) {
			return false
		}
	}
	return true
}

// tchar reports whether c may appear in a token (RFC 9110, section 5.6.2).
func tchar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	default:
		return strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
	}
}

// Responder answers a request that a group records. Each kind of response
// (a fixed answer now, an answer from an OpenAPI description later) is one
// implementation; the store keeps which one a group uses.
type Responder interface {
	// Respond writes the answer. It must not read the request body: the
	// capture role does that, within its limits.
	Respond(w http.ResponseWriter, r *http.Request)
	// Status is the status that Respond sends, for the record of the
	// request.
	Status() int
}

// NewResponder builds the responder of a checked response.
func NewResponder(r store.Response) (Responder, error) {
	if err := CheckResponse(r); err != nil {
		return nil, err
	}
	s := &static{status: r.Status, header: http.Header{}, body: r.Body}
	for _, h := range r.Headers {
		s.header.Add(h.Name, h.Value)
	}
	if contentAllowed(r.Status) {
		s.header.Set("Content-Length", strconv.Itoa(len(r.Body)))
	}
	if _, ok := s.header["Content-Type"]; !ok {
		// A nil value keeps net/http from guessing a type from the body:
		// the group sends exactly the headers that were configured.
		s.header["Content-Type"] = nil
	}
	return s, nil
}

// static sends the same status, headers and body every time.
type static struct {
	status int
	header http.Header
	body   []byte
}

func (s *static) Status() int { return s.status }

func (s *static) Respond(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	for k := range h {
		delete(h, k)
	}
	for k, v := range s.header {
		// A copy, so that nothing that touches this response can change
		// the next one. A nil Content-Type stays nil.
		h[k] = slices.Clone(v)
	}
	w.WriteHeader(s.status)
	if len(s.body) > 0 {
		// A HEAD request gets the headers only; net/http drops the body.
		_, _ = w.Write(s.body)
	}
}
