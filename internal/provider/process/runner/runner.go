// Package runner defines the Runner extension point of the process
// provider: how a command is turned into a supervised OS process (native
// fork/exec now, systemd-run later).
package runner

import (
	"context"
	"errors"
	"syscall"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// ErrGone is returned by Adopt when the recorded process no longer exists
// or its pid now belongs to a different process (pid reuse).
var ErrGone = errors.New("recorded process is gone")

// StartRequest is a fully resolved command to run.
type StartRequest struct {
	Unit core.UnitID
	// Command is argv; Command[0] is an absolute path.
	Command []string
	Env     []string
	Dir     string
	// LogPath receives stdout and stderr directly (opened O_APPEND).
	LogPath string
}

// Record identifies a running instance well enough to re-adopt it after a
// manager restart. It is persisted under run/.
type Record struct {
	Runner string `json:"runner"`
	PID    int    `json:"pid"`
	// PGID is the process group (equal to PID: instances lead their own
	// session and group).
	PGID int `json:"pgid"`
	// StartTime is the process start time in clock ticks since boot, from
	// /proc/<pid>/stat; pid plus start time identify the instance.
	StartTime uint64    `json:"start_time"`
	BootID    string    `json:"boot_id"`
	StartedAt time.Time `json:"started_at"`
	LogPath   string    `json:"log_path"`
	Command   []string  `json:"command"`
}

// Instance is one running process tree.
type Instance interface {
	// Record returns the identity of the instance.
	Record() Record
	// Adopted reports whether the instance was re-adopted rather than
	// started by this manager process.
	Adopted() bool
	// Done is closed when the main process has exited.
	Done() <-chan struct{}
	// Exit describes the exit; valid after Done is closed. For adopted
	// instances the reason is core.ExitUnknown.
	Exit() core.ExitInfo
	// Signal delivers sig to the main process, or to the whole process
	// group when group is true. Implementations must never signal a pid
	// or pgid <= 1 and must verify the target is still this instance.
	Signal(sig syscall.Signal, group bool) error
	// GroupAlive reports whether any process of the group is still alive.
	GroupAlive() bool
	// Release stops watching the instance without affecting it.
	Release()
}

// Runner starts and re-adopts instances.
//
// Contract for implementers: started processes must survive the manager
// exiting (own session, no pdeathsig, output not piped through the
// manager); Adopt must return ErrGone unless pid, start time and boot id
// all match; exit watching must not depend on being the parent.
type Runner interface {
	Name() string
	Start(ctx context.Context, req StartRequest) (Instance, error)
	Adopt(ctx context.Context, rec Record) (Instance, error)
}

// Registry is the Runner registry.
type Registry = core.Registry[Runner]

// NewRegistry creates an empty Runner registry.
func NewRegistry() *Registry { return core.NewRegistry[Runner]("runner") }
