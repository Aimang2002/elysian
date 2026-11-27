package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/config"
	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/fsutil"
	"github.com/Aimang2002/operations/internal/store/sqlite"
)

func loadConfig() (config.Config, error) {
	home, err := config.ResolveHome(os.Getenv)
	if err != nil {
		return config.Config{}, err
	}
	return config.Load(home, os.Getenv)
}

// openAuth opens the state database directly (the manager may be running;
// SQLite handles concurrent access).
func openAuth(ctx context.Context, cfg config.Config) (*auth.Service, *sqlite.Store, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.DatabasePath()), 0o750); err != nil {
		return nil, nil, err
	}
	st, err := sqlite.Open(ctx, cfg.DatabasePath(), core.SystemClock{})
	if err != nil {
		return nil, nil, err
	}
	svc, err := auth.New(auth.Options{Store: st})
	if err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	return svc, st, nil
}

func adminCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError{"admin needs a subcommand: init or passwd"}
	}
	fs := flag.NewFlagSet("admin "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	username := fs.String("username", "admin", "account name")
	noToken := fs.Bool("no-cli-token", false, "init: do not create the local CLI token")
	if err := fs.Parse(args[1:]); err != nil {
		return usageError{err.Error()}
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	ctx := context.Background()
	svc, st, err := openAuth(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	switch args[0] {
	case "init":
		has, err := svc.HasUsers(ctx)
		if err != nil {
			return err
		}
		if has {
			return errors.New("already initialized: an account exists; use `ops admin passwd` to change a password")
		}
		pw, err := readPassword(stdin, stderr, fmt.Sprintf("Password for %s: ", *username))
		if err != nil {
			return err
		}
		if err := auth.CheckPasswordPolicy(pw); err != nil {
			return err
		}
		u, err := svc.CreateUser(ctx, *username, pw, core.RoleAdmin)
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "created admin account %q\n", u.Username)
		if *noToken {
			return nil
		}
		_, secret, err := svc.CreateToken(ctx, auth.TokenRequest{Name: "local-cli", Template: core.TemplateAdmin,
			NeverExpires: true, AllowNever: true, CreatedBy: "user:" + u.ID})
		if err != nil {
			return err
		}
		if err := fsutil.AtomicWrite(cfg.CLITokenPath(), []byte(secret+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "stored a fallback CLI token (admin template) in %s (mode 0600); the CLI normally uses the local socket\n", cfg.CLITokenPath())
		return nil
	case "passwd":
		pw, err := readPassword(stdin, stderr, fmt.Sprintf("New password for %s: ", *username))
		if err != nil {
			return err
		}
		if err := svc.SetPassword(ctx, *username, pw); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "password of %q changed; its sessions were ended\n", *username)
		return nil
	default:
		return usageError{fmt.Sprintf("unknown admin subcommand %q", args[0])}
	}
}
