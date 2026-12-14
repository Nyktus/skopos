// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/Koebes26/skopos/internal/store"
)

// settingsJSON are the settings of the instance.
type settingsJSON struct {
	JA4 bool `json:"ja4"`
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
	writeJSON(w, http.StatusOK, settingsJSON{JA4: s.JA4})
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
	writeJSON(w, http.StatusOK, changedSettings{Settings: settingsJSON{JA4: s.JA4}, CaptureUpdated: updated})
}
