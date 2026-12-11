package core

import (
	"context"
	"time"
)

// Message is one notification to deliver.
type Message struct {
	Title    string            `json:"title"`
	Body     string            `json:"body"`
	Severity Severity          `json:"severity"`
	Labels   map[string]string `json:"labels,omitempty"`
	Links    []Link            `json:"links,omitempty"`
	Time     time.Time         `json:"time"`
}

// Text is the message as plain text: the title, the body and the first
// link, one per line (channels without separate title fields use it).
func (m Message) Text() string {
	s := m.Title
	if m.Body != "" {
		s += "\n" + m.Body
	}
	if len(m.Links) > 0 && m.Links[0].URL != "" {
		s += "\n" + m.Links[0].URL
	}
	return s
}

// Notifier delivers a message to one channel (webhook, QQ via OneBot, ...).
// Deciding what to send, deduplication and silencing belong to the alerting
// subsystem, not to notifiers.
//
// Contract for implementers: Send honours ctx deadlines, returns an error on
// failure so the caller can retry, and never includes secrets in errors.
type Notifier interface {
	Kind() string
	Send(ctx context.Context, msg Message) error
}

// ChannelConfig configures one notification channel. Secrets are never part
// of it: SecretRef names an entry of $ELYSIAN_HOME/secrets.yaml.
type ChannelConfig struct {
	Name string `json:"name" yaml:"name"`
	// Type is the notifier kind: qq, bark, serverchan, webhook.
	Type string `json:"type" yaml:"type"`
	// URL is the endpoint: the OneBot HTTP API (qq), the server (bark,
	// serverchan; default their public servers) or the target (webhook).
	URL string `json:"url,omitempty" yaml:"url,omitempty"`
	// SecretRef names the secret: the OneBot access token (qq, optional),
	// the device key (bark), the send key (serverchan), the signing key
	// (webhook, optional).
	SecretRef string `json:"secret_ref,omitempty" yaml:"secret_ref,omitempty"`
	// UserID or GroupID is the QQ target (qq only).
	UserID  string `json:"user_id,omitempty" yaml:"user_id,omitempty"`
	GroupID string `json:"group_id,omitempty" yaml:"group_id,omitempty"`
	// DependsOnUnit is a managed unit the channel needs (QQ needs its OneBot client);
	// while it does not run, the channel counts as unavailable.
	DependsOnUnit string `json:"depends_on_unit,omitempty" yaml:"depends_on_unit,omitempty"`
	// Disabled channels receive nothing.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`
}

// SecretSource looks up secrets by name. ok is false when the name is not
// configured.
type SecretSource interface {
	Secret(name string) (value string, ok bool, err error)
}

// NotifierFactory builds notifiers of one kind from channel configs.
//
// Contract for implementers: New validates the config without contacting
// anything; the notifier reads its secret through secrets at send time (so
// edits of the secrets file apply without a restart) and never returns or
// logs it.
type NotifierFactory interface {
	Kind() string
	// NeedsSecret reports whether a channel of this kind cannot work
	// without its secret_ref.
	NeedsSecret() bool
	New(cfg ChannelConfig, secrets SecretSource) (Notifier, error)
}
