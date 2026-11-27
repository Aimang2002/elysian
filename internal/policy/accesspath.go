package policy

import (
	"fmt"

	"github.com/Aimang2002/operations/internal/core"
)

// AccessPathCheck is step 4 of the decision chain: the deployment's access
// path level (ADR-0013, SPEC-0005 A4). It returns nil to go on, or the
// refusal with a stable reason code.
type AccessPathCheck func(req core.PolicyRequest) *core.Refusal

// AccessPath returns the step 4 check for a level. It only speaks about
// requests that would close an access path unit (stop, disable, delete, or
// an apply dropping access_path); restarting is always allowed, and a
// deployment at "off" leaves the decision to the ordinary statements.
func AccessPath(level core.AccessPathLevel) AccessPathCheck {
	return func(req core.PolicyRequest) *core.Refusal {
		if level == core.AccessPathOff || !req.ClosesAccessPath {
			return nil
		}
		var ids []core.UnitID
		for _, t := range req.Targets {
			if t.AccessPath {
				ids = append(ids, t.ID)
			}
		}
		if len(ids) == 0 {
			return nil
		}
		ok, code := core.ClosableAccessPath(level, req.Principal, req.Principal.EffectiveStatements(), ids)
		if ok {
			return nil
		}
		return &core.Refusal{Code: code, Message: fmt.Sprintf("%s: closing the access path is not allowed at level %s", code, level)}
	}
}
