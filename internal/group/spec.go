// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package group holds the rules of groups: which settings are valid, which
// group takes a request, how many requests a capture window still records
// and what a group answers. The store keeps groups; this package decides
// with them.
package group

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Koebes26/skopos/internal/store"
)

// Limits of the settings of a group.
const (
	MaxPrefixBytes = 1024
	MaxHostBytes   = 260
)

// CheckSpec checks the settings of a group and returns them normalized: the
// path prefix without a trailing slash, the host in lower case without the
// default port. Every error wraps store.ErrInvalid.
func CheckSpec(spec store.GroupSpec) (store.GroupSpec, error) {
	var err error
	if spec.PathPrefix, err = NormalizePrefix(spec.PathPrefix); err != nil {
		return spec, err
	}
	if spec.Host, err = NormalizeHost(spec.Host); err != nil {
		return spec, err
	}
	if spec.Limit < store.MinLimit || spec.Limit > store.MaxLimit {
		return spec, invalid("limit must be from %d to %d", store.MinLimit, store.MaxLimit)
	}
	if err := CheckResponse(spec.Response); err != nil {
		return spec, err
	}
	// The store checks again what it cannot keep faithfully.
	return spec, spec.Check()
}

// InvalidError is a setting that the rules of groups refuse. Its message is
// a fixed sentence that never repeats the setting, so that it can be shown
// to a client as it is.
type InvalidError struct {
	Msg string
}

func (e *InvalidError) Error() string { return store.ErrInvalid.Error() + ": " + e.Msg }

// Unwrap makes the error match store.ErrInvalid.
func (e *InvalidError) Unwrap() error { return store.ErrInvalid }

// invalid formats a message from constants of this package only: no
// argument may come from a setting.
func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// NormalizePrefix checks a path prefix and removes a trailing slash, so that
// "/test/" and "/test" are the same prefix. A prefix is compared with the
// decoded path of a request, so it is written decoded: "%" is refused,
// because a reader could not tell whether "%41" means "A" or the three
// characters. Empty segments and the segments "." and ".." are refused,
// because the path of a request is not cleaned before it is compared.
func NormalizePrefix(p string) (string, error) {
	switch {
	case p == "" || p[0] != '/':
		return "", invalid("path prefix must start with /")
	case len(p) > MaxPrefixBytes:
		return "", invalid("path prefix must not be longer than %d bytes", MaxPrefixBytes)
	case !utf8.ValidString(p):
		return "", invalid("path prefix must be valid UTF-8")
	case strings.ContainsAny(p, "?#%"):
		return "", invalid("path prefix must not contain ?, # or %%")
	case strings.IndexFunc(p, invisible) >= 0:
		return "", invalid("path prefix must not contain control or format characters")
	case strings.Contains(p, "//"):
		return "", invalid("path prefix must not contain empty segments")
	}
	if p != "/" {
		p = strings.TrimSuffix(p, "/")
	}
	for seg := range strings.SplitSeq(p[1:], "/") {
		if seg == "." || seg == ".." {
			return "", invalid("path prefix must not contain the segments . or ..")
		}
	}
	return p, nil
}

// NormalizeHost checks the host of a group and returns it in lower case
// without a default port, 80 or 443: a group names a host, and catches it
// on both listeners, where a request loses the default port of its own
// scheme. An empty host stands for any host. A
// trailing dot stays: "example.com." is a different Host header, and a
// group without a host catches it. Only ASCII letters are lowered, because
// Unicode case folding would turn characters such as the Kelvin sign into
// ASCII and accept a host that was never written in ASCII.
func NormalizeHost(h string) (string, error) {
	if h == "" {
		return "", nil
	}
	if len(h) > MaxHostBytes {
		return "", invalid("host must not be longer than %d bytes", MaxHostBytes)
	}
	h = string(lowerASCII([]byte(h)))
	name, port := h, ""
	if strings.HasPrefix(h, "[") {
		end := strings.IndexByte(h, ']')
		if end < 0 {
			return "", invalid("host has an unclosed [")
		}
		name, port = h[:end+1], h[end+1:]
		addr, err := netip.ParseAddr(name[1 : len(name)-1])
		if err != nil || !addr.Is6() || addr.Zone() != "" {
			return "", invalid("host in brackets must be an IPv6 address without zone")
		}
	} else {
		if i := strings.IndexByte(h, ':'); i >= 0 {
			name, port = h[:i], h[i:]
		}
		if name == "" {
			return "", invalid("host name is empty")
		}
		for i := range len(name) {
			if !hostByte(name[i]) {
				return "", invalid("host must consist of letters, digits, '-', '_' and '.'")
			}
		}
	}
	if port != "" {
		n, err := strconv.ParseUint(strings.TrimPrefix(port, ":"), 10, 16)
		// A leading zero would give one port a second spelling.
		if !strings.HasPrefix(port, ":") || err != nil || n == 0 || port[1] == '0' {
			return "", invalid("port must be a number from 1 to 65535")
		}
		if n == 80 || n == 443 {
			port = ""
		}
	}
	return name + port, nil
}

// invisible reports control characters and format characters such as
// bidirectional controls and zero-width spaces. A prefix with one of them
// would look like a different prefix in the UI and in logs.
func invisible(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
}

func hostByte(c byte) bool {
	return 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.'
}
