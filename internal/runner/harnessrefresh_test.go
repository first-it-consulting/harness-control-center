package runner

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeImages is the runner's image directory: what the manifest of an image
// says now, and which file says it.
type fakeImages struct {
	mu      sync.Mutex
	version string
	stamp   string
	gone    bool
}

func (f *fakeImages) set(version, stamp string, gone bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.version, f.stamp, f.gone = version, stamp, gone
}

func (f *fakeImages) read(string) ([]HarnessVersion, string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return nil, "", false
	}
	return []HarnessVersion{{Name: "claude-code", Version: f.version, Manifest: true}}, f.stamp, true
}

func refreshRunner(t *testing.T, disk *fakeImages, change func(*Config)) *Runner {
	t.Helper()
	cfg := Config{
		Provider: &fakeProvider{}, Images: []string{"claude-code"},
		Harnesses:        map[string][]HarnessVersion{"claude-code": {{Name: "claude-code", Version: "2.1.353", Manifest: true}}},
		HarnessRead:      disk.read,
		UpdateEventsFile: filepath.Join(t.TempDir(), "events.jsonl"),
	}
	if change != nil {
		change(&cfg)
	}
	r, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = r.Shutdown(ctx)
	})
	return r
}

// An update over ssh swaps the image behind the runner's back. The status,
// the next job and the update log all say the new version afterwards; a job
// that started before keeps its own.
func TestImageSwappedFromOutside(t *testing.T) {
	disk := &fakeImages{version: "2.1.353", stamp: "a"}
	r := refreshRunner(t, disk, nil)
	first, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitVersion(t, r, first, "2.1.353")
	if ev := r.Status().HarnessUpdateEvents; len(ev) != 0 {
		t.Fatalf("an image nobody touched has a log: %+v", ev)
	}

	// The middle of the swap: the image is not there. Nothing changes.
	disk.set("", "", true)
	if v := r.Status().Harnesses["claude-code"][0].Version; v != "2.1.353" {
		t.Fatalf("mid-swap the status says %q", v)
	}

	disk.set("2.1.355", "b", false)
	second, err := r.Submit(harness(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	waitVersion(t, r, second, "2.1.355")
	waitVersion(t, r, first, "2.1.353")
	st := r.Status()
	if v := st.Harnesses["claude-code"][0].Version; v != "2.1.355" {
		t.Errorf("the status still says %q", v)
	}
	if ev := st.HarnessUpdateEvents; len(ev) != 1 || ev[0].From != "2.1.353" || ev[0].To != "2.1.355" ||
		ev[0].By != UpdateBySSH || ev[0].State != HarnessUpdateReady {
		t.Errorf("the update log says %+v", ev)
	}

	// The same version built again is an update too: the file is another one.
	disk.set("2.1.355", "c", false)
	if err := r.HoldImage("claude-code", time.Minute); err != nil {
		t.Fatal(err)
	}
	r.ReleaseImage("claude-code")
	if ev := r.updateEvents; len(ev) != 2 || ev[1].From != "2.1.355" || ev[1].To != "2.1.355" {
		t.Errorf("a rebuild is not in the log after the release: %+v", ev)
	}
}

// The runner's own update records itself once: the swap it did is not read
// back as somebody else's.
func TestOwnUpdateIsNotAnOutsideSwap(t *testing.T) {
	disk := &fakeImages{version: "2.1.353", stamp: "a"}
	events := make(chan HarnessUpdate, 8)
	r := refreshRunner(t, disk, func(c *Config) {
		c.HarnessUpdateEvents = events
		c.HarnessBuilder = func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return []HarnessVersion{{Name: "claude-code", Version: "2.1.355", Manifest: true}}, "staging", nil
		}
		c.HarnessSwap = func(string, string) error { disk.set("2.1.355", "b", false); return nil }
	})
	if err := r.StartHarnessUpdate("claude-code", "2.1.355", sum353, "owner", false); err != nil {
		t.Fatal(err)
	}
	readState(t, events, "ready")
	st := r.Status()
	if ev := st.HarnessUpdateEvents; len(ev) != 1 || ev[0].By != "owner" {
		t.Errorf("the log says %+v, want the owner's update once", ev)
	}
	if st.HarnessUpdates["claude-code"].State != HarnessUpdateReady {
		t.Errorf("the update's own result is gone: %+v", st.HarnessUpdates)
	}
}

// A job held across the runner's own swap is recorded with the new version.
func TestJobHeldAcrossOwnUpdateGetsTheNewVersion(t *testing.T) {
	disk := &fakeImages{version: "2.1.353", stamp: "a"}
	var r *Runner
	ids := make(chan string, 1)
	doc := harness(t, "")
	r = refreshRunner(t, disk, func(c *Config) {
		c.HarnessBuilder = func(string, string, string, bool) ([]HarnessVersion, string, error) {
			return []HarnessVersion{{Name: "claude-code", Version: "2.1.355", Manifest: true}}, "staging", nil
		}
		c.HarnessSwap = func(string, string) error {
			id, err := r.Submit(doc)
			if err != nil {
				t.Error(err)
			}
			ids <- id
			disk.set("2.1.355", "b", false)
			return nil
		}
	})
	if err := r.StartHarnessUpdate("claude-code", "2.1.355", sum353, "owner", false); err != nil {
		t.Fatal(err)
	}
	waitVersion(t, r, <-ids, "2.1.355")
}

func waitVersion(t *testing.T, r *Runner, id, want string) {
	t.Helper()
	var got string
	for range 500 {
		if j, ok := r.Get(id); ok && j.RuntimeVersion != nil {
			if got = j.RuntimeVersion.Version; got == want {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("job %s was recorded with %q, want %q", id, got, want)
}
