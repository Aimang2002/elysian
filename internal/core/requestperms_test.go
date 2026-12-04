package core

import (
	"slices"
	"testing"
)

// TestRequestPermissions (SPEC-0014 2.3): a combined request needs the
// permissions of each of its parts.
func TestRequestPermissions(t *testing.T) {
	on, off := true, false
	for _, c := range []struct {
		req  JobRequest
		want []Permission
	}{
		{JobRequest{Action: ActionStart}, []Permission{PermUnitsControl}},
		{JobRequest{Action: ActionStart, SetEnabled: &on}, []Permission{PermUnitsControl, PermUnitsStop}},
		{JobRequest{Action: ActionStop, SetEnabled: &off}, []Permission{PermUnitsStop}},
		{JobRequest{Action: ActionApply}, []Permission{PermUnitsEdit}},
		{JobRequest{Action: ActionApply, RestartAfter: true}, []Permission{PermUnitsEdit, PermUnitsControl}},
		{JobRequest{Action: ActionDelete}, []Permission{PermUnitsDelete}},
	} {
		if got := RequestPermissions(c.req); !slices.Equal(got, c.want) {
			t.Errorf("%s set_enabled=%v restart_after=%v: %v, want %v", c.req.Action, c.req.SetEnabled, c.req.RestartAfter, got, c.want)
		}
	}
	// Side effects (SPEC-0014 supplement) add their actions' permissions.
	for _, c := range []struct {
		req     JobRequest
		effects []Action
		want    []Permission
	}{
		{JobRequest{Action: ActionApply}, []Action{ActionEnable, ActionStart}, []Permission{PermUnitsEdit, PermUnitsStop, PermUnitsControl}},
		{JobRequest{Action: ActionApply, RestartAfter: true}, []Action{ActionDisable}, []Permission{PermUnitsEdit, PermUnitsControl, PermUnitsStop}},
		{JobRequest{Action: ActionDelete}, []Action{ActionStop}, []Permission{PermUnitsDelete, PermUnitsStop}},
	} {
		if got := RequestPermissions(c.req, c.effects...); !slices.Equal(got, c.want) {
			t.Errorf("%s effects %v: %v, want %v", c.req.Action, c.effects, got, c.want)
		}
	}
}
