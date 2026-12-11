package app

import (
	"strings"
	"sync"
	"time"

	"log/slog"

	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/tlscert"
)

// newTLS builds the certificate source of the panel's own HTTPS
// (SPEC-0013 C1): nil when TLS is off; acme is set when the certificate
// comes from an ACME CA (its renewal loop runs in Run). Certificate files
// that cannot be loaded stop the panel from starting.
func newTLS(cfg config.Config, opts Options) (src tlscert.Source, acme *tlscert.ACME, err error) {
	t := cfg.TLS
	switch {
	case t.CertFile != "":
		f, err := tlscert.LoadFiles(t.CertFile, t.KeyFile, opts.Logger.With("component", "tls"))
		if err != nil {
			return nil, nil, err
		}
		return f, nil, nil
	case t.ACME != nil:
		o := tlscert.ACMEOptions{Domains: t.ACME.Domains, Email: t.ACME.Email, DirectoryURL: t.ACME.DirectoryURL,
			CacheDir: cfg.ACMEDir(), Log: opts.Logger.With("component", "tls")}
		if o.DirectoryURL == "" {
			o.DirectoryURL = config.LetsEncryptURL
		}
		if opts.ACME != nil {
			opts.ACME(&o)
		}
		m, err := tlscert.NewACME(o)
		if err != nil {
			return nil, nil, err
		}
		return m, m, nil
	}
	return nil, nil, nil
}

// serverErrorLog receives the HTTP server's own error log. Failed TLS
// handshakes (scanners, plain HTTP sent to the HTTPS port, clients that
// distrust the certificate) are not logged one by one on a public
// address: the first is logged, then at most one line a minute with the
// count since the last line. Everything else is logged as a warning.
type serverErrorLog struct {
	log *slog.Logger
	now func() time.Time

	mu    sync.Mutex
	last  time.Time
	count int
}

func (l *serverErrorLog) Write(p []byte) (int, error) {
	msg := strings.TrimSpace(string(p))
	if !strings.Contains(msg, "TLS handshake error") {
		l.log.Warn(msg)
		return len(p), nil
	}
	now := l.now()
	l.mu.Lock()
	l.count++
	n := 0
	if l.last.IsZero() || now.Sub(l.last) >= time.Minute {
		n, l.count, l.last = l.count, 0, now
	}
	l.mu.Unlock()
	if n > 0 {
		l.log.Warn("tls handshakes failed", "count", n, "last", msg)
	}
	return len(p), nil
}
