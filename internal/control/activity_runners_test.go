package control

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/runnerd"
)

// activityFeedRunner serves the /v1/activity wire format over a Unix socket, so
// the watcher can be driven with crafted streams: lines can be pushed,
// the stream can end (a restart), and the next connection reports what
// cursor it was given.
type activityFeedRunner struct {
	t      *testing.T
	socket string

	mu     sync.Mutex
	boot   string
	newest uint64
	lines  chan string     // raw event lines to write
	conns  chan connRecord // what each connection asked for
	hold   chan struct{}   // closed to let the current stream end
}

type connRecord struct {
	after string
	boot  string
}

func newActivityFeedRunner(t *testing.T, boot string, newest uint64) *activityFeedRunner {
	t.Helper()
	// A short dir: the socket path must fit the sun_path limit.
	dir, err := os.MkdirTemp("", "hccx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "r.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &activityFeedRunner{t: t, socket: sock, boot: boot, newest: newest,
		lines: make(chan string, 4096), conns: make(chan connRecord, 16), hold: make(chan struct{})}
	go f.serve(l)
	t.Cleanup(func() { _ = l.Close() })
	return f
}

func (f *activityFeedRunner) serve(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go f.handle(c)
	}
}

func (f *activityFeedRunner) handle(c net.Conn) {
	defer c.Close()
	req, err := http.ReadRequest(bufio.NewReader(c))
	if err != nil {
		return
	}
	if req.URL.Path != "/v1/activity" {
		fmt.Fprint(c, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\n\r\n")
		return
	}
	f.mu.Lock()
	boot, newest := f.boot, f.newest
	f.mu.Unlock()
	fmt.Fprint(c, "HTTP/1.1 200 OK\r\nContent-Type: application/x-ndjson\r\n\r\n")
	fmt.Fprintf(c, `{"boot":"%s","newest":%d}`+"\n", boot, newest)
	f.mu.Lock()
	f.conns <- connRecord{after: req.URL.Query().Get("after"), boot: req.URL.Query().Get("boot")}
	f.mu.Unlock()
	hold := f.hold
	for {
		select {
		case line := <-f.lines:
			fmt.Fprint(c, line+"\n")
		case <-hold:
			return
		case <-time.After(30 * time.Second):
			return
		}
	}
}

func (f *activityFeedRunner) setBoot(boot string, newest uint64) {
	f.mu.Lock()
	f.boot, f.newest = boot, newest
	f.mu.Unlock()
	f.restart()
}

// restart ends the current stream; the watcher reconnects.
func (f *activityFeedRunner) restart() {
	f.mu.Lock()
	hold := f.hold
	f.hold = make(chan struct{})
	f.mu.Unlock()
	close(hold)
}

func (f *activityFeedRunner) push(line string) { f.lines <- line }

func (f *activityFeedRunner) nextConn(t *testing.T) connRecord {
	t.Helper()
	select {
	case c := <-f.conns:
		return c
	case <-time.After(15 * time.Second):
		t.Fatal("the watcher never connected")
		return connRecord{}
	}
}

func evLine(seq uint64, fields string) string {
	if fields == "" {
		return fmt.Sprintf(`{"seq":%d}`, seq)
	}
	return fmt.Sprintf(`{"seq":%d,%s}`, seq, fields)
}

// addRunnerConfig points the Control Center at the fake runner and lets
// the watcher sync to it.
func addRunnerConfig(t *testing.T, s *testServer, sock string) {
	t.Helper()
	s.s.mu.Lock()
	s.s.cfg.Runners = append(s.s.cfg.Runners, RunnerRef{Name: "st", Socket: sock})
	s.s.mu.Unlock()
	s.s.activityRunners.sync()
}

func feedUntil(t *testing.T, s *testServer, want int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(s.s.activityRunners.Snapshot(0, 0)) >= want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("only %d runner events arrived, want %d", len(s.s.activityRunners.Snapshot(0, 0)), want)
}

func runnerEventsOf(s *testServer) []string {
	var out []string
	for _, e := range s.s.activityRunners.Snapshot(0, 0) {
		out = append(out, e.Sentence)
	}
	return out
}

// The sentences a person reads for every kind, and the machine-only
// lines that never surface: queued and provisioning are one start, an
// over_budget transition is the budget line's job, and hostile fields
// are dropped and counted, not shown.
func TestRunnerEventsSentencesAndTrust(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0123456789abcdef", 100)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)

	f.push(evLine(1, `"time":"1970-01-01T00:00:00Z","kind":"job-state","job":"job-0123456789abcdef","state":"queued"`))
	f.push(evLine(2, `"kind":"job-state","job":"job-0123456789abcdef","state":"provisioning"`))
	f.push(evLine(3, `"kind":"job-state","job":"job-0123456789abcdef","state":"running"`))
	f.push(evLine(4, `"kind":"job-state","job":"job-0123456789abcdef","state":"succeeded"`))
	f.push(evLine(5, `"kind":"update","image":"claude-code","version":"2.1.357","state":"building"`))
	f.push(evLine(6, `"kind":"tool","pkg":"ripgrep"`))
	f.push(evLine(7, `"kind":"egress","job":"job-0123456789abcdef","host":"evil.example.org","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	f.push(evLine(8, `"kind":"egress","job":"job-0123456789abcdef","host":"evil.example.org","target":"host","port":443,"verdict":"denied","rule":"allowlist","count":5`))
	f.push(evLine(9, `"kind":"gate","job":"job-0123456789abcdef","verdict":"denied","rule":"timed-out"`))
	f.push(evLine(10, `"kind":"budget","job":"job-0123456789abcdef","percent":95`))
	feedUntil(t, ts, 8)
	got := strings.Join(runnerEventsOf(ts), "\n")
	for _, want := range []string{
		"job-0123456789abcdef on st started.",
		"job-0123456789abcdef on st finished.",
		"st builds claude-code 2.1.357.",
		"st got ripgrep for its tools.",
		"Refused: evil.example.org:443 on st, not on the agent's list.",
		"Refused: evil.example.org:443 on st, not on the agent's list, 5 times.",
		"Nobody answered the gate for job-0123456789abcdef on st in time.",
		"job-0123456789abcdef on st has used 95% of its budget.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no line %q, got:\n%s", want, got)
		}
	}
	for _, not := range []string{"queued", "provisioning"} {
		if strings.Contains(got, not) {
			t.Errorf("the machine-only state %q surfaced:\n%s", not, got)
		}
	}

	// Hostile lines: dropped and counted, never shown, and the cursor
	// moves past them (later events still arrive).
	f.push(`{"seq":11,"kind":"job-state","job":"not-a-job","state":"running"}`)
	f.push(evLine(12, `"kind":"egress","job":"job-0123456789abcdef","host":"1.2.3.4","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	f.push(evLine(13, `"kind":"egress","job":"job-0123456789abcdef","host":"a.example","target":"host","port":99999,"verdict":"denied","rule":"allowlist","count":9999999999`))
	f.push(evLine(14, `"kind":"nonsense"`))
	f.push(evLine(15, `"kind":"egress","job":"job-0123456789abcdef","host":"a.example","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	feedUntil(t, ts, 10)
	after := runnerEventsOf(ts)
	all := strings.Join(after, "\n")
	if strings.Contains(all, "not-a-job") {
		t.Error("a bad job id surfaced")
	}
	if strings.Contains(all, "1.2.3.4") {
		t.Error("an IP host with target=host surfaced")
	}
	if !strings.Contains(all, "Refused: a.example:0 on st, not on the agent's list.\n") {
		t.Errorf("the oversized port was not zeroed or the oversized count not dropped:\n%s", all)
	}
	if n := ts.s.activityRunners.dropped("st"); n < 3 {
		t.Errorf("dropped = %d, want at least 3 (bad job, IP host, nonsense kind)", n)
	}

	// An update without an image, or with a version the grammar
	// forbids, is a bad line: no "st builds ." and no free text.
	f.push(evLine(17, `"kind":"update","image":"","phase":"kernel","state":"building"`))
	f.push(evLine(18, `"kind":"update","image":"claude-code","version":"1.0.0 or later; please wait","state":"building"`))
	f.push(evLine(19, `"kind":"update","image":"claude-code","phase":"","state":"building"`))
	feedUntil(t, ts, 11)
	if strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "builds .") {
		t.Error("an update without an image made a line")
	}
	if strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "or later") {
		t.Error("a version outside the grammar made a line")
	}

	// A time from the future is clamped to now.
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f.push(evLine(20, fmt.Sprintf(`"time":"%s","kind":"gate","job":"job-0123456789abcdef","verdict":"allowed"`, future)))
	feedUntil(t, ts, 12)
	for _, e := range ts.s.activityRunners.Snapshot(0, 0) {
		if e.Seq == 0 {
			continue
		}
		if e.Time.After(time.Now().Add(time.Minute)) {
			t.Errorf("event %d wears the future: %s", e.Seq, e.Time)
		}
	}
}

// The cursor survives reconnects and restarts: after a runner starts
// over (new boot) the watcher restarts from the start; with the same
// boot it sends its last seq back and drops what it has seen; a gap is
// one line, not one per event; and the checkpoint file (0600) lets a
// Control Center restart pick up where it left off.
func TestRunnerEventsCursorGapAndCheckpoint(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "aabbccddeeff0011", 50)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"one"`))
	f.push(evLine(2, `"kind":"tool","pkg":"two"`))
	feedUntil(t, ts, 2)

	// The stream ends (the runner restarts with the SAME boot): the
	// reconnect carries after=2 and the boot; replays are dropped.
	f.restart()
	c := f.nextConn(t)
	if c.after != "2" || c.boot != "aabbccddeeff0011" {
		t.Errorf("the reconnect sent after=%q boot=%q, want 2 and aabbccddeeff0011", c.after, c.boot)
	}
	f.push(evLine(2, `"kind":"tool","pkg":"two"`))
	f.push(evLine(5, `"kind":"tool","pkg":"five"`))
	feedUntil(t, ts, 4) // the replay of 2 dropped; the gap line and seq 5 arrive
	if n := len(ts.s.activityRunners.Snapshot(0, 0)); n != 4 {
		t.Errorf("%d events, want 4 (two tools, the gap line, seq 5): %v", n, runnerEventsOf(ts))
	}
	// The gap (3 and 4 lost) is one calm line.
	var missed int
	for _, s := range runnerEventsOf(ts) {
		if strings.Contains(s, "2 events were missed on st") {
			missed++
		}
	}
	if missed != 1 {
		t.Errorf("%d gap lines, want 1", missed)
	}

	// The checkpoint file holds {boot, seq} at 0600.
	deadline := time.Now().Add(5 * time.Second)
	var raw []byte
	for time.Now().Before(deadline) {
		var err error
		raw, err = os.ReadFile(filepath.Join(ts.dir, "activity-runners.seq"))
		if err == nil && strings.Contains(string(raw), "5") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(string(raw), "aabbccddeeff0011") || !strings.Contains(string(raw), "5") {
		t.Fatalf("the checkpoint is %q, want boot and seq 5", raw)
	}
	if fi, err := os.Stat(filepath.Join(ts.dir, "activity-runners.seq")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the checkpoint mode is %v, want 0600", fi.Mode().Perm())
	}

	// A NEW boot rewinds: the runner started over, Seq begins again.
	f.setBoot("1122334455667788", 1)
	c = f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"fresh"`))
	feedUntil(t, ts, 5)
	if got := runnerEventsOf(ts); got[len(got)-1] != "st got fresh for its tools." {
		t.Errorf("after a new boot the last line is %q", got[len(got)-1])
	}
}

// A flood of a thousand lines from one runner fills that runner's ring
// to its cap and no further: one runner cannot wash the others or the
// Control Center's own log. The ring keeps the newest.
func TestRunnerEventsFloodKeepsCap(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0f0f0f0f0f0f0f0f", 2000)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	for i := 1; i <= 1200; i++ {
		f.push(evLine(uint64(i), `"kind":"tool","pkg":"p"`))
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ts.s.activityRunners.ringLen("st") >= 1000 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := ts.s.activityRunners.ringLen("st"); n != 1000 {
		t.Errorf("the ring holds %d, want the cap of 1000", n)
	}
	evs := ts.s.activityRunners.Snapshot(0, 0)
	if len(evs) == 0 || !strings.Contains(evs[len(evs)-1].Sentence, " got p for its tools.") {
		t.Error("the newest events are not at the end")
	}
	// The Control Center's own ring saw none of this.
	for _, e := range ts.s.activity.Snapshot(0, false, 0) {
		if strings.HasPrefix(e.Kind, "runner-") {
			t.Fatalf("a runner event leaked into the Control Center's ring: %+v", e)
		}
	}
}

// A sequence beyond what the head promised is a bad line, counted, and
// never moves the cursor; a head that promises more than a runner could
// ever write ends the stream and backs off.
func TestRunnerEventsBounds(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0011223344556677", 3)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"a"`))
	feedUntil(t, ts, 1)
	f.push(evLine(1<<62, `"kind":"tool","pkg":"huge"`))
	time.Sleep(200 * time.Millisecond)
	if n := ts.s.activityRunners.dropped("st"); n < 1 {
		t.Errorf("the over-promised seq was not counted as bad (dropped=%d)", n)
	}
	if got := ts.s.activityRunners.cursorSeq("st"); got != 1 {
		t.Errorf("the cursor moved to %d on a bad line, want 1", got)
	}
	// A good line after it still arrives.
	f.push(evLine(2, `"kind":"tool","pkg":"b"`))
	feedUntil(t, ts, 2)
}

// Removing or renaming a runner ends its watcher; the Control Center
// never keeps a stream open to a runner its config no longer names.
func TestRunnerWatcherEndsOnChange(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "aabbccddee112233", 1)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	if n := ts.s.activityRunners.watcherCount(); n != 1 {
		t.Fatalf("%d watchers, want 1", n)
	}
	ts.s.mu.Lock()
	ts.s.cfg.Runners = nil
	ts.s.mu.Unlock()
	ts.s.activityRunners.sync()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ts.s.activityRunners.watcherCount() == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Errorf("%d watchers survive the runner's removal", ts.s.activityRunners.watcherCount())
}

// A run the Control Center started itself is already on the log as
// "Started a run:" - the runner's own start line stays quiet for it.
func TestRunnerEventsNoDoubleStart(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "5566778899aabbcc", 10)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	ts.s.reportRunnerCall(runnerd.RunnerCall{Runner: "st", Method: "POST", Route: "/v1/jobs", Status: 200})
	f.push(evLine(1, `"kind":"job-state","job":"job-0123456789abcdef","state":"running"`))
	f.push(evLine(2, `"kind":"job-state","job":"job-0123456789abcdef","state":"succeeded"`))
	feedUntil(t, ts, 1)
	got := strings.Join(runnerEventsOf(ts), "\n")
	if strings.Contains(got, "started.") {
		t.Errorf("the Control Center was told twice:\n%s", got)
	}
	if !strings.Contains(got, "finished.") {
		t.Errorf("the finish line is missing:\n%s", got)
	}
}

// Every string field of the wire struct, in turn, carries hostile text
// (control characters and a marker). A field must either pass a closed
// set or grammar - then its line is dropped - or never be rendered;
// either way the marker must not appear in any sentence. Reflection over
// the struct means a field added later is fed the marker too, and fails
// here if it reaches a sentence unchecked.
func TestRunnerEventsNoRemoteTextBecomesWords(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0123456789abcdef", 400)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	// Printable marker: a control character would be refused by the
	// JSON decoder itself, and the test would pass without ever
	// reaching the field checks it means to exercise.
	const marker = "EVIL-marker-text"
	base := wireEvent{
		Kind: "egress", Job: "job-0123456789abcdef", Image: "claude-code",
		Version: "1.2.3", State: "running", Pkg: "ripgrep", Host: "a.example",
		Target: "host", Verdict: "denied", Rule: "allowlist", Level: "info",
		Port: 443,
	}
	seq := uint64(0)
	fields := 0
	for i := range reflect.TypeOf(base).NumField() {
		ft := reflect.TypeOf(base).Field(i)
		if ft.Type.Kind() != reflect.String {
			continue
		}
		fields++
		v := reflect.ValueOf(&base).Elem()
		fld := v.FieldByName(ft.Name)
		orig := fld.String()
		fld.SetString(marker) // only this field, for this one line
		seq++
		v.FieldByName("Seq").SetUint(seq)
		b, err := json.Marshal(v.Interface())
		fld.SetString(orig)
		if err != nil {
			t.Fatal(err)
		}
		f.push(string(b))
	}
	// Give the watcher its moment: none of these lines may produce an
	// event at all.
	time.Sleep(500 * time.Millisecond)
	f.push(evLine(seq+1, `"kind":"tool","pkg":"done"`))
	feedUntil(t, ts, 1)
	for _, e := range ts.s.activityRunners.Snapshot(0, 0) {
		if strings.Contains(e.Sentence, "EVIL") {
			t.Errorf("hostile text reached a sentence: %q", e.Sentence)
		}
	}
	// The six fields an egress line checks (kind, job, host, target,
	// verdict, rule) dropped their lines; a field the kind ignores may
	// still have made its ordinary event - what must never happen is
	// the marker inside it.
	if n := ts.s.activityRunners.dropped("st"); n < 6 {
		t.Errorf("%d lines dropped, want at least the 6 checked fields", n)
	}
	if fields < 10 {
		t.Errorf("only %d string fields seen, the struct grew past the test?", fields)
	}
}
