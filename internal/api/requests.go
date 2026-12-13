// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"net/http"
	"strconv"
	"time"

	"github.com/Koebes26/skopos/internal/rawhttp"
	"github.com/Koebes26/skopos/internal/store"
)

// DefaultListLimit is the length of a list of requests without a limit.
const DefaultListLimit = 100

// summaryJSON is a captured request in a list. Values from the request are
// Base64; null means that Skopos could not read the value.
type summaryJSON struct {
	ID             int64   `json:"id"`
	GroupID        int64   `json:"group_id"`
	WindowID       int64   `json:"window_id"`
	ReceivedAt     apiTime `json:"received_at"`
	PeerAddr       string  `json:"peer_addr"`
	Method         []byte  `json:"method"`
	Target         []byte  `json:"target"`
	Proto          []byte  `json:"proto"`
	Path           []byte  `json:"path"`
	Host           []byte  `json:"host"`
	Shortened      bool    `json:"shortened"`
	HeadSize       int64   `json:"head_size"`
	BodySize       int64   `json:"body_size"`
	BodySizeExact  bool    `json:"body_size_exact"`
	BodyStored     int64   `json:"body_stored"`
	TrailingSize   int64   `json:"trailing_size"`
	ParseError     string  `json:"parse_error"`
	ResponseStatus int     `json:"response_status"`
}

func summaryOf(s store.RequestSummary) summaryJSON {
	return summaryJSON{
		ID: s.ID, GroupID: s.GroupID, WindowID: s.WindowID, ReceivedAt: timeOf(s.ReceivedAt),
		PeerAddr: s.PeerAddr, Method: s.Method, Target: s.Target, Proto: s.Proto, Path: s.Path, Host: s.Host,
		Shortened: s.Shortened, HeadSize: s.HeadSize, BodySize: s.BodySize, BodySizeExact: s.BodySizeExact,
		BodyStored: s.BodyStored, TrailingSize: s.TrailingSize, ParseError: s.ParseError, ResponseStatus: s.ResponseStatus,
	}
}

func (a *api) listRequests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := store.RequestFilter{Limit: DefaultListLimit}
	for name, dst := range map[string]*int64{"group": &f.GroupID, "before": &f.BeforeID, "after": &f.AfterID} {
		if v, ok := q[name]; ok {
			id, valid := parseID(v[0])
			if len(v) != 1 || !valid {
				writeError(w, http.StatusBadRequest, "invalid", "group, before and after must be IDs")
				return
			}
			*dst = id
		}
	}
	if v, ok := q["limit"]; ok {
		n, valid := parseID(v[0])
		if len(v) != 1 || !valid || n > store.MaxListRequests {
			writeError(w, http.StatusBadRequest, "invalid", "limit must be from 1 to "+strconv.Itoa(store.MaxListRequests))
			return
		}
		f.Limit = int(n)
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

func (a *api) getRequest(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, detailOf(req))
}

func (a *api) getBody(w http.ResponseWriter, r *http.Request) {
	req, ok := a.request(w, r)
	if !ok {
		return
	}
	serveBytes(w, r, req.ID, "body", req.Body)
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
	serveBytes(w, r, req.ID, "body-decoded", c.Data)
}

// serveBytes sends captured bytes as a download that no browser renders,
// with ranges, so that a large body can be read in parts.
func serveBytes(w http.ResponseWriter, r *http.Request, id int64, part string, b []byte) {
	h := w.Header()
	// Set before ServeContent, which would otherwise sniff a type from the
	// captured bytes.
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", `attachment; filename="request-`+strconv.FormatInt(id, 10)+"-"+part+`.bin"`)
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
	out := struct {
		Storage struct {
			Stored  int64  `json:"stored"`
			Pending *int64 `json:"pending"`
			Limit   int64  `json:"limit"`
		} `json:"storage"`
		Drops []dropJSON `json:"drops"`
	}{Drops: make([]dropJSON, 0, len(drops))}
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
