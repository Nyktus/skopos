// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Command skopos captures HTTP requests and serves the web UI to inspect
// them. It is configured through environment variables only; its one
// argument is the command "version".
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Nyktus/skopos/internal/app"
	"github.com/Nyktus/skopos/internal/config"
	"github.com/Nyktus/skopos/internal/version"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// usage follows an argument that skopos does not know. An argument that is
// silently ignored could hide a mistake, such as a flag that the operator
// expected to set a limit.
const usage = `usage: skopos [version]
Skopos reads its configuration from environment variables (SKOPOS_*); see docs/configuration.md.
`

func run(args []string, stdout, stderr io.Writer) int {
	switch {
	case len(args) == 1 && args[0] == "version":
		_, _ = fmt.Fprintln(stdout, version.Line())
		return 0
	case len(args) > 0:
		// Quoted, so that control characters cannot reach the terminal.
		_, _ = fmt.Fprintf(stderr, "skopos: unknown argument %q\n%s", args[0], usage)
		return 2
	}

	cfg, err := config.FromEnvironment()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "skopos: invalid configuration:\n%v\n", err)
		return 2
	}
	logger := newLogger(stderr, cfg)
	logger.LogAttrs(context.Background(), slog.LevelInfo, "starting", slog.String("version", version.Version()))

	// Container platforms stop a process with SIGTERM; a terminal sends
	// SIGINT. The first signal starts a graceful shutdown. Restoring the
	// default handling right away lets a second signal end the process at
	// once if the shutdown hangs.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()

	if err := app.Run(ctx, cfg, logger, nil); err != nil {
		logger.LogAttrs(context.Background(), slog.LevelError, "stopped with an error", slog.String("error", err.Error()))
		return 1
	}
	logger.LogAttrs(context.Background(), slog.LevelInfo, "stopped")
	return 0
}

func newLogger(w io.Writer, cfg *config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogFormat == config.LogFormatText {
		return slog.New(slog.NewTextHandler(w, opts))
	}
	return slog.New(slog.NewJSONHandler(w, opts))
}
