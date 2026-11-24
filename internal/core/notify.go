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
