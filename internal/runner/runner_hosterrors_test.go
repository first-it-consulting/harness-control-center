package runner

import (
	"testing"

	"github.com/first-it-consulting/harness-control-center/internal/egress"
)

type fakeReporter struct{ errs []egress.HostError }

func (f fakeReporter) HostErrors() []egress.HostError { return f.errs }

// A running job reads the live streaks from its proxy through snapshot(); a
// finished one shows the streak frozen onto the job at its last transition,
// and never resurrects one the freeze dropped.
func TestSnapshotHostErrors(t *testing.T) {
	rep := fakeReporter{[]egress.HostError{{Host: "model", Code: 503, Count: 3}}}

	run := &job{Job: Job{State: StateRunning}, reporter: rep}
	if got := run.snapshot().HostErrors; len(got) != 1 || got[0].Count != 3 {
		t.Fatalf("a running job must carry the live streak: %+v", got)
	}

	// Terminal, with the streak frozen onto the job (what transitionLocked
	// does before saving): the snapshot keeps it without asking the proxy.
	done := &job{Job: Job{State: StateSucceeded, HostErrors: rep.errs}, reporter: rep}
	if got := done.snapshot().HostErrors; len(got) != 1 {
		t.Fatalf("a finished job must keep the frozen streak: %+v", got)
	}

	// Terminal with nothing frozen: a still-answering reporter must not put a
	// streak back on a job whose freeze found none (the proxy may still be
	// draining, but the record is already written).
	empty := &job{Job: Job{State: StateFailed}, reporter: rep}
	if got := empty.snapshot().HostErrors; len(got) != 0 {
		t.Fatalf("a finished job must not resurrect a dropped streak: %+v", got)
	}
}
