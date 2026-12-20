// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package api serves the JSON API of the web UI: groups, captured requests
// and the state of capturing. It runs behind the checks of package ui (host,
// cross-origin, sign-in) and never on the capture listener.
//
// Bytes that come from a captured request are sent as Base64, never as
// text, so that the UI decides how to show every byte. Structure derived
// from them is sent as offsets into those bytes.
package api

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/group"
	"github.com/Koebes26/skopos/internal/store"
)

// MaxBodyBytes bounds the body of a request to the API. The largest valid
// body is a group with a response body of 64 KiB in Base64 and 32 header
// values of 4 KiB, which grow up to three times when a client escapes
// every non-ASCII character, as many JSON encoders do by default.
const MaxBodyBytes = 512 << 10

// maxID is the largest ID the API accepts, the largest integer that a
// JSON number keeps exactly in a browser.
const maxID = 1<<53 - 1

// Options configure the API.
type Options struct {
	Store  store.Store
	Groups *group.Service
	// Usage returns the captured bytes the store keeps and, if a capture
	// role runs in this process, the bytes reserved by requests on their
	// way to the store.
	Usage        func(context.Context) (stored int64, pending *int64, err error)
	StorageLimit int64
	Logger       *slog.Logger
	// Events serves the stream of changes at /api/events; nil answers 404.
	Events http.Handler
	// IndexPending returns how many requests wait for the analysis that
	// the filters and the search use; nil without it in this process.
	IndexPending func(context.Context) (int64, error)
	// SettingsChanged runs after the settings changed, so that the capture
	// role takes them over; nil without the role in this process.
	SettingsChanged func(context.Context) error
	// CaptureProxies and UIProxies are the trusted proxies of each role in
	// this process, which the settings show; CaptureProxies is nil without
	// the capture role. They come from the environment and cannot be
	// changed through the API.
	CaptureProxies *forwarded.Trust
	UIProxies      *forwarded.Trust
}

type api struct {
	st     store.Store
	groups *group.Service
	usage  func(context.Context) (int64, *int64, error)
	limit  int64
	logger *slog.Logger

	indexPending    func(context.Context) (int64, error)
	settingsChanged func(context.Context) error
	proxies         proxiesJSON

	// decompressions holds a token for every body being decompressed.
	decompressions chan struct{}
}

// Handler returns the handler of every path under /api/.
func Handler(opts Options) http.Handler {
	return newAPI(opts).handler(opts.Events)
}

func newAPI(opts Options) *api {
	if opts.Store == nil || opts.Groups == nil || opts.Usage == nil || opts.Logger == nil {
		panic("api: store, groups, usage and logger are required")
	}
	return &api{
		st: opts.Store, groups: opts.Groups, usage: opts.Usage, limit: opts.StorageLimit, logger: opts.Logger,
		indexPending: opts.IndexPending, settingsChanged: opts.SettingsChanged,
		proxies:        proxiesJSON{Capture: trustOf(opts.CaptureProxies), UI: trustOf(opts.UIProxies)},
		decompressions: make(chan struct{}, maxDecompressions),
	}
}

func (a *api) handler(events http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/groups", a.listGroups)
	mux.HandleFunc("POST /api/groups", a.createGroup)
	mux.HandleFunc("GET /api/groups/{id}", a.getGroup)
	mux.HandleFunc("PUT /api/groups/{id}", a.updateGroup)
	mux.HandleFunc("DELETE /api/groups/{id}", a.deleteGroup)
	mux.HandleFunc("DELETE /api/groups/{id}/requests", a.emptyGroup)
	mux.HandleFunc("PUT /api/groups/order", a.reorderGroups)
	mux.HandleFunc("POST /api/groups/{id}/start", a.startGroup)
	mux.HandleFunc("POST /api/groups/{id}/stop", a.stopGroup)
	mux.HandleFunc("POST /api/groups/start-all", a.startAll)
	mux.HandleFunc("POST /api/groups/stop-all", a.stopAll)
	mux.HandleFunc("GET /api/requests", a.listRequests)
	mux.HandleFunc("POST /api/requests/delete", a.deleteRequests)
	mux.HandleFunc("GET /api/requests/{id}", a.getRequest)
	mux.HandleFunc("DELETE /api/requests/{id}", a.deleteRequest)
	mux.HandleFunc("GET /api/requests/{id}/body", a.getBody)
	mux.HandleFunc("GET /api/requests/{id}/body/decoded", a.getDecodedBody)
	mux.HandleFunc("GET /api/requests/{id}/body/decompressed", a.getDecompressedBody)
	mux.HandleFunc("GET /api/requests/{id}/matches", a.matches)
	mux.HandleFunc("GET /api/requests/{id}/raw", a.getRaw)
	mux.HandleFunc("GET /api/requests/{id}/har", a.getHAR)
	mux.HandleFunc("GET /api/status", a.status)
	mux.HandleFunc("GET /api/settings", a.getSettings)
	mux.HandleFunc("PUT /api/settings", a.updateSettings)
	if events != nil {
		mux.Handle("GET /api/events", events)
	}
	// Every other path and method, so that a client always gets JSON.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such endpoint")
	})
	return requireJSON(mux)
}

// requireJSON lets a request that changes state through only with a JSON
// content type, which an HTML form cannot send, and bounds its body.
func requireJSON(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead:
		default:
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "the content type must be application/json")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// marshalOptions escape <, > and & as well as U+2028 and U+2029, so that a
// response stays inert wherever it ends up.
var marshalOptions = json.JoinOptions(
	jsontext.EscapeForHTML(true),
	jsontext.EscapeForJS(true),
	json.FormatNilSliceAsNull(true),
)

// unmarshalOptions refuse unknown and duplicate names and match names
// exactly. Duplicates and invalid UTF-8 are refused by default.
var unmarshalOptions = json.RejectUnknownMembers(true)

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v, marshalOptions)
	if err != nil {
		// Every value comes from this package; a failure is a bug.
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	b = append(b, '\n')
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	// JSON with markup escaped, sent as application/json with nosniff;
	// captured bytes in it are Base64.
	_, _ = w.Write(b) //nolint:gosec // G705: not HTML, see above
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeError sends an error. message is a fixed sentence, never input.
func writeError(w http.ResponseWriter, status int, code, message string) {
	b, _ := json.Marshal(errorBody{errorDetail{Code: code, Message: message}}, marshalOptions)
	b = append(b, '\n')
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Content-Length", strconv.Itoa(len(b)))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

// decode reads the JSON body of r into v. An empty body is allowed if
// emptyOK; v then stays as it is.
func decode(w http.ResponseWriter, r *http.Request, v any, emptyOK bool) bool {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "the request body is too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "malformed_json", "the request body could not be read")
		return false
	}
	if emptyOK && len(bytes.TrimSpace(b)) == 0 {
		return true
	}
	// The error of the decoder names members and values of the input; it
	// is replaced by a fixed sentence.
	if err := json.Unmarshal(b, v, unmarshalOptions); err != nil {
		writeError(w, http.StatusBadRequest, "malformed_json", "the request body is not valid JSON for this endpoint")
		return false
	}
	return true
}

// pathID reads the ID in the path. Only the canonical decimal form of 1 to
// 2^53-1 is accepted, so that one ID has one spelling: ServeMux decodes
// percent escapes in wildcards, so a path with any escape is refused.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := parseID(r.PathValue("id"))
	if !ok || strings.Contains(r.URL.EscapedPath(), "%") {
		writeError(w, http.StatusNotFound, "not_found", "not found")
		return 0, false
	}
	return id, true
}

func parseID(s string) (int64, bool) {
	if s == "" || len(s) > 16 || s[0] == '0' {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id > maxID {
		return 0, false
	}
	return id, true
}

// fail answers an error of the store or the group service. conflict is the
// fixed sentence for store.ErrConflict, which depends on the operation.
func (a *api) fail(w http.ResponseWriter, r *http.Request, err error, conflict string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", conflict)
	case errors.Is(err, store.ErrInvalid):
		msg := "invalid value"
		if ie, ok := errors.AsType[*group.InvalidError](err); ok {
			msg = ie.Msg
		}
		writeError(w, http.StatusBadRequest, "invalid", msg)
	default:
		a.internal(w, r, err)
	}
}

func (a *api) internal(w http.ResponseWriter, r *http.Request, err error) {
	a.logger.LogAttrs(r.Context(), slog.LevelError, "api request failed",
		slog.String("pattern", r.Pattern), slog.String("error", err.Error()))
	writeError(w, http.StatusInternalServerError, "internal", "internal error")
}

// applied tells whether the capture role took a change over. A change that
// the store accepted, but capture did not, is a success with a warning: the
// change stays.
func (a *api) applied(r *http.Request, err error) (captureUpdated bool, rest error) {
	if errors.Is(err, group.ErrCaptureStale) {
		a.logger.LogAttrs(r.Context(), slog.LevelError, "capture not updated after a change",
			slog.String("pattern", r.Pattern), slog.String("error", err.Error()))
		return false, nil
	}
	return err == nil, err
}

// apiTime is a time in RFC 3339, UTC, with microseconds, the precision that
// the store keeps.
type apiTime string

func timeOf(t time.Time) apiTime {
	return apiTime(t.UTC().Format("2006-01-02T15:04:05.000000Z"))
}

func optTime(t time.Time) *apiTime {
	if t.IsZero() {
		return nil
	}
	v := timeOf(t)
	return &v
}
