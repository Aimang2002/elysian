package auth

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// AI agents and their credentials (SPEC-0007 3.3, ADR-0016): an agent's
// long-lived ops_agt_ credential only opens sessions; ops_ses_ sessions
// call the API. Every use is checked against the store (no cache), so a
// revoked credential or a deleted agent stops its sessions at once.

var agentNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// AgentRequest creates or changes an agent.
type AgentRequest struct {
	Name        string
	Description string
	// Template (ai_ops, ai_observer, custom) and Statements: without
	// statements the template's are used.
	Template   string
	Statements []core.Statement
	// ExpiresIn is the credential's lifetime (0: 90 days; at most a year).
	ExpiresIn time.Duration
	// Creator is the user doing it (agents:manage is for users only).
	Creator core.Principal
}

func agentGrant(req AgentRequest) ([]core.Statement, string, error) {
	switch {
	case len(req.Statements) > 0:
		tmpl := req.Template
		if tmpl == "" {
			tmpl = core.TemplateCustom
		}
		return req.Statements, tmpl, nil
	case req.Template != "" && req.Template != core.TemplateCustom:
		st := core.AgentTemplateStatements(req.Template)
		if st == nil {
			return nil, "", core.Errorf(core.CodeInvalidArgument, "unknown agent template %q (ai_ops, ai_observer, custom)", req.Template)
		}
		return st, req.Template, nil
	}
	return nil, "", core.NewError(core.CodeInvalidArgument, "an agent needs a template or statements")
}

func (s *Service) checkAgentGrant(creator core.Principal, stmts []core.Statement) error {
	if creator.Kind != core.PrincipalUser {
		// Fixed in code: no token or agent manages agents, itself included.
		return core.NewError(core.CodeForbiddenZone, "only a user can create or change agents").WithDetail("reason_code", core.ReasonForbiddenZone)
	}
	for i, st := range stmts {
		if err := st.Validate(); err != nil {
			return core.AsError(err).WithDetail("statement", i)
		}
	}
	return withinCreator(creator, stmts)
}

func credentialTTL(d time.Duration) (time.Duration, error) {
	switch {
	case d < 0:
		return 0, core.NewError(core.CodeInvalidArgument, "expiry must be positive")
	case d == 0:
		return core.DefaultAgentCredentialTTL, nil
	case d > core.MaxAgentCredentialTTL:
		return 0, core.NewError(core.CodeInvalidArgument, "an agent credential lives at most one year (8760h)")
	}
	return d, nil
}

// CreateAgent creates an agent and its first long-lived credential; the
// secret is returned only here.
func (s *Service) CreateAgent(ctx context.Context, req AgentRequest) (core.Agent, string, error) {
	name := strings.TrimSpace(req.Name)
	if !agentNameRe.MatchString(name) {
		return core.Agent{}, "", core.NewError(core.CodeInvalidArgument, "agent name: lowercase letters, digits and -, at most 63 characters")
	}
	if len(req.Description) > 500 {
		return core.Agent{}, "", core.NewError(core.CodeInvalidArgument, "description must have at most 500 characters")
	}
	stmts, tmpl, err := agentGrant(req)
	if err != nil {
		return core.Agent{}, "", err
	}
	if err := s.checkAgentGrant(req.Creator, stmts); err != nil {
		return core.Agent{}, "", err
	}
	ttl, err := credentialTTL(req.ExpiresIn)
	if err != nil {
		return core.Agent{}, "", err
	}
	now := s.opts.Clock.Now()
	a := core.Agent{ID: randomID("a_"), Name: name, Description: req.Description, Template: tmpl, Statements: stmts,
		CreatedBy: req.Creator.String(), CreatedAt: now}
	if err := s.opts.Store.CreateAgent(ctx, a); err != nil {
		return core.Agent{}, "", err
	}
	cred, secret, err := s.issueCredential(ctx, a.ID, ttl)
	if err != nil {
		return core.Agent{}, "", err
	}
	a.Credential = &cred
	return a, secret, nil
}

func (s *Service) issueCredential(ctx context.Context, agentID string, ttl time.Duration) (core.AgentCredential, string, error) {
	secret, err := newSecret(AgentPrefix)
	if err != nil {
		return core.AgentCredential{}, "", err
	}
	now := s.opts.Clock.Now()
	c := core.AgentCredential{ID: randomID("ac_"), AgentID: agentID, SecretHash: HashSecret(secret), CreatedAt: now, ExpiresAt: now.Add(ttl)}
	if err := s.opts.Store.CreateAgentCredential(ctx, c); err != nil {
		return core.AgentCredential{}, "", err
	}
	return c, secret, nil
}

// UpdateAgent changes an agent's description and grant. Sessions follow
// at once: their permissions are read from the agent on every request.
func (s *Service) UpdateAgent(ctx context.Context, name string, req AgentRequest) (core.Agent, error) {
	a, err := s.opts.Store.GetAgentByName(ctx, name)
	if err != nil {
		return core.Agent{}, err
	}
	stmts, tmpl, err := agentGrant(req)
	if err != nil {
		return core.Agent{}, err
	}
	if err := s.checkAgentGrant(req.Creator, stmts); err != nil {
		return core.Agent{}, err
	}
	if len(req.Description) > 500 {
		return core.Agent{}, core.NewError(core.CodeInvalidArgument, "description must have at most 500 characters")
	}
	a.Description, a.Template, a.Statements, a.UpdatedAt = req.Description, tmpl, stmts, s.opts.Clock.Now()
	if err := s.opts.Store.UpdateAgent(ctx, *a); err != nil {
		return core.Agent{}, err
	}
	return *a, nil
}

// ListAgents lists the agents.
func (s *Service) ListAgents(ctx context.Context) ([]core.Agent, error) {
	return s.opts.Store.ListAgents(ctx)
}

// GetAgent returns an agent by name.
func (s *Service) GetAgent(ctx context.Context, name string) (*core.Agent, error) {
	return s.opts.Store.GetAgentByName(ctx, name)
}

// DeleteAgent deletes an agent: its credentials and every session end.
func (s *Service) DeleteAgent(ctx context.Context, name string) error {
	a, err := s.opts.Store.GetAgentByName(ctx, name)
	if err != nil {
		return err
	}
	return s.opts.Store.DeleteAgent(ctx, a.ID, s.opts.Clock.Now())
}

// RotateAgentCredential revokes the agent's credentials (and the sessions
// they opened) and issues a new one; the secret is returned only here.
func (s *Service) RotateAgentCredential(ctx context.Context, name string, expiresIn time.Duration) (core.Agent, string, error) {
	a, err := s.opts.Store.GetAgentByName(ctx, name)
	if err != nil {
		return core.Agent{}, "", err
	}
	ttl, err := credentialTTL(expiresIn)
	if err != nil {
		return core.Agent{}, "", err
	}
	if err := s.opts.Store.RevokeAgentCredentials(ctx, a.ID, s.opts.Clock.Now()); err != nil {
		return core.Agent{}, "", err
	}
	c, secret, err := s.issueCredential(ctx, a.ID, ttl)
	if err != nil {
		return core.Agent{}, "", err
	}
	a.Credential = &c
	return *a, secret, nil
}

// RevokeAgentCredential revokes the agent's credentials and the sessions
// they opened (delegated sessions of the local socket stay).
func (s *Service) RevokeAgentCredential(ctx context.Context, name string) error {
	a, err := s.opts.Store.GetAgentByName(ctx, name)
	if err != nil {
		return err
	}
	return s.opts.Store.RevokeAgentCredentials(ctx, a.ID, s.opts.Clock.Now())
}

// SessionRequest opens an agent session.
type SessionRequest struct {
	// Agent names the agent of a delegated session (caller: a user).
	Agent string
	// TTL is the session's lifetime (0: 1h, at most 8h and never past the
	// credential's expiry).
	TTL time.Duration
	// Statements narrow the session (intersection); empty: the agent's.
	Statements []core.Statement
}

// SessionResult is an opened session; Secret is shown only here.
type SessionResult struct {
	Session   core.AgentSession
	Agent     core.Agent
	Principal core.Principal
	Secret    string
}

// CreateSession opens a session for caller: with an agent's long-lived
// credential, a session of that agent (chain agent → session); as a user,
// a delegated session of the named agent (chain user → agent → session),
// whose permissions are the intersection of the user's and the agent's.
// Anything else is refused.
func (s *Service) CreateSession(ctx context.Context, caller core.Principal, req SessionRequest) (SessionResult, error) {
	ttl := req.TTL
	switch {
	case ttl < 0:
		return SessionResult{}, core.NewError(core.CodeInvalidArgument, "ttl must be positive")
	case ttl == 0:
		ttl = core.DefaultAgentSessionTTL
	case ttl > core.MaxAgentSessionTTL:
		return SessionResult{}, core.NewError(core.CodeInvalidArgument, "a session lives at most 8h")
	}
	for i, st := range req.Statements {
		if err := st.Validate(); err != nil {
			return SessionResult{}, core.AsError(err).WithDetail("statement", i)
		}
	}
	now := s.opts.Clock.Now()
	x := core.AgentSession{ID: randomID("s_"), Statements: req.Statements, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	var agent *core.Agent
	var err error
	switch {
	case caller.Kind == core.PrincipalAgent && caller.Credential == core.CredentialAgent:
		if req.Agent != "" && req.Agent != caller.Name {
			return SessionResult{}, core.NewError(core.CodeForbidden, "a credential opens sessions of its own agent only")
		}
		agent, err = s.opts.Store.GetAgent(ctx, caller.ID)
		if err != nil {
			return SessionResult{}, errBadToken
		}
		x.CredentialID = caller.TokenID
		if exp := agent.Credential; exp != nil && exp.ID == caller.TokenID && x.ExpiresAt.After(exp.ExpiresAt) {
			x.ExpiresAt = exp.ExpiresAt
		}
	case caller.Kind == core.PrincipalUser:
		if req.Agent == "" {
			return SessionResult{}, core.NewError(core.CodeInvalidArgument, "name the agent to delegate to")
		}
		agent, err = s.opts.Store.GetAgentByName(ctx, req.Agent)
		if err != nil {
			return SessionResult{}, err
		}
		x.DelegatorID = caller.ID
	default:
		return SessionResult{}, core.NewError(core.CodeForbidden, "only an agent credential or a user can open an agent session").
			WithHint("send the agent's ops_agt_ credential, or delegate from the local socket")
	}
	x.AgentID = agent.ID
	secret, err := newSecret(SessionPrefix)
	if err != nil {
		return SessionResult{}, err
	}
	x.SecretHash = HashSecret(secret)
	if err := s.opts.Store.CreateAgentSession(ctx, x); err != nil {
		return SessionResult{}, err
	}
	p, err := s.sessionPrincipal(ctx, &x)
	if err != nil {
		return SessionResult{}, err
	}
	return SessionResult{Session: x, Agent: *agent, Principal: p, Secret: secret}, nil
}

// DisplayName is the name of a principal chain member ("user:u_1",
// "agent:a_1") for display; "" when it is unknown (or a session).
func (s *Service) DisplayName(ctx context.Context, link string) string {
	kind, id, ok := strings.Cut(link, ":")
	if !ok {
		return ""
	}
	switch core.PrincipalKind(kind) {
	case core.PrincipalUser:
		if u, err := s.opts.Store.GetUser(ctx, id); err == nil {
			return u.Username
		}
	case core.PrincipalAgent:
		if a, err := s.opts.Store.GetAgent(ctx, id); err == nil {
			return a.Name
		}
	}
	return ""
}

func (s *Service) authenticateAgentCredential(ctx context.Context, secret, ip string) (core.Principal, error) {
	if !validSecret(AgentPrefix, secret) {
		return core.Principal{}, errBadToken
	}
	h := HashSecret(secret)
	c, err := s.opts.Store.GetAgentCredentialByHash(ctx, h)
	if err != nil {
		return core.Principal{}, errBadToken
	}
	now := s.opts.Clock.Now()
	if !equalHash(h, c.SecretHash) || !c.RevokedAt.IsZero() || !now.Before(c.ExpiresAt) {
		return core.Principal{}, errBadToken
	}
	a, err := s.opts.Store.GetAgent(ctx, c.AgentID)
	if err != nil {
		return core.Principal{}, errBadToken
	}
	if now.Sub(c.LastUsedAt) > time.Minute || c.LastUsedIP != ip {
		_ = s.opts.Store.TouchAgentCredential(ctx, c.ID, now, ip)
	}
	// It holds no statements: it can only open a session.
	return core.Principal{Kind: core.PrincipalAgent, ID: a.ID, Name: a.Name, TokenID: c.ID, Credential: core.CredentialAgent,
		Chain: []string{"agent:" + a.ID}}, nil
}

func (s *Service) authenticateAgentSession(ctx context.Context, secret string) (core.Principal, error) {
	if !validSecret(SessionPrefix, secret) {
		return core.Principal{}, errBadToken
	}
	h := HashSecret(secret)
	x, err := s.opts.Store.GetAgentSessionByHash(ctx, h)
	if err != nil || !equalHash(h, x.SecretHash) {
		return core.Principal{}, errBadToken
	}
	p, err := s.sessionPrincipal(ctx, x)
	if err != nil {
		return core.Principal{}, err
	}
	now := s.opts.Clock.Now()
	if now.Sub(x.LastUsedAt) > time.Minute {
		_ = s.opts.Store.TouchAgentSession(ctx, x.ID, now)
	}
	return p, nil
}

// sessionPrincipal checks a session (not revoked or expired, its agent
// still there, its credential still valid, its delegating user still
// there) and builds its principal: kind agent whatever the chain, the
// agent's statements, bounded by the delegating user's and by the
// session's own narrowing.
func (s *Service) sessionPrincipal(ctx context.Context, x *core.AgentSession) (core.Principal, error) {
	if !s.opts.Clock.Now().Before(x.ExpiresAt) {
		return core.Principal{}, errBadToken
	}
	return s.sessionGrant(ctx, x)
}

// sessionGrant is sessionPrincipal without the session's own expiry:
// approving a ticket judges the session's requester as it is now
// (Current), and the ticket outlives the session.
func (s *Service) sessionGrant(ctx context.Context, x *core.AgentSession) (core.Principal, error) {
	now := s.opts.Clock.Now()
	if !x.RevokedAt.IsZero() {
		return core.Principal{}, errBadToken
	}
	a, err := s.opts.Store.GetAgent(ctx, x.AgentID)
	if err != nil {
		return core.Principal{}, errBadToken
	}
	p := core.Principal{Kind: core.PrincipalAgent, ID: a.ID, Name: a.Name, TokenID: x.ID, Credential: core.CredentialSession,
		Statements: a.Statements, Template: a.Template}
	agentLink, sessLink := "agent:"+a.ID, "session:"+x.ID
	switch {
	case x.CredentialID != "":
		// The credential must still be valid (revocation cascades).
		if a.Credential == nil || a.Credential.ID != x.CredentialID || !now.Before(a.Credential.ExpiresAt) {
			return core.Principal{}, errBadToken
		}
		p.Chain = []string{agentLink, sessLink}
	case x.DelegatorID != "":
		u, err := s.opts.Store.GetUser(ctx, x.DelegatorID)
		if err != nil || u.Disabled {
			return core.Principal{}, errBadToken
		}
		up := UserPrincipal(u)
		p.Chain = []string{up.String(), agentLink, sessLink}
		p.Bounds = append(p.Bounds, core.Bound{Label: up.String(), Statements: up.EffectiveStatements()})
	default:
		return core.Principal{}, errBadToken
	}
	if len(x.Statements) > 0 {
		p.Bounds = append(p.Bounds, core.Bound{Label: "session", Statements: x.Statements})
	}
	return p, nil
}

// Current implements core.PrincipalResolver (SPEC-0014 2.2): p rebuilt
// from what is stored now. A user must exist and be enabled; a token must
// be neither revoked nor expired; an agent session must not be revoked,
// its agent must exist, a credential's session needs that credential to
// be the agent's current valid one, and a delegated session needs its
// user (sessionGrant). The session's own expiry does not count.
func (s *Service) Current(ctx context.Context, p core.Principal) (core.Principal, error) {
	gone := func(why string) (core.Principal, error) {
		return core.Principal{}, core.Errorf(core.CodeNotFound, "%s %s", p, why)
	}
	var cur core.Principal
	switch {
	case p.Kind == core.PrincipalSystem:
		return p, nil
	case p.Kind == core.PrincipalUser:
		u, err := s.opts.Store.GetUser(ctx, p.ID)
		switch {
		case core.IsCode(err, core.CodeNotFound):
			return gone("no longer exists")
		case err != nil:
			return core.Principal{}, err
		case u.Disabled:
			return gone("is disabled")
		}
		cur = UserPrincipal(u)
	case p.Kind == core.PrincipalAgent && p.Credential == core.CredentialSession:
		x, err := s.opts.Store.GetAgentSession(ctx, p.TokenID)
		switch {
		case core.IsCode(err, core.CodeNotFound):
			return gone("no longer exists")
		case err != nil:
			return core.Principal{}, err
		}
		if cur, err = s.sessionGrant(ctx, x); err != nil {
			return gone("was deleted, or its credential or session was revoked")
		}
	case p.Kind == core.PrincipalToken || (p.Kind == core.PrincipalAgent && p.Credential == ""):
		t, err := s.opts.Store.GetToken(ctx, p.TokenID)
		switch {
		case core.IsCode(err, core.CodeNotFound):
			return gone("no longer exists")
		case err != nil:
			return core.Principal{}, err
		case !t.RevokedAt.IsZero() || (!t.ExpiresAt.IsZero() && !s.opts.Clock.Now().Before(t.ExpiresAt)):
			return gone("is revoked or expired")
		}
		cur = TokenPrincipal(t)
	default:
		// An agent's long-lived credential only opens sessions.
		return gone("cannot ask for changes")
	}
	if cur.Kind != p.Kind || cur.ID != p.ID {
		return gone("is no longer the same principal")
	}
	cur.Channel = p.Channel
	return cur, nil
}
