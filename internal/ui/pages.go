// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
)

// assetsDir holds the files of the build whose names carry a hash of their
// content, so that a browser may keep them for good.
const assetsDir = "assets/"

// contentTypes are the types of the files that the build produces. The table
// is our own, because the one the mime package reads from the host differs
// between systems.
var contentTypes = map[string]string{
	".js":    "text/javascript; charset=utf-8",
	".css":   "text/css; charset=utf-8",
	".woff2": "font/woff2",
	".svg":   "image/svg+xml",
	".png":   "image/png",
	".ico":   "image/x-icon",
}

// pages serves the single-page application: a file of the build, or else
// index.html, from which the router of the page reads the path.
type pages struct {
	files fs.FS
	index []byte
}

// newPages returns the handler for the files of a build of the web UI. Without
// index.html, as in a binary built without the web UI, every page path answers
// 404 with a hint.
func newPages(files fs.FS) http.Handler {
	if files == nil {
		return http.HandlerFunc(notBuilt)
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		return http.HandlerFunc(notBuilt)
	}
	return &pages{files: files, index: index}
}

func (h *pages) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	// A mistyped path of the API gets a 404, never the page, which a client
	// would otherwise take for an answer.
	if p == "/api" || strings.HasPrefix(p, "/api/") {
		notFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(p, "/")
	if hidden(name) {
		notFound(w, r)
		return
	}
	if name != "" && name != "index.html" && fs.ValidPath(name) {
		if body, err := fs.ReadFile(h.files, name); err == nil {
			h.serveFile(w, r, name, body)
			return
		}
	}
	// A path with an extension names a file, so a missing one is a 404 and not
	// the page, which a script or style sheet would fail to parse.
	if strings.Contains(path.Base(p), ".") {
		notFound(w, r)
		return
	}
	write(w, r, "text/html; charset=utf-8", h.index)
}

// hidden reports whether a path has a segment that starts with a dot: a
// hidden file, such as the placeholder that keeps the directory of the build
// in git, or a dot segment. The mux cleans the escaped path, in which %2e%2e
// is no dot segment, so the decoded path can still hold one.
func hidden(name string) bool {
	for seg := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

func (h *pages) serveFile(w http.ResponseWriter, r *http.Request, name string, body []byte) {
	typ, ok := contentTypes[path.Ext(name)]
	if !ok {
		typ = "application/octet-stream"
	}
	if strings.HasPrefix(name, assetsDir) {
		// private: the files are served after sign-in, so no shared cache may
		// keep them.
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	}
	write(w, r, typ, body)
}

func write(w http.ResponseWriter, r *http.Request, typ string, body []byte) {
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	// A failed write means the client has gone away; nobody is left to tell.
	_, _ = w.Write(body) //nolint:gosec // G705: body is a file of the embedded build, never input
}

func notBuilt(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "the web UI is not part of this build", http.StatusNotFound)
}
