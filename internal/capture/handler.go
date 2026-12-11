// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package capture accepts requests on the listener that faces untrusted
// networks. It holds no code of the web UI, its API or the sign-in.
package capture

import (
	"net/http"
	"strconv"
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

// Handler returns the handler of the capture listener. Until groups exist,
// no request is recorded and every request gets the identical 404.
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		NotFound(w)
	})
}
