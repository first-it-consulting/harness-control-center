package control

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// sshUpdate says of an update over ssh what a runner says of its own.
func TestSSHUpdate(t *testing.T) {
	started, ended := time.Now().Add(-time.Minute), time.Now()
	for name, tc := range map[string]struct {
		st   runnerInstallState
		want runner.HarnessUpdate
		ok   bool
	}{
		"an install of the runner": {st: runnerInstallState{Running: true, Log: []string{"Building…"}}},
		"building": {
			st: runnerInstallState{Image: "claude-code", Running: true, Started: started, Log: []string{
				"Uploading the installer to host…", "== cache: 3 of 40 packages already downloaded", "== fetching nodejs"}},
			want: runner.HarnessUpdate{State: "building", Phase: "fetching nodejs", Cached: "cache: 3 of 40 packages already downloaded", At: started}, ok: true,
		},
		"started a moment ago": {
			st:   runnerInstallState{Image: "claude-code", Running: true, Started: started},
			want: runner.HarnessUpdate{State: "building", At: started}, ok: true,
		},
		"failed": {
			st:   runnerInstallState{Image: "claude-code", Finished: true, Ended: ended, Error: "no route to host", Log: []string{"Uploading…"}},
			want: runner.HarnessUpdate{State: "failed", Detail: "no route to host", At: ended}, ok: true,
		},
		"failed with an exit status": {
			st: runnerInstallState{Image: "claude-code", Finished: true, Ended: ended, Error: "update on host: exit status 1",
				Log: []string{"== building the image", "no space left on device"}},
			want: runner.HarnessUpdate{State: "failed", Detail: "no space left on device (update on host: exit status 1)", At: ended}, ok: true,
		},
		"ended well: the runner says so itself": {st: runnerInstallState{Image: "claude-code", Finished: true, Ended: ended}},
	} {
		if got, ok := sshUpdate(tc.st); ok != tc.ok || got != tc.want {
			t.Errorf("%s: %+v %v, want %+v %v", name, got, ok, tc.want, tc.ok)
		}
	}
}

// A page reads one place for every runner: while the Control Center updates
// an image over ssh, that runner's status wears it, the runner itself is not
// shown as being installed, and a failure ends in the update log.
func TestRunnerViewShowsAnUpdateOverSSH(t *testing.T) {
	srv := httptestServer(t, updatePackument)
	pointRegistry(t, srv.URL+"/")
	ts := newTestServer(t)
	f := &updateFake{}
	f.wire(ts)
	release := make(chan error)
	ts.s.installs.runCommand = func(_ context.Context, _, name string, _, _ []string, _ []byte, out io.Writer) error {
		if name == "go" {
			_, _ = io.WriteString(out, "== building the guest\n")
			return <-release
		}
		return nil
	}
	ref := RunnerRef{Name: "agent", SSH: "host"}
	ts.do(http.MethodPost, "/api/runners", ref, nil)
	sayInfo(t, ts, ref)
	if code := ts.do(http.MethodPost, "/api/harness-catalog/claude-code/update", map[string]any{"runner": "agent", "action": "update"}, nil); code != http.StatusAccepted {
		t.Fatalf("update: %d", code)
	}
	var v RunnerView
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		v = RunnerView{}
		ts.do(http.MethodGet, "/api/runners/agent", nil, &v)
		if v.Status != nil && v.Status.HarnessUpdates["claude-code"].Phase == "building the guest" {
			break
		}
	}
	if v.Status == nil || v.Status.HarnessUpdates["claude-code"].State != "building" || v.Status.HarnessUpdates["claude-code"].Phase != "building the guest" {
		t.Fatalf("the update does not show: %+v", v)
	}
	if v.Installing != nil {
		t.Errorf("the runner wears an install: %+v", v.Installing)
	}
	var all []RunnerView
	if ts.do(http.MethodGet, "/api/runners", nil, &all); len(all) != 1 || all[0].Status == nil || all[0].Status.HarnessUpdates["claude-code"].State != "building" {
		t.Errorf("the list does not show it: %+v", all)
	}
	release <- context.DeadlineExceeded
	waitRunnerInstall(t, ts, "agent")
	v = RunnerView{}
	ts.do(http.MethodGet, "/api/runners/agent", nil, &v)
	u := v.Status.HarnessUpdates["claude-code"]
	if u.State != "failed" || !strings.Contains(u.Detail, "hcc-guest") {
		t.Errorf("the failure shows as %+v", u)
	}
	ev := v.Status.HarnessUpdateEvents
	if len(ev) == 0 || ev[len(ev)-1].State != "failed" || ev[len(ev)-1].To != "2.1.354" || ev[len(ev)-1].By != "owner" {
		t.Errorf("the update log says %+v", ev)
	}
}
