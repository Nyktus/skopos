// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"

	"github.com/Koebes26/skopos/internal/store"
)

// Defaults of a new group.
const (
	DefaultLimit  = 25
	DefaultStatus = http.StatusOK
)

const (
	conflictGroup = "a group with this path prefix and host exists, or the number of groups is at its limit"
	conflictOrder = "the order must name every group exactly once"
)

type groupJSON struct {
	ID         int64        `json:"id"`
	Position   int          `json:"position"`
	PathPrefix string       `json:"path_prefix"`
	Host       string       `json:"host"`
	Limit      int          `json:"limit"`
	Response   responseJSON `json:"response"`
	CreatedAt  apiTime      `json:"created_at"`
	Running    bool         `json:"running"`
	Window     *windowJSON  `json:"window"`
	LastStop   *string      `json:"last_stop"`
	// LastWindow is the newest capture window while the group is stopped.
	LastWindow *windowJSON `json:"last_window"`
	Requests   int64       `json:"requests"`
}

type responseJSON struct {
	Responder string       `json:"responder"`
	Status    int          `json:"status"`
	Headers   []headerJSON `json:"headers"`
	Body      []byte       `json:"body"`
}

type headerJSON struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type windowJSON struct {
	ID         int64    `json:"id"`
	StartedAt  apiTime  `json:"started_at"`
	StoppedAt  *apiTime `json:"stopped_at"`
	StopReason *string  `json:"stop_reason"`
	Limit      int      `json:"limit"`
	Captured   int      `json:"captured"`
}

func groupOf(g store.Group, requests int64) groupJSON {
	out := groupJSON{
		ID: g.ID, Position: g.Position, PathPrefix: g.PathPrefix, Host: g.Host, Limit: g.Limit,
		Response: responseJSON{
			Responder: string(g.Response.Responder),
			Status:    g.Response.Status,
			Headers:   make([]headerJSON, 0, len(g.Response.Headers)),
			Body:      g.Response.Body,
		},
		CreatedAt: timeOf(g.CreatedAt),
		Running:   g.Running(),
		LastStop:  optString(string(g.LastStop())),
		Requests:  requests,
	}
	if out.Response.Body == nil {
		out.Response.Body = []byte{}
	}
	for _, h := range g.Response.Headers {
		out.Response.Headers = append(out.Response.Headers, headerJSON(h))
	}
	if g.Window != nil {
		w := windowOf(*g.Window)
		out.Window = &w
	}
	if g.LastWindow != nil {
		w := windowOf(*g.LastWindow)
		out.LastWindow = &w
	}
	return out
}

func windowOf(w store.Window) windowJSON {
	return windowJSON{
		ID: w.ID, StartedAt: timeOf(w.StartedAt), StoppedAt: optTime(w.StoppedAt),
		StopReason: optString(string(w.StopReason)), Limit: w.Limit, Captured: w.Captured,
	}
}

func optString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// groupInput is the body of creating or changing a group. Pointers tell a
// missing member from a zero value: a change must name every setting, so
// that a forgotten host does not turn into "any host".
type groupInput struct {
	PathPrefix *string        `json:"path_prefix"`
	Host       *string        `json:"host"`
	Limit      *int           `json:"limit"`
	Response   *responseInput `json:"response"`
}

type responseInput struct {
	Responder *string        `json:"responder"`
	Status    *int           `json:"status"`
	Headers   *[]headerInput `json:"headers"`
	Body      *[]byte        `json:"body"`
}

type headerInput struct {
	Name  *string `json:"name"`
	Value *string `json:"value"`
}

const msgMissing = "every setting of the group must be given"

// spec turns the input into settings. With defaults, missing settings take
// the defaults of a new group; without, every setting is required.
func (in groupInput) spec(defaults bool) (store.GroupSpec, string) {
	spec := store.GroupSpec{
		Limit:    DefaultLimit,
		Response: store.Response{Responder: store.ResponderStatic, Status: DefaultStatus},
	}
	if in.PathPrefix == nil {
		return spec, "the path prefix is required"
	}
	spec.PathPrefix = *in.PathPrefix
	if !defaults && (in.Host == nil || in.Limit == nil || in.Response == nil) {
		return spec, msgMissing
	}
	if in.Host != nil {
		spec.Host = *in.Host
	}
	if in.Limit != nil {
		spec.Limit = *in.Limit
	}
	if r := in.Response; r != nil {
		if r.Responder == nil || r.Status == nil || r.Headers == nil || r.Body == nil {
			return spec, "every setting of the response must be given"
		}
		spec.Response.Responder = store.Responder(*r.Responder)
		spec.Response.Status = *r.Status
		spec.Response.Body = *r.Body
		for _, h := range *r.Headers {
			if h.Name == nil || h.Value == nil {
				return spec, "every header needs a name and a value"
			}
			spec.Response.Headers = append(spec.Response.Headers, store.Header{Name: *h.Name, Value: *h.Value})
		}
	}
	return spec, ""
}

func (a *api) listGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := a.st.Groups(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	counts, err := a.st.GroupRequestCounts(r.Context())
	if err != nil {
		a.internal(w, r, err)
		return
	}
	out := make([]groupJSON, 0, len(groups))
	for _, g := range groups {
		out = append(out, groupOf(g, counts[g.ID]))
	}
	writeJSON(w, http.StatusOK, struct {
		Groups []groupJSON `json:"groups"`
	}{out})
}

// group reads one group with its count of requests.
func (a *api) group(r *http.Request, id int64) (groupJSON, error) {
	groups, err := a.st.Groups(r.Context())
	if err != nil {
		return groupJSON{}, err
	}
	for _, g := range groups {
		if g.ID == id {
			counts, err := a.st.GroupRequestCounts(r.Context())
			if err != nil {
				return groupJSON{}, err
			}
			return groupOf(g, counts[g.ID]), nil
		}
	}
	return groupJSON{}, store.ErrNotFound
}

func (a *api) getGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	g, err := a.group(r, id)
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, g)
}

type changedGroup struct {
	Group          groupJSON `json:"group"`
	CaptureUpdated bool      `json:"capture_updated"`
}

type changed struct {
	CaptureUpdated bool `json:"capture_updated"`
}

// answerGroup sends a group after a change that the store accepted.
func (a *api) answerGroup(w http.ResponseWriter, r *http.Request, status int, id int64, captureUpdated bool) {
	g, err := a.group(r, id)
	if err != nil {
		// The group may have been deleted right after the change.
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, status, changedGroup{Group: g, CaptureUpdated: captureUpdated})
}

func (a *api) createGroup(w http.ResponseWriter, r *http.Request) {
	var in groupInput
	if !decode(w, r, &in, false) {
		return
	}
	spec, msg := in.spec(true)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "invalid", msg)
		return
	}
	g, err := a.groups.Create(r.Context(), spec)
	updated, err := a.applied(r, err)
	if err != nil {
		a.fail(w, r, err, conflictGroup)
		return
	}
	a.answerGroup(w, r, http.StatusCreated, g.ID, updated)
}

func (a *api) updateGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in groupInput
	if !decode(w, r, &in, false) {
		return
	}
	spec, msg := in.spec(false)
	if msg != "" {
		writeError(w, http.StatusBadRequest, "invalid", msg)
		return
	}
	_, err := a.groups.Update(r.Context(), id, spec)
	updated, err := a.applied(r, err)
	if err != nil {
		a.fail(w, r, err, conflictGroup)
		return
	}
	a.answerGroup(w, r, http.StatusOK, id, updated)
}

func (a *api) deleteGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	n, err := a.groups.Delete(r.Context(), id)
	updated, err := a.applied(r, err)
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		DeletedRequests int64 `json:"deleted_requests"`
		CaptureUpdated  bool  `json:"capture_updated"`
	}{n, updated})
}

func (a *api) reorderGroups(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs *[]int64 `json:"ids"`
	}
	if !decode(w, r, &in, false) {
		return
	}
	if in.IDs == nil {
		writeError(w, http.StatusBadRequest, "invalid", "the order is required")
		return
	}
	if len(*in.IDs) > store.MaxGroups {
		writeError(w, http.StatusConflict, "conflict", conflictOrder)
		return
	}
	updated, err := a.applied(r, a.groups.Reorder(r.Context(), *in.IDs))
	if err != nil {
		a.fail(w, r, err, conflictOrder)
		return
	}
	writeJSON(w, http.StatusOK, changed{updated})
}

func (a *api) startGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	_, err := a.groups.Start(r.Context(), id)
	updated, err := a.applied(r, err)
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	a.answerGroup(w, r, http.StatusOK, id, updated)
}

func (a *api) stopGroup(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok || !decode(w, r, &struct{}{}, true) {
		return
	}
	updated, err := a.applied(r, a.groups.Stop(r.Context(), id))
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	a.answerGroup(w, r, http.StatusOK, id, updated)
}

func (a *api) startAll(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}, true) {
		return
	}
	updated, err := a.applied(r, a.groups.StartAll(r.Context()))
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, changed{updated})
}

func (a *api) stopAll(w http.ResponseWriter, r *http.Request) {
	if !decode(w, r, &struct{}{}, true) {
		return
	}
	updated, err := a.applied(r, a.groups.StopAll(r.Context()))
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, changed{updated})
}
