// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/Koebes26/skopos/internal/store"
)

// deletedJSON answers every deletion of captured requests.
type deletedJSON struct {
	DeletedRequests int64 `json:"deleted_requests"`
	CaptureUpdated  bool  `json:"capture_updated"`
}

// deleted logs a deletion and answers it. kind says what was asked for. A
// deletion that failed on the way is logged as well, because the requests it
// had removed by then are gone.
func (a *api) deleted(w http.ResponseWriter, r *http.Request, kind string, n int64, err error) {
	updated, err := a.applied(r, err)
	if err == nil || n > 0 {
		a.logger.LogAttrs(r.Context(), slog.LevelInfo, "captured requests deleted",
			slog.String("kind", kind), slog.Int64("requests", n), slog.Bool("complete", err == nil))
	}
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, deletedJSON{DeletedRequests: n, CaptureUpdated: updated})
}

func (a *api) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	n, err := a.groups.Delete(r.Context(), id)
	a.deleted(w, r, "group", n, err)
}

// emptyGroup deletes the requests of a group, which stays as it is.
func (a *api) emptyGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	n, err := a.groups.Empty(r.Context(), id)
	a.deleted(w, r, "group_emptied", n, err)
}

func (a *api) deleteRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	n, err := a.groups.DeleteRequests(r.Context(), []int64{id})
	if err == nil && n == 0 {
		err = store.ErrNotFound
	}
	a.deleted(w, r, "request", n, err)
}

// deleteRequests deletes a selection. An ID that is gone already is no
// error: the caller wants it gone, and another analyst may have been faster.
func (a *api) deleteRequests(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs *[]int64 `json:"ids"`
	}
	if !decode(w, r, &in, false) {
		return
	}
	if in.IDs == nil || len(*in.IDs) == 0 || len(*in.IDs) > store.MaxListRequests {
		writeError(w, http.StatusBadRequest, "invalid", "ids must name 1 to "+strconv.Itoa(store.MaxListRequests)+" requests")
		return
	}
	for _, id := range *in.IDs {
		if id < 1 || id > maxID {
			writeError(w, http.StatusBadRequest, "invalid", "ids must be IDs of requests")
			return
		}
	}
	n, err := a.groups.DeleteRequests(r.Context(), *in.IDs)
	a.deleted(w, r, "selection", n, err)
}
