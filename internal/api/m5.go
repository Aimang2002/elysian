package api

import (
	"net/http"
	"strings"

	"github.com/Aimang2002/elysian/internal/core"
)

// M5 endpoints (SPEC-0007 A1, A2): the automation switch, the policy
// explanation and approval tickets.

// --- automation switch --------------------------------------------------------------

type automationView struct {
	core.Automation
	// Applies is set when the switch refuses the caller's changes.
	Applies bool `json:"applies_to_me"`
}

func (s *Server) automationState(r *http.Request) automationView {
	st := s.d.Automation.State()
	return automationView{Automation: st, Applies: st.Paused && core.PausedBy(infoFrom(r.Context()).principal)}
}

func (s *Server) getAutomation(w http.ResponseWriter, r *http.Request) error {
	writeJSON(w, http.StatusOK, s.automationState(r))
	return nil
}

// setAutomation pauses or resumes. Who may is the route's permission:
// automation:pause (anyone it is granted to) and automation:resume (the
// forbidden zone: users only).
func (s *Server) setAutomation(paused bool) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			Reason string `json:"reason"`
		}
		if err := decodeJSON(r, &body, true); err != nil {
			return err
		}
		if len(body.Reason) > 500 {
			return core.NewError(core.CodeInvalidArgument, "reason must have at most 500 characters")
		}
		if s.d.Automation == nil {
			return core.NewError(core.CodeUnsupported, "the automation switch is not available")
		}
		info := infoFrom(r.Context())
		if !paused && info.principal.Kind != core.PrincipalUser {
			// Fixed in code besides the route's forbidden-zone permission.
			return core.NewError(core.CodeForbiddenZone, "only a user can resume automation").WithDetail("reason_code", core.ReasonForbiddenZone)
		}
		st, changed, err := s.d.Automation.Set(r.Context(), paused, info.principal, body.Reason)
		if err != nil {
			return err
		}
		if info.audit != nil {
			info.audit.reason = body.Reason
			info.audit.details = map[string]any{"paused": paused, "changed": changed}
		}
		if changed {
			s.d.Bus.Publish(core.Event{Type: core.EventAutomationChanged, Actor: info.principal.String(),
				Data: map[string]any{"paused": st.Paused, "by": st.By, "by_name": st.ByName, "reason": st.Reason}})
		}
		writeJSON(w, http.StatusOK, s.automationState(r))
		return nil
	}
}

// --- policy explanation -------------------------------------------------------------

type explainRequest struct {
	// Principal is who to explain for (default the caller); only a user
	// may name another principal.
	Principal *struct {
		Kind core.PrincipalKind `json:"kind"`
		ID   string             `json:"id"`
	} `json:"principal"`
	Permission core.Permission `json:"permission"`
	Action     string          `json:"action"`
	Targets    []string        `json:"targets"`
	DryRun     bool            `json:"dry_run"`
	Source     string          `json:"source"`
}

type explainResponse struct {
	core.Explanation
	Principal core.Principal `json:"principal"`
}

func (s *Server) explainPolicy(w http.ResponseWriter, r *http.Request) error {
	var body explainRequest
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	ex, ok := s.d.Policy.(core.Explainer)
	if !ok {
		return core.NewError(core.CodeUnsupported, "the active policy cannot explain its decisions")
	}
	info := infoFrom(r.Context())
	p := info.principal
	if body.Principal != nil && (body.Principal.Kind != p.Kind || body.Principal.ID != p.ID) {
		if p.Kind != core.PrincipalUser {
			return core.NewError(core.CodeForbidden, "only a user can explain the decisions of another principal")
		}
		other, err := s.d.Auth.PrincipalByID(r.Context(), body.Principal.Kind, body.Principal.ID)
		if err != nil {
			return err
		}
		p = other
	}
	perm := body.Permission
	action := core.Action(body.Action)
	if perm == "" && action != "" {
		perm = core.ActionPermission(action)
	}
	if perm == "" {
		return core.NewError(core.CodeInvalidArgument, "name a permission (or a job action)")
	}
	if !perm.Known() && perm != core.PermNone {
		return core.Errorf(core.CodeInvalidArgument, "unknown permission %q (vocabulary version %d)", perm, core.PermissionsVersion)
	}
	var targets []core.PolicyTarget
	for _, raw := range body.Targets {
		id, err := core.ParseUnitID(raw)
		if err != nil {
			return err
		}
		t := core.PolicyTarget{ID: id}
		if v, ok := s.d.Units.Get(id); ok {
			t.Protected, t.AccessPath = v.Unit.Spec.Protected || v.Unit.Spec.AccessPath, v.Unit.Spec.AccessPath
			t.Group, t.Tags = v.Unit.Metadata.Group, v.Unit.Metadata.Tags
		}
		targets = append(targets, t)
	}
	risk := core.PermissionRisk[perm]
	if action != "" {
		risk = core.ActionRisk(action, len(targets))
	}
	source := info.clientIP
	if body.Source != "" {
		source = body.Source
	}
	x, err := ex.Explain(r.Context(), core.PolicyRequest{Principal: p, Action: action, Permission: perm, Risk: risk, Targets: targets,
		DryRun: body.DryRun, ClosesAccessPath: action != "" && core.ClosesAccessPath(action, nil), Source: source})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, explainResponse{Explanation: x, Principal: p})
	return nil
}

// --- approvals ----------------------------------------------------------------------

// approvalVisible: a ticket is listed when the principal may read every
// unit it touches (as jobs).
func (s *Server) approvalVisible(r *http.Request) func(core.Approval) bool {
	see := s.visible(r)
	return func(a core.Approval) bool {
		for _, t := range a.Targets {
			if !see(t) {
				return false
			}
		}
		for _, o := range a.Objects {
			if !see(core.UnitID{Node: s.d.Units.Node(), Provider: o.Provider, Name: o.Name}) {
				return false
			}
		}
		return true
	}
}

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request) error {
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	limit := p.Limit
	q := core.ApprovalQuery{Limit: limit}
	for _, st := range splitList(r.URL.Query().Get("state")) {
		switch core.ApprovalState(st) {
		case core.ApprovalPending, core.ApprovalApproved, core.ApprovalRejected, core.ApprovalExpired, core.ApprovalInvalidated:
			q.States = append(q.States, core.ApprovalState(st))
		default:
			return core.Errorf(core.CodeInvalidArgument, "unknown approval state %q", st)
		}
	}
	if q.BeforeID, err = decodeCursor(r); err != nil {
		return err
	}
	see := s.approvalVisible(r)
	// Tickets are few: total (and a page by offset) from all the visible ones.
	every, err := s.d.Jobs.ListApprovals(r.Context(), core.ApprovalQuery{States: q.States, Limit: maxScan})
	if err != nil {
		return err
	}
	all := []core.Approval{}
	for _, a := range every {
		if see(a) {
			all = append(all, a)
		}
	}
	pending, err := s.d.Jobs.CountPending(r.Context())
	if err != nil {
		return err
	}
	if p.ByOffset {
		writeJSON(w, http.StatusOK, map[string]any{"items": window(all, p.Offset, limit), "total": len(all),
			"counts": map[string]int{"pending": pending}})
		return nil
	}
	items, err := s.d.Jobs.ListApprovals(r.Context(), q)
	if err != nil {
		return err
	}
	kept := []core.Approval{}
	for _, a := range items {
		if see(a) {
			kept = append(kept, a)
		}
	}
	resp := map[string]any{"items": kept, "total": len(all), "counts": map[string]int{"pending": pending}}
	if len(items) == limit {
		resp["next_cursor"] = encodeCursor(items[len(items)-1].ID)
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

type approvalDetail struct {
	Approval core.Approval `json:"approval"`
	Job      *core.Job     `json:"job,omitempty"`
	// ExecFields are the execution fields the ticket's change touches
	// (SPEC-0012): such a ticket is never run.
	ExecFields []string `json:"exec_fields,omitempty"`
}

func (s *Server) approvalWithJob(r *http.Request, a *core.Approval) approvalDetail {
	out := approvalDetail{Approval: *a}
	if a.State == core.ApprovalPending {
		out.ExecFields = s.d.Jobs.ExecFields(r.Context(), a.Request)
	}
	if j, err := s.d.Jobs.Get(r.Context(), a.JobID); err == nil {
		out.Job = j
	}
	return out
}

func (s *Server) getApproval(w http.ResponseWriter, r *http.Request) error {
	a, err := s.d.Jobs.GetApproval(r.Context(), r.PathValue("approval_id"))
	if err != nil {
		return err
	}
	if !s.approvalVisible(r)(*a) {
		return core.Errorf(core.CodeNotFound, "approval %q not found", a.ID)
	}
	writeJSON(w, http.StatusOK, s.approvalWithJob(r, a))
	return nil
}

// decideApproval approves or rejects a ticket. The job engine checks
// again that the caller is a user (fixed in code).
func (s *Server) decideApproval(approve bool) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		var body struct {
			Comment string `json:"comment"`
		}
		if err := decodeJSON(r, &body, true); err != nil {
			return err
		}
		body.Comment = strings.TrimSpace(body.Comment)
		if len(body.Comment) > 500 {
			return core.NewError(core.CodeInvalidArgument, "comment must have at most 500 characters")
		}
		id := r.PathValue("approval_id")
		info := infoFrom(r.Context())
		if info.audit != nil {
			info.audit.reason = body.Comment
			info.audit.details = map[string]any{"approval_id": id}
		}
		var a *core.Approval
		var err error
		if approve {
			a, err = s.d.Jobs.Approve(r.Context(), id, body.Comment)
		} else {
			a, err = s.d.Jobs.Reject(r.Context(), id, body.Comment)
		}
		if a != nil && info.audit != nil {
			info.audit.jobID, info.audit.targets = a.JobID, a.Targets
			info.audit.details["state"] = string(a.State)
			if a.ResultCode != "" {
				info.audit.details["result_code"] = a.ResultCode
			}
		}
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, s.approvalWithJob(r, a))
		return nil
	}
}
