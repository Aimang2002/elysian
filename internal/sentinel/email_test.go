package sentinel

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/notify/smtptest"
)

// The owner's VPS sentinel mails "unreachable" and "recovered" (SPEC-0006
// 3.8 as amended): config from YAML, delivery through SMTP.
func TestSentinelEmailFromYAML(t *testing.T) {
	var down atomic.Bool
	down.Store(true)
	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer health.Close()
	mail := smtptest.Start(t, smtptest.Options{Mode: "none"})

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := fmt.Sprintf(`url: %s
startup_notice: false
channels:
  - name: mail
    type: email
    smtp_host: 127.0.0.1
    smtp_port: %d
    security: none
    from: elysian-sentinel@example.com
    to: [owner@example.com]
`, health.URL, mail.Port)
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if ch := cfg.Channels[0]; ch.Type != "email" || ch.Host != "127.0.0.1" || ch.Port != mail.Port || len(ch.To) != 1 {
		t.Fatalf("parsed channel %+v", ch)
	}
	clock := &manualClock{now: time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)}
	s, err := New(Options{Config: cfg, Clock: clock, Location: time.UTC})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		s.Step(ctx)
		clock.Add(time.Minute)
	}
	down.Store(false)
	s.Step(ctx)

	got := mail.Messages()
	if len(got) != 2 {
		t.Fatalf("want unreachable + recovered mails, got %d", len(got))
	}
	if !strings.Contains(got[0].Subject, "服务器失联") || !strings.Contains(got[1].Subject, "服务器已恢复") ||
		!strings.Contains(got[1].Body, "失联 3 分钟后恢复") || got[0].To[0] != "owner@example.com" {
		t.Fatalf("mails: %q / %q / %q", got[0].Subject, got[1].Subject, got[1].Body)
	}
}

func TestSentinelEmailNeedsTLSForRemoteServers(t *testing.T) {
	cfg := Config{URL: "http://127.0.0.1:1", Channels: []Channel{{}}}
	cfg.Channels[0].Name, cfg.Channels[0].Type = "mail", "email"
	cfg.Channels[0].Host, cfg.Channels[0].Security = "smtp.qq.com", "none"
	cfg.Channels[0].From, cfg.Channels[0].To = "a@example.com", []string{"b@example.com"}
	cfg.Channels[0].SecretRef = "smtp_password"
	if err := cfg.Validate(); err == nil {
		t.Fatal("plain SMTP to a remote server must be refused")
	}
}

// The shipped example must stay a valid config.
func TestConfigExampleLoads(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "deploy", "sentinel", "config.yaml.example"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Channels) != 1 || cfg.Channels[0].Type != "email" || cfg.Channels[0].SecretRef != "smtp_password" {
		t.Fatalf("example channels: %+v", cfg.Channels)
	}
}
