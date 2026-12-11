package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/bounded"
	"github.com/Aimang2002/elysian/internal/config"
	"github.com/Aimang2002/elysian/internal/core"
)

// reqInfo is per-request state shared by the middleware chain.
type reqInfo struct {
	requestID string
	clientIP  string
	principal core.Principal
	session   *core.Session
	sessionID string // the session cookie value (needed to derive CSRF)
	viaCookie bool
	// authErr is why the request's credential was refused (nil without
	// one); badCookie: it was a session cookie, which is cleared.
	authErr   error
	badCookie bool
	errCode   core.Code
	decision  core.Effect // route-level policy decision
	audit     *auditRecord
	// execOK caches whether the principal holds units:exec (B1).
	execOK *bool
}

type infoKey struct{}

func infoFrom(ctx context.Context) *reqInfo {
	if i, ok := ctx.Value(infoKey{}).(*reqInfo); ok {
		return i
	}
	return &reqInfo{}
}

// auditRecord is filled by handlers and written by the audit middleware.
type auditRecord struct {
	principal *core.Principal // overrides the request principal (login)
	targets   []core.UnitID
	reason    string
	decision  core.Effect
	jobID     string
	details   map[string]any
	// skip: write nothing (a login attempt of a locked source, counted
	// and recorded once when the lock ends; SPEC-0012 3.2).
	skip bool
}

// recorder captures the status for logging and auditing.
type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

var requestIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func newRequestID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// --- outer chain: allowlist -> security headers -> request id -> logging -> recovery

// allowSampleSize is how many refused addresses the allowlist summary
// names.
const allowSampleSize = 5

// withAllowlist refuses every TCP request whose client address (resolved
// as everywhere else: the TCP peer, or the client a trusted proxy names)
// is not in http.allowlist (SPEC-0013 C5), before anything else happens:
// no credential check, no rate limit, no body read, no database write, no
// per-request log line. The answer is a bare 403 and the connection is
// closed. Refusals are counted and logged once a minute
// (RunAdmissionLog). The local socket is never subject to it, so the
// owner can always fix the list from the host. With an empty list this
// stage does not exist.
func (s *Server) withAllowlist(next http.Handler) http.Handler {
	if len(s.allowlist) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isLocal(r) {
			next.ServeHTTP(w, r)
			return
		}
		addr := s.clientIP(r)
		if s.allowed(addr) {
			next.ServeHTTP(w, r)
			return
		}
		s.allowRefused.Add(1)
		s.allowMu.Lock()
		if len(s.allowSample) < allowSampleSize && !slices.Contains(s.allowSample, addr) {
			s.allowSample = append(s.allowSample, addr)
		}
		s.allowMu.Unlock()
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		w.Header().Set("Connection", "close")
		w.Header().Set("Content-Length", "0")
		w.WriteHeader(http.StatusForbidden)
	})
}

func (s *Server) allowed(addr string) bool {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range s.allowlist {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// logAllowlist logs the effective allowlist at start (SPEC-0013 C5), and
// warns when it can only see a local proxy's address.
func (s *Server) logAllowlist() {
	if len(s.allowlist) == 0 {
		return
	}
	list := make([]string, len(s.allowlist))
	for i, p := range s.allowlist {
		list[i] = p.String()
	}
	s.log.Info("http.allowlist is on: only these client addresses reach the panel over TCP; the local socket is not limited",
		"allowlist", strings.Join(list, ","), "trusted_proxies", len(s.trustedProxies))
	host, _, err := net.SplitHostPort(s.d.Config.Listen)
	if err == nil && config.LoopbackHost(host) && len(s.trustedProxies) == 0 {
		s.log.Warn("http.allowlist: the panel listens on a loopback address and http.trusted_proxies is empty, " +
			"so whatever a local proxy or tunnel forwards has the proxy's address, not the visitor's; " +
			"list the proxy in http.trusted_proxies and have it send X-Forwarded-For")
	}
}

// takeAllowRefusals returns and resets the allowlist refusals since the
// last call and a few of the refused addresses.
func (s *Server) takeAllowRefusals() (int64, []string) {
	n := s.allowRefused.Swap(0)
	s.allowMu.Lock()
	sample := s.allowSample
	s.allowSample = nil
	s.allowMu.Unlock()
	return n, sample
}

// apiCSP is the Content-Security-Policy of API responses: they are data,
// never a page, so nothing may load or run in them. The frontend's own
// policy is set by internal/webui.
const apiCSP = "default-src 'none'; frame-ancestors 'none'"

// withSecurityHeaders sets the headers that protect a browser on every
// response, API and frontend, whether or not anything sits in front of
// the panel (SPEC-0013 C1): no MIME sniffing, no framing, no referrer to
// other sites, no cross-origin opener or embedding. API responses are not
// cached and carry a policy that allows nothing. When browsers reach the
// panel over HTTPS only (its own TLS, or http.secure_cookies behind a TLS
// proxy) the response also carries HSTS; browsers ignore it over plain
// HTTP.
func (s *Server) withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		if s.https && !isLocal(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Content-Security-Policy", apiCSP)
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if !requestIDRe.MatchString(id) {
			id = newRequestID()
		}
		info := &reqInfo{requestID: id, clientIP: s.clientIP(r)}
		if isLocal(r) {
			info.clientIP = "local"
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), infoKey{}, info)))
	})
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		info := infoFrom(r.Context())
		attrs := []any{"request_id", info.requestID, "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "duration_ms", time.Since(start).Milliseconds(), "client", info.clientIP}
		if !info.principal.IsZero() {
			attrs = append(attrs, "principal", info.principal.String())
		}
		if info.errCode != "" {
			attrs = append(attrs, "code", info.errCode)
		}
		s.log.Info("http request", attrs...)
	})
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.Error("panic in handler", "request_id", infoFrom(r.Context()).requestID, "panic", fmt.Sprint(v), "stack", string(debug.Stack()))
				s.writeError(w, r, fmt.Errorf("panic: %v", v))
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// clientIP returns the client address. X-Forwarded-For is only used when
// the TCP peer is a configured trusted proxy; then the right-most address
// that is not itself a trusted proxy is the client.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !s.trusted(peer) {
		return host
	}
	xff := r.Header.Values("X-Forwarded-For")
	var hops []string
	for _, v := range xff {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				hops = append(hops, p)
			}
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(hops[i])
		if err != nil {
			return host
		}
		if !s.trusted(a) {
			return a.String()
		}
	}
	return host
}

func (s *Server) trusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range s.trustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// --- per-route chain: authentication -> principal -> rate limit -> policy -> audit

const (
	sessionCookie = "ops_session"
	csrfCookie    = "ops_csrf"
	csrfHeader    = "X-CSRF-Token"
)

// resolveCredentials authenticates the request's credential once, for
// every path (API and frontend), into info: the principal, or authErr when
// the credential was refused.
func (s *Server) resolveCredentials(r *http.Request, info *reqInfo) {
	if isLocal(r) && r.Header.Get("Authorization") == "" {
		// The local channel: the peer's uid was checked by
		// LocalHandler. No cookies, so no CSRF. A request that brings a
		// credential (an agent session of `elysian mcp`) is that
		// credential's principal instead (its source stays local).
		p, err := s.d.Auth.LocalAdmin(r.Context())
		if err != nil {
			info.authErr = err
		} else {
			info.principal = p
		}
		return
	}
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		p, err := s.d.Auth.AuthenticateToken(r.Context(), strings.TrimSpace(tok), info.clientIP)
		switch {
		case err != nil:
			info.authErr = err
		case !ok:
			info.authErr = core.NewError(core.CodeUnauthenticated, "unsupported Authorization scheme")
		default:
			info.principal = p
		}
	} else if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		p, sess, err := s.d.Auth.AuthenticateSession(r.Context(), c.Value)
		if err != nil {
			info.authErr, info.badCookie = err, true
		} else {
			info.principal, info.session, info.sessionID, info.viaCookie = p, sess, c.Value, true
		}
	}
}

// withAdmission resolves the credentials and bounds the requests without
// valid ones (SPEC-0013 A2):
//   - one client address holds at most http.limits.unauthenticated_per_address
//     of them at a time; one more is answered 429 at once;
//   - all addresses together hold at most http.limits.unauthenticated; one
//     more is answered 503 at once. An address that logged in successfully
//     before is not counted here (only against its own bound), so the owner
//     reaches the login page during a flood;
//   - each has http.limits.unauthenticated_read_timeout to send its body,
//     so a slow sender loses its place quickly.
//
// Requests with a valid session or token, the local socket, and bodiless
// GET/HEAD requests for the embedded frontend (staticFetch) are never
// counted, so a person who is logged in keeps working during a flood and a
// browser's first visit (index.html and several chunks in parallel) is
// never cut short. The
// refusals are logged as one line a minute.
func (s *Server) withAdmission(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := infoFrom(r.Context())
		s.resolveCredentials(r, info)
		if info.principal.IsZero() && !isLocal(r) && !staticFetch(r) {
			release, refusal := s.admit(info.clientIP)
			if refusal != nil {
				// Do not wait for a body we will not read: answer and close.
				rc := http.NewResponseController(w)
				_ = rc.SetReadDeadline(time.Now())
				w.Header().Set("Connection", "close")
				w.Header().Set("Retry-After", "1")
				info.errCode = refusal.Code
				writeJSON(w, HTTPStatus(refusal.Code), errorBody{Error: refusal})
				return
			}
			defer release()
			if d := s.d.Config.HTTP.Limits.UnauthenticatedReadTimeout.D(); d > 0 {
				_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
			}
		}
		next.ServeHTTP(w, r)
	})
}

// admit takes a place for a request without credentials from addr: one of
// the address's own and, unless addr logged in successfully before, one of
// the shared ones. It returns the function that gives them back, or the
// refusal.
func (s *Server) admit(addr string) (func(), *core.Error) {
	s.unauthMu.Lock()
	if s.unauthPer[addr] >= s.unauthPerLimit {
		s.unauthMu.Unlock()
		s.unauthRefusedAddr.Add(1)
		return nil, core.Errorf(core.CodeRateLimited, "this address already has %d requests without credentials in progress", s.unauthPerLimit).
			WithHint("wait for them to finish").WithDetail("retry_after_seconds", 1).WithDetail("scope", "address")
	}
	s.unauthPer[addr]++
	s.unauthMu.Unlock()
	leave := func() {
		s.unauthMu.Lock()
		if s.unauthPer[addr]--; s.unauthPer[addr] <= 0 {
			delete(s.unauthPer, addr)
		}
		s.unauthMu.Unlock()
	}
	if s.d.Auth.KnownSource(addr) {
		return leave, nil
	}
	select {
	case s.unauth <- struct{}{}:
		return func() { <-s.unauth; leave() }, nil
	default:
		leave()
		s.unauthRefused.Add(1)
		return nil, core.NewError(core.CodeUnavailable, "too many requests without credentials in progress").
			WithHint("retry in a moment; requests of a logged-in session are not limited").
			WithDetail("retry_after_seconds", 1).WithDetail("scope", "total")
	}
}

// RunAdmissionLog logs, once a minute, how many requests without
// credentials were refused (SPEC-0013 A2) and how many the allowlist
// refused (C5), until ctx is done.
func (s *Server) RunAdmissionLog(ctx context.Context) {
	t := s.d.Clock.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			s.logRefusals()
		}
	}
}

// logRefusals writes the summary lines of RunAdmissionLog.
func (s *Server) logRefusals() {
	if n, sample := s.takeAllowRefusals(); n > 0 {
		s.log.Warn("requests refused: client address not in http.allowlist", "count", n,
			"addresses", strings.Join(sample, ","))
	}
	if n := s.unauthRefused.Swap(0); n > 0 {
		s.log.Warn("requests without credentials refused: too many in progress", "count", n,
			"limit", cap(s.unauth))
	}
	if n := s.unauthRefusedAddr.Swap(0); n > 0 {
		s.log.Warn("requests without credentials refused: too many from one address", "count", n,
			"limit", s.unauthPerLimit)
	}
}

// authenticate applies the credentials withAdmission resolved to a route:
// a refused credential fails a non-public route; a public route goes on
// without a principal.
func (s *Server) authenticate(rt *route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := infoFrom(r.Context())
		if info.badCookie {
			s.clearCookies(w)
		}
		if info.authErr != nil && !rt.public {
			s.writeError(w, r, info.authErr)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requirePrincipal(rt *route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := infoFrom(r.Context())
		if rt.public {
			next.ServeHTTP(w, r)
			return
		}
		if info.principal.IsZero() {
			s.writeError(w, r, core.NewError(core.CodeUnauthenticated, "authentication required"))
			return
		}
		if info.principal.Credential == core.CredentialAgent && rt.path != "/agents/session" {
			// ADR-0016: the long-lived credential only opens sessions.
			s.writeError(w, r, core.NewError(core.CodeAgentCredentialNeedsSession, "an agent credential can only open a session"))
			return
		}
		if info.viaCookie && rt.mutating && !auth.CheckCSRF(info.session, r.Header.Get(csrfHeader)) {
			s.writeError(w, r, core.NewError(core.CodeCSRFInvalid, "missing or invalid CSRF token"))
			return
		}
		// The source (client address, "local" for the socket) goes with
		// the principal: the source_ips condition of job decisions.
		ctx := core.WithSource(core.WithPrincipal(r.Context(), info.principal), info.clientIP)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) rateLimit(_ *route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := infoFrom(r.Context())
		key := "ip:" + info.clientIP
		if !info.principal.IsZero() {
			key = info.principal.String()
		}
		if !s.limiter.allow(key) {
			s.writeError(w, r, core.NewError(core.CodeRateLimited, "too many requests"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) policy(rt *route, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rt.public {
			next.ServeHTTP(w, r)
			return
		}
		info := infoFrom(r.Context())
		targets := s.pathTargets(r)
		closes := core.ClosesAccessPath(core.Action(rt.action), nil)
		// A job route is only a gate here (the engine decides the change
		// with the expanded targets); any other route is decided in full.
		d, err := s.d.Policy.Decide(r.Context(), core.PolicyRequest{Principal: info.principal, Action: core.Action(rt.action),
			Permission: rt.perm, Risk: rt.risk, Targets: targets, ClosesAccessPath: closes, Source: info.clientIP, Gate: rt.job})
		if err != nil {
			d = core.Decision{Effect: core.EffectDeny, Reason: "policy error", Policy: s.d.Policy.Name(), Risk: rt.risk}
		}
		if d.Effect == core.EffectRequireApproval {
			// Only jobs can wait for approval; anything else has nothing a
			// user could approve later (SPEC-0007 3.2).
			d.Effect, d.ReasonCode = core.EffectDeny, core.ReasonApprovalNotSupported
			d.Reason = "a statement requires a user's approval for " + string(rt.perm) + ", but " + rt.action +
				" is not a job and cannot wait for approval; a user (or a principal allowed to do it directly) has to do it"
		}
		info.decision = d.Effect
		if d.Effect != core.EffectAllow {
			rec := &recorder{ResponseWriter: w}
			// The principal lacks the permission (or the unit is outside
			// its resource scope): forbidden, naming what was missing.
			// Refusals of the forbidden zone have their own code.
			code := core.CodeForbidden
			if d.ReasonCode == core.ReasonForbiddenZone {
				code = core.CodeForbiddenZone
			}
			err := core.Errorf(code, "denied by policy %s: %s", d.Policy, d.Reason).
				WithDetail("risk", d.Risk.String()).WithDetail("permission", string(rt.perm))
			if d.ReasonCode != "" {
				err = err.WithDetail("reason_code", d.ReasonCode)
			}
			s.writeError(rec, r, err)
			if rt.mutating {
				// Denials never reach the audit stage; record them here.
				details := map[string]any{"policy_reason": d.Reason}
				if d.ReasonCode != "" {
					details["reason_code"] = d.ReasonCode
				}
				s.recordAudit(r, rt, rec.status, &auditRecord{decision: d.Effect, details: details})
			}
			return
		}
		if rt.mutating && !rt.job && len(d.Usage) > 0 {
			// A change that is not a job charges its budget once it
			// succeeded.
			rec := &recorder{ResponseWriter: w}
			next.ServeHTTP(rec, r)
			if rec.status > 0 && rec.status < 400 {
				if u, ok := s.d.Policy.(core.UsageRecorder); ok {
					if err := u.RecordUsage(context.WithoutCancel(r.Context()), info.principal, d); err != nil {
						s.log.Error("record policy usage", "request_id", info.requestID, "err", err)
					}
				}
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

// pathTargets is the unit (or discovered object) a route's path names, so
// that the route check covers the resource scope: a token limited to
// docker units cannot read the logs of a process unit.
func (s *Server) pathTargets(r *http.Request) []core.PolicyTarget {
	provider, name := r.PathValue("provider"), r.PathValue("name")
	if provider == "" || name == "" {
		return nil
	}
	node := r.PathValue("node")
	if node == "" {
		node = s.d.Units.Node() // a discovered object of this node
	}
	id := core.UnitID{Node: node, Provider: provider, Name: name}
	t := core.PolicyTarget{ID: id}
	if v, ok := s.d.Units.Get(id); ok {
		t.Protected, t.AccessPath = v.Unit.Spec.Protected, v.Unit.Spec.AccessPath
		t.Group, t.Tags = v.Unit.Metadata.Group, v.Unit.Metadata.Tags
	}
	return []core.PolicyTarget{t}
}

// visible returns whether the request's principal may read a unit (its
// resource scope covers it): read endpoints filter by it instead of
// failing (SPEC-0005 3.3).
// seesAll: the principal may read every unit (people and the system), so
// lists need no per-item visibility filter and can page in SQL.
func (s *Server) seesAll(r *http.Request) bool {
	k := infoFrom(r.Context()).principal.Kind
	return k == core.PrincipalUser || k == core.PrincipalSystem
}

// scoped reports whether the request's principal has a limited resource
// scope (SPEC-0013 B4): not a person or the system, and its statements do
// not grant units:read on everything. Such a principal sees no job that
// touches a unit outside its scope and no event that belongs to no unit.
func (s *Server) scoped(r *http.Request) bool {
	p := infoFrom(r.Context()).principal
	if p.Kind == core.PrincipalUser || p.Kind == core.PrincipalSystem {
		return false
	}
	return !core.ReadsEveryUnit(p.EffectiveStatements())
}

// jobVisible returns whether the request's principal may see a job: it
// may read every unit the job touched.
func (s *Server) jobVisible(r *http.Request) func(*core.Job) bool {
	see := s.visible(r)
	return func(j *core.Job) bool {
		ok := true
		for _, t := range j.Targets {
			ok = ok && see(t)
		}
		for _, o := range j.Objects {
			ok = ok && see(core.UnitID{Node: s.d.Units.Node(), Provider: o.Provider, Name: o.Name})
		}
		return ok
	}
}

func (s *Server) visible(r *http.Request) func(core.UnitID) bool {
	p := infoFrom(r.Context()).principal
	if p.Kind == core.PrincipalUser || p.Kind == core.PrincipalSystem {
		return func(core.UnitID) bool { return true }
	}
	return func(id core.UnitID) bool {
		d, err := s.d.Policy.Decide(r.Context(), core.PolicyRequest{Principal: p, Action: "units.read", Permission: core.PermUnitsRead,
			Targets: []core.PolicyTarget{{ID: id}}, Source: infoFrom(r.Context()).clientIP})
		return err == nil && d.Effect == core.EffectAllow
	}
}

// audit records every mutating request with principal, reason, policy
// decision and result. It is the innermost stage (spec order); requests the
// policy stage denies are recorded by that stage.
func (s *Server) audit(rt *route, next http.Handler) http.Handler {
	if !rt.mutating {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := infoFrom(r.Context())
		info.audit = &auditRecord{decision: info.decision}
		rec := &recorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		s.recordAudit(r, rt, rec.status, info.audit)
	})
}

func (s *Server) recordAudit(r *http.Request, rt *route, status int, a *auditRecord) {
	if a.skip {
		return
	}
	if status < 400 && a.details["dry_run"] == true && core.StorageLevelOf(s.d.Storage) >= core.StorageCritical {
		// SPEC-0013 A5: with almost no disk left the audit keeps only
		// refusals and failures; a successful dry run changed nothing.
		return
	}
	{
		info := infoFrom(r.Context())
		p := info.principal
		if a.principal != nil {
			p = *a.principal
		}
		if p.IsZero() {
			p = core.Principal{Kind: core.PrincipalUser, ID: "-", Name: "anonymous"}
		}
		result := fmt.Sprintf("http %d", status)
		if info.errCode != "" {
			result += " " + string(info.errCode)
		}
		details := a.details
		if p.Channel != "" {
			// The audit keeps who acted and through which channel.
			details = make(map[string]any, len(a.details)+1)
			for k, v := range a.details {
				details[k] = v
			}
			details["channel"] = p.Channel
		}
		entry := core.AuditEntry{Time: s.d.Clock.Now(), Principal: p, Action: rt.action, Targets: a.targets, Reason: a.reason,
			Decision: a.decision, Result: result, JobID: a.jobID, RequestID: info.requestID, Details: details}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
		defer cancel()
		if err := s.d.State.AppendAudit(ctx, entry); err != nil {
			s.log.Error("append audit", "request_id", info.requestID, "err", err)
		}
	}
}

// limitBody applies a route's own body limit (rt.maxBody): a larger body
// is refused with 413 payload_too_large before the audit stage, so it is
// neither recorded nor handled. The body is read here, at most the limit
// and one byte.
func (s *Server) limitBody(rt *route, next http.Handler) http.Handler {
	if rt.maxBody <= 0 {
		return next
	}
	tooLarge := core.Errorf(core.CodePayloadTooLarge, "request body exceeds %d bytes", rt.maxBody)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > rt.maxBody {
			s.writeError(w, r, tooLarge)
			return
		}
		if r.Body != nil {
			data, err := io.ReadAll(io.LimitReader(r.Body, rt.maxBody+1))
			if err != nil {
				s.writeError(w, r, bodyError(err))
				return
			}
			if int64(len(data)) > rt.maxBody {
				s.writeError(w, r, tooLarge)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
		}
		next.ServeHTTP(w, r)
	})
}

// --- rate limiter -------------------------------------------------------------

type rateLimiter struct {
	rate  float64
	burst float64
	clock core.Clock

	mu sync.Mutex
	// buckets are per principal or client address, bounded (SPEC-0013
	// A4): beyond maxRateBuckets the least recently used is dropped (it
	// starts full again when that key comes back).
	buckets *bounded.Map[string, *bucket]
}

// maxRateBuckets bounds the general rate limiter's table.
const maxRateBuckets = 10000

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(rate float64, burst int, clock core.Clock) *rateLimiter {
	return &rateLimiter{rate: rate, burst: float64(burst), clock: clock, buckets: bounded.New[string, *bucket](maxRateBuckets)}
}

func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	b, ok := l.buckets.Get(key)
	if ok {
		l.buckets.Touch(key)
	} else {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets.Put(key, b)
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// size is the number of keys on record; takeEvicted how many the bound
// dropped since the last call.
func (l *rateLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buckets.Len()
}

func (l *rateLimiter) takeEvicted() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buckets.TakeEvicted()
}

// bodyError is the answer to a request body that could not be read: too
// large stays payload_too_large; one cut off or not sent in time (the
// read deadline of requests without credentials, SPEC-0013 A2) is the
// client's fault, invalid_argument, and is not logged as an internal
// error.
func bodyError(err error) error {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return err
	}
	return core.NewError(core.CodeInvalidArgument, "the request body was cut off or not sent in time")
}

// staticFetch reports whether r is a bodiless GET or HEAD for the embedded
// frontend (its files, index.html, the SPA fallback): anything outside
// /api. These are served from memory and have no body to wait for; slow
// header senders are bounded by http.read_header_timeout. They are not
// counted against the bounds on requests without credentials.
func staticFetch(r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		return false
	}
	return r.URL.Path != "/api" && !strings.HasPrefix(r.URL.Path, "/api/")
}
