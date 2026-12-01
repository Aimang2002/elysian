// Package notify implements the notification channels of SPEC-0006 3.4:
// qq (OneBot 11 HTTP, as served by NapCat or LLOneBot), bark, serverchan, a
// signed generic webhook and, for the sentinel only, email (email.go), plus the secrets file the channels read their keys from.
//
// Notifiers only deliver; deciding what to send, deduplication, silencing
// and retries belong to the alerting subsystem. No error a notifier
// returns ever contains its secret: URLs that embed one (Bark, Server酱)
// are redacted before an error leaves this package.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Kinds of channels.
const (
	KindQQ         = "qq"
	KindBark       = "bark"
	KindServerChan = "serverchan"
	KindWebhook    = "webhook"
)

// Default public servers. Tests and the development instance always
// configure a local URL instead.
const (
	DefaultBarkServer       = "https://api.day.app"
	DefaultServerChanServer = "https://sctapi.ftqq.com"
)

// SignatureHeader carries the webhook's HMAC-SHA256 signature of the body,
// "sha256=<hex>"; TimestampHeader carries the Unix time the body states too.
const (
	SignatureHeader = "X-Ops-Signature-256"
	TimestampHeader = "X-Ops-Timestamp"
)

// Factories returns the factories of all built-in channel kinds.
func Factories(client *http.Client) []core.NotifierFactory {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	return []core.NotifierFactory{
		factory{kind: KindQQ, needsSecret: false, client: client},
		factory{kind: KindBark, needsSecret: true, client: client},
		factory{kind: KindServerChan, needsSecret: true, client: client},
		factory{kind: KindWebhook, needsSecret: false, client: client},
	}
}

// NewRegistry returns a registry with the built-in channel kinds.
func NewRegistry(client *http.Client) *core.Registry[core.NotifierFactory] {
	r := core.NewRegistry[core.NotifierFactory]("notifier")
	for _, f := range Factories(client) {
		_ = r.Register(f.Kind(), f)
	}
	return r
}

type factory struct {
	kind        string
	needsSecret bool
	client      *http.Client
}

func (f factory) Kind() string      { return f.kind }
func (f factory) NeedsSecret() bool { return f.needsSecret }

func (f factory) New(cfg core.ChannelConfig, secrets core.SecretSource) (core.Notifier, error) {
	if err := Validate(cfg, f.needsSecret); err != nil {
		return nil, err
	}
	return &notifier{cfg: cfg, secrets: secrets, client: f.client}, nil
}

// Validate checks a channel config of a known kind.
func Validate(cfg core.ChannelConfig, needsSecret bool) error {
	if cfg.Name == "" {
		return core.NewError(core.CodeInvalidArgument, "channel name is required")
	}
	if needsSecret && cfg.SecretRef == "" {
		return core.Errorf(core.CodeInvalidArgument, "channel %s: secret_ref is required for %s", cfg.Name, cfg.Type)
	}
	if cfg.URL != "" {
		u, err := url.Parse(cfg.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: url must be an http(s) URL", cfg.Name)
		}
		if u.User != nil {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: put credentials in secrets.yaml, not in the url", cfg.Name)
		}
	}
	switch cfg.Type {
	case KindQQ:
		if cfg.URL == "" {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: url (the OneBot HTTP API) is required", cfg.Name)
		}
		if (cfg.UserID == "") == (cfg.GroupID == "") {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: set exactly one of user_id and group_id", cfg.Name)
		}
		for _, v := range []string{cfg.UserID, cfg.GroupID} {
			if v != "" {
				if _, err := strconv.ParseInt(v, 10, 64); err != nil {
					return core.Errorf(core.CodeInvalidArgument, "channel %s: QQ numbers are digits", cfg.Name)
				}
			}
		}
	case KindWebhook:
		if cfg.URL == "" {
			return core.Errorf(core.CodeInvalidArgument, "channel %s: url is required", cfg.Name)
		}
	case KindBark, KindServerChan:
	default:
		return core.Errorf(core.CodeInvalidArgument, "channel %s: unknown type %q", cfg.Name, cfg.Type)
	}
	return nil
}

type notifier struct {
	cfg     core.ChannelConfig
	secrets core.SecretSource
	client  *http.Client
}

func (n *notifier) Kind() string { return n.cfg.Type }

// secret returns the channel's secret ("" when it has no secret_ref).
func (n *notifier) secret() (string, error) {
	if n.cfg.SecretRef == "" {
		return "", nil
	}
	if n.secrets == nil {
		return "", fmt.Errorf("secret %s is not configured", n.cfg.SecretRef)
	}
	v, ok, err := n.secrets.Secret(n.cfg.SecretRef)
	if err != nil {
		return "", err
	}
	if !ok || v == "" {
		return "", fmt.Errorf("secret %s is not configured", n.cfg.SecretRef)
	}
	return v, nil
}

// Send implements core.Notifier.
func (n *notifier) Send(ctx context.Context, msg core.Message) error {
	secret, err := n.secret()
	if err != nil {
		return err
	}
	var (
		target  string
		body    []byte
		headers = map[string]string{"Content-Type": "application/json"}
	)
	switch n.cfg.Type {
	case KindQQ:
		action, payload := "send_private_msg", map[string]any{"message": msg.Text(), "auto_escape": true}
		if n.cfg.GroupID != "" {
			action = "send_group_msg"
			id, _ := strconv.ParseInt(n.cfg.GroupID, 10, 64)
			payload["group_id"] = id
		} else {
			id, _ := strconv.ParseInt(n.cfg.UserID, 10, 64)
			payload["user_id"] = id
		}
		target = strings.TrimRight(n.cfg.URL, "/") + "/" + action
		body, _ = json.Marshal(payload)
		if secret != "" {
			headers["Authorization"] = "Bearer " + secret
		}
	case KindBark:
		server := n.cfg.URL
		if server == "" {
			server = DefaultBarkServer
		}
		target = strings.TrimRight(server, "/") + "/" + url.PathEscape(secret)
		level := "active"
		if msg.Severity == core.SeverityCritical {
			level = "timeSensitive"
		}
		payload := map[string]any{"title": msg.Title, "body": msg.Body, "level": level, "group": "Operations"}
		if len(msg.Links) > 0 && msg.Links[0].URL != "" {
			payload["url"] = msg.Links[0].URL
		}
		body, _ = json.Marshal(payload)
	case KindServerChan:
		server := n.cfg.URL
		if server == "" {
			server = DefaultServerChanServer
		}
		target = strings.TrimRight(server, "/") + "/" + url.PathEscape(secret) + ".send"
		desp := msg.Body
		if len(msg.Links) > 0 && msg.Links[0].URL != "" {
			desp += "\n\n" + msg.Links[0].URL
		}
		body, _ = json.Marshal(map[string]any{"title": msg.Title, "desp": desp})
	case KindWebhook:
		target = n.cfg.URL
		body, _ = json.Marshal(map[string]any{
			"title": msg.Title, "body": msg.Body, "text": msg.Text(), "severity": msg.Severity, "labels": msg.Labels,
			"links": msg.Links, "time": msg.Time, "timestamp": msg.Time.Unix(),
		})
		if secret != "" {
			headers[SignatureHeader] = Sign(secret, body)
		}
		headers[TimestampHeader] = strconv.FormatInt(msg.Time.Unix(), 10)
	default:
		return fmt.Errorf("unknown channel type %q", n.cfg.Type)
	}
	return redact(n.post(ctx, target, body, headers), secret)
}

func (n *notifier) post(ctx context.Context, target string, body []byte, headers map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := n.client.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", n.cfg.Type, err)
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("%s: HTTP %d", n.cfg.Type, res.StatusCode)
	}
	return checkReply(n.cfg.Type, data)
}

// checkReply reads the services' own success flags: OneBot answers
// {"status":"ok","retcode":0}, Bark {"code":200}, Server酱 {"code":0}.
func checkReply(kind string, data []byte) error {
	var r struct {
		Status  string          `json:"status"`
		Retcode *int            `json:"retcode"`
		Code    *int            `json:"code"`
		Message json.RawMessage `json:"message"`
	}
	if len(bytes.TrimSpace(data)) == 0 || json.Unmarshal(data, &r) != nil {
		if kind == KindWebhook {
			return nil
		}
		return fmt.Errorf("%s: unexpected reply", kind)
	}
	switch kind {
	case KindQQ:
		if r.Status == "failed" || (r.Retcode != nil && *r.Retcode != 0) {
			code := -1
			if r.Retcode != nil {
				code = *r.Retcode
			}
			return fmt.Errorf("qq: OneBot retcode %d", code)
		}
	case KindBark:
		if r.Code != nil && *r.Code != 200 {
			return fmt.Errorf("bark: code %d", *r.Code)
		}
	case KindServerChan:
		if r.Code != nil && *r.Code != 0 {
			return fmt.Errorf("serverchan: code %d", *r.Code)
		}
	}
	return nil
}

// Sign returns the webhook signature of body: "sha256=" + hex HMAC-SHA256.
func Sign(key string, body []byte) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// Verify checks a webhook signature in constant time.
func Verify(key string, body []byte, signature string) bool {
	return hmac.Equal([]byte(Sign(key, body)), []byte(signature))
}

// redact replaces the secret (and its URL-escaped form) in err's text.
func redact(err error, secret string) error {
	if err == nil || secret == "" {
		return err
	}
	msg := err.Error()
	for _, s := range []string{secret, url.PathEscape(secret), url.QueryEscape(secret)} {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
		}
	}
	return redactedError(msg)
}

type redactedError string

func (e redactedError) Error() string { return string(e) }
