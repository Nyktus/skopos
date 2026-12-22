// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

package version

import (
	"runtime"
	"strings"
	"testing"
)

func TestLine(t *testing.T) {
	t.Parallel()
	fields := strings.Fields(Line())
	if len(fields) != 4 || fields[0] != "skopos" || fields[1] != Version() || fields[2] != runtime.Version() ||
		fields[3] != runtime.GOOS+"/"+runtime.GOARCH {
		t.Errorf("Line() = %q", Line())
	}
	if Version() == "" {
		t.Error("Version() is empty")
	}
}
