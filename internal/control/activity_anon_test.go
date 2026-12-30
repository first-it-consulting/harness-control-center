package control

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
)

// A thousand anonymous requests from one address must not wash the log:
// the owner's sign-in from the same test stays in the ring AND in the file,
// the anonymous address gets a hundred lines and then one line when it goes
// quiet, and nothing else of the flood is written.
func TestAnonFloodKeepsRealEvents(t *testing.T) {
	ts := newTestServer(t)
	ts.s.recordSignIn(true)
	if code := ts.do(http.MethodGet, "/api/version", nil, nil); code != http.StatusOK {
		t.Fatalf("version: %d", code)
	}
	anon := &testServer{t: t, s: ts.s} // no session: every line is "not signed in"
	for i := 0; i < 1000; i++ {
		anon.raw(http.MethodGet, "/api/version", "", nil)
	}
	// A wrong password from the same, cut-off address is still logged:
	// after an attack that is the one line somebody looks for.
	anon.raw(http.MethodPost, "/api/signin", `{"password":"wrong-on-purpose"}`,
		map[string]string{"Content-Type": "application/json", "Origin": "http://" + host})
	_ = ts.s.activity.Close() // flush so the file can be checked too

	var anonLines, signIns, signFail int
	var cut, ownerRequest bool
	for _, e := range ts.s.activity.Snapshot(0, true, 0) {
		switch {
		case e.Kind == "signin" && e.Sentence == "Someone signed in.":
			signIns++
		case e.Kind == "signin" && strings.Contains(e.Sentence, "failed"):
			signFail++
		case e.Kind == "request" && strings.Contains(e.Sentence, "only counted for the next hour"):
			cut = true
			if !strings.Contains(e.Sentence, "192.0.2.1") {
				t.Errorf("the cut-off line must name the address: %s", e.Sentence)
			}
		case e.Kind == "request" && fieldOf(e, "who") == "not signed in":
			anonLines++
		case e.Kind == "request" && fieldOf(e, "who") == "owner":
			ownerRequest = true
		}
	}
	if signIns != 1 {
		t.Errorf("the owner's sign-in left the ring: %d", signIns)
	}
	if !ownerRequest {
		t.Error("the owner's own request left the ring")
	}
	if anonLines != anonIPPerMinute {
		t.Errorf("anonymous lines = %d, want %d", anonLines, anonIPPerMinute)
	}
	if !cut {
		t.Error("the cut-off line is missing")
	}
	if signFail != 1 {
		t.Error("a failed sign-in from a cut-off address must still be logged")
	}

	b, err := os.ReadFile(filepath.Join(ts.dir, "activity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Someone signed in.") {
		t.Error("the owner's sign-in is not in the file")
	}
	if n := strings.Count(string(b), `"who":"not signed in"`); n > anonIPPerMinute+1 {
		t.Errorf("the file holds %d anonymous lines; the flood got through", n)
	}
}

// The limiter's own rules, on a clock the test turns: per-address budget,
// one cut-off line per hour, a tenth of the ring per minute and per 5-minute
// window, at most six summary lines a minute, and a bound on the addresses
// it tracks.
func TestAnonLimiterRules(t *testing.T) {
	base := time.Unix(1700000000, 0).Truncate(time.Minute)
	l := newAnonLimiter()
	l.now = func() time.Time { return base }

	minute := func(n int64) { base = base.Add(time.Duration(n) * time.Minute) }
	allowed := 0
	var sums []string
	for i := 0; i < 1000; i++ {
		line, s := l.allow("10.0.0.1")
		sums = append(sums, eventsText(s)...)
		if line {
			allowed++
		}
	}
	if allowed != anonIPPerMinute {
		t.Errorf("address got %d lines, want %d", allowed, anonIPPerMinute)
	}
	if len(sums) != 1 || !strings.Contains(sums[0], "Over 100 requests from 10.0.0.1 in a minute") {
		t.Errorf("want one cut-off line, got %v", sums)
	}

	// An hour of quiet, counted into the total; then it may speak again.
	minute(30)
	if line, _ := l.allow("10.0.0.1"); line {
		t.Error("a cut address must stay quiet for an hour")
	}
	// A second address writes lines; the minute's roll must bring at most
	// one total line plus five address lines.
	for i := 0; i < 200; i++ {
		l.allow(fmt.Sprintf("10.0.9.%d", i))
	}
	minute(1)
	_, rolled := l.allow("10.0.0.2")
	if len(rolled) > 6 {
		t.Errorf("a minute rolled out %d summary lines, want at most 6", len(rolled))
	}
	if !strings.Contains(eventsText(rolled)[0], "requests from nobody signed in were not logged this minute") {
		t.Errorf("the first roll line must be the total: %v", rolled)
	}

	// Global budget: a tenth of the ring per minute. Fill it with many
	// addresses, none of which is cut off on its own.
	l2 := newAnonLimiter()
	l2.now = func() time.Time { return base }
	// Ten addresses, each allowed its hundred lines, fill the global budget;
	// the eleventh must be silenced by the budget, not by its own cap.
	got := 0
	for a := 0; a < 12; a++ {
		for i := 0; i < anonIPPerMinute+10; i++ {
			if line, _ := l2.allow(fmt.Sprintf("10.1.0.%d", a)); line {
				got++
			}
		}
	}
	if got != anonGlobalPerMinute {
		t.Errorf("global lines = %d, want %d", got, anonGlobalPerMinute)
	}
	// The next minute is still capped: the 5-minute window is already full.
	minute(1)
	if line, _ := l2.allow("10.9.9.9"); line {
		t.Error("the 5-minute window must cap the next minute too")
	}
	// After the window empties, lines flow again.
	minute(5)
	if line, _ := l2.allow("10.9.9.9"); !line {
		t.Error("the window must let the oldest minute out")
	}

	// The address map is bounded, however many addresses arrive.
	l3 := newAnonLimiter()
	l3.now = func() time.Time { return base }
	for i := 0; i < 3*anonAddrsPerMinute; i++ {
		l3.allow(fmt.Sprintf("10.2.%d.%d", i/250, i%250))
	}
	if len(l3.addrs) > anonAddrsPerMinute {
		t.Errorf("tracking %d addresses, want at most %d", len(l3.addrs), anonAddrsPerMinute)
	}
}

func eventsText(evs []activity.Event) []string {
	out := make([]string, 0, len(evs))
	for _, e := range evs {
		out = append(out, e.Sentence)
	}
	return out
}

func testCtx() context.Context { return context.Background() }

// who must never be "owner" for an MCP-invented tool name, and the name
// itself is never stored: only names from our own table are.
func TestMCPUntableToolNameIsNotStored(t *testing.T) {
	ts := newTestServer(t)
	if _, err := ts.s.callTool(testCtx(), "SECRETFREE_zz_invented_tool", nil); err == nil {
		t.Fatal("an unknown tool must be refused")
	}
	var refusal bool
	for _, e := range ts.s.activity.Snapshot(0, true, 0) {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "SECRETFREE") {
			t.Errorf("the invented tool name was stored: %s", b)
		}
		if strings.Contains(e.Sentence, "unknown tool") {
			refusal = true
		}
	}
	if !refusal {
		t.Error("the refused unknown tool is not in the stream")
	}
}
