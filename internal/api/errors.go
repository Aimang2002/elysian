package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/Aimang2002/elysian/internal/core"
)

// statusOf maps stable error codes to HTTP statuses. It is the only place
// where this mapping exists.
var statusOf = map[core.Code]int{
	core.CodeInvalidArgument:             http.StatusBadRequest,
	core.CodeValidationFailed:            http.StatusUnprocessableEntity,
	core.CodeNotFound:                    http.StatusNotFound,
	core.CodeAlreadyExists:               http.StatusConflict,
	core.CodeConflict:                    http.StatusConflict,
	core.CodeUnitBusy:                    http.StatusConflict,
	core.CodeDependencyCycle:             http.StatusUnprocessableEntity,
	core.CodeIdempotencyMismatch:         http.StatusUnprocessableEntity,
	core.CodeUnauthenticated:             http.StatusUnauthorized,
	core.CodeForbidden:                   http.StatusForbidden,
	core.CodeForbiddenZone:               http.StatusForbidden,
	core.CodeAgentCredentialNeedsSession: http.StatusUnauthorized,
	core.CodePolicyDenied:                http.StatusForbidden,
	core.CodeApprovalRequired:            http.StatusAccepted,
	core.CodeConfirmRequired:             http.StatusPreconditionRequired,
	core.CodeCSRFInvalid:                 http.StatusForbidden,
	core.CodeLoginLocked:                 http.StatusTooManyRequests,
	core.CodeRateLimited:                 http.StatusTooManyRequests,
	core.CodePayloadTooLarge:             http.StatusRequestEntityTooLarge,
	core.CodeUnsupported:                 http.StatusNotImplemented,
	core.CodeProviderUnavailable:         http.StatusServiceUnavailable,
	core.CodeLogsUnavailable:             http.StatusServiceUnavailable,
	core.CodeTimeout:                     http.StatusGatewayTimeout,
	core.CodeUnavailable:                 http.StatusServiceUnavailable,
	core.CodeInternal:                    http.StatusInternalServerError,
}

// defaultHints are used when an error carries no hint of its own.
var defaultHints = map[core.Code]string{
	core.CodeInvalidArgument:             "check the request parameters against api/openapi.yaml",
	core.CodeValidationFailed:            "fix the listed fields and submit again",
	core.CodeNotFound:                    "list the collection to find valid ids",
	core.CodeAlreadyExists:               "use PUT to change the existing object",
	core.CodeConflict:                    "read the current state and retry",
	core.CodeUnitBusy:                    "wait for the active job to finish, then retry",
	core.CodeDependencyCycle:             "remove one depends_on entry of the cycle",
	core.CodeIdempotencyMismatch:         "use a new Idempotency-Key for a different request",
	core.CodeUnauthenticated:             "log in or send Authorization: Bearer <token>",
	core.CodeForbidden:                   "use a principal with the required role or scope",
	core.CodeForbiddenZone:               "only a person can do this, in a browser session or on the local socket",
	core.CodeAgentCredentialNeedsSession: "exchange the ops_agt_ credential for a session with POST /agents/session and use its ops_ses_ secret",
	core.CodePolicyDenied:                "use a principal allowed for this risk level",
	core.CodeConfirmRequired:             "repeat the request with confirm set to the protected unit names",
	core.CodeCSRFInvalid:                 "send the session's CSRF token (from /auth/me) in X-CSRF-Token",
	core.CodeLoginLocked:                 "wait until Retry-After has passed",
	core.CodeRateLimited:                 "slow down and retry after Retry-After",
	core.CodePayloadTooLarge:             "send a smaller request body",
	core.CodeUnsupported:                 "check the unit's capabilities",
	core.CodeProviderUnavailable:         "check the provider (for example whether its daemon runs)",
	core.CodeLogsUnavailable:             "see details.cause; the unit itself is not affected",
	core.CodeTimeout:                     "retry later",
	core.CodeUnavailable:                 "retry in a few seconds",
	core.CodeInternal:                    "retry; if it persists, report the request id",
}

type errorBody struct {
	Error *core.Error `json:"error"`
}

// HTTPStatus returns the HTTP status for an error code.
func HTTPStatus(c core.Code) int {
	if s, ok := statusOf[c]; ok {
		return s
	}
	return http.StatusInternalServerError
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(cleanFor(w, v))
}

// writeError writes the unified error body. Errors that are not *core.Error
// are reported as internal without their text, which is logged instead (it
// may contain paths or other details not meant for clients).
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var ce *core.Error
	var ve *core.ValidationError
	var mbe *http.MaxBytesError
	var e *core.Error
	switch {
	case errors.As(err, &mbe):
		e = core.Errorf(core.CodePayloadTooLarge, "request body exceeds %d bytes", mbe.Limit)
	case errors.As(err, &ce):
		e = ce
	case errors.As(err, &ve):
		e = ve.AsError()
	default:
		e = core.NewError(core.CodeInternal, "internal error")
	}
	status := HTTPStatus(e.Code)
	info := infoFrom(r.Context())
	if status >= 500 {
		s.log.Error("request failed", "request_id", info.requestID, "method", r.Method, "path", r.URL.Path, "err", err)
		if e.Code == core.CodeInternal {
			e = e.WithDetail("request_id", info.requestID)
		}
	}
	if e.Hint == "" {
		e = e.WithHint(defaultHints[e.Code])
	}
	if e.Code == core.CodeLoginLocked {
		if secs, ok := e.Details["retry_after_seconds"].(int); ok {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	if e.Code == core.CodeRateLimited || e.Code == core.CodeUnavailable {
		secs, ok := e.Details["retry_after_seconds"].(int)
		if !ok {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}
	info.errCode = e.Code
	writeJSON(w, status, errorBody{Error: e})
}
