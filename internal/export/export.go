// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package export turns a captured request into a curl command and a HAR
// file. Neither ever runs: Skopos only writes them for an analyst, who
// decides what to do with them.
//
// A curl command reaches the analyst's terminal through the clipboard, so
// it is made of characters a reader sees and nothing else: every value is
// quoted for a POSIX shell with single quotes, and a request with a value
// that holds a control character, an invisible character or bytes that are
// not UTF-8 gets no command. A HAR file carries the captured bytes
// unchanged: as JSON text when they are text, as Base64 otherwise.
//
// Both are views of the request as HTTP understands it, rebuilt from the
// parsed head: the exact bytes, with their line endings, white space and
// what followed the request, are in the raw download. What a view leaves
// out or changes is reported as a code; the web UI holds the words.
package export

import (
	"bytes"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// Input is a captured request with the structure the caller derived from
// it, so that the head is not parsed twice.
type Input struct {
	Request store.Request
	// Head is the parsed head of Request.
	Head *rawhttp.Head
	// Chunked is the decoded body of a chunked request; nil when the body
	// is not chunked.
	Chunked *rawhttp.Chunked
}

// Refusal says why a request cannot be exported in a form.
type Refusal struct {
	Code string
	// In names the part that caused it: "head", "method", "target" or
	// "field".
	In string
	// Field is the index of the header field for In "field", -1 otherwise.
	Field int
}

// Codes of refusals.
const (
	// RefusedUnreadable: the head is incomplete, has no request line, or
	// holds a line without a colon.
	RefusedUnreadable = "unreadable"
	// RefusedUnsafe: a value holds a control character, an invisible
	// character or bytes that are not UTF-8.
	RefusedUnsafe = "unsafe"
	// RefusedNotToken: a method or field name is not an HTTP token.
	RefusedNotToken = "not_token"
	// RefusedNotUTF8: a value is not valid UTF-8, which JSON text cannot
	// carry.
	RefusedNotUTF8 = "not_utf8"
)

// Codes of notes: what an export leaves out or changes.
const (
	// NoteBodyFile: the body is not in the command; it reads the body from
	// the downloaded file.
	NoteBodyFile = "body_file"
	// NoteBodyBase64: the body is Base64 in the HAR file.
	NoteBodyBase64 = "body_base64"
	// NoteBodyDecoded: the body is the data decoded from the chunked
	// framing, not the framing as received.
	NoteBodyDecoded = "body_decoded"
	// NoteBodyCut: Skopos stored less of the body than arrived.
	NoteBodyCut = "body_cut"
	// NoteBodyIncomplete: the chunked framing broke off or broke; the body
	// is what could be decoded.
	NoteBodyIncomplete = "body_incomplete"
	// NoteContentLength: curl sends a Content-Length of its own, which
	// differs from the field as received, or replaces several fields.
	NoteContentLength = "content_length"
	// NoteTrailers: the trailer fields of a chunked body are left out.
	NoteTrailers = "trailers_dropped"
	// NoteTrailing: the bytes after the request are left out.
	NoteTrailing = "trailing_dropped"
	// NoteFieldsDropped: the head had more fields than Skopos parses.
	NoteFieldsDropped = "fields_dropped"
	// NoteFolded: a folded field value is joined with single spaces.
	NoteFolded = "folded_joined"
	// NoteProto: the protocol of the request line is not HTTP/1.0 or
	// HTTP/1.1; curl speaks HTTP/1.1.
	NoteProto = "proto_changed"
	// NoteHostPlaceholder: the Host field is missing or is no host name, so
	// the URL names host.invalid, which never resolves.
	NoteHostPlaceholder = "host_placeholder"
	// NoteParseError: Skopos did not read the request whole.
	NoteParseError = "parse_error"
	// NoteServerName: the request came over TLS with a server name (SNI)
	// other than the host of the URL, or with none; a client sends the
	// host of the URL.
	NoteServerName = "server_name"
	// NoteProxyScheme: a trusted proxy reported another scheme than the
	// connection to Skopos had, such as https for a proxy that ended TLS;
	// the URL keeps the scheme of the connection.
	NoteProxyScheme = "proxy_scheme"
)

// Placeholder is the host of a URL when the request names none that can
// stand in a URL. The top-level domain invalid never resolves (RFC 2606).
const Placeholder = "host.invalid"

// Unsafe reports whether b would hide something from a reader: bytes that
// are not UTF-8, control characters (tab and line breaks included), spaces
// other than U+0020, format characters such as bidirectional controls,
// default ignorable code points, variation selectors, private use,
// unassigned code points and U+FFFD. What the web UI shows as a marker is a
// subset, so the UI copies whatever passes here unchanged.
func Unsafe(b []byte) bool {
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError || !unicode.IsPrint(r) ||
			unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) || unicode.Is(unicode.Variation_Selector, r) {
			return true
		}
		b = b[n:]
	}
	return false
}

// isToken reports whether b is an HTTP token (RFC 9110, section 5.6.2).
func isToken(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	for _, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case bytes.IndexByte([]byte("!#$%&'*+-.^_`|~"), c) >= 0:
		default:
			return false
		}
	}
	return true
}

// hostName matches a Host field that can stand in a URL as it is: a name or
// IPv4 address of letters, digits, dots, hyphens and underscores, or an IPv6
// literal, with an optional port. Anything else, such as userinfo, a path or
// a percent escape, would change what the URL means.
var hostName = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$`)

// scheme returns the scheme of a URL of the request: https for a request
// that came over TLS.
func (in *Input) scheme() string {
	if in.Request.TLS != nil {
		return "https://"
	}
	return "http://"
}

// serverNameDiffers reports whether a request came over TLS with a server
// name that a client of a URL with host would not send: none, or another
// name. Case does not matter in a host name, and a port is not part of the
// server name.
func (in *Input) serverNameDiffers(host string) bool {
	t := in.Request.TLS
	if t == nil {
		return false
	}
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	// A server name never ends in a dot (crypto/tls refuses one), a Host
	// field may.
	name = strings.TrimSuffix(name, ".")
	if ip, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		// Clients send no server name for an address.
		return t.ServerName != nil && string(t.ServerName) != ip.String()
	}
	return t.ServerName == nil || !strings.EqualFold(string(t.ServerName), name)
}

// proxySchemeDiffers reports whether a trusted proxy named a scheme other
// than the one of the connection.
func (in *Input) proxySchemeDiffers() bool {
	p := in.Request.Proxy
	if p == nil || p.Proto == "" {
		return false
	}
	scheme := "http"
	if in.Request.TLS != nil {
		scheme = "https"
	}
	return p.Proto != scheme
}

// urlHost returns the host for a URL of the request and whether it is the
// Host field as received.
func urlHost(h *rawhttp.Head) (string, bool) {
	v, ok := h.Get("Host")
	if ok && hostName.Match(v) {
		return string(v), true
	}
	return Placeholder, false
}

// checkHead refuses a head that does not describe a request completely:
// without its end, without a request line, or with a line that is no field.
func checkHead(h *rawhttp.Head) *Refusal {
	if !h.Complete() || len(h.Method) == 0 || len(h.Target) == 0 || h.Proto == nil {
		return &Refusal{Code: RefusedUnreadable, In: "head", Field: -1}
	}
	for i := range h.Fields {
		if h.Fields[i].NoColon {
			return &Refusal{Code: RefusedUnreadable, In: "field", Field: i}
		}
	}
	return nil
}

// payload returns the body as HTTP means it, decoded from a chunked
// framing, and whether the request has a body at all: a framing that
// announces one, or bytes.
func (in *Input) payload() ([]byte, bool) {
	if in.Chunked != nil {
		return in.Chunked.Data, true
	}
	_, framed := in.Head.Get("Content-Length")
	return in.Request.Body, framed || len(in.Request.Body) > 0
}

// bodyNotes are the notes on the body and on what follows it, shared by
// both forms.
func (in *Input) bodyNotes() []string {
	var notes []string
	r := &in.Request
	if r.ParseError != "" {
		notes = append(notes, NoteParseError)
	}
	if !r.BodySizeExact || r.BodyStored < r.BodySize {
		notes = append(notes, NoteBodyCut)
	}
	if c := in.Chunked; c != nil {
		notes = append(notes, NoteBodyDecoded)
		if !c.Complete() {
			notes = append(notes, NoteBodyIncomplete)
		}
		if len(c.Trailers) > 0 || c.TrailersDropped > 0 {
			notes = append(notes, NoteTrailers)
		}
	}
	if r.TrailingSize > 0 {
		notes = append(notes, NoteTrailing)
	}
	if in.Head.Dropped > 0 {
		notes = append(notes, NoteFieldsDropped)
	}
	for i := range in.Head.Fields {
		if in.Head.Fields[i].Folded {
			notes = append(notes, NoteFolded)
			break
		}
	}
	return notes
}

// unique drops repeated codes and keeps the order of their first place.
func unique(codes []string) []string {
	out := make([]string, 0, len(codes))
	for _, c := range codes {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// BodyFileName is the name the API gives the download of a body, which a
// curl command reads its body from. It is made of the ID alone, never of
// captured data.
func BodyFileName(id int64, decoded bool) string {
	if decoded {
		return bodyFileName(id, "body-decoded")
	}
	return bodyFileName(id, "body")
}

// DecompressedFileName names the download of a body without its content
// codings, which no export refers to.
func DecompressedFileName(id int64) string {
	return bodyFileName(id, "body-decompressed")
}

func bodyFileName(id int64, part string) string {
	return "request-" + strconv.FormatInt(id, 10) + "-" + part + ".bin"
}
