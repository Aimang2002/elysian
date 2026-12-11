// Package sentinel is the external watchdog of SPEC-0006 3.8 (`elysian
// sentinel`): it runs on another machine (the VPS), asks the panel's health
// endpoint once a minute and notifies through channels that do not depend
// on the server (Bark, Server酱, email) when the server stops answering, every 30
// minutes while it stays unreachable, and once it is back. It needs no
// database and no permission on the panel.
package sentinel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/notify"
)

// Config is ~/.config/elysian-sentinel/config.yaml.
type Config struct {
	// URL is the panel's health endpoint (required, http or https); any
	// 2xx answer counts as up.
	URL string `yaml:"url"`
	// Name is how messages call the server (default "服务器").
	Name     string        `yaml:"name"`
	Interval core.Duration `yaml:"interval"` // between checks [60s]
	Timeout  core.Duration `yaml:"timeout"`  // of one check [10s]
	// Failures in a row before "unreachable" is sent [3].
	Failures int `yaml:"failures"`
	// Repeat is the reminder interval while unreachable [30m].
	Repeat core.Duration `yaml:"repeat"`
	// StartupNotice sends "哨兵已启动" when the sentinel starts [true].
	StartupNotice *bool `yaml:"startup_notice"`
	// Channels: bark, serverchan and email only (they do not depend on
	// the server); their secret_ref names entries of the secrets file.
	Channels []Channel `yaml:"channels"`
}

// Channel is one sentinel channel: the common channel fields plus, for
// type email, the SMTP settings (smtp_host, smtp_port, security, username,
// from, to).
type Channel struct {
	core.ChannelConfig `yaml:",inline"`
	notify.SMTPConfig  `yaml:",inline"`
}

// DefaultDir is ~/.config/elysian-sentinel (or
// $XDG_CONFIG_HOME/elysian-sentinel). When that directory does not exist
// but ~/.config/ops-sentinel (its name before SPEC-0011) does, the old one
// is returned, so an existing sentinel keeps its config after the binary
// is replaced.
func DefaultDir() string {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config")
	}
	return resolveDir(base)
}

// LegacyDirNames are the sentinel's config directory names before the
// renames, newest first: SPEC-0016 (hearth) and SPEC-0011 (ops).
var LegacyDirNames = []string{"hearth-sentinel", "ops-sentinel"}

// resolveDir picks base/elysian-sentinel, or the newest old directory when
// only old ones exist.
func resolveDir(base string) string {
	dir := filepath.Join(base, "elysian-sentinel")
	if _, err := os.Stat(dir); err != nil {
		for _, name := range LegacyDirNames {
			old := filepath.Join(base, name)
			if fi, err := os.Stat(old); err == nil && fi.IsDir() {
				return old
			}
		}
	}
	return dir
}

// Load reads and checks a config file, applying the defaults.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("sentinel config: %w", err)
	}
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("sentinel config %s: %w", path, err)
	}
	c.applyDefaults()
	return c, c.Validate()
}

func (c *Config) applyDefaults() {
	if c.Name == "" {
		c.Name = "服务器"
	}
	if c.Interval <= 0 {
		c.Interval = core.Duration(time.Minute)
	}
	if c.Timeout <= 0 {
		c.Timeout = core.Duration(10 * time.Second)
	}
	if c.Failures <= 0 {
		c.Failures = 3
	}
	if c.Repeat <= 0 {
		c.Repeat = core.Duration(30 * time.Minute)
	}
	if c.StartupNotice == nil {
		on := true
		c.StartupNotice = &on
	}
}

// Validate checks the config.
func (c Config) Validate() error {
	if c.URL == "" {
		return errors.New("sentinel config: url is required: the panel's health endpoint, for example https://panel.example.com/api/v1/healthz")
	}
	if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("sentinel config: url %q must be an absolute http or https address", c.URL)
	}
	if len(c.Channels) == 0 {
		return errors.New("sentinel config: at least one channel (bark, serverchan or email) is required")
	}
	for _, ch := range c.Channels {
		var err error
		switch ch.Type {
		case notify.KindBark, notify.KindServerChan:
			err = notify.Validate(ch.ChannelConfig, true)
		case notify.KindEmail:
			err = notify.ValidateEmail(ch.ChannelConfig, ch.SMTPConfig)
		default:
			return fmt.Errorf("sentinel config: channel %s: only bark, serverchan and email are allowed (they do not depend on the server)", ch.Name)
		}
		if err != nil {
			return fmt.Errorf("sentinel config: %w", err)
		}
	}
	return nil
}

// Options are the sentinel's dependencies (tests inject them).
type Options struct {
	Config    Config
	Secrets   core.SecretSource
	Clock     core.Clock
	Logger    *slog.Logger
	HTTP      *http.Client // for the health check
	Notifiers *core.Registry[core.NotifierFactory]
	Location  *time.Location
	// RetryDelay between send attempts [5s]; a message is tried 3 times.
	RetryDelay time.Duration
}

// Sentinel watches one health endpoint.
type Sentinel struct {
	opts     Options
	cfg      Config
	log      *slog.Logger
	channels []namedNotifier

	// State, owned by the goroutine calling Step.
	fails     int
	firstFail time.Time
	down      bool
	lastAlert time.Time
	lastErr   string
}

type namedNotifier struct {
	name string
	n    core.Notifier
}

// New builds a sentinel.
func New(opts Options) (*Sentinel, error) {
	if opts.Clock == nil {
		opts.Clock = core.SystemClock{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}
	if opts.HTTP == nil {
		opts.HTTP = &http.Client{}
	}
	if opts.Notifiers == nil {
		opts.Notifiers = notify.NewRegistry(nil)
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = 5 * time.Second
	}
	cfg := opts.Config
	cfg.applyDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	s := &Sentinel{opts: opts, cfg: cfg, log: opts.Logger.With("component", "sentinel")}
	for _, ch := range cfg.Channels {
		var (
			n   core.Notifier
			err error
		)
		if ch.Type == notify.KindEmail {
			n, err = notify.NewEmail(ch.ChannelConfig, ch.SMTPConfig, opts.Secrets)
		} else {
			f, _ := opts.Notifiers.Get(ch.Type)
			n, err = f.New(ch.ChannelConfig, opts.Secrets)
		}
		if err != nil {
			return nil, err
		}
		s.channels = append(s.channels, namedNotifier{name: ch.Name, n: n})
	}
	return s, nil
}

// Run sends the start-up notice (unless turned off), then checks every
// interval until ctx is done.
func (s *Sentinel) Run(ctx context.Context) error {
	if *s.cfg.StartupNotice {
		s.notify(ctx, core.Message{Title: "🔔 哨兵已启动", Severity: core.SeverityInfo,
			Body: fmt.Sprintf("每 %s 检查一次 %s；连续 %d 次失败时通知。", s.cfg.Interval.D(), s.cfg.URL, s.cfg.Failures)})
	}
	t := s.opts.Clock.NewTicker(s.cfg.Interval.D())
	defer t.Stop()
	s.Step(ctx)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C():
			s.Step(ctx)
		}
	}
}

// Check asks the health endpoint once.
func (s *Sentinel) Check(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, s.cfg.Timeout.D())
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, s.cfg.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "elysian-sentinel")
	res, err := s.opts.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	return nil
}

// Step runs one check and sends what the result calls for: "unreachable"
// after the configured failures in a row, a reminder every Repeat while it
// stays down, "recovered" (with the outage's length) on the first success.
func (s *Sentinel) Step(ctx context.Context) {
	err := s.Check(ctx)
	now := s.opts.Clock.Now()
	if err == nil {
		if s.down {
			lasted := now.Sub(s.firstFail)
			s.notify(ctx, core.Message{Title: "✅ " + s.cfg.Name + "已恢复", Severity: core.SeverityCritical, Time: now,
				Body: fmt.Sprintf("失联 %s后恢复\n%s", span(lasted), now.In(s.opts.Location).Format("2006-01-02 15:04:05"))})
			s.log.Info("server is back", "down_for", lasted)
		}
		s.fails, s.down, s.lastErr = 0, false, ""
		return
	}
	s.lastErr = err.Error()
	s.fails++
	if s.fails == 1 {
		s.firstFail = now
	}
	s.log.Warn("health check failed", "url", s.cfg.URL, "fails", s.fails, "err", err)
	switch {
	case !s.down && s.fails >= s.cfg.Failures:
		s.down, s.lastAlert = true, now
		s.notify(ctx, core.Message{Title: "🔴 critical · " + s.cfg.Name + "失联", Severity: core.SeverityCritical, Time: now,
			Body: fmt.Sprintf("连续 %d 次检查失败：%s\n最后一次错误：%s\n首次失败 %s", s.fails, s.cfg.URL, s.lastErr,
				s.firstFail.In(s.opts.Location).Format("2006-01-02 15:04:05"))})
	case s.down && now.Sub(s.lastAlert) >= s.cfg.Repeat.D():
		s.lastAlert = now
		s.notify(ctx, core.Message{Title: "🔴 critical · " + s.cfg.Name + "仍然失联", Severity: core.SeverityCritical, Time: now,
			Body: fmt.Sprintf("已失联 %s：%s\n最后一次错误：%s", span(now.Sub(s.firstFail)), s.cfg.URL, s.lastErr)})
	}
}

// Down reports whether the sentinel considers the server unreachable.
func (s *Sentinel) Down() bool { return s.down }

// notify sends to every channel, each up to three times.
func (s *Sentinel) notify(ctx context.Context, msg core.Message) {
	if msg.Time.IsZero() {
		msg.Time = s.opts.Clock.Now()
	}
	for _, ch := range s.channels {
		var err error
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 && !sleep(ctx, s.opts.Clock, s.opts.RetryDelay) {
				return
			}
			sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = ch.n.Send(sctx, msg)
			cancel()
			if err == nil {
				break
			}
		}
		if err != nil {
			s.log.Error("notification failed", "channel", ch.name, "err", err)
		} else {
			s.log.Info("notification sent", "channel", ch.name, "title", msg.Title)
		}
	}
}

// Test sends one test message through every channel and returns the
// first error.
func (s *Sentinel) Test(ctx context.Context) error {
	var first error
	for _, ch := range s.channels {
		err := ch.n.Send(ctx, core.Message{Title: "🔔 哨兵测试", Body: "这是 elysian sentinel 的测试消息。", Severity: core.SeverityInfo,
			Time: s.opts.Clock.Now()})
		if err != nil && first == nil {
			first = fmt.Errorf("%s: %w", ch.name, err)
		}
	}
	return first
}

func sleep(ctx context.Context, c core.Clock, d time.Duration) bool {
	done := make(chan struct{})
	t := c.AfterFunc(d, func() { close(done) })
	select {
	case <-done:
		return true
	case <-ctx.Done():
		t.Stop()
		return false
	}
}

// span renders a duration in Chinese ("1 小时 5 分钟").
func span(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(d.Seconds()))
	}
	d = d.Round(time.Minute)
	h, m := int(d.Hours()), int(d.Minutes())%60
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", h, m)
	case h > 0:
		return fmt.Sprintf("%d 小时", h)
	}
	return fmt.Sprintf("%d 分钟", m)
}
