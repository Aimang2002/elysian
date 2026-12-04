package tlscert

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Files serves a certificate from PEM files and reads them again when
// they change (modification time, size or inode of either file), so a
// renewed certificate is used without a restart. The check runs at most
// once a second, on a handshake; a handshake never waits for it. When the
// changed files cannot be loaded (for example the certificate was
// replaced but the key not yet), the previous certificate stays in use
// and the next change is tried again.
type Files struct {
	certFile, keyFile string
	log               *slog.Logger
	now               func() time.Time

	cert atomic.Pointer[tls.Certificate]

	// checking is held by the one handshake that checks the files; the
	// fields below belong to it.
	checking sync.Mutex
	checked  time.Time
	stamp    filesStamp
	lastErr  string
}

// CheckInterval is how often, at most, Files looks at the files.
const CheckInterval = time.Second

type fileStamp struct {
	mod  time.Time
	size int64
	ino  uint64
}

type filesStamp struct{ cert, key fileStamp }

// LoadFiles loads the certificate chain and key; an error here stops the
// panel from starting. A key file that other users can read is logged as
// a warning.
func LoadFiles(certFile, keyFile string, log *slog.Logger) (*Files, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	f := &Files{certFile: certFile, keyFile: keyFile, log: log, now: time.Now}
	st, err := f.stampNow()
	if err != nil {
		return nil, err
	}
	c, err := loadPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	f.cert.Store(c)
	f.stamp, f.checked = st, f.now()
	if fi, err := os.Stat(keyFile); err == nil && fi.Mode().Perm()&0o077 != 0 {
		log.Warn("tls key file is readable by other users; chmod 600 it", "path", keyFile, "mode", fi.Mode().Perm().String())
	}
	leaf, _ := leafOf(c)
	log.Info("tls certificate loaded", append([]any{"cert_file", certFile}, describe(leaf)...)...)
	return f, nil
}

func loadPair(certFile, keyFile string) (*tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load tls certificate %s and key %s: %w", certFile, keyFile, err)
	}
	if _, err := leafOf(&c); err != nil {
		return nil, fmt.Errorf("load tls certificate %s: %w", certFile, err)
	}
	return &c, nil
}

func (f *Files) stampNow() (filesStamp, error) {
	var out filesStamp
	for _, x := range []struct {
		path string
		dst  *fileStamp
	}{{f.certFile, &out.cert}, {f.keyFile, &out.key}} {
		fi, err := os.Stat(x.path) // follows links: a renewal often only moves a link
		if err != nil {
			return out, fmt.Errorf("tls: %w", err)
		}
		*x.dst = fileStamp{mod: fi.ModTime(), size: fi.Size()}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			x.dst.ino = uint64(st.Ino)
		}
	}
	return out, nil
}

// GetCertificate returns the current certificate, after looking for
// changed files at most once a second.
func (f *Files) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	f.maybeReload()
	return f.cert.Load(), nil
}

// Current returns the certificate in use.
func (f *Files) Current() *tls.Certificate { return f.cert.Load() }

func (f *Files) maybeReload() {
	if !f.checking.TryLock() {
		return // another handshake is looking
	}
	defer f.checking.Unlock()
	now := f.now()
	if now.Sub(f.checked) < CheckInterval {
		return
	}
	f.checked = now
	st, err := f.stampNow()
	if err != nil {
		// Briefly missing while being replaced; say so once.
		f.warnOnce("tls certificate files cannot be read; still using the loaded certificate", err)
		return
	}
	if st == f.stamp {
		return
	}
	f.stamp = st
	c, err := loadPair(f.certFile, f.keyFile)
	if err != nil {
		f.warnOnce("tls certificate files changed but cannot be loaded; still using the previous certificate", err)
		return
	}
	f.lastErr = ""
	f.cert.Store(c)
	leaf, _ := leafOf(c)
	f.log.Info("tls certificate reloaded", append([]any{"cert_file", f.certFile}, describe(leaf)...)...)
}

func (f *Files) warnOnce(msg string, err error) {
	if err.Error() == f.lastErr {
		return
	}
	f.lastErr = err.Error()
	f.log.Warn(msg, "err", err)
}
