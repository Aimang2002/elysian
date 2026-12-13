// Package api is the HTTP layer: the REST API under /api/v1 described by
// api/openapi.yaml, SSE streams, and the embedded frontend. It contains no
// business logic: every change is submitted to the job engine, which runs
// it through the policy layer.
package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Aimang2002/elysian/internal/alert"
	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
	"github.com/Aimang2002/elysian/internal/discovery"
	"github.com/Aimang2002/elysian/internal/events"
	"github.com/Aimang2002/elysian/internal/host"
	"github.com/Aimang2002/elysian/internal/httpgzip"
	"github.com/Aimang2002/elysian/internal/jobs"
	"github.com/Aimang2002/elysian/internal/policy"
	"github.com/Aimang2002/elysian/internal/redact"
	"github.com/Aimang2002/elysian/internal/registry"
	"github.com/Aimang2002/elysian/internal/stats"
)

// Prefix is the API path prefix.
const Prefix = "/api/v1"

// SpecStore is what the API needs from the spec store.
type SpecStore interface {
	core.SpecStore
}

// Deps are the server's dependencies, wired by internal/app.
type Deps struct {
	Config    config.Config
	Clock     core.Clock
	Logger    *slog.Logger
	Version   string
	Units     *registry.Units
	Jobs      *jobs.Engine
	Specs     SpecStore
	Groups    core.GroupStore
	State     core.StateStore
	Bus       *events.Bus
	Providers *core.Registry[core.Provider]
	// Probes supplies the probe types and fields for the unit schema.
	Probes *core.Registry[core.ProbeFactory]
	Policy core.Policy
	Auth   *auth.Service
	Stats  *stats.Sampler
	// Discovery is the inbox of unmanaged objects.
	Discovery *discovery.Service
	// Ready is closed when the unit table is loaded; until then API
	// requests get 503.
	Ready <-chan struct{}
	// Static serves the frontend for non-API paths (nil: 404).
	Static http.Handler
	// Boot simulates boots on dev instances.
	Boot BootSimulator
	// DevMode is set only by `elysian serve --dev`.
	DevMode bool
	// Storage is the data disk's guard (SPEC-0013 A5; nil: always ok):
	// at the critical level successful dry runs are not audited.
	Storage core.StorageGuard
	// AccessPathLevel is policy.access_path (ADR-0013, SPEC-0005 A4).
	AccessPathLevel core.AccessPathLevel
	// Alerts is the alerting subsystem (SPEC-0006); nil disables its routes.
	Alerts *alert.Manager
	// Automation is the global automation switch (SPEC-0007 3.1).
	Automation *policy.Switch
	// Redactor cleans logs, event details and diagnoses (SPEC-0007 3.4);
	// nil leaves them as they are.
	Redactor *redact.Redactor
	// Host is the host resource sampler (SPEC-0008); nil answers its
	// routes with unavailable.
	Host *host.Service
}

// BootSimulator starts a simulated boot (dev instances only).
type BootSimulator interface {
	Simulate(ctx context.Context) (core.BootSession, error)
}

// Server is the HTTP API.
type Server struct {
	d              Deps
	log            *slog.Logger
	trustedProxies []netip.Prefix
	limiter        *rateLimiter
	routes         []*route
	handler        http.Handler
	heartbeat      time.Duration
	// unauth holds a slot per request without valid credentials in
	// progress (SPEC-0013 A2); unauthRefused counts the refusals.
	unauth        chan struct{}
	unauthRefused atomic.Int64
	// unauthPer counts them per client address (at most unauthPerLimit
	// each); unauthRefusedAddr counts those refusals.
	unauthMu          sync.Mutex
	unauthPer         map[string]int
	unauthPerLimit    int
	unauthRefusedAddr atomic.Int64
	// streams bounds the open event streams and log follows (A3).
	streams *streamSlots
	// allowlist is http.allowlist (SPEC-0013 C5; empty: off);
	// allowRefused counts its refusals, allowSample keeps a few of the
	// refused addresses for the summary line.
	allowlist    []netip.Prefix
	allowRefused atomic.Int64
	allowMu      sync.Mutex
	allowSample  []string
	// https: browsers reach the panel over HTTPS only, through its own
	// TLS or a TLS proxy (http.secure_cookies): cookies are Secure and
	// responses carry HSTS (SPEC-0013 C1).
	https bool
}

type handlerFunc func(w http.ResponseWriter, r *http.Request) error

type route struct {
	method string
	path   string // relative to Prefix
	action string // policy action and audit action
	// perm is the permission the route needs (x-ops-permission).
	perm     core.Permission
	risk     core.Risk
	public   bool
	mutating bool
	// job: the route submits a job, which the engine decides again with
	// the expanded targets; the route check is then only a gate.
	job bool
	// maxBody is the route's own request body limit (0: only the
	// server's http.max_body_bytes). A larger body is refused with 413
	// before the audit stage, so it leaves no record.
	maxBody int64
	// gzip: compress the response (SPEC-0020). Only for large numeric
	// series that carry no secrets.
	gzip bool
	h    handlerFunc
}

// loginBodyLimit is the body limit of POST /auth/login (SPEC-0012 3.2): a
// username and a password never need more, and the endpoint is open to
// anyone.
const loginBodyLimit = 8 << 10

// RouteInfo describes a route (for the OpenAPI consistency test).
type RouteInfo struct {
	Method     string
	Path       string
	Risk       string
	Permission string
}

// New builds the server.
func New(d Deps) (*Server, error) {
	if d.Logger == nil {
		d.Logger = slog.New(slog.DiscardHandler)
	}
	tp, err := d.Config.TrustedProxyPrefixes()
	if err != nil {
		return nil, err
	}
	allow, err := d.Config.AllowlistPrefixes()
	if err != nil {
		return nil, err
	}
	lim := d.Config.HTTP.Limits
	s := &Server{d: d, log: d.Logger.With("component", "api"), trustedProxies: tp,
		limiter: newRateLimiter(d.Config.HTTP.RateLimit, d.Config.HTTP.RateBurst, d.Clock), heartbeat: d.Config.HTTP.Heartbeat.D(),
		unauth: make(chan struct{}, max(1, lim.Unauthenticated)), unauthPer: map[string]int{},
		unauthPerLimit: max(1, lim.UnauthenticatedPerAddress), streams: newStreamSlots(lim.StreamsPerPrincipal, lim.StreamsTotal),
		https: d.Config.TLS.Enabled() || d.Config.HTTP.SecureCookies, allowlist: allow}
	s.logAllowlist()
	s.routes = s.routeTable()
	actions := core.AllActions()
	for _, rt := range s.routes {
		rt.job = rt.action == "unit.batch" || slices.Contains(actions, core.Action(rt.action))
	}
	s.handler = s.build()
	return s, nil
}

// Routes lists the API routes.
func (s *Server) Routes() []RouteInfo {
	out := make([]RouteInfo, 0, len(s.routes))
	for _, rt := range s.routes {
		out = append(out, RouteInfo{Method: rt.method, Path: rt.path, Risk: rt.risk.String(), Permission: string(rt.perm)})
	}
	return out
}

// Handler returns the root handler (TCP).
func (s *Server) Handler() http.Handler { return s.handler }

type peerKey struct{}
type localKey struct{}

// WithPeerUID records the uid of the process at the other end of a unix
// socket connection (SO_PEERCRED), set by the local listener's
// ConnContext. Only that listener calls it.
func WithPeerUID(ctx context.Context, uid int) context.Context {
	return context.WithValue(ctx, peerKey{}, uid)
}

// LocalHandler serves the local channel ($ELYSIAN_HOME/run/elysian.sock): a
// connection from a process of the manager's own uid is the local admin
// (channel local), anything else is refused. TCP requests never pass
// through here, whatever their address or headers. Requests still go
// through the policy layer and the audit.
func (s *Server) LocalHandler(managerUID int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := r.Context().Value(peerKey{}).(int)
		if !ok || uid != managerUID {
			s.log.Warn("local socket: refused a process of another user", "uid", uid, "known", ok)
			s.writeError(w, r, core.NewError(core.CodeForbidden, "the local socket only accepts the manager's own user"))
			return
		}
		s.handler.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), localKey{}, true)))
	})
}

func isLocal(r *http.Request) bool {
	v, _ := r.Context().Value(localKey{}).(bool)
	return v
}

const unitPath = "/units/{node}/{provider}/{name}"

func (s *Server) routeTable() []*route {
	r0, r1, r2, r3, rf := core.RiskR0, core.RiskR1, core.RiskR2, core.RiskR3, core.RiskForbidden
	pNone := core.PermNone
	return []*route{
		{method: "GET", path: "/healthz", action: "system.healthz", perm: pNone, risk: r0, public: true, h: s.healthz},
		{method: "POST", path: "/auth/login", action: "auth.login", perm: pNone, risk: r0, public: true, mutating: true, maxBody: loginBodyLimit, h: s.login},
		{method: "POST", path: "/auth/logout", action: "auth.logout", perm: pNone, risk: r0, mutating: true, h: s.logout},
		{method: "GET", path: "/auth/me", action: "auth.me", perm: pNone, risk: r0, h: s.me},
		{method: "POST", path: "/auth/password", action: "auth.password", perm: pNone, risk: r0, mutating: true, h: s.changePassword},
		{method: "GET", path: "/tokens", action: "tokens.list", perm: core.PermTokensManage, risk: rf, h: s.listTokens},
		{method: "POST", path: "/tokens", action: "tokens.create", perm: core.PermTokensManage, risk: rf, mutating: true, h: s.createToken},
		{method: "DELETE", path: "/tokens/{token_id}", action: "tokens.revoke", perm: core.PermTokensManage, risk: rf, mutating: true, h: s.revokeToken},
		{method: "GET", path: "/overview", action: "overview.get", perm: core.PermUnitsRead, risk: r0, h: s.overview},
		{method: "GET", path: "/units", action: "units.list", perm: core.PermUnitsRead, risk: r0, h: s.listUnits},
		{method: "POST", path: "/units", action: string(core.ActionApply), perm: core.PermUnitsEdit, risk: r3, mutating: true, h: s.createUnit},
		{method: "GET", path: unitPath, action: "units.get", perm: core.PermUnitsRead, risk: r0, h: s.getUnit},
		{method: "PUT", path: unitPath, action: string(core.ActionApply), perm: core.PermUnitsEdit, risk: r3, mutating: true, h: s.updateUnit},
		{method: "DELETE", path: unitPath, action: string(core.ActionDelete), perm: core.PermUnitsDelete, risk: r3, mutating: true, h: s.deleteUnit},
		{method: "POST", path: unitPath + "/actions/start", action: string(core.ActionStart), perm: core.ActionPermission(core.ActionStart), risk: r1, mutating: true, h: s.unitAction(core.ActionStart)},
		{method: "POST", path: unitPath + "/actions/stop", action: string(core.ActionStop), perm: core.ActionPermission(core.ActionStop), risk: r2, mutating: true, h: s.unitAction(core.ActionStop)},
		{method: "POST", path: unitPath + "/actions/restart", action: string(core.ActionRestart), perm: core.ActionPermission(core.ActionRestart), risk: r1, mutating: true, h: s.unitAction(core.ActionRestart)},
		{method: "POST", path: unitPath + "/actions/enable", action: string(core.ActionEnable), perm: core.ActionPermission(core.ActionEnable), risk: r2, mutating: true, h: s.unitAction(core.ActionEnable)},
		{method: "POST", path: unitPath + "/actions/disable", action: string(core.ActionDisable), perm: core.ActionPermission(core.ActionDisable), risk: r2, mutating: true, h: s.unitAction(core.ActionDisable)},
		{method: "POST", path: unitPath + "/actions/boot-push", action: string(core.ActionBootPush), perm: core.ActionPermission(core.ActionBootPush), risk: r2, mutating: true, h: s.unitAction(core.ActionBootPush)},
		{method: "POST", path: unitPath + "/actions/boot-pull", action: string(core.ActionBootPull), perm: core.ActionPermission(core.ActionBootPull), risk: r2, mutating: true, h: s.unitAction(core.ActionBootPull)},
		{method: "GET", path: "/schemas/unit", action: "schemas.unit", perm: core.PermUnitsRead, risk: r0, h: s.unitSchema},
		{method: "GET", path: "/audit/jobs", action: "audit.jobs", perm: core.PermAuditRead, risk: r0, h: s.listAuditByJob},
		{method: "POST", path: "/actions/batch", action: "unit.batch", perm: core.PermUnitsControl, risk: r2, mutating: true, h: s.batch},
		{method: "GET", path: unitPath + "/logs", action: "units.logs", perm: core.PermLogsRead, risk: r0, h: s.unitLogs},
		{method: "GET", path: unitPath + "/events", action: "units.events", perm: core.PermUnitsRead, risk: r0, h: s.unitEvents},
		{method: "GET", path: unitPath + "/stats", action: "units.stats", perm: core.PermUnitsRead, risk: r0, gzip: true, h: s.unitStats},
		{method: "GET", path: "/stats/sparklines", action: "stats.sparklines", perm: core.PermUnitsRead, risk: r0, gzip: true, h: s.sparklines},
		{method: "GET", path: "/events/stream", action: "events.stream", perm: core.PermUnitsRead, risk: r0, h: s.streamEvents},
		{method: "GET", path: "/jobs", action: "jobs.list", perm: core.PermJobsRead, risk: r0, h: s.listJobs},
		{method: "GET", path: "/jobs/{job_id}", action: "jobs.get", perm: core.PermJobsRead, risk: r0, h: s.getJob},
		{method: "GET", path: "/groups", action: "groups.list", perm: core.PermUnitsRead, risk: r0, h: s.listGroups},
		{method: "PUT", path: "/groups/{name}", action: "groups.put", perm: core.PermGroupsWrite, risk: r2, mutating: true, h: s.putGroup},
		{method: "DELETE", path: "/groups/{name}", action: "groups.delete", perm: core.PermGroupsWrite, risk: r2, mutating: true, h: s.deleteGroup},
		{method: "GET", path: "/providers", action: "providers.list", perm: core.PermUnitsRead, risk: r0, h: s.listProviders},
		{method: "GET", path: "/nodes", action: "nodes.list", perm: core.PermUnitsRead, risk: r0, h: s.listNodes},
		{method: "GET", path: "/boots", action: "boots.list", perm: core.PermBootsRead, risk: r0, h: s.listBoots},
		{method: "GET", path: "/boots/{boot_id}", action: "boots.get", perm: core.PermBootsRead, risk: r0, h: s.getBoot},
		{method: "POST", path: "/dev/simulate-boot", action: "dev.simulate_boot", perm: core.PermUnitsEdit, risk: r3, mutating: true, h: s.simulateBoot},
		{method: "GET", path: "/audit", action: "audit.list", perm: core.PermAuditRead, risk: r0, h: s.listAudit},
		{method: "GET", path: "/discovered", action: "discovered.list", perm: core.PermUnitsRead, risk: r0, h: s.listDiscovered},
		{method: "POST", path: "/discovered/{provider}/{name}/adopt", action: "discovered.adopt", perm: core.ActionPermission(core.ActionAdopt), risk: r3, mutating: true, h: s.adoptOne},
		{method: "POST", path: "/discovered/{provider}/{name}/ignore", action: string(core.ActionIgnore), perm: core.ActionPermission(core.ActionIgnore), risk: r3, mutating: true, h: s.ignoreOne(core.ActionIgnore)},
		{method: "POST", path: "/discovered/{provider}/{name}/unignore", action: string(core.ActionUnignore), perm: core.ActionPermission(core.ActionUnignore), risk: r3, mutating: true, h: s.ignoreOne(core.ActionUnignore)},
		{method: "POST", path: "/discovered/adopt", action: string(core.ActionAdopt), perm: core.ActionPermission(core.ActionAdopt), risk: r3, mutating: true, h: s.adoptBatch},
		{method: "POST", path: "/discovered/ignore", action: string(core.ActionIgnore), perm: core.ActionPermission(core.ActionIgnore), risk: r3, mutating: true, h: s.ignoreBatch},
		{method: "GET", path: "/alerts", action: "alerts.list", perm: core.PermAlertsRead, risk: r0, h: s.listAlerts},
		{method: "GET", path: "/alerts/{alert_id}", action: "alerts.get", perm: core.PermAlertsRead, risk: r0, h: s.getAlert},
		{method: "POST", path: "/alerts/{alert_id}/ack", action: "alerts.ack", perm: core.PermAlertsAck, risk: r1, mutating: true, h: s.ackAlert},
		{method: "GET", path: "/alert-rules", action: "alerts.rules.list", perm: core.PermAlertsRead, risk: r0, h: s.listAlertRules},
		{method: "PUT", path: "/alert-rules/{name}", action: "alerts.rules.put", perm: core.PermAlertsRules, risk: r3, mutating: true, h: s.putAlertRule},
		{method: "GET", path: "/silences", action: "silences.list", perm: core.PermAlertsRead, risk: r0, h: s.listSilences},
		{method: "POST", path: "/silences", action: "silences.create", perm: core.PermAlertsAck, risk: r1, mutating: true, h: s.createSilence},
		{method: "DELETE", path: "/silences/{silence_id}", action: "silences.delete", perm: core.PermAlertsAck, risk: r1, mutating: true, h: s.deleteSilence},
		{method: "GET", path: "/notify/channels", action: "notify.channels.get", perm: core.PermAlertsRead, risk: r0, h: s.getChannels},
		{method: "PUT", path: "/notify/channels", action: "notify.channels.put", perm: core.PermNotifyManage, risk: rf, mutating: true, h: s.putChannels},
		{method: "GET", path: "/notify/routes", action: "notify.routes.get", perm: core.PermAlertsRead, risk: r0, h: s.getRoutes},
		{method: "PUT", path: "/notify/routes", action: "notify.routes.put", perm: core.PermNotifyManage, risk: rf, mutating: true, h: s.putRoutes},
		{method: "POST", path: "/notify/channels/{name}/test", action: "notify.channels.test", perm: core.PermNotifyManage, risk: rf, mutating: true, h: s.testChannel},
		// M5 (SPEC-0007 A1, A2).
		{method: "GET", path: "/automation", action: "automation.get", perm: core.PermUnitsRead, risk: r0, h: s.getAutomation},
		{method: "POST", path: "/automation/pause", action: "automation.pause", perm: core.PermAutomationPause, risk: r1, mutating: true, h: s.setAutomation(true)},
		{method: "POST", path: "/automation/resume", action: "automation.resume", perm: core.PermAutomationResume, risk: rf, mutating: true, h: s.setAutomation(false)},
		{method: "POST", path: "/policy/explain", action: "policy.explain", perm: core.PermUnitsRead, risk: r0, h: s.explainPolicy},
		{method: "GET", path: "/approvals", action: "approvals.list", perm: core.PermJobsRead, risk: r0, h: s.listApprovals},
		{method: "GET", path: "/approvals/{approval_id}", action: "approvals.get", perm: core.PermJobsRead, risk: r0, h: s.getApproval},
		{method: "POST", path: "/approvals/{approval_id}/approve", action: "approvals.approve", perm: core.PermApprovalsDecide, risk: rf, mutating: true, h: s.decideApproval(true)},
		{method: "POST", path: "/approvals/{approval_id}/reject", action: "approvals.reject", perm: core.PermApprovalsDecide, risk: rf, mutating: true, h: s.decideApproval(false)},
		// M5 batch 2 (SPEC-0007 A3, A4).
		{method: "GET", path: "/agents", action: "agents.list", perm: core.PermAgentsManage, risk: rf, h: s.listAgents},
		{method: "POST", path: "/agents", action: "agents.create", perm: core.PermAgentsManage, risk: rf, mutating: true, h: s.createAgent},
		{method: "POST", path: "/agents/session", action: "agents.session", perm: pNone, risk: r0, mutating: true, h: s.createAgentSession},
		{method: "GET", path: "/agents/{name}", action: "agents.get", perm: core.PermAgentsManage, risk: rf, h: s.getAgent},
		{method: "PUT", path: "/agents/{name}", action: "agents.update", perm: core.PermAgentsManage, risk: rf, mutating: true, h: s.updateAgent},
		{method: "DELETE", path: "/agents/{name}", action: "agents.delete", perm: core.PermAgentsManage, risk: rf, mutating: true, h: s.deleteAgent},
		{method: "POST", path: "/agents/{name}/credential", action: "agents.credential.rotate", perm: core.PermAgentsManage, risk: rf, mutating: true, h: s.rotateAgentCredential},
		{method: "DELETE", path: "/agents/{name}/credential", action: "agents.credential.revoke", perm: core.PermAgentsManage, risk: rf, mutating: true, h: s.revokeAgentCredential},
		{method: "GET", path: unitPath + "/diagnosis", action: "units.diagnosis", perm: core.PermUnitsRead, risk: r0, h: s.unitDiagnosis},
		// M5 batch 4 (SPEC-0007 A6).
		{method: "GET", path: "/runbooks", action: "runbooks.list", perm: core.PermAlertsRead, risk: r0, h: s.listRunbooks},
		{method: "PUT", path: "/runbooks/{name}", action: "runbooks.put", perm: core.PermAlertsRules, risk: r3, mutating: true, h: s.putRunbook},
		// SPEC-0008: host resources.
		{method: "GET", path: "/host", action: "host.get", perm: core.PermHostRead, risk: r0, h: s.getHost},
		{method: "GET", path: "/host/series", action: "host.series", perm: core.PermHostRead, risk: r0, gzip: true, h: s.getHostSeries},
		{method: "GET", path: "/host/top", action: "host.top", perm: core.PermHostRead, risk: r0, h: s.getHostTop},
	}
}

func (s *Server) build() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.routes {
		rt := rt
		var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := rt.h(w, r); err != nil {
				s.writeError(w, r, err)
			}
		})
		// Spec order: authentication (resolved by withAdmission) ->
		// principal -> (definition secrets, B1) -> rate limit -> policy ->
		// (route body limit) -> audit.
		h = s.audit(rt, h)
		h = s.limitBody(rt, h)
		h = s.policy(rt, h)
		h = s.rateLimit(rt, h)
		h = s.hideSecrets(rt, h)
		h = s.requirePrincipal(rt, h)
		h = s.authenticate(rt, h)
		if rt.gzip {
			h = httpgzip.Handler(h)
		}
		mux.Handle(rt.method+" "+Prefix+rt.path, h)
	}
	mux.HandleFunc(Prefix+"/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, r, core.Errorf(core.CodeNotFound, "no API operation %s %s", r.Method, r.URL.Path).WithHint("see api/openapi.yaml"))
	})
	static := s.d.Static
	if static == nil {
		static = http.NotFoundHandler()
	}
	mux.Handle("/", static)

	limit := s.d.Config.HTTP.MaxBodyBytes
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		if strings.HasPrefix(r.URL.Path, Prefix+"/") && s.d.Ready != nil {
			select {
			case <-s.d.Ready:
			default:
				s.writeError(w, r, core.NewError(core.CodeUnavailable, "the manager is starting"))
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
	// Outer chain: allowlist -> security headers -> request id ->
	// logging -> recovery -> admission (credentials, the bound on
	// requests without them).
	h = s.withAdmission(h)
	h = s.withRecovery(h)
	h = s.withLogging(h)
	h = s.withRequestID(h)
	h = s.withSecurityHeaders(h)
	h = s.withAllowlist(h)
	return h
}

// --- helpers ----------------------------------------------------------------

func (s *Server) setCookies(w http.ResponseWriter, secret, csrf string, expires time.Time) {
	secure := s.https
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: secret, Path: "/", Expires: expires, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: csrfCookie, Value: csrf, Path: "/", Expires: expires, HttpOnly: false, Secure: secure, SameSite: http.SameSiteStrictMode})
}

func (s *Server) clearCookies(w http.ResponseWriter) {
	secure := s.https
	for _, name := range []string{sessionCookie, csrfCookie} {
		http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: name == sessionCookie, Secure: secure, SameSite: http.SameSiteStrictMode})
	}
}

func mediaType(r *http.Request) string {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return mt
}

// decodeJSON decodes a JSON body strictly. An empty body leaves v as is
// when optional is true.
func decodeJSON(r *http.Request, v any, optional bool) error {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return bodyError(err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		if optional {
			return nil
		}
		return core.NewError(core.CodeInvalidArgument, "request body is required")
	}
	if mediaType(r) != "application/json" {
		return core.NewError(core.CodeInvalidArgument, "Content-Type must be application/json")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return core.Errorf(core.CodeInvalidArgument, "invalid JSON body: %v", err)
	}
	return nil
}

// unitID reads {node}/{provider}/{name} from the path.
func unitID(r *http.Request) (core.UnitID, error) {
	return core.NewUnitID(r.PathValue("node"), r.PathValue("provider"), r.PathValue("name"))
}

func (s *Server) lookupUnit(r *http.Request) (registry.View, error) {
	id, err := unitID(r)
	if err != nil {
		return registry.View{}, err
	}
	return s.d.Units.Lookup(id)
}

func limitParam(r *http.Request, def, max int) (int, error) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > max {
		return 0, core.Errorf(core.CodeInvalidArgument, "limit must be between 1 and %d", max)
	}
	return n, nil
}

// Paging (SPEC-0010 3.1): every list takes `limit` and either an opaque
// `cursor` (one page after another, as before) or an `offset` (jump to any
// page); both at once is invalid. Responses carry `total`, the number of
// items matching the filters.
const (
	pageDefault = 50
	pageMax     = 200
	// maxScan bounds the rows read to filter or count a list in memory.
	maxScan = 100000
)

// page is the paging of one list request.
type page struct {
	Limit int
	// Offset is the number of matching items to skip; meaningful when
	// ByOffset.
	Offset   int
	ByOffset bool
	// Given: the request named limit, offset or cursor. The lists that used
	// to return everything (units, the inbox, an alert's timeline) still do
	// without them.
	Given bool
}

func pageParams(r *http.Request) (page, error) {
	q := r.URL.Query()
	p := page{Given: q.Has("limit") || q.Has("offset") || q.Has("cursor")}
	limit, err := limitParam(r, pageDefault, pageMax)
	if err != nil {
		return p, err
	}
	p.Limit = limit
	if q.Has("offset") {
		if q.Get("cursor") != "" {
			return p, core.NewError(core.CodeInvalidArgument, "offset and cursor cannot be used together")
		}
		n, err := strconv.Atoi(q.Get("offset"))
		if err != nil || n < 0 {
			return p, core.NewError(core.CodeInvalidArgument, "offset must be a whole number of at least 0")
		}
		p.Offset, p.ByOffset = n, true
	}
	return p, nil
}

// window is items[offset:offset+limit], empty past the end.
func window[T any](items []T, offset, limit int) []T {
	if offset >= len(items) {
		return items[:0]
	}
	end := min(offset+limit, len(items))
	return items[offset:end]
}

// offsetPage pages an in-memory list by offset or by a cursor that encodes
// the offset (the cursor these lists always used). It returns the page and
// the next cursor (cursor mode only, when more follow).
func offsetPage[T any](r *http.Request, p page, items []T) ([]T, string, error) {
	off := p.Offset
	if !p.ByOffset {
		n, err := int64Cursor(r)
		if err != nil {
			return nil, "", err
		}
		off = int(n)
	}
	out := window(items, off, p.Limit)
	next := ""
	if !p.ByOffset && off+p.Limit < len(items) {
		next = encodeCursor(strconv.Itoa(off + p.Limit))
	}
	return out, next, nil
}

func encodeCursor(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

func decodeCursor(r *http.Request) (string, error) {
	c := r.URL.Query().Get("cursor")
	if c == "" {
		return "", nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return "", core.NewError(core.CodeInvalidArgument, "invalid cursor")
	}
	return string(b), nil
}

func boolParam(r *http.Request, name string) bool {
	switch strings.ToLower(r.URL.Query().Get(name)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

var errNotFlushable = errors.New("streaming not supported by this connection")
