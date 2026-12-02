package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// superviseServer stands in for the runner's supervise API and records the
// requests it got, so a test can check the path, the query and the body the
// command sent.
func superviseServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("HCC_SUPERVISE_API", strings.TrimPrefix(strings.TrimPrefix(srv.URL, "http://"), "https://"))
}

func superviseOK(t *testing.T, w http.ResponseWriter, body string) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func TestSuperviseList(t *testing.T) {
	var got string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Method + " " + r.URL.Path
		if r.URL.Path != "/hcc/v1/supervise/agents" {
			http.NotFound(w, r)
			return
		}
		superviseOK(t, w, `{"agents":[{"harness":"worker","description":"do the thing","jobs":[{"id":"job-1","state":"running"}]},{"harness":"other","jobs":[]}]}`)
	})
	var out, errs strings.Builder
	if code := run([]string{"supervise", "list"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if got != "GET /hcc/v1/supervise/agents" {
		t.Errorf("the command asked %q", got)
	}
	s := out.String()
	if !strings.Contains(s, "worker") || !strings.Contains(s, "job-1") || !strings.Contains(s, "running") {
		t.Errorf("list lost an agent or its run:\n%s", s)
	}
	if !strings.Contains(s, "other") || !strings.Contains(s, "no runs") {
		t.Errorf("the agent without runs is not said plainly:\n%s", s)
	}
}

func TestSuperviseReadsFromTheCursor(t *testing.T) {
	var query string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		superviseOK(t, w, `{"events":[{"seq":7,"at":"2026-12-02T10:00:00Z","kind":"text","author":"agent","text":"the diff is ready"}],"next":7}`)
	})
	var out, errs strings.Builder
	if code := run([]string{"supervise", "read", "job-1", "--after", "5"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if query != "after=5" {
		t.Errorf("query = %q, want after=5", query)
	}
	if !strings.Contains(out.String(), "the diff is ready") {
		t.Errorf("the event text is missing:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "next: 7") {
		t.Errorf("the command did not hand back the cursor to read on from:\n%s", out.String())
	}
}

func TestSuperviseSaysFromArguments(t *testing.T) {
	var body string
	var path string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		superviseOK(t, w, `{"ok":true}`)
	})
	var out, errs strings.Builder
	if code := run([]string{"supervise", "say", "job-1", "send the draft first"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if path != "/hcc/v1/supervise/jobs/job-1/messages" {
		t.Errorf("path = %q", path)
	}
	if body != `{"text":"send the draft first"}` {
		t.Errorf("body = %s", body)
	}
}

func TestSuperviseSaysFromStdin(t *testing.T) {
	var body string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		superviseOK(t, w, `{"ok":true}`)
	})
	var out, errs strings.Builder
	if code := run([]string{"supervise", "say", "job-1"}, strings.NewReader("a word from the supervisor\n"), &out, &errs); code != 0 {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	if body != `{"text":"a word from the supervisor"}` {
		t.Errorf("body = %s, want the stdin line with its newline trimmed", body)
	}
}

func TestSuperviseStartAndStop(t *testing.T) {
	var paths []string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		if r.URL.Path == "/hcc/v1/supervise/agents/worker/start" {
			superviseOK(t, w, `{"id":"job-9","harness":"worker"}`)
			return
		}
		superviseOK(t, w, `{"ok":true}`)
	})
	var out, errs strings.Builder
	if code := run([]string{"supervise", "start", "worker"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("start exit %d: %s", code, errs.String())
	}
	if !strings.Contains(out.String(), "job-9") {
		t.Errorf("start did not print the new job id:\n%s", out.String())
	}
	if code := run([]string{"supervise", "stop", "job-1"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("stop exit %d: %s", code, errs.String())
	}
	want := []string{"POST /hcc/v1/supervise/agents/worker/start", "POST /hcc/v1/supervise/jobs/job-1/stop"}
	if strings.Join(paths, ",") != strings.Join(want, ",") {
		t.Errorf("paths = %v, want %v", paths, want)
	}
}

// The runner's own refusal words have to reach the supervisor: "you may not
// start more" and "that gate is not one of yours" are what its prompt can
// act on, and a refusal is an exit code, not a silent zero.
func TestSuperviseReportsTheRunnerRefusal(t *testing.T) {
	superviseServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		superviseOK(t, w, `{"error":"supervise: it may start up to 4 runs of its agents, and it has used them"}`)
	})
	var out, errs strings.Builder
	code := run([]string{"supervise", "start", "worker"}, strings.NewReader(""), &out, &errs)
	if code == 0 {
		t.Fatal("a refused start exited 0")
	}
	if !strings.Contains(errs.String(), "it has used them") {
		t.Errorf("the runner's reason did not reach stderr:\n%s", errs.String())
	}
}

func TestSuperviseWithoutTheAPI(t *testing.T) {
	t.Setenv("HCC_SUPERVISE_API", "")
	var out, errs strings.Builder
	if code := run([]string{"supervise", "list"}, strings.NewReader(""), &out, &errs); code != 2 {
		t.Errorf("exit %d, want 2: %s", code, errs.String())
	}
}

// A supervisor that may approve has to see the gates and answer them, or
// be refused with the runner's words: the API mounts these only when
// approving is on, and the command is the only hand the guest has.
func TestSuperviseApprovalsAndDecide(t *testing.T) {
	var got []string
	var bodies []string
	superviseServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(b))
		}
		if r.URL.Path == "/hcc/v1/supervise/approvals" {
			superviseOK(t, w, `{"approvals":[{"id":"ap1","jobId":"job-1","harness":"worker","method":"POST","host":"git.example","path":"/push","actions":["git.push"]}]}`)
			return
		}
		superviseOK(t, w, `{"ok":true,"decidedBy":"supervisor"}`)
	})
	var out, errs strings.Builder
	if code := cmdSupervise([]string{"approvals"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("approvals exit %d: %s", code, errs.String())
	}
	if !strings.Contains(out.String(), "ap1") || !strings.Contains(out.String(), "POST git.example/push") {
		t.Errorf("approvals printed:\n%s", out.String())
	}
	if code := cmdSupervise([]string{"decide", "ap1", "yes", "the", "push", "is", "the", "task"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("decide exit %d: %s", code, errs.String())
	}
	if code := cmdSupervise([]string{"decide", "ap1", "no", "not", "this"}, strings.NewReader(""), &out, &errs); code != 0 {
		t.Fatalf("decide no exit %d: %s", code, errs.String())
	}
	if len(bodies) != 2 ||
		!strings.Contains(bodies[0], `"approve":true`) || !strings.Contains(bodies[0], `"reason":"the push is the task"`) ||
		!strings.Contains(bodies[1], `"approve":false`) || !strings.Contains(bodies[1], `"reason":"not this"`) {
		t.Errorf("decide bodies = %v", bodies)
	}
	// A decision without a reason is refused before anything is sent: the
	// runner demands one, and the supervisor learns it here, cheaply.
	errs.Reset()
	if code := cmdSupervise([]string{"decide", "ap1", "yes"}, strings.NewReader(""), &out, &errs); code != 1 {
		t.Errorf("decide without a reason exited %d, want 1: %s", code, errs.String())
	}
	}
