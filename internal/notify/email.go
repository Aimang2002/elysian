package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// KindEmail is the SMTP channel. Only the sentinel offers it (SPEC-0006
// 3.8): mail does not depend on the server the sentinel watches.
const KindEmail = "email"

// SMTP security modes.
const (
	SecurityTLS      = "tls"      // implicit TLS, usually port 465
	SecurityStartTLS = "starttls" // STARTTLS, usually port 587
	SecurityNone     = "none"     // plain text; loopback servers only (development)
)

// SMTPConfig is the mail part of an email channel. The password (or the
// provider's authorization code) is the channel's secret_ref.
type SMTPConfig struct {
	Host string `json:"smtp_host,omitempty" yaml:"smtp_host,omitempty"`
	// Port defaults to 465 (tls), 587 (starttls) or 25 (none).
	Port int `json:"smtp_port,omitempty" yaml:"smtp_port,omitempty"`
	// Security is tls (default), starttls or none (loopback only).
	Security string `json:"security,omitempty" yaml:"security,omitempty"`
	// Username logs in; it defaults to From.
	Username string `json:"username,omitempty" yaml:"username,omitempty"`
	// From is the sender address; it defaults to Username.
	From string   `json:"from,omitempty" yaml:"from,omitempty"`
	To   []string `json:"to,omitempty" yaml:"to,omitempty"`
	// TLS overrides the TLS client config (tests only).
	TLS *tls.Config `json:"-" yaml:"-"`
}

func (c *SMTPConfig) applyDefaults() {
	if c.Security == "" {
		c.Security = SecurityTLS
	}
	if c.Port == 0 {
		switch c.Security {
		case SecurityStartTLS:
			c.Port = 587
		case SecurityNone:
			c.Port = 25
		default:
			c.Port = 465
		}
	}
	if c.From == "" {
		c.From = c.Username
	}
	if c.Username == "" {
		c.Username = c.From
	}
}

// ValidateEmail checks an email channel; ch carries the name and the
// secret_ref (the SMTP password), smtp the mail settings.
func ValidateEmail(ch core.ChannelConfig, smtpCfg SMTPConfig) error {
	smtpCfg.applyDefaults()
	if ch.Name == "" {
		return core.NewError(core.CodeInvalidArgument, "channel name is required")
	}
	if smtpCfg.Host == "" {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: smtp_host is required", ch.Name)
	}
	if smtpCfg.Port <= 0 || smtpCfg.Port > 65535 {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: smtp_port is out of range", ch.Name)
	}
	switch smtpCfg.Security {
	case SecurityTLS, SecurityStartTLS:
	case SecurityNone:
		if !isLoopback(smtpCfg.Host) {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: security none is only allowed for a loopback smtp_host", ch.Name)
		}
	default:
		return core.Errorf(core.CodeInvalidArgument, "channel %s: security must be tls, starttls or none", ch.Name)
	}
	if smtpCfg.From == "" {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: from (or username) is required", ch.Name)
	}
	if _, err := mail.ParseAddress(smtpCfg.From); err != nil {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: from is not an email address", ch.Name)
	}
	if len(smtpCfg.To) == 0 {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: to needs at least one address", ch.Name)
	}
	for _, a := range smtpCfg.To {
		if _, err := mail.ParseAddress(a); err != nil {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: %q is not an email address", ch.Name, a)
		}
	}
	if ch.SecretRef == "" && smtpCfg.Security != SecurityNone {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: secret_ref (the SMTP password) is required", ch.Name)
	}
	return nil
}

// NewEmail returns an SMTP notifier.
func NewEmail(ch core.ChannelConfig, smtpCfg SMTPConfig, secrets core.SecretSource) (core.Notifier, error) {
	if err := ValidateEmail(ch, smtpCfg); err != nil {
		return nil, err
	}
	smtpCfg.applyDefaults()
	return &emailNotifier{notifier: notifier{cfg: ch, secrets: secrets}, smtp: smtpCfg}, nil
}

type emailNotifier struct {
	notifier
	smtp SMTPConfig
}

func (n *emailNotifier) Kind() string { return KindEmail }

// Send implements core.Notifier.
func (n *emailNotifier) Send(ctx context.Context, msg core.Message) error {
	secret, err := n.secret()
	if err != nil {
		return err
	}
	return redact(n.send(ctx, msg, secret), secret)
}

func (n *emailNotifier) send(ctx context.Context, msg core.Message, password string) error {
	c := n.smtp
	addr := net.JoinHostPort(c.Host, strconv.Itoa(c.Port))
	deadline := time.Now().Add(30 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	tlsCfg := c.TLS
	if tlsCfg == nil {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	tlsCfg = tlsCfg.Clone()
	if tlsCfg.ServerName == "" {
		tlsCfg.ServerName = c.Host
	}

	d := &net.Dialer{Deadline: deadline}
	if c.Security == SecurityTLS {
		tconn, err := (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("email: connect %s: %w", addr, err)
		}
		return n.session(tconn, deadline, tlsCfg, msg, password)
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("email: connect %s: %w", addr, err)
	}
	return n.session(conn, deadline, tlsCfg, msg, password)
}

func (n *emailNotifier) session(conn net.Conn, deadline time.Time, tlsCfg *tls.Config, msg core.Message, password string) error {
	c := n.smtp
	_ = conn.SetDeadline(deadline)
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("email: %w", err)
	}
	defer client.Close()
	if err := client.Hello("elysian-sentinel"); err != nil {
		return fmt.Errorf("email: EHLO: %w", err)
	}
	if c.Security == SecurityStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("email: %s does not offer STARTTLS", c.Host)
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("email: STARTTLS: %w", err)
		}
	}
	if password != "" {
		if ok, _ := client.Extension("AUTH"); !ok {
			return fmt.Errorf("email: %s does not offer AUTH", c.Host)
		}
		if err := client.Auth(smtp.PlainAuth("", c.Username, password, c.Host)); err != nil {
			return fmt.Errorf("email: login: %w", err)
		}
	}
	from, _ := mail.ParseAddress(c.From)
	if err := client.Mail(from.Address); err != nil {
		return fmt.Errorf("email: MAIL FROM: %w", err)
	}
	for _, a := range c.To {
		to, _ := mail.ParseAddress(a)
		if err := client.Rcpt(to.Address); err != nil {
			return fmt.Errorf("email: RCPT TO %s: %w", to.Address, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("email: DATA: %w", err)
	}
	if _, err := w.Write(buildMail(from, c.To, msg)); err != nil {
		return fmt.Errorf("email: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("email: %w", err)
	}
	_ = client.Quit()
	return nil
}

// buildMail renders msg as a UTF-8 plain-text mail (base64 body).
func buildMail(from *mail.Address, to []string, msg core.Message) []byte {
	t := msg.Time
	if t.IsZero() {
		t = time.Now()
	}
	var id [12]byte
	_, _ = rand.Read(id[:])
	domain := "elysian-sentinel.local"
	if i := strings.LastIndex(from.Address, "@"); i >= 0 {
		domain = from.Address[i+1:]
	}
	body := msg.Body
	if len(msg.Links) > 0 && msg.Links[0].URL != "" {
		body += "\n\n" + msg.Links[0].URL
	}
	body = strings.ReplaceAll(body, "\n", "\r\n")

	var b bytes.Buffer
	hdr := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	hdr("From", from.String())
	hdr("To", strings.Join(to, ", "))
	hdr("Subject", mime.BEncoding.Encode("utf-8", msg.Title))
	hdr("Date", t.Format(time.RFC1123Z))
	hdr("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+domain+">")
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", `text/plain; charset="utf-8"`)
	hdr("Content-Transfer-Encoding", "base64")
	if msg.Severity == core.SeverityCritical {
		hdr("X-Priority", "1")
	}
	b.WriteString("\r\n")
	enc := base64.StdEncoding.EncodeToString([]byte(body))
	for len(enc) > 76 {
		b.WriteString(enc[:76] + "\r\n")
		enc = enc[76:]
	}
	b.WriteString(enc + "\r\n")
	return b.Bytes()
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
