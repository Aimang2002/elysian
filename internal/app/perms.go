package app

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/Aimang2002/elysian/internal/alert"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/fsutil"
)

type runtimeEntry struct {
	path      string
	recursive bool
}

// runtimeEntries are Elysian's own files and directories in ELYSIAN_HOME
// (SPEC-0013 B7): the directory itself (not recursive), the files the
// panel writes or reads secrets from, and the directories it owns
// (recursive). Anything else there (backups, frp/, the binary) is not
// Elysian's data and is left alone; ELYSIAN_HOME at 0700 keeps other users
// out of all of it.
func runtimeEntries(cfg config.Config) []runtimeEntry {
	h := cfg.Home
	out := []runtimeEntry{{h, false}}
	for _, f := range []string{config.FileName, filepath.Base(cfg.SecretsPath()), alert.NotifyFileName, filepath.Base(cfg.CLITokenPath())} {
		out = append(out, runtimeEntry{filepath.Join(h, f), false})
	}
	for _, d := range []string{cfg.UnitsDir(), cfg.GroupsDir(), filepath.Join(h, alert.RulesDir), filepath.Dir(cfg.DatabasePath()), cfg.LogsDir(), cfg.RunDir(), cfg.ACMEDir()} {
		out = append(out, runtimeEntry{d, true})
	}
	return out
}

// tightenRuntime removes group and other permissions from Elysian's own
// files and directories (SPEC-0013 B7): directories become 0700, files
// 0600 (0700 if executable), only those owned by the panel's user,
// symbolic links never followed. Each change is logged; a failure is
// logged and does not stop the panel.
func tightenRuntime(cfg config.Config, log *slog.Logger) {
	home := cfg.Home
	if real, err := filepath.EvalSymlinks(home); err == nil && real != home {
		// ELYSIAN_HOME given through a link: tighten the directory itself.
		cfg.Home = real
	}
	uid := os.Getuid()
	total := 0
	for _, e := range runtimeEntries(cfg) {
		done, errs := fsutil.Tighten(e.path, e.recursive, uid)
		for _, err := range errs {
			log.Warn("cannot tighten file permissions", "err", err)
		}
		total += len(done)
		for i, c := range done {
			if i == 20 {
				log.Warn("file permissions tightened (more)", "under", e.path, "count", len(done)-i)
				break
			}
			log.Warn("file permissions tightened", "path", c.Path, "from", c.From.String(), "to", c.To.String())
		}
	}
	if total > 0 {
		log.Warn("file permissions were wider than Elysian allows; group and other access removed", "count", total)
	}
}
