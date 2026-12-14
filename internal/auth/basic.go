// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package auth implements the sign-in of the web UI: HTTP Basic
// authentication with one account and a throttle for failed attempts. The
// capture listener never uses it, so that it never asks a client for
// credentials.
package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/Koebes26/skopos/internal/forwarded"
)

// Defaults for the throttle: ten attempts at once, then one every 30 seconds
// per client address.
const (
	DefaultBurst      = 10
	DefaultInterval   = 30 * time.Second
	DefaultMaxEntries = 4096
)

const challenge = `Basic realm="Skopos", charset="UTF-8"`

// Basic checks HTTP Basic credentials against one account.
type Basic struct {
	user     [sha256.Size]byte
	password [sha256.Size]byte
	throttle *Throttle
	proxies  *forwarded.Trust
	logger   *slog.Logger
}

// NewBasic returns a check for the account user and password. Both are
// stored as SHA-256 digests only, so that the comparison takes the same time
// whatever the length of a guess. The throttle counts failed attempts per
// client: the address a trusted proxy of proxies reported, otherwise the
// peer. Behind a proxy, all clients would otherwise share one count, and
// anyone could lock the analysts out. proxies may be nil.
func NewBasic(user, password string, throttle *Throttle, proxies *forwarded.Trust, logger *slog.Logger) *Basic {
	if user == "" || password == "" || throttle == nil || logger == nil {
		panic("auth: user, password, throttle and logger are required")
	}
	return &Basic{
		user:     sha256.Sum256([]byte(user)),
		password: sha256.Sum256([]byte(password)),
		throttle: throttle,
		proxies:  proxies,
		logger:   logger,
	}
}

// Middleware lets a request through to next only with valid credentials.
func (b *Basic) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok {
			// No guess was made, so the throttle is not touched. This is
			// the first request of every browser session.
			unauthorized(w)
			return
		}
		addr, ok := b.proxies.ClientOf(r)
		var client netip.Prefix
		if ok {
			client, ok = AddrKey(addr)
		}
		if !ok {
			// Every connection of a TCP listener has an IP address. Fail
			// closed if that ever changes.
			unauthorized(w)
			return
		}
		if wait, ok := b.throttle.Take(client); !ok {
			b.logger.LogAttrs(r.Context(), slog.LevelDebug, "sign-in refused by throttle",
				slog.String("client", client.String()))
			w.Header().Set("Retry-After", strconv.FormatInt(int64((wait+time.Second-1)/time.Second), 10))
			http.Error(w, "too many failed sign-in attempts", http.StatusTooManyRequests)
			return
		}
		if !b.valid(user, password) {
			b.logger.LogAttrs(r.Context(), slog.LevelWarn, "sign-in failed",
				slog.String("client", client.String()))
			unauthorized(w)
			return
		}
		b.throttle.Reset(client)
		next.ServeHTTP(w, r)
	})
}

func (b *Basic) valid(user, password string) bool {
	u := sha256.Sum256([]byte(user))
	p := sha256.Sum256([]byte(password))
	// Both comparisons always run, so that the time does not tell whether
	// the user name was right.
	userOK := subtle.ConstantTimeCompare(u[:], b.user[:])
	passwordOK := subtle.ConstantTimeCompare(p[:], b.password[:])
	return userOK&passwordOK == 1
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", challenge)
	http.Error(w, "401 Unauthorized", http.StatusUnauthorized)
}
