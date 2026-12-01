package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Aimang2002/operations/internal/notify"
	"github.com/Aimang2002/operations/internal/sentinel"
)

// sentinelCmd runs the external watchdog (SPEC-0006 3.8) on another
// machine: no database, no panel permissions, only a health URL and
// independent channels.
func sentinelCmd(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("sentinel", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := sentinel.DefaultDir()
	cfgPath := fs.String("config", filepath.Join(dir, "config.yaml"), "config file")
	secretsPath := fs.String("secrets", filepath.Join(dir, "secrets.yaml"), "secrets file (mode 0600)")
	check := fs.Bool("check", false, "validate the config and the secrets, then exit")
	test := fs.Bool("test", false, "send one test message through every channel, then exit")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	cfg, err := sentinel.Load(*cfgPath)
	if err != nil {
		return err
	}
	secrets := notify.FileSecrets{Path: *secretsPath}
	var refs []string
	for _, ch := range cfg.Channels {
		if ch.SecretRef != "" { // only a loopback (development) mail server goes without one
			refs = append(refs, ch.SecretRef)
		}
	}
	have, err := secrets.Configured(refs...)
	if err != nil {
		return fmt.Errorf("%s: %w", *secretsPath, err)
	}
	for _, r := range refs {
		if !have[r] {
			return fmt.Errorf("%s: secret %q is not set", *secretsPath, r)
		}
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	s, err := sentinel.New(sentinel.Options{Config: cfg, Secrets: secrets, Logger: log})
	if err != nil {
		return err
	}
	if *check {
		fmt.Fprintf(stdout, "ok: %s, %d channel(s), checks %s every %s\n", *cfgPath, len(cfg.Channels), cfg.URL, cfg.Interval.D())
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *test {
		if err := s.Test(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "test message sent")
		return nil
	}
	log.Info("sentinel started", "url", cfg.URL, "interval", cfg.Interval.D(), "channels", len(cfg.Channels))
	return s.Run(ctx)
}
