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
	// sig holds the last bytes consumed; if the file no longer holds them
	// just before off, it was truncated and rewritten (copy-truncate).
	sig    []byte
	queue  []string
	done   bool
	closed bool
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
			line := st.queue[0]
			st.queue = st.queue[1:]
			st.mu.Unlock()
			return core.LogLine{Time: st.src.clock.Now(), Text: line}, nil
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
	for {
		n := int64(len(st.sig))
		if n > st.off {
			n = st.off
		}
		buf := make([]byte, int(n)+32*1024)
		m, err := st.f.ReadAt(buf, st.off-n)
		if int64(m) < n || !bytes.Equal(buf[:n], st.sig[int64(len(st.sig))-n:]) {
			return total, errTruncated
		}
		data := buf[n:m]
		if len(data) > 0 {
			st.off += int64(len(data))
			total += len(data)
			st.consume(data)
		}
		if err == io.EOF || len(data) == 0 {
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

func (st *fileStream) consume(b []byte) {
	st.sig = append(st.sig, b...)
	if len(st.sig) > 64 {
		st.sig = append([]byte(nil), st.sig[len(st.sig)-64:]...)
	}
	st.pending = append(st.pending, b...)
	for {
		i := bytes.IndexByte(st.pending, '\n')
		if i < 0 {
			break
		}
		st.queue = append(st.queue, strings.TrimSuffix(string(st.pending[:i]), "\r"))
		st.pending = st.pending[i+1:]
	}
	for len(st.pending) > maxLine {
		st.queue = append(st.queue, string(st.pending[:maxLine]))
		st.pending = st.pending[maxLine:]
	}
	if len(st.pending) == 0 {
		st.pending = nil
	}
}

func (st *fileStream) flushPending() {
	if len(st.pending) > 0 {
		st.queue = append(st.queue, string(st.pending))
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
	if _, err := st.f.ReadAt(buf, st.off-n); err != nil {
		return true, nil
	}
	return !bytes.Equal(buf, st.sig), nil
}

// restartAfterTruncate recovers the unread rest from the rotated copy and
// continues at the start of the truncated file.
func (st *fileStream) restartAfterTruncate() {
	st.recoverFromCopy(st.path + ".1")
	st.flushPending()
	if _, err := st.f.Seek(0, io.SeekStart); err == nil {
		st.off = 0
	}
	st.sig = nil
}

func (st *fileStream) recoverFromCopy(copyPath string) {
	f, err := os.Open(copyPath)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() < st.off {
		return
	}
	// Only trust the copy when it continues exactly where we stopped.
	if n := int64(len(st.sig)); n > 0 && st.off >= n {
		buf := make([]byte, n)
		if _, err := f.ReadAt(buf, st.off-n); err != nil || !bytes.Equal(buf, st.sig) {
			return
		}
	}
	if _, err := f.Seek(st.off, io.SeekStart); err != nil {
		return
	}
	rest, err := io.ReadAll(io.LimitReader(f, fi.Size()-st.off))
	if err != nil {
		return
	}
	st.consume(rest)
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
