package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// Logs implements core.Logger with the Engine API logs endpoint: tail and
// follow, with timestamps. Non-TTY containers send an 8-byte-header
// multiplexed stream, TTY containers a raw one. A follow that is cut off
// resumes from the last line's timestamp and drops the lines already
// delivered at that timestamp, so nothing repeats and nothing is lost.
func (p *Provider) Logs(ctx context.Context, ref core.Ref, q core.LogQuery) (core.LogStream, error) {
	name := p.remember(ref)
	in, err := p.c.inspect(ctx, name)
	if err != nil {
		return nil, controlErr(name, err)
	}
	if d := in.HostConfig.LogConfig.Type; d != "" && !readableLogDrivers[d] {
		return nil, core.Errorf(core.CodeUnsupported, "the container's log driver %q cannot be read back", d)
	}
	since := ""
	if !q.Since.IsZero() {
		since = sinceParam(q.Since)
	}
	body, err := p.c.logs(ctx, name, q.Tail, q.Follow, since)
	if err != nil {
		return nil, controlErr(name, err)
	}
	return &logStream{p: p, name: name, tty: in.Config.Tty, follow: q.Follow, body: body, r: bufio.NewReader(body),
		seen: map[string]int{}}, nil
}

func sinceParam(t time.Time) string { return fmt.Sprintf("%d.%09d", t.Unix(), t.Nanosecond()) }

type logStream struct {
	p      *Provider
	name   string
	tty    bool
	follow bool

	body    io.ReadCloser
	r       *bufio.Reader
	pending []byte
	queue   []core.LogLine
	// last is the timestamp of the last delivered line; seen counts the
	// texts delivered at exactly that timestamp. A resume asks Docker for
	// lines since last (inclusive) and skips what seen says was delivered.
	last   time.Time
	seen   map[string]int
	skipAt time.Time
	skip   map[string]int
	closed atomic.Bool
}

// Next implements core.LogStream.
func (s *logStream) Next(ctx context.Context) (core.LogLine, error) {
	for {
		if s.closed.Load() {
			return core.LogLine{}, io.EOF
		}
		if len(s.queue) > 0 {
			l := s.queue[0]
			s.queue = s.queue[1:]
			return l, nil
		}
		err := s.read()
		if err == nil {
			continue
		}
		if !s.follow {
			s.flush()
			if len(s.queue) > 0 {
				continue
			}
			return core.LogLine{}, io.EOF
		}
		if ctx.Err() != nil {
			return core.LogLine{}, ctx.Err()
		}
		// The follow was cut (daemon restart, container stopped, proxy
		// timeout): reconnect from the last timestamp.
		if err := s.reconnect(ctx); err != nil {
			return core.LogLine{}, err
		}
	}
}

func (s *logStream) reconnect(ctx context.Context) error {
	_ = s.body.Close()
	s.pending = nil
	if s.p.hook != nil {
		s.p.hook("logs-reconnect")
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
	}
	since := ""
	if !s.last.IsZero() {
		since = sinceParam(s.last)
	}
	body, err := s.p.c.logs(ctx, s.name, 0, true, since)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Keep trying while following; the next Next call retries.
		s.body, s.r = io.NopCloser(bytes.NewReader(nil)), bufio.NewReader(bytes.NewReader(nil))
		return nil
	}
	s.body, s.r = body, bufio.NewReader(body)
	s.skipAt, s.skip = s.last, map[string]int{}
	for k, v := range s.seen {
		s.skip[k] = v
	}
	return nil
}

// read reads one chunk (a frame or raw bytes) into queue.
func (s *logStream) read() error {
	if s.tty {
		buf := make([]byte, 32*1024)
		n, err := s.r.Read(buf)
		s.consume(buf[:n])
		if n > 0 {
			return nil
		}
		return eofOr(err)
	}
	var hdr [8]byte
	if _, err := io.ReadFull(s.r, hdr[:]); err != nil {
		return eofOr(err)
	}
	size := binary.BigEndian.Uint32(hdr[4:])
	if size > 16<<20 {
		return fmt.Errorf("log frame too large")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(s.r, payload); err != nil {
		return eofOr(err)
	}
	s.consume(payload)
	return nil
}

func eofOr(err error) error {
	if err == nil {
		return io.EOF
	}
	return err
}

func (s *logStream) consume(b []byte) {
	s.pending = append(s.pending, b...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			return
		}
		s.line(strings.TrimSuffix(string(s.pending[:i]), "\r"))
		s.pending = s.pending[i+1:]
	}
}

func (s *logStream) flush() {
	if len(s.pending) > 0 {
		s.line(string(s.pending))
		s.pending = nil
	}
}

// line parses "<RFC3339Nano> text" and queues it unless a resume has
// already delivered it.
func (s *logStream) line(raw string) {
	ts, text := time.Time{}, raw
	if i := strings.IndexByte(raw, ' '); i > 0 {
		if t, err := time.Parse(time.RFC3339Nano, raw[:i]); err == nil {
			ts, text = t, raw[i+1:]
		}
	}
	if !s.skipAt.IsZero() && !ts.IsZero() {
		switch {
		case ts.Before(s.skipAt):
			return
		case ts.Equal(s.skipAt) && s.skip[text] > 0:
			s.skip[text]--
			return
		case ts.After(s.skipAt):
			s.skipAt, s.skip = time.Time{}, nil
		}
	}
	if !ts.IsZero() {
		if !ts.Equal(s.last) {
			s.last, s.seen = ts, map[string]int{}
		}
		s.seen[text]++
	} else {
		ts = s.p.opts.Clock.Now()
	}
	s.queue = append(s.queue, core.LogLine{Time: ts, Text: text})
}

// Close implements core.LogStream.
func (s *logStream) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	return s.body.Close()
}
