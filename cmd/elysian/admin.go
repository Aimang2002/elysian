package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/fsutil"
	"github.com/Aimang2002/elysian/internal/store/sqlite"
)

func loadConfig() (config.Config, error) {
	home, err := config.ResolveHome(getenv())
	if err != nil {
		return config.Config{}, err
	}
	return config.Load(home, getenv())
}

// openAuth opens the state database directly (the manager may be running;
// SQLite handles concurrent access).
func openAuth(ctx context.Context, cfg config.Config) (*auth.Service, *sqlite.Store, error) {
	if err := os.MkdirAll(filepath.Dir(cfg.DatabasePath()), 0o700); err != nil {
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

// CLITokenTTL is the lifetime of the fallback CLI token `elysian admin
// init --cli-token` creates (SPEC-0013 B6).
const CLITokenTTL = 90 * 24 * time.Hour

func adminCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usageError{"admin needs a subcommand: init or passwd"}
	}
	fs := flag.NewFlagSet("admin "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	username := fs.String("username", "admin", "account name")
	withToken := fs.Bool("cli-token", false, "init: also create a fallback CLI token (operate template, expires in 90 days); the local CLI uses the socket and needs none")
	_ = fs.Bool("no-cli-token", false, "init: no effect (no token is created unless --cli-token is given)")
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
			return errors.New("already initialized: an account exists; use `elysian admin passwd` to change a password")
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
		if !*withToken {
			// SPEC-0013 B6: the local CLI talks over the socket and needs
			// no token, so none lies around by default.
			fmt.Fprintln(stdout, "no CLI token created: the CLI on this machine uses the local socket (add --cli-token for a fallback token)")
			return nil
		}
		tok, secret, err := svc.CreateToken(ctx, auth.TokenRequest{Name: "local-cli", Template: core.TemplateOperate,
			ExpiresIn: CLITokenTTL, CreatedBy: "user:" + u.ID})
		if err != nil {
			return err
		}
		if err := fsutil.AtomicWrite(cfg.CLITokenPath(), []byte(secret+"\n"), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "stored a fallback CLI token (operate template, expires %s) in %s (mode 0600); the CLI normally uses the local socket\n",
			tok.ExpiresAt.Format("2006-01-02"), cfg.CLITokenPath())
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
