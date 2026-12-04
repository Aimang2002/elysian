package fsutil

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Tightened is one permission change made by Tighten.
type Tightened struct {
	Path     string
	From, To fs.FileMode
}

// Tighten removes the group and other permission bits from path and,
// when recursive, from everything below it (SPEC-0013 B7). It only
// touches regular files, directories and sockets owned by uid; symbolic
// links are never followed or changed, and entries owned by someone else
// are left alone. A missing path is no error. It returns the changes it
// made and the errors it met (it goes on after an error).
func Tighten(path string, recursive bool, uid int) ([]Tightened, []error) {
	var done []Tightened
	var errs []error
	var visit func(p string)
	visit = func(p string) {
		fi, err := os.Lstat(p)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
			return
		}
		mode := fi.Mode()
		if mode&fs.ModeSymlink != 0 || !(mode.IsRegular() || mode.IsDir() || mode&fs.ModeSocket != 0) {
			return
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid {
			return
		}
		if perm := mode.Perm(); perm&0o077 != 0 {
			to := perm &^ 0o077
			if err := os.Chmod(p, to|(mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky))); err != nil {
				errs = append(errs, err)
			} else {
				done = append(done, Tightened{Path: p, From: perm, To: to})
			}
		}
		if mode.IsDir() && recursive {
			entries, err := os.ReadDir(p)
			if err != nil {
				errs = append(errs, err)
				return
			}
			for _, e := range entries {
				visit(filepath.Join(p, e.Name()))
			}
		}
	}
	visit(path)
	return done, errs
}
