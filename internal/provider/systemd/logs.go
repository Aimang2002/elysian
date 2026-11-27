package systemd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Causes of logs_unavailable (error details "cause").
const (
	logsJournalctlMissing = "journalctl_missing"
	logsPermissionDenied  = "permission_denied"
	logsFailed            = "journalctl_failed"
)

// journalArgs builds the journalctl command line (ADR-0015): fixed
// options, the validated unit name as a separate argument, never a shell.
func journalArgs(u unitRef, q core.LogQuery) []string {
	var args []string
	if u.Scope == ScopeUser {
		args = append(args, "--user")
	}
	args = append(args, "-u", u.Unit, "-o", "json", "--no-pager")
	switch {
	case q.Follow:
		n := q.Tail
		if n < 0 {
			n = 0
		}
		args = append(args, "-n", strconv.Itoa(n), "-f")
	case q.Tail > 0:
		args = append(args, "-n", strconv.Itoa(q.Tail))
	}
	if !q.Since.IsZero() {
		args = append(args, "--since", "@"+strconv.FormatInt(q.Since.Unix(), 10))
	}
	return args
}

// logsUnavailable is the API error for logs that cannot be read.
func logsUnavailable(u unitRef, cause, detail string) error {
	return core.Errorf(core.CodeLogsUnavailable, "the logs of %s cannot be read: %s", u.Unit, detail).
		WithDetail("cause", cause).WithDetail("detail", detail)
}

// permissionHint is what journalctl prints when it may not read the
// system journal (it still exits 0 and prints nothing else).
func permissionHint(stderr string) bool {
	return strings.Contains(stderr, "insufficient permissions") || strings.Contains(stderr, "not seeing messages from other users and the system")
}

// Logs implements core.Logger with journalctl -o json. journalctl failing
// right away (missing, refused, no permission for the system journal) is
// logs_unavailable with the cause, not a server error.
func (p *Provider) Logs(ctx context.Context, ref core.Ref, q core.LogQuery) (core.LogStream, error) {
	u := p.remember(ref)
	if !validUnitName(u.Unit) {
		return nil, core.Errorf(core.CodeInvalidArgument, "invalid unit name %q", u.Unit)
	}
	sctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(sctx, p.opts.Journalctl, journalArgs(u, q)...)
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stderr := &limitedBuffer{max: 4096}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return nil, logsUnavailable(u, logsJournalctlMissing, "journalctl is not installed: "+err.Error())
		}
		return nil, logsUnavailable(u, logsFailed, err.Error())
	}
	s := &journalStream{p: p, cmd: cmd, cancel: cancel, lines: make(chan core.LogLine, 256), done: make(chan struct{})}
	go s.read(stdout)
	// Wait for the first line, the end, or the probe time: journalctl
	// that cannot read the journal says so at once.
	t := time.NewTimer(p.opts.LogsProbe)
	defer t.Stop()
	select {
	case <-s.firstLine():
	case <-s.done:
	case <-t.C:
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	}
	got := s.gotLine()
	select {
	case <-s.done:
		if !got && s.err != nil {
			_ = s.Close()
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = s.err.Error()
			}
			if permissionHint(msg) || strings.Contains(strings.ToLower(msg), "permission denied") {
				return nil, logsUnavailable(u, logsPermissionDenied, msg)
			}
			return nil, logsUnavailable(u, logsFailed, msg)
		}
	default:
	}
	if !got && u.Scope == ScopeSystem && permissionHint(stderr.String()) {
		_ = s.Close()
		return nil, logsUnavailable(u, logsPermissionDenied, strings.TrimSpace(stderr.String()))
	}
	return s, nil
}

// limitedBuffer keeps the first max bytes written to it.
type limitedBuffer struct {
	mu  sync.Mutex
	max int
	b   bytes.Buffer
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if room := l.max - l.b.Len(); room > 0 {
		if len(p) > room {
			l.b.Write(p[:room])
		} else {
			l.b.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// journalStream reads journalctl's JSON lines.
type journalStream struct {
	p      *Provider
	cmd    *exec.Cmd
	cancel context.CancelFunc
	lines  chan core.LogLine
	done   chan struct{} // closed when journalctl has exited and lines is drained into the channel
	err    error         // journalctl's exit error, valid after done

	mu    sync.Mutex
	first chan struct{}
	got   bool
	once  sync.Once
}

func (s *journalStream) firstLine() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.first == nil {
		s.first = make(chan struct{})
		if s.got {
			close(s.first)
		}
	}
	return s.first
}

func (s *journalStream) gotLine() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.got
}

func (s *journalStream) markLine() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.got {
		s.got = true
		if s.first != nil {
			close(s.first)
		}
	}
}

// read parses stdout until journalctl exits, then waits for it.
func (s *journalStream) read(r io.Reader) {
	defer close(s.done)
	defer close(s.lines)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		l, ok := parseJournalLine(sc.Bytes(), s.p.opts.Clock.Now)
		if !ok {
			continue
		}
		s.markLine()
		s.lines <- l
	}
	_, _ = io.Copy(io.Discard, r)
	s.err = s.cmd.Wait()
}

// journalEntry is the part of a journal JSON record the panel reads.
type journalEntry struct {
	Message  json.RawMessage `json:"MESSAGE"`
	Realtime string          `json:"__REALTIME_TIMESTAMP"`
	Priority string          `json:"PRIORITY"`
}

// parseJournalLine decodes one record. MESSAGE is a string, an array of
// bytes (not valid UTF-8) or null.
func parseJournalLine(raw []byte, now func() time.Time) (core.LogLine, bool) {
	var e journalEntry
	if err := json.Unmarshal(raw, &e); err != nil {
		return core.LogLine{}, false
	}
	text := ""
	var str string
	var bs []byte
	var ints []int
	switch {
	case len(e.Message) == 0 || string(e.Message) == "null":
	case json.Unmarshal(e.Message, &str) == nil:
		text = str
	case json.Unmarshal(e.Message, &ints) == nil:
		bs = make([]byte, 0, len(ints))
		for _, i := range ints {
			bs = append(bs, byte(i))
		}
		text = strings.ToValidUTF8(string(bs), "�")
	}
	l := core.LogLine{Text: strings.TrimRight(text, "\n")}
	if us, err := strconv.ParseInt(e.Realtime, 10, 64); err == nil && us > 0 {
		l.Time = time.UnixMicro(us)
	} else {
		l.Time = now()
	}
	if pr, err := strconv.Atoi(e.Priority); err == nil && pr <= 3 {
		l.Error = true
	}
	return l, true
}

// Next implements core.LogStream.
func (s *journalStream) Next(ctx context.Context) (core.LogLine, error) {
	select {
	case l, ok := <-s.lines:
		if !ok {
			return core.LogLine{}, io.EOF
		}
		return l, nil
	case <-ctx.Done():
		return core.LogLine{}, ctx.Err()
	}
}

// Close implements core.LogStream: journalctl is ended and waited for.
func (s *journalStream) Close() error {
	s.once.Do(func() {
		s.cancel()
		go func() {
			for range s.lines {
				// drain, so that read can finish
			}
		}()
		<-s.done
	})
	return nil
}
