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
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/first-it-consulting/harness-control-center/internal/activity"
	"github.com/first-it-consulting/harness-control-center/internal/runner"
)

// runnerActivityFixture is a valid egress line with every field filled:
// the reflection test replaces one string field at a time.
func runnerActivityFixture(_ string) runner.ActivityEvent {
	return runner.ActivityEvent{
		Kind: "egress", Job: "job-0123456789abcdef", Agent: "act-live",
		Image: "claude-code", Version: "1.2.3", State: "running",
		From: "queued", To: "running", Pkg: "ripgrep", Host: "a.example",
		Target: "host", Verdict: "denied", Rule: "allowlist", Level: "info",
		Port: 443,
	}
}

// activityFeedRunner serves the /v1/activity wire format over a Unix
// socket, so the watcher can be driven with crafted streams: lines can
// be pushed, the stream can end (a restart), and the next connection
// reports what cursor it was given.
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
		lines: make(chan string, 8192), conns: make(chan connRecord, 16), hold: make(chan struct{})}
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
		case <-time.After(60 * time.Second):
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

// The job lines wear the runner's own shape: from and to, and the
// agent's name beside the job id.
func jobLine(seq uint64, from, to string) string {
	return evLine(seq, `"kind":"job-state","job":"job-0123456789abcdef","agent":"act-live","from":"`+from+`","to":"`+to+`"`)
}

func egressLine(seq uint64, fields string) string {
	return evLine(seq, `"kind":"egress","job":"job-0123456789abcdef","agent":"act-live",`+fields)
}

// addRunnerConfig points the Control Center at the fake runner and lets
// the watcher sync to it.
func addRunnerConfig(t *testing.T, s *testServer, sock string) {
	t.Helper()
	s.s.mu.Lock()
	s.s.cfg.Runners = append(s.s.cfg.Runners, RunnerRef{Name: "st", Socket: sock})
	s.s.mu.Unlock()
	s.s.activityRunners.start()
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
// lines that never surface: the start chain is ONE line, a resumed run
// does not start again, and hostile fields are dropped and counted,
// not shown.
func TestRunnerEventsSentencesAndTrust(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0123456789abcdef", 100)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)

	f.push(jobLine(1, "queued", "provisioning"))
	f.push(jobLine(2, "provisioning", "running"))
	f.push(jobLine(3, "running", "awaiting_approval"))
	f.push(jobLine(4, "awaiting_approval", "running")) // a resumed run is not a new one
	f.push(jobLine(5, "running", "succeeded"))
	f.push(evLine(6, `"kind":"update","image":"claude-code","version":"2.1.357","state":"building"`))
	f.push(evLine(7, `"kind":"tool","pkg":"ripgrep"`))
	f.push(egressLine(8, `"host":"evil.example.org","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	f.push(egressLine(9, `"host":"evil.example.org","target":"host","port":443,"verdict":"denied","rule":"allowlist","count":5`))
	f.push(evLine(10, `"kind":"gate","job":"job-0123456789abcdef","agent":"act-live","verdict":"denied","rule":"timed-out"`))
	f.push(evLine(11, `"kind":"budget","job":"job-0123456789abcdef","agent":"act-live","percent":95`))
	feedUntil(t, ts, 9)
	got := strings.Join(runnerEventsOf(ts), "\n")
	for _, want := range []string{
		"act-live started on st.",
		"act-live waits for an answer at a gate on st.",
		"act-live finished on st.",
		"st builds claude-code 2.1.357.",
		"st got ripgrep for its tools.",
		"act-live on st was refused evil.example.org:443: not on the agent's list.",
		"act-live on st was refused evil.example.org:443: not on the agent's list. 5 times.",
		"Nobody answered the gate for act-live on st in time.",
		"act-live on st has used 95% of its budget.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no line %q, got:\n%s", want, got)
		}
	}
	if strings.Count(got, "act-live started on st.") != 1 {
		t.Errorf("the start line came more than once:\n%s", got)
	}
	for _, not := range []string{"queued", "provisioning"} {
		if strings.Contains(got, not) {
			t.Errorf("the machine-only state %q surfaced:\n%s", not, got)
		}
	}

	// Hostile lines: dropped and counted, never shown; a line whose
	// seq is readable still spends its number (no false gap after it).
	f.push(evLine(12, `"kind":"job-state","job":"not-a-job","agent":"act-live","from":"queued","to":"running"`))
	f.push(egressLine(13, `"host":"1.2.3.4","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	f.push(egressLine(14, `"host":"a.example","target":"host","port":99999,"verdict":"denied","rule":"allowlist","count":9999999999`))
	f.push(evLine(15, `"kind":"nonsense"`))
	f.push(egressLine(16, `"host":"a.example","target":"host","port":443,"verdict":"denied","rule":"allowlist"`))
	feedUntil(t, ts, 11)
	all := strings.Join(runnerEventsOf(ts), "\n")
	if strings.Contains(all, "not-a-job") {
		t.Error("a bad job id surfaced")
	}
	if strings.Contains(all, "1.2.3.4") {
		t.Error("an IP host with target=host surfaced")
	}
	if !strings.Contains(all, "act-live on st was refused a.example:0: not on the agent's list.") {
		t.Errorf("the oversized port was not zeroed or the oversized count not dropped:\n%s", all)
	}
	if strings.Contains(all, "missed") {
		t.Errorf("bad lines made a false gap:\n%s", all)
	}
	if n := ts.s.activityRunners.dropped()["st"]; n < 3 {
		t.Errorf("dropped = %d, want at least 3 (bad job, IP host, nonsense kind)", n)
	}

	// An update without an image, or with a version the grammar
	// forbids, is a bad line: no "st builds ." and no free text.
	f.push(evLine(17, `"kind":"update","image":"","phase":"kernel","state":"building"`))
	f.push(evLine(18, `"kind":"update","image":"claude-code","version":"1.0.0 or later; please wait","state":"building"`))
	f.push(evLine(19, `"kind":"update","image":"claude-code","state":"building"`))
	feedUntil(t, ts, 12)
	all = strings.Join(runnerEventsOf(ts), "\n")
	if strings.Contains(all, "builds .") {
		t.Error("an update without an image made a line")
	}
	if strings.Contains(all, "or later") {
		t.Error("a version outside the grammar made a line")
	}

	// A time from the future is clamped to now.
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	f.push(evLine(20, fmt.Sprintf(`"time":"%s","kind":"gate","job":"job-0123456789abcdef","agent":"act-live","verdict":"allowed"`, future)))
	feedUntil(t, ts, 13)
	for _, e := range ts.s.activityRunners.Snapshot(0, 0) {
		if e.Time.After(time.Now().Add(time.Minute)) {
			t.Errorf("event %d wears the future: %s", e.Seq, e.Time)
		}
		if strings.HasPrefix(e.Sentence, "job-") {
			t.Errorf("an id speaks where the name should: %q", e.Sentence)
		}
	}
}

// The cursor survives reconnects and restarts: after a runner starts
// over (new boot) the watcher restarts from the start and the
// checkpoint forgets the old pairing; with the same boot it sends its
// last seq back and drops what it has seen; a gap is one line with
// correct grammar; and the checkpoint file (0600) lets a Control
// Center restart pick up where it left off.
func TestRunnerEventsCursorGapAndCheckpoint(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "aabbccddeeff0011", 50)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"one"`))
	f.push(evLine(2, `"kind":"tool","pkg":"two"`))
	feedUntil(t, ts, 2)

	// The stream ends (the runner restarts with the SAME boot): the
	// reconnect carries after=2 and the boot; replays are dropped
	// quietly (they are not counted hostile).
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
	var missed int
	for _, s := range runnerEventsOf(ts) {
		if strings.Contains(s, "2 events were missed on st") {
			missed++
		}
		if strings.Contains(s, "1 events were") {
			t.Errorf("bad grammar: %q", s)
		}
	}
	if missed != 1 {
		t.Errorf("%d gap lines, want 1", missed)
	}
	if n := ts.s.activityRunners.dropped()["st"]; n > 0 {
		t.Errorf("a quiet replay was counted hostile (dropped=%d)", n)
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
	if fi, err := os.Stat(filepath.Join(ts.dir, "activity-runners.seq")); err != nil {
		t.Error(err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // Windows has no such bits
		t.Errorf("the checkpoint mode is %v, want 0600", fi.Mode().Perm())
	}

	// A NEW boot rewinds - and the checkpoint may not pair the new boot
	// with the old claimed seq, or a Control Center restart would ask
	// after=5 and lose the new runner's first events.
	f.setBoot("1122334455667788", 1)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"fresh"`))
	feedUntil(t, ts, 5)
	if got := runnerEventsOf(ts); got[len(got)-1] != "st got fresh for its tools." {
		t.Errorf("after a new boot the last line is %q", got[len(got)-1])
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		raw, _ = os.ReadFile(filepath.Join(ts.dir, "activity-runners.seq"))
		if strings.Contains(string(raw), "1122334455667788") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(string(raw), "1122334455667788") {
		t.Fatalf("the checkpoint never paired the new boot: %q", raw)
	}
	if strings.Contains(string(raw), "aabbccddeeff0011") {
		t.Errorf("the old boot is still claimed: %q", raw)
	}
}

// One runner cannot write more than its share of the shared file: past
// 120 events in a minute the rest are left out and counted, and the
// minute's summary says so once.
func TestRunnerEventsMinuteBudget(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0f0f0f0f0f0f0f0f", 2000)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	for i := 1; i <= 300; i++ {
		f.push(evLine(uint64(i), `"kind":"tool","pkg":"p"`))
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if ts.s.activityRunners.skipped("st") >= 180 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if n := ts.s.activityRunners.ringLen("st"); n != 120 {
		t.Errorf("the ring holds %d, want the minute budget of 120", n)
	}
	if n := ts.s.activityRunners.skipped("st"); n != 180 {
		t.Errorf("%d left out, want 180", n)
	}
	// The minute's summary comes once, when the minute ends.
	ts.s.mu.Lock()
	ts.s.activityRunners.wire["st"].minute-- // pretend the minute rolled
	ts.s.mu.Unlock()
	ts.s.activityRunners.flushMinutes()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "wrote more than its share") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	all := strings.Join(runnerEventsOf(ts), "\n")
	if !strings.Contains(all, "st wrote more than its share of events in a minute: 180 left out.") {
		t.Errorf("no budget summary:\n%s", all)
	}
	// The Control Center's own ring saw none of this.
	for _, e := range ts.s.activity.Snapshot(0, false, 0) {
		if strings.HasPrefix(e.Kind, "runner-") {
			t.Fatalf("a runner event leaked into the Control Center's ring: %+v", e)
		}
	}
}

// Bad lines are counted, and nobody learns it unless a line says so:
// one calm summary per runner and minute.
func TestRunnerEventsBadLineSummary(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0011223344556677", 30)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"nonsense"`))
	f.push(evLine(2, `{not json`))
	f.push(evLine(3, `"kind":"tool","pkg":"ok"`))
	feedUntil(t, ts, 1)
	ts.s.activityRunners.mu.Lock()
	ts.s.activityRunners.wire["st"].minute--
	ts.s.activityRunners.mu.Unlock()
	ts.s.activityRunners.flushMinutes()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "could not be read") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	all := strings.Join(runnerEventsOf(ts), "\n")
	if !strings.Contains(all, "2 lines from st could not be read.") {
		t.Errorf("no bad-line summary:\n%s", all)
	}
}

// A sequence beyond what the head promised is a bad line, counted, and
// never moves the cursor; a good line after it still arrives.
func TestRunnerEventsBounds(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0011223344556677", 3)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"a"`))
	feedUntil(t, ts, 1)
	f.push(evLine(1<<62, `"kind":"tool","pkg":"huge"`))
	time.Sleep(200 * time.Millisecond)
	if n := ts.s.activityRunners.dropped()["st"]; n < 1 {
		t.Errorf("the over-promised seq was not counted as bad (dropped=%d)", n)
	}
	if got := ts.s.activityRunners.cursorSeq("st"); got != 1 {
		t.Errorf("the cursor moved to %d on a bad line, want 1", got)
	}
	// A good line after it still arrives: live events may pass the
	// head's newest, because every arriving line counts.
	f.push(evLine(2, `"kind":"tool","pkg":"b"`))
	feedUntil(t, ts, 2)
	f.push(evLine(3, `"kind":"tool","pkg":"c"`))
	feedUntil(t, ts, 3)
}

// Removing a runner ends its watcher; the Control Center never keeps a
// stream open to a runner its config no longer names.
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

// A run this Control Center started is already on the log as "Started a
// run:" - the runner's own start line stays quiet for that run, and
// only for that run: another job of the same runner still says it.
func TestRunnerEventsNoDoubleStart(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "5566778899aabbcc", 10)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	ts.s.activityRunners.noteSubmitJob("job-0123456789abcdef")
	f.push(jobLine(1, "queued", "running")) // this Control Center's own run
	f.push(evLine(2, `"kind":"job-state","job":"job-1111222233334444","agent":"sched-live","from":"queued","to":"running"`))
	f.push(jobLine(3, "running", "succeeded"))
	feedUntil(t, ts, 2)
	got := strings.Join(runnerEventsOf(ts), "\n")
	if strings.Contains(got, "act-live started on st.") {
		t.Errorf("the Control Center was told twice:\n%s", got)
	}
	if !strings.Contains(got, "sched-live started on st.") {
		t.Errorf("another job's start was swallowed:\n%s", got)
	}
	if !strings.Contains(got, "act-live finished on st.") {
		t.Errorf("the finish line is missing:\n%s", got)
	}
}

// Every string field of the runner's event struct, in turn, carries
// hostile text. A field must either pass a closed set or grammar - then
// its line is dropped - or never be rendered; either way the marker
// must not appear in any sentence. Reflection over the struct means a
// field added later is fed the marker too, and fails here if it reaches
// a sentence unchecked.
func TestRunnerEventsNoRemoteTextBecomesWords(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0123456789abcdef", 400)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	// Printable marker: a control character would be refused by the
	// JSON decoder itself, and the test would pass without ever
	// reaching the field checks it means to exercise.
	const marker = "EVIL-marker-text"
	base := runnerActivityFixture(marker)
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
	// Give the watcher its moment: the checked fields may all make
	// ordinary events, but none of them may carry the marker.
	time.Sleep(500 * time.Millisecond)
	f.push(evLine(seq+1, `"kind":"tool","pkg":"done"`))
	feedUntil(t, ts, 1)
	for _, e := range ts.s.activityRunners.Snapshot(0, 0) {
		if strings.Contains(e.Sentence, "EVIL") {
			t.Errorf("hostile text reached a sentence: %q", e.Sentence)
		}
	}
	// The fields an egress line checks (kind, job, agent, host, target,
	// verdict, rule) dropped their lines; a field the kind ignores may
	// still have made its ordinary event.
	if n := ts.s.activityRunners.dropped()["st"]; n < 7 {
		t.Errorf("%d lines dropped, want at least the 7 checked fields", n)
	}
	if fields < 12 {
		t.Errorf("only %d string fields seen, the struct grew past the test?", fields)
	}
}

// A finished minute's counts must survive until the summary is
// written: a steady flood rolls the minute on its own events, and the
// runner that floods is the one that must be heard of.
func TestRunnerEventsSummarySurvivesRoll(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0f0f0f0f0f0f0f0f", 5000)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	for i := 1; i <= 200; i++ {
		f.push(evLine(uint64(i), `"kind":"tool","pkg":"p"`))
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ts.s.activityRunners.skipped("st") >= 80 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Minute 2 begins with the next event, before any ticker flush.
	ts.s.activityRunners.mu.Lock()
	ts.s.activityRunners.wire["st"].minute--
	ts.s.activityRunners.mu.Unlock()
	f.push(evLine(201, `"kind":"tool","pkg":"q"`))
	feedUntil(t, ts, 121) // 120 + the first event of the new minute
	ts.s.activityRunners.flushMinutes()
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "80 left out") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(strings.Join(runnerEventsOf(ts), "\n"), "st wrote more than its share of events in a minute: 80 left out.") {
		t.Errorf("the flooded minute went unheard:\n%s", strings.Join(runnerEventsOf(ts), "\n"))
	}
}

// The allowed total at a job's end is routine bookkeeping, not news: it
// says how many MORE requests went out, it stays out of the default
// view, and the first "may reach" keeps the visible spot.
func TestRunnerEventsAllowedTotalIsPoll(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "0123456789abcdef", 20)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(egressLine(1, `"host":"api.example.org","target":"host","port":443,"verdict":"allowed","rule":""`))
	feedUntil(t, ts, 1)
	f.push(egressLine(2, `"host":"api.example.org","target":"host","port":443,"verdict":"allowed","rule":"","count":3`))
	f.push(egressLine(3, `"kind":"tool","pkg":"after"`))
	feedUntil(t, ts, 2)
	all := strings.Join(runnerEventsOf(ts), "\n")
	if strings.Contains(all, "may reach api.example.org:443. 3 times.") {
		t.Errorf("the total reads like a new decision:\n%s", all)
	}
	if !strings.Contains(all, "act-live on st may reach api.example.org:443.") {
		t.Errorf("the first allowed line vanished:\n%s", all)
	}
	// The total exists - in the poll view, marked routine.
	deadline := time.Now().Add(5 * time.Second)
	var poll []string
	total := false
	for time.Now().Before(deadline) {
		poll = poll[:0]
		for _, e := range ts.s.activityRunners.snapshot(0, true, ts.s.activity.NewestSeq(), 0) {
			poll = append(poll, e.Sentence)
			if strings.Contains(e.Sentence, "reached api.example.org:443 3 more times.") && !e.Poll {
				t.Errorf("the total is not marked routine: %q", e.Sentence)
			}
		}
		if strings.Contains(strings.Join(poll, "\n"), "reached api.example.org:443 3 more times.") {
			total = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !total {
		t.Errorf("no total line in the poll view: %v", poll)
	}
}

// The checkpoint stores the runner's own seq; on load it must not be
// taken for a number of the Control Center's line (that is the mix the
// checkpoint rule exists to prevent).
func TestRunnerEventsCheckpointGseqStartsQuiet(t *testing.T) {
	ts := newTestServer(t)
	re := ts.s.activityRunners
	raw, err := json.Marshal(map[string]ckptEntry{"st": {Boot: "aabbccddeeff0011", Seq: 500}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(re.ckptPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	re.loadCheckpoint()
	c := re.cursor["st"]
	if c == nil || c.seq != 500 {
		t.Fatalf("cursor %+v, want seq 500", c)
	}
	if c.gseq != 0 {
		t.Errorf("gseq = %d, want 0: the file holds no event with that number", c.gseq)
	}
}

// A known runner that restarted and has already dropped the start of its new
// log: what is gone is said, even when a machine step comes first.
func TestRunnerEventsMissedAfterARestart(t *testing.T) {
	ts := newTestServer(t)
	f := newActivityFeedRunner(t, "aabbccddeeff0011", 5)
	addRunnerConfig(t, ts, f.socket)
	f.nextConn(t)
	f.push(evLine(1, `"kind":"tool","pkg":"one"`))
	feedUntil(t, ts, 1)
	f.setBoot("1122334455667788", 1500)
	f.nextConn(t)
	f.push(evLine(501, `"kind":"tool","pkg":"late"`))
	feedUntil(t, ts, 3)
	if got := strings.Join(runnerEventsOf(ts), "|"); !strings.Contains(got, "500 events were missed on st") {
		t.Errorf("the lost start is not said: %q", got)
	}
}

// Right after a rotation the newest file is empty: the events and the number
// line come from the rotated one.
func TestRunnerEventsReloadARotatedLog(t *testing.T) {
	ts := newTestServer(t)
	line, err := json.Marshal(activity.Event{Seq: 41, Time: time.Now(), Source: "runner:st", Runner: "st", Kind: "tool", Sentence: "from before"})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "activity-runners.jsonl.1"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	re := &runnerEvents{s: ts.s, dir: dir, rings: map[string][]activity.Event{}}
	re.loadTail()
	if n := len(re.rings["st"]); n != 1 {
		t.Errorf("%d events came back, want 1", n)
	}
	if n := ts.s.activity.NewestSeq(); n < 41 {
		t.Errorf("the number line goes on from %d, below the 41 on disk", n)
	}
}
