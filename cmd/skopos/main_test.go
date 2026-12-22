// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Nyktus/skopos/internal/config"
	"github.com/Nyktus/skopos/internal/version"
)

// cleanEnv removes every setting of Skopos from the environment for the
// duration of the test, so that a password or address in the developer's
// shell cannot change the outcome.
func cleanEnv(t *testing.T) {
	t.Helper()
	for _, k := range config.Names() {
		t.Setenv(k, "") // registers the restore of the original value
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

// runWithDeadline fails the test instead of hanging when run starts serving
// although it should have refused.
func runWithDeadline(t *testing.T) (int, string) {
	t.Helper()
	var stderr bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(nil, io.Discard, &stderr) }()
	select {
	case code := <-done:
		return code, stderr.String()
	case <-time.After(5 * time.Second):
		t.Fatal("skopos started instead of refusing the configuration")
		return 0, ""
	}
}

// TestRefusesOpenUIWithoutPassword checks the start rule end to end: a UI
// that other machines can reach does not start without a password.
func TestRefusesOpenUIWithoutPassword(t *testing.T) {
	cleanEnv(t)
	t.Setenv("SKOPOS_CAPTURE_HTTPS_ADDR", "127.0.0.1:18443")
	t.Setenv("SKOPOS_UI_ADDR", ":19090")
	code, out := runWithDeadline(t)
	if code != 2 {
		t.Fatalf("exit code %d, want 2; output %q", code, out)
	}
	if !strings.Contains(out, "not loopback only") {
		t.Errorf("output %q does not explain the refusal", out)
	}
}

func TestRefusesUnknownSetting(t *testing.T) {
	cleanEnv(t)
	t.Setenv("SKOPOS_CAPTURE_HTTPS_ADDR", "127.0.0.1:18443")
	t.Setenv("SKOPOS_UI_ADRR", "127.0.0.1:19090")
	if code, out := runWithDeadline(t); code != 2 || !strings.Contains(out, "SKOPOS_UI_ADRR") {
		t.Fatalf("exit code %d, output %q", code, out)
	}
}

func TestVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("exit code %d, stderr %q", code, stderr.String())
	}
	if out := stdout.String(); out != version.Line()+"\n" || !strings.HasPrefix(out, "skopos ") {
		t.Errorf("output %q", out)
	}
}

// An argument that skopos does not know ends it before it reads the
// configuration or listens anywhere, so that a mistyped flag cannot pass
// unnoticed.
func TestRefusesUnknownArguments(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-v"}, {"serve"}, {"version", "extra"}, {"\x1b[31m"}} {
		var stdout, stderr bytes.Buffer
		code := run(args, &stdout, &stderr)
		if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage: skopos [version]") {
			t.Errorf("%q: exit code %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
		if strings.ContainsRune(stderr.String(), 0x1b) {
			t.Errorf("%q: control character reached the output", args)
		}
	}
}
