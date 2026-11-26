package process

import (
	"errors"
	"io/fs"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
)

// startError is a start failure whose cause is known where it happened.
type startError struct {
	cause, path string
	err         error
}

func (e *startError) Error() string { return e.err.Error() }
func (e *startError) Unwrap() error { return e.err }

// Reason implements core.Reasoned.
func (e *startError) Reason() (string, map[string]string) { return startReason(e) }

// asStartError gives any start failure its start_failed reason.
func asStartError(err error) error {
	var se *startError
	if errors.As(err, &se) {
		return err
	}
	_, p := startReason(err)
	return &startError{cause: p["cause"], path: p["path"], err: err}
}

// startReason turns a start failure into the start_failed reason code:
// the cause and path for the localised text, the raw error as detail
// (shown only behind "技术细节").
func startReason(err error) (string, map[string]string) {
	params := map[string]string{"detail": err.Error()}
	var se *startError
	if errors.As(err, &se) {
		params["cause"] = se.cause
		if se.path != "" {
			params["path"] = se.path
		}
		return core.ReasonStartFailed, params
	}
	msg := err.Error()
	switch {
	case errors.Is(err, fs.ErrPermission):
		params["cause"] = core.StartCausePermissionDenied
	case errors.Is(err, fs.ErrNotExist) && strings.Contains(msg, "chdir"):
		params["cause"] = core.StartCauseWorkdirMissing
	case errors.Is(err, fs.ErrNotExist):
		params["cause"] = core.StartCauseExecutableMissing
	default:
		params["cause"] = core.StartCauseOther
	}
	return core.ReasonStartFailed, params
}
