// Package smtptest is a minimal SMTP server for tests and the development
// fake receiver (cmd/fake-notify): plain, implicit TLS or STARTTLS, AUTH
// PLAIN, and it keeps every message it accepts. It is not a mail server.
package smtptest

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"io"
	"mime"
	"net"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"
)

// Options configure a server.
type Options struct {
	// Mode is "tls" (implicit), "starttls" or "none".
	Mode string
	// Cert serves TLS (tls and starttls modes).
	Cert tls.Certificate
	// Password, when set, is required through AUTH PLAIN; any user name.
	Password string
	// EchoAuth makes a failed login's reply quote the credentials, so tests
	// can check that the client redacts what the server sends back.
	EchoAuth bool
	// OnMessage is called for every accepted message.
	OnMessage func(Message)
}

// Message is one accepted mail.
type Message struct {
	Time    time.Time `json:"time"`
	User    string    `json:"user,omitempty"`
	TLS     bool      `json:"tls"`
	From    string    `json:"from"`
	To      []string  `json:"to"`
	Subject string    `json:"subject"`
	Body    string    `json:"body"`
	Raw     string    `json:"-"`
}

// Server is a running fake SMTP server.
type Server struct {
	Port int
	ln   net.Listener
	opts Options
	mu   sync.Mutex
	msgs []Message
	wg   sync.WaitGroup
}

// Start serves on a random loopback port until the test ends.
func Start(t testing.TB, opts Options) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := Serve(ln, opts)
	t.Cleanup(s.Close)
	return s
}

// Serve serves on ln until Close.
func Serve(ln net.Listener, opts Options) *Server {
	s := &Server{Port: ln.Addr().(*net.TCPAddr).Port, ln: ln, opts: opts}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.handle(c) }()
		}
	}()
	return s
}

// Close stops the server and waits for its connections.
func (s *Server) Close() { _ = s.ln.Close(); s.wg.Wait() }

// Messages returns the accepted messages.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.msgs...)
}

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	tlsCfg := &tls.Config{Certificates: []tls.Certificate{s.opts.Cert}, MinVersion: tls.VersionTLS12}
	secure := false
	if s.opts.Mode == "tls" {
		c = tls.Server(c, tlsCfg)
		secure = true
	}
	r, w := bufio.NewReader(c), bufio.NewWriter(c)
	reply := func(line string) { _, _ = w.WriteString(line + "\r\n"); _ = w.Flush() }
	reply("220 smtptest ready")
	var (
		cur  Message
		user string
		auth = s.opts.Password == ""
	)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		arg := strings.TrimSpace(strings.TrimPrefix(line, strings.SplitN(line, " ", 2)[0]))
		switch verb {
		case "EHLO", "HELO":
			ext := []string{"250-smtptest"}
			if s.opts.Mode == "starttls" && !secure {
				ext = append(ext, "250-STARTTLS")
			}
			if s.opts.Password != "" {
				ext = append(ext, "250-AUTH PLAIN")
			}
			ext = append(ext, "250 8BITMIME")
			for _, e := range ext {
				_, _ = w.WriteString(e + "\r\n")
			}
			_ = w.Flush()
		case "STARTTLS":
			if s.opts.Mode != "starttls" || secure {
				reply("502 not offered")
				continue
			}
			reply("220 go ahead")
			tc := tls.Server(c, tlsCfg)
			if err := tc.Handshake(); err != nil {
				return
			}
			c, secure = tc, true
			r, w = bufio.NewReader(c), bufio.NewWriter(c)
		case "AUTH":
			parts := strings.Fields(arg)
			if len(parts) != 2 || strings.ToUpper(parts[0]) != "PLAIN" {
				reply("504 only AUTH PLAIN with an initial response")
				continue
			}
			raw, _ := base64.StdEncoding.DecodeString(parts[1])
			f := strings.Split(string(raw), "\x00")
			if len(f) == 3 && f[2] == s.opts.Password {
				user, auth = f[1], true
				reply("235 ok")
			} else if s.opts.EchoAuth && len(f) == 3 {
				reply("535 bad credentials for " + f[1] + ":" + f[2])
			} else {
				reply("535 bad credentials")
			}
		case "MAIL":
			if !auth {
				reply("530 authentication required")
				continue
			}
			cur = Message{User: user, TLS: secure, From: addr(arg)}
			reply("250 ok")
		case "RCPT":
			cur.To = append(cur.To, addr(arg))
			reply("250 ok")
		case "DATA":
			reply("354 end with .")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				b.WriteString(strings.TrimPrefix(l, "."))
			}
			cur.Raw, cur.Time = b.String(), time.Now()
			parse(&cur)
			s.mu.Lock()
			s.msgs = append(s.msgs, cur)
			s.mu.Unlock()
			if s.opts.OnMessage != nil {
				s.opts.OnMessage(cur)
			}
			reply("250 queued")
		case "RSET", "NOOP":
			reply("250 ok")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 unknown command")
		}
	}
}

func addr(arg string) string {
	if i, j := strings.Index(arg, "<"), strings.Index(arg, ">"); i >= 0 && j > i {
		return arg[i+1 : j]
	}
	return arg
}

func parse(m *Message) {
	msg, err := mail.ReadMessage(strings.NewReader(m.Raw))
	if err != nil {
		return
	}
	dec := new(mime.WordDecoder)
	if s, err := dec.DecodeHeader(msg.Header.Get("Subject")); err == nil {
		m.Subject = s
	}
	body, _ := io.ReadAll(msg.Body)
	if strings.EqualFold(msg.Header.Get("Content-Transfer-Encoding"), "base64") {
		if d, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(string(body)), "")); err == nil {
			body = d
		}
	}
	m.Body = string(body)
}
