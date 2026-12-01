// Command fake-notify is a local stand-in for every notification service the
// alerting subsystem talks to (OneBot, Bark, Server酱, webhooks, SMTP), for
// the development instance and manual tests. It never forwards anything: it
// answers like the real services and records each message.
//
//	fake-notify -listen 127.0.0.1:7791 -dir .dev/fake-notify
//
// Point the dev instance's channels at it (see docs/guides/development.md):
//
//	qq:         url http://127.0.0.1:7791/qq          -> POST /qq/send_private_msg
//	bark:       url http://127.0.0.1:7791/bark        -> POST /bark/<key>
//	serverchan: url http://127.0.0.1:7791/serverchan  -> POST /serverchan/<sendkey>.send
//	webhook:    url http://127.0.0.1:7791/webhook     -> POST /webhook
//
//	email:      -smtp 127.0.0.1:7792 (plain SMTP, any password; the sentinel's
//	            dev config uses security none, allowed for loopback only)
//
// Messages are appended to <dir>/messages.jsonl and listed, newest first, at
// GET / (plain text) and GET /messages (JSON). The keys in the request path
// are recorded only as their length. POST /control/fail?n=3 makes the next
// three requests fail with HTTP 500 (to try retries); POST /control/clear
// forgets the recorded messages.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/notify"
	"github.com/Aimang2002/operations/internal/notify/smtptest"
)

// Message is one recorded request.
type Message struct {
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Path    string    `json:"path"`
	Title   string    `json:"title,omitempty"`
	Text    string    `json:"text"`
	Level   string    `json:"level,omitempty"`
	// Auth says whether an access token or a signature came along and, for
	// webhooks with -webhook-key, whether the signature verified.
	Auth   string `json:"auth,omitempty"`
	Failed bool   `json:"failed,omitempty"`
}

type server struct {
	file       string
	webhookKey string
	mu         sync.Mutex
	msgs       []Message
	fail       int
}

func main() {
	listen := flag.String("listen", "127.0.0.1:7791", "listen address (loopback only)")
	dir := flag.String("dir", ".dev/fake-notify", "directory for messages.jsonl and the pid file")
	webhookKey := flag.String("webhook-key", "", "verify webhook signatures with this key")
	smtpListen := flag.String("smtp", "127.0.0.1:7792", "plain SMTP listen address (loopback only; empty: off)")
	flag.Parse()
	if !strings.HasPrefix(*listen, "127.0.0.1:") && !strings.HasPrefix(*listen, "localhost:") {
		log.Fatal("fake-notify listens on loopback only")
	}
	if err := os.MkdirAll(*dir, 0o750); err != nil {
		log.Fatal(err)
	}
	s := &server{file: filepath.Join(*dir, "messages.jsonl"), webhookKey: *webhookKey}
	s.load()
	_ = os.WriteFile(filepath.Join(*dir, "fake-notify.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o640)
	if *smtpListen != "" {
		if !strings.HasPrefix(*smtpListen, "127.0.0.1:") && !strings.HasPrefix(*smtpListen, "localhost:") {
			log.Fatal("fake-notify listens on loopback only")
		}
		ln, err := net.Listen("tcp", *smtpListen)
		if err != nil {
			log.Fatal(err)
		}
		smtptest.Serve(ln, smtptest.Options{Mode: "none", OnMessage: func(m smtptest.Message) {
			s.record(Message{Time: m.Time, Service: "email", Path: "smtp " + m.From + " -> " + strings.Join(m.To, ","),
				Title: m.Subject, Text: m.Body})
		}})
		log.Printf("fake-notify SMTP on %s", *smtpListen)
	}
	log.Printf("fake-notify on http://%s, recording to %s", *listen, s.file)
	srv := &http.Server{Addr: *listen, Handler: s, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func (s *server) load() {
	f, err := os.Open(s.file)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var m Message
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			s.msgs = append(s.msgs, m)
		}
	}
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/":
		s.list(w, false)
	case r.Method == http.MethodGet && r.URL.Path == "/messages":
		s.list(w, true)
	case r.Method == http.MethodPost && r.URL.Path == "/control/fail":
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		s.mu.Lock()
		s.fail = n
		s.mu.Unlock()
		fmt.Fprintf(w, "the next %d requests fail\n", n)
	case r.Method == http.MethodPost && r.URL.Path == "/control/clear":
		s.mu.Lock()
		s.msgs = nil
		_ = os.Remove(s.file)
		s.mu.Unlock()
		fmt.Fprintln(w, "cleared")
	case r.Method == http.MethodPost:
		s.receive(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (s *server) receive(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	m := Message{Time: time.Now(), Path: r.URL.Path}
	var doc map[string]any
	_ = json.Unmarshal(body, &doc)
	str := func(k string) string { v, _ := doc[k].(string); return v }
	seg := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	m.Service = seg[0]
	switch m.Service {
	case "qq":
		m.Text = str("message")
		if r.Header.Get("Authorization") != "" {
			m.Auth = "token"
		}
		m.Path = r.URL.Path
	case "bark":
		m.Title, m.Text, m.Level = str("title"), str("body"), str("level")
		if len(seg) > 1 {
			m.Path = fmt.Sprintf("/bark/<key, %d chars>", len(seg[1]))
		}
	case "serverchan":
		m.Title, m.Text = str("title"), str("desp")
		if len(seg) > 1 {
			m.Path = fmt.Sprintf("/serverchan/<sendkey, %d chars>.send", len(strings.TrimSuffix(seg[1], ".send")))
		}
	default:
		m.Title, m.Text = str("title"), str("body")
		if sig := r.Header.Get(notify.SignatureHeader); sig != "" {
			m.Auth = "signed"
			if s.webhookKey != "" {
				if notify.Verify(s.webhookKey, body, sig) {
					m.Auth = "signature ok"
				} else {
					m.Auth = "signature BAD"
				}
			}
		}
	}
	s.mu.Lock()
	failing := s.fail > 0
	if failing {
		s.fail--
	}
	s.mu.Unlock()
	m.Failed = failing
	s.record(m)
	log.Printf("%s %s failed=%v: %s", m.Service, m.Path, failing, firstLine(m.Title+" "+m.Text))
	if failing {
		http.Error(w, "fake failure", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch m.Service {
	case "qq":
		_, _ = io.WriteString(w, `{"status":"ok","retcode":0,"data":{"message_id":1}}`)
	case "bark":
		_, _ = io.WriteString(w, `{"code":200,"message":"success"}`)
	case "serverchan":
		_, _ = io.WriteString(w, `{"code":0,"message":""}`)
	default:
		_, _ = io.WriteString(w, `{"ok":true}`)
	}
}

// record keeps m and appends it to messages.jsonl.
func (s *server) record(m Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, m)
	if f, err := os.OpenFile(s.file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o640); err == nil {
		b, _ := json.Marshal(m)
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (s *server) list(w http.ResponseWriter, asJSON bool) {
	s.mu.Lock()
	msgs := append([]Message(nil), s.msgs...)
	s.mu.Unlock()
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	if asJSON {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msgs)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintf(w, "fake-notify: %d messages, newest first\n\n", len(msgs))
	for _, m := range msgs {
		status := ""
		if m.Failed {
			status = " [answered 500]"
		}
		fmt.Fprintf(w, "── %s  %s %s%s %s\n", m.Time.Format("2006-01-02 15:04:05"), m.Service, m.Path, status, m.Auth)
		if m.Title != "" {
			fmt.Fprintln(w, m.Title)
		}
		fmt.Fprintf(w, "%s\n\n", m.Text)
	}
}
