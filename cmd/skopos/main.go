// SPDX-FileCopyrightText: The Skopos Authors
// SPDX-License-Identifier: Apache-2.0

// Command skopos captures HTTP requests and serves the web UI to inspect
// them.
package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Koebes26/skopos/internal/app"
	"github.com/Koebes26/skopos/internal/config"
)

func main() {
	os.Exit(run(os.Stderr))
}

func run(stderr io.Writer) int {
	cfg, err := config.FromEnvironment()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "skopos: invalid configuration:\n%v\n", err)
		return 2
	}
	logger := newLogger(stderr, cfg)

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
