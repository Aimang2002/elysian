package core

import (
	"context"
	"time"
)

// LogQuery selects log lines.
type LogQuery struct {
	// Tail is the number of trailing lines to return first (0 = none when
	// following, all lines otherwise is not supported: callers set a limit).
	Tail int
	// Follow keeps the stream open and delivers new lines as they arrive.
	Follow bool
	// Since skips lines older than this time when the source knows line
	// times (zero = no limit).
	Since time.Time
}

// LogLine is one line of output.
type LogLine struct {
	// Time is when the line was written if the source knows it, otherwise
	// when it was read.
	Time time.Time `json:"time"`
	Text string    `json:"text"`
	// Gap marks a place where lines may have been skipped: the source was
	// rotated and the lines written before the rotation that had not been
	// delivered yet could not be recovered. Text is empty.
	Gap bool `json:"gap,omitempty"`
	// Error marks a line the source itself classifies as an error (for
	// journald: priority err or more severe). Sources that cannot tell
	// leave it false.
	Error bool `json:"error,omitempty"`
}

// LogStream yields log lines. Next blocks until a line is available; it
// returns io.EOF when a non-following stream is exhausted and ctx.Err()
// when ctx is done. Close releases resources; it is safe to call twice.
type LogStream interface {
	Next(ctx context.Context) (LogLine, error)
	Close() error
}

// LogSource reads logs from one kind of storage (file, docker, journald).
// Locator is source specific (a file path for "file").
//
// Contract for implementers: following must survive log rotation (rename
// and copy-truncate) without losing the stream; Open must not block.
type LogSource interface {
	Kind() string
	Open(ctx context.Context, locator string, q LogQuery) (LogStream, error)
}
