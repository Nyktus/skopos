// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

//go:build race

package analysis

// raceEnabled shrinks the worst cases, which the race detector slows down
// about twentyfold.
const raceEnabled = true
