// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Package version reports the version of this build. The Go toolchain
// records it from the version control system: a build of a release tag
// reports the tag, such as v0.1.0, a build of another commit a pseudo
// version, and a build without that information "(devel)". Nothing is
// linked in, so that the version cannot disagree with the source.
package version

import (
	"runtime"
	"runtime/debug"
)

// Version is the version of the main module of this build.
func Version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

// Line is the version with the toolchain and the platform, as the command
// "skopos version" prints it.
func Line() string {
	return "skopos " + Version() + " " + runtime.Version() + " " + runtime.GOOS + "/" + runtime.GOARCH
}
