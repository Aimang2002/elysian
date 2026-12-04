// Package redact replaces credentials in text the API hands out — logs,
// event details, diagnoses (SPEC-0007 3.4) — with [REDACTED:<kind>]. One
// redactor serves all of them, so a rule added here covers every output.
package redact

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// rule is one pattern and the kind it reports.
type rule struct {
	kind string
	re   *regexp.Regexp
	// keep is the number of leading submatches kept as they are (the
	// "password=" part of a key-value pair).
	keep int
}

// builtin are the formats of SPEC-0007 3.4: this project's credential
// prefixes, Bearer headers, OpenAI-style keys, GitHub tokens, AWS access
// keys, JWTs, and the values of password=, token=, secret= pairs.
var builtin = []rule{
	{kind: "ops_credential", re: regexp.MustCompile(`\bops_(?:pat|agt|ses)_[0-9A-Za-z]{8,}`)},
	{kind: "ops_credential", re: regexp.MustCompile(`\bopst_[0-9A-Za-z_-]{8,}`)},
	{kind: "jwt", re: regexp.MustCompile(`\beyJ[0-9A-Za-z_-]{4,}\.[0-9A-Za-z_-]{4,}\.[0-9A-Za-z_-]{4,}`)},
	{kind: "bearer", re: regexp.MustCompile(`(?i)(\bbearer\s+)[0-9A-Za-z._~+/=-]{8,}`), keep: 1},
	{kind: "api_key", re: regexp.MustCompile(`\bsk-[0-9A-Za-z_-]{16,}`)},
	{kind: "github_token", re: regexp.MustCompile(`\bgh[pousr]_[0-9A-Za-z]{20,}`)},
	{kind: "aws_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{kind: "password", re: regexp.MustCompile(`(?i)(\b(?:password|passwd|pwd)["']?\s*[=:]\s*"?)[^\s"'&,;]+`), keep: 1},
	{kind: "token", re: regexp.MustCompile(`(?i)(\b(?:token|access_token|auth_token|api[_-]?key)["']?\s*[=:]\s*"?)[^\s"'&,;]+`), keep: 1},
	{kind: "secret", re: regexp.MustCompile(`(?i)(\b(?:secret|client_secret)["']?\s*[=:]\s*"?)[^\s"'&,;]+`), keep: 1},
}

// Redactor replaces secrets in text. It is safe for concurrent use.
type Redactor struct {
	rules   []rule
	secrets func() ([]string, error)

	mu      sync.Mutex
	cached  []string
	loaded  time.Time
	refresh time.Duration
}

// MinSecretLen is the shortest secrets.yaml value matched verbatim: a
// shorter one ("yes", a port) would blank ordinary text.
const MinSecretLen = 6

// New returns a redactor with the built-in rules, the deployer's extra
// patterns (config.yaml redact.patterns, reported as "custom") and the
// values of secrets (secrets.yaml, read again at most every few seconds;
// nil: none).
func New(patterns []string, secrets func() ([]string, error)) (*Redactor, error) {
	r := &Redactor{rules: append([]rule(nil), builtin...), secrets: secrets, refresh: 5 * time.Second}
	for _, p := range patterns {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("redact pattern %q: %w", p, err)
		}
		r.rules = append(r.rules, rule{kind: "custom", re: re})
	}
	return r, nil
}

func (r *Redactor) secretValues() []string {
	if r == nil || r.secrets == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.loaded.IsZero() && time.Since(r.loaded) < r.refresh {
		return r.cached
	}
	vals, err := r.secrets()
	if err != nil {
		// Keep the last good set rather than none.
		r.loaded = time.Now()
		return r.cached
	}
	var keep []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); len(v) >= MinSecretLen {
			keep = append(keep, v)
		}
	}
	// Longest first, so a secret containing another is replaced whole.
	sort.Slice(keep, func(i, j int) bool { return len(keep[i]) > len(keep[j]) })
	r.cached, r.loaded = keep, time.Now()
	return keep
}

// String redacts one text.
func (r *Redactor) String(s string) string {
	return r.replace(s, func(kind string) string { return "[REDACTED:" + kind + "]" })
}

// replace applies the secrets and the rules to s, writing mark(kind) for
// each match.
func (r *Redactor) replace(s string, mark func(kind string) string) string {
	if r == nil || s == "" {
		return s
	}
	for _, v := range r.secretValues() {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, mark("secret"))
		}
	}
	for _, ru := range r.rules {
		m := mark(ru.kind)
		if ru.keep == 0 {
			s = ru.re.ReplaceAllLiteralString(s, m)
			continue
		}
		s = ru.re.ReplaceAllString(s, "${1}"+strings.ReplaceAll(m, "$", "$$"))
	}
	return s
}

// Mark stands for a value of a service definition that the caller may not
// see (SPEC-0013 B1): an environment variable's value, a secret argument
// of a command line.
const Mark = "<redacted>"

// secretFlag is an option whose value is a secret: --password,
// --db-password, -token, --api-key, --client-secret, --auth ...
var secretFlag = regexp.MustCompile(`(?i)^--?[a-z0-9_.-]*(?:password|passwd|pwd|pass|token|secret|api[_-]?key|access[_-]?key|credentials?|auth)$`)

// urlPassword is the password of a URL's user information.
var urlPassword = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)

// Args returns a copy of a command line with its secret parts replaced
// by Mark: what the rules and secrets.yaml find (keeping the "--password="
// part), the value of a secret-named option (--token X, --db-password=X),
// and the password in a URL (scheme://user:<redacted>@host). Other
// arguments are kept, so the command stays readable.
func (r *Redactor) Args(args []string) []string {
	out := make([]string, len(args))
	mark := func(string) string { return Mark }
	for i, a := range args {
		switch {
		case i > 0 && secretFlag.MatchString(args[i-1]) && !strings.HasPrefix(a, "-"):
			out[i] = Mark
			continue
		case strings.HasPrefix(a, "-") && strings.Contains(a, "="):
			if name, _, _ := strings.Cut(a, "="); secretFlag.MatchString(name) {
				out[i] = name + "=" + Mark
				continue
			}
		}
		a = urlPassword.ReplaceAllString(a, "${1}"+Mark+"@")
		out[i] = r.replace(a, mark)
	}
	return out
}

// CommandLine is Args for a command line kept as one text (a systemd
// unit's ExecStart as shown): split at spaces, cleaned, joined again.
func (r *Redactor) CommandLine(s string) string {
	if s == "" {
		return s
	}
	return strings.Join(r.Args(strings.Split(s, " ")), " ")
}

// Value redacts every string inside a JSON-like value (maps, slices,
// strings); other values are returned as they are.
func (r *Redactor) Value(v any) any {
	if r == nil {
		return v
	}
	switch t := v.(type) {
	case string:
		return r.String(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = r.Value(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = r.Value(x)
		}
		return out
	case []string:
		out := make([]string, len(t))
		for i, x := range t {
			out[i] = r.String(x)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(t))
		for k, x := range t {
			out[k] = r.String(x)
		}
		return out
	}
	return v
}
