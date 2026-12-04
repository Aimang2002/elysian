package core

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Code is a stable, machine-readable error code. Codes are part of the API
// contract: never rename or reuse one.
type Code string

// Stable error codes.
const (
	CodeInvalidArgument     Code = "invalid_argument"
	CodeValidationFailed    Code = "validation_failed"
	CodeNotFound            Code = "not_found"
	CodeAlreadyExists       Code = "already_exists"
	CodeConflict            Code = "conflict"
	CodeUnitBusy            Code = "unit_busy"
	CodeDependencyCycle     Code = "dependency_cycle"
	CodeIdempotencyMismatch Code = "idempotency_key_reused"
	CodeUnauthenticated     Code = "unauthenticated"
	CodeForbidden           Code = "forbidden"
	// CodeForbiddenZone: only a user principal may do this, whatever a
	// token or agent holds (approvals, resuming automation, tokens,
	// policy; ADR-0014).
	CodeForbiddenZone Code = "forbidden_zone"
	// CodeAgentCredentialNeedsSession: an agent long-lived credential (ops_agt_)
	// can only open a session (POST /agents/session).
	CodeAgentCredentialNeedsSession Code = "agent_credential_needs_session"
	CodePolicyDenied                Code = "policy_denied"
	CodeApprovalRequired            Code = "approval_required"
	CodeConfirmRequired             Code = "confirmation_required"
	CodeCSRFInvalid                 Code = "csrf_token_invalid"
	CodeLoginLocked                 Code = "login_locked"
	CodeRateLimited                 Code = "rate_limited"
	CodePayloadTooLarge             Code = "payload_too_large"
	CodeUnsupported                 Code = "unsupported"
	CodeProviderUnavailable         Code = "provider_unavailable"
	// CodeLogsUnavailable: the unit's logs cannot be read right now (the
	// log reader is missing or not allowed to read them); details.cause
	// and details.detail say why. Nothing else about the unit is affected.
	CodeLogsUnavailable Code = "logs_unavailable"
	CodeTimeout         Code = "timeout"
	CodeUnavailable     Code = "unavailable"
	CodeInternal        Code = "internal"
)

// Error is the error type that crosses layer boundaries and reaches API
// clients. Message is human readable; Hint tells the caller what to try next.
type Error struct {
	Code    Code           `json:"code"`
	Message string         `json:"message"`
	Hint    string         `json:"hint,omitempty"`
	Details map[string]any `json:"details,omitempty"`
	cause   error
}

// Error implements error.
func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the wrapped cause.
func (e *Error) Unwrap() error { return e.cause }

// WithHint returns a copy of e with the hint set.
func (e *Error) WithHint(hint string) *Error {
	c := *e
	c.Hint = hint
	return &c
}

// WithDetail returns a copy of e with one detail added.
func (e *Error) WithDetail(key string, value any) *Error {
	c := *e
	c.Details = make(map[string]any, len(e.Details)+1)
	for k, v := range e.Details {
		c.Details[k] = v
	}
	c.Details[key] = value
	return &c
}

// NewError creates an Error with a code and message.
func NewError(code Code, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Errorf creates an Error with a formatted message.
func Errorf(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

// WrapError creates an Error that wraps cause.
func WrapError(code Code, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), cause: cause}
}

// CodeOf returns the code of the first *Error in err's chain, or
// CodeInternal when there is none.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	var v *ValidationError
	if errors.As(err, &v) {
		return CodeValidationFailed
	}
	return CodeInternal
}

// IsCode reports whether err carries code.
func IsCode(err error, code Code) bool { return err != nil && CodeOf(err) == code }

// AsError converts any error into an *Error, keeping existing codes.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var v *ValidationError
	if errors.As(err, &v) {
		return v.AsError()
	}
	return &Error{Code: CodeInternal, Message: err.Error(), cause: err}
}

// FieldError locates one validation problem. Field is a dotted path from the
// document root ("spec.process.restart.delay"); File and Line are filled in
// by the spec store when the source is known.
type FieldError struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
	// Code is a stable FieldCode so clients can show their own wording;
	// Params carry its values (for example "suggestion", "min", "values").
	// Message stays the English fallback.
	Code   FieldCode         `json:"code,omitempty"`
	Params map[string]string `json:"params,omitempty"`
	// Suggestion is the closest known field name for an unknown field.
	Suggestion string `json:"suggestion,omitempty"`
}

// FieldCode is a stable, machine-readable kind of field error. Codes are
// part of the API contract: never rename or reuse one.
type FieldCode string

// Stable field error codes and their params.
const (
	FieldUnknown        FieldCode = "unknown_field"   // suggestion (optional)
	FieldRequired       FieldCode = "required"        // example (optional)
	FieldType           FieldCode = "type"            // expected: string|string_list|map|scalar|integer|boolean|duration|size|mapping
	FieldOneOf          FieldCode = "one_of"          // values: comma-separated
	FieldAbsolutePath   FieldCode = "absolute_path"   //
	FieldEmpty          FieldCode = "empty"           // must not be empty
	FieldInvalidName    FieldCode = "invalid_name"    // value
	FieldMin            FieldCode = "min"             // min
	FieldRange          FieldCode = "range"           // min, max
	FieldNotLess        FieldCode = "not_less"        // other (field name)
	FieldUnknownRef     FieldCode = "unknown_ref"     // kind (unit|runner|runtime|provider|probe|group), value, known (optional)
	FieldSelfDependency FieldCode = "self_dependency" //
	FieldConst          FieldCode = "const"           // value
	FieldInvalid        FieldCode = "invalid"         // value (optional); fallback for anything else
	FieldDuplicate      FieldCode = "duplicate"       // value
	FieldTemplateUnit   FieldCode = "template_unit"   // value: a systemd template (foo@.service) cannot be managed
	FieldSelfUnit       FieldCode = "self_unit"       // value: the manager's own unit cannot be managed
	FieldExecHumanOnly  FieldCode = "exec_human_only" // an execution field only a person may set (SPEC-0012)
)

// P builds a params map from key/value pairs.
func P(kv ...string) map[string]string {
	if len(kv) == 0 {
		return nil
	}
	m := make(map[string]string, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// String formats the error as file:line: field: message.
func (f FieldError) String() string {
	var b strings.Builder
	if f.File != "" {
		b.WriteString(f.File)
		if f.Line > 0 {
			fmt.Fprintf(&b, ":%d", f.Line)
		}
		b.WriteString(": ")
	}
	if f.Field != "" {
		b.WriteString(f.Field)
		b.WriteString(": ")
	}
	b.WriteString(f.Message)
	return b.String()
}

// ValidationError collects field errors. A nil or empty ValidationError
// means "valid"; use Err() to turn it into a nil-able error.
type ValidationError struct {
	Fields []FieldError
}

// Add appends a field error.
func (v *ValidationError) Add(field, format string, args ...any) {
	v.Fields = append(v.Fields, FieldError{Field: field, Message: fmt.Sprintf(format, args...)})
}

// AddC appends a field error with a stable code and params; the
// formatted message is the English fallback.
func (v *ValidationError) AddC(field string, code FieldCode, params map[string]string, format string, args ...any) {
	v.Fields = append(v.Fields, FieldError{Field: field, Code: code, Params: params, Message: fmt.Sprintf(format, args...)})
}

// AddUnknown records an unknown field, with the closest of the known
// names as a suggestion when one is close enough.
func (v *ValidationError) AddUnknown(field, name string, known []string) {
	fe := FieldError{Field: field, Message: "unknown field", Code: FieldUnknown}
	if s := SuggestField(name, known); s != "" {
		fe.Suggestion = s
		fe.Params = map[string]string{"suggestion": s}
		fe.Message = fmt.Sprintf("unknown field (did you mean %q?)", s)
	}
	v.Fields = append(v.Fields, fe)
}

// Merge appends the errors of other, prefixing their field paths.
func (v *ValidationError) Merge(prefix string, other error) {
	if other == nil {
		return
	}
	var ve *ValidationError
	if errors.As(other, &ve) {
		for _, f := range ve.Fields {
			f.Field = JoinField(prefix, f.Field)
			v.Fields = append(v.Fields, f)
		}
		return
	}
	v.Fields = append(v.Fields, FieldError{Field: prefix, Code: FieldInvalid, Message: other.Error()})
}

// Err returns v as an error, or nil when there are no field errors.
func (v *ValidationError) Err() error {
	if v == nil || len(v.Fields) == 0 {
		return nil
	}
	return v
}

// Error implements error.
func (v *ValidationError) Error() string {
	parts := make([]string, 0, len(v.Fields))
	for _, f := range v.Fields {
		parts = append(parts, f.String())
	}
	sort.Strings(parts)
	return "validation failed: " + strings.Join(parts, "; ")
}

// AsError converts v into an *Error with code validation_failed whose
// details carry the field list.
func (v *ValidationError) AsError() *Error {
	return &Error{
		Code:    CodeValidationFailed,
		Message: v.Error(),
		Hint:    "fix the listed fields and submit again",
		Details: map[string]any{"fields": v.Fields},
		cause:   v,
	}
}

// JoinField joins dotted field paths, skipping empty parts.
func JoinField(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ".")
}
