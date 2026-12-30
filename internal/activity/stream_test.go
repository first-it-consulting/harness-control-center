package activity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func realEvent(n int) Event {
	return RequestEvent("GET", "/api/runners", 200, time.Duration(n)*time.Millisecond, "owner", About{}, false)
}

func pollEvent() Event {
	return RequestEvent("GET", "/api/jobs", 200, time.Millisecond, "owner", About{}, true)
}

func TestRealRingDropsOldest(t *testing.T) {
	s, err := New(Config{RealCap: 10})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		s.Add(realEvent(i))
	}
	got := s.Snapshot(0, false, 0)
	if len(got) != 10 {
		t.Fatalf("ring kept %d, want 10", len(got))
	}
	if got[0].Seq != 16 || got[9].Seq != 25 { // the 15 oldest were dropped
		t.Fatalf("kept seq %d..%d, want 16..25", got[0].Seq, got[9].Seq)
	}
	for i := 1; i < len(got); i++ {
		if got[i].Seq <= got[i-1].Seq {
			t.Fatalf("not ascending at %d", i)
		}
	}
}

func TestPollStaysOutOfFileAndRealRing(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Add(pollEvent())
	s.Add(realEvent(5))
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Poll is visible only when asked for.
	if len(s.Snapshot(0, false, 0)) != 1 {
		t.Errorf("real-only snapshot should exclude the poll")
	}
	if len(s.Snapshot(0, true, 0)) != 2 {
		t.Errorf("withPoll snapshot should include the poll")
	}

	// The file got the real event and not the poll.
	b, err := os.ReadFile(filepath.Join(dir, "activity.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "/api/jobs") {
		t.Errorf("the poll reached the file:\n%s", b)
	}
	if !strings.Contains(string(b), "/api/runners") {
		t.Errorf("the real event did not reach the file:\n%s", b)
	}
}

func TestRotation(t *testing.T) {
	old := MaxFileByte
	MaxFileByte = 500
	defer func() { MaxFileByte = old }()

	dir := t.TempDir()
	s, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ { // 200 * ~150 bytes >> 500
		s.Add(realEvent(i))
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "activity.jsonl.1")); err != nil {
		t.Errorf("no rotated file after overflow: %v", err)
	}
	// Every kept file stays under the cap (plus one line of slack).
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		st, err := e.Info()
		if err != nil {
			continue
		}
		if st.Size() > MaxFileByte+400 {
			t.Errorf("%s is %d bytes, over the cap", e.Name(), st.Size())
		}
	}
}

func TestTailLoadSkipsBroken(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "activity.jsonl")
	lines := []string{
		`{"seq":1,"kind":"request","sentence":"a"}`,
		`{ this line is torn`,
		`{"seq":2,"kind":"request","sentence":"b"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got := s.Snapshot(0, false, 0)
	if len(got) != 2 {
		t.Fatalf("loaded %d events, want 2 (the broken line skipped)", len(got))
	}
	// A new event continues the sequence, not restarts it.
	s.Add(realEvent(1))
	if last := got[len(got)-1]; s.Snapshot(0, false, 0)[len(s.Snapshot(0, false, 0))-1].Seq <= last.Seq {
		t.Errorf("new event did not continue the loaded sequence")
	}
	_ = s.Close()
}

func TestSnapshotLimitKeepsNewest(t *testing.T) {
	s, _ := New(Config{})
	for i := 0; i < 50; i++ {
		s.Add(realEvent(i))
	}
	got := s.Snapshot(0, false, 5)
	if len(got) != 5 || got[4].Seq != 50 {
		t.Fatalf("limit kept %v, want the 5 newest ending at seq 50", got)
	}
}

func TestEventJSONHasNoLeakFields(t *testing.T) {
	// The struct's JSON tags are the allowlist; nothing like a body, header,
	// query, cookie, error text or credential may ever serialise.
	b, err := json.Marshal(RequestEvent("GET", "/api/runners", 200, time.Millisecond, "owner", About{}, false))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for k := range m {
		switch k {
		case "seq", "time", "source", "kind", "level", "runner", "job", "agent", "sentence", "fields", "poll":
		default:
			t.Errorf("unexpected event field %q in the JSON", k)
		}
	}
}

func TestMethodFold(t *testing.T) {
	if Method("GET") != "GET" || Method("POST") != "POST" {
		t.Errorf("real methods must pass through")
	}
	for _, m := range []string{"SECRET-123", "get", "TRACE", ""} {
		if Method(m) != "OTHER" {
			t.Errorf("Method(%q) = %q, want OTHER", m, Method(m))
		}
	}
}

func TestLoadTailReadsRotated(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "activity.jsonl")
	// Newest file is nearly empty (just after a rotation); .1 holds the rest.
	mk := func(p string, from, to int) {
		var b strings.Builder
		for i := from; i <= to; i++ {
			b.WriteString(`{"seq":` + itoaTest(i) + `,"kind":"request"}` + "\n")
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	mk(filepath.Join(dir, "activity.jsonl.1"), 1, 8)
	mk(base, 9, 10)

	s, err := New(Config{Dir: dir, RealCap: 10})
	if err != nil {
		t.Fatal(err)
	}
	got := s.Snapshot(0, false, 0)
	if len(got) != 10 {
		t.Fatalf("loaded %d events, want 10 (base + .1)", len(got))
	}
	if got[0].Seq != 1 || got[len(got)-1].Seq != 10 {
		t.Fatalf("loaded seq %d..%d, want 1..10", got[0].Seq, got[len(got)-1].Seq)
	}
	_ = s.Close()
}

func TestStatusDownAfterFailedWrite(t *testing.T) {
	dir := t.TempDir()
	// Make the log path a directory: every write fails, so the writer reports down.
	if err := os.Mkdir(filepath.Join(dir, "activity.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Add(realEvent(1))
	_ = s.Close() // drains the queue and joins the writer, so status is settled
	st := s.Status()
	if st.Writing {
		t.Errorf("status says writing after a failed write")
	}
	if st.DownSince.IsZero() {
		t.Errorf("status does not say since when the file is down")
	}
}

func itoaTest(n int) string { return strconv.Itoa(n) }

func TestDroppedCountsCoolDownLosses(t *testing.T) {
	dir := t.TempDir()
	// The log path is a directory: the first write fails and the file enters
	// its cool-down; later events are lost and must be counted.
	if err := os.Mkdir(filepath.Join(dir, "activity.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	s.Add(realEvent(1)) // triggers the failed open (not itself a "drop")
	s.Add(realEvent(2)) // lost during cool-down
	s.Add(realEvent(3)) // lost during cool-down
	_ = s.Close()
	if got := s.Dropped(); got < 2 {
		t.Errorf("Dropped = %d, want >= 2 (cool-down losses counted)", got)
	}
}

// StampOnly must hand every caller its own number: the value it
// returns is what the runner watcher remembers as gseq, and the
// checkpoint may only claim up to that number. A number read after the
// lock is released can belong to another writer's event, and -race
// sees the same.
func TestStampOnlyUniqueUnderRace(t *testing.T) {
	dir := t.TempDir()
	s, err := New(Config{Dir: dir, RealCap: 64})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	const n = 500
	var mu sync.Mutex
	seen := map[uint64]bool{}
	var wg sync.WaitGroup
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < n; i++ {
				seq := s.StampOnly(nil)
				mu.Lock()
				if seen[seq] {
					t.Errorf("number %d handed out twice", seq)
				}
				seen[seq] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if len(seen) != 2*n {
		t.Errorf("%d distinct numbers, want %d", len(seen), 2*n)
	}
}
