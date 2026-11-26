package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParseUnitID(t *testing.T) {
	cases := []struct {
		in      string
		want    UnitID
		wantErr bool
	}{
		{in: "local/process/klein", want: UnitID{"local", "process", "klein"}},
		{in: "local/systemd-user/bticket-monitor", want: UnitID{"local", "systemd-user", "bticket-monitor"}},
		{in: "vps1/docker/napcat.v2_x", want: UnitID{"vps1", "docker", "napcat.v2_x"}},
		{in: "local/process", wantErr: true},
		{in: "local/process/klein/x", wantErr: true},
		{in: "Local/process/klein", wantErr: true},
		{in: "local/process/-klein", wantErr: true},
		{in: "local/process/kl ein", wantErr: true},
		{in: "local//klein", wantErr: true},
		{in: "local/process/" + strings.Repeat("a", 64), wantErr: true},
		{in: "", wantErr: true},
	}
	for _, c := range cases {
		got, err := ParseUnitID(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseUnitID(%q) succeeded, want error", c.in)
			} else if !IsCode(err, CodeInvalidArgument) {
				t.Errorf("ParseUnitID(%q) code = %s", c.in, CodeOf(err))
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("ParseUnitID(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
		if got.String() != c.in {
			t.Errorf("String() = %q, want %q", got.String(), c.in)
		}
	}
}

func TestUnitIDText(t *testing.T) {
	id := UnitID{"local", "process", "klein"}
	b, err := json.Marshal(map[string]UnitID{"id": id})
	if err != nil || string(b) != `{"id":"local/process/klein"}` {
		t.Fatalf("marshal = %s, %v", b, err)
	}
	var back map[string]UnitID
	if err := json.Unmarshal(b, &back); err != nil || back["id"] != id {
		t.Fatalf("unmarshal = %v, %v", back, err)
	}
	if err := json.Unmarshal([]byte(`{"id":"bad"}`), &back); err == nil {
		t.Fatal("unmarshal of a bad id succeeded")
	}
}

func TestComputeSync(t *testing.T) {
	cases := []struct {
		name string
		in   SyncInput
		want Sync
	}{
		{"running healthy", SyncInput{Intent: IntentRunning, Phase: PhaseRunning, Health: HealthHealthy}, SyncOK},
		{"running no probe", SyncInput{Intent: IntentRunning, Phase: PhaseRunning, Health: HealthDisabled}, SyncOK},
		{"running health pending", SyncInput{Intent: IntentRunning, Phase: PhaseRunning, Health: HealthUnknown}, SyncConverging},
		{"running unhealthy", SyncInput{Intent: IntentRunning, Phase: PhaseRunning, Health: HealthUnhealthy}, SyncDrifted},
		{"should run but stopped", SyncInput{Enabled: true, Intent: IntentRunning, Phase: PhaseStopped, Health: HealthDisabled}, SyncDrifted},
		{"should run but failed", SyncInput{Intent: IntentRunning, Phase: PhaseFailed}, SyncDrifted},
		{"should run but exited", SyncInput{Intent: IntentRunning, Phase: PhaseExited}, SyncDrifted},
		{"oneshot completed", SyncInput{Intent: IntentRunning, Phase: PhaseExited, Completed: true}, SyncOK},
		{"should run unknown", SyncInput{Intent: IntentRunning, Phase: PhaseUnknown}, SyncDrifted},
		{"starting", SyncInput{Intent: IntentRunning, Phase: PhaseStarting}, SyncConverging},
		{"backoff", SyncInput{Intent: IntentRunning, Phase: PhaseBackoff}, SyncConverging},
		{"stopping", SyncInput{Intent: IntentStopped, Phase: PhaseStopping}, SyncConverging},
		{"held", SyncInput{Enabled: true, Intent: IntentStopped, Phase: PhaseStopped}, SyncHeld},
		{"held after exit", SyncInput{Enabled: true, Intent: IntentStopped, Phase: PhaseExited}, SyncHeld},
		{"stopped not enabled", SyncInput{Enabled: false, Intent: IntentStopped, Phase: PhaseStopped}, SyncOK},
		{"runs but should not", SyncInput{Enabled: false, Intent: IntentStopped, Phase: PhaseRunning}, SyncDrifted},
	}
	for _, c := range cases {
		if got := ComputeSync(c.in); got != c.want {
			t.Errorf("%s: ComputeSync(%+v) = %s, want %s", c.name, c.in, got, c.want)
		}
	}
}

func TestDurationText(t *testing.T) {
	var d Duration
	if err := d.UnmarshalText([]byte("1m30s")); err != nil || d.D() != 90*time.Second {
		t.Fatalf("got %v, %v", d, err)
	}
	for _, bad := range []string{"abc", "-1s", "10"} {
		if err := d.UnmarshalText([]byte(bad)); err == nil {
			t.Errorf("UnmarshalText(%q) succeeded", bad)
		}
	}
	b, _ := d.MarshalText()
	if string(b) != "1m30s" {
		t.Errorf("MarshalText = %s", b)
	}
}

func TestSpecMarshalJSONFlattensConfig(t *testing.T) {
	s := Spec{Provider: "process", Enabled: true, Config: map[string]any{"process": map[string]any{"command": []any{"sleep", "1"}}},
		Health: &HealthSpec{Type: "tcp", Config: map[string]any{"port": 80}}}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["process"]; !ok {
		t.Errorf("process section missing: %s", b)
	}
	if h := m["health"].(map[string]any); h["port"] != float64(80) {
		t.Errorf("health port missing: %s", b)
	}
}

func TestErrors(t *testing.T) {
	base := Errorf(CodeUnitBusy, "unit %s busy", "x").WithHint("retry later").WithDetail("job", "j1")
	wrapped := fmt.Errorf("submit: %w", base)
	if CodeOf(wrapped) != CodeUnitBusy || !IsCode(wrapped, CodeUnitBusy) {
		t.Fatalf("CodeOf = %s", CodeOf(wrapped))
	}
	if e := AsError(wrapped); e.Hint != "retry later" || e.Details["job"] != "j1" {
		t.Fatalf("AsError = %+v", e)
	}
	if CodeOf(errors.New("plain")) != CodeInternal {
		t.Fatal("plain error should be internal")
	}
	var v ValidationError
	if v.Err() != nil {
		t.Fatal("empty validation error must be nil")
	}
	v.Add("process.command", "required")
	var inner ValidationError
	inner.Add("delay", "bad")
	v.Merge("process.restart", inner.Err())
	err := v.Err()
	if CodeOf(err) != CodeValidationFailed {
		t.Fatalf("code = %s", CodeOf(err))
	}
	if !strings.Contains(err.Error(), "process.restart.delay: bad") {
		t.Fatalf("merged path missing: %v", err)
	}
	if fe := AsError(err).Details["fields"].([]FieldError); len(fe) != 2 {
		t.Fatalf("fields = %v", fe)
	}
}

func TestRegistry(t *testing.T) {
	r := NewRegistry[int]("probe")
	if err := r.Register("tcp", 1); err != nil {
		t.Fatal(err)
	}
	if err := r.Register("tcp", 2); !IsCode(err, CodeAlreadyExists) {
		t.Fatalf("duplicate register: %v", err)
	}
	if err := r.Register("", 2); !IsCode(err, CodeInvalidArgument) {
		t.Fatalf("empty name: %v", err)
	}
	_ = r.Register("http", 3)
	if v, err := r.Lookup("tcp"); err != nil || v != 1 {
		t.Fatalf("lookup = %v, %v", v, err)
	}
	if _, err := r.Lookup("grpc"); !IsCode(err, CodeNotFound) {
		t.Fatalf("lookup missing: %v", err)
	}
	if got := strings.Join(r.Names(), ","); got != "http,tcp" {
		t.Fatalf("names = %s", got)
	}
}

type fakeProvider struct{}

func (fakeProvider) Kind() string                                           { return "fake" }
func (fakeProvider) Validate(RawSpec) error                                 { return nil }
func (fakeProvider) Schema() JSONSchema                                     { return nil }
func (fakeProvider) Observe(context.Context, Ref) (Observation, error)      { return Observation{}, nil }
func (fakeProvider) Start(context.Context, Ref, StartOptions) error         { return nil }
func (fakeProvider) Stop(context.Context, Ref, StopOptions) error           { return nil }
func (fakeProvider) Logs(context.Context, Ref, LogQuery) (LogStream, error) { return nil, nil }

type limitedProvider struct{ fakeProvider }

func (limitedProvider) DeniedCapabilities(Ref) []Capability {
	return []Capability{CapStart, CapStop, CapRestart}
}

func TestUnitCapabilities(t *testing.T) {
	caps := UnitCapabilities(fakeProvider{}, Ref{})
	for _, c := range []Capability{CapStart, CapStop, CapRestart, CapLogs, CapEdit, CapDelete} {
		if !caps.Has(c) {
			t.Errorf("missing %s in %v", c, caps)
		}
	}
	if caps.Has(CapStats) || caps.Has(CapExec) {
		t.Errorf("unexpected caps %v", caps)
	}
	limited := UnitCapabilities(limitedProvider{}, Ref{})
	if limited.Has(CapStart) || !limited.Has(CapLogs) {
		t.Errorf("limited caps %v", limited)
	}
}

func TestActionRisk(t *testing.T) {
	cases := []struct {
		a    Action
		n    int
		want Risk
	}{
		{ActionStart, 1, RiskR1},
		{ActionRestart, 1, RiskR1},
		{ActionStop, 1, RiskR2},
		{ActionStart, 3, RiskR2},
		{ActionApply, 1, RiskR3},
		{Action("unknown"), 1, RiskR3},
	}
	for _, c := range cases {
		if got := ActionRisk(c.a, c.n); got != c.want {
			t.Errorf("ActionRisk(%s,%d) = %s, want %s", c.a, c.n, got, c.want)
		}
	}
}

func TestPrincipalContext(t *testing.T) {
	ctx := context.Background()
	if _, ok := PrincipalFrom(ctx); ok {
		t.Fatal("empty context has a principal")
	}
	p := Principal{Kind: PrincipalToken, ID: "t1", Scopes: []Scope{ScopeRead}}
	got, ok := PrincipalFrom(WithPrincipal(ctx, p))
	if !ok || got.String() != "token:t1" || !got.HasScope(ScopeRead) || got.HasScope(ScopeAdmin) {
		t.Fatalf("got %+v %v", got, ok)
	}
}

func TestRiskText(t *testing.T) {
	for _, r := range []Risk{RiskR0, RiskR1, RiskR2, RiskR3, RiskForbidden} {
		b, _ := r.MarshalText()
		var back Risk
		if err := back.UnmarshalText(b); err != nil || back != r {
			t.Errorf("round trip %s: %v %v", r, back, err)
		}
	}
	var r Risk
	if err := r.UnmarshalText([]byte("R9")); err == nil {
		t.Error("R9 accepted")
	}
}

func TestUnitJSONRoundTrip(t *testing.T) {
	in := `{"apiVersion":"ops/v1","kind":"Unit","metadata":{"name":"web"},"spec":{"provider":"process","enabled":true,
		"health":{"type":"tcp","port":8080,"interval":"5s"},"process":{"command":["sleep","1"],"logs":{"keep":2},"ratio":1.5}}}`
	var u Unit
	if err := json.Unmarshal([]byte(in), &u); err != nil {
		t.Fatal(err)
	}
	proc := u.Spec.Config["process"].(map[string]any)
	if proc["logs"].(map[string]any)["keep"] != 2 || proc["ratio"] != 1.5 {
		t.Fatalf("numbers not normalized: %#v", proc)
	}
	if u.Spec.Health.Config["port"] != 8080 || u.Spec.Health.Interval.D() != 5*time.Second || !u.Spec.Enabled {
		t.Fatalf("health %+v", u.Spec.Health)
	}
	b, _ := json.Marshal(u)
	var back Unit
	if err := json.Unmarshal(b, &back); err != nil || back.Spec.Config["process"] == nil {
		t.Fatalf("round trip: %s %v", b, err)
	}
}

func TestSuggestField(t *testing.T) {
	known := []string{"command", "cwd", "env", "env_file", "runtime", "restart", "stop", "logs", "type", "runner"}
	cases := map[string]string{"comand": "command", "Command": "command", "cmd": "cwd", "envfile": "env_file", "restrat": "restart", "zzzzzz": "", "ev": "env"}
	for in, want := range cases {
		if got := SuggestField(in, known); got != want {
			t.Errorf("SuggestField(%q) = %q, want %q", in, got, want)
		}
	}
	var v ValidationError
	v.AddUnknown("spec.process.comand", "comand", known)
	if v.Fields[0].Suggestion != "command" || !strings.Contains(v.Fields[0].Message, `did you mean "command"`) {
		t.Fatalf("%+v", v.Fields[0])
	}
	if ComputeSync(SyncInput{Intent: IntentRunning, Phase: PhaseRunning, Health: HealthStarting}) != SyncConverging {
		t.Fatal("starting health must be converging")
	}
}

func TestFieldErrorCodes(t *testing.T) {
	v := &ValidationError{}
	v.AddUnknown("spec.process.comand", "comand", []string{"command", "cwd"})
	v.AddC("spec.process.logs.keep", FieldRange, P("min", "0", "max", "100"), "must be between 0 and 100")
	f := v.Fields
	if f[0].Code != FieldUnknown || f[0].Params["suggestion"] != "command" {
		t.Fatalf("unknown field: %+v", f[0])
	}
	if f[1].Code != FieldRange || f[1].Params["max"] != "100" || f[1].Message == "" {
		t.Fatalf("range: %+v", f[1])
	}
}

type plainProvider struct{ kind string }

func (p plainProvider) Kind() string         { return p.kind }
func (plainProvider) Validate(RawSpec) error { return nil }
func (plainProvider) Schema() JSONSchema     { return nil }
func (plainProvider) Observe(context.Context, Ref) (Observation, error) {
	return Observation{}, nil
}
func (plainProvider) Start(context.Context, Ref, StartOptions) error { return nil }
func (plainProvider) Stop(context.Context, Ref, StopOptions) error   { return nil }

type declaredProvider struct{ plainProvider }

func (declaredProvider) Display() Display {
	return Display{Code: "SYSD", Title: "系统服务", Icon: "cog", Order: 30}
}

func TestDisplayOf(t *testing.T) {
	if got := DisplayOf(declaredProvider{plainProvider{"systemd"}}); got != (Display{Code: "SYSD", Title: "系统服务", Icon: "cog", Order: 30}) {
		t.Fatalf("declared display not used: %+v", got)
	}
	for kind, want := range map[string]Display{
		"fake":       {Code: "FAKE", Title: "fake", Order: DisplayDefaultOrder},
		"kubernetes": {Code: "KUBERN", Title: "kubernetes", Order: DisplayDefaultOrder},
	} {
		if got := DisplayOf(plainProvider{kind}); got != want {
			t.Errorf("%s: %+v, want %+v", kind, got, want)
		}
	}
}

func TestAllActionsIsComplete(t *testing.T) {
	// Every action that has a risk entry is listed; the list has no duplicates.
	seen := map[Action]bool{}
	for _, a := range AllActions() {
		if seen[a] {
			t.Errorf("%s listed twice", a)
		}
		seen[a] = true
	}
	for _, a := range []Action{ActionStart, ActionStop, ActionRestart, ActionApply, ActionDelete, ActionEnable, ActionDisable, ActionBootPush, ActionBootPull, ActionBootStart, ActionAdopt, ActionIgnore, ActionUnignore} {
		if !seen[a] {
			t.Errorf("%s missing from AllActions", a)
		}
	}
}
