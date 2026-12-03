package api

import (
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/operations/internal/core"
)

// buildUnitSchema returns core.UnitSchema with the probe types and the
// probe-specific health fields filled in from the probe registry. Each
// probe field carries x-ops-when so the form shows it for its type only.
func (s *Server) buildUnitSchema() (map[string]any, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(core.UnitSchema), &doc); err != nil {
		return nil, err
	}
	health := dig(doc, "properties", "spec", "properties", "health", "properties")
	if health == nil || s.d.Probes == nil {
		return doc, nil
	}
	names := s.d.Probes.Names()
	if t, ok := health["type"].(map[string]any); ok {
		enum := make([]any, len(names))
		for i, n := range names {
			enum[i] = n
		}
		t["enum"] = enum
	}
	for _, n := range names {
		f, _ := s.d.Probes.Get(n)
		pf, ok := f.(core.ProbeFields)
		if !ok {
			continue
		}
		for field, sch := range pf.Fields() {
			m, ok := sch.(map[string]any)
			if !ok {
				continue
			}
			if existing, ok := health[field].(map[string]any); ok {
				// Shared by several probe types: extend the condition.
				if w, ok := existing["x-ops-when"].(map[string]any); ok {
					if types, ok := w["type"].([]any); ok {
						w["type"] = append(types, n)
					}
				}
				continue
			}
			c := map[string]any{}
			for k, v := range m {
				c[k] = v
			}
			c["x-ops-when"] = map[string]any{"type": []any{n}}
			health[field] = c
		}
	}
	return doc, nil
}

func dig(m map[string]any, path ...string) map[string]any {
	cur := m
	for _, p := range path {
		next, ok := cur[p].(map[string]any)
		if !ok {
			return nil
		}
		cur = next
	}
	return cur
}

func (s *Server) unitSchema(w http.ResponseWriter, _ *http.Request) error {
	doc, err := s.buildUnitSchema()
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"schema": doc})
	return nil
}

type auditGroup struct {
	JobID     string            `json:"job_id"`
	Action    string            `json:"action"`
	Principal core.Principal    `json:"principal"`
	Targets   []core.UnitID     `json:"targets,omitempty"`
	Reason    string            `json:"reason,omitempty"`
	Decision  core.Effect       `json:"decision,omitempty"`
	Result    string            `json:"result"`
	FirstTime time.Time         `json:"first_time"`
	LastTime  time.Time         `json:"last_time"`
	Entries   []core.AuditEntry `json:"entries"`
}

// listAuditByJob merges a page of audit records per job (one change makes
// an HTTP record plus the job's queued and finished records).
func (s *Server) listAuditByJob(w http.ResponseWriter, r *http.Request) error {
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	limit := p.Limit
	before, err := int64Cursor(r)
	if err != nil {
		return err
	}
	unit, err := s.unitFilter(r)
	if err != nil {
		return err
	}
	// Pages (and total) count records, not groups: a job's group can
	// continue on the next page.
	aq := core.AuditQuery{PrincipalID: r.URL.Query().Get("principal"), Unit: unit, BeforeID: before, Limit: limit, Offset: p.Offset}
	total, err := s.d.State.CountAudit(r.Context(), aq)
	if err != nil {
		return err
	}
	items, err := s.d.State.ListAudit(r.Context(), aq)
	if err != nil {
		return err
	}
	groups := []*auditGroup{}
	byJob := map[string]*auditGroup{}
	for _, e := range items { // newest first
		g := byJob[e.JobID]
		if g == nil || e.JobID == "" {
			g = &auditGroup{JobID: e.JobID, Action: e.Action, Principal: e.Principal, Result: e.Result, LastTime: e.Time, Entries: []core.AuditEntry{}}
			groups = append(groups, g)
			if e.JobID != "" {
				byJob[e.JobID] = g
			}
		}
		g.Entries = append(g.Entries, e)
		g.FirstTime = e.Time
		if g.Reason == "" {
			g.Reason = e.Reason
		}
		if len(g.Targets) == 0 {
			g.Targets = e.Targets
		}
		if g.Decision == "" {
			g.Decision = e.Decision
		}
		// The job's records name the job's principal and action; prefer
		// them over the HTTP record's.
		if strings.HasPrefix(e.Action, "unit.") {
			g.Action = e.Action
		}
	}
	for _, g := range groups {
		sort.SliceStable(g.Entries, func(i, j int) bool { return g.Entries[i].ID < g.Entries[j].ID })
	}
	resp := map[string]any{"groups": groups, "total": total}
	if !p.ByOffset && len(items) == limit {
		resp["next_cursor"] = encodeCursor(strconv.FormatInt(items[len(items)-1].ID, 10))
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}
