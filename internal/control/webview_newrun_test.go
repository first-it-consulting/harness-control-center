package control

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// A browser that goes away while the runner still fetches the job's tools
// neither ends the start nor turns it into a failure.
func TestARunStartsThoughTheBrowserLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix sockets")
	}
	behind := startRunner(t)
	dir, err := os.MkdirTemp("/tmp", "hcc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	slow := filepath.Join(dir, "slow.sock")
	l, err := net.Listen("unix", slow)
	if err != nil {
		t.Fatal(err)
	}
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) { r.Out.URL.Scheme, r.Out.URL.Host = "http", "runner" },
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", behind)
		}},
	}
	srv := &http.Server{ReadHeaderTimeout: time.Minute, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/jobs" {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			leave()
			time.Sleep(200 * time.Millisecond)
		}
		proxy.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	ts := newTestServer(t)
	var ref map[string]any
	ts.do(http.MethodPost, "/api/runners", RunnerRef{Name: "local", Socket: slow}, &ref)
	body, _ := json.Marshal(runRequest{Runner: "local", YAML: okHarness, Confirmed: true})
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/runs", strings.NewReader(string(body))).WithContext(ctx)
	req.Header.Set("Origin", "http://"+host)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(sessionHeader, ts.session)
	rec := httptest.NewRecorder()
	ts.s.ServeHTTP(rec, req)
	if ctx.Err() == nil {
		t.Fatal("the start never reached the runner")
	}
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"id":"job-`) {
		t.Errorf("the start the browser did not wait for: %d %s", rec.Code, rec.Body.String())
	}
}

// A page that shows an ended run hears of the next one. It once stopped asking
// for good: opened a moment before a run began, it showed the failure of the
// day before while the new run was working.
func TestAgentPageGoesOnToANewRun(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [], trigger: "", reach: { hosts: [] } };
const old = { runner: "local", id: "job-old", harness: "a", state: "failed", error: "yesterday's trouble", created: "2026-12-23T10:00:00Z", prompt: "p" };
const next = { runner: "local", id: "job-new", harness: "a", state: "running", created: "2026-12-24T17:00:00Z", prompt: "p" };
const mount = async (more, text = "HCC-GUEST-UP\n") => {
  globalThis.location = { hash: "#/agent/a", assign: () => {} };
  const jobs = [old], calls = [];
  const api = async (method, path) => {
    calls.push(path);
    if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
    if (path === "/api/jobs") return { jobs: jobs.slice(), errors: {} };
    if (path === "/api/runners") return [{ name: "local", status: { target: "local", maxConcurrent: 2, running: 0 } }];
    if (path === "/api/schedules") return { schedules: [], errors: {} };
    if (path === "/api/approvals") return { approvals: [] };
    if (path === "/api/approvals/decisions") return { decisions: [] };
    if (path === "/api/agents") return { agents: [] };
    if (path.endsWith("/console")) return { text };
    if (/\/jobs\/[^/]+$/.test(path)) return jobs.find((j) => path.endsWith(j.id));
    return {};
  };
  const root = document.createElement("div");
  document.body.append(root);
  const view = agentView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {}, fmtTime: String,
    fmtDuration: () => "", fmtBytes: String, plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true },
    { harness: "a", root, ...more });
  await view.load();
  return { root, view, jobs, calls };
};
let p = await mount({});
if (!p.view.settled() || !p.root.textContent.includes("yesterday's trouble")) throw new Error("the ended run is not shown");
p.calls.length = 0;
await p.view.look();
if (p.calls.join() !== "/api/jobs") throw new Error("a look without news reads the whole page: " + p.calls);
p.jobs.unshift(next);
await p.view.look();
if (p.root.textContent.includes("yesterday's trouble")) throw new Error("the page stays on the old failure");
if (p.view.settled()) throw new Error("the new run is not followed");
// A run the person chose stays, and the new one is named above it.
p = await mount({ runner: "local", id: "job-old" });
p.jobs.unshift(next);
await p.view.look();
if (!p.root.textContent.includes("yesterday's trouble")) throw new Error("the chosen run was taken away");
if (!p.root.textContent.includes("1 run going:")) throw new Error("the new run is not named");
// Why the tools were not installed is no list of tools.
p = await mount({}, "HCC-TOOLS-ERROR apk failed: required by: world[x.apk]\nHCC-RESULT-END exit=1\n");
if (!p.root.textContent.includes("None beyond the image's own.")) throw new Error("the error's words stand as tools");
// Two installed, and one the image carried already with its own version.
p = await mount({}, "HCC-TOOLS installed: jq tree\nHCC-TOOLS-KEPT busybox@1.37.0-r31\nHCC-RESULT-END exit=1\n");
const tags = [];
const walk = (n) => { if (n.className === "agent-tag") tags.push(n.textContent); (n.childNodes || n.children || []).forEach(walk); };
walk(p.root);
for (const w of ["jq", "tree", "busybox 1.37.0-r31 (from the image)"]) if (!tags.includes(w)) throw new Error("the tools lack " + w + ": " + tags.join("|"));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
