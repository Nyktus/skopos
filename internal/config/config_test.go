// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"crypto/tls"
	"errors"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Nyktus/skopos/internal/forwarded"
)

const goodPassword = "correct horse battery"

func noFile(string) (*os.File, error) { return nil, errors.New("no file in this test") }

func load(t *testing.T, env ...string) (*Config, error) {
	t.Helper()
	return Load(env, noFile)
}

func mustLoad(t *testing.T, env ...string) *Config {
	t.Helper()
	c, err := load(t, env...)
	if err != nil {
		t.Fatalf("Load(%q): %v", env, err)
	}
	return c
}

func mustFail(t *testing.T, want string, env ...string) {
	t.Helper()
	_ = mustFailErr(t, want, env...)
}

func mustFailErr(t *testing.T, want string, env ...string) error {
	t.Helper()
	_, err := load(t, env...)
	if err == nil {
		t.Fatalf("Load(%q) succeeded, want an error containing %q", env, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("Load(%q) error = %q, want it to contain %q", env, err, want)
	}
	return err
}

func TestDefaults(t *testing.T) {
	c := mustLoad(t, "PATH=/bin", "HOME=/home/x")
	if !c.Has(RoleCapture) || !c.Has(RoleUI) {
		t.Errorf("roles = %v, want both", c.Roles)
	}
	if c.Capture.HTTPAddr != "" || c.Capture.HTTPSAddr != ":8443" || c.UI.Addr != "127.0.0.1:9090" {
		t.Errorf("addresses = %q, %q, %q", c.Capture.HTTPAddr, c.Capture.HTTPSAddr, c.UI.Addr)
	}
	if !slices.Equal(c.UI.Hosts, []string{"localhost", "127.0.0.1", "::1"}) {
		t.Errorf("hosts = %q", c.UI.Hosts)
	}
	if c.Admin.User != "admin" || c.SignInRequired() {
		t.Errorf("admin = %q, sign-in %v", c.Admin.User, c.SignInRequired())
	}
	if c.DataDir != "/data" || c.LogLevel != slog.LevelInfo || c.LogFormat != LogFormatJSON {
		t.Errorf("data dir %q, level %v, format %q", c.DataDir, c.LogLevel, c.LogFormat)
	}
	if c.ShutdownTimeout != 10*time.Second {
		t.Errorf("shutdown timeout = %v", c.ShutdownTimeout)
	}
	want := Capture{
		HTTPSAddr: ":8443", TLSMinVersion: tls.VersionTLS12, MaxHeaderBytes: 64 << 10, MaxBodyBytes: 1 << 20, MaxReadBytes: 16 << 20,
		MaxConnections: 256, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second,
	}
	if c.Capture != want {
		t.Errorf("capture = %+v, want %+v", c.Capture, want)
	}
	if c.Queue != (Queue{Size: 1000, MaxBytes: 64 << 20}) || c.MaxStorageBytes != 1<<30 {
		t.Errorf("queue = %+v, storage %d", c.Queue, c.MaxStorageBytes)
	}
}

func TestEveryKnownVariableIsAccepted(t *testing.T) {
	env := []string{
		EnvRoles + "=capture,ui",
		EnvCaptureHTTPAddr + "=:8081",
		EnvCaptureHTTPSAddr + "=:8444",
		EnvCaptureTLSMinVersion + "=1.0",
		EnvCaptureCAName + "=Lab Root CA",
		EnvUIAddr + "=127.0.0.1:9091",
		EnvUIHosts + "=localhost",
		EnvAdminUser + "=analyst",
		EnvAdminPassword + "=" + goodPassword,
		EnvDataDir + "=/var/lib/skopos",
		EnvLogLevel + "=debug",
		EnvLogFormat + "=text",
		EnvShutdownTimeout + "=5s",
		EnvCaptureMaxHeaderBytes + "=8192",
		EnvCaptureMaxBodyBytes + "=0",
		EnvCaptureReadHeaderTimeout + "=2s",
		EnvCaptureReadTimeout + "=3s",
		EnvCaptureWriteTimeout + "=4s",
		EnvCaptureMaxReadBytes + "=4096",
		EnvCaptureMaxConnections + "=7",
		EnvQueueSize + "=9",
		EnvQueueMaxBytes + "=2097152",
		EnvMaxStorageBytes + "=3145728",
		EnvCaptureTrustedProxies + "=10.0.0.0/8",
		EnvCaptureProxyHeader + "=CF-Connecting-IP",
		EnvUITrustedProxies + "=192.0.2.1",
		EnvUIProxyHeader + "=X-Real-IP",
		EnvCaptureProxyFields + "=X-Forwarded-Proto",
	}
	// The password file is the one known variable not set here; it is
	// mutually exclusive with the password and has its own tests.
	if len(env) != len(known)-1 {
		t.Fatalf("test sets %d variables, %d are known: add the new one here", len(env), len(known))
	}
	c := mustLoad(t, env...)
	if c.Admin.User != "analyst" || c.Admin.Password != goodPassword || c.LogLevel != slog.LevelDebug ||
		c.LogFormat != LogFormatText || c.DataDir != "/var/lib/skopos" || c.Capture.MaxHeaderBytes != 8192 ||
		c.Capture.MaxBodyBytes != 0 || c.Capture.WriteTimeout != 4*time.Second || c.ShutdownTimeout != 5*time.Second ||
		c.Capture.MaxReadBytes != 4096 || c.Capture.MaxConnections != 7 || c.Queue.Size != 9 ||
		c.Queue.MaxBytes != 2<<20 || c.MaxStorageBytes != 3<<20 || c.Capture.HTTPAddr != ":8081" ||
		c.Capture.HTTPSAddr != ":8444" || c.Capture.TLSMinVersion != tls.VersionTLS10 || c.Capture.CAName != "Lab Root CA" ||
		c.Proxies.Capture.Header != "cf-connecting-ip" || !c.Proxies.Capture.Proto || c.Proxies.Capture.Host ||
		c.Proxies.UI.Header != "x-real-ip" ||
		!slices.Equal(c.Proxies.UI.Ranges, []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}) {
		t.Errorf("unexpected config %+v", c)
	}
}

func TestTrustedProxies(t *testing.T) {
	c := mustLoad(t)
	if c.Proxies.Capture.Enabled() || c.Proxies.UI.Enabled() ||
		c.Proxies.Capture.Header != forwarded.XForwardedFor || c.Proxies.UI.Header != forwarded.XForwardedFor {
		t.Errorf("defaults %+v", c.Proxies)
	}
	c = mustLoad(t, EnvCaptureTrustedProxies+"= 10.0.0.0/8, 2001:db8::/32 ,10.0.0.0/8,192.0.2.7")
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("192.0.2.7/32"),
	}
	if !slices.Equal(c.Proxies.Capture.Ranges, want) || c.Proxies.UI.Enabled() {
		t.Errorf("ranges %v, UI %v", c.Proxies.Capture.Ranges, c.Proxies.UI.Ranges)
	}
	for _, tt := range []struct{ value, want string }{
		{"0.0.0.0/0", "covers every address"},
		{"::/0", "covers every address"},
		{"10.0.0.1/8", "did you mean 10.0.0.0/8"},
		{"fe80::1%eth0", "has a zone"},
		{"::ffff:10.0.0.0/104", "IPv4-mapped"},
		{"example.com", "neither an address range"},
		{"10.0.0.0/8,", "neither an address range"},
	} {
		mustFail(t, tt.want, EnvUITrustedProxies+"="+tt.value)
	}
	mustFail(t, "has no effect without "+EnvCaptureTrustedProxies, EnvCaptureProxyHeader+"=Forwarded")
	if c := mustLoad(t, EnvCaptureTrustedProxies+"=10.0.0.0/8"); c.Proxies.Capture.Proto || c.Proxies.Capture.Host {
		t.Errorf("scheme and host believed by default: %+v", c.Proxies.Capture)
	}
	c = mustLoad(t, EnvCaptureTrustedProxies+"=10.0.0.0/8", EnvCaptureProxyFields+"= x-forwarded-host ,X-Forwarded-Proto")
	if !c.Proxies.Capture.Proto || !c.Proxies.Capture.Host || c.Proxies.UI.Proto || c.Proxies.UI.Host {
		t.Errorf("fields %+v, UI %+v", c.Proxies.Capture, c.Proxies.UI)
	}
	mustFail(t, "has no effect without "+EnvCaptureTrustedProxies, EnvCaptureProxyFields+"=X-Forwarded-Proto")
	mustFail(t, "has no effect with Forwarded", EnvCaptureTrustedProxies+"=10.0.0.0/8", EnvCaptureProxyHeader+"=Forwarded",
		EnvCaptureProxyFields+"=X-Forwarded-Proto")
	mustFail(t, "is not one of X-Forwarded-Proto, X-Forwarded-Host", EnvCaptureTrustedProxies+"=10.0.0.0/8",
		EnvCaptureProxyFields+"=X-Forwarded-Port")
	mustFail(t, "is not a header field name", EnvCaptureTrustedProxies+"=10.0.0.0/8", EnvCaptureProxyHeader+"=X Real")
	many := make([]string, forwarded.MaxRanges+1)
	for i := range many {
		many[i] = "10.0." + strconv.Itoa(i) + ".0/24"
	}
	mustFail(t, "at most 64 ranges", EnvCaptureTrustedProxies+"="+strings.Join(many, ","))
}

func TestUnknownVariableIsAnError(t *testing.T) {
	mustFail(t, "SKOPOS_CAPTURE_MAX_BODY_BYTE is not a known setting", "SKOPOS_CAPTURE_MAX_BODY_BYTE=1")
	// Variables of other programs are none of our business.
	mustLoad(t, "SKOPOSX=1", "OTHER_SKOPOS_ADDR=x", "skopos_ui_addr=x")
}

func TestEmptyValueIsAnError(t *testing.T) {
	for _, k := range known {
		t.Run(k, func(t *testing.T) {
			mustFail(t, k+" is set but empty", k+"=")
		})
	}
}

func TestAllErrorsAreReported(t *testing.T) {
	err := mustFailErr(t, "SKOPOS_LOG_LEVEL", EnvLogLevel+"=loud", EnvLogFormat+"=xml", "SKOPOS_TYPO=1")
	for _, want := range []string{EnvLogFormat, "SKOPOS_TYPO"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %s", err, want)
		}
	}
}

func TestRoles(t *testing.T) {
	tests := []struct {
		value string
		want  []Role
	}{
		{"capture", []Role{RoleCapture}},
		{"ui", []Role{RoleUI}},
		{"ui, capture", []Role{RoleUI, RoleCapture}},
		{"capture,capture", []Role{RoleCapture}},
	}
	for _, tt := range tests {
		c := mustLoad(t, EnvRoles+"="+tt.value)
		if !slices.Equal(c.Roles, tt.want) {
			t.Errorf("%q: roles = %v, want %v", tt.value, c.Roles, tt.want)
		}
	}
	mustFail(t, `unknown role "admin"`, EnvRoles+"=capture,admin")
	mustFail(t, `unknown role ""`, EnvRoles+"=capture,")
}

func TestAddresses(t *testing.T) {
	for _, key := range []string{EnvCaptureHTTPAddr, EnvCaptureHTTPSAddr} {
		for _, v := range []string{"8080", "localhost", ":0", ":65536", ":http", "bad host:80", "[::1%lo0:80", "of"} {
			t.Run(key+"="+v, func(t *testing.T) {
				if _, err := load(t, key+"="+v); err == nil {
					t.Errorf("address %q accepted", v)
				}
			})
		}
	}
	mustLoad(t, EnvCaptureHTTPAddr+"=0.0.0.0:80", EnvCaptureHTTPSAddr+"=0.0.0.0:443", EnvUIAddr+"=[::1]:9090")
	mustFail(t, "must differ", EnvCaptureHTTPSAddr+"=127.0.0.1:9090")
	mustFail(t, "must differ", EnvCaptureHTTPAddr+"=127.0.0.1:9090")
	mustFail(t, "must differ", EnvCaptureHTTPAddr+"=:8443")
	// A process with one role has no second listener to collide with.
	mustLoad(t, EnvRoles+"=capture", EnvCaptureHTTPSAddr+"=127.0.0.1:9090")
}

func TestListenersOnAndOff(t *testing.T) {
	c := mustLoad(t, EnvCaptureHTTPAddr+"=:8080", EnvCaptureHTTPSAddr+"=OFF")
	if c.Capture.HTTPAddr != ":8080" || c.Capture.HTTPSAddr != "" {
		t.Errorf("HTTP only: %q, %q", c.Capture.HTTPAddr, c.Capture.HTTPSAddr)
	}
	c = mustLoad(t, EnvCaptureHTTPAddr+"=off")
	if c.Capture.HTTPAddr != "" || c.Capture.HTTPSAddr != ":8443" {
		t.Errorf("HTTPS only: %q, %q", c.Capture.HTTPAddr, c.Capture.HTTPSAddr)
	}
	mustFail(t, "needs at least one listener", EnvCaptureHTTPSAddr+"=off")
	// Without the capture role, its listeners do not matter.
	mustLoad(t, EnvRoles+"=ui", EnvCaptureHTTPSAddr+"=off")
}

func TestTLSMinVersion(t *testing.T) {
	for v, want := range map[string]uint16{
		"1.0": tls.VersionTLS10, "1.1": tls.VersionTLS11, "1.2": tls.VersionTLS12, "1.3": tls.VersionTLS13,
	} {
		if c := mustLoad(t, EnvCaptureTLSMinVersion+"="+v); c.Capture.TLSMinVersion != want {
			t.Errorf("%s: version %#x", v, c.Capture.TLSMinVersion)
		}
	}
	for _, v := range []string{"1", "1.4", "0.9", "TLS1.2", "ssl3", " 1.2"} {
		mustFail(t, "is not one of 1.0, 1.1, 1.2, 1.3", EnvCaptureTLSMinVersion+"="+v)
	}
}

func TestCAName(t *testing.T) {
	mustFail(t, "without control characters", EnvCaptureCAName+"=Root\nCA")
	mustFail(t, "longer than 64 bytes", EnvCaptureCAName+"="+strings.Repeat("a", 65))
	mustFail(t, "begin or end with a space", EnvCaptureCAName+"= Root CA")
	if c := mustLoad(t, EnvCaptureCAName+"="+strings.Repeat("ä", 32)); c.Capture.CAName != strings.Repeat("ä", 32) {
		t.Errorf("CA name = %q", c.Capture.CAName)
	}
}

// TestUINotOnLoopbackRequiresPassword is the start rule of the sign-in: a UI
// that other machines can reach must ask for a password.
func TestUINotOnLoopbackRequiresPassword(t *testing.T) {
	tests := []struct {
		addr     string
		loopback bool
	}{
		{"127.0.0.1:9090", true},
		{"127.1.2.3:9090", true},
		{"[::1]:9090", true},
		{"localhost:9090", true},
		{"LocalHost:9090", true},
		{"[::ffff:127.0.0.1]:9090", true},
		{":9090", false},
		{"0.0.0.0:9090", false},
		{"[::]:9090", false},
		{"192.168.1.5:9090", false},
		{"[fe80::1]:9090", false},
		{"example.com:9090", false},
		{"localhost.example.com:9090", false},
		{"128.0.0.1:9090", false},
	}
	for _, tt := range tests {
		t.Run(tt.addr, func(t *testing.T) {
			if got := IsLoopback(tt.addr); got != tt.loopback {
				t.Errorf("IsLoopback(%q) = %v, want %v", tt.addr, got, tt.loopback)
			}
			_, err := load(t, EnvUIAddr+"="+tt.addr)
			if tt.loopback && err != nil {
				t.Errorf("loopback UI without password refused: %v", err)
			}
			if !tt.loopback && (err == nil || !strings.Contains(err.Error(), "not loopback only")) {
				t.Errorf("UI on %q without password: error = %v, want refusal", tt.addr, err)
			}
			if _, err := load(t, EnvUIAddr+"="+tt.addr, EnvAdminPassword+"="+goodPassword); err != nil {
				t.Errorf("UI on %q with password refused: %v", tt.addr, err)
			}
		})
	}
	// Without the UI role, no UI listens, so no password is needed.
	mustLoad(t, EnvRoles+"=capture", EnvUIAddr+"=:9090")
	// An invalid password does not count as set.
	mustFail(t, "not loopback only", EnvUIAddr+"=:9090", EnvAdminPassword+"=short")
}

func TestPassword(t *testing.T) {
	tests := []struct {
		name, password, want string
	}{
		{"too short", strings.Repeat("a", MinPasswordLength-1), "at least 15 characters"},
		{"too long", strings.Repeat("a", MaxPasswordBytes+1), "not be longer than 256 bytes"},
		{"control character", goodPassword + "\x1b[31m", "without control characters"},
		{"NUL", goodPassword + "\x00", "without control characters"},
		{"C1 control", goodPassword + "\u0085", "without control characters"},
		{"invalid UTF-8", goodPassword + "\xff", "without control characters"},
		{"multi-byte characters count once", strings.Repeat("ü", MinPasswordLength-1), "at least 15 characters"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := mustFailErr(t, tt.want, EnvAdminPassword+"="+tt.password)
			if strings.Contains(err.Error(), tt.password) {
				t.Errorf("error %q contains the password", err)
			}
		})
	}
	c := mustLoad(t, EnvAdminPassword+"="+strings.Repeat("ü", MinPasswordLength))
	if !c.SignInRequired() {
		t.Error("sign-in not required with a valid password")
	}
}

func TestUser(t *testing.T) {
	mustFail(t, "must not contain a colon", EnvAdminUser+"=a:b")
	mustFail(t, "without control characters", EnvAdminUser+"=a\tb")
	mustFail(t, "longer than 64 bytes", EnvAdminUser+"="+strings.Repeat("a", 65))
	if c := mustLoad(t, EnvAdminUser+"=Jürgen Müller"); c.Admin.User != "Jürgen Müller" {
		t.Errorf("user = %q", c.Admin.User)
	}
}

func TestPasswordFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	loadFile := func(path string, extra ...string) (*Config, error) {
		return Load(append([]string{EnvAdminPasswordFile + "=" + path}, extra...), os.Open)
	}

	for name, content := range map[string]string{
		"plain": goodPassword, "lf": goodPassword + "\n", "crlf": goodPassword + "\r\n",
	} {
		c, err := loadFile(write(name, content))
		if err != nil || c.Admin.Password != goodPassword {
			t.Errorf("%s: password %q, error %v", name, c.Admin.Password, err)
		}
	}
	// Only one line break is removed; a second one is part of the value and
	// a control character.
	if _, err := loadFile(write("two", goodPassword+"\n\n")); err == nil {
		t.Error("password with an inner line break accepted")
	}
	if _, err := loadFile(write("big", strings.Repeat("a", maxPasswordFile+1))); err == nil ||
		!strings.Contains(err.Error(), "larger than") {
		t.Errorf("oversized file: %v", err)
	}
	if _, err := loadFile(filepath.Join(dir, "missing")); err == nil || !strings.Contains(err.Error(), "cannot open") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := loadFile(write("both", goodPassword), EnvAdminPassword+"="+goodPassword); err == nil ||
		!strings.Contains(err.Error(), "not both") {
		t.Errorf("both set: %v", err)
	}
	if _, err := loadFile(write("short", "short\n")); err == nil ||
		!strings.Contains(err.Error(), EnvAdminPasswordFile+": the password must have at least") {
		t.Errorf("short password in file: %v", err)
	}
}

func TestHosts(t *testing.T) {
	c := mustLoad(t, EnvUIHosts+"= Skopos.Example.com ,0:0::1, 127.0.0.1,skopos.example.com")
	if !slices.Equal(c.UI.Hosts, []string{"skopos.example.com", "::1", "127.0.0.1"}) {
		t.Errorf("hosts = %q", c.UI.Hosts)
	}
	for _, v := range []string{"localhost:9090", "*.example.com", "[::1]", "a..b", "-a.b", "fe80::1%lo0", "exa mple", "ex_ample.com", "münchen.de", ","} {
		t.Run(v, func(t *testing.T) {
			mustFail(t, EnvUIHosts, EnvUIHosts+"="+v)
		})
	}
}

func TestDurationsAndSizes(t *testing.T) {
	for _, v := range []string{"10", "0s", "-1s", "61m", "soon"} {
		mustFail(t, EnvCaptureWriteTimeout+": "+`"`+v+`" must be a duration`, EnvCaptureWriteTimeout+"="+v)
	}
	mustFail(t, "must not be longer than "+EnvCaptureReadTimeout,
		EnvCaptureReadHeaderTimeout+"=20s", EnvCaptureReadTimeout+"=10s")
	for _, v := range []string{"1023", "1048577", "64KiB", "-1", "1e6"} {
		mustFail(t, EnvCaptureMaxHeaderBytes, EnvCaptureMaxHeaderBytes+"="+v)
	}
	mustFail(t, EnvCaptureMaxBodyBytes, EnvCaptureMaxBodyBytes+"=67108865")
	mustFail(t, EnvCaptureMaxReadBytes, EnvCaptureMaxReadBytes+"=1073741825")
	mustFail(t, EnvMaxStorageBytes, EnvMaxStorageBytes+"=1048575")
	mustFail(t, EnvMaxStorageBytes, EnvMaxStorageBytes+"=1099511627777")
	mustFail(t, EnvQueueMaxBytes, EnvQueueMaxBytes+"=1048575")
	for _, v := range []string{"0", "65536", "-1", "many"} {
		mustFail(t, EnvCaptureMaxConnections+": "+`"`+v+`" must be a number from 1 to 65535`, EnvCaptureMaxConnections+"="+v)
	}
	for _, v := range []string{"0", "1000001"} {
		mustFail(t, EnvQueueSize, EnvQueueSize+"="+v)
	}
}

func TestReadLimitCoversStoredBody(t *testing.T) {
	mustFail(t, EnvCaptureMaxReadBytes+" must not be smaller than "+EnvCaptureMaxBodyBytes,
		EnvCaptureMaxBodyBytes+"=2048", EnvCaptureMaxReadBytes+"=2047")
	c := mustLoad(t, EnvCaptureMaxBodyBytes+"=2048", EnvCaptureMaxReadBytes+"=2048")
	if c.Capture.MaxReadBytes != 2048 {
		t.Errorf("read limit = %d", c.Capture.MaxReadBytes)
	}
}

func TestQueueHoldsTheLargestRequest(t *testing.T) {
	// 64 KiB head + 4 KiB slack + 1 MiB body + 4 KiB trailing bytes, and
	// with the HTTPS listener 64 KiB of the ClientHello.
	const largest = 64<<10 + 4<<10 + 1<<20 + 4<<10
	mustFail(t, EnvQueueMaxBytes+" must hold at least one request", EnvQueueMaxBytes+"="+strconv.Itoa(largest+64<<10-1))
	mustLoad(t, EnvQueueMaxBytes+"="+strconv.Itoa(largest+64<<10))
	httpOnly := []string{EnvCaptureHTTPAddr + "=:8080", EnvCaptureHTTPSAddr + "=off"}
	mustFail(t, EnvQueueMaxBytes+" must hold at least one request", append(httpOnly, EnvQueueMaxBytes+"="+strconv.Itoa(largest-1))...)
	mustLoad(t, append(httpOnly, EnvQueueMaxBytes+"="+strconv.Itoa(largest))...)
	mustFail(t, EnvQueueMaxBytes, EnvCaptureMaxBodyBytes+"=67108864", EnvCaptureMaxReadBytes+"=67108864")
}

func TestDataDirAndLogging(t *testing.T) {
	mustFail(t, "absolute path", EnvDataDir+"=data")
	if c := mustLoad(t, EnvDataDir+"=/srv/../data/"); c.DataDir != "/data" {
		t.Errorf("data dir = %q", c.DataDir)
	}
	mustFail(t, EnvLogLevel, EnvLogLevel+"=trace")
	mustFail(t, EnvLogFormat, EnvLogFormat+"=logfmt")
	if c := mustLoad(t, EnvLogLevel+"=WARN", EnvLogFormat+"=JSON"); c.LogLevel != slog.LevelWarn || c.LogFormat != LogFormatJSON {
		t.Errorf("level %v, format %q", c.LogLevel, c.LogFormat)
	}
}
