package process

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/fsutil"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
)

// stateRecord is the run state of one unit persisted in run/<name>.json.
// It is what makes re-adoption possible after a manager restart and it
// must stay readable without the database (ADR-0005).
type stateRecord struct {
	Unit          string         `json:"unit"`
	State         core.Phase     `json:"state"`
	BootID        string         `json:"boot_id"`
	Process       *runner.Record `json:"process,omitempty"`
	Restarts      int            `json:"restarts"`
	Delay         time.Duration  `json:"delay"`
	NextRestartAt time.Time      `json:"next_restart_at,omitzero"`
	Exit          *core.ExitInfo `json:"exit,omitempty"`
	Completed     bool           `json:"completed,omitempty"`
	Message       string         `json:"message,omitempty"`
	// ReasonCode / ReasonParams: the start_failed reason, if any.
	ReasonCode   string            `json:"reason_code,omitempty"`
	ReasonParams map[string]string `json:"reason_params,omitempty"`
	UpdatedAt    time.Time         `json:"updated_at"`
	// Fingerprint of the process-affecting spec the instance was started
	// with; empty in records written by older versions.
	Fingerprint string `json:"fingerprint,omitempty"`
}

func (p *Provider) recordPath(name string) string {
	return filepath.Join(p.opts.RunDir, name+".json")
}

func (p *Provider) loadRecord(name string) (*stateRecord, error) {
	data, err := os.ReadFile(p.recordPath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read run record: %w", err)
	}
	var r stateRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decode run record %s: %w", p.recordPath(name), err)
	}
	return &r, nil
}

// writeRecord persists (rec != nil) or removes (rec == nil) the record of a
// unit. seq orders concurrent writers: an older state never overwrites a
// newer one.
func (u *unit) writeRecord(seq uint64, rec *stateRecord) {
	u.recMu.Lock()
	defer u.recMu.Unlock()
	if seq <= u.recWritten {
		return
	}
	u.recWritten = seq
	path := u.p.recordPath(u.id.Name)
	if rec == nil {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			u.p.log.Error("remove run record", "unit", u.id, "err", err)
		}
		return
	}
	data, err := json.MarshalIndent(rec, "", "  ")
	if err == nil {
		err = fsutil.AtomicWrite(path, data, 0o600)
	}
	if err != nil {
		u.p.log.Error("write run record", "unit", u.id, "err", err)
	}
}
