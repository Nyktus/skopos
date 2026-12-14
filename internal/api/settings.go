// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/Koebes26/skopos/internal/forwarded"
	"github.com/Koebes26/skopos/internal/store"
)

// settingsJSON are the settings of the instance. TrustedProxies come from
// the environment and are shown only; a client cannot send them.
type settingsJSON struct {
	JA4            bool        `json:"ja4"`
	TrustedProxies proxiesJSON `json:"trusted_proxies"`
}

// proxiesJSON are the trusted proxies of each role. Capture is null without
// the capture role in this process.
type proxiesJSON struct {
	Capture *trustJSON `json:"capture"`
	UI      *trustJSON `json:"ui"`
}

// trustJSON is the configuration of one role: no ranges means that no
// forwarding header is believed. Fields are the fields besides the header
// that are believed for scheme and host: x-forwarded-proto and
// x-forwarded-host, where configured.
type trustJSON struct {
	Ranges []string `json:"ranges"`
	Header string   `json:"header"`
	Fields []string `json:"fields"`
}

func trustOf(t *forwarded.Trust) *trustJSON {
	if t == nil {
		return nil
	}
	out := &trustJSON{Ranges: make([]string, 0, len(t.Ranges)), Header: t.Header, Fields: []string{}}
	if t.Proto {
		out.Fields = append(out.Fields, forwarded.XForwardedProto)
	}
	if t.Host {
		out.Fields = append(out.Fields, forwarded.XForwardedHost)
	}
	for _, r := range t.Ranges {
		out.Ranges = append(out.Ranges, r.String())
	}
	return out
}

// settingsInput are the settings a client sends. Every setting is
// required, so that a client that does not know a newer one cannot turn it
// off by leaving it out.
type settingsInput struct {
	JA4 *bool `json:"ja4"`
}

type changedSettings struct {
	Settings       settingsJSON `json:"settings"`
	CaptureUpdated bool         `json:"capture_updated"`
}

func (a *api) getSettings(w http.ResponseWriter, r *http.Request) {
	s, err := a.st.Settings(r.Context())
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	writeJSON(w, http.StatusOK, settingsJSON{JA4: s.JA4, TrustedProxies: a.proxies})
}

func (a *api) updateSettings(w http.ResponseWriter, r *http.Request) {
	var in settingsInput
	if !decode(w, r, &in, false) {
		return
	}
	if in.JA4 == nil {
		writeError(w, http.StatusBadRequest, "invalid", "every setting is required: ja4")
		return
	}
	s, err := a.st.UpdateSettings(r.Context(), store.Settings{JA4: *in.JA4})
	if err != nil {
		a.fail(w, r, err, "")
		return
	}
	updated := true
	if a.settingsChanged != nil {
		// The change stays, also when the capture role cannot take it
		// over; it does not end with the request either, like a change
		// of the groups.
		if err := a.settingsChanged(context.WithoutCancel(r.Context())); err != nil {
			a.logger.LogAttrs(r.Context(), slog.LevelError, "capture not updated after a change of the settings",
				slog.String("pattern", r.Pattern), slog.String("error", err.Error()))
			updated = false
		}
	}
	writeJSON(w, http.StatusOK, changedSettings{Settings: settingsJSON{JA4: s.JA4, TrustedProxies: a.proxies}, CaptureUpdated: updated})
}
