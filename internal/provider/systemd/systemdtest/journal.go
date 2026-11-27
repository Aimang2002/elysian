package systemdtest

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Log appends a journal record for a unit (priority as in syslog: 3 is
// err, 6 is info).
func (s *Server) Log(unit string, priority int, msg string) {
	e := LogEntry{Time: time.Now(), Priority: priority, Message: msg}
	s.mu.Lock()
	s.logs[unit] = append(s.logs[unit], e)
	if n := len(s.logs[unit]); n > 5000 {
		s.logs[unit] = s.logs[unit][n-5000:]
	}
	fs := append([]chan LogEntry(nil), s.followers[unit]...)
	s.mu.Unlock()
	for _, ch := range fs {
		select {
		case ch <- e:
		default:
		}
	}
}

// SetLogsFail changes how the fake journalctl behaves for this scope:
// "" works, "error" exits 1, "permission" exits 1 with a permission
// error, "hint" prints journalctl's "not seeing messages" hint and no
// records (what a user without the adm group gets for system units).
func (s *Server) SetLogsFail(mode string) {
	s.mu.Lock()
	s.logsFail = mode
	s.mu.Unlock()
}

// journalRecord is the journal's JSON output format (journalctl -o json).
func journalRecord(scope, unit string, e LogEntry) []byte {
	field := "_SYSTEMD_UNIT"
	if scope == ScopeUser {
		field = "_SYSTEMD_USER_UNIT"
	}
	b, _ := json.Marshal(map[string]any{
		"MESSAGE": e.Message, "PRIORITY": strconv.Itoa(e.Priority),
		"__REALTIME_TIMESTAMP": strconv.FormatInt(e.Time.UnixMicro(), 10), field: unit,
	})
	return append(b, '\n')
}

// journalQuery is what the fake journalctl asks the control socket.
type journalQuery struct {
	Scope  string `json:"scope"`
	Unit   string `json:"unit"`
	Lines  int    `json:"lines"` // -1: all
	Since  int64  `json:"since"`
	Follow bool   `json:"follow"`
}

// serveJournal answers a journal query: the failure mode in a header,
// then the records, then (following) new records until the client goes.
func (s *Server) serveJournal(w http.ResponseWriter, r *http.Request, q journalQuery) {
	s.mu.Lock()
	mode := s.logsFail
	all := append([]LogEntry(nil), s.logs[q.Unit]...)
	var ch chan LogEntry
	if q.Follow && mode != "error" && mode != "permission" {
		ch = make(chan LogEntry, 256)
		s.followers[q.Unit] = append(s.followers[q.Unit], ch)
	}
	s.mu.Unlock()
	defer func() {
		if ch == nil {
			return
		}
		s.mu.Lock()
		fs := s.followers[q.Unit]
		for i, c := range fs {
			if c == ch {
				s.followers[q.Unit] = append(fs[:i], fs[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}()
	w.Header().Set("X-Fake-Mode", mode)
	w.WriteHeader(http.StatusOK)
	if mode == "error" || mode == "permission" || mode == "hint" {
		if ch == nil {
			return
		}
	} else {
		var sel []LogEntry
		for _, e := range all {
			if q.Since > 0 && e.Time.Unix() < q.Since {
				continue
			}
			sel = append(sel, e)
		}
		if q.Lines >= 0 && len(sel) > q.Lines {
			sel = sel[len(sel)-q.Lines:]
		}
		for _, e := range sel {
			_, _ = w.Write(journalRecord(s.scope, q.Unit, e))
		}
	}
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}
	if ch == nil {
		return
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if mode == "hint" {
				continue
			}
			if _, err := w.Write(journalRecord(s.scope, q.Unit, e)); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
	}
}

// JournalctlMain is the fake journalctl: it accepts exactly the options
// the provider uses (--user, -u, -o json, --no-pager, -n, -f, --since @T),
// asks the fake systemd on the control socket ctl and prints journal JSON.
// Anything else is an error, so the tests notice a changed command line.
func JournalctlMain(argv []string, ctl string, stdout, stderr io.Writer) int {
	q := journalQuery{Scope: ScopeSystem, Lines: -1}
	output := ""
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		next := func() (string, bool) {
			if i+1 >= len(argv) {
				return "", false
			}
			i++
			return argv[i], true
		}
		var ok bool
		switch a {
		case "--user":
			q.Scope = ScopeUser
			ok = true
		case "--no-pager":
			ok = true
		case "-f":
			q.Follow = true
			ok = true
		case "-u":
			q.Unit, ok = next()
		case "-o":
			output, ok = next()
		case "-n":
			var v string
			if v, ok = next(); ok {
				n, err := strconv.Atoi(v)
				ok = err == nil && n >= 0
				q.Lines = n
			}
		case "--since":
			var v string
			if v, ok = next(); ok && strings.HasPrefix(v, "@") {
				n, err := strconv.ParseInt(v[1:], 10, 64)
				ok = err == nil
				q.Since = n
			} else {
				ok = false
			}
		}
		if !ok {
			fmt.Fprintf(stderr, "fake journalctl: unexpected argument %q\n", a)
			return 2
		}
	}
	if output != "json" || q.Unit == "" {
		fmt.Fprintln(stderr, "fake journalctl: need -u UNIT -o json")
		return 2
	}
	hc := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", ctl)
	}}}
	body, _ := json.Marshal(map[string]any{"cmd": "journal", "query": q})
	resp, err := hc.Post("http://fake-systemd/journal", "application/json", bytes.NewReader(body))
	if err != nil {
		fmt.Fprintln(stderr, "Failed to open journal:", err)
		return 1
	}
	defer resp.Body.Close()
	switch resp.Header.Get("X-Fake-Mode") {
	case "error":
		fmt.Fprintln(stderr, "Failed to iterate through journal: Input/output error")
		return 1
	case "permission":
		fmt.Fprintln(stderr, "Failed to get journal access: Permission denied")
		return 1
	case "hint":
		fmt.Fprintln(stderr, "Hint: You are currently not seeing messages from other users and the system.\n      Users in groups 'adm', 'systemd-journal' can see all messages.")
	}
	w := bufio.NewWriter(stdout)
	buf := make([]byte, 32*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			_, _ = w.Write(buf[:n])
			_ = w.Flush()
		}
		if err != nil {
			return 0
		}
	}
}

// JournalctlName is the file name the fake journalctl is invoked as; its
// control socket is ControlName in the same directory.
const (
	JournalctlName = "journalctl"
	ControlName    = "fake-systemd.ctl"
)

// MaybeJournalctl runs the fake journalctl and exits when the process was
// started as JournalctlName (a symlink to the test binary or to
// fake-systemd); the control socket is found next to the symlink.
func MaybeJournalctl() {
	if filepath.Base(os.Args[0]) != JournalctlName {
		return
	}
	os.Exit(JournalctlMain(os.Args[1:], filepath.Join(filepath.Dir(os.Args[0]), ControlName), os.Stdout, os.Stderr))
}
