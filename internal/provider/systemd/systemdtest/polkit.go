package systemdtest

import (
	"fmt"
	"sync"

	"github.com/godbus/dbus/v5"
)

// Polkit is a fake polkit authority on a fake bus: it answers
// CheckAuthorization with a function of the action and its details, and
// records every question.
type Polkit struct {
	conn *dbus.Conn

	mu    sync.Mutex
	allow func(action string, details map[string]string) bool
	asked []PolkitQuestion
}

// PolkitQuestion is one CheckAuthorization call.
type PolkitQuestion struct {
	Subject string // the subject kind
	Name    string // the subject's bus name
	Action  string
	Details map[string]string
	Flags   uint32
}

// polkitSubject is (sa{sv}).
type polkitSubject struct {
	Kind    string
	Details map[string]dbus.Variant
}

// polkitResult is (bba{ss}).
type polkitResult struct {
	Authorized bool
	Challenge  bool
	Details    map[string]string
}

// authority is the exported object; only CheckAuthorization is exported.
type authority struct{ p *Polkit }

// CheckAuthorization is polkit's method.
func (a authority) CheckAuthorization(subject polkitSubject, action string, details map[string]string, flags uint32, _ string) (polkitResult, *dbus.Error) {
	name, _ := subject.Details["name"].Value().(string)
	a.p.mu.Lock()
	a.p.asked = append(a.p.asked, PolkitQuestion{Subject: subject.Kind, Name: name, Action: action, Details: details, Flags: flags})
	allow := a.p.allow
	a.p.mu.Unlock()
	return polkitResult{Authorized: allow != nil && allow(action, details), Details: map[string]string{}}, nil
}

// StartPolkit owns org.freedesktop.PolicyKit1 on the bus of s. allow
// decides every answer (nil: always no).
func StartPolkit(s *Server, allow func(action string, details map[string]string) bool) (*Polkit, error) {
	conn, err := dbus.Connect(s.Address())
	if err != nil {
		return nil, fmt.Errorf("fake polkit: connect: %w", err)
	}
	p := &Polkit{conn: conn, allow: allow}
	if err := conn.Export(authority{p}, "/org/freedesktop/PolicyKit1/Authority", "org.freedesktop.PolicyKit1.Authority"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reply, err := conn.RequestName("org.freedesktop.PolicyKit1", dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		_ = conn.Close()
		return nil, fmt.Errorf("fake polkit: request name: %v (%v)", err, reply)
	}
	return p, nil
}

// SetAllow replaces the answering function.
func (p *Polkit) SetAllow(allow func(action string, details map[string]string) bool) {
	p.mu.Lock()
	p.allow = allow
	p.mu.Unlock()
}

// Asked returns the questions so far.
func (p *Polkit) Asked() []PolkitQuestion {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]PolkitQuestion(nil), p.asked...)
}

// Close releases the name.
func (p *Polkit) Close() { _ = p.conn.Close() }
