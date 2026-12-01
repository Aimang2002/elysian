package api

import (
	"net/http"
	"time"

	"github.com/Aimang2002/operations/internal/auth"
	"github.com/Aimang2002/operations/internal/core"
)

// AI agents (SPEC-0007 3.3). Managing agents needs agents:manage (the
// forbidden zone: users only; the auth service checks again). Opening a
// session is open to an agent's long-lived credential and to users
// (delegation); the handler decides.

// agentView is an agent as the API returns it: with this hour's budget.
type agentView struct {
	core.Agent
	// UsedThisHour counts the changes charged to its statements in the
	// last hour; Usage is per statement.
	UsedThisHour int                   `json:"used_this_hour"`
	Usage        []core.StatementUsage `json:"usage,omitempty"`
}

func (s *Server) agentView(a core.Agent) agentView {
	v := agentView{Agent: a}
	if u, ok := s.d.Policy.(core.UsageReporter); ok {
		v.Usage = u.StatementUsage(core.Principal{Kind: core.PrincipalAgent, ID: a.ID, Name: a.Name, Statements: a.Statements})
		for _, x := range v.Usage {
			v.UsedThisHour += x.Used
		}
	}
	return v
}

type agentBody struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Template    string           `json:"template"`
	Statements  []core.Statement `json:"statements"`
	ExpiresIn   string           `json:"expires_in"`
}

func parseTTL(raw, field string) (time.Duration, error) {
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, core.Errorf(core.CodeInvalidArgument, "%s must be a positive duration like 720h", field)
	}
	return d, nil
}

type agentCreated struct {
	agentView
	// Credential secret (ops_agt_), shown only here.
	Secret string `json:"secret"`
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request) error {
	list, err := s.d.Auth.ListAgents(r.Context())
	if err != nil {
		return err
	}
	out := make([]agentView, 0, len(list))
	for _, a := range list {
		out = append(out, s.agentView(a))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out, "templates": agentTemplates()})
	return nil
}

func agentTemplates() []map[string]any {
	var out []map[string]any
	for _, n := range core.AgentTemplateNames {
		out = append(out, map[string]any{"name": n, "statements": core.AgentTemplateStatements(n)})
	}
	return out
}

func (s *Server) createAgent(w http.ResponseWriter, r *http.Request) error {
	var body agentBody
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	if body.Name == "session" {
		return core.NewError(core.CodeInvalidArgument, `"session" is reserved`)
	}
	ttl, err := parseTTL(body.ExpiresIn, "expires_in")
	if err != nil {
		return err
	}
	info := infoFrom(r.Context())
	a, secret, err := s.d.Auth.CreateAgent(r.Context(), auth.AgentRequest{Name: body.Name, Description: body.Description,
		Template: body.Template, Statements: body.Statements, ExpiresIn: ttl, Creator: info.principal})
	if err != nil {
		return err
	}
	info.audit.details = map[string]any{"agent_id": a.ID, "agent_name": a.Name, "template": a.Template, "statements": a.Statements,
		"credential_expires_at": a.Credential.ExpiresAt}
	writeJSON(w, http.StatusCreated, agentCreated{agentView: s.agentView(a), Secret: secret})
	return nil
}

func (s *Server) getAgent(w http.ResponseWriter, r *http.Request) error {
	a, err := s.d.Auth.GetAgent(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.agentView(*a))
	return nil
}

func (s *Server) updateAgent(w http.ResponseWriter, r *http.Request) error {
	var body agentBody
	if err := decodeJSON(r, &body, false); err != nil {
		return err
	}
	name := r.PathValue("name")
	if body.Name != "" && body.Name != name {
		return core.NewError(core.CodeInvalidArgument, "an agent cannot be renamed")
	}
	info := infoFrom(r.Context())
	a, err := s.d.Auth.UpdateAgent(r.Context(), name, auth.AgentRequest{Description: body.Description, Template: body.Template,
		Statements: body.Statements, Creator: info.principal})
	if err != nil {
		return err
	}
	info.audit.details = map[string]any{"agent_id": a.ID, "agent_name": a.Name, "template": a.Template, "statements": a.Statements}
	writeJSON(w, http.StatusOK, s.agentView(a))
	return nil
}

func (s *Server) deleteAgent(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	infoFrom(r.Context()).audit.details = map[string]any{"agent_name": name}
	if err := s.d.Auth.DeleteAgent(r.Context(), name); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) rotateAgentCredential(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		ExpiresIn string `json:"expires_in"`
	}
	if err := decodeJSON(r, &body, true); err != nil {
		return err
	}
	ttl, err := parseTTL(body.ExpiresIn, "expires_in")
	if err != nil {
		return err
	}
	name := r.PathValue("name")
	a, secret, err := s.d.Auth.RotateAgentCredential(r.Context(), name, ttl)
	if err != nil {
		return err
	}
	infoFrom(r.Context()).audit.details = map[string]any{"agent_name": name, "credential_expires_at": a.Credential.ExpiresAt}
	writeJSON(w, http.StatusCreated, agentCreated{agentView: s.agentView(a), Secret: secret})
	return nil
}

func (s *Server) revokeAgentCredential(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	infoFrom(r.Context()).audit.details = map[string]any{"agent_name": name}
	if err := s.d.Auth.RevokeAgentCredential(r.Context(), name); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type sessionCreated struct {
	Secret    string         `json:"secret"`
	ID        string         `json:"id"`
	Agent     string         `json:"agent"`
	ExpiresAt time.Time      `json:"expires_at"`
	Principal core.Principal `json:"principal"`
}

// createAgentSession is POST /agents/session.
func (s *Server) createAgentSession(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		Agent      string           `json:"agent"`
		TTL        string           `json:"ttl"`
		Statements []core.Statement `json:"statements"`
	}
	if err := decodeJSON(r, &body, true); err != nil {
		return err
	}
	ttl, err := parseTTL(body.TTL, "ttl")
	if err != nil {
		return err
	}
	info := infoFrom(r.Context())
	res, err := s.d.Auth.CreateSession(r.Context(), info.principal, auth.SessionRequest{Agent: body.Agent, TTL: ttl, Statements: body.Statements})
	if err != nil {
		return err
	}
	if info.audit != nil {
		info.audit.details = map[string]any{"session_id": res.Session.ID, "agent_name": res.Agent.Name, "chain": res.Principal.Chain,
			"expires_at": res.Session.ExpiresAt, "narrowed": len(body.Statements) > 0}
	}
	writeJSON(w, http.StatusCreated, sessionCreated{Secret: res.Secret, ID: res.Session.ID, Agent: res.Agent.Name,
		ExpiresAt: res.Session.ExpiresAt, Principal: res.Principal})
	return nil
}
