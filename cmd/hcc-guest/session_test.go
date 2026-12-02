package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fake agent is this same test binary started again: TestMain sees the
// marker and runs the fake instead of the tests, so its stdout holds only
// what the agent prints and its exit code is the agent's.
func TestMain(m *testing.M) {
	if os.Getenv("HCC_FAKE_AGENT") == "1" {
		os.Exit(fakeAgent())
	}
	os.Exit(m.Run())
}

// fakeAgent stands in for Claude Code: it echoes every line it is given on
// stdin as one assistant line, and exits when its input closes.
func fakeAgent() int {
	if code := os.Getenv("HCC_FAKE_EXIT"); code != "" {
		fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"leaving"}]}}`)
		return atoi(code)
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		if os.Getenv("HCC_FAKE_RAW") == "1" {
			// Hand the line back untouched, so a test can check its shape.
			out, _ := json.Marshal(map[string]any{"type": "raw", "line": sc.Text()})
			os.Stdout.Write(append(out, '\n'))
			continue
		}
		var in struct {
			Message struct {
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		text := sc.Text()
		if err := json.Unmarshal([]byte(text), &in); err == nil && len(in.Message.Content) > 0 {
			text = in.Message.Content[0].Text
		}
		out, _ := json.Marshal(map[string]any{
			"type":    "assistant",
			"message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "echo: " + text}}},
		})
		os.Stdout.Write(append(out, '\n'))
	}
	return 0
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 1
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// fakeProxy stands in for the job's egress proxy: it records every line the
// relay posts and hands out what the runner would answer.
type fakeProxy struct {
	mu     sync.Mutex
	lines  []string // every line posted to /session/events, in order
	inbox  []string // answers to the next inbox polls
	broken int      // how many requests die without an answer
	bad    int      // how many requests answer 500
	srv    *httptest.Server
}

func newFakeProxy(t *testing.T) *fakeProxy {
	t.Helper()
	p := &fakeProxy{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hcc/v1/session/events", func(w http.ResponseWriter, req *http.Request) {
		switch {
		case !p.ok():
			drop(w)
			return
		case !p.okBad():
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		body, _ := io.ReadAll(req.Body)
		p.mu.Lock()
		for _, l := range strings.Split(string(body), "\n") {
			if l = strings.TrimSpace(l); l != "" {
				p.lines = append(p.lines, l)
			}
		}
		p.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /hcc/v1/session/inbox", func(w http.ResponseWriter, req *http.Request) {
		switch {
		case !p.ok():
			drop(w)
			return
		case !p.okBad():
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		p.mu.Lock()
		var msg string
		if len(p.inbox) > 0 {
			msg, p.inbox = p.inbox[0], p.inbox[1:]
		}
		p.mu.Unlock()
		if msg == "END" {
			_ = json.NewEncoder(w).Encode(map[string]bool{"end": true})
			return
		}
		if msg != "" {
			_ = json.NewEncoder(w).Encode(map[string][]string{"messages": {msg}})
			return
		}
		// A real inbox long-polls; do not let the relay spin here.
		time.Sleep(20 * time.Millisecond)
		w.WriteHeader(http.StatusNoContent)
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

// drop answers nothing at all, the way a proxy that is not up yet does.
func drop(w http.ResponseWriter) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	c, _, err := hj.Hijack()
	if err != nil {
		return
	}
	_ = c.Close()
}

func (p *fakeProxy) ok() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.broken > 0 {
		p.broken--
		return false
	}
	return true
}

func (p *fakeProxy) okBad() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bad > 0 {
		p.bad--
		return false
	}
	return true
}

func (p *fakeProxy) address() string { return strings.TrimPrefix(p.srv.URL, "http://") }

func (p *fakeProxy) posted() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.lines...)
}

func (p *fakeProxy) waitLines(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got := p.posted()
		if len(got) >= n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the relay posted %d line(s), want at least %d: %v", len(got), n, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// runRelay starts the relay against p with the fake agent as its command.
func runRelay(t *testing.T, p *fakeProxy, prompt string, env ...string) (int, *bytes.Buffer) {
	t.Helper()
	// The fake agent is this same binary, so what the relay passes on is
	// what the child inherits.
	t.Setenv("HCC_SESSION_API", p.address())
	t.Setenv("HCC_FAKE_AGENT", "1")
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}
	out := &bytes.Buffer{}
	args := []string{"session", "--", os.Args[0]}
	code := run(args, strings.NewReader(prompt), out, io.Discard)
	return code, out
}

// The first thing the agent sees is its prompt, in the one JSON shape
// Claude Code's stream input expects.
// The first thing the agent sees is its prompt, as one user line in the
// exact shape Claude Code's stream input expects.
func TestSessionRelayPromptShape(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"END"}
	code, _ := runRelay(t, p, "hello world", "HCC_FAKE_RAW=1")
	if code != 0 {
		t.Fatalf("relay exit = %d, want 0", code)
	}
	var got struct {
		Line string `json:"line"`
	}
	if err := json.Unmarshal([]byte(p.waitLines(t, 1)[0]), &got); err != nil {
		t.Fatalf("the fake did not hand back its input line: %v", err)
	}
	want := `{"type":"user","message":{"role":"user","content":[{"type":"text","text":"hello world"}]}}`
	if got.Line != want {
		t.Errorf("the prompt line is wrong:\n got %s\nwant %s", got.Line, want)
	}
}

// A task prompt is often several lines; all of it is the first message.
func TestSessionRelayMultiLinePrompt(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"END"}
	code, _ := runRelay(t, p, "line one\nline two\n", "HCC_FAKE_RAW=1")
	if code != 0 {
		t.Fatalf("relay exit = %d, want 0", code)
	}
	var got struct {
		Line string `json:"line"`
	}
	if err := json.Unmarshal([]byte(p.waitLines(t, 1)[0]), &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Line, `\nline two`) || !strings.HasPrefix(got.Line, `{"type":"user"`) {
		t.Errorf("the second line of the prompt was lost: %s", got.Line)
	}
}

// The prompt reaches the agent as its text, the agent's answer goes to the
// runner and to the console, and a message written back reaches the agent.
func TestSessionRelaySendsThePrompt(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"END"}
	code, out := runRelay(t, p, "hello world")
	if code != 0 {
		t.Fatalf("relay exit = %d, want 0", code)
	}
	// The fake parses the user line and echoes its text: so this proves the
	// prompt arrived as a well-formed user line with the prompt as its text.
	if got := strings.Join(p.waitLines(t, 1), "\n"); !strings.Contains(got, "echo: hello world") {
		t.Errorf("the agent did not get the prompt as its text: %s", got)
	}
	if !strings.Contains(out.String(), "echo: hello world") {
		t.Errorf("the console lost the agent's line: %q", out.String())
	}
}

// A message from a person reaches the agent's stdin as another user line.
func TestSessionRelayDeliversMessages(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"keep going", "END"}
	code, _ := runRelay(t, p, "start")
	if code != 0 {
		t.Fatalf("relay exit = %d, want 0", code)
	}
	joined := strings.Join(p.waitLines(t, 2), "\n")
	if !strings.Contains(joined, "echo: keep going") {
		t.Errorf("the message never reached the agent: %s", joined)
	}
}

// {"end":true} closes the agent's stdin, so it finishes and the session
// ends with its results; the relay leaves with the agent's exit code.
func TestSessionRelayEnd(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"END"}
	code, _ := runRelay(t, p, "start")
	if code != 0 {
		t.Errorf("relay exit = %d, want the agent's 0", code)
	}
}

func TestSessionRelayKeepsTheExitCode(t *testing.T) {
	p := newFakeProxy(t)
	p.inbox = []string{"END"}
	code, _ := runRelay(t, p, "start", "HCC_FAKE_EXIT=3")
	if code != 3 {
		t.Errorf("relay exit = %d, want the agent's 3", code)
	}
	// Its last output still reached the runner.
	if !strings.Contains(strings.Join(p.posted(), "\n"), "leaving") {
		t.Errorf("the last output was lost: %v", p.posted())
	}
}

// A proxy that is not reachable yet, or that answers badly, must not kill
// the agent: the lines are retried and still arrive.
func TestSessionRelayRetriesProxyErrors(t *testing.T) {
	p := newFakeProxy(t)
	p.broken = 1
	p.bad = 2
	p.inbox = []string{"keep going", "END"}
	code, _ := runRelay(t, p, "start")
	if code != 0 {
		t.Fatalf("relay exit = %d, want 0", code)
	}
	joined := strings.Join(p.waitLines(t, 2), "\n")
	if !strings.Contains(joined, "echo: start") || !strings.Contains(joined, "echo: keep going") {
		t.Errorf("the conversation did not survive the outage: %s", joined)
	}
}

// Without a proxy address there is nowhere to send anything.
func TestSessionRelayNeedsTheProxy(t *testing.T) {
	t.Setenv("HCC_SESSION_API", "")
	errs := &bytes.Buffer{}
	if code := run([]string{"session", "--", "/bin/true"}, strings.NewReader("hi"), io.Discard, errs); code != 2 {
		t.Errorf("exit = %d, want 2", code)
	}
	if !strings.Contains(errs.String(), "HCC_SESSION_API") {
		t.Errorf("the error does not name what is missing: %q", errs.String())
	}
}
