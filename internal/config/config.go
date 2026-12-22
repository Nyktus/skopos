// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package config reads and checks the configuration of Skopos. It is the only
// package that reads the environment, so that every setting is documented and
// validated in one place.
package config

import (
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Nyktus/skopos/internal/forwarded"
	"github.com/Nyktus/skopos/internal/store"
	"github.com/Nyktus/skopos/internal/tlsca"
)

// Prefix is the common prefix of all environment variables of Skopos. A
// variable with this prefix that Load does not know is an error, so that a
// typo cannot silently switch off a limit.
const Prefix = "SKOPOS_"

// Names of the environment variables.
const (
	EnvRoles                    = "SKOPOS_ROLES"
	EnvCaptureHTTPAddr          = "SKOPOS_CAPTURE_HTTP_ADDR"
	EnvCaptureHTTPSAddr         = "SKOPOS_CAPTURE_HTTPS_ADDR"
	EnvCaptureTLSMinVersion     = "SKOPOS_CAPTURE_TLS_MIN_VERSION"
	EnvCaptureCAName            = "SKOPOS_CAPTURE_CA_NAME"
	EnvUIAddr                   = "SKOPOS_UI_ADDR"
	EnvUIHosts                  = "SKOPOS_UI_HOSTS"
	EnvAdminUser                = "SKOPOS_ADMIN_USER"
	EnvAdminPassword            = "SKOPOS_ADMIN_PASSWORD"      //nolint:gosec // G101: the name of a variable, not a credential
	EnvAdminPasswordFile        = "SKOPOS_ADMIN_PASSWORD_FILE" //nolint:gosec // G101: the name of a variable, not a credential
	EnvDataDir                  = "SKOPOS_DATA_DIR"
	EnvLogLevel                 = "SKOPOS_LOG_LEVEL"
	EnvLogFormat                = "SKOPOS_LOG_FORMAT"
	EnvShutdownTimeout          = "SKOPOS_SHUTDOWN_TIMEOUT"
	EnvCaptureMaxHeaderBytes    = "SKOPOS_CAPTURE_MAX_HEADER_BYTES"
	EnvCaptureMaxBodyBytes      = "SKOPOS_CAPTURE_MAX_BODY_BYTES"
	EnvCaptureReadHeaderTimeout = "SKOPOS_CAPTURE_READ_HEADER_TIMEOUT"
	EnvCaptureReadTimeout       = "SKOPOS_CAPTURE_READ_TIMEOUT"
	EnvCaptureWriteTimeout      = "SKOPOS_CAPTURE_WRITE_TIMEOUT"
	EnvCaptureMaxReadBytes      = "SKOPOS_CAPTURE_MAX_READ_BYTES"
	EnvCaptureMaxConnections    = "SKOPOS_CAPTURE_MAX_CONNECTIONS"
	EnvQueueSize                = "SKOPOS_QUEUE_SIZE"
	EnvQueueMaxBytes            = "SKOPOS_QUEUE_MAX_BYTES"
	EnvMaxStorageBytes          = "SKOPOS_MAX_STORAGE_BYTES"
	EnvCaptureTrustedProxies    = "SKOPOS_CAPTURE_TRUSTED_PROXIES"
	EnvCaptureProxyHeader       = "SKOPOS_CAPTURE_PROXY_HEADER"
	EnvUITrustedProxies         = "SKOPOS_UI_TRUSTED_PROXIES"
	EnvUIProxyHeader            = "SKOPOS_UI_PROXY_HEADER"
	EnvCaptureProxyFields       = "SKOPOS_CAPTURE_PROXY_FIELDS"
)

// HeaderSlack is what net/http reads beyond MaxHeaderBytes before it gives
// up on a head (http.Server.initialReadLimitSize), and so what a capture
// connection may hold before its handler runs.
const HeaderSlack = 4 << 10

// Password rules. The minimum follows NIST SP 800-63B-4 for passwords that are
// the only factor. The maximum bounds the work of every comparison.
const (
	MinPasswordLength = 15
	MaxPasswordBytes  = 256
	maxUserBytes      = 64
	maxPasswordFile   = 4 << 10
)

// Role is a part of Skopos that a process runs.
type Role string

// The roles of Skopos.
const (
	RoleCapture Role = "capture"
	RoleUI      Role = "ui"
)

// LogFormat selects the encoding of log lines.
type LogFormat string

// The supported log formats.
const (
	LogFormatJSON LogFormat = "json"
	LogFormatText LogFormat = "text"
)

// Off is the value that switches a listener off.
const Off = "off"

// Capture holds the listeners of the capture role and their limits. They
// keep no connection alive, so there is no idle timeout.
type Capture struct {
	// HTTPAddr and HTTPSAddr are the listen addresses of the HTTP and the
	// HTTPS listener, empty for a listener that is off.
	HTTPAddr  string
	HTTPSAddr string
	// TLSMinVersion is the oldest version of TLS the HTTPS listener
	// accepts, a constant of crypto/tls.
	TLSMinVersion uint16
	// CAName is the common name of a CA that the HTTPS listener creates,
	// empty for the neutral default. A CA that exists keeps its name.
	CAName         string
	MaxHeaderBytes int
	// MaxBodyBytes is how many bytes of a body are stored.
	MaxBodyBytes int64
	// MaxReadBytes is how many bytes of a body are read to learn its size;
	// the bytes beyond MaxBodyBytes are discarded.
	MaxReadBytes      int64
	MaxConnections    int
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
}

// MaxRequestBytes is the most memory one captured request takes: its head
// with what net/http reads beyond the limit, its stored body, the trailing
// bytes kept after it and, over TLS, the server name and protocols of its
// ClientHello.
func (c Capture) MaxRequestBytes() int64 {
	n := int64(c.MaxHeaderBytes) + HeaderSlack + c.MaxBodyBytes + store.MaxTrailingBytes
	if c.HTTPSAddr != "" {
		n += store.MaxTLSBytes
	}
	return n
}

// Queue bounds the captured requests that wait for the store.
type Queue struct {
	Size     int
	MaxBytes int64
}

// UI holds the settings of the web UI listener.
type UI struct {
	Addr string
	// Hosts are the host names that the UI answers to, in lower case and
	// without a port. Requests with any other Host header are rejected.
	Hosts []string
}

// Admin is the one account of the web UI.
type Admin struct {
	User string
	// Password is empty when sign-in is disabled. That is only allowed when
	// the UI listens on loopback.
	Password string
}

// Proxies are the trusted proxies of each role. Each role has its own,
// because capture and UI usually sit behind different proxies, and a proxy
// trusted by one must not be believed by the other.
type Proxies struct {
	Capture forwarded.Trust
	UI      forwarded.Trust
}

// Config is the checked configuration of one process.
type Config struct {
	Roles   []Role
	Capture Capture
	Proxies Proxies
	Queue   Queue
	// MaxStorageBytes bounds the captured bytes the store keeps.
	MaxStorageBytes int64
	UI              UI
	Admin           Admin
	DataDir         string
	LogLevel        slog.Level
	LogFormat       LogFormat
	ShutdownTimeout time.Duration
}

// Has reports whether the process runs role r.
func (c *Config) Has(r Role) bool {
	return slices.Contains(c.Roles, r)
}

// SignInRequired reports whether the UI asks for credentials.
func (c *Config) SignInRequired() bool {
	return c.Admin.Password != ""
}

// FromEnvironment loads the configuration from the environment of the
// process.
func FromEnvironment() (*Config, error) {
	return Load(os.Environ(), os.Open)
}

// Load checks the variables in environ, given as "KEY=value" like
// os.Environ, and returns the configuration. open opens the password file;
// tests replace it. All problems are reported together, so that an operator
// can fix them in one go. Error messages never contain the password.
func Load(environ []string, open func(string) (*os.File, error)) (*Config, error) {
	p := parser{env: map[string]string{}}
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(k, Prefix) {
			continue
		}
		p.env[k] = v
	}
	for _, k := range sortedKeys(p.env) {
		if !slices.Contains(known, k) {
			p.errorf("%s is not a known setting; check the name for a typo", k)
		}
	}

	c := &Config{
		Roles: p.roles(EnvRoles),
		Capture: Capture{
			HTTPAddr:          p.optionalAddr(EnvCaptureHTTPAddr, ""),
			HTTPSAddr:         p.optionalAddr(EnvCaptureHTTPSAddr, ":8443"),
			TLSMinVersion:     p.tlsVersion(EnvCaptureTLSMinVersion, tls.VersionTLS12),
			CAName:            p.caName(EnvCaptureCAName),
			MaxHeaderBytes:    int(p.bytes(EnvCaptureMaxHeaderBytes, 64<<10, 1<<10, 1<<20)),
			MaxBodyBytes:      p.bytes(EnvCaptureMaxBodyBytes, 1<<20, 0, 64<<20),
			MaxReadBytes:      p.bytes(EnvCaptureMaxReadBytes, 16<<20, 0, 1<<30),
			MaxConnections:    int(p.number(EnvCaptureMaxConnections, 256, 1, 65535)),
			ReadHeaderTimeout: p.duration(EnvCaptureReadHeaderTimeout, 10*time.Second),
			ReadTimeout:       p.duration(EnvCaptureReadTimeout, 30*time.Second),
			WriteTimeout:      p.duration(EnvCaptureWriteTimeout, 30*time.Second),
		},
		Proxies: Proxies{
			Capture: p.proxyFields(p.proxies(EnvCaptureTrustedProxies, EnvCaptureProxyHeader), EnvCaptureTrustedProxies, EnvCaptureProxyFields),
			UI:      p.proxies(EnvUITrustedProxies, EnvUIProxyHeader),
		},
		Queue: Queue{
			Size:     int(p.number(EnvQueueSize, 1000, 1, 1_000_000)),
			MaxBytes: p.bytes(EnvQueueMaxBytes, 64<<20, 1<<20, 4<<30),
		},
		MaxStorageBytes: p.bytes(EnvMaxStorageBytes, 1<<30, 1<<20, 1<<40),
		UI: UI{
			Addr:  p.addr(EnvUIAddr, "127.0.0.1:9090"),
			Hosts: p.hosts(EnvUIHosts, "localhost,127.0.0.1,::1"),
		},
		Admin: Admin{
			User:     p.user(EnvAdminUser, "admin"),
			Password: p.password(open),
		},
		DataDir:         p.dataDir(EnvDataDir, "/data"),
		LogLevel:        p.logLevel(EnvLogLevel),
		LogFormat:       p.logFormat(EnvLogFormat),
		ShutdownTimeout: p.duration(EnvShutdownTimeout, 10*time.Second),
	}

	if c.Capture.ReadHeaderTimeout > c.Capture.ReadTimeout {
		p.errorf("%s must not be longer than %s", EnvCaptureReadHeaderTimeout, EnvCaptureReadTimeout)
	}
	if c.Capture.MaxReadBytes < c.Capture.MaxBodyBytes {
		p.errorf("%s must not be smaller than %s: the stored part of a body is read first", EnvCaptureMaxReadBytes, EnvCaptureMaxBodyBytes)
	}
	if c.Queue.MaxBytes < c.Capture.MaxRequestBytes() {
		p.errorf("%s must hold at least one request of the largest size (%d bytes with the head and body limits)",
			EnvQueueMaxBytes, c.Capture.MaxRequestBytes())
	}
	if c.Has(RoleCapture) {
		if c.Capture.HTTPAddr == "" && c.Capture.HTTPSAddr == "" {
			p.errorf("%s and %s are both off: the capture role needs at least one listener", EnvCaptureHTTPAddr, EnvCaptureHTTPSAddr)
		}
		if c.Capture.HTTPAddr != "" && c.Capture.HTTPAddr == c.Capture.HTTPSAddr {
			p.errorf("%s and %s must differ", EnvCaptureHTTPAddr, EnvCaptureHTTPSAddr)
		}
		for _, l := range []struct{ key, addr string }{
			{EnvCaptureHTTPAddr, c.Capture.HTTPAddr}, {EnvCaptureHTTPSAddr, c.Capture.HTTPSAddr},
		} {
			if c.Has(RoleUI) && l.addr != "" && l.addr == c.UI.Addr {
				p.errorf("%s and %s must differ: the capture listener never serves the web UI", l.key, EnvUIAddr)
			}
		}
	}
	if c.Has(RoleUI) && !c.SignInRequired() && !IsLoopback(c.UI.Addr) {
		p.errorf("the web UI listens on %s, which is not loopback only: set %s or %s, or listen on 127.0.0.1, ::1 or localhost",
			strconv.Quote(c.UI.Addr), EnvAdminPassword, EnvAdminPasswordFile)
	}

	if len(p.errs) > 0 {
		return nil, errors.Join(p.errs...)
	}
	return c, nil
}

// known lists every variable that Load reads.
var known = []string{
	EnvRoles, EnvCaptureHTTPAddr, EnvCaptureHTTPSAddr, EnvCaptureTLSMinVersion, EnvCaptureCAName, EnvUIAddr, EnvUIHosts, EnvAdminUser,
	EnvAdminPassword, EnvAdminPasswordFile, EnvDataDir, EnvLogLevel,
	EnvLogFormat, EnvShutdownTimeout, EnvCaptureMaxHeaderBytes,
	EnvCaptureMaxBodyBytes, EnvCaptureReadHeaderTimeout, EnvCaptureReadTimeout,
	EnvCaptureWriteTimeout, EnvCaptureMaxReadBytes, EnvCaptureMaxConnections,
	EnvQueueSize, EnvQueueMaxBytes, EnvMaxStorageBytes, EnvCaptureTrustedProxies, EnvCaptureProxyHeader,
	EnvUITrustedProxies, EnvUIProxyHeader, EnvCaptureProxyFields,
}

// Names returns the names of all environment variables that Load reads.
func Names() []string {
	return slices.Clone(known)
}

// IsLoopback reports whether a listen address accepts connections from the
// local machine only. An empty host, as in ":9090", listens on every
// interface and is not loopback. Host names other than "localhost" are not
// resolved and count as not loopback.
func IsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

type parser struct {
	env  map[string]string
	errs []error
}

func (p *parser) errorf(format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf(format, args...))
}

// lookup returns the value of key. A variable that is set but empty is an
// error: it usually comes from a template whose value was not filled in, and
// silently falling back to the default would hide that.
func (p *parser) lookup(key string) (string, bool) {
	v, ok := p.env[key]
	if !ok {
		return "", false
	}
	if v == "" {
		p.errorf("%s is set but empty; unset it to use the default", key)
		return "", false
	}
	return v, true
}

func (p *parser) roles(key string) []Role {
	v, ok := p.lookup(key)
	if !ok {
		return []Role{RoleCapture, RoleUI}
	}
	var roles []Role
	for part := range strings.SplitSeq(v, ",") {
		r := Role(strings.TrimSpace(part))
		switch r {
		case RoleCapture, RoleUI:
			if !slices.Contains(roles, r) {
				roles = append(roles, r)
			}
		default:
			p.errorf("%s: unknown role %s; use capture, ui or both separated by a comma", key, strconv.Quote(string(r)))
		}
	}
	return roles
}

func (p *parser) addr(key, def string) string {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		p.errorf("%s: %s is not a listen address such as 127.0.0.1:9090 or :8080", key, strconv.Quote(v))
		return def
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		p.errorf("%s: port %s must be a number from 1 to 65535", key, strconv.Quote(port))
	}
	if host != "" && !validHost(host) {
		p.errorf("%s: host %s is neither an IP address nor a host name", key, strconv.Quote(host))
	}
	return v
}

// optionalAddr reads a listen address that can be switched off with "off";
// an empty result means off.
func (p *parser) optionalAddr(key, def string) string {
	if v, ok := p.env[key]; ok && strings.EqualFold(v, Off) {
		return ""
	}
	if def == "" {
		if _, ok := p.env[key]; !ok {
			return ""
		}
	}
	return p.addr(key, def)
}

// tlsVersion reads a version of TLS from 1.0 to 1.3.
func (p *parser) tlsVersion(key string, def uint16) uint16 {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	switch v {
	case "1.0":
		return tls.VersionTLS10
	case "1.1":
		return tls.VersionTLS11
	case "1.2":
		return tls.VersionTLS12
	case "1.3":
		return tls.VersionTLS13
	default:
		p.errorf("%s: %s is not one of 1.0, 1.1, 1.2, 1.3", key, strconv.Quote(v))
		return def
	}
}

func (p *parser) hosts(key, def string) []string {
	v, ok := p.lookup(key)
	if !ok {
		v = def
	}
	var hosts []string
	for part := range strings.SplitSeq(v, ",") {
		h := strings.ToLower(strings.TrimSpace(part))
		if !validHost(h) {
			p.errorf("%s: %s is not a host name or an IP address without a port", key, strconv.Quote(h))
			continue
		}
		if ip, err := netip.ParseAddr(h); err == nil {
			h = ip.String()
		}
		if !slices.Contains(hosts, h) {
			hosts = append(hosts, h)
		}
	}
	return hosts
}

// proxies reads the trusted proxies of a role: address ranges in CIDR
// notation or single addresses, separated by commas, and the header that
// reports the client. A range that covers every address is refused, so
// that no setting means "believe anyone"; so are ranges with bits set
// beyond the prefix, which usually hide a typo.
func (p *parser) proxies(rangesKey, headerKey string) forwarded.Trust {
	t := forwarded.Trust{Header: forwarded.XForwardedFor}
	if h, ok := p.lookup(headerKey); ok {
		if !isToken(h) || len(h) > 64 {
			p.errorf("%s: %s is not a header field name", headerKey, strconv.Quote(h))
		} else {
			t.Header = strings.ToLower(h)
		}
	}
	v, ok := p.lookup(rangesKey)
	if !ok {
		if _, set := p.env[headerKey]; set {
			p.errorf("%s has no effect without %s", headerKey, rangesKey)
		}
		return t
	}
	for part := range strings.SplitSeq(v, ",") {
		s := strings.TrimSpace(part)
		pr, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			switch {
			case aerr != nil:
				p.errorf("%s: %s is neither an address range such as 10.0.0.0/8 nor an IP address", rangesKey, strconv.Quote(s))
				continue
			case a.Zone() != "":
				p.errorf("%s: %s has a zone; give the address without it", rangesKey, strconv.Quote(s))
				continue
			}
			pr = netip.PrefixFrom(a, a.BitLen())
		}
		switch {
		case pr.Addr().Is4In6():
			p.errorf("%s: %s is an IPv4-mapped IPv6 range; give it as IPv4", rangesKey, strconv.Quote(s))
		case pr.Bits() == 0:
			p.errorf("%s: %s covers every address; name the ranges of the proxies", rangesKey, strconv.Quote(s))
		case pr.Masked() != pr:
			p.errorf("%s: %s has bits set beyond the prefix; did you mean %s?", rangesKey, strconv.Quote(s), pr.Masked())
		case slices.Contains(t.Ranges, pr):
		default:
			t.Ranges = append(t.Ranges, pr)
		}
	}
	if len(t.Ranges) > forwarded.MaxRanges {
		p.errorf("%s: at most %d ranges", rangesKey, forwarded.MaxRanges)
	}
	return t
}

// proxyFields reads which fields besides the client a trusted proxy of the
// capture role is believed for: X-Forwarded-Proto and X-Forwarded-Host,
// separated by commas. None by default, because a proxy that does not set
// them passes on what the client sent. With Forwarded, scheme and host come
// from its own element, so the setting would mean nothing there.
func (p *parser) proxyFields(t forwarded.Trust, rangesKey, key string) forwarded.Trust {
	v, ok := p.lookup(key)
	if !ok {
		return t
	}
	switch {
	case !t.Enabled():
		p.errorf("%s has no effect without %s", key, rangesKey)
		return t
	case t.Header == forwarded.Forwarded:
		p.errorf("%s has no effect with Forwarded, which reports scheme and host in its own element", key)
		return t
	}
	for part := range strings.SplitSeq(v, ",") {
		switch f := strings.ToLower(strings.TrimSpace(part)); f {
		case forwarded.XForwardedProto:
			t.Proto = true
		case forwarded.XForwardedHost:
			t.Host = true
		default:
			p.errorf("%s: %s is not one of X-Forwarded-Proto, X-Forwarded-Host", key, strconv.Quote(f))
		}
	}
	return t
}

// isToken reports whether s is a token of RFC 9110, as a field name is.
func isToken(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if !isASCIIAlnum(rune(c)) && !strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			return false
		}
	}
	return true
}

// validHost accepts an IP address or a DNS name made of letters, digits,
// hyphens and dots. Wildcards, ports and zones are rejected.
func validHost(h string) bool {
	if ip, err := netip.ParseAddr(h); err == nil {
		return ip.Zone() == ""
	}
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !isASCIIAlnum(r) && r != '-' {
				return false
			}
		}
	}
	return true
}

func isASCIIAlnum(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
}

func (p *parser) user(key, def string) string {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	// RFC 7617: the user-id must not contain a colon, and neither part may
	// contain control characters.
	switch {
	case len(v) > maxUserBytes:
		p.errorf("%s must not be longer than %d bytes", key, maxUserBytes)
	case strings.Contains(v, ":"):
		p.errorf("%s must not contain a colon", key)
	case !printable(v):
		p.errorf("%s must be valid UTF-8 without control characters", key)
	}
	return v
}

// caName checks the common name of a new CA. It goes into a certificate that
// every client of the HTTPS listener receives.
func (p *parser) caName(key string) string {
	v, ok := p.lookup(key)
	if !ok {
		return ""
	}
	switch {
	case len(v) > tlsca.MaxNameBytes:
		p.errorf("%s must not be longer than %d bytes", key, tlsca.MaxNameBytes)
	case !printable(v):
		p.errorf("%s must be valid UTF-8 without control characters", key)
	case strings.TrimSpace(v) != v:
		p.errorf("%s must not begin or end with a space", key)
	}
	return v
}

func (p *parser) password(open func(string) (*os.File, error)) string {
	v, hasValue := p.lookup(EnvAdminPassword)
	path, hasFile := p.lookup(EnvAdminPasswordFile)
	if hasValue && hasFile {
		p.errorf("set either %s or %s, not both", EnvAdminPassword, EnvAdminPasswordFile)
		return ""
	}
	key := EnvAdminPassword
	if hasFile {
		key = EnvAdminPasswordFile
		var err error
		if v, err = readSecret(open, path); err != nil {
			p.errorf("%s: %w", key, err)
			return ""
		}
	}
	if !hasValue && !hasFile {
		return ""
	}
	switch {
	case utf8.RuneCountInString(v) < MinPasswordLength:
		p.errorf("%s: the password must have at least %d characters", key, MinPasswordLength)
	case len(v) > MaxPasswordBytes:
		p.errorf("%s: the password must not be longer than %d bytes", key, MaxPasswordBytes)
	case !printable(v):
		p.errorf("%s: the password must be valid UTF-8 without control characters", key)
	default:
		return v
	}
	return ""
}

// readSecret reads a password file. One trailing line break is removed,
// because editors and "echo" add one.
func readSecret(open func(string) (*os.File, error), path string) (string, error) {
	f, err := open(path)
	if err != nil {
		return "", fmt.Errorf("cannot open the password file: %w", err)
	}
	defer f.Close() //nolint:errcheck // read-only file, nothing to flush
	b, err := io.ReadAll(io.LimitReader(f, maxPasswordFile+1))
	if err != nil {
		return "", fmt.Errorf("cannot read the password file: %w", err)
	}
	if len(b) > maxPasswordFile {
		return "", fmt.Errorf("the password file is larger than %d bytes", maxPasswordFile)
	}
	s := string(b)
	if t, ok := strings.CutSuffix(s, "\r\n"); ok {
		s = t
	} else {
		s = strings.TrimSuffix(s, "\n")
	}
	return s, nil
}

func printable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return false
		}
	}
	return true
}

func (p *parser) dataDir(key, def string) string {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	if !filepath.IsAbs(v) {
		p.errorf("%s: %s must be an absolute path", key, strconv.Quote(v))
		return def
	}
	return filepath.Clean(v)
}

func (p *parser) logLevel(key string) slog.Level {
	v, ok := p.lookup(key)
	if !ok {
		return slog.LevelInfo
	}
	switch strings.ToLower(v) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		p.errorf("%s: %s is not one of debug, info, warn, error", key, strconv.Quote(v))
		return slog.LevelInfo
	}
}

func (p *parser) logFormat(key string) LogFormat {
	v, ok := p.lookup(key)
	if !ok {
		return LogFormatJSON
	}
	switch f := LogFormat(strings.ToLower(v)); f {
	case LogFormatJSON, LogFormatText:
		return f
	default:
		p.errorf("%s: %s is not one of json, text", key, strconv.Quote(v))
		return LogFormatJSON
	}
}

// maxDuration bounds every timeout, so that no setting can switch one off.
const maxDuration = time.Hour

func (p *parser) duration(key string, def time.Duration) time.Duration {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 || d > maxDuration {
		p.errorf("%s: %s must be a duration such as 10s or 2m, greater than zero and at most %s", key, strconv.Quote(v), maxDuration)
		return def
	}
	return d
}

func (p *parser) bytes(key string, def, minimum, maximum int64) int64 {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < minimum || n > maximum {
		p.errorf("%s: %s must be a number of bytes from %d to %d", key, strconv.Quote(v), minimum, maximum)
		return def
	}
	return n
}

func (p *parser) number(key string, def, minimum, maximum int64) int64 {
	v, ok := p.lookup(key)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < minimum || n > maximum {
		p.errorf("%s: %s must be a number from %d to %d", key, strconv.Quote(v), minimum, maximum)
		return def
	}
	return n
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
