// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	if c.Capture.Addr != ":8080" || c.UI.Addr != "127.0.0.1:9090" {
		t.Errorf("addresses = %q, %q", c.Capture.Addr, c.UI.Addr)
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
		Addr: ":8080", MaxHeaderBytes: 64 << 10, MaxBodyBytes: 1 << 20,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}
	if c.Capture != want {
		t.Errorf("capture = %+v, want %+v", c.Capture, want)
	}
}

func TestEveryKnownVariableIsAccepted(t *testing.T) {
	env := []string{
		EnvRoles + "=capture,ui",
		EnvCaptureAddr + "=:8081",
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
		EnvCaptureIdleTimeout + "=5s",
	}
	// The password file is the one known variable not set here; it is
	// mutually exclusive with the password and has its own tests.
	if len(env) != len(known)-1 {
		t.Fatalf("test sets %d variables, %d are known: add the new one here", len(env), len(known))
	}
	c := mustLoad(t, env...)
	if c.Admin.User != "analyst" || c.Admin.Password != goodPassword || c.LogLevel != slog.LevelDebug ||
		c.LogFormat != LogFormatText || c.DataDir != "/var/lib/skopos" || c.Capture.MaxHeaderBytes != 8192 ||
		c.Capture.MaxBodyBytes != 0 || c.Capture.IdleTimeout != 5*time.Second || c.ShutdownTimeout != 5*time.Second {
		t.Errorf("unexpected config %+v", c)
	}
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
	for _, v := range []string{"8080", "localhost", ":0", ":65536", ":http", "bad host:80", "[::1%lo0:80"} {
		t.Run(v, func(t *testing.T) {
			if _, err := load(t, EnvCaptureAddr+"="+v); err == nil {
				t.Errorf("address %q accepted", v)
			}
		})
	}
	mustLoad(t, EnvCaptureAddr+"=0.0.0.0:80", EnvUIAddr+"=[::1]:9090")
	mustFail(t, "must differ", EnvCaptureAddr+"=127.0.0.1:9090")
	// A process with one role has no second listener to collide with.
	mustLoad(t, EnvRoles+"=capture", EnvCaptureAddr+"=127.0.0.1:9090")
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
		mustFail(t, EnvCaptureIdleTimeout+": "+`"`+v+`" must be a duration`, EnvCaptureIdleTimeout+"="+v)
	}
	mustFail(t, "must not be longer than "+EnvCaptureReadTimeout,
		EnvCaptureReadHeaderTimeout+"=20s", EnvCaptureReadTimeout+"=10s")
	for _, v := range []string{"1023", "1048577", "64KiB", "-1", "1e6"} {
		mustFail(t, EnvCaptureMaxHeaderBytes, EnvCaptureMaxHeaderBytes+"="+v)
	}
	mustFail(t, EnvCaptureMaxBodyBytes, EnvCaptureMaxBodyBytes+"=67108865")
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
