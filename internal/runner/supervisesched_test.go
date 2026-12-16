package runner

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/sandbox"
)

// A supervisor on a schedule is the common case: watch the inbox every hour. The
// schedule carries the whole bundle, so the runs it starts are made of the
// documents a person read when they set it up - not of whatever the library
// holds under those names by the third week.

// supSchedDoc is a supervisor with one agent, on a schedule. The second agent
// carries a target when secondTarget is set, because a bundle meant for another
// runner must not be accepted here.
func supSchedDoc(trigger, secondTarget string) []byte {
	target := ""
	if secondTarget != "" {
		target = "  target: " + secondTarget + "\n"
	}
	return []byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch over them\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n  supervise: {maxStarts: 3}\n  trigger: " + trigger + "\n" +
		"---\napiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n  supervisor: boss\n" + target)
}

// schedEnvWithEgress is the schedule test env with an egress factory, which a
// supervisor needs for its model. It builds the runner itself because the
// schedules are read while the runner is built: setting the factory afterwards
// would leave a stored bundle paused for want of network.
func schedEnvWithEgress(t *testing.T) *schedEnv {
	t.Helper()
	clock := &fakeClock{}
	clock.set("2026-10-25 10:30")
	return schedEnvAt(t, clock, newMemStore(), &memSchedules{m: map[string]Schedule{}})
}

func schedEnvAt(t *testing.T, clock *fakeClock, jobs *memStore, scheds *memSchedules) *schedEnv {
	t.Helper()
	p := newFakeProvider()
	var n atomic.Int32
	r, err := New(Config{
		Provider: p, Images: []string{"base", "claude-code"}, Now: clock.Now, Store: jobs, ScheduleStore: scheds,
		Egress: func(EgressJob) (sandbox.Proxy, error) { return nopProxy{}, nil },
		NewID:  func() string { return fmt.Sprintf("id-%d-%d", time.Now().UnixNano(), n.Add(1)) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	return &schedEnv{t: t, r: r, p: p, clock: clock, jobs: jobs, scheds: scheds}
}

func TestSupervisorScheduleRunsItsBundle(t *testing.T) {
	e := schedEnvWithEgress(t)
	s, err := e.r.AddSchedule(supSchedDoc("{schedule: '0 * * * *'}", ""))
	if err != nil {
		t.Fatalf("a supervisor schedule was refused: %v", err)
	}
	if s.Harness != "boss" {
		t.Errorf("schedule harness = %q, want boss", s.Harness)
	}
	e.at("2026-10-25 11:00")
	s2, ok := e.r.GetSchedule(s.ID)
	if !ok || s2.Runs != 1 || s2.LastJob == "" {
		t.Fatalf("the schedule did not run: %+v", s2)
	}
	got := e.r.Supervised(s2.LastJob)
	if strings.Join(got, ",") != "worker" {
		t.Errorf("the run it started supervises %q, want the bundle's worker", got)
	}
}

// TestSupervisorScheduleRefusesAnotherTarget: the bundle is checked when the
// schedule is made, not at three in the morning when it fires and nobody is
// watching.
func TestSupervisorScheduleRefusesAnotherTarget(t *testing.T) {
	e := schedEnvWithEgress(t)
	_, err := e.r.AddSchedule(supSchedDoc("{schedule: '0 * * * *'}", "server:other-box"))
	if err == nil {
		t.Fatal("a bundle with an agent for another runner was accepted")
	}
	if !strings.Contains(err.Error(), "server:other-box") {
		t.Errorf("the refusal does not name the target:\n%v", err)
	}
}

// supSchedImgDoc is the same pair with the agent on an image of its own,
// so a runner can lose the agent's image while keeping the supervisor's -
// which is how the re-checks show they re-check the whole bundle.
func supSchedImgDoc() []byte {
	return []byte("apiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: boss}\nspec:\n" +
		"  runtime: claude-code\n  prompt: watch over them\n" +
		"  model: {name: m, endpoint: 'https://api.example', credential: modelkey}\n" +
		"  permissions:\n    credentials: [modelkey]\n    network:\n      egress:\n        - {host: api.example, ports: [443]}\n" +
		"  session: {}\n  supervise: {maxStarts: 3}\n  trigger: {schedule: '0 * * * *'}\n" +
		"---\napiVersion: hcc/v1alpha1\nkind: Harness\nmetadata: {name: worker}\nspec:\n" +
		"  runtime: claude-code\n  prompt: work\n  sandbox: {image: extra}\n" +
		"  model: {name: m, endpoint: 'https://api.example'}\n" +
		"  permissions: {network: {egress: [{host: api.example, ports: [443]}]}}\n  supervisor: boss\n")
}

// TestSupervisorScheduleRechecksItsAgents: the runner's images are re-checked
// for every run, agents included. A supervisor whose agent's image was
// removed pauses instead of starting a run that cannot start.
func TestSupervisorScheduleRechecksItsAgents(t *testing.T) {
	e := schedEnvWithEgress(t)
	e.r.cfg.Images = []string{"base", "claude-code", "extra"} // both fit when the schedule is made
	s, err := e.r.AddSchedule(supSchedImgDoc())
	if err != nil {
		t.Fatalf("a schedule that fits was refused: %v", err)
	}
	e.r.cfg.Images = []string{"base", "claude-code"} // the agent's image was removed
	e.at("2026-10-25 11:00")
	got, ok := e.r.GetSchedule(s.ID)
	if !ok || got.State != SchedulePaused || !strings.Contains(got.Message, "extra") {
		t.Fatalf("after the agent's image was removed: %+v", got)
	}
	if n := len(e.r.List()); n != 0 {
		t.Errorf("the schedule started %d runs it could not support", n)
	}
}

// TestSupervisorSchedulePausedOnLoad: a stored bundle is checked whole when
// the runner starts, and the pause says which agent no longer fits.
func TestSupervisorSchedulePausedOnLoad(t *testing.T) {
	clock := &fakeClock{}
	clock.set("2026-10-25 10:30")
	scheds := &memSchedules{m: map[string]Schedule{
		"sch-1": {ID: "sch-1", Harness: "boss", Cron: "0 * * * *", State: ScheduleActive, Document: supSchedImgDoc()},
	}}
	// This runner never had the agent's image.
	e := schedEnvAt(t, clock, newMemStore(), scheds)
	got, ok := e.r.GetSchedule("sch-1")
	if !ok {
		t.Fatal("the schedule did not come back")
	}
	if got.State != SchedulePaused || !strings.Contains(got.Message, "its agent worker") {
		t.Fatalf("a bundle whose agent does not fit loaded as: %+v", got)
	}
}

// TestSupervisorScheduleSurvivesARestart: the stored document is what is
// re-read, so a schedule keeps the catalog it was created with.
func TestSupervisorScheduleSurvivesARestart(t *testing.T) {
	e := schedEnvWithEgress(t)
	s, err := e.r.AddSchedule(supSchedDoc("{schedule: '0 * * * *'}", ""))
	if err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{}
	clock.set("2026-10-25 10:45")
	e2 := schedEnvAt(t, clock, newMemStore(), e.scheds)
	got, ok := e2.r.GetSchedule(s.ID)
	if !ok {
		t.Fatal("the schedule did not come back")
	}
	if got.State != ScheduleActive {
		t.Fatalf("the reloaded schedule is %s: %s", got.State, got.Message)
	}
	e2.at("2026-10-25 11:00")
	if got, _ = e2.r.GetSchedule(s.ID); got.Runs != 1 || got.LastJob == "" {
		t.Fatalf("the reloaded schedule did not run: %+v", got)
	}
	if names := e2.r.Supervised(got.LastJob); strings.Join(names, ",") != "worker" {
		t.Errorf("the reloaded schedule supervises %q, want the catalog it was created with", names)
	}
}
