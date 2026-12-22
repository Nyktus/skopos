// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Koebes26/skopos/internal/analysis"
	"github.com/Koebes26/skopos/internal/export"
	"github.com/Koebes26/skopos/internal/ja4"
	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/search"
	"github.com/Koebes26/skopos/internal/store"
)

// DefaultListLimit is the length of a list of requests without a limit.
const DefaultListLimit = 100

// summaryJSON is a captured request in a list. Values from the request are
// Base64; null means that Skopos could not read the value.
type summaryJSON struct {
	ID         int64   `json:"id"`
	GroupID    int64   `json:"group_id"`
	WindowID   int64   `json:"window_id"`
	ReceivedAt apiTime `json:"received_at"`
	PeerAddr   string  `json:"peer_addr"`
	// ClientAddr is the client as Skopos believed it: what a trusted
	// proxy reported, otherwise the peer; null when a trusted proxy
	// reported none.
	ClientAddr *string `json:"client_addr"`
	// Proxy is what a trusted proxy reported; null when the peer was not
	// one, and every forwarding header is captured data only.
	Proxy          *proxyJSON `json:"proxy"`
	Method         []byte     `json:"method"`
	Target         []byte     `json:"target"`
	Proto          []byte     `json:"proto"`
	Path           []byte     `json:"path"`
	Host           []byte     `json:"host"`
	Shortened      bool       `json:"shortened"`
	HeadSize       int64      `json:"head_size"`
	BodySize       int64      `json:"body_size"`
	BodySizeExact  bool       `json:"body_size_exact"`
	BodyStored     int64      `json:"body_stored"`
	TrailingSize   int64      `json:"trailing_size"`
	ParseError     string     `json:"parse_error"`
	ResponseStatus int        `json:"response_status"`
	// TLS describes the TLS connection; null for plain HTTP.
	TLS *tlsJSON `json:"tls"`
	// Analyzed reports that Findings and Anomalies come from the current
	// analysis; until then, filters by them and the search skip the request.
	Analyzed  bool     `json:"analyzed"`
	Findings  []string `json:"findings"`
	Anomalies []string `json:"anomalies"`
	// Tags are the IDs of the tags of the stored codes, in the order of
	// the table of tags; empty until the analysis reached the request.
	Tags []string `json:"tags"`
}

// tlsJSON is the TLS connection of a request. Version and cipher suite are
// the code points with the names crypto/tls gives them; the server name is
// Base64, null if the client sent none. JA4 is the fingerprint of the
// ClientHello, which Skopos computed; null when it did not.
type tlsJSON struct {
	Version         uint16  `json:"version"`
	VersionName     string  `json:"version_name"`
	CipherSuite     uint16  `json:"cipher_suite"`
	CipherSuiteName string  `json:"cipher_suite_name"`
	ServerName      []byte  `json:"server_name"`
	JA4             *string `json:"ja4"`
}

// proxyJSON is what a trusted proxy reported. Every value is written by
// Skopos: the header is the configured name, the problem a code, and the
// host was checked to be a host name or address with a port.
type proxyJSON struct {
	Header  string  `json:"header"`
	Problem *string `json:"problem"`
	Proto   *string `json:"proto"`
	Host    *string `json:"host"`
}

func proxyOf(p *store.Proxy) *proxyJSON {
	if p == nil {
		return nil
	}
	return &proxyJSON{Header: p.Header, Problem: nullable(p.Problem), Proto: nullable(p.Proto), Host: nullable(p.Host)}
}

// nullable writes an empty string as null.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func tlsOf(t *store.TLS) *tlsJSON {
	if t == nil {
		return nil
	}
	out := &tlsJSON{
		Version: t.Version, VersionName: tls.VersionName(t.Version),
		CipherSuite: t.CipherSuite, CipherSuiteName: tls.CipherSuiteName(t.CipherSuite),
		ServerName: t.ServerName,
	}
	if t.JA4 != "" {
		out.JA4 = &t.JA4
	}
	return out
}

func summaryOf(s store.RequestSummary) summaryJSON {
	return summaryJSON{
		TLS: tlsOf(s.TLS),
		ID:  s.ID, GroupID: s.GroupID, WindowID: s.WindowID, ReceivedAt: timeOf(s.ReceivedAt),
		PeerAddr: s.PeerAddr, ClientAddr: nullable(s.ClientAddr), Proxy: proxyOf(s.Proxy), Method: s.Method, Target: s.Target, Proto: s.Proto, Path: s.Path, Host: s.Host,
		Shortened: s.Shortened, HeadSize: s.HeadSize, BodySize: s.BodySize, BodySizeExact: s.BodySizeExact,
		BodyStored: s.BodyStored, TrailingSize: s.TrailingSize, ParseError: s.ParseError, ResponseStatus: s.ResponseStatus,
		Analyzed: s.IndexVersion == IndexVersion, Findings: nonNilCodes(s.Findings), Anomalies: nonNilCodes(s.Anomalies),
		Tags: tagsOf(s.Findings, s.Anomalies),
	}
}

func nonNilCodes(c []string) []string {
	if c == nil {
		return []string{}
	}
	return c
}

func (a *api) listRequests(w http.ResponseWriter, r *http.Request) {
	f, msg := filterOf(r.URL.Query())
	if msg != "" {
		writeError(w, http.StatusBadRequest, "invalid", msg)
		return
	}
	list, err := a.st.Requests(r.Context(), f)
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	out := struct {
		Requests   []summaryJSON `json:"requests"`
		NextBefore *int64        `json:"next_before"`
	}{Requests: make([]summaryJSON, 0, len(list))}
	for _, s := range list {
		out.Requests = append(out.Requests, summaryOf(s))
	}
	if len(list) == f.Limit {
		next := list[len(list)-1].ID
		out.NextBefore = &next
	}
	writeJSON(w, http.StatusOK, out)
}

// filterOf reads the filter of a list from the query. Each parameter may
// appear once; an error is a fixed sentence that names the parameter, never
// its value.
func filterOf(q url.Values) (store.RequestFilter, string) {
	f := store.RequestFilter{Limit: DefaultListLimit}
	for name := range q {
		if !slices.Contains(listParams, name) {
			return f, "unknown parameter; the list takes " + strings.Join(listParams, ", ")
		}
		if len(q[name]) != 1 {
			return f, "each parameter may appear once"
		}
	}
	for name, dst := range map[string]*int64{"group": &f.GroupID, "before": &f.BeforeID, "after": &f.AfterID} {
		if v, ok := q[name]; ok {
			id, valid := parseID(v[0])
			if !valid {
				return f, "group, before and after must be IDs"
			}
			*dst = id
		}
	}
	if v, ok := q["limit"]; ok {
		n, valid := parseID(v[0])
		if !valid || n > store.MaxListRequests {
			return f, "limit must be from 1 to " + strconv.Itoa(store.MaxListRequests)
		}
		f.Limit = int(n)
	}
	if v, ok := q["q"]; ok {
		term, err := search.ParseTerm(v[0])
		if err != nil {
			// The errors of ParseTerm are fixed sentences.
			return f, err.Error()
		}
		f.Search = term.String()
	}
	if v, ok := q["method"]; ok {
		if v[0] == "" || len(v[0]) > store.MaxListValueBytes {
			return f, "method must have 1 to " + strconv.Itoa(store.MaxListValueBytes) + " bytes"
		}
		f.Method = []byte(v[0])
	}
	for name, dst := range map[string]*time.Time{"since": &f.Since, "until": &f.Until} {
		if v, ok := q[name]; ok {
			t, err := time.Parse(time.RFC3339Nano, v[0])
			if err != nil {
				return f, "since and until must be times in RFC 3339"
			}
			*dst = t
		}
	}
	for name, dst := range map[string]**int64{"body_min": &f.MinBodySize, "body_max": &f.MaxBodySize} {
		if v, ok := q[name]; ok {
			n, valid := parseSize(v[0])
			if !valid {
				return f, "body_min and body_max must be sizes in bytes from 0 to 2^53-1"
			}
			*dst = &n
		}
	}
	for name, dst := range map[string]*string{"finding": &f.Finding, "anomaly": &f.Anomaly} {
		if v, ok := q[name]; ok {
			if !store.ValidCode(v[0]) {
				return f, "finding and anomaly must be codes of letters a to z, digits and underscores"
			}
			*dst = v[0]
		}
	}
	if v, ok := q["tag"]; ok {
		sets, valid := codeSetsOf(v[0])
		if !valid {
			return f, "tag must be one or more of " + tagIDs() + ", separated by commas, each once"
		}
		f.CodeSets = sets
	}
	if v, ok := q["ja4"]; ok {
		if !ja4.Valid(v[0]) {
			return f, "ja4 must be a fingerprint such as t13d1516h2_8daaf6152771_e5627efa2ab1"
		}
		f.JA4 = v[0]
	}
	if v, ok := q["client"]; ok {
		// Any spelling of an address finds it: the store keeps the one
		// form Skopos writes.
		a, err := netip.ParseAddr(v[0])
		if err != nil || a.Zone() != "" {
			return f, "client must be an IP address such as 192.0.2.1 or 2001:db8::1"
		}
		f.Client = a.Unmap().String()
	}
	return f, ""
}

// listParams are the parameters of the list of requests.
var listParams = []string{
	"group", "before", "after", "limit", "q", "method", "since", "until", "body_min", "body_max", "finding", "anomaly", "tag",
	"ja4", "client",
}

// parseSize reads a size in the canonical decimal form of 0 to 2^53-1.
func parseSize(s string) (int64, bool) {
	if s == "0" {
		return 0, true
	}
	return parseID(s)
}

// maxMatches bounds the places of a term in one answer; count says how many
// there are.
const maxMatches = 200

type matchJSON struct {
	In    string `json:"in"`
	Range span   `json:"range"`
}

// matches finds a search term in the parts of a request that the search
// covers, so that the UI marks it without running a search of its own over
// captured bytes.
func (a *api) matches(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	v, ok := q["q"]
	if !ok || len(v) != 1 || len(q) != 1 {
		writeError(w, http.StatusBadRequest, "invalid", "the parameter q is required, once, and nothing else")
		return
	}
	term, err := search.ParseTerm(v[0])
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid", err.Error())
		return
	}
	p, ok := a.parts(w, r)
	if !ok {
		return
	}
	req := p.req
	out := struct {
		Matches []matchJSON `json:"matches"`
		Count   int         `json:"count"`
	}{Matches: []matchJSON{}}
	find := func(in string, b []byte) {
		places, n := search.Find(b, term, maxMatches-len(out.Matches))
		for _, p := range places {
			out.Matches = append(out.Matches, matchJSON{In: in, Range: span(p)})
		}
		out.Count += n
	}
	find(inHead, req.Head)
	find(inBody, search.BodyPart(req.Body))
	if p.chunked != nil {
		find(string(analysis.InBodyDecoded), search.BodyPart(p.chunked.Data))
	}
	if d := p.decompressed; d != nil {
		find(string(analysis.InBodyDecompressed), search.DecompressedPart(d.Data, len(req.Body)))
	}
	writeJSON(w, http.StatusOK, out)
}

// request reads a captured request by the ID in the path.
func (a *api) request(w http.ResponseWriter, r *http.Request) (store.Request, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return store.Request{}, false
	}
	req, err := a.st.Request(r.Context(), id)
	if err != nil {
		a.fail(w, r, err, "")
		return store.Request{}, false
	}
	return req, true
}

// parts reads a captured request and takes it apart, its content codings
// included.
func (a *api) parts(w http.ResponseWriter, r *http.Request) (*parts, bool) {
	req, ok := a.request(w, r)
	if !ok {
		return nil, false
	}
	p := partsOf(req)
	if err := a.decompress(r.Context(), p); err != nil {
		// The client is gone, or the server shuts down.
		writeError(w, http.StatusServiceUnavailable, "unavailable", "the request was ended")
		return nil, false
	}
	return p, true
}

func (a *api) getRequest(w http.ResponseWriter, r *http.Request) {
	p, ok := a.parts(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, detailOf(p))
}

func (a *api) getBody(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	serveBytes(w, r, export.BodyFileName(req.ID, false), req.Body)
}

func (a *api) getDecodedBody(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	h := rawhttp.ParseHead(req.Head)
	if framingOf(&h) != framingChunked {
		writeError(w, http.StatusConflict, "conflict", "the body is not chunked")
		return
	}
	// What could be decoded, also of a body that was cut off or broken;
	// the detail of the request says how far it went.
	c := rawhttp.DecodeChunked(req.Body)
	serveBytes(w, r, export.BodyFileName(req.ID, true), c.Data)
}

// getDecompressedBody serves what came out of the content codings, also of a
// body that was cut off or broken; the detail of the request says how far it
// went and whether a coding is left.
func (a *api) getDecompressedBody(w http.ResponseWriter, r *http.Request) {
	p, ok := a.parts(w, r)
	if !ok {
		return
	}
	if p.decompressed == nil || p.decompressed.Undone == 0 {
		writeError(w, http.StatusConflict, "conflict", "the body was not decompressed")
		return
	}
	serveBytes(w, r, export.DecompressedFileName(p.req.ID), p.decompressed.Data)
}

// getRaw serves every byte Skopos kept of the request, as it arrived: the
// head, the body as stored, and the bytes that followed.
func (a *api) getRaw(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	raw := make([]byte, 0, len(req.Head)+len(req.Body)+len(req.Trailing))
	raw = append(append(append(raw, req.Head...), req.Body...), req.Trailing...)
	serveBytes(w, r, "request-"+strconv.FormatInt(req.ID, 10)+"-raw.bin", raw)
}

// getHAR serves the request as a HAR file. The detail says beforehand
// whether there is one; a request without one is a conflict.
func (a *api) getHAR(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	h := rawhttp.ParseHead(req.Head)
	in := export.Input{Request: req, Head: &h}
	if framingOf(&h) == framingChunked {
		c := rawhttp.DecodeChunked(req.Body)
		in.Chunked = &c
	}
	if refused, _ := export.CheckHAR(in); refused != nil {
		writeError(w, http.StatusConflict, "not_exportable", "the request cannot be exported as HAR")
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "application/json")
	hd.Set("Content-Disposition", `attachment; filename="request-`+strconv.FormatInt(req.ID, 10)+`.har"`)
	// Written as it is encoded, so that the file of a large body is never
	// held whole; once it has started, an error can only end it.
	if _, err := export.WriteHAR(w, in); err != nil {
		a.logger.LogAttrs(r.Context(), slog.LevelWarn, "writing a HAR file failed",
			slog.Int64("request", req.ID), slog.String("error", err.Error()))
	}
}

// serveBytes sends captured bytes as a download that no browser renders,
// with ranges, so that a large body can be read in parts. name is made by
// Skopos, never of captured data.
func serveBytes(w http.ResponseWriter, r *http.Request, name string, b []byte) {
	h := w.Header()
	// Set before ServeContent, which would otherwise sniff a type from the
	// captured bytes.
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeContent(&download{ResponseWriter: w}, r, "", time.Time{}, bytes.NewReader(b))
}

// download turns the plain-text errors of http.ServeContent, such as an
// unsatisfiable range, into the JSON errors of the API.
type download struct {
	http.ResponseWriter
	failed bool
}

func (d *download) WriteHeader(status int) {
	if status < http.StatusBadRequest {
		d.ResponseWriter.WriteHeader(status)
		return
	}
	d.failed = true
	d.Header().Del("Content-Disposition")
	switch status {
	case http.StatusRequestedRangeNotSatisfiable:
		writeError(d.ResponseWriter, status, "range_not_satisfiable", "the range is outside the bytes")
	case http.StatusPreconditionFailed:
		writeError(d.ResponseWriter, status, "precondition_failed", "a precondition failed")
	default:
		writeError(d.ResponseWriter, status, "invalid", "the request cannot be served")
	}
}

// Write drops the text that http.ServeContent writes after an error.
func (d *download) Write(p []byte) (int, error) {
	if d.failed {
		return len(p), nil
	}
	return d.ResponseWriter.Write(p)
}

type dropJSON struct {
	Reason  string  `json:"reason"`
	GroupID *int64  `json:"group_id"`
	Count   int64   `json:"count"`
	LastAt  apiTime `json:"last_at"`
}

func (a *api) status(w http.ResponseWriter, r *http.Request) {
	stored, pending, err := a.usage(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	drops, err := a.st.Drops(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	type indexJSON struct {
		Pending int64 `json:"pending"`
	}
	out := struct {
		Storage struct {
			Stored  int64  `json:"stored"`
			Pending *int64 `json:"pending"`
			Limit   int64  `json:"limit"`
		} `json:"storage"`
		Drops []dropJSON `json:"drops"`
		// Index says how many requests wait for the analysis; null
		// without it in this process.
		Index *indexJSON `json:"index"`
	}{Drops: make([]dropJSON, 0, len(drops))}
	if a.indexPending != nil {
		n, err := a.indexPending(r.Context())
		if err != nil {
			a.internal(w, r, err)
			return
		}
		out.Index = &indexJSON{Pending: n}
	}
	out.Storage.Stored, out.Storage.Pending, out.Storage.Limit = stored, pending, a.limit
	for _, d := range drops {
		var g *int64
		if d.GroupID != 0 {
			id := d.GroupID
			g = &id
		}
		out.Drops = append(out.Drops, dropJSON{Reason: string(d.Reason), GroupID: g, Count: d.Count, LastAt: timeOf(d.At)})
	}
	writeJSON(w, http.StatusOK, out)
}
