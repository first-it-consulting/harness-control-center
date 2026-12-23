//go:build !windows

package runnerd

import (
	"context"
	"path/filepath"
	"testing"
)

// A call the caller cancelled - the person left the page - must be reported
// as "canceled", never as an outage of the runner.
func TestCanceledCallReportsCanceled(t *testing.T) {
	c := NewUnixClient(filepath.Join(t.TempDir(), "nope.sock"))
	var got []RunnerCall
	c.SetObserver("qa", func(rc RunnerCall) { got = append(got, rc) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Info(ctx); err == nil {
		t.Fatal("a cancelled call must fail")
	}
	if len(got) != 1 {
		t.Fatalf("reported %d calls, want 1", len(got))
	}
	if got[0].Kind != "canceled" {
		t.Errorf("kind = %q, want canceled", got[0].Kind)
	}
}
