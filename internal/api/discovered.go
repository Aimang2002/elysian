package api

import (
	"net/http"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/discovery"
)

// --- discovery inbox (spec 0003 A9) -------------------------------------------

// discoveredPage is the inbox with paging (SPEC-0010): `count` and
// `total` are every visible object, `items` the page (everything without
// paging parameters).
type discoveredPage struct {
	discovery.Inbox
	Total      int    `json:"total"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func (s *Server) listDiscovered(w http.ResponseWriter, r *http.Request) error {
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	in := s.d.Discovery.Snapshot(r.URL.Query().Get("provider"), boolParam(r, "include_ignored"))
	see := s.visible(r)
	items := in.Items[:0:0]
	for _, d := range in.Items {
		if see(core.UnitID{Node: s.d.Units.Node(), Provider: d.Provider, Name: d.Name}) {
			items = append(items, d)
		}
	}
	out := discoveredPage{Inbox: in, Total: len(items)}
	out.Items, out.Count = items, len(items)
	if p.Given {
		if out.Items, out.NextCursor, err = offsetPage(r, p, items); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func objectRef(r *http.Request) (core.ObjectRef, error) {
	ref := core.ObjectRef{Provider: r.PathValue("provider"), Name: r.PathValue("name")}
	if ref.Provider == "" || ref.Name == "" {
		return ref, core.NewError(core.CodeInvalidArgument, "provider and name are required")
	}
	return ref, nil
}

// adoptError turns a step error found before submitting into the API
// error: name problems are field errors on metadata.name, so the adopt
// dialog shows them under the name field.
func adoptError(se *core.StepError) error {
	switch se.Code {
	case core.StepErrInvalidName:
		v := &core.ValidationError{}
		v.AddC("metadata.name", core.FieldInvalidName, core.P("value", se.Params["value"]), "%s", se.Msg)
		return v.Err()
	case core.StepErrDuplicate:
		v := &core.ValidationError{}
		v.AddC("metadata.name", core.FieldDuplicate, core.P("value", se.Params["value"]), "%s", se.Msg)
		return v.Err()
	case core.StepErrNotFound:
		return core.NewError(core.CodeNotFound, se.Msg).WithHint("GET /discovered lists what can be adopted")
	case core.StepErrIgnored:
		return core.NewError(core.CodeConflict, se.Msg).WithHint("unignore it first")
	case core.StepErrAlreadyAdopted:
		return core.NewError(core.CodeConflict, se.Msg).WithDetail("unit", se.Params["unit"])
	}
	return core.NewError(core.CodeInternal, se.Msg)
}

type adoptBody struct {
	discovery.Overrides
	Reason string `json:"reason"`
}

// adoptOne adopts one object: a unit.apply job with the complete spec.
func (s *Server) adoptOne(w http.ResponseWriter, r *http.Request) error {
	ref, err := objectRef(r)
	if err != nil {
		return err
	}
	var body adoptBody
	if err := decodeJSON(r, &body, true); err != nil {
		return err
	}
	d, _, _ := s.d.Discovery.Lookup(ref)
	u := discovery.BuildUnit(d, body.Overrides)
	reason, err := reasonParam(r, body.Reason)
	if err != nil {
		return err
	}
	// The unit starts with the intent the container's state implies now,
	// so adopting never shows a drift by itself.
	req := core.JobRequest{Action: core.ActionApply, Spec: &u, Reason: reason, DryRun: boolParam(r, "dry_run"),
		InitialIntent: discovery.IntentFor(d.Phase)}
	if done, err := s.replayIdempotent(w, r, req); done {
		return err
	}
	if se := s.d.Discovery.CheckAdopt(ref, u); se != nil {
		return adoptError(se)
	}
	if err := s.d.Specs.Check(r.Context(), u); err != nil {
		return err
	}
	return s.submit(w, r, req, nil)
}

// ignoreOne ignores or unignores one object (a job with one step).
func (s *Server) ignoreOne(action core.Action) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		ref, err := objectRef(r)
		if err != nil {
			return err
		}
		var body struct {
			Reason string `json:"reason"`
		}
		if err := decodeJSON(r, &body, true); err != nil {
			return err
		}
		reason, err := reasonParam(r, body.Reason)
		if err != nil {
			return err
		}
		req := core.JobRequest{Action: action, Items: []core.JobItem{{Object: ref}}, Reason: reason, DryRun: boolParam(r, "dry_run")}
		if done, err := s.replayIdempotent(w, r, req); done {
			return err
		}
		if _, ok := s.d.Providers.Get(ref.Provider); !ok {
			return core.Errorf(core.CodeNotFound, "no provider %q", ref.Provider)
		}
		if action == core.ActionUnignore && !s.d.Discovery.IsIgnored(ref) {
			return core.Errorf(core.CodeNotFound, "%s is not ignored", ref)
		}
		return s.submit(w, r, req, nil)
	}
}

type batchItem struct {
	Object core.ObjectRef `json:"object"`
	discovery.Overrides
}

// adoptBatch adopts several objects: one discovered.adopt job, a step per
// object. Problems with one object fail its step, not the request.
func (s *Server) adoptBatch(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Items  []batchItem `json:"items"`
		Reason string      `json:"reason"`
		DryRun bool        `json:"dry_run"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	if len(body.Items) == 0 {
		return core.NewError(core.CodeInvalidArgument, "items must not be empty")
	}
	items := make([]core.JobItem, 0, len(body.Items))
	for _, it := range body.Items {
		d, _, _ := s.d.Discovery.Lookup(it.Object)
		if d.Name == "" {
			// Gone or never seen: the step fails with not_found.
			d = core.Discovered{Provider: it.Object.Provider, Name: it.Object.Name, SuggestedName: strings.ToLower(it.Object.Name)}
		}
		u := discovery.BuildUnit(d, it.Overrides)
		items = append(items, core.JobItem{Object: it.Object, Spec: &u})
	}
	reason, err := reasonParam(r, body.Reason)
	if err != nil {
		return err
	}
	return s.submit(w, r, core.JobRequest{Action: core.ActionAdopt, Items: items, Reason: reason, DryRun: body.DryRun || boolParam(r, "dry_run")}, nil)
}

// ignoreBatch ignores several objects: one job, a step per object.
func (s *Server) ignoreBatch(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Items []struct {
			Object core.ObjectRef `json:"object"`
		} `json:"items"`
		Reason string `json:"reason"`
		DryRun bool   `json:"dry_run"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	if len(body.Items) == 0 {
		return core.NewError(core.CodeInvalidArgument, "items must not be empty")
	}
	items := make([]core.JobItem, 0, len(body.Items))
	for _, it := range body.Items {
		if _, ok := s.d.Providers.Get(it.Object.Provider); !ok {
			return core.Errorf(core.CodeInvalidArgument, "no provider %q (item %s)", it.Object.Provider, it.Object)
		}
		items = append(items, core.JobItem{Object: it.Object})
	}
	reason, err := reasonParam(r, body.Reason)
	if err != nil {
		return err
	}
	return s.submit(w, r, core.JobRequest{Action: core.ActionIgnore, Items: items, Reason: reason, DryRun: body.DryRun || boolParam(r, "dry_run")}, nil)
}
