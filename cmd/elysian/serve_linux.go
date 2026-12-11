package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Aimang2002/elysian/internal/app"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/version"
)

// serve runs the manager daemon in the foreground. WP1 has no HTTP
// listener; WP2 adds it on top of the assembled app.
func serve(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dev := fs.Bool("dev", false, "development instance: enables POST /dev/simulate-boot (never use in production)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	home, err := config.ResolveHome(getenv())
	if err != nil {
		fmt.Fprintln(stderr, "elysian serve:", err)
		return 1
	}
	cfg, err := config.Load(home, getenv())
	if err != nil {
		fmt.Fprintln(stderr, "elysian serve:", err)
		return 1
	}
	var level slog.Level
	_ = level.UnmarshalText([]byte(cfg.LogLevel))
	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level}))
	logger.Info("starting elysian", "version", version.Version, "home", cfg.Home, "pid", os.Getpid())
	app.SetMemoryLimit(cfg, os.Getenv, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *dev {
		logger.Warn("development mode: simulated boots are enabled")
	}
	a, err := app.New(ctx, cfg, app.Options{Logger: logger, DevMode: *dev})
	if err != nil {
		logger.Error("cannot start", "err", err)
		return 1
	}
	if err := a.Run(ctx); err != nil {
		logger.Error("manager failed", "err", err)
		return 1
	}
	return 0
}
