// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package export

import (
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"runtime/debug"
	"strings"
	"unicode/utf8"

	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// HAR 1.2 (http://www.softwareishard.com/blog/har-12-spec/). Members that
// the format does not define start with an underscore, as it asks.

type harFile struct {
	Log harLog `json:"log"`
}

type harLog struct {
	Version string     `json:"version"`
	Creator harCreator `json:"creator"`
	Entries []harEntry `json:"entries"`
}

type harCreator struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type harEntry struct {
	StartedDateTime string      `json:"startedDateTime"`
	Time            int         `json:"time"`
	Request         harRequest  `json:"request"`
	Response        harResponse `json:"response"`
	Cache           struct{}    `json:"cache"`
	Timings         harTimings  `json:"timings"`
	// PeerAddress is the address of the direct peer as Skopos saw it.
	PeerAddress string `json:"_peerAddress"`
	// ClientAddress is the client a trusted proxy reported; left out when
	// the peer was no trusted proxy or the proxy reported none.
	ClientAddress string `json:"_clientAddress,omitempty"`
}

type harRequest struct {
	Method      string       `json:"method"`
	URL         string       `json:"url"`
	HTTPVersion string       `json:"httpVersion"`
	Cookies     []harPair    `json:"cookies"`
	Headers     []harPair    `json:"headers"`
	QueryString []harPair    `json:"queryString"`
	PostData    *harPostData `json:"postData,omitempty"`
	HeadersSize int64        `json:"headersSize"`
	BodySize    int64        `json:"bodySize"`
	Comment     string       `json:"comment,omitempty"`
	// RequestTarget is the target of the request line exactly, which the
	// URL can only approximate for forms other than a path.
	RequestTarget string `json:"_requestTarget"`
}

type harPair struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type harPostData struct {
	MimeType string `json:"mimeType"`
	Text     string `json:"text"`
	// Encoding is "base64" when Text is Base64, after the member of the
	// same name that HAR defines for the content of a response.
	Encoding string `json:"encoding,omitempty"`
}

type harResponse struct {
	Status      int        `json:"status"`
	StatusText  string     `json:"statusText"`
	HTTPVersion string     `json:"httpVersion"`
	Cookies     []harPair  `json:"cookies"`
	Headers     []harPair  `json:"headers"`
	Content     harContent `json:"content"`
	RedirectURL string     `json:"redirectURL"`
	HeadersSize int        `json:"headersSize"`
	BodySize    int        `json:"bodySize"`
	Comment     string     `json:"comment"`
}

type harContent struct {
	Size     int    `json:"size"`
	MimeType string `json:"mimeType"`
}

type harTimings struct {
	Send    int `json:"send"`
	Wait    int `json:"wait"`
	Receive int `json:"receive"`
}

// noteWords are the comments of a HAR file for its notes: fixed sentences,
// never captured bytes.
var noteWords = map[string]string{
	NoteBodyBase64:      "The body is not text and is Base64 in postData.",
	NoteBodyDecoded:     "The body was chunked; postData holds the decoded data.",
	NoteBodyCut:         "Skopos stored only the first part of the body.",
	NoteBodyIncomplete:  "The chunked framing broke off or broke; postData holds what could be decoded.",
	NoteTrailers:        "The trailer fields of the chunked body are left out.",
	NoteTrailing:        "Bytes arrived after the request; they are left out.",
	NoteFieldsDropped:   "The head had more fields than Skopos parses; the rest are left out.",
	NoteFolded:          "Folded field values are joined with single spaces.",
	NoteHostPlaceholder: "The request named no host that can stand in a URL; the URL names host.invalid.",
	NoteParseError:      "Skopos did not read the request whole.",
	NoteServerName:      "The request came over TLS with another server name (SNI), or with none.",
	NoteProxyScheme:     "A trusted proxy reported another scheme; the URL keeps the scheme of the connection to Skopos.",
}

// creator is the version of this build, as the Go toolchain recorded it.
var creator = func() harCreator {
	c := harCreator{Name: "Skopos"}
	if info, ok := debug.ReadBuildInfo(); ok {
		c.Version = info.Main.Version
	}
	return c
}()

// CheckHAR says whether the request can be exported as HAR, and what the
// file leaves out or changes. JSON text carries only UTF-8, so the request
// line and every header field must be UTF-8; a body that is not text is
// Base64.
func CheckHAR(in Input) (*Refusal, []string) {
	h := in.Head
	if r := checkHead(h); r != nil {
		return r, nil
	}
	switch {
	case !utf8.Valid(h.Method):
		return &Refusal{Code: RefusedNotUTF8, In: "method", Field: -1}, nil
	case !utf8.Valid(h.Target):
		return &Refusal{Code: RefusedNotUTF8, In: "target", Field: -1}, nil
	case !utf8.Valid(h.Proto):
		return &Refusal{Code: RefusedNotUTF8, In: "proto", Field: -1}, nil
	}
	for i := range h.Fields {
		if f := &h.Fields[i]; !utf8.Valid(f.Name) || !utf8.Valid(f.Value) {
			return &Refusal{Code: RefusedNotUTF8, In: "field", Field: i}, nil
		}
	}
	notes := in.bodyNotes()
	host, ok := urlHost(h)
	if !ok {
		notes = append(notes, NoteHostPlaceholder)
	}
	if in.serverNameDiffers(host) {
		notes = append(notes, NoteServerName)
	}
	if in.proxySchemeDiffers() {
		notes = append(notes, NoteProxyScheme)
	}
	if body, _ := in.payload(); !isText(body) {
		notes = append(notes, NoteBodyBase64)
	}
	return nil, unique(notes)
}

// isText reports whether a body goes into JSON as text: UTF-8 without
// control characters other than tab and line breaks. JSON would carry them
// too, but writes each as six bytes, which would make the file of a large
// binary body six times its size; Base64 makes it a third larger.
func isText(b []byte) bool {
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return utf8.Valid(b)
}

// WriteHAR writes the request as a HAR file to w. It writes nothing and
// returns the refusal when CheckHAR refuses the request.
func WriteHAR(w io.Writer, in Input) (*Refusal, error) {
	refused, notes := CheckHAR(in)
	if refused != nil {
		return refused, nil
	}
	h := in.Head
	r := &in.Request
	body, hasBody := in.payload()
	host, _ := urlHost(h)

	req := harRequest{
		Method: string(h.Method), URL: harURL(in.scheme(), host, h.Target), HTTPVersion: string(h.Proto),
		Cookies: []harPair{}, Headers: make([]harPair, 0, len(h.Fields)), QueryString: []harPair{},
		HeadersSize: r.HeadSize, RequestTarget: string(h.Target),
	}
	for i := range h.Fields {
		f := &h.Fields[i]
		req.Headers = append(req.Headers, harPair{Name: string(f.Name), Value: string(f.Value)})
	}
	cookies, _ := rawhttp.Cookies(h)
	for _, c := range cookies {
		req.Cookies = append(req.Cookies, harPair{Name: string(c.Name), Value: string(c.Value)})
	}
	query, _ := rawhttp.Query(h.Target)
	for _, q := range query {
		req.QueryString = append(req.QueryString, harPair{Name: string(q.Name), Value: string(q.Value)})
	}
	if hasBody {
		mime, _ := h.Get("Content-Type")
		pd := &harPostData{MimeType: string(mime)}
		if isText(body) {
			pd.Text = string(body)
		} else {
			pd.Text, pd.Encoding = base64.StdEncoding.EncodeToString(body), "base64"
		}
		req.PostData = pd
		req.BodySize = int64(len(body))
		for _, n := range notes {
			if n == NoteBodyCut || n == NoteBodyIncomplete {
				req.BodySize = -1
			}
		}
	}
	comments := make([]string, 0, len(notes))
	for _, n := range notes {
		comments = append(comments, noteWords[n])
	}
	req.Comment = strings.Join(comments, " ")

	resp := harResponse{
		Status: r.ResponseStatus, StatusText: http.StatusText(r.ResponseStatus),
		Cookies: []harPair{}, Headers: []harPair{}, HeadersSize: -1, BodySize: -1,
		Comment: "Skopos keeps only the status of its answer.",
	}
	if r.ResponseStatus == 0 {
		resp.Comment = "Skopos closed the connection without an answer."
	} else {
		// net/http answers every request with HTTP/1.1.
		resp.HTTPVersion = "HTTP/1.1"
	}
	f := harFile{Log: harLog{
		Version: "1.2", Creator: creator,
		Entries: []harEntry{{
			StartedDateTime: r.ReceivedAt.UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
			Request:         req, Response: resp, PeerAddress: r.PeerAddr, ClientAddress: clientAddress(r),
		}},
	}}
	return nil, json.MarshalWrite(w, f, jsontext.WithIndent("  "))
}

// clientAddress is the client a trusted proxy reported, "" without one.
func clientAddress(r *store.Request) string {
	if r.Proxy == nil {
		return ""
	}
	return r.ClientAddr
}

// harURL is the URL of the request: scheme and host with a target that is
// a path, a target that is a URL itself, and the root of the host for any
// other form (an authority or "*"), which _requestTarget keeps exactly.
func harURL(scheme, host string, target []byte) string {
	t := string(target)
	switch {
	case strings.HasPrefix(t, "/"):
		return scheme + host + t
	case hasPrefixFold(t, "http://"), hasPrefixFold(t, "https://"):
		return t
	default:
		return scheme + host + "/"
	}
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
