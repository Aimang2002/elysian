// Package logs implements the file LogSource and size-based rotation of the
// log files written directly by supervised processes.
package logs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// FileKind is the LogSource kind of plain log files.
const FileKind = "file"

// maxLine bounds a single line; longer lines are split.
const maxLine = 64 * 1024

// FileSource reads plain log files. The locator is the file path.
type FileSource struct {
	clock core.Clock
	poll  time.Duration
}

var _ core.LogSource = (*FileSource)(nil)

// NewFileSource creates a file LogSource. poll is how often a following
// stream checks for new data and rotation (default 200ms).
func NewFileSource(clock core.Clock, poll time.Duration) *FileSource {
	if poll <= 0 {
		poll = 200 * time.Millisecond
	}
	return &FileSource{clock: clock, poll: poll}
}

// Kind implements core.LogSource.
func (s *FileSource) Kind() string { return FileKind }

// Open implements core.LogSource. A missing file yields an empty stream
// (following waits for the file to appear).
func (s *FileSource) Open(_ context.Context, path string, q core.LogQuery) (core.LogStream, error) {
	st := &fileStream{src: s, path: path, follow: q.Follow}
	f, err := os.Open(path)
	switch {
	case err == nil:
		st.f = f
		fi, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("open log %s: %w", path, err)
		}
		st.ino = inode(fi)
		size := fi.Size()
		start := size
		if q.Tail > 0 {
			start, err = tailOffset(f, size, q.Tail)
			if err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("open log %s: %w", path, err)
			}
		} else if !q.Follow {
			start = 0
		}
		if q.Follow && q.Tail <= 0 && start > 0 {
			// Following from the end: never start inside a line; the line
			// being written is delivered whole once it is complete.
			if start, err = lineStart(f, start); err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("open log %s: %w", path, err)
			}
		}
		if q.Follow && start > 0 {
			n := min(start, int64(sigLen))
			st.sig = make([]byte, n)
			if _, err := f.ReadAt(st.sig, start-n); err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("open log %s: %w", path, err)
			}
		}
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("open log %s: %w", path, err)
		}
		st.off = start
		if !q.Follow {
			st.end = size
		}
	case errors.Is(err, os.ErrNotExist):
		if !q.Follow {
			st.done = true
		}
	default:
		return nil, fmt.Errorf("open log %s: %w", path, err)
	}
	return st, nil
}

// sigLen is the size of the content fingerprint before the read offset.
const sigLen = 64

// lineStart returns the start of the line containing offset end-1 (end if
// the byte before end is a newline).
func lineStart(f *os.File, end int64) (int64, error) {
	buf := make([]byte, 8192)
	pos := end
	for pos > 0 {
		n := min(pos, int64(len(buf)))
		if _, err := f.ReadAt(buf[:n], pos-n); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(buf[:n], '\n'); i >= 0 {
			return pos - n + int64(i) + 1, nil
		}
		pos -= n
	}
	return 0, nil
}

func inode(fi os.FileInfo) uint64 {
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		return s.Ino
	}
	return 0
}

// tailOffset returns the offset where the last n lines of the first size
// bytes of f start.
func tailOffset(f *os.File, size int64, n int) (int64, error) {
	const chunk = 8192
	pos := size
	lines := 0
	buf := make([]byte, chunk)
	// A trailing newline terminates the last line; do not count it.
	if size > 0 {
		b := make([]byte, 1)
		if _, err := f.ReadAt(b, size-1); err != nil {
			return 0, err
		}
		if b[0] == '\n' {
			pos = size - 1
		}
	}
	for pos > 0 {
		readLen := int64(chunk)
		if pos < readLen {
			readLen = pos
		}
		pos -= readLen
		if _, err := f.ReadAt(buf[:readLen], pos); err != nil {
			return 0, err
		}
		for i := readLen - 1; i >= 0; i-- {
			if buf[i] == '\n' {
				lines++
				if lines == n {
					return pos + i + 1, nil
				}
			}
		}
	}
	return 0, nil
}

type fileStream struct {
	src    *FileSource
	path   string
	follow bool

	mu      sync.Mutex
	f       *os.File
	ino     uint64
	off     int64
	end     int64 // non-follow: stop here
	pending []byte
	// sig is the fingerprint of the content just before off: the last
	// bytes consumed (or, after opening in the middle of a file, the bytes
	// before the start). If the file no longer holds them there, it was
	// truncated and rewritten (copy-truncate).
	sig    []byte
	queue  []queued
	done   bool
	closed bool

	// readAt reads the open file (tests inject torn reads); hook is called
	// at named points between steps (tests inject rotations there).
	readAt func(b []byte, off int64) (int, error)
	hook   func(point string)
}

// queued is a delivered line or a gap marker.
type queued struct {
	text string
	gap  bool
}

func (st *fileStream) at(point string) {
	if st.hook != nil {
		st.hook(point)
	}
}

func (st *fileStream) pread(b []byte, off int64) (int, error) {
	if st.readAt != nil {
		return st.readAt(b, off)
	}
	return st.f.ReadAt(b, off)
}

// Next implements core.LogStream.
func (st *fileStream) Next(ctx context.Context) (core.LogLine, error) {
	for {
		st.mu.Lock()
		if st.closed {
			st.mu.Unlock()
			return core.LogLine{}, io.EOF
		}
		if len(st.queue) > 0 {
			q := st.queue[0]
			st.queue = st.queue[1:]
			st.mu.Unlock()
			return core.LogLine{Time: st.src.clock.Now(), Text: q.text, Gap: q.gap}, nil
		}
		if st.done {
			st.mu.Unlock()
			return core.LogLine{}, io.EOF
		}
		progressed, err := st.fill()
		st.mu.Unlock()
		if err != nil {
			return core.LogLine{}, err
		}
		if progressed {
			continue
		}
		select {
		case <-ctx.Done():
			return core.LogLine{}, ctx.Err()
		case <-time.After(st.src.poll):
		}
	}
}

// fill reads available data into the queue; it reports whether anything
// changed. Called with mu held.
func (st *fileStream) fill() (bool, error) {
	if st.f == nil {
		f, err := os.Open(st.path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, fmt.Errorf("open log %s: %w", st.path, err)
		}
		fi, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return false, fmt.Errorf("stat log %s: %w", st.path, err)
		}
		st.f, st.ino, st.off = f, inode(fi), 0
	}
	if st.follow {
		if truncated, err := st.truncated(); err != nil {
			return false, err
		} else if truncated {
			st.restartAfterTruncate()
			return true, nil
		}
	}
	n, err := st.readMore()
	if errors.Is(err, errTruncated) {
		st.restartAfterTruncate()
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if n > 0 {
		return true, nil
	}
	if !st.follow {
		st.flushPending()
		st.done = true
		return true, nil
	}
	st.at("before-rotation-check")
	return st.checkRotation()
}

// errTruncated reports that the file was truncated (and possibly
// rewritten) under the reader.
var errTruncated = errors.New("log truncated")

// readMore reads from the current offset. When following, each read also
// re-reads the last consumed bytes in the same pread and checks they are
// unchanged: a copy-truncate rotation followed by new writes past our
// offset between the truncation check and the read would otherwise make
// us continue in the middle of a new line.
func (st *fileStream) readMore() (int, error) {
	if st.follow {
		return st.readMoreChecked()
	}
	buf := make([]byte, 32*1024)
	total := 0
	for {
		want := len(buf)
		if !st.follow {
			remain := st.end - st.off
			if remain <= 0 {
				return total, nil
			}
			if remain < int64(want) {
				want = int(remain)
			}
		}
		n, err := st.f.Read(buf[:want])
		if n > 0 {
			st.off += int64(n)
			total += n
			st.consume(buf[:n])
		}
		if err == io.EOF || n == 0 {
			return total, nil
		}
		if err != nil {
			return total, fmt.Errorf("read log %s: %w", st.path, err)
		}
		if total >= 256*1024 {
			return total, nil
		}
	}
}

func (st *fileStream) readMoreChecked() (int, error) {
	total := 0
	for retries := 0; ; {
		n := int64(len(st.sig))
		buf := make([]byte, int(n)+32*1024)
		st.at("before-read")
		m, err := st.pread(buf, st.off-n)
		if err != nil && err != io.EOF {
			return total, fmt.Errorf("read log %s: %w", st.path, err)
		}
		if int64(m) < n || !bytes.Equal(buf[:n], st.sig) {
			return total, errTruncated
		}
		if int64(m) == n {
			return total, nil
		}
		st.at("after-read")
		// A read racing a truncate and rewrite can return old bytes stitched
		// to new ones, so a matching fingerprint in one read proves nothing.
		// Read the same window again; only identical content (the second
		// read may be longer if the writer appended) is consumed.
		again := make([]byte, m)
		k, err2 := st.pread(again, st.off-n)
		if err2 != nil && err2 != io.EOF {
			return total, fmt.Errorf("read log %s: %w", st.path, err2)
		}
		if int64(k) < n || !bytes.Equal(again[:n], st.sig) {
			return total, errTruncated
		}
		if k < m || !bytes.Equal(again[:m], buf[:m]) {
			if retries++; retries > 20 {
				return total, errTruncated
			}
			continue // the content moved under us; look again
		}
		data := buf[n:m]
		st.off += int64(len(data))
		total += len(data)
		st.consume(data)
		if err == io.EOF || total >= 256*1024 {
			return total, nil
		}
	}
}

func (st *fileStream) consume(b []byte) {
	st.sig = append(st.sig, b...)
	if len(st.sig) > sigLen {
		st.sig = append([]byte(nil), st.sig[len(st.sig)-sigLen:]...)
	}
	st.pending = append(st.pending, b...)
	for {
		i := bytes.IndexByte(st.pending, '\n')
		if i < 0 {
			break
		}
		st.queue = append(st.queue, queued{text: strings.TrimSuffix(string(st.pending[:i]), "\r")})
		st.pending = st.pending[i+1:]
	}
	for len(st.pending) > maxLine {
		st.queue = append(st.queue, queued{text: string(st.pending[:maxLine])})
		st.pending = st.pending[maxLine:]
	}
	if len(st.pending) == 0 {
		st.pending = nil
	}
}

func (st *fileStream) flushPending() {
	if len(st.pending) > 0 {
		st.queue = append(st.queue, queued{text: string(st.pending)})
		st.pending = nil
	}
}

// checkRotation handles the two rotation styles:
//   - rename: the path now points to a new file (different inode); the old
//     descriptor is drained, then the new file is read from the start;
//   - copy-truncate: the file shrank below our offset; the bytes we had not
//     read yet are recovered from the copy (<path>.1) when it is complete,
//     then reading restarts at offset 0.
func (st *fileStream) checkRotation() (bool, error) {
	fi, err := os.Stat(st.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("stat log %s: %w", st.path, err)
	}
	if ino := inode(fi); ino != st.ino {
		// Lines written to the old file after our last read and before
		// the rename are still in it: drain the old descriptor first.
		for {
			n, err := st.readMore()
			if err != nil || n == 0 {
				break
			}
		}
		st.flushPending()
		_ = st.f.Close()
		f, err := os.Open(st.path)
		if err != nil {
			st.f = nil
			return true, nil
		}
		st.f, st.ino, st.off, st.sig = f, ino, 0, nil
		return true, nil
	}
	if truncated, err := st.truncated(); err != nil {
		return false, err
	} else if truncated {
		st.restartAfterTruncate()
		return true, nil
	}
	return false, nil
}

// truncated reports whether the open file was truncated since we read it:
// either it is shorter than our offset, or the bytes before our offset are
// no longer the ones we consumed (truncated and already rewritten past it).
func (st *fileStream) truncated() (bool, error) {
	fi, err := st.f.Stat()
	if err != nil {
		return false, fmt.Errorf("stat log %s: %w", st.path, err)
	}
	if fi.Size() < st.off {
		return true, nil
	}
	n := int64(len(st.sig))
	if n == 0 || st.off < n {
		return false, nil
	}
	buf := make([]byte, n)
	if _, err := st.pread(buf, st.off-n); err != nil {
		return true, nil
	}
	return !bytes.Equal(buf, st.sig), nil
}

// restartAfterTruncate delivers what was written before the rotation and
// not yet read, from the rotated copy when it provably continues where we
// stopped, then continues at the start of the live file. When the copy
// cannot be identified it delivers nothing false: the incomplete line is
// dropped and a gap marker tells the reader lines may have been skipped.
func (st *fileStream) restartAfterTruncate() {
	st.at("restart")
	if !st.recoverFromCopy(st.path + ".1") {
		st.pending = nil
		st.queue = append(st.queue, queued{gap: true})
	}
	// An incomplete last line of the copy stays pending: the writer's next
	// bytes (now at the start of the live file) complete it.
	if _, err := st.f.Seek(0, io.SeekStart); err == nil {
		st.off = 0
	}
	st.sig = nil
}

// recoverFromCopy delivers copy[off:] when the copy holds our fingerprint
// right before off; it reports whether the copy was identified.
func (st *fileStream) recoverFromCopy(copyPath string) bool {
	f, err := os.Open(copyPath)
	if err != nil {
		return false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < st.off {
		return false
	}
	n := int64(len(st.sig))
	if n != min(st.off, int64(sigLen)) && st.off > 0 {
		return false // no fingerprint for this offset: cannot prove continuity
	}
	if n > 0 {
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, st.off-n); err != nil || !bytes.Equal(buf, st.sig) {
			return false
		}
	}
	rest := make([]byte, fi.Size()-st.off)
	if _, err := f.ReadAt(rest, st.off); err != nil && err != io.EOF {
		return false
	}
	st.consume(rest)
	return true
}

// Close implements core.LogStream.
func (st *fileStream) Close() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return nil
	}
	st.closed = true
	if st.f != nil {
		return st.f.Close()
	}
	return nil
}
