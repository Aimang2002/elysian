package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/jobs"
	"github.com/Aimang2002/elysian/internal/registry"
	"github.com/Aimang2002/elysian/internal/stats"
	"github.com/Aimang2002/elysian/internal/store/specfs"
)

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.d.Version})
	return nil
}

// --- auth -------------------------------------------------------------------

type meResponse struct {
	Principal        core.Principal `json:"principal"`
	CSRFToken        string         `json:"csrf_token,omitempty"`
	SessionExpiresAt time.Time      `json:"session_expires_at,omitzero"`
	// EffectivePermissions are the principal's expanded statements
	// (ADR-0014 section 5).
	EffectivePermissions core.EffectivePermissions `json:"effective_permissions"`
}

func (s *Server) effective(p core.Principal) core.EffectivePermissions {
	st := p.EffectiveStatements()
	if st == nil {
		st = []core.Statement{}
	}
	ep := core.EffectivePermissions{Version: core.PermissionsVersion, Statements: st, Channel: p.Channel,
		AccessPathLevel: string(s.d.AccessPathLevel)}
	if u, ok := s.d.Policy.(core.UsageReporter); ok {
		ep.Usage = u.StatementUsage(p)
	}
	ep.AutomationPaused = s.d.Automation.Paused() && core.PausedBy(p)
	ep.Chain, ep.Bounds = p.Chain, p.Bounds
	return ep
}

// accessInfo tells the interface what the caller may do with an access path
// unit (ADR-0013). The frontend shows the actions from here and never
// decides the level itself.
type accessInfo struct {
	Path  bool   `json:"path"`
	Level string `json:"level"`
	// Closable is false when stop, disable, delete or dropping access_path
	// would be refused; CloseBlockedReason is the stable reason code
	// (access_path_locked, access_path_needs_permission).
	Closable           bool   `json:"closable"`
	CloseBlockedReason string `json:"close_blocked_reason,omitempty"`
}

// unitView is a unit as the API returns it: the registry view plus what the
// caller may do with it.
type unitView struct {
	registry.View
	Access *accessInfo `json:"access,omitempty"`
}

func (s *Server) withAccess(r *http.Request, v registry.View) unitView {
	out := unitView{View: v}
	if !v.Unit.Spec.AccessPath {
		return out
	}
	info := infoFrom(r.Context())
	ok, code := core.ClosableAccessPath(s.d.AccessPathLevel, info.principal, info.principal.EffectiveStatements(), []core.UnitID{v.ID})
	out.Access = &accessInfo{Path: true, Level: string(s.d.AccessPathLevel), Closable: ok, CloseBlockedReason: code}
	return out
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req, false); err != nil {
		return err
	}
	info := infoFrom(r.Context())
	// Only a valid username is written as it is (SPEC-0012 3.2).
	name := auth.LogName(req.Username)
	info.audit.principal = &core.Principal{Kind: core.PrincipalUser, ID: "-", Name: name}
	info.audit.details = map[string]any{"source": info.clientIP}
	res, locked, err := s.d.Auth.Login(r.Context(), req.Username, req.Password, info.clientIP)
	if err != nil {
		if core.IsCode(err, core.CodeRateLimited) {
			// Refused by the login limits before any check (SPEC-0013
			// A1): counted and logged as one line every 30 seconds, so a
			// flood leaves neither audit rows nor events.
			info.audit.skip = true
			return err
		}
		if core.IsCode(err, core.CodeLoginLocked) && !locked {
			// The source was locked already: the attempt is counted in
			// memory and recorded once, when the lock ends.
			info.audit.skip = true
			return err
		}
		if core.IsCode(err, core.CodeUnauthenticated) || core.IsCode(err, core.CodeLoginLocked) {
			s.d.Bus.Publish(core.Event{Type: core.EventAuthFailed, Data: map[string]any{"username": name, "source": info.clientIP, "locked": locked}})
		}
		return err
	}
	info.audit.principal = &res.Principal
	info.principal = res.Principal
	s.d.Bus.Publish(core.Event{Type: core.EventAuthLogin, Actor: res.Principal.String(), Data: map[string]any{"username": name, "source": info.clientIP}})
	// A lock of this source that ended with this login is summed up now.
	s.FlushLoginSummaries(r.Context())
	s.setCookies(w, res.Secret, res.CSRFToken, res.ExpiresAt)
	writeJSON(w, http.StatusOK, meResponse{Principal: res.Principal, CSRFToken: res.CSRFToken, SessionExpiresAt: res.ExpiresAt,
		EffectivePermissions: s.effective(res.Principal)})
	return nil
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) error {
	info := infoFrom(r.Context())
	if info.viaCookie {
		if err := s.d.Auth.Logout(r.Context(), info.session); err != nil {
			return err
		}
		s.clearCookies(w)
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	info := infoFrom(r.Context())
	resp := meResponse{Principal: info.principal, EffectivePermissions: s.effective(info.principal)}
	if info.viaCookie {
		resp.CSRFToken = auth.DeriveCSRF(info.sessionID)
		resp.SessionExpiresAt = info.session.ExpiresAt
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) error {
	info := infoFrom(r.Context())
	if info.principal.Kind != core.PrincipalUser {
		return core.NewError(core.CodeForbidden, "only a logged-in user can change a password").WithHint("log in with the account in a browser session or use `elysian admin passwd`")
	}
	var req struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req, false); err != nil {
		return err
	}
	if err := s.d.Auth.ChangeOwnPassword(r.Context(), info.principal.ID, req.Current, req.New, info.clientIP, info.session); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- tokens -----------------------------------------------------------------

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request) error {
	toks, err := s.d.Auth.ListTokens(r.Context())
	if err != nil {
		return err
	}
	if toks == nil {
		toks = []core.Token{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": toks})
	return nil
}

type tokenCreated struct {
	core.Token
	Secret string `json:"secret"`
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		Name       string           `json:"name"`
		Kind       core.TokenKind   `json:"kind"`
		Template   string           `json:"template"`
		Statements []core.Statement `json:"statements"`
		// Scopes is the pre-M3 form (read, operate, admin).
		Scopes              []core.Scope `json:"scopes"`
		ExpiresIn           string       `json:"expires_in"`
		NeverExpires        bool         `json:"never_expires"`
		ConfirmNeverExpires bool         `json:"confirm_never_expires"`
	}
	if err := decodeJSON(r, &req, false); err != nil {
		return err
	}
	var ttl time.Duration
	if req.ExpiresIn != "" {
		d, err := time.ParseDuration(req.ExpiresIn)
		if err != nil || d <= 0 {
			return core.NewError(core.CodeInvalidArgument, "expires_in must be a positive duration like 720h")
		}
		ttl = d
	}
	info := infoFrom(r.Context())
	if req.NeverExpires && ttl > 0 {
		return core.NewError(core.CodeInvalidArgument, "never_expires and expires_in exclude each other")
	}
	// "Never" only for an admin session (browser or local channel) that
	// confirmed it explicitly.
	p := info.principal
	adminSession := p.Kind == core.PrincipalUser && p.Role == core.RoleAdmin && (info.viaCookie || p.Channel == core.ChannelLocal)
	if req.NeverExpires && !req.ConfirmNeverExpires {
		return core.NewError(core.CodeInvalidArgument, "a token that never expires needs confirm_never_expires: true").
			WithHint("prefer an expiry; tokens that never expire stay dangerous when they leak")
	}
	t, secret, err := s.d.Auth.CreateToken(r.Context(), auth.TokenRequest{Name: req.Name, Kind: req.Kind, Template: req.Template,
		Statements: req.Statements, Scopes: req.Scopes, ExpiresIn: ttl, NeverExpires: req.NeverExpires, AllowNever: adminSession,
		Creator: p, CreatedBy: p.String()})
	if err != nil {
		return err
	}
	info.audit.details = map[string]any{"token_id": t.ID, "token_name": t.Name, "template": t.Template, "statements": t.Statements,
		"kind": t.Kind, "expires_at": t.ExpiresAt}
	writeJSON(w, http.StatusCreated, tokenCreated{Token: t, Secret: secret})
	return nil
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("token_id")
	infoFrom(r.Context()).audit.details = map[string]any{"token_id": id}
	if err := s.d.Auth.RevokeToken(r.Context(), id); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// --- overview & meta ----------------------------------------------------------

type syncCounts struct {
	Total      int `json:"total"`
	OK         int `json:"ok"`
	Converging int `json:"converging"`
	Drifted    int `json:"drifted"`
	Held       int `json:"held"`
	Unknown    int `json:"unknown"`
	ShouldStop int `json:"should_stop"`
	Flapping   int `json:"flapping"`
}

func (c *syncCounts) add(st core.Status) {
	c.Total++
	if st.Drift == core.DriftShouldStop {
		c.ShouldStop++
	}
	if st.Flapping {
		c.Flapping++
	}
	switch st.Sync {
	case core.SyncUnknown:
		c.Unknown++
	case core.SyncOK:
		c.OK++
	case core.SyncConverging:
		c.Converging++
	case core.SyncDrifted:
		c.Drifted++
	case core.SyncHeld:
		c.Held++
	}
}

type group struct {
	Name        string     `json:"name"`
	Defined     bool       `json:"defined"`
	Title       string     `json:"title,omitempty"`
	Description string     `json:"description,omitempty"`
	Order       int        `json:"order,omitempty"`
	Counts      syncCounts `json:"counts"`
	Units       []string   `json:"units"`
	rank        int
}

var syncRank = map[core.Sync]int{core.SyncDrifted: 0, core.SyncConverging: 1, core.SyncHeld: 2, core.SyncOK: 3}

// groups merges the defined groups with the names units reference. Order:
// defined groups by order then name, undefined referenced names by name,
// and the ungrouped units last.
func groups(views []registry.View, defs []core.Group) []group {
	byName := map[string]*group{}
	for _, d := range defs {
		byName[d.Metadata.Name] = &group{Name: d.Metadata.Name, Defined: true, Title: d.Metadata.Title,
			Description: d.Spec.Description, Order: d.Spec.Order, Units: []string{}}
	}
	members := map[string][]registry.View{}
	for _, v := range views {
		name := v.Unit.Metadata.Group
		members[name] = append(members[name], v)
		if _, ok := byName[name]; !ok {
			byName[name] = &group{Name: name, Units: []string{}, rank: 1}
			if name == "" {
				byName[name].rank = 2
			}
		}
	}
	out := make([]group, 0, len(byName))
	for name, g := range byName {
		vs := members[name]
		sort.SliceStable(vs, func(i, j int) bool {
			ri, rj := syncRank[vs[i].Status.Sync], syncRank[vs[j].Status.Sync]
			if ri != rj {
				return ri < rj
			}
			return vs[i].ID.String() < vs[j].ID.String()
		})
		for _, v := range vs {
			g.Counts.add(v.Status)
			g.Units = append(g.Units, v.ID.String())
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		if a.rank == 0 && a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.Name < b.Name
	})
	return out
}

// groupDefs lists the group definitions; files that fail to load are
// returned as spec problems ("groups.d/<file>").
func (s *Server) groupDefs(ctx context.Context) ([]core.Group, []core.SpecProblem) {
	if s.d.Groups == nil {
		return nil, nil
	}
	defs, problems, err := s.d.Groups.ListGroups(ctx)
	if err != nil {
		s.log.Error("list groups", "err", err)
		return nil, nil
	}
	for i := range problems {
		problems[i].File = "groups.d/" + problems[i].File
		for j := range problems[i].Errors {
			problems[i].Errors[j].File = problems[i].File
		}
	}
	return defs, problems
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) error {
	views := s.visibleUnits(r)
	var counts syncCounts
	for _, v := range views {
		counts.add(v.Status)
	}
	boot, err := s.d.State.LatestBoot(r.Context())
	if err != nil {
		return err
	}
	defs, groupProblems := s.groupDefs(r.Context())
	problems := append(s.d.Specs.Problems(r.Context()), groupProblems...)
	if problems == nil {
		problems = []core.SpecProblem{}
	}
	resp := map[string]any{"counts": counts, "groups": groups(views, defs), "spec_problems": problems, "dev_mode": s.d.DevMode}
	if boot != nil {
		resp["boot"] = withProgress(boot)
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request) error {
	defs, _ := s.groupDefs(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"items": groups(s.visibleUnits(r), defs)})
	return nil
}

func (s *Server) putGroup(w http.ResponseWriter, r *http.Request) error {
	if s.d.Groups == nil {
		return core.NewError(core.CodeUnsupported, "group definitions are not available")
	}
	var g core.Group
	if err := decodeJSON(r, &g, false); err != nil {
		return err
	}
	name := r.PathValue("name")
	if g.Metadata.Name != "" && g.Metadata.Name != name {
		v := &core.ValidationError{}
		v.AddC("metadata.name", core.FieldInvalid, core.P("value", g.Metadata.Name), "must match the name in the path (%s)", name)
		return v.Err()
	}
	g.Metadata.Name = name
	stored, err := s.d.Groups.PutGroup(r.Context(), g)
	if err != nil {
		return err
	}
	s.d.Bus.Publish(core.Event{Type: core.EventGroupsChanged, Actor: principalString(r), Data: map[string]any{"name": name, "change": "put"}})
	writeJSON(w, http.StatusOK, stored)
	return nil
}

func principalString(r *http.Request) string {
	p, _ := core.PrincipalFrom(r.Context())
	return p.String()
}

func (s *Server) deleteGroup(w http.ResponseWriter, r *http.Request) error {
	if s.d.Groups == nil {
		return core.NewError(core.CodeUnsupported, "group definitions are not available")
	}
	name := r.PathValue("name")
	if err := s.d.Groups.DeleteGroup(r.Context(), name); err != nil {
		return err
	}
	s.d.Bus.Publish(core.Event{Type: core.EventGroupsChanged, Actor: principalString(r), Data: map[string]any{"name": name, "change": "delete"}})
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) listProviders(w http.ResponseWriter, _ *http.Request) error {
	type info struct {
		Kind              string             `json:"kind"`
		Display           core.Display       `json:"display"`
		Capabilities      core.CapabilitySet `json:"capabilities"`
		AutoRepairDefault bool               `json:"auto_repair_default"`
		Discovers         bool               `json:"discovers"`
		Schema            core.JSONSchema    `json:"schema"`
		Templates         []core.Template    `json:"templates"`
	}
	items := []info{}
	for _, name := range s.d.Providers.Names() {
		p, _ := s.d.Providers.Get(name)
		it := info{Kind: p.Kind(), Display: core.DisplayOf(p), Capabilities: core.UnitCapabilities(p, core.Ref{}), Schema: p.Schema()}
		if len(it.Schema) == 0 {
			it.Schema = core.JSONSchema(`{}`)
		}
		if d, ok := p.(core.Defaulter); ok {
			it.AutoRepairDefault = d.Defaults().AutoRepair
		}
		_, it.Discovers = p.(core.Discoverer)
		it.Templates = []core.Template{}
		if tp, ok := p.(core.Templater); ok {
			it.Templates = tp.Templates()
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Display.Order < items[j].Display.Order })
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

// visibleUnits are the units the request's principal may read.
func (s *Server) visibleUnits(r *http.Request) []registry.View {
	see := s.visible(r)
	all := s.d.Units.List()
	out := make([]registry.View, 0, len(all))
	for _, v := range all {
		if see(v.ID) {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) listNodes(w http.ResponseWriter, _ *http.Request) error {
	writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{{"name": s.d.Units.Node(), "self": true}}})
	return nil
}

// --- units --------------------------------------------------------------------

func (s *Server) listUnits(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	after, err := decodeCursor(r)
	if err != nil {
		return err
	}
	text := strings.ToLower(q.Get("q"))
	matched := []registry.View{}
	for _, v := range s.visibleUnits(r) {
		switch {
		case q.Get("node") != "" && v.ID.Node != q.Get("node"),
			q.Get("provider") != "" && v.ID.Provider != q.Get("provider"),
			q.Get("group") != "" && v.Unit.Metadata.Group != q.Get("group"),
			q.Get("sync") != "" && string(v.Status.Sync) != q.Get("sync"),
			q.Get("tag") != "" && !hasTag(v.Unit.Metadata.Tags, q.Get("tag")),
			text != "" && !strings.Contains(strings.ToLower(v.ID.Name+" "+v.Unit.Metadata.Title), text):
			continue
		}
		matched = append(matched, v)
	}
	// Without paging parameters: every unit, as before SPEC-0010.
	page, next := matched, ""
	switch {
	case p.ByOffset:
		page = window(matched, p.Offset, p.Limit)
	case p.Given:
		start := 0
		for start < len(matched) && after != "" && matched[start].ID.String() <= after {
			start++
		}
		page = window(matched, start, p.Limit)
		if start+p.Limit < len(matched) {
			next = encodeCursor(page[len(page)-1].ID.String())
		}
	}
	items := make([]unitView, 0, len(page))
	for _, v := range page {
		items = append(items, s.withAccess(r, v))
	}
	resp := map[string]any{"items": items, "total": len(matched)}
	if next != "" {
		resp["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func hasTag(tags []string, t string) bool {
	for _, x := range tags {
		if x == t {
			return true
		}
	}
	return false
}

func (s *Server) getUnit(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.withAccess(r, v))
	return nil
}

// readUnitBody parses a unit document from JSON or YAML.
func readUnitBody(r *http.Request, check func(core.Unit) error) (core.Unit, error) {
	switch mediaType(r) {
	case "application/yaml", "application/x-yaml", "text/yaml":
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return core.Unit{}, bodyError(err)
		}
		u, decoded, errs := specfs.ParseRequest("request", data)
		if len(errs) > 0 {
			// Report the provider's errors together with the parse errors.
			if decoded && check != nil {
				errs = specfs.MergeFieldErrors(errs, check(u))
			}
			return core.Unit{}, (&core.ValidationError{Fields: errs}).AsError()
		}
		if !decoded {
			return core.Unit{}, core.NewError(core.CodeInvalidArgument, "the body must contain exactly one unit document")
		}
		return u, nil
	default:
		var u core.Unit
		if err := decodeJSON(r, &u, false); err != nil {
			return core.Unit{}, err
		}
		return u, nil
	}
}

func reasonParam(r *http.Request, body string) (string, error) {
	reason := body
	if reason == "" {
		reason = r.URL.Query().Get("reason")
	}
	if len(reason) > 500 {
		return "", core.NewError(core.CodeInvalidArgument, "reason must have at most 500 bytes")
	}
	return reason, nil
}

func (s *Server) createUnit(w http.ResponseWriter, r *http.Request) error {
	u, err := readUnitBody(r, func(u core.Unit) error { return s.d.Specs.Check(r.Context(), u) })
	if err != nil {
		return err
	}
	reason, err := reasonParam(r, "")
	if err != nil {
		return err
	}
	req := core.JobRequest{Action: core.ActionApply, Spec: &u, Reason: reason, DryRun: boolParam(r, "dry_run")}
	if done, err := s.replayIdempotent(w, r, req); done {
		return err
	}
	if _, exists := s.d.Units.GetByName(u.Metadata.Name); exists {
		return core.Errorf(core.CodeAlreadyExists, "unit %q already exists", u.Metadata.Name)
	}
	return s.submit(w, r, req, nil)
}

// replayIdempotent answers a retried request (same principal, Idempotency-Key and
// request) with the first response before any pre-check, which would
// otherwise see the effect of the first request (the unit exists, the
// unit is gone, ...) and fail.
func (s *Server) replayIdempotent(w http.ResponseWriter, r *http.Request, req core.JobRequest) (bool, error) {
	req.IdempotencyKey = r.Header.Get("Idempotency-Key")
	j, found, err := s.d.Jobs.Replay(r.Context(), req)
	if !found {
		return false, err
	}
	if err != nil {
		return true, err
	}
	if info := infoFrom(r.Context()); info.audit != nil {
		info.audit.jobID, info.audit.targets, info.audit.reason = j.ID, j.Targets, j.Reason
		info.audit.details = map[string]any{"idempotent_replay": true}
	}
	writeJSON(w, http.StatusAccepted, j)
	return true, nil
}

func (s *Server) updateUnit(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	u, err := readUnitBody(r, func(u core.Unit) error { return s.d.Specs.Check(r.Context(), u) })
	if err != nil {
		return err
	}
	if u.Metadata.Name != v.ID.Name || u.Spec.Provider != v.ID.Provider {
		return core.NewError(core.CodeInvalidArgument, "metadata.name and spec.provider must match the unit in the path")
	}
	if !s.holdsExec(r) {
		// What this principal was shown in place of the secrets stands
		// for the current values (SPEC-0013 B1).
		restoreSecrets(s.d.Redactor, v.Unit, &u)
	}
	reason, err := reasonParam(r, "")
	if err != nil {
		return err
	}
	req := core.JobRequest{Action: core.ActionApply, Spec: &u, Targets: []core.UnitID{v.ID}, Reason: reason,
		DryRun: boolParam(r, "dry_run"), RestartAfter: boolParam(r, "restart"), Confirm: r.URL.Query().Get("confirm")}
	var confirm []string
	if req.RestartAfter {
		// Restarting a protected unit needs the same confirmation as the
		// restart action.
		confirm = protectedNames([]registry.View{v})
	}
	return s.submit(w, r, req, confirm)
}

func (s *Server) deleteUnit(w http.ResponseWriter, r *http.Request) error {
	id, err := unitID(r)
	if err != nil {
		return err
	}
	reason, err := reasonParam(r, "")
	if err != nil {
		return err
	}
	req := core.JobRequest{Action: core.ActionDelete, Targets: []core.UnitID{id}, Reason: reason, DryRun: boolParam(r, "dry_run"), Confirm: r.URL.Query().Get("confirm")}
	if done, err := s.replayIdempotent(w, r, req); done {
		return err
	}
	v, err := s.d.Units.Lookup(id)
	if err != nil {
		return err
	}
	return s.submit(w, r, req, protectedNames([]registry.View{v}))
}

type actionRequest struct {
	Reason      string `json:"reason"`
	Confirm     string `json:"confirm"`
	DryRun      bool   `json:"dry_run"`
	EnableBoot  bool   `json:"enable_boot"`
	DisableBoot bool   `json:"disable_boot"`
	// WithDependencies (start) and WithDependents (stop): SPEC-0005 3.2.
	WithDependencies bool `json:"with_dependencies"`
	WithDependents   bool `json:"with_dependents"`
	// RestoreIn (stop of an access path unit, confirm level) schedules an
	// automatic restore that many minutes from now, e.g. "10m".
	RestoreIn string `json:"restore_in"`
	// PlanID names the dry run this execution follows (require_plan).
	PlanID string `json:"plan_id"`
}

func (s *Server) unitAction(action core.Action) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		v, err := s.lookupUnit(r)
		if err != nil {
			return err
		}
		var body actionRequest
		if err := decodeJSON(r, &body, true); err != nil {
			return err
		}
		if (action == core.ActionBootPush || action == core.ActionBootPull) && v.Status.BootSetting == nil {
			return core.Errorf(core.CodeUnsupported, "unit %s has no external boot setting to sync", v.ID).
				WithHint("only units whose provider mirrors start-on-boot (docker) support boot-push and boot-pull")
		}
		reason, err := reasonParam(r, body.Reason)
		if err != nil {
			return err
		}
		req := core.JobRequest{Action: action, Targets: []core.UnitID{v.ID}, Reason: reason,
			DryRun: body.DryRun || boolParam(r, "dry_run"), Confirm: body.Confirm,
			WithDependencies: body.WithDependencies, WithDependents: body.WithDependents, PlanID: body.PlanID}
		if body.RestoreIn != "" {
			d, err := time.ParseDuration(body.RestoreIn)
			if err != nil || d <= 0 {
				return core.NewError(core.CodeInvalidArgument, "restore_in must be a positive duration like 10m")
			}
			req.RestoreIn = core.Duration(d)
		}
		switch {
		case body.EnableBoot && body.DisableBoot:
			return core.NewError(core.CodeInvalidArgument, "enable_boot and disable_boot exclude each other")
		case body.EnableBoot && action == core.ActionStart:
			on := true
			req.SetEnabled = &on
		case body.DisableBoot && action == core.ActionStop:
			off := false
			req.SetEnabled = &off
		case body.EnableBoot || body.DisableBoot:
			return core.NewError(core.CodeInvalidArgument, "enable_boot goes with start, disable_boot with stop")
		}
		var confirm []string
		if action == core.ActionStop || action == core.ActionRestart {
			confirm = protectedNames(s.withDependents(req, []registry.View{v}))
		}
		return s.submit(w, r, req, confirm)
	}
}

func (s *Server) batch(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Action  string `json:"action"`
		Targets struct {
			IDs   []string `json:"ids"`
			Group string   `json:"group"`
			Tag   string   `json:"tag"`
			All   bool     `json:"all"`
		} `json:"targets"`
		Reason           string `json:"reason"`
		Confirm          string `json:"confirm"`
		DryRun           bool   `json:"dry_run"`
		WithDependencies bool   `json:"with_dependencies"`
		WithDependents   bool   `json:"with_dependents"`
		PlanID           string `json:"plan_id"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	var action core.Action
	switch body.Action {
	case "start":
		action = core.ActionStart
	case "stop":
		action = core.ActionStop
	case "restart":
		action = core.ActionRestart
	default:
		return core.NewError(core.CodeInvalidArgument, "action must be start, stop or restart")
	}
	t := body.Targets
	if len(t.IDs) == 0 && t.Group == "" && t.Tag == "" && !t.All {
		return core.NewError(core.CodeInvalidArgument, "select targets by ids, group, tag or all")
	}
	selected := map[core.UnitID]registry.View{}
	for _, raw := range t.IDs {
		var v registry.View
		var ok bool
		if strings.Contains(raw, "/") {
			id, err := core.ParseUnitID(raw)
			if err != nil {
				return err
			}
			v, ok = s.d.Units.Get(id)
		} else {
			v, ok = s.d.Units.GetByName(raw)
		}
		if !ok {
			return core.Errorf(core.CodeNotFound, "unit %s not found", raw)
		}
		selected[v.ID] = v
	}
	for _, v := range s.d.Units.List() {
		if t.All || (t.Group != "" && v.Unit.Metadata.Group == t.Group) || (t.Tag != "" && hasTag(v.Unit.Metadata.Tags, t.Tag)) {
			selected[v.ID] = v
		}
	}
	if len(selected) == 0 {
		return core.NewError(core.CodeNotFound, "the selection matches no unit")
	}
	views := make([]registry.View, 0, len(selected))
	ids := make([]core.UnitID, 0, len(selected))
	for id, v := range selected {
		views = append(views, v)
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	reason, err := reasonParam(r, body.Reason)
	if err != nil {
		return err
	}
	req := core.JobRequest{Action: action, Targets: ids, Reason: reason, DryRun: body.DryRun || boolParam(r, "dry_run"), Confirm: body.Confirm, SkipSatisfied: true,
		WithDependencies: body.WithDependencies, WithDependents: body.WithDependents, PlanID: body.PlanID}
	var confirm []string
	if action != core.ActionStart {
		// Batch and group operations skip access path units (ADR-0013), so
		// their names are not asked for: they are never stopped or restarted
		// through such an operation.
		confirm = protectedNames(withoutAccessPaths(s.withDependents(req, views)))
	}
	return s.submit(w, r, req, confirm)
}

// withDependents adds the running dependents a stop request with
// with_dependents also stops, so that protected ones need confirmation
// too.
func (s *Server) withDependents(req core.JobRequest, views []registry.View) []registry.View {
	if req.Action != core.ActionStop || !req.WithDependents {
		return views
	}
	targets := make(map[string]registry.View, len(views))
	for _, v := range views {
		targets[v.ID.Name] = v
	}
	added, _ := jobs.Expand(s.d.Units.List(), core.ActionStop, targets, false, true)
	out := append([]registry.View(nil), views...)
	for _, v := range added {
		out = append(out, v)
	}
	return out
}

// protectedNames are the units whose name the caller must type: protected
// units and, because an access path implies protected (ADR-0013), access
// path units too.
func protectedNames(views []registry.View) []string {
	var out []string
	for _, v := range views {
		if v.Unit.Spec.Protected || v.Unit.Spec.AccessPath {
			out = append(out, v.ID.Name)
		}
	}
	sort.Strings(out)
	return out
}

// withoutAccessPaths drops access path units: batch and group operations
// leave them alone, so they are not part of the confirmation either.
func withoutAccessPaths(views []registry.View) []registry.View {
	out := views[:0:0]
	for _, v := range views {
		if !v.Unit.Spec.AccessPath {
			out = append(out, v)
		}
	}
	return out
}

// checkConfirm enforces the confirmation of protected units: confirm must
// list exactly their names (comma separated, any order).
func checkConfirm(required []string, confirm string) error {
	if len(required) == 0 {
		return nil
	}
	got := map[string]bool{}
	for _, n := range splitList(confirm) {
		got[n] = true
	}
	ok := len(got) == len(required)
	for _, n := range required {
		ok = ok && got[n]
	}
	if !ok {
		return core.Errorf(core.CodeConfirmRequired, "protected units need confirmation: %s", strings.Join(required, ", ")).
			WithDetail("required", required).
			WithHint("repeat the request with confirm=" + strings.Join(required, ","))
	}
	return nil
}

// submit hands a change to the job engine and answers 202 with the job.
func (s *Server) submit(w http.ResponseWriter, r *http.Request, req core.JobRequest, confirm []string) error {
	info := infoFrom(r.Context())
	req.RequestID = info.requestID
	key := r.Header.Get("Idempotency-Key")
	if len(key) > 200 {
		return core.NewError(core.CodeInvalidArgument, "Idempotency-Key must have at most 200 characters")
	}
	req.IdempotencyKey = key
	if req.PlanID == "" {
		// Requests without a JSON body take it as a query parameter.
		req.PlanID = r.URL.Query().Get("plan_id")
	}
	if info.audit != nil {
		info.audit.targets, info.audit.reason = req.Targets, req.Reason
		if req.Spec != nil {
			info.audit.targets = []core.UnitID{req.Spec.ID(s.d.Units.Node())}
		}
		if req.DryRun {
			info.audit.details = map[string]any{"dry_run": true}
		}
	}
	if !req.DryRun {
		if err := checkConfirm(confirm, req.Confirm); err != nil {
			return err
		}
	}
	job, err := s.d.Jobs.Submit(r.Context(), req)
	if job != nil && info.audit != nil {
		info.audit.jobID = job.ID
		if job.Decision != nil {
			info.audit.decision = job.Decision.Effect
		}
	}
	if err != nil {
		if job != nil {
			return core.AsError(err).WithDetail("job_id", job.ID)
		}
		return err
	}
	if req.DryRun && job.Plan != nil {
		job.Plan.ConfirmRequired = confirm
	}
	writeJSON(w, http.StatusAccepted, job)
	return nil
}

// --- jobs & records -----------------------------------------------------------

func (s *Server) unitFilter(r *http.Request) (core.UnitID, error) {
	raw := r.URL.Query().Get("unit")
	if raw == "" {
		return core.UnitID{}, nil
	}
	return core.ParseUnitID(raw)
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) error {
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	limit := p.Limit
	unit, err := s.unitFilter(r)
	if err != nil {
		return err
	}
	q := core.JobQuery{Unit: unit, Limit: limit}
	for _, st := range splitList(r.URL.Query().Get("state")) {
		q.States = append(q.States, core.JobState(st))
	}
	// A job is listed when the principal may read every unit it touched.
	jobVisible := s.jobVisible(r)
	// total: a COUNT for people; for others, the visible ones of all.
	var total int
	var all []*core.Job
	if s.seesAll(r) {
		if total, err = s.d.State.CountJobs(r.Context(), q); err != nil {
			return err
		}
	} else {
		every, err := s.d.Jobs.List(r.Context(), core.JobQuery{Unit: unit, States: q.States, Limit: maxScan})
		if err != nil {
			return err
		}
		for _, j := range every {
			if jobVisible(j) {
				all = append(all, j)
			}
		}
		total = len(all)
	}
	if p.ByOffset {
		items := []*core.Job{}
		if s.seesAll(r) {
			q.Offset = p.Offset
			if items, err = s.d.Jobs.List(r.Context(), q); err != nil {
				return err
			}
		} else {
			items = window(all, p.Offset, limit)
		}
		if items == nil {
			items = []*core.Job{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
		return nil
	}
	cur, err := decodeCursor(r)
	if err != nil {
		return err
	}
	if cur != "" {
		ts, id, ok := strings.Cut(cur, "|")
		t, perr := time.Parse(time.RFC3339Nano, ts)
		if !ok || perr != nil {
			return core.NewError(core.CodeInvalidArgument, "invalid cursor")
		}
		q.BeforeCreated, q.BeforeID = t, id
	}
	items, err := s.d.Jobs.List(r.Context(), q)
	if err != nil {
		return err
	}
	if items == nil {
		items = []*core.Job{}
	}
	kept := items[:0:0]
	for _, j := range items {
		if jobVisible(j) {
			kept = append(kept, j)
		}
	}
	resp := map[string]any{"items": kept, "total": total}
	if len(items) == limit {
		last := items[len(items)-1]
		resp["next_cursor"] = encodeCursor(last.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + last.ID)
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) error {
	j, err := s.d.Jobs.Get(r.Context(), r.PathValue("job_id"))
	if err != nil {
		return err
	}
	if !s.seesAll(r) && !s.jobVisible(r)(j) {
		// Outside the principal's resource scope: as if it did not exist
		// (SPEC-0013 B4).
		return core.Errorf(core.CodeNotFound, "job %q not found", j.ID)
	}
	writeJSON(w, http.StatusOK, j)
	return nil
}

func int64Cursor(r *http.Request) (int64, error) {
	cur, err := decodeCursor(r)
	if err != nil || cur == "" {
		return 0, err
	}
	n, err := strconv.ParseInt(cur, 10, 64)
	if err != nil || n <= 0 {
		return 0, core.NewError(core.CodeInvalidArgument, "invalid cursor")
	}
	return n, nil
}

func (s *Server) unitEvents(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	limit := p.Limit
	before, err := int64Cursor(r)
	if err != nil {
		return err
	}
	q := core.EventQuery{Unit: v.ID, Desc: true, BeforeID: uint64(before), Limit: limit, Offset: p.Offset}
	for _, t := range splitList(r.URL.Query().Get("type")) {
		q.Types = append(q.Types, core.EventType(t))
	}
	total, err := s.d.State.CountEvents(r.Context(), q)
	if err != nil {
		return err
	}
	items, err := s.d.State.ListEvents(r.Context(), q)
	if err != nil {
		return err
	}
	if items == nil {
		items = []core.Event{}
	}
	for i := range items {
		items[i] = s.redactEvent(items[i])
	}
	resp := map[string]any{"items": items, "total": total}
	if !p.ByOffset && len(items) == limit {
		resp["next_cursor"] = encodeCursor(strconv.FormatUint(items[len(items)-1].ID, 10))
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request) error {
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
	aq := core.AuditQuery{PrincipalID: r.URL.Query().Get("principal"), Unit: unit, JobID: r.URL.Query().Get("job_id"),
		Chain: r.URL.Query().Get("chain"), BeforeID: before, Limit: limit, Offset: p.Offset}
	total, err := s.d.State.CountAudit(r.Context(), aq)
	if err != nil {
		return err
	}
	items, err := s.d.State.ListAudit(r.Context(), aq)
	if err != nil {
		return err
	}
	if items == nil {
		items = []core.AuditEntry{}
	}
	// The display names of the chain members (users, agents), so pages
	// show "admin" rather than "user:u_6f14…".
	names := map[string]string{}
	views := make([]auditView, 0, len(items))
	for _, it := range items {
		v := auditView{AuditEntry: it, ChainNames: map[string]string{}}
		for _, link := range it.Principal.ChainList() {
			n, seen := names[link]
			if !seen {
				n = s.d.Auth.DisplayName(r.Context(), link)
				if n == "" && link == it.Principal.String() {
					n = it.Principal.Name
				}
				names[link] = n
			}
			if n != "" {
				v.ChainNames[link] = n
			}
		}
		views = append(views, v)
	}
	resp := map[string]any{"items": views, "total": total}
	if !p.ByOffset && len(items) == limit {
		resp["next_cursor"] = encodeCursor(strconv.FormatInt(items[len(items)-1].ID, 10))
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// auditView is an audit record with the names of its chain members.
type auditView struct {
	core.AuditEntry
	ChainNames map[string]string `json:"chain_names,omitempty"`
}

func (s *Server) listBoots(w http.ResponseWriter, r *http.Request) error {
	p, err := pageParams(r)
	if err != nil {
		return err
	}
	// One session per boot: few enough to page in memory.
	all, err := s.d.State.ListBoots(r.Context(), maxScan)
	if err != nil {
		return err
	}
	items, next, err := offsetPage(r, p, all)
	if err != nil {
		return err
	}
	items = append([]core.BootSession{}, items...)
	for i := range items {
		withProgress(&items[i])
	}
	resp := map[string]any{"items": items, "total": len(all)}
	if next != "" {
		resp["next_cursor"] = next
	}
	writeJSON(w, http.StatusOK, resp)
	return nil
}

// withProgress adds the live counts to an unsettled session.
func withProgress(b *core.BootSession) *core.BootSession {
	if b.SettledAt.IsZero() {
		p := core.BootProgress{Total: len(b.Units)}
		for _, u := range b.Units {
			if u.Outcome == "ready" {
				p.Ready++
			}
		}
		b.Progress = &p
	}
	return b
}

func (s *Server) getBoot(w http.ResponseWriter, r *http.Request) error {
	b, err := s.d.State.GetBoot(r.Context(), r.PathValue("boot_id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, withProgress(b))
	return nil
}

func (s *Server) simulateBoot(w http.ResponseWriter, r *http.Request) error {
	if !s.d.DevMode || s.d.Boot == nil {
		return core.NewError(core.CodeUnsupported, "simulated boots are only available on a development instance").
			WithHint("start the manager with `elysian serve --dev` (never on a production instance)")
	}
	b, err := s.d.Boot.Simulate(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, withProgress(&b))
	return nil
}

func (s *Server) unitStats(w http.ResponseWriter, r *http.Request) error {
	v, err := s.lookupUnit(r)
	if err != nil {
		return err
	}
	if !v.Capabilities.Has(core.CapStats) {
		return core.Errorf(core.CodeUnsupported, "unit %s does not report resource usage", v.ID)
	}
	raw := r.URL.Query().Get("range")
	rng, ok := stats.ParseRange(raw)
	if !ok {
		return core.Errorf(core.CodeInvalidArgument, "range must be one of 15m, 1h, 6h, 24h, 7d, 30d").WithDetail("range", raw)
	}
	if rng.Long() {
		// The stored minutes in buckets; the ETag changes when a bucket
		// closes, so a browser checking again gets 304 without a query.
		etag := fmt.Sprintf(`W/"%s-%s-%d"`, v.ID, rng, s.d.Clock.Now().Truncate(rng.Step()).Unix())
		if inm := r.Header.Get("If-None-Match"); inm != "" && etagMatch(inm, etag) {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "private, no-cache")
			w.WriteHeader(http.StatusNotModified)
			return nil
		}
		pts, _, err := s.d.Stats.LongSeries(r.Context(), v.ID, rng)
		if err != nil {
			return err
		}
		body, err := json.Marshal(map[string]any{"range": string(rng), "interval": durationLabel(rng.Step()), "samples": pts})
		if err != nil {
			return err
		}
		writeRevalidated(w, r, append(body, '\n'), etag)
		return nil
	}
	// Without a range the whole fine buffer is returned, as before.
	samples, step := s.d.Stats.Series(v.ID, rng, raw == "")
	out := map[string]any{"range": string(rng), "interval": durationLabel(step), "samples": samples}
	if raw != "" {
		if until := s.d.Stats.SeededUntil(v.ID, rng); !until.IsZero() {
			out["minutes_until"] = until.UTC().Format(time.RFC3339)
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) sparklines(w http.ResponseWriter, r *http.Request) error {
	units := map[string][]*float64{}
	see := s.visible(r)
	for id, vals := range s.d.Stats.Sparklines() {
		if v, ok := s.d.Units.Get(id); ok && v.Capabilities.Has(core.CapStats) && see(id) {
			units[id.String()] = vals
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window": stats.SparklineWindowName,
		"points": stats.SparklinePoints,
		"units":  units,
	})
	return nil
}

// durationLabel spells a granularity the way the API documents it: 10s, 1m,
// 10m, 1h.
func durationLabel(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	if d >= time.Minute && d%time.Minute == 0 {
		return strconv.Itoa(int(d/time.Minute)) + "m"
	}
	return d.String()
}
