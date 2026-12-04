package redact

import (
	"strings"
	"testing"
)

// TestRedact: every built-in format, secrets.yaml values verbatim, extra
// patterns, and text that must stay.
func TestRedact(t *testing.T) {
	r, err := New([]string{`INTERNAL-[0-9]{4}`}, func() ([]string, error) {
		return []string{"fake-onebot-token-9f8e7d", "ab", "  hunter2-from-secrets  "}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ in, secret, kind string }{
		{"auth with ops_pat_AbCdEf0123456789AbCdEf0123456789xYz012 now", "ops_pat_AbCdEf", "ops_credential"},
		{"agent ops_agt_ZZZZZZZZZZZZZZZZZZZZZZZZZZZZZZaaaaaa", "ops_agt_ZZZZ", "ops_credential"},
		{"session ops_ses_0123456789abcdefABCDEF0123456789abcd", "ops_ses_0123", "ops_credential"},
		{"legacy opst_abcdefghijklmnop", "opst_abcdefgh", "ops_credential"},
		{"Authorization: Bearer abcdefghijklmnop.qrst", "abcdefghijklmnop", "bearer"},
		{"OPENAI_API_KEY sk-proj-abcdefghijklmnopqrstuv", "sk-proj-abcdef", "api_key"},
		{"push with ghp_abcdefghijklmnopqrstuvwxyz0123", "ghp_abcdefghij", "github_token"},
		{"aws AKIAIOSFODNN7EXAMPLE done", "AKIAIOSFODNN7EXAMPLE", "aws_key"},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjMifQ.abcdefghijk", "eyJhbGciOiJIUzI1NiJ9", "jwt"},
		{"db password=Pa55word! url", "Pa55word!", "password"},
		{`config "token": "tok-123456"`, "tok-123456", "token"},
		{"TOKEN=xyz987654", "xyz987654", "token"},
		{"client_secret=cs-abcdef", "cs-abcdef", "secret"},
		{"onebot fake-onebot-token-9f8e7d ok", "fake-onebot-token-9f8e7d", "secret"},
		{"pw hunter2-from-secrets!", "hunter2-from-secrets", "secret"},
		{"ticket INTERNAL-1234 here", "INTERNAL-1234", "custom"},
	}
	for _, c := range cases {
		got := r.String(c.in)
		if strings.Contains(got, c.secret) || !strings.Contains(got, "[REDACTED:"+c.kind+"]") {
			t.Errorf("%q -> %q (want %s gone, [REDACTED:%s])", c.in, got, c.secret, c.kind)
		}
	}
	for _, keep := range []string{"listening on 127.0.0.1:8080", "token bucket full", "ab cd", "password reset sent"} {
		if got := r.String(keep); got != keep {
			t.Errorf("%q changed to %q", keep, got)
		}
	}
	v := r.Value(map[string]any{"a": []any{"x password=p4ss y", 3}, "b": map[string]any{"c": "fake-onebot-token-9f8e7d"}}).(map[string]any)
	if s := v["a"].([]any)[0].(string); strings.Contains(s, "p4ss") || v["a"].([]any)[1] != 3 {
		t.Errorf("value %v", v)
	}
	if s := v["b"].(map[string]any)["c"].(string); s != "[REDACTED:secret]" {
		t.Errorf("nested %q", s)
	}
	if _, err := New([]string{"("}, nil); err == nil {
		t.Error("bad pattern accepted")
	}
	var nilR *Redactor
	if nilR.String("password=x") != "password=x" {
		t.Error("nil redactor changed text")
	}
}

// TestArgs: SPEC-0013 B1, the secret arguments of a command line become
// <redacted>; everything else stays readable.
func TestArgs(t *testing.T) {
	r, err := New(nil, func() ([]string, error) { return []string{"value-from-secrets-yaml"}, nil })
	if err != nil {
		t.Fatal(err)
	}
	in := []string{"/usr/bin/bot", "--token", "tok-123", "--db-password=pw-456", "-p", "8080",
		"--api-key", "k-789", "password=pw-0ab", "https://bob:urlpw-1@example.test/x", "--config", "/etc/bot.yaml",
		"sk-abcdefghijklmnopqrstuv", "--name=value-from-secrets-yaml", "--verbose", "--secret", "--debug"}
	got := r.Args(in)
	want := []string{"/usr/bin/bot", "--token", Mark, "--db-password=" + Mark, "-p", "8080",
		"--api-key", Mark, "password=" + Mark, "https://bob:" + Mark + "@example.test/x", "--config", "/etc/bot.yaml",
		Mark, "--name=" + Mark, "--verbose", "--secret", "--debug"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("args\n got %q\nwant %q", got, want)
	}
	if in[2] != "tok-123" {
		t.Fatal("Args changed its input")
	}
	if got := r.CommandLine("/bin/app --token abc --port 1"); got != "/bin/app --token "+Mark+" --port 1" {
		t.Fatalf("command line %q", got)
	}
}
