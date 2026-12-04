//go:build unix

package control

import (
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// providersJSON is the catalog the Settings page sends: lab on or off,
// anth always on.
func providersJSON(labOff bool) map[string]any {
	return map[string]any{"providers": []map[string]any{
		{"name": "lab", "type": "ollama", "url": "http://lab.lan:11434", "disabled": labOff},
		{"name": "anth", "type": "anthropic", "url": "https://api.anthropic.com"},
	}}
}

func TestSwitchingAConnectionPausesItsSchedules(t *testing.T) {
	ts := newTestServer(t)
	sock, r := startSessionRunnerJob(t)
	ts.addRunner(t, "loc", sock)
	ts.setProviders(t, strings.Replace(offProviders, "    disabled: true\n", "", 1)) // lab on

	add := func(name, endpoint string) string {
		t.Helper()
		sc, err := r.AddSchedule([]byte(atEndpoint(name, endpoint) + "  trigger: {schedule: '0 4 * * *'}\n"))
		if err != nil {
			t.Fatal(err)
		}
		return sc.ID
	}
	labID := add("nightly", "http://lab.lan:11434")
	mineID := add("by-hand", "http://lab.lan:11434")
	anthID := add("cloud", "https://api.anthropic.com")
	// A person paused this one: switching the connection on must not
	// resume it.
	if err := r.PauseSchedule(mineID); err != nil {
		t.Fatal(err)
	}
	state := func(id string) string {
		t.Helper()
		sc, ok := r.GetSchedule(id)
		if !ok {
			t.Fatalf("schedule %s gone", id)
		}
		return sc.State
	}

	// Switch lab off: its active schedule pauses, the others stay.
	var out struct {
		Schedules ScheduleSync `json:"schedules"`
	}
	if code := ts.do(http.MethodPut, "/api/providers", providersJSON(true), &out); code != http.StatusOK {
		t.Fatalf("switch off: %d", code)
	}
	if out.Schedules.Paused != 1 || len(out.Schedules.Errors) != 0 {
		t.Errorf("switch off answered %+v, want one paused", out.Schedules)
	}
	if state(labID) != runner.SchedulePaused || state(anthID) != runner.ScheduleActive || state(mineID) != runner.SchedulePaused {
		t.Errorf("after off: lab %s, anth %s, by hand %s", state(labID), state(anthID), state(mineID))
	}
	if fi, err := os.Stat(ts.s.pausedPath()); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the record of paused schedules: %v %v", fi, err)
	}

	// Saving again with lab still off pauses nothing twice.
	if code := ts.do(http.MethodPut, "/api/providers", providersJSON(true), &out); code != http.StatusOK || out.Schedules.Paused != 0 {
		t.Errorf("save again: %d %+v", code, out.Schedules)
	}

	// Resuming it by hand while lab is off is a start: refused.
	var res map[string]any
	if code := ts.do(http.MethodPost, "/api/runners/loc/schedules/"+labID+"/resume", nil, &res); code != http.StatusConflict {
		t.Errorf("resume at an off connection: %d %v", code, res)
	}
	if got, _ := res["error"].(string); !strings.Contains(got, "nightly uses the connection lab, which is switched off") {
		t.Errorf("resume refused with %q", got)
	}
	// A schedule at a connection that is on resumes as before.
	if err := r.PauseSchedule(anthID); err != nil {
		t.Fatal(err)
	}
	if code := ts.do(http.MethodPost, "/api/runners/loc/schedules/"+anthID+"/resume", nil, &res); code != http.StatusOK {
		t.Errorf("resume at an on connection: %d %v", code, res)
	}

	// Switch lab on: exactly the schedule it paused resumes.
	if code := ts.do(http.MethodPut, "/api/providers", providersJSON(false), &out); code != http.StatusOK {
		t.Fatalf("switch on: %d", code)
	}
	if out.Schedules.Resumed != 1 {
		t.Errorf("switch on answered %+v, want one resumed", out.Schedules)
	}
	if state(labID) != runner.ScheduleActive || state(mineID) != runner.SchedulePaused {
		t.Errorf("after on: lab %s, by hand %s", state(labID), state(mineID))
	}
	if m := ts.s.loadPaused(); len(m) != 0 {
		t.Errorf("the record kept %v after switching on", m)
	}
}
