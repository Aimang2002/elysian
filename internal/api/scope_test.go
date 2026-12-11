package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Aimang2002/elysian/internal/auth"
	"github.com/Aimang2002/elysian/internal/core"
)

// TestScopedJobsAndEvents (SPEC-0013 B4): a token limited to one unit gets
// 404 for a job on another unit, and its event stream (live and replayed)
// carries only events of its unit and the job events of its unit's jobs,
// never events of other units or events that belong to no unit. A token
// that reads every unit still gets those.
func TestScopedJobsAndEvents(t *testing.T) {
	e := newEnv(t, nil)
	admin := e.admin()
	for _, n := range []string{"mine", "other"} {
		if j := admin.submit("POST", "/units", unitYAML(t, n, false, ""), nil); j["state"] != "succeeded" {
			t.Fatalf("create %s: %v", n, j)
		}
	}
	_, secret, err := e.app.Auth.CreateToken(t.Context(), auth.TokenRequest{Name: "scoped", Statements: []core.Statement{{
		Permissions: []core.Permission{core.PermUnitsRead, core.PermJobsRead, core.PermUnitsControl},
		Resources:   core.Resources{Units: []string{"local/process/mine"}}, Effect: core.EffectAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	scoped := e.client(secret)
	wide := e.client(e.token(core.ScopeRead, core.TokenKindToken))

	start := func(name string) string {
		r := admin.do("POST", "/units/local/process/"+name+"/actions/start", map[string]any{"reason": "t"}, nil)
		if r.status != http.StatusAccepted {
			t.Fatalf("start %s: %d %s", name, r.status, r.raw)
		}
		id := r.body["id"].(string)
		admin.waitJob(id)
		return id
	}
	// The scoped stream is open while the jobs run (live events) ...
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	live, st := scoped.openSSE(ctx, "/events/stream", nil)
	if st != 200 {
		t.Fatalf("stream %d", st)
	}
	time.Sleep(200 * time.Millisecond)
	jobMine, jobOther := start("mine"), start("other")

	if r := scoped.do("GET", "/jobs/"+jobOther, nil, nil); r.status != http.StatusNotFound {
		t.Fatalf("scoped token read a job outside its scope: %d %s", r.status, r.raw)
	}
	if r := scoped.do("GET", "/jobs/"+jobMine, nil, nil); r.status != http.StatusOK {
		t.Fatalf("scoped token cannot read its job: %d %s", r.status, r.raw)
	}
	if r := wide.do("GET", "/jobs/"+jobOther, nil, nil); r.status != http.StatusOK {
		t.Fatalf("read token cannot read a job: %d", r.status)
	}

	// ... and a second one replays them from the store.
	rctx, rcancel := context.WithCancel(context.Background())
	defer rcancel()
	replayed, _ := scoped.openSSE(rctx, "/events/stream", map[string]string{"Last-Event-ID": "1"})
	wideCh, _ := wide.openSSE(rctx, "/events/stream", map[string]string{"Last-Event-ID": "1"})

	check := func(name string, ch <-chan sseEvent) {
		t.Helper()
		var mineSeen, jobSeen bool
		deadline := time.After(1500 * time.Millisecond)
		for {
			select {
			case ev, ok := <-ch:
				if !ok {
					t.Fatalf("%s: stream closed", name)
				}
				if ev.typ == "comment" || ev.typ == "stream.reset" {
					continue
				}
				var data struct {
					Unit  string `json:"unit"`
					JobID string `json:"job_id"`
					Data  struct {
						Targets []string `json:"targets"`
					} `json:"data"`
				}
				_ = json.Unmarshal([]byte(ev.data), &data)
				switch {
				case strings.Contains(ev.data, "local/process/other"):
					t.Errorf("%s: event about the other unit: %s %s", name, ev.typ, ev.data)
				case data.Unit == "" && (data.JobID == "" || strings.Join(data.Data.Targets, ",") != "local/process/mine"):
					t.Errorf("%s: event that belongs to no unit of its scope: %s %s", name, ev.typ, ev.data)
				case data.Unit == "local/process/mine":
					mineSeen = true
				}
				if data.JobID == jobMine && strings.HasPrefix(ev.typ, "job.") {
					jobSeen = true
				}
			case <-deadline:
				if !mineSeen || !jobSeen {
					t.Errorf("%s: missing its own events (unit %v, job %v)", name, mineSeen, jobSeen)
				}
				return
			}
		}
	}
	check("live", live)
	check("replay", replayed)

	// The token that reads every unit sees the rest: the other unit and
	// events of no unit (the units were created by apply jobs, and the
	// boot started).
	var other, unitless bool
	deadline := time.After(1500 * time.Millisecond)
	for !(other && unitless) {
		select {
		case ev := <-wideCh:
			other = other || strings.Contains(ev.data, "local/process/other")
			unitless = unitless || (ev.typ != "comment" && !strings.Contains(ev.data, `"unit":`))
		case <-deadline:
			t.Fatalf("wide token: other %v, unit-less %v", other, unitless)
		}
	}
}
