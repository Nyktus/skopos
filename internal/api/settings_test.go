// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/Koebes26/skopos/internal/forwarded"
)

func TestSettings(t *testing.T) {
	e := newEnv(t)
	var got settingsJSON
	e.want(http.StatusOK, http.MethodGet, "/api/settings", "", &got)
	if !got.JA4 {
		t.Errorf("defaults = %+v, want ja4 on", got)
	}
	if c, u := got.TrustedProxies.Capture, got.TrustedProxies.UI; c == nil || u == nil ||
		!slices.Equal(c.Ranges, []string{"10.0.0.0/8", "2001:db8::/32"}) || c.Header != "forwarded" ||
		u.Ranges == nil || len(u.Ranges) != 0 || u.Header != "x-forwarded-for" || c.Fields == nil || len(c.Fields) != 0 {
		t.Errorf("trusted proxies = %+v", got.TrustedProxies)
	}
	both := trustOf(&forwarded.Trust{Header: forwarded.XForwardedFor, Proto: true, Host: true})
	if !slices.Equal(both.Fields, []string{"x-forwarded-proto", "x-forwarded-host"}) {
		t.Errorf("fields = %q", both.Fields)
	}

	var ch changedSettings
	e.want(http.StatusOK, http.MethodPut, "/api/settings", `{"ja4":false}`, &ch)
	if ch.Settings.JA4 || !ch.CaptureUpdated || e.settingsReloads.Load() != 1 {
		t.Errorf("update = %+v after %d reloads", ch, e.settingsReloads.Load())
	}
	if s, err := e.st.Settings(t.Context()); err != nil || s.JA4 {
		t.Errorf("stored settings = %+v, %v", s, err)
	}
	e.want(http.StatusOK, http.MethodGet, "/api/settings", "", &got)
	if got.JA4 {
		t.Errorf("settings after the update = %+v", got)
	}

	// A change the capture role cannot take over stays, with a warning.
	e.failReload.Store(true)
	e.want(http.StatusOK, http.MethodPut, "/api/settings", `{"ja4":true}`, &ch)
	if !ch.Settings.JA4 || ch.CaptureUpdated {
		t.Errorf("update with a failing capture = %+v", ch)
	}
	if s, _ := e.st.Settings(t.Context()); !s.JA4 {
		t.Error("the change did not stay")
	}
}

func TestSettingsInput(t *testing.T) {
	e := newEnv(t)
	// The trusted proxies come from the environment only.
	e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPut, "/api/settings",
		`{"ja4":true,"trusted_proxies":{"capture":{"ranges":["0.0.0.0/1"],"header":"x-forwarded-for"}}}`)
	for _, body := range []string{`{"ja4":"true"}`, `{"ja4":1}`, `{"ja4":true,"ja4":false}`, `{"ja4":true,"other":1}`, `[true]`, `{"JA4":true}`} {
		e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPut, "/api/settings", body)
	}
	// A setting left out is not turned off: every setting is required.
	for _, body := range []string{`{}`, `{"ja4":null}`} {
		e.wantError(http.StatusBadRequest, "invalid", http.MethodPut, "/api/settings", body)
	}
	e.wantError(http.StatusBadRequest, "malformed_json", http.MethodPut, "/api/settings", "")
	if s, _ := e.st.Settings(t.Context()); !s.JA4 || e.settingsReloads.Load() != 0 {
		t.Errorf("a refused update changed the settings: %+v, %d reloads", s, e.settingsReloads.Load())
	}
	for _, m := range []string{http.MethodPost, http.MethodDelete, http.MethodPatch} {
		e.wantError(http.StatusNotFound, "not_found", m, "/api/settings", `{"ja4":false}`)
	}
	// A form cannot change the settings.
	r := e.do(http.MethodPut, "/api/settings", `{"ja4":false}`)
	if r.Code != http.StatusOK {
		t.Fatal(r.Body)
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/settings", strings.NewReader("ja4=true"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form: status %d", w.Code)
	}
	if s, _ := e.st.Settings(t.Context()); s.JA4 {
		t.Errorf("settings = %+v after a form", s)
	}
}
