package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// stripCSSComments removes CSS block comments (Go's regexp has no
// lookahead, so this walks the comment pairs by hand).
var stripCSSComments = regexp.MustCompile(`/\*(.|\n)*?\*/`)

// These tests run the web views in node against a small DOM, because the Go
// tests cannot see what a browser sees: a wrong argument to a DOM call, a
// row that never appears, a control that stays offered after it is dead.
// The stub is strict where a browser is strict - replaceChildren takes
// nodes, one per argument, and throws on anything else. It needs node;
// without it the tests skip and the browser check stays the only proof.

func runViewTest(t *testing.T, body string, files map[string]string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the web views are only checked in the browser")
	}
	src := body
	for name, path := range files {
		abs, err := filepath.Abs(filepath.Join("web", path))
		if err != nil {
			t.Fatal(err)
		}
		// node's module loader takes a URL, and on Windows it reads a bare
		// "d:\..." as a protocol, so hand it the file URL it asks for.
		src = strings.ReplaceAll(src, "__"+name+"__", "file:///"+strings.TrimPrefix(filepath.ToSlash(abs), "/"))
	}
	dir := t.TempDir()
	harness := filepath.Join(dir, "harness.mjs")
	if err := os.WriteFile(harness, []byte(domStub+src), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, harness).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := string(out); strings.TrimSpace(got) != "OK" {
		t.Fatalf("the view did not behave as expected: %s", got)
	}
}

// TestWebModulesParse checks every embedded module parses. The view tests
// below load the modules they exercise, so a syntax error in a file no view
// test imports - or in one they import only as text - reaches a browser and
// blanks the whole app: the module never runs, the page stays empty, and
// nothing in the console says why. node is the browser's own parser here;
// without it the test skips, as the rest of this file does.
func TestWebModulesParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the web views are only checked in the browser")
	}
	dir := t.TempDir()
	files, err := filepath.Glob(filepath.Join("web", "*.js"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no web modules found")
	}
	for _, f := range files {
		base := strings.TrimSuffix(filepath.Base(f), ".js")
		// node decides the module kind from the extension, and a bare
		// ".js" is read as CommonJS, where import is a syntax error.
		mjs := filepath.Join(dir, base+".mjs")
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(mjs, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(node, "--check", mjs).CombinedOutput(); err != nil {
			t.Errorf("%s does not parse: %v\n%s", f, err, out)
		}
	}
}

// TestShellSidebar checks the shell: the four places, the agents area, the
// kill switch in the sidebar and - because a control hidden behind a menu
// is not an emergency control - another one outside the menu on a narrow
// screen.
// TestRouterDispatch drives the router itself - the address-to-page
// decision - end to end: deep links reach their page with their parts,
// the moved front pages redirect, and a malformed or prototype-reaching
// address lands on not-found. This is why the table lives in router.js:
// app.js cannot be loaded here (it imports every page and touches the
// document at import time).
func TestRouterDispatch(t *testing.T) {
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	// The tested router must be the one the app actually uses.
	if !strings.Contains(string(app), `from "./router.js"`) || !strings.Contains(string(app), "resolveRoute(") {
		t.Fatal("app.js does not route through router.js")
	}
	runViewTest(t, `
const { resolveRoute, crumbFor } = await import(new URL("__ROUTER_JS__"));
const calls = [];
const views = {
  go: (h) => calls.push("go " + h),
  redirect: (h) => calls.push("redirect " + h),
  home: () => calls.push("home"),
  agents: () => calls.push("agents"),
  runs: (f) => calls.push("runs " + f),
  agent: (r, j, s) => calls.push("agent " + r + " " + j + " " + s),
  job: (r, j) => calls.push("job " + r + " " + j),
  harness: (n) => calls.push("harness " + n),
  harnesses: (n, t) => calls.push("harnesses " + n + " " + t),
  runner: (n, t) => calls.push("runner " + n + " " + t),
  tools: (t) => calls.push("tools " + t),
  devices: (t) => calls.push("devices " + t),
  mcpServers: () => calls.push("mcpServers"),
  mcpServer: (n, t) => calls.push("mcpServer " + n + " " + t),
  usage: () => calls.push("usage"),
  sessions: (r, j) => calls.push("sessions " + r + " " + j),
  signinSettings: () => calls.push("signinSettings"),
  preferences: () => calls.push("preferences"),
  notFound: () => calls.push("notFound"),
};
const at = (hash) => { calls.length = 0; resolveRoute(hash, views); return calls.join(";"); };
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + want); };
// The bare address is home.
eq(at(""), "home", "the bare hash");
// Dashboard has its own route; the old address redirects to it.
eq(at("#/dashboard"), "usage", "#/dashboard");
eq(at("#/usage"), "redirect #/dashboard", "#/usage");
eq(at("#/"), "home", "the empty path");
eq(at("#/home"), "home", "#/home");
// Deep links reach their page with their decoded parts.
eq(at("#/agent/r1/j7/3"), "agent r1 j7 3", "a deep agent link");
eq(at("#/agent/r%201/j%2F7"), "agent r 1 j/7 undefined", "encoded parts");
eq(at("#/job/r/j"), "job r j", "the old job address");
eq(at("#/runs"), "runs ", "runs without a filter");
eq(at("#/runs/failed"), "runs failed", "runs with a filter");
eq(at("#/new"), "harness ", "a new harness");
eq(at("#/harness/abc"), "harness abc", "a named harness");
eq(at("#/harnesses"), "harnesses undefined undefined", "the harnesses list");
eq(at("#/harnesses/claude-code"), "harnesses claude-code undefined", "a harness's page");
eq(at("#/harnesses/claude-code/versions"), "harnesses claude-code versions", "a harness tab deep link");
eq(at("#/runner/local"), "runner local undefined", "a runner");
eq(at("#/runner/local/images"), "runner local images", "a runner's tab");
eq(at("#/tools"), "tools undefined", "the tools page");
eq(at("#/tools/sets"), "tools sets", "the tools sets tab");
// The Devices page's tab rides in the address too: a bare #/devices carries
// no tab (the page opens Remote access), and #/devices/paired names it.
eq(at("#/devices"), "devices undefined", "the devices page");
eq(at("#/devices/paired"), "devices paired", "the devices paired tab");
eq(at("#/mcp-servers"), "mcpServers", "the MCP servers list");
eq(at("#/mcp-server/github"), "mcpServer github undefined", "an MCP server");
eq(at("#/mcp-server/github/tools"), "mcpServer github tools", "an MCP server's tab");
eq(at("#/signin-settings"), "signinSettings", "the sign-in settings page");
eq(at("#/account-preferences"), "preferences", "the preferences page");
eq(at("#/account-security"), "redirect #/signin-settings", "the account-security alias");
// The front pages that moved redirect instead of rendering.
eq(at("#/dashboard"), "usage", "the dashboard route");
eq(at("#/usage"), "redirect #/dashboard", "the old address redirects");
eq(at("#/jobs"), "redirect #/agents", "the old jobs page");
eq(at("#/sessions"), "redirect #/agents", "sessions without a job");
eq(at("#/sessions/r/j"), "sessions r j", "a session of a job");
// Malformed addresses reach not-found, and prototype members are not
// pages: "#/toString" must not call Object.prototype.toString.
eq(at("#/toString"), "notFound", "a prototype name");
eq(at("#/hasOwnProperty"), "notFound", "another prototype name");
eq(at("#/nope/deep/thing"), "notFound", "an unknown page");
eq(at("#/%%/"), "notFound", "an undecodable part");
// The breadcrumb names the page. A page that is itself a sidebar item
// wears its own name alone - a group in front of it would name the
// sidebar's header, not a way back. A detail page walks back through its
// group and its list: Setup › Runners › r1. The bare address - and home -
// is the word Home alone, as the mockup draws it; an unknown address keeps
// the product's name.
const cr = (parts) => crumbFor(parts).map((c) => c.label).join(" › ");
eq(cr([""]), "Home", "the bare address's crumb");
eq(cr(["home"]), "Home", "the home address's crumb");
eq(cr(["agents"]), "Agents", "the agents list wears its own name");
eq(cr(["schedules"]), "Schedules", "the schedules page wears its own name");
eq(cr(["runs"]), "Runs", "the runs page wears its own name");
eq(cr(["dashboard"]), "Dashboard", "the dashboard wears its own name");
eq(cr(["job", "r1", "job-1"]), "Runs › job-1", "a run's crumb names the run");
eq(cr(["sessions", "r1", "job-1"]), "Runs › job-1", "the old session address wears the run's crumb");
eq(cr(["job", "r1"]), "Runs", "a run address without a run wears the list");
eq(cr(["runners"]), "Runners", "a setup page's crumb");
eq(cr(["agent", "r1"]), "Agents › r1", "an agent page's crumb names the agent");
eq(cr(["runner", "r1"]), "Setup › Runners › r1", "a runner page's crumb names the runner");
eq(cr(["mcp-servers"]), "MCP servers", "the MCP list wears its own name");
eq(cr(["mcp-server", "github"]), "Setup › MCP servers › github", "an MCP server's crumb names it");
eq(cr(["mcp-server", "github", "tools"]), "Setup › MCP servers › github", "the tab stays out of the crumb");
eq(cr(["agent"]), "Agents", "an agent address without a name wears the list's crumb");
eq(cr(["devices"]), "Devices", "the account's pages wear their own names");
eq(cr(["signin-settings"]), "Password & sessions", "the password page's crumb");
eq(cr(["account-preferences"]), "Preferences", "the preferences page's crumb");
eq(cr(["harness"]), "Agents › New agent", "the new editor's crumb");
eq(cr(["new"]), "Agents › New agent", "the other new address wears the same crumb");
eq(cr(["harness", "web-01"]), "Agents › web-01 › Edit", "the editor's crumb names the agent");
eq(cr(["jobs"]), "Agents", "the old jobs address wears the list's crumb");
eq(cr(["harnesses"]), "Setup › Harnesses", "the harnesses list wears its group");
eq(cr(["harnesses", "claude-code"]), "Setup › Harnesses › claude-code", "a harness's crumb names it");
eq(cr(["harnesses", "claude-code", "versions"]), "Setup › Harnesses › claude-code", "the tab is not in the crumb");
eq(cr(["usage"]), "Dashboard", "the old usage address wears the dashboard's crumb");
eq(cr(["settings"]), "Runners", "the bare settings hub wears the first setup page's crumb");
eq(cr(["settings", "models"]), "Models", "an old settings bookmark wears its page's crumb");
eq(cr(["account-security"]), "Password & sessions", "the alias wears the page's crumb");
eq(cr(["nope"]), "Page not found", "an unknown address's crumb is the page's own words");
console.log("OK");
`, map[string]string{"ROUTER_JS": "router.js"})
}

// TestShellTooltipRefresh checks the fact behind the sidebar's rebuild
// key: a row's tooltip carries the state words, so a change that lands
// only in the tooltip (and in the dot's colour that follows them) must
// rebuild the row - a stale tooltip or a stale red dot is a lie about
// the agent.
func TestShellTooltipRefresh(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
let status = "failed";
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents: [{ name: "watched", description: "", risk: "low", target: "server:h", status }], errors: {} };
};
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} }, mount);
await shell.refreshAgents();
const rowOf = () => {
  const walk = (el) => {
    for (const c of el.childNodes || []) {
      if (c.tagName === "a" && (c.className || "").includes("nav-agent")) return c;
      const deeper = walk(c);
      if (deeper) return deeper;
    }
    return null;
  };
  return walk(mount);
};
const row1 = rowOf();
if (!row1) throw new Error("the sidebar shows no row");
if (!(row1.childNodes[0].className || "").includes(" r")) throw new Error("a failed agent's dot is not red: " + row1.childNodes[0].className);
status = "idle";
await shell.refreshAgents();
const row2 = rowOf();
if ((row2.childNodes[0].className || "").includes(" r")) {
  throw new Error("the dot still says failed: the row was not rebuilt for a tooltip-only change");
}
if (!(row2.getAttribute("title") || "").includes("idle")) {
  throw new Error("the tooltip still says failed: " + row2.getAttribute("title"));
}
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellSidebarSessionCount checks the sidebar's answer to open sessions:
// the badge wears the number of things waiting for a person - approvals
// first, then the sessions - even for a single one, because a yellow dot on
// its own says nothing to a person who does not know what the dot means.
func TestShellSidebarSessionCount(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents: [
    { name: "write-me-poem", status: "needs_you", waiting: 2, target: "server:h" },
    { name: "lone", status: "needs_you", waiting: 1, target: "server:h" },
    { name: "asked", status: "needs_you", waiting: 3, approvals: 1, target: "server:h" },
    { name: "quiet", status: "idle", target: "server:h" },
  ], errors: {} };
};
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} }, mount);
await shell.refreshAgents();
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const hasClass = (el, cls) => String((el.className || "")).split(/\s+/).includes(cls);
const rows = () => walk(mount).filter((c) => c.tagName === "a" && hasClass(c, "nav-agent"));
const row = (name) => rows().find((r) => r.textContent.includes(name));
const badge = (r) => walk(r).find((c) => hasClass(c, "nav-badge"));
// Two waiting sessions wear their number in the badge, and the number is
// not repeated beside the name.
const many = row("write-me-poem");
const mb = badge(many);
if (!mb || mb.textContent !== "2") {
  throw new Error("two waiting sessions wear no number: " + (mb ? mb.textContent : "no badge"));
}
if ((mb.getAttribute("title") || "") !== "2 open sessions waiting") {
  throw new Error("the badge's tooltip says: " + mb.getAttribute("title"));
}
if (many.textContent.includes("(")) throw new Error("the number is worn twice: " + many.textContent);
// One waiting session wears its number too: the dot alone is not an answer.
const lone = row("lone");
const lb = badge(lone);
if (!lb || lb.textContent !== "1") {
  throw new Error("one waiting session wears no number: " + (lb ? lb.textContent : "no badge"));
}
if ((lb.getAttribute("title") || "") !== "waits for you") {
  throw new Error("the single session's words are: " + lb.getAttribute("title"));
}
// The waiting row's yellow badge IS its state: the dot is already yellow,
// so a word beside the badge would only crowd the name. The row wears no
// state word at all; the phrase lives in the badge's title.
const loneWord = walk(lone).find((c) => hasClass(c, "nav-state"));
if (loneWord) throw new Error("a waiting row crowds its name with a word: " + lone.textContent);
// Approvals take the badge - they are the sharper ask - and the waiting
// sessions keep a muted number of their own beside the name.
const asked = row("asked");
const ab = badge(asked);
if (!ab || ab.textContent !== "1") {
  throw new Error("the approvals badge is wrong: " + (ab ? ab.textContent : "no badge"));
}
if ((ab.getAttribute("title") || "") !== "1 approval waiting") {
  throw new Error("the approvals tooltip says: " + ab.getAttribute("title"));
}
if (!asked.textContent.includes("asked (3)")) {
  throw new Error("the waiting sessions lost their number: " + asked.textContent);
}
const muted = walk(asked).find((c) => hasClass(c, "muted") && c.textContent.includes("(3)"));
if (!muted || (muted.getAttribute("title") || "") !== "3 open sessions") {
  throw new Error("the muted number's tooltip says: " + (muted ? muted.getAttribute("title") : "nothing"));
}
// An agent with nothing waiting wears no badge and no waiting word.
const quiet = row("quiet");
if (badge(quiet)) throw new Error("an idle agent wears a badge: " + quiet.textContent);
if (quiet.textContent.includes("waits")) throw new Error("an idle agent wears the waiting word: " + quiet.textContent);
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellSidebarPinsTheOpenAgent checks the sidebar always says where you
// are: the agent whose page is open wears its own lit row even when the
// fold's five recent rows would leave it out (the Tools page's agent table,
// the palette and a deep link all open those). The pin sits above the
// "All agents" link; an agent the library cannot name at all leaves the
// "Agents" parent wearing the light.
func TestShellSidebarPinsTheOpenAgent(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const AG = (name, mins) => ({ name, description: "", risk: "low", target: "server:h", status: "idle",
  lastEvent: "2026-12-02T09:" + String(mins).padStart(2, "0") + ":00Z" });
// Seven agents: the fold keeps the five newest, and agent-06 is the one
// it leaves out.
const names = ["agent-00", "agent-01", "agent-02", "agent-03", "agent-04", "agent-05", "agent-06"];
const agents = names.map((n, i) => AG(n, 30 - i));
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents, errors: {} };
};
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} }, mount);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const hasClass = (el, cls) => String((el.className || "")).split(/\s+/).includes(cls);
const rows = () => walk(mount).filter((c) => c.tagName === "a" && hasClass(c, "nav-agent"));
const link = () => walk(mount).find((c) => hasClass(c, "nav-all"));
const parent = () => walk(mount).find((c) => c.getAttribute && c.getAttribute("data-nav") === "agents");
await shell.refreshAgents();
if (rows().length !== 5) throw new Error("the fold lists " + rows().length + " agents, want five");
// Open the agent the fold left out: it is pinned as a lit row of its own.
shell.setActiveNav("agent", "agent-06");
if (rows().length !== 6) throw new Error("the open agent was not pinned: " + rows().length + " rows");
const pinned = rows().find((r) => hasClass(r, "active"));
if (!pinned || !pinned.textContent.includes("agent-06")) {
  throw new Error("no lit row for the open agent: " + rows().map((r) => r.textContent).join(" / "));
}
// The pin sits above the "All agents" link, inside the same sub-list.
const sub = walk(mount).find((c) => hasClass(c, "nav-sub"));
const order = sub ? sub.childNodes : [];
const pi = order.indexOf(pinned);
const li = order.indexOf(link());
if (pi < 0 || li < 0 || pi > li) throw new Error("the pin does not sit above the All agents link");
// An agent the fold already holds wears its own row's light, and no pin
// appears beside it.
shell.setActiveNav("agent", "agent-02");
if (rows().length !== 5) throw new Error("an in-fold agent gained a pin: " + rows().length + " rows");
const lit = rows().find((r) => hasClass(r, "active"));
if (!lit || !lit.textContent.includes("agent-02")) throw new Error("the in-fold agent's row is not lit");
if (hasClass(parent(), "active")) throw new Error("the Agents parent lights while its agent's row does");
// An agent the library cannot name at all: no row can wear the light, so
// the "Agents" parent takes it instead of the sidebar saying nothing.
shell.setActiveNav("agent", "ghost");
if (rows().length !== 5) throw new Error("a ghost agent was pinned: " + rows().length + " rows");
if (!hasClass(parent(), "active")) throw new Error("the Agents parent does not say where you are");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellSidebarStateDotsAndWords pins the fix for the green dot that
// read as "running": the dot is the agent's state - green runs, yellow
// waits for you, red ended badly, grey is idle - and the word at the row's
// end always says what the agent is doing now: "running", "scheduled" or
// "idle". An agent whose last run failed and that runs nothing now wears a
// red dot with the word "idle", because nothing is running; the dot's
// colour carries the result, the word the present. A waiting agent wears no
// word at all: its yellow dot and its badge are the whole sentence, and a
// word beside them would only crowd the name. The list's Last run pill asks
// the same agentState, and this test holds both surfaces to the same dot
// for every agent.
func TestShellSidebarStateDotsAndWords(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const { lastRun } = await import(new URL("__AGENTS_JS__"));
const hasClass = (el, cls) => String((el.className || "")).split(/\s+/).includes(cls);
const AG = (name, extra) => Object.assign(
  { name, description: "", risk: "low", target: "server:h", status: "idle" }, extra);
// The fold shows what waits, what runs and five of the rest, so the states
// come in two sets that each fit the fold whole.
const set1 = [
  AG("go", { status: "running", jobState: "running" }),
  AG("wait", { status: "needs_you", waiting: 2, approvals: 1, jobState: "awaiting_approval" }),
  AG("bad", { status: "failed", jobState: "failed" }),
  AG("done", { jobState: "succeeded" }),
  AG("fresh", {}),
];
const set2 = [
  AG("slow", { jobState: "timed_out" }),
  AG("stopped", { jobState: "cancelled" }),
  AG("nightly", { status: "scheduled" }),
  AG("lost", { status: "unknown" }),
];
let agents = set1;
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents, errors: {} };
};
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} }, mount);
await shell.refreshAgents();
const rows = () => {
  const out = [];
  const walk = (el) => { for (const c of el.childNodes || []) { if (hasClass(c, "nav-agent")) out.push(c); walk(c); } };
  walk(mount);
  return out;
};
const rowOf = (name) => rows().find((r) => (r.childNodes[1] && r.childNodes[1].textContent || "").startsWith(name));
const wordOf = (r) => {
  for (const c of r.childNodes || []) if (hasClass(c, "nav-state")) return c.textContent;
  return null;
};
// name: [sidebar dot, sidebar word, list pill's dot, list pill's word]
// The word says what the agent does now; a failed last run with nothing
// running wears "idle", not silence.
const want = {
  go: ["g", "running", "g", "running"],
  wait: ["y", null, "y", "needs you"],
  bad: ["r", "idle", "r", "failed"],
  done: ["n", "idle", "n", "succeeded"],
  fresh: ["n", "idle", "n", "never ran"],
  slow: ["r", "idle", "r", "ran out of time"],
  stopped: ["r", "idle", "r", "failed"],
  nightly: ["n", "scheduled", "n", "scheduled"],
  lost: ["n", null, "n", "cannot tell"],
};
const check = (list) => {
  for (const a of list) {
    const [dotWant, wordWant, pillDot, pillWord] = want[a.name];
    const r = rowOf(a.name);
    if (!r) throw new Error("no row for " + a.name + " in the sidebar");
    if (!hasClass(r.childNodes[0], "dot") || !hasClass(r.childNodes[0], dotWant)) {
      throw new Error(a.name + "'s dot is " + r.childNodes[0].className + ", want dot " + dotWant);
    }
    const w = wordOf(r);
    if (wordWant === null ? w !== null : w !== wordWant) {
      throw new Error(a.name + "'s word is " + w + ", want " + wordWant);
    }
    const pill = lastRun(a);
    if (pill[1] !== pillWord || pill[2] !== pillDot) {
      throw new Error(a.name + "'s pill is " + pill.join("/") + ", want " + pillWord + "/" + pillDot);
    }
    if (pill[2] !== dotWant) {
      throw new Error(a.name + ": the sidebar says " + dotWant + " and the list says " + pill[2]);
    }
  }
};
check(set1);
agents = set2;
await shell.refreshAgents();
check(set2);
// The lit row keeps its light and its word.
agents = set1;
await shell.refreshAgents();
shell.setActiveNav("agent", "done");
const lit = rows().find((r) => hasClass(r, "active"));
if (!lit || wordOf(lit) !== "idle") {
  throw new Error("the lit row lost its word: " + (lit ? lit.textContent : "no lit row"));
}
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js", "AGENTS_JS": "agents.js"})
}

// TestShellSidebarAllAgentsLink pins the fold's "All agents" link: it is
// there while agents are left out of the fold, under the last agent listed,
// and it stays there across a poll that changes nothing and across a route
// change. It used to vanish on the first such poll: the sub-list was rebuilt
// before the change was judged, which moved the shared link element into a
// sub-list that was never put on the page, and the fold lost it until the
// next change. When every agent fits, the link is not there - it would lead
// nowhere new.
func TestShellSidebarAllAgentsLink(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const AG = (name) => ({ name, description: "", risk: "low", target: "server:h", status: "idle" });
// Eleven agents: the fold lists the five most recent and the link tells
// about the rest.
const many = Array.from({ length: 11 }, (_, i) => AG("agent-" + String(i).padStart(2, "0")));
let agents = many;
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents, errors: {} };
};
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} }, mount);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const hasClass = (el, cls) => String((el.className || "")).split(/\s+/).includes(cls);
const link = () => walk(mount).find((c) => hasClass(c, "nav-all"));
const sub = () => walk(mount).find((c) => hasClass(c, "nav-sub"));
const rows = () => (sub() ? sub().childNodes : []).filter((c) => hasClass(c, "nav-agent"));
await shell.refreshAgents();
// The link is there, under the last agent listed, telling the count.
const l = link();
if (!l) throw new Error("the fold lists five of eleven agents and wears no All agents link");
if (!l.textContent.includes("All agents") || !l.textContent.includes("(11)")) {
  throw new Error("the link does not tell the count: " + JSON.stringify(l.textContent));
}
const kids = sub().childNodes;
if (kids[kids.length - 1] !== l) throw new Error("the link does not sit under the last agent");
if (rows().length !== 5) throw new Error("the fold lists " + rows().length + " agents, want five");
// A second poll with the same answer: the fold does not change, and the
// link must not be dragged out of it with the rebuild.
await shell.refreshAgents();
if (!link()) throw new Error("the link vanished on a poll that changed nothing");
// A route change repaints the fold (the lit row moves); the link stays.
shell.setActiveNav("agent", "agent-03");
if (!link()) throw new Error("the link vanished on a route change");
// When every agent fits, the link is not there.
agents = many.slice(0, 3);
await shell.refreshAgents();
if (link()) throw new Error("the link shows although all three agents fit the fold");
if (rows().length !== 3) throw new Error("the fold lists " + rows().length + " agents, want three");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestDrawerCloses checks that a drawer a person opened on a narrow screen
// can be put down again without hunting for the button that opened it.
func TestDrawerCloses(t *testing.T) {
	runViewTest(t, drawerBody, map[string]string{"SHELL_JS": "shell.js"})
}

const drawerBody = `
const { mountShell } = await import(new URL("__SHELL_JS__"));

const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents: [], errors: {} };
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} };
const mount = document.createElement("body");
const shell = mountShell(deps, mount);

const menu = find(mount, ".nav-menu");
const sidebar = find(mount, ".sidebar");
menu.click();
if (!(sidebar.className || "").includes("open")) throw new Error("the button did not open the drawer");

// Escape gives the page back, and says so on the button.
fireKey("Escape");
if ((sidebar.className || "").includes("open")) throw new Error("Escape left the drawer open");
if (menu.getAttribute("aria-expanded") !== "false") throw new Error("Escape left the button saying open");
// Focus was inside a drawer that is now hidden: it goes back to the button,
// not to the top of the page.
if (document.activeElement !== menu) throw new Error("Escape left the keyboard nowhere");

// Clicking beside the drawer closes it too: what is behind it is what a
// person meant to get back to.
menu.click();
if (!(sidebar.className || "").includes("open")) throw new Error("the drawer did not reopen");
const scrim = find(mount, ".nav-scrim");
if (!scrim) throw new Error("there is nothing to click beside the drawer");
scrim.click();
if ((sidebar.className || "").includes("open")) throw new Error("clicking beside the drawer left it open");

// A page that listens to the shared poll hands its listening in when it is
// replaced: otherwise every page ever opened would keep a copy of itself -
// and its DOM - behind.
const got = [];
const off = shell.subscribeAgents((d) => got.push(d.agents.length));
if (typeof off !== "function") throw new Error("subscribing gives back no way to stop");
off();
await shell.refreshAgents();
if (got.length !== 0) throw new Error("a page that left still hears the poll");

// The front page is the front page: on "#" nothing else is lit, and the
// item that opened it is the one that should be.
shell.setActiveNav("");
let home = null;
(function w(n) {
  for (const c of n.childNodes || []) {
    if (c.tagName === "a" && c.getAttribute("data-nav") === "home") home = c;
    if (c.childNodes) w(c);
  }
})(mount);
if (!home) throw new Error("the sidebar has no item for the front page");
if (!(home.className || "").includes("active")) throw new Error("the front page lights nothing");
console.log("OK");
`

// A problem with a harness file is two lines: the sentence a person acts on,
// and under it what the library said, which must not shout in the same colour.
func TestProblemLinesAreSplit(t *testing.T) {
	runViewTest(t, `
import { problemItems } from "__states__";
const bad = "spec.model.contextWindow (line 10): must be a whole number of tokens.\n" +
  "        (yaml: line 10: cannot construct !!str `+"`"+`256k`+"`"+` into int)";
const items = problemItems(h, [bad, "spec.runtime: must be one of the runtimes that exist."]);
if (items.length !== 2) throw new Error("one item per problem, got " + items.length);
const first = items[0].childNodes;
if (first.length !== 2) throw new Error("the library's line is not set apart: " + first.length);
if (!first[0].textContent.includes("must be a whole number")) throw new Error("the sentence is wrong: " + first[0].textContent);
if (first[0].textContent.includes("\n")) throw new Error("the sentence carries a raw newline");
const detail = first[1];
if (detail.className !== "muted") throw new Error("the library's line is not muted: " + detail.className);
if (!detail.textContent.includes("cannot construct")) throw new Error("the library's words were dropped: " + detail.textContent);
const second = items[1].childNodes;
if (second.length !== 1) throw new Error("a one-line problem gained a detail: " + second.length);
if (!items[1].textContent.includes("must be one of the runtimes")) throw new Error("the sentence is missing: " + items[1].textContent);
if (problemItems(h, []).length !== 0) throw new Error("no problems became something");
console.log("OK");
`, map[string]string{"states": "states.js"})
}

// TestSidebarOrdersByInstant: a runner that writes its times with a UTC
// offset and one that writes them in Z are describing the same clock, and the
// sidebar must agree. Comparing the strings puts "10:00+01:00" - which is
// 09:00 - after "09:30Z", so the older run sits on top.
func TestSidebarOrdersByInstant(t *testing.T) {
	runViewTest(t, sidebarOrderBody, map[string]string{"SHELL_JS": "shell.js"})
}

const sidebarOrderBody = `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const hasClass = (el, cls) => (el.className || "").split(/\s+/).includes(cls);
const AGENTS = [
  { name: "earlier", status: "succeeded", lastEvent: "2026-12-02T10:00:00+01:00" },
  { name: "newest", status: "succeeded", lastEvent: "2026-12-02T09:30:00Z" },
  { name: "undated", status: "succeeded" },
];
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents: AGENTS, errors: {} };
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} };
const mount = document.createElement("body");
const shell = mountShell(deps, mount);
await shell.refreshAgents();

// The agent rows in the order the sidebar put them there.
const rows = [];
(function w(n) {
  for (const c of n.childNodes || []) {
    if (hasClass(c, "nav-agent")) rows.push(c);
    if (c.childNodes) w(c);
  }
})(mount);
// The order test reads the row's name, not its whole text: the state word
// at the row's end is part of the row, but not of the order.
const names = rows.map((r) => {
  const n = r.childNodes.find((c) => hasClass(c, "nav-name"));
  return ((n ? n.textContent : r.textContent) || "").trim();
});
if (names.join(",") !== "newest,earlier,undated") {
  throw new Error("the Recent list is not ordered by the instant: " + names.join(",") +
    " (10:00+01:00 is 09:00, so it is older than 09:30Z)");
}
console.log("OK");
`

// TestSidebarKeepsAnUnchangedList: the sidebar is re-polled every few seconds.
// Rebuilding rows that did not change throws away the keyboard focus of
// anyone standing on one and resets what the mouse is over, so an unchanged
// answer has to leave the nodes alone - and an answer that did change must
// still be rendered.
func TestSidebarKeepsAnUnchangedList(t *testing.T) {
	runViewTest(t, sidebarSteadyBody, map[string]string{"SHELL_JS": "shell.js"})
}

const sidebarSteadyBody = `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const hasClass = (el, cls) => (el.className || "").split(/\s+/).includes(cls);
let payload = { agents: [], errors: {} };
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return payload;
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} };
const mount = document.createElement("body");
const shell = mountShell(deps, mount);
const area = find(mount, ".nav-fold-box");

// Nothing to show is a fact worth saying, not a blank space.
await shell.refreshAgents();
if (!area.textContent.includes("No agents yet")) {
  throw new Error("an empty library says nothing: " + area.textContent);
}

function rows() {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (hasClass(c, "nav-agent")) out.push(c);
      if (c.childNodes) w(c);
    }
  })(mount);
  return out;
}

payload = { agents: [{ name: "one", status: "succeeded", lastEvent: "2026-12-02T09:30:00Z" }], errors: {} };
await shell.refreshAgents();
const first = rows();
if (first.length !== 1) throw new Error("one agent did not make one row: " + first.length);

// The same answer again: the row must be the very same node, because a new
// node is a lost focus and a lost hover.
await shell.refreshAgents();
const again = rows();
if (again.length !== 1 || again[0] !== first[0]) {
  throw new Error("an unchanged answer rebuilt the rows");
}

// A different answer must be rendered: the same-node rule is not a freeze.
payload = { agents: [{ name: "two", status: "running", lastEvent: "2026-12-02T09:31:00Z" }], errors: {} };
await shell.refreshAgents();
const third = rows();
if (third.length !== 1 || third[0] === first[0]) throw new Error("a changed answer was not rendered");
if (!third[0].textContent.includes("two")) throw new Error("the new row says: " + third[0].textContent);
console.log("OK");
`

// TestHashParts: a hash is a path a person can type, paste or mangle. A
// malformed escape must not take the page down with it - decodeURIComponent
// throws, and a throw inside the router leaves an empty screen.
func TestHashParts(t *testing.T) {
	runViewTest(t, `
import { hashParts } from "__STATES_JS__";
const show = (p) => JSON.stringify(p);
if (show(hashParts("#/agent/r1/job%201")) !== show(["agent", "r1", "job 1"])) {
  throw new Error("a path with an escape: " + show(hashParts("#/agent/r1/job%201")));
}
if (show(hashParts("#/")) !== show([""])) throw new Error("the front page: " + show(hashParts("#/")));
if (show(hashParts("#")) !== show([""])) throw new Error("a bare hash: " + show(hashParts("#")));
if (show(hashParts("#agents")) !== show(["agents"])) throw new Error("no slash: " + show(hashParts("#agents")));
if (show(hashParts("#/%zz")) !== show(["%zz"])) throw new Error("a broken escape: " + show(hashParts("#/%zz")));
if (show(hashParts("#/harness/a%2Fb")) !== show(["harness", "a/b"])) {
  throw new Error("an escaped slash stays inside its part: " + show(hashParts("#/harness/a%2Fb")));
}
if (show(hashParts("#/job/r/1/extra")) !== show(["job", "r", "1", "extra"])) {
  throw new Error("a long path: " + show(hashParts("#/job/r/1/extra")));
}
// A name that really ends in a percent sign is the case the fallback is for:
// it is an unknown or known page, never a blank screen.
if (show(hashParts("#/agent/50%")) !== show(["agent", "50%"])) {
  throw new Error("a trailing percent: " + show(hashParts("#/agent/50%")));
}
// A plus is a literal plus in a path (it is not a form encoding), before and
// after the change alike - pinned so a later "tidy up" cannot quietly start
// turning it into a space.
if (show(hashParts("#/agent/a+b")) !== show(["agent", "a+b"])) {
  throw new Error("a plus: " + show(hashParts("#/agent/a+b")));
}
console.log("OK");
`, map[string]string{"STATES_JS": "states.js"})
}

func TestControlsExplained(t *testing.T) {
	runViewTest(t, explainedBody, map[string]string{
		"SHELL_JS": "shell.js", "STATES_JS": "states.js", "AGENTS_JS": "agents.js",
	})
}

func TestShellSidebar(t *testing.T) {
	runViewTest(t, shellBody, map[string]string{"SHELL_JS": "shell.js"})
}

// TestAgentPage checks the one page an agent gets: the frame that says what
// this run is, what it may touch, what it spent, and what else it has run -
// in every state a run can be in.
func TestAgentPage(t *testing.T) {
	runViewTest(t, agentBody, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentNeverRunSaysWhereItWouldRun pins the never-run page: an agent
// that has never run on a reachable runner says the run has not happened and
// where it would go, and the meta names that runner - it does not claim no
// runner is reachable. Only a world with no reachable runner says "no runner
// reachable", and then the meta names none and the pill says unknown.
func TestAgentNeverRunSaysWhereItWouldRun(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
let RUNNERS = [];
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runners") return RUNNERS;
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const deps = {
  h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView, confirmRun: async () => true,
};
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();
const topOf = (v) => walk(v.root).find((c) => c.className && String(c.className).split(" ").includes("agent-top"));
const headerPill = (v, word) => walk(topOf(v)).some((c) => c.className && String(c.className).split(" ").includes("pill") && say(c) === word);
const mount = async () => {
  const view = agentView(deps, { harness: "my agent", root: document.createElement("div") });
  await view.load();
  return view;
};

// Never run, one reachable runner: not "no runner", and the runner named.
RUNNERS = [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
let v = await mount();
let text = say(v.root);
if (text.includes("No runner reachable")) throw new Error("a reachable runner was called unreachable: " + text);
if (!text.includes("Not run yet. Run now starts it on local.")) throw new Error("the never-run page does not say where it would run: " + text);
if (!text.includes("runs on local")) throw new Error("the meta does not name the runner: " + text);
if (headerPill(v, "unknown")) throw new Error("a reachable never-run agent wears an unknown pill in the header");

// No runner at all: only now may the page say no runner is reachable.
RUNNERS = [];
v = await mount();
text = say(v.root);
if (!text.includes("No runner reachable")) throw new Error("with no runner the page does not say so: " + text);
if (text.includes("Not run yet")) throw new Error("with no runner it should not promise a run: " + text);
if (text.includes("runs on")) throw new Error("with no runner the meta names none: " + text);
if (!headerPill(v, "unknown")) throw new Error("with no runner the header pill should say unknown");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// A never-run agent's side card is not "unknown": the spec already says where
// it would run and with which model, so the card names them, the model wears
// the whole name in its title, and the conversation shows its one sentence
// instead of an empty console box that said the same thing.
func TestAgentNeverRunSideCard(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const MODEL = "ddalcu/Qwen4-35B-A3B-MLX-Serve-8bit";
const CHECK = { valid: true, name: "my agent", target: "local", model: MODEL,
  risk: "medium", reasons: [], explain: [], trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const deps = {
  h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView, confirmRun: async () => true,
};
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();

// The side card's "This session" rows, read as label/value pairs.
const kv = walk(root).find((c) => c.className && String(c.className).split(" ").includes("agent-kv"));
if (!kv) throw new Error("the side card has no key-value rows");
const cells = kv.childNodes;
const cellAfter = (label) => {
  for (let i = 0; i < cells.length - 1; i++) if (say(cells[i]) === label) return cells[i + 1];
  return null;
};
const stateCell = cellAfter("State");
if (!stateCell || say(stateCell) !== "not run yet") throw new Error("the State row is not 'not run yet': " + (stateCell ? say(stateCell) : "missing"));
if (say(cellAfter("Runner")) !== "local") throw new Error("the Runner row is not the spec target: " + say(cellAfter("Runner")));
const modelCell = cellAfter("Model");
if (!modelCell || say(modelCell) !== MODEL) throw new Error("the Model row is not the spec model: " + (modelCell ? say(modelCell) : "missing"));
if (modelCell.getAttribute("title") !== MODEL) throw new Error("the Model row does not carry the whole name in its title");
// The never-run conversation shows the one sentence, not the empty console box.
const text = say(root);
if (text.includes("No run to read.")) throw new Error("the never-run page still shows the empty console box");
if (!text.includes("Not run yet. Run now starts it on local.")) throw new Error("the one sentence is missing: " + text);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// sessionMount is the live session view on a stub runner: the clock is the
// test's, the timers are the test's to tick, and the job is a mutable object
// the test shapes before mounting.
const sessionMount = `
const REAL_NOW = Date.now();
let NOW = REAL_NOW;
globalThis.Date = class extends Date { static now() { return NOW; } };
const ticks = [];
globalThis.setInterval = (fn) => { ticks.push(fn); return ticks.length; };
globalThis.clearInterval = () => {};
globalThis.localStorage = { getItem: () => null, setItem: () => {}, removeItem: () => {} };
const { sessionView } = await import(new URL("__SESSION_JS__"));
const { applyPrefs } = await import(new URL("__PREFS_JS__"));
const iso = (msAgo) => new Date(NOW - msAgo).toISOString();
const JOB = { id: "j1", state: "running", started: iso(30000) };
const api = async (method, path) => {
  if (path.startsWith("/api/jobs/j1/session")) return { events: [] };
  if (path === "/api/jobs/j1") return JOB;
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => String(s), remote: false, pollTimeoutMs: 50 };
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const has = (el, text) => (el.textContent || "").includes(text);
const withClass = (el, cls) => walk(el).find((c) => String(c.className || "").split(" ").includes(cls));
const mount = () => sessionView(deps, "/api/jobs/j1", JOB);
const step = async (i) => { ticks[i](); await new Promise((r) => setTimeout(r, 0)); };
`

// TestSessionRisingThinkingShowsBlueHint pins the long-thinking case the
// user met: thinking tokens rising for over two minutes is work, not a hang.
// The page wears the calm blue hint and no yellow warning.
func TestSessionRisingThinkingShowsBlueHint(t *testing.T) {
	runViewTest(t, sessionMount+`
JOB.thinking = { tokens: 35461, at: iso(5000), since: iso(150000) };
const root = mount();
const box = withClass(root, "info-box");
if (!box) throw new Error("rising thinking for over two minutes shows no blue hint");
if (!has(box, "Still thinking")) throw new Error("the hint does not say it is thinking: " + box.textContent);
if (!has(box, "35,461")) throw new Error("the hint does not carry the token count: " + box.textContent);
if (withClass(root, "session-stuck")) throw new Error("rising thinking wears the yellow warning");
const end = walk(box).find((b) => b.tagName === "button");
if (!end || has(end, "End now") === false) throw new Error("the hint offers no End now");
if (String(end.className || "").includes("pill-hit")) throw new Error("the hint's End now wears the warning style");
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js", "PREFS_JS": "prefs.js"})
}

// TestSessionStuckWarningOnNoProgress pins the warning's one case: tokens
// that stopped moving for a minute. Only then may the page say stuck.
func TestSessionStuckWarningOnNoProgress(t *testing.T) {
	runViewTest(t, sessionMount+`
JOB.thinking = { tokens: 35461, at: iso(70000), since: iso(90000) };
const root = mount();
const warn = withClass(root, "session-stuck");
if (!warn) throw new Error("a minute without progress shows no warning");
if (!has(warn, "stuck in its reasoning")) throw new Error("the warning is not worded for a stuck turn: " + warn.textContent);
if (withClass(root, "info-box")) throw new Error("a stalled turn still wears the calm hint");
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js", "PREFS_JS": "prefs.js"})
}

// TestSessionThinkingCountWearsOneFormat pins the number: the thinking
// count and the budget card on the same page wear the engine's format, not
// the owner's locale, so one page never shows two shapes of a number.
func TestSessionThinkingCountWearsOneFormat(t *testing.T) {
	runViewTest(t, sessionMount+`
applyPrefs({ rev: 0, numberFormat: "de" });
JOB.thinking = { tokens: 10971, at: iso(1000), since: iso(1000) };
const root = mount();
const text = root.textContent || "";
if (!text.includes("10,971")) throw new Error("the thinking count is not in the engine's format: " + text);
if (text.includes("10.971")) throw new Error("the thinking count wears the owner's locale: " + text);
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js", "PREFS_JS": "prefs.js"})
}

// TestSessionWaitingForFirstToken pins the phase before any token: a local
// model may still be loading, so the page waits calmly for five minutes and
// only then warns - worded for loading and an unreachable server, not for a
// stuck turn.
func TestSessionWaitingForFirstToken(t *testing.T) {
	runViewTest(t, sessionMount+`
const root = mount();
if (!has(root, "Waiting for the model's first token")) throw new Error("the waiting phase says nothing: " + (root.textContent || ""));
if (withClass(root, "session-stuck")) throw new Error("the waiting phase warns too early");
NOW += 310000;
await step(0);
const warn = withClass(root, "session-stuck");
if (!warn) throw new Error("five minutes of nothing shows no warning");
if (!has(warn, "loading")) throw new Error("the warning is not worded for loading: " + warn.textContent);
if (has(root, "Waiting for the model's first token")) throw new Error("the calm line stayed under the warning");
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js", "PREFS_JS": "prefs.js"})
}

// TestAgentGoneJobSaysNoLongerOnRunner pins G: a job the runner has cleared
// must not be shown as the last job read. Falling back to it would mount a
// stale session and fetch its conversation, which 404s - the lead saw the
// session endpoint answer 404 twice for a cleared job. The page must say the
// run is no longer on the runner and never fetch the session. A plain
// (non-session) run keeps opening as the run/console view.
func TestAgentGoneJobSaysNoLongerOnRunner(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const SESSION = { runner: "local", id: "job-a", harness: "my agent", state: "running", session: true, model: "m" };
const PLAIN = { runner: "local", id: "job-b", harness: "my agent", state: "running", session: false, model: "m" };
let JOB = SESSION;                 // the job the runner still has; null means cleared
let sessionFetches = 0;
const sessionMounts = [];
const sessionView = (_d, path, job) => { sessionMounts.push(path); return h("div", { class: "stub-session" }, "session-view " + job.id); };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: JOB ? [JOB] : [], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  if (path.endsWith("/console")) return { text: "what the sandbox printed" };
  if (path.includes("/session")) { sessionFetches++; return { events: [] }; }
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) {
    if (!JOB) { const e = new Error("job not found"); e.status = 404; throw e; }
    return JOB;
  }
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView, confirmRun: async () => true };
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();

// A live session opens as the session view.
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();
if (sessionMounts.length !== 1) throw new Error("a live session did not open the session view: " + sessionMounts.length);
if (!say(root).includes("session-view job-a")) throw new Error("the session view is not shown: " + say(root).slice(0, 200));

// The job is cleared from the runner. The page must say so and stop asking
// for the session - not keep the stale session view, not fetch its 404ing
// conversation.
JOB = null;
await view.load();
const gone = say(root);
if (!gone.includes("no longer on the runner")) throw new Error("a cleared job does not say it is no longer on the runner: " + gone.slice(0, 200));
if (sessionMounts.length !== 1) throw new Error("a cleared job mounted the session view again: " + sessionMounts.length);
if (gone.includes("session-view")) throw new Error("the stale session view is still shown for a cleared job");
if (sessionFetches !== 0) throw new Error("a cleared job fetched the session: " + sessionFetches);

// A plain (non-session) run opens as the run/console view, never the session.
JOB = PLAIN;
sessionMounts.length = 0;
sessionFetches = 0;
const root2 = document.createElement("div");
const view2 = agentView(deps, { harness: "my agent", root: root2 });
await view2.load();
if (sessionMounts.length !== 0) throw new Error("a plain run opened the session view");
if (sessionFetches !== 0) throw new Error("a plain run fetched the session");
if (!say(root2).includes("Console")) throw new Error("a plain run does not show the run/console view: " + say(root2).slice(0, 200));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRestoredSessionConsoleReadsAsConversation pins the fix for a restored
// session run. After a runner restart the job comes back but its in-memory
// conversation is gone, so the job no longer advertises a session and the
// page opens the record view - yet the console still holds Claude Code's
// stream-json. That console must be read the way the live conversation reads
// it (the agent's words and its tool rows), not shown as a wall of JSON.
func TestRestoredSessionConsoleReadsAsConversation(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
// A restored session job: the runner kept the job, the conversation died with
// the previous process, so session is false and the record view opens. The
// job carries the prompt it was submitted with.
const JOB = { runner: "local", id: "job-a", harness: "my agent", state: "timed_out", session: false, model: "m",
  prompt: "Write me poem in german" };
const ev = (o) => JSON.stringify(o);
// The console of such a run: Claude Code's stream-json, with the VM's noise
// around it. The init banner and the result line carry no conversation.
const CONSOLE = [
  "the vm is booting",
  ev({ type: "system", subtype: "init", session_id: "s1" }),
  ev({ type: "assistant", message: { role: "assistant", content: [{ type: "text", text: "I will write the poem." }] } }),
  ev({ type: "assistant", message: { role: "assistant", content: [{ type: "tool_use", id: "t1", name: "Write", input: { file_path: "/tmp/poem.txt" } }] } }),
  ev({ type: "user", message: { role: "user", content: [{ type: "tool_result", tool_use_id: "t1", content: "File created." }] } }),
  ev({ type: "assistant", message: { role: "assistant", content: [{ type: "text", text: "The poem is done." }] } }),
  ev({ type: "result", subtype: "success", result: "The poem is done.", session_id: "s1" }),
].join("\n");
let sessionMounts = 0;
const sessionView = (_d, path, job) => { sessionMounts++; return h("div", { class: "stub-session" }, "session-view " + job.id); };
const api = async (method, path) => {
  // The harness carries no prompt any more: the job does, as submitted.
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  if (path.endsWith("/console")) return { text: CONSOLE };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) return JOB;
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView, confirmRun: async () => true };
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();

const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();

// A restored session job is not a live session: no session view, the record.
if (sessionMounts !== 0) throw new Error("a restored session job mounted the session view");
const whole = say(root);
if (!whole.includes("Answer")) throw new Error("the restored run shows no Answer section: " + whole.slice(0, 200));
// The conversation box holds the agent's words and its tool rows, read as a
// person reads them - not the JSON they arrived in.
const box = root.querySelector(".agent-answer");
if (!box) throw new Error("the restored run shows no conversation box");
const conv = say(box);
if (!conv.includes("I will write the poem.")) throw new Error("the agent's first words are missing: " + conv.slice(0, 300));
if (!conv.includes("The poem is done.")) throw new Error("the agent's last words are missing: " + conv.slice(0, 300));
if (!conv.includes("used")) throw new Error("the tool call is not a row: " + conv.slice(0, 300));
if (!conv.includes("Write")) throw new Error("the tool's name is missing: " + conv.slice(0, 300));
if (!conv.includes("File created.")) throw new Error("the tool's result is missing: " + conv.slice(0, 300));
// The run's own prompt is the first message, ahead of the agent's words,
// wearing the live view's face for the person's words.
const pi = conv.indexOf("Write me poem in german");
const ai = conv.indexOf("I will write the poem.");
if (pi < 0) throw new Error("the record view misses the run's prompt: " + conv.slice(0, 300));
if (pi > ai) throw new Error("the prompt is not the first message: " + conv.slice(0, 300));
const who = root.querySelector(".session-who");
if (!who || (who.textContent || "").trim() !== "You") {
  throw new Error("the prompt row wears no You label");
}
// No raw stream-json line is shown as the conversation.
if (conv.includes('{"type"')) throw new Error("a raw stream-json line is shown as the conversation: " + conv.slice(0, 300));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestNeverRunAgentKeepsTheRecordShut pins the denied path of the prompt's
// first message: an agent that never ran has no job, and with no job there
// is no prompt and no record - nothing opens for it and nothing crashes on
// the absent job.
func TestNeverRunAgentKeepsTheRecordShut(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "safe", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 30));
if (root.querySelector(".agent-answer")) throw new Error("a never-run agent wears an answer section");
if ((root.textContent || "").includes("Write me poem in german")) {
  throw new Error("a never-run agent wears the prompt");
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestOldJobWithoutPromptOpensTheRecordWithoutWords pins the honest path of
// the prompt's first message: a job stored before the runner kept the
// prompt has none, so the record view opens with the agent's words and no
// "You" line - the page never invents words that were not sent.
func TestOldJobWithoutPromptOpensTheRecordWithoutWords(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
// A job stored before the runner kept the prompt: no prompt field at all.
const JOB = { runner: "local", id: "job-old", harness: "my agent", state: "succeeded", session: false, model: "m" };
const ev = (o) => JSON.stringify(o);
const CONSOLE = [
  ev({ type: "assistant", message: { role: "assistant", content: [{ type: "text", text: "The poem is done." }] } }),
  ev({ type: "result", subtype: "success", result: "The poem is done.", session_id: "s1" }),
].join("\n");
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  if (path.endsWith("/console")) return { text: CONSOLE };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) return JOB;
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();
const box = root.querySelector(".agent-answer");
if (!box) throw new Error("an old run shows no conversation box");
const conv = (box.textContent || "").replace(/\s+/g, " ").trim();
if (!conv.includes("The poem is done.")) throw new Error("the agent's words are missing: " + conv.slice(0, 300));
if (root.querySelector(".session-who")) throw new Error("an old run wears a You line no run was sent with");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRunsTabOpensRunsByRowClick pins the Runs tab's one way in: no bare
// "open" column beside rows that already open - the row click opens the
// run, the way the schedules table does.
func TestRunsTabOpensRunsByRowClick(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "safe", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const JOB = { runner: "local", id: "job-1", harness: "my agent", state: "succeeded", model: "m",
  created: "2026-12-20T00:00:00Z", started: "2026-12-20T00:00:01Z", finished: "2026-12-20T00:00:20Z",
  usage: { inputTokens: 10, outputTokens: 5, costUSD: 0, costKnown: false } };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 30));
const table = root.querySelector(".runs-compact");
if (!table) throw new Error("the runs tab wears no table");
if (table.querySelector(".link-button")) {
  throw new Error("the runs tab still wears an open column");
}
const row = table.querySelector(".row");
if (!row) throw new Error("the runs table wears no row");
row.click();
if (location.hash !== "#/job/local/job-1") {
  throw new Error("the row click did not open the run: " + location.hash);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestSchedulesLastRunFallsBackToWords pins the Last run column's fallback:
// a run the runner keeps but cannot describe (no state, no time) links to
// the run in plain words, never a bare "open" - a word with no referent
// reads as a glitch beside a column of states and times.
func TestSchedulesLastRunFallsBackToWords(t *testing.T) {
	runViewTest(t, `
const { lastRunCell } = await import(new URL("__SCHEDULES_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const ui = { listTime: (t) => String(t), listTimeTip: () => "", fmtWhenSecs: (t) => String(t) };
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();

// A run with neither a state nor a time: the cell is a link, in words.
const bare = lastRunCell(h, ui, { runner: "local", lastJob: "job-9" });
if (bare.tagName !== "a") throw new Error("the undescribed run is not a link");
if (say(bare) !== "view the run") throw new Error("the undescribed run's link says: " + say(bare));
if (!(bare.getAttribute("href") || "").includes("job-9")) throw new Error("the link does not point at the run");

// A run the runner describes still shows its state and time, not the words.
const described = lastRunCell(h, ui, { runner: "local", lastJob: "job-8", lastJobState: "succeeded", lastRunAt: 1000 });
const text = say(described);
if (!text.includes("finished")) throw new Error("the described run lost its state: " + text);
if (text.includes("view the run")) throw new Error("the described run wears the fallback words: " + text);

// A schedule that never ran wears the dash; a pruned one says so.
if (say(lastRunCell(h, ui, { runner: "local" })) !== "—") throw new Error("a never-run schedule wears no dash");
if (!say(lastRunCell(h, ui, { runner: "local", lastJob: "j", lastJobGone: true })).includes("no longer kept")) throw new Error("a pruned run does not say so");
console.log("OK");
`, map[string]string{"SCHEDULES_JS": "schedules.js"})
}

// TestAgentsListUsesTheTable checks the list of every agent as the mockup
// draws it: the figures, the tabs, the search and the filters, the table
// with its pills, risk badges and mono model names, problems first, a row
// that opens the agent, and a footer that counts and pages.
func TestAgentsListUsesTheTable(t *testing.T) {
	runViewTest(t, agentsBody, map[string]string{"AGENTS_JS": "agents.js"})
}

// TestAgentsPaintThenLoads pins the fix for the figures that counted an
// empty list: the agents page paints the sidebar's last answer first and
// then still runs its own reads, because the poll carries the agents but
// only load() fetches the jobs and the spend of today.
func TestAgentsPaintThenLoads(t *testing.T) {
	body := `
const { paintThenLoad } = await import(new URL("__AGENTS_JS__"));
const calls = [];
const page = {
  set: (...a) => calls.push(["set", a]),
  load: async () => calls.push(["load", []]),
};
const cached = { agents: [{ name: "warm" }], errors: { r: "unreachable" } };
// A warm cache paints, and the page's own reads still run: skipping them
// left "Runs today" at 0 while the rows, fed by the poll, showed runs.
await paintThenLoad(page, cached);
const order = calls.map((c) => c[0]).join(",");
if (order !== "set,load") throw new Error("warm cache: wanted set,load got " + order);
const painted = calls[0][1];
if (painted.length !== 2 || painted[0].length !== 1 || painted[0][0].name !== "warm") {
  throw new Error("the cache's agents are not what the set got");
}
if (painted[1] !== cached.errors) throw new Error("the set did not get the cache's errors");
// A cold start loads without painting anything.
calls.length = 0;
await paintThenLoad(page, null);
if (calls.map((c) => c[0]).join(",") !== "load") throw new Error("cold start painted or skipped the load");
console.log("OK");
`
	runViewTest(t, body, map[string]string{"AGENTS_JS": "agents.js"})
}

// TestAgentsOpenSessionsLine checks the agents page's one line over the
// figures: the open sessions across the whole list, counted, and a link
// into the runs list narrowed to exactly them.
func TestAgentsOpenSessionsLine(t *testing.T) {
	body := `
const { agentsView } = await import(new URL("__AGENTS_JS__"));
globalThis.location = { hash: "#/agents" };
const J = (id, state) => ({ id, harness: "tree-version", runner: "local", state,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z" });
const api = async (method, path) => {
  if (path === "/api/agents") return { agents: [{ name: "tree-version", status: "needs_you", runner: "local" }], errors: {} };
  if (path === "/api/jobs") return { jobs: [J("s1", "waiting"), J("s2", "awaiting_approval")], errors: {} };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const root = document.createElement("div");
const view = agentsView({
  h, api, fmtTime: (s) => String(s || ""), say: () => {}, fail: (e) => { throw e; },
  remote: false, confirmRun: async () => true, crumb: () => {},
}, { root });
await view.load();
const link = walk(root).find((c) => c.tagName === "a" && (c.textContent || "").includes("open sessions"));
if (!link) throw new Error("no open sessions line: " + root.textContent);
if (link.textContent !== "2 open sessions →") throw new Error("the line says: " + link.textContent);
if (link.getAttribute("href") !== "#/runs/needs_you") throw new Error("the link goes to " + link.getAttribute("href"));
console.log("OK");
`
	runViewTest(t, body, map[string]string{"AGENTS_JS": "agents.js"})
}

// TestAgentsNeedsYouSubline checks the Needs-you figure's subline counts
// what the figure counts: the sessions that wait for you, in words that
// never contradict the number above them.
func TestAgentsNeedsYouSubline(t *testing.T) {
	body := `
const { agentsView } = await import(new URL("__AGENTS_JS__"));
globalThis.location = { hash: "#/agents" };
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const render = async (agents) => {
  const api = async (method, path) => {
    if (path === "/api/agents") return { agents, errors: {} };
    if (path === "/api/jobs") return { jobs: [], errors: {} };
    return {};
  };
  const root = document.createElement("div");
  const view = agentsView({
    h, api, fmtTime: (s) => String(s || ""), say: () => {}, fail: (e) => { throw e; },
    remote: false, confirmRun: async () => true, crumb: () => {},
  }, { root });
  await view.load();
  const card = walk(root).find((c) => (c.className || "").toString().split(" ").includes("stat") && text(c).includes("Needs you"));
  if (!card) throw new Error("no Needs-you figure: " + root.textContent.slice(0, 300));
  return text(card);
};
// The figure counts the agents; the subline counts the open sessions that
// wait across them, so "2" beside five waiting sessions cannot happen.
const two = await render([
  { name: "write-me-poem", status: "needs_you", runner: "local", waiting: 3 },
  { name: "tree-version", status: "needs_you", runner: "local", waiting: 2 },
  { name: "quiet", status: "idle", runner: "local" }]);
if (!two.includes("5 sessions across 2 agents")) throw new Error("the subline does not count the sessions: " + two);
if (two.includes("nobody is waiting")) throw new Error("the subline still says nobody: " + two);
// One agent with one session keeps the plain words.
const one = await render([
  { name: "write-me-poem", status: "needs_you", runner: "local", waiting: 1 },
  { name: "quiet", status: "idle", runner: "local" }]);
if (!one.includes("1 session waits for you")) throw new Error("the single session lost its plain words: " + one);
// One agent with several sessions says its own count.
const many = await render([
  { name: "write-me-poem", status: "needs_you", runner: "local", waiting: 3 }]);
if (!many.includes("3 sessions wait for you")) throw new Error("one agent with three sessions: " + many);
console.log("OK");
`
	runViewTest(t, body, map[string]string{"AGENTS_JS": "agents.js"})
}

// TestAgentsListSessionCount checks the list's answer to several open
// sessions: the count rides beside the Last run pill in muted words on the
// agent's own row, and one session - or none - wears nothing.
func TestAgentsListSessionCount(t *testing.T) {
	body := `
const { agentsView } = await import(new URL("__AGENTS_JS__"));
globalThis.location = { hash: "#/agents" };
const api = async (method, path) => {
  if (path === "/api/agents") return { agents: [
    { name: "write-me-poem", status: "needs_you", runner: "local", waiting: 2 },
    { name: "lone", status: "needs_you", runner: "local", waiting: 1 },
  ], errors: {} };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const root = document.createElement("div");
const view = agentsView({
  h, api, fmtTime: (s) => String(s || ""), say: () => {}, fail: (e) => { throw e; },
  remote: false, confirmRun: async () => true, crumb: () => {},
}, { root });
await view.load();
const counted = walk(root).filter((c) => c.tagName && (c.getAttribute("title") || "") === "2 open sessions");
if (counted.length !== 1) throw new Error("the list counts the open sessions " + counted.length + " times");
if (!counted[0].textContent.includes("2 open")) throw new Error("the count's words: " + counted[0].textContent);
let row = counted[0];
while (row && row.tagName !== "tr") row = row.parent;
if (!row || !row.textContent.includes("write-me-poem")) {
  throw new Error("the count is on the wrong row: " + (row ? row.textContent : "no row"));
}
const one = walk(root).filter((c) => c.tagName && (c.getAttribute("title") || "") === "1 open sessions");
if (one.length !== 0) throw new Error("one session wears a count");
console.log("OK");
`
	runViewTest(t, body, map[string]string{"AGENTS_JS": "agents.js"})
}

// TestRunsOpenSessionsAndQueuedReason checks the runs page's slot story:
// the queued run wears why it is queued - which runner is full and who
// holds its slots, the open sessions named as such - and every open
// session's row carries the act that ends it.
func TestRunsOpenSessionsAndQueuedReason(t *testing.T) {
	runViewTest(t, `
const { jobsView, runsURL } = await import(new URL("__RUNS_JS__"));
globalThis.location = { hash: "#/runs" };
const J = (id, harness, state, extra) => Object.assign({
  id, harness, runner: "local", state,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z",
}, extra || {});
// Two open sessions of one agent hold the local runner's two slots; a
// third run is queued behind them.
const JOBS = [
  J("s1", "tree-version", "waiting", { session: true, lastEvent: "2026-12-17T23:37:00Z" }),
  J("s2", "tree-version", "awaiting_approval", { session: true }),
  J("q1", "third", "queued", { started: "" }),
];
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: {} };
  if (path === "/api/runners?status=false") return [{ name: "local" }];
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", maxConcurrent: 2, running: 2, queued: 1, waiting: 2 } }];
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const root = document.createElement("div");
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
const ui = {
  h, api,
  set: (el, ...kids) => {
    el.replaceChildren();
    for (const k of kids.flat()) {
      if (k === undefined || k === null || k === false) continue;
      el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
    }
  },
  show: (...kids) => { root.replaceChildren(...kids.flat().filter((k) => k && k.nodeType === 1)); },
  fail: (err) => { throw err; },
  every: () => {},
  fmtWhen: (s) => (s ? "T" : "—"),
  listTime: (s) => (s ? "T" : "—"),
  listTimeTip: (s) => (s ? "tip" : ""),
  fmtDuration: () => "—",
  fmtUsage: () => "—",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"),
  say: () => {},
};
await jobsView(ui, "", "");
await new Promise((r) => setTimeout(r, 10));
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td"
  && !(tr.className || "").toString().split(" ").includes("row-sub"));
if (rows().length !== 3) throw new Error("the list has " + rows().length + " rows");
// The queued run's slot story is a full-width line under its row: the
// names linked and grouped, the open sessions said once at the end.
const subs = () => byTag(root, "tr").filter((tr) => (tr.className || "").toString().split(" ").includes("row-sub"));
if (subs().length !== 1) throw new Error("the list has " + subs().length + " sub-rows");
const sub = subs()[0];
const wantShort = "waiting for a free slot on local · 2 of 2 in use by tree-version ×2 (2 sessions waiting for you)";
if (!text(sub).includes(wantShort)) throw new Error("the sub-row wears no short slot story: " + text(sub));
const subLinks = byTag(sub, "a");
if (subLinks.length !== 1 || subLinks[0].getAttribute("href") !== "#/agent/tree-version") {
  throw new Error("the sub-row's name does not link to the agent");
}
// The long story stays in the pill's title, and the queued pill is grey:
// green reads as working, and a queued run is not working yet.
const q = rows().find((tr) => text(tr).includes("third"));
const pillEl = byTag(q, "span").find((s) => (s.className || "").toString().split(" ").includes("pill"));
if (!pillEl) throw new Error("the queued row wears no pill");
if (!(pillEl.className || "").toString().split(" ").includes("mute")) throw new Error("the queued pill is not grey: " + pillEl.className);
const wantLong = "waiting for a free slot on local: 2 of 2 in use by tree-version ×2 (session waiting for you).";
if (!String(pillEl.getAttribute("title") || "").includes(wantLong)) {
  throw new Error("the pill's title wears no long story: " + pillEl.getAttribute("title"));
}
// The open sessions wear the waiting word and the act that ends them.
const s1 = rows().find((tr) => text(tr).includes("tree-version") && text(tr).includes("waits for you"));
if (!s1) throw new Error("no waiting session row: " + rows().map(text).join(" | "));
const menu = byTag(s1, "button").find((b) => String(b.getAttribute("aria-label") || "").startsWith("More for"));
if (!menu) throw new Error("an open session row carries no menu");
menu.click();
const end = byTag(document.body, "button").find((b) => b.textContent === "End session");
if (!end) throw new Error("the menu carries no End session");
end.click();
await new Promise((r) => setTimeout(r, 10));
if (!posted.includes("POST /api/runners/local/jobs/s1/end")) throw new Error("End session posted nothing: " + posted.join(","));
// The address the agents page links to is a real view of this list.
if (runsURL("needs_you") !== "#/runs/needs_you") throw new Error("runsURL: " + runsURL("needs_you"));
console.log("OK");
`, map[string]string{"RUNS_JS": "runs.js"})
}

// TestRunsStoppedRowDoesNotRepeatItsWord checks the stopped row: a stop
// by a person stores the transition's word as the job's error, and the
// row's sub-line would then say "stopped" under the pill that already
// says it. The row wears the pill alone; a stop with a reason keeps its
// sub-line.
func TestRunsStoppedRowDoesNotRepeatItsWord(t *testing.T) {
	runViewTest(t, `
const { jobsView } = await import(new URL("__RUNS_JS__"));
globalThis.location = { hash: "#/runs" };
const J = (id, harness, state, extra) => Object.assign({
  id, harness, runner: "local", state,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z",
}, extra || {});
const JOBS = [
  J("c1", "plain-stop", "cancelled", { error: "stopped" }),
  J("c2", "parent-stop", "cancelled", { error: "stopped: its parent agent ended" }),
];
const api = async (method, path) => {
  if (path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: {} };
  if (path === "/api/runners?status=false") return [{ name: "local" }];
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", maxConcurrent: 2, running: 0, queued: 0, waiting: 0 } }];
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const root = document.createElement("div");
const ui = {
  h, api,
  set: (el, ...kids) => {
    el.replaceChildren();
    for (const k of kids.flat()) {
      if (k === undefined || k === null || k === false) continue;
      el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
    }
  },
  show: (...kids) => { root.replaceChildren(...kids.flat().filter((k) => k && k.nodeType === 1)); },
  fail: (err) => { throw err; },
  every: () => {},
  fmtWhen: (s) => (s ? "T" : "—"),
  listTime: (s) => (s ? "T" : "—"),
  listTimeTip: (s) => "tip",
  fmtDuration: () => "—",
  fmtUsage: () => "—",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"),
  say: () => {},
};
await jobsView(ui, "", "");
await new Promise((r) => setTimeout(r, 10));
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td"
  && !(tr.className || "").toString().split(" ").includes("row-sub"));
if (rows().length !== 2) throw new Error("the list has " + rows().length + " rows");
const msgs = (tr) => byTag(tr, "div").filter((d) => (d.className || "").toString().split(" ").includes("runs-msg"));
const r1 = rows().find((tr) => text(tr).includes("plain-stop"));
const r2 = rows().find((tr) => text(tr).includes("parent-stop"));
if (!r1 || !r2) throw new Error("the two stopped rows are missing");
if (!text(r1).includes("stopped")) throw new Error("the plain stop wears no pill word: " + text(r1));
if (msgs(r1).length !== 0) throw new Error("the plain stop repeats its word: " + text(r1));
if (msgs(r2).length !== 1 || !text(msgs(r2)[0]).includes("stopped: its parent agent ended")) {
  throw new Error("the stop with a reason lost its sub-line: " + text(r2));
}
console.log("OK");
`, map[string]string{"RUNS_JS": "runs.js"})
}

// TestAgentPageOpenSessions checks the agent page's runs-going line: every
// live run of the agent is named by its start time and its state word, the
// one the conversation shows is marked, and each wears its own act that
// ends it.
func TestAgentPageOpenSessions(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const J = (id, state) => ({ id, harness: "my agent", runner: "r", state, session: true,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z", lastEvent: "2026-12-17T23:37:00Z" });
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [J("s1", "waiting"), J("s2", "awaiting_approval")], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 2, waiting: 2 } }];
  if (path === "/api/runners/r/jobs/s1") return J("s1", "waiting");
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  if (path.endsWith("/session")) return { events: [] };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const root = document.createElement("div");
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  // Minute and second clocks of their own: the chips of one minute wear
  // seconds, and pinning both keeps the difference the page's, not the
  // locale's.
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true,
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
const line = walk(root).find((c) => (c.className || "").toString().split(" ").includes("agent-open-line"));
if (!line) throw new Error("no runs-going line: " + root.textContent.slice(0, 300));
if (!line.textContent.includes("2 runs going:")) throw new Error("the line does not count the runs: " + line.textContent);
// Every chip wears the state word next to its time: a waiting session and
// an approval both read "waits for you", the word the pills wear.
const chips = byTag(line, "span").filter((c) => (c.className || "").toString().split(" ").includes("agent-open-chip"));
if (chips.length !== 2) throw new Error("the line carries " + chips.length + " chips");
if (!chips.every((c) => (c.textContent || "").includes("waits for you"))) throw new Error("a chip wears no state word: " + line.textContent);
// The shown session's chip is plain text inside its ring - it is where
// you already are, not a way out - and the other session is the link.
const links = byTag(line, "a");
if (links.length !== 1) throw new Error("the line carries " + links.length + " ways into the conversations");
if (links[0].getAttribute("href") !== "#/agent/my%20agent/r/s2") throw new Error("the link goes to " + links[0].getAttribute("href"));
if (links[0].textContent.includes("shown")) throw new Error("the other session is marked shown too: " + links[0].textContent);
// The session the conversation below shows is the one marked: its chip
// wears the outline and the word inside it, and no link.
const shownChip = chips.find((c) => (c.className || "").toString().split(" ").includes("shown"));
if (!shownChip || shownChip.getAttribute("aria-current") !== "true") throw new Error("the shown session is not marked: " + line.textContent);
if (walk(shownChip).some((c) => c.tagName === "a")) throw new Error("the shown chip is still a link: " + shownChip.textContent);
const ends = byTag(line, "button").filter((b) => b.textContent === "End");
if (ends.length !== 2) throw new Error("the line carries " + ends.length + " End acts");
// Ending the second session ends that session, and only that one.
ends[1].click();
await new Promise((r) => setTimeout(r, 10));
if (!posted.includes("POST /api/runners/r/jobs/s2/end")) throw new Error("End session posted nothing: " + posted.join(","));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentPageSessionChipSwitchesConversation checks that a session chip
// on the open sessions line switches the conversation below it: the chip
// is a link, the browser walks the address without remounting the page,
// and the page has to follow - read the new job, mount the new
// conversation, move the shown marker - without a reload.
func TestAgentPageSessionChipSwitchesConversation(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const J = (id, state, started) => ({ id, harness: "my agent", runner: "r", state, session: true,
  created: started || "2026-12-17T10:00:00Z", started: started || "2026-12-17T10:00:00Z",
  lastEvent: "2026-12-17T23:37:00Z" });
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [J("s1", "waiting"), J("s2", "awaiting_approval", "2026-12-17T10:00:30Z")], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 2, waiting: 2 } }];
  if (path === "/api/runners/r/jobs/s1") return J("s1", "waiting");
  if (path === "/api/runners/r/jobs/s2") return J("s2", "awaiting_approval");
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
// The conversation is the piece that has to follow the address. The stub's
// setInterval never fires, so the real viewer would sit on its first paint;
// this one records what it was mounted for and says so in its own text.
const mounted = [];
const sessionView = (d, path) => {
  mounted.push(path);
  return h("div", { class: "mock-session" }, "conversation of " + path);
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, name) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(name));
const root = document.createElement("div");
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  // Minute and second clocks of their own: the chips of one minute wear
  // seconds, and pinning both keeps the difference the page's, not the
  // locale's.
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true,
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
// The page opens on the newest session, and one conversation is on it.
if (mounted.join(",") !== "/api/runners/r/jobs/s1") throw new Error("the page opened on: " + mounted.join(","));
const conv = () => byClass(root, "mock-session");
if (conv().length !== 1 || !conv()[0].textContent.includes("/jobs/s1")) {
  throw new Error("the conversation is not the newest session: " + root.textContent.slice(0, 300));
}
// The second chip is a link to the other session's address.
const link2 = walk(root).filter((c) => c.tagName === "a").find((a) => (a.getAttribute("href") || "").endsWith("/s2"));
if (!link2) throw new Error("no chip for the second session");
// Walking the address is what a chip click does: the hash changes and the
// browser fires hashchange. The page must follow it without a reload.
globalThis.location.hash = link2.getAttribute("href");
for (const fn of (globalThis.window._l.hashchange || [])) fn({});
await new Promise((r) => setTimeout(r, 10));
// The conversation was remounted for the new job, and only one is on it.
if (mounted.length !== 2 || mounted[1] !== "/api/runners/r/jobs/s2") {
  throw new Error("the conversation was not remounted for the new session: " + mounted.join(","));
}
if (conv().length !== 1 || !conv()[0].textContent.includes("/jobs/s2")) {
  throw new Error("the conversation did not follow the address: " + root.textContent.slice(0, 300));
}
if (!posted.includes("GET /api/runners/r/jobs/s2")) {
  throw new Error("the page did not read the new job: " + posted.join(","));
}
// The shown marker moved with the conversation.
const shown = byClass(root, "agent-open-chip").filter((c) => (c.className || "").toString().split(" ").includes("shown"));
if (shown.length !== 1) throw new Error("the shown marker is on " + shown.length + " chips");
// The shown chip is plain text inside its ring, not a link: it is where
// you already are, not a way out. And the two chips of one minute wear
// seconds, so they can be told apart.
if (walk(shown[0]).some((c) => c.tagName === "a")) {
  throw new Error("the shown chip is still a link: " + shown[0].textContent);
}
if (shown[0].getAttribute("aria-current") !== "true") throw new Error("the shown chip does not wear aria-current");
const times = byClass(root, "agent-open-chip").map((c) => {
  const t = walk(c).find((x) => (x.className || "").toString().split(" ").includes("agent-open-time"));
  return (t && t.textContent) || "";
});
if (times.length !== 2 || times[0] === times[1]) {
  throw new Error("the chips of one minute wear the same word: " + times.join(" | "));
}
if (!times.some((t) => t.includes(":30"))) throw new Error("the chips do not wear seconds: " + times.join(" | "));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRunNowStartsThePageAgain checks that the start answer is the page's
// cue to read again at once: makeAgentRunner hands the new run to onStarted,
// so a caller that owns a page can follow it without waiting for a poll.
func TestRunNowStartsThePageAgain(t *testing.T) {
	runViewTest(t, `
const { makeAgentRunner } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agents" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runs") return { runner: "r", id: "s3" };
  return {};
};
const started = [];
const runner = makeAgentRunner({
  h, api, say: () => {}, fail: (e) => { throw e; }, harness: "my agent", remote: false,
  confirmRun: async () => true, getKnown: () => ({ runner: "r" }),
  onStarted: (r) => { started.push(r); },
});
await runner.runNow();
if (started.length !== 1) throw new Error("the start answer reached the caller " + started.length + " times");
if (!started[0] || started[0].id !== "s3" || started[0].runner !== "r") {
  throw new Error("the start answer named: " + JSON.stringify(started[0]));
}
if (location.hash !== "#/agent/my%20agent/r/s3") throw new Error("the address does not name the new run: " + location.hash);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentPageRunNowShowsTheNewRun checks that after Run now the page shows
// the new run at once: the start answer reads the page again (the new job,
// the runs-going line, the shown marker) and wakes the poll a settled
// page had stopped, without a reload.
func TestAgentPageRunNowShowsTheNewRun(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const J = (id, state, session) => ({ id, harness: "my agent", runner: "r", state, session: Boolean(session),
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z", lastEvent: "2026-12-17T23:37:00Z" });
let started = false;
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: started ? [J("s3", "waiting", true), J("old", "succeeded", false)] : [J("old", "succeeded", false)], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 1 } }];
  if (path === "/api/runners/r/jobs/old") return J("old", "succeeded", false);
  if (path === "/api/runners/r/jobs/s3") return J("s3", "waiting", true);
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  if (path === "/api/runs") { started = true; return { runner: "r", id: "s3" }; }
  return {};
};
const sessionView = (d, path) => h("div", { class: "mock-session" }, "conversation of " + path);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, name) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(name));
const root = document.createElement("div");
let wakes = 0;
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => { wakes++; },
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
// The page opens on the finished run: settled, and nothing open to show.
if (byClass(root, "agent-open-line").length !== 0) throw new Error("a finished run wears an open sessions line");
const runBtn = walk(root).find((c) => c.tagName === "button" && c.textContent === "Run now");
if (!runBtn) throw new Error("no Run now button");
runBtn.click();
await new Promise((r) => setTimeout(r, 10));
// The start answer read the page again at once and woke the poll.
if (wakes !== 1) throw new Error("the start answer woke the poll " + wakes + " times");
if (!posted.includes("GET /api/runners/r/jobs/s3")) {
  throw new Error("the page did not read the new job: " + posted.join(","));
}
const line = byClass(root, "agent-open-line")[0];
if (!line || !line.textContent.includes("1 run going:")) {
  throw new Error("the new session is not in the runs-going line: " + root.textContent.slice(0, 300));
}
const shown = byClass(root, "agent-open-chip").filter((c) => (c.className || "").toString().split(" ").includes("shown"));
if (shown.length !== 1) throw new Error("the shown marker is on " + shown.length + " chips");
// The shown chip is plain text in its ring, and the line wears the new
// run's chip alone, so the marker is on the new run.
if (walk(shown[0]).some((c) => c.tagName === "a")) {
  throw new Error("the shown chip is still a link: " + shown[0].textContent);
}
if (shown[0].getAttribute("aria-current") !== "true") throw new Error("the shown chip does not wear aria-current");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRunNowOpenSessionGate checks the decision a run now on an agent that
// already has a session open is: continuing that session is the safe way
// through and the first button, starting anyway says what it costs, and
// cancel starts nothing.
func TestRunNowOpenSessionGate(t *testing.T) {
	runViewTest(t, `
const { makeAgentRunner } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agents" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const S1 = { id: "s1", harness: "my agent", runner: "r", state: "waiting", session: true,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z" };
const posted = [];
const api = async (method, path, body) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [S1], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 1 } }];
  if (path === "/api/runs") return { id: "n1", runner: "r" };
  return {};
};
let seen = null;
globalThis.onShowModal = (d) => {
  if (d.id !== "ask") return;
  const btns = [...d.childNodes[d.childNodes.length - 1].childNodes];
  seen = { labels: btns.map((b) => b.textContent), primary: btns[0].className, note: d.childNodes[0].textContent || "" };
  const want = globalThis.__answer;
  (btns.find((b) => b.textContent === want) || btns[0]).click();
};
const runner = makeAgentRunner({
  h, api, say: () => {}, fail: (e) => { throw e; }, harness: "my agent", remote: false,
  confirmRun: async () => true, getKnown: () => ({ runner: "r" }),
  fmtWhen: (s) => String(s).slice(11, 16),
});
// The dialog names the live run and its state, and the safe way through is
// the first button.
globalThis.__answer = "Open it";
await runner.runNow();
if (!seen || seen.labels.join("|") !== "Open it|Start another anyway|Cancel") {
  throw new Error("the dialog wears: " + JSON.stringify(seen));
}
if (seen.primary !== "primary") throw new Error("the first button is not the primary: " + seen.primary);
if (!seen.note.includes("(started 10:00, waits for you)")) throw new Error("the question does not name the state: " + seen.note);
if (!seen.note.includes("1 of 2 free on r")) throw new Error("the note says: " + seen.note);
if (location.hash !== "#/agent/my%20agent/r/s1") throw new Error("open jumped to " + location.hash);
if (posted.some((p) => p.startsWith("POST /api/runs"))) throw new Error("open started a run");
// Starting anyway starts the run, through the ordinary confirmation.
posted.length = 0; seen = null; location.hash = "#/agents";
globalThis.__answer = "Start another anyway";
await runner.runNow();
if (!posted.includes("POST /api/runs")) throw new Error("start anyway posted nothing: " + posted.join(","));
// Cancel starts nothing and moves nowhere.
posted.length = 0; seen = null; location.hash = "#/agents";
globalThis.__answer = "Cancel";
await runner.runNow();
if (posted.some((p) => p.startsWith("POST /api/runs"))) throw new Error("cancel started a run");
if (location.hash !== "#/agents") throw new Error("cancel moved: " + location.hash);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentPageLiveStateRepaints checks that a run the page watches keeps
// its face current: when the turn ends and the job waits for a person, the
// header pill, the runs-going line, the This session card and the Budget
// card all say the new state - and the conversation is not remounted, so
// what was typed and what was said stay where they are. This is the page
// half of the live update; that the poll keeps asking after the address
// moved is app.js's half, and the real-app smoke is where it is pinned.
func TestAgentPageLiveStateRepaints(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
// One job whose state and usage move under the page, the way a turn ending
// moves them on the runner.
let job = { id: "s1", harness: "my agent", runner: "r", state: "running", session: true,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z", lastEvent: "2026-12-17T23:37:00Z" };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [job], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 0 } }];
  if (path === "/api/runners/r/jobs/s1") return job;
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
// The conversation is a mock that counts its mounts: the repaint must not
// touch it, so the count stays one and the element stays the same one.
let mounts = 0;
let conv = null;
const sessionView = (d, path) => {
  mounts++;
  conv = h("div", { class: "mock-session" }, "conversation of " + path);
  return conv;
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, name) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(name));
const root = document.createElement("div");
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => {},
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
// The run is going: the three state pills - the header's, the Runs row's
// and the This session card's - all say running, the line under the header
// wears the working run too, and the budget is empty.
let pills = byClass(root, "pill");
if (pills.length < 3) throw new Error("the page wears " + pills.length + " state pills");
if (!pills[0].textContent.includes("running")) throw new Error("the header pill says: " + pills[0].textContent);
if (!pills[1].textContent.includes("running")) throw new Error("the Runs row's pill says: " + pills[1].textContent);
if (!pills[2].textContent.includes("running")) throw new Error("the This session pill says: " + pills[2].textContent);
const runLine = byClass(root, "agent-open-line")[0];
if (!runLine || !runLine.textContent.includes("1 run going:")) {
  throw new Error("a working run wears no runs-going line: " + root.textContent.slice(0, 300));
}
if (!runLine.textContent.includes("working…")) throw new Error("the working chip wears no working word: " + runLine.textContent);
if (!hasText(root, "0 tokens")) throw new Error("the budget does not start at 0 tokens: " + root.textContent.slice(0, 300));
// The turn ends: the job waits for a person and has spent its tokens. The
// page reads again - this is what the poll's tick does - and every face
// must turn with it, without the conversation being remounted.
job = Object.assign({}, job, { state: "waiting", usage: { inputTokens: 5000, outputTokens: 6122, costKnown: false } });
await view.load();
await new Promise((r) => setTimeout(r, 10));
pills = byClass(root, "pill");
if (pills.length < 3) throw new Error("the page wears " + pills.length + " state pills");
if (!pills[0].textContent.includes("waits for you")) throw new Error("the header pill still says: " + pills[0].textContent);
if (!pills[1].textContent.includes("waits for you")) throw new Error("the Runs row's pill still says: " + pills[1].textContent);
if (!pills[2].textContent.includes("waits for you")) throw new Error("the This session pill still says: " + pills[2].textContent);
const line = byClass(root, "agent-open-line")[0];
if (!line || !line.textContent.includes("1 run going:")) {
  throw new Error("the waiting session wears no runs-going line: " + root.textContent.slice(0, 300));
}
if (!line.textContent.includes("waits for you")) throw new Error("the waiting chip wears no waiting word: " + line.textContent);
const shown = byClass(line, "agent-open-chip").filter((c) => (c.className || "").toString().split(" ").includes("shown"));
if (shown.length !== 1) throw new Error("the shown marker is on " + shown.length + " chips");
if (!/11,?122 tokens/.test(root.textContent)) {
  throw new Error("the budget did not follow the usage: " + root.textContent.slice(0, 400));
}
if (mounts !== 1) throw new Error("the conversation was remounted " + mounts + " times");
const still = byClass(root, "mock-session");
if (still.length !== 1 || still[0] !== conv) throw new Error("the conversation element changed under the page");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentMoneyOneFormat pins the agent page's money: the engine's
// budget line rides along in the engine's own voice, the UI does not
// repeat the limits in a sentence of its own, the usage line says what it
// is ("Last run used"), and every number the page wears - the usage line,
// the runs cell, the budget card's pair - wears the engine's number
// format, so the page and `hcc explain` tell one story in one voice.
func TestAgentMoneyOneFormat(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [],
  explain: ["It may reach nothing.", "Stops after 30m0s per run, or once its model has used 1,000,000 tokens (or cost $1.00, for models the runner has a price for)."],
  maxCostUSD: 1, maxTokens: 1000000, trigger: "" };
const job = { id: "s1", harness: "my agent", runner: "r", state: "waiting", session: true,
  created: "2026-12-17T10:00:00Z", started: "2026-12-17T10:00:00Z", lastEvent: "2026-12-17T23:37:00Z",
  usage: { inputTokens: 35220, outputTokens: 1185, costKnown: true, costUSD: 0.0375 } };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [job], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 0, waiting: 1 } }];
  if (path === "/api/runners/r/jobs/s1") return job;
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const sessionView = () => h("div", {}, "conversation");
const root = document.createElement("div");
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => {},
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
const text = root.textContent;
// The engine's budget line rides along in the engine's own voice: the page
// tells the policy story the way the policy tells it.
if (!text.includes("Stops after")) throw new Error("the engine's budget line is missing: " + text.slice(0, 300));
if (!text.includes("cost $1.00")) throw new Error("the engine's money is missing: " + text.slice(0, 300));
// The UI does not repeat the limits in a sentence of its own.
if (text.includes("Limited to")) throw new Error("the UI repeats the limits: " + text.slice(0, 300));
// The usage line says what it is, in the engine's number format.
if (!text.includes("Last run used 35,220 in / 1,185 out")) throw new Error("the usage line wears no label or no engine format: " + text.slice(0, 300));
if (!text.includes("$0.0375")) throw new Error("the usage cost is not in the engine's format: " + text.slice(0, 300));
// The runs tab's usage cell wears the same format as the card and the engine.
if (!text.includes("36,405 tokens")) throw new Error("the runs cell is not in the engine's format: " + text.slice(0, 400));
// The budget card's pair wears the engine's decimal mark, two on both sides.
if (!text.includes("$0.04 of $1.00")) throw new Error("the budget card's pair is not one format: " + text.slice(0, 400));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentPageHeaderSpeaksAboutTheRunShown pins the header's time line:
// a deep link to one old run wears that run's own moment ("the run shown
// finished ..."), never the newest run's time as its own; a page that
// shows the newest run still says "last run".
func TestAgentPageHeaderSpeaksAboutTheRunShown(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "#/agent/my agent/r/old-1" };
const J = (id, fin) => ({ id, harness: "my agent", runner: "r", state: "succeeded", session: false,
  created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z", finished: fin, lastEvent: fin,
  usage: { inputTokens: 10, outputTokens: 10, costKnown: false } });
const oldJob = J("old-1", "2026-12-02T01:00:00Z");
const newJob = J("new-1", "2026-12-02T02:00:00Z");
const CHECK = { valid: true, name: "my agent", target: "r", risk: "low", reasons: [], explain: [], trigger: "" };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [newJob, oldJob], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "r", maxConcurrent: 2, running: 0, waiting: 0 } }];
  // Copies, the way the real Control Center answers: the single-job GET
  // and the list never hand out the same object, so a comparison of
  // objects, not of ids, would pass here and fail on the real page.
  if (path === "/api/runners/r/jobs/old-1") return Object.assign({}, oldJob);
  if (path === "/api/runners/r/jobs/new-1") return Object.assign({}, newJob);
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const sessionView = () => h("div", {}, "conversation");
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "59 min",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => {},
};
// The deep link to the old run: the header names the old run's moment.
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", runner: "r", id: "old-1", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
const text = root.textContent;
if (!text.includes("the run shown finished 2026-12-02T01:00, took 59 min")) {
  throw new Error("the deep-linked page does not speak about the run shown: " + text.slice(0, 300));
}
if (text.includes("last run ")) throw new Error("the deep-linked page wears the newest run's time: " + text.slice(0, 300));
// The page that shows the newest run still says "last run".
const root2 = document.createElement("div");
const view2 = agentView(deps, { harness: "my agent", root: root2 });
await view2.load();
await new Promise((r) => setTimeout(r, 10));
const text2 = root2.textContent;
if (!text2.includes("last run 2026-12-02T02:00")) {
  throw new Error("the newest page does not say last run: " + text2.slice(0, 300));
}
if (text2.includes("the run shown")) throw new Error("the newest page speaks about a shown run: " + text2.slice(0, 300));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentPageEndThenRunNowStreamsTheNewSession checks the face a person
// meets after ending a session and starting the agent again: the page
// follows the new run at once, the conversation is the new session's - the
// old one's words gone, the sign of life ("The agent is working") until the
// new agent speaks - and the new session's turns stream into the panel
// without a reload.
func TestAgentPageEndThenRunNowStreamsTheNewSession(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const AT = "2026-12-17T10:00:00Z";
let s3 = { id: "s3", harness: "my agent", runner: "r", state: "waiting", session: true, created: AT, started: AT, lastEvent: AT };
const s3events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the first session's words" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
let s4 = null;
let s4events = [];
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: s4 ? [s4, s3] : [s3], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 1 } }];
  if (path === "/api/runners/r/jobs/s3") return s3;
  if (method === "POST" && path === "/api/runners/r/jobs/s3/end") { s3 = Object.assign({}, s3, { state: "succeeded" }); return {}; }
  if (path === "/api/runners/r/jobs/s4") return s4;
  if (path.includes("/session")) {
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    const evs = path.includes("/s4") ? s4events : s3events;
    return { events: evs.filter((e) => e.seq > after) };
  }
  if (method === "POST" && path === "/api/runs") {
    s4 = { id: "s4", harness: "my agent", runner: "r", state: "running", session: true, created: AT, started: AT };
    return { runner: "r", id: "s4" };
  }
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, name) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(name));
const root = document.createElement("div");
let wakes = 0;
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => { wakes++; },
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
// The page opened on the session that waits, and its words come with the
// view's first poll - the two poll loops are the first two intervals.
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(root, "the first session's words")) {
  throw new Error("the open session's words are not shown: " + root.textContent.slice(0, 300));
}
if (byClass(root, "session-bare").length !== 1) throw new Error("the conversation is not one bare session view");
// Ending the session ends it on the runner too.
const endBtn = walk(root).find((c) => c.tagName === "button" && c.textContent === "End session");
if (!endBtn) throw new Error("no End session button");
endBtn.click();
await new Promise((r) => setTimeout(r, 10));
if (!posted.includes("POST /api/runners/r/jobs/s3/end")) throw new Error("End session posted nothing: " + posted.join(","));
if (s3.state !== "succeeded") throw new Error("the ended session still says " + s3.state);
// Run now starts the agent again: the page follows the new run at once.
// The count starts at the click: the first session's own turn_end already
// woke the page once when its view mounted, and that wake is not the start
// answer's.
const runBtn = walk(root).find((c) => c.tagName === "button" && c.textContent === "Run now");
if (!runBtn) throw new Error("no Run now button");
wakes = 0;
runBtn.click();
await new Promise((r) => setTimeout(r, 10));
if (wakes !== 1) throw new Error("the start answer woke the poll " + wakes + " times");
if (!posted.includes("GET /api/runners/r/jobs/s4")) throw new Error("the page did not read the new job: " + posted.join(","));
if (location.hash !== "#/agent/my%20agent/r/s4") throw new Error("the address does not name the new run: " + location.hash);
// The conversation is the new session's now: the old words are gone and
// the new one wears the sign of life while its first turn runs.
if (hasText(root, "the first session's words")) throw new Error("the ended session's words are still on the page");
if (byClass(root, "session-bare").length !== 1) throw new Error("the conversation did not remount for the new session");
if (!hasText(root, "The agent is working")) throw new Error("the new conversation does not wear the sign of life: " + root.textContent.slice(0, 300));
if (hasText(root, "Nothing said yet.")) throw new Error("the working row must replace the plain line: " + root.textContent.slice(0, 300));
// The new agent speaks: its turn streams into the panel, without a reload.
// The new view's loops are the intervals after the first session's two.
s4events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the new session's words" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
await timers[2]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(root, "the new session's words")) {
  throw new Error("the new session's words did not stream in: " + root.textContent.slice(0, 400));
}
if (!hasText(root, "End of turn")) throw new Error("the new session's end of turn is not shown");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentPageEndWorkingAsksThreeWays pins the lead's case: the end flag
// reaches the guest between turns, so ending a WORKING session with the
// plain question did nothing while the turn ran - the job kept running and
// the page kept saying "working…". While the turn is in flight, End session
// (the button and the chip's End alike) asks the three-way question: end
// after this turn, end now - which cancels, the only way that stops a turn
// in flight - or cancel. A waiting session keeps the plain question.
func TestAgentPageEndWorkingAsksThreeWays(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const AT = "2026-12-17T10:00:00Z";
let job = { id: "s1", harness: "my agent", runner: "r", state: "running", session: true, created: AT, started: AT, lastEvent: AT };
const posted = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [job], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 0 } }];
  if (path === "/api/runners/r/jobs/s1") return job;
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  if (path.includes("/session")) return { events: [] };
  return {};
};
let seen = null;
globalThis.onShowModal = (d) => {
  if (d.id !== "ask") return;
  const btns = [...d.childNodes[d.childNodes.length - 1].childNodes];
  seen = { labels: btns.map((b) => b.textContent), primary: btns[0].className, note: d.childNodes[0].textContent || "" };
  const want = globalThis.__answer;
  (btns.find((b) => b.textContent === want) || btns[0]).click();
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
// A fresh page per answer: the End button follows its own click, so one
// page cannot answer the question twice.
const openPage = async () => {
  const root = document.createElement("div");
  const deps = {
    h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
    fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
    fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
    plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
    confirmRun: async () => true, wake: () => {},
  };
  const view = agentView(deps, { harness: "my agent", root });
  await view.load();
  await new Promise((r) => setTimeout(r, 10));
  return root;
};
const endBtnOf = (root) => walk(root).find((c) => c.tagName === "button" && c.textContent === "End session");
const NOW = "End now (stops it at once, keeps what it has)";
// A working session asks the three-way question, and the calm way is first.
posted.length = 0; seen = null; delete globalThis.__answer;
let root = await openPage();
endBtnOf(root).click();
await new Promise((r) => setTimeout(r, 10));
if (!seen || seen.labels.join("|") !== "End after this turn|" + NOW + "|Cancel") {
  throw new Error("a working session wears: " + JSON.stringify(seen));
}
if (seen.primary !== "primary") throw new Error("the calm way is not the primary: " + seen.primary);
if (!seen.note.includes("Ending after this turn closes the session when the turn ends")) throw new Error("the note says: " + seen.note);
// The keyboard way - the first button - ends after this turn: the plain /end.
if (!posted.includes("POST /api/runners/r/jobs/s1/end")) throw new Error("ending after the turn posted nothing: " + posted.join(","));
// "End now" cancels - the only way that stops a turn in flight - and does
// not also end.
posted.length = 0; seen = null; globalThis.__answer = NOW;
root = await openPage();
endBtnOf(root).click();
await new Promise((r) => setTimeout(r, 10));
if (!posted.includes("POST /api/runners/r/jobs/s1/cancel")) throw new Error("ending now did not cancel: " + posted.join(","));
if (posted.includes("POST /api/runners/r/jobs/s1/end")) throw new Error("ending now also ended: " + posted.join(","));
// Cancel posts nothing.
posted.length = 0; seen = null; globalThis.__answer = "Cancel";
root = await openPage();
endBtnOf(root).click();
await new Promise((r) => setTimeout(r, 10));
if (posted.some((p) => p.startsWith("POST"))) throw new Error("cancel posted: " + posted.join(","));
// A waiting session keeps the plain question: yes ends it, no three ways.
posted.length = 0; seen = null; delete globalThis.__answer;
job = Object.assign({}, job, { state: "waiting" });
root = await openPage();
endBtnOf(root).click();
await new Promise((r) => setTimeout(r, 10));
if (!seen || seen.labels.join("|") !== "Yes|Cancel") throw new Error("a waiting session wears: " + JSON.stringify(seen));
if (!posted.includes("POST /api/runners/r/jobs/s1/end")) throw new Error("the plain question ended nothing: " + posted.join(","));
// The chip's End on a working run asks the same question and cancels the
// same way: the line and the button are the same act.
posted.length = 0; seen = null; globalThis.__answer = NOW;
job = Object.assign({}, job, { state: "running" });
root = await openPage();
const chipEnd = walk(root).find((c) => c.tagName === "button" && c.textContent === "End" && (c.className || "").toString().includes("agent-open-end"));
if (!chipEnd) throw new Error("the working run wears no chip End");
chipEnd.click();
await new Promise((r) => setTimeout(r, 10));
if (!seen || seen.labels.join("|") !== "End after this turn|" + NOW + "|Cancel") {
  throw new Error("the chip End wears: " + JSON.stringify(seen));
}
if (!posted.includes("POST /api/runners/r/jobs/s1/cancel")) throw new Error("the chip End did not cancel: " + posted.join(","));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentPageReloadShowsTheConversation checks the reload: a page opened
// fresh on a session must show what the agent said - while the session
// runs and after it ended. The runner keeps an ended session's
// conversation for people to come back to read, so the view asks for it at
// once, however the job's state reads at mount; a view that only ever asks
// for what is new would sit on "Nothing said yet." for good.
func TestAgentPageReloadShowsTheConversation(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const AT = "2026-12-17T10:00:00Z";
// One session with words on the runner, in either state.
const events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "words the agent said" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
let state = "running";
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [{ id: "s1", harness: "my agent", runner: "r", state, session: true, created: AT, started: AT, lastEvent: AT }], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 0 } }];
  if (path === "/api/runners/r/jobs/s1") return { id: "s1", harness: "my agent", runner: "r", state, session: true, created: AT, started: AT, lastEvent: AT };
  if (path.includes("/session")) {
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    return { events: events.filter((e) => e.seq > after) };
  }
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
// A page as a reload leaves it: fresh, on the session the runner knows.
const openPage = async () => {
  const t0 = timers.length;
  const root = document.createElement("div");
  const deps = {
    h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
    fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(0, 16),
    fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
    plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
    confirmRun: async () => true, wake: () => {},
  };
  const view = agentView(deps, { harness: "my agent", root });
  await view.load();
  await new Promise((r) => setTimeout(r, 10));
  // The view's first poll, as the second second on the page would bring it.
  await timers[t0]();
  await new Promise((r) => setTimeout(r, 10));
  return root;
};
// A running session: the words are there, as they always were.
if (!hasText(await openPage(), "words the agent said")) {
  throw new Error("a reload on a running session shows no conversation");
}
// An ended session: the runner still has the words, and a reload must show
// them too - not "Nothing said yet." for good.
state = "succeeded";
if (!hasText(await openPage(), "words the agent said")) {
  throw new Error("a reload on an ended session shows no conversation: the view never asks for the history the runner keeps");
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestSessionViewWorkingRowIsTheSignOfLife pins A1: while the turn runs and
// the runner has recorded no words yet, the conversation wears the sign of
// life - "The agent is working" with a ticking timer and the tokens read so
// far - instead of "Nothing said yet.", which is true but reads as broken
// (the user took it for one and ended the session). It also keeps the
// no-hole property of the blank-session hunt: the words of a turn land in
// the next tick after the runner records them, and a turn that ends without
// words retires the working row at once.
func TestSessionViewWorkingRowIsTheSignOfLife(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
const AT = "2026-12-20T02:00:00Z";
let state = "running";
let events = []; // the runner has recorded nothing yet
const api = async (method, path) => {
  if (path.includes("/session")) {
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    return { events: events.filter((e) => e.seq > after) };
  }
  return { state: state, usage: { inputTokens: 10970, outputTokens: 1, costKnown: false } };
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "running", usage: { inputTokens: 0, outputTokens: 0, costKnown: false } });
const log = root.childNodes[0].childNodes[1];
await new Promise((r) => setTimeout(r, 10));
// The turn is running with no words: the sign of life, not the plain line.
if (!hasText(log, "The agent is working")) throw new Error("a running turn with no words should show the sign of life: " + log.textContent);
if (!hasText(log, "tokens")) throw new Error("the sign of life counts the tokens read so far: " + log.textContent);
if (hasText(log, "Nothing said yet.")) throw new Error("the working row must replace the plain line: " + log.textContent);
// The tick keeps it alive while the turn runs.
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "The agent is working")) throw new Error("the tick dropped the sign of life: " + log.textContent);
// The turn ends without words: the row gives way to the plain line at once,
// through the job refresh, so the State card and the conversation agree.
state = "waiting";
await timers[1]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "Nothing said yet.")) throw new Error("a turn that ended without words should say so: " + log.textContent);
if (hasText(log, "The agent is working")) throw new Error("the sign of life outstayed the turn: " + log.textContent);
// The words of a new turn land one tick later - the way the runner writes
// them (the text and the turn_end share one instant, the next poll comes
// after it).
state = "running";
events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the poem the agent wrote" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "the poem the agent wrote")) throw new Error("the words one tick after they were recorded never arrived: " + log.textContent);
if (!hasText(log, "End of turn")) throw new Error("the end of turn is not shown: " + log.textContent);
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestSessionViewThinkingRowAndStuckHint pins the sign of life for a turn the
// runtime reports as thinking: the working row wears the reasoning estimate
// instead of the metered tokens, and two minutes of thinking whose tokens
// still move wears the calm blue hint - not a warning - whose End now asks
// the same three-way question as End session on a running turn.
func TestSessionViewThinkingRowAndStuckHint(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
let state = "running";
let thinking = { tokens: 2300, at: new Date().toISOString(), since: new Date().toISOString() };
let asked = null;
globalThis.onShowModal = (d) => { asked = d; };
const api = async (method, path) => {
  if (path.includes("/session")) return { events: [] };
  return { state: state, usage: { inputTokens: 10970, outputTokens: 1, costKnown: false }, thinking: thinking };
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "running", usage: {}, thinking: thinking });
const log = root.childNodes[0].childNodes[1];
await new Promise((r) => setTimeout(r, 10));
// A turn the runtime reports as thinking wears the estimate, not the meter.
if (!hasText(log, "thinking (≈2,300 tokens)")) throw new Error("a thinking turn should wear the estimate: " + log.textContent);
if (hasText(log, "10,971 tokens")) throw new Error("the metered count must give way to the estimate: " + log.textContent);
if (hasText(log, "No answer for 2 minutes")) throw new Error("a fresh turn is not stuck: " + log.textContent);
// Two minutes of thinking whose tokens still move: the calm hint, not a
// warning, and its End now still asks the three-way.
thinking = { tokens: 4571, at: new Date().toISOString(), since: new Date(Date.now() - 3 * 60 * 1000).toISOString() };
await timers[1]();
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (hasText(log, "No answer for 2 minutes")) throw new Error("a turn whose thinking still moves is not stuck: " + log.textContent);
const box = [...log.querySelectorAll(".info-box")][0];
if (!box || !hasText(box, "Still thinking")) throw new Error("two minutes of moving thinking should wear the calm hint: " + log.textContent);
const btn = [...box.querySelectorAll(".button")].find((b) => b.textContent.trim() === "End now");
if (!btn) throw new Error("the hint has no End now button: " + log.textContent);
btn.click();
await new Promise((r) => setTimeout(r, 10));
if (!asked || !asked.textContent.includes("The agent is in the middle of a turn.")) {
  throw new Error("End now on a stuck turn must ask the three-way: " + (asked ? asked.textContent : "no dialog"));
}
const cancel = [...asked.childNodes[1].childNodes].find((b) => b.textContent.trim() === "Cancel");
if (!cancel) throw new Error("the three-way has no Cancel");
cancel.click();
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestSessionViewStalledFetchDoesNotFreezeThePoll pins the client-side poll
// timeout: a fetch that stops answering is aborted after pollTimeoutMs, the
// poll guard is released, and the next tick asks again - the words still
// arrive. Without the abort, one hung request holds the guard for good and
// the conversation freezes on whatever it showed last (the plausible hole
// behind the 11-second blank session).
func TestSessionViewStalledFetchDoesNotFreezeThePoll(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
const AT = "2026-12-20T02:00:00Z";
let stalled = false;
let events = [];
const api = async (method, path, body, callOpts) => {
  if (path.includes("/session")) {
    if (stalled) {
      // The fetch stops answering: it settles only when the view aborts it.
      return await new Promise((resolve, reject) => {
        const onAbort = () => reject(Object.assign(new Error("The operation was aborted."), { name: "AbortError" }));
        if (callOpts && callOpts.signal) {
          if (callOpts.signal.aborted) return onAbort();
          callOpts.signal.addEventListener("abort", onAbort);
        }
      });
    }
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    return { events: events.filter((e) => e.seq > after) };
  }
  return { state: "running", usage: { inputTokens: 10970, outputTokens: 1, costKnown: false } };
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s, pollTimeoutMs: 30 },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "running", usage: null });
const log = root.childNodes[0].childNodes[1];
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "The agent is working")) throw new Error("the mount should show the sign of life: " + log.textContent);
// The next fetch stalls: the abort timer (30 ms) fires and releases the guard.
stalled = true;
await timers[0]();
await new Promise((r) => setTimeout(r, 60));
// The view survived the stall: the sign of life is still there, not frozen
// on an error or a blank log.
if (!hasText(log, "The agent is working")) throw new Error("the stalled fetch broke the view: " + log.textContent);
// The runner answers again and the words are recorded: the next tick brings
// them - the guard was released, not held for good.
stalled = false;
events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the poem after the stall" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "the poem after the stall")) throw new Error("a stalled fetch froze the poll for good: " + log.textContent);
if (!hasText(log, "End of turn")) throw new Error("the end of turn is not shown: " + log.textContent);
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestRunNowAsksBeforeASecondRun pins A2: a run already going - working,
// waiting or queued - makes Run now a decision, not a start, whoever began
// the run. The dialog names the run and its state ("(started 10:00,
// working…)"), "Open it" walks to the live run, "Start another anyway"
// starts the second run, and with several live runs each wears its own
// line, newest first.
func TestRunNowAsksBeforeASecondRun(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const AT = "2026-12-17T10:00:00Z";
const AT2 = "2026-12-17T10:01:00Z";
const s0 = { id: "s0", harness: "my agent", runner: "r", state: "succeeded", session: true, created: AT, started: AT, finished: AT };
let live = [{ id: "s1", harness: "my agent", runner: "r", state: "running", session: true, created: AT, started: AT }];
const posted = [];
let asked = null;
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: live.concat([s0]), errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 1 } }];
  if (path === "/api/runners/r/jobs/s1") return live.find((j) => j.id === "s1") || s0;
  if (method === "POST" && path === "/api/runs") return { runner: "r", id: "s2" };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
// The dialog is answered by hand here: the stub's default would press the
// first button, and this test walks to the live run and starts another.
globalThis.onShowModal = (d) => { asked = d; };
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const root = document.createElement("div");
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(11, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => {}, refreshSidebar: () => {},
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
const runBtn = walk(root).find((c) => c.tagName === "button" && c.textContent.trim() === "Run now" && !c.disabled);
if (!runBtn) throw new Error("no Run now button");
// One live run: the dialog names it and its state.
asked = null;
runBtn.click();
await new Promise((r) => setTimeout(r, 10));
if (!asked) throw new Error("Run now did not ask with a run going");
const q = asked.textContent;
if (!q.includes("already has a run going.")) throw new Error("the question does not say a run is going: " + q);
if (!q.includes("(started 10:00, working…)")) throw new Error("the question does not name the state: " + q);
const btns = walk(asked).filter((c) => c.tagName === "button").map((c) => c.textContent.trim());
if (btns.join("|") !== "Open it|Start another anyway|Cancel") throw new Error("the buttons are: " + btns.join("|"));
// "Open it" walks to the live run.
asked.childNodes[1].childNodes[0].click();
await new Promise((r) => setTimeout(r, 10));
if (location.hash !== "#/agent/my%20agent/r/s1") throw new Error("Open it did not walk to the live run: " + location.hash);
// Two live runs: one line each, newest first; "Start another anyway" starts.
live = [
  { id: "s2", harness: "my agent", runner: "r", state: "running", session: true, created: AT2, started: AT2 },
  { id: "s1", harness: "my agent", runner: "r", state: "waiting", session: true, created: AT, started: AT },
];
asked = null;
runBtn.click();
await new Promise((r) => setTimeout(r, 10));
if (!asked) throw new Error("Run now did not ask with two runs going");
const q2 = asked.textContent;
if (!q2.includes("already has 2 runs going:")) throw new Error("the question does not count: " + q2);
if (q2.indexOf("10:01") > q2.indexOf("10:00")) throw new Error("the lines are not newest first: " + q2);
if (!q2.includes("(started 10:01, working…)")) throw new Error("the working line is missing: " + q2);
if (!q2.includes("(started 10:00, waits for you)")) throw new Error("the waiting line is missing: " + q2);
posted.length = 0;
asked.childNodes[1].childNodes[1].click();
await new Promise((r) => setTimeout(r, 10));
if (!posted.includes("POST /api/runs")) throw new Error("Start another anyway posted nothing: " + posted.join(","));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentPageTurnEndFlipsThePageAtOnce pins the cycle-2 finding: at the
// turn's end the conversation shows the words, and in the same tick the
// header pill, the meta line and the sidebar's cue follow - the runner moves
// the job the moment the turn ends, so the page reads again at once instead
// of a poll later. Once the run has ended the meta line speaks of history
// again ("last run …, took …") instead of "open since".
func TestAgentPageTurnEndFlipsThePageAtOnce(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "#/agent/my agent" };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const AT = "2026-12-17T10:00:00Z";
let job = { id: "s1", harness: "my agent", runner: "r", state: "running", session: true, created: AT, started: AT };
let events = [];
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { check: CHECK, yaml: "name: my agent" };
  if (path === "/api/jobs") return { jobs: [job], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { target: "server:r", maxConcurrent: 2, running: 1, waiting: 0 } }];
  if (path === "/api/runners/r/jobs/s1") return job;
  if (path.includes("/session")) {
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    return { events: events.filter((e) => e.seq > after) };
  }
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [] };
  if (path.endsWith("/console")) return { text: "" };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, name) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(name));
const root = document.createElement("div");
let sidebar = 0;
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtWhen: (s) => String(s).slice(11, 16),
  fmtWhenSecs: (s) => String(s).slice(0, 19), fmtBytes: (n) => n + " B", fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: false,
  confirmRun: async () => true, wake: () => {}, refreshSidebar: () => { sidebar++; },
};
const view = agentView(deps, { harness: "my agent", root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
// The turn runs: the conversation wears the sign of life and the header
// says the run is going, not that it finished before.
if (!hasText(root, "The agent is working")) throw new Error("no sign of life while the turn runs: " + root.textContent.slice(0, 300));
if (!root.textContent.includes("running since 10:00")) throw new Error("the header does not say the run is going: " + root.textContent.slice(0, 300));
// The turn ends: the words land, and in the same tick the page follows.
job = Object.assign({}, job, { state: "waiting" });
events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the poem the agent wrote" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(root, "the poem the agent wrote")) throw new Error("the words did not arrive: " + root.textContent.slice(0, 300));
const pills = byClass(root, "pill");
if (!pills[0] || !pills[0].textContent.includes("waits for you")) throw new Error("the header pill still says: " + (pills[0] || {}).textContent);
if (!root.textContent.includes("open since 10:00")) throw new Error("the header does not say the session is open: " + root.textContent.slice(0, 300));
if (sidebar < 1) throw new Error("the sidebar was not told the turn ended");
// The run ends: the meta line speaks of history again.
job = Object.assign({}, job, { state: "succeeded", finished: AT });
await view.load();
await new Promise((r) => setTimeout(r, 10));
if (!root.textContent.includes("last run 10:00")) throw new Error("the header does not speak of history once ended: " + root.textContent.slice(0, 300));
if (root.textContent.includes("open since")) throw new Error("an ended session still wears open since: " + root.textContent.slice(0, 300));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestSessionViewHiddenTabCatchesUpOnItsWords pins the other half of the
// hunt: a background tab. The conversation's own poll is not gated on
// document.hidden (the shell's sidebar is), and the runner's events are
// cumulative (after=last), so ticks missed while the tab is hidden lose
// nothing - the first tick after the words are recorded brings every one of
// them. This is the tab the user came back to and still saw "Nothing said
// yet."
func TestSessionViewHiddenTabCatchesUpOnItsWords(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
const AT = "2026-12-20T02:00:00Z";
globalThis.document.hidden = true; // the tab is in the background
let events = [];
const api = async (method, path) => {
  if (path.includes("/session")) {
    const after = Number((path.match(/after=(\\d+)/) || [0, 0])[1]);
    return { events: events.filter((e) => e.seq > after) };
  }
  return { state: "waiting", usage: null };
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "waiting", usage: null });
const log = root.childNodes[0].childNodes[1];
await new Promise((r) => setTimeout(r, 10));
// The tab is hidden while the turn runs: ticks come and go with no words.
await timers[0](); await new Promise((r) => setTimeout(r, 10));
await timers[0](); await new Promise((r) => setTimeout(r, 10));
await timers[0](); await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "Nothing said yet.")) throw new Error("a hidden tab with no words: " + log.textContent);
// The poem is recorded while the tab is still hidden.
events = [
  { seq: 1, at: AT, kind: "text", author: "agent", text: "the poem written while hidden" },
  { seq: 2, at: AT, kind: "turn_end", author: "system", text: "success" },
];
// The user comes back: one tick brings every word the hidden tab missed.
await timers[0]();
await new Promise((r) => setTimeout(r, 10));
if (!hasText(log, "the poem written while hidden")) throw new Error("the hidden tab lost the words: " + log.textContent);
if (!hasText(log, "End of turn")) throw new Error("the end of turn is not shown: " + log.textContent);
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestHomeCountsOpenSessions checks Home's waiting card counts the
// sessions and not the agents: two open sessions of one agent are two
// rows, the number in the head, and the approval on the row that holds it.
func TestHomeCountsOpenSessions(t *testing.T) {
	runViewTest(t, `
const { homeView } = await import(new URL("__HOME_JS__"));
globalThis.location = { hash: "#/" };
const S1 = { id: "s1", harness: "tree-version", runner: "r", state: "waiting", session: true,
  created: "2026-12-17T23:37:00Z", started: "2026-12-17T23:37:00Z" };
const S2 = { id: "s2", harness: "tree-version", runner: "r", state: "awaiting_approval", session: true,
  created: "2026-12-17T23:40:00Z", started: "2026-12-17T23:40:00Z" };
const ASK = { id: "ap1", jobId: "s2", runner: "r", harness: "tree-version", actions: ["http.post"],
  method: "POST", host: "api.github.com", path: "/x", details: [], expires: "2026-12-18T01:00:00Z" };
const api = async (method, path) => {
  if (path === "/api/runners") return [];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/agents") return { agents: [{ name: "tree-version", status: "needs_you", job: "s2", runner: "r" }], errors: {} };
  if (path === "/api/approvals") return { approvals: [ASK] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/jobs") return { jobs: [S1, S2], errors: {} };
  return {};
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const root = document.createElement("div");
const deps = {
  h, api, plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"),
  openConfirm: async () => true, go: () => {}, say: () => {}, fail: (e) => { throw e; },
};
const view = homeView(deps, { root });
await view.load();
await new Promise((r) => setTimeout(r, 10));
const head = byTag(root, "h2").find((c) => (c.textContent || "").includes("Waiting for you"));
if (!head || !text(head).includes("· 2 sessions")) throw new Error("the head says: " + (head ? text(head) : "nothing"));
const rowsIn = byTag(root, "div").filter((d) => (d.className || "").toString().split(" ").includes("home-wait-row"));
if (rowsIn.length !== 2) throw new Error("the card lists " + rowsIn.length + " rows");
const askRow = rowsIn.find((r) => text(r).includes("api.github.com"));
if (!askRow || !text(askRow).includes("wants to reach")) throw new Error("no approval row");
if (!byTag(askRow, "button").some((b) => b.textContent === "Allow")) throw new Error("the approval row carries no Allow");
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
}

// TestHomePage checks the first page a new person sees: the one question,
// the choices that decide what the agent may touch, and the safety promise
// of the template it is built from.
func TestHomePage(t *testing.T) {
	runViewTest(t, homeBody, map[string]string{"HOME_JS": "home.js"})
}

// TestHomeShowsTheNewLayout: Home leads with the question and the box, the
// choices are chips that carry their whole value (a long model name and the
// host beside it), the three cards say what waits, what today cost and what
// the runners are doing, and the recent list shows the last runs.
// TestHomeBuildDocCarriesTheDeclaration pins the copy: a harness built
// from a connection that declares its own network carries the declaration
// in its model block, and one that was not given it carries nothing (ADR-0028).
func TestHomeBuildDocCarriesTheDeclaration(t *testing.T) {
	runViewTest(t, `
const { buildDoc } = await import(new URL("__HOME_JS__"));
const o = {
  provider: { url: "http://mac-studio.fritz.box:8000", local: true, private: true },
  model: "m", sentence: "Write a haiku.", target: "local", when: "now",
};
const withIt = buildDoc(o);
if (!withIt.spec.model.local) throw new Error("the declaration did not ride into the harness");
if (!withIt.spec.permissions.network.allowPrivateNetworks) throw new Error("a declared connection still denies private addresses");
// A model whose name says private needs no declaration: the rating reads
// the name, and the harness wears nothing extra.
o.provider = { url: "http://nas.lan:11434", private: true };
const byName = buildDoc(o);
if (byName.spec.model.local) throw new Error("a name-declared model wears the declaration too");
if (!byName.spec.permissions.network.allowPrivateNetworks) throw new Error("the name case lost the allowlist");
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
}

func TestHomeShowsTheNewLayout(t *testing.T) {
	runViewTest(t, homeNewBody, map[string]string{"HOME_JS": "home.js"})
}

// TestHomeRunnerCardStopped pins the Home RUNNERS card's answer to the kill
// switch: a stopped runner wears the red dot and the word "stopped" - a
// green "busy" there would read as health while the kill switch holds its
// jobs. A healthy runner keeps its word.
func TestHomeRunnerCardStopped(t *testing.T) {
	runViewTest(t, `
const { homeView } = await import(new URL("__HOME_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [
    { name: "held", status: { target: "server:h", killed: true } },
    { name: "quiet", status: { target: "server:h" } },
  ];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/agents") return { agents: [], errors: {}, today: { costUSD: 0, tokens: 0, known: true } };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/jobs") return { jobs: [
    { id: "j1", harness: "ask", runner: "held", state: "running", started: new Date().toISOString() },
  ] };
  throw new Error("unexpected call " + method + " " + path);
};
const deps = {
  h, api,
  badge: (t) => h("span", { class: "badge" }, String(t)),
  plural: (n, w) => n + " " + (n === 1 ? w : w + "s"),
  openConfirm: () => {}, go: () => {}, say: () => {}, fail: () => {},
  fmtTime: (s) => String(s).slice(11, 16),
};
const root = document.createElement("div");
const view = homeView(deps, { root });
await view.load();
await new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const rows = () => walk(root).filter((c) => (c.className || "").split(" ").includes("home-runner-row"));
const held = rows().find((r) => r.textContent.includes("held"));
if (!held) throw new Error("the card does not list the runner: " + root.textContent.slice(0, 300));
const dot = walk(held).find((c) => (c.className || "").split(" ").includes("dot"));
if (!dot || !String(dot.className).split(" ").includes("r")) {
  throw new Error("a stopped runner's dot is not red: " + (dot ? dot.className : "none"));
}
if (!held.textContent.includes("stopped")) throw new Error("the card does not say stopped: " + held.textContent);
if (held.textContent.includes("busy")) throw new Error("a stopped runner still reads as busy");
const quiet = rows().find((r) => r.textContent.includes("quiet"));
if (!quiet || !quiet.textContent.includes("idle")) throw new Error("the healthy runner's word: " + (quiet ? quiet.textContent : "none"));
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
}

// TestHomeRunnerCardFollowsTheKillSwitch pins the card's freshness: the
// fleet answer the shell already polls repaints the RUNNERS card while the
// page stands open - a runner stopped after Home was opened wears "stopped"
// without a reload, and resumed again wears the job's own state back. The
// page never asks the runners a second time.
func TestHomeRunnerCardFollowsTheKillSwitch(t *testing.T) {
	runViewTest(t, `
const { homeView } = await import(new URL("__HOME_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "held", status: { target: "server:h" } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/agents") return { agents: [], errors: {}, today: { costUSD: 0, tokens: 0, known: true } };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/jobs") return { jobs: [
    { id: "j1", harness: "ask", runner: "held", state: "running", started: new Date().toISOString() },
  ] };
  throw new Error("unexpected call " + method + " " + path);
};
const deps = {
  h, api,
  badge: (t) => h("span", { class: "badge" }, String(t)),
  plural: (n, w) => n + " " + (n === 1 ? w : w + "s"),
  openConfirm: () => {}, go: () => {}, say: () => {}, fail: () => {},
  fmtTime: (s) => String(s).slice(11, 16),
};
const root = document.createElement("div");
const view = homeView(deps, { root });
await view.load();
await new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const row = () => walk(root).find((c) => (c.className || "").split(" ").includes("home-runner-row"));
// The page opened while the fleet accepted jobs and a run is going: busy.
if (!row() || !row().textContent.includes("busy")) {
  throw new Error("the opened card does not show busy: " + (row() ? row().textContent : "none"));
}
// The fleet answer (the shell's beat, or the act itself) says stopped now.
view.setRunners([{ name: "held", status: { target: "server:h", killed: true } }]);
const stopped = row();
if (!stopped.textContent.includes("stopped")) throw new Error("the card did not follow the stop: " + stopped.textContent);
if (stopped.textContent.includes("busy")) throw new Error("a stopped runner still reads as busy");
const dot = walk(stopped).find((c) => (c.className || "").split(" ").includes("dot"));
if (!dot || !String(dot.className).split(" ").includes("r")) {
  throw new Error("the dot after the beat is not red: " + (dot ? dot.className : "none"));
}
// Resumed: the card wears the job's own state back, not a stale word.
view.setRunners([{ name: "held", status: { target: "server:h" } }]);
if (row().textContent.includes("stopped")) throw new Error("the card did not follow the resume");
if (!row().textContent.includes("busy")) throw new Error("the resumed card lost the job's state: " + row().textContent);
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	// The wiring is app.js's half: without it the card goes stale again.
	for _, want := range []string{"subscribeRunners", "page.setRunners"} {
		if !strings.Contains(string(app), want) {
			t.Fatalf("app.js no longer wires %s, so Home's RUNNERS card would go stale", want)
		}
	}
}

// TestHomeStacksItsBlocksWithAir checks the stylesheet spaces the hero, the
// cards row and the recent list 20px apart, as the mockup has them: the
// blocks must never touch, and Home owns that stack inside its wrapper.
func TestHomeStacksItsBlocksWithAir(t *testing.T) {
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(css)
	i := strings.Index(src, ".home-root")
	if i < 0 {
		t.Fatal("style.css no longer has the .home-root rule")
	}
	open := strings.Index(src[i:], "{")
	if open < 0 {
		t.Fatal("style.css no longer has the .home-root rule")
	}
	block := src[i : i+open+strings.Index(src[i+open:], "}")+1]
	if !strings.Contains(block, "flex-direction: column") {
		t.Fatal(".home-root no longer stacks its blocks in a column: " + block)
	}
	if !strings.Contains(block, "gap: 20px") {
		t.Fatal(".home-root no longer spaces its blocks 20px apart: " + block)
	}
}

const homeNewBody = `
const { homeView } = await import(new URL("__HOME_JS__"));
const all = (el, cls) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (!c.childNodes) continue;
      if ((c.className || "").split(" ").includes(cls)) out.push(c);
      w(c);
    }
  })(el);
  return out;
};
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      w(c);
    }
  })(el);
  return out;
};

const LONGMODEL = "claude-sonnet-5-5-with-a-very-long-name-that-must-not-be-cut";
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "hcc-dev", status: { target: "server:hcc-dev" } }];
  if (path === "/api/providers") return { providers: [{ name: "anth", type: "anthropic", url: "https://api.anthropic.com", credential: "k" }] };
  if (path === "/api/providers/anth/models") return { models: [{ id: LONGMODEL }] };
  if (path === "/api/agents") return {
    agents: [{ name: "ask", status: "needs_you", approvals: 1, runner: "hcc-dev", job: "job-1" }],
    errors: {},
    today: { costUSD: 1.5, tokens: 10, known: true },
  };
  if (path === "/api/approvals") return { approvals: [{ id: "ap-1", runner: "hcc-dev", jobId: "job-1" }] };
  if (path === "/api/jobs") return { jobs: [
    { id: "job-1", harness: "ask", runner: "hcc-dev", state: "awaiting_approval", started: new Date().toISOString() },
    { id: "job-0", harness: "done", runner: "hcc-dev", state: "succeeded", started: new Date(Date.now() - 3600e3).toISOString() },
  ] };
  throw new Error("unexpected call " + method + " " + path);
};
let went = "";
const deps = {
  h, api,
  badge: (t) => h("span", { class: "badge" }, String(t)),
  plural: (n, w) => n + " " + (n === 1 ? w : w + "s"),
  openConfirm: () => {},
  go: (hash) => { went = hash; },
  say: () => {},
  fail: () => {},
  fmtTime: (s) => String(s).slice(11, 16),
};
const root = document.createElement("div");
const view = homeView(deps, { root });
await view.load();
await new Promise((r) => setTimeout(r, 0));

// The wrapper owns the stack: the hero, the cards row and the recent list
// must not touch, so the wrapper wears the class the stylesheet spaces.
if (!(root.className || "").split(" ").includes("home-root")) {
  throw new Error("the Home wrapper does not stack its blocks: " + root.className);
}

// The question and the box to answer it.
if (!hasText(root, "What should an agent do?")) throw new Error("Home does not ask the question");
const box = byTag(root, "textarea")[0];
if (!box) throw new Error("there is no box to write in");

// The choices are chips, and every one of them is there.
const chips = all(root, "chip");
for (const label of ["Runs on", "Model connection", "Model", "When", "Tools"]) {
  if (!chips.some((c) => c.textContent.includes(label))) throw new Error("no chip for " + label);
}
// The model chip carries the whole name and the host beside it: a cut name
// is a name a person cannot check.
const modelChip = chips.find((c) => c.textContent.includes("Model") && !c.textContent.includes("Model connection"));
if (!modelChip || !modelChip.textContent.includes(LONGMODEL)) {
  throw new Error("the model chip cuts the name: " + (modelChip && modelChip.textContent));
}
if (!modelChip.textContent.includes("api.anthropic.com")) throw new Error("the model chip does not say where the model lives");
// A 65-character name appears in full on the chip: nothing in this page may
// cut a name, because a cut name is a name a person cannot check.
const modelBtn = byTag(root, "button").find((b) => String(b.className || "").split(" ").includes("model-value"));
if (!modelBtn || modelBtn.textContent !== LONGMODEL) {
  throw new Error("the model chip cuts a long name: " + (modelBtn && modelBtn.textContent));
}
// The mockup's order in every chip: label, name, host in small muted words,
// and the caret last. The caret ends the sentence; it is never a word in the
// middle of it.
for (const c of chips) {
  const ks = (c.childNodes || []).filter((n) => n.tagName !== undefined);
  if (!ks.length) continue;
  const lastK = ks[ks.length - 1];
  if (!(lastK.className || "").split(" ").includes("chip-caret")) {
    throw new Error("a chip does not end with its caret: " + c.textContent);
  }
}
const modelKids = (modelChip.childNodes || []).filter((n) => n.tagName !== undefined);
const hostIdx = modelKids.findIndex((n) => (n.className || "").split(" ").includes("chip-host"));
if (hostIdx < 0) throw new Error("the model chip does not name its host");
if (hostIdx !== modelKids.length - 2) {
  throw new Error("the host does not come before the caret: " + modelChip.textContent);
}
// The Tools chip says what Home grants - nothing - in plain words like every
// other chip value, and one press opens the form. A button, not a link: a
// link would wear the accent blue the mockup does not write.
const tools = all(root, "chip-tools")[0];
if (!tools || !tools.textContent.includes("none")) throw new Error("the Tools chip does not say none");
if (String(tools.tagName).toUpperCase() !== "BUTTON") throw new Error("the Tools chip is not a button: " + tools.tagName);
tools.click();
if (went !== "#/new") throw new Error("the Tools chip does not open the form: " + went);

// An example puts its sentence in the box.
const idea = all(root, "idea")[0];
if (!idea) throw new Error("there are no examples to start from");
idea.click();
if (box.value !== idea.textContent) throw new Error("an example did not reach the box");

// The three cards and the recent list.
for (const t of ["Waiting for you", "Today", "Runners", "Recent activity"]) {
  if (!hasText(root, t)) throw new Error("the page has no " + t);
}
if (!hasText(root, "It is waiting for you")) throw new Error("the waiting card does not say why");
if (!hasText(root, "$1.50")) throw new Error("the spend card is wrong");
// The decision is one click away, under the name.
const decide = all(root, "home-decide")[0];
if (!decide || !decide.textContent.includes("Allow") || !decide.textContent.includes("Deny")) {
  throw new Error("the waiting card offers no decision");
}
// Recent activity lists the runs, newest first.
const list = all(root, "home-recent-list")[0];
if (!list || list.childNodes.length !== 2) throw new Error("the recent list is wrong");
if (list.textContent.indexOf("ask") > list.textContent.indexOf("done")) {
  throw new Error("the recent list is not newest first");
}
console.log("OK");
`

// TestHomeConfirmClosesTheDialog pins hcc-bihk: pressing Start (or Edit
// details) on the Home confirmation navigates to the agent or harness
// page, and the dialog closes on the way out - a dialog left open covers
// the page it just navigated to. Back closes it too.
func TestHomeConfirmClosesTheDialog(t *testing.T) {
	runViewTest(t, `
const { confirmBody, confirmActions } = await import(new URL("__HOME_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const CHECK = {
  valid: true, name: "check-the-backups", risk: "medium", trigger: "",
  reasons: [], explain: ["Runs the claude-code agent on server hcc-dev."],
  reach: { hosts: [] }, maxTokens: 1000000, maxCostUSD: 1,
};
const FACTS = { runner: "hcc-dev", target: "server:hcc-dev", model: "claude-x", connection: "anth", whenText: "Once now", sessionText: "" };
const deps = { h, badge: (t) => h("span", {}, String(t)) };
const log = [];
const body = confirmBody(deps, {
  check: CHECK, facts: FACTS,
  ...confirmActions(() => log.push("close"), {
    onStart: () => log.push("start"),
    onEdit: () => log.push("edit"),
  }),
});
const btn = (label) => byTag(body, "button").find((b) => b.textContent === label);
if (!btn("Start") || !btn("Edit details") || !btn("Back")) throw new Error("the dialog lost a button");
btn("Start").click();
if (log.join(",") !== "close,start") throw new Error("Start left the dialog open or reordered: " + log.join(","));
log.length = 0;
btn("Edit details").click();
if (log.join(",") !== "close,edit") throw new Error("Edit left the dialog open or reordered: " + log.join(","));
log.length = 0;
btn("Back").click();
if (log.join(",") !== "close") throw new Error("Back: " + log.join(","));
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
}

// TestSessionViewRendersRows checks the conversation view.
func TestSessionViewRendersRows(t *testing.T) {
	runViewTest(t, sessionBody, map[string]string{"SESSION_JS": "session.js"})
}

// TestSessionViewOpensWithThePrompt pins the first message of the live view:
// the run's prompt, from the job the single-job GET carries, opens the
// conversation the way the record view opens - the person's words, the "You"
// label, no clock. The sign of life still rides under it while the agent
// works, and a job stored before the runner kept the prompt shows no first
// message: the record never invents words that were not sent.
func TestSessionViewOpensWithThePrompt(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));

let events = [];
let jobState = "running";
const api = async (method, path) => {
  if (path.includes("/session")) return { events: events.slice() };
  return { state: jobState, usage: null };
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s };
const root = sessionView(deps, "/api/runners/r/jobs/j1",
  { runner: "r", model: "m", state: "running", usage: null, prompt: "write me a poem" });
// The view asks for what is there at mount; that poll holds the guard until
// the microtasks run, so the first tick below only releases it.
await timers[0]();
const log = root.childNodes[0].childNodes[1];
let rows = log.childNodes;
if (rows.length !== 3) throw new Error("want the prompt row, the working row and the waiting line, got " + rows.length);
const first = rows[0];
if (!String(first.className).split(" ").includes("user")) {
  throw new Error("the prompt row does not wear the person's face: " + first.className);
}
if (!first.textContent.startsWith("You")) throw new Error("the prompt row is not labelled You: " + first.textContent);
if (!first.textContent.includes("write me a poem")) throw new Error("the prompt is not shown: " + first.textContent);
// No clock on it: the prompt has no moment of its own, and the record view
// shows none either.
if (first.childNodes[0].childNodes.length !== 1) {
  throw new Error("the prompt row wears a clock: " + first.childNodes[0].childNodes.length);
}
// The sign of life still rides under the prompt while the agent works, and
// under it the calm line for a turn whose first token has not arrived.
if (!String(rows[1].className).includes("session-working")) {
  throw new Error("the working row is gone: " + rows[1].className);
}
if (!hasText(rows[2], "Waiting for the model's first token")) {
  throw new Error("the waiting line is gone: " + rows[2].textContent);
}
// The agent's words arrive under the prompt, and the prompt stays first.
events = [{ seq: 1, at: "2026-12-02T00:00:00Z", kind: "text", author: "agent", text: "hello" }];
jobState = "waiting";
await timers[0]();
rows = log.childNodes;
if (rows.length !== 2) throw new Error("want the prompt and the agent's word, got " + rows.length);
if (!rows[0].textContent.includes("write me a poem")) throw new Error("the prompt moved: " + rows[0].textContent);
if (!rows[1].textContent.includes("hello")) throw new Error("the agent's word is missing: " + rows[1].textContent);
// A job stored before the runner kept the prompt shows no first message.
events = [];
jobState = "succeeded";
const bare = sessionView(deps, "/api/runners/r/jobs/j2",
  { runner: "r", model: "m", state: "succeeded", usage: null });
const bareLog = bare.childNodes[0].childNodes[1];
if (bareLog.childNodes.length !== 1 || !bareLog.childNodes[0].textContent.includes("Nothing said yet.")) {
  throw new Error("a job without a prompt changed the empty state");
}
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// domStub is a DOM small enough to hold these views and strict enough to
// catch the mistakes that matter: nodes only, and text only.
const domStub = `
class El {
  constructor(tag) {
    this.nodeType = 1;
    this.tagName = tag;
    this.childNodes = [];
    this.attrs = {};
    this.listeners = {};
    this.className = "";
    this._text = "";
    // Views set inline style (the prompt box grows with what is typed); the
    // stub keeps the object so nothing crashes on it.
    this.style = {};
    // A details element starts closed, as in a browser: views set .open
    // and a person's toggle moves it.
    if (tag === "details") this.open = false;
    // A form control's value is a property, not an attribute: views read
    // what a person typed through it. A select with nothing chosen answers
    // with its first usable option, the way a browser does.
    this._value = undefined;
    this.scrollTop = 0;
    this.clientHeight = 100;
    this.scrollHeight = 100;
  }
  // A dialog opens and closes; a test answers the app's own question
  // (ask.js) through onShowModal, as a person would by clicking.
  showModal() {
    this.open = true;
    if (globalThis.onShowModal) globalThis.onShowModal(this);
  }
  close() { this.open = false; }
  get textContent() {
    if (this.childNodes.length === 0) return this._text;
    return this.childNodes.map((c) => c.textContent).join("");
  }
  set textContent(v) {
    this.childNodes = [];
    this._text = String(v);
  }
  // firstChild/replaceWith, because views swap an icon's class or move a
  // finished element where a browser lets them.
  get firstChild() { return this.childNodes[0]; }
  replaceWith(...kids) {
    if (!this.parent) return;
    const i = this.parent.childNodes.indexOf(this);
    if (i < 0) return;
    this.parent.childNodes.splice(i, 1, ...kids);
    for (const k of kids) k.parent = this.parent;
  }
  // classList, because tips mark their host element through it.
  classList = {
    add: (c) => {
      const parts = (this.className || "").split(" ").filter(Boolean);
      if (!parts.includes(c)) parts.push(c);
      this.className = parts.join(" ");
    },
    remove: (c) => {
      const parts = (this.className || "").split(" ").filter((p) => p && p !== c);
      this.className = parts.join(" ");
    },
    contains: (c) => (this.className || "").split(" ").includes(c),
    // toggle(name, force) as a browser's does: force says the state, and
    // without it the class flips.
    toggle: (c, force) => {
      const on = force === undefined ? !this.classList.contains(c) : Boolean(force);
      if (on) this.classList.add(c); else this.classList.remove(c);
      return on;
    },
  };

  get value() {
    if (this._value !== undefined) return this._value;
    if (this.tagName === "select") {
      const o = (this.childNodes || []).find((c) => c.tagName === "option" && c.getAttribute("disabled") === null);
      return o ? o.getAttribute("value") : "";
    }
    return "";
  }
  set value(v) { this._value = String(v); }
  // A checkbox's checked: the attribute is the starting state, the
  // property is what a click leaves (like a browser's dirty value).
  get checked() { return this._checked ?? this.getAttribute("checked") !== null; }
  set checked(v) { this._checked = Boolean(v); }
  setAttribute(k, v) {
    // A browser treats details.open as a property, not a stored
    // attribute: the page (and this stub's harness) assigns it directly.
    if (k === "open" && this.tagName === "details") { this.open = v !== false && v !== "false"; return; }
    this.attrs[k] = String(v);
    // A browser reflects the class attribute onto className; icon() sets
    // the class that way, and the stub's queries read className.
    if (k === "class") this.className = String(v);
    // (kept for readability: the branch above returns early)
    // A browser reflects a few attributes onto the element: the views
    // read type back after setting it, like the eye button does. For a
    // button that attribute is also its default, and the views that
    // build a button without a type mean the submit button a browser
    // gives it - so the default is modelled, not forgotten.
    if (k === "type") this.type = String(v);
    else if (k === "hidden" && v !== "false") this.hidden = true;
    // A browser reflects a form control's value attribute onto its value
    // property (until the user types); the views read the value back.
    else if (k === "value" && (this.tagName === "input" || this.tagName === "textarea" || this.tagName === "select")) this._value = String(v);
  }
  appendChild(c) {
    this.childNodes.push(c);
    return c;
  }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  // children: the element children only, the way a browser's
  // HTMLCollection works (the settings form iterates prices.children).
  get children() { return this.childNodes.filter((c) => c.nodeType === 1); }
  // querySelector: the simple ".class" form the views use, searched
  // depth-first like a browser's.
  querySelector(sel) {
    if (!sel.startsWith(".")) throw new Error("the stub's querySelector only knows .class: " + sel);
    const want = sel.slice(1);
    const walk = (el) => {
      for (const c of el.childNodes) {
        if (c.nodeType !== 1) continue;
        if ((c.className || "").split(" ").includes(want)) return c;
        const deeper = walk(c);
        if (deeper) return deeper;
      }
      return null;
    };
    return walk(this);
  }
  // querySelectorAll: the same ".class" form as querySelector, every
  // match depth-first, in document order.
  querySelectorAll(sel) {
    if (!sel.startsWith(".")) throw new Error("the stub's querySelectorAll only knows .class: " + sel);
    const want = sel.slice(1);
    const out = [];
    const walk = (el) => {
      for (const c of el.childNodes) {
        if (c.nodeType !== 1) continue;
        if ((c.className || "").split(" ").includes(want)) out.push(c);
        walk(c);
      }
    };
    walk(this);
    return out;
  }
  addEventListener(k, fn) { (this.listeners[k] = this.listeners[k] || []).push(fn); }
  // A browser fires nothing on a disabled control, and a click event
  // carries the methods a view may call on it (the row menu's trigger
  // stops its click from reaching the row underneath).
  // click() presses the way a hand does: the event starts on this element
  // and bubbles to its parents, carrying the target and a stopPropagation
  // that actually stops. A stub that did not bubble would hide the whole
  // class of handlers that ride a wrap or a row instead of the button.
  click() {
    if (this.disabled) return;
    let stopped = false;
    const ev = { target: this, preventDefault() {}, stopPropagation() { stopped = true; } };
    for (let el = this; el && !stopped; el = el.parent) {
      for (const fn of (el.listeners.click || []).slice()) fn(ev);
    }
  }
  removeChild(c) {
    const i = this.childNodes.indexOf(c);
    if (i < 0) return c;
    this.childNodes.splice(i, 1);
    c.parent = null;
    return c;
  }
  // remove() detaches the element from its parent, the way a browser's
  // does: the row menu lifts its list onto the body and takes it away.
  remove() { if (this.parent) this.parent.removeChild(this); }
  // contains(): is this element the one, or one of its descendants? The
  // row menu asks it of a press that may have landed outside the list.
  contains(n) {
    if (n === this) return true;
    return (this.childNodes || []).some((c) => c.contains && c.contains(n));
  }
  // closest(): the nearest ancestor (or self) matching a simple selector -
  // the row guard asks a click's target whether it landed inside one of
  // the row's own controls. The selectors it knows: a tag, .class and
  // [attr=value], comma separated.
  closest(sel) {
    const parts = String(sel).split(",").map((s) => s.trim()).filter(Boolean);
    const hit = (el) => parts.some((p) => {
      if (p.startsWith("[")) {
        const m = /^\[([\w-]+)=([\w-]+)\]$/.exec(p);
        return !!m && el.getAttribute(m[1]) === m[2];
      }
      if (p.startsWith(".")) return (el.className || "").split(" ").includes(p.slice(1));
      return el.tagName === p.toLowerCase();
    });
    for (let n = this; n; n = n.parent) if (hit(n)) return n;
    return null;
  }
  // getBoundingClientRect(): the measured box. A test gives an element one
  // through _rect; without one the box is empty, and the views that place
  // themselves (the row menu) do their arithmetic on it.
  getBoundingClientRect() {
    return this._rect || { left: 0, top: 0, right: 0, bottom: 0, width: 0, height: 0 };
  }
  focus() { document.activeElement = this; }
  fire(k, ev) { for (const fn of this.listeners[k] || []) fn(ev || {}); }
  // node: a browser's append and replaceChildren take Node or DOMString -
  // a string becomes a text node - and throw on anything else (an Array,
  // an object, a number). The stub coerces and rejects the same way, so a
  // view that writes what a browser would write runs here unchanged.
  static node(k) {
    if (k && (k.nodeType === 1 || k.nodeType === 3)) return k;
    if (typeof k === "string") return { nodeType: 3, textContent: k };
    throw new TypeError("takes Node or DOMString, got " + (Array.isArray(k) ? "an Array" : JSON.stringify(k)));
  }
  append(...kids) {
    for (const k of kids) {
      const n = El.node(k);
      n.parent = this;
      this.childNodes.push(n);
    }
  }
  replaceChildren(...kids) {
    const out = kids.map((k) => El.node(k));
    for (const k of out) k.parent = this;
    this.childNodes = out;
  }
  get isConnected() { return true; }
}
globalThis.document = {
  activeElement: null,
  listeners: {},
  // The theme lives on <html data-theme>; the stub gives it a dataset.
  documentElement: { dataset: {} },
  // The root and the dialog: views reach the dialog by id, and a page
  // that mounts into a root finds one here.
  body: new El("body"),
  getElementById: () => null,
  createElement: (tag) => new El(tag),
  createElementNS: (_ns, tag) => new El(tag),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
  addEventListener(k, fn) { (this.listeners[k] = this.listeners[k] || []).push(fn); },
  removeEventListener(k, fn) { const a = this.listeners[k] || []; const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); },
};
// fireKey stands for a key pressed while nothing in particular has focus.
const fireKey = (key) => {
  for (const fn of document.listeners.keydown || []) {
    fn({ key });
  }
};
const timers = [];
globalThis.setInterval = (fn) => { timers.push(fn); return timers.length; };
globalThis.clearInterval = () => {};
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
// A view may add a window listener (hashchange); the stub keeps them.
globalThis.window = { _l: {}, addEventListener(k, fn) { (this._l[k] = this._l[k] || []).push(fn); },
  removeEventListener(k, fn) { const a = this._l[k] || []; const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); } };
// A page deep-links its tab through the hash; the stub records the last one.
globalThis.history = { url: null, replaceState(_s, _t, u) { this.url = u; } };
// theme.js reads and writes localStorage. Without a stub, node's experimental
// localStorage prints a warning to stderr, which lands in the captured output
// and breaks the "stdout is exactly OK" check. A test that needs its own book
// redefines this.
globalThis.localStorage = { _s: {}, getItem(k) { return k in this._s ? this._s[k] : null; },
  setItem(k, v) { this._s[k] = String(v); }, removeItem(k) { delete this._s[k]; } };

// h mirrors the page's own helper: elements, attributes and text only.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    // id is a property in this stub (find("#x") reads c.id), and the
    // browser's h() sets the attribute; both roads are kept here.
    else if (k === "id") { el.id = String(v); el.setAttribute(k, v); }
    else el.setAttribute(k, v);
  }
  for (const c of children.flat()) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c.nodeType ? c : document.createTextNode(String(c)));
  }
  return el;
}
// find walks the tree for the first element with a class or an id.
function find(el, sel) {
  for (const c of el.childNodes || []) {
    if (!c.childNodes) continue;
    if (sel.startsWith(".") && (c.className || "").split(" ").includes(sel.slice(1))) return c;
    if (sel.startsWith("#") && c.getAttribute && c.getAttribute("id") === sel.slice(1)) return c;
    const deeper = find(c, sel);
    if (deeper) return deeper;
  }
  return null;
}
const findByText = (el, text) =>
  (el.childNodes || []).find((c) => c.textContent === text);
const hasText = (el, text) => (el.textContent || "").includes(text);
`

// explainedBody checks the rule behind every coloured dot and short badge:
// the mark itself never explains anything, so a sentence has to be attached
// to it - for the mouse, the keyboard and the screen reader alike.
const explainedBody = `
const { mountShell, tip } = await import(new URL("__SHELL_JS__"));
const { why, whyKeys } = await import(new URL("__STATES_JS__"));
const { agentsView } = await import(new URL("__AGENTS_JS__"));

// Every word a badge or a dot can show has to come with a sentence, so a
// state added later cannot appear on screen with nothing to explain it.
const TOKENS = ["queued", "provisioning", "running", "waiting", "awaiting_approval",
  "succeeded", "failed", "timed_out", "over_budget", "cancelled",
  "needs_you", "scheduled", "idle", "unknown",
  "low", "medium", "high",
  "ready", "unreachable", "installing", "killed", "active", "paused"];
for (const t of TOKENS) {
  if (!why(t)) throw new Error("nothing explains " + t);
}
// A word said twice in the list wins silently, which is how a run that is
// queued got a runner's sentence once already.
const keys = whyKeys();
if (new Set(keys).size !== keys.length) {
  throw new Error("the vocabulary holds a word twice: " + keys.join(", "));
}
// And the sentences have to belong to the words they sit on.
const SAID = {
  queued: "slot", succeeded: "finished", running: "working", failed: "badly",
  ready: "take work", unreachable: "did not answer", installing: "images",
  active: "on its own", paused: "resume",
};
for (const [k, word] of Object.entries(SAID)) {
  if (!why(k).includes(word)) throw new Error(k + " is explained with the wrong sentence: " + why(k));
}

// tip hands the sentence to all three: title for the mouse, a described-by
// tooltip for the reader, and a bubble for the keyboard.
const host = document.createElement("span");
tip(host, "It finished and its results were kept.");
if (!host.getAttribute("title")) throw new Error("tip set no title");
const described = host.getAttribute("aria-describedby");
if (!described) throw new Error("tip tied no tooltip to the element");
const bubble = (host.childNodes || []).find((c) => (c.className || "").includes("tip"));
if (!bubble) throw new Error("tip added no bubble");
if (bubble.getAttribute("role") !== "tooltip") throw new Error("the bubble is not a tooltip");
if (bubble.getAttribute("id") !== described) throw new Error("the element does not describe itself");
if (!bubble.textContent) throw new Error("the bubble says nothing");
// The words are the element's own name; a reader hears the sentence once,
// through the description, not twice through the bubble as well.
if (bubble.getAttribute("aria-hidden") !== "true") throw new Error("the bubble is read as part of the element");
// The element's own words stay its name: the bubble is not part of them.
if (!host.classList.contains("tip-host")) throw new Error("the host is not marked for the bubble");

// The rule, applied to whole pages. Two views are walked here, because they
// are the two that can be built without a server: the sidebar and the agent
// list. What guards the rest is TestBadgeMeaningKeysExist, which reads every
// script in the UI and refuses a badge that explains itself with a word the
// vocabulary does not have - the way a wrong sentence actually gets in.
// marksOf collects every element below a root, together with its parent.
const marksOf = (root) => {
  const out = [];
  (function walk(el) {
    for (const c of el.childNodes || []) {
      if (!c.tagName) continue;
      out.push({ el: c, parent: el });
      walk(c);
    }
  })(root);
  return out;
};

// The bubble's words are not the mark's words: a button that only holds a
// tooltip is still a button without a name.
const ownText = (el) => {
  const bubbles = (el.childNodes || [])
    .filter((c) => (c.className || "").split(" ").includes("tip"))
    .map((c) => c.textContent || "").join("");
  return (el.textContent || "").replace(bubbles, "").trim();
};
const says = (el) => el.getAttribute("title") !== null || el.getAttribute("aria-label") !== null
  || el.getAttribute("aria-describedby") !== null;
const bad = [];
const check = (list) => {
  for (const m of list) {
    const el = m.el;
    const cls = (el.className || "").split(" ");
    if (cls.includes("badge") && !says(el)) bad.push("badge " + JSON.stringify(ownText(el)));
    if (cls.includes("dot") && el.getAttribute("aria-hidden") !== "true" && !says(el)) {
      bad.push("a dot that neither says anything nor stays out of the way");
    }
    if (el.tagName === "button" && !ownText(el) && !el.getAttribute("aria-label")) {
      bad.push("a button nobody can name (" + (el.className || "no class") + ")");
    }
  }
};

// The sidebar: dots next to names, and the kill switch.
const AG = (name, extra) => Object.assign(
  { name, description: "what " + name + " does", risk: "low", target: "server:hcc-dev", status: "idle" }, extra);
const agents = [
  AG("ask", { status: "needs_you", waiting: 1, approvals: 1, runner: "local", job: "job-a",
    jobState: "awaiting_approval", lastEvent: "2026-12-02T00:09:00Z" }),
  AG("busy", { status: "running", runner: "local", job: "job-b", jobState: "running" }),
  AG("nightly", { status: "scheduled", nextRun: "2026-12-03T03:00:00Z" }),
  AG("gone-agent", { status: "unknown" }),
];
const api = async (method, path) => {
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents, errors: {} };
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => {} };
const mount = document.createElement("body");
const shell = mountShell(deps, mount);
await new Promise((r) => setTimeout(r, 0));
check(marksOf(mount));

// The All agents page: a dot, a badge and a word for every agent.
const root = document.createElement("div");
const view = agentsView(deps, { root });
await view.load();
check(marksOf(root));

if (bad.length) throw new Error("unexplained marks: " + bad.join("; "));
console.log("OK");
`

const shellBody = `
const { mountShell } = await import(new URL("__SHELL_JS__"));

// hasClass reads a class from either road: h() sets .className, while an
// icon built with createElementNS sets the class attribute. Both count.
const hasClass = (el, cls) => String(((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""))).split(/\s+/).includes(cls);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
// The agents fold is one sub-list under "Agents": every agent row lives in
// the .nav-sub, in order, and there are no group labels.
const subRows = (area) => {
  const sub = area.childNodes.find((c) => hasClass(c, "nav-sub"));
  return sub ? sub.childNodes.filter((c) => hasClass(c, "nav-agent")) : [];
};

let killed = 0;
let logouted = 0;
// The agents the sidebar is built from: one waiting for a decision, one
// running, one that went wrong, one on a schedule, one nobody could read,
// and ten quiet ones, so the Recent list has to stay short.
const AG = (name, extra) => Object.assign(
  { name, description: "what " + name + " does", risk: "low", target: "server:hcc-dev", status: "idle" }, extra);
const agents = [
  AG("ask", { status: "needs_you", waiting: 1, approvals: 1, runner: "local", job: "job-a",
    jobState: "awaiting_approval", lastEvent: "2026-12-02T00:09:00Z" }),
  AG("busy", { status: "running", runner: "local", job: "job-b", jobState: "running",
    lastEvent: "2026-12-02T00:08:00Z" }),
  AG("broken", { status: "failed", runner: "local", job: "job-c", jobState: "failed",
    finished: "2026-12-02T00:07:00Z" }),
  AG("nightly", { status: "scheduled", nextRun: "2026-12-03T03:00:00Z" }),
  AG("gone-agent", { status: "unknown" }),
  AG("boss", { runner: "local", job: "jb1", jobState: "succeeded",
    finished: "2026-12-02T00:06:00Z", agents: ["worker"] }),
  AG("worker", { runner: "local", job: "jw1", jobState: "succeeded",
    finished: "2026-12-02T00:06:30Z", supervisor: "boss" }),
];
for (let i = 0; i < 10; i++) {
  agents.push(AG("quiet " + i, { runner: "local", job: "jq" + i, jobState: "succeeded",
    finished: "2026-12-01T0" + i + ":00:00Z" }));
}
const api = async (method, path) => {
  if (path === "/api/version") return { version: "v0.1.6" };
  if (path === "/api/account") return { name: "HW" };
  if (path !== "/api/agents") throw new Error("unexpected call " + method + " " + path);
  return { agents, errors: {} };
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16), onKill: () => { killed++; }, onLogout: () => { logouted++; } };

const mount = document.createElement("body");
const shell = mountShell(deps, mount);
await new Promise((r) => setTimeout(r, 0));
// The foot's name and version arrive when the app is signed in - in the
// real app, startApp() calls startFoot(); the test plays that part here.
shell.startFoot();
await new Promise((r) => setTimeout(r, 0));

const sidebar = find(mount, ".sidebar");
if (!sidebar) throw new Error("there is no sidebar");
// The brand is the mark, the short name and the version on one line; the
// full name rides in the link's title, as the sign-in page says it too.
if (!hasText(sidebar, "hcc")) throw new Error("the brand is not the short name");
const brand = find(sidebar, ".brand");
if (!brand || brand.getAttribute("title") !== "Harness Control Center") {
  throw new Error("the brand does not carry the full name");
}
if (!walk(brand).some((c) => hasClass(c, "brand-mark"))) throw new Error("the brand has no mark");
// The badge wears the version the API answered with, on the same line.
const ver = find(sidebar, ".brand-ver");
if (!ver || ver.hidden === true || ver.textContent !== "v0.1.6") {
  throw new Error("the version badge is wrong: " + (ver && ver.textContent));
}
// The foot wears the owner's name, from the Control Center's own setting.
const accName = find(sidebar, ".account-name");
if (!accName || accName.textContent !== "HW") {
  throw new Error("the foot does not wear the owner's name: " + (accName && accName.textContent));
}
// The nav items are the destinations, each with an icon in front.
for (const label of ["Home", "Agents", "Schedules", "Runs", "Runners", "Harnesses", "Models", "MCP servers", "Network",
  "Secrets & variables", "Tools", "Dashboard"]) {
  if (!hasText(sidebar, label)) throw new Error("the sidebar has no " + label);
}
const navItems = walk(sidebar).filter((c) => hasClass(c, "nav-item") && !hasClass(c, "nav-agent")
  && !hasClass(c, "nav-all") && !hasClass(c, "nav-more"));
if (navItems.length !== 12) throw new Error("the sidebar has " + navItems.length + " nav items, want 12");
if (!navItems.every((a) => walk(a).some((c) => hasClass(c, "nav-ico")))) {
  throw new Error("a nav item has no icon");
}

// The kill switch lives on the top bar, never inside the sidebar or the menu.
const bar = find(mount, ".bar");
if (!bar) throw new Error("there is no top bar");
const stop = find(mount, "#stop-all");
if (!stop) throw new Error("the kill switch is missing");
if (walk(bar).indexOf(stop) < 0) throw new Error("the kill switch is not on the bar");
if (walk(sidebar).indexOf(stop) >= 0) throw new Error("the kill switch is inside the sidebar");
// It says what it does, in words as well as in an icon, so a newcomer does
// not have to guess at a red square.
const stopLabel = find(stop, ".stop-label");
if (!stopLabel || stopLabel.textContent !== "Stop all") {
  throw new Error("the kill switch does not say what it does: " + stop.textContent);
}
if (stop.getAttribute("aria-label") !== "Stop all") throw new Error("the kill switch has no accessible name");
if (!stop.getAttribute("title")) throw new Error("the kill switch has no explanation");
stop.click();
if (killed !== 1) throw new Error("the kill switch did not reach the kill action: " + killed);

// The menu button folds the sidebar on a narrow screen, and closes again.
const menu = find(bar, ".nav-menu");
if (!menu) throw new Error("the bar has no menu button");
if (menu.getAttribute("aria-expanded") !== "false") throw new Error("the menu starts open");
menu.click();
if (!(sidebar.className || "").includes("open")) throw new Error("opening the menu did not show the sidebar");
menu.click();
if ((sidebar.className || "").includes("open")) throw new Error("the menu button does not close");

// Pages render into the shell's main area, and the approvals banner and the
// notice stay above it.
if (!shell.view || shell.view.getAttribute("id") !== "view") throw new Error("pages have nowhere to render");
const bodyCol = find(mount, ".body");
if (bodyCol.childNodes.indexOf(shell.view) < bodyCol.childNodes.indexOf(find(mount, "#approvals"))) {
  throw new Error("the approvals banner is not above the page");
}

// The agents fold reads as one sub-list under "Agents": no group labels, the
// order kept (what waits, then what runs, then the rest), and short.
await shell.refreshAgents();
const area = find(sidebar, ".nav-fold-box");
if (walk(sidebar).some((c) => hasClass(c, "nav-sec"))) {
  throw new Error("the fold still carries group labels");
}
const sub = find(sidebar, ".nav-sub");
if (!sub) throw new Error("the agents are not a sub-list under Agents");
if (area.childNodes.length !== 1 || area.childNodes[0] !== sub) {
  throw new Error("the fold holds more than the one sub-list");
}
const rows = subRows(area);
const names = rows.map((r) => r.textContent);
if (!names[0].includes("ask") || !names[1].includes("busy")) {
  throw new Error("the order is not needs-you then running: " + names.join("/"));
}
// The badge says how much there is to do, not just that there is something.
const badge0 = walk(rows[0]).find((c) => hasClass(c, "nav-badge"));
if (!badge0 || badge0.textContent !== "1"
  || !String(badge0.getAttribute("title") || "").includes("1 approval")) {
  throw new Error("the badge does not say how much waits: " + names[0]);
}
if (rows[0].getAttribute("href") !== "#/agent/ask") {
  throw new Error("an agent row does not open its agent page: " + rows[0].getAttribute("href"));
}
// The sub-list stays short so the sidebar fits one screen: what waits and
// what runs, then the five most recently used. "All agents (N)" says the
// rest; there is no "+N more" line.
if (rows.length !== 7) throw new Error("the sub-list shows " + rows.length + " rows, want 7");
if (walk(sub).some((c) => hasClass(c, "nav-more"))) throw new Error("the fold still counts what it cut");

// The total is agents, not runs, and it opens the agents page.
if (find(sidebar, ".nav-count").textContent.trim() !== "(" + agents.length + ")") {
  throw new Error("All agents counts " + find(sidebar, ".nav-count").textContent);
}
if (find(sidebar, ".nav-all").getAttribute("href") !== "#/agents") {
  throw new Error("All agents does not open the agents page");
}

// A name is text, never markup.
const mount2 = document.createElement("body");
const shell2 = mountShell({ ...deps, api: async () => ({
  agents: [AG("<img src=x onerror=alert(1)>", { status: "running" })], errors: {},
}) }, mount2);
await shell2.refreshAgents();
const name = find(mount2, ".nav-name");
if (!name || name.tagName !== "span") throw new Error("an agent name is not plain text");
if (find(mount2, ".nav-name").childNodes.some((c) => c.tagName === "img")) {
  throw new Error("an agent name became an element");
}

// The dot colour is the agent's state: green runs, yellow waits for you,
// red ended badly, grey is idle. A good run is not a running one, so "done"
// wears grey - the old green read as "running" to everyone it met.
const mount9 = document.createElement("body");
const shell9 = mountShell({ ...deps, api: async () => ({
  agents: [
    AG("done", { runner: "local", jobState: "succeeded", finished: "2026-12-02T00:06:00Z" }),
    AG("never", { runner: "local" }),
    AG("lost", { status: "unknown" }),
    AG("bad", { status: "failed", runner: "local", jobState: "failed" }),
    AG("go", { status: "running", runner: "local", jobState: "running" }),
    AG("wait", { status: "needs_you", runner: "local", jobState: "awaiting_approval" }),
  ],
  errors: {},
}) }, mount9);
await shell9.refreshAgents();
const rowsOf = (el, out = []) => {
  for (const c of el.childNodes || []) {
    if (hasClass(c, "nav-agent")) out.push(c);
    rowsOf(c, out);
  }
  return out;
};
const dotOf = {};
for (const r of rowsOf(find(mount9, ".nav-fold-box"))) {
  dotOf[(r.childNodes[1] && r.childNodes[1].textContent) || r.textContent] = r.childNodes[0].className || "";
}
for (const [nm, want] of [["done", "n"], ["never", "n"], ["lost", "n"], ["bad", "r"], ["go", "g"], ["wait", "y"]]) {
  if (!(dotOf[nm] || "").split(" ").includes(want)) {
    throw new Error("the dot for " + nm + " is " + dotOf[nm] + ", want " + want);
  }
}

// A runner that stopped answering is named, and does not empty the fold.
const mount5 = document.createElement("body");
const shell5 = mountShell({ ...deps, api: async () => ({
  agents: [AG("busy", { status: "running", runner: "local", job: "job-b", jobState: "running" })],
  errors: { "hcc-dev": "ssh: connection refused" },
}) }, mount5);
await shell5.refreshAgents();
if (!hasText(find(mount5, ".nav-fold-box"), "hcc-dev")) {
  throw new Error("a runner that stopped answering is not named");
}
if (!find(find(mount5, ".nav-fold-box"), ".nav-agent")) throw new Error("one dead runner emptied the sidebar");

// An unreachable Control Center is a sentence, not an error wall, and a count
// from before the outage must not stay on screen.
const mount3 = document.createElement("body");
const shell3 = mountShell({ ...deps, api: async () => { throw new Error("unreachable"); } }, mount3);
await shell3.refreshAgents();
if (!hasText(find(mount3, ".nav-fold-box"), "could not read its agent library")) {
  throw new Error("an unreadable agent library is not explained");
}
// The fold is replaced by the sentence, so the old count is gone with it.
const count3 = find(mount3, ".nav-count");
if (count3 && count3.textContent !== "") {
  throw new Error("a count from before the outage is still shown");
}

// The page and the sidebar share one fetch, and never overlap themselves.
let heard = 0;
shell.subscribeAgents(() => { heard++; });
await shell.refreshAgents();
if (heard !== 1) throw new Error("a subscriber heard " + heard + " refreshes");
if (!shell.agentsNow() || shell.agentsNow().agents.length !== agents.length) {
  throw new Error("the last payload is not kept for the page");
}
let slow = 0;
const shell6 = mountShell({
  ...deps,
  // Only the agent refreshes count: the brand's version badge asks once at
  // mount and is not part of this.
  api: async (method, path) => {
    if (path === "/api/agents") slow++;
    await new Promise((r) => setTimeout(r, 0));
    return { agents, errors: {} };
  },
}, document.createElement("body"));
await Promise.all([shell6.refreshAgents(), shell6.refreshAgents(), shell6.refreshAgents()]);
if (slow !== 1) throw new Error("three refreshes at once made " + slow + " calls");

// A poke that arrives while a fetch is in flight is not dropped: the pass in
// flight may have started before the fact the poke carries (a run submitted
// between the request and its answer), so one more pass runs after it - the
// row after "Run now" must not wait for the next beat.
let poked = 0;
let gate = null;
const shell8 = mountShell({
  ...deps,
  api: async (method, path) => {
    if (path !== "/api/agents") return { agents: [], errors: {} };
    poked++;
    if (poked === 1) await new Promise((r) => { gate = r; });
    return { agents, errors: {} };
  },
}, document.createElement("body"));
const firstPass = shell8.refreshAgents();
const thePoke = shell8.refreshAgents(true);
gate();
await Promise.all([firstPass, thePoke]);
for (let i = 0; i < 20 && poked < 2; i++) await new Promise((r) => setTimeout(r, 25));
if (poked !== 2) throw new Error("a poke during a fetch made " + poked + " calls");

// A wall of agents that all wait shows every one of them: what waits is
// what a person came here to see, and nothing is cut behind a count.
const many = [];
for (let i = 0; i < 12; i++) many.push(AG("wait " + i, { status: "needs_you", approvals: 1 }));
const shell7 = mountShell({ ...deps, api: async () => ({ agents: many, errors: {} }) }, document.createElement("body"));
await shell7.refreshAgents();
const area7 = find(shell7.sidebar, ".nav-fold-box");
if (subRows(area7).length !== 12) {
  throw new Error("the fold hides waiting agents: " + subRows(area7).length + " rows, want 12");
}
if (walk(area7).some((c) => hasClass(c, "nav-more"))) throw new Error("the fold still counts what it cut");

// The lit item follows the route: an agent page belongs to Agents, a runner
// page to Runners.
shell.setActiveNav("agent");
let lit = walk(sidebar).filter((c) => hasClass(c, "nav-item") && hasClass(c, "active"));
if (lit.length !== 1 || !hasText(lit[0], "Agents")) {
  throw new Error("the lit item on an agent page is " + lit.map((c) => c.textContent).join("/"));
}
shell.setActiveNav("runner");
lit = walk(sidebar).filter((c) => hasClass(c, "nav-item") && hasClass(c, "active"));
if (lit.length !== 1 || !hasText(lit[0], "Runners")) {
  throw new Error("a runner page lit " + lit.map((c) => c.textContent).join("/"));
}

// Logout sits in the account menu and reaches onLogout; a paired phone
// (no onLogout) is offered no logout at all.
const accountBtn = find(sidebar, ".account");
if (!accountBtn) throw new Error("there is no account button");
accountBtn.click();
const logout = find(mount, "#logout");
if (!logout) throw new Error("no logout in the account menu");
logout.click();
if (!logouted) throw new Error("the button did not reach onLogout");
{
  const m2 = document.createElement("body");
  mountShell({ h, api, fmtTime: (s) => String(s), onKill: () => {} }, m2);
  if (walk(m2).some((c) => c.getAttribute && c.getAttribute("id") === "logout")) {
    throw new Error("a paired device was offered a logout");
  }
}

// The foot wears the signed-in face: the owner's name from the Control
// Center's own setting, the initials it reduces to, and the role under
// the name - "Owner" on the browser, "Paired device" on a phone.
{
  const foot = find(sidebar, ".account");
  if (!hasText(foot, "HW")) throw new Error("the foot does not wear the owner's name: " + foot.textContent);
  const av = find(foot, ".avatar");
  if (!av || av.textContent !== "HW") throw new Error("the avatar is not the name's initials: " + (av && av.textContent));
  if (!hasText(foot, "Owner")) throw new Error("the foot does not wear the role: " + foot.textContent);

  const m4 = document.createElement("body");
  mountShell({ ...deps, deviceName: "My Phone" }, m4);
  const foot4 = find(m4, ".account");
  if (!hasText(foot4, "My Phone")) throw new Error("a paired device does not show its own name");
  const av4 = find(foot4, ".avatar");
  if (av4.textContent !== "MP") throw new Error("the device avatar is " + av4.textContent);
  if (!hasText(foot4, "Paired device")) throw new Error("a paired device does not say so: " + foot4.textContent);
}
// With no name readable - an unreachable Control Center, or none set - the
// browser face is "You".
{
  const foot3 = find(mount3, ".account");
  if (!hasText(foot3, "You")) throw new Error("a Control Center without a name does not say You: " + foot3.textContent);
}
console.log("OK");
`

const agentsBody = `
const { agentsView } = await import(new URL("__AGENTS_JS__"));

const all = (el, cls) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (!c.childNodes) continue;
      if ((c.className || "").split(" ").includes(cls)) out.push(c);
      w(c);
    }
  })(el);
  return out;
};
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};

globalThis.location = { hash: "", assign: () => {} };

const AG = (name, extra) => Object.assign(
  { name, description: "what " + name + " does", risk: "low", target: "server:hcc-dev",
    status: "idle", model: "claude-x" }, extra);
const agents = [
  AG("ask", { status: "needs_you", waiting: 1, approvals: 1, runner: "local", job: "job-a",
    jobState: "awaiting_approval", lastEvent: "2026-12-02T00:09:00Z", model: "claude-opus-5-5",
    riskWhy: ["can connect to 1 named host", "can act with your credentials"] }),
  AG("busy", { status: "running", runner: "local", job: "job-b", jobState: "running" }),
  AG("broken", { status: "failed", runner: "old", job: "job-c", jobState: "failed",
    finished: "2026-12-01T22:00:00Z", risk: "high" }),
  AG("nightly", { status: "scheduled", nextRun: "2026-12-03T03:00:00Z" }),
  AG("gone-agent", { status: "unknown" }),
  AG("far", { status: "unknown", runner: "gone", runnerOffline: true }),
];
// Twenty-four more, so the table has a second page to turn.
for (let i = 0; i < 24; i++) {
  agents.push(AG("extra-" + i, { runner: "local", jobState: "succeeded",
    finished: "2026-12-02T10:0" + (i % 10) + ":00Z" }));
}
const api = async (method, path) => {
  if (path === "/api/agents") {
    return { agents, errors: { gone: "no route to host" },
      today: { costUSD: 0.41, tokens: 182000, known: true } };
  }
  if (path === "/api/jobs") {
    return { jobs: [
      { id: "j1", harness: "busy", runner: "local", state: "running", started: new Date().toISOString() },
      { id: "j2", harness: "ask", runner: "local", state: "succeeded", started: new Date().toISOString() },
      { id: "j3", harness: "broken", runner: "old", state: "failed", started: new Date().toISOString() },
    ] };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const deps = { h, api, fmtTime: (s) => String(s).slice(11, 16) };
const root = document.createElement("div");
const view = agentsView(deps, { root });
await view.load();

// The header and the one sentence under it.
if (!hasText(root, "Agents")) throw new Error("the page is not named");
if (!hasText(root, "Each agent runs in its own sandbox")) throw new Error("the sentence is missing");

// The four figures of the strip, with the mockup's labels.
for (const label of ["Running now", "Needs you", "Runs today", "Tokens today"]) {
  if (!hasText(root, label)) throw new Error("no figure for " + label);
}
if (!hasText(root, "182K")) throw new Error("the token figure is not there");

// The tabs, in the mockup's order and words.
const tabEls = all(root, "tab");
for (const t of ["All agents", "Running", "Needs you", "Scheduled"]) {
  if (!tabEls.some((x) => x.textContent === t)) throw new Error("no tab for " + t);
}

// The table: the mockup's columns, problems first.
const rows = () => all(root, "row");
const rowName = (r) => { const a = byTag(r, "a")[0]; return a && a.textContent; };
if (rows().length !== 25) throw new Error("the first page shows " + rows().length + " rows");
if (rowName(rows()[0]) !== "ask") throw new Error("the waiting agent is not first: " + rowName(rows()[0]));
if (rowName(rows()[1]) !== "broken") throw new Error("the failed agent is not second: " + rowName(rows()[1]));
const askRow = rows().find((r) => rowName(r) === "ask");
if (!all(askRow, "mono").some((m) => m.textContent === "claude-opus-5-5")) {
  throw new Error("the model column is missing: " + askRow.textContent);
}
// The risk tag wears its level in the class and the engine's reasons in
// the tooltip, so the word is never a bare coloured word (ADR-0028).
const riskEl = all(askRow, "risk")[0];
if (!riskEl || riskEl.className !== "risk low") {
  throw new Error("the risk tag does not wear its level: " + (riskEl && riskEl.className));
}
if (riskEl.getAttribute("title") !== "can connect to 1 named host; can act with your credentials") {
  throw new Error("the risk tag does not say why: " + riskEl.getAttribute("title"));
}
const pillEl = all(askRow, "pill")[0];
if (!pillEl || !pillEl.textContent.includes("needs you")) throw new Error("the last-run pill is missing");
if (!all(pillEl, "dot").length) throw new Error("the pill has no dot");

// A row is the thing you open.
globalThis.location.hash = "";
rows()[0].click();
if (globalThis.location.hash !== "#/agent/ask") {
  throw new Error("the row does not open the agent: " + globalThis.location.hash);
}

// The row's menu holds the real actions - start it again, change it,
// remove it - and not the opening of the page the row itself does.
const dots = all(askRow, "row-menu")[0];
if (!dots) throw new Error("the row has no menu");
dots.click();
const layer = document.body.querySelectorAll(".row-pop-layer")[0];
if (!layer) throw new Error("the menu did not open");
const items = [...layer.querySelectorAll(".row-menu-item")];
if (items.map((b) => b.textContent).join("|") !== "Run now|Edit|Delete") {
  throw new Error("the menu holds " + items.map((b) => b.textContent).join("|"));
}
const delItem = items.find((b) => b.textContent === "Delete");
if (!(delItem.className || "").includes("danger")) throw new Error("Delete is not marked dangerous");
if (!layer.querySelectorAll(".row-pop-div").length) throw new Error("there is no divider before Delete");
items.find((b) => b.textContent === "Edit").click();
if (globalThis.location.hash !== "#/agent/ask/settings") {
  throw new Error("Edit did not open the settings tab: " + globalThis.location.hash);
}

// The tabs filter, and the chosen one is the one lit. Picking a tab
// rebuilds the row, so look the tabs up again after the click.
const findTab = (label) => all(root, "tab").find((x) => x.textContent === label);
findTab("Running").click();
if (rows().length !== 1 || rowName(rows()[0]) !== "busy") {
  throw new Error("the Running tab left " + rows().map(rowName).join("/"));
}
if (!(findTab("Running").className || "").includes("active")) throw new Error("the chosen tab is not lit");
findTab("All agents").click();

// The search narrows, and the filters narrow.
const search = byTag(root, "input")[0];
search.value = "broken";
for (const fn of search.listeners.input || []) fn({});
if (rows().length !== 1 || rowName(rows()[0]) !== "broken") {
  throw new Error("the search left " + rows().map(rowName).join("/"));
}
search.value = "";
for (const fn of search.listeners.input || []) fn({});
// The filters are chips: open the list, pick the choice.
const pick = (chip, label) => {
  chip.click();
  const item = all(chip.parent, "pop-item").find((o) => o.textContent === label);
  if (!item) throw new Error("no option " + label + " in the list");
  item.click();
};
const runnerChip = all(root, "chip-value")[0];
pick(runnerChip, "old");
if (rows().length !== 1 || rowName(rows()[0]) !== "broken") {
  throw new Error("the runner filter left " + rows().map(rowName).join("/"));
}
pick(runnerChip, "all");

// The footer counts, and the next page shows the rest.
if (!hasText(root, "Showing 1–25 of 30")) throw new Error("the footer does not count the list");
const next = byTag(root, "button").find((b) => b.textContent === "›");
if (!next) throw new Error("there is no next page button");
next.click();
if (!hasText(root, "Showing 26–30 of 30")) throw new Error("the next page does not show the rest");
console.log("OK");
`

// TestModelsListSwitches checks the Models tab's switches and the
// slimmed dialog: every model the connection lists wears a "Show in
// model picker" switch that saves at once (the hide list goes out with
// the providers, no save bar) and says so in a short note; a refused
// save puts the switch back and shows the error; a hidden model the
// server no longer lists wears a quiet "no longer offered" row whose
// switch can clean it up; the dialog itself has no Models section any
// more, and saving a connection keeps its hide list as it is.
func TestModelsListSwitches(t *testing.T) {
	runViewTest(t, modelsBody, map[string]string{"MODELS_JS": "models.js"})
}

// TestModelsPageGroupsAndTabs checks the Models page as its mockup draws
// it: the head with its add button, the bordered strip of four stats, the
// three tabs, and the Models tab's table grouped under its connections -
// a group row per connection saying what it is, with the lock when it
// speaks plain http, the models under it with their price - the person's
// override, a provider's report, a free connection, or no price - their
// users and their status, a connection that does not answer wearing a
// quiet row of its own, and the foot counting the models. The price cell
// opens the editor the person's own price is set and cleared with, and the
// dialog wears the free switch. The Connections tab wears the connection
// rows; there is no Prices tab any more (ADR-0030).
func TestModelsPageGroupsAndTabs(t *testing.T) {
	runViewTest(t, modelsPageBody, map[string]string{"MODELS_JS": "models.js"})
}

const modelsPageBody = `
const { modelsView } = await import(new URL("__MODELS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
// The stub's h() wears a class as the className property, not an
// attribute, so the tests read it there.
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
let putBody = null;

const PROVIDERS = [
  // mlx-server hides one model it still lists and one the server no
  // longer lists at all; the table wears a switch for both.
  { name: "mlx-server", type: "litellm", url: "http://mac.home:11234", local: true, private: true, usedBy: [],
    hiddenModels: ["mlx-community/gemma-4-12b-it-4bit", "gone-model"] },
  // litellm-claude carries the person's own price on one model; omlx is
  // marked free, so its models cost nothing.
  { name: "litellm-claude", type: "litellm", url: "https://litellm.internal", local: false, private: true, usedBy: [],
    prices: { "claude-sonnet-5-5": { input: 3, output: 15 } } },
  { name: "omlx", type: "omlx", url: "http://mac.home:4000", local: true, private: false, disabled: true, usedBy: [], free: true },
  { name: "dead-end", type: "other", url: "https://dead.invalid", local: false, private: false, usedBy: [] },
];
// The manage view: everything each connection lists, in the server's
// order (sorted by id), with the capabilities hint where the server
// gives one and the price it reports where it reports one.
const MODELS = {
  "mlx-server": [
    { id: "Runpod/FLUX.2-klein-4B-mflux-4bit", kind: "image" },
    { id: "ddalcu/Qwen4-35B-A3B-MLX-Serve-8bit" },
    { id: "mlx-community/gemma-4-12b-it-4bit" },
  ],
  "litellm-claude": [
    { id: "claude-opus-5-5", price: { input: 5, output: 25 }, priceSource: "litellm" },
    { id: "claude-sonnet-5-5" },
  ],
  "omlx": [{ id: "qwen3:8b" }],
};
let failed = [];
const calls = [];
const api = async (method, path, body) => {
  calls.push(method + " " + path);
  if (path === "/api/providers" && method === "GET") return { providers: PROVIDERS.map((p) => ({ ...p })) };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/harnesses") return [
    { name: "daily-report", model: "ddalcu/Qwen4-35B-A3B-MLX-Serve-8bit" },
    { name: "write-me-poem", model: "claude-opus-5-5" },
    { name: "tree-version", model: "claude-opus-5-5" },
  ];
  if (path === "/api/agents") return { today: { costUSD: 0.41, tokens: 1200, known: true } };
  if (path === "/api/providers" && method === "PUT") {
    putBody = body;
    for (const p of body.providers) {
      const held = PROVIDERS.find((x) => x.name === p.name);
      if (held) {
        held.disabled = Boolean(p.disabled);
        held.hiddenModels = p.hiddenModels;
        held.prices = p.prices;
        held.free = p.free;
      }
    }
    return { providers: PROVIDERS.map((p) => ({ ...p })) };
  }
  if (method === "POST" && path === "/api/providers/dead-end/models?view=manage") throw new Error("connection refused");
  const m = /^\/api\/providers\/([^/]+)\/models\?view=manage$/.exec(path);
  if (method === "POST" && m) return { models: (MODELS[m[1]] || []).map((x) => ({ ...x })) };
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__kids = flat;
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { failed.push(err); },
  badge: (t) => h("span", { class: "badge" }, String(t)),
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await modelsView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");

// The head: the title, the lead, and the add button at its right. The
// head is the first block of the page's own column.
const head = root.childNodes[0];
const h1 = byTag(head, "h1")[0];
if (!h1 || h1.textContent !== "Models") throw new Error("the head is not titled Models");
if (!hasText(head, "The language models your agents may think with")) throw new Error("the head has no lead");
if (!byTag(head, "button").some((b) => b.textContent === "+ Add connection")) throw new Error("the head has no add button");

// The stats: connections on and off, models offered (the listed ones
// minus the hidden ones) and used, the unencrypted ones in the warn
// colour, and today's spend.
const stats = root.childNodes[1];
const vals = byTag(stats, "b").map((b) => b.textContent);
// The Models figure counts what the connections that are on list, hidden
// ones included - a switched-off connection is never asked, so nothing of
// its is counted; the sub says how many of them the pickers carry.
if (vals.join("/") !== "4/5/2/$0.41") throw new Error("the stats read " + vals.join("/"));
if (cls(byTag(stats, "b")[2]) !== "warn") throw new Error("the unencrypted stat does not warn");
for (const sub of ["3 on, 1 switched off", "4 in the picker · used by 3 agents", "http in your own network", "on models with a price"]) {
  if (!hasText(stats, sub)) throw new Error("the stats miss " + sub);
}

// The tabs, with Models the one picked. There is no Prices tab: the
// prices are a column of the model rows (ADR-0030).
const tabBar = root.childNodes[2];
const tabBtns = byTag(tabBar, "button").map((b) => b.textContent);
if (tabBtns.join("/") !== "Models/Connections") throw new Error("the tabs read " + tabBtns.join("/"));
if (!cls(byTag(tabBar, "button")[0]).includes("active")) throw new Error("Models is not the picked tab");
const modelsPanel = root.childNodes[3];
const connPanel = root.childNodes[4];

// The Models tab: a group row per connection, the models under it, the
// unanswered connection wearing a quiet row of its own, and the foot
// counting the models.
if (!byTag(modelsPanel, "input").some((i) => i.getAttribute("placeholder") === "Search models…")) {
  throw new Error("the table has no search box");
}
const trs = byTag(modelsPanel, "tr");
const grp = trs.filter((t) => cls(t).includes("grp-row"));
if (grp.length !== 4) throw new Error("there are " + grp.length + " group rows, not 4");
if (!hasText(grp[0], "mlx-server") || !hasText(grp[0], "LiteLLM · http://mac.home:11234 · your network")) {
  throw new Error("the first group row does not say what it is");
}
// The address wears its own piece with the whole address in its title: at
// narrow widths it is the piece that gives way (it ellipsizes), so the
// chip and the group's reload and dots never collide with it.
const urlPiece = byTag(grp[0], "small").filter((s) => cls(s).includes("grp-url"))[0];
if (!urlPiece || urlPiece.getAttribute("title") !== "http://mac.home:11234") {
  throw new Error("the group address wears no whole title: " + (urlPiece ? String(urlPiece.getAttribute("title")) : "missing"));
}
if (!byTag(grp[0], "span").some((s) => s.textContent === "unencrypted")) throw new Error("the http connection has no lock");
if (byTag(grp[1], "span").some((s) => s.textContent === "unencrypted")) throw new Error("the https connection wears a lock");
// The green mirror: an https group wears an "encrypted" chip in the ok
// tone, the http one the amber "unencrypted".
if (!byTag(grp[1], "span").some((s) => s.textContent === "encrypted" && cls(s).includes("ok"))) throw new Error("the https connection wears no encrypted chip");
if (!byTag(grp[0], "span").some((s) => s.textContent === "unencrypted" && cls(s).includes("warn"))) throw new Error("the http connection's lock is not in the warn tone");
// The folded row counts the offered models only: mlx-server lists three
// and hides a leftover it no longer offers, so the row says three.
byTag(grp[0], "button").filter((b) => cls(b).includes("grp-toggle"))[0].click();
await settle();
const grp0f = byTag(modelsPanel, "tr").filter((t) => cls(t).includes("grp-row"))[0];
if (!hasText(grp0f, "· 3 models")) throw new Error("the folded row counts wrong: " + grp0f.textContent);
byTag(grp0f, "button").filter((b) => cls(b).includes("grp-toggle"))[0].click();
await settle();
if (!hasText(grp[2], "switched off")) throw new Error("the switched-off group does not say so");
// The switched-off connection is never asked for its models: the page
// wears one muted line in its place, not a red pill and an error the
// server, being off, cannot answer.
if (calls.some((c) => c.includes("/api/providers/omlx/models"))) {
  throw new Error("a switched-off connection was asked for its models");
}
const rows = trs.filter((t) => cls(t).includes("row") && !cls(t).includes("grp-row"));
if (rows.length !== 8) throw new Error("there are " + rows.length + " model rows, not 8");
if (rows.filter((t) => cls(t).includes("dim")).length !== 1) throw new Error("the switched-off connection's row is not dimmed");
if (!hasText(rows[6], "switched off — not asked for its models")) {
  throw new Error("the switched-off connection wears no muted line: " + rows[6].textContent);
}
if (!hasText(rows[7], "The connection did not answer: connection refused")) throw new Error("the unanswered row says nothing");
// The price column, first hit wins: the provider's report, the person's
// override, a free connection, and no price at all.
if (!hasText(modelsPanel, "$5.00 / $25 · from LiteLLM")) throw new Error("the reported price is not worn");
if (!hasText(modelsPanel, "$3.00 / $15 · set by you")) throw new Error("the person's price is not worn");
if (!hasText(modelsPanel, "no price · token budget only")) throw new Error("the unpriced model has no word");
if (!hasText(modelsPanel, "2 agents") || !hasText(modelsPanel, "1 agent")) throw new Error("the used-by column does not count");
if (!hasText(modelsPanel, "answering") || !hasText(modelsPanel, "not answering")) throw new Error("the status column does not say");
if (!hasText(modelsPanel, "Showing 1–8 of 8")) throw new Error("the foot does not count the models");

// The blank-row regression: every model row names its model - the cell
// is never empty, whatever the server answered.
for (const t of rows) {
  if (hasText(t, "The connection did not answer")) continue;
  const cell = byTag(t, "td")[0];
  if (!(cell.textContent || "").trim()) throw new Error("a model row wears no name: " + t.textContent);
}

// The "In picker" column: a switch on every model row, none
// on the unanswered one; the hidden model's switch is off; the gone
// model wears a quiet "no longer offered" row with its switch (off, so
// it can be cleaned up); the server's word rides beside the name as a
// quiet chip; a switched-off connection's switch is disabled.
const ths = byTag(modelsPanel, "th").map((t) => (t.textContent || ""));
if (!ths.includes("In picker")) throw new Error("the table has no in-picker column");
// The chip, the price sentence and the count wear one line each at 1280:
// their columns carry the width classes (style.css .col-conn/.col-price/
// .col-count) on head and cell alike, the connection cell wears the
// nowrap .prov chip, and the count rides on a .nowrap span (the cell
// rule wears break-word, and .col-used belongs to the Credentials page).
const thEls = byTag(modelsPanel, "th");
const thWith = (label, want) => {
  const t = thEls.find((x) => (x.textContent || "") === label);
  if (!t) throw new Error("the table has no " + label + " column");
  if (!cls(t).split(" ").includes(want)) throw new Error("the " + label + " head wears no " + want);
};
thWith("Connection", "col-conn");
thWith("Price per 1M tokens (in / out)", "col-price");
thWith("Used by", "col-count");
const cells0 = byTag(rows[0], "td");
for (const [i, want] of [[1, "col-conn"], [2, "col-price"], [3, "col-count"]]) {
  if (!cls(cells0[i]).split(" ").includes(want)) throw new Error("cell " + i + " wears no " + want);
}
if (!byTag(cells0[1], "span").some((s) => cls(s).split(" ").includes("prov"))) {
  throw new Error("the connection cell wears no chip");
}
if (!byTag(cells0[3], "span").some((s) => cls(s).split(" ").includes("nowrap"))) {
  throw new Error("the used-by count wears no nowrap span");
}
// The model name may wrap only after its "/": the name wears nowrap
// parts around a <wbr> and the whole name in its title. The chip wears
// the full name in its title and an inner span the column ellipsizes.
// The status column wears its width class.
const nameB = byTag(rows[0], "b").find((x) => cls(x).split(" ").includes("model-name"));
if (!nameB) throw new Error("the model name wears no model-name");
if (nameB.getAttribute("title") !== "Runpod/FLUX.2-klein-4B-mflux-4bit") throw new Error("the model name wears no title");
const nparts = byTag(nameB, "span").filter((s) => cls(s).split(" ").includes("np"));
if (nparts.length !== 2 || nparts[0].textContent !== "Runpod/" || nparts[1].textContent !== "FLUX.2-klein-4B-mflux-4bit") {
  throw new Error("the model name is not split at its slash: " + nameB.textContent);
}
if (byTag(nameB, "wbr").length !== 1) throw new Error("the model name has no break after its slash");
const prov0 = byTag(cells0[1], "span").find((s) => cls(s).split(" ").includes("prov"));
if (prov0.getAttribute("title") !== "mlx-server") throw new Error("the chip wears no title");
if (!byTag(prov0, "span").some((s) => cls(s).split(" ").includes("prov-name"))) throw new Error("the chip has no name span");
thWith("Status", "col-state");
const switches = byTag(modelsPanel, "input").filter((i) => cls(i) === "switch");
if (switches.length !== 7) throw new Error("there are " + switches.length + " switches, not 7");
if (byTag(rows[7], "input").length !== 0) throw new Error("the unanswered row wears a switch");
const rowSwitch = (t) => byTag(t, "input").filter((i) => cls(i) === "switch")[0];
const gemmaRow = rows.find((t) => hasText(t, "gemma-4-12b"));
if (!gemmaRow) throw new Error("the hidden model has no row");
if (rowSwitch(gemmaRow).checked !== false) throw new Error("the hidden model's switch is on");
const goneRow = rows.find((t) => hasText(t, "gone-model"));
if (!goneRow) throw new Error("the gone model has no row");
if (!hasText(goneRow, "no longer offered")) throw new Error("the gone row does not say so");
if (!byTag(goneRow, "span").some((s) => cls(s).split(" ").includes("muted") && s.textContent === "gone-model")) {
  throw new Error("the gone row's name is not quiet");
}
if (rowSwitch(goneRow).checked !== false) throw new Error("the gone model's switch is on");
// A model that is no longer offered has no price and no users to speak
// of: both cells are dashes.
const goneCells = byTag(goneRow, "td");
if (goneCells[2].textContent.trim() !== "—" || goneCells[3].textContent.trim() !== "—") {
  throw new Error("the gone row's price and users are not dashes: " + goneCells[2].textContent + " / " + goneCells[3].textContent);
}
if (!byTag(rows[0], "span").some((s) => cls(s).includes("kind-chip") && s.textContent === "image")) {
  throw new Error("the image model wears no chip");
}
if (rowSwitch(rows[6]).getAttribute("disabled") === null) throw new Error("the switched-off connection's switch is not disabled");

// The Connections tab wears the connection rows with their switches.
byTag(tabBar, "button").find((b) => b.textContent === "Connections").click();
if (modelsPanel.hidden !== true || connPanel.hidden !== false) throw new Error("the Connections tab did not open");
if (!hasText(connPanel, "Edit")) throw new Error("the Connections tab has no Edit buttons");
if (!byTag(connPanel, "input").some((i) => cls(i) === "switch")) throw new Error("the connection rows have no switch");
// The encryption badges, by their exact words: "encrypted" sits inside
// "unencrypted", so a substring check would prove nothing.
const badges = byTag(connPanel, "span").filter((s) => cls(s).split(" ").includes("badge")).map((s) => s.textContent);
if (!badges.includes("encrypted") || !badges.includes("unencrypted")) throw new Error("the connection rows miss the encryption badges: " + badges.join(","));

// The price cell opens the editor: the person's own price, with Save and
// Clear. A number outside the bound is refused and the cell is left alone;
// a saved price is worn by the cell and stored on the connection; Clear
// gives it back to the other sources.
const cellOf = (row) => byTag(row, "span").find((s) => cls(s).split(" ").includes("price-cell"));
// The rows are re-found each time: a save repaints the table, and the old
// rows are detached husks.
const rowsNow = () => byTag(modelsPanel, "tr").filter((t) => cls(t).includes("row") && !cls(t).includes("grp-row"));
const rowOf = (id) => rowsNow().find((t) => hasText(t, id));
const sonnetRow = rowOf("claude-sonnet-5-5");
const sonnetCell = cellOf(sonnetRow);
sonnetCell.click();
const popOf = (cell) => byTag(cell, "span").find((s) => cls(s).split(" ").includes("price-pop"));
const pricePop = popOf(sonnetCell);
if (!pricePop) throw new Error("the price cell does not open its editor");
const labs = byTag(pricePop, "label").map((l) => l.textContent);
if (!labs.includes("In") || !labs.includes("Out")) throw new Error("the editor's boxes are not labelled: " + labs.join(","));
const inBox = byTag(sonnetCell, "input").filter((i) => cls(i).split(" ").includes("price-in"))[0];
const outBox = byTag(pricePop, "input").filter((i) => cls(i).split(" ").includes("price-out"))[0];
if (inBox.value !== "3" || outBox.value !== "15") throw new Error("the editor does not wear the price: " + inBox.value + " / " + outBox.value);
inBox.value = "-1";
byTag(pricePop, "button").find((b) => b.textContent === "Save").click();
if (failed.length !== 1) throw new Error("a negative price was not refused");
if (popOf(sonnetCell) !== pricePop) throw new Error("a refused save closed the editor");
inBox.value = "4";
outBox.value = "20";
byTag(pricePop, "button").find((b) => b.textContent === "Save").click();
await settle();
await settle();
const saved = putBody && putBody.providers.find((p) => p.name === "litellm-claude");
if (!saved || !saved.prices || !saved.prices["claude-sonnet-5-5"] ||
    saved.prices["claude-sonnet-5-5"].input !== 4 || saved.prices["claude-sonnet-5-5"].output !== 20) {
  throw new Error("the saved price is not in the PUT: " + JSON.stringify(putBody));
}
const cell2 = cellOf(rowOf("claude-sonnet-5-5"));
if (!hasText(cell2, "$4.00 / $20 · set by you")) throw new Error("the saved price is not worn: " + cell2.textContent);
cell2.click();
const pop2 = popOf(cell2);
if (!pop2) throw new Error("the saved price's cell does not open its editor");
if (!byTag(pop2, "button").some((b) => b.textContent === "Clear")) throw new Error("the editor has no Clear for a price of yours");
byTag(pop2, "button").find((b) => b.textContent === "Clear").click();
await settle();
await settle();
const cell3 = cellOf(rowOf("claude-sonnet-5-5"));
if (!hasText(cell3, "no price · token budget only")) throw new Error("Clear did not give the price back: " + cell3.textContent);
// The reported price's editor wears no Clear: there is no override to clear.
const opusCell = cellOf(rowOf("claude-opus-5-5"));
opusCell.click();
if (byTag(popOf(opusCell), "button").some((b) => b.textContent === "Clear")) throw new Error("a reported price wears a Clear");
// Cancel, Escape and a click outside all close the editor, and the cell
// wears its words again: the card is placed over the rows, never in them.
const opusPop = popOf(opusCell);
if (!byTag(opusPop, "button").some((b) => b.textContent === "Cancel")) throw new Error("the editor has no Cancel");
byTag(opusPop, "button").find((b) => b.textContent === "Cancel").click();
if (popOf(opusCell)) throw new Error("Cancel did not close the editor");
opusCell.click();
fireKey("Escape");
if (popOf(opusCell)) throw new Error("Escape did not close the editor");
opusCell.click();
for (const fn of document.listeners.click || []) fn({ target: document.body });
if (popOf(opusCell)) throw new Error("a click outside did not close the editor");

// A switch on the Connections tab saves and repaints: the connection
// comes on, its models answer again, and the stats follow. While the free
// mark stands, its model wears "free".
byTag(tabBar, "button").find((b) => b.textContent === "Connections").click();
const sw = byTag(connPanel, "input").filter((i) => cls(i) === "switch")[2];
sw.checked = true;
sw.fire("change");
await settle();
await settle();
await settle();
if (!putBody) throw new Error("the switch did not save");
if (!hasText(stats, "4 on")) throw new Error("the stats did not follow the switch");
byTag(tabBar, "button").find((b) => b.textContent === "Models").click();
if (hasText(modelsPanel, "switched off")) throw new Error("the switched-on connection still says off");
const lit = byTag(modelsPanel, "tr").filter((t) => cls(t).includes("row") && !cls(t).includes("grp-row"));
if (lit.filter((t) => cls(t).includes("dim")).length !== 0) throw new Error("the switched-on rows are still dimmed");
if (!hasText(modelsPanel, "free")) throw new Error("the free connection's model does not say free");

// The dialog wears the free switch, and the connection's free mark
// round-trips through it: switched off, the connection's models wear no
// price any more.
byTag(tabBar, "button").find((b) => b.textContent === "Connections").click();
const editBtns = byTag(connPanel, "button").filter((b) => b.textContent === "Edit");
editBtns[2].click();
const freeLabel = byTag(dialog, "label").find((l) => hasText(l, "Free - runs on my own hardware"));
if (!freeLabel) throw new Error("the dialog has no free switch");
const freeBox = byTag(freeLabel, "input")[0];
if (freeBox.checked !== true) throw new Error("the free connection's switch is off");
freeBox.checked = false;
byTag(dialog, "form")[0].fire("submit", { preventDefault() {} });
await settle();
await settle();
byTag(tabBar, "button").find((b) => b.textContent === "Models").click();
const qwenCell = cellOf(rowOf("qwen3:8b"));
if (!hasText(qwenCell, "no price · token budget only")) throw new Error("the freed connection's model still says free: " + qwenCell.textContent);

// Back on Models, the menu lives on the connection's group row: the rows
// below it are models, and a menu on one of them would read as acting on
// that model alone - while every action the menu offers reaches the whole
// connection and the models under it.
byTag(tabBar, "button").find((b) => b.textContent === "Models").click();
const groups = byTag(modelsPanel, "tr").filter((t) => (t.className || "").split(" ").includes("grp-row"));
if (groups.length !== 4) throw new Error("there are " + groups.length + " group rows, not 4");
const dots = groups.map((g) => byTag(g, "button").filter((b) => (b.className || "").split(" ").includes("row-menu"))[0]);
if (dots.some((d) => !d)) throw new Error("a group row wears no menu");
// The model rows wear none.
const modelRows = byTag(modelsPanel, "tr").filter((t) => (t.className || "").split(" ").includes("row"));
if (modelRows.some((t) => byTag(t, "button").some((b) => (b.className || "").split(" ").includes("row-menu")))) {
  throw new Error("a model row wears the menu");
}
dots[0].click();
let pop = document.body.querySelectorAll(".row-pop-layer")[0];
if (!pop) throw new Error("the row menu did not open");
let labels = [...pop.querySelectorAll(".row-menu-item")].map((b) => b.textContent);
if (labels.join("|") !== "Edit connection|Reload models|Switch off connection|Remove connection") {
  throw new Error("the menu is wrong: " + labels.join("|"));
}
if (!pop.querySelectorAll(".row-pop-div").length) throw new Error("Remove connection sits above the divider");
if (!pop.querySelectorAll(".row-menu-item")[3].classList.contains("danger")) throw new Error("Remove connection is not destructive");
// The switch acts: it saves, the page repaints and the word flips to the
// other one.
pop.querySelectorAll(".row-menu-item")[2].click();
await settle();
const groups2 = byTag(modelsPanel, "tr").filter((t) => (t.className || "").split(" ").includes("grp-row"));
const dots2 = groups2.map((g) => byTag(g, "button").filter((b) => (b.className || "").split(" ").includes("row-menu"))[0]);
dots2[0].click();
pop = document.body.querySelectorAll(".row-pop-layer")[0];
labels = [...pop.querySelectorAll(".row-menu-item")].map((b) => b.textContent);
if (labels[2] !== "Switch on connection") throw new Error("the switch did not flip: " + labels[2]);
// Edit opens the connection's dialog.
pop.querySelectorAll(".row-menu-item")[0].click();
if (!dialog.open || !hasText(dialog, "Edit connection")) throw new Error("Edit connection did not open the dialog");
// The dialog is slim: the Models section is gone - the list and its
// switches live in the tab, and nothing in the dialog fetches models.
if (hasText(dialog, "Show models")) throw new Error("the dialog still has the Show models button");
if (byTag(dialog, "h3").some((x) => (x.textContent || "") === "Models")) throw new Error("the dialog still has a Models heading");
// The declaration wears its label and its plain help, and sits by the URL
// it describes, not under "Advanced": a newcomer typing an http address
// meets it where the clear text is (ADR-0028).
if (!hasText(dialog, "Runs in my own network")) throw new Error("the declaration lost its label");
if (!hasText(dialog, "Only changes how the risk is rated. The agent can still reach only the hosts you allowed.")) throw new Error("the declaration lost its help text");
const localBox = byTag(dialog, "input").filter((i) => i.type === "checkbox" && !cls(i))[0];
if (!localBox) throw new Error("the dialog has no declaration checkbox");
if (byTag(dialog, "details").some((d) => d.contains(localBox))) throw new Error("the declaration is buried under Advanced");
// The hint asks the question only while the answer is missing: an http
// URL and the box unticked. It appears and disappears with either.
const hint = byTag(dialog, "p").filter((p) => hasText(p, "Is this machine in your own network"))[0];
if (!hint) throw new Error("the dialog has no own-network hint");
const fire = (el, k) => { for (const fn of (el.listeners || {})[k] || []) fn({ preventDefault() {}, stopPropagation() {} }); };
const urlBox = byTag(dialog, "input").filter((i) => i.type === "url")[0];
if (!hint.hidden) throw new Error("the hint shows while the box is ticked");
localBox.checked = false; fire(localBox, "change");
if (hint.hidden) throw new Error("the hint does not show for http with the box unticked");
urlBox.value = "https://mac.home:11234"; fire(urlBox, "input");
if (!hint.hidden) throw new Error("the hint shows over https");
urlBox.value = "http://mac.home:11234"; fire(urlBox, "input");
if (hint.hidden) throw new Error("the hint does not show again for http");
localBox.checked = true; fire(localBox, "change");
if (!hint.hidden) throw new Error("the hint shows while the box is ticked");
console.log("OK");
`

// TestWebMCPServersList checks the MCP servers list as the system's lists
// wear it: the head with its add button, the figures strip (how many, how
// many tested, how many need attention in red, how many rate medium or
// higher), the table of servers with their kind, where they run, the risk
// chip (or the plugin's neutral pill and quiet link), the tool count or
// "not tested", the used-by count as a quiet link or "none", the search
// that finds a server by the tools a probe learned about it, the Kind and
// Runner filters, the row that opens the server, the row menu (Edit, Test
// - never for an SSE server - and Remove, which names the agents it would
// turn invalid), and the two ways the list can fail to load: an empty
// catalogue and one the server cannot read.
func TestWebMCPServersList(t *testing.T) {
	runViewTest(t, mcpServersListBody, map[string]string{"MCP_JS": "mcp-servers.js"})
}

const mcpServersListBody = `
const { mcpServersView } = await import(new URL("__MCP_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

const SERVERS = [
  {
    name: "github", url: "https://api.github.com/mcp", type: "http",
    risk: "low", riskWhy: ["a remote server: what it offers, the server decides"],
    usedBy: ["daily-report"],
    toolsCache: {
      runner: "mac", at: "2026-12-17T09:00:00Z", version: "1.2.0",
      tools: [{ name: "create_issue", description: "Open an issue" }, { name: "search_code", description: "Search the code" }],
    },
  },
  { name: "sentry", url: "https://sentry.example/sse", type: "sse", risk: "low", riskWhy: ["SSE cannot be filtered"], usedBy: [],
    testFailed: { at: "2026-12-18T08:00:00Z", message: "the server did not answer initialize" } },
  { name: "gh-package", command: "npx", args: ["@modelcontextprotocol/server-github@2025.4.8"], risk: "low", riskWhy: ["pinned package"], usedBy: [] },
  { name: "local-tool", command: "node", args: ["server.js"], risk: "safe", riskWhy: [], usedBy: [] },
  { name: "gh-plugin", plugin: "gh-plugin", risk: "safe", riskWhy: [], usedBy: [] },
];
const RUNNERS = [
  { name: "mac", plugins: [{ name: "gh-plugin", type: "mcp-server", version: "1.2.3" }] },
  { name: "server", plugins: [] },
];
let mode = "ok";
const said = [];
const removed = [];
const tested = [];
const api = async (method, path, body) => {
  if (path === "/api/mcp-servers" && method === "GET") {
    if (mode === "broken") throw new Error("the MCP server catalogue /etc/hcc/mcp-servers.yaml cannot be read: yaml: line 3: unknown key");
    if (mode === "empty") return { servers: [] };
    return { servers: SERVERS.map((s) => ({ ...s })) };
  }
  if (path === "/api/runners" && method === "GET") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/credentials" && method === "GET") return { credentials: [] };
  if (method === "DELETE" && /^\/api\/mcp-servers\/[^/]+\?force=1$/.test(path)) {
    removed.push(decodeURIComponent(path.split("/")[3].split("?")[0]));
    return {};
  }
  if (method === "POST" && /\/api\/mcp-servers\/[^/]+\/test/.test(path)) {
    tested.push(path);
    return { server: { ...SERVERS[0] } };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: (m) => said.push(m),
  fail: (err) => { throw err; },
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await mcpServersView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");

// The head: the title, the lead, and the add button.
const head = root.childNodes[0];
const h1 = byTag(head, "h1")[0];
if (!h1 || h1.textContent !== "MCP servers") throw new Error("the head is not titled MCP servers");
if (!hasText(head, "Tools your agents can use through MCP")) throw new Error("the head has no lead");
const addBtn = byTag(head, "button").find((b) => b.textContent === "+ Add MCP server");
if (!addBtn) throw new Error("the head has no add button");

// The figures strip: how many servers there are and how many agents use
// them, how many a probe answered for, how many need attention (the
// failed test, in red), and how many rate medium or higher.
const strip = byTag(root, "div").find((d) => cls(d).includes("stats"));
if (!strip) throw new Error("the list has no figures strip");
const figs = byTag(strip, "b").map((b) => b.textContent);
if (figs.join("/") !== "5/1 of 5/1/0") throw new Error("the figures read " + figs.join("/"));
if (!cls(byTag(strip, "b")[2]).includes("bad")) throw new Error("the failed test does not wear red");
if (!hasText(strip, "1 used by agents") || !hasText(strip, "4 never tested") || !hasText(strip, "last test failed")) {
  throw new Error("the figures lack their sub-lines");
}

// The table: the columns, the five servers, and what each cell says.
const table = byTag(root, "table")[0];
const ths = byTag(table, "th").map((t) => t.textContent.replace(/[⇅▲▼]/g, "").trim());
if (ths.join("/") !== "Name/Kind/Where it runs/Risk/Tools/Used by/") throw new Error("the columns read " + ths.join("/"));
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("navrow"));
if (rows().length !== 5) throw new Error("there are " + rows().length + " rows, not 5");
const rowOf = (name) => rows().find((t) => hasText(t, name));
const cells = (tr) => byTag(tr, "td");

const gh = rowOf("github");
const gtc = cells(gh);
if (!hasText(gtc[1], "Remote")) throw new Error("github is not Remote");
if (!hasText(gtc[2], "api.github.com")) throw new Error("github's host is not shown");
const riskSpan = byTag(gtc[3], "span").find((s) => cls(s).includes("risk"));
if (!riskSpan || !cls(riskSpan).includes("low")) throw new Error("github's risk chip is missing");
if (!(riskSpan.getAttribute("title") || "").includes("a remote server")) throw new Error("the risk chip does not carry its reasons");
if (gtc[4].textContent !== "2") throw new Error("github's tool count reads " + gtc[4].textContent);
if (gtc[5].textContent !== "1 agent") throw new Error("github's used-by reads " + gtc[5].textContent);
const usedLink = byTag(gtc[5], "a")[0];
if (!usedLink || !cls(usedLink).includes("quiet-link") || usedLink.getAttribute("href") !== "#/mcp-server/github/used") {
  throw new Error("github's used-by count is not a quiet link to the tab");
}

const plc = cells(rowOf("gh-plugin"));
if (!hasText(plc[1], "Plugin")) throw new Error("gh-plugin is not Plugin");
if (!byTag(plc[3], "span").some((s) => cls(s).includes("pill") && s.textContent === "plugin")) {
  throw new Error("the plugin server does not wear the neutral pill");
}
const plugLink = byTag(plc[3], "a").find((a) => cls(a).includes("link-button"));
if (!plugLink || plugLink.textContent !== "as plugin gh-plugin" || plugLink.getAttribute("href") !== "#/runner/mac") {
  throw new Error("the plugin server does not name its plugin and link the runner");
}
if (byTag(plc[3], "span").some((s) => cls(s).includes("risk"))) throw new Error("the plugin server wears a bare risk chip");
if (!hasText(cells(rowOf("local-tool"))[2], "its own sandbox")) throw new Error("the local server does not say where it runs");
const sentryTools = cells(rowOf("sentry"))[4];
if (sentryTools.textContent.trim() !== "test failed") throw new Error("the failed server does not say so: " + sentryTools.textContent);
const failSpan = byTag(sentryTools, "span")[0];
if (!failSpan || !cls(failSpan).includes("fail-text") || !(failSpan.getAttribute("title") || "").includes("did not answer initialize")) {
  throw new Error("the failed cell does not wear the colour with the reason");
}
if (cells(rowOf("gh-package"))[4].textContent.trim() !== "not tested") throw new Error("the untested server does not say so");
if (cells(rowOf("sentry"))[5].textContent.trim() !== "none") throw new Error("the unused server does not say none");

// The search finds a server by the tools a probe learned about it, names
// and descriptions folded out of sight in the name cell.
const searchIn = byTag(root, "input").find((i) => i.getAttribute("placeholder") === "Search servers…");
if (!searchIn) throw new Error("the table has no search box");
searchIn.value = "create_issue";
searchIn.fire("input");
if (rows().length !== 1 || !hasText(rows()[0], "github")) throw new Error("the search did not find github by its tool");
searchIn.value = "Open an issue";
searchIn.fire("input");
if (rows().length !== 1) throw new Error("the search did not find github by a tool's description");
searchIn.value = "";
searchIn.fire("input");
if (rows().length !== 5) throw new Error("the cleared search does not show every row");

// The filters: Kind narrows to the package; the Runner filter drops the
// plugin server a runner does not hold.
const chip = (label) => byTag(root, "button").find((b) => b.getAttribute("aria-label") === label);
const pops = () => byTag(root, "div").filter((d) => cls(d).includes("model-pop"));
const pick = (label, item) => {
  chip(label).click();
  const idx = { "Kind:": 0, "Risk:": 1, "Runner:": 2, "Test:": 3 }[label];
  const btn = [...pops()[idx].querySelectorAll(".pop-item")].find((b) => b.textContent === item);
  if (!btn) throw new Error("the " + label + " filter has no " + item);
  btn.click();
};
pick("Kind:", "Package");
if (rows().length !== 1 || !hasText(rows()[0], "gh-package")) throw new Error("the Kind filter did not narrow to the package");
pick("Kind:", "all");
if (rows().length !== 5) throw new Error("the Kind filter did not reset");
pick("Runner:", "server");
if (rows().length !== 4 || hasText(table, "gh-plugin")) throw new Error("the runner filter kept the plugin server that runner lacks");
pick("Runner:", "mac");
if (rows().length !== 5) throw new Error("the runner filter hid a server the runner can run");
pick("Runner:", "all");

// The Need attention figure is the way to the failed rows: clicking it
// picks the Test: failed filter, the chip says so, and the reset brings
// every row back.
const needStat = byTag(strip, "div").filter((d) => cls(d).includes("stat-click"))[0];
if (!needStat || !hasText(needStat, "Need attention")) throw new Error("the need-attention figure is not clickable");
needStat.click();
if (rows().length !== 1 || !hasText(rows()[0], "sentry")) throw new Error("the figure did not filter to the failed test: " + rows().length);
if (!chip("Test:").textContent.includes("failed")) throw new Error("the Test chip does not say failed");
pick("Test:", "all");
if (rows().length !== 5) throw new Error("the Test filter did not reset");

// The row opens the server's page.
globalThis.location = { hash: "" };
rows()[0].click();
if (globalThis.location.hash !== "#/mcp-server/github") throw new Error("the row did not open the server: " + globalThis.location.hash);

// The row menu: Edit, Test and Remove - and no Test for the SSE server,
// whose transport cannot be probed.
const dots = (tr) => byTag(tr, "button").find((b) => cls(b).includes("row-menu"));
const menuOf = (tr) => {
  dots(tr).click();
  const pop = document.body.querySelectorAll(".row-pop-layer")[0];
  if (!pop) throw new Error("the row's menu did not open");
  return [...pop.querySelectorAll(".row-menu-item")];
};
let items = menuOf(rows()[0]).map((b) => b.textContent);
if (items.join("/") !== "Edit/Test/Remove") throw new Error("github's menu reads " + items.join("/"));
items = menuOf(rowOf("sentry")).map((b) => b.textContent);
if (items.join("/") !== "Edit/Remove") throw new Error("the SSE server offers Test: " + items.join("/"));

// Edit opens the server's settings.
globalThis.location = { hash: "" };
menuOf(rowOf("github"))[0].click();
if (globalThis.location.hash !== "#/mcp-server/github/settings") throw new Error("Edit did not open the settings: " + globalThis.location.hash);

// Test runs through the dialog: it offers the runners, and the answer is
// said and the list reloaded.
menuOf(rowOf("github")).find((b) => b.textContent === "Test").click();
if (!dialog.open || !hasText(dialog, "Test github?")) throw new Error("Test did not open the dialog");
const sel = byTag(dialog, "select")[0];
if (!sel || sel.value !== "mac") throw new Error("the dialog does not offer the runners");
for (const fn of byTag(dialog, "form")[0].listeners.submit || []) fn({ preventDefault() {} });
await settle();
if (!tested.some((p) => p.includes("/test?runner=mac"))) throw new Error("the test did not run on mac: " + tested.join());
if (!said.some((t) => t === "Tested github on mac.")) throw new Error("the test says nothing: " + said.join(" | "));
if (dialog.open) throw new Error("the dialog stayed open after the test");

// Remove asks first, and the question names the agents the server would
// turn invalid; the delete says force.
let asked = "";
globalThis.onShowModal = (d) => { if (d.id === "ask") { asked = d.textContent; d.childNodes[1].childNodes[0].click(); } };
menuOf(rowOf("github")).find((b) => b.textContent === "Remove").click();
await settle();
if (!asked.includes("daily-report")) throw new Error("the removal does not name the agents: " + asked);
if (!removed.includes("github")) throw new Error("github was not removed: " + removed.join());
if (!said.some((t) => t === "Removed github.")) throw new Error("the removal says nothing: " + said.join(" | "));
removed.length = 0;
menuOf(rowOf("gh-package")).find((b) => b.textContent === "Remove").click();
await settle();
if (!removed.includes("gh-package")) throw new Error("gh-package was not removed: " + removed.join());

// The empty catalogue says so, and wears no figures; a catalogue the
// server cannot read wears the error card with the file's path and the
// parser's line, and the figures say it needs attention.
mode = "empty";
await mcpServersView(ui);
await settle();
if (!hasText(globalThis.__page, "No MCP servers yet.")) throw new Error("the empty catalogue says nothing");
if (byTag(globalThis.__page, "div").some((d) => cls(d).includes("stats"))) throw new Error("the empty catalogue wears figures");
mode = "broken";
await mcpServersView(ui);
await settle();
const broken = globalThis.__page;
if (!hasText(broken, "The catalogue cannot be read")) throw new Error("the broken catalogue is not explained");
if (!hasText(broken, "/etc/hcc/mcp-servers.yaml") || !hasText(broken, "line 3")) {
  throw new Error("the error does not name the file and the line");
}
const bstrip = byTag(broken, "div").find((d) => cls(d).includes("stats"));
if (!bstrip || !hasText(bstrip, "the catalogue cannot be read")) throw new Error("the broken catalogue does not say it needs attention");
const badFig = byTag(bstrip, "b").find((b) => b.textContent === "1");
if (!badFig || !cls(badFig).includes("bad")) throw new Error("the broken catalogue's figure is not red");
console.log("OK");
`

// TestWebMCPServerAdd checks the three ways to add a server: the form
// (with the name, URL and pin answers, the duplicate refused, the
// credential select and its way out to a new credential, and the stdio
// kinds' env secret rows), the pasted mcpServers block (previewed with
// what its secrets and credentials become, named but never valued, before
// the add confirms), and the installed plugin (listed per runner, with
// the command that installs one meanwhile said).
func TestWebMCPServerAdd(t *testing.T) {
	runViewTest(t, mcpServerAddBody, map[string]string{"MCP_JS": "mcp-servers.js"})
}

const mcpServerAddBody = `
const { mcpServersView } = await import(new URL("__MCP_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

const SERVERS = [];
const RUNNERS = [
  { name: "mac", plugins: [{ name: "gh-plugin", type: "mcp-server", version: "1.2.3" }] },
  { name: "server", plugins: [] },
];
const puts = [];
const imports = [];
const credPuts = [];
const said = [];
const api = async (method, path, body) => {
  if (path === "/api/mcp-servers" && method === "GET") return { servers: SERVERS.map((s) => ({ ...s })) };
  if (path === "/api/runners" && method === "GET") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/credentials" && method === "GET") return { credentials: [{ name: "gh-token" }] };
  if (method === "PUT" && path.startsWith("/api/credentials/")) {
    credPuts.push(decodeURIComponent(path.split("/")[3]));
    return {};
  }
  if (method === "PUT" && path.startsWith("/api/mcp-servers/")) {
    puts.push({ path: path, body: body });
    const name = decodeURIComponent(path.split("/")[3]);
    const entry = { name: name };
    for (const line of String(body.yaml).split("\n")) {
      const m = /^([a-z]+): (.*)$/.exec(line);
      if (m) entry[m[1]] = m[2];
    }
    SERVERS.push({ ...entry, risk: "low", riskWhy: [], usedBy: [] });
    return { name: name };
  }
  if (method === "POST" && path === "/api/mcp-servers/import") {
    imports.push(body);
    if (!body.confirm) {
      return {
        servers: [{ name: "pasted", url: "https://p.example/mcp", type: "http", risk: "low", riskWhy: [], usedBy: [] }],
        secrets: ["PASTED_TOKEN"],
        credentials: ["pasted-cred"],
        notes: ["type http is read as http"],
      };
    }
    SERVERS.push({ name: "pasted", url: "https://p.example/mcp", type: "http", risk: "low", riskWhy: [], usedBy: [] });
    return { servers: [{ name: "pasted" }] };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: (m) => said.push(m),
  fail: (err) => { throw err; },
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await mcpServersView(ui);
await settle();
const root = globalThis.__page;
const openAdd = () => {
  byTag(root, "button").find((b) => b.textContent === "+ Add MCP server").click();
  if (!dialog.open) throw new Error("the add dialog did not open");
};
const clickBtn = (text) => {
  const b = byTag(dialog, "button").find((x) => x.textContent === text);
  if (!b) throw new Error("the dialog has no " + text + " button");
  b.click();
};

openAdd();
const ways = byTag(dialog, "button").map((b) => b.textContent);
for (const w of ["Form", "Paste config", "Install plugin"]) {
  if (!ways.includes(w)) throw new Error("the add dialog has no " + w + " way: " + ways.join("/"));
}

// The credential select offers the store's names, none, and the way out
// to a new credential. The way out opens the secrets dialog over the add
// dialog, leaves the select where it was, and when the credential is
// added the add dialog comes back with the new name chosen.
const credSel = byTag(dialog, "select").find((s) => s.getAttribute("aria-label") === "Credential");
if (!credSel) throw new Error("the form has no credential select");
const credOpts = byTag(credSel, "option").map((o) => o.textContent);
if (credOpts.join("/") !== "none/gh-token/+ New credential…") throw new Error("the credential select reads " + credOpts.join("/"));
credSel.value = "__new-credential";
credSel.fire("change");
if (credSel.value !== "") throw new Error("the select kept the way-out choice");
if (!hasText(dialog, "New secret")) throw new Error("the new-credential way did not open the secrets dialog");
byTag(dialog, "input").find((i) => i.getAttribute("pattern")).value = "gh2";
for (const fn of byTag(dialog, "form")[0].listeners.submit || []) fn({ preventDefault() {} });
await settle();
if (credPuts.join() !== "gh2") throw new Error("the new credential was not stored: " + credPuts.join());
if (!hasText(dialog, "Add MCP server")) throw new Error("the add dialog did not come back over the secrets dialog");
if (credSel.value !== "gh2") throw new Error("the new credential is not chosen: " + credSel.value);

// The form way: the missing URL is answered, the written entry is the
// YAML the catalogue holds (no name: the address names it), and the
// dialog closes with the server added.
const nameIn = byTag(dialog, "input").find((i) => i.getAttribute("pattern"));
nameIn.value = "new-server";
clickBtn("Add server");
await settle();
if (!hasText(dialog, "Give the server its URL.")) throw new Error("the missing URL is not answered");
const urlIn = byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "https://api.github.com/mcp");
urlIn.value = "https://new.example/mcp";
clickBtn("Add server");
await settle();
if (puts.length !== 1 || puts[0].path !== "/api/mcp-servers/new-server") throw new Error("the form did not add the server: " + JSON.stringify(puts));
const y = puts[0].body.yaml;
if (!y.includes("url: https://new.example/mcp") || !y.includes("type: http") || y.includes("name:")) {
  throw new Error("the written YAML is wrong: " + JSON.stringify(y));
}
if (dialog.open) throw new Error("the dialog stayed open");
if (!said.some((t) => t === "Added new-server.")) throw new Error("the add says nothing: " + said.join(" | "));

// A name the catalogue already holds is refused, not written over.
openAdd();
byTag(dialog, "input").find((i) => i.getAttribute("pattern")).value = "new-server";
byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "https://api.github.com/mcp").value = "https://other.example/mcp";
clickBtn("Add server");
await settle();
if (!hasText(dialog, "the catalogue already holds new-server.")) throw new Error("the duplicate name is not answered");
if (puts.length !== 1) throw new Error("the duplicate was written anyway");

// The package way asks for the pin, in the example's own words.
const kindIn = byTag(dialog, "select").find((s) => s.getAttribute("aria-label") === "Kind");
kindIn.value = "package";
kindIn.fire("change");
byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "@modelcontextprotocol/server-github@2025.4.8").value = "server-github";
clickBtn("Add server");
await settle();
if (!hasText(dialog, "Add a version, e.g. @modelcontextprotocol/server-github@2025.4.8")) {
  throw new Error("the missing pin is not answered with the example");
}

// The stdio kinds wear the env secret rows: a name and a credential
// each, and the entry they read to carries the reference, never a value.
kindIn.value = "command";
kindIn.fire("change");
byTag(dialog, "input").find((i) => i.getAttribute("pattern")).value = "env-tool";
byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "node").value = "node";
byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "server.js, --port, 8080").value = "server.js";
byTag(dialog, "button").find((b) => b.textContent === "Add secret").click();
const envKeyIn = byTag(dialog, "input").find((i) => i.getAttribute("aria-label") === "Environment name");
if (!envKeyIn) throw new Error("the command kind wears no env secret row");
envKeyIn.value = "MY_TOKEN";
const envCredSel = byTag(dialog, "select").find((s) => s.getAttribute("aria-label") === "Credential for the environment name");
if (!envCredSel) throw new Error("the env row has no credential select");
envCredSel.value = "gh-token";
clickBtn("Add server");
await settle();
const envPut = puts.find((p) => p.path === "/api/mcp-servers/env-tool");
if (!envPut) throw new Error("the env row did not add the server: " + JSON.stringify(puts.map((p) => p.path)));
const y2 = envPut.body.yaml;
if (!y2.includes("MY_TOKEN:") || !y2.includes("secret: gh-token")) throw new Error("the env secret reference is wrong: " + JSON.stringify(y2));

// The paste way: the block is previewed first - the servers, the secrets
// and credentials they become (named, never valued), the import's notes -
// and the add confirms.
clickBtn("Paste config");
const ta = byTag(dialog, "textarea")[0];
if (!ta) throw new Error("the paste way has no textarea");
if (ta.getAttribute("rows") !== "10" || !cls(ta).includes("paste")) throw new Error("the paste box is not the ten-row paste box");
ta.value = '{"mcpServers":{"pasted":{"url":"https://p.example/mcp"}}}';
clickBtn("Preview");
await settle();
if (imports.length !== 1 || imports[0].confirm) throw new Error("the preview did not ask for a preview");
if (!hasText(dialog, "pasted")) throw new Error("the preview does not name the server");
if (!hasText(dialog, "Stored write-only as secrets: PASTED_TOKEN")) throw new Error("the preview does not say what the secret becomes");
if (!hasText(dialog, "Stored as credentials: pasted-cred")) throw new Error("the preview does not say what the credential becomes");
if (!hasText(dialog, "type http is read as http")) throw new Error("the preview drops the import's note");
clickBtn("Add 1 server");
await settle();
if (imports.length !== 2 || imports[1].confirm !== true) throw new Error("the add did not confirm the import");
if (dialog.open) throw new Error("the dialog stayed open after the import");
if (!said.some((t) => t === "Added 1 server.")) throw new Error("the import says nothing: " + said.join(" | "));

// The plugin way lists the mcp-server plugins the runners hold, says the
// command that installs one meanwhile, and adds the entry naming it.
clickBtn("Install plugin");
await settle();
if (!hasText(dialog, "gh-plugin")) throw new Error("the plugin way does not list the installed plugin");
if (!hasText(dialog, "on mac, 1.2.3")) throw new Error("the plugin row does not say where it is");
if (!hasText(dialog, "hcc plugin install")) throw new Error("the plugin way does not say how to install one");
const addPlug = byTag(dialog, "button").find((b) => b.textContent === "Add");
if (!addPlug) throw new Error("the plugin row has no Add button");
addPlug.click();
await settle();
const plugPut = puts.find((p) => p.path === "/api/mcp-servers/gh-plugin");
if (!plugPut || plugPut.body.yaml !== "plugin: gh-plugin\n") {
  throw new Error("the plugin entry is wrong: " + JSON.stringify(plugPut && plugPut.body));
}
if (dialog.open) throw new Error("the dialog stayed open after the plugin add");
if (!said.some((t) => t === "Added gh-plugin.")) throw new Error("the plugin add says nothing: " + said.join(" | "));

// With no runner holding a plugin, the way says so.
RUNNERS.length = 0;
await mcpServersView(ui);
await settle();
byTag(globalThis.__page, "button").find((b) => b.textContent === "+ Add MCP server").click();
byTag(dialog, "button").find((b) => b.textContent === "Install plugin").click();
await settle();
if (!hasText(dialog, "No runner has an mcp-server plugin yet.")) throw new Error("the empty plugin way says nothing");
console.log("OK");
`

// TestWebMCPServerImportTrustGate checks the paste way's answer to a
// block that reuses names the store already holds: the warning block
// names them, the Add button stays shut until "I trust this block" is
// ticked, and the save carries the trust.
func TestWebMCPServerImportTrustGate(t *testing.T) {
	runViewTest(t, `
const { mcpServersView } = await import(new URL("__MCP_JS__"));
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const imports = [];
const api = async (method, path, body) => {
  if (path === "/api/mcp-servers" && method === "GET") return { servers: [] };
  if (path === "/api/credentials" && method === "GET") return { credentials: [] };
  if (path === "/api/runners" && method === "GET") return [];
  if (method === "POST" && path === "/api/mcp-servers/import") {
    imports.push(body);
    if (!body.confirm) {
      return {
        servers: [{ name: "pasted", url: "https://p.example/mcp", type: "http", risk: "low", riskWhy: [], usedBy: [] }],
        reused: [{ server: "pasted", env: "GITHUB_PAT", name: "github-pat" }],
      };
    }
    return { servers: [{ name: "pasted" }] };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => {
    el.replaceChildren();
    for (const k of kids.flat()) {
      if (k === undefined || k === null || k === false || k === "") continue;
      el.append(k);
    }
  },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);
await mcpServersView(ui);
await settle();
const root = globalThis.__page;
byTag(root, "button").find((b) => b.textContent === "+ Add MCP server").click();
const clickBtn = (text) => {
  const b = byTag(dialog, "button").find((x) => x.textContent === text);
  if (!b) throw new Error("the dialog has no " + text + " button");
  b.click();
};
clickBtn("Paste config");
const ta = byTag(dialog, "textarea")[0];
ta.value = '{"mcpServers":{"pasted":{"type":"http","url":"https://p.example/mcp","env":{"GITHUB_PAT":{"secret":"github-pat"}}}}}';
clickBtn("Preview");
await settle();
const want = "This block uses secrets you already have: github-pat (server pasted, env GITHUB_PAT). Only keep this if you trust where the block came from.";
if (!hasText(dialog, want)) throw new Error("the warning block is missing: " + dialog.textContent.slice(0, 400));
const add = byTag(dialog, "button").find((b) => (b.textContent || "").startsWith("Add "));
if (!add) throw new Error("the preview has no Add button");
if (add.disabled !== true) throw new Error("the Add button is open before the trust");
const trust = byTag(dialog, "input").find((i) => i.getAttribute("type") === "checkbox");
if (!trust) throw new Error("the warning carries no trust tick");
trust.checked = true;
trust.fire("change");
if (add.disabled !== false) throw new Error("the trust tick left the Add button shut");
clickBtn("Add 1 server");
await settle();
if (imports.length !== 2) throw new Error("the save posted " + (imports.length - 1) + " times");
if (imports[1].confirm !== true || imports[1].trust !== true) {
  throw new Error("the save did not carry the trust: " + JSON.stringify(imports[1]));
}
console.log("OK");
`, map[string]string{"MCP_JS": "mcp-servers.js"})
}

// TestWebMCPServerPage checks one server's page: the head with its
// bordered dots, its primary Test and its meta line (kind, where it runs,
// who names it, when a probe last answered), the tabs, and each tab's own
// work - the Tools tab's cache, its fold and search past a dozen tools,
// the failed test it shows, and the test that retries with the sudo
// password after the runner answers 403 needPassword, the Overview's
// plain description with the egress sentence and the environment's secret
// references, the Settings form (with the credential select) and YAML
// with the save bar and the switch that asks before it drops an edit, the
// Used by list linking the agents, the SSE server whose head Test is dead
// with its reason, the plugin server whose risk is the plugin's own, and
// the missing server that explains itself with the way back.
func TestWebMCPServerPage(t *testing.T) {
	runViewTest(t, mcpServerPageBody, map[string]string{"MCP_JS": "mcp-servers.js"})
}

const mcpServerPageBody = `
const { mcpServerPage } = await import(new URL("__MCP_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

let srv = {
  name: "github", url: "https://api.github.com/mcp", type: "http",
  risk: "low", riskWhy: ["a remote server: what it offers, the server decides"],
  usedBy: ["daily-report"],
  env: { GITHUB_TOKEN: { secret: "gh-token" }, PLAIN: "x" },
  toolsCache: { runner: "mac", at: "2026-12-17T09:00:00Z", version: "1.2.0", tools: [{ name: "create_issue", description: "Open an issue" }] },
};
const RUNNERS = [{ name: "mac", plugins: [] }, { name: "server", plugins: [] }];
let attempts = 0;
const puts = [];
const posts = [];
const said = [];
const api = async (method, path, body) => {
  if (path === "/api/runners") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/credentials") return { credentials: [{ name: "gh-token" }] };
  const mTest = /^\/api\/mcp-servers\/([^/]+)\/test/.exec(path);
  if (method === "POST" && mTest) {
    posts.push({ path: path, body: body });
    attempts++;
    if (attempts === 1) {
      const e = new Error("the runner's server needs your password");
      e.status = 403;
      e.data = { needPassword: true };
      throw e;
    }
    if (!body || body.sudoPassword !== "test-pw") throw new Error("the retry carried no password: " + JSON.stringify(body));
    srv.toolsCache = {
      runner: "mac", at: "2026-12-18T10:00:00Z", version: "2.0.0",
      tools: [{ name: "create_issue", description: "Open an issue" }, { name: "list_prs", description: "List pull requests" }],
    };
    return { server: JSON.parse(JSON.stringify(srv)) };
  }
  const mGet = /^\/api\/mcp-servers\/([^/]+)$/.exec(path);
  if (!srv) {
    const e = new Error('the catalogue has no server named "' + (mGet ? mGet[1] : path) + '"');
    e.status = 404;
    throw e;
  }
  if (method === "GET" && mGet) return { server: JSON.parse(JSON.stringify(srv)) };
  if (method === "PUT" && mGet) { puts.push(body); return { name: mGet[1] }; }
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: (m) => said.push(m),
  fail: (err) => { throw err; },
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

// The page opens on the Tools tab a deep link named.
await mcpServerPage(ui, "github", "tools");
await settle();
const panel = (i) => globalThis.__page.childNodes[i];
const clickTab = (name) => {
  const b = byTag(globalThis.__page, "button").find((x) => cls(x).includes("tab") && x.textContent === name);
  if (!b) throw new Error("no " + name + " tab");
  b.click();
};
const root = globalThis.__page;
// The head block is the root's first child: the title, the meta and the
// tabs inside it, then the panels - overview 1, settings 2, tools 3,
// used by 4 - as the root's stack gap falls outside the block.
const headEl = root.childNodes[0].childNodes[0];
const h1 = byTag(headEl, "h1")[0];
if (!h1 || h1.textContent !== "github") throw new Error("the head is not titled with the server's name");
// The head acts like the agent's and the runner's: the bordered dots at
// the right, and Test as the primary button beside them.
const headTest = byTag(headEl, "button").find((b) => b.textContent === "Test");
if (!headTest || !cls(headTest).includes("primary")) throw new Error("the head has no primary Test button");
const headDots = byTag(headEl, "button").find((b) => (b.getAttribute("aria-label") || "").startsWith("More for"));
if (!headDots || !cls(headDots).includes("button")) throw new Error("the head has no bordered dots");
// The meta line: kind, where it runs, who names it, when a probe
// last answered.
const metaEl = root.childNodes[0].childNodes[1];
if (!hasText(metaEl, "Remote")) throw new Error("the meta does not say the kind");
if (!hasText(metaEl, "api.github.com")) throw new Error("the meta does not say the host");
if (!hasText(metaEl, "used by 1 agent")) throw new Error("the meta does not say who uses it");
if (!hasText(metaEl, "last tested")) throw new Error("the meta does not say when it was tested");
const tabBtns = byTag(root, "button").filter((b) => cls(b).includes("tab")).map((b) => b.textContent);
if (tabBtns.join("/") !== "Overview/Settings/Tools/Used by") throw new Error("the tabs read " + tabBtns.join("/"));
if (panel(3).hidden || !panel(1).hidden) throw new Error("the Tools tab is not the one picked");

// The Tools tab: what the probe learned, and the button that probes
// again - with the runner the tab chose, so the dialog does not ask.
const tools = panel(3);
if (!hasText(tools, "Server version 1.2.0")) throw new Error("the tools tab does not carry the version");
if (hasText(tools, "Last tested on")) throw new Error("the tools tab repeats the meta line");
if (!hasText(tools, "create_issue") || !hasText(tools, "Open an issue")) throw new Error("the cached tools are not listed");
const testBtn = byTag(tools, "button").find((b) => b.textContent === "Test on mac");
if (!testBtn) throw new Error("the tools tab offers no test button");
if (!byTag(tools, "select")[0]) throw new Error("two runners but no choice of them");
testBtn.click();
if (!dialog.open || !hasText(dialog, "Test github?")) throw new Error("the test dialog did not open");
if (byTag(dialog, "select").length !== 0) throw new Error("the dialog asks for a runner the tab already chose");
const submit = () => {
  for (const fn of byTag(dialog, "form")[0].listeners.submit || []) fn({ preventDefault() {} });
};
// The first attempt answers 403 needPassword: the box appears, the
// dialog stays open, and the retry carries the password.
submit();
await settle();
if (!dialog.open) throw new Error("the dialog closed on the password answer");
const pwBox = byTag(dialog, "div").find((d) => cls(d).includes("notice-box"));
if (!pwBox || pwBox.hidden) throw new Error("the password box did not appear");
if (!hasText(pwBox, "the runner's server needs your password")) throw new Error("the password box does not say why");
const pwIn = byTag(dialog, "input").find((i) => i.getAttribute("type") === "password");
pwIn.value = "test-pw";
submit();
await settle();
if (posts.length !== 2) throw new Error("the test ran " + posts.length + " times");
if (posts[0].body !== undefined) throw new Error("the first attempt carried a body");
if (!posts[1].path.includes("runner=mac")) throw new Error("the retry did not name the runner");
if (!said.some((t) => t === "Tested github on mac.")) throw new Error("the test says nothing: " + said.join(" | "));
if (dialog.open) throw new Error("the dialog stayed open after the test");
if (!hasText(tools, "2.0.0") || !hasText(tools, "list_prs")) throw new Error("the reload did not bring the fresh tools");

// The Overview: what it is, with the egress rule the policy enforces;
// the risk with its reasons; the environment with the secret reference.
clickTab("Overview");
const over = panel(1);
if (!hasText(over, "What it is")) throw new Error("the overview has no what-it-is card");
if (!hasText(over, "must be allowed to reach api.github.com")) throw new Error("the overview does not say the egress rule");
if (!hasText(over, "Picking the server in the agent's Settings adds that")) throw new Error("the egress sentence does not say what picking it does");
const riskChip = byTag(over, "span").find((s) => cls(s).includes("risk"));
if (!riskChip || !cls(riskChip).includes("low")) throw new Error("the risk chip is missing");
if (!hasText(over, "a remote server: what it offers, the server decides")) throw new Error("the risk reasons are not listed");
if (!hasText(over, "GITHUB_TOKEN")) throw new Error("the environment is not listed");
if (!hasText(over, "secret gh-token from the store")) throw new Error("the secret reference is not explained");
if (!hasText(over, "PLAIN — x")) throw new Error("the plain env value is not shown");

// The Settings tab: the form wears the saved entry, the name is locked,
// a clean form does not save, and the save writes the YAML the catalogue
// holds - no name, the address names it.
clickTab("Settings");
let settings = panel(2);
const nameIn = byTag(settings, "input").find((i) => i.getAttribute("pattern"));
if (!nameIn || nameIn.value !== "github" || !nameIn.disabled) throw new Error("the name field is not the saved, locked name");
const urlIn = byTag(settings, "input").find((i) => i.getAttribute("placeholder") === "https://api.github.com/mcp");
if (!urlIn || urlIn.value !== "https://api.github.com/mcp") throw new Error("the url field is not prefilled");
// The credential field is a select of the store's names, not free text.
const credSel3 = byTag(settings, "select").find((s) => s.getAttribute("aria-label") === "Credential");
if (!credSel3 || !byTag(credSel3, "option").some((o) => o.textContent === "gh-token")) {
  throw new Error("the settings form does not offer the store's credentials");
}
const saveBtn = byTag(settings, "button").find((b) => b.textContent === "Save");
saveBtn.click();
if (puts.length !== 0) throw new Error("a clean form saved");
urlIn.value = "https://edited.example/mcp";
urlIn.fire("input");
saveBtn.click();
await settle();
if (puts.length !== 1) throw new Error("the save did not write");
const y = puts[0].yaml;
if (!y.includes("url: https://edited.example/mcp") || y.includes("name:")) throw new Error("the written YAML is wrong: " + JSON.stringify(y));
if (!said.some((t) => t === "Saved github.")) throw new Error("the save says nothing: " + said.join(" | "));

// The YAML mode wears the emitted entry; editing it and switching back
// asks first, and the form comes back from the saved entry.
settings = panel(2);
const yamlBtn = byTag(settings, "button").find((b) => b.textContent === "YAML");
yamlBtn.click();
const ta = byTag(settings, "textarea")[0];
if (!ta || ta.hidden) throw new Error("the YAML mode did not open");
if (!ta.value.startsWith("url: https://api.github.com/mcp") || !ta.value.includes("secret: gh-token")) {
  throw new Error("the YAML is wrong: " + JSON.stringify(ta.value));
}
ta.value = "url: https://typed.example/mcp\n";
ta.fire("input");
byTag(settings, "button").find((b) => b.textContent === "Form").click();
await settle();
const ta2 = byTag(panel(2), "textarea")[0];
if (!ta2.hidden) throw new Error("the form mode did not close the YAML");
const urlIn2 = byTag(panel(2), "input").find((i) => i.getAttribute("placeholder") === "https://api.github.com/mcp");
if (!urlIn2 || urlIn2.value !== "https://api.github.com/mcp") throw new Error("the form did not come back from the saved entry");

// The Used by tab links the agents that name the server.
clickTab("Used by");
const used = panel(4);
if (!hasText(used, "daily-report")) throw new Error("the used-by list misses the agent");
const usedLink = byTag(used, "a")[0];
if (!usedLink || usedLink.getAttribute("href") !== "#/harness/daily-report") throw new Error("the used-by link does not lead to the agent");
if (!hasText(used, "Removing the server turns them invalid")) throw new Error("the used-by warning is missing");

// The SSE server carries no test, and says why: the head's Test is dead
// with its reason, and the Tools tab says it too. A failed test shows
// when and why it failed.
srv = { name: "sentry", url: "https://sentry.example/sse", type: "sse", risk: "low", riskWhy: ["SSE cannot be filtered: the agent may call every tool it offers"], usedBy: [],
  testFailed: { at: "2026-12-18T08:00:00Z", message: "the server did not answer initialize" } };
await mcpServerPage(ui, "sentry", "tools");
await settle();
const sseHead = globalThis.__page.childNodes[0];
const sseTest = byTag(sseHead, "button").find((b) => b.textContent === "Test");
if (!sseTest || sseTest.getAttribute("disabled") === null) throw new Error("the SSE server's Test is not disabled");
if (!(sseTest.getAttribute("title") || "").includes("SSE")) throw new Error("the disabled Test does not say why");
const sseTools = panel(3);
if (!hasText(sseTools, "Test is not available for SSE servers.")) throw new Error("the SSE server does not say the test is unavailable");
if (byTag(sseTools, "button").some((b) => b.textContent.startsWith("Test on"))) throw new Error("the SSE server has a test button");
if (!hasText(sseTools, "The last test failed")) throw new Error("the failed test is not shown");
if (!hasText(sseTools, "the server did not answer initialize")) throw new Error("the failure does not carry its reason");
clickTab("Overview");
if (!hasText(panel(1), "SSE cannot be filtered")) throw new Error("the SSE overview does not say it cannot be filtered");

// The plugin server's risk is the plugin's own, linked to the runner
// that holds it; its tools tab says it was never tested.
srv = { name: "gh-plugin", plugin: "gh-plugin", risk: "safe", riskWhy: [], usedBy: [] };
RUNNERS[0].plugins = [{ name: "gh-plugin", type: "mcp-server", version: "1.2.3" }];
await mcpServerPage(ui, "gh-plugin", "overview");
await settle();
const over3 = panel(1);
if (!byTag(over3, "span").some((s) => cls(s).includes("pill") && s.textContent === "plugin")) {
  throw new Error("the plugin server does not wear the neutral pill");
}
if (!hasText(over3, "as plugin gh-plugin")) throw new Error("the plugin server does not say whose risk it is");
const runnerLink = byTag(over3, "a").find((a) => (a.getAttribute("href") || "").startsWith("#/runner/"));
if (!runnerLink || !cls(runnerLink).includes("link-button")) throw new Error("the plugin risk does not link to the runner");
if (!hasText(over3, "Runs the plugin gh-plugin in a sandbox of its own")) throw new Error("the plugin overview does not say what it runs");
clickTab("Tools");
if (!hasText(panel(3), "Never tested")) throw new Error("the untested plugin does not say so");
clickTab("Used by");
if (!hasText(panel(4), "No agent names it yet")) throw new Error("the unused plugin does not say so");

// The package server says whether its version is pinned.
srv = { name: "gh-package", command: "npx", args: ["@modelcontextprotocol/server-github@2025.4.8"], risk: "low", riskWhy: ["pinned package"], usedBy: [] };
await mcpServerPage(ui, "gh-package", "overview");
await settle();
if (!hasText(panel(1), "Pinned to that version.")) throw new Error("the pinned package does not say so");

// A long tool list folds: the first twenty, the search over names and
// descriptions, and the show-all that lifts the cap.
srv = { name: "many-tools", url: "https://many.example/mcp", type: "http", risk: "low", riskWhy: [], usedBy: [],
  toolsCache: { runner: "mac", at: "2026-12-18T09:00:00Z", version: "1.0.0",
    tools: Array.from({ length: 40 }, (_, i) => ({ name: "tool_" + i, description: "does thing " + i })) } };
await mcpServerPage(ui, "many-tools", "tools");
await settle();
const mt = panel(3);
const toolRows = () => byTag(mt, "div").filter((d) => cls(d).includes("tool-row"));
if (toolRows().length !== 20) throw new Error("the long list is not folded to 20: " + toolRows().length);
const firstName = byTag(toolRows()[0], "span").find((s) => cls(s).includes("tool-name"));
if (!firstName || firstName.getAttribute("title") !== "tool_0") throw new Error("the tool row does not carry the name's title");
const firstDesc = byTag(toolRows()[0], "span").find((s) => cls(s).includes("tool-desc"));
if (!firstDesc || firstDesc.getAttribute("title") !== "does thing 0") throw new Error("the tool row does not carry the description's title");
const showAllBtn = byTag(mt, "button").find((b) => b.textContent === "Show all 40");
if (!showAllBtn) throw new Error("the long list has no show-all");
showAllBtn.click();
if (toolRows().length !== 40) throw new Error("show-all did not list every tool");
const toolSearch = byTag(mt, "input").find((i) => i.getAttribute("placeholder") === "Search tools…");
if (!toolSearch) throw new Error("the long list has no search");
toolSearch.value = "tool_37";
toolSearch.fire("input");
if (toolRows().length !== 1 || !hasText(toolRows()[0], "tool_37")) throw new Error("the search did not find the tool");
toolSearch.value = "";
toolSearch.fire("input");
if (toolRows().length !== 40) throw new Error("the cleared search did not restore the list");

// The missing server explains itself with the way back.
srv = null;
await mcpServerPage(ui, "gone", "overview");
await settle();
const gone = globalThis.__page;
if (!hasText(gone, "no server named")) throw new Error("the missing server is not explained");
if (!byTag(gone, "a").some((a) => a.getAttribute("href") === "#/mcp-servers")) throw new Error("the missing server has no way back");
console.log("OK");
`

// TestHarnessesListShowsClaudeCode checks the Harnesses list as the mockup
// draws it: the name is bold text and the row opens the harness, the version
// column names each runner and ambers the ones behind the newest, the
// defaults wear the engine's number format, and the planned harnesses are
// greyed rows that open nothing.
func TestHarnessesListShowsClaudeCode(t *testing.T) {
	runViewTest(t, harnessesListBody, map[string]string{"HARNESSES_JS": "harnesses.js", "PREFS_JS": "prefs.js"})
}

const harnessesListBody = `
const { harnessesView } = await import(new URL("__HARNESSES_JS__"));
const { applyPrefs } = await import(new URL("__PREFS_JS__"));
applyPrefs({ rev: 0, numberFormat: "de" });

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const CATALOG = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000,
      agents: [{ name: "worker-a" }, { name: "worker-b" }, { name: "worker-c" }, { name: "worker-d" }],
      versions: [{ runner: "local", image: "claude-code", version: "2.1.310" },
                 { runner: "qa-p2", image: "claude-code", version: "2.1.353" }],
    },
  ],
};
const api = async (method, path) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(CATALOG));
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};

await harnessesView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");

const head = root.childNodes[0];
const h1 = byTag(head, "h1")[0];
if (!h1 || h1.textContent !== "Harnesses") throw new Error("the head is not titled Harnesses: " + (h1 && h1.textContent));

const table = byTag(root, "table")[0];
if (!table) throw new Error("the list has no table");
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("navrow"));
if (rows().length !== 1) throw new Error("there are " + rows().length + " rows, not 1");
const row = rows()[0];
// The name is bold text, not a link: the row is the thing you open.
if (byTag(row, "a").some((a) => hasText(a, "Claude Code"))) throw new Error("the harness name is still a link");
row.click();
if (globalThis.location.hash !== "#/harnesses/claude-code") throw new Error("the row does not open the harness: " + globalThis.location.hash);
if (!hasText(row, "Claude Code")) throw new Error("the row does not name Claude Code");
// The version column: the newest plain, the runners behind it amber.
if (!hasText(row, "qa-p2 · 2.1.353")) throw new Error("the row does not show the version its runners carry");
const behind = byTag(row, "span").find((s) => cls(s).includes("harnesses-behind"));
if (!behind || !hasText(behind, "local · 2.1.310 – update ready")) {
  throw new Error("the runner behind the newest wears no amber update line: " + row.textContent);
}
// The newest version wears a plain span of its own, at the table's weight:
// with two runners on two versions the column must not bold the whole cell.
const newest = byTag(row, "span").find((s) => hasText(s, "qa-p2 · 2.1.353") && !cls(s).includes("harnesses-behind"));
if (!newest) throw new Error("the newest version wears no plain span: " + row.textContent);
// The defaults wear the engine's format under a de locale.
if (!hasText(row, "Thinking max 8,000")) throw new Error("the row does not show the thinking default: " + row.textContent);
if (hasText(row, "Thinking max 8.000")) throw new Error("the defaults wear the owner's locale: " + row.textContent);
if (!hasText(row, "in use")) throw new Error("the row does not show the harness is in use");
const cells = byTag(row, "td");
if (cells[3].textContent.trim() !== "4") throw new Error("the agents cell does not read 4: " + cells[3].textContent);
// The planned harnesses: greyed rows that say so and open nothing.
const planned = byTag(table, "tr").filter((t) => cls(t).includes("dim"));
if (planned.length !== 3) throw new Error("there are " + planned.length + " planned rows, not 3");
for (const p of planned) {
  if (!hasText(p, "not in any image yet")) throw new Error("a planned row does not say so: " + p.textContent);
  if (!hasText(p, "planned")) throw new Error("a planned row wears no planned pill: " + p.textContent);
  if (cls(p).includes("navrow")) throw new Error("a planned row opens like a row: " + cls(p));
}
const pcells = byTag(planned[0], "td");
if (pcells[3].textContent.trim() !== "0") throw new Error("a planned row's agents cell does not read 0: " + pcells[3].textContent);
planned[0].click();
if (globalThis.location.hash !== "#/harnesses/claude-code") throw new Error("a planned row opened a harness: " + globalThis.location.hash);
console.log("OK");
`

// TestHarnessDetailSavesBudget checks the Claude Code detail's Settings
// tab: the thinking budget form wears the saved value, a clean form does
// not save, 6000 writes the budget, and a value under the bound shows the
// bound and writes nothing.
func TestHarnessDetailSavesBudget(t *testing.T) {
	runViewTest(t, harnessDetailSaveBody, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

const harnessDetailSaveBody = `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const cat = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, maxOutputTokens: 32000,
      agents: [{ name: "worker-a", target: "local", thinkingTokens: 0 },
        { name: "worker-b", target: "qa-p2", thinkingTokens: 2048 }],
      versions: [{ runner: "local", image: "claude-code", version: "2.1.353" },
        { runner: "qa-p2", image: "claude-code", version: "2.1.310" }],
    },
  ],
};
const puts = [];
const said = [];
const crumbs = [];
const api = async (method, path, body) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(cat));
  const mPut = /^\/api\/harness-catalog\/([^/]+)$/.exec(path);
  if (method === "PUT" && mPut) {
    puts.push(body);
    const h = cat.harnesses.find((x) => x.name === mPut[1]);
    if (h && body && typeof body.thinkingTokens === "number") h.thinkingTokens = body.thinkingTokens;
    if (h && body && typeof body.maxOutputTokens === "number") h.maxOutputTokens = body.maxOutputTokens;
    return JSON.parse(JSON.stringify(cat));
  }
  if (method === "POST" && path === "/api/check") return { valid: true, risk: "safe", errors: [], explain: [] };
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: (m) => said.push(m),
  crumb: (label) => crumbs.push(label),
  fail: (err) => { throw err; },
};

await harnessPage(ui, "claude-code");
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
const panel = (i) => root.childNodes[i];
const budgetInput = () => {
  const s = panel(1);
  return byTag(s, "input").find((i) => i.getAttribute("type") === "number") || byTag(s, "input")[0];
};
const saveBtn = () => byTag(panel(1), "button").find((b) => b.textContent === "Save");

const headEl = root.childNodes[0].childNodes[0];
const h1 = byTag(headEl, "h1")[0];
if (!h1 || h1.textContent !== "Claude Code") throw new Error("the head is not titled Claude Code: " + (h1 && h1.textContent));

const settings = panel(1);
if (!hasText(settings, "What it may do")) throw new Error("the settings tab has no 'What it may do' card");
if (!hasText(settings, "not rights")) throw new Error("the card does not say the budget changes no rights");
if (!hasText(settings, "Schedules")) throw new Error("the save bar does not say schedules pick the change up");
if (!hasText(settings, "outside Anthropic")) throw new Error("the hint does not say the cap is for models outside Anthropic's API");
if (hasText(settings, "Local models honour it")) throw new Error("the vague 'Local models honour it' hint is still there");
if (!crumbs.some((c) => c === "Claude Code")) throw new Error("the crumb does not wear the display name: " + crumbs.join(" | "));

const input = budgetInput();
if (!input || input.value !== "8000") throw new Error("the budget field is not prefilled with 8000: " + (input && input.value));

saveBtn().click();
await settle();
if (puts.length !== 0) throw new Error("a clean form saved");

input.value = "6000";
input.fire("input");
saveBtn().click();
await settle();
if (puts.length !== 1) throw new Error("the save did not write: " + puts.length);
if (puts[0].thinkingTokens !== 6000) throw new Error("the PUT body is wrong: " + JSON.stringify(puts[0]));
if (!said.some((t) => t.indexOf("Claude Code") >= 0)) throw new Error("the save says nothing: " + said.join(" | "));

budgetInput().value = "500";
budgetInput().fire("input");
await settle();
const liveErr = byTag(panel(1), "div").find((d) => cls(d).includes("error-box"));
if (!liveErr) throw new Error("typing an out-of-bound budget shows no error until Save");
if (!hasText(liveErr, "1,024")) throw new Error("the live error does not name the bound: " + liveErr.textContent);
saveBtn().click();
await settle();
if (puts.length !== 1) throw new Error("the out-of-bound budget saved");

// The tabs: Settings, Versions with its amber update count, Used by (N).
const tabBtns = byTag(root, "button").filter((b) => cls(b).includes("tab"));
if (tabBtns.length !== 3) throw new Error("there are " + tabBtns.length + " tabs, not 3");
if (!tabBtns[1].textContent.startsWith("Versions")) throw new Error("the second tab is not Versions: " + tabBtns[1].textContent);
if (!byTag(tabBtns[1], "span").some((x) => cls(x).includes("pill") && x.textContent === "1 update")) throw new Error("the Versions tab wears no amber update count: " + tabBtns[1].textContent);
if (!tabBtns[2].textContent.startsWith("Used by (2)")) throw new Error("the third tab does not count the agents: " + tabBtns[2].textContent);

// The Run limits card: the output cap wears the saved value and saves with
// the thinking budget in one PUT.
if (!hasText(settings, "Run limits")) throw new Error("the settings tab has no Run limits card");
if (!hasText(settings, "defaults for every agent")) throw new Error("the Run limits card does not say it is a default");
const outInput = byTag(settings, "input").filter((i) => i.getAttribute("type") === "number")[1];
if (!outInput || outInput.value !== "32000") throw new Error("the output field is not prefilled with 32000: " + (outInput && outInput.value));
budgetInput().value = "6000";
budgetInput().fire("input");
outInput.value = "16000";
outInput.fire("input");
saveBtn().click();
await settle();
if (puts.length !== 2 || puts[1].maxOutputTokens !== 16000 || puts[1].thinkingTokens !== 6000) {
  throw new Error("the save did not write both levers: " + JSON.stringify(puts[puts.length - 1]));
}

// An empty output field is the default: it saves as 0, and the field wears
// the placeholder again after the save.
outInput.value = "";
outInput.fire("input");
saveBtn().click();
await settle();
if (puts.length !== 3 || puts[2].maxOutputTokens !== 0) {
  throw new Error("an empty output field did not save 0: " + JSON.stringify(puts[puts.length - 1]));
}
if (outInput.value !== "") throw new Error("the output field did not go back to its placeholder: " + outInput.value);

// The aside wears the engine's word on a bare harness: a Risk line under
// the title, and no head rule around it.
const aside = byTag(settings, "aside")[0];
if (!aside) throw new Error("the settings tab has no aside card");
if (!byTag(aside, "span").some((x) => cls(x).includes("pill") && x.textContent === "safe")) throw new Error("the aside wears no risk pill");
if (!hasText(aside, "Risk:")) throw new Error("the aside does not label the risk: " + aside.textContent);
if (byTag(aside, "div").some((d) => cls(d).includes("card-head"))) throw new Error("the aside wears a head rule");

// The Settings tab's third card: the versions on the runners, the newest
// in green and the runner behind it a link into the Versions tab.
if (!hasText(settings, "Versions on runners")) throw new Error("the settings tab has no Versions on runners card");
const vLink = byTag(settings, "a").find((a) => (a.textContent || "").startsWith("Update"));
if (!vLink) throw new Error("the runner behind the newest wears no Update link in the settings card");
if (vLink.getAttribute("href") !== "#/harnesses/claude-code/versions") throw new Error("the Update link does not open the Versions tab: " + vLink.getAttribute("href"));

// The output field shows the effective default while it is empty.
if (outInput.getAttribute("placeholder") !== "32,000") {
  throw new Error("the output field does not show the effective default: " + outInput.getAttribute("placeholder"));
}
if (!hasText(settings, "Claude Code's default is 32,000. The most one answer may reach.")) {
  throw new Error("the output hint does not say the default: " + settings.textContent);
}

// Both fields sit in a two-column grid, half width, not full width alone.
for (const f of [budgetInput(), outInput]) {
  const rowDiv = f.parent && f.parent.parent;
  if (!rowDiv || !cls(rowDiv).includes("row")) throw new Error("a field does not sit in a two-column row: " + (rowDiv && cls(rowDiv)));
  if (!cls(rowDiv.parent).includes("form-stack")) throw new Error("the row is not inside the card's form");
}

// The Used by tab is a table: the agent, where it runs, and its own
// settings; a row opens the agent.
tabBtns[2].click();
await settle();
const usedBy = panel(3);
if (usedBy.hidden) throw new Error("the Used by tab did not open");
if (!byTag(usedBy, "table")) throw new Error("the Used by tab has no table: " + usedBy.textContent);
if (!hasText(usedBy, "worker-a") || !hasText(usedBy, "worker-b")) throw new Error("the Used by tab does not name its agents: " + usedBy.textContent);
if (!hasText(usedBy, "uses harness")) throw new Error("an agent without its own budget does not say it uses the harness: " + usedBy.textContent);
if (!hasText(usedBy, "thinking 2,048")) throw new Error("an agent with its own budget does not show it: " + usedBy.textContent);
const usedRows = byTag(usedBy, "tr").filter((t) => cls(t).includes("navrow"));
if (usedRows.length !== 2) throw new Error("the Used by tab has " + usedRows.length + " rows, not 2");
usedRows[0].click();
if (globalThis.location.hash !== "#/agent/worker-a") throw new Error("a Used by row does not open its agent: " + globalThis.location.hash);

// The Versions tab: the newest wears a green pill, the runner behind it an
// Update button that phase 3 will wake - disabled until then.
tabBtns[1].click();
await settle();
const versPanel = panel(2);
if (!byTag(settings, "span").some((x) => cls(x).includes("ok-text") && x.textContent === "newest")) throw new Error("the settings card's newest wears no green text: " + settings.textContent);
if (byTag(settings, "span").some((x) => cls(x).includes("pill") && x.textContent === "newest")) throw new Error("the settings card's newest still wears a pill");
if (!byTag(versPanel, "span").some((x) => cls(x).includes("muted") && x.textContent === "newest")) throw new Error("the versions tab's newest wears no muted newest: " + versPanel.textContent);
if (!byTag(versPanel, "span").some((x) => cls(x).includes("pill") && x.textContent === "ready")) throw new Error("the versions tab's healthy row wears no ready pill: " + versPanel.textContent);
if (byTag(versPanel, "span").some((x) => cls(x).includes("pill") && (x.textContent === "update ready" || x.textContent === "newest"))) throw new Error("the State column repeats the Update column: " + versPanel.textContent);
const updMenus = byTag(versPanel, "button").filter((b) => (b.getAttribute("aria-label") || "").startsWith("More for "));
if (updMenus.length !== 2) throw new Error("the versions rows wear " + updMenus.length + " menus, not 2");
const upd = byTag(versPanel, "button").find((b) => /update/i.test(b.textContent || ""));
if (!upd) throw new Error("the runner behind the newest wears no Update button: " + versPanel.textContent);
if (upd.getAttribute("disabled") !== null) throw new Error("the Update button is not live");
console.log("OK");
`

// TestHarnessDetailVersionsReadOnly checks the Versions tab is read-only
// in phase 2: it lists the runner, image and version each runner carries,
// offers no update action, and a blue box says how to update today.
func TestHarnessDetailVersionsReadOnly(t *testing.T) {
	runViewTest(t, harnessDetailVersionsBody, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

const harnessDetailVersionsBody = `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
// The dialog the delete asks through: the stub's default answers null, and
// a page that asks must be given one to ask into.
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const cat = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, agents: [],
      versions: [{ runner: "local", image: "claude-code", version: "2.1.353" },
        { runner: "hcc-dev", image: "claude-code", version: "2.1.310", prev: "2.1.309" },
        { runner: "qa-p2", image: "claude-code", version: "2.1.352", prev: "2.1.353" }],
    },
  ],
};
const api = async (method, path, body) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(cat));
  if (path === "/api/runners") return [
    { name: "local", status: { target: "local" } },
    { name: "hcc-dev", status: { target: "server:hcc-dev" } },
    { name: "qa-p2", status: { target: "local",
      harnessUpdates: { "claude-code": { state: "building", phase: "fetching packages",
        at: new Date(Date.now() - 5 * 60 * 1000).toISOString() } },
      harnessUpdateEvents: [{ at: "2026-12-21T15:03:30", by: "codex", image: "claude-code", from: "2.1.353", to: "2.1.352", state: "ready" }] } },
  ];
  if (path === "/api/harness-registry/claude-code") return { version: "2.1.353", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  if (path === "/api/harness-catalog/claude-code/update" && method === "POST") { globalThis.__upd = body; return {}; }
  if (/^\/api\/runners\/[^/]+\/images\/[^/]+\/kept$/.test(path)) return [
    { version: "2.1.309", size: 1200000000, builtAt: "2026-12-20T10:00:00Z" },
    { version: "2.1.310", current: true, size: 1300000000 },
  ];
  if (method === "DELETE" && /\/kept\//.test(path)) { globalThis.__del = path; return { freed: 1200000000 }; }
  throw new Error("unexpected call " + method + " " + path);
};
globalThis.onShowModal = (d) => { globalThis.__dialog = d; };
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};

await harnessPage(ui, "claude-code");
await settle();
const root = globalThis.__page;
const panel = (i) => root.childNodes[i];
const clickTab = (name) => {
  const b = byTag(root, "button").find((x) => cls(x).includes("tab") && (x.textContent || "").startsWith(name));
  if (!b) throw new Error("no " + name + " tab");
  b.click();
};
clickTab("Versions");
const versions = panel(2);
if (versions.hidden) throw new Error("the Versions tab did not open");
if (globalThis.location.hash !== "#/harnesses/claude-code/versions") throw new Error("clicking Versions did not put the tab in the address: " + globalThis.location.hash);
// The registry box: the newest release the npm registry names, and the
// update policy wearing its disabled face until phase 3.
if (!hasText(versions, "Newest release: 2.1.353")) throw new Error("the registry box does not name the newest release: " + versions.textContent);
if (!hasText(versions, "Released 2026-12-19")) throw new Error("the registry box does not say when it landed");
if (!hasText(versions, "Update policy")) throw new Error("the box has no update policy");
if (!byTag(versions, "span").some((x) => (x.getAttribute("title") || "") === "sha512-abcdef0123456789")) {
  throw new Error("the short checksum wears no full-hash title");
}
const policy = byTag(versions, "select")[0];
if (!policy || policy.getAttribute("disabled") !== null) throw new Error("the update policy is disabled");
if (![...policy.childNodes].map((o) => o.textContent).join("|").includes("Always newest, when idle")) throw new Error("the policy options are not the mockup's");
if (![...policy.childNodes].map((o) => o.textContent).join("|").includes("Stay on this version")) throw new Error("the policy options are not the mockup's");
if (!hasText(versions, "Checks start in a later release.")) throw new Error("the box does not say when the checks start");
// The rows: the runner with its kind, the version, the state pill.
if (!hasText(versions, "This Mac")) throw new Error("the local row does not wear its kind");
if (!hasText(versions, "Linux")) throw new Error("the ssh row does not wear its kind");
const pills = byTag(versions, "span").filter((x) => cls(x).includes("pill"));
if (!byTag(versions, "span").some((x) => cls(x).includes("muted") && x.textContent === "newest")) throw new Error("the newest row wears no muted newest: " + versions.textContent);
if (!pills.some((x) => x.textContent === "ready")) throw new Error("the healthy rows wear no ready pill: " + versions.textContent);
if (pills.some((x) => x.textContent === "update ready" || x.textContent === "newest")) throw new Error("the State column repeats the Update column: " + versions.textContent);
// The ⋯ menu: a bordered square button per row; the newest row offers no
// update, the row behind offers it disabled until phase 3, and the image
// details are live on both.
const menus = byTag(versions, "button").filter((b) => (b.getAttribute("aria-label") || "").startsWith("More for "));
if (menus.length !== 3) throw new Error("the rows wear " + menus.length + " menus, not 3");
// The row with a build in flight wears the phase and the minutes.
if (!pills.some((x) => x.textContent === "building")) throw new Error("the updating row wears no building pill");
if (!hasText(versions, "fetching packages · 5 min")) throw new Error("the building row does not wear phase and minutes: " + versions.textContent);
// The update log names who moved the image, when, from which to which.
if (!hasText(versions, "Update log")) throw new Error("the tab has no update log");
if (!hasText(versions, "codex")) throw new Error("the update log does not name who: " + versions.textContent);
if (!hasText(versions, "2.1.353 → 2.1.352")) throw new Error("the update log does not name the move: " + versions.textContent);
if (!cls(menus[0]).includes("button")) throw new Error("the menu trigger is not the bordered button");
// The update is a button in the row: the newest row wears none, the two
// rows behind wear one each.
const updateBtns = byTag(versions, "button").filter((b) => /update/i.test(b.textContent || ""));
if (updateBtns.length !== 1) throw new Error("the rows wear " + updateBtns.length + " update buttons, not 1: the newest and the building rows wear none");
menus[0].click();
const newestItems = byTag(document.body, "button").filter((b) => cls(b).includes("row-menu-item"));
if (newestItems.length !== 3) throw new Error("the newest row's menu wears " + newestItems.length + " items, not 3");
if (!newestItems[2].textContent.includes("Delete old versions…")) throw new Error("the menu has no delete: " + newestItems[2].textContent);
if (newestItems[2].getAttribute("disabled") === null) throw new Error("the delete of a row with nothing kept is not disabled");
// The row behind keeps an older image: its delete is live, and asking
// names the version and the space the delete frees.
menus[1].click();
const items = byTag(document.body, "button").filter((b) => cls(b).includes("row-menu-item"));
if (items.length !== 3) throw new Error("the menu wears " + items.length + " items, not 3");
if (items[2].getAttribute("disabled") !== null) throw new Error("the delete is not live on a row that keeps an older image");
items[2].click();
await settle();
const dlg = globalThis.__dialog;
if (!dlg || !dlg.textContent.includes("2.1.309")) throw new Error("the delete does not name the version: " + (dlg && dlg.textContent));
if (!dlg.textContent.includes("1.2 GB")) throw new Error("the delete does not name the space: " + (dlg && dlg.textContent));
const keep = byTag(dlg, "button").find((b) => (b.textContent || "") === "Keep");
if (!keep) throw new Error("the delete dialog has no way to keep");
keep.click();
// The roll back lives under the row, behind the toggle.
const toggle = byTag(versions, "button").find((b) => (b.textContent || "").startsWith("▸"));
if (!toggle) throw new Error("the row with an older image wears no toggle");
toggle.click();
await settle();
const back = byTag(versions, "button").find((b) => (b.textContent || "") === "Roll back");
if (!back) throw new Error("the expanded row has no roll back: " + versions.textContent);
back.click();
await settle();
if (!globalThis.__upd || globalThis.__upd.action !== "rollback" || globalThis.__upd.runner !== "hcc-dev") {
  throw new Error("the roll back asked for " + JSON.stringify(globalThis.__upd));
}
// The updating row wears no update button, and its delete waits on the
// build and says so.
const menus2 = byTag(versions, "button").filter((b) => (b.getAttribute("aria-label") || "").startsWith("More for "));
if (updateBtns.length !== 1) throw new Error("the updating row grew an update button");
menus2[2].click();
const p2items = byTag(document.body, "button").filter((b) => cls(b).includes("row-menu-item"));
if (p2items[2].getAttribute("disabled") === null) throw new Error("the updating row's delete is not disabled");
if ((p2items[2].getAttribute("title") || "").indexOf("building") < 0) {
  throw new Error("the updating row's delete does not say why: " + p2items[2].getAttribute("title"));
}
// The what-an-update-does box at the bottom, and the old one gone.
if (!hasText(versions, "What an update does")) throw new Error("the tab has no what-an-update-does box");
if (hasText(versions, "Updating a harness")) throw new Error("the old update box is still there");

// A deep link to the tab opens it without a click, so back and forward can
// walk to it: the page reads the tab the address names.
globalThis.__page = null;
await harnessPage(ui, "claude-code", "versions");
await settle();
const deep = globalThis.__page;
if (!deep) throw new Error("the deep link showed no page");
if (deep.childNodes[1].hidden !== true) throw new Error("the Settings panel is showing on a Versions deep link");
if (deep.childNodes[2].hidden !== false) throw new Error("a Versions deep link did not open Versions");
console.log("OK");
`

// TestHarnessVersionsLegacyImageOffersUpdate checks the row of an image
// built before versions were recorded: the plain line that says why it has
// no version, and an Update in its ⋯ menu. The image has no version to
// compare against, so an update is always available for it - even when the
// registry cannot be reached to name the version - and the row must not
// claim to be the newest.
func TestHarnessVersionsLegacyImageOffersUpdate(t *testing.T) {
	runViewTest(t, harnessLegacyVersionsBody, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

const harnessLegacyVersionsBody = `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const cat = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, agents: [],
      versions: [{ runner: "local", image: "claude-code", version: "", manifest: false }],
    },
  ],
};
const api = async (method, path, body) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(cat));
  if (path === "/api/runners") return [{ name: "local", status: { target: "local" } }];
  if (path === "/api/harness-registry/claude-code") throw new Error("registry unreachable");
  if (path === "/api/harness-catalog/claude-code/update" && method === "POST") { globalThis.__upd = body; return {}; }
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};

await harnessPage(ui, "claude-code");
await settle();
const root = globalThis.__page;
const panel = (i) => root.childNodes[i];
const clickTab = (name) => {
  const b = byTag(root, "button").find((x) => cls(x).includes("tab") && (x.textContent || "").startsWith(name));
  if (!b) throw new Error("no " + name + " tab");
  b.click();
};
clickTab("Versions");
const versions = panel(2);
if (versions.hidden) throw new Error("the Versions tab did not open");
if (!hasText(versions, "unknown (built before versions were recorded)")) {
  throw new Error("the legacy row does not say why it has no version: " + versions.textContent);
}
if (!hasText(versions, "Newest release: not reachable")) {
  throw new Error("the unreachable registry is not said: " + versions.textContent);
}
if (byTag(versions, "span").some((x) => cls(x).includes("pill") && x.textContent === "newest")) {
  throw new Error("the legacy row claims to be the newest: " + versions.textContent);
}
const upd = byTag(versions, "button").find((b) => /update/i.test(b.textContent || ""));
if (!upd) throw new Error("the legacy row offers no update: " + versions.textContent);
if (upd.getAttribute("disabled") !== null) throw new Error("the update is not live");
upd.click();
await settle();
if (!globalThis.__upd || globalThis.__upd.runner !== "local") {
  throw new Error("the update asked for " + JSON.stringify(globalThis.__upd));
}
console.log("OK");
`

// TestHarnessVersionsLeavesBuildingWhenTheRunnerFails checks the Versions
// page follows the runner while an update is in flight, without a reload:
// building gives way to failed and its reason, and then to the state the
// runner reports when the build ends. The page re-reads the runners every
// couple of seconds while any row builds, and stops when nothing builds.
func TestHarnessVersionsLeavesBuildingWhenTheRunnerFails(t *testing.T) {
	runViewTest(t, harnessVersionsFailBody, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

const harnessVersionsFailBody = `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const cat = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, agents: [],
      versions: [{ runner: "doomed", image: "claude-code", version: "2.1.352" },
        { runner: "happy", image: "claude-code", version: "2.1.352" }],
    },
  ],
};
// Each runner builds once: "doomed" fails, "happy" ends ready. The page
// must follow both without a reload.
const reads = { doomed: 0, happy: 0 };
const upd = (state) => state === "building"
  ? { state: "building", phase: "fetching packages", at: new Date().toISOString() }
  : state === "failed"
    ? { state: "failed", detail: "docker was not found on the runner's PATH", at: new Date().toISOString() }
    : { state: "ready", at: new Date().toISOString() };
const stateOf = (name) => {
  reads[name]++;
  if (name === "doomed") return reads[name] === 1 ? "building" : "failed";
  return reads[name] === 1 ? "building" : "ready";
};
const api = async (method, path, body) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(cat));
  if (path === "/api/runners") {
    return ["doomed", "happy"].map((name) => ({
      name, status: { target: "local", harnessUpdates: { "claude-code": upd(stateOf(name)) } },
    }));
  }
  if (path === "/api/harness-registry/claude-code") return { version: "2.1.353", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};

await harnessPage(ui, "claude-code");
await settle();
const root = globalThis.__page;
const panel = (i) => root.childNodes[i];
const clickTab = (name) => {
  const b = byTag(root, "button").find((x) => cls(x).includes("tab") && (x.textContent || "").startsWith(name));
  if (!b) throw new Error("no " + name + " tab");
  b.click();
};
clickTab("Versions");
const versions = panel(2);
if (versions.hidden) throw new Error("the Versions tab did not open");
if (!hasText(versions, "building")) throw new Error("the row does not wear building: " + versions.textContent);
if (!hasText(versions, "fetching packages")) throw new Error("the building row wears no phase: " + versions.textContent);
if (!/fetching packages · \d+ s/.test(versions.textContent)) throw new Error("the first minute does not count in seconds: " + versions.textContent);
// The runner reports failed on the next read; the page must follow.
const wait = async (want, re) => {
  for (let i = 0; i < 80; i++) {
    const text = versions.textContent;
    if (want(text)) return text;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error("the page never reached " + re + ": " + versions.textContent);
};
await wait((t) => t.includes("failed") && t.includes("docker was not found on the runner's PATH"), "failed");
// Then the other build ends and the runner reports ready; the page must
// follow it without a reload, and no row may still wear building.
await wait((t) => t.includes("ready") && !t.includes("building"), "ready");
console.log("OK");
`

// TestHarnessVersionsPollStopsWithThePage checks the poll does not outlive
// the view that armed it: once the page is off the document, no further
// read of the runners happens.
func TestHarnessVersionsPollStopsWithThePage(t *testing.T) {
	runViewTest(t, harnessVersionsDetachBody, map[string]string{"HARNESSES_JS": "harnesses.js"})
}

const harnessVersionsDetachBody = `
const { harnessPage } = await import(new URL("__HARNESSES_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const cat = {
  harnesses: [
    {
      name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, agents: [],
      versions: [{ runner: "local", image: "claude-code", version: "2.1.352" }],
    },
  ],
};
let reads = 0;
const api = async (method, path, body) => {
  if (path === "/api/harness-catalog" && method === "GET") return JSON.parse(JSON.stringify(cat));
  if (path === "/api/runners") {
    reads++;
    return [{ name: "local", status: { target: "local", harnessUpdates: { "claude-code": {
      state: "building", phase: "fetching packages", at: new Date().toISOString() } } } }];
  }
  if (path === "/api/harness-registry/claude-code") return { version: "2.1.353", released: "2026-12-19", checksum: "sha512-abcdef0123456789" };
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: () => {},
  fail: (err) => { throw err; },
};

await harnessPage(ui, "claude-code");
await settle();
const root = globalThis.__page;
const panel = (i) => root.childNodes[i];
const clickTab = (name) => {
  const b = byTag(root, "button").find((x) => cls(x).includes("tab") && (x.textContent || "").startsWith(name));
  if (!b) throw new Error("no " + name + " tab");
  b.click();
};
clickTab("Versions");
const versions = panel(2);
if (!hasText(versions, "building")) throw new Error("the row does not wear building: " + versions.textContent);
// The page leaves the document: the poll must stop with it.
Object.defineProperty(versions, "isConnected", { value: false, configurable: true });
await new Promise((r) => setTimeout(r, 3000));
if (reads !== 1) throw new Error("the poll outlived the page: " + reads + " reads");
console.log("OK");
`

// TestNetworkPageLists checks the Network page as the system's list wears
// it: the head with its add button, the strip of numbers (policies, the
// host names they cover, the ones in the person's own network), and the
// table of policies - their hosts in full, never cut, a port wearing its
// number, the used-by count or "not attached" - with the row's ⋯ holding
// Change and Remove, and the Used filter narrowing the rows.
func TestNetworkPageLists(t *testing.T) {
	runViewTest(t, networkBody, map[string]string{"NETWORK_JS": "network.js"})
}

const networkBody = `
const { networkView } = await import(new URL("__NETWORK_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

const POLICIES = [
  { name: "github", description: "GitHub: the site, its API and downloads",
    hosts: ["github.com", "api.github.com", "codeload.github.com", "objects.githubusercontent.com", "raw.githubusercontent.com"].map((host) => ({ host })),
    usedBy: ["daily-report", "tree-version"] },
  { name: "python-packages", description: "Python packages from PyPI (pip)",
    hosts: [{ host: "pypi.org" }, { host: "files.pythonhosted.org" }], usedBy: [] },
  { name: "nas", hosts: [{ host: "nas.lan", ports: [8443] }], private: true, usedBy: ["backup-report"] },
];
const api = async (method, path) => {
  if (path === "/api/policies" && method === "GET") return { policies: POLICIES.map((p) => ({ ...p })) };
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: () => {},
  fail: (err) => { throw err; },
  badge: (t) => h("span", { class: "badge" }, String(t)),
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await networkView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");

// The head: the title and the add button at its right.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Network") throw new Error("the head is not titled Network");
if (!byTag(head, "button").some((b) => b.textContent === "+ Add policy")) throw new Error("the head has no add button");

// The strip: three policies, eight host names between them, one in the
// person's own network.
const stats = root.childNodes[1];
const vals = byTag(stats, "b").map((b) => b.textContent);
if (vals.join("/") !== "3/8/1") throw new Error("the stats read " + vals.join("/"));
for (const sub of ["2 attached to agents", "names only, never addresses", "policy reaches your own network"]) {
  if (!hasText(stats, sub)) throw new Error("the stats miss " + sub);
}

// The table: every host in full, the port wearing its number, and the
// used-by count or the quiet word.
const table = root.childNodes[2];
const rows = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (rows.length !== 3) throw new Error("there are " + rows.length + " policy rows, not 3");
const github = rows[0];
// The chip cap: three hosts in the cell, the rest behind "+2 more", which
// opens the whole list - the column keeps its width, the list stays whole.
const ghTags = byTag(github, "span").filter((x) => cls(x) === "agent-tag").map((x) => x.textContent);
if (ghTags.length !== 3) throw new Error("the github row wears " + ghTags.length + " host chips, not 3");
const ghMore = byTag(github, "button").find((b) => cls(b).includes("chip-more"));
if (!ghMore || ghMore.textContent !== "+2 more") throw new Error("the github row has no +2 more button");
ghMore.click();
if (!dialog.open) throw new Error("+2 more did not open the list");
if (byTag(dialog, "span").filter((x) => cls(x) === "agent-tag").length !== 5) throw new Error("the opened list is not whole");
if (byTag(dialog, "input").length) throw new Error("a five-host list is too short to search");
dialog.close();
if (!hasText(github, "GitHub: the site, its API and downloads")) throw new Error("the github row has no description");
if (!hasText(github, "2 agents")) throw new Error("the github row does not count its agents");
const nas = rows[2];
if (!hasText(nas, "nas.lan:8443")) throw new Error("the port is not in the host");
if (!hasText(nas, "own network")) throw new Error("the private policy does not say so");
if (!hasText(rows[1], "not attached")) throw new Error("the unused policy does not say so");

// The row's menu holds Change and Remove; Change opens the dialog. The
// list is a layer on the body, never inside the table's card.
const dots = byTag(table, "button").filter((b) => cls(b) === "row-menu");
if (dots.length !== 3) throw new Error("there are " + dots.length + " row menus, not 3");
dots[0].click();
const pop = document.body.querySelectorAll(".row-pop-layer")[0];
if (!pop) throw new Error("the row menu did not open");
if (!byTag(pop, "button").some((b) => b.textContent === "Change") || !byTag(pop, "button").some((b) => b.textContent === "Remove")) {
  throw new Error("the row menu has no Change and Remove");
}
byTag(pop, "button").find((b) => b.textContent === "Change").click();
if (!dialog.open || !hasText(dialog, "Change github")) throw new Error("Change did not open the dialog");
if (document.body.querySelectorAll(".row-pop-layer").length) throw new Error("the menu stayed open after Change");
dialog.close();

// The Used filter narrows the rows to the ones no agent carries.
byTag(table, "button").find((b) => b.getAttribute("aria-label") === "Used:").click();
byTag(table, "button").find((b) => b.textContent === "unused").click();
const kept = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (kept.length !== 1 || !hasText(kept[0], "python-packages")) throw new Error("the Used filter kept " + kept.length);

// And the search box finds a policy by the hosts it names.
byTag(table, "button").find((b) => b.textContent === "all").click();
const search = byTag(table, "input").find((i) => i.getAttribute("placeholder") === "Search policies…");
search.value = "pypi";
search.fire("input");
const found = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (found.length !== 1 || !hasText(found[0], "python-packages")) throw new Error("the search found " + found.length);
console.log("OK");
`

func TestCredentialsPageLists(t *testing.T) {
	runViewTest(t, credentialsBody, map[string]string{"CREDENTIALS_JS": "credentials.js"})
}

// rowMenuBody checks the row menu's own contract, component by component:
// the list is a layer on the body and never inside the row (the rows sit
// in cards that clip their overflow, and a clipped menu is a menu a person
// cannot finish); the items are plain rows that wear their glyph, the
// destructive ones after a divider and in the destructive colour; the
// arrows walk them, Enter runs one, Escape, a press outside and a scroll
// close it; the focus goes back to the trigger; and the place keeps the
// list inside the viewport - below the button with its right edge on the
// button's, flipped above when there is no room, shifted left when the
// button sits at the edge.
const rowMenuBody = `
const { rowMenu } = await import(new URL("__COMPONENTS_JS__"));

let opened = 0;
const items = [
  { label: "Open", icon: "external", fn: () => { opened += 1; } },
  { label: "Stop", icon: "stop", danger: true, fn: () => { opened += 10; } },
  { label: "Remove", icon: "trash", danger: true, fn: () => { opened += 100; } },
];
const wrap = rowMenu(h, "web-01", items);
const btn = wrap.childNodes[0];
if (btn.getAttribute("aria-label") !== "More for web-01") throw new Error("the trigger does not name its row");

const layer = () => document.body.querySelectorAll(".row-pop-layer")[0];
const fire = (k, ev) => { for (const fn of document.listeners[k] || []) fn(ev); };
const esc = () => fire("keydown", { key: "Escape", preventDefault() {} });

// Nothing lives inside the row until the menu opens.
if (wrap.querySelectorAll(".row-pop-layer").length) throw new Error("the list lives inside the row");

// Opening lifts the list onto the body.
btn.click();
const pop = layer();
if (!pop) throw new Error("the menu did not open");
if (!btn.classList.contains("open")) throw new Error("the trigger does not say the menu is open");
const kids = pop.childNodes;
if (kids.length !== 4) throw new Error("the list has " + kids.length + " children, not 4");
if (kids[1].className !== "row-pop-div") throw new Error("there is no divider before the destructive rows");
const itemBtns = pop.querySelectorAll(".row-menu-item");
if (itemBtns.length !== 3) throw new Error("the list has " + itemBtns.length + " items, not 3");
if (itemBtns.map((b) => b.textContent).join("|") !== "Open|Stop|Remove") {
  throw new Error("the items are wrong: " + itemBtns.map((b) => b.textContent).join("|"));
}
if (itemBtns[0].classList.contains("danger")) throw new Error("Open wears the destructive colour");
if (!itemBtns[1].classList.contains("danger") || !itemBtns[2].classList.contains("danger")) {
  throw new Error("Stop and Remove are not destructive");
}
if (itemBtns.some((b) => b.getAttribute("role") !== "menuitem")) throw new Error("the items are not menu items");
// Every item wears its glyph.
if (pop.querySelectorAll(".row-menu-ico").length !== 3) throw new Error("an item has no glyph");
// The panel takes the focus and nothing is marked: a menu opened by mouse
// shows no selection, as the reference menus do, and the keyboard's ring
// stays a keyboard thing.
if (document.activeElement !== pop) throw new Error("the panel does not take the focus");
if (itemBtns.some((b) => b.classList.contains("sel"))) throw new Error("an item is marked before any arrow key");

// The arrows mark and walk: down from an unmarked list takes the first
// item, up takes the last, and from there they walk.
fire("keydown", { key: "ArrowDown", preventDefault() {} });
if (!itemBtns[0].classList.contains("sel") || document.activeElement !== itemBtns[0]) {
  throw new Error("ArrowDown did not mark the first item");
}
fire("keydown", { key: "ArrowDown", preventDefault() {} });
if (!itemBtns[1].classList.contains("sel") || document.activeElement !== itemBtns[1]) {
  throw new Error("ArrowDown did not walk to Stop");
}
fire("keydown", { key: "ArrowUp", preventDefault() {} });
if (!itemBtns[0].classList.contains("sel")) throw new Error("ArrowUp did not walk back");

// Enter runs the chosen item, closes the list and gives the focus back.
fire("keydown", { key: "Enter", preventDefault() {} });
if (opened !== 1) throw new Error("Enter did not run the item: " + opened);
if (layer()) throw new Error("Enter left the list open");
if (document.activeElement !== btn) throw new Error("the focus did not go back to the trigger");
if (btn.classList.contains("open")) throw new Error("the trigger still says open");

// Escape closes without running anything.
btn.click();
if (!layer()) throw new Error("the menu did not reopen");
esc();
if (layer()) throw new Error("Escape left the list open");
if (opened !== 1) throw new Error("Escape ran an item");

// A press inside the list keeps it open; a press outside closes it. (The
// items of the reopened menu are new elements: the ones from the first
// opening belong to a list that is gone.)
btn.click();
fire("keydown", { key: "ArrowUp", preventDefault() {} });
if (!layer().querySelectorAll(".row-menu-item")[2].classList.contains("sel")) {
  throw new Error("ArrowUp from an unmarked list did not mark the last item");
}
fire("pointerdown", { target: layer().querySelectorAll(".row-menu-item")[0] });
if (!layer()) throw new Error("a press inside the list closed it");
fire("pointerdown", { target: document.createElement("div") });
if (layer()) throw new Error("a press outside did not close the list");

// So does scrolling: the list is placed from the button's box, and a
// scrolled page moves that box out from under it.
btn.click();
fire("scroll", {});
if (layer()) throw new Error("scrolling did not close the list");

// Opening a second menu closes the first: two lists at once is two
// answers to one question.
const wrap2 = rowMenu(h, "web-02", items);
const btn2 = wrap2.childNodes[0];
btn.click();
btn2.click();
if (document.body.querySelectorAll(".row-pop-layer").length !== 1) throw new Error("two menus are open at once");
document.body.querySelectorAll(".row-pop-layer")[0].querySelectorAll(".row-menu-item")[2].click();
if (opened !== 101) throw new Error("the wrong menu ran the item: " + opened);

// The place: below the button, its right edge on the button's.
globalThis.innerWidth = 1280;
globalThis.innerHeight = 800;
const create = document.createElement;
document.createElement = (tag) => {
  const e = create(tag);
  if (tag === "div") e._rect = { left: 0, top: 0, right: 220, bottom: 150, width: 220, height: 150 };
  return e;
};
btn._rect = { left: 300, top: 400, right: 328, bottom: 424, width: 28, height: 24 };
btn.click();
let p = layer();
if (!p) throw new Error("the menu did not open for the place check");
if (p.style.left !== "108px" || p.style.top !== "428px") {
  throw new Error("the menu opened at " + p.style.left + "," + p.style.top);
}
esc();
// No room below: it flips above the button.
globalThis.innerHeight = 500;
btn.click();
p = layer();
if (p.style.top !== "246px") throw new Error("the menu did not flip: top " + p.style.top);
esc();
// No room at the right either: it shifts left to stay inside.
globalThis.innerWidth = 250;
globalThis.innerHeight = 800;
btn.click();
p = layer();
if (p.style.left !== "22px") throw new Error("the menu did not shift inside: left " + p.style.left);
esc();
// A button at the very left edge keeps the list on screen.
btn._rect = { left: 0, top: 400, right: 28, bottom: 424, width: 28, height: 24 };
btn.click();
p = layer();
if (p.style.left !== "8px") throw new Error("the menu left the viewport: " + p.style.left);
esc();
document.createElement = create;
console.log("OK");
`

func TestRowMenuLayer(t *testing.T) {
	runViewTest(t, rowMenuBody, map[string]string{"COMPONENTS_JS": "components.js"})
}

// TestListRowGuard checks the row's navigation leaves its own controls
// alone: a click on the row's dots opens the menu and does not navigate,
// a click on the row's link navigates through the link and not through the
// row, and a click on the row's own body does navigate. The user's report
// was a row navigating from under its menu.
func TestListRowGuard(t *testing.T) {
	runViewTest(t, `
const { listTable, rowMenu } = await import(new URL("__COMPONENTS_JS__"));

const nav = [];
const table = listTable(h, {
  columns: [
    { key: "name", label: "Name", render: (r) => h("a", { class: "name-link", href: "#/x/" + r.name }, r.name) },
    { key: "state", label: "State", render: () => h("span", { class: "pill ok" }, "idle") },
    { key: "act", label: "", render: (r) => rowMenu(h, r.name, [{ label: "Open", icon: "external", fn: () => {} }]) },
  ],
  rows: [{ name: "web-01" }],
  onRow: (r) => nav.push(r.name),
});
const tr = table.el.querySelectorAll(".row")[0];
if (!tr) throw new Error("the list has no row");

// A click walks the target's own handlers and then the row's, stopping
// where a handler stops it - the way a browser walks the path.
const bubble = (target) => {
  const ev = { target, preventDefault() {}, stopPropagation() { ev.stopped = true; } };
  for (const fn of target.listeners.click || []) { fn(ev); if (ev.stopped) break; }
  if (!ev.stopped) for (const fn of tr.listeners.click || []) fn(ev);
};

const trg = tr.querySelectorAll(".row-menu")[0];
if (!trg) throw new Error("the row has no dots");
bubble(trg);
if (nav.length !== 0) throw new Error("the dots navigated the row: " + nav.join(","));
if (!document.body.querySelectorAll(".row-pop-layer")[0]) throw new Error("the dots did not open the menu");
bubble(trg);
if (document.body.querySelectorAll(".row-pop-layer")[0]) throw new Error("the dots did not close the menu");
if (nav.length !== 0) throw new Error("closing the menu navigated the row: " + nav.join(","));

// The row's own body navigates.
bubble(tr.childNodes[1]);
if (nav.join(",") !== "web-01") throw new Error("the row did not navigate: " + nav.join(","));

// The row's link navigates through the link, not through the row.
bubble(tr.querySelectorAll(".name-link")[0]);
if (nav.join(",") !== "web-01") throw new Error("the link navigated the row as well: " + nav.join(","));

// The navigating row wears the affordance: the nav class, a tab stop, and
// Enter opens it - while Enter that lands on the row's own control does not.
if (!tr.classList.contains("navrow")) throw new Error("the navigating row does not wear navrow");
if (tr.getAttribute("tabindex") !== "0") throw new Error("the navigating row is not a tab stop");
for (const fn of tr.listeners.keydown || []) fn({ key: "Enter", target: tr, preventDefault() {} });
if (nav.join(",") !== "web-01,web-01") throw new Error("Enter did not open the row: " + nav.join(","));
const linkEl = tr.querySelectorAll(".name-link")[0];
for (const fn of tr.listeners.keydown || []) fn({ key: "Enter", target: linkEl, preventDefault() {} });
if (nav.join(",") !== "web-01,web-01") throw new Error("Enter on the row's link navigated the row: " + nav.join(","));

// A row that does not navigate wears none of it.
const plain = listTable(h, { columns: [{ key: "name", label: "Name" }], rows: [{ name: "x" }] });
const ptr = plain.el.querySelectorAll(".row")[0];
if ((ptr.className || "").split(" ").includes("navrow")) throw new Error("a row that does not navigate wears navrow");
if (ptr.getAttribute("tabindex")) throw new Error("a row that does not navigate is a tab stop");
console.log("OK");
`, map[string]string{"COMPONENTS_JS": "components.js"})
}

// TestWebChipCap pins the chip cap: a cell wears at most three chips and a
// "+N more" that opens the whole list, and a list long enough to be worth
// searching wears a search in the dialog.
func TestWebChipCap(t *testing.T) {
	runViewTest(t, `
const { chipCap } = await import(new URL("__COMPONENTS_JS__"));
const cls = (el) => el.className || "";
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const ui = { h, say: () => {}, fail: (e) => { throw e; } };
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const chip = (x) => h("span", { class: "agent-tag" }, x);

// Three or fewer: the chips and no button at all.
const few = chipCap(h, ui, ["a", "b", "c"], chip, {});
if (byTag(few, "span").filter((x) => cls(x) === "agent-tag").length !== 3) throw new Error("three chips are not worn");
if (byTag(few, "button").length) throw new Error("a short list has no +N more");

// More than three: three chips and a button that opens the whole list.
const many = chipCap(h, ui, Array.from({ length: 12 }, (_, i) => "tool-" + i), chip,
  { title: "Tools", name: (x) => x });
if (byTag(many, "span").filter((x) => cls(x) === "agent-tag").length !== 3) throw new Error("the cell wears more than three chips");
const more = byTag(many, "button")[0];
if (more.textContent !== "+9 more") throw new Error("the button reads " + more.textContent);
more.click();
if (!dialog.open) throw new Error("+9 more did not open the list");
if (byTag(dialog, "span").filter((x) => cls(x) === "agent-tag").length !== 12) throw new Error("the opened list is not whole");
const search = byTag(dialog, "input")[0];
if (!search) throw new Error("a twelve-item list is worth searching");
search.value = "tool-1";
for (const fn of search.listeners.input || []) fn({});
if (byTag(dialog, "span").filter((x) => cls(x) === "agent-tag").length !== 3) throw new Error("the search did not narrow to tool-1, tool-10, tool-11");
console.log("OK");
`, map[string]string{"COMPONENTS_JS": "components.js"})
}

//nolint:gosec // the name says what the fixture holds; no credential is in it
const credentialsBody = `
const { credentialsView } = await import(new URL("__CREDENTIALS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

const ISO = new Date(Date.now() - 3600e3).toISOString();
const SECRETS = [
  { name: "db-password", kind: "secret", hosts: [], scheme: "", port: 0, header: "", prefix: "",
    runners: { "hcc-dev": "current", "hcc-dev2": "older" }, updated: ISO },
  { name: "gh-token", kind: "web", hosts: ["api.github.com"], scheme: "http", port: 443,
    header: "Authorization", prefix: "", runners: {}, updated: ISO },
];
const VARIABLES = [{ name: "DB_HOST", value: "db.lan", updated: ISO }];
const SETS = [{ name: "homelab", secrets: ["db-password"], variables: ["DB_HOST"], updated: ISO }];
const api = async (method, path) => {
  if (method !== "GET") throw new Error("unexpected call " + method + " " + path);
  if (path === "/api/credentials") return { credentials: SECRETS.map((c) => ({ ...c, runners: { ...c.runners } })) };
  if (path === "/api/variables") return { variables: VARIABLES.map((v) => ({ ...v })) };
  if (path === "/api/sets") return { sets: SETS.map((s) => ({ ...s })) };
  if (path === "/api/runners?status=false") return [{ name: "hcc-dev", ssh: "hcc-dev" }, { name: "hcc-dev2", ssh: "hcc-dev2" }];
  if (path === "/api/runners/hcc-dev/credentials") return { credentials: [{ name: "old-key", kind: "secret", hosts: [], runners: {}, updated: ISO }] };
  if (path === "/api/runners/hcc-dev2/credentials") return { credentials: [] };
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: () => {},
  fail: (err) => { throw err; },
  badge: (t) => h("span", { class: "badge" }, String(t)),
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await credentialsView(ui, "secrets");
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
if (!cls(root).includes("credentials-root")) throw new Error("the page does not wear the column: " + cls(root));

// The head: the title and the add button of the open tab.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Secrets & variables") throw new Error("the head is not titled");
if (!byTag(head, "button").some((b) => b.textContent === "+ New secret")) throw new Error("the head has no add button");

// The strip: two secrets, one variable, one set.
const stats = root.childNodes[1];
const vals = byTag(stats, "b").map((b) => b.textContent);
if (vals.join("/") !== "2/1/1") throw new Error("the stats read " + vals.join("/"));
for (const sub of ["write-only, never shown again", "shown as plain text", "members given in one step"]) {
  if (!hasText(stats, sub)) throw new Error("the stats miss " + sub);
}

// The tabs, and the secrets table: what each secret is used for, the copies
// on the runners with their state, and the plain-http secret in the warn tint.
const tabBar = root.childNodes[2];
const secretsPanel = root.childNodes[3];
const variablesPanel = root.childNodes[4];
const setsPanel = root.childNodes[5];
const table = secretsPanel.childNodes[0];
const legend = secretsPanel.childNodes[1];
const runnerBox = secretsPanel.childNodes[2];
const rows = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (rows.length !== 2) throw new Error("there are " + rows.length + " secret rows, not 2");
const db = rows[0];
if (!hasText(db, "The agent reads it")) throw new Error("the read secret does not say so");
// One chip per copy: the current one is the runner's name with a green dot
// in front and its state in the title; an older one is an amber chip that
// names the version gap, followed by the button that closes it.
const chips = byTag(db, "span").filter((s) => cls(s).includes("run-copy"));
if (chips.length !== 2) throw new Error("there are " + chips.length + " copy chips, not 2");
if (chips[0].textContent !== "hcc-dev") throw new Error("the current chip is not the runner's name: " + chips[0].textContent);
if (chips[0].getAttribute("title") !== "hcc-dev: current copy" || chips[0].getAttribute("aria-label") !== "hcc-dev: current copy") {
  throw new Error("the current chip does not say its state: " + chips[0].getAttribute("title"));
}
if (!byTag(chips[0], "span").some((s) => cls(s).includes("dot") && cls(s).includes("g"))) throw new Error("the current chip wears no green dot");
if (byTag(db, "span").some((s) => cls(s).includes("pill") && s.textContent === "current")) throw new Error("the current copy still wears a second pill");
if (chips[1].textContent !== "hcc-dev2 · older version") throw new Error("the older chip does not name the gap: " + chips[1].textContent);
if (!byTag(db, "button").some((b) => b.textContent === "copy now")) throw new Error("an older copy has no copy now");
// The legend explains the two chip shapes: its dot is the same green as the
// chips' dot and the older-version word wears the same amber.
if (!hasText(legend, "current copy · older version (amber): copy now updates it")) throw new Error("the legend is missing: " + legend.textContent);
if (!byTag(legend, "span").some((s) => cls(s).includes("dot") && cls(s).includes("g"))) throw new Error("the legend dot is not the chips' green");
if (!byTag(legend, "span").some((s) => cls(s).includes("text-warn"))) throw new Error("the legend's older version is not amber");
if (!hasText(db, "1 hour ago")) throw new Error("the row does not say when it changed");
const gh = rows[1];
if (!hasText(gh, "Added to requests to api.github.com")) throw new Error("the web secret does not name its hosts");
if (!byTag(gh, "span").some((s) => cls(s) === "risk-tag" && s.textContent === "unencrypted")) throw new Error("plain http is not in the warn tint");

// The runner-only list: a secret a runner holds but this page does not.
if (!hasText(runnerBox, "old-key") || !hasText(runnerBox, "hcc-dev")) throw new Error("the runner-only list is missing");
if (!byTag(runnerBox, "button").some((b) => b.textContent === "Remove from hcc-dev")) throw new Error("the runner-only row has no remove");

// The row's menu holds Edit and Remove; Edit opens the dialog. The list is
// a layer on the body, never inside the table's card.
const dots = byTag(table, "button").filter((b) => cls(b) === "row-menu");
if (dots.length !== 2) throw new Error("there are " + dots.length + " row menus, not 2");
dots[0].click();
const pop = document.body.querySelectorAll(".row-pop-layer")[0];
if (!pop) throw new Error("the row menu did not open");
if (!byTag(pop, "button").some((b) => b.textContent === "Edit") || !byTag(pop, "button").some((b) => b.textContent === "Remove")) {
  throw new Error("the row menu has no Edit and Remove");
}
byTag(pop, "button").find((b) => b.textContent === "Edit").click();
if (!dialog.open || !hasText(dialog, "Update secret db-password")) throw new Error("Edit did not open the dialog");
if (document.body.querySelectorAll(".row-pop-layer").length) throw new Error("the menu stayed open after Edit");
dialog.close();

// Copy now asks before touching the runner that holds the older copy.
byTag(db, "button").find((b) => b.textContent === "copy now").click();
if (!dialog.open || !hasText(dialog, "Copy db-password to hcc-dev2?")) throw new Error("copy now did not open its dialog");
dialog.close();

// The Kind filter narrows to the web secrets, and the search finds by name.
byTag(table, "button").find((b) => b.getAttribute("aria-label") === "Kind:").click();
byTag(table, "button").find((b) => b.textContent === "web requests").click();
let kept = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (kept.length !== 1 || !hasText(kept[0], "gh-token")) throw new Error("the Kind filter kept " + kept.length);
byTag(table, "button").find((b) => b.textContent === "all").click();
const search = byTag(table, "input").find((i) => i.getAttribute("placeholder") === "Search secrets…");
search.value = "db-";
search.fire("input");
kept = byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (kept.length !== 1 || !hasText(kept[0], "db-password")) throw new Error("the search found " + kept.length);

// The Variables tab: its own add button, its own table, the secrets panel away.
byTag(tabBar, "button").find((b) => b.textContent === "Variables").click();
if (!byTag(head, "button").some((b) => b.textContent === "+ New variable")) throw new Error("the head button did not follow the tab");
if (!secretsPanel.hidden || variablesPanel.hidden) throw new Error("the panels did not follow the tab");
if (history.url !== "#/credentials/variables") throw new Error("the tab did not deep-link: " + history.url);
const vrows = byTag(variablesPanel.childNodes[0], "tr").filter((t) => cls(t).includes("row"));
if (vrows.length !== 1 || !hasText(vrows[0], "DB_HOST") || !hasText(vrows[0], "db.lan")) throw new Error("the variable row is wrong");

// The Sets tab: the summary and the note that says what a set does.
byTag(tabBar, "button").find((b) => b.textContent === "Sets").click();
if (!byTag(head, "button").some((b) => b.textContent === "+ New set")) throw new Error("the head button did not follow the tab");
if (!hasText(setsPanel, "Choosing a set in an agent adds")) throw new Error("the sets note is missing");
const srows = byTag(setsPanel.childNodes[1], "tr").filter((t) => cls(t).includes("row"));
if (srows.length !== 1 || !hasText(srows[0], "Secret: db-password · Variable: DB_HOST")) throw new Error("the set summary is wrong");
console.log("OK");
`

func TestToolsPageLists(t *testing.T) {
	runViewTest(t, toolsBody, map[string]string{"TOOLS_JS": "tools.js"})
}

// TestToolsAgentsTab checks the Agents tab the way a deep link meets it:
// the library's five agents with no tools show at once (the table, not a
// blank), each row's Tools cell a muted "none" and its status a muted
// "nothing to install" with no pill, the Tool problems stat at 0 / "none",
// and the stat saying none ask for tools. An agent that does ask for tools
// on a runner that is not answering keeps the amber unknown, the reason and
// the count. With no agents at all the empty state shows instead of hiding
// with the table. A failed answer is shown - notice, table line and stat -
// and the next cycle asks again.
func TestToolsAgentsTab(t *testing.T) {
	runViewTest(t, toolsAgentsBody, map[string]string{"TOOLS_JS": "tools.js"})
}

const toolsAgentsBody = `
const { toolsView } = await import(new URL("__TOOLS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const settle = () => new Promise((r) => setTimeout(r, 0));
globalThis.location = { hash: "" };

const ISO = new Date(Date.now() - 60e3).toISOString();
const RUNNER = [{ name: "hcc-dev", ssh: "hcc-dev", status: {
  target: "hcc-dev", images: ["claude-code"], maxConcurrent: 2, running: 0, queued: 0,
  killed: false, lastContact: ISO, toolCache: { packages: 1, bytes: 8, cap: 8, mirror: "ok" } } }];
// Five agents, none of them asking for a tool: the shape the report described.
const FIVE = ["scout-0", "summarizer", "py-work", "plain-work", "lost-work"]
  .map((name) => ({ name, runner: "hcc-dev", tools: [] }));
let AGENT_ANSWER = { agents: FIVE.map((a) => ({ ...a, tools: [...a.tools] })) };
let AGENT_FAILS = false;
const failed = [];
const api = async (method, path) => {
  if (method !== "GET") throw new Error("unexpected call " + method + " " + path);
  if (path === "/api/runners") return RUNNER.map((v) => ({ ...v }));
  if (path === "/api/agents") {
    if (AGENT_FAILS) throw new Error("the library is not answering");
    return AGENT_ANSWER;
  }
  const m = path.match(/^\/api\/runners\/([^/]+)\/settings$/);
  if (m) return { settings: { toolsDeny: [] } };
  throw new Error("unexpected call " + method + " " + path);
};
const cycles = [];
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: () => {},
  fail: (err) => { failed.push(err); },
  every: (ms, fn) => { cycles.push(fn); },
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

// The wrap of a table, found by its search box: the agents table is the one
// whose box says "Search agents…".
const wrapOf = (root, placeholder) => {
  const box = byTag(root, "input").find((i) => i.getAttribute("placeholder") === placeholder);
  if (!box) throw new Error("no table with the box " + placeholder);
  return box.closest(".table-wrap");
};
const bodyRows = (wrap) => byTag(wrap, "tbody")[0].childNodes.filter((c) => c.tagName === "tr");
// The stat block whose label says the given words, and its sub line.
const statOf = (root, label) => [...root.querySelectorAll(".stat")].find((s) => (s.textContent || "").includes(label));
const statSub = (stat) => {
  const s = byTag(stat, "small").find((x) => (x.className || "").includes("stat-sub"));
  return s ? s.textContent : null;
};
const statusCellOf = (row) => row.childNodes.filter((c) => c.tagName === "td")[3];

// The deep link lands on the Agents tab with the library's five agents: the
// table shows them at once - not blank, not hidden - each with its tools or
// a muted "none", and the stat says none ask for tools.
await toolsView(ui, "agents");
await settle();
let root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
let wrap = wrapOf(root, "Search agents…");
if (wrap.hidden) throw new Error("the agents tab is blank: the table hides itself");
if (bodyRows(wrap).length !== 5) throw new Error("the tab lists " + bodyRows(wrap).length + " of 5 agents");
const toolsCell = (row) => row.childNodes.filter((c) => c.tagName === "td")[2];
for (const row of bodyRows(wrap)) {
  if (toolsCell(row).textContent !== "none") throw new Error("a row without tools does not say none: " + toolsCell(row).textContent);
  if (!toolsCell(row).querySelector(".muted")) throw new Error("the none is not muted");
}
if (!root.textContent.includes("none ask for tools")) throw new Error("the stat does not say none ask for tools");
// The tool-less five are nobody's problem: each status a muted "nothing to
// install" with no pill colour, and the Tool problems stat at 0 / "none".
for (const row of bodyRows(wrap)) {
  const cell = statusCellOf(row);
  if (cell.textContent !== "nothing to install") throw new Error("a tool-less row does not say nothing to install: " + cell.textContent);
  if (!cell.querySelector(".muted")) throw new Error("the nothing to install is not muted");
  if (row.querySelectorAll(".pill").length) throw new Error("a tool-less row wears a pill");
}
const prob5 = statOf(root, "Tool problems");
if (!prob5) throw new Error("there is no Tool problems stat");
if (byTag(prob5, "b")[0].textContent !== "0") throw new Error("tool-less agents count as problems");
if (statSub(prob5) !== "none") throw new Error("the zero problems do not say none: " + statSub(prob5));

// The unknown is for agents that DO ask for tools and whose runner cannot
// be read: one on a runner the fleet does not list keeps the amber pill,
// the reason and the count - while the tool-less five stay problem-free.
AGENT_ANSWER = { agents: [
  { name: "ask-work", runner: "ghost", tools: ["git"] },
  ...FIVE.map((a) => ({ ...a, tools: [...a.tools] })),
] };
await toolsView(ui, "agents");
await settle();
root = globalThis.__page;
wrap = wrapOf(root, "Search agents…");
const six = bodyRows(wrap);
if (six.length !== 6) throw new Error("the tab lists " + six.length + " of 6 agents");
if (!six[0].textContent.includes("ask-work")) throw new Error("the problem is not first: " + six[0].textContent);
if (!six[0].querySelector(".pill")) throw new Error("the tool-asking agent wears no pill");
if (!six[0].textContent.includes("unknown")) throw new Error("the unreadable runner is not unknown");
if (!six[0].textContent.includes("its runner ghost is not answering")) throw new Error("the reason is missing: " + six[0].textContent);
const prob6 = statOf(root, "Tool problems");
if (byTag(prob6, "b")[0].textContent !== "1") throw new Error("the tool-asking agent does not count as a problem");
if (statSub(prob6) !== "0 blocked · 1 unknown") throw new Error("the count does not say its kinds: " + statSub(prob6));
for (const row of six.slice(1)) {
  if (statusCellOf(row).textContent !== "nothing to install") throw new Error("a tool-less row changed with a problem beside it: " + statusCellOf(row).textContent);
}

// No agents at all: the empty state shows, instead of hiding with the table.
AGENT_ANSWER = { agents: [] };
await toolsView(ui, "agents");
await settle();
root = globalThis.__page;
wrap = wrapOf(root, "Search agents…");
if (wrap.hidden) throw new Error("the empty state is hidden with the table");
if (!wrap.textContent.includes("No agents yet. Add one on the Agents page.")) throw new Error("the empty state does not say so: " + wrap.textContent);
if (!root.textContent.includes("no agents yet")) throw new Error("the stat does not say no agents yet");

// A failed answer is shown, not swallowed: the notice, the table's own line
// and the stat all say so - and the next cycle asks again.
AGENT_FAILS = true;
await toolsView(ui, "agents");
await settle();
root = globalThis.__page;
wrap = wrapOf(root, "Search agents…");
if (!failed.length) throw new Error("the failed agent list was swallowed");
if (wrap.hidden) throw new Error("the error hides the table");
if (!wrap.textContent.includes("The agent list did not arrive")) throw new Error("the table does not say the list did not arrive: " + wrap.textContent);
if (!root.textContent.includes("the list did not arrive")) throw new Error("the stat does not say the list did not arrive");
AGENT_ANSWER = { agents: FIVE.map((a) => ({ ...a, tools: [...a.tools] })) };
AGENT_FAILS = false;
await cycles[cycles.length - 1]();
await settle();
if (bodyRows(wrap).length !== 5) throw new Error("the retry did not bring the agents back");
if (wrap.textContent.includes("did not arrive")) throw new Error("the error line stayed after a good answer");
if (failed.length !== 1) throw new Error("the retry failed again or the notice doubled");
console.log("OK");
`

// toolsBody drives the Tools page: the runners table with its mirror cell,
// held count, blocked tags and dots, the problems-first order, the Mirror
// filter and the search, the row menu's two deep links, the fact that the
// 5s refresh asks only the list (the deny lists are asked once per visit),
// the Tool sets tab, and the no-runners page.
const toolsBody = `
const { toolsView } = await import(new URL("__TOOLS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

globalThis.location = { hash: "" };

const ISO = new Date(Date.now() - 60e3).toISOString();
// Five runners: one answering with a healthy mirror, one that does not
// answer at all, one whose mirror is not answering, one that answers but
// keeps no cache, and one holding three packages - the count the sort pin
// needs beside the twelve.
let VIEWS = [
  { name: "hcc-dev", ssh: "hcc-dev", status: {
    target: "hcc-dev", images: ["claude-code"], maxConcurrent: 2, running: 0, queued: 0,
    killed: false, lastContact: ISO,
    toolCache: { packages: 12, bytes: 2048, cap: 8192, mirror: "ok", release: "3.24",
      held: ["python3@3.12.8-r1"] },
    tools: { "claude-code": ["nodejs@22.1.0"] } } },
  { name: "mac-mini", error: "dial: connection refused" },
  { name: "build-01", ssh: "build-01", status: {
    target: "build-01", images: ["base"], maxConcurrent: 1, running: 0, queued: 0,
    killed: false, lastContact: ISO,
    toolCache: { packages: 0, bytes: 0, cap: 8192, mirror: "unreachable" } } },
  { name: "cache-less", ssh: "cache-less", status: {
    target: "cache-less", images: ["base"], maxConcurrent: 1, running: 0, queued: 0,
    killed: false, lastContact: ISO } },
  { name: "shelf-03", ssh: "shelf-03", status: {
    target: "shelf-03", images: ["base"], maxConcurrent: 1, running: 0, queued: 0,
    killed: false, lastContact: ISO,
    toolCache: { packages: 3, bytes: 512, cap: 8192, mirror: "none" } } },
];
// The deny lists the settings endpoint answers with; mac-mini is down and
// says nothing.
const DENIES = { "hcc-dev": ["jq", "nc"], "build-01": [], "cache-less": [], "shelf-03": ["nc"] };
// The agents as the library says them: one that asks for a whole set, one
// that asks for a tool hcc-dev blocks, one that asks for nothing, and one
// on the runner that is down.
const AGENTS = [
  { name: "py-work", runner: "hcc-dev", tools: ["python3", "py3-pip"] },
  { name: "blocked-work", runner: "hcc-dev", tools: ["curl", "jq", "nc"] },
  { name: "plain-work", runner: "cache-less", tools: [] },
  { name: "lost-work", runner: "mac-mini", tools: ["git"] },
];
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (method !== "GET") throw new Error("unexpected call " + method + " " + path);
  if (path === "/api/runners") return VIEWS.map((v) => ({ ...v }));
  if (path === "/api/agents") return { agents: AGENTS.map((a) => ({ ...a, tools: [...a.tools] })) };
  const m = path.match(/^\/api\/runners\/([^/]+)\/settings$/);
  if (m) {
    const name = decodeURIComponent(m[1]);
    if (!(name in DENIES)) throw new Error("runner does not answer: " + name);
    return { settings: { toolsDeny: DENIES[name] } };
  }
  throw new Error("unexpected call " + method + " " + path);
};
// The refresh the page hands to every(): kept so the test can run one cycle.
const cycles = [];
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: () => {},
  fail: (err) => { throw err; },
  every: (ms, fn) => { cycles.push(fn); },
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

await toolsView(ui, "sets");
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
if (!cls(root).includes("tools-root")) throw new Error("the page does not wear the column: " + cls(root));

// The head: the title and the lead, which speaks agent-first now.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Tools") throw new Error("the head is not titled");
if (!hasText(head, "Each agent installs only the tools it asks for")) throw new Error("the lead is not the agent-first sentence");

// The strip: the sets on offer, the agents using tools, the problems in
// red, and the mirrors with what is not yet known said as such.
const stats = root.childNodes[1];
const statVals = byTag(stats, "b").map((b) => b.textContent);
if (statVals.join("/") !== "5/3/2/1 of 3") throw new Error("the stats read " + statVals.join("/"));
if (!byTag(stats, "b").some((b) => cls(b) === "bad" && b.textContent === "2")) {
  throw new Error("the problem count is not red");
}
if (!hasText(stats, "named bundles the picker offers")) throw new Error("the sets figure does not explain itself");
if (!byTag(stats, "span").some((s) => cls(s) === "bad" && s.textContent === "1 unreachable")) {
  throw new Error("the unreachable mirrors are not red");
}
if (!hasText(stats, "1 blocked · 1 unknown")) throw new Error("the problem count does not say its kinds");

// The tabs, in order, and the panels behind them: Tool sets is the first
// and the default.
const tabBar = root.childNodes[2];
if (byTag(tabBar, "button").map((b) => b.textContent).join(",") !== "Tool sets,Agents,Runners") {
  throw new Error("the tabs are not in order: " + byTag(tabBar, "button").map((b) => b.textContent).join(","));
}
const setsPanel = root.childNodes[3];
const agentsPanel = root.childNodes[4];
const runnersPanel = root.childNodes[5];
if (setsPanel.hidden || !agentsPanel.hidden || !runnersPanel.hidden) throw new Error("the sets tab is not the default");
if (history.url !== "#/tools/sets") throw new Error("the default tab did not deep-link: " + history.url);

// The Tool sets tab: one row per set, its packages as tags with the cap,
// and the agents that use it, linked. A set is not a row that navigates.
const setsTable = setsPanel.childNodes[0];
const srows = () => byTag(setsTable, "tr").filter((t) => cls(t).includes("row"));
if (srows().length !== 5) throw new Error("there are " + srows().length + " sets, not 5");
const py = srows().find((t) => hasText(t, "Python"));
if (!py || !hasText(py, "python3") || !hasText(py, "py3-pip")) throw new Error("the Python set is wrong");
if (!byTag(py, "a").some((a) => a.textContent === "py-work" && a.getAttribute("href") === "#/agent/py-work/settings")) {
  throw new Error("the Python set does not link its user");
}
if (cls(py).includes("navrow")) throw new Error("a set row navigates");
const cc = srows().find((t) => hasText(t, "C toolchain"));
const ccLine = byTag(cc, "span").find((x) => cls(x) === "tool-line");
if (!ccLine || ccLine.textContent !== "gcc · g++ · make · musl-dev") {
  throw new Error("the set's packages are not one plain line: " + (ccLine ? ccLine.textContent : "no line"));
}
if (byTag(cc, "button").some((b) => cls(b).includes("chip-more"))) throw new Error("the plain line still wears a cap");
// A set no agent uses says the dash, not an empty cell.
const node = srows().find((t) => hasText(t, "Node"));
if (!byTag(node, "span").some((s) => cls(s) === "muted" && s.textContent === "—")) throw new Error("an unused set does not say the dash");

// The Agents tab: problems first, the blocked tool in red with its reason,
// the down runner in yellow, the tool-less agent muted with no pill, and
// the agent whose tools are all allowed in green.
byTag(tabBar, "button").find((b) => b.textContent === "Agents").click();
if (agentsPanel.hidden || !setsPanel.hidden || !runnersPanel.hidden) throw new Error("the agents tab did not switch");
if (history.url !== "#/tools/agents") throw new Error("the agents tab did not deep-link: " + history.url);
const agentsTable = agentsPanel.childNodes[0];
const arows = () => byTag(agentsTable, "tr").filter((t) => cls(t).includes("row"));
if (arows().length !== 4) throw new Error("there are " + arows().length + " agent rows, not 4");
if (!hasText(arows()[0], "blocked-work")) throw new Error("the problems are not first: " + arows()[0].textContent);
if (!byTag(arows()[0], "span").some((s) => cls(s) === "pill bad" && s.textContent === "blocked")) throw new Error("the blocked tool is not red");
if (!hasText(arows()[0], "jq, nc are blocked on hcc-dev")) throw new Error("the blocked reason is missing: " + arows()[0].textContent);
// The asked tools wear as one plain line, every name: a set is a way to
// type several names at once, not a thing the list folds away.
const aLine = byTag(arows()[0], "span").find((s) => cls(s) === "tool-line");
if (!aLine || aLine.textContent !== "curl · jq · nc") {
  throw new Error("the asked tools are not one plain line: " + (aLine ? aLine.textContent : "no line"));
}
if (!byTag(arows()[1], "span").some((s) => cls(s) === "pill warn" && s.textContent === "unknown")) throw new Error("the down runner is not yellow");
if (!hasText(arows()[1], "mac-mini is not answering")) throw new Error("the unknown reason is missing");
if (hasText(arows()[1], "unknown: its runner")) throw new Error("the unknown reason repeats the pill's word");
// The runner link is the table's quiet name link, not a bright one.
if (!byTag(arows()[0], "a").some((a) => a.getAttribute("href") === "#/runner/hcc-dev" && cls(a).includes("tools-name"))) {
  throw new Error("the runner link is not quiet");
}
if (!byTag(arows()[2], "span").some((s) => cls(s) === "muted" && s.textContent === "nothing to install")) throw new Error("the tool-less agent does not say nothing to install");
if (byTag(arows()[2], "span").some((s) => (cls(s) || "").split(" ").includes("pill"))) throw new Error("the tool-less agent wears a pill");
// The whole set wears as its packages on one plain line: py-work installed
// Python whole, and the line says so name by name.
if (!hasText(arows()[3], "python3 · py3-pip") || !hasText(arows()[3], "py-work")) throw new Error("the set's packages are not one plain line: " + arows()[3].textContent);
// The agent that asks for tools its runner answers about wears the green ok.
if (!byTag(arows()[3], "span").some((s) => cls(s) === "pill ok" && s.textContent === "ok")) throw new Error("the allowed-tools agent is not green");
// A row click opens the agent's Settings, where the tools are chosen.
arows()[0].click();
if (globalThis.location.hash !== "#/agent/blocked-work/settings") throw new Error("the row did not open Settings: " + globalThis.location.hash);

// The filters: problems only, and one runner. Each pick goes through the
// chip the label names, so "all" cannot land on the wrong filter's list.
const pickFilter = (label, opt) => {
  const wrap = byTag(agentsTable, "span").find((s) => cls(s).includes("table-filter-wrap")
    && (s.textContent || "").includes(label));
  const optBtn = [...wrap.querySelectorAll(".pop-item")].find((b) => b.textContent === opt);
  if (!optBtn) throw new Error("no option " + opt + " in " + label);
  optBtn.click();
};
pickFilter("Status:", "blocked");
if (arows().length !== 1 || !hasText(arows()[0], "blocked-work")) throw new Error("the blocked filter kept " + arows().length);
pickFilter("Status:", "unknown");
if (arows().length !== 1 || !hasText(arows()[0], "lost-work")) throw new Error("the unknown filter kept " + arows().length);
pickFilter("Status:", "all problems");
if (arows().length !== 2) throw new Error("the problems filter kept " + arows().length);
pickFilter("Status:", "all");
pickFilter("Runner:", "hcc-dev");
if (arows().length !== 2) throw new Error("the runner filter kept " + arows().length);
pickFilter("Runner:", "all");

// The Runners tab: the fleet overview, the disk the cache holds, and the
// row click landing on the brake.
byTag(tabBar, "button").find((b) => b.textContent === "Runners").click();
if (runnersPanel.hidden || !agentsPanel.hidden) throw new Error("the runners tab did not switch");
const table = runnersPanel.childNodes[1];
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("row"));
if (rows().length !== 5) throw new Error("there are " + rows().length + " runner rows, not 5");
if (!hasText(rows()[0], "build-01")) throw new Error("the problems are not first: " + rows()[0].textContent);
const dev = rows().find((t) => hasText(t, "hcc-dev"));
if (!hasText(dev, "2.0 KiB")) throw new Error("the disk cell does not read: " + dev.textContent);
dev.click();
if (globalThis.location.hash !== "#/runner/hcc-dev/blocked") throw new Error("the row did not open the brake: " + globalThis.location.hash);

// The 5s refresh asks the list and nothing else: the agents and the deny
// lists are asked once per visit, not on every cycle.
calls.length = 0;
if (cycles.length !== 1) throw new Error("the page did not start its refresh");
await cycles[0]();
await settle();
if (calls.join(";") !== "GET /api/runners") throw new Error("the cycle asked " + calls.join(";"));

// The deep link: a tab named in the address opens on it.
globalThis.__page = null;
await toolsView(ui, "runners");
await settle();
const root2 = globalThis.__page;
if (root2.childNodes[5].hidden || !root2.childNodes[3].hidden) throw new Error("the runners deep link did not open the runners tab");

// No runners at all: the page says so instead of showing an empty table.
VIEWS = [];
globalThis.__page = null;
await toolsView(ui, "runners");
await settle();
const root3 = globalThis.__page;
if (!root3 || !hasText(root3, "No runners yet")) throw new Error("the empty page does not say there are no runners");
console.log("OK");
`

// TestHarnessFormHiddenModel checks the harness form's model picker: a
// model the connection hides is not in its list, and a harness that
// already uses one keeps it, named with "(hidden)" and a note - not the
// warning a model the server does not know gets.
func TestHarnessFormHiddenModel(t *testing.T) {
	runViewTest(t, harnessFormBody, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestHarnessFormCarriesTheLocalDeclaration pins the fix for the agents
// that kept rating medium after their connection declared it runs in the
// person's own network: the form never carried the declaration, so the
// file never said it. Picking a local provider puts it on the model,
// picking a public one takes it back, and an agent saved before the form
// carried it gets it on load - once - so one Save puts the file in line.
func TestHarnessFormCarriesTheLocalDeclaration(t *testing.T) {
	runViewTest(t, `
const { applyProvider, declareLocalOnLoad } = await import(new URL("__HARNESS_FORM_JS__"));
const home = { name: "home-llm", url: "http://mac-studio.fritz.box:11234", local: true, private: true };
const pub = { name: "cloud", url: "https://api.example.com", private: false };
const ed = { doc: {}, ctx: { providers: [home, pub] } };
applyProvider(ed, home);
if (!ed.doc.spec.model || ed.doc.spec.model.local !== true) {
  throw new Error("the local provider's declaration did not ride into the model: " + JSON.stringify(ed.doc.spec.model));
}
if (ed.doc.spec.permissions.network.allowPrivateNetworks !== true) {
  throw new Error("the local provider's private flag did not ride either");
}
applyProvider(ed, pub);
if (ed.doc.spec.model.local !== undefined) {
  throw new Error("switching to a public provider left the declaration on: " + JSON.stringify(ed.doc.spec.model));
}
// An agent saved before the form carried it: one load adds it, once.
const old = { spec: { model: { name: "m", endpoint: "http://mac-studio.fritz.box:11234" } } };
if (declareLocalOnLoad(old, [home]) !== true) throw new Error("the load did not add the declaration");
if (old.spec.model.local !== true) throw new Error("the load did not set local: " + JSON.stringify(old.spec.model));
if (declareLocalOnLoad(old, [home]) !== false) throw new Error("the load added the declaration twice");
const publicAgent = { spec: { model: { name: "m", endpoint: "https://api.example.com" } } };
if (declareLocalOnLoad(publicAgent, [home]) !== false) throw new Error("a public connection added the declaration");
const declared = { spec: { model: { name: "m", endpoint: "http://mac-studio.fritz.box:11234", local: true } } };
if (declareLocalOnLoad(declared, [home]) !== false) throw new Error("an already declared agent was touched");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// The declaration the form adds on load is the form's own, not the
// person's: the save bar wears it, but the page's leave guard stays quiet.
func TestHarnessFormLoadDeclarationDoesNotTripTheLeaveGuard(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const has = (el, text) => (el.textContent || "").includes(text);
const fire = (el, k) => { for (const fn of (el.listeners || {})[k] || []) fn({ preventDefault() {}, stopPropagation() {} }); };
const settle = () => new Promise((r) => setTimeout(r, 0));

const CHECK = {
  valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [],
  reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1,
};
// An agent saved before the form carried the connection's declaration: the
// model endpoint names a local connection, and the spec does not say local.
const doc = {
  apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: {
    prompt: "hi",
    model: { name: "m", endpoint: "http://mac-studio.fritz.box:11234" },
    permissions: { network: { egress: [{ host: "mac-studio.fritz.box", ports: [11234] }] } },
  },
};
let dirtyCalls = 0;
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path === "/api/providers") return { providers: [{ name: "mac-studio", type: "litellm", url: "http://mac-studio.fritz.box:11234", local: true, private: true, usedBy: ["h"] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/harnesses") return [];
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/mcp-servers") return { servers: [] };
  if (path === "/api/harness/encode") return { yaml: "apiVersion: hcc/v1alpha1\n", check: CHECK };
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.childNodes = []; append(el, kids); },
  show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); },
  fail: (err) => { throw err; },
  say: () => {},
  checkBlock: (c) => [h("div", { class: "card" }, String(c.risk))],
  runDialog: () => {},
};

let embedded = null;
await harnessEditor(ui, null, "", {
  embed: (el) => { embedded = el; },
  onDirty: (d) => { if (d) dirtyCalls += 1; },
});
await settle();
await settle();

if (!embedded) throw new Error("the editor did not embed");
// The save bar wears the declaration the form added on load.
if (!has(embedded, "Unsaved changes")) throw new Error("the save bar does not wear the declaration: " + embedded.textContent);
// But the page's leave guard stays quiet: no change of the person's own.
if (dirtyCalls !== 0) throw new Error("the leave guard fired for the form's own declaration: " + dirtyCalls + " times");

// A change of the person's own still trips the guard.
const ta = byTag(embedded, "textarea")[0];
ta.value = "prompt: changed";
fire(ta, "input");
if (dirtyCalls !== 1) throw new Error("a real change did not trip the guard: " + dirtyCalls + " times");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// agentFormMount is the editor mounted on a stub Control Center that carries
// one harness the runner has (claude-code 2.1.353, thinking budget 8,000).
// The model and the connection's type come from globals so one mount serves
// both the ordinary and the Anthropic cases.
const agentFormMount = `
globalThis.location = { hash: "" };
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const has = (el, text) => (el.textContent || "").includes(text);
const fire = (el, k) => { for (const fn of (el.listeners || {})[k] || []) fn({ preventDefault() {}, stopPropagation() {} }); };
const settle = () => new Promise((r) => setTimeout(r, 0));

const CHECK = {
  valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [],
  reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1,
};
const MODEL = globalThis.__MODEL || "m";
const PROVIDER_TYPE = globalThis.__PROVTYPE || "litellm";
const doc = {
  apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: {
    prompt: "hi",
    model: { name: MODEL, endpoint: "http://mac-studio.fritz.box:11234",
      ...(globalThis.__OVERRIDE ? { thinkingTokens: globalThis.__OVERRIDE } : {}) },
    permissions: { network: { egress: [{ host: "mac-studio.fritz.box", ports: [11234] }] } },
  },
};
const encodies = [];
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], harnesses: { "claude-code": [{ name: "claude-code", version: "2.1.353" }] }, tools: {} } }];
  if (path === "/api/providers") return { providers: [{ name: "mac-studio", type: PROVIDER_TYPE, url: "http://mac-studio.fritz.box:11234", local: true, private: true, usedBy: ["h"] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/harness-catalog") return { harnesses: [{ name: "claude-code", displayName: "Claude Code", thinkingTokens: 8000, agents: [], versions: [{ runner: "local", image: "claude-code", version: "2.1.353" }] }] };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/harnesses" && method === "PUT") return {};
  if (path === "/api/harnesses") return [];
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/mcp-servers") return { servers: [] };
  if (path === "/api/harness/encode") { encodies.push(body && body.doc ? JSON.parse(JSON.stringify(body.doc)) : undefined); return { yaml: "apiVersion: hcc/v1alpha1\n", check: CHECK }; }
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.childNodes = []; append(el, kids); },
  show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); },
  fail: (err) => { throw err; },
  say: () => {},
  checkBlock: (c) => [h("div", { class: "card" }, String(c.risk))],
  runDialog: () => {},
};
let embedded = null;
await harnessEditor(ui, null, "", { embed: (el) => { embedded = el; } });
await settle();
await settle();
if (!embedded) throw new Error("the editor did not embed");
`

// TestAgentFormHarnessPicker pins the Basics card's harness picker: the label
// is "Harness", the options carry the version the runner reports, and the old
// "Sandbox image" label is gone.
func TestAgentFormHarnessPicker(t *testing.T) {
	runViewTest(t, agentFormMount+`
const labels = byTag(embedded, "label");
if (!labels.some((l) => (l.textContent || "").trim().indexOf("Harness") === 0)) throw new Error("Basics has no Harness label");
if (has(embedded, "Sandbox image")) throw new Error("the Sandbox image label is still there");
const opts = byTag(embedded, "option").map((o) => o.textContent);
if (!opts.some((t) => t.indexOf("Claude Code") === 0 && t.indexOf("2.1.353") >= 0)) throw new Error("no harness option carries its version: " + opts.join(" | "));
if (opts.some((t) => t.includes("(with the agent)"))) throw new Error("an option still wears the old gloss: " + opts.join(" | "));
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestAgentFormFromTheHarnessBox pins the blue box under Basics: it shows the
// harness's thinking budget, links to the harness page, and its override
// writes spec.model.thinkingTokens - and clearing it removes the field.
func TestAgentFormFromTheHarnessBox(t *testing.T) {
	runViewTest(t, agentFormMount+`
const box = byTag(embedded, "div").find((d) => (d.className || "").includes("info-box"));
if (!box) throw new Error("there is no From the harness box");
if (!has(box, "Thinking budget 8,000")) throw new Error("the box does not show the harness budget: " + box.textContent);
if (!byTag(box, "a").some((a) => (a.getAttribute("href") || "") === "#/harnesses/claude-code")) throw new Error("the box does not link to the harness page");
const disc = byTag(box, "details").find((d) => (d.className || "").includes("override-disclosure"));
if (!disc) throw new Error("the box has no override disclosure");
if (!has(disc, "Override for this agent only")) throw new Error("the disclosure does not say what it overrides: " + disc.textContent);
if (disc.open !== false) throw new Error("the disclosure is open without an override");
const ov = byTag(box, "input").find((i) => i.getAttribute("type") === "number");
if (!ov) throw new Error("the box has no override input");
let inDisc = false;
for (let n = ov; n && n !== box; n = n.parent) if (n === disc) inDisc = true;
if (!inDisc) throw new Error("the override input does not sit in the disclosure");
const gridRow = ov.parent.parent;
if (!gridRow || !(gridRow.className || "").includes("row")) throw new Error("the override does not sit in a two-column row");
if ((ov.getAttribute("placeholder") || "").indexOf("use harness") < 0) throw new Error("the override does not say it falls back to the harness: " + ov.getAttribute("placeholder"));
ov.value = "2048";
fire(ov, "input");
await settle();
const save = byTag(embedded, "button").find((b) => b.textContent === "Save");
if (!save) throw new Error("no Save button");
const last = () => encodies[encodies.length - 1];
save.click();
await settle();
await settle();
if (!encodies.length) throw new Error("saving did not encode");
if (last().spec.model.thinkingTokens !== 2048) throw new Error("the override did not save 2048: " + JSON.stringify(last()));
const before = encodies.length;
ov.value = "";
fire(ov, "input");
await settle();
save.click();
await settle();
await settle();
if (encodies.length <= before) throw new Error("the second save did not encode");
if (last().spec.model && ("thinkingTokens" in last().spec.model)) throw new Error("clearing the override did not remove the field: " + JSON.stringify(last()));
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestAgentFormOverrideDisclosureOpen pins the other half of the
// disclosure: an agent that already overrides the budget opens it, so the
// field it changed is not hidden behind a word.
func TestAgentFormOverrideDisclosureOpen(t *testing.T) {
	runViewTest(t, `globalThis.__OVERRIDE = 2048;
`+agentFormMount+`
const box = byTag(embedded, "div").find((d) => (d.className || "").includes("info-box"));
if (!box) throw new Error("there is no From the harness box");
const disc = byTag(box, "details").find((d) => (d.className || "").includes("override-disclosure"));
if (!disc) throw new Error("the box has no override disclosure");
if (disc.open !== true) throw new Error("an agent with an override keeps the disclosure closed");
if (!has(box, "Thinking budget 8,000")) throw new Error("the summary line does not wear the engine's numbers: " + box.textContent);
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestAgentFormAnthropicModelNote pins the Anthropic case: the box says the
// cap does not force a fixed budget on Anthropic's API, where Claude Code
// decides (adaptive stays).
func TestAgentFormAnthropicModelNote(t *testing.T) {
	runViewTest(t, `globalThis.__MODEL = "claude-sonnet-5-5"; globalThis.__PROVTYPE = "anthropic";
`+agentFormMount+`
const box = byTag(embedded, "div").find((d) => (d.className || "").includes("info-box"));
if (!box) throw new Error("there is no From the harness box");
if (!has(box, "Anthropic")) throw new Error("the box does not name Anthropic: " + box.textContent);
if (!has(box, "adaptive")) throw new Error("the box does not say adaptive stays: " + box.textContent);
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestHarnessFormRunsOnNamesTheRunner pins the "Runs on" select: its
// options name the runner from the runner list first and say where it
// sits after it ("· this Mac", "· ssh <host>"), and the raw target lives
// only in the option's title - never on the face, where a cut-short
// address tells the owner nothing about the machine they are picking.
func TestHarnessFormRunsOnNamesTheRunner(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const settle = () => new Promise((r) => setTimeout(r, 0));

const CHECK = { valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [], reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1 };
const doc = {
  apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: { prompt: "hi", target: "local", model: { provider: "anthropic", name: "claude-opus-5-5", endpoint: "https://api.anthropic.com" }, sandbox: { image: "claude-code" } },
};
const api = async (method, path, body) => {
  if (path === "/api/runners") return [
    { name: "local", status: { target: "local", images: ["claude-code"], tools: {} } },
    { name: "hcc-dev", status: { target: "server:hcc-dev", images: ["claude-code"], tools: {} } },
  ];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: [] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/harnesses") return [];
  if (path.indexOf("/credentials") >= 0) return { credentials: [] };
  if (path === "/api/mcp-servers") return { servers: [] };
  if (path === "/api/harness/encode") return { yaml: "apiVersion: hcc/v1alpha1\n", check: CHECK };
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.childNodes = []; append(el, kids); },
  show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); },
  fail: (err) => { throw err; },
  say: () => {},
  checkBlock: (c) => [h("div", { class: "card" }, String(c.risk))],
  runDialog: () => {},
};
let embedded = null;
await harnessEditor(ui, null, "", { embed: (el) => { embedded = el; } });
await settle();
await settle();
if (!embedded) throw new Error("the editor did not embed");
const sel = byTag(embedded, "select").find((s) => s.getAttribute("name") === "spec.target");
if (!sel) throw new Error("the form wears no Runs on select");
const opts = (sel.childNodes || []).filter((c) => c.tagName === "option");
const labels = opts.map((o) => (o.textContent || "").trim());
const titles = opts.map((o) => o.getAttribute("title"));
if (!labels.includes("local · this Mac")) throw new Error("the local option does not name the runner: " + labels.join(" | "));
if (!labels.includes("hcc-dev · ssh hcc-dev")) throw new Error("the remote option does not name the runner: " + labels.join(" | "));
if (!titles.includes("server:hcc-dev") || !titles.includes("local")) throw new Error("the raw target is not in the option's title: " + titles.join(" | "));
for (const l of labels) {
  if (l.indexOf("server:") === 0) throw new Error("the option's face wears the raw target: " + l);
}
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

const modelsBody = `
const { modelsView } = await import(new URL("__MODELS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const has = (el, text) => (el.textContent || "").includes(text);
const cls = (el) => el.className || "";
// A macrotask: a switch's change handler is async - the PUT it makes
// and the repaint that follows land after the microtasks around it.
const settle = () => new Promise((r) => setTimeout(r, 0));
const fire = (el, k) => { for (const fn of (el.listeners || {})[k] || []) fn({ preventDefault() {}, stopPropagation() {} }); };

// One connection, "lab": the server lists two models; the person hides
// one of them (gone-model) that the server no longer lists at all.
let saved = [{ name: "lab", type: "litellm", url: "http://litellm.home:4000", local: true, hiddenModels: ["gone-model"] }];
const LISTED = [{ id: "chat-a" }, { id: "chat-b", kind: "image" }];
// The models a reload finds that the first answer did not list.
let extraModels = [];
let failPut = false;
let putBody = null;
const calls = [];
const said = [];
const failed = [];
// The server's answer always carries the derived fields - whether the
// address is private, which harnesses use the connection - whatever a
// PUT sent back; the view reads them, so the stub must too.
const view = (list) => list.map((p) => ({ ...p, private: true, usedBy: [] }));
const api = async (method, path, body) => {
  calls.push(method + " " + path);
  if (path === "/api/providers" && method === "GET") return { providers: view(saved) };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/harnesses") return [];
  if (path === "/api/agents") return null;
  if (path === "/api/runners") return [];
  if (path === "/api/providers/lab/models?view=manage") return { models: LISTED.concat(extraModels).map((x) => ({ ...x })) };
  if (path === "/api/providers" && method === "PUT") {
    if (failPut) throw new Error("the server refused");
    putBody = body;
    saved = body.providers;
    return { providers: view(saved) };
  }
  throw new Error("unexpected call " + method + " " + path);
};
// append and set mirror app.js: nodes go in as they are, strings become
// text nodes, and a null child (a row shown only sometimes) is skipped.
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: (msg) => said.push(msg),
  fail: (err) => failed.push(err),
  badge: (t) => h("span", { class: "badge" }, String(t)),
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await modelsView(ui);
await settle(); // the page renders after its reload settles
const pageRoot = globalThis.__page;
if (!pageRoot) throw new Error("the view never showed its page");

const modelRows = () => byTag(pageRoot, "tr").filter((t) => cls(t).includes("row") && !cls(t).includes("grp-row"));
const switchOf = (row) => byTag(row, "input").filter((i) => cls(i) === "switch")[0];
const rowNamed = (id) => modelRows().find((t) => has(t, id));

// The table: the two listed models and the hidden leftover, every one
// wearing its "Show in model picker" switch.
let rows = modelRows();
if (rows.length !== 3) throw new Error("there are " + rows.length + " model rows, not 3");
// The blank-row regression: every model row names its model.
for (const t of rows) {
  const cell = byTag(t, "td")[0];
  if (!(cell.textContent || "").trim()) throw new Error("a model row wears no name: " + t.textContent);
}
// A listed model's switch is on; the capabilities hint rides beside the
// name as a quiet chip and switches nothing.
if (switchOf(rowNamed("chat-a")).checked !== true) throw new Error("chat-a's switch is not on");
if (byTag(rowNamed("chat-a"), "span").some((s) => cls(s).includes("kind-chip"))) throw new Error("chat-a wears a chip the server never gave");
if (!byTag(rowNamed("chat-b"), "span").some((s) => cls(s).includes("kind-chip") && s.textContent === "image")) {
  throw new Error("chat-b wears no capabilities chip");
}
// The hidden leftover the server no longer lists: a quiet row saying
// "no longer offered", its name muted, its switch off but not disabled -
// turning it on cleans the list up.
const goneRow = rowNamed("gone-model");
if (!has(goneRow, "no longer offered")) throw new Error("the gone row does not say so");
if (!byTag(goneRow, "span").some((s) => cls(s).split(" ").includes("muted") && s.textContent === "gone-model")) {
  throw new Error("the gone row's name is not quiet");
}
if (switchOf(goneRow).checked !== false) throw new Error("the gone model's switch is on");
if (switchOf(goneRow).getAttribute("disabled") !== null) throw new Error("the gone model's switch is disabled");
// A model that is no longer offered has no price and no users to speak
// of: both cells are dashes.
const goneCells = byTag(goneRow, "td");
if (goneCells[2].textContent.trim() !== "—" || goneCells[3].textContent.trim() !== "—") {
  throw new Error("the gone row's price and users are not dashes: " + goneCells[2].textContent + " / " + goneCells[3].textContent);
}

// Turning a model off saves at once: the PUT carries the connection
// with the id added to its hide list, and a short note says so.
putBody = null;
let box = switchOf(rowNamed("chat-a"));
box.checked = false;
fire(box, "change");
await settle();
if (!putBody) throw new Error("the switch did not PUT the providers");
let hidden = putBody.providers[0].hiddenModels;
if (!hidden || hidden.length !== 2 || !hidden.includes("gone-model") || !hidden.includes("chat-a")) {
  throw new Error("the switch lost the hide list: " + JSON.stringify(hidden));
}
if (!said.some((m) => m.includes("chat-a is hidden from the model pickers"))) {
  throw new Error("the switch said nothing: " + JSON.stringify(said));
}
// The repaint reads the saved list: chat-a's new switch is off.
box = switchOf(rowNamed("chat-a"));
if (box.checked !== false) throw new Error("the repaint did not read the saved list");

// Turning the gone model back on cleans the list up: its row goes with it.
putBody = null;
box = switchOf(rowNamed("gone-model"));
box.checked = true;
fire(box, "change");
await settle();
hidden = putBody.providers[0].hiddenModels;
if (!hidden || hidden.length !== 1 || hidden[0] !== "chat-a") {
  throw new Error("the cleanup lost the list: " + JSON.stringify(hidden));
}
rows = modelRows();
if (rows.length !== 2) throw new Error("the gone row survived the cleanup: " + rows.length + " rows");

// A refused save puts the switch back and shows the error, and says
// nothing about having saved.
failPut = true;
putBody = null;
const saidBefore = said.length;
box = switchOf(rowNamed("chat-b"));
box.checked = false;
fire(box, "change");
await settle();
if (box.checked !== true) throw new Error("the refused save did not put the switch back");
if (failed.length !== 1 || !(failed[0].message || "").includes("the server refused")) throw new Error("the refused save showed nothing");
if (said.length !== saidBefore) throw new Error("the refused save still said it was done");
failPut = false;

// The dialog is slim: opening it fetches nothing, and it has no Models
// section any more - the list and its switches live in the table.
const seen = calls.length;
const grp = byTag(pageRoot, "tr").filter((t) => cls(t).includes("grp-row"))[0];
byTag(grp, "button").filter((b) => cls(b).split(" ").includes("row-menu"))[0].click();
const pop = document.body.querySelectorAll(".row-pop-layer")[0];
if (!pop) throw new Error("the group menu did not open");
[...pop.querySelectorAll(".row-menu-item")].find((b) => b.textContent === "Edit connection").click();
await settle();
if (!dialog.open || !has(dialog, "Edit connection")) throw new Error("Edit connection did not open the dialog");
if (calls.length !== seen) throw new Error("the dialog fetched: " + calls.slice(seen).join(", "));
if (byTag(dialog, "button").some((b) => has(b, "Show models"))) throw new Error("the dialog still has the Show models button");
if (byTag(dialog, "h3").some((x) => (x.textContent || "") === "Models")) throw new Error("the dialog still has a Models heading");
if (has(dialog, "Not chat models")) throw new Error("the dialog still has the dropped fold");
// The note about the key goes with the key field: Auth is None here, so
// the note is hidden as the key box is.
const keyNote = byTag(dialog, "span").find((s) => has(s, "The key is kept as a secret"));
if (!keyNote) throw new Error("the dialog has no key note");
if (keyNote.hidden !== true) throw new Error("the key note shows while Auth is None");

// Saving the connection keeps its hide list as it stands: the switches
// own it now, and the dialog round-trips it untouched.
putBody = null;
for (const fn of byTag(dialog, "form")[0].listeners.submit || []) fn({ preventDefault() {} });
await settle();
if (!putBody) throw new Error("saving did not PUT the providers");
hidden = putBody.providers[0].hiddenModels;
if (!hidden || hidden.length !== 1 || hidden[0] !== "chat-a") {
  throw new Error("the dialog lost the hide list: " + JSON.stringify(hidden));
}

// The fold: a click anywhere on the group row folds its models; the row
// wears the count and a right-pointing chevron, the button says which way
// the group is, and the state is remembered per connection name.
const grpRow1 = byTag(pageRoot, "tr").filter((t) => cls(t).includes("grp-row"))[0];
const tog1 = byTag(grpRow1, "button").filter((b) => cls(b).includes("grp-toggle"))[0];
if (!tog1) throw new Error("the group row has no fold button");
if (tog1.getAttribute("aria-expanded") !== "true") throw new Error("the group starts folded");
fire(grpRow1, "click");
await settle();
if (modelRows().length !== 0) throw new Error("the folded group still shows " + modelRows().length + " rows");
const grpRow1b = byTag(pageRoot, "tr").filter((t) => cls(t).includes("grp-row"))[0];
const tog1b = byTag(grpRow1b, "button").filter((b) => cls(b).includes("grp-toggle"))[0];
if (tog1b.getAttribute("aria-expanded") !== "false") throw new Error("aria-expanded did not follow the fold");
if (!has(grpRow1b, "· 2 models")) throw new Error("the folded row does not count: " + grpRow1b.textContent);
if (!byTag(grpRow1b, "svg").some((s) => cls(s).includes("grp-chev"))) throw new Error("the folded group wears no chevron");
const storedFold = localStorage.getItem("hcc-models-fold") || "";
if (!storedFold.includes("lab")) throw new Error("the fold is not remembered: " + storedFold);

// A second view of the page reads the fold back, and the button - the
// keyboard's stop - unfolds it again.
await modelsView(ui);
await settle();
const page2 = globalThis.__page;
const rowsOf = (root) => byTag(root, "tr").filter((t) => cls(t).includes("row") && !cls(t).includes("grp-row"));
if (rowsOf(page2).length !== 0) throw new Error("the remembered fold did not hold: " + rowsOf(page2).length + " rows");
const grp2 = byTag(page2, "tr").filter((t) => cls(t).includes("grp-row"))[0];
const tog2 = byTag(grp2, "button").filter((b) => cls(b).includes("grp-toggle"))[0];

// While a search is on, the folded group opens itself for the search's
// duration; when the search ends it folds again.
const search2 = byTag(page2, "input").find((i) => i.getAttribute("placeholder") === "Search models…");
search2.value = "chat-a";
fire(search2, "input");
await settle();
const searched = rowsOf(page2);
if (searched.length !== 1 || !has(searched[0], "chat-a")) throw new Error("the search did not open the folded group: " + searched.length);
search2.value = "";
fire(search2, "input");
await settle();
if (rowsOf(page2).length !== 0) throw new Error("the group stayed open after the search ended");

// The button is re-queried: every draw builds new elements.
const tog3 = byTag(byTag(page2, "tr").filter((t) => cls(t).includes("grp-row"))[0], "button").filter((b) => cls(b).includes("grp-toggle"))[0];
tog3.click();
await settle();
if (rowsOf(page2).length !== 2) throw new Error("unfolding did not bring the rows back: " + rowsOf(page2).length);
const tog4 = byTag(byTag(page2, "tr").filter((t) => cls(t).includes("grp-row"))[0], "button").filter((b) => cls(b).includes("grp-toggle"))[0];
if (tog4.getAttribute("aria-expanded") !== "true") throw new Error("aria-expanded did not follow the unfold");

// The reload: the group's own button fetches that connection's list
// again - and only that one - and a model it gained appears shown, with
// the same entry in the group's menu.
const grp3 = byTag(page2, "tr").filter((t) => cls(t).includes("grp-row"))[0];
const reloadBtn = byTag(grp3, "button").filter((b) => (b.getAttribute("aria-label") || "") === "Reload models")[0];
if (!reloadBtn) throw new Error("the group row has no reload button");
if (reloadBtn.getAttribute("title") !== "Reload models") throw new Error("the reload button has no title");
byTag(grp3, "button").filter((b) => cls(b).split(" ").includes("row-menu"))[0].click();
const pop3 = document.body.querySelectorAll(".row-pop-layer")[0];
if (![...pop3.querySelectorAll(".row-menu-item")].some((b) => b.textContent === "Reload models")) throw new Error("the menu has no reload");
const manageBefore = calls.filter((c) => c.includes("view=manage")).length;
extraModels = [{ id: "fresh-model" }];
reloadBtn.click();
await settle();
if (calls.filter((c) => c.includes("view=manage")).length !== manageBefore + 1) throw new Error("the reload fetched more than one list");
const afterReload = rowsOf(page2);
if (afterReload.length !== 3) throw new Error("the reload left " + afterReload.length + " rows, not 3");
const freshRow = afterReload.find((t) => has(t, "fresh-model"));
if (!freshRow) throw new Error("the new model did not appear");
if (switchOf(freshRow).checked !== true) throw new Error("the new model is not shown");
if (!said.some((m) => m.includes("lab: 3 models (1 new)"))) throw new Error("the reload said nothing: " + JSON.stringify(said));
console.log("OK");
`

const harnessFormBody = `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const has = (el, text) => (el.textContent || "").includes(text);
const settle = () => new Promise((r) => setTimeout(r, 0));

const CHECK = {
  valid: true, name: "h", risk: "low", trigger: "", reasons: [], explain: [],
  reach: { hosts: [] }, maxTokens: 100000, maxCostUSD: 1,
};
// The harness uses hidden-model at the lab connection; lab's picker list
// (the default view) no longer contains it - the hide list does.
const doc = {
  apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "h" },
  spec: {
    prompt: "hi",
    model: { name: "hidden-model", endpoint: "http://lab.home:4000" },
    permissions: { network: { egress: [{ host: "lab.home", ports: [4000] }] } },
  },
};
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path === "/api/providers") return { providers: [{ name: "lab", type: "litellm", url: "http://lab.home:4000", local: true, private: true, usedBy: ["h"], hiddenModels: ["hidden-model"] }] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harness/decode") return { doc };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/providers/lab/models") {
    if (body === undefined && String(method) === "POST") return { models: [{ id: "chat-a" }] };
  }
  if (path === "/api/harness/encode") return { yaml: "apiVersion: hcc/v1alpha1\n", check: CHECK };
  throw new Error("unexpected call " + method + " " + path);
};
// append mirrors app.js: nodes go in as they are, strings become text
// nodes, nothing else survives.
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.childNodes = []; append(el, kids); },
  show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); },
  fail: (err) => { throw err; },
  say: () => {},
  checkBlock: (c) => [h("div", { class: "card" }, String(c.risk))],
  runDialog: () => {},
};
await harnessEditor(ui, null, "");
await settle();
await settle();

// The model picker: a select whose current entry carries "(hidden)".
const selects = byTag(globalThis.__page, "select");
const modelSel = selects.find((s) => byTag(s, "option").some((o) => (o.textContent || "").includes("hidden-model")));
if (!modelSel) throw new Error("the form shows no model picker");
const opt = byTag(modelSel, "option").find((o) => (o.textContent || "").includes("hidden-model"));
if (!has(opt, "(hidden)")) throw new Error("the hidden model is not marked: " + opt.textContent);
if (has(opt, "not offered")) throw new Error("a hidden model reads like an unknown one: " + opt.textContent);
// The note under it explains, without the warning colour of an unknown model.
const note = byTag(globalThis.__page, "span").find((s) => has(s, "hidden in the Models list"));
if (!note) throw new Error("there is no note about the hidden model");
if ((note.className || "").includes("warn")) throw new Error("the hidden model warns like an unknown one: " + note.className);
console.log("OK");
`

const homeBody = `
const { homeView, buildDoc, confirmBody, nameFrom } = await import(new URL("__HOME_JS__"));
const byName = (n) => providers.find((p) => p.name === n);

const all = (el, cls) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (!c.childNodes) continue;
      if ((c.className || "").split(" ").includes(cls)) out.push(c);
      w(c);
    }
  })(el);
  return out;
};
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};

const calls = [];
const providers = [
  // First, and switched off: it must not be offered at all.
  { name: "old", type: "ollama", url: "http://old.home:11434", local: true, disabled: true },
  { name: "lab", type: "ollama", url: "http://ollama.home:11434", local: true },
  { name: "anth", type: "anthropic", url: "https://api.anthropic.com", credential: "anth-key" },
];
const CHECK = {
  valid: true, name: "check-the-backups", risk: "medium", trigger: "",
  reasons: ["talks to a model", "can connect to 1 named host"],
  explain: ["It may reach api.anthropic.com on port 443.", "Runs the claude-code agent on server hcc-dev."],
  reach: { hosts: [{ host: "api.anthropic.com", ports: [443] }] },
  maxTokens: 1000000, maxCostUSD: 1,
};
let agentsPayload = {
  agents: [
    { name: "a", status: "needs_you", approvals: 1 },
    { name: "b", status: "needs_you", waiting: 1 },
    { name: "c", status: "idle" },
  ],
  errors: {},
  today: { costUSD: 1.5, tokens: 4000, known: true },
};
const api = async (method, path, body) => {
  calls.push(method + " " + path);
  if (path === "/api/runners") {
    if (mode === "runnersFail") throw new Error("ssh: could not reach the runner");
    return [
    { name: "hcc-dev", status: { target: "server:hcc-dev" } },
    { name: "desk", status: { target: "local" } },
    { name: "laptop", status: { target: "local" } },
    { name: "openclaw", status: null, error: "no route"}];
  }
  if (path === "/api/providers") {
    if (mode === "providersFail") throw new Error("models.yaml: provider stub: unknown type");
    return { providers: mode === "noProviders" ? [] : providers };
  }
  // The Control Center answers with the provider's own objects: an OpenAI-style
  // list carries "id", not "name".
  if (path === "/api/providers/old/models") throw new Error("a switched-off connection is not asked");
  if (path === "/api/providers/lab/models") {
    if (mode === "labFails") throw new Error("nothing is listening at ollama.home");
    return { models: mode === "noModels" ? [] : [{ id: "llama" }] };
  }
  if (path === "/api/providers/anth/models") return { models: mode === "noModels" ? [] : [{ id: "claude-x" }] };
  if (path === "/api/agents") return agentsPayload;
  if (path === "/api/harness/encode") {
    if (mode === "slowEncode") await slowGate;
    return { yaml: "apiVersion: hcc/v1alpha1\n", check: CHECK };
  }
  if (path === "/api/harnesses") {
    if (method !== "PUT") throw new Error("the library is saved with PUT, not " + method);
    return {};
  }
  if (path === "/api/runs") {
    if (mode === "needPassword") {
      const e = new Error("the runner needs a password");
      e.data = { needPassword: true };
      throw e;
    }
    if (mode === "runFails") throw new Error("the runner refused the job");
    return { job: { id: "job-9", harness: "check-the-backups", runner: "hcc-dev" } };
  }
  throw new Error("unexpected call " + method + " " + path);
};
let confirmed = null;
let went = "";
let said = [];
let mode = "ok";
let slowGate = Promise.resolve();
const deps = {
  h, api,
  badge: (t) => h("span", { class: "badge" }, String(t)),
  plural: (n, w) => n + " " + (n === 1 ? w : w + "s"),
  openConfirm: (c, handlers) => { confirmed = { c, handlers }; },
  go: (hash) => { went = hash; },
  say: (t) => { said.push(String(t)); },
  fail: () => {},
};
const root = document.createElement("div");
const view = homeView(deps, { root });
await view.load();

// The page asks one question and gives one box to answer it.
if (!hasText(root, "What should an agent do?")) throw new Error("Home does not ask the question");
const box = byTag(root, "textarea")[0];
if (!box) throw new Error("there is no box to write in");
// Only a runner that answers can be chosen, and it is said why not.
const runnerSel = byTag(root, "select")[0];
const runnerOpts = byTag(runnerSel, "option").map((o) => o.getAttribute("value") + ":" + (o.getAttribute("disabled") === null ? "on" : "off"));
if (!runnerOpts.includes("hcc-dev:on")) throw new Error("the reachable runner is not offered: " + runnerOpts);
if (!runnerOpts.some((o) => o.startsWith("openclaw:off"))) throw new Error("a silent runner is offered as if it worked: " + runnerOpts);
// Two runners that both answer for "local" are still two choices: picking
// one must not start the agent on the other.
if (!runnerOpts.includes("desk:on") || !runnerOpts.includes("laptop:on")) {
  throw new Error("runners with the same target collapsed: " + runnerOpts);
}
// The three choices that decide everything else.
const sels = byTag(root, "select").map((s) => byTag(s, "option").map((o) => o.textContent).join("/"));
if (!sels.some((o) => o.includes("anth"))) throw new Error("no connection to choose: " + sels.join(" | "));
// A connection that is switched off is not offered, and the first that is
// enabled is the one chosen.
{
  const provSel0 = byTag(root, "select")[1];
  const provOpts = byTag(provSel0, "option").map((o) => o.getAttribute("value"));
  if (provOpts.includes("old")) throw new Error("a switched-off connection is offered: " + provOpts);
  if (provSel0.value !== "lab") throw new Error("the first enabled connection is not preselected: " + provSel0.value);
}

// Choosing a connection asks it what models it has, and offers one.
const provSel = byTag(root, "select")[1];
provSel.value = "anth";
for (const fn of provSel.listeners.change || []) fn({});
await new Promise((r) => setTimeout(r, 0));
// The model is not a native select: the chip wears the whole chosen name and
// the open list holds the full names.
const modelBtn = byTag(root, "button").find((b) => String(b.className || "").split(" ").includes("model-value"));
if (!modelBtn || modelBtn.textContent !== "claude-x") {
  throw new Error("the model chip does not wear the chosen name: " + (modelBtn && modelBtn.textContent));
}
const modelPop = byTag(root, "div").find((d) => String(d.className || "").split(" ").includes("model-pop"));
if (!modelPop || !byTag(modelPop, "button").some((b) => b.textContent === "claude-x")) {
  throw new Error("the connection's models were not offered: " + (modelPop ? byTag(modelPop, "button").map((b) => b.textContent) : "no list"));
}
// When is not a native select either: the chip wears the chosen words and
// the open list holds the choices, so the caret follows the value directly.
const whenPop = byTag(root, "div").find((d) => String(d.className || "").split(" ").includes("model-pop")
  && byTag(d, "button").some((b) => b.textContent === "Custom cron"));
if (!whenPop || !byTag(whenPop, "button").some((b) => b.textContent === "Once now")
  || !byTag(whenPop, "button").some((b) => b.textContent === "Every morning")) {
  throw new Error("the when choices are incomplete");
}
// The cards, with what they say: every waiting agent gets its own row, with
// a link to its page.
const waitHref = (n) => byTag(root, "a").some((x) => x.getAttribute("href") === "#/agent/" + n);
if (!waitHref("a") || !waitHref("b")) {
  throw new Error("the waiting card does not list the waiting agents: " + root.textContent.slice(0, 200));
}
if (!hasText(root, "$1.50")) throw new Error("the spend card is wrong");

// The name comes from the sentence, not from a counter.
if (nameFrom("Check the nightly backups every day!") !== "check-the-nightly-backups") {
  throw new Error("name: " + nameFrom("Check the nightly backups every day!"));
}
// An apostrophe is inside a word, not a word break.
if (nameFrom("Summarise yesterday's backup log.") !== "summarise-yesterdays-backup-log") {
  throw new Error("apostrophe: " + nameFrom("Summarise yesterday's backup log."));
}
// A word that carries dashes joins with one dash between words, not a run
// of them (hcc-vdt1: "tree --version" used to name "tree---version").
if (nameFrom("tree --version") !== "tree-version") {
  throw new Error("dashes: " + nameFrom("tree --version"));
}

// The template is the safety promise, so what it sends is checked.
const doc = buildDoc({
  sentence: "Check the nightly backups and tell me what changed.",
  target: "server:hcc-dev", provider: { ...byName("anth") }, model: "claude-x", when: "once", cron: "",
});
if (doc.spec.runtime !== "claude-code") throw new Error("wrong runtime: " + doc.spec.runtime);
if (!doc.spec.session) throw new Error("a new agent should be one you can talk to: " + JSON.stringify(doc.spec));
if (doc.spec.permissions.secrets) throw new Error("the template hands secrets to the agent");
if ((doc.spec.permissions.credentials || []).join() !== "anth-key") {
  throw new Error("the only credential is the model's: " + (doc.spec.permissions.credentials || []).join());
}
const hosts = doc.spec.permissions.network.egress.map((e) => e.host);
if (hosts.join() !== "api.anthropic.com") throw new Error("egress is not just the model: " + hosts.join());
// The port the model lives on is part of the grant: an allowlist of 443
// would not let an endpoint on 11234 through, and the check would say so.
if ((doc.spec.permissions.network.egress[0].ports || []).length !== 0) {
  throw new Error("https on 443 needs no port written out: " + JSON.stringify(doc.spec.permissions.network.egress));
}
const ported = buildDoc({
  sentence: "Summarise the log.", target: "server:hcc-dev",
  provider: { name: "mlx", url: "http://mac.fritz.box:11234", private: true }, model: "llama", when: "once", cron: "",
});
const pe = ported.spec.permissions.network.egress[0];
if (pe.host !== "mac.fritz.box" || (pe.ports || []).join() !== "11234") {
  throw new Error("a model on its own port: " + JSON.stringify(pe));
}
const plain = buildDoc({
  sentence: "Summarise the log.", target: "server:hcc-dev",
  provider: { name: "mlx", url: "http://mac.fritz.box", private: true }, model: "llama", when: "once", cron: "",
});
if ((plain.spec.permissions.network.egress[0].ports || []).join() !== "80") {
  throw new Error("http needs port 80 named: " + JSON.stringify(plain.spec.permissions.network.egress[0]));
}
if (doc.spec.model.endpoint !== "https://api.anthropic.com") throw new Error("the endpoint is missing: " + JSON.stringify(doc.spec.model));
if (doc.spec.model.credential !== "anth-key") throw new Error("the model's credential is missing: " + JSON.stringify(doc.spec.model));
if (doc.spec.permissions.network.allowPrivateNetworks) throw new Error("a public model does not need private networks");
if (doc.spec.trigger) throw new Error("an agent started now should not be scheduled: " + JSON.stringify(doc.spec));
if (doc.metadata.name !== "check-the-nightly-backups") throw new Error("name: " + doc.metadata.name);

// A model on the home network needs the private switch, and says so.
const localDoc = buildDoc({
  sentence: "Summarise the log.", target: "server:hcc-dev",
  provider: { ...byName("lab"), private: true }, model: "llama", when: "once", cron: "",
});
if (!localDoc.spec.permissions.network.allowPrivateNetworks) throw new Error("a local model cannot be reached without it");
const localHosts = localDoc.spec.permissions.network.egress.map((e) => e.host);
if (localHosts.join() !== "ollama.home") throw new Error("local egress: " + localHosts.join());

// "Every morning" is a schedule, and it says which.
const daily = buildDoc({
  sentence: "Check the backups.", target: "server:hcc-dev", provider: { ...byName("anth") }, model: "claude-x",
  when: "morning", cron: "",
});
if (daily.spec.trigger.schedule !== "0 7 * * *") throw new Error("morning schedule: " + JSON.stringify(daily.spec.trigger));
const custom = buildDoc({
  sentence: "Check the backups.", target: "server:hcc-dev", provider: { ...byName("anth") }, model: "claude-x",
  when: "cron", cron: "15 4 * * 1",
});
if (custom.spec.trigger.schedule !== "15 4 * * 1") throw new Error("custom cron: " + JSON.stringify(custom.spec.trigger));
// A scheduled agent is not a conversation waiting for you: a run that holds
// its VM waiting would pile up behind the next one.
if (daily.spec.session) throw new Error("a scheduled agent should not wait for a person: " + JSON.stringify(daily.spec));

// Creating one shows what it may do before anything runs.
box.value = "Check the nightly backups and tell me what changed.";
for (const fn of box.listeners.input || []) fn({});
const create = all(root, "home-create")[0];
if (!create) throw new Error("there is no Create agent button");
create.click();
await new Promise((r) => setTimeout(r, 0));
if (!confirmed) throw new Error("nothing was confirmed before starting");
if (!calls.includes("POST /api/harness/encode")) throw new Error("the file was never written by the server");
// The dialog carries the document's own name for the title's fallback.
if (confirmed.handlers.name !== "check-the-nightly-backups") {
  throw new Error("the dialog does not carry the document's name: " + JSON.stringify(confirmed.handlers.name));
}
if (confirmed.c.explain[0] !== CHECK.explain[0]) throw new Error("the confirmation does not carry the explanation");

// A second click while the server is still writing the file cannot start a
// second one: what is confirmed has to be what is on the screen.
mode = "slowEncode";
let releaseEncode;
slowGate = new Promise((r) => { releaseEncode = r; });
calls.length = 0;
create.click();
create.click();
await new Promise((r) => setTimeout(r, 0));
const encCalls = calls.filter((c) => c === "POST /api/harness/encode").length;
releaseEncode();
await new Promise((r) => setTimeout(r, 0));
if (encCalls !== 1) throw new Error("two encodes were in flight: " + encCalls);
mode = "ok";

// What is confirmed names the agent it creates: a person must be able to see
// which one is about to be written.
const FACTS = {
  runner: "hcc-dev", target: "server:hcc-dev", model: "claude-x", connection: "anth",
  whenText: "Once now", sessionText: "You can keep talking to it for 30m after each turn.",
};
const body = confirmBody(deps, { check: CHECK, facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {} });
if (!hasText(body, "check-the-backups")) throw new Error("the dialog does not name the agent: " + body.textContent.slice(0, 160));
const bodyText = body.textContent;
if (bodyText.indexOf("medium") > bodyText.indexOf("Runs the claude-code agent")) {
  throw new Error("the risk does not come first: " + bodyText.slice(0, 200));
}
if (!hasText(body, "Because it talks to a model")) throw new Error("the reasons are missing");
if (!hasText(body, "api.anthropic.com")) throw new Error("what it may reach is missing");
if (!hasText(body, "hcc-dev")) throw new Error("where it runs is missing");
if (!hasText(body, "claude-x")) throw new Error("the model is missing");
if (!hasText(body, "1,000,000 tokens")) throw new Error("the budget is missing");
if (!hasText(body, "Once now")) throw new Error("when it runs is missing");
const folded = byTag(body, "details")[0];
if (!folded) throw new Error("the rest is not folded under a heading");
if (!hasText(folded, "Runs the claude-code agent")) throw new Error("the full explanation is not in the fold");

// A check that failed carries no name of its own (the server could not
// parse the document to read one): the title falls back to the name the
// page built the document with, never "undefined" (hcc-0oei).
const failedCheck = {
  valid: false, name: "", risk: "", trigger: "", reasons: [], explain: [],
  errors: ["kind: must be \"Harness\", got \"Agent\""],
  reach: { hosts: [] }, maxTokens: 0, maxCostUSD: 0,
};
const badBody = confirmBody(deps, {
  check: failedCheck, name: "check-the-backups", facts: FACTS,
  onStart: () => {}, onEdit: () => {}, onBack: () => {},
});
if (!hasText(badBody, "Start \"check-the-backups\"?")) {
  throw new Error("a failed check does not name the agent: " + badBody.textContent.slice(0, 160));
}
if (badBody.textContent.includes("undefined")) throw new Error("the dialog says undefined");
if (!hasText(badBody, "cannot be started")) throw new Error("the failed check does not say why it cannot start");

// A schedule says when, in the clock it is written in.
const dailyBody = confirmBody(deps, {
  check: { ...CHECK, trigger: "schedule" },
  facts: { ...FACTS, whenText: "Every morning (07:00 UTC on the runner)" },
  onStart: () => {}, onEdit: () => {}, onBack: () => {},
});
if (!hasText(dailyBody, "07:00 UTC")) throw new Error("a schedule does not say which clock: " + dailyBody.textContent.slice(0, 200));

// A supervisor names the agents it will take before a person says yes:
// which agents it watches is part of what they approve.
const supBody = confirmBody(deps, {
  check: { ...CHECK, supervises: ["worker", "other"] },
  facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {},
});
if (!hasText(supBody, "supervise worker, other")) throw new Error("the dialog does not name the agents: " + supBody.textContent.slice(0, 300));
const plainBody2 = confirmBody(deps, { check: CHECK, facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {} });
if (hasText(plainBody2, "supervise")) throw new Error("an ordinary harness claims agents");
if (!hasText(dailyBody, "without anyone asking again")) {
  throw new Error("adding a schedule is not said out loud: " + dailyBody.textContent.slice(0, 240));
}

// A harness the engine calls invalid cannot be started from here.
const bad = confirmBody(deps, {
  check: { ...CHECK, valid: false, errors: ["spec.model.endpoint: host looks internal"] },
  facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {},
});
const badStart = all(bad, "home-start")[0];
if (!badStart) throw new Error("an invalid harness has no way out at all");
if (badStart.getAttribute("disabled") === null) throw new Error("Start is offered for a harness that is not valid");
if (!hasText(bad, "host looks internal")) throw new Error("the reason it is not valid is hidden");

// A model at a switched-off connection: the dialog says the sentence
// out loud (not in a hover a phone cannot read) and Start stays off.
const offBody = confirmBody(deps, {
  check: { ...CHECK, offConnection: "lab", offWhy: "check-the-backups uses the connection lab, which is switched off. Switch it on in Models > Connections, or edit the agent to use another connection." },
  facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {},
});
if (!hasText(offBody, "uses the connection lab, which is switched off")) {
  throw new Error("the off connection is not said out loud: " + offBody.textContent.slice(0, 300));
}
const offStart = all(offBody, "home-start")[0];
if (offStart.getAttribute("disabled") === null) throw new Error("Start is offered for a connection that is switched off");
// An ordinary check shows neither the box nor a disabled Start.
const plainOff = confirmBody(deps, { check: CHECK, facts: FACTS, onStart: () => {}, onEdit: () => {}, onBack: () => {} });
if (hasText(plainOff, "switched off")) throw new Error("an ordinary dialog warns about nothing");
if (all(plainOff, "home-start")[0].getAttribute("disabled") !== null) throw new Error("an ordinary Start is disabled");

// "Start" saves it, starts it, and opens its page.
calls.length = 0;
await confirmed.handlers.onStart();
if (!calls.includes("PUT /api/harnesses")) throw new Error("the harness was not saved: " + calls.join());
if (!calls.includes("POST /api/runs")) throw new Error("nothing was started: " + calls.join());
if (went !== "#/agent/check-the-backups") throw new Error("it did not open the agent page: " + went);

// "Edit details" saves it and opens the form, without starting anything.
confirmed = null;
create.click();
await new Promise((r) => setTimeout(r, 0));
calls.length = 0;
went = "";
await confirmed.handlers.onEdit();
if (!calls.includes("PUT /api/harnesses")) throw new Error("the harness was not saved: " + calls.join());
if (calls.includes("POST /api/runs")) throw new Error("Edit details started a run");
if (went !== "#/harness/check-the-backups") throw new Error("it did not open the form: " + went);

// Credentials that are copied to the runner first are said, not thrown.
mode = "needPassword";
confirmed = null;
create.click();
await new Promise((r) => setTimeout(r, 0));
went = "";
await confirmed.handlers.onStart();
if (!said.some((t) => t.includes("needs your password"))) throw new Error("the password step is a dead end: " + said.join(" | "));
if (went !== "") throw new Error("it left the page without starting anything");

// A run that fails after saving says the agent was saved, so the file in the
// library is not a mystery.
mode = "runFails";
confirmed = null;
create.click();
await new Promise((r) => setTimeout(r, 0));
await confirmed.handlers.onStart();
if (!said.some((t) => t.toLowerCase().includes("saved") && t.includes("did not start"))) {
  throw new Error("a saved agent that never started is not explained: " + said.join(" | "));
}
mode = "ok";

// A name that is already taken is not written over.
agentsPayload = {
  agents: [
    { name: "check-the-nightly-backups", status: "idle" },
    { name: "a", status: "needs_you", approvals: 1 },
    { name: "b", status: "needs_you", waiting: 1 },
    { name: "c", status: "idle" },
  ],
  errors: {},
  today: { costUSD: 1.5, tokens: 4000, known: true },
};
const root3 = document.createElement("div");
const view3 = homeView(deps, { root: root3 });
await view3.load();
const box3 = byTag(root3, "textarea")[0];
box3.value = "Check the nightly backups and tell me what changed.";
for (const fn of box3.listeners.input || []) fn({});
calls.length = 0;
confirmed = null;
all(root3, "home-create")[0].click();
await new Promise((r) => setTimeout(r, 0));
if (confirmed) throw new Error("an existing agent was about to be overwritten");
if (!said.some((t) => t.includes("check-the-nightly-backups"))) {
  throw new Error("the taken name is not named: " + said.join(" | "));
}
if (calls.includes("POST /api/harness/encode")) throw new Error("it wrote a file over an existing agent");

// A page with no model connection says so, and shows the way out, instead of
// offering a button that cannot do anything.
mode = "noProviders";
const root4 = document.createElement("div");
const view4 = homeView(deps, { root: root4 });
await view4.load();
if (all(root4, "home-create").length !== 0) {
  throw new Error("Create agent is offered with no connection to run on");
}
if (!hasText(root4, "Settings")) {
  throw new Error("no connection does not say where to add one: " + root4.textContent.slice(0, 240));
}
if (!hasText(root4, "form")) throw new Error("there is no way to the form: " + root4.textContent.slice(0, 200));
mode = "noModels";
const root5 = document.createElement("div");
const view5 = homeView(deps, { root: root5 });
await view5.load();
if (all(root5, "home-create").length !== 0) {
  throw new Error("Create agent is offered when no model can be chosen");
}
if (!hasText(root5, "did not list its models")) {
  throw new Error("it does not say why nothing can be chosen: " + root5.textContent.slice(0, 240));
}
if (!hasText(root5, "form")) throw new Error("there is no way to the form when the models are unknown: " + root5.textContent.slice(0, 200));
// One connection that does not answer is not the end of it: another may.
if (!hasText(root5, "another connection")) {
  throw new Error("it does not say to try another connection: " + root5.textContent.slice(0, 240));
}
mode = "ok";

// One source that cannot be read must not blank the page: the person still
// sees the choices that do work and the cards that do answer.
mode = "providersFail";
const root7 = document.createElement("div");
const view7 = homeView(deps, { root: root7 });
await view7.load();
if (byTag(root7, "select").length === 0) {
  throw new Error("a broken connection list took the whole page with it: " + root7.textContent.slice(0, 240));
}
if (!hasText(root7, "Waiting for you")) throw new Error("the cards vanished with the connections");
if (!hasText(root7, "connections")) throw new Error("it does not say what could not be read: " + root7.textContent.slice(0, 240));
mode = "runnersFail";
const root8 = document.createElement("div");
const view8 = homeView(deps, { root: root8 });
await view8.load();
if (!hasText(root8, "runners could not be read")) {
  throw new Error("a broken runner list is not said: " + root8.textContent.slice(0, 240));
}
mode = "ok";

// A connection that will not answer does not leave the page without a model:
// the next enabled one that lists models is used, and said out loud.
mode = "labFails";
const root9 = document.createElement("div");
const view9 = homeView(deps, { root: root9 });
await view9.load();
const m9 = byTag(root9, "button").find((b) => String(b.className || "").split(" ").includes("model-value"));
if (!m9 || m9.textContent !== "claude-x") {
  throw new Error("the next connection's models were not offered: " + (m9 && m9.textContent));
}
if (!hasText(root9, "anth")) throw new Error("it does not say which connection the models come from");
if (!hasText(root9, "lab")) throw new Error("it does not say which connection did not answer");
mode = "ok";

// A day whose money is not known is not a bill, and the tokens are still said.
agentsPayload = { agents: [{ name: "a", status: "idle" }], errors: {}, today: { costUSD: 0, tokens: 900, known: false } };
const root2 = document.createElement("div");
const view2 = homeView(deps, { root: root2 });
await view2.load();
if (hasText(root2, "$0.00")) throw new Error("an unpriced day is shown as a number");
if (!hasText(root2, "Nothing waits for you")) {
  throw new Error("the waiting card vanished instead of saying nothing waits: " + root2.textContent.slice(0, 200));
}
if (!hasText(root2, "900 tokens")) throw new Error("the tokens that were counted are not shown");

// A runner that did not answer takes its spending with it, and the card says so.
agentsPayload = {
  agents: [{ name: "a", status: "idle" }],
  errors: { openclaw: "no route" },
  today: { costUSD: 2.5, tokens: 1000, known: true },
};
const root6 = document.createElement("div");
const view6 = homeView(deps, { root: root6 });
await view6.load();
if (!hasText(root6, "did not answer")) {
  throw new Error("a silent runner leaves a confident total behind: " + root6.textContent.slice(0, 240));
}
// The cards and the names that are taken come from the answer the sidebar
// already polls, so a page that stands open does not go stale - and Home
// does not ask every runner a second time for what the shell is holding.
const rootA = document.createElement("div");
const agentsBefore = calls.filter((c) => c === "GET /api/agents").length;
const viewA = homeView(Object.assign({}, deps, { agentsNow: () => agentsPayload }), { root: rootA });
await viewA.load();
if (calls.filter((c) => c === "GET /api/agents").length !== agentsBefore) {
  throw new Error("Home asked the runners again for what the shell already had");
}
if (!hasText(rootA, "Waiting for you")) throw new Error("the answer the shell held did not fill the cards");
viewA.set({ agents: [{ name: "quiet", status: "idle" }], errors: {}, today: { costUSD: 3.25, tokens: 10, known: true } });
if (!hasText(rootA, "$3.25")) throw new Error("a later answer did not reach the spend card: " + rootA.textContent.slice(0, 240));
if (!hasText(rootA, "Nothing waits for you")) throw new Error("a later answer did not reach the waiting card");

console.log("OK");
`

const sessionBody = `
const { sessionView } = await import(new URL("__SESSION_JS__"));

const answer = {
  events: [
    { seq: 1, at: "2026-12-02T00:00:00Z", kind: "text", author: "agent", text: "I wrote <b>answer.txt</b>" },
    { seq: 2, at: "2026-12-02T00:00:01Z", kind: "tool", author: "agent", text: "Write: answer.txt" },
    { seq: 3, at: "2026-12-02T00:00:02Z", kind: "message", author: "user", text: "and now?" },
    { seq: 4, at: "2026-12-02T00:00:03Z", kind: "turn_end", author: "system", text: "success" },
  ],
};
let asked = [];
let jobState = "running"; // what the job reports when the view asks again
const api = async (method, path) => {
  asked.push(method + " " + path);
  if (path.includes("/session")) {
    const m = path.match(/after=(\\d+)/);
    const after = m ? Number(m[1]) : 0;
    return { events: answer.events.filter((e) => e.seq > after) };
  }
  return { state: jobState, usage: null };
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "running", usage: null });

// The two poll loops are the first two intervals the view set.
await timers[0]();
await timers[0]();

const log = root.childNodes[0].childNodes[1];
const rows = log.childNodes;
if (rows.length !== 4) throw new Error("the conversation shows " + rows.length + " rows, want 4");
if (rows[0].tagName !== "div") throw new Error("a spoken line is not a row");
if (!rows[0].textContent.includes("I wrote <b>answer.txt</b>")) {
  throw new Error("the agent's text is not shown as text: " + rows[0].textContent);
}
if (rows[1].tagName !== "details") throw new Error("a tool call must be one line that opens");
if (!rows[2].textContent.includes("You")) throw new Error("a message is not labelled: " + rows[2].textContent);
// A second poll with nothing new must not repeat anything.
await timers[0]();
if (log.childNodes.length !== 4) throw new Error("rows were duplicated: " + log.childNodes.length);

// An ended session must stop offering to write to it: the runner refuses a
// message with 409, and a button that does nothing but error is a lie.
jobState = "succeeded";
await timers[1]();
const actions = find(root, ".session-send-actions");
const endBtn = findByText(actions, "End session");
if (!endBtn) throw new Error("the End session button is missing altogether");
if (endBtn.hidden !== true) throw new Error("End session is still offered after the session ended");
if (findByText(actions, "Send").disabled !== true) throw new Error("Send is still enabled after the session ended");
if (find(root, ".session-send").childNodes[0].disabled !== true) {
  throw new Error("the input is still enabled after the session ended");
}
console.log("OK");
`

const agentBody = `
const { agentView, agentHash, deadLink } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };

const CHECK = {
  valid: true, name: "my agent", target: "server:hcc-dev", risk: "medium", reasons: ["it can connect to 1 named host"],
  explain: ["It may reach 2 addresses."], trigger: "",
  reach: { hosts: [{ host: "api.example.com", ports: [443] }, { host: "*.files.example.com", ports: [443] }], private: true },
  maxCostUSD: 2.5, maxTokens: 40000,
};
function job(state, extra) {
  return Object.assign({ id: "job-1", harness: "my agent", runner: "r", state: state, model: "opus",
    created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z",
    usage: { inputTokens: 1000, outputTokens: 200, costUSD: 0.5, costKnown: true } }, extra || {});
}
// Two approvals are waiting: one on this run, one on another. Only the
// first belongs on this page.
const APPROVALS = { approvals: [
  { id: "ap1", jobId: "job-1", runner: "r", harness: "my agent", actions: ["http.post"],
    method: "POST", host: "api.example.com", path: "/v1/x", details: [], expires: "2026-12-02T01:00:00Z" },
  { id: "ap2", jobId: "job-9", runner: "r", harness: "my agent", actions: ["git.push"],
    method: "POST", host: "git.example.com", path: "/push", details: [], expires: "2026-12-02T01:00:00Z" },
] };

// One gate on this run was already answered, by a supervisor, with a reason.
const DECISIONS = { decisions: [
  { id: "ap0", jobId: "job-1", runner: "r", harness: "my agent", approved: true, decidedBy: "supervisor",
    reason: "it looked safe", decided: "2026-12-02T00:04:00Z",
    method: "POST", host: "api.example.com", path: "/v1/x", actions: ["http.post"] },
  { id: "ap9", jobId: "job-9", runner: "r", harness: "my agent", approved: false, decidedBy: "user",
    reason: "not this run's business", decided: "2026-12-02T00:03:00Z",
    method: "POST", host: "git.example.com", path: "/push", actions: ["git.push"] },
] };

// A console as the guest really prints it: the virtual machine starting, the
// agent's own words between the two markers, then the machine stopping.
const CONSOLE_LINES = [
  "2026-11-18T20:30.130088878 [job-1:main] Running Firecracker v1.17.0",
  "2026-11-18T20:30.150000000 [job-1:main] Successfully started microvm",
  "HCC-GUEST-UP kernel=6.1.188 runtime=claude-code",
  "HCC-TOOLS installed: curl",
  "HCC-RESULT-BEGIN",
  "^[[?25hHCC-RESULTS saved",
  "Yes, the server is reachable.",
  "https://truenas.fritz.box answered with HTTP 302 in 0.024s.",
  "HCC-RESULT-END exit=0",
  "^[[?25hreboot: Power down",
];
const CONSOLE = () => CONSOLE_LINES.join("\n");
let scheds = [{ id: "sch-1", runner: "r", harness: "my agent", cron: "0 7 * * *", state: "active",
  nextRun: "2026-12-03T07:00:00Z", runs: 3 }];
let current = job("waiting", { session: true, lastEvent: "2026-12-02T00:05:00Z" });
const runs = [];
for (let i = 0; i < 14; i++) runs.push(job("succeeded", { id: "job-" + i }));
const posted = [];
const api = async (method, path, body) => {
  posted.push(method + " " + path + (body ? " " + JSON.stringify(body) : ""));
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: runs, errors: {} };
  if (path === "/api/approvals") return APPROVALS;
  if (path === "/api/approvals/decisions") return DECISIONS;
  if (path === "/api/schedules") return { schedules: scheds, errors: {} };
  if (path.endsWith("/console")) return { text: CONSOLE() };
  if (path.endsWith("/session")) {
    return { events: [{ seq: 1, at: "2026-12-02T00:05:00Z", kind: "text", author: "agent", text: "waiting for you" }] };
  }
  if (path.endsWith("/jobs/job-1")) return current;
  return {};
};
const deps = {
  h, api, fail: (e) => { globalThis.__fail = String((e && e.message) || e); }, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtDuration: () => "5m", fmtBytes: (n) => n + " B",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView,
  confirmRun: async () => true,
};

const say = (el) => (el.textContent || "").replace(/\\s+/g, " ").trim();
const walk = (el, out = []) => {
  for (const c of el.childNodes || []) { out.push(c); walk(c, out); }
  return out;
};
const byClass = (el, cls) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const button = (el, text) => walk(el).find((c) => c.tagName === "button" && c.textContent === text) || null;
const linkTo = (el, hrefStart) =>
  walk(el).find((c) => c.tagName === "a" && String(c.getAttribute("href") || "").startsWith(hrefStart)) || null;

async function render(state, extra) {
  current = job(state, extra);
  const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
  await view.load();
  return view;
}
const top = (v) => find(v.root, ".agent-top");

// A live session that waits for you: the conversation, and the state in the
// words a person would use.
let view = await render("waiting", { session: true, lastEvent: "2026-12-02T00:05:00Z" });
if (!top(view) || !say(top(view)).includes("my agent")) throw new Error("the page does not say which agent it is");
if (!say(top(view)).includes("waits for you")) throw new Error("a waiting session is not said in plain words: " + say(top(view)));
if (!find(view.root, ".session-send")) throw new Error("a live session has no way to answer it");
// The desktop keeps the old shape: the asks header above the run, and
// End session in the reply row - the phone reshapes both, not this.
if (!say(find(view.root, ".session-send-actions")).includes("End session")) {
  throw new Error("the desktop reply row lost End session");
}
const dcol = find(view.root, ".agent-col");
const dcls = (c) => (c.className || "").toString();
const dAsk = dcol.childNodes.findIndex((c) => dcls(c).includes("agent-asks"));
const dMid = dcol.childNodes.findIndex((c) => dcls(c).includes("agent-tabpanel"));
if (!(dAsk >= 0 && dAsk < dMid)) throw new Error("the desktop moved the asks below the conversation");

// The panel: what it runs on, what it may reach, what it may spend, and what
// else this agent has run.
const panel = find(view.root, ".agent-panel");
if (!panel) throw new Error("there is no context panel");
if (!say(panel).includes("opus")) throw new Error("the panel does not say which model");
// A host's own words, without the sentence that explains it.
const said = (el) => (el.childNodes || [])
  .filter((c) => !(c.className || "").split(" ").includes("tip"))
  .map((c) => c.textContent || "").join("").trim();
const hosts = byClass(view.root, "agent-host");
if (hosts.length !== 2 || said(hosts[0]) !== "api.example.com") {
  throw new Error("May reach is wrong: " + hosts.map((x) => said(x)).join("/"));
}
if (!hosts[0].getAttribute("title") || !hosts[0].getAttribute("aria-describedby")) {
  throw new Error("a host is listed without saying what it is about it");
}
if (!say(view.root).includes("your own network")) throw new Error("private-network access is not said out loud");
if (!say(view.root).includes("$2.50")) throw new Error("the spend limit is not shown: " + say(view.root).slice(0, 90));
if (!say(view.root).includes("0 7 * * *")) throw new Error("the schedule of this agent is not shown: " + say(view.root).slice(0, 120));
// The runs tab is the Runs page's table: its rows are the table's rows,
// and a row click opens the run the way the schedules table does - no
// bare "open" column beside a row that already opens.
const runRows = walk(view.root).filter((c) => c.tagName === "tr" && walk(c).some((x) => x.tagName === "td"));
if (runRows.length !== 10) throw new Error("Runs shows " + runRows.length + " rows, want the last 10");
if (linkTo(runRows[0], "#/job/")) throw new Error("the runs panel still wears an open link");
globalThis.location.hash = "";
runRows[0].click();
if (!location.hash.startsWith("#/job/r/")) {
  throw new Error("a run in the panel does not open on row click: " + location.hash);
}

// An approval of THIS run is decided here, not in a banner elsewhere.
const cards = byClass(view.root, "approval");
if (cards.length !== 1) throw new Error("the page shows " + cards.length + " approval cards, want only this run's");
if (!say(cards[0]).includes("api.example.com")) throw new Error("the approval does not say what it asks");
if (!button(cards[0], "Approve") || !button(cards[0], "Deny")) throw new Error("the approval has no decision buttons");
button(cards[0], "Deny").click();
await new Promise((r) => setTimeout(r, 0));
if (!posted.some((p) => p.startsWith("POST /api/runners/r/approvals/ap1"))) {
  throw new Error("Deny did not reach the runner: " + posted.join(" | "));
}

// The actions.
if (!button(view.root, "Run now")) throw new Error("there is no Run now");
if (linkTo(view.root, "#/harness/")) throw new Error("the header still wears an Edit button");
// The cancel lives in the header's dots menu, as it does for a person.
const dotsBtn = walk(view.root).find((c) => c.tagName === "button"
  && String(c.getAttribute("aria-label") || "").startsWith("More for"));
if (!dotsBtn) throw new Error("the header has no dots");
dotsBtn.click();
const menuLayer = document.body.querySelectorAll(".row-pop-layer")[0];
if (!button(menuLayer, "Cancel run")) throw new Error("a session that runs offers no way to cancel it");

// A running job that is not a session: its console, no input, Stop offered.
view = await render("running");
if (find(view.root, ".session-send")) throw new Error("a job that is not a session offers an input");
if (!say(view.root).includes("Running Firecracker")) throw new Error("the console is not shown while it runs");
if (find(view.root, ".agent-answer")) throw new Error("a run that has not finished shows an answer it has not given");
if (byTag(view.root, "details").length !== 0) throw new Error("a running job's console is folded away before it is over");
const dots2 = walk(view.root).find((c) => c.tagName === "button"
  && String(c.getAttribute("aria-label") || "").startsWith("More for"));
if (!dots2) throw new Error("the header has no dots");
dots2.click();
if (!button(document.body.querySelectorAll(".row-pop-layer")[0], "Cancel run")) {
  throw new Error("a running job offers no way to cancel it");
}

// A finished job: no Stop, and what it handed back.
view = await render("succeeded", { finished: "2026-12-02T00:10:00Z", results: { files: 2, bytes: 100 } });
if (button(view.root, "Cancel run")) throw new Error("a finished job still offers cancel");
if (!say(top(view)).includes("finished")) throw new Error("a finished run is not said as finished: " + say(top(view)));
// A finished run leads with what the agent said, not with the machine that
// started it: the answer first, then the files, then the technical log.
const answer = find(view.root, ".agent-answer");
if (!answer) throw new Error("a finished run does not show its answer");
if (!say(answer).includes("the server is reachable")) throw new Error("the answer is not the agent's words: " + say(answer));
if (say(answer).includes("Firecracker") || say(answer).includes("HCC-")) {
  throw new Error("the answer carries machine noise or the markers: " + say(answer));
}
if (byClass(view.root, "agent-answer")[0].childNodes.some((c) => c.tagName === "b")) {
  throw new Error("the answer is not plain text");
}
const log = byTag(view.root, "details")[0];
if (!log || !say(log).includes("Running Firecracker")) throw new Error("the technical log does not hold the full console");
const summary = (log.childNodes || []).find((c) => c.tagName === "summary");
if (!summary || !say(summary).includes("Technical log")) throw new Error("the technical log has no summary that says what it is");
const order = walk(view.root).filter((c) => (c.className || "").toString().includes("agent-answer") ||
  (c.className || "").toString().includes("agent-log"));
if (order.length < 2 || !walk(order[0]).length && false) throw new Error("the answer and the log are not both on the page");
if (!say(view.root).includes("Download")) throw new Error("the results are not offered");
if (say(view.root).indexOf("Yes, the server is reachable") > say(view.root).indexOf("Download")) {
  throw new Error("the answer comes after the files; a newcomer reads the answer first");
}

// An agent that printed nothing says so, instead of an empty box.
const full = CONSOLE_LINES.slice();
CONSOLE_LINES.length = 0;
CONSOLE_LINES.push("2026-11-18T20:30.15 [job-1:main] Successfully started microvm",
  "HCC-RESULT-BEGIN", "HCC-RESULT-END exit=0", "reboot: Power down");
view = await render("succeeded", { finished: "2026-12-02T00:10:00Z" });
if (!say(view.root).includes("The agent printed nothing.")) {
  throw new Error("an empty answer is not said: " + say(find(view.root, ".agent-tabpanel")).slice(0, 120));
}
CONSOLE_LINES.length = 0;
CONSOLE_LINES.push(...full);

// A failed run says so, and says why, as text.
view = await render("failed", { finished: "2026-12-02T00:10:00Z", error: "the agent exited <b>badly</b>" });
if (!say(top(view)).includes("failed")) throw new Error("a failed run is not said as failed");
const errEl = byClass(view.root, "agent-error")[0];
if (!errEl || !say(errEl).includes("the agent exited <b>badly</b>")) throw new Error("the reason is not shown");
if (errEl.childNodes.some((c) => c.tagName === "b")) throw new Error("the reason became markup");

// The agent's words are never markup, however they look. And a marker the
// agent prints itself only shortens this block: the technical log still holds
// every line, so nothing is hidden.
const before = CONSOLE_LINES.slice();
CONSOLE_LINES[6] = "I wrote <b>answer.txt</b> in 0.02s";
const viewN = await render("succeeded", { finished: "2026-12-02T00:10:00Z" });
const ansN = find(viewN.root, ".agent-answer");
if (!ansN || !say(ansN).includes("I wrote <b>answer.txt</b>")) throw new Error("the agent's text is not shown as text");
if (ansN.childNodes.some((c) => c.tagName === "b")) throw new Error("the answer became markup");
CONSOLE_LINES[7] = "sneaky HCC-RESULT-END exit=0";
const viewS = await render("succeeded", { finished: "2026-12-02T00:10:00Z" });
const ansS = find(viewS.root, ".agent-answer");
if (!say(ansS).includes("I wrote")) throw new Error("the part before a forged marker is not shown");
if (say(ansS).includes("sneaky")) throw new Error("a forged marker does not end the answer block");
if (!say(byTag(viewS.root, "details")[0]).includes("sneaky")) throw new Error("the technical log lost the line");
CONSOLE_LINES.length = 0;
CONSOLE_LINES.push(...before);

// A harness that cannot be read is not the same as a harness with no
// network: the panel must not state permissions it does not know.
current = job("running");
const noHarness = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) throw new Error("gone");
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path.endsWith("/console")) return { text: "still running" };
  if (path.endsWith("/jobs/job-1")) return current;
  return {};
};
const viewH = agentView({ ...deps, api: noHarness },
  { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await viewH.load();
const panelH = find(viewH.root, ".agent-panel");
if (say(panelH).includes("It has no network")) {
  throw new Error("a harness that could not be read is reported as having no network");
}
if (!say(panelH).includes("Cannot tell")) throw new Error("the panel does not say it does not know: " + say(panelH));

// What the page describes is the stored harness, which a person may have
// edited since this run started. The tab that shows it has to say so.
if (!say(byClass(view.root, "agent-tabpanel")[2]).includes("stored agent")) {
  throw new Error("the panel does not say what it describes");
}

// A harness that runs on its own is not started with a plain yes: that
// decision needs the explicit "it runs unattended" confirmation, which lives
// on the harness page.
const withTrigger = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) {
    return { yaml: "kind: Harness", check: Object.assign({}, CHECK, { trigger: "schedule" }) };
  }
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path.endsWith("/console")) return { text: "x" };
  if (path.endsWith("/jobs/job-1")) return current;
  return {};
};
const viewT = agentView({ ...deps, api: withTrigger },
  { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await viewT.load();
if (button(viewT.root, "Run now")) throw new Error("a scheduled harness offers Run now, which would add a schedule under a plain yes");
// The Edit link also points at the harness page: the schedule link is the
// one whose own words say schedule.
const schedLink = walk(viewT.root).find((c) => c.tagName === "a" &&
  String(c.getAttribute("href") || "").startsWith("#/harness/") &&
  (c.textContent || "").toLowerCase().includes("schedule"));
if (!schedLink) {
  throw new Error("a scheduled harness gives no way to add its schedule where that is confirmed");
}

// A start is never confirmed on a check that could not be read.
posted.length = 0;
let toldH = "";
const viewH2 = agentView({ ...deps, api: noHarness, say: (m) => { toldH = m; } },
  { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await viewH2.load();
button(viewH2.root, "Run now").click();
await new Promise((r) => setTimeout(r, 0));
if (posted.some((x) => x.startsWith("POST /api/runs"))) throw new Error("it started a harness it could not read");
if (!toldH.includes("nothing was started")) throw new Error("it stayed silent about the start it refused: " + toldH);

// When the runner wants a password the agent page cannot take, it says where
// to go instead of showing a message that leads nowhere.
let toldP = "";
const pwApi = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/runs") {
    const e = new Error("the runner's server needs your password to copy the credentials");
    e.data = { needPassword: true };
    throw e;
  }
  return noHarness(method, path);
};
const viewP = agentView({ ...deps, api: pwApi, say: (m) => { toldP = m; } },
  { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await viewP.load();
button(viewP.root, "Run now").click();
await new Promise((r) => setTimeout(r, 0));
if (!toldP.includes("its page")) throw new Error("the password dead end is not explained: " + toldP);

// One load at a time: a runner slower than the poll must not stack loads up.
view = await render("running");
posted.length = 0;
await view.load();
const oneLoad = posted.length;
posted.length = 0;
await Promise.all([view.load(), view.load(), view.load()]);
if (posted.length > oneLoad) {
  throw new Error("three loads at once made " + posted.length + " calls, one load makes " + oneLoad);
}

// A run that is over stops being asked about; one that waits or works does not.
view = await render("succeeded", { finished: "2026-12-02T00:10:00Z" });
if (!view.settled()) throw new Error("a finished run keeps polling every runner");
view = await render("running");
if (view.settled()) throw new Error("a running job stops being watched");
view = await render("waiting", { session: true, lastEvent: "2026-12-02T00:05:00Z" });
if (view.settled()) throw new Error("a live session stops being watched");

// A deep link to a run nothing can answer about says so, and gives a way
// back. An empty main area is not an explanation.
const dead = deadLink(deps, { runner: "old-runner", id: "job-9", root: document.createElement("div") });
if (!say(dead).includes("old-runner") || !say(dead).includes("job-9")) {
  throw new Error("the dead link does not say which run it could not read: " + say(dead));
}
if (!linkTo(dead, "#/")) throw new Error("the dead link gives no way back");

// Run now: it starts this harness again on the runner that runs it, and
// takes you to the run it started.
posted.length = 0;
view = await render("succeeded", { finished: "2026-12-02T00:10:00Z" });
button(view.root, "Run now").click();
await new Promise((r) => setTimeout(r, 0));
const start = posted.find((x) => x.startsWith("POST /api/runs"));
if (!start || !start.includes('"runner":"r"')) {
  throw new Error("Run now did not start it on the runner that runs it: " + start);
}

// Its connection switched off: Run now is off, the sentence stands on
// the page (not in a hover), and clicking it starts nothing.
posted.length = 0;
const OFF_WHY = "my agent uses the connection lab, which is switched off. Switch it on in Models > Connections, or edit the agent to use another connection.";
const offApi = async (method, path, body) => {
  posted.push(method + " " + path + (body ? " " + JSON.stringify(body) : ""));
  if (path.startsWith("/api/harnesses/")) {
    return { yaml: "kind: Harness", check: { ...CHECK, offConnection: "lab", offWhy: OFF_WHY } };
  }
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  return {};
};
view = agentView({ ...deps, api: offApi }, { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await view.load();
const offBtn = button(view.root, "Run now");
if (!offBtn) throw new Error("an off-connection page has no Run now at all");
if (offBtn.getAttribute("disabled") === null) throw new Error("Run now is offered for a switched-off connection");
if (!byClass(view.root, "warn-box").some((b) => say(b).includes("uses the connection lab"))) {
  throw new Error("the page does not say the sentence out loud: " + say(view.root).slice(0, 300));
}
offBtn.click();
await new Promise((r) => setTimeout(r, 0));
if (posted.some((p) => p.startsWith("POST /api/runs"))) throw new Error("a switched-off connection was started anyway");
// And a schedule that cannot run says so on this page too.
scheds = [{ id: "sch-1", runner: "r", harness: "my agent", cron: "0 7 * * *", state: "active",
  nextRun: "2026-12-03T07:00:00Z", runs: 3, offConnection: "lab", offWhy: OFF_WHY }];
view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root: document.createElement("div") });
await view.load();
if (!byClass(view.root, "badge").some((b) => say(b).includes("cannot run: connection off"))) {
  throw new Error("the schedule row does not warn about the off connection");
}
scheds = [{ id: "sch-1", runner: "r", harness: "my agent", cron: "0 7 * * *", state: "active",
  nextRun: "2026-12-03T07:00:00Z", runs: 3 }];

// With no run to learn from and two plausible runners, it does not guess
// where your agent will run.
let told = "";
const twoRunners = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runners") {
    return [{ name: "server1", status: { target: "server:hcc-dev" } },
      { name: "server2", status: { target: "server:hcc-dev" } }];
  }
  if (path === "/api/approvals") return { approvals: [] };
  return {};
};
const view1 = agentView({ ...deps, api: twoRunners, say: (m) => { told = m; } },
  { harness: "my agent", runner: "", id: "", root: document.createElement("div") });
await view1.load();
posted.length = 0;
button(view1.root, "Run now").click();
await new Promise((r) => setTimeout(r, 0));
if (posted.some((x) => x.startsWith("POST /api/runs"))) throw new Error("Run now picked a runner it was not sure about");
if (!told.includes("runner")) throw new Error("it stayed silent about why nothing started: " + told);

// Nothing answers at all: the page keeps the name and says so plainly.
const view0 = agentView({ ...deps, api: async () => { throw new Error("unreachable"); } },
  { harness: "my agent", runner: "", id: "", root: document.createElement("div") });
await view0.load();
if (!say(view0.root).includes("my agent")) throw new Error("the page loses the name when nothing answers");
if (say(view0.root).includes("undefined")) throw new Error("the empty state leaks undefined: " + say(view0.root).slice(0, 120));

// A deep link to one run of one agent.
if (agentHash({ harness: "a b", runner: "r/x", id: "job 1" }) !== "#/agent/a%20b/r%2Fx/job%201") {
  throw new Error("agentHash = " + agentHash({ harness: "a b", runner: "r/x", id: "job 1" }));
}
// A supervised agent names who watches it, and an answered gate says who
// decided it, and why.
view = await render("waiting", { session: true, supervisor: "boss" });
// The card's facts are a label column and a value column, as the mockup's
// card is: the pair, not one run of words.
const supKv = (byClass(find(view.root, ".agent-panel"), "agent-kv")[0].childNodes || [])
  .map((c) => (c.textContent || "").trim());
if (!supKv.includes("Supervised by") || !supKv.includes("boss")) {
  throw new Error("the panel does not say who supervises this agent: " + say(find(view.root, ".agent-panel")));
}
const asksText = say(find(view.root, ".agent-asks"));
if (!asksText.includes("Approved by supervisor: it looked safe")) {
  throw new Error("an answered gate does not say who decided it: " + asksText);
}
if (asksText.includes("not this run's business")) {
  throw new Error("another run's decision is shown on this page: " + asksText);
}

// A supervisor's page counts the approvals of its day and can lose them.
const day = 24 * 3600 * 1000;
view = await render("waiting", { session: true, supervise: {
  approvalsAt: [new Date(Date.now() - day * 2).toISOString(), new Date(Date.now() - day / 2).toISOString()],
  maxPerDay: 5,
} });
// The count lives in the tab that says what the harness allows, not in the
// right column of facts.
const ptext = say(byClass(view.root, "agent-tabpanel")[2]);
if (!ptext.includes("Approved in the last day: 1 of 5")) {
  throw new Error("the panel does not count the approvals: " + ptext);
}
const take = button(view.root, "Take away approving");
if (!take) throw new Error("a supervisor is not offered the way to lose its approving");
posted.length = 0;
take.click();
await new Promise((r) => setTimeout(r, 0)); // the question is answered asynchronously
if (!posted.some((p) => p === "POST /api/runners/r/jobs/job-1/revoke-approve")) {
  throw new Error("taking approving away did not reach the runner: " + posted.join(" | "));
}
view = await render("waiting", { session: true, supervise: { approveRevoked: true, maxPerDay: 5 } });
if (button(view.root, "Take away approving")) throw new Error("approving already taken away is offered again");
if (!say(byClass(view.root, "agent-tabpanel")[2]).includes("taken away")) {
  throw new Error("the panel does not say approving was taken away");
}

// A supervisor that was never granted approving is not offered a way to
// lose a power it never had.
view = await render("waiting", { session: true, supervise: { agents: ["worker"] } });
if (button(view.root, "Take away approving")) {
  throw new Error("a supervisor without approving is offered to lose approving");
}
if (say(find(view.root, ".agent-panel")).includes("Approved in the last day")) {
  throw new Error("the panel counts approvals that cannot exist");
}

console.log("OK");
`

// TestAgentPageTabsAndRightColumn checks the agent page as the mockup draws
// it: a header with the name, its state in a pill and the ways to act, a
// one-line meta, four tabs of which one shows at a time, and a right column
// of four cards - the session, the budget with its bar, the reach and the
// tools - beside the conversation.
func TestAgentPageTabsAndRightColumn(t *testing.T) {
	runViewTest(t, agentTabsBody, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

const agentTabsBody = `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };

const CHECK = {
  valid: true, name: "my agent", target: "server:hcc-dev", risk: "high",
  // The real reasons start with the verb (internal/policy/explain.go): the
  // panel prefixes "Because it ".
  reasons: ["can connect to 2 named hosts"],
  // The policy engine writes its budget line whenever a budget is set, and
  // the defaults set one: the page says the spend limit through this line,
  // in the engine's own voice, not in a sentence of the UI's.
  explain: ["It may reach 2 addresses.",
    "Stops after 30m per run, or once its model has used 1,000,000 tokens (or cost $1.00, for models the runner has a price for)."],
  trigger: "",
  reach: { hosts: [{ host: "api.example.com", ports: [443] }, { host: "*.files.example.com", ports: [443] }], private: true },
  maxCostUSD: 1.0, maxTokens: 1000000,
};
function job(state, extra) {
  return Object.assign({ id: "job-1", harness: "my agent", runner: "r", state: state, model: "opus",
    created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z",
    usage: { inputTokens: 20000, outputTokens: 2055, costUSD: 0.0, costKnown: true } }, extra || {});
}
// DOC is what the Control Center's decoder answers: the stored harness as
// the form reads it.
const DOC = {
  apiVersion: "hcc/v1alpha1", kind: "Harness",
  metadata: { name: "my agent" },
  spec: { runtime: "claude-code", prompt: "Print the installed tree version.",
    sandbox: { image: "claude-code" },
    model: { provider: "anthropic", name: "claude-opus-5-5", endpoint: "https://api.anthropic.com" } },
};
const runs = [];
// /api/jobs answers newest first, so the list runs that way too.
for (let i = 0; i < 14; i++) runs.push(job("succeeded", { id: "job-" + (13 - i) }));
const calls = [];
const api = async (method, path, body) => {
  calls.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness\nname: my agent\n", check: CHECK };
  if (path === "/api/agents") {
    return { agents: [{ name: "my agent", description: "Prints the installed tree version", status: "waiting", runner: "r" }], errors: {} };
  }
  if (path === "/api/jobs") return { jobs: runs, errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path.endsWith("/console")) {
    return { text: "HCC-TOOLS installed: tree, make\nHCC-RESULT-BEGIN\nhi\nHCC-RESULT-END exit=0" };
  }
  if (path.endsWith("/session")) {
    return { events: [
      { seq: 1, at: "2026-12-02T00:05:00Z", kind: "text", author: "user", text: "tree --version" },
      { seq: 2, at: "2026-12-02T00:05:01Z", kind: "tool", author: "agent", text: "Bash: tree --version" },
      { seq: 3, at: "2026-12-02T00:05:02Z", kind: "tool_result", author: "agent", text: "tree v2.3.2" },
      { seq: 4, at: "2026-12-02T00:05:03Z", kind: "text", author: "agent", text: "The installed version is tree v2.3.2." },
      { seq: 5, at: "2026-12-02T00:05:04Z", kind: "turn_end", author: "system", text: "" },
    ] };
  }
  if (path.endsWith("/jobs/job-1")) return job("waiting", { session: true, lastEvent: "2026-12-02T00:05:00Z" });
  // The Settings tab wears the edit form, and the form reads the world:
  // these are the answers it needs to mount without a Control Center.
  if (path === "/api/runners") return [];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harness/decode") return { doc: DOC };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness\nname: my agent\n", check: CHECK };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/harnesses") return [];
  if (method === "PUT" && path === "/api/harnesses") return { name: "my agent" };
  return {};
};
const deps = {
  h, api, fail: () => {}, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtDuration: () => "17 s", fmtBytes: (n) => n + " B",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView,
  confirmRun: async () => true,
};
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (el, cls) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const button = (el, text) => walk(el).find((c) => c.tagName === "button" && c.textContent === text) || null;
const linkTo = (el, hrefStart) =>
  walk(el).find((c) => c.tagName === "a" && String(c.getAttribute("href") || "").startsWith(hrefStart)) || null;

const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
await view.load();

// The header: the name, its state in a pill, and the ways to act.
const head = find(root, ".agent-top");
if (!head) throw new Error("there is no header");
if (!say(head).includes("my agent")) throw new Error("the header does not name the agent: " + say(head));
if (!byClass(head, "pill").length) throw new Error("the header has no state pill");
if (linkTo(root, "#/harness/")) throw new Error("the header still wears an Edit button");
if (!button(root, "Run now")) throw new Error("the header has no Run now");
if (!walk(root).some((c) => (c.className || "").toString().split(" ").includes("row-menu-wrap"))) {
  throw new Error("the header has no row menu");
}
// The one-line meta under it says what it does and where it runs.
if (!hasText(root, "runs on r")) throw new Error("the meta does not say where it runs");
if (!hasText(root, "Prints the installed tree version")) throw new Error("the meta does not say what it does");

// The four tabs, in the mockup's order, and the Runs tab counts the runs.
const tabEls = byClass(root, "tab");
const labels = tabEls.map((t) => t.textContent);
if (labels.length !== 4) throw new Error("the tabs are " + labels.join("/"));
if (labels[0] !== "Conversation" || labels[1].indexOf("Runs (14") !== 0
  || labels[2] !== "What it may do" || labels[3] !== "Settings") {
  throw new Error("the tabs are " + labels.join("/"));
}

// One panel at a time, and the conversation is the one that shows first.
const panels = byClass(root, "agent-tabpanel");
if (panels.length !== 4) throw new Error("there are " + panels.length + " tab panels");
if (panels.filter((p) => p.hidden !== true).length !== 1) throw new Error("more than one panel shows");
if (panels[0].hidden !== false) throw new Error("the conversation does not show first");
if (!find(panels[0], ".session-send")) throw new Error("a live session has no way to answer it");

// The Settings tab wears the edit form: the cards, the Form / YAML switch
// and the save bar, dead until something changes.
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
tabEls[3].click();
if (panels[0].hidden !== true || panels[3].hidden !== false) throw new Error("Settings did not switch");
await tick(10); await tick(10);
const bar = byClass(panels[3], "save-bar")[0];
if (!bar) throw new Error("the Settings tab has no save bar");
const saveBtn = byClass(bar, "save-btn")[0];
if (!saveBtn || saveBtn.disabled !== true) throw new Error("the save bar saves before anything changed");
// The session column belongs to the conversation: on Settings it and the
// button that opens its sheet step aside.
const sideEl = find(root, ".agent-side");
const detailsEl = find(root, ".details-button");
if (!sideEl || sideEl.hidden !== true) throw new Error("the session column shows on the Settings tab");
if (!detailsEl || detailsEl.hidden !== true) throw new Error("the details button shows on the Settings tab");
if ((detailsEl.textContent || "") !== "Session details") throw new Error("the details button does not say what it opens");
// With the side column gone the split drops its side track, so the editor,
// the switch and the save bar end together at the content's right edge.
const split = find(root, ".agent-split");
if (!split || !split.classList.contains("solo")) throw new Error("the split keeps its side track on the Settings tab");
// The phone strip fades the edge it overflows past: the classes follow
// scrollLeft against scrollWidth, repainted on scroll.
const strip = find(root, ".tabs");
if (!strip) throw new Error("there is no tab strip");
strip.scrollWidth = 400; strip.clientWidth = 100; strip.scrollLeft = 0;
strip.fire("scroll");
if (strip.classList.contains("fade-start")) throw new Error("the strip fades its left edge at the start");
if (!strip.classList.contains("fade-end")) throw new Error("the overflowing strip does not fade its right edge");
strip.scrollLeft = 300;
strip.fire("scroll");
if (!strip.classList.contains("fade-start")) throw new Error("the scrolled strip does not fade its left edge");
if (strip.classList.contains("fade-end")) throw new Error("the strip fades its right edge at the end");
strip.scrollLeft = 0; strip.scrollWidth = 100;
strip.fire("scroll");
if (strip.classList.contains("fade-start") || strip.classList.contains("fade-end")) throw new Error("the strip fades an edge of a strip that does not overflow");
// The check panel reads the reason the way the policy says it.
if (panels[3].textContent.indexOf("Because it can connect to 2 named hosts") < 0) {
  throw new Error("the check panel does not read the reason: TAIL=" + panels[3].textContent.slice(-300));
}
if (panels[3].textContent.indexOf("it it") >= 0) throw new Error("the check panel doubles the it");
const switchBox = byClass(panels[3], "segmented")[0];
if (!switchBox) throw new Error("there is no Form / YAML switch");
const sw = (word) => [...switchBox.childNodes].find((b) => b.textContent === word);
sw("YAML").click();
await tick(10);
const ta = byClass(panels[3], "yaml")[0];
if (!ta || ta.hidden !== false) throw new Error("the YAML view does not show");
if ((ta.value || "").indexOf("kind: Harness") < 0) throw new Error("the YAML view is empty");
sw("Form").click();
await tick(10);
// A change makes the bar say so, and a save answers it.
if (!byClass(panels[3], "form-section").length) throw new Error("the Settings tab has no form");
const firstInput = walk(panels[3]).find((c) => c.tagName === "input" && (c.listeners.input || []).length);
if (!firstInput) throw new Error("the form has no field to change");
firstInput.value = "changed";
for (const fn of firstInput.listeners.input || []) fn({});
await tick(10);
if (saveBtn.disabled !== false) throw new Error("a change did not wake the save bar");
if ((byClass(bar, "save-note")[0].textContent || "").indexOf("Unsaved") < 0) throw new Error("the bar does not say what changed");
// A name the server would refuse says so under the field at once and keeps
// Save dead; fixing it puts both back.
firstInput.value = "my agent";
for (const fn of firstInput.listeners.input || []) fn({});
await tick(10);
const nameErr = byClass(panels[3], "field-error")[0];
if (!nameErr || nameErr.hidden !== false) throw new Error("a name with a space shows no error");
if (saveBtn.disabled !== true) throw new Error("an invalid name does not keep Save dead");
firstInput.value = "my-agent";
for (const fn of firstInput.listeners.input || []) fn({});
await tick(10);
if (nameErr.hidden !== true) throw new Error("a fixed name keeps the error");
if (saveBtn.disabled !== false) throw new Error("a fixed name does not wake Save");
// Leaving with changes asks: a No keeps the page, a Yes walks on.
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[1].click(); };
tabEls[0].click();
await tick(10);
if (panels[3].hidden !== false) throw new Error("a No left the Settings tab");
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
tabEls[0].click();
await tick(10);
if (panels[3].hidden !== true) throw new Error("a Yes did not leave the Settings tab");
// Back on the form: Discard puts it back, and a save answers the bar.
tabEls[3].click();
await tick(10);
const bar2 = byClass(panels[3], "save-bar")[0];
if (!bar2) throw new Error("the Settings tab lost its save bar");
const save2 = byClass(bar2, "save-btn")[0];
if (save2.disabled !== false) throw new Error("the changes did not stay across the tab");
byClass(bar2, "save-discard")[0].click();
await tick(10); await tick(10);
if (save2.disabled !== true) throw new Error("Discard did not put the form back");
const inp2 = walk(panels[3]).find((c) => c.tagName === "input" && (c.listeners.input || []).length);
inp2.value = "changed-again";
for (const fn of inp2.listeners.input || []) fn({});
await tick(10);
const errNow = byClass(panels[3], "field-error")[0];
if (errNow.hidden !== true) throw new Error("validateName did not answer: nlisteners=" + (inp2.listeners.input || []).length + " errText=" + (errNow.textContent || "") );
save2.click();
await tick(10); await tick(10);
if ((byClass(bar2, "save-note")[0].textContent || "").indexOf("Saved") < 0) throw new Error("the save did not answer the bar: " + (globalThis.__fail || "no fail") + " note=" + (byClass(bar2, "save-note")[0].textContent || "") + " calls=" + calls.join(",") + " disabled=" + save2.disabled + " errHidden=" + (byClass(panels[3], "field-error")[0] || {}).hidden + " errText=" + ((byClass(panels[3], "field-error")[0] || {}).textContent || "") + " inp2val=" + inp2.value + " inp2isName=" + (inp2.getAttribute("name") || "?"));
// The address names the tab: a deep link opens on it.
globalThis.location.hash = "#/agent/my agent/settings";
const root2 = document.createElement("div");
const view2 = agentView(deps, { harness: "my agent", tab: "settings", root: root2 });
await view2.load();
await tick(10); await tick(10);
const panels2 = byClass(root2, "agent-tabpanel");
if (panels2.length !== 4 || panels2[3].hidden !== false) throw new Error("the settings deep link did not open the tab");

// Runs holds the last runs, as links to them.
tabEls[1].click();
if (panels[1].hidden !== false) throw new Error("Runs did not switch");
if (sideEl.hidden !== false) throw new Error("the session column does not come back");
if (detailsEl.hidden !== false) throw new Error("the details button does not come back");
if (split.classList.contains("solo")) throw new Error("the split keeps its solo column off the Settings tab");
if (linkTo(panels[1], "#/job/")) throw new Error("the Runs tab still wears an open link");
globalThis.location.hash = "";
const runRow = byClass(panels[1], "row")[0];
if (!runRow) throw new Error("the Runs tab wears no row");
runRow.click();
if (location.hash !== "#/job/r/job-13") {
  throw new Error("a run in the Runs tab does not open on row click: " + location.hash);
}

// What it may do holds the reach and the limits.
tabEls[2].click();
if (panels[2].hidden !== false) throw new Error("What it may do did not switch");
if (panels[2].textContent.indexOf("api.example.com") < 0) throw new Error("What it may do does not say the reach");
if (panels[2].textContent.indexOf("$1.00") < 0) throw new Error("What it may do does not say the spend limit");

// The right column: the four cards, as the mockup stacks them.
const side = find(root, ".agent-side");
if (!side) throw new Error("there is no right column");
for (const t of ["This session", "Budget", "May reach", "Tools in the sandbox"]) {
  if (!hasText(side, t)) throw new Error("the right column has no " + t + " card");
}
if (say(side).indexOf("opus") < 0) throw new Error("the right column does not say the model");
if (!byClass(side, "agent-bar").length) throw new Error("the budget has no bar");
if (!byClass(side, "agent-tag").length) throw new Error("the right column has no tags");
console.log("OK");
`

// A job cleared from the runner's list answers 404 for good. The view
// must say so once, keep what it has, and stop asking - not freeze in
// silence on a swallowed error.
// TestComputerActCard checks the card the harness editor shows on a paired
// device: it says the act happens on the computer and points back at the
// agents, with no form in it - and the two gates (the home page and the
// harness editor) both turn the device face away from the create form.
func TestComputerActCard(t *testing.T) {
	runViewTest(t, `
const { computerActCard } = await import(new URL("__HOME_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const card = computerActCard({ h });
if (byTag(card, "input").length !== 0 || byTag(card, "form").length !== 0) throw new Error("the phone card offers a form");
if (!text(card).includes("done on your computer")) throw new Error("the card does not say where the act happens: " + text(card));
const link = byTag(card, "a")[0];
if (!link || link.getAttribute("href") !== "#/agents") throw new Error("the card does not point back at the agents");
console.log("OK");
`, map[string]string{"HOME_JS": "home.js"})
	// The gates: homePage and harnessView show this card on the phone
	// face instead of the form or the dead editor.
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	// The home page greets a paired device with its own view (what the
	// device can do), the harness editor with the card: both gate on the
	// device face, neither offers the create form there.
	for _, gate := range []struct{ fn, wants string }{
		{"async function homePage()", "deviceHomeView"},
		{"async function harnessView(name)", "computerActCard"},
	} {
		i := strings.Index(src, gate.fn)
		if i < 0 {
			t.Fatalf("app.js no longer has %s", gate.fn)
		}
		body := src[i : i+500]
		if !strings.Contains(body, "deviceName") || !strings.Contains(body, gate.wants) {
			t.Errorf("%s does not gate on the device face through %s", gate.fn, gate.wants)
		}
	}
}

// TestToolCacheCard checks the runner page's Tools card: it says what the
// runner holds and how much of the cap that is, says which of the four
// mirror states it is in, lists the packages built into an image, and - the
// part that keeps it a report and not a control - offers no way to delete
// or prune anything.
// fmtUsage must not claim a cut-short charge was used: the measured count
// goes first and the bound a stream cut short is charged rides behind as
// "up to ... not measured", with a title that says why.
func TestFmtUsageKeepsTheCutShortChargeApart(t *testing.T) {
	runViewTest(t, `
const { fmtUsage, usageTitle, fmtNumber } = await import(new URL("__FORMAT_JS__"));
const cut = { inputTokens: 10970, outputTokens: 32001, costUSD: 0, costKnown: false, unmeasured: 32000 };
const got = fmtUsage(cut);
if (!got.includes(fmtNumber(10971) + " tokens")) throw new Error("the measured count is not shown: " + got);
if (!got.includes("+ up to " + fmtNumber(32000) + " not measured")) throw new Error("the charge is not kept apart: " + got);
if (got.includes(fmtNumber(42971))) throw new Error("the charge must not be shown as used: " + got);
const title = usageTitle(cut);
if (!title.includes("stopped mid-answer")) throw new Error("the title must explain the charge: " + title);
if (usageTitle(null) !== "" || usageTitle({ inputTokens: 1, outputTokens: 2 }) !== "") {
  throw new Error("a usage with nothing cut short has no title");
}
if (fmtUsage({ inputTokens: 5, outputTokens: 7, costKnown: false }) !== "12 tokens") {
  throw new Error("a clean usage reads plainly: " + fmtUsage({ inputTokens: 5, outputTokens: 7, costKnown: false }));
}
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

func TestToolCacheCard(t *testing.T) {
	runViewTest(t, `
const { toolCacheCard } = await import(new URL("__TOOLCACHE_JS__"));
// The real formatters, not stubs: the card's whole point is a number a
// person can compare with the cap, and "4096.0 MiB" instead of "4.0 GiB"
// would pass a stub and fail a reader.
const { fmtBytes, fmtDuration, NO_AGE } = await import(new URL("__FORMAT_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byClass = (el, cls) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const deps = { h, fmtBytes, fmtDuration, plural: (n, w) => n + " " + w + (n === 1 ? "" : "s") };
// A read that happened a few minutes ago, on this clock.
const readAgo = (ms) => new Date(Date.now() - ms).toISOString();

const runner = (status) => ({ name: "dev", ssh: "hcc-dev", status });
const cache = (extra) => Object.assign({
  packages: 2, bytes: 2048, cap: 4096, held: ["git@2.47-r0", "jq@1.7.1-r0"],
  mirror: "ok", indexAt: readAgo(5 * 60 * 1000),
}, extra);

// What is held, against the cap.
const card = toolCacheCard(deps, runner({ tools: { "claude-code": ["git@2.47-r0"] }, toolCache: cache({}) }));
const said = text(card);
if (!said.includes("2 packages, 2.0 KiB of 4.0 KiB")) throw new Error("the card does not say what is held: " + said);
if (!said.includes("answering")) throw new Error("a mirror that answered is not said to be answering: " + said);
if (!said.includes("5 min")) throw new Error("the card does not say when the package list was read: " + said);
if (!said.includes("Built into claude-code: git")) throw new Error("the built-in packages are not listed: " + said);
// The built-in line names packages, not package@version: the versions are in
// the list below, and a reader comparing the two lines wants the same words.
// Asserted on the line itself, because "the card does not contain X" would
// also pass when the line is missing altogether.
const builtInLine = byClass(card, "built-in")[0];
if (!builtInLine) throw new Error("the built-in packages have no line of their own");
if (builtInLine.textContent !== "Built into claude-code: git") {
  throw new Error("the built-in line is not the plain names: " + builtInLine.textContent);
}
// The whole list, collapsed and reachable.
const details = byTag(card, "details")[0];
if (!details) throw new Error("the cached packages are not listed at all");
if (!text(details).includes("jq@1.7.1-r0")) throw new Error("the collapsed list does not name the packages: " + text(details));

// A runner that does not answer has no cache, and saying "empty" would send
// the owner to the wrong machine.
const down = text(toolCacheCard(deps, { name: "dev", status: null }));
if (!down.includes("does not answer")) throw new Error("a runner that is down is not said to be down: " + down);
if (down.includes("0 packages")) throw new Error("a runner that is down is reported as holding nothing");
// A runner with no cache directory keeps nothing between runs, which is a
// different fact.
if (!text(toolCacheCard(deps, runner({}))).includes("keeps no packages between runs")) {
  throw new Error("a runner with no cache is not said to keep none");
}

// The mirror states, each said plainly.
for (const [state, plain] of [["unreachable", "not answering"], ["none", "none configured"],
  ["untried", "not asked yet"], ["partial", "partly answering"]]) {
  const t = text(toolCacheCard(deps, runner({ toolCache: cache({ mirror: state, indexAt: "" }) })));
  if (!t.includes(plain)) throw new Error("mirror " + state + " is not said as " + plain + ": " + t);
}

// A mirror whose repositories partly answered (ADR-0027) is not the same
// fact as one that is not answering at all: the page says some tools are
// missing from the list, and does not say the mirror is down.
const part = text(toolCacheCard(deps, runner({ toolCache: cache({ mirror: "partial", indexAt: readAgo(60 * 1000) }) })));
if (!part.includes("Some of its repositories answered and some did not")) {
  throw new Error("a partly answering mirror does not say which part is missing: " + part);
}
if (part.includes("not answering")) throw new Error("a partly answering mirror is called down: " + part);
// A state the page does not know is shown as it came, not swallowed.
if (!text(toolCacheCard(deps, runner({ toolCache: cache({ mirror: "something new", indexAt: "" }) }))).includes("something new")) {
  throw new Error("an unknown mirror state is not shown at all");
}

// A runner whose clock runs ahead of this computer's has a package list read
// "in the future", which has no age. The state still stands; the sentence
// about an age is left out rather than shown with a dash in it.
const skewed = text(toolCacheCard(deps, runner({ toolCache: cache({ indexAt: readAgo(-60 * 60 * 1000) }) })));
if (!skewed.includes("answering")) throw new Error("a clock that disagrees hides the mirror state: " + skewed);
if (skewed.includes("ago")) throw new Error("a clock that disagrees still claims an age: " + skewed);
if (skewed.includes(NO_AGE)) throw new Error("a clock that disagrees puts a dash in the sentence: " + skewed);

// The cap reached: the card must say a run needing a new package will be
// refused, rather than leaving the owner to find out at run time.
const full = text(toolCacheCard(deps, runner({ toolCache: cache({ bytes: 4096, cap: 4096 }) })));
if (!full.includes("Full:")) throw new Error("a full cache is not said to be full: " + full);
if (text(toolCacheCard(deps, runner({ toolCache: cache({ bytes: 2048, cap: 4096 }) }))).includes("Full:")) {
  throw new Error("a cache with room left is said to be full");
}

// Nothing fetched yet is not the same as nothing held by a runner that
// cannot hold any.
const empty = text(toolCacheCard(deps, runner({ toolCache: cache({ packages: 0, bytes: 0, held: [] }) })));
if (!empty.includes("Nothing has been fetched yet.")) throw new Error("an empty cache is not explained: " + empty);

// A list longer than the runner sends is said to be shortened, not quietly
// truncated.
const short = text(toolCacheCard(deps, runner({ toolCache: cache({ packages: 900 }) })));
if (!short.includes("first 2 of 900 packages")) throw new Error("a shortened list is not said to be shortened: " + short);

// Read-only: a card that could free disk would be a control on a page that
// repaints every few seconds.
if (byTag(card, "button").length !== 0 || byTag(card, "form").length !== 0 || byTag(card, "input").length !== 0) {
  throw new Error("the tools card offers a control");
}

// The units, at every step and at the cap a runner really has: four gibibytes
// must not arrive as four thousand mebibytes.
for (const [n, want] of [[0, "0 B"], [940, "940 B"], [12595, "12.3 KiB"], [50331648, "48.0 MiB"], [4294967296, "4.0 GiB"]]) {
  if (fmtBytes(n) !== want) throw new Error("fmtBytes(" + n + ") = " + fmtBytes(n) + ", want " + want);
}
const big = text(toolCacheCard(deps, runner({ toolCache: cache({ packages: 12, bytes: 50331648, cap: 4294967296 }) })));
if (!big.includes("12 packages, 48.0 MiB of 4.0 GiB")) throw new Error("the cap is not said in a readable unit: " + big);
console.log("OK");
`, map[string]string{"TOOLCACHE_JS": "toolcache.js", "FORMAT_JS": "format.js"})

	// The gate: the runner page shows this card and nothing else in its
	// place, and the maintenance it replaced is gone. The card lives on the
	// runner's page (runners.js); the Tools page (tools.js) lists what the
	// runners hold and offers no maintenance either.
	runners, err := os.ReadFile("web/runners.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(runners), "toolCacheCard(") {
		t.Error("the runner page no longer shows the tool cache card")
	}
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	toolsPage, err := os.ReadFile("web/tools.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"changeTools", "Change the tools"} {
		if strings.Contains(src, gone) || strings.Contains(string(toolsPage), gone) {
			t.Errorf("the app or the Tools page still has %q: tool maintenance was meant to leave these pages", gone)
		}
	}
	// The page must use the formatter the test above ran, not one of its own.
	if !strings.Contains(src, `from "./format.js"`) {
		t.Error("app.js does not take fmtBytes from format.js, so the page and the test can drift")
	}
	// The modules travel to a paired device, or the page cannot load them.
	serve, err := os.ReadFile("remote_serve.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, mod := range []string{"toolcache.js", "format.js"} {
		if !strings.Contains(string(serve), mod) {
			t.Errorf("%s is not served to a paired device", mod)
		}
	}
}

// TestFmtTime checks the clock every page reads: one format for the whole
// UI, in the locale the browser speaks. The test names the locale so the
// answer does not move with the machine's, and the strings carry no zone so
// the hour does not move with the machine's either.
func TestFmtTime(t *testing.T) {
	runViewTest(t, `
const { fmtTime, NO_AGE } = await import(new URL("__FORMAT_JS__"));
if (fmtTime("2026-12-17T21:05:00", "en-US") !== "9:05 PM") {
  throw new Error("en-US evening is not 9:05 PM: " + fmtTime("2026-12-17T21:05:00", "en-US"));
}
if (fmtTime("2026-12-17T09:00:00", "en-US") !== "9:00 AM") {
  throw new Error("en-US morning keeps a leading zero: " + fmtTime("2026-12-17T09:00:00", "en-US"));
}
if (fmtTime("2026-12-17T21:05:00", "de-DE") !== "21:05") {
  throw new Error("de-DE is not 24-hour: " + fmtTime("2026-12-17T21:05:00", "de-DE"));
}
if (fmtTime("") !== NO_AGE || fmtTime("not a time", "en-US") !== NO_AGE) {
  throw new Error("nothing or nonsense is not a dash");
}
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

// TestFormattersFollowPreferences is the root fix checked: every clock,
// date and number on every page wears the owner's preferences, because
// they all come through format.js and through nothing else. The locale is
// pinned where the answer must not move with the machine, and the zone is
// chosen so an instant has one hour and one day on every machine.
func TestFormattersFollowPreferences(t *testing.T) {
	runViewTest(t, `
globalThis.localStorage = { getItem: () => null, setItem: () => {}, removeItem: () => {} };
const { applyPrefs } = await import(new URL("__PREFS_JS__"));
const { fmtTime, fmtTimeSecs, fmtHour, fmtDate, fmtShortDate, fmtWeekday, fmtDayLabel,
  fmtNumber, fmtBytes, money, fmtWhen, listTime, listTimeTip } = await import(new URL("__FORMAT_JS__"));
const eq = (got, want, what) => {
  if (got !== want) throw new Error(what + ": " + JSON.stringify(got) + " != " + JSON.stringify(want));
};
const evening = "2026-12-19T19:23:00Z";

// The browser's own shapes: de-DE reads the 24-hour clock and the dotted
// date, en-US the other way round.
applyPrefs({ rev: 0, timeZone: "UTC" });
eq(fmtTime(evening, "de-DE"), "19:23", "de-DE clock");
eq(fmtTime(evening, "en-US"), "7:23 PM", "en-US clock");
eq(fmtDate("2026-12-19T12:00:00Z", "de-DE"), "19.12.2026", "de-DE date");
eq(fmtDate("2026-12-19T12:00:00Z", "en-US"), "12/19/2026", "en-US date");
eq(fmtShortDate("2026-12-11T12:00:00Z", "en-US"), "Dec 11", "en-US compact date");

// The chosen hour, forced over the locale's own.
applyPrefs({ rev: 0, timeZone: "UTC", timeFormat: "24h" });
eq(fmtTime(evening, "en-US"), "19:23", "24h forced on en-US");
eq(fmtTimeSecs("2026-12-19T19:23:05Z", "de-DE"), "19:23:05", "24h with seconds");
eq(fmtHour(evening, "en-US"), "19", "the hour alone, 24h");
applyPrefs({ rev: 0, timeZone: "UTC", timeFormat: "12h" });
eq(fmtTime(evening, "de-DE"), "7:23 PM", "12h forced on de-DE");
eq(fmtHour(evening, "en-US"), "7 PM", "the hour alone, 12h");

// The chosen zone moves the hour and the day with it.
applyPrefs({ rev: 0, timeZone: "America/New_York", timeFormat: "auto" });
eq(fmtTime(evening, "en-US"), "2:23 PM", "New York in December");
applyPrefs({ rev: 0, timeZone: "Asia/Tokyo" });
eq(fmtTime(evening, "en-US"), "4:23 AM", "Tokyo in December");
eq(fmtDate("2026-12-19T23:30:00Z", "en-US"), "12/20/2026", "the day the zone wears");

// The chosen date formats are renderings of their own, whatever the locale.
applyPrefs({ rev: 0, timeZone: "UTC", dateFormat: "dmy" });
eq(fmtDate("2026-12-19T12:00:00Z", "en-US"), "19.12.2026", "dmy");
applyPrefs({ rev: 0, timeZone: "UTC", dateFormat: "iso" });
eq(fmtDate("2026-12-19T12:00:00Z", "en-US"), "2026-12-19", "iso");
eq(fmtShortDate("2026-12-11T12:00:00Z", "en-US"), "2026-12-11", "iso in a compact slot");
applyPrefs({ rev: 0, timeZone: "UTC", dateFormat: "mdy" });
eq(fmtDate("2026-12-19T12:00:00Z", "en-US"), "Dec 19, 2026", "mdy");
eq(fmtWhen("2026-12-27T09:00:00Z", "2026-12-17T12:00:00Z", "en-US"), "Dec 27, 2026, 9:00 AM", "mdy in fmtWhen");

// The chosen number format groups the way it promises.
applyPrefs({ rev: 0, numberFormat: "de" });
eq(fmtNumber(1000), "1.000", "de grouping");
eq(fmtNumber(1234567.891), "1.234.567,891", "de grouping and decimals");
eq(fmtBytes(48 * 1024 * 1024), "48,0 MiB", "de bytes");
eq(money(2.5), "$2,50", "de money");
applyPrefs({ rev: 0, numberFormat: "en" });
eq(fmtNumber(1000), "1,000", "en grouping");
eq(fmtBytes(48 * 1024 * 1024), "48.0 MiB", "en bytes");
eq(money(2.5), "$2.50", "en money");

// The weekday words wear the locale too.
applyPrefs({ rev: 0, timeZone: "UTC" });
eq(fmtWeekday("2026-12-20T12:00:00Z", "short", "en-US"), "Sun", "weekday short");
eq(fmtWeekday("2026-12-20T12:00:00Z", "long", "de-DE"), "Sonntag", "weekday long");
eq(fmtDayLabel("2026-12-20T12:00:00Z", "en-US"), "Sun, Dec 20", "weekday with its date");

// The lists' times follow the preference: the relative words with the
// exact moment in the tooltip, or the exact moment with nothing behind it.
const at = "2026-12-19T10:00:00Z";
const now = "2026-12-19T12:00:00Z";
applyPrefs({ rev: 0, timeZone: "UTC", timesInLists: "relative" });
eq(listTime(at, now), "2 h ago", "the list's relative word");
eq(listTimeTip(at, now), fmtWhen(at, now), "the tooltip carries the exact moment");
applyPrefs({ rev: 0, timeZone: "UTC", timesInLists: "exact" });
eq(listTime(at, now), fmtWhen(at, now), "the list's exact moment");
eq(listTimeTip(at, now), "", "the exact moment needs no tooltip");
eq(listTimeTip(null, now), "", "nothing to say about nothing");
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js", "PREFS_JS": "prefs.js"})
}

// TestListTableWearsTheRowsPerPage pins the rows-per-page preference into
// the shared list: the table opens at the owner's count, the footer chip
// wears the chosen count and offers the four, a pick is the list's own
// override and redraws at that count, and a list that names its own count
// keeps it over the preference.
func TestListTableWearsTheRowsPerPage(t *testing.T) {
	runViewTest(t, `
const { listTable } = await import(new URL("__COMPONENTS_JS__"));
const { applyPrefs } = await import(new URL("__PREFS_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const rows = Array.from({ length: 60 }, (_, i) => ({ name: "row-" + i }));
const cols = [{ key: "name", label: "Name" }];

applyPrefs({ rowsPerPage: 50 });
const table = listTable(h, { columns: cols, rows });
const shown = (t) => byTag(t.el, "tbody")[0].childNodes.length;
if (shown(table) !== 50) throw new Error("the table opens at " + shown(table) + " rows, not the owner's 50");

// The chip wears the chosen count and offers the four.
const chip = byTag(table.el, "span").find((c) => cls(c).includes("table-filter-wrap")
  && (c.textContent || "").includes("Rows per page:"));
if (!chip) throw new Error("there is no rows-per-page chip");
const chipBtn = byTag(chip, "button").find((b) => cls(b).includes("chip-value"));
if (chipBtn.textContent !== "50") throw new Error("the chip wears " + chipBtn.textContent);
chipBtn.click();
const pop = byTag(chip, "div").find((d) => cls(d).includes("filter-pop"));
if (!pop || pop.hidden) throw new Error("the chip does not open");
const picks = byTag(pop, "button").map((b) => b.textContent);
if (picks.join(",") !== "10,25,50,100") throw new Error("the choices read " + picks.join(","));

// A pick is the list's own override: it redraws at that count and stays.
byTag(pop, "button").find((b) => b.textContent === "10").click();
if (shown(table) !== 10) throw new Error("the list's own pick did not redraw at 10: " + shown(table));
if (chipBtn.textContent !== "10") throw new Error("the chip did not follow the pick");
table.setRows(rows);
if (shown(table) !== 10) throw new Error("a new list of rows forgot the list's own count");

// A list that names its own count keeps it over the preference.
applyPrefs({ rowsPerPage: 25 });
const own = listTable(h, { columns: cols, rows, pageSize: 100 });
if (shown(own) !== 60) throw new Error("the list's own pageSize did not win: " + shown(own));
console.log("OK");
`, map[string]string{"COMPONENTS_JS": "components.js", "PREFS_JS": "prefs.js"})
}

// TestPrefsStore checks the client's half of the preferences: a corrupted
// cache cannot put a value on the page that no formatter knows, a save
// carries the rev it read, and a write the server refuses as stale is
// repeated once against the fresh document.
func TestPrefsStore(t *testing.T) {
	runViewTest(t, `
const store = {};
globalThis.localStorage = {
  getItem: (k) => (k in store ? store[k] : null),
  setItem: (k, v) => { store[k] = String(v); },
  removeItem: (k) => { delete store[k]; },
};
const { applyPrefs, getPrefs, getRev, readCache, savePrefs, loadPrefs, DEFAULTS } =
  await import(new URL("__PREFS_JS__"));

// A corrupted cache falls back field by field, never as a crash.
applyPrefs({ rev: 4, timeFormat: "24-hour", timeZone: "Mars/Olympus_Mons", rowsPerPage: 30, bogus: 1,
  notifications: { enabled: "yes", events: ["bogus", "run_failed"] } });
const p = getPrefs();
if (p.timeFormat !== "auto") throw new Error("a bad time format stuck: " + p.timeFormat);
if (p.timeZone !== "browser") throw new Error("a bad zone stuck: " + p.timeZone);
if (p.rowsPerPage !== 25) throw new Error("bad rows stuck: " + p.rowsPerPage);
if (p.notifications.enabled !== false) throw new Error("a bad switch stuck");
if (p.notifications.events.join() !== "run_failed") throw new Error("a bad event stuck: " + p.notifications.events);
if (getRev() !== 4) throw new Error("the rev did not ride along");

// The cache is a cache: what was stored comes back, sanitized.
readCache();
if (getPrefs().timeFormat !== "auto") throw new Error("the cache wore something else");

// A save carries the rev; a stale write is refused once and repeated
// against the fresh document.
let puts = 0;
let stored = { rev: 4, ...p };
const api = async (method, path, body) => {
  if (method === "GET") return { ...stored };
  if (method === "PUT") {
    puts++;
    if (puts === 1) {
      if (body.rev !== 4) throw new Error("the first write did not carry the rev it read");
      const e = new Error("the preferences changed since you read them");
      e.status = 409;
      throw e;
    }
    if (body.rev !== 5) throw new Error("the retry did not carry the fresh rev: " + body.rev);
    stored = { ...body, rev: 6 };
    return { ...stored };
  }
  throw new Error("unexpected " + method + " " + path);
};
// The server moved on: the fresh document is the one the retry reads.
stored = { rev: 5, ...p, theme: "light" };
const rec = await savePrefs((cur) => ({ ...cur, theme: "dark" }), api);
if (puts !== 2) throw new Error("the save took " + puts + " writes, want 2");
if (getPrefs().theme !== "dark") throw new Error("the change did not land: " + getPrefs().theme);
if (getRev() !== 6) throw new Error("the rev after the retry: " + getRev());
if (rec.rev !== 6) throw new Error("the answer's rev: " + rec.rev);

// A second refusal is an error, not a loop.
let again = 0;
const stubborn = async (method) => {
  again++;
  if (method === "GET") return { rev: 9, ...DEFAULTS };
  const e = new Error("conflict");
  e.status = 409;
  throw e;
};
let threw = false;
try { await savePrefs((cur) => ({ ...cur }), stubborn); } catch { threw = true; }
if (!threw) throw new Error("a second 409 was swallowed");
if (again !== 3) throw new Error("the retry loop ran " + again + " calls, want 3");
// The refused save did not land: the page wears the server's fresh
// document, not the change that was refused.
if (getPrefs().theme !== "system") throw new Error("a refused save stuck: " + getPrefs().theme);

// A load that cannot reach the server keeps what the page wears.
await loadPrefs(async () => { throw new Error("offline"); });
if (getPrefs().theme !== "system") throw new Error("an offline load wore something else");
console.log("OK");
`, map[string]string{"PREFS_JS": "prefs.js"})
}

// TestFmtWhen checks that a moment carries as much date as it needs: today
// is the clock alone, the days around it name the day, and anything further
// out carries its short date. A fixed noon stands in for the machine's clock
// so the day boundaries do not move with it.
func TestFmtWhen(t *testing.T) {
	runViewTest(t, `
const { fmtWhen, NO_AGE } = await import(new URL("__FORMAT_JS__"));
const now = new Date(2026, 11, 17, 12, 0, 0);
const at = (d) => new Date(2026, 11, d, 9, 0, 0);
if (fmtWhen(at(17), now, "en-US") !== "9:00 AM") throw new Error("today wears a date: " + fmtWhen(at(17), now, "en-US"));
if (fmtWhen(at(18), now, "en-US") !== "tomorrow 9:00 AM") throw new Error("tomorrow: " + fmtWhen(at(18), now, "en-US"));
if (fmtWhen(at(16), now, "en-US") !== "yesterday 9:00 AM") throw new Error("yesterday: " + fmtWhen(at(16), now, "en-US"));
if (fmtWhen(at(20), now, "en-US") !== "Sun 9:00 AM") throw new Error("weekday: " + fmtWhen(at(20), now, "en-US"));
if (fmtWhen(at(14), now, "en-US") !== "Mon 9:00 AM") throw new Error("past weekday: " + fmtWhen(at(14), now, "en-US"));
if (fmtWhen(at(27), now, "en-US") !== "Dec 27, 9:00 AM") throw new Error("far future: " + fmtWhen(at(27), now, "en-US"));
if (fmtWhen(at(7), now, "en-US") !== "Dec 7, 9:00 AM") throw new Error("far past: " + fmtWhen(at(7), now, "en-US"));
if (fmtWhen("", now, "en-US") !== NO_AGE || fmtWhen("not a time", now, "en-US") !== NO_AGE) {
  throw new Error("nothing or nonsense is not a dash");
}
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

// TestRelTimeWords checks the two words for the newest moment: the agents
// table writes "now", the runners table writes "just now", and both wear
// the same words for everything older and for nothing at all.
func TestRelTimeWords(t *testing.T) {
	runViewTest(t, `
const { relTime, fmtTime } = await import(new URL("__FORMAT_JS__"));
const s = new Date().toISOString();
if (relTime(s, fmtTime) !== "now") throw new Error("agents word: " + relTime(s, fmtTime));
if (relTime(s, fmtTime, true) !== "just now") throw new Error("runners word: " + relTime(s, fmtTime, true));
if (relTime(null, fmtTime, true) !== "—") throw new Error("nothing is not a dash");
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

// TestRunnersListFiguresAndTable checks the Runners list: the figures over
// the fleet, the rows in the mockup's order (the ones that do not answer
// first, then the full ones, then the quiet), the update tag on a runner
// that runs an older version, and the search and status filters.
func TestRunnersListFiguresAndTable(t *testing.T) {
	runViewTest(t, `
const { runnersView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const refs = [
  { name: "gpu-box-07", ssh: "gpu" },
  { name: "openclaw-agent-01", ssh: "oc" },
  { name: "build-12", ssh: "b" },
  { name: "local", socket: "/run/hcc/runner.sock" },
  { name: "hcc-dev", ssh: "hcc-dev" },
];
const statuses = {
  "gpu-box-07": { name: "gpu-box-07", ssh: "gpu", error: "connection refused", lastContact: ago(50) },
  "openclaw-agent-01": { name: "openclaw-agent-01", ssh: "oc", error: "connection refused" },
  "build-12": { name: "build-12", ssh: "b", status: { target: "server:b", running: 4, queued: 3, maxConcurrent: 4, schedules: 1, version: "v0.1.6", lastContact: ago(1) } },
  "local": { name: "local", status: { target: "local", running: 1, queued: 0, waiting: 1, maxConcurrent: 2, schedules: 0, version: "v0.1.6", lastContact: ago(0) } },
  "hcc-dev": { name: "hcc-dev", ssh: "hcc-dev", status: { target: "server:hcc-dev", running: 0, queued: 0, maxConcurrent: 4, schedules: 2, version: "v0.1.5", lastContact: ago(3) } },
};
const api = async (method, path) => {
  if (path === "/api/ssh-hosts") return { hosts: ["hcc-dev"] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs;
  // This Mac's runner, set up and idle: the list puts it first, as the
  // mockup does.
  if (path === "/api/local") return { ready: true, registered: true, socket: "/run/hcc/runner.sock", setup: { running: 0, steps: [] } };
  if (path.startsWith("/api/runners/")) return statuses[path.split("/")[3]];
  throw new Error("unexpected " + path);
};
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
// The update rule the page hands over, over the version above.
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
const ui = {
  h, api, say: () => {}, fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: () => {},
  updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r) || r.localUpdate),
  setInstallable: () => {}, deviceName: null,
};
await runnersView(ui);
await new Promise((r) => setTimeout(r, 30));

// The figures, each in its own strip.
const stats = byTag(root, "div").filter((d) => (d.className || "") === "stat");
if (stats.length !== 4) throw new Error("the page has " + stats.length + " figures, not four");
for (const [i, want] of [
  ["Runners53 answering"],
  ["Not answering2see the rows below"],
  ["Jobs running5of 10 slots · 3 queued"],
  ["Need an update1older than this Control Center"],
].entries()) {
  if (!text(stats[i]).includes(want)) throw new Error("figure " + i + " does not say " + want + ": " + text(stats[i]));
}

// The rows in the mockup's order, and what each wears beside its name.
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td");
const said = rows().map((tr) => text(tr));
if (said.length !== 5) throw new Error("the table has " + said.length + " rows: " + said.join(" | "));
if (!said[0].includes("gpu-box-07") || !said[0].includes("not answering")) throw new Error("row 0: " + said[0]);
if (!said[1].includes("openclaw-agent-01") || !said[1].includes("not answering")) throw new Error("row 1: " + said[1]);
if (!said[2].includes("build-12") || !said[2].includes("full, 3 queued")) throw new Error("row 2: " + said[2]);
if (!said[3].includes("local")) throw new Error("row 3: " + said[3]);
if (!said[4].includes("hcc-dev")) throw new Error("row 4: " + said[4]);
// The runner on an older version wears the tag, and its own version.
if (!said[4].includes("update") || !said[4].includes("v0.1.5")) throw new Error("the old runner wears no tag: " + said[4]);
if (said[3].includes("update")) throw new Error("a current runner wears the tag: " + said[3]);
// The tag is a button now, wearing the yellow tint and the version it
// would bring in its title; an empty cell is the em dash in the cell's
// own font.
const tag = walk(rows()[4]).find((c) => c.tagName === "button" && (c.className || "").split(" ").includes("update-pill"));
if (!tag || tag.textContent.trim() !== "update") throw new Error("the update pill is not the button the row wears: " + said[4]);
if (tag.getAttribute("title") !== "Update to v0.1.6") throw new Error("the idle pill does not name the version: " + (tag.getAttribute("title") || ""));
if (tag.getAttribute("disabled") !== null) throw new Error("the idle pill is disabled");
const cell = (tr, i) => tr.childNodes[i].textContent;
if (cell(rows()[0], 4) !== "—") throw new Error("an empty version is not a dash: " + cell(rows()[0], 4));
// The Jobs column says which of a runner's runs are sessions waiting for
// a person: the runner counts them as running, and the cell says so.
const ji = byTag(root, "th").findIndex((t) => (t.textContent || "").trim().startsWith("Jobs"));
if (ji < 0) throw new Error("the table has no Jobs column");
if (cell(rows()[3], ji) !== "1 of 2") throw new Error("the Jobs column: " + cell(rows()[3], ji));
// The last contact: the memory the Control Center keeps for a runner
// that answered and then stopped, the dash for one never heard from, and
// the runners table's "just now" for the one that answered this minute.
if (cell(rows()[0], 5) !== "50 min ago") throw new Error("a down runner's remembered contact: " + cell(rows()[0], 5));
if (cell(rows()[1], 5) !== "—") throw new Error("a runner never seen wears a contact: " + cell(rows()[1], 5));
if (cell(rows()[3], 5) !== "just now") throw new Error("the local runner's contact: " + cell(rows()[3], 5));
if (cell(rows()[4], 5) !== "3 min ago") throw new Error("hcc-dev's contact: " + cell(rows()[4], 5));

// The search narrows, and clears again.
const search = byTag(root, "input").find((i) => (i.className || "") === "table-search");
search.value = "hcc";
for (const f of search.listeners.input || []) f({});
if (rows().length !== 1 || !text(rows()[0]).includes("hcc-dev")) throw new Error("search does not narrow: " + rows().length);
search.value = "";
for (const f of search.listeners.input || []) f({});
if (rows().length !== 5) throw new Error("clearing the search does not bring the rows back");

// The status filter narrows to the runners that do not answer.
const chip = byTag(root, "button").find((b) => b.getAttribute("aria-label") === "Status:");
chip.click();
const down = byTag(root, "button").find((b) => (b.className || "").includes("pop-item") && b.textContent === "not answering");
down.click();
if (rows().length !== 2) throw new Error("the status filter does not narrow: " + rows().length);

// Every row wears the dots: Edit is there for every runner, so the two
// rows the filter left both carry a menu.
const menus = byTag(root, "button").filter((b) => (b.className || "").split(" ").includes("row-menu"));
if (menus.length !== 2) throw new Error("the rows carry " + menus.length + " menus");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnerListUpdatePill checks the list's update pill through its faces
// - idle, updating, failed, done - the guard in front of a runner with
// jobs running, and that the row's click leaves the pill alone.
func TestRunnerListUpdatePill(t *testing.T) {
	runViewTest(t, `
// The page's dialog, before the module reads it at import: the sudo case
// hands itself to the runner page's install dialog, and this test opens it.
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnersView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
globalThis.location = { hash: "" };
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const refs = [
  { name: "build-12", ssh: "b" },
  { name: "hcc-dev", ssh: "hcc-dev" },
];
const statuses = {
  "build-12": { name: "build-12", ssh: "b", status: { target: "server:b", running: 4, queued: 3, maxConcurrent: 4, schedules: 0, version: "v0.1.5", lastContact: ago(1) } },
  "hcc-dev": { name: "hcc-dev", ssh: "hcc-dev", status: { target: "server:hcc-dev", running: 0, queued: 0, maxConcurrent: 4, schedules: 0, version: "v0.1.5", lastContact: ago(3) } },
};
const calls = [];
const install = { running: true, error: "" };
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/ssh-hosts") return { hosts: ["hcc-dev", "b"] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs;
  if (path === "/api/local") return { ready: true, registered: true, socket: "", setup: { running: false, steps: [] } };
  if (path === "/api/runners/build-12/install" && method === "POST") return { started: true };
  if (path === "/api/runners/hcc-dev/install" && method === "POST") return { started: true };
  if (path === "/api/runners/build-12/install" || path === "/api/runners/hcc-dev/install") {
    return { running: install.running, error: install.error };
  }
  if (path.startsWith("/api/runners/")) return statuses[path.split("/")[3]];
  throw new Error("unexpected " + path);
};
const said = [];
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
// The update rule the page hands over, over the version above.
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
const ui = {
  h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: () => {},
  updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r) || r.localUpdate),
  setInstallable: () => {}, deviceName: null,
};
await runnersView(ui);
await new Promise((r) => setTimeout(r, 30));
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td");
const rowOf = (name) => rows().find((tr) => text(tr).includes(name));
const pillOf = (name) => byTag(rowOf(name), "button").find((b) => (b.className || "").split(" ").includes("update-pill"));

// The idle pill: the yellow tag as a button, naming the version it would
// bring in its title, and the row's click leaves it alone.
const dev = pillOf("hcc-dev");
if (!dev || dev.textContent.trim() !== "update") throw new Error("the idle pill is not there");
if (dev.getAttribute("title") !== "Update to v0.1.6") throw new Error("the idle pill does not name the version");
rowOf("hcc-dev").fire("click", { target: dev });
if (globalThis.location.hash !== "") throw new Error("the pill's row navigated: " + globalThis.location.hash);

// The guard: a runner with jobs running asks before it is restarted, and
// a no leaves it alone.
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[1].click(); };
pillOf("build-12").fire("click");
await tick(30);
if (calls.some((c) => c.includes("build-12/install"))) throw new Error("the guard did not hold: " + calls.join("; "));
if (!pillOf("build-12")) throw new Error("the refused runner lost its pill");

// Updating: the click starts the install and the pill wears the spinner.
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
pillOf("hcc-dev").fire("click");
await tick(30);
const busy = pillOf("hcc-dev");
if (!busy || !busy.textContent.includes("updating")) throw new Error("the pill does not say updating");
if (busy.getAttribute("disabled") === null) throw new Error("the updating pill is not disabled");
if ((busy.childNodes[0] || {}).className !== "spin") throw new Error("the updating pill wears no spinner");

// Failed: the install answers with an error that is not the sudo case,
// and the pill turns red with the reason in its title and in a notice.
install.running = false;
install.error = "the host refused the key exchange";
await tick(2500);
const bad = pillOf("hcc-dev");
if (!bad || !bad.textContent.includes("update failed")) throw new Error("the failed pill is not there");
if (!(bad.getAttribute("title") || "").includes("the host refused the key exchange")) throw new Error("the failed pill hides the reason");
if (!said.some((m) => m.includes("the host refused the key exchange"))) throw new Error("the failure wears no notice");

// The sudo case does not die in a red pill: the attempt hands itself to
// the runner page's dialog, which has the password field, and the pill
// stands down to idle while it waits.
const shown = [];
globalThis.onShowModal = (d) => { shown.push(d); };
install.error = "sudo needs your password: enter it and install again";
pillOf("hcc-dev").fire("click");
await tick(2500);
const dlg = shown[shown.length - 1];
if (!dlg) throw new Error("the sudo case opened no dialog");
const pw = walk(dlg).find((el) => el.tagName === "input" && el.getAttribute("type") === "password");
if (!pw) throw new Error("the dialog has no password field");
if (!pillOf("hcc-dev") || pillOf("hcc-dev").textContent.trim() !== "update") throw new Error("the pill is not idle while the dialog waits");
const close = walk(dlg).find((b) => b.tagName === "button" && (b.textContent || "").trim() === "Close");
if (!close) throw new Error("the dialog has no Close");
close.click();
if (!pillOf("hcc-dev") || pillOf("hcc-dev").textContent.trim() !== "update") throw new Error("a cancel did not leave the pill idle");

// Retried, and done: the install answers clean, the pill goes and the
// notice says the version it brought.
install.error = "";
pillOf("hcc-dev").fire("click");
await tick(30);
if (!pillOf("hcc-dev").textContent.includes("updating")) throw new Error("the retry does not update");
await tick(2500);
if (pillOf("hcc-dev")) throw new Error("the finished update wears a pill");
if (!said.some((m) => m.includes("Updated hcc-dev to v0.1.6"))) throw new Error("the success wears no notice: " + said.join(" | "));
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnerListUpdateWaitingPill checks the list's answer to an update
// while jobs run: the amber pill counts them before the click, the click
// explains and offers the two ways out, Cancel acts nothing and is not a
// failed update, the pill wears the update back by itself when the jobs
// end, and stopping them on purpose stops them and then updates.
func TestRunnerListUpdateWaitingPill(t *testing.T) {
	runViewTest(t, `
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnersView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
globalThis.location = { hash: "" };
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const refs = [{ name: "build-12", ssh: "b" }];
const statuses = {
  "build-12": { name: "build-12", ssh: "b", status: { target: "server:b", running: 2, queued: 1, maxConcurrent: 4, schedules: 0, version: "v0.1.5", lastContact: ago(1) } },
};
const calls = [];
const install = { running: true, error: "" };
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/ssh-hosts") return { hosts: ["b"] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs;
  if (path === "/api/local") return { ready: true, registered: true, socket: "", setup: { running: false, steps: [] } };
  if (path === "/api/runners/build-12/install" && method === "POST") return { started: true };
  if (path === "/api/runners/build-12/install") return { running: install.running, error: install.error };
  if (path === "/api/runners/build-12/kill" && method === "POST") return {};
  if (path.startsWith("/api/runners/")) return statuses[path.split("/")[3]];
  throw new Error("unexpected " + path);
};
const said = [];
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
let pollFn = null;
const ui = {
  h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: (ms, fn) => { pollFn = fn; },
  updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r) || r.localUpdate),
  setInstallable: () => {}, deviceName: null,
};
await runnersView(ui);
await new Promise((r) => setTimeout(r, 30));
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td");
const rowOf = (name) => rows().find((tr) => text(tr).includes(name));
const pillOf = (name) => byTag(rowOf(name), "button").find((b) => (b.className || "").split(" ").includes("update-pill"));
// The waiting pill: the amber, counting the jobs a restart would end.
const wait = pillOf("build-12");
if (!wait || wait.textContent.trim() !== "update waits: 3 jobs (2 running, 1 queued)") {
  throw new Error("the waiting pill is not there: " + (wait ? wait.textContent : "none"));
}
if (!(wait.getAttribute("title") || "").includes("2 running, 1 queued on build-12")) {
  throw new Error("the waiting pill does not say whose jobs: " + wait.getAttribute("title"));
}
// The row's own note says what is true: a queue behind free slots is a
// queue, not a full runner.
const rowText = text(rowOf("build-12"));
if (!rowText.includes("1 queued") || rowText.includes("full")) {
  throw new Error("the row's note is not honest: " + rowText);
}
// The click explains, and the calm way out is the one the focus lands on.
const shown = [];
globalThis.onShowModal = (d) => { shown.push(d); };
wait.fire("click");
await tick(30);
const dlg = shown[shown.length - 1];
if (!dlg) throw new Error("the waiting pill opened no dialog");
const wantQ = "This runner has 2 running, 1 queued. Updating restarts it and would end them. Wait until they finish, or stop them first.";
if (!text(dlg).includes(wantQ)) throw new Error("the dialog does not explain: " + text(dlg).slice(0, 300));
const btns = dlg.childNodes[dlg.childNodes.length - 1].childNodes;
if (btns.map((b) => b.textContent).join("|") !== "Stop them and update|Cancel") {
  throw new Error("the dialog's ways out are: " + btns.map((b) => b.textContent).join("|"));
}
if ((btns[0].className || "") !== "danger") throw new Error("stopping them is not red: " + btns[0].className);
if (document.activeElement !== btns[1]) throw new Error("the keyboard lands on the destructive button");
// Cancel keeps the jobs: nothing is stopped, nothing is updated, and the
// pill keeps waiting - a cancel is not a failed update.
btns[1].click();
await tick(30);
if (calls.some((c) => c.includes("/kill") || c.includes("build-12/install"))) {
  throw new Error("the cancel acted: " + calls.join("; "));
}
if (pillOf("build-12").textContent.trim() !== "update waits: 3 jobs (2 running, 1 queued)") {
  throw new Error("the cancel left the pill: " + pillOf("build-12").textContent);
}
// The jobs end and the pill wears the update back, by itself.
statuses["build-12"].status.running = 0;
statuses["build-12"].status.queued = 0;
await pollFn();
await tick(30);
if (pillOf("build-12").textContent.trim() !== "update") {
  throw new Error("the pill did not wear the update back: " + pillOf("build-12").textContent);
}
// Stopping them on purpose: the jobs go, and the update takes the runner.
statuses["build-12"].status.running = 2;
statuses["build-12"].status.queued = 1;
await pollFn();
await tick(30);
globalThis.onShowModal = (d) => {
  const row = d.childNodes[d.childNodes.length - 1];
  row.childNodes[0].click();
};
pillOf("build-12").fire("click");
await tick(60);
if (!calls.some((c) => c === "POST /api/runners/build-12/kill")) {
  throw new Error("stopping them posted nothing: " + calls.join("; "));
}
if (!calls.some((c) => c === "POST /api/runners/build-12/install")) {
  throw new Error("the update did not start: " + calls.join("; "));
}
if (!pillOf("build-12").textContent.includes("updating")) {
  throw new Error("the pill does not say updating: " + pillOf("build-12").textContent);
}
// The install answers clean and the attempt ends: the page stops asking,
// the pill stands down, and the test's node can leave.
install.running = false;
await tick(2500);
if (pillOf("build-12")) throw new Error("the finished update wears a pill");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnerPageUpdateWaitingPill checks the runner's own page wears the
// same waiting state as the list: the amber pill in the header counts the
// jobs, the click asks the same question, Cancel acts nothing, and the
// pill wears the update back when the jobs end.
func TestRunnerPageUpdateWaitingPill(t *testing.T) {
	runViewTest(t, `
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnerView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const facts = { target: "server:hcc-dev", running: 2, queued: 1, maxConcurrent: 2, schedules: 0,
  version: "v0.1.6", lastContact: ago(0), images: ["claude-code"] };
const dev = { name: "dev", ssh: "hcc-dev", status: facts };
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/ssh-hosts") return { hosts: ["hcc-dev"] };
  if (path === "/api/runner-version") return { version: "v0.1.7" };
  if (path === "/api/runners/dev") return dev;
  if (path === "/api/runners") return [dev];
  if (path === "/api/jobs") return { jobs: [{ id: "a1", harness: "tree-version", runner: "dev",
    state: "awaiting_approval", created: ago(5), started: ago(5) }], errors: {} };
  if (path === "/api/runners/dev/settings") return {
    settings: { maxConcurrent: 2, maxPluginVMs: 2, maxDiskMiB: 4096, retentionJobs: 100,
      retentionAge: "720h", approvalTimeout: "30m", contactTimeout: "72h",
      minScheduleInterval: "15m", pricing: {}, toolsDeny: [] },
    bounds: { maxConcurrent: 8, maxPluginVMs: 4, maxDiskMiB: 8192 } };
  if (path === "/api/runners/dev/kill" && method === "POST") return {};
  throw new Error("unexpected " + path);
};
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
let pollFn = null;
const ui = { h, api, say: () => {}, fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: (ms, fn) => { pollFn = fn; },
  fmtTime: (s) => String(s), fmtWhen: (s) => String(s), ask: async () => false,
  plural: (n, w) => n + " " + w, fmtBytes: (n) => String(n), fmtDuration: (n) => String(n) };
await runnerView(ui, "dev");
await new Promise((r) => setTimeout(r, 30));
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const warnPill = () => byTag(root, "button").find((b) => (b.className || "").split(" ").includes("pill") && (b.className || "").split(" ").includes("warn"));
// The header wears the waiting count, as the list does.
const wait = warnPill();
if (!wait || wait.textContent.trim() !== "update waits: 3 jobs (2 running, 1 queued)") {
  throw new Error("the header's waiting pill is not there: " + (wait ? wait.textContent : "none"));
}
// While jobs run the update is not the easy yes: the header's blue primary
// is the calm button, and the update wears the secondary face with its
// reason in the tooltip.
const updBtn = () => byTag(root, "button").find((b) => (b.textContent || "").trim() === "Update runner");
if (!updBtn() || (updBtn().className || "").split(" ").includes("primary")) {
  throw new Error("the update is the easy yes while jobs run: " + (updBtn() ? updBtn().className : "none"));
}
// The status card labels both counts, so it cannot be misread as one.
if (!text(root).includes("2 running + 1 queued")) throw new Error("the status card does not label the breakdown: " + text(root).slice(0, 400));
// The recent runs' dots wear the state's own colour: awaiting approval
// waits for you, in the amber, as the word beside it says.
const line = walk(root).find((c) => (c.className || "").toString().split(" ").includes("run-line"));
if (!line) throw new Error("no recent runs line: " + root.textContent.slice(0, 300));
const dotEl = walk(line).find((c) => (c.className || "").toString().split(" ").includes("dot"));
if (!dotEl || !(dotEl.className || "").toString().split(" ").includes("y")) {
  throw new Error("the awaiting run's dot is not the amber: " + (dotEl ? dotEl.className : "none"));
}
// The click asks the same question, and Cancel acts nothing.
const shown = [];
globalThis.onShowModal = (d) => { shown.push(d); };
wait.fire("click");
await tick(30);
const dlg = shown[shown.length - 1];
if (!dlg) throw new Error("the waiting pill opened no dialog");
const wantQ = "This runner has 2 running, 1 queued. Updating restarts it and would end them. Wait until they finish, or stop them first.";
if (!text(dlg).includes(wantQ)) throw new Error("the dialog does not explain: " + text(dlg).slice(0, 300));
const btns = dlg.childNodes[dlg.childNodes.length - 1].childNodes;
if (btns.map((b) => b.textContent).join("|") !== "Stop them and update|Cancel") {
  throw new Error("the dialog's ways out are: " + btns.map((b) => b.textContent).join("|"));
}
btns[1].click();
await tick(30);
if (calls.some((c) => c.includes("/kill"))) throw new Error("the cancel stopped jobs: " + calls.join("; "));
// The jobs end and the header wears the update back.
facts.running = 0;
facts.queued = 0;
await pollFn();
await tick(30);
const idle = warnPill();
if (!idle || idle.textContent.trim() !== "update v0.1.7") {
  throw new Error("the header did not wear the update back: " + (idle ? idle.textContent : "none"));
}
// With nothing running the update is the easy yes again.
const idleUpd = updBtn();
if (!idleUpd || !(idleUpd.className || "").split(" ").includes("primary")) {
  throw new Error("the update did not become the primary again: " + (idleUpd ? idleUpd.className : "none"));
}
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnersUpdateWaitsWithHonestWords pins the words the list wears for
// a runner with a waiting session: the pill and its tooltip say the session
// waits for a person, not on the work; the question names the person's own
// action first; the row menu's guard counts the same honest way. The cancel
// and the denied stop act nothing on the ssh runner and on the Mac's own;
// only the confirmed stop ends the jobs on purpose, and then the update
// takes the runner - the install for the ssh one, the Mac's own setup for
// the local one.
func TestRunnersUpdateWaitsWithHonestWords(t *testing.T) {
	runViewTest(t, `
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnersView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
globalThis.location = { hash: "" };
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
// The ref is what /api/runners?status=false carries; the localUpdate is the
// Control Center's own news and rides on the runner's view, as fillLocal
// puts it, never on the ref.
const refs = [{ name: "build-12", ssh: "b" }, { name: "home" }];
const statuses = {
  "build-12": { name: "build-12", ssh: "b", status: { target: "server:b", running: 2, waiting: 1, queued: 0, maxConcurrent: 4, schedules: 0, version: "v0.1.5", lastContact: ago(1) } },
  "home": { name: "home", localUpdate: "v0.1.6", status: { target: "local", running: 2, waiting: 1, queued: 0, maxConcurrent: 2, schedules: 0, version: "v0.1.5", lastContact: ago(1) } },
};
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/ssh-hosts") return { hosts: ["b"] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs;
  if (path === "/api/local") return { ready: true, registered: true, socket: "", setup: { running: false, steps: [] } };
  if (path === "/api/local/setup" && method === "POST") return {};
  if (path === "/api/runners/build-12/install" && method === "POST") return { started: true };
  if (path === "/api/runners/build-12/install") return { running: false, error: "" };
  if (path.endsWith("/kill") && method === "POST") return {};
  if (path.startsWith("/api/runners/")) return statuses[path.split("/")[3]];
  throw new Error("unexpected " + path);
};
const said = [];
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
let pollFn = null;
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
const ui = {
  h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: (ms, fn) => { pollFn = fn; },
  updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r) || r.localUpdate),
  setInstallable: () => {}, deviceName: null,
};
await runnersView(ui);
await new Promise((r) => setTimeout(r, 30));
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td");
const rowOf = (name) => rows().find((tr) => text(tr).includes(name));
const pillOf = (name) => byTag(rowOf(name), "button").find((b) => (b.className || "").split(" ").includes("update-pill"));

// The pill says the session waits for a person, not on the work.
const wait = pillOf("build-12");
if (!wait || wait.textContent.trim() !== "update waits: 2 jobs (1 running, 1 waiting)") {
  throw new Error("the waiting pill is not honest: " + (wait ? wait.textContent : "none"));
}
if (!(wait.getAttribute("title") || "").includes("1 running and 1 session waiting for you on build-12")) {
  throw new Error("the pill's tooltip is not honest: " + wait.getAttribute("title"));
}

// One dialog element serves ask and askChoice, so the last shown one is the
// current one, and its first child says which it is: a box for the choice,
// the question's own paragraph for the yes/no.
const shown = [];
globalThis.onShowModal = (d) => { shown.push(d); };
const cur = () => shown[shown.length - 1];
const isChoice = () => Boolean(cur() && cur().childNodes[0] && cur().childNodes[0].tagName === "div");
const choiceButtons = () => cur().childNodes[cur().childNodes.length - 1].childNodes;
const clickChoice = async (label) => {
  if (!isChoice()) throw new Error("no choice dialog is open: " + text(cur()));
  const b = [...choiceButtons()].find((x) => x.textContent === label);
  if (!b) throw new Error("the choice has no " + label + ": " + choiceButtons().map((x) => x.textContent).join("|"));
  b.click();
  await tick(30);
};
const clickYesNo = async (yes) => {
  if (isChoice()) throw new Error("a choice dialog wears the yes/no's place: " + text(cur()));
  const row = cur().childNodes[cur().childNodes.length - 1].childNodes;
  (yes ? row[0] : row[1]).click();
  await tick(30);
};

const wantQ = "This runner has 1 running and 1 session waiting for you. Updating restarts it and would end them. Answer or end a waiting session on its page, or stop them and update.";
wait.fire("click");
await tick(30);
if (!isChoice()) throw new Error("the waiting pill opened no choice dialog");
if (!text(cur()).includes(wantQ)) throw new Error("the question is not honest: " + text(cur()).slice(0, 300));
if (choiceButtons().map((b) => b.textContent).join("|") !== "Stop them and update|Cancel") {
  throw new Error("the dialog's ways out are: " + choiceButtons().map((b) => b.textContent).join("|"));
}
if (document.activeElement !== choiceButtons()[1]) throw new Error("the keyboard lands on the destructive button");
// Cancel keeps the jobs: nothing is stopped, nothing is updated.
choiceButtons()[1].click();
await tick(30);
if (calls.some((c) => c.includes("/kill") || c.includes("/install"))) {
  throw new Error("the cancel acted: " + calls.join("; "));
}
// The denied stop keeps the jobs too.
wait.fire("click");
await tick(30);
await clickChoice("Stop them and update");
if (!text(cur()).includes("Stop 2 jobs on build-12 and update it to v0.1.6?")) {
  throw new Error("the stop confirmation is not there: " + text(cur()).slice(0, 300));
}
await clickYesNo(false);
if (calls.some((c) => c.includes("/kill"))) throw new Error("the denied stop stopped jobs: " + calls.join("; "));
// The confirmed stop ends them on purpose, and the update runs.
wait.fire("click");
await tick(30);
await clickChoice("Stop them and update");
await clickYesNo(true);
if (!calls.includes("POST /api/runners/build-12/kill")) throw new Error("the confirmed stop did not stop: " + calls.join("; "));
if (!calls.some((c) => c.includes("build-12/install"))) throw new Error("the update did not run: " + calls.join("; "));

// The row menu's own guard wears the same honest count: the menu's update
// is the plain yes, and its No keeps the jobs.
const menuOf = (name) => byTag(rowOf(name), "button").find((b) => (b.className || "").split(" ").includes("row-menu"));
menuOf("home").click();
const pop = document.body.querySelectorAll(".row-pop-layer")[0];
if (!pop) throw new Error("the row menu did not open");
const updItem = byTag(pop, "button").find((b) => b.textContent === "Update runner");
if (!updItem) throw new Error("the local runner's menu has no Update runner");
updItem.click();
await tick(30);
const wantGuard = "Jobs are running or queued on home (1 running and 1 session waiting for you). Updating restarts the runner and would end them. Update anyway?";
if (!text(cur()).includes(wantGuard)) throw new Error("the row menu's guard is not honest: shown=" + shown.length + " all=" + JSON.stringify(shown.map((d) => text(d).slice(0, 70))) + " want=" + JSON.stringify(wantGuard) + " got=" + JSON.stringify(text(cur())).slice(0, 500));
await clickYesNo(false);
if (calls.some((c) => c.includes("home/kill") || c.includes("/api/local/setup"))) {
  throw new Error("the guard's No acted: " + calls.join("; "));
}

// The Mac's own runner wears the same pill and the same question, and the
// same ways out: the cancel and the denied stop act nothing, and the
// confirmed stop ends the jobs and then updates the Mac's own runner.
const homeWait = pillOf("home");
if (!homeWait || homeWait.textContent.trim() !== "update waits: 2 jobs (1 running, 1 waiting)") {
  throw new Error("the local runner's pill is not honest: " + (homeWait ? homeWait.textContent : "none"));
}
homeWait.fire("click");
await tick(30);
if (!isChoice()) throw new Error("the local pill opened no choice dialog");
if (!text(cur()).includes(wantQ)) throw new Error("the local pill does not ask the honest question: " + text(cur()).slice(0, 300));
choiceButtons()[1].click();
await tick(30);
if (calls.some((c) => c.includes("home/kill") || c.includes("/api/local/setup"))) {
  throw new Error("the local cancel acted: " + calls.join("; "));
}
pillOf("home").fire("click");
await tick(30);
await clickChoice("Stop them and update");
if (!text(cur()).includes("Stop 2 jobs on home and update it to v0.1.6?")) {
  throw new Error("the local stop confirmation is not there: " + text(cur()).slice(0, 300));
}
await clickYesNo(false);
if (calls.some((c) => c.includes("home/kill") || c.includes("/api/local/setup"))) {
  throw new Error("the local denied stop acted: " + calls.join("; "));
}
pillOf("home").fire("click");
await tick(30);
await clickChoice("Stop them and update");
await clickYesNo(true);
await tick(30);
if (!calls.includes("POST /api/runners/home/kill")) throw new Error("the local stop did not stop: " + calls.join("; "));
if (!calls.includes("POST /api/local/setup")) throw new Error("the local update did not run: " + calls.join("; "));

// Both attempts answer and stand down: no pill wears an update that is
// done, and the notices say the versions the runners got.
await tick(3000);
if (pillOf("build-12")) throw new Error("the finished ssh update wears a pill");
if (pillOf("home")) throw new Error("the finished local update wears a pill");
if (!said.some((m) => m.includes("Updated build-12 to v0.1.6"))) throw new Error("the ssh update wears no notice: " + said.join(" | "));
if (!said.some((m) => m.includes("Updated home to v0.1.6"))) throw new Error("the local update wears no notice: " + said.join(" | "));
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnerPageUpdateWaitsWithHonestWords pins the Mac's own runner's page
// with a waiting session: the header's pill and button wear the honest
// count, the status card says the session waits for a person instead of
// counting it among the running jobs, and the update asks the same question
// as the ssh paths - updateLocal's own askChoice and stop. The cancel and
// the denied stop act nothing, the plain update question's cancel keeps the
// setup from running, and only the whole way through does the setup run.
// TestUpdateWaitsWordsSingularAndPlural pins the update-waiting wording the
// lead asked for: when every job waits the pill says it in one phrase, the
// card drops a zero part, and the question and its danger button agree on
// the pronoun (one job is "it", several are "them").
func TestUpdateWaitsWordsSingularAndPlural(t *testing.T) {
	runViewTest(t, `
const m = await import(new URL("__RUNNERS_JS__"));
const eq = (got, want, what) => {
  if (got !== want) throw new Error(what + ": got " + JSON.stringify(got) + ", want " + JSON.stringify(want));
};
// Every job waits for a person: one phrase, singular and plural.
eq(m.waitingPill({ running: 1, waiting: 1, queued: 0 }), "1 session waits for you", "all-waiting pill");
eq(m.waitingPill({ running: 2, waiting: 2, queued: 0 }), "2 sessions wait for you", "all-waiting pill plural");
// A mix keeps the breakdown, so the queued is never hidden.
eq(m.waitingPill({ running: 2, waiting: 1, queued: 0 }), "2 jobs (1 running, 1 waiting)", "mixed pill");
eq(m.waitingPill({ running: 3, waiting: 1, queued: 2 }), "5 jobs (2 running, 1 waiting, 2 queued)", "mixed pill with queue");
// The card wears only the counts that are not zero.
eq(m.jobsLine({ running: 1, waiting: 1, queued: 0 }), "1 waiting for you", "card all-waiting");
eq(m.jobsLine({ running: 2, waiting: 1, queued: 0 }), "1 running + 1 waiting for you", "card mixed");
eq(m.jobsLine({ running: 1, waiting: 0, queued: 1 }), "1 running + 1 queued", "card running and queued");
// The question and the danger button agree on the pronoun.
eq(m.updateWaitingQuestion({ running: 1, waiting: 1, queued: 0 }),
  "This runner has 1 session waiting for you. Updating restarts it and would end it. Answer or end a waiting session on its page, or stop it and update.",
  "singular question");
eq(m.updateWaitingQuestion({ running: 2, waiting: 1, queued: 0 }),
  "This runner has 1 running and 1 session waiting for you. Updating restarts it and would end them. Answer or end a waiting session on its page, or stop them and update.",
  "plural question");
eq(m.updateStopLabel({ running: 1, waiting: 1, queued: 0 }), "Stop it and update", "singular button");
eq(m.updateStopLabel({ running: 2, waiting: 1, queued: 0 }), "Stop them and update", "plural button");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}

func TestRunnerPageUpdateWaitsWithHonestWords(t *testing.T) {
	runViewTest(t, `
const dialog = document.createElement("dialog");
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const { runnerView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
globalThis.location = { hash: "" };
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const home = { name: "home", localUpdate: "v0.1.6",
  status: { target: "local", running: 2, waiting: 1, queued: 0, maxConcurrent: 2, schedules: 0,
    version: "v0.1.5", lastContact: ago(1), images: ["claude-code"] } };
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/ssh-hosts") return { hosts: [] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners/home") return home;
  if (path === "/api/runners") return [home];
  if (path === "/api/jobs") return { jobs: [], errors: {} };
  if (path === "/api/runners/home/settings") return {
    settings: { maxConcurrent: 2, maxPluginVMs: 2, maxDiskMiB: 4096, retentionJobs: 100,
      retentionAge: "720h", approvalTimeout: "30m", contactTimeout: "72h",
      minScheduleInterval: "15m", pricing: {}, toolsDeny: [] },
    bounds: { maxConcurrent: 8, maxPluginVMs: 4, maxDiskMiB: 8192 } };
  if (path === "/api/runners/home/kill" && method === "POST") return {};
  if (path === "/api/local/setup" && method === "POST") return {};
  throw new Error("unexpected " + path);
};
const said = [];
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
let pollFn = null;
const ui = { h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: (ms, fn) => { pollFn = fn; },
  fmtTime: (s) => String(s), fmtWhen: (s) => String(s), ask: async () => false,
  plural: (n, w) => n + " " + w, fmtBytes: (n) => String(n), fmtDuration: (n) => String(n) };
await runnerView(ui, "home");
await new Promise((r) => setTimeout(r, 30));
const tick = (ms) => new Promise((r) => setTimeout(r, ms));
const warnPill = () => byTag(root, "button").find((b) => (b.className || "").split(" ").includes("pill") && (b.className || "").split(" ").includes("warn"));
const updBtn = () => byTag(root, "button").find((b) => (b.textContent || "").trim() === "Update runner");
// The header wears the honest count, as the list does.
const wait = warnPill();
if (!wait || wait.textContent.trim() !== "update waits: 2 jobs (1 running, 1 waiting)") {
  throw new Error("the header's waiting pill is not honest: " + (wait ? wait.textContent : "none"));
}
if (!(wait.getAttribute("title") || "").includes("1 running and 1 session waiting for you on home")) {
  throw new Error("the pill's tooltip is not honest: " + wait.getAttribute("title"));
}
// While jobs run the update is not the easy yes.
if (!updBtn() || (updBtn().className || "").split(" ").includes("primary")) {
  throw new Error("the update is the easy yes while jobs run: " + (updBtn() ? updBtn().className : "none"));
}
// The status card says the session waits for a person: it is not one of
// the running jobs, and the card never disagrees with the pill.
if (!text(root).includes("1 running + 1 waiting for you")) {
  throw new Error("the status card does not say the session waits: " + text(root).slice(0, 400));
}
// One dialog element serves ask and askChoice, so the last shown one is the
// current one, and its first child says which it is: a box for the choice,
// the question's own paragraph for the yes/no.
const shown = [];
globalThis.onShowModal = (d) => { shown.push(d); };
const cur = () => shown[shown.length - 1];
const isChoice = () => Boolean(cur() && cur().childNodes[0] && cur().childNodes[0].tagName === "div");
const choiceButtons = () => cur().childNodes[cur().childNodes.length - 1].childNodes;
const clickChoice = async (label) => {
  if (!isChoice()) throw new Error("no choice dialog is open: " + text(cur()));
  const b = [...choiceButtons()].find((x) => x.textContent === label);
  if (!b) throw new Error("the choice has no " + label + ": " + choiceButtons().map((x) => x.textContent).join("|"));
  b.click();
  await tick(30);
};
const clickYesNo = async (yes) => {
  if (isChoice()) throw new Error("a choice dialog wears the yes/no's place: " + text(cur()));
  const row = cur().childNodes[cur().childNodes.length - 1].childNodes;
  (yes ? row[0] : row[1]).click();
  await tick(30);
};
const wantQ = "This runner has 1 running and 1 session waiting for you. Updating restarts it and would end them. Answer or end a waiting session on its page, or stop them and update.";
// The pill asks the same question as the list's, and Cancel acts nothing.
wait.fire("click");
await tick(30);
if (!isChoice()) throw new Error("the waiting pill opened no choice dialog");
if (!text(cur()).includes(wantQ)) throw new Error("the question is not honest: " + text(cur()).slice(0, 300));
if (choiceButtons().map((b) => b.textContent).join("|") !== "Stop them and update|Cancel") {
  throw new Error("the dialog's ways out are: " + choiceButtons().map((b) => b.textContent).join("|"));
}
if (document.activeElement !== choiceButtons()[1]) throw new Error("the keyboard lands on the destructive button");
choiceButtons()[1].click();
await tick(30);
if (calls.some((c) => c.includes("/kill") || c.includes("/api/local/setup"))) {
  throw new Error("the cancel acted: " + calls.join("; "));
}
// The button wears the same question, and the denied stop acts nothing.
updBtn().fire("click");
await tick(30);
await clickChoice("Stop them and update");
if (!text(cur()).includes("Stop 2 jobs on home and update it to v0.1.6?")) {
  throw new Error("the stop confirmation is not there: " + text(cur()).slice(0, 300));
}
await clickYesNo(false);
if (calls.some((c) => c.includes("/kill") || c.includes("/api/local/setup"))) {
  throw new Error("the denied stop acted: " + calls.join("; "));
}
// The confirmed stop ends the jobs, and then the plain question answers the
// setup - and its cancel keeps the update from running.
updBtn().fire("click");
await tick(30);
await clickChoice("Stop them and update");
await clickYesNo(true);
await tick(30);
if (!calls.includes("POST /api/runners/home/kill")) throw new Error("the stop did not stop: " + calls.join("; "));
if (!text(cur()).includes("Update the runner on this Mac to v0.1.6?")) {
  throw new Error("the plain update question is not there: " + text(cur()).slice(0, 300));
}
await clickYesNo(false);
if (calls.some((c) => c.includes("/api/local/setup"))) throw new Error("the plain cancel acted: " + calls.join("; "));
// The whole way through: the stop, then yes to the update, and the setup runs.
updBtn().fire("click");
await tick(30);
await clickChoice("Stop them and update");
await clickYesNo(true);
await tick(30);
await clickYesNo(true);
await tick(30);
if (!calls.includes("POST /api/local/setup")) throw new Error("the update did not run: " + calls.join("; "));
if (!said.some((m) => m.includes("Updating the runner on this Mac"))) throw new Error("the update wears no notice: " + said.join(" | "));
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// TestRunnerDetailTabsAndSaveBar checks the runner's own page: the five
// tabs with the runs count, the settings cards with the save bar under
// them, the deny card moving to the Blocked tools tab and back, and the
// words for a runner that does not answer in the picker and the side.
func TestRunnerDetailTabsAndSaveBar(t *testing.T) {
	runViewTest(t, `
const { runnerView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const facts = { target: "server:local", running: 1, queued: 0, maxConcurrent: 2, schedules: 0,
  version: "v0.1.6", lastContact: ago(0), images: ["base", "claude-code"],
  toolCache: { mirror: "ok", release: "3.24", bytes: 10, cap: 100 } };
const me = { name: "local", socket: "/run/hcc/runner.sock", status: facts };
const down = { name: "openclaw-agent-01", ssh: "oc", error: "connection refused", lastContact: ago(502) };
const api = async (method, path) => {
  if (path === "/api/ssh-hosts") return { hosts: ["oc"] };
  if (path === "/api/runners/local") return me;
  if (path === "/api/runners/openclaw-agent-01") return down;
  if (path === "/api/runners") return [me, down];
  if (path === "/api/jobs") return { jobs: [
    { runner: "local", id: "j1", harness: "write-me-poem", state: "succeeded", started: ago(30) },
    { runner: "local", id: "j2", harness: "tree-version", state: "failed", started: ago(60) },
  ] };
  if (path === "/api/runners/local/settings") return {
    settings: { maxConcurrent: 2, maxPluginVMs: 2, maxDiskMiB: 4096, retentionJobs: 100,
      retentionAge: "720h", approvalTimeout: "30m", contactTimeout: "72h",
      minScheduleInterval: "15m", pricing: {}, toolsDeny: ["tree", "nmap"] },
    bounds: { maxConcurrent: 8, maxPluginVMs: 4, maxDiskMiB: 8192 } };
  throw new Error("unexpected " + path);
};
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
const ui = { h, api, say: () => {}, fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: () => {},
  fmtTime: (s) => String(s), fmtWhen: (s) => String(s), ask: async () => false,
  plural: (n, w) => n + " " + w, fmtBytes: (n) => String(n), fmtDuration: (n) => String(n) };
await runnerView(ui, "local");
await new Promise((r) => setTimeout(r, 30));

// The five tabs, the runs tab wearing the count of this runner's runs.
const tabs = byTag(root, "button").filter((b) => (b.className || "").split(" ").includes("tab"));
const labels = tabs.map((b) => b.textContent);
if (labels.length !== 5 || !labels.includes("Runs (2)")) {
  throw new Error("the tabs are not five with the runs count: " + labels.join(" | "));
}
const click = (word) => {
  const b = tabs.find((x) => x.textContent.startsWith(word));
  if (!b) throw new Error("no tab called " + word);
  b.click();
};

// The header: the name, its state, and the ways to act. The picker and the
// "+ Add runner" belong to the list now, and the This runner card is gone.
const h1 = byTag(root, "h1")[0];
if (!h1 || h1.textContent !== "local") throw new Error("the header does not name the runner: " + (h1 ? h1.textContent : "none"));
if (!text(root).includes("answering")) throw new Error("the header has no state pill");
if (byTag(root, "button").some((b) => (b.className || "").startsWith("rc"))) throw new Error("the picker cards stay on the runner page");
if (byTag(root, "button").some((b) => b.textContent === "+ Add runner")) throw new Error("the runner page still offers Add runner");
if (text(root).includes("This runner")) throw new Error("the This runner card stays");
if (byTag(root, "button").some((b) => b.textContent === "Update runner")) throw new Error("the header offers an update that does not exist");
if (!text(root).includes("server:local")) throw new Error("the meta line misses the target");
// The dots hold the actions: stop while jobs run, remove under a divider.
// The trigger is the header's bordered one, left of the update button.
const dots = byTag(root, "button").find((b) => b.getAttribute("aria-label") === "More for local");
if (!dots) throw new Error("the header has no row menu");
if ((dots.className || "").split(" ").indexOf("button") < 0) throw new Error("the header's dots are not the bordered trigger");
const acts = byTag(root, "div").find((d) => (d.className || "").split(" ").includes("actions"));
if (!acts || !acts.childNodes[0] || !((acts.childNodes[0].className || "").split(" ").includes("row-menu-wrap"))) {
  throw new Error("the dots do not sit left of the update button");
}
dots.click();
const layer = document.body.querySelectorAll(".row-pop-layer")[0];
if (!layer) throw new Error("the row menu did not open");
const items = [...layer.querySelectorAll(".row-menu-item")].map((b) => b.textContent);
if (!items.includes("Stop all jobs") || !items.includes("Remove")) throw new Error("the menu lacks the actions: " + items.join(" | "));
if (!layer.querySelectorAll(".row-pop-div").length) throw new Error("there is no divider before Remove");
dots.click();

// The side column: the state, and the recent runs with their words. The
// jobs wear the count alone when nothing queues behind: "1 running", not
// a "1 running, 0 queued" that reads like two numbers.
const side = text(root);
if (!side.includes("answering") || !side.includes("1 running") || side.includes("0 queued")) {
  throw new Error("the side column misses the state: " + side.slice(0, 400));
}
if (!side.includes("Alpine 3.24 · ok")) {
  throw new Error("the side column misses the mirror's release: " + side.slice(0, 400));
}
// The Runs page's words: "finished", not the state's log name.
if (!side.includes("write-me-poem") || !side.includes("finished ·")) {
  throw new Error("the recent runs miss a run: " + side.slice(0, 400));
}

// The panels wear their tab's name, so the test can ask which one shows.
const panel = (id) => byTag(root, "div").find((d) => (d.className || "").split(" ").includes("runner-panel-" + id));
const contains = (el, x) => walk(el).includes(x);

// The Settings tab: the cards, and the save bar under them.
click("Settings");
const page = text(panel("settings"));
for (const word of ["Capacity", "Finished jobs", "Waiting for people", "Model prices", "Blocked tools"]) {
  if (!page.includes(word)) throw new Error("the settings lack " + word);
}
if (!page.includes("Jobs at once") || !page.includes("each job is one VM")) {
  throw new Error("a field lost its explanation: " + page.slice(0, 400));
}
// The disk field wears its unit beside the value and keeps its bound in
// the field, not in the hint.
if (!page.includes("reserved for each job") || !page.includes("MiB")) {
  throw new Error("the disk field lost its unit or its short hint: " + page.slice(0, 400));
}
const disk = byTag(panel("settings"), "input").find((i) => i.getAttribute("value") === "4096");
if (!disk || disk.getAttribute("max") !== "8192") throw new Error("the disk field lost its bound");
// The prices are not edited here any more (ADR-0030): the card wears no
// rows and no table, and points at the Models page instead.
if (byTag(panel("settings"), "table").length !== 0) throw new Error("the prices are still a table");
if (byTag(panel("settings"), "div").filter((d) => (d.className || "").split(" ").includes("price-row")).length !== 0) {
  throw new Error("the settings still wear price rows");
}
if (!page.includes("Prices are set on the Models page.")) {
  throw new Error("the price card lost its note: " + page.slice(0, 400));
}
// The note is plain words: no field names, and it says what a running
// job keeps.
if (page.includes("maxCostUSD")) throw new Error("the price note still wears the field name");
if (!page.includes("A running job keeps the price it started with.")) {
  throw new Error("the price note lost its running-job sentence: " + page.slice(0, 400));
}
const bar = byTag(root, "div").find((d) => (d.className || "").split(" ").includes("save-bar"));
if (!bar) throw new Error("the settings have no save bar");
if (!text(bar).includes("Save and restart")) throw new Error("the save bar's button: " + text(bar));
if (bar.hidden) throw new Error("the save bar is hidden on the settings tab");
// The sentence that says what saving means wears the bar's note, and the
// bar offers its way out as soon as a field is touched.
if (!text(bar).includes("Saving restarts the runner")) throw new Error("the save bar's note: " + text(bar));
const discardBtn = byTag(root, "button").find((b) => (b.className || "").split(" ").includes("save-discard"));
if (!discardBtn || !discardBtn.hidden) throw new Error("the clean save bar already offers Discard");
byTag(panel("settings"), "form")[0].fire("input");
if (discardBtn.hidden) throw new Error("Discard does not appear once a field changed");
if (panel("settings").hidden || !panel("blocked").hidden) throw new Error("the settings panel does not show");

// The Blocked tools tab wears the deny card; the settings tab gives it back.
click("Blocked tools");
const deny = byTag(root, "input").find((i) => i.getAttribute("aria-label") === "Tool to block");
if (!deny) throw new Error("the blocked tools tab has no box to block a tool");
if (deny.getAttribute("placeholder") !== "Tool to block, e.g. jq") {
  throw new Error("the block box's placeholder: " + deny.getAttribute("placeholder"));
}
if (!byTag(root, "button").some((b) => b.textContent === "Block")) throw new Error("the block box has no Block button");
if (bar.hidden) throw new Error("the save bar is hidden on the blocked tools tab");
if (panel("blocked").hidden) throw new Error("the blocked tools panel is hidden");
if (contains(panel("blocked"), deny) === false) throw new Error("the deny card is not on the blocked tools tab");
if (contains(panel("settings"), deny)) throw new Error("the deny card stays on the settings tab");
click("Settings");
if (!contains(panel("settings"), deny)) throw new Error("the settings tab lost the deny card");
if (panel("settings").hidden) throw new Error("the settings panel is hidden again");

// A runner that does not answer: its own page says so in words, keeps the
// raw error in its Details, and says what the settings need.
const root2 = document.createElement("div");
const ui2 = { ...ui, show: (...kids) => set(root2, ...kids) };
await runnerView(ui2, "openclaw-agent-01");
await new Promise((r) => setTimeout(r, 30));
const t2 = text(root2);
if (!t2.includes("not answering")) throw new Error("the down runner's page does not say so: " + t2.slice(0, 300));
if (!t2.includes("connection refused")) throw new Error("the down runner's raw error is lost: " + t2.slice(0, 300));
if (!t2.includes("Settings can be changed while the runner answers.")) {
  throw new Error("the settings say nothing about the quiet runner");
}
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}

// TestRunnerPageUpdateAndDown checks two things the runner page's own
// screenshots got wrong.
//
// The Settings card tells an owner whose runner is too old to press
// "Update runner", and that button is not always on the page: it needs a
// newer version to install, which an ssh runner already on the newest one
// does not have, and a runner on this computer has one only when this
// Control Center runs a different version. A sentence may not name a button
// the page does not show.
//
// A runner that does not answer used to say so twice - once above the
// Details disclosure and once as the card's own body - and the disclosure
// could open onto the same sentence again. Details earns its place only
// when the runner's own words say something the summary does not.
//
// app.js cannot be imported here, so the page's update helpers and its
// Status card are taken verbatim and run against the real DOM stub.
func TestRunnerPageUpdateAndDown(t *testing.T) {
	app, err := os.ReadFile("web/runners.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	i := strings.Index(src, "let installable = null;")
	j := strings.Index(src[i:], "// runnerView is one runner's page")
	if i < 0 || j < 0 {
		t.Fatal("runners.js no longer holds the runner page's update helpers")
	}
	taken := src[i : i+j]
	for _, name := range []string{"hasUpdateButton", "installingNotice", "const DOWN", "updateTo"} {
		if !strings.Contains(taken, name) {
			t.Fatalf("the taken text lost %s - runners.js changed shape", name)
		}
	}
	runViewTest(t, `
const { settingsPanel } = await import(new URL("__SETTINGS_JS__"));
const { runnerActions } = await import(new URL("__RUNNERS_JS__"));
// append and set mirror app.js: nodes go in as they are, strings become
// text nodes, and a null child (a part shown only sometimes) is skipped.
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const set = (el, ...kids) => { el.replaceChildren(); append(el, kids); };
const fmtTime = (s) => String(s);
const fmtWhen = (s) => String(s);
`+taken+`
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const count = (s, needle) => s.split(needle).length - 1;
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + want); };

const facts = { version: "1.0.0", target: "hcc-dev", running: 0, queued: 0, maxConcurrent: 2,
  schedules: 0, lastContact: "2026-12-06T00:00:00Z", images: ["claude-code"] };
const overSsh = { name: "dev", ssh: "hcc-dev", status: facts };
const onThisMac = { name: "mac", socket: "/tmp/hcc.sock", status: facts };
const api = async () => { throw new Error("no api in this harness"); };
const say = () => {};
const fail = (e) => { throw e; };
const updates = (r) => runnerActions({ h, api, say, fail, updateTo, hasUpdateButton }, r, false, () => {}).filter((b) => b && b.textContent === "Update runner").length;

// An ssh runner on an older version than this Control Center carries: the
// button is on the page.
installable = { version: "2.0.0" };
eq(updates(overSsh), 1, "the Update runner button on an ssh runner with an update to take");
eq(hasUpdateButton(overSsh), true, "hasUpdateButton for that same runner");

// Already on the newest version: nothing to update to, so no button.
installable = { version: "1.0.0" };
eq(updates(overSsh), 0, "the Update runner button with nothing newer to install");
eq(hasUpdateButton(overSsh), false, "hasUpdateButton when the runner is current");

// A version this Control Center could not read offers nothing either.
installable = { version: "unknown" };
eq(hasUpdateButton(overSsh), false, "hasUpdateButton when the installable version is unknown");

// A runner on this computer is never offered an ssh update; only the
// Control Center's own newer version puts a button there.
installable = { version: "2.0.0" };
eq(hasUpdateButton(onThisMac), false, "hasUpdateButton on a local runner with no localUpdate");
eq(updates(onThisMac), 0, "the Update runner button on a local runner with no localUpdate");
eq(hasUpdateButton({ ...onThisMac, localUpdate: "2.0.0" }), true, "hasUpdateButton on a local runner this Control Center can update");

// Mid-install the page shows progress, not another update.
eq(hasUpdateButton({ ...overSsh, installing: { started: "2026-12-06T00:00:00Z" } }), false, "hasUpdateButton while an install runs");

// The Settings notice, against a runner whose settings cannot be read.
const notice = async (r) => {
  const box = settingsPanel({ h, set, canUpdate: () => hasUpdateButton(r),
    api: async () => { throw Object.assign(new Error("boom"), { data: { needUpdate: true } }); } }, r, () => {});
  await new Promise((res) => setTimeout(res, 0));
  return text(box);
};
installable = { version: "2.0.0" };
let said = await notice(overSsh);
if (!said.includes("Update it first (“Update runner” above).")) {
  throw new Error("the notice does not point at the button that is there: " + said);
}
installable = { version: "1.0.0" };
said = await notice(overSsh);
if (said.includes("Update runner")) {
  throw new Error("the notice names a button the page does not show: " + said);
}
if (!said.includes("Update it on the machine that runs it first.")) {
  throw new Error("the notice does not say what to do instead: " + said);
}

console.log("OK");
`, map[string]string{"SETTINGS_JS": "settings.js", "RUNNERS_JS": "runners.js"})
}

// TestSettingsSaveTakesTheTypedDenyName is hcc-0mox: a name typed into
// the deny box but never added used to be dropped by "Save and restart",
// so the list was saved empty and the brake the person meant to set was
// not set. Saving now adds the typed name itself; a name that is not a
// tool name stops the save with its reason shown.
func TestSettingsSaveTakesTheTypedDenyName(t *testing.T) {
	runViewTest(t, `
const { settingsPanel } = await import(new URL("__SETTINGS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + want); };
const tick = () => new Promise((res) => setTimeout(res, 0));

const settings = { maxConcurrent: 2, maxPluginVMs: 1, maxDiskMiB: 4096, retentionJobs: 50,
  retentionAge: "720h", approvalTimeout: "30m", minScheduleInterval: "15m", contactTimeout: "72h",
  pricing: {}, toolsDeny: [] };
const bounds = { maxConcurrent: 8, maxPluginVMs: 8, maxDiskMiB: 16384 };
const puts = [];
const api = async (method, path, body) => {
  if (method === "GET") return { settings, bounds };
  puts.push(body);
  return {};
};
let saved = 0, finished = 0;
const ui = { h, api, canUpdate: () => false,
  set: (el, ...kids) => { el.replaceChildren();
    for (const k of kids.flat()) {
      if (k === undefined || k === null || k === false) continue;
      el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
    } },
  say: () => { saved++; } };
const box = settingsPanel(ui, { name: "mac" }, () => { finished++; });
await tick();

const form = walk(box).find((c) => c.tagName === "form");
if (!form) throw new Error("the settings form is not on the page");
const denyInput = walk(box).find((c) => c.tagName === "input" && c.getAttribute("aria-label") === "Tool to block");
if (!denyInput) throw new Error("the deny input is not on the page");

// A name typed but not added is added by the save itself.
denyInput.value = "tree";
form.fire("submit", { preventDefault() {} });
await tick();
eq(puts.length, 1, "the save after typing a name");
const sent = puts[0].settings.toolsDeny;
if (!sent.includes("tree")) throw new Error("the typed name was not saved: " + JSON.stringify(sent));
eq(denyInput.value, "", "the box after the save took the name");
const chip = walk(box).find((c) => (c.className || "").split(" ").includes("policy-chip") && (c.textContent || "").includes("tree"));
if (!chip) throw new Error("the added name shows no chip");
eq(finished, 1, "done() after the save");
eq(saved, 1, "the save was said");

// A name that is not a tool name stops the save, with its reason shown
// in the deny box: the list is never saved without the name the person
// typed.
denyInput.value = "not a tool name";
form.fire("submit", { preventDefault() {} });
await tick();
eq(puts.length, 1, "the save with an invalid typed name");
const problem = walk(box).find((c) => (c.className || "").split(" ").includes("error-box") && !c.hidden);
if (!problem || !(problem.textContent || "").includes("is not a tool name")) {
  throw new Error("the invalid name shows no reason: " + (problem && problem.textContent));
}

console.log("OK");
`, map[string]string{"SETTINGS_JS": "settings.js"})
}

// TestThemeFollowsPreferences pins the prefs-driven theme: "system" follows
// the computer, "light" and "dark" are the two faces, a change from any
// face repaints through the subscriber, the moon button's setPref paints
// before its save lands, and the old "hcc-theme" key migrates into a theme
// preference so a browser that chose one before preferences existed keeps
// its choice until the server's answer replaces it.
func TestThemeFollowsPreferences(t *testing.T) {
	runViewTest(t, `
let sysDark = false;
const mqListeners = [];
globalThis.matchMedia = () => ({ get matches() { return sysDark; },
  addEventListener: (k, fn) => mqListeners.push(fn), addListener: (fn) => mqListeners.push(fn) });
const { applyPrefs, readCache, getPrefs } = await import(new URL("__PREFS_JS__"));
const { initTheme } = await import(new URL("__THEME_JS__"));
const theme = initTheme();
// The default is "system": on a light computer the page paints light.
if (theme.get() !== "light") throw new Error("system on a light computer painted " + theme.get());
if (document.documentElement.dataset.theme !== "light") throw new Error("the theme was not applied to <html>");
// A dark computer paints graphite, and a system change repaints while the
// preference is still "system"...
sysDark = true;
applyPrefs({ theme: "system" });
if (theme.get() !== "graphite") throw new Error("system on a dark computer did not paint graphite: " + theme.get());
sysDark = false;
for (const fn of mqListeners) fn();
if (theme.get() !== "light") throw new Error("the system change did not repaint: " + theme.get());
// ...but never over an explicit face.
applyPrefs({ theme: "dark" });
if (theme.get() !== "graphite") throw new Error("dark did not paint graphite");
sysDark = true;
for (const fn of mqListeners) fn();
if (theme.get() !== "graphite") throw new Error("a system change overrode an explicit choice");
// The moon button's handle paints at once, before the save that carries
// the choice has landed.
theme.setPref("light");
if (theme.get() !== "light") throw new Error("setPref did not paint light: " + theme.get());
// The old key migrates: with no prefs cache, a browser that chose light
// (or graphite) before preferences existed wears that choice.
globalThis.localStorage.removeItem("hcc-prefs");
globalThis.localStorage.setItem("hcc-theme", "light");
readCache();
if (getPrefs().theme !== "light") throw new Error("the old theme key did not migrate: " + getPrefs().theme);
if (theme.get() !== "light") throw new Error("the migrated theme did not paint: " + theme.get());
globalThis.localStorage.removeItem("hcc-prefs");
globalThis.localStorage.setItem("hcc-theme", "graphite");
readCache();
if (getPrefs().theme !== "dark") throw new Error("graphite did not migrate to dark: " + getPrefs().theme);
if (theme.get() !== "graphite") throw new Error("the migrated graphite did not paint: " + theme.get());
console.log("OK");
`, map[string]string{"PREFS_JS": "prefs.js", "THEME_JS": "theme.js"})
}

// TestPreferencesPage pins the Preferences page against a mocked server:
// the controls wear the document the server answered, the zone picker
// narrows to what its filter box says, the example line wears the draft
// (German grouping now, the ISO day once the date format changes), a
// change makes the bar dirty, Save PUTs the whole document with the rev
// the page read and says so, the store takes the new document and its new
// rev, the notices switch asks nothing of a browser that already allows
// notices, Discard puts the saved document back, a refusing browser turns
// the switch off again with a word, and from a phone the save is blocked
// with the reason on the bar.
// TestPreferencesKeepUpError checks the stay-up card says a failed service
// read inside the card: a toast leaves, and a card stuck on "Loading…" over
// a dead switch would hide the failure.
func TestPreferencesKeepUpError(t *testing.T) {
	runViewTest(t, `
const { preferencesView } = await import(new URL("__PREFERENCES_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) { for (const c of n.childNodes || []) { if (c.tagName === tag) out.push(c); if (c.childNodes) w(c); } })(el);
  return out;
};
const cls = (el) => el.className || "";
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const api = async (method, path) => {
  if (method === "GET" && path === "/api/preferences") {
    return { rev: 1, timeFormat: "auto", dateFormat: "auto", timeZone: "browser", numberFormat: "auto",
      timesInLists: "relative", theme: "system", rowsPerPage: 25, startPage: "home",
      notifications: { enabled: false, events: [] } };
  }
  if (path === "/api/service") throw new Error("service is down");
  throw new Error("unexpected " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  say: () => {},
  fail: (e) => { throw e; },
  deviceName: "",
};
await preferencesView(ui);
await new Promise((r) => setTimeout(r, 0));
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
const cards = byTag(root, "div").filter((d) => cls(d).includes("card"));
const thisMac = cards.find((c) => byTag(c, "h3").some((x) => x.textContent === "This Mac"));
if (!thisMac) throw new Error("the This Mac card is missing");
if (!thisMac.textContent.includes("service is down")) throw new Error("the failed read is not in the card: " + thisMac.textContent);
console.log("OK");
`, map[string]string{"PREFERENCES_JS": "preferences.js"})
}

func TestPreferencesPage(t *testing.T) {
	runViewTest(t, `
const { preferencesView } = await import(new URL("__PREFERENCES_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

const DOC = {
  rev: 3,
  timeFormat: "24h",
  dateFormat: "dmy",
  timeZone: "Europe/Berlin",
  numberFormat: "de",
  timesInLists: "relative",
  theme: "dark",
  rowsPerPage: 50,
  startPage: "agents",
  notifications: { enabled: true, events: ["needs_you", "run_failed"] },
};
let doc = JSON.parse(JSON.stringify(DOC));
const puts = [];
const svc = [];
const api = async (method, path, body) => {
  if (method === "GET" && path === "/api/preferences") return JSON.parse(JSON.stringify(doc));
  if (method === "PUT" && path === "/api/preferences") {
    puts.push(JSON.parse(JSON.stringify(body)));
    doc = { ...JSON.parse(JSON.stringify(body)), rev: doc.rev + 1 };
    return JSON.parse(JSON.stringify(doc));
  }
  if (path === "/api/service") {
    svc.push(method + " " + path);
    return method === "GET" ? { supported: true, installed: false } : { supported: true, installed: true };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const said = [];
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat();
    globalThis.__page = flat.find((k) => k && k.nodeType === 1 && k.tagName === "section");
  },
  say: (m) => said.push(m),
  fail: (err) => { throw err; },
  deviceName: "",
};

// The browser's notice permission: granted until the test refuses it.
let perm = "granted";
let asked = 0;
globalThis.Notification = {
  get permission() { return perm; },
  requestPermission: async () => { asked++; return perm; },
};

await preferencesView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");

// The head and the three cards.
const head = root.childNodes[0];
const h1 = byTag(head, "h1")[0];
if (!h1 || h1.textContent !== "Preferences") throw new Error("the head is not titled Preferences");
const cards = byTag(root, "div").filter((d) => cls(d).includes("card"));
const cardOf = (title) => cards.find((c) => hasText(c, title));
for (const t of ["Times and dates", "The page", "Desktop notices", "This Mac"]) {
  if (!cardOf(t)) throw new Error("the card " + t + " is missing");
}
// The stay-up switch moved here from the Devices page: a row like the
// Desktop notices - label and description left, toggle right - POSTing on
// change, outside the save bar's flow.
await settle();
const keepBox = byTag(root, "input").find((i) => i.getAttribute("aria-label") === "Start with this Mac");
if (!keepBox) throw new Error("the stay-up switch has no toggle");
if (!(cls(keepBox) || "").includes("switch")) throw new Error("the stay-up switch is not the page's toggle");
if (keepBox.checked) throw new Error("the switch shows installed while it is not");
(keepBox.listeners.change || []).forEach((f) => f());
await settle();
if (!svc.includes("GET /api/service")) throw new Error("the switch never read the service");
if (!svc.includes("POST /api/service")) throw new Error("the switch did not POST");

// Every control wears the document the server answered.
const selOf = (label) => byTag(root, "select").find((s) => s.getAttribute("aria-label") === label);
const worn = [["Time format", "24h"], ["Date format", "dmy"], ["Times in lists", "relative"],
  ["Number format", "de"], ["Theme", "dark"], ["Rows per page", "50"], ["Start page", "agents"]];
for (const [label, v] of worn) {
  const sel = selOf(label);
  if (!sel) throw new Error("there is no " + label + " control");
  if (sel.value !== v) throw new Error(label + " wears " + sel.value + ", not " + v);
}

// The zone picker: the document's zone, the browser's whole list, and a
// filter box that narrows it.
const zone = byTag(root, "div").find((d) => cls(d).includes("zone-pick"));
if (!zone) throw new Error("there is no zone picker");
const zoneSel = byTag(zone, "select")[0];
if (zoneSel.value !== "Europe/Berlin") throw new Error("the zone wears " + zoneSel.value);
if (byTag(zoneSel, "option").length < 100) throw new Error("the zone list is not the browser's zones");
const zoneFilter = byTag(zone, "input").find((i) => i.getAttribute("type") === "search");
zoneFilter.value = "tokyo";
zoneFilter.fire("input");
const zones = byTag(zoneSel, "option").map((o) => o.getAttribute("value"));
if (!zones.includes("Asia/Tokyo") || zones.includes("Europe/Berlin")) throw new Error("the filter did not narrow the zones");
zoneFilter.value = "";
zoneFilter.fire("input");
if (byTag(zoneSel, "option").length < 100) throw new Error("the filter did not bring the zones back");

// The event checkboxes and the notices switch wear the document.
const labels = byTag(root, "label").filter((l) => cls(l).includes("pref-check"));
if (labels.length !== 3) throw new Error("there are " + labels.length + " event checkboxes");
const boxOf = (text) => byTag(labels.find((l) => hasText(l, text)), "input")[0];
if (!boxOf("An agent needs you").checked || !boxOf("A run fails").checked || boxOf("A run finishes").checked) {
  throw new Error("the event checkboxes do not wear the document");
}
if (boxOf("An agent needs you").disabled) throw new Error("the event boxes sleep while the switch is on");
const notif = byTag(root, "input").find((i) => cls(i).includes("switch"));
if (!notif.checked) throw new Error("the notices switch is not on");

// The example line wears the draft: the German grouping now...
const example = byTag(root, "p").find((p) => cls(p).includes("prefs-example"));
if (!example || !example.textContent.includes("1.234,5")) {
  throw new Error("the example does not wear the German number: " + (example && example.textContent));
}
// ...and the day it picks up when the date format changes.
const before = example.textContent;
const dateSel = selOf("Date format");
dateSel.value = "iso";
dateSel.fire("change");
if (example.textContent === before) throw new Error("the example did not follow the draft");
if (!/\d{4}-\d{2}-\d{2}/.test(example.textContent)) throw new Error("the example does not wear the ISO day: " + example.textContent);

// The bar is dirty and the save is live.
const barOf = (r) => byTag(r, "div").find((d) => cls(d).includes("save-bar"));
const btnOf = (bar, what) => byTag(bar, "button").find((b) => cls(b).includes(what));
let bar = barOf(root);
let saveBtn = btnOf(bar, "save-btn");
if (saveBtn.disabled) throw new Error("the save is dead on a dirty form");
if (btnOf(bar, "save-discard").hidden) throw new Error("the discard is hidden on a dirty form");
if (!hasText(bar, "Unsaved changes")) throw new Error("the bar does not say the form is dirty");

// Save: the whole document with the rev the page read, and the change.
saveBtn.click();
await settle();
if (puts.length !== 1) throw new Error("the save did not PUT once: " + puts.length);
const put = puts[0];
if (put.rev !== 3) throw new Error("the PUT did not carry the rev the page read: " + put.rev);
for (const [k, v] of [["timeFormat", "24h"], ["dateFormat", "iso"], ["timeZone", "Europe/Berlin"],
  ["numberFormat", "de"], ["timesInLists", "relative"], ["theme", "dark"], ["rowsPerPage", 50], ["startPage", "agents"]]) {
  if (put[k] !== v) throw new Error("the PUT carries " + k + "=" + JSON.stringify(put[k]) + ", not " + JSON.stringify(v));
}
if (put.notifications.enabled !== true || put.notifications.events.join(",") !== "needs_you,run_failed") {
  throw new Error("the PUT does not carry the notices: " + JSON.stringify(put.notifications));
}
if (!said.includes("Preferences saved.")) throw new Error("the save did not say so: " + JSON.stringify(said));
if (!hasText(bar, "✓ Saved")) throw new Error("the bar does not say saved");

// The store wears the new document and its new rev.
const { getPrefs, getRev } = await import(new URL("__PREFS_JS__"));
if (getRev() !== 4) throw new Error("the store did not take the new rev: " + getRev());
if (getPrefs().dateFormat !== "iso") throw new Error("the store did not wear the change");

// With the permission granted the switch asks nothing - and while it is
// off the event boxes sleep and their words dim, keeping their state.
notif.checked = false;
notif.fire("change");
await settle();
if (!boxOf("An agent needs you").disabled) throw new Error("the event boxes stay live while the switch is off");
if (!labels.every((l) => cls(l).includes("muted"))) throw new Error("the sleeping event words are not muted");
notif.checked = true;
notif.fire("change");
await settle();
if (asked !== 0) throw new Error("the switch asked a browser that already allows notices");
if (boxOf("An agent needs you").disabled) throw new Error("the event boxes stay asleep while the switch is on");
if (labels.some((l) => cls(l).includes("muted"))) throw new Error("the awake event words wear the mute");

// Discard puts the saved document back: the date was saved as iso, and a
// further change is thrown away.
dateSel.value = "mdy";
dateSel.fire("change");
btnOf(bar, "save-discard").click();
await settle();
if (selOf("Date format").value !== "iso") throw new Error("the discard did not put the saved document back");
bar = barOf(root);
saveBtn = btnOf(bar, "save-btn");
if (!saveBtn.disabled) throw new Error("the save is live on a clean form");
if (!hasText(bar, "Nothing to save yet.")) throw new Error("the clean bar does not say so: " + bar.textContent);

// The notices switch asks the browser, and turns itself off when it refuses.
perm = "denied";
const notif2 = byTag(root, "input").find((i) => cls(i).includes("switch"));
notif2.checked = false;
notif2.fire("change");
await settle();
notif2.checked = true;
notif2.fire("change");
await settle();
if (asked !== 1) throw new Error("the switch did not ask the refusing browser once: " + asked);
if (notif2.checked) throw new Error("the switch stayed on after the refusal");
if (!said.includes("This browser did not allow desktop notices.")) {
  throw new Error("the refusal was not said: " + JSON.stringify(said));
}

// From a phone the save is blocked, with the reason on the bar.
await preferencesView({ ...ui, deviceName: "phone" });
await settle();
const root2 = globalThis.__page;
const bar2 = barOf(root2);
if (!hasText(bar2, "From a phone")) throw new Error("the phone bar does not say why: " + bar2.textContent);
const sel2 = byTag(root2, "select").find((s) => s.getAttribute("aria-label") === "Time format");
sel2.value = "12h";
sel2.fire("change");
if (!btnOf(bar2, "save-btn").disabled) throw new Error("the phone can save");
if (puts.length !== 1) throw new Error("the phone PUT: " + puts.length);

console.log("OK");
`, map[string]string{"PREFERENCES_JS": "preferences.js", "PREFS_JS": "prefs.js"})
}

// TestIconsAreBuiltNotParsed pins that icons are built with createElementNS
// from fixed path data (never parsed from a string) and take currentColor so
// they read in both themes.
func TestIconsAreBuiltNotParsed(t *testing.T) {
	runViewTest(t, `
const { icon, ICON_NAMES } = await import(new URL("__ICONS_JS__"));
for (const name of ["home", "agents", "search", "moon", "stop"]) {
  if (!ICON_NAMES.includes(name)) throw new Error(name + " is not an icon name");
  const svg = icon(name);
  if (svg.tagName !== "svg") throw new Error(name + " is not an svg: " + svg.tagName);
  if (svg.getAttribute("stroke") !== "currentColor") throw new Error(name + " does not take currentColor");
  const path = svg.childNodes[0];
  if (!path || path.tagName !== "path" || !path.getAttribute("d")) throw new Error(name + " has no path data");
}
if (icon("nope").childNodes[0].getAttribute("d") === "") throw new Error("an unknown icon has no fallback");
console.log("OK");
`, map[string]string{"ICONS_JS": "icons.js"})
}

// TestNoticeToast checks the toast (hcc-nb9k): a success shows and leaves on
// its own, an error stays with a dismiss button until it is dismissed, and an
// empty message clears it. The element's role/aria-live live in shell.js; this
// checks the notifier's own behaviour.
func TestNoticeToast(t *testing.T) {
	runViewTest(t, `
const { createNotifier } = await import(new URL("__NOTICE_JS__"));
const el = document.createElement("div");
const say = createNotifier(el, h, 25);
const tick = (ms) => new Promise((r) => setTimeout(r, ms));

say("Saved the settings.");
if (el.hidden) throw new Error("a success is hidden");
if (!el.textContent.includes("Saved the settings.")) throw new Error("the message is not shown: " + el.textContent);
if (el.querySelector(".toast-dismiss")) throw new Error("a success carries a dismiss button");
await tick(60);
if (!el.hidden) throw new Error("a success does not leave on its own");

say("Could not save.", true);
if (el.hidden) throw new Error("an error is hidden");
if (el.className !== "error") throw new Error("an error is not styled: " + el.className);
const dismiss = el.querySelector(".toast-dismiss");
if (!dismiss) throw new Error("an error has no dismiss button");
await tick(60);
if (el.hidden) throw new Error("an error left before it was dismissed");
dismiss.click();
if (!el.hidden) throw new Error("dismissing did not hide the error");

say("Something.");
say("");
if (!el.hidden) throw new Error("an empty message does not clear the notice");
console.log("OK");
`, map[string]string{"NOTICE_JS": "notice.js"})
}

// TestDesktopNotices pins the desktop notices: the owner's switch, the
// picked event and the browser's permission are all three needed before
// anything is news; the seen set lives in localStorage, so an event is
// not said twice after a reload or by a second tab (the storage event
// brings a tab the news); the runs' news is the change into an end state,
// never the first look; and the face decides the window - the OS window
// when the tab is hidden or the window unfocused, the page's toast when
// the page is in front, with the click bringing the tab back to the run.
func TestDesktopNotices(t *testing.T) {
	runViewTest(t, `
const { noticeWanted, claim, seedSeen, unseenApprovals, jobNews, faceHidden, deliverNotice, showNotice } =
  await import(new URL("__NOTIFY_JS__"));
const { applyPrefs } = await import(new URL("__PREFS_JS__"));

const shown = [];
class FakeNotification {
  constructor(title, opts) { shown.push({ title, body: opts.body, self: this }); }
}
FakeNotification.permission = "granted";
globalThis.Notification = FakeNotification;

// The switch off: nothing is news, whatever the browser says.
applyPrefs({ notifications: { enabled: false, events: ["needs_you"] } });
if (noticeWanted("needs_you")) throw new Error("notices are wanted with the switch off");
// On and picked: news, while the browser allows.
applyPrefs({ notifications: { enabled: true, events: ["needs_you"] } });
if (!noticeWanted("needs_you")) throw new Error("notices are not wanted with the switch on and the event picked");
if (noticeWanted("run_failed")) throw new Error("an unpicked event is not news");
FakeNotification.permission = "denied";
if (noticeWanted("needs_you")) throw new Error("a refused browser wears nothing");
FakeNotification.permission = "granted";

// The seen set: what waited when the page opened is history, the rest is
// news, and a claim is remembered - in localStorage, so a reload and a
// second tab see it too.
seedSeen(["approval:a1"]);
if (unseenApprovals([{ id: "a1" }, { id: "a2" }]).map((a) => a.id).join(",") !== "a2") {
  throw new Error("the seeded approval is not history");
}
if (!claim("approval:a2")) throw new Error("the first claim was refused");
if (claim("approval:a2")) throw new Error("the same event was claimed twice");
if (!claim("run:j1")) throw new Error("another kind of event claims its own");
const stored = JSON.parse(globalThis.localStorage.getItem("hcc-noticed") || "[]");
if (!stored.includes("approval:a2") || !stored.includes("run:j1")) {
  throw new Error("the claims did not reach localStorage: " + JSON.stringify(stored));
}
// A second tab that wrote the set first: the storage event reloads it,
// and its claims are refused here.
globalThis.localStorage.setItem("hcc-noticed", JSON.stringify(["approval:a9"]));
for (const fn of (globalThis.window._l.storage || [])) fn({ key: "hcc-noticed" });
if (unseenApprovals([{ id: "a9" }]).length !== 0) throw new Error("the other tab's claim is not seen");
if (claim("approval:a9")) throw new Error("the other tab's claim was claimed again");

// The runs' news: the first look is history, a change into an end state
// is news, and the same state is not news twice.
const states = new Map();
const jobs = [{ id: "j9", harness: "daily-report", runner: "r1", state: "running" }];
if (jobNews(states, jobs).length !== 0) throw new Error("a first look is history");
jobs[0].state = "failed";
const failed = jobNews(states, jobs);
if (failed.length !== 1 || failed[0].kind !== "run_failed") throw new Error("a failed run is not news: " + JSON.stringify(failed));
if (jobNews(states, jobs).length !== 0) throw new Error("the same state is news twice");
jobs[0].state = "running";
jobs.push({ id: "j8", harness: "weekly", runner: "r1", state: "queued" });
jobNews(states, jobs);
jobs[1].state = "succeeded";
const done = jobNews(states, jobs);
if (done.length !== 1 || done[0].kind !== "run_finished") throw new Error("a finished run is not news: " + JSON.stringify(done));

// The face decides the window: hidden or unfocused gets the OS window,
// the page in front gets the toast.
globalThis.document.visibilityState = "hidden";
if (!faceHidden()) throw new Error("a hidden tab is not face-hidden");
globalThis.document.visibilityState = "visible";
globalThis.document.hasFocus = () => false;
if (!faceHidden()) throw new Error("an unfocused window is face-hidden");
globalThis.document.hasFocus = () => true;
if (faceHidden()) throw new Error("a focused visible tab is in front");
let toasted = "";
const say = (m) => { toasted = m; };
if (deliverNotice("A run failed", "daily-report.", "", say) !== "toast") throw new Error("the page in front did not toast");
if (!toasted.includes("A run failed")) throw new Error("the toast does not carry the news: " + toasted);
globalThis.document.visibilityState = "hidden";
const before = shown.length;
if (deliverNotice("A run failed", "daily-report.", "#/job/r1/j9", say) !== "notice") throw new Error("the hidden tab did not show the OS window");
if (shown.length !== before + 1) throw new Error("the OS window did not go up");
const n = shown[shown.length - 1];
if (n.title !== "A run failed" || n.body !== "daily-report.") throw new Error("the window does not carry the news");
// Clicking the window brings the tab back and opens the run.
globalThis.location = { hash: "" };
n.self.onclick();
if (globalThis.location.hash !== "#/job/r1/j9") throw new Error("the click did not open the run: " + globalThis.location.hash);
// Without the permission no window goes up, however asked.
FakeNotification.permission = "denied";
if (showNotice("t", "b") !== false) throw new Error("a refused browser showed a window");
console.log("OK");
`, map[string]string{"NOTIFY_JS": "notify.js", "PREFS_JS": "prefs.js"})
}

// TestSaveActionsSay walks every write the web UI makes to change something
// and requires a say() near it, so no save/update/delete is silent (hcc-nb9k).
// The endpoints that are reads or navigations rather than changes are listed
// as excluded; a new silent save trips this test.
func TestSaveActionsSay(t *testing.T) {
	excluded := []string{"/signout", "/signin", "/password", "/download", "/messages",
		`/end"`, "/models", "/test", "/decode", "/encode", "/check", "/defaults", "/api/sessions",
		// prefs.js is the store, not a page: the pages that save through it
		// say what happened.
		"/preferences"}
	writeRe := regexp.MustCompile(`api\("(PUT|POST|DELETE)"`)
	entries, err := os.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("web", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		for i, l := range lines {
			if !writeRe.MatchString(l) {
				continue
			}
			seg := l
			if i+1 < len(lines) {
				seg += " " + lines[i+1]
			}
			skip := false
			for _, ex := range excluded {
				if strings.Contains(seg, ex) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
			lo, hi := i-40, i+40
			if lo < 0 {
				lo = 0
			}
			if hi > len(lines) {
				hi = len(lines)
			}
			if !strings.Contains(strings.Join(lines[lo:hi], "\n"), "say(") {
				t.Errorf("%s:%d saves without a notice: %s", e.Name(), i+1, strings.TrimSpace(l))
			}
		}
	}
}

// TestProblemItemsLabels checks the validation-error relabelling: a spec path
// the form has a label for reads as that label, and a path it does not stay
// raw (the backend strings are unchanged for the CLI and hcc explain).
func TestProblemItemsLabels(t *testing.T) {
	runViewTest(t, `
const { problemItems } = await import(new URL("__STATES_JS__"));
const items = problemItems(h, [
  "spec.sandbox.image: runtime claude-code needs an image that carries an agent",
  "spec.prompt: must not be empty",
  "spec.model.cpus: must be at most 4",
  "spec.permissions.tools.install: is not a tool name",
  "spec.runtime: must name an agent runtime",
]);
const text = items.map((li) => li.textContent).join("\n");
for (const want of [
  "Sandbox image: runtime claude-code needs an image that carries an agent",
  "What should the agent do?: must not be empty",
  "Model: must be at most 4",
  "Tools: is not a tool name",
]) {
  if (!text.includes(want)) throw new Error("missing " + want + " in:\n" + text);
}
// A path with no form label stays raw.
if (!text.includes("spec.runtime: must name an agent runtime")) throw new Error("an unknown path was relabelled:\n" + text);
console.log("OK");
`, map[string]string{"STATES_JS": "states.js"})
}

func TestSessionViewGoneSession(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
let asked = 0;
const api = async (method, path) => {
  asked++;
  const err = new Error("no such job");
  err.status = 404;
  throw err;
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "running", usage: null });
await timers[0]();
await timers[1]();
if (!root.textContent.includes("no longer on the runner")) {
  throw new Error("the freeze is silent: " + root.textContent);
}
const before = asked;
await timers[0]();
await timers[1]();
if (asked !== before) throw new Error("keeps polling a session that is gone");
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestSessionViewEndConverges pins hcc-khdp: after "End session" the controls
// follow the click at once, but the State card keeps refreshing until the job
// is terminal, so it converges with the header instead of freezing on the last
// polled state ("waiting").
func TestSessionViewEndConverges(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
let jobState = "waiting";
const api = async (method, path) => {
  if (method === "POST" && path.endsWith("/end")) { jobState = "succeeded"; return {}; }
  if (method === "GET" && path.includes("/session")) return { events: [] };
  if (method === "GET") return { runner: "r", model: "m", state: jobState, usage: null };
  throw new Error("unexpected " + method + " " + path);
};
const root = sessionView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => s, remote: false },
  "/api/runners/r/jobs/j1", { runner: "r", model: "m", state: "waiting", usage: null });
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const endBtn = walk(root).find((c) => c.tagName === "button" && c.textContent === "End session");
const input = walk(root).find((c) => c.tagName === "textarea");
if (!endBtn || !input) throw new Error("the session view lost its controls");
endBtn.click();
await new Promise((r) => setTimeout(r, 0));
// The controls follow the click at once.
if (!input.disabled) throw new Error("the input is still live after End");
if (input.placeholder !== "This session has ended.") throw new Error("the input does not say the session ended: " + input.placeholder);
// The job refresh keeps running until the job is terminal, so the State card
// converges instead of staying on the stale "waiting".
await timers[1]();
if (!root.textContent.includes("succeeded")) throw new Error("the State card froze on a stale state: " + root.textContent);
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js"})
}

// TestDevicesPage checks the "Reach from other devices" page: the
// listener state, the paired device with its Remove button, and that
// Remove really deletes and says so.
func TestDevicesPage(t *testing.T) {
	runViewTest(t, `
const { devicesView } = await import(new URL("__DEVICES_JS__"));
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/remote") {
    return { listen: "192.168.1.10:7443", hosts: ["hcc.test"], running: true, ownCA: true, fingerprint: "AA:BB", localIP: "192.168.1.10" };
  }
  if (path === "/api/devices") {
    return { devices: [{ name: "Pixel", created: "2026-12-02T10:00:00Z" }] };
  }
  if (path === "/api/service") {
    return method === "GET" ? { supported: true, installed: false } : { supported: true, installed: true };
  }
  if (method === "DELETE" && path === "/api/devices/Pixel") return { ok: "removed" };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
let said = "";
const ui = {
  h,
  api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: (m) => { said = m; },
};
await devicesView(ui);
await new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => {
  for (const c of el.childNodes || []) {
    if (c.nodeType === 1 || c.childNodes) { out.push(c); walk(c, out); }
  }
  return out;
};
if (!root.textContent.includes("AA:BB")) throw new Error("the CA fingerprint is missing");
// The stay-up switch moved to the Preferences page; the Devices page no
// longer offers it.
if (root.textContent.includes("Start the Control Center with this Mac")) throw new Error("the stay-up switch is still on the Devices page");
// The paired devices wear their own tab: switch to it, then the list.
const devTab = walk(root).find((e) => e.tagName === "button" && e.textContent === "Paired devices");
if (!devTab) throw new Error("the paired devices have no tab of their own");
devTab.click();
await new Promise((r) => setTimeout(r, 0));
await new Promise((r) => setTimeout(r, 0));
if (globalThis.history.url !== "#/devices/paired") throw new Error("the tab is not in the address: " + globalThis.history.url);
if (!root.textContent.includes("Pixel")) throw new Error("the paired device is not listed");
const remove = walk(root).find((e) => e.tagName === "button" && e.textContent === "Remove");
if (!remove) throw new Error("no Remove button");
remove.click();
await new Promise((r) => setTimeout(r, 0));
if (!calls.includes("DELETE /api/devices/Pixel")) throw new Error("Remove did not delete");
if (!said.includes("removed")) throw new Error("no word about the removal: " + said);
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// From a phone the devices page is the list only: this device marked,
// no settings, and the only Remove is the one a device may do to itself.
func TestDevicesPagePhone(t *testing.T) {
	runViewTest(t, `
const { devicesView } = await import(new URL("__DEVICES_JS__"));
const calls = [];
globalThis.localStorage = { removeItem: () => {} };
let assigned = "";
globalThis.location = { hash: "", assign: (u) => { assigned = u; } };
globalThis.onShowModal = (d) => { if (d.id === "ask") d.childNodes[1].childNodes[0].click(); };
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/devices") {
    return { devices: [
      { name: "Office Mac", created: "2026-12-01T10:00:00Z" },
      { name: "Pixel 8", created: "2026-12-02T10:00:00Z", lastSeen: "2026-12-02T12:00:00Z" },
    ] };
  }
  if (method === "DELETE" && path === "/api/devices/Pixel%208") return { ok: "removed" };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
let said = "";
const ui = {
  h, api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: (m) => { said = m; },
  deviceName: "Pixel 8",
};
await devicesView(ui);
await new Promise((r) => setTimeout(r, 0));
if (calls.some((c) => c.includes("/api/remote"))) throw new Error("the phone asked for the desktop settings");
if (calls.some((c) => c.includes("/api/service"))) throw new Error("the phone asked for the stay-up switch");
const section = [...root.childNodes].find((e) => e.tagName === "section");
if (!section || !(section.className || "").includes("devices-root")) throw new Error("the phone face does not wear the column");
const h1 = [...section.childNodes].flatMap((n) => [...n.childNodes]).find((e) => e.tagName === "h1");
if (!h1 || h1.textContent !== "Devices") throw new Error("the phone face is not titled Devices");
const text = root.textContent;
if (!text.includes("Pixel 8 (this device)")) throw new Error("this device is not marked: " + text);
if (!text.includes("Office Mac")) throw new Error("the other device is missing");
if (text.includes("10.0.0")) throw new Error("an address leaked into the list");
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const removes = walk(root).filter((e) => e.tagName === "button" && e.textContent === "Remove this device");
if (removes.length !== 1) throw new Error("expected exactly one self-removal, got " + removes.length);
removes[0].click();
await new Promise((r) => setTimeout(r, 0));
if (!calls.includes("DELETE /api/devices/Pixel%208")) throw new Error("self-removal did not delete");
if (!said.includes("unpaired")) throw new Error("no word about the removal: " + said);
if (assigned !== "/pair") throw new Error("after removing itself the phone should go to /pair, got " + assigned);
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// TestDevicesPageOnTheNewShell checks the Devices page wears the column:
// the section, the head, the cards in their order, and the paired devices
// as one list table without a frame of its own inside its card.
func TestDevicesPageOnTheNewShell(t *testing.T) {
	runViewTest(t, `
const { devicesView } = await import(new URL("__DEVICES_JS__"));
const api = async (method, path) => {
  if (path === "/api/remote") {
    return { listen: "192.168.1.10:7443", hosts: ["hcc.test"], running: true, ownCA: true,
      fingerprint: "AA:BB", effectiveHosts: ["192.168.1.10:7443", "hcc.test", "mac.local"], localIP: "192.168.1.10" };
  }
  if (path === "/api/devices") {
    return { devices: [{ name: "Pixel", created: "2026-12-02T10:00:00Z", lastSeen: "2026-12-05T09:00:00Z" }] };
  }
  if (path === "/api/service") return { supported: true, installed: false };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
const ui = {
  h, api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: () => {},
};
await devicesView(ui);
await new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => el.textContent || "";
const section = walk(root).find((e) => e.tagName === "section");
if (!section || !(section.className || "").includes("devices-root")) throw new Error("the page does not wear the column: " + (section && section.className));
const h1 = walk(root).find((e) => e.tagName === "h1");
if (!h1 || h1.textContent !== "Devices") throw new Error("the head is not titled");
if (!text(root).includes("never port-forward")) throw new Error("the lead does not warn about the internet");
for (const t of ["Remote access", "The certificate a phone must trust",
  "Add a device", "This address answers to"]) {
  if (!text(root).includes(t)) throw new Error("the card is missing: " + t);
}
if (text(root).includes("Start the Control Center with this Mac")) throw new Error("the stay-up switch moved to Preferences and should not be on the Devices page");
if (!text(root).includes("AA:BB")) throw new Error("the CA fingerprint is missing");
if (!text(root).includes("mac.local")) throw new Error("the answers-to list is missing");
// The paired devices wear their own tab: switch to it, then the list.
const devTab = walk(root).find((e) => e.tagName === "button" && e.textContent === "Paired devices");
if (!devTab) throw new Error("the paired devices have no tab of their own");
devTab.click();
await new Promise((r) => setTimeout(r, 0));
await new Promise((r) => setTimeout(r, 0));
if (globalThis.history.url !== "#/devices/paired") throw new Error("the tab is not in the address: " + globalThis.history.url);
const table = walk(root).find((e) => e.tagName === "table" && (e.className || "").includes("list-table"));
if (!table) throw new Error("the paired devices are not a list table");
if (!(table.className || "").includes("bare")) throw new Error("the paired table wears a second frame inside its card");
if (!text(table).includes("Pixel")) throw new Error("the paired device is not listed");
if (!walk(root).some((e) => e.tagName === "button" && e.textContent === "Remove")) throw new Error("no Remove button");
// The tab already names the list: no card heading repeats it.
if (walk(root).some((e) => e.tagName === "h3" && (e.className || "").includes("card-title") && text(e) === "Paired devices")) {
  throw new Error("the card heading repeats the tab name");
}
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// TestDevicesPageDeepLink checks the tab rides in the address: a deep link
// to #/devices/paired opens the paired tab without a click, and a tab the
// page does not know falls back to Remote access.
func TestDevicesPageDeepLink(t *testing.T) {
	runViewTest(t, `
const { devicesView } = await import(new URL("__DEVICES_JS__"));
const api = async (method, path) => {
  if (path === "/api/remote") {
    return { listen: "192.168.1.10:7443", hosts: [], running: true, ownCA: false, localIP: "192.168.1.10" };
  }
  if (path === "/api/devices") {
    return { devices: [{ name: "Pixel", created: "2026-12-02T10:00:00Z" }] };
  }
  if (path === "/api/service") return { supported: true, installed: false };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
const ui = {
  h, api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: () => {},
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const hasTable = () => walk(root).some((e) => e.tagName === "table" && (e.className || "").includes("list-table"));
// A deep link to the paired tab opens it without a click.
await devicesView(ui, "paired");
await new Promise((r) => setTimeout(r, 0));
await new Promise((r) => setTimeout(r, 0));
if (!hasTable()) throw new Error("the deep link did not open the paired tab");
if (!root.textContent.includes("Pixel")) throw new Error("the paired device is not listed");
// A tab the page does not know falls back to Remote access: the form, no list.
await devicesView(ui, "nonsense");
await new Promise((r) => setTimeout(r, 0));
if (hasTable()) throw new Error("an unknown tab did not fall back to Remote access");
if (!root.textContent.includes("Other names")) throw new Error("the fallback is not Remote access");
// The bogus address is rewritten to the tab that actually opened, so the
// address never lies about the tab it shows.
if (globalThis.history.url !== "#/devices/remote") throw new Error("the bogus address was not rewritten: " + globalThis.history.url);
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// TestDevicesRemoteForm pins the reworked remote form: the Host picker
// defaults to this Mac's own address and offers 0.0.0.0, the port is its
// own field wearing 7443, the chips ARE the name list (the field starts
// empty and a comma commits a name into a chip), the two rows are laid out
// as Host|Port|Names then cert|key, the on/off switch shows the running
// state, turning it off KEEPS the address (off flag, listener stops) so a
// later on comes up on the same host and port, and the button beside the
// switch says "Save and restart" while the listener runs.
func TestDevicesRemoteForm(t *testing.T) {
	runViewTest(t, `
const { devicesView } = await import(new URL("__DEVICES_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) { for (const c of n.childNodes || []) { if (c.tagName === tag) out.push(c); if (c.childNodes) w(c); } })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
let st = { listen: "192.168.1.10:7443", hosts: ["hcc.test", "nas.lan"], running: true, ownCA: true,
  fingerprint: "AA:BB", localIP: "192.168.1.10", effectiveHosts: ["192.168.1.10", "hcc.test", "nas.lan", "mac.local"] };
const puts = [];
const said = [];
const api = async (method, path, body) => {
  if (method === "GET" && path === "/api/remote") return st;
  if (method === "PUT" && path === "/api/remote") {
    puts.push(JSON.parse(JSON.stringify(body)));
    st = { ...st, listen: body.listen, hosts: body.hosts, running: body.listen !== "" && !body.off };
    return st;
  }
  if (path === "/api/devices") return { devices: [] };
  if (path === "/api/service") return { supported: true, installed: false };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
const ui = {
  h, api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: (m) => said.push(m),
};
await devicesView(ui);
await settle();

const qSel = () => byTag(root, "select").find((s) => s.getAttribute("aria-label") === "Host");
const qPort = () => byTag(root, "input").find((i) => i.getAttribute("aria-label") === "Port");
const qNames = () => byTag(root, "input").find((i) => i.getAttribute("aria-label") === "Other names");
const qChips = () => byTag(root, "div").find((d) => cls(d).includes("name-chips"));
const qBox = () => byTag(root, "input").find((i) => cls(i).includes("switch") && i.getAttribute("aria-label") === "Remote access");
const qPrimary = () => byTag(root, "button").find((b) => cls(b).includes("primary"));
const chipCount = () => byTag(root, "span").filter((s) => cls(s) === "name-chip").length;

// The Host picker defaults to this Mac's own address and offers every address.
if (qSel().value !== "192.168.1.10") throw new Error("the Host picker wears " + qSel().value + ", not this Mac's address");
if (!byTag(qSel(), "option").map((o) => o.getAttribute("value")).includes("0.0.0.0")) throw new Error("the Host picker has no 0.0.0.0");

// The port is its own field, wearing the saved port.
if (qPort().value !== "7443") throw new Error("the Port wears " + qPort().value + ", not 7443");

// The chips are the list: the field starts empty and the saved names are chips.
if (qNames().value !== "") throw new Error("the names field should start empty, the chips are the list: " + qNames().value);
if (!qChips().textContent.includes("hcc.test") || !qChips().textContent.includes("nas.lan")) {
  throw new Error("the chips do not wear the saved names: " + qChips().textContent);
}

// The two rows: Host | Port | Names, then cert | key.
if (!byTag(root, "div").some((d) => cls(d).includes("remote-row") && cls(d).includes("r3"))) throw new Error("there is no three-field row");
if (!byTag(root, "div").some((d) => cls(d).includes("remote-row") && cls(d).includes("r2"))) throw new Error("there is no two-field row");

// The switch shows the running state, and the button says what it does while on.
if (!qBox().checked) throw new Error("the switch is off while the listener runs");
if (qPrimary().textContent.trim() !== "Save and restart") throw new Error("the button while on does not say it restarts: " + qPrimary().textContent);

// A comma commits a typed name into a chip and empties the field.
qNames().value = "qa-one.example,";
qNames().fire("input");
await settle();
if (!qChips().textContent.includes("qa-one.example")) throw new Error("the comma did not make a chip: " + qChips().textContent);
if (qNames().value !== "") throw new Error("the field did not clear after the comma: " + qNames().value);

// Turning the switch off KEEPS the address and stops the listener.
let box = qBox();
box.checked = false;
box.fire("change");
await settle();
if (puts.length !== 1) throw new Error("the switch did not PUT once: " + puts.length);
if (puts[0].listen !== "192.168.1.10:7443") throw new Error("turning off forgot the address: " + puts[0].listen);
if (puts[0].off !== true) throw new Error("turning off did not set the off flag");
if (!said.some((m) => m.includes("off"))) throw new Error("nothing said the listener went off: " + JSON.stringify(said));
if (qBox().checked) throw new Error("the switch stayed on after turning off");
if (qPrimary().textContent.trim() !== "Save") throw new Error("the button while off should just say Save: " + qPrimary().textContent);

// On with port 7444 binds 7444; off keeps 7444; on again binds 7444.
qPort().value = "7444";
box = qBox();
box.checked = true;
box.fire("change");
await settle();
if (puts[1].listen !== "192.168.1.10:7444") throw new Error("on did not bind 7444: " + puts[1].listen);
if (puts[1].off !== false) throw new Error("on did not clear the off flag");
box = qBox();
box.checked = false;
box.fire("change");
await settle();
if (puts[2].listen !== "192.168.1.10:7444") throw new Error("off forgot 7444: " + puts[2].listen);
if (puts[2].off !== true) throw new Error("the second off did not set the off flag");
box = qBox();
box.checked = true;
box.fire("change");
await settle();
if (puts[3].listen !== "192.168.1.10:7444") throw new Error("on after off did not bind 7444: " + puts[3].listen);

// A chip's remove takes one chip away.
const before = chipCount();
const x = byTag(root, "button").find((b) => cls(b).includes("name-chip-x"));
if (!x) throw new Error("a chip has no remove");
x.click();
await settle();
if (chipCount() !== before - 1) throw new Error("the chip's remove did not remove a chip: " + before + " -> " + chipCount());
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// TestSigninSettingsOnTheNewShell checks Settings > Password & sessions on
// the column: the head, the name card, the password card, the sessions list
// with its marked browser, the pointer to the Devices page, and the one act
// that ends every browser at once.
func TestSigninSettingsOnTheNewShell(t *testing.T) {
	runViewTest(t, `
const { signinSettingsView } = await import(new URL("__SIGNIN_JS__"));
const api = async (method, path) => {
  if (path === "/api/signin/state") return { passwordSet: true };
  if (path === "/api/session") return { viaLink: false };
  if (path === "/api/sessions") return { current: "s2", sessions: [
    { id: "s1", browser: "Chrome on macOS", listener: "local", createdAt: "2026-12-01T10:00:00Z", lastSeen: "2026-12-05T09:00:00Z" },
    { id: "s2", browser: "Safari on this Mac", listener: "local", createdAt: "2026-12-04T08:00:00Z", lastSeen: "2026-12-05T09:10:00Z" },
  ] };
  if (path === "/api/devices") return { devices: [{ name: "Pixel" }] };
  if (path === "/api/account") return { name: "HW" };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("body");
let said = "";
const ui = {
  h, api,
  set: (el, ...kids) => el.replaceChildren(...kids),
  show: (...kids) => root.replaceChildren(...kids),
  fail: (e) => { throw e; },
  say: (m) => { said = m; },
  onSignedOut: () => { said = "signed out"; },
};
await signinSettingsView(ui);
await new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => el.textContent || "";
const section = walk(root).find((e) => e.tagName === "section");
if (!section || !(section.className || "").includes("signin-root")) throw new Error("the page does not wear the column: " + (section && section.className));
const h1 = walk(root).find((e) => e.tagName === "h1");
if (!h1 || h1.textContent !== "Password & sessions") throw new Error("the head is not titled");
for (const t of ["Your name", "Change password", "Signed in now", "Paired devices", "Sign out everywhere"]) {
  if (!text(root).includes(t)) throw new Error("the card is missing: " + t);
}
const name = walk(root).find((e) => e.tagName === "input" && e.attrs && e.attrs.type === "text");
if (!name || name.value !== "HW") throw new Error("the name box does not wear the saved name");
const marked = walk(root).filter((e) => e.tagName === "tr" && text(e).includes("This browser"));
if (marked.length !== 1) throw new Error("exactly one browser is marked as this one");
if (!walk(root).some((e) => e.tagName === "button" && e.textContent === "Sign out all others")) throw new Error("no way to end the others at once");
if (!walk(root).some((e) => e.tagName === "button" && e.textContent === "Sign out")) throw new Error("no way to end one browser");
if (!walk(root).some((e) => e.tagName === "button" && e.textContent === "Change password")) throw new Error("no password form");
const link = walk(root).find((e) => e.tagName === "a" && (e.getAttribute("href") || "").includes("/devices"));
if (!link) throw new Error("no way to the Devices page");
if (!text(root).includes("Pixel")) throw new Error("the paired device is not named");
console.log("OK");
`, map[string]string{"SIGNIN_JS": "signin.js"})
}

// On a phone the agent page: no Edit link, a Details button that opens the
// panel as a bottom sheet, and a run-now that names the saved harness
// instead of carrying YAML.
func TestAgentPagePhone(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
// The ask dialog answers with its first button; the live-run dialog
// answers with "Start another anyway", because this test's agent has a run
// going and the run it expects is the one started anyway.
globalThis.onShowModal = (d) => {
  if (d.id !== "ask") return;
  const btns = d.childNodes[d.childNodes.length - 1].childNodes;
  const start = [...btns].find((b) => b.textContent === "Start another anyway");
  (start || btns[0]).click();
};
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: ["It may reach nothing."], trigger: "" };
const current = { id: "job-1", harness: "my agent", runner: "r", state: "waiting", session: true,
  created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z", lastEvent: "2026-12-02T00:05:00Z" };
const posted = [];
const api = async (method, path, body) => {
  posted.push(method + " " + path + (body ? " " + JSON.stringify(body) : ""));
  // The remote face answers the stored harness with the check only: no
  // YAML travels to a phone, and starting by name must still work.
  if (path.startsWith("/api/harnesses/")) return { check: CHECK };
  if (path === "/api/jobs") return { jobs: [current], errors: {} };
  if (path === "/api/approvals") return { approvals: [ASK] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path.endsWith("/console")) return { text: "" };
  if (path.endsWith("/session")) return { events: [] };
  if (path.endsWith("/jobs/job-1")) return current;
  return {};
};
const ASK = { id: "ap1", jobId: "job-1", runner: "r", harness: "my agent", actions: ["http.post"],
  method: "POST", host: "api.github.com", path: "/x", details: [], expires: "2026-12-02T01:00:00Z" };
const deps = {
  h, api, fail: () => {}, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtBytes: (n) => n + " B",
  fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: true,
  confirmRun: async () => true,
};
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
await view.load();
const el = (pred) => walk(root).find(pred);
if (el((c) => c.tagName === "a" && c.textContent === "Edit")) throw new Error("a phone offers to edit a harness");
const details = el((c) => c.tagName === "button" && c.textContent === "Session details");
if (!details) throw new Error("no Session details button on the phone agent page");
details.click();
const panel = walk(root).find((c) => (c.className || "").toString().split(" ").includes("agent-panel"));
if (!panel || !(panel.className || "").toString().split(" ").includes("sheet-open")) throw new Error("Details did not open the sheet");
if (details.textContent !== "Close session details") throw new Error("the button did not follow the sheet");
details.click();
if ((panel.className || "").toString().split(" ").includes("sheet-open")) throw new Error("the sheet did not close");
// The conversation is the page: it comes first, and the pending approval
// reads as the last thing in the column, not as a header over it.
const col = el((c) => (c.className || "").toString().split(" ").includes("agent-col"));
const cls = (c) => (c.className || "").toString();
const midIdx = col.childNodes.findIndex((c) => cls(c).includes("agent-tabpanel"));
const askIdx = col.childNodes.findIndex((c) => cls(c).includes("agent-asks"));
if (!(midIdx >= 0 && askIdx > midIdx)) throw new Error("the phone put the approval above the conversation");
// The reply row replies; it does not end sessions.
const sendRow = el((c) => cls(c).includes("session-send-actions"));
if (!sendRow) throw new Error("no reply row");
if (walk(sendRow).some((c) => c.tagName === "button" && c.textContent === "End session")) {
  throw new Error("End session sits in the phone reply row");
}
// The dots menu in the header carries it instead, and it works.
const menu = el((c) => c.tagName === "button" && String(c.getAttribute("aria-label") || "").startsWith("More for"));
if (!menu) throw new Error("the phone header has no dots menu");
menu.click();
// The menu's list lives on the body, over the row, not inside the header.
const end = walk(document.body).find((c) => c.tagName === "button" && c.textContent === "End session");
if (!end) throw new Error("no End session in the phone dots menu");
end.click();
await new Promise((r) => setTimeout(r, 0));
if (!posted.includes("POST /api/runners/r/jobs/job-1/end")) throw new Error("End session posted nothing");
const run = el((c) => c.tagName === "button" && c.textContent === "Run now");
if (!run) throw new Error("no Run now on the phone agent page");
run.click();
await new Promise((r) => setTimeout(r, 0));
const start = posted.find((p) => p.startsWith("POST /api/runs"));
if (!start) throw new Error("run-now posted nothing");
if (start.includes("yaml")) throw new Error("the phone sent YAML: " + start);
if (!start.includes('"name":"my agent"') || !start.includes('"confirmed":true')) throw new Error("run-now body wrong: " + start);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestAgentAnswerDropsStderr checks the answer the agent page shows holds
// only the agent's stdout: init streams the agent's stderr between the
// result markers prefixed HCC-STDERR, and agentAnswer drops those lines
// like every other HCC- marker line (the technical log keeps them).
func TestAgentAnswerDropsStderr(t *testing.T) {
	runViewTest(t, `
const { agentAnswer } = await import(new URL("__AGENT_JS__"));
const text = [
  "HCC-GUEST-UP kernel=6.x",
  "HCC-RESULT-BEGIN",
  "the answer line",
  "HCC-STDERR warning: unrecognized model",
  "another answer line",
  "Claude Code doesn't recognize the model \"probe\" - assuming a context window of 200k tokens [claude-code:unrecognized_model] {\"model\":\"probe\"}",
  "Claude Code doesn't recognize the model \"qwen-local\", so it assumes a context window of 200k tokens. Update Claude Code, or see https://code.claude.com/docs/en/model-config",
  "HCC-STDERR Claude Code doesn't recognize the model \"qwen-local\", so it assumes a context window of 200k tokens. Update Claude Code, or see https://code.claude.com/docs/en/model-config",
  "I don't recognize the model you named.",
  "HCC-STDERR Error: boom",
  "HCC-RESULT-END exit=0",
  "HCC-SHUTDOWN",
].join("\n");
const got = agentAnswer(text);
// The model notices are dropped in every shape they arrive in - tagged,
// bare on stdout, and prefixed HCC-STDERR - but the agent's own sentence
// about a model is its words and stays.
if (got !== "the answer line\nanother answer line\nI don't recognize the model you named.") {
  throw new Error("agentAnswer = " + JSON.stringify(got) + ", want the stdout lines and the agent's own sentence, without the model notices");
}
// An empty answer (the agent printed nothing but stderr) is empty, not the
// stderr: the page says "The agent printed nothing." instead.
const only = agentAnswer("HCC-RESULT-BEGIN\nHCC-STDERR Error: boom\nHCC-RESULT-END exit=1\n");
if (only !== "") throw new Error("agentAnswer = " + JSON.stringify(only) + ", want empty");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestTriggerWords checks the button a harness with a trigger wears on its
// page: the words say what starting it does, the tooltip carries the loop's
// own limit, and a loop that has finished its runs offers to run again.
func TestTriggerWords(t *testing.T) {
	runViewTest(t, `
const { triggerWords } = await import(new URL("__AGENT_JS__"));
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
const loop = triggerWords("loop", [{ maxRuns: 5, state: "active" }]);
eq(loop.label, "Start loop…", "a loop that has not finished");
eq(loop.title, "Runs up to 5 times on its own. You confirm that first.", "the loop's limit");
eq(triggerWords("loop", [{ maxRuns: 5, state: "finished" }]).label, "Run the loop again…", "a finished loop");
eq(triggerWords("loop", []).title, "Runs several times on its own. You confirm that first.", "a loop with no known limit");
eq(triggerWords("loop", []).label, "Start loop…", "a loop with no known limit still starts");
const sched = triggerWords("schedule", []);
eq(sched.label, "Start schedule…", "a schedule");
eq(sched.title, "This agent runs again and again on its own. Its page asks you to confirm that.", "the schedule's tooltip");
// A cron schedule is not a loop, even when a finished one sits beside it.
eq(triggerWords("loop", [{ cron: "0 7 * * *", state: "finished" }]).label, "Start loop…", "a cron schedule is not the loop");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestSchedulesPageLists drives the Schedules page on the new shell: the
// stats strip, the unreachable-runner notice, the rows (the state pill with
// its sentence and the runner's message under it, the will-fail warning a
// finished schedule does not wear, the cron and the loop, the runs count,
// the two times, the job link), the row menu's Pause/Resume/Delete with
// Delete's question, the
// State filter, the search, the Runs sort by count, the lead button and the
// 5s cycle - and the no-schedules page.
func TestSchedulesPageLists(t *testing.T) {
	runViewTest(t, schedulesBody, map[string]string{"SCHEDULES_JS": "schedules.js"})
}

// schedulesBody drives the page above end to end against a mocked API.
const schedulesBody = `
const { schedulesView } = await import(new URL("__SCHEDULES_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

globalThis.location = { hash: "" };

// ask's dialog is kept, not answered on show: the test presses its buttons,
// as a person would.
const dialogs = [];
globalThis.onShowModal = (d) => { dialogs.push(d); };

// The notices the page says after its actions.
const notices = [];

// Five schedules: an active one that will fail at a switched-off connection,
// a paused one with a message, an active loop that never ran, a finished one
// that keeps its warning quiet, and an old paused one (a job, no time).
let SCHEDULES = [
  { id: "sch-1", runner: "hcc-dev", harness: "nightly report", state: "active",
    cron: "0 7 * * *", runs: 12, nextRun: "2026-12-03T07:00:00Z",
    lastJob: "job-12", lastRunAt: "2026-12-02T07:00:00Z", lastJobState: "succeeded",
    offConnection: "ollama", offWhy: "nightly report uses the connection ollama, which is switched off." },
  { id: "sch-2", runner: "mac-mini", harness: "issue triage", state: "paused",
    cron: "*/30 * * * *", runs: 3, message: "paused" },
  { id: "sch-3", runner: "build-01", harness: "flake hunter", state: "active",
    maxRuns: 5, interval: 1800000000000, runs: 0, created: "2026-12-01T09:00:00Z" },
  { id: "sch-4", runner: "hcc-dev", harness: "old cleanup", state: "finished",
    cron: "0 1 * * *", runs: 9, lastJob: "job-9", lastRunAt: "2026-11-30T01:00:00Z",
    offConnection: "gone", offWhy: "old cleanup uses the connection gone, which is switched off.",
    message: "stopped: run 9 ended succeeded" },
  { id: "sch-5", runner: "shelf-03", harness: "weekly digest", state: "paused",
    maxRuns: 1, runs: 1, lastJob: "job-5" },
];
let ERRORS = { "cache-02": "dial: connection refused" };
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (method === "GET" && path === "/api/schedules") {
    return { schedules: SCHEDULES.map((s) => ({ ...s })), errors: ERRORS };
  }
  if (method === "POST" && /^\/api\/runners\/[^/]+\/schedules\/sch-\d\/(pause|resume)$/.test(path)) return {};
  if (method === "DELETE" && /^\/api\/runners\/[^/]+\/schedules\/sch-\d$/.test(path)) return {};
  throw new Error("unexpected call " + method + " " + path);
};
// The refresh the page hands to every(): kept so the test can run one cycle.
const cycles = [];
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  say: (msg) => { notices.push(msg); },
  every: (ms, fn) => { cycles.push(fn); },
  fmtWhen: (s) => (s ? "T[" + s + "]" : "–"),
  fmtWhenSecs: (s) => (s ? "S[" + s + "]" : "–"),
  listTime: (s) => (s ? "REL[" + s + "]" : "–"),
  listTimeTip: (s) => (s ? "tip[" + s + "]" : ""),
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

await schedulesView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
if (!cls(root).includes("schedules-root")) throw new Error("the page does not wear the column: " + cls(root));

// The head says what schedules are.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Schedules") throw new Error("the head is not titled");
if (!hasText(head, "start on their own")) throw new Error("the lead does not say what a schedule does");
if (!hasText(head, "Times are shown in your time")) throw new Error("the lead does not say whose time the page wears");

// The strip of numbers: five schedules, one that will fail, and the next
// run named.
const stats = root.childNodes[1];
const statVals = byTag(stats, "b").map((b) => b.textContent);
if (statVals[0] !== "5" || statVals[1] !== "1" || statVals[2] !== "T[2026-12-03T07:00:00Z]") {
  throw new Error("the stats read " + statVals.join("/"));
}
if (!byTag(stats, "b").some((b) => cls(b) === "warn" && b.textContent === "1")) {
  throw new Error("the will-fail count does not wear its warning");
}
if (!hasText(stats, "2 active")) throw new Error("the stats do not say how many are active");
if (!hasText(stats, "Cannot run")) throw new Error("the stats do not name what cannot run");
if (!hasText(stats, "model connection switched off")) throw new Error("the stats do not explain the warning");
if (!hasText(stats, "on nightly report")) throw new Error("the next run is not named");

// The notice, the (hidden) empty slot and the table are blocks of the
// page's own column, so the section's gap is the air between them.
const notice = root.childNodes[2];
if (notice.hidden) throw new Error("the unreachable runner is not said");
if (!hasText(notice, "Runner cache-02 is unreachable: dial: connection refused")) {
  throw new Error("the notice does not name the runner: " + notice.textContent);
}
const table = root.childNodes[4];
if (!table) throw new Error("the table is missing");
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("row"));
let kept = rows();
if (kept.length !== 5) throw new Error("there are " + kept.length + " rows, not 5");
// The will-fail row first; the rest have no next run, so by name.
const order = ["nightly report", "flake hunter", "issue triage", "old cleanup", "weekly digest"];
order.forEach((name, i) => {
  if (!hasText(kept[i], name)) throw new Error("row " + i + " is not " + name + ": " + kept[i].textContent);
});

// The will-fail row: the state pill with its sentence, the warning pill
// with the reason, the agent link, the cron, the runs, both times, the job
// link, and the empty detail as a dash.
const r1 = kept[0];
const statePill = byTag(r1, "span").find((s) => cls(s) === "pill ok");
if (!statePill || !hasText(statePill, "active")) throw new Error("the state pill is missing");
if (!String(statePill.getAttribute("title") || "").includes("on its own")) {
  throw new Error("the state pill does not explain itself: " + statePill.getAttribute("title"));
}
const warn = byTag(r1, "span").find((s) => cls(s) === "pill bad");
if (!warn || warn.textContent !== "cannot run: connection off") throw new Error("the cannot-run warning is missing or misworded");
if (warn.getAttribute("title") !== "nightly report uses the connection ollama, which is switched off.") {
  throw new Error("the warning does not carry the reason");
}
if (byTag(r1, "a")[0].getAttribute("href") !== "#/agent/nightly%20report") throw new Error("the agent does not link");
// The cron is said in the reader's words, with the machine's own line in
// the tooltip; the column header no longer claims UTC.
const cronCell = byTag(r1, "span").find((s) => (s.getAttribute("title") || "").includes("0 7 * * *"));
if (!cronCell) throw new Error("the cron line is not in the cell's tooltip");
if (!hasText(cronCell, "every day at")) throw new Error("the cron is not said in words: " + cronCell.textContent);
if (hasText(table, "When (UTC)")) throw new Error("the column still claims UTC");
if (!hasText(table, "Repeats")) throw new Error("the Repeats column is missing");
if (!hasText(r1, "12 runs")) throw new Error("the runs count is missing");
// The last run is the run itself: the state's dot and word, its age, the
// exact moment in the tooltip, and the whole thing linked while the
// runner keeps the job.
const jobLink = byTag(r1, "a").find((a) => (a.getAttribute("href") || "") === "#/job/hcc-dev/job-12");
if (!jobLink) throw new Error("the last run is not linked to its job");
if (!hasText(jobLink, "finished")) throw new Error("the last run does not wear its state: " + jobLink.textContent);
if (!hasText(jobLink, "REL[2026-12-02T07:00:00Z]")) throw new Error("the last run does not wear its age: " + jobLink.textContent);
if (!String(jobLink.getAttribute("title") || "").includes("S[2026-12-02T07:00:00Z]")) {
  throw new Error("the last run does not carry the exact moment: " + jobLink.getAttribute("title"));
}
if (!cls(jobLink).includes("link-button")) throw new Error("the job link is not a quiet link");
if (byTag(r1, "div").some((d) => cls(d) === "sched-msg")) {
  throw new Error("a schedule with no message wears one");
}

// A finished schedule keeps its warning quiet, and says why it stopped
// under its state in the short form, with the full sentence in the
// pill's tooltip.
const r4 = kept[3];
if (byTag(r4, "span").some((s) => cls(s) === "pill bad")) throw new Error("a finished schedule still warns");
const short = byTag(r4, "span").find((s) => cls(s) === "sched-msg-text");
if (!short || short.textContent !== "after run 9") {
  throw new Error("the finished schedule's short form is wrong: " + (short ? short.textContent : "none"));
}
if (hasText(r4, "stopped: run 9 ended succeeded")) {
  throw new Error("the full sentence is in the cell, not the tooltip");
}
const pill4 = byTag(r4, "span").find((s) => cls(s) === "pill mute");
if (!String(pill4.getAttribute("title") || "").includes("stopped: run 9 ended succeeded")) {
  throw new Error("the pill's tooltip does not carry the full sentence");
}
// A message that repeats the pill's word is the pill said twice: the
// paused schedule whose message is "paused" wears the pill alone.
if (byTag(kept[2], "div").some((d) => cls(d) === "sched-msg")) {
  throw new Error("a message that repeats the pill's word is said twice");
}

// The loop row: the loop in words with its pace, its share of its runs,
// and no run yet.
const r3 = kept[1];
if (!hasText(r3, "up to 5 runs, every 30 min")) {
  throw new Error("the loop is wrong: " + r3.textContent);
}
if (!hasText(r3, "0 of 5")) throw new Error("the loop that never ran does not say so");
if (!hasText(r3, "since ")) throw new Error("the loop does not say since when it runs");

// The old schedule (a job, no time): the link in words, its share of its
// runs, a dash next.
const r5 = kept[4];
if (!hasText(r5, "up to 1 run, one after another")) throw new Error("a single-run loop is not singular: " + r5.textContent);
const tds = byTag(r5, "td");
if (tds[4].textContent !== "1 of 1") throw new Error("the old schedule's runs read: " + tds[4].textContent);
if (tds[5].textContent.trim() !== "—") throw new Error("the old schedule's next run is not a dash");
if (tds[6].textContent.trim() !== "view the run") throw new Error("the old schedule's last run is not the link alone");
if (byTag(tds[6], "a")[0].getAttribute("href") !== "#/job/shelf-03/job-5") throw new Error("the old schedule's job link is wrong");

// The row menus: the active rows offer Pause, the paused ones Resume, and
// every row offers Delete.
const menus = () => byTag(table, "button").filter((b) => cls(b) === "row-menu");
if (menus().length !== 5) throw new Error("there are " + menus().length + " row menus, not 5");
const openPop = (i) => {
  menus()[i].click();
  return document.body.querySelectorAll(".row-pop-layer")[0];
};
let pop = openPop(0);
if (byTag(pop, "button").map((b) => b.textContent).join("|") !== "Pause|Open last run|Delete") {
  throw new Error("the active row's menu is wrong");
}
byTag(pop, "button").find((b) => b.textContent === "Pause").click();
await settle();
if (!calls.includes("POST /api/runners/hcc-dev/schedules/sch-1/pause")) {
  throw new Error("Pause did not act: " + calls.join(";"));
}
if (!notices.includes("Paused nightly report.")) {
  throw new Error("Pause did not say so: " + notices.join(";"));
}
pop = openPop(2);
if (byTag(pop, "button").map((b) => b.textContent).join("|") !== "Resume|Delete") {
  throw new Error("the paused row's menu is wrong");
}
byTag(pop, "button").find((b) => b.textContent === "Resume").click();
await settle();
if (!calls.includes("POST /api/runners/mac-mini/schedules/sch-2/resume")) {
  throw new Error("Resume did not act: " + calls.join(";"));
}

// The menu's way to the last run, only while the runner keeps it: the
// paused loop whose run is kept offers it, and pressing it goes to the
// run. The paused schedule whose run never happened (issue triage) does
// not offer it.
pop = openPop(4);
if (byTag(pop, "button").map((b) => b.textContent).join("|") !== "Resume|Open last run|Delete") {
  throw new Error("the paused row's menu is wrong: " + byTag(pop, "button").map((b) => b.textContent).join("|"));
}
byTag(pop, "button").find((b) => b.textContent === "Open last run").click();
await settle();
if (globalThis.location.hash !== "#/job/shelf-03/job-5") {
  throw new Error("Open last run went to " + globalThis.location.hash);
}
pop = openPop(2);
if (byTag(pop, "button").some((b) => b.textContent === "Open last run")) {
  throw new Error("a schedule that never ran offers a last run");
}
globalThis.location.hash = "";

// A click on the row itself opens the agent's Runs tab; a click on the
// row's own link is the link's, not the row's.
rows()[1].click();
if (globalThis.location.hash !== "#/agent/flake%20hunter/runs") throw new Error("the row click went to " + globalThis.location.hash);
byTag(rows()[1], "a")[0].click();
if (globalThis.location.hash !== "#/agent/flake%20hunter/runs") throw new Error("the row's own link navigated the row too");
globalThis.location.hash = "";

// Delete asks first: Cancel sends nothing, Yes deletes.
dialogs.length = 0;
calls.length = 0;
pop = openPop(0);
byTag(pop, "button").find((b) => b.textContent === "Delete").click();
await settle();
if (dialogs.length !== 1) throw new Error("Delete did not ask");
const dlg = dialogs[0];
if (!hasText(dlg, "Delete this schedule?")) throw new Error("the question is missing");
if (!hasText(dlg, "Its past jobs are kept")) throw new Error("the question does not say what is kept");
let btns = dlg.childNodes[1].childNodes;
btns[1].click();
await settle();
if (calls.some((c) => c.startsWith("DELETE"))) throw new Error("Cancel still deleted");
pop = openPop(0);
byTag(pop, "button").find((b) => b.textContent === "Delete").click();
await settle();
btns = dialogs[dialogs.length - 1].childNodes[1].childNodes;
btns[0].click();
await settle();
if (!calls.includes("DELETE /api/runners/hcc-dev/schedules/sch-1")) {
  throw new Error("Yes did not delete: " + calls.join(";"));
}
if (!notices.includes("Deleted nightly report.")) {
  throw new Error("Delete did not say so: " + notices.join(";"));
}

// The State filter: paused keeps the two paused schedules.
const chip = () => byTag(table, "button").find((b) => b.getAttribute("aria-label") === "State:");
const option = (label) => byTag(table, "button").find((b) => b.textContent === label);
chip().click();
option("paused").click();
kept = rows();
if (kept.length !== 2 || !hasText(kept[0], "issue triage") || !hasText(kept[1], "weekly digest")) {
  throw new Error("the paused filter kept " + kept.length);
}
chip().click();
option("all").click();
kept = rows();
if (kept.length !== 5) throw new Error("the filter did not come back");

// The search finds a schedule by name.
const search = byTag(table, "input").find((i) => i.getAttribute("placeholder") === "Search schedules…");
search.value = "digest";
search.fire("input");
kept = rows();
if (kept.length !== 1 || !hasText(kept[0], "weekly digest")) throw new Error("the search found " + kept.length);
search.value = "";
search.fire("input");

// The Runs header sorts by the count, not by the words.
byTag(table, "button").find((b) => b.getAttribute("title") === "Sort by Runs").click();
kept = rows();
if (!hasText(kept[0], "flake hunter")) throw new Error("the runs sort does not start at zero");
if (!hasText(kept[4], "nightly report")) throw new Error("the runs sort does not end at twelve");

// The lead button lands on the agents.
const lead = byTag(table, "button").find((b) => b.textContent === "Choose an agent to schedule");
if (!lead) throw new Error("there is no lead button");
lead.click();
if (globalThis.location.hash !== "#/agents") throw new Error("the lead button did not deep-link");

// The 5s refresh asks the list and nothing else.
calls.length = 0;
if (cycles.length !== 1) throw new Error("the page did not start its refresh");
await cycles[0]();
await settle();
if (calls.join(";") !== "GET /api/schedules") throw new Error("the cycle asked " + calls.join(";"));

// No schedules at all: the page says so instead of showing an empty table.
SCHEDULES = [];
ERRORS = {};
globalThis.__page = null;
await schedulesView(ui);
await settle();
const root2 = globalThis.__page;
if (!root2 || !hasText(root2, "No schedules yet")) throw new Error("the empty page does not say there are no schedules");
if (!hasText(root2, "when you start it")) throw new Error("the empty page does not say how a schedule comes to be");
if (!root2.childNodes[4].hidden) throw new Error("the empty page still shows its table");
if (!root2.childNodes[2].hidden) throw new Error("the empty page still shows a notice");
console.log("OK");
`

// TestSchedulesLastRunFateAndCronWords drives the Schedules page's Last run
// column across the three fates the runner's list can report (the run is
// kept, the run is gone, there was no run), the Repeats column's fallback
// for a cron line too fine for plain words, the menus' way to a kept run,
// and the formatting helpers the page borrows (relAgo, shortDay, cronWords)
// against pinned moments.
func TestSchedulesLastRunFateAndCronWords(t *testing.T) {
	runViewTest(t, schedulesFateBody, map[string]string{
		"SCHEDULES_JS": "schedules.js", "FORMAT_JS": "format.js",
	})
}

// schedulesFateBody drives the page above end to end against a mocked API.
const schedulesFateBody = `
// UTC for the whole body: the cron words are the reader's clock, and the
// reader's clock here is whatever zone the test machine wears - pinned,
// so the assertions below are the same on every machine.
process.env.TZ = "UTC";
const { schedulesView } = await import(new URL("__SCHEDULES_JS__"));
const { relAgo, shortDay, cronWords } = await import(new URL("__FORMAT_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

globalThis.location = { hash: "" };
const notices = [];
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

// Four schedules, one per face the Last run column can wear, plus a cron
// line too fine for plain words.
let SCHEDULES = [
  { id: "s-kept", runner: "r1", harness: "kept one", state: "active",
    cron: "0 6 * * *", runs: 2, lastJob: "j-kept",
    lastRunAt: "2026-12-19T08:00:00Z", lastJobState: "failed" },
  { id: "s-gone", runner: "r1", harness: "gone one", state: "finished",
    cron: "0 6 * * *", runs: 9, lastJob: "j-gone",
    lastRunAt: "2026-12-18T06:00:00Z", lastJobGone: true },
  { id: "s-none", runner: "r2", harness: "never ran", state: "paused",
    maxRuns: 3, runs: 0 },
  { id: "s-fine", runner: "r2", harness: "fine grain", state: "active",
    cron: "0-5 7 * * *", runs: 0 },
];
const api = async (method, path) => {
  if (method === "GET" && path === "/api/schedules") {
    return { schedules: SCHEDULES.map((s) => ({ ...s })), errors: {} };
  }
  throw new Error("unexpected call " + method + " " + path);
};
const cycles = [];
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  say: (msg) => { notices.push(msg); },
  every: (ms, fn) => { cycles.push(fn); },
  fmtWhen: (s) => (s ? "T[" + s + "]" : "–"),
  fmtWhenSecs: (s) => (s ? "S[" + s + "]" : "–"),
  listTime: (s) => (s ? "REL[" + s + "]" : "–"),
  listTimeTip: (s) => (s ? "tip[" + s + "]" : ""),
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

await schedulesView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
const rows = () => byTag(root, "tr").filter((t) => cls(t).includes("row"));
const kept = rows();
if (kept.length !== 4) throw new Error("there are " + kept.length + " rows, not 4");
// No row will fail, so the order is the name's: fine grain, gone one,
// kept one, never ran.
const cellOf = (name) => {
  const row = kept.find((r) => r.textContent.includes(name));
  if (!row) throw new Error("no row for " + name);
  return byTag(row, "td")[6];
};

// The kept run: the run itself, linked while the runner keeps it.
const link = byTag(cellOf("kept one"), "a")[0];
if (!link || (link.getAttribute("href") || "") !== "#/job/r1/j-kept") throw new Error("the kept run is not linked");
if (!hasText(link, "failed")) throw new Error("the kept run does not wear its state: " + link.textContent);
if (!hasText(link, "REL[2026-12-19T08:00:00Z]")) throw new Error("the kept run does not wear its age: " + link.textContent);
if (!String(link.getAttribute("title") || "").includes("S[2026-12-19T08:00:00Z]")) {
  throw new Error("the kept run does not carry the exact moment: " + link.getAttribute("title"));
}

// The gone run: muted words, and nothing to press.
const c2 = cellOf("gone one");
if (byTag(c2, "a").length) throw new Error("the gone run still links");
if (!hasText(c2, "no longer kept")) throw new Error("the gone run does not say so: " + c2.textContent);
if (!byTag(c2, "span").some((s) => cls(s).includes("muted"))) throw new Error("the gone words are not muted");

// The run that never happened: a dash, and no way to it in the menu.
if (cellOf("never ran").textContent.trim() !== "—") {
  throw new Error("the run that never happened is not a dash: " + cellOf("never ran").textContent);
}

// A cron line too fine for plain words stays the machine's own, in the
// table's shared muted mono, with the line in the tooltip.
const fineRow = kept.find((r) => r.textContent.includes("fine grain"));
const fineCell = byTag(fineRow, "td")[3];
const mono = byTag(fineCell, "span").find((s) => cls(s).includes("mono"));
if (!mono || mono.textContent !== "0-5 7 * * *") throw new Error("the fine line is not the raw mono: " + fineCell.textContent);
if (!String(mono.getAttribute("title") || "").includes("0-5 7 * * * (UTC)")) {
  throw new Error("the fine line's tooltip is missing");
}

// The menus: the kept run has a way of its own, the gone one does not.
const menus = () => byTag(root, "button").filter((b) => cls(b) === "row-menu");
const menuWords = (i) => {
  menus()[i].click();
  const pop = document.body.querySelectorAll(".row-pop-layer")[0];
  return byTag(pop, "button").map((b) => b.textContent).join("|");
};
if (menuWords(2) !== "Pause|Open last run|Delete") throw new Error("the kept row's menu is wrong");
if (menuWords(1) !== "Delete") throw new Error("the gone row's menu is wrong: " + menuWords(1));

// The helpers the page borrows, against pinned moments.
if (relAgo("2026-12-19T11:59:00Z", "2026-12-19T12:00:00Z") !== "just now") throw new Error("relAgo seconds");
if (relAgo("2026-12-19T11:30:00Z", "2026-12-19T12:00:00Z") !== "30 min ago") throw new Error("relAgo minutes");
if (relAgo("2026-12-19T10:00:00Z", "2026-12-19T12:00:00Z") !== "2 h ago") throw new Error("relAgo hours");
if (relAgo("2026-12-16T12:00:00Z", "2026-12-19T12:00:00Z") !== "3 d ago") throw new Error("relAgo days");
if (relAgo("2026-11-28T12:00:00Z", "2026-12-19T12:00:00Z") !== "3 wk ago") throw new Error("relAgo weeks");
if (relAgo("2026-09-19T12:00:00Z", "2026-12-19T12:00:00Z") !== "3 mo ago") throw new Error("relAgo months");
if (relAgo("", "2026-12-19T12:00:00Z") !== "—") throw new Error("relAgo nothing");
// Local noon, so the day the reader sees is the day written whatever
// zone the test runs in; the locale is pinned, because the compact day
// wears the locale's order now ("Dec 18" in en-US, "18. Dez." in de-DE).
const y = new Date().getFullYear();
if (shortDay(y + "-12-18T12:00:00", "en-US") !== "Dec 18") throw new Error("shortDay this year");
if (shortDay((y - 1) + "-12-18T12:00:00", "en-US") !== "Dec 18 " + (y - 1)) throw new Error("shortDay last year");
if (cronWords("0 7 * * *", "en-US") !== "every day at 7:00 AM") throw new Error("cronWords daily");
if (cronWords("*/30 * * * *", "en-US") !== "every 30 minutes") throw new Error("cronWords step");
if (cronWords("30 8 * * 7", "en-US") !== "every Sunday at 8:30 AM") throw new Error("cronWords sunday as 7");
if (cronWords("0 9 * * 1,3", "en-US") !== "every Monday and Wednesday at 9:00 AM") throw new Error("cronWords two days");
if (cronWords("0 0 1 * *", "en-US") !== "on the 1st of the month at 12:00 AM") throw new Error("cronWords dom");
if (cronWords("0 9 1 1 *", "en-US") !== "on the 1st of January at 9:00 AM") throw new Error("cronWords dom and month");
if (cronWords("0-5 7 * * *", "en-US") !== null) throw new Error("cronWords a range is not plain");
if (cronWords("0 9 1 1 1", "en-US") !== null) throw new Error("cronWords dom with a day is not plain");
console.log("OK");
`

// TestAskDialog checks the app's own question (ask.js), which stands in
// for window.confirm: yes answers true, Cancel and Escape answer false,
// a second question answers the first with false, and the question is
// shown as text - line breaks kept, markup never parsed.
func TestAskDialog(t *testing.T) {
	runViewTest(t, `
const { ask, approvalQuestion, cancelQuestion } = await import(new URL("__ASK_JS__"));
// The dialogs are kept, not answered on show, so the test presses the
// buttons itself, as a person would.
const dialogs = [];
globalThis.onShowModal = (d) => { dialogs.push(d); };
const last = () => dialogs[dialogs.length - 1];
// The dialog holds the question and a row of buttons: yes, then no.
const btns = (d) => d.childNodes[1].childNodes;
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };

// Yes answers true and closes the dialog.
const p1 = ask("Run it?");
const d1 = last();
eq(d1.tagName, "dialog", "the question is a dialog");
eq(d1.parent === document.body, true, "the dialog joins the page");
eq(d1.open, true, "the dialog is open while it waits");
eq(btns(d1)[0].textContent, "Yes", "the first button");
eq(btns(d1)[1].textContent, "Cancel", "the second button");
eq(d1.childNodes[0].textContent, "Run it?", "the question is shown");
btns(d1)[0].click();
eq(await p1, true, "Yes");
eq(d1.open, false, "the dialog closed after the answer");

// The labels can be replaced, focus starts on the safe button, and
// Cancel answers false.
const p2 = ask("Delete it?", "Delete", "Keep");
const d2 = last();
eq(btns(d2)[1].textContent, "Keep", "the labels can be replaced");
eq(document.activeElement === btns(d2)[1], true, "focus starts on the safe button");
btns(d2)[1].click();
eq(await p2, false, "Cancel");

// Escape answers false.
const p3 = ask("Sign out?");
last().fire("cancel");
eq(await p3, false, "Escape");

// A second question takes its place and answers the first with false;
// the second still answers on its own.
const p4 = ask("First?");
const p5 = ask("Second?");
eq(await p4, false, "the first question when a second takes its place");
btns(last())[0].click();
eq(await p5, true, "the second question still answers");

// The question is text: line breaks stay, and markup is never parsed.
const q = "Let the agent do this?\n\nPOST example.com/x\n<b>not html</b>";
const p6 = ask(q);
eq(last().childNodes[0].textContent, q, "the question keeps its line breaks as text");
btns(last())[1].click();
await p6;

// The two decisions that used to act on a single tap carry their own
// questions: letting an agent through, and denying it; cancelling a run.
const A = { method: "POST", host: "api.github.com", path: "/x" };
eq(approvalQuestion(A, true), "Let the agent do this?\n\nPOST api.github.com/x", "the approve question");
eq(approvalQuestion(A, false), "Deny this request?\n\nThe agent gets a refusal and moves on.", "the deny question");
if (!cancelQuestion.startsWith("Cancel this run?")) throw new Error("the cancel question does not say cancel");
console.log("OK");
`, map[string]string{"ASK_JS": "ask.js"})
}

// TestCancelAndDenyAsk checks the two decisions that used to act on a
// single tap: cancelling a run and denying a request. Both ask first;
// answering no changes nothing, answering yes reaches the runner.
func TestCancelAndDenyAsk(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
// The dialogs are kept, not answered on show: the test presses the
// buttons itself, as a person would.
const dialogs = [];
globalThis.onShowModal = (d) => { dialogs.push(d); };
const last = () => dialogs[dialogs.length - 1];
const btns = (d) => d.childNodes[1].childNodes;
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: [], trigger: "" };
const current = { id: "job-1", harness: "my agent", runner: "r", state: "waiting", session: true,
  created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z", lastEvent: "2026-12-02T00:05:00Z" };
const ASK = { id: "ap1", jobId: "job-1", runner: "r", harness: "my agent", actions: ["http.post"],
  method: "POST", host: "api.github.com", path: "/x", details: [], expires: "2026-12-02T01:00:00Z" };
const posted = [];
const api = async (method, path, body) => {
  posted.push(method + " " + path + (body ? " " + JSON.stringify(body) : ""));
  if (path.startsWith("/api/harnesses/")) return { check: CHECK };
  if (path === "/api/jobs") return { jobs: [current], errors: {} };
  if (path === "/api/approvals") return { approvals: [ASK] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path.endsWith("/jobs/job-1")) return current;
  if (path.endsWith("/console")) return { text: "" };
  if (path.endsWith("/session")) return { events: [] };
  return {};
};
const deps = {
  h, api, fail: () => {}, badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s).slice(11, 19), fmtBytes: (n) => n + " B",
  fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView, remote: true,
  confirmRun: async () => true,
};
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const tick = () => new Promise((r) => setTimeout(r, 0));
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
await view.load();
const el = (pred) => walk(root).find(pred);

// Cancel run asks first: no answer, no cancel; no, no cancel; yes, cancel.
// The cancel sits in the header's dots menu, so the menu opens first.
const menuBtn = (word) => {
  const dots = el((c) => c.tagName === "button"
    && String(c.getAttribute("aria-label") || "").startsWith("More for"));
  if (!dots) throw new Error("the header has no dots");
  dots.click();
  const layer = document.body.querySelectorAll(".row-pop-layer")[0];
  const b = layer && walk(layer).find((c) => c.tagName === "button" && c.textContent === word);
  if (!b) throw new Error("the dots menu has no " + word);
  return b;
};
menuBtn("Cancel run").click();
await tick();
if (!last() || !last().textContent.includes("Cancel this run")) throw new Error("cancel run did not ask: " + (last() && last().textContent));
if (posted.some((p) => p.includes("/cancel"))) throw new Error("cancel ran before an answer");
btns(last())[1].click();
await tick();
if (posted.some((p) => p.includes("/cancel"))) throw new Error("answering no still cancelled");
menuBtn("Cancel run").click();
await tick();
btns(last())[0].click();
await tick();
if (!posted.some((p) => p.includes("POST /api/runners/r/jobs/job-1/cancel"))) throw new Error("answering yes did not cancel: " + posted.join(" | "));

// Deny asks first too, and a yes reaches the runner as a denial.
posted.length = 0;
el((c) => c.tagName === "button" && c.textContent === "Deny").click();
await tick();
if (!last() || !last().textContent.includes("Deny this request")) throw new Error("deny did not ask: " + (last() && last().textContent));
if (posted.some((p) => p.includes("/approvals/"))) throw new Error("deny reached the runner before an answer");
btns(last())[1].click();
await tick();
if (posted.some((p) => p.includes("/approvals/"))) throw new Error("answering no still denied");
el((c) => c.tagName === "button" && c.textContent === "Deny").click();
await tick();
btns(last())[0].click();
await tick();
if (!posted.some((p) => p.includes("POST /api/runners/r/approvals/ap1") && p.includes("\"approve\":false"))) {
  throw new Error("answering yes did not deny: " + posted.join(" | "));
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
	// The desktop approvals card asks the same question through the same
	// builder: app.js holds it, so a drift fails here.
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(app), "approvalQuestion(a, approve)") {
		t.Error("app.js's approval card no longer asks through approvalQuestion")
	}
}

func TestRunsPageLists(t *testing.T) {
	runViewTest(t, runsBody, map[string]string{"RUNS_JS": "runs.js"})
}

// runsBody drives the page above end to end against a mocked API.
const runsBody = `
const { jobsView } = await import(new URL("__RUNS_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));

globalThis.location = { hash: "" };

// Seven runs: a finished one with usage and results, a failed one with
// its error, a running helper, a waiting one, a timed-out one, a cancelled
// one that never started and a queued one that never started. The list is
// not in the page's order on purpose: the table sorts it newest first.
let JOBS = [
  { id: "j1", runner: "hcc-dev", harness: "nightly report", state: "succeeded",
    created: "2026-12-16T07:00:00Z", started: "2026-12-16T07:00:05Z", finished: "2026-12-16T07:04:00Z",
    usage: { inputTokens: 1200, outputTokens: 340, costUSD: 0.0123, costKnown: true },
    results: { files: 3 } },
  { id: "j2", runner: "build-box", harness: "flake hunter", state: "failed",
    created: "2026-12-16T06:00:00Z", started: "2026-12-16T06:00:02Z", finished: "2026-12-16T06:01:00Z",
    error: "the agent said: I cannot reach the network" },
  { id: "j3", runner: "hcc-dev", harness: "helper run", state: "running",
    created: "2026-12-16T05:30:00Z", started: "2026-12-16T05:30:01Z", parent: "j1" },
  { id: "j4", runner: "mac-mini", harness: "issue triage", state: "waiting",
    created: "2026-12-15T09:00:00Z", started: "2026-12-15T09:00:03Z" },
  { id: "j5", runner: "build-box", harness: "old cleanup", state: "timed_out",
    created: "2026-12-14T01:00:00Z", started: "2026-12-14T01:00:01Z", finished: "2026-12-14T02:00:00Z" },
  { id: "j6", runner: "mac-mini", harness: "weekly digest", state: "cancelled",
    created: "2026-12-13T08:00:00Z" },
  // The newest by created time and the last in the list the API sent: a
  // queued run has no start, so its created time is what orders it.
  { id: "j7", runner: "hcc-dev", harness: "morning standup prep", state: "queued",
    created: "2026-12-16T09:00:00Z" },
];
let ERRORS = { "cache-02": "dial: connection refused" };
let RUNNERS = [{ name: "hcc-dev" }, { name: "build-box" }, { name: "mac-mini" }];
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (method === "GET" && path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: ERRORS };
  if (method === "GET" && path.startsWith("/api/runners")) return RUNNERS.map((r) => ({ ...r }));
  throw new Error("unexpected call " + method + " " + path);
};
// The refresh the page hands to every(): kept so the test can run one cycle.
const cycles = [];
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  every: (ms, fn) => { cycles.push(fn); },
  fmtWhen: (s) => (s ? "T[" + s + "]" : "—"),
  listTime: (s) => (s ? "T[" + s + "]" : "—"),
  listTimeTip: (s) => (s ? "tip[" + s + "]" : ""),
  fmtDuration: (f, t) => (f && t ? "4 min" : f ? "so far" : "—"),
  fmtUsage: (u) => (u ? (u.inputTokens + u.outputTokens) + " tokens" : "—"),
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

await jobsView(ui, "", "");
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
if (!cls(root).includes("runs-root")) throw new Error("the page does not wear the column: " + cls(root));

// The head says what the page is.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Runs") throw new Error("the head is not titled");
if (!hasText(head, "newest first")) throw new Error("the lead does not say the order");
if (!hasText(head, "UTC")) throw new Error("the lead does not say where the times come from");

// The strip of numbers: six runs, one that failed, and the last run named.
const stats = root.childNodes[1];
const statVals = byTag(stats, "b").map((b) => b.textContent);
if (statVals[0] !== "7" || statVals[1] !== "2" || statVals[2] !== "T[2026-12-16T09:00:00Z]") {
  throw new Error("the stats read " + statVals.join("/"));
}
if (!byTag(stats, "b").some((b) => cls(b) === "warn" && b.textContent === "2")) {
  throw new Error("the ended-badly count does not wear its warning");
}
if (!hasText(stats, "3 not finished")) throw new Error("the stats do not say how many are unfinished");
if (!hasText(stats, "Ended badly")) throw new Error("the stats do not say what they count");
if (!hasText(stats, "look at them")) throw new Error("the stats do not explain the warning");
if (!hasText(stats, "on morning standup prep")) throw new Error("the last run is not named");

// The notice: the unreachable runner.
const notice = root.childNodes[2];
if (notice.hidden) throw new Error("the unreachable runner is not said");
if (!hasText(notice, "Runner cache-02 is unreachable: dial: connection refused")) {
  throw new Error("the notice does not name the runner: " + notice.textContent);
}

const table = root.childNodes[4];
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("row"));
let kept = rows();
if (kept.length !== 7) throw new Error("there are " + kept.length + " rows, not 7");
// Newest first by start, and by created for a run that has not started:
// the list the API sent is not in that order, and the table fixes it.
const order = ["morning standup prep", "nightly report", "flake hunter", "helper run", "issue triage", "old cleanup", "weekly digest"];
order.forEach((name, i) => {
  if (!hasText(kept[i], name)) throw new Error("row " + i + " is not " + name + ": " + kept[i].textContent);
});

// The queued run sits at the top: it has not started, so the created time
// is what its Started column wears.
const r0 = kept[0];
if (!hasText(r0, "queued")) throw new Error("the queued run does not say so");
if (!hasText(r0, "T[2026-12-16T09:00:00Z]")) throw new Error("the queued run has no created time");

// The finished run: the state in plain words with its sentence, the agent
// link, the usage, the results.
const r1 = kept[1];
const pill1 = byTag(r1, "span").find((s) => cls(s).includes("pill"));
if (!pill1 || !hasText(pill1, "finished")) throw new Error("the state pill is missing: " + (pill1 ? pill1.textContent : "none"));
if (!cls(pill1).includes("ok")) throw new Error("a finished run is not green");
if (!String(pill1.getAttribute("title") || "").includes("results were kept")) {
  throw new Error("the state pill does not explain itself: " + pill1.getAttribute("title"));
}
if (byTag(r1, "a")[0].getAttribute("href") !== "#/agent/nightly%20report") throw new Error("the agent does not link");
if (!cls(byTag(r1, "a")[0]).includes("runs-name")) {
  throw new Error("the agent link is not the name style");
}
if (!hasText(r1, "1540 tokens")) throw new Error("the usage is missing");
if (!hasText(r1, "3 files")) throw new Error("the results are missing");
if (!hasText(r1, "T[2026-12-16T07:00:05Z]")) throw new Error("the started time is missing");
if (!hasText(r1, "4 min")) throw new Error("the duration is missing");
if (byTag(r1, "div").some((d) => cls(d) === "runs-msg")) throw new Error("a run with no error wears one");
// The row itself is the way into the run: it wears the navrow's Tab and
// Enter of its own, so the table carries no column of a link beside it -
// a ninth column is what pushed the table past its card at 1280.
if (!cls(r1).includes("navrow")) throw new Error("the run row is not navigable");
if (r1.getAttribute("tabindex") !== "0") throw new Error("the run row is not in the tab order");
globalThis.location.hash = "";
r1.click();
if (globalThis.location.hash !== "#/job/hcc-dev/j1") throw new Error("the row does not open the job: " + globalThis.location.hash);

// The failed run: its error under the state, the full sentence in the tooltip.
const r2 = kept[2];
const err = byTag(r2, "span").find((s) => cls(s) === "runs-msg-text");
if (!err || err.textContent !== "the agent said: I cannot reach the network") {
  throw new Error("the error line is missing: " + (err ? err.textContent : "none"));
}
const pill2 = byTag(r2, "span").find((s) => cls(s).includes("pill"));
if (!cls(pill2).includes("bad")) throw new Error("a failed run is not red");
if (!String(pill2.getAttribute("title") || "").includes("I cannot reach the network")) {
  throw new Error("the pill's tooltip does not carry the error");
}

// The helper: whose run it helps, and the two cells a running job has no
// answer for yet.
const r3 = kept[3];
if (!hasText(r3, "helper of j1")) throw new Error("the helper does not say whose run it is");
const usage3 = byTag(r3, "td")[5];
const res3 = byTag(r3, "td")[6];
if (usage3.textContent.trim() !== "—") throw new Error("the missing usage is not a dash: " + usage3.textContent);
if (!String(usage3.childNodes[0].getAttribute("title") || "").includes("No usage recorded")) {
  throw new Error("the missing usage does not explain itself");
}
if (res3.textContent.trim() !== "—") throw new Error("the missing results are not a dash");
if (!String(res3.childNodes[0].getAttribute("title") || "").includes("No files handed back")) {
  throw new Error("the missing results do not explain themselves");
}
if (!hasText(r3, "so far")) throw new Error("a running job's duration is not the time so far");

// The waiting run asks in plain words; the timed-out and cancelled ones
// say what happened to them.
if (!hasText(kept[4], "waits for you")) throw new Error("the waiting run does not say it waits");
if (!hasText(kept[5], "ran out of time")) throw new Error("the timed-out run does not say so");
// A run a person stopped is not a failure: its pill stays quiet, and the
// ended-badly count keeps it out, so the number and the rows agree.
if (!hasText(kept[6], "stopped")) throw new Error("the cancelled run does not say so");
const pill6 = byTag(kept[6], "span").find((s) => cls(s).includes("pill"));
if (cls(pill6).includes("bad")) throw new Error("a stopped run wears a failure colour");
if (!hasText(kept[6], "T[2026-12-13T08:00:00Z]")) throw new Error("the never-started run has no created time");

// The row opens its job.
globalThis.location.hash = "";
kept[0].click();
if (globalThis.location.hash !== "#/job/hcc-dev/j7") throw new Error("the row click does not open its job: " + globalThis.location.hash);

// The State filter: failed keeps the one failed run, and the address says so.
const chip = (label) => byTag(table, "button").find((b) => b.getAttribute("aria-label") === label);
// The choices live in the chip's open list; the chip itself wears the
// chosen words, so a match on text alone could hit the chip instead.
const option = (label) => byTag(table, "button").find((b) => cls(b).includes("pop-item") && b.textContent === label);
// The runner chip's own list: its "all" would otherwise be the state
// chip's "all", which the table wears first.
const optIn = (chipLabel, label) => {
  const wrap = byTag(table, "span").find((s) => cls(s).includes("table-filter-wrap")
    && byTag(s, "button").some((b) => b.getAttribute("aria-label") === chipLabel));
  return byTag(wrap, "button").find((b) => cls(b).includes("pop-item") && b.textContent === label);
};
chip("State:").click();
option("failed").click();
kept = rows();
if (kept.length !== 1 || !hasText(kept[0], "flake hunter")) throw new Error("the failed filter kept " + kept.length);
if (globalThis.location.hash !== "#/runs/failed") throw new Error("the state filter did not write the address: " + globalThis.location.hash);
chip("State:").click();
option("all").click();
kept = rows();
if (kept.length !== 7) throw new Error("the filter did not come back");

// The runner filter narrows to one runner's runs.
globalThis.location.hash = "";
chip("Runner:").click();
option("build-box").click();
kept = rows();
if (kept.length !== 2 || !hasText(kept[0], "flake hunter") || !hasText(kept[1], "old cleanup")) {
  throw new Error("the runner filter kept " + kept.length);
}
if (globalThis.location.hash !== "#/runs/build-box") throw new Error("the runner filter did not write the address");
chip("Runner:").click();
optIn("Runner:", "all").click();
kept = rows();
if (kept.length !== 7) throw new Error("the runner filter did not come back");

// The search finds a run by its agent.
const search = byTag(table, "input").find((i) => i.getAttribute("placeholder") === "Search runs…");
if (!search) throw new Error("there is no search box");
search.value = "triage";
search.fire("input");
kept = rows();
if (kept.length !== 1 || !hasText(kept[0], "issue triage")) throw new Error("the search found " + kept.length);
search.value = "";
search.fire("input");

// The Started header already wears the page's own order, newest first;
// clicking it turns the order over, oldest first.
byTag(table, "button").find((b) => b.getAttribute("title") === "Sort by Started").click();
kept = rows();
if (!hasText(kept[0], "weekly digest")) {
  throw new Error("the started sort does not start at the oldest");
}
if (!hasText(kept[6], "morning standup prep")) {
  throw new Error("the started sort does not end at the newest");
}

// The lead button lands on the agents.
const lead = byTag(table, "button").find((b) => b.textContent === "Choose an agent to run");
if (!lead) throw new Error("there is no lead button");
lead.click();
if (globalThis.location.hash !== "#/agents") throw new Error("the lead button did not deep-link");

// The 3s refresh asks the jobs and the runners.
calls.length = 0;
if (cycles.length !== 1) throw new Error("the page did not start its refresh");
await cycles[0]();
await settle();
if (calls.join(";") !== "GET /api/jobs;GET /api/runners?status=false") throw new Error("the cycle asked " + calls.join(";"));

// No runs at all: the page says so instead of showing an empty page.
const keepJobs = JOBS;
JOBS = [];
ERRORS = {};
globalThis.__page = null;
await jobsView(ui, "", "");
await settle();
const root2 = globalThis.__page;
if (!root2 || !hasText(root2, "No runs yet")) throw new Error("the empty page does not say there are no runs");
if (!hasText(root2, "Start an agent")) throw new Error("the empty page does not say how a run comes to be");
if (!root2.childNodes[4].hidden) throw new Error("the empty page still shows its table");
if (!root2.childNodes[2].hidden) throw new Error("the empty page still shows a notice");

// A known runner with no runs says so in the table's own empty line.
JOBS = [ { id: "j1", runner: "hcc-dev", harness: "nightly report", state: "succeeded" } ];
globalThis.__page = null;
await jobsView(ui, "", "build-box");
await settle();
const root3 = globalThis.__page;
if (!hasText(root3, "No runs on build-box yet.")) throw new Error("the runner with no runs does not say so: " + root3.textContent);
JOBS = keepJobs;
console.log("OK");
`

// TestRunsPageRunnerFilter checks the runs page filters by runner: the
// address's runner preselects the runner chip and narrows the table, and
// an address naming a runner that is not here shows every run with a note.
func TestRunsPageRunnerFilter(t *testing.T) {
	runViewTest(t, `
const { jobsView, runsSplit, runsURL } = await import(new URL("__RUNS_JS__"));
const eq = (g, w, what) => { if (JSON.stringify(g) !== JSON.stringify(w)) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
eq(runsSplit("failed", ""), { state: "failed", runner: "" }, "the state view");
eq(runsSplit("build-box", ""), { state: "", runner: "build-box" }, "a runner view");
eq(runsSplit("failed", "build-box"), { state: "failed", runner: "build-box" }, "state and runner");
eq(runsSplit("", ""), { state: "", runner: "" }, "everything");
eq(runsURL("", "build-box"), "#/runs/build-box", "the runner address");
eq(runsURL("failed", "build-box"), "#/runs/failed/build-box", "state and runner address");
eq(runsURL("failed", ""), "#/runs/failed", "the state address");
eq(runsURL("", ""), "#/runs", "the bare address");

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const text = (el) => el.textContent || "";
globalThis.location = { hash: "" };
const JOBS = [
  { id: "j1", runner: "build-box", harness: "alpha", state: "succeeded" },
  { id: "j2", runner: "other", harness: "beta", state: "failed" },
];
const api = async (method, path) => {
  if (path === "/api/jobs") return { jobs: JOBS, errors: {} };
  if (path.startsWith("/api/runners")) return [{ name: "build-box" }, { name: "other" }];
  throw new Error("unexpected " + path);
};
const render = async (runner) => {
  const root = document.createElement("div");
  const ui = { h, api, set: (el, ...k) => el.replaceChildren(...k), show: (...els) => root.replaceChildren(...els),
    fail: (e) => { throw e; }, every: () => {}, fmtWhen: (s) => String(s), listTime: (s) => String(s), listTimeTip: () => "",
    fmtDuration: () => "1 min",
    fmtUsage: () => "0 tokens", plural: (n, w) => n + " " + w };
  await jobsView(ui, runner, "");
  return root;
};
const rows = (root) => byTag(root, "tr").filter((t) => cls(t).includes("row"));

// The address's runner narrows the table and preselects the chip.
const one = await render("build-box");
eq(rows(one).length, 1, "only build-box's run");
if (!text(rows(one)[0]).includes("build-box")) throw new Error("the shown run is not build-box's");
const chip = byTag(one, "button").find((b) => b.getAttribute("aria-label") === "Runner:");
eq(chip.textContent, "build-box", "the runner chip is preselected");

// A runner that is not here shows every run, with a note saying so.
const unk = await render("nosuch");
const unkRows = rows(unk);
if (!text(unk).includes("nosuch is not a runner here")) throw new Error("no unknown-runner note");
eq(unkRows.length, 2, "an unknown runner shows every run");

// The table stacks its rows as cards on a narrow screen: it wears the
// stacking class through listTable, and every cell carries its column's
// name. The last two columns (the row's menu and its open link) have no
// name of their own, so the list ends with the two empty labels they wear.
const table = byTag(one, "table")[0];
if (!cls(table).includes("stack-table")) throw new Error("the runs table does not stack on a narrow screen: " + cls(table));
eq(rows(one)[0].childNodes.map((c) => c.getAttribute("data-label")).join(","),
  "State,Agent,Runner,Started,Duration,Usage,Results,", "a run row's column names");
console.log("OK");
`, map[string]string{"RUNS_JS": "runs.js"})
}

// TestRunsChipsAnswerTheHandAndCardsLeadSomewhere pins the two halves of
// the runs page's controls: the whole filter chip answers a hand - the
// label, the triangle and the words all toggle the list, a press outside
// closes it and Escape closes it, and a poll leaves it open - and the
// strip of numbers leads somewhere: a card whose number is a claim is a
// link to the view whose length is that number, on the runner the page is
// already showing, and the last run leads to its own job.
func TestRunsChipsAnswerTheHandAndCardsLeadSomewhere(t *testing.T) {
	runViewTest(t, `
const { jobsView } = await import(new URL("__RUNS_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const has = (el, s) => (el.textContent || "").includes(s);
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
globalThis.location = { hash: "" };
const now = Date.now();
const ago = (ms) => new Date(now - ms).toISOString();
// Two runs ended badly (failed and timed_out), one still runs, one is
// well: the bad view's length is two, the unfinished one, and the card
// above the list has to say the same numbers.
const JOBS = [
  { id: "j1", runner: "hcc-dev", harness: "nightly report", state: "succeeded", created: ago(3600e3), started: ago(3600e3), finished: ago(3500e3) },
  { id: "j2", runner: "hcc-dev", harness: "flake hunter", state: "failed", created: ago(2000e3), started: ago(2000e3), finished: ago(1900e3), error: "the agent said no" },
  { id: "j3", runner: "hcc-dev", harness: "old cleanup", state: "timed_out", created: ago(1000e3), started: ago(1000e3), finished: ago(900e3) },
  { id: "j4", runner: "hcc-dev", harness: "helper run", state: "running", created: ago(100e3), started: ago(100e3) },
];
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: {} };
  if (path === "/api/runners?status=false") return [{ name: "hcc-dev", ssh: "hcc-dev" }];
  if (path === "/api/runners") return [{ name: "hcc-dev", status: { target: "server:h", running: 1, queued: 0, maxConcurrent: 2 } }];
  throw new Error("unexpected call " + method + " " + path);
};
const cycles = [];
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  every: (ms, fn) => { cycles.push(fn); },
  fmtWhen: (s) => (s ? "T[" + s + "]" : "—"),
  listTime: (s) => (s ? "T[" + s + "]" : "—"),
  listTimeTip: (s) => (s ? "tip[" + s + "]" : ""),
  fmtDuration: (f, t) => (f && t ? "4 min" : f ? "so far" : "—"),
  fmtUsage: (u) => (u ? (u.inputTokens + u.outputTokens) + " tokens" : "—"),
  plural: (n, word) => n + " " + word + (n === 1 ? "" : "s"),
};

// The page is opened on one runner: the cards' links keep that runner.
await jobsView(ui, "", "hcc-dev");
await settle();
const root = globalThis.__page;
const stats = root.childNodes[1];
const cards = byTag(stats, "a");
if (cards.length !== 3) throw new Error("the strip wears " + cards.length + " links, not 3");
if (cards[0].getAttribute("href") !== "#/runs/active/hcc-dev") {
  throw new Error("the Runs card does not lead to the unfinished: " + cards[0].getAttribute("href"));
}
if (cards[1].getAttribute("href") !== "#/runs/bad/hcc-dev") {
  throw new Error("the Ended badly card does not lead to the bad view on this runner: " + cards[1].getAttribute("href"));
}
if (cards[2].getAttribute("href") !== "#/job/hcc-dev/j4") {
  throw new Error("the Last run card does not lead to the newest run: " + cards[2].getAttribute("href"));
}

const table = root.childNodes[4];
const rows = () => byTag(table, "tr").filter((t) => cls(t).includes("row"));
const wrapOf = (label) => byTag(root, "span").find((s) => cls(s).includes("table-filter-wrap") && has(s, label));
const popOf = (w) => byTag(w, "div").find((d) => cls(d).includes("model-pop"));
const caretOf = (w) => byTag(w, "span").find((s) => cls(s).includes("chip-caret"));
const labelOf = (w) => byTag(w, "span").find((s) => cls(s).includes("chip-label"));
const faceOf = (w) => byTag(w, "button").find((b) => cls(b).includes("chip-value"));
const optIn = (w, label) => byTag(popOf(w), "button").find((b) => b.textContent === label);
const pressOutside = () => { for (const fn of document.listeners.pointerdown || []) fn({ target: root }); };

// The triangle is the hand's aim at a dropdown, and the label too.
const state = wrapOf("State:");
caretOf(state).click();
if (popOf(state).hidden) throw new Error("the triangle does not open the list");
pressOutside();
if (!popOf(state).hidden) throw new Error("a press outside did not close the list");
labelOf(state).click();
if (popOf(state).hidden) throw new Error("the label does not open the list");
fireKey("Escape");
if (!popOf(state).hidden) throw new Error("Escape did not close the list");
faceOf(state).click();
if (popOf(state).hidden) throw new Error("the words stopped opening the list");

// A pick narrows the list and says so in the address, on this runner.
optIn(state, "ended badly").click();
if (globalThis.location.hash !== "#/runs/bad/hcc-dev") {
  throw new Error("the pick did not lead to the bad view on this runner: " + globalThis.location.hash);
}
if (rows().length !== 2) throw new Error("the bad view holds " + rows().length + " runs, not 2");
if (!popOf(state).hidden) throw new Error("the list stayed open over the picked run");
if (!has(faceOf(state), "ended badly")) throw new Error("the chip does not wear the pick: " + faceOf(state).textContent);

// The runner chip lists the runners there are, not only "all".
const runner = wrapOf("Runner:");
labelOf(runner).click();
const choices = byTag(popOf(runner), "button").map((b) => b.textContent);
if (choices.join(",") !== "all,hcc-dev") throw new Error("the runner chip lists " + choices.join(","));
pressOutside();

// A poll repaints the rows and leaves the open list open.
labelOf(state).click();
if (cycles.length !== 1) throw new Error("the page did not start its refresh");
await cycles[0]();
await settle();
if (popOf(state).hidden) throw new Error("the poll closed the open list");
console.log("OK");
`, map[string]string{"RUNS_JS": "runs.js"})
}

func TestDashboardPageOnTheNewShell(t *testing.T) {
	runViewTest(t, dashBody, map[string]string{"DASHBOARD_JS": "dashboard.js"})
}

// TestFilterChipFallsBackWhenTheChoiceIsGone pins the refill: a list whose
// world changed (a runner removed, a connection gone) refills its choices,
// and a chip wearing a choice the new list no longer holds falls back to
// the first one instead of showing a name that is not in its own list.
func TestFilterChipFallsBackWhenTheChoiceIsGone(t *testing.T) {
	runViewTest(t, `
const { filterChip } = await import(new URL("__COMPONENTS_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const has = (el, s) => (el.textContent || "").includes(s);
const picked = [];
const chip = filterChip(h, {
  label: "Runner:", value: "gpu",
  options: [{ id: "", label: "all" }, { id: "gpu", label: "gpu" }, { id: "oc", label: "oc" }],
  onPick: (v) => picked.push(v),
});
const root = document.createElement("div");
root.append(chip.el);
const pop = byTag(chip.el, "div").find((d) => cls(d).includes("model-pop"));
const face = byTag(chip.el, "button").find((b) => cls(b).includes("chip-value"));
if (!has(face, "gpu")) throw new Error("the chip does not wear its choice: " + face.textContent);

// The world loses the chosen runner: the chip falls back to the first
// choice and says so on its face.
chip.setOptions([{ id: "", label: "all" }, { id: "oc", label: "oc" }]);
if (chip.value !== "") throw new Error("the chip kept a choice its list no longer holds: " + chip.value);
if (!has(face, "all")) throw new Error("the face does not follow the fallback: " + face.textContent);

// A pick tells the page and closes the list.
const caret = byTag(chip.el, "span").find((s) => cls(s).includes("chip-caret"));
caret.click();
if (pop.hidden) throw new Error("the caret does not open the list");
const oc = byTag(pop, "button").find((b) => b.textContent === "oc");
oc.click();
if (picked.join(",") !== "oc") throw new Error("the page was told " + picked.join(","));
if (!pop.hidden) throw new Error("the list stayed open over the pick");
console.log("OK");
`, map[string]string{"COMPONENTS_JS": "components.js"})
}

// TestDashboardChipAnswersTheHand pins the dashboard's runner chip to the
// shared chip's behaviour: the whole chip toggles the list, a press outside
// and Escape close it, a pick narrows the page and is remembered in this
// browser, and the face wears what the filter is.
func TestDashboardChipAnswersTheHand(t *testing.T) {
	runViewTest(t, `
const { dashboardView } = await import(new URL("__DASHBOARD_JS__"));
const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const has = (el, s) => (el.textContent || "").includes(s);
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
globalThis.location = { hash: "" };
const now = Date.now();
const ago = (ms) => new Date(now - ms).toISOString();
const JOBS = [
  { id: "j1", runner: "hcc-dev", harness: "nightly report", state: "succeeded", created: ago(3600e3), started: ago(3600e3), finished: ago(3500e3),
    usage: { inputTokens: 100, outputTokens: 50, costUSD: 0.01, costKnown: true } },
  { id: "j2", runner: "build-box", harness: "flake hunter", state: "failed", created: ago(2000e3), started: ago(2000e3), finished: ago(1900e3) },
];
const RUNNERS = [
  { name: "hcc-dev", status: { running: 0, queued: 0, maxConcurrent: 2 } },
  { name: "build-box", status: { running: 0, queued: 0, maxConcurrent: 2 } },
];
const api = async (method, path) => {
  if (path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: {} };
  if (path === "/api/runners") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  every: () => {},
  fmtTime: (s) => "T[" + s + "]",
  fmtWhen: (s) => (s ? "T[" + s + "]" : "—"),
  fmtDuration: (f, t) => (f && t ? "4 min" : f ? "so far" : "—"),
  localPanel: () => null,
};
await dashboardView(ui);
await settle();
const root = globalThis.__page;
const wrap = byTag(root, "span").find((s) => cls(s).includes("table-filter-wrap") && has(s, "Runner:"));
if (!wrap) throw new Error("the dashboard has no runner chip");
const pop = byTag(wrap, "div").find((d) => cls(d).includes("model-pop"));
const caret = byTag(wrap, "span").find((s) => cls(s).includes("chip-caret"));
const label = byTag(wrap, "span").find((s) => cls(s).includes("chip-label"));
const face = byTag(wrap, "button").find((b) => cls(b).includes("chip-value"));
const pressOutside = () => { for (const fn of document.listeners.pointerdown || []) fn({ target: root }); };

caret.click();
if (pop.hidden) throw new Error("the triangle does not open the list");
pressOutside();
if (!pop.hidden) throw new Error("a press outside did not close the list");
label.click();
if (pop.hidden) throw new Error("the label does not open the list");
fireKey("Escape");
if (!pop.hidden) throw new Error("Escape did not close the list");

// The choices are the runners there are, and a pick narrows and sticks.
label.click();
const pick = byTag(pop, "button").find((b) => b.textContent === "build-box");
if (!pick) throw new Error("the chip does not list build-box");
pick.click();
if (!pop.hidden) throw new Error("the list stayed open over the pick");
if (!has(face, "build-box")) throw new Error("the chip does not wear the pick: " + face.textContent);
const prefs = JSON.parse(localStorage.getItem("hcc-dashboard") || "{}");
if (prefs.runner !== "build-box") throw new Error("the pick was not remembered: " + JSON.stringify(prefs));
console.log("OK");
`, map[string]string{"DASHBOARD_JS": "dashboard.js"})
}

// dashBody drives the dashboard above end to end against a mocked API: the
// page wears the column and the head, the filters and the strip of numbers,
// the notice of what needs a person, the two charts with their legends and
// table fallbacks, and the four summary tables. Then it moves the range,
// filters by runner and empties the jobs, so the re-rendered page and its
// empty words are pinned too.
const dashBody = `
const { dashboardView } = await import(new URL("__DASHBOARD_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const has = (el, s) => (el.textContent || "").includes(s);

globalThis.location = { hash: "" };

// Jobs inside and outside the last 24 hours, with and without usage, a
// helper (its usage counts with its parent), one from a schedule.
const now = Date.now();
const ago = (ms) => new Date(now - ms).toISOString();
let JOBS = [
  { id: "j1", runner: "hcc-dev", harness: "nightly report", model: "claude-opus-5-5", state: "succeeded",
    created: ago(3600e3), started: ago(3600e3 - 5000), finished: ago(3600e3 - 240e3),
    usage: { inputTokens: 1200, outputTokens: 340, costUSD: 0.0123, costKnown: true } },
  { id: "j2", runner: "build-box", harness: "flake hunter", state: "failed",
    created: ago(7200e3), started: ago(7200e3), finished: ago(7140e3),
    error: "the agent said: I cannot reach the network" },
  { id: "j3", runner: "hcc-dev", harness: "helper run", state: "running",
    created: ago(60e3), started: ago(60e3), parent: "j1" },
  { id: "j4", runner: "mac-mini", harness: "issue triage", state: "waiting",
    created: ago(120e3), started: ago(120e3), schedule: "s1" },
  // Outside the 24h range: it must not reach the strip or the charts.
  { id: "j5", runner: "build-box", harness: "old cleanup", state: "timed_out",
    created: ago(26 * 3600e3), started: ago(26 * 3600e3), finished: ago(25 * 3600e3) },
];
let RUNNERS = [
  { name: "hcc-dev", status: { running: 1, queued: 0, maxConcurrent: 2 } },
  { name: "build-box", status: { running: 0, queued: 0, maxConcurrent: 2 } },
  { name: "oc" },
];
let SCHEDULES = [
  { id: "s1", harness: "issue triage", runner: "mac-mini", state: "paused" },
  { id: "s2", harness: "nightly report", runner: "hcc-dev", state: "active", nextRun: ago(-3600e3) },
];
let APPROVALS = [{ id: "a1" }];
const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/jobs") return { jobs: JOBS.map((j) => ({ ...j })), errors: {} };
  if (path === "/api/runners") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/schedules") return { schedules: SCHEDULES.map((s) => ({ ...s })), errors: {} };
  if (path === "/api/approvals") return { approvals: APPROVALS.map((a) => ({ ...a })), errors: {} };
  throw new Error("unexpected call " + method + " " + path);
};
const cycles = [];
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); for (const k of kids.flat()) { if (k === undefined || k === null || k === false) continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } },
  show: (...kids) => { globalThis.__page = kids.flat().find((k) => k && k.nodeType === 1 && k.tagName === "section"); },
  fail: (err) => { throw err; },
  every: (ms, fn) => { cycles.push([ms, fn]); },
  fmtTime: (s) => "T[" + s + "]",
  fmtWhen: (s) => (s ? "T[" + s + "]" : "—"),
  fmtDuration: (f, t) => (f && t ? "4 min" : f ? "so far" : "—"),
  localPanel: () => null,
};

await dashboardView(ui);
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the view never showed its page");
if (!cls(root).includes("dash-root")) throw new Error("the page does not wear the column: " + cls(root));

// The head says what the page is.
const head = root.childNodes[0];
if (byTag(head, "h1")[0].textContent !== "Dashboard") throw new Error("the head is not titled");
if (!has(head, "needs you")) throw new Error("the lead does not say what the page is for");

// The filters: three ranges, the first pressed, and a runner choice.
const ranges = byTag(root, "button").filter((b) => b.getAttribute("aria-pressed") !== null);
if (ranges.length !== 3) throw new Error("the range buttons are " + ranges.length);
if (ranges[0].getAttribute("aria-pressed") !== "true") throw new Error("the first range is not pressed");
// The runner filter is the Home chip: it wears its value, holds the
// choices closed until the hand opens it, and offers every runner.
const chipBtn = byTag(root, "button").find((b) => b.getAttribute("aria-label") === "Runner:");
if (!chipBtn) throw new Error("the runner filter chip is missing");
if (chipBtn.textContent !== "all") throw new Error("the runner chip does not wear its value: " + chipBtn.textContent);
const chipPop = chipBtn.parent.childNodes.find((n) => n.nodeType === 1 && cls(n).includes("model-pop"));
if (!chipPop || !chipPop.hidden) throw new Error("the runner chip's list is missing or open");
if (byTag(chipPop, "button").map((b) => b.textContent).join(",") !== "all,hcc-dev,build-box,oc") {
  throw new Error("the runner chip offers " + byTag(chipPop, "button").map((b) => b.textContent).join(","));
}

// The notice: one approval, one unreachable runner, one failed job, one
// paused schedule - all four in their own words.
const notice = byTag(root, "div").find((d) => cls(d).includes("notice-box"));
if (!notice) throw new Error("the notice of what needs a person is missing");
for (const s of ["1 request waits for your decision", "Runner oc is unreachable.", "1 job failed in this range.", "1 schedule is paused."]) {
  if (!has(notice, s)) throw new Error("the notice does not say: " + s);
}

// The strip of numbers: two running, four jobs in the range, half of the
// finished ones succeeded, 1540 tokens, one cent.
const stats = byTag(root, "div").find((d) => cls(d).includes("stats"));
if (!stats) throw new Error("the strip of numbers is missing");
const vals = byTag(stats, "b").map((b) => b.textContent);
if (vals.join(",") !== "2,4,50%,1.5K,$0.0123") throw new Error("the strip reads " + vals.join(","));
for (const s of ["0 queued · 4 slots", "1 started by schedules", "1 of 2 succeeded · 1 failed", "1.2K in · 340 out", "all models priced"]) {
  if (!has(stats, s)) throw new Error("the strip does not say: " + s);
}

// The charts: a stacked column chart per hour with its legend and its
// table fallback, and the heatmap with its scale.
const svgs = byTag(root, "svg");
const chart = svgs.find((s) => s.getAttribute("aria-label") === "Jobs per hour by outcome");
if (!chart) throw new Error("the jobs chart is missing or mislabelled");
if (!has(chart.parent.parent, "Succeeded") || !has(chart.parent.parent, "Failed")) {
  throw new Error("the chart legend does not name the outcomes");
}
const details = byTag(root, "details")[0];
if (!details || byTag(details, "summary")[0].textContent !== "Show as table") throw new Error("the table fallback is missing");
if (byTag(details, "tr").length < 2) throw new Error("the fallback table has no rows");
const heat = svgs.find((s) => s.getAttribute("aria-label") === "Model tokens per hour");
if (!heat) throw new Error("the heatmap is missing or mislabelled");
if (!has(root, "busiest hour 1,540 tokens")) throw new Error("the heatmap scale does not say its busiest hour");

// The four summary tables, as the system's lists, in the system's words:
// an agent is what runs a job, so the page never says "harness".
if (!has(root, "Avg. time") || !has(root, "Input tokens")) throw new Error("a summary table is missing its head");
if (!has(root, "By agent")) throw new Error("the first summary table is not titled By agent");
if (has(root, "Harness")) throw new Error("the page still says harness");
const agentLink = byTag(root, "a").find((a) => (a.getAttribute("href") || "").startsWith("#/agent/"));
if (!agentLink || agentLink.getAttribute("href") !== "#/agent/nightly%20report") throw new Error("the harness table does not link its first row");
// The next runs table links its agents the same way: two schedules, two links.
if (byTag(root, "a").filter((a) => (a.getAttribute("href") || "").startsWith("#/agent/")).length < 2) {
  throw new Error("the next runs table does not link its agents");
}
if (!has(root, "(not recorded)")) throw new Error("the model table does not say what it has no model for");
if (!has(root, "unreachable")) throw new Error("the notice does not say the down runner");
if (!has(root, "not answering")) throw new Error("the runner table does not wear the list's words");
if (!has(root, "T[" + ago(-3600e3) + "]")) throw new Error("the next runs table does not say when");

// The page refreshes itself on its own interval.
if (cycles.length !== 1 || cycles[0][0] !== 15000) throw new Error("the page does not refresh every 15 seconds");

// Moving the range re-renders in days.
ranges[1].click();
await settle();
if (ranges[1].getAttribute("aria-pressed") !== "true" || ranges[0].getAttribute("aria-pressed") !== "false") {
  throw new Error("the pressed range did not move");
}
if (!byTag(root, "svg").some((s) => s.getAttribute("aria-label") === "Jobs per day by outcome")) throw new Error("the chart did not change its buckets");
if (!has(root, "Tokens by day and hour")) throw new Error("the heatmap did not change its title");

// Filtering by runner narrows the notice and the strip: open the chip,
// pick build-box from its list.
chipBtn.click();
await settle();
const pick = byTag(chipPop, "button").find((b) => b.textContent === "build-box");
if (!pick) throw new Error("the runner chip lost its choices");
pick.click();
await settle();
const notice2 = byTag(root, "div").find((d) => cls(d).includes("notice-box"));
// The timed-out job counts as failed in this ruling, so the week holds two.
if (!has(notice2, "2 jobs failed in this range.")) throw new Error("the filtered notice lost the failed jobs");
if (has(notice2, "unreachable")) throw new Error("the filtered notice kept another runner's problem");
const stats2 = byTag(root, "div").find((d) => cls(d).includes("stats"));
// The range is the week by now, so build-box's timed-out job from a day
// and a half ago is inside it: two jobs, none succeeded.
const vals2 = byTag(stats2, "b").map((b) => b.textContent);
if (vals2.join(",") !== "0,2,0%,0,$0") throw new Error("the filtered strip reads " + vals2.join(","));

// With no jobs at all, every block says so in its own words, and the
// success rate wears the dash rather than a blank or a zero. The page
// keeps what the last load said, so the refresh cycle runs first.
JOBS = [];
await cycles[0][1]();
await settle();
ranges[2].click();
await settle();
const stats3 = byTag(root, "div").find((d) => cls(d).includes("stats"));
if (byTag(stats3, "b")[2].textContent !== "—") throw new Error("the empty success rate is not a dash");
if (!has(root, "No jobs in this range.")) throw new Error("the empty page does not say so");
if (!has(root, "No model usage in this range.")) throw new Error("the empty heatmap does not say so");
console.log("OK");
`

// TestStackedTables checks the narrow-screen swap is real: the tables wear
// the class the stylesheet stacks, and the stylesheet stacks it only under
// the phone width, where the row's own buttons would otherwise sit off to
// the right of a sideways scroll. The redesigned pages wear it through
// listTable, which builds every new-shell table as "list-table
// stack-table"; no page builds its own table any more - the runs page was
// the last of the old shell's, and it wears the class through listTable
// now too.
func TestStackedTables(t *testing.T) {
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(css)
	mq := strings.Index(src, "@media (max-width: 700px)")
	rule := strings.Index(src, ".stack-table thead { display: none; }")
	if mq < 0 || rule < 0 || rule < mq {
		t.Fatal("style.css does not stack .stack-table under the phone width")
	}
	if !strings.Contains(src[rule:], ".stack-table td[data-label]::before { content: attr(data-label);") {
		t.Error("the stacked cells do not carry their column's name")
	}
	comp, err := os.ReadFile("web/components.js")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(comp), `class: "list-table stack-table"`) {
		t.Error("listTable does not wear the stacking class")
	}
}

// TestShownChipNeverUnderlines pins the open-session chip's decoration: the
// underline belongs to the links that switch the conversation, and the
// shown chip - a span, marked by its blue ring and the word inside - wears
// none in any state, hover or focus included.
func TestShownChipNeverUnderlines(t *testing.T) {
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(css)
	if !strings.Contains(src, "a.agent-open-time:hover, a.agent-open-time:focus-visible { text-decoration: underline; }") {
		t.Fatal("style.css does not scope the chip's hover underline to the links")
	}
	if strings.Contains(src, "\n.agent-open-time:hover") {
		t.Error("style.css underlines the shown chip again: the hover rule is unscoped")
	}
}

// The top bar carries the stop button outside the drawer: an emergency
// control must not hide behind a menu at 390px. The bar also names the page
// in its breadcrumb.
func TestBarStopAndTitle(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
let killed = 0;
const api = async () => ({ agents: [], errors: {} });
const deps = { h, api, fmtTime: (s) => String(s), onKill: () => { killed++; }, onLogout: () => {} };
const mount = document.createElement("div");
const shell = mountShell(deps, mount);
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const bar = walk(mount).find((c) => (c.className || "").toString().split(" ").includes("bar"));
if (!bar) throw new Error("no top bar");
// The stop button is an icon button labelled "Stop all"; it sits on the bar.
const stop = walk(bar).find((c) => c.getAttribute && c.getAttribute("id") === "stop-all");
if (!stop) throw new Error("the bar has no stop button");
if (stop.getAttribute("aria-label") !== "Stop all") throw new Error("the stop button is not labelled");
stop.click();
if (killed !== 1) throw new Error("the bar's stop did not reach the kill switch");
// The breadcrumb names the page.
const crumbs = walk(bar).find((c) => (c.className || "").toString().split(" ").includes("crumbs"));
if (!crumbs) throw new Error("the bar has no breadcrumb");
shell.setBreadcrumb([{ label: "Agents" }]);
if (crumbs.textContent !== "Agents") throw new Error("crumb after agents: " + crumbs.textContent);
shell.setBreadcrumb([{ label: "Devices" }]);
if (crumbs.textContent !== "Devices") throw new Error("crumb after devices: " + crumbs.textContent);
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestPairCardDrawsACanvas checks the pair card the user reported broken
// ("qr code not working"): the code used to arrive as an <img> from
// /api/remote/qr.png, and an image request carries no session header, so
// the browser got a 401 and a broken picture. The paircode response now
// carries the matrix and the page paints it on a canvas - and the card
// must hold nothing that needs a header an <img> cannot send.
func TestPairCardDrawsACanvas(t *testing.T) {
	runViewTest(t, pairCardBody, map[string]string{"DEVICES_JS": "devices.js"})
}

const pairCardBody = `
const { devicesView } = await import(new URL("__DEVICES_JS__"));

const walk = (el, out = []) => {
  for (const c of el.childNodes || []) { out.push(c); walk(c, out); }
  return out;
};
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);

// A 21x21 version-1 symbol: the three finder corners and one dark centre,
// enough to check where the page paints a module.
const row = (c) => {
  const a = new Array(21).fill("0");
  const set = (r, col) => { a[col] = "1"; };
  for (let i = 0; i < 7; i++) { set(0, i); set(6, i); set(i, 0); set(i, 6); set(0, 14 + i); set(6, 14 + i); set(i, 20); set(i, 14); }
  for (let i = 2; i <= 4; i++) { set(2, i); set(4, i); set(2, 20 - i); set(4, 20 - i); set(i, 2); set(i, 18); }
  for (let i = 2; i <= 4; i++) for (let j = 2; j <= 4; j++) set(i, j);
  for (let i = 2; i <= 4; i++) for (let j = 16; j <= 18; j++) set(i, j);
  set(10, 10); // one lone dark module mid-field: an offset check
  return a.join("");
};
// A row of the wrong length would be skipped in silence and blamed on
// the canvas, so a builder bug says so here, once.
const MATRIX = [];
for (let r = 0; r < 21; r++) {
  const s = row(r);
  if (s.length !== 21) throw new Error("test matrix row is " + s.length + " modules: " + s);
  MATRIX.push(s);
}

const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path === "/api/remote") {
    return { listen: "127.0.0.1:0", hosts: [], running: true, ownCA: false, fingerprint: "",
      effectiveHosts: ["127.0.0.1", "testmachine.local"] };
  }
  if (path === "/api/service") return { supported: true, installed: false };
  if (path === "/api/devices") return { devices: [] };
  if (path === "/api/remote/paircode") {
    return { code: "QFK4M7YD", url: "https://hcc.home.arpa:7443/pair?code=QFK4M7YD",
      expiresAt: new Date(Date.now() + 300000).toISOString(), qr: MATRIX };
  }
  throw new Error("unexpected call " + method + " " + path);
};
// The canvas answers the way a browser's does; the recorder below is the
// painting the test reads back.
const painted = [];
const ctx = {
  fillStyle: "",
  fillRect: (x, y, w, h) => { painted.push({ x, y, w, h, fill: ctx.fillStyle }); },
};
const root = document.createElement("div");
const show = (el) => root.replaceChildren(el);
const realCreate = document.createElement;
document.createElement = (tag) => {
  const el = realCreate.call(document, tag);
  if (tag === "canvas") el.getContext = () => ctx;
  return el;
};
const ui = { h, api, set: (el, ...kids) => el.replaceChildren(...kids), show, fail: (e) => { throw e; },
  say: () => {}, deviceName: null };
await devicesView(ui);
await new Promise((r) => setTimeout(r, 0));

const button = walk(root).find((c) => c.tagName === "button" && c.textContent === "Show a code");
if (!button) throw new Error("the card offers no way to a code");
button.click();
await new Promise((r) => setTimeout(r, 0));
if (!calls.includes("POST /api/remote/paircode")) throw new Error("the code was never asked for");
// The names field is optional and says so: the address and
// <hostname>.local answer without being typed.
const namesLabel = walk(root).find((c) => c.tagName === "label"
  && (c.textContent || "").includes("Other names"));
if (!namesLabel) throw new Error("the names field does not say it is optional");
if (!(namesLabel.getAttribute("title") || "").includes("always included")) {
  throw new Error("the hover does not say what is included anyway: " + namesLabel.getAttribute("title"));
}
// Every name the listener answers to is shown - typed, address,
// machine - so nothing answers unseen.
const answersCard = walk(root).find((c) => (c.textContent || "").startsWith("This address answers to"));
if (!answersCard) throw new Error("the page does not say what the address answers to");
if (!answersCard.textContent.includes("testmachine.local")) {
  throw new Error("the machine's own name is not shown: " + answersCard.textContent);
}
// The names are separated, not glued: "a.local127.0.0.1b.local" is
// one long word a person cannot read.
const answerText = answersCard.textContent;
if (!/127\.0\.0\.1, testmachine\.local/.test(answerText) && !/testmachine\.local, 127\.0\.0\.1/.test(answerText)) {
  throw new Error("the answers are not comma-separated: " + answerText);
}

const canvases = byTag(root, "canvas");
if (canvases.length !== 1) throw new Error("the card draws " + canvases.length + " canvases, want 1");
const canvas = canvases[0];
if (canvas.getAttribute("width") !== "174" || canvas.getAttribute("height") !== "174") {
  throw new Error("canvas is " + canvas.getAttribute("width") + "x" + canvas.getAttribute("height") +
    ", want (21+2*4)*6 = 174");
}
// A canvas paints nothing a reader can hear, so it carries fallback
// words - and the code beside it is the way in without a camera.
if (!canvas.textContent.includes("type this code")) {
  throw new Error("the canvas says nothing to a reader: " + canvas.textContent);
}
// The pairing address is shown as selectable text under the QR (the
// card used to say "shown above" with nothing above), and the names
// the certificate also covers are offered for the phone that knows
// this machine by one of them.
if (!root.textContent.includes("https://hcc.home.arpa:7443/pair?code=QFK4M7YD")) {
  throw new Error("the pairing address is not shown as text");
}
if (!root.textContent.includes("if your phone knows this machine by name")) {
  throw new Error("the name alternatives are missing");
}
if (!root.textContent.includes("https://testmachine.local:7443/pair?code=QFK4M7YD")) {
  throw new Error("the name alternative URL is missing or wrong: " + root.textContent);
}
// The address itself is not offered twice as a "name".
if ((root.textContent.match(/https:\/\/127\.0\.0\.1:7443/g) || []).length > 1) {
  throw new Error("the address appears as a name alternative too");
}
// No image may fetch what only a session can read: an <img> carries no header.
const imgs = byTag(root, "img");
if (imgs.length !== 0) throw new Error("the card reaches for an image: " + imgs.map((i) => i.getAttribute("src")).join(","));

// The painting: white first, then one black module per dark cell, at the
// quiet-zone offset - (col+4)*6 across, (row+4)*6 down.
if (painted.length === 0) throw new Error("nothing was painted");
if (painted[0].fill !== "#ffffff" || painted[0].w !== 174) throw new Error("the canvas is not washed white first");
const darks = painted.slice(1);
if (darks.some((p) => p.fill !== "#000000" || p.w !== 6 || p.h !== 6)) {
  throw new Error("a module was painted the wrong size or colour");
}
let wantDarks = 0;
for (const r of MATRIX) wantDarks += (r.match(/1/g) || []).length;
if (darks.length !== wantDarks) throw new Error("painted " + darks.length + " modules, the matrix has " + wantDarks);
const at = (r, c) => darks.some((p) => p.x === (c + 4) * 6 && p.y === (r + 4) * 6);
if (!at(0, 0) || !at(0, 6) || !at(6, 6)) throw new Error("the finder corner is not where the matrix says");
if (!at(10, 10)) throw new Error("the lone mid-field module is not where the matrix says");
if (at(0, 7)) throw new Error("a light module was painted dark");
console.log("OK");
`

// TestStoredKeyEye checks the key row of the connection editor: a
// stored key never travels back to the browser (it stays a secret on
// the runner), so while the box is empty the eye would toggle a type
// over nothing - the user read that as a broken button ("in the
// provider detail page the show/hide key button is not working"). The
// eye appears with the first typed character and is gone again with
// the last one.
func TestStoredKeyEye(t *testing.T) {
	runViewTest(t, `
const { keyField } = await import(new URL("__MODELS_JS__"));
const walk = (el, out = []) => {
  for (const c of el.childNodes || []) { out.push(c); walk(c, out); }
  return out;
};
const type = (el) => { for (const fn of el.listeners.input || []) fn({}); };

// A stored key: empty box, a saying placeholder, no eye to click.
const stored = keyField(h, true);
if (!stored.key.hidden && stored.eye.hidden !== true) {
  throw new Error("the eye glows at an empty box that holds nothing");
}
if (!(stored.key.getAttribute("placeholder") || "").includes("never shown again")) {
  throw new Error("the placeholder does not say a stored key stays hidden: " + stored.key.getAttribute("placeholder"));
}
// Typing brings the eye; it toggles the type of what is typed.
stored.key.value = "sk-test";
type(stored.key);
if (stored.eye.hidden !== false) throw new Error("the eye stayed hidden over a typed key");
stored.eye.click();
if (stored.key.type !== "text") throw new Error("the eye did not show the typed key: " + stored.key.type);
stored.eye.click();
if (stored.key.type !== "password") throw new Error("the eye did not hide it again");
// Clearing the box takes the eye away again.
stored.key.value = "";
type(stored.key);
if (stored.eye.hidden !== true) throw new Error("the eye stayed over an empty box");
// A new connection (nothing stored): plain box, eye with the first key.
const fresh = keyField(h, false);
if (fresh.eye.hidden !== true) throw new Error("a fresh box starts with an eye over nothing");
if (fresh.key.getAttribute("placeholder") !== "the key") throw new Error("fresh placeholder: " + fresh.key.getAttribute("placeholder"));
fresh.key.value = "a";
type(fresh.key);
if (fresh.eye.hidden !== false) throw new Error("typing did not bring the eye on a fresh box");
console.log("OK");
`, map[string]string{"MODELS_JS": "models.js"})
}

// TestPolicyPicker checks the network-policy section of the harness
// form: selected policies as chips, and an "Add access" picker whose
// list scrolls instead of the page growing - a hundred policies must
// not become a hundred checkboxes.
func TestPolicyPicker(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const pol = (n, usedBy) => ({ name: "pol" + n, description: "allows thing " + n, hosts: [{ host: "h" + n + ".example", ports: [443] }], usedBy: usedBy || [] });
const many = [];
for (let i = 0; i < 100; i++) many.push(pol(i, i < 7 ? ["some-agent"] : []));
many[0].name = "github"; many[0].description = "git and issues";
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local" } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: many };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
// The page's real set(): optional children as false/null/undefined and
// arrays of nodes.
const appendKids = (el, kids) => {
  for (const c of kids.flat()) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c);
  }
};
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
// The policy picker is the one that opens and closes; the tools picker is
// on the page all the time, so "is the policy picker open" means the one
// inside its host, not any box that happens to look like one.
const openPicker = () => byClass("picker").filter((c) => c.parent && (c.parent.className || "").toString().split(" ").includes("picker-host"));
const button = (text) => walk(root).find((c) => c.tagName === "button" && c.textContent === text) || null;

// Nothing chosen: the quiet line, no grid of a hundred boxes.
if (!root.textContent.includes("Nothing else: the agent cannot reach anything.")) throw new Error("an empty choice is not said quietly");
if (walk(root).filter((c) => c.tagName === "input" && c.attrs.type === "checkbox").length > 20) {
  throw new Error("a hundred policies became a hundred checkboxes");
}
// Open the picker: search box, recently used first, all by name.
button("Add a saved policy").click();
const search = openPicker().length ? walk(openPicker()[0]).find((c) => c.tagName === "input") : null;
if (!search) throw new Error("the picker has no search box");
if (!root.textContent.includes("Recently used")) throw new Error("recently used policies are not offered first");
const rows = byClass("picker-row");
if (rows.length !== 100) throw new Error("the picker shows " + rows.length + " of 100 policies");
if (rows[0].textContent.includes("pol") && !root.textContent.slice(root.textContent.indexOf("Recently used")).includes("pol1 ")) {
  throw new Error("the recent block did not come first");
}
// Search filters by name and description.
search.value = "git";
search.fire("input");
const shown = byClass("picker-row");
if (shown.length !== 1 || !shown[0].textContent.includes("github")) {
  throw new Error("the search for git found " + shown.map((r) => r.textContent).join("|"));
}
// Escape closes the picker.
fireKey("Escape");
if (openPicker().length !== 0) throw new Error("Escape left the picker open");
// Open again and choose by Enter: the first row becomes a chip.
button("Add a saved policy").click();
const s2 = walk(openPicker()[0]).find((c) => c.tagName === "input");
s2.value = "thing 42";
s2.fire("input");
s2.fire("keydown", { key: "Enter", preventDefault: () => {} });
const chosenRow = walk(root).find((c) => c.className && String(c.className).includes("row rule") && walk(c).map((x) => x.textContent || "").join("").includes("h42.example"));
if (!chosenRow) throw new Error("Enter did not choose the first row");
if (!walk(chosenRow).map((c) => c.textContent || "").join("").includes("from policy pol42")) throw new Error("the chosen policy is not named as the source");
if (walk(chosenRow).some((c) => c.tagName === "button" && c.textContent === "Remove")) throw new Error("a policy's host offers a Remove");
// The picker closed with the choice (the form re-rendered).
if (openPicker().length !== 0) throw new Error("the picker stayed open after a choice");
// Taking a policy back off is the Network page's job, and the row says
// so rather than offering a Remove it cannot honour.
const src = walk(chosenRow).find((c) => ((c.getAttribute && c.getAttribute("title")) || "").includes("Network page"));
if (!src) throw new Error("the policy row does not say where to change it");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolsPicker checks the tools section of the harness form (ADR-0026):
// the chosen tools as removable chips, the search asking the runner rather
// than filtering a list the page already has, and the one plain line the
// form shows when the runner's mirror is not answering.
func TestToolsPicker(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
// What the runner offers. The picker must ask for it; it has no list here.
const asked = [];
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: { "claude-code": ["git@2.47-r0"] } } }];
  if (path.startsWith("/api/runners/local/tools/available")) {
    asked.push(path);
    const q = new URL("http://x" + path).searchParams.get("q") || "";
    // The runner's order puts tree-doc before tree on purpose: the picker
    // must put the exact match first whatever order the answer came in.
    const all = ["tree-doc", "tree", "git", "make"];
    return { names: all.filter((n) => n.startsWith(q)), mirror: "ok" };
  }
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const text = () => root.textContent || "";

// Mounting asks the runner once, so the mirror's state is known, but an
// empty query shows the hint, not the whole mirror (hcc-qkxf).
await settle(); await settle();
if (asked.length === 0) throw new Error("the picker never asked the runner what it can offer");
// Three kinds of row share a class: a name the runner offered and can be
// added (picker-add), one already installed (picker-added), and the one
// row that adds whatever was typed (picker-free). Counting them together
// would hide whether the suggestion list is right, so each is counted on
// its own.
const rows = () => byClass("picker-add");
const freeRows = () => byClass("picker-free");
if (rows().length !== 0) throw new Error("an empty query shows " + rows().length + " rows, want the hint");
if (!text().includes("Type a name to search")) throw new Error("an empty query does not say what to do");
// The chosen block says what it is, even when it is empty.
if (!text().includes("Installed in this sandbox (0)")) throw new Error("the chosen block is not labelled");
if (!text().includes("No tools yet. Search above or start from a set.")) throw new Error("an empty choice does not say how to fill it");
if (!text().includes("Start from a set")) throw new Error("the sets are not offered");
// The search comes first, then the sets, then what is installed: the box a
// person reaches for to add a tool is at the top of the section.
const order = walk(root);
const iPicker = order.findIndex((c) => (c.className || "").toString().split(" ").includes("picker"));
const iSets = order.findIndex((c) => (c.className || "").toString().split(" ").includes("tool-sets"));
const iChosen = order.findIndex((c) => (c.className || "").toString().split(" ").includes("tool-chosen"));
if (!(iPicker >= 0 && iPicker < iSets && iSets < iChosen)) {
  throw new Error("the tools section order is wrong: picker=" + iPicker + " sets=" + iSets + " chosen=" + iChosen);
}

// Typing asks the runner again, with the prefix, and waits before it does.
const search = walk(byClass("picker")[0]).find((c) => c.tagName === "input");
search.value = "tree";
search.fire("input");
if (asked.length !== 1) throw new Error("typing asked the runner " + (asked.length - 1) + " more times at once");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (asked.length !== 2) throw new Error("the typed prefix was never searched for");
if (!asked[1].includes("q=tree")) throw new Error("the search did not carry the prefix: " + asked[1]);
// Both matches show, and the exact name comes first, highlighted: the
// runner listed tree-doc first, but what the person typed is tree.
if (rows().length !== 2) throw new Error("the search for tree shows " + rows().length + " rows");
if (rows()[0].getAttribute("data-tool") !== "tree") throw new Error("the exact match is not first: " + rows()[0].textContent);
if (!byClass("picker-exact").includes(rows()[0])) throw new Error("the exact match is not highlighted");
if (!rows().some((r) => r.getAttribute("data-tool") === "tree-doc")) throw new Error("tree-doc is missing from the results");
// The mirror is answering, so the names it listed are the names that can be
// installed: "tree" is offered as a match and as nothing else.
if (freeRows().length !== 0) throw new Error("a prefix offers " + freeRows().length + " typed names although the mirror is answering");

// Enter adds the exact match - not the first name the runner listed, which
// is tree-doc and used to be what Enter grabbed (hcc-qkxf).
search.fire("keydown", { key: "Enter", preventDefault: () => {} });
if (!text().includes("Installed in this sandbox (1)")) throw new Error("Enter did not add the exact match");
if (!text().includes("tree added")) throw new Error("the add is not said out loud");
if (!byClass("tool-remove").some((b) => b.getAttribute("aria-label") === "Remove tree")) throw new Error("the chosen tool has no Remove button");
if (search.value !== "") throw new Error("the search box kept the typed name");
if (!text().includes("Type a name to search")) throw new Error("after adding, the box does not show its hint");

// Searching the chosen name again shows it, marked as added, instead of
// hiding it - this is the bug where tree "vanished" (hcc-qkxf).
search.value = "tree";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
const added = byClass("picker-added");
if (added.length !== 1 || !added[0].textContent.includes("tree")) throw new Error("the chosen tool is hidden from its own search");
if (rows().some((r) => r.getAttribute("data-tool") === "tree")) throw new Error("the chosen tool is offered as if it could be added again");
if (!rows().some((r) => r.getAttribute("data-tool") === "tree-doc")) throw new Error("tree-doc went missing from the results");

// Taking it off puts it back in the list.
byClass("tool-remove").find((b) => b.getAttribute("aria-label") === "Remove tree").click();
if (!text().includes("Installed in this sandbox (0)")) throw new Error("taking the tool off did not empty the chosen block");
if (!text().includes("No tools yet. Search above or start from a set.")) throw new Error("an emptied choice does not say how to fill it");
search.value = "tree";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (!rows().some((r) => r.getAttribute("data-tool") === "tree")) throw new Error("taking a tool off did not offer it again");

// The version the runner reported shows beside the name.
search.value = "git";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (!text().includes("git (2.47)")) throw new Error("the version the runner reported is not shown");

// A name the runner does not list cannot be added while its mirror is
// answering, and the box must say so rather than sit there empty.
search.value = "nosuchtool";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (rows().length !== 0) throw new Error("a name the runner does not list still shows " + rows().length + " matches");
if (freeRows().length !== 0) throw new Error("a name the runner does not list can be added although the mirror is answering");
if (!text().includes("Nothing the runner lists matches nosuchtool.")) throw new Error("an unmatched name is not explained");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolSets checks that a set is only a way to type several names at
// once: it adds rows in the chosen block, and the harness stores the tools and never
// the set it came from.
func TestToolSets(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
// The last document the form asked the server to encode: what the harness
// would actually store.
const encoded = [];
const api = async (method, path, body) => {
  if (path === "/api/harness/encode") { encoded.push(body.doc); return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } }; }
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path.startsWith("/api/runners/local/tools/available")) return { names: [], mirror: "none" };
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const text = () => root.textContent || "";
const setBtn = (name) => byClass("chip").find((c) => (c.textContent || "").startsWith(name));
const stored = () => JSON.stringify(encoded[encoded.length - 1].spec.permissions.tools || {});

await settle(); await settle();

// The sets are offered before anything is chosen, and say what they do.
if (!text().includes("Start from a set")) throw new Error("no sets are offered");
if (!setBtn("C toolchain")) throw new Error("the C toolchain set is not offered");
if (!text().includes("· Add")) throw new Error("a set button does not say it adds");

// Choosing one adds its tools as rows in the chosen block, each with a
// Remove button of its own.
const has = (n) => byClass("tool-remove").some((b) => b.getAttribute("aria-label") === "Remove " + n);
const count = () => byClass("tool-remove").length;
setBtn("C toolchain").click();
for (const n of ["gcc", "g++", "make", "musl-dev"]) {
  if (!has(n)) throw new Error("the C toolchain set did not add " + n);
}

// The harness stores the tools and never the set they came from.
if (stored().includes("C toolchain")) throw new Error("the harness stored the set, not just its tools: " + stored());
if (!stored().includes('"gcc"') || !stored().includes('"make"')) throw new Error("the tools were not stored: " + stored());

// Taking one of its tools off and choosing the set again puts that one back
// and does not add the three that are still there.
byClass("tool-remove").find((b) => b.getAttribute("aria-label") === "Remove make").click();
if (count() !== 3) throw new Error("taking make off left " + count() + " tools, want 3");
setBtn("C toolchain").click();
if (!has("make")) throw new Error("choosing the set again did not put make back");
if (count() !== 4) throw new Error("choosing the set again added " + count() + " tools, want 4");

// A set whose tools are all chosen is not offered; one still missing is.
if (!setBtn("Python")) throw new Error("a set with nothing chosen is not offered");
setBtn("Python").click();
setBtn("Node").click();
// gcc, g++, make, musl-dev, then python3 and py3-pip, then nodejs and npm.
if (count() !== 8) throw new Error("the three sets left " + count() + " tools, want 8");
const node = byClass("chip").find((c) => (c.textContent || "").startsWith("Node"));
if (node) throw new Error("a set that is fully chosen is still offered");

// The Go set is back (ADR-0027): go is community's and git and make are
// main's, so the set crosses repositories, which is why a package carries
// the repository its own index named.
if (!setBtn("Go development")) throw new Error("the Go set is not offered");
setBtn("Go development").click();
for (const n of ["go", "git", "make"]) {
  if (!has(n)) throw new Error("the Go set did not add " + n);
}
// make is already chosen from the C toolchain, so the set adds go and git
// and leaves make alone: 8 + 2.
if (count() !== 10) throw new Error("the Go set left " + count() + " tools, want 10");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolsPickerWhenTheMirrorIsDown: a runner whose mirror is not
// answering still lists its own tools, and says so in one plain line
// rather than failing the whole section.
func TestToolsPickerWhenTheMirrorIsDown(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: { "claude-code": ["git@2.47-r0"] } } }];
  if (path.startsWith("/api/runners/local/tools/available")) return { names: ["git"], mirror: "unreachable" };
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
await settle(); await settle();
// The page says in one line that the mirror is not answering, before
// anyone types: the state is about the runner, not about a search.
const text = root.textContent || "";
if (!text.includes("Only the tools this runner's own image carries are listed")) {
  throw new Error("the page does not say the mirror is not answering: " + text.slice(0, 400));
}
// The tools it does have are offered when searched for...
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const search = walk(byClass("picker")[0]).find((c) => c.tagName === "input");
search.value = "git";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (!walk(root).some((c) => c.tagName === "button" && (c.textContent || "").includes("git"))) {
  throw new Error("a mirror that is down took the runner's own tools away");
}

// With the listing incomplete, a name the runner did not list can still be
// added: the run is what checks it, and hiding the field would hide that
// failure instead of showing it.
search.value = "nosuchtool";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
const free = byClass("picker-free")[0];
if (!free || !free.textContent.includes("Add nosuchtool")) {
  throw new Error("with the mirror down a typed name offers no way to add it");
}
free.click();
if (!(root.textContent || "").includes("nosuchtool")) throw new Error("the typed name was not added");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolsPickerWhenOneRepositoryIsDown: a runner fetching from main and
// community whose community does not answer still offers what main carries
// (ADR-0027). Saying the mirror is not answering would be wrong - it is
// answering for most of what it has - and saying nothing would leave the
// owner wondering where go went.
func TestToolsPickerWhenOneRepositoryIsDown(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path.startsWith("/api/runners/local/tools/available")) return { names: ["git", "make"], mirror: "partial" };
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
await settle(); await settle();
// The page says only some of them are missing, before anyone types: the
// state is about the runner, not about a search.
const text = root.textContent || "";
if (!text.includes("Some of this runner's package repositories did not answer")) {
  throw new Error("the page does not say a repository is missing: " + text.slice(0, 400));
}
if (text.includes("its package mirror is not answering")) {
  throw new Error("the page calls a partly answering mirror down: " + text.slice(0, 400));
}
// What the answering repository carries is still offered when searched
// for...
const search = walk(byClass("picker")[0]).find((c) => c.tagName === "input");
search.value = "git";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (!walk(root).some((c) => c.tagName === "button" && (c.textContent || "").includes("git"))) {
  throw new Error("a repository that is down took the others' tools away");
}
// A name only the missing repository carries can still be typed: the run is
// what checks it.
search.value = "go";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
const free = byClass("picker-free")[0];
if (!free || !free.textContent.includes("Add go")) {
  throw new Error("with a repository down a typed name offers no way to add it");
}
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolsPickerWhenNoMirrorIsConfigured: a runner whose runner.yaml
// names no mirror at all (an install set up before on-demand tools, or
// one whose setup lost the keys) is not a mirror that is down. Saying
// "not answering" sends the owner looking at the network; the fact is the
// setup, and the fix is different (hcc-l8zw). A typed name can never
// resolve without a mirror, so it is not offered.
func TestToolsPickerWhenNoMirrorIsConfigured(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: { "claude-code": ["git@2.47-r0"] } } }];
  if (path.startsWith("/api/runners/local/tools/available")) return { names: ["git"], mirror: "none" };
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (cls) => walk(root).filter((c) => (c.className || "").toString().split(" ").includes(cls));
await settle(); await settle();
// The page says the mirror is not configured, not that it is down, before
// anyone types: the state is about the runner, not about a search.
const text = root.textContent || "";
if (!text.includes("has no package mirror configured")) {
  throw new Error("the page does not say the mirror is unconfigured: " + text.slice(0, 400));
}
if (text.includes("its package mirror is not answering")) {
  throw new Error("the page calls an unconfigured mirror down: " + text.slice(0, 400));
}
// The catalog's tools are still offered when searched for...
const search = walk(byClass("picker")[0]).find((c) => c.tagName === "input");
search.value = "git";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (!walk(root).some((c) => c.tagName === "button" && (c.textContent || "").includes("git"))) {
  throw new Error("a missing mirror took the runner's own tools away");
}
// A typed name can never resolve without a mirror: it is not offered.
search.value = "nosuchtool";
search.fire("input");
await new Promise((r) => setTimeout(r, 400));
await settle();
if (byClass("picker-free").length !== 0) {
  throw new Error("a typed name is offered although no mirror could ever resolve it");
}
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestToolsPickerWhenTheMirrorWasNeverAsked: a configured mirror this
// runner has not contacted yet is not "not answering" either - calling a
// mirror that was never asked unreachable would be a lie (the runner's
// own words for this state).
func TestToolsPickerWhenTheMirrorWasNeverAsked(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: { "claude-code": ["git@2.47-r0"] } } }];
  if (path.startsWith("/api/runners/local/tools/available")) return { names: ["git"], mirror: "untried" };
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: [],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" }, spec: { runtime: "claude-code", prompt: "hi" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const settle = () => new Promise((r) => setTimeout(r, 0));
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
await settle(); await settle();
const text = root.textContent || "";
if (!text.includes("has not been asked yet")) {
  throw new Error("the page does not say the mirror was never asked: " + text.slice(0, 400));
}
if (text.includes("its package mirror is not answering")) {
  throw new Error("the page calls an unasked mirror down: " + text.slice(0, 400));
}
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestRunnersLocalFirst checks the runners page's order and the one card
// for this Mac: its runner comes first and the others by name; while it
// is not ready a setup card stands in its place; once ready, its card
// carries the setup's own buttons.
func TestRunnersLocalFirst(t *testing.T) {
	runViewTest(t, `
const { arrangeRunners, localParts } = await import(new URL("__LOCAL_JS__"));
const sock = "/Users/x/Library/Application Support/hcc/local/runner.sock";
const list = [
  { name: "zeta", ssh: "zeta" },
  { name: "local", socket: sock },
  { name: "alpha", ssh: "alpha" },
  { name: "hand-added", socket: "/elsewhere.sock" },
];
const names = (rs) => rs.map((r) => r.name).join(",");
const v = (over) => Object.assign({ socket: sock, ready: true, registered: true, answering: true,
  images: true, config: true, setup: { running: false, finished: false, steps: [] } }, over);

// Ready: one card for this Mac, first; the rest by name.
let a = arrangeRunners(list, v({}), true);
if (names(a.runners) !== "local,alpha,hand-added,zeta" || a.setup) throw new Error("ready order: " + names(a.runners) + " setup=" + a.setup);
// Not ready: the setup card takes the first place, the runner card goes.
a = arrangeRunners(list, v({ ready: false }), false);
if (names(a.runners) !== "alpha,hand-added,zeta" || !a.setup) throw new Error("setup order: " + names(a.runners));
// A computer that cannot run local agents: plain order by name.
a = arrangeRunners(list, null, false);
if (names(a.runners) !== "alpha,hand-added,local,zeta" || a.setup) throw new Error("unsupported order: " + names(a.runners));
// No runner at all yet: still the setup card.
if (!arrangeRunners([], v({ ready: false, registered: false }), false).setup) throw new Error("no setup card on an empty list");

const ui = { h, api: async () => ({}), fail: () => {}, say: () => {} };
const text = (nodes) => nodes.filter(Boolean).map((n) => n.textContent).join(" ");
// Ready: the card gets Check for updates and Stop the runner, no setup text.
let p = localParts(ui, v({}), () => {});
if (!p.ready || text(p.actions) !== "Check for updates Stop the runner" || text(p.body) !== "") {
  throw new Error("ready parts: " + text(p.actions) + " | " + text(p.body));
}
// Never set up: the setup text and its button.
p = localParts(ui, v({ ready: false, registered: false, answering: false, images: false, config: false }), () => {});
if (p.ready || !text(p.body).includes("Set up this Mac")) throw new Error("setup parts: " + text(p.body));
// Set up but stopped: Start the runner.
p = localParts(ui, v({ ready: false, answering: false }), () => {});
if (p.ready || !text(p.body).includes("Start the runner")) throw new Error("stopped parts: " + text(p.body));
// The phone face offers no button at all - the remote listener refuses
// those writes - only the plain line saying where the act happens.
const pui = { h, api: async () => ({}), fail: () => {}, say: () => {}, remote: true };
p = localParts(pui, v({ ready: false, answering: false }), () => {});
if (p.ready || text(p.body).includes("Start the runner") || text(p.actions) !== "") {
  throw new Error("the phone still offers a button: " + text(p.body) + " | " + text(p.actions));
}
if (!text(p.body).includes("started from your computer")) throw new Error("the phone does not say where the runner is started: " + text(p.body));
p = localParts(pui, v({}), () => {});
if (text(p.actions) !== "") throw new Error("the phone still offers the ready-state buttons");
console.log("OK");
`, map[string]string{"LOCAL_JS": "local.js"})
}

// TestRemoveOwnDevice checks the unpairing act the phone's menu and the
// Devices page share: it asks first, and only a yes revokes the token
// on the server, clears the local copy and lands the page.
func TestRemoveOwnDevice(t *testing.T) {
	runViewTest(t, `
const { removeOwnDevice } = await import(new URL("__DEVICES_JS__"));
const dialogs = [];
globalThis.onShowModal = (d) => { dialogs.push(d); };
const last = () => dialogs[dialogs.length - 1];
const btns = (d) => d.childNodes[1].childNodes;
const removed = [];
globalThis.localStorage = { removeItem: (k) => removed.push(k) };
const posted = [];
const api = async (method, path) => { posted.push(method + " " + path); return {}; };
const ui = { h, api, say: () => {}, fail: () => {} };
const tick = () => new Promise((r) => setTimeout(r, 0));
let landed = 0;

// No: nothing happens at all.
let p = removeOwnDevice(ui, "phone", () => { landed++; });
await tick();
if (!last() || !last().textContent.includes("Remove this device")) throw new Error("unpairing did not ask");
btns(last())[1].click();
await p;
if (posted.length || removed.length || landed) throw new Error("answering no still unpairs: " + posted.join(" | "));

// Yes: the token goes on the server, the local copy with it, and the page lands.
p = removeOwnDevice(ui, "phone", () => { landed++; });
await tick();
btns(last())[0].click();
await p;
if (!posted.includes("DELETE /api/devices/phone")) throw new Error("the token was not revoked: " + posted.join(" | "));
if (!removed.includes("hcc-device-token")) throw new Error("the local token stayed");
if (landed !== 1) throw new Error("the page did not land");
console.log("OK");
`, map[string]string{"DEVICES_JS": "devices.js"})
}

// TestShellAccountLabel checks the shell's account button wears the
// phone face's word once the app knows which face it is on: "Remove
// this device" with its own sentence, and back to "Log out" for a
// browser - with one tip bubble throughout.
func TestShellAccountLabel(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const mount = document.createElement("div");
const shell = mountShell({ h, api: async () => ({}), fmtTime: (s) => String(s), onKill: () => {}, onLogout: () => {}, homeTitle: () => "Agents" }, mount);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const btn = walk(mount).find((c) => c.id === "logout");
if (!btn) throw new Error("no account button in the shell");
// The words live in the row's own span, beside the glyph: the label is
// found by class, not by position.
const label = () => btn.querySelector(".account-menu-label");
const bubbles = () => walk(btn).filter((c) => c.className === "tip");
if (!label() || label().textContent !== "Log out") throw new Error("the shell starts with the wrong word: " + (label() && label().textContent));
if (bubbles().length !== 1) throw new Error("the tip bubble is missing");
shell.setAccountLabel(true);
if (label().textContent !== "Remove this device") throw new Error("the phone word did not arrive: " + label().textContent);
if (btn.getAttribute("title") !== "Unpair this device: it will have to pair again.") throw new Error("the phone sentence did not arrive: " + btn.getAttribute("title"));
if (bubbles().length !== 1 || bubbles()[0].textContent !== "Unpair this device: it will have to pair again.") throw new Error("the tip bubble did not follow");
shell.setAccountLabel(false);
if (label().textContent !== "Log out") throw new Error("the browser word did not come back");
if (bubbles().length !== 1) throw new Error("a second bubble stacked up");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellBarTitles checks the top bar names the page you are on: the
// breadcrumb carries the current page (and, for a trail, marks the last
// piece as here), and the moon button switches the theme and back.
func TestShellBarTitles(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const mount = document.createElement("div");
const shell = mountShell({ h, api: async () => ({}), fmtTime: (s) => String(s), onKill: () => {}, onLogout: () => {}, homeTitle: () => "Agents" }, mount);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const crumbs = find(mount, ".crumbs");
if (!crumbs) throw new Error("the top bar has no breadcrumb");
shell.setBreadcrumb([{ label: "Dashboard" }]);
if (crumbs.textContent !== "Dashboard") throw new Error("the crumb says " + crumbs.textContent);
// A trail joins with separators; the last piece is the page you are on.
shell.setBreadcrumb([{ label: "Runners" }, { label: "local" }]);
if (!crumbs.textContent.includes("Runners") || !crumbs.textContent.includes("local")) {
  throw new Error("the trail lost a piece: " + crumbs.textContent);
}
const here = walk(crumbs).filter((c) => (c.className || "").includes("crumb-here"));
if (here.length !== 1 || here[0].textContent !== "local") throw new Error("the last crumb is not marked as the current page");
// The theme button switches the theme and back, on <html data-theme>.
const theme = find(mount, ".theme");
if (!theme) throw new Error("the top bar has no theme button");
const before = document.documentElement.dataset.theme;
theme.click();
if (document.documentElement.dataset.theme === before) throw new Error("the theme button did not switch the theme");
theme.click();
if (document.documentElement.dataset.theme !== before) throw new Error("the theme button did not switch back");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestPaletteKeyboard walks the ⌘K palette the way a keyboard user does: the
// shortcut opens it with the caret in the field, the arrows walk the hits
// with the mark on one and wrap at the ends, Enter follows the marked hit, a
// fresh query puts the mark back on the first, and a query nothing matches
// says so in words instead of showing an empty list. It also pins the
// palette's shape: a head per group, every agent findable with no silent
// cap, the account pages in, the status dot on an agent's row, and the
// keyboard footer under the list.
func TestPaletteKeyboard(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const mount = document.createElement("div");
const ago = (ms) => new Date(Date.now() - ms).toISOString();
// One agent in each state the sidebar's fold sorts by: waiting, running,
// an agent with no status but a finished run (the mock's "summarizer"),
// plain idles, and one scheduled for later with nothing to sort it by.
const AGENTS = [
  { name: "waiting-one", status: "needs_you" },
  { name: "summarizer", runner: "pve1", job: "j4", jobState: "succeeded", finished: ago(3 * 3600e3) },
  ...Array.from({ length: 15 }, (_, i) => ({ name: "scout-" + i, status: i === 0 ? "running" : "idle" })),
  { name: "later-one", status: "scheduled", nextRun: ago(-6 * 3600e3) },
];
const shell = mountShell({ h, api: async () => ({ agents: AGENTS, errors: {} }), fmtTime: (s) => String(s), onKill: () => {}, onLogout: () => {} }, mount);
await shell.refreshAgents();
for (let i = 0; i < 100 && !shell.agentsNow(); i++) await new Promise((r) => setTimeout(r, 0));
if (!shell.agentsNow()) throw new Error("the shell never loaded its agents");
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const fire = (el, kind, ev) => { for (const fn of el.listeners[kind] || []) fn(Object.assign({ preventDefault() {} }, ev)); };
const dlg = walk(mount).find((c) => c.tagName === "dialog");
if (!dlg) throw new Error("the palette dialog is not in the document");
// The shortcut opens it, and the caret lands in the field.
fire(document, "keydown", { key: "k", metaKey: true });
if (!dlg.open) throw new Error("the palette did not open on the shortcut");
const field = () => walk(dlg).find((c) => c.tagName === "input");
if (document.activeElement !== field()) throw new Error("the palette field did not take the caret");
const rows = () => walk(dlg).filter((c) => (c.className || "").includes("palette-row"));
if (!rows().length) throw new Error("the open palette lists nothing");
// The palette wears the sidebar's shape: a head per group, in order.
const heads = () => walk(dlg).filter((c) => (c.className || "").includes("palette-head")).map((c) => c.textContent);
if (heads().join(",") !== "Pages,Agents,Account") throw new Error("the palette heads are " + heads().join(","));
// Every agent is findable: no silent cap between the sidebar and the list.
const agentRows = () => rows().filter((r) => String(r.getAttribute("href") || "").startsWith("#/agent/"));
if (agentRows().length !== AGENTS.length) throw new Error("the palette lists " + agentRows().length + " of " + AGENTS.length + " agents");
// And in the sidebar's order: waiting, running, then the rest newest
// first, with the agents nothing can sort by last.
const wantOrder = ["waiting-one", "scout-0", "summarizer",
  ...Array.from({ length: 14 }, (_, i) => "scout-" + (i + 1)), "later-one"];
const gotOrder = agentRows().map((r) => r.textContent.trim());
if (gotOrder.join(",") !== wantOrder.join(",")) throw new Error("the palette's agents are in the wrong order: " + gotOrder.join(","));
// The account pages are jumps like the others, and the password page wears
// its new name here too.
const hrefs = rows().map((r) => String(r.getAttribute("href") || ""));
if (!hrefs.includes("#/devices") || !hrefs.includes("#/signin-settings")) throw new Error("the palette has no Devices or the password page");
const secRow = rows().find((r) => String(r.getAttribute("href") || "") === "#/signin-settings");
if (!secRow || !secRow.textContent.includes("Password & sessions")) throw new Error("the palette does not name the password page");
// An agent's row wears its status dot, as the sidebar's does.
const dotOf = (r) => walk(r).find((c) => (c.className || "").split(" ").includes("dot"));
const scout0 = rows().find((r) => String(r.getAttribute("href") || "") === "#/agent/scout-0");
if (!scout0) throw new Error("the running agent has no palette row");
const d0 = dotOf(scout0);
if (!d0 || !String(d0.className).split(" ").includes("g")) throw new Error("the running agent's row wears no green dot");
// The footer names the keys, under the list.
const foot = walk(dlg).find((c) => (c.className || "").includes("palette-foot"));
if (!foot || foot.textContent !== "↑↓ to move · Enter to open · Esc to close") throw new Error("the palette has no keyboard footer");
const marked = () => rows().findIndex((r) => (r.className || "").split(" ").includes("sel"));
if (marked() !== 0) throw new Error("the first hit does not wear the mark");
// The arrows walk the hits and wrap; the mark is a class on the row.
fire(field(), "keydown", { key: "ArrowDown" });
if (marked() !== 1) throw new Error("ArrowDown did not move the mark to the second hit");
fire(field(), "keydown", { key: "ArrowUp" });
if (marked() !== 0) throw new Error("ArrowUp did not bring the mark back");
fire(field(), "keydown", { key: "ArrowUp" });
if (marked() !== rows().length - 1) throw new Error("ArrowUp did not wrap to the last hit");
// Enter follows the marked hit and closes the palette.
fire(field(), "keydown", { key: "Enter" });
if (dlg.open) throw new Error("Enter did not follow the marked hit");
// The other hand's shortcut opens it again; a fresh query puts the mark
// back on the first hit, and a query nothing matches says so in words.
fire(document, "keydown", { key: "k", ctrlKey: true });
if (!dlg.open) throw new Error("Ctrl+K did not open the palette");
const input = field();
input.value = "run";
fire(input, "input", {});
if (marked() !== 0) throw new Error("a fresh query did not reset the mark");
fire(input, "keydown", { key: "ArrowDown" });
if (marked() !== 1) throw new Error("the marked hit did not move on the second opening");
input.value = "zzz";
fire(input, "input", {});
if (!walk(dlg).some((c) => c.tagName === "p" && c.textContent === "Nothing matches.")) {
  throw new Error("the empty palette does not say nothing matches");
}
if (rows().length) throw new Error("the empty palette still lists rows");
// Escape closes the palette, typed in or not: the page owns the key
// because a browser build does not always run the dialog's own cancel.
fire(document, "keydown", { key: "Escape" });
if (dlg.open) throw new Error("Escape did not close the palette");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellGroupsAndAccountMenu checks the grouped sidebar and the account
// menu: the group names are caps in order, the account button opens a menu
// holding the face and the rows (Devices / Preferences / Password & sessions
// / Dark mode / Log out, each a glyph and its words), the menu closes on
// Escape and on a press outside it, the Dark mode row switches the theme
// like the top bar's button, the word "Sign-in" is gone from the shell, and
// device mode trims the sidebar to the reduced set (the setup and
// observability groups go, the agents fold stays). The computer asks for
// the dark face, so the "system" theme starts on it and the row checked.
func TestShellGroupsAndAccountMenu(t *testing.T) {
	runViewTest(t, `
globalThis.matchMedia = () => ({ matches: true, addEventListener: () => {}, addListener: () => {} });
const { mountShell } = await import(new URL("__SHELL_JS__"));
const hasClass = (el, cls) => String(((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""))).split(/\s+/).includes(cls);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const mount = document.createElement("body");
const shell = mountShell({ h, api: async () => ({ agents: [], errors: {} }), fmtTime: (s) => String(s), onKill: () => {}, onLogout: () => {} }, mount);
const sidebar = find(mount, ".sidebar");
// The group names are small grey caps, in order.
const groups = walk(sidebar).filter((c) => hasClass(c, "nav-group")).map((c) => c.textContent);
if (groups.join(",") !== "AGENTS,SETUP,OBSERVABILITY") throw new Error("the groups are " + groups.join(","));
// The account button opens the menu: the face at the top, then the rows.
const account = find(sidebar, ".account");
if (!account) throw new Error("there is no account button");
const menu = find(sidebar, ".account-menu");
if (!menu || menu.hidden !== true) throw new Error("the account menu starts open");
account.click();
if (menu.hidden !== false) throw new Error("the account button does not open the menu");
// The header block wears the foot's face: the name and the role.
if (!hasText(menu, "Owner")) throw new Error("the menu header does not wear the role");
// Every row is a glyph and its words: Devices, Preferences, Password &
// sessions, Dark mode, Log out. Nobody signs in to a control center they
// are already signed in to, so the word "Sign-in" is gone from the shell.
const fire = (el, kind, ev) => { for (const fn of el.listeners[kind] || []) fn(Object.assign({ preventDefault() {} }, ev)); };
for (const word of ["Devices", "Preferences", "Password & sessions", "Dark mode", "Log out"]) {
  const row = walk(menu).find((c) => hasClass(c, "account-menu-item") && hasText(c, word));
  if (!row) throw new Error("the menu has no " + word + " row");
  if (!walk(row).some((c) => hasClass(c, "account-menu-ico"))) throw new Error("the " + word + " row has no icon");
}
if (mount.textContent.includes("Sign-in")) throw new Error("the shell still says Sign-in");
// Escape closes the menu, one level at a time, and the focus comes back
// to the button that opened it.
fire(document, "keydown", { key: "Escape" });
if (menu.hidden !== true) throw new Error("Escape did not close the account menu");
if (document.activeElement !== account) throw new Error("Escape did not return the focus");
// A press outside the account's box closes the menu; a press on the box
// itself does not fight the button's own toggle.
account.click();
fire(document, "click", { target: find(mount, ".bar") });
if (menu.hidden !== true) throw new Error("an outside click did not close the menu");
account.click();
fire(document, "click", { target: account });
if (menu.hidden !== false) throw new Error("a click inside the account box closed the menu");
// The Dark mode row is the top bar's button in another door: one act, and
// the switch is on when the dark theme is on.
const themeRow = menu.querySelector(".account-theme");
if (!themeRow || themeRow.getAttribute("aria-checked") !== "true") throw new Error("the dark theme does not start checked");
themeRow.click();
if (document.documentElement.dataset.theme !== "light") throw new Error("the theme row did not switch the theme");
if (themeRow.getAttribute("aria-checked") !== "false") throw new Error("the switch did not follow the theme");
themeRow.click();
if (document.documentElement.dataset.theme !== "graphite") throw new Error("the theme row did not switch back");
// Device mode trims the sidebar: SETUP and OBSERVABILITY go, the fold stays.
shell.setDeviceMode(true);
const hidden = walk(sidebar).filter((c) => (hasClass(c, "nav-group") || hasClass(c, "nav-item")) && c.hidden === true).map((c) => c.textContent);
if (!hidden.some((x) => x.includes("Runners")) || !hidden.some((x) => x.includes("Dashboard"))) {
  throw new Error("device mode did not hide the setup and observability groups: " + hidden.join("/"));
}
if (find(sidebar, ".nav-fold-box").hidden === true) throw new Error("device mode hid the agents fold");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestShellTopBarKeepsStopAll checks the emergency control: Stop all sits on
// the top bar - on screen at every width, never inside the menu or the
// sidebar - it is the only kill switch, and it reaches the kill action.
func TestShellTopBarKeepsStopAll(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
let killed = 0;
const mount = document.createElement("body");
mountShell({ h, api: async () => ({}), fmtTime: (s) => String(s), onKill: () => { killed++; } }, mount);
const bar = find(mount, ".bar");
const stop = find(mount, "#stop-all");
if (!stop) throw new Error("there is no Stop all");
if (walk(bar).indexOf(stop) < 0) throw new Error("Stop all is not on the bar");
const sidebar = find(mount, ".sidebar");
if (walk(sidebar).indexOf(stop) >= 0) throw new Error("Stop all is inside the sidebar");
const switches = walk(mount).filter((c) => c.getAttribute && c.getAttribute("id") === "stop-all");
if (switches.length !== 1) throw new Error("there are " + switches.length + " kill switches, want 1");
stop.click();
stop.click();
if (killed !== 2) throw new Error("Stop all did not reach the kill action: " + killed);
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestRouterRedirectsOldSettings checks the old addresses still land on a
// real page: the Settings hub and its sub-routes redirect to the new places,
// and a prototype name under settings falls back instead of crashing.
func TestRouterRedirectsOldSettings(t *testing.T) {
	runViewTest(t, `
const { resolveRoute } = await import(new URL("__ROUTER_JS__"));
const calls = [];
const views = {
  redirect: (h) => calls.push("redirect " + h),
  notFound: () => calls.push("notFound"),
};
const at = (hash) => { calls.length = 0; resolveRoute(hash, views); return calls.join(";"); };
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + want); };
// The Settings hub is gone; old bookmarks land on the new pages.
eq(at("#/settings"), "redirect #/runners", "the bare hub");
eq(at("#/settings/runners"), "redirect #/runners", "settings runners");
eq(at("#/settings/models"), "redirect #/models", "settings models");
eq(at("#/settings/network"), "redirect #/network", "settings network");
eq(at("#/settings/credentials"), "redirect #/credentials", "settings credentials");
eq(at("#/settings/tools"), "redirect #/tools", "settings tools");
eq(at("#/settings/agents"), "redirect #/agents", "settings agents");
eq(at("#/settings/runs"), "redirect #/runs", "settings runs");
eq(at("#/settings/devices"), "redirect #/devices", "settings devices");
eq(at("#/settings/signin-settings"), "redirect #/signin-settings", "settings sign-in");
// A prototype name under settings is not a page: it falls back, not a crash.
eq(at("#/settings/toString"), "redirect #/runners", "a prototype name under settings");
// The other moved front pages still redirect. (#/harnesses is no longer one:
// it is the Harnesses catalogue now, and TestRouterDispatch checks it.)
eq(at("#/jobs"), "redirect #/agents", "the old jobs page");
eq(at("#/usage"), "redirect #/dashboard", "the old usage page");
console.log("OK");
`, map[string]string{"ROUTER_JS": "router.js"})
}

// TestFormMCPTools checks the MCP server row's "Allowed tools" field:
// an empty field says every tool (and keeps the key out of the data, so
// the YAML stays what one would type by hand), a typed list lands in the
// document as a list of names, and a server decoded with a list shows
// the list back.
func TestFormMCPTools(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
let doc = { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" },
  spec: { runtime: "claude-code", prompt: "hi", mcp: { servers: [
    { name: "notes", url: "https://mcp.example.com/mcp" },
    { name: "ghost" },
    { name: "github", tools: ["search", "read_file"] },
  ] } } };
let CAT = [];
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local" } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/mcp-servers") return { servers: CAT };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; }, say: () => {}, runDialog: () => {}, checkBlock: () => [] };
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const mcpCard = () => walk(root).find((c) => c.tagName === "h3" && (c.textContent || "").startsWith("MCP servers")).parent;
const rows = () => walk(mcpCard()).filter((d) => cls(d).split(" ").includes("granted"));
await harnessEditor(ui, "", "");
await settle();

// Without a catalogue: the inline server wears no buttons and the card says
// where inline servers are edited; a name the catalogue does not hold says
// so; the free-text field is gone.
if (rows().length !== 3) throw new Error("the section lists " + rows().length + " rows");
const notesRow = rows().find((r) => hasText(r, "notes"));
if (!walk(notesRow).some((s) => s.tagName === "span" && cls(s).includes("pill") && s.textContent === "inline")) throw new Error("the inline server is not marked inline");
if (!hasText(mcpCard(), "Servers written into the YAML are edited there.")) throw new Error("the card does not say where inline servers are edited");
if (walk(notesRow).some((c) => c.tagName === "button")) throw new Error("the inline row offers buttons the YAML owns");
const ghostRow = rows().find((r) => hasText(r, "ghost"));
if (!hasText(ghostRow, "not in the catalogue") || !hasText(ghostRow, "all tools")) throw new Error("the dangling reference does not say so");
if (!walk(ghostRow).some((b) => b.tagName === "button" && b.textContent === "Remove")) throw new Error("the dangling reference cannot be removed");
if (walk(ghostRow).some((b) => b.tagName === "button" && b.textContent === "Choose tools")) throw new Error("a server without a catalogue entry offers a checklist");
const ghRow = rows().find((r) => hasText(r, "github"));
if (!hasText(ghRow, "2 tools")) throw new Error("a narrowed server without a catalogue reads " + ghRow.textContent);
if (walk(root).some((c) => c.tagName === "label" && (c.textContent || "").startsWith("Allowed tools"))) throw new Error("the old free-text field is still here");

// With no servers at all: the empty state above the add button, and no
// inline line while no server is inline.
const three = doc.spec.mcp.servers;
doc.spec.mcp.servers = [];
await harnessEditor(ui, "", "");
await settle();
if (!hasText(root, "No MCP servers yet.")) throw new Error("the empty card does not say so");
if (hasText(mcpCard(), "Servers written into the YAML are edited there.")) throw new Error("the inline line shows with no inline server");
if (!walk(root).some((b) => b.tagName === "button" && b.textContent === "+ Add MCP server")) throw new Error("the empty card has no add button");
doc.spec.mcp.servers = three;

// With the catalogue: kind, risk and the narrowed count, and the checklist
// that narrows the list and clears the key when every tool is checked. A
// package says where it is fetched from.
CAT = [
  {
    name: "github", url: "https://api.github.com/mcp", type: "http", risk: "low", riskWhy: ["a remote server"],
    toolsCache: {
      runner: "local", at: "2026-12-18T09:00:00Z", version: "1.0.0",
      tools: [{ name: "search" }, { name: "read_file" }, { name: "write_file" }],
    },
  },
  { name: "pkg", command: "npx", args: ["@mock/pkg@1.0.0"], risk: "medium", riskWhy: ["a package"] },
];
doc.spec.mcp.servers.push({ name: "pkg" });
await harnessEditor(ui, "", "");
await settle();
const pkgRow = rows().find((r) => hasText(r, "pkg"));
if (!hasText(pkgRow, "runs in its own sandbox · fetches @mock/pkg@1.0.0 from registry.npmjs.org")) {
  throw new Error("the package row does not say where it fetches from: " + pkgRow.textContent);
}
const ghRow2 = rows().find((r) => hasText(r, "github"));
if (!walk(ghRow2).some((s) => s.tagName === "span" && cls(s).includes("pill") && s.textContent === "Remote")) throw new Error("the row does not wear the kind");
if (!hasText(ghRow2, "2 of 3 tools")) throw new Error("the row does not wear the narrowed count");
const trows = () => walk(dialog).filter((d) => cls(d).split(" ").includes("list-row"));
const save = () => walk(dialog).find((b) => b.tagName === "button" && /^Save \d+ of \d+$/.test(b.textContent));
walk(ghRow2).find((b) => b.tagName === "button" && b.textContent === "Choose tools").click();
if (trows().length !== 3) throw new Error("the checklist lists " + trows().length + " tools");
if (save().textContent !== "Save 2 of 3") throw new Error("the save button reads " + save().textContent);
const wBox = walk(trows().find((l) => hasText(l, "write_file"))).find((c) => c.tagName === "input");
wBox.checked = true;
wBox.fire("change");
if (save().textContent !== "Save 3 of 3") throw new Error("checking a tool does not count");
save().click();
if (doc.spec.mcp.servers.find((s) => s.name === "github").tools !== undefined) throw new Error("all checked did not drop the key");
const ghRow3 = rows().find((r) => hasText(r, "github"));
if (!hasText(ghRow3, "all tools")) throw new Error("the row does not say every tool");
walk(ghRow3).find((b) => b.tagName === "button" && b.textContent === "Choose tools").click();
const sBox = walk(trows().find((l) => hasText(l, "search"))).find((c) => c.tagName === "input");
sBox.checked = false;
sBox.fire("change");
save().click();
if (JSON.stringify(doc.spec.mcp.servers.find((s) => s.name === "github").tools) !== '["read_file","write_file"]') {
  throw new Error("the narrowed list = " + JSON.stringify(doc.spec.mcp.servers.find((s) => s.name === "github")));
}

// The Advanced section: it stays shut for a harness that only names MCP
// servers, opens by itself when the harness names an A2A agent, and a
// person's close (a toggle, as a browser fires one) wins over a re-render
// (typing elsewhere).
const adv = () => walk(root).find((c) => c.tagName === "details" && (c.textContent || "").includes("Advanced"));
if (adv().open !== false) throw new Error("a harness with only MCP servers opened the section");
doc.spec.a2a = { agents: [{ name: "reviewer", url: "https://agent.example.com/a2a" }] };
await harnessEditor(ui, "", "");
await settle();
if (adv().open !== true) throw new Error("a harness with an A2A agent did not open the section");
adv().open = false;
adv().fire("toggle");
const nameInput = walk(root).find((c) => c.tagName === "input" && c.getAttribute("name") === "metadata.name");
if (!nameInput) throw new Error("no name input to trigger a re-render");
nameInput.value = "t2";
nameInput.fire("input");
if (!adv() || adv().open) throw new Error("the section reopened after a person closed it");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestScheduleNote checks what the Connections page says after a switch:
// how many schedules were paused or resumed, and any runner it could not
// reach - nothing when nothing changed.
func TestScheduleNote(t *testing.T) {
	runViewTest(t, `
const { scheduleNote } = await import(new URL("__MODELS_JS__"));
const eq = (got, want) => { if (got !== want) throw new Error(JSON.stringify(got) + " != " + JSON.stringify(want)); };
eq(scheduleNote(undefined), "");
eq(scheduleNote({ paused: 0, resumed: 0 }), "");
eq(scheduleNote({ paused: 1, resumed: 0 }), "Paused 1 schedule that uses a switched-off connection.");
eq(scheduleNote({ paused: 2 }), "Paused 2 schedules that use a switched-off connection.");
eq(scheduleNote({ resumed: 3 }), "Resumed 3 schedules paused when it was switched off.");
eq(scheduleNote({ paused: 0, errors: { nas: "runner unreachable" } }), "Runner nas was not changed: runner unreachable");
console.log("OK");
`, map[string]string{"MODELS_JS": "models.js"})
}

// TestMoney is the price column's formatter on its own: two decimals
// under ten dollars, up to four for the very small, plain above, never
// scientific notation - and a price a hair under a boundary because of
// float dust (0.0000001 * 1e6) keeps its two decimals. It lives in
// format.js now, with every other formatter.
func TestMoney(t *testing.T) {
	runViewTest(t, `
const { money } = await import(new URL("__FORMAT_JS__"));
const eq = (got, want) => { if (got !== want) throw new Error(JSON.stringify(got) + " != " + JSON.stringify(want)); };
eq(money(0), "$0");
eq(money(0.0000001 * 1e6), "$0.10");
eq(money(0.0000004 * 1e6), "$0.40");
eq(money(2.5), "$2.50");
eq(money(9), "$9.00");
eq(money(10), "$10");
eq(money(45), "$45");
eq(money(0.0375), "$0.0375");
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

// TestSigninPage checks the sign-in card in its three page states (no
// password yet, the card, a wrong password and a blocked machine) and
// the storage choice the answer drives: stay -> the staying book,
// no stay -> the tab's book.
func TestSigninPage(t *testing.T) {
	runViewTest(t, `
const { signinPage, choosePassword, signinState } = await import(new URL("__SIGNIN_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const fire = (el, type) => { for (const fn of el.listeners[type] || []) fn({ preventDefault: () => {} }); };
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + JSON.stringify(got) + ", want " + JSON.stringify(want)); };

let calls = [];
const api = async (method, path, body) => {
  calls.push([method, path, JSON.stringify(body || null)]);
  if (path === "/api/signin") {
    if (body.password === "good password here") return { session: "sid-1", expiresAt: "2027-01-03T00:00:00Z" };
    if (body.password === "blocked") throw Object.assign(new Error("paused"), { status: 429 });
    throw Object.assign(new Error("wrong password"), { status: 401 });
  }
  throw new Error("unexpected call " + method + " " + path);
};
let ready = null;
const deps = { h, api, say: () => {}, onReady: (id, stay) => { ready = [id, stay]; } };

// State 1: no password yet - the link is the only door, and the card
// says its name.
const noPw = signinPage({ ...deps, state: { passwordSet: false } });
if (!text(noPw).includes("hcc control open")) throw new Error("the link sentence is missing");
if (byTag(noPw, "input").length !== 0) throw new Error("a password field before a password exists");

// The phone face (state.remote): no password form at all - the pairing
// card, with the way to it, and nothing that could be submitted.
const pair = signinPage({ ...deps, state: { remote: true } });
if (byTag(pair, "input").length !== 0) throw new Error("the phone face offered a password field");
if (byTag(pair, "button").length !== 0) throw new Error("the phone face offered a button");
if (!text(pair).includes("Pair this device")) throw new Error("the phone face does not say Pair this device");
const pairLink = byTag(pair, "a")[0];
if (!pairLink || pairLink.getAttribute("href") !== "/pair") throw new Error("the pairing page link is missing");

// State 2: the card. One password field, the stay box, a submit.
const card = signinPage({ ...deps, state: { passwordSet: true } });
const pw = byTag(card, "input")[0];
const stay = byTag(card, "input")[1];
if (!pw || pw.getAttribute("type") !== "password") throw new Error("no password field");
if (!stay || stay.getAttribute("type") !== "checkbox") throw new Error("no stay box");
if (!text(card).includes("Stay signed in for 30 days")) throw new Error("the box has no words");
const submit = byTag(card, "button")[0];

// A wrong password: the error says what to do, and stays on the page.
pw.value = "wrong password";
fire(byTag(card, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
eq(ready, null, "a wrong password signed in");
const errs = byTag(card, "p").filter((c) => (c.className || "").includes("error-box"));
if (!errs.length || errs[0].hidden) throw new Error("no error after a wrong password");

// Blocked: the pause is said plainly.
pw.value = "blocked";
fire(byTag(card, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
if (!errs[0].textContent.toLowerCase().includes("paused")) throw new Error("the block is not said: " + errs[0].textContent);

// The stay hint is the words' own line under the box, not a fourth
// line wrapped beside it.
const stayWords = byTag(card, "label").find((l) => text(l).includes("Stay signed in"));
if (!stayWords || byTag(stayWords, "span").length !== 0) throw new Error("the hint still sits inside the checkbox label");
if (!text(card).includes("Unticked: until this tab closes, or 12 hours.")) throw new Error("the hint is gone");

// The right password, with the box: the session and the choice travel.
pw.value = "good password here";
stay.checked = true;
fire(byTag(card, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
if (!ready || ready[0] !== "sid-1" || ready[1] !== true) throw new Error("stay did not reach the caller: " + JSON.stringify(ready));
const sent = calls.find((c) => c[1] === "/api/signin" && c[2].includes("good password"));
if (!sent || !sent[2].includes("true")) throw new Error("the stay box did not travel");

// choosePassword: two fields must agree; the current one appears only
// in "change", the link line only in "link-change", and the words say
// "Change password" once one is set.
let done = false;
const change = choosePassword({ h, api: async () => ({}), say: () => {}, mode: "change", onDone: () => { done = true; } });
const fields = byTag(change, "input");
if (fields.length !== 3) throw new Error("change asks for " + fields.length + " fields, want current + two");
if (!text(change).includes("Change password")) throw new Error("change does not say Change password");
const linkChange = choosePassword({ h, api: async () => ({}), say: () => {}, mode: "link-change", onDone: () => {} });
if (byTag(linkChange, "input").length !== 2) throw new Error("link-change asked for a current password");
if (!text(linkChange).includes("the current password is not asked")) throw new Error("link-change does not say why");
if (!text(linkChange).includes("Change password")) throw new Error("link-change says Choose with a password set");
const set = (vals) => vals.forEach((v, i) => { fields[i].value = v; });
set(["cur", "short", "short"]);
fire(byTag(change, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
if (done) throw new Error("a short password was accepted");
set(["cur", "a good long pass", "a different good pass"]);
fire(byTag(change, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
if (done) throw new Error("mismatched fields were accepted");
set(["cur", "a good long pass", "a good long pass"]);
fire(byTag(change, "form")[0], "submit");
await new Promise((r) => setTimeout(r, 0));
if (!done) throw new Error("the change did not go through");

// No password yet: "Choose a password", two fields, no current one.
const first = choosePassword({ h, api: async () => ({}), say: () => {}, mode: "choose", onDone: () => {} });
if (byTag(first, "input").length !== 2) throw new Error("the first password asked for a current one");
if (!text(first).includes("Choose a password")) throw new Error("the first password does not say Choose");

// signinState reads the phone face's marked refusal as "pair instead",
// and an unreachable endpoint as "a password is set" (the old guess).
const stPhone = await signinState(async () => { throw Object.assign(new Error("no"), { status: 403, data: { remote: true } }); });
if (stPhone.remote !== true || stPhone.passwordSet) throw new Error("the marked refusal was not read as the phone face");
const stOld = await signinState(async () => { throw Object.assign(new Error("gone"), { status: 404 }); });
if (stOld.passwordSet !== true || stOld.remote) throw new Error("an unreachable state endpoint lost the password guess");
const stSet = await signinState(async () => ({ passwordSet: true }));
if (stSet.passwordSet !== true || stSet.remote) throw new Error("the state answer was lost");
console.log("OK");
`, map[string]string{"SIGNIN_JS": "signin.js"})
}

// TestSigninIsBare checks the rule the screenshots caught: signed out,
// the page is the card and nothing else. No sidebar, no top bar, no
// Stop all, no Log out - none of it works without a session, and a
// "Log out" on the sign-in page is a lie. app.js cannot be imported,
// so its bare-mode helpers are taken verbatim and run against the real
// shell, with a stand-in card.
func TestSigninIsBare(t *testing.T) {
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	cut := func(from, to string) string {
		i := strings.Index(src, from)
		j := strings.Index(src[i:], to)
		if i < 0 || j < 0 {
			t.Fatalf("app.js no longer holds %q", from)
		}
		return src[i : i+j]
	}
	helpers := cut("let bare = false;", "// showSignin puts the bare sign-in page up")
	for _, name := range []string{"setBare", "bareView", "shell.setBare"} {
		if !strings.Contains(helpers, name) {
			t.Fatalf("the taken text lost %s - app.js changed shape", name)
		}
	}
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
const api = async () => ({ agents: [], errors: {} });
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s), onKill: () => {}, onLogout: () => {} }, mount);
const appRoot = mount;
const view = shell.view;
`+helpers+`
const has = (root, id) => {
  const w = (e, o) => { o.push(e); for (const c of e.childNodes || []) w(c, o); return o; };
  return w(root, []).some((c) => c.attrs && c.attrs.id === id);
};
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + want); };

// Mounted, the shell is there.
eq(has(mount, "stop-all"), true, "the kill switch");
eq(has(mount, "logout"), true, "the logout button");

// Bare: the shell's parts are gone, and the card's page owns the root.
setBare(true);
eq(has(mount, "stop-all"), false, "Stop all on the sign-in page");
eq(has(mount, "stop-all-compact"), false, "the phone Stop all");
eq(has(mount, "logout"), false, "Log out on the sign-in page");
eq(has(mount, "sidebar"), false, "the sidebar");
eq(has(mount, "view"), false, "the page area behind the card");
eq(bareView !== null && bareView.className === "signin", true, "the card's own page");
eq(appRoot.childNodes.includes(bareView), true, "the card's page is not in the app's root");

// Back: the same elements are there again - the shell was detached,
// not rebuilt.
setBare(false);
eq(has(mount, "stop-all"), true, "the kill switch after signing in");
eq(has(mount, "logout"), true, "the logout button after signing in");
eq(bareView, null, "the card's page after signing in");
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestSigninSettingsWording checks what the sign-in settings page says
// once a password exists: "Change password" (never "Choose a password"
// over an existing one), the current password asked in a normal
// session, the link line instead in a link session, and "choose" only
// when none is set. The wording lives in signin.js's modes; the tile
// and the route are checked where they can be reached.
func TestSigninSettingsWording(t *testing.T) {
	runViewTest(t, `
const { choosePassword } = await import(new URL("__SIGNIN_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const eq = (got, want, what) => { if (got !== want) throw new Error(what + ": " + got + ", want " + JSON.stringify(want)); };
// The three shapes the Settings page can take.
const change = choosePassword({ h, api: async () => ({}), mode: "change", onDone: () => {} });
eq(byTag(change, "input").length, 3, "a normal session gets current + new twice");
if (!text(change).includes("Change password")) throw new Error("a password exists but the form says otherwise");
const link = choosePassword({ h, api: async () => ({}), mode: "link-change", onDone: () => {} });
eq(byTag(link, "input").length, 2, "the link session is not asked for the current one");
if (!text(link).includes("You came through the link, so the current password is not asked.")) {
  throw new Error("the link session is not told why");
}
if (!text(link).includes("Change password")) throw new Error("the link session is not changing");
const choose = choosePassword({ h, api: async () => ({}), mode: "choose", onDone: () => {} });
eq(byTag(choose, "input").length, 2, "the first password: new twice");
if (!text(choose).includes("Choose a password")) throw new Error("no password exists but the form does not say Choose");
console.log("OK");
`, map[string]string{"SIGNIN_JS": "signin.js"})
	// The bare card spans the app root's grid (the sidebar's track is
	// still there signed out) and centers its card.
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	signin := string(css)
	i := strings.Index(signin, ".signin {")
	if i < 0 {
		t.Fatal("style.css no longer has the .signin rule")
	}
	// The rule's own text, comments aside: the facts sit under it now.
	rule := signin[i:]
	if j := strings.Index(rule, "\n}"); j >= 0 {
		rule = rule[:j]
	}
	rule = strings.Join(strings.Fields(stripCSSComments.ReplaceAllString(rule, " ")), " ")
	for _, want := range []string{
		"grid-column: 1 / -1", // over the sidebar's track
		"max-width: none",     // out of the wide main's 1200px
	} {
		if !strings.Contains(rule, want) {
			t.Errorf("the .signin rule no longer says %q", want)
		}
	}
	if !strings.Contains(signin, "width: min(100% - 2rem, 26rem)") {
		t.Error("the sign-in card no longer has its centered measure")
	}
	// The tile lives in app.js and the page in signin.js; a drift in
	// either name fails here before the browser finds it.
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`href: "#/signin-settings"`,
		"Your password, and signing out every browser.",
		"signinSettings: () => signinSettingsView({",
	} {
		if !strings.Contains(string(app), want) {
			t.Errorf("app.js no longer contains %q", want)
		}
	}
	page, err := os.ReadFile("web/signin.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"export async function signinSettingsView",
		`pageHeader(h, "Password & sessions"`,
		"Sign out everywhere",
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("signin.js no longer contains %q", want)
		}
	}
}

// TestPairPagePrefill checks the pairing page takes the code from the
// QR's URL (?code=XXXX): a phone that scanned it should not have to
// type what it already holds. A code that is not eight characters of
// the pairing alphabet stays out of the field, and the person types
// it as before - the field is never filled with something the server
// would refuse.
func TestPairPagePrefill(t *testing.T) {
	// The QR's code fills the field, and the focus moves to the name:
	// the next thing a person types is what they call the device.
	runViewTest(t, `
globalThis.SEARCH = "?code=QFK4M7YD";
const els = {};
globalThis.document.getElementById = (id) => (els[id] = els[id] || document.createElement("input"));
globalThis.location = { search: globalThis.SEARCH };
await import(new URL("__PAIR_JS__") + "?v=1");
const code = els["pair-code"], name = els["pair-name"];
if (code.value !== "QFK4M7YD") throw new Error("the QR's code did not fill the field: " + JSON.stringify(code.value));
if (document.activeElement !== name) throw new Error("the focus did not move to the name");
console.log("OK");
`, map[string]string{"PAIR_JS": "pair.js"})
	// Lowercase and stray characters are the server's to normalize or
	// refuse; the page fills what the alphabet allows and nothing more.
	runViewTest(t, `
globalThis.SEARCH = "?code=abcde123";
const els = {};
globalThis.document.getElementById = (id) => (els[id] = els[id] || document.createElement("input"));
globalThis.location = { search: globalThis.SEARCH };
await import(new URL("__PAIR_JS__") + "?v=2");
if (els["pair-code"].value !== "") throw new Error("a lowercase code was typed into the field");
if (document.activeElement !== els["pair-code"]) throw new Error("without a usable code the code field keeps the focus");
console.log("OK");
`, map[string]string{"PAIR_JS": "pair.js"})
	// Not the alphabet at all, and the wrong length: both stay out.
	runViewTest(t, `
globalThis.SEARCH = "?code=HELLO%21WORLD&other=QFK4M7YD";
const els = {};
globalThis.document.getElementById = (id) => (els[id] = els[id] || document.createElement("input"));
globalThis.location = { search: globalThis.SEARCH };
await import(new URL("__PAIR_JS__") + "?v=3");
if (els["pair-code"].value !== "") throw new Error("a foreign code was typed into the field");
globalThis.location = { search: "?code=" };
await import(new URL("__PAIR_JS__") + "?v=4");
if (els["pair-code"].value !== "") throw new Error("an empty code was typed into the field");
console.log("OK");
`, map[string]string{"PAIR_JS": "pair.js"})
}

// TestDialogScrollsInside pins the dialog scroll fix: a dialog taller than
// the window caps its box to the window and scrolls its content inside the
// frame, so the buttons stay reachable instead of running past the bottom
// border. The layout itself is measured in a headless browser (the DOM
// stub computes no CSS); this keeps the rule from being dropped.
func TestDialogScrollsInside(t *testing.T) {
	src := readStyleCSS(t)
	// Anchor to the line start: ".palette-dialog {" also holds the substring
	// "dialog {", but the rule this pins is the dialog element's own.
	i := strings.Index(src, "\ndialog {")
	if i < 0 {
		t.Fatal("style.css no longer has the dialog rule")
	}
	rule := src[i:]
	if j := strings.Index(rule, "}"); j >= 0 {
		rule = rule[:j+1]
	}
	for _, want := range []string{"max-height:", "overflow-y: auto"} {
		if !strings.Contains(rule, want) {
			t.Errorf("the dialog rule no longer says %q: %s", want, rule)
		}
	}
	if !strings.Contains(src, "dialog .actions { margin-top:") {
		t.Error("the dialog's buttons no longer have space above them")
	}
}

// readStyleCSS reads the stylesheet the browser loads.
func readStyleCSS(t *testing.T) string {
	t.Helper()
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	return string(css)
}

// mediaBlock returns the whole @media block that starts with opener, braces
// and all, so a test can pin what a width does without parsing CSS.
func mediaBlock(t *testing.T, src, opener string) string {
	t.Helper()
	i := strings.Index(src, opener)
	if i < 0 {
		t.Fatalf("style.css has no %q", opener)
	}
	j := strings.Index(src[i:], "{")
	if j < 0 {
		t.Fatalf("style.css has no body for %q", opener)
	}
	depth := 0
	for k := i + j; k < len(src); k++ {
		switch src[k] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[i : k+1]
			}
		}
	}
	t.Fatalf("style.css has unbalanced braces after %q", opener)
	return ""
}

// rule returns the first rule whose selector is name (with its brace), so a
// test can pin one declaration without reading the whole sheet.
func rule(t *testing.T, src, name string) string {
	t.Helper()
	i := strings.Index(src, name)
	if i < 0 {
		t.Fatalf("style.css has no rule %q", name)
	}
	j := strings.Index(src[i:], "}")
	if j < 0 {
		t.Fatalf("style.css has no end to the %q rule", name)
	}
	return src[i : i+j+1]
}

// TestNarrowDrawerKeepsTheKillSwitchVisible: on a narrow screen the sidebar
// is a drawer over the page, and a drawer that covers the top bar hides the
// kill switch - the one control that has to stay reachable at every width.
// The bar therefore sits above the drawer and its scrim, and the drawer's
// own content starts below the bar.
func TestNarrowDrawerKeepsTheKillSwitchVisible(t *testing.T) {
	src := readStyleCSS(t)
	if !strings.Contains(src, "--bar-h:") {
		t.Fatal("style.css no longer fixes the top bar's height")
	}
	block := mediaBlock(t, src, "@media (max-width: 56rem)")
	bar, side, scrim := rule(t, block, ".bar {"), rule(t, block, ".sidebar {"), rule(t, block, ".sidebar.open ~ .nav-scrim {")
	if !strings.Contains(bar, "height: var(--bar-h)") {
		t.Errorf("the narrow bar no longer has the height the drawer avoids: %s", bar)
	}
	if !strings.Contains(side, "padding-top: var(--bar-h)") {
		t.Errorf("the drawer's content no longer starts below the bar: %s", side)
	}
	// The bar paints over the drawer and the scrim: 6 over 5 over 4.
	z := func(what, r string) int {
		t.Helper()
		i := strings.Index(r, "z-index: ")
		if i < 0 {
			t.Fatalf("the narrow %s has no z-index: %s", what, r)
		}
		rest := r[i+len("z-index:"):]
		if j := strings.IndexAny(rest, ";}"); j >= 0 {
			rest = rest[:j]
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil {
			t.Fatalf("the narrow %s z-index is not a number: %s", what, r)
		}
		return n
	}
	barZ, sideZ, scrimZ := z("bar", bar), z("sidebar", side), z("scrim", scrim)
	if barZ <= sideZ || sideZ <= scrimZ {
		t.Errorf("the bar (z %d) does not sit over the drawer (z %d) and the scrim (z %d)", barZ, sideZ, scrimZ)
	}
	// The words go only on the very narrowest screens; the button keeps its
	// accessible name either way (shell.js sets it).
	narrow := mediaBlock(t, src, "@media (max-width: 480px)")
	if !strings.Contains(narrow, ".stop-label { display: none; }") {
		t.Errorf("the kill switch no longer drops its words when narrow:\n%s", narrow)
	}
}

// TestSidebarNavScrollsWithTheFootPinned: at a short window height the nav
// has more items than fit. It scrolls, and the account stays pinned at the
// foot instead of scrolling away with it.
func TestSidebarNavScrollsWithTheFootPinned(t *testing.T) {
	src := readStyleCSS(t)
	nav := rule(t, src, ".nav {")
	for _, want := range []string{"flex: 1", "overflow-y: auto"} {
		if !strings.Contains(nav, want) {
			t.Errorf("the nav no longer says %q: %s", want, nav)
		}
	}
	side := rule(t, src, ".sidebar {")
	if !strings.Contains(side, "flex-direction: column") {
		t.Errorf("the sidebar is no longer a column, so the foot cannot stay put: %s", side)
	}
	if !strings.Contains(side, "height: 100vh") {
		t.Errorf("the sidebar no longer fills the window: %s", side)
	}
}

// TestComponentsRenderTextOnly: the shared pieces take names and errors
// that come from agents. A string with markup in it has to land as text,
// never as an element, however it is passed.
func TestComponentsRenderTextOnly(t *testing.T) {
	runViewTest(t, componentsTextBody, map[string]string{"COMPONENTS_JS": "components.js"})
}

const componentsTextBody = `
const C = await import(new URL("__COMPONENTS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const EVIL = '<img src=x onerror=alert(1)>';

const withText = [
  C.pageHeader(h, EVIL, EVIL),
  C.statRow(h, [{ label: EVIL, value: EVIL, sub: EVIL }]),
  C.tabs(h, [{ id: "a", label: EVIL }], "a", () => {}),
  C.card(h, EVIL, EVIL),
  C.cardGrid(h, C.card(h, EVIL)),
  C.pill(h, EVIL, "bad"),
  C.emptyState(h, EVIL),
];
const made = [...withText, C.dot(h, "g")];
for (const el of made) {
  for (const n of walk(el)) {
    if (n.tagName === "img" || n.tagName === "script" || n.tagName === "svg") {
      throw new Error("a component parsed markup into an element");
    }
  }
}
// Everything that carries words keeps them, as text.
for (const el of withText) {
  if (!String(el.textContent).includes(EVIL)) {
    throw new Error("a component dropped the text it was given");
  }
}
console.log("OK");
`

// TestComponentsShapes: the pieces carry the classes the stylesheet paints,
// the active tab is the picked one, and picking a tab reaches the page.
func TestComponentsShapes(t *testing.T) {
	runViewTest(t, componentsShapeBody, map[string]string{"COMPONENTS_JS": "components.js"})
}

const componentsShapeBody = `
const C = await import(new URL("__COMPONENTS_JS__"));
const hasClass = (el, cls) => String(((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""))).split(/\s+/).includes(cls);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };

const head = C.pageHeader(h, "Runners", "Every machine that runs agents.");
if (!hasClass(head, "page-head")) throw new Error("the header has no class");
if (!head.textContent.includes("Runners") || !head.textContent.includes("Every machine")) {
  throw new Error("the header lost its words: " + head.textContent);
}
if (C.pageHeader(h, "Runners").textContent.includes("undefined")) {
  throw new Error("a header without a blurb says undefined");
}

const stats = C.statRow(h, [
  { label: "Runs today", value: "12", sub: "$1.40" },
  { label: "Runners", value: "2" },
]);
if (!hasClass(stats, "stats")) throw new Error("the stat row has no class");
const cells = stats.childNodes.filter((c) => hasClass(c, "stat"));
if (cells.length !== 2) throw new Error("the stat row has " + cells.length + " cells");
if (!cells[0].textContent.includes("Runs today") || !cells[0].textContent.includes("12") || !cells[0].textContent.includes("$1.40")) {
  throw new Error("a stat cell lost a part: " + cells[0].textContent);
}
if (cells[1].textContent.includes("undefined")) throw new Error("a stat without a sub says undefined");

let picked = "";
const tabs = C.tabs(h, [{ id: "all", label: "All" }, { id: "failed", label: "Failed" }], "failed", (id) => { picked = id; });
if (!hasClass(tabs, "tabs")) throw new Error("the tabs have no class");
const tabEls = tabs.childNodes.filter((c) => hasClass(c, "tab"));
if (tabEls.length !== 2) throw new Error("the tabs have " + tabEls.length + " tabs");
if (!hasClass(tabEls[1], "active") || hasClass(tabEls[0], "active")) throw new Error("the wrong tab is active");
if (tabEls[1].getAttribute("aria-selected") !== "true") throw new Error("the active tab is not announced");
tabEls[0].click();
if (picked !== "all") throw new Error("picking a tab reached " + picked);

const body = h("p", {}, "inside");
const one = C.card(h, "Waiting for you", body);
if (!hasClass(one, "card")) throw new Error("a card has no class");
if (!one.textContent.includes("Waiting for you") || !one.textContent.includes("inside")) {
  throw new Error("a card lost its title or its body");
}
const bare = C.card(h, null, body);
if (walk(bare).some((c) => hasClass(c, "card-title"))) throw new Error("a card without a title grew one");

const grid = C.cardGrid(h, one, C.card(h, null, body));
if (!hasClass(grid, "card-grid") || grid.childNodes.length !== 2) throw new Error("the card grid is wrong");

const p = C.pill(h, "failed", "bad");
if (!hasClass(p, "pill") || !hasClass(p, "bad")) throw new Error("a pill has no kind: " + p.className);
if (p.textContent !== "failed") throw new Error("a pill lost its text");

for (const [kind, want] of [["g", "g"], ["r", "r"], ["y", "y"], ["n", "n"]]) {
  const d = C.dot(h, kind);
  if (!hasClass(d, "dot") || !hasClass(d, want)) throw new Error("a dot is " + d.className + ", want " + want);
}

const empty = C.emptyState(h, "No agents yet.");
if (!hasClass(empty, "empty") || empty.textContent !== "No agents yet.") throw new Error("the empty state is wrong");
console.log("OK");
`

// TestListTableSearchFilterSortPage: the list table narrows by search and
// by filter, re-orders when a sortable header is clicked, pages at 25 with
// a count that says so, and wraps a long name instead of cutting it.
func TestListTableSearchFilterSortPage(t *testing.T) {
	runViewTest(t, listTableBody, map[string]string{"COMPONENTS_JS": "components.js"})
}

const listTableBody = `
const C = await import(new URL("__COMPONENTS_JS__"));
const hasClass = (el, cls) => String(((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""))).split(/\s+/).includes(cls);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const findOne = (el, sel) => walk(el).find((c) => hasClass(c, sel));

const LONG = "L".repeat(120);
const rows = [];
for (let i = 0; i < 30; i++) rows.push({ name: "run-" + i, state: i % 3 === 0 ? "failed" : "ok" });
rows.push({ name: LONG, state: "ok" });

let sorts = 0;
let pickedRow = null;
let pickedFilter = null;
const T = C.listTable(h, {
  columns: [
    { key: "name", label: "Name", sortable: true, render: (r) => r.name },
    { key: "state", label: "State", sortable: true, render: (r) => r.state },
  ],
  rows,
  pageSize: 25,
  sort: { key: "name", dir: "asc" },
  onSort: () => { sorts++; },
  onRow: (r) => { pickedRow = r; },
  filters: [{
    id: "state", label: "State",
    options: [{ id: "all", label: "All" }, { id: "failed", label: "Failed" }],
    value: "all",
    onPick: (v) => { pickedFilter = v; },
    match: (r, v) => v === "all" || r.state === v,
  }],
  empty: "Nothing here.",
});
const el = T.el;

const bodyRows = () => {
  const tb = walk(el).find((c) => c.tagName === "tbody");
  return tb.childNodes.filter((c) => c.tagName === "tr");
};
const count = () => findOne(el, "page-count").textContent;

// Pages of 25, and the footer says how many there are.
if (bodyRows().length !== 25) throw new Error("the first page shows " + bodyRows().length + " rows");
if (!count().includes("1–25") || !count().includes("of 31")) throw new Error("the count is wrong: " + count());

// A long name is whole, and nothing cuts it with an ellipsis.
const longCell = walk(el).find((c) => c.tagName === "td" && c.textContent === LONG);
if (!longCell) throw new Error("the long name is not whole in a cell");
for (const bad of ["ellipsis", "truncate", "nav-name"]) {
  if (hasClass(longCell, bad)) throw new Error("the long name cell carries " + bad);
}

// Typing narrows, and the count follows.
const search = findOne(el, "table-search");
search.value = "run-3";
search.fire("input");
if (bodyRows().length !== 1 || bodyRows()[0].textContent.indexOf("run-3") < 0) {
  throw new Error("the search left " + bodyRows().length + " rows");
}
if (!count().includes("of 1")) throw new Error("the count did not follow the search: " + count());
search.value = "";
search.fire("input");

// A filter narrows, and the page is told what was picked. The filter is a
// chip: open its list and pick the choice.
const chip = findOne(el, "chip-value");
chip.click();
const failedOpt = walk(el).find((c) => hasClass(c, "pop-item") && c.textContent === "Failed");
if (!failedOpt) throw new Error("the filter list has no Failed");
failedOpt.click();
if (pickedFilter !== "failed") throw new Error("the filter did not reach the page");
if (bodyRows().length !== 10) throw new Error("the filter left " + bodyRows().length + " rows, want 10");
if (!count().includes("of 10")) throw new Error("the count did not follow the filter: " + count());
chip.click();
walk(el).find((c) => hasClass(c, "pop-item") && c.textContent === "All").click();

// A sortable header re-orders, and the page is told. The list starts
// ascending, so the first click turns it around: "run-9" sorts after
// "run-29" as text, and the long name (an upper-case L) sorts first of
// all when ascending.
const first = () => bodyRows()[0].textContent;
const head = walk(el).find((c) => c.tagName === "button" && hasClass(c, "th-sort"));
if (!head) throw new Error("a sortable column has no header button");
head.click();
if (sorts !== 1) throw new Error("the sort did not reach the page");
if (first().indexOf("run-9") !== 0) throw new Error("descending starts with " + first().slice(0, 6));
head.click();
if (first().indexOf(LONG.slice(0, 6)) !== 0) throw new Error("ascending starts with " + first().slice(0, 6));
// The header wears the sort: the direction on the column that sorts, a
// faint two-way arrow on the ones that do not.
const signs = walk(el).filter((c) => hasClass(c, "th-sign"));
if (signs.length !== 2) throw new Error("the sortable columns have " + signs.length + " signs");
if (signs[0].textContent !== "▲" || !hasClass(signs[0], "on")) throw new Error("the sorted column shows " + signs[0].textContent);
if (signs[1].textContent !== "⇅" || hasClass(signs[1], "on")) throw new Error("an unsorted column shows " + signs[1].textContent);

// Paging: the next page holds the rest, and the count says so. The pager
// is the mockup's glyphs, so the next page is the forward arrow.
const next = walk(el).find((c) => c.tagName === "button" && c.textContent === "›");
if (!next) throw new Error("the pager has no forward arrow");
next.click();
if (bodyRows().length !== 6) throw new Error("the second page shows " + bodyRows().length + " rows");
if (!count().includes("26–31")) throw new Error("the second page count is wrong: " + count());

// A row reaches the page that drew it.
bodyRows()[0].click();
if (!pickedRow || typeof pickedRow.name !== "string") throw new Error("a row click did not reach the page");

// Problems first, in the order they came.
const mixed = [{ n: 1, bad: false }, { n: 2, bad: true }, { n: 3, bad: false }, { n: 4, bad: true }];
const ordered = C.byProblem(mixed, (r) => r.bad).map((r) => r.n);
if (ordered.join() !== "2,4,1,3") throw new Error("byProblem ordered " + ordered.join());

// An empty result says so, in the page's own words.
search.value = "nothing matches this";
search.fire("input");
if (!findOne(el, "table-empty") || findOne(el, "table-empty").textContent !== "Nothing here.") {
  throw new Error("an empty table does not say why");
}
console.log("OK");
`

// TestSaveBarSticksAndSays: the save bar is on a long form, its Save is
// dead until something changed, and pressing it reaches the page once.
// The stick itself is a stylesheet fact, pinned from the CSS.
func TestSaveBarSticksAndSays(t *testing.T) {
	runViewTest(t, saveBarBody, map[string]string{"COMPONENTS_JS": "components.js"})
	src := readStyleCSS(t)
	r := rule(t, src, ".save-bar {")
	for _, want := range []string{"position: sticky", "bottom: 0"} {
		if !strings.Contains(r, want) {
			t.Errorf("the save bar no longer sticks: %s", r)
		}
	}
}

const saveBarBody = `
const C = await import(new URL("__COMPONENTS_JS__"));
const hasClass = (el, cls) => String(((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""))).split(/\s+/).includes(cls);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };

let saved = 0;
const bar = C.saveBar(h, { onSave: () => { saved++; }, dirty: false });
if (!hasClass(bar.el, "save-bar")) throw new Error("the save bar has no class");
const save = walk(bar.el).find((c) => c.tagName === "button" && hasClass(c, "save-btn"));
if (!save) throw new Error("the save bar has no Save button");
if (!save.disabled) throw new Error("Save is offered before anything changed");
save.click();
if (saved !== 0) throw new Error("Save ran while nothing was dirty");
bar.setDirty(true);
if (save.disabled) throw new Error("Save is still dead after a change");
save.click();
if (saved !== 1) throw new Error("Save did not reach onSave");
bar.setDirty(false);
if (!save.disabled) throw new Error("Save stays alive after the change was saved");

// The bar wears its state and offers the way out: a word on the left in
// its colour, Discard beside Save while there is something to throw away.
const note = walk(bar.el).find((c) => hasClass(c, "save-note"));
const discard = walk(bar.el).find((c) => hasClass(c, "save-discard"));
if (!discard || !discard.hidden) throw new Error("Discard is offered while nothing changed");
if (note.textContent !== "Nothing to save yet.") throw new Error("the clean state reads " + note.textContent);
let discarded = 0;
const bar2 = C.saveBar(h, { onSave: () => {}, onDiscard: () => { discarded++; }, dirty: true });
const d2 = walk(bar2.el).find((c) => hasClass(c, "save-discard"));
const n2 = walk(bar2.el).find((c) => hasClass(c, "save-note"));
if (d2.hidden) throw new Error("Discard is hidden while something changed");
if (n2.textContent !== "Unsaved changes" || !hasClass(n2, "warn")) throw new Error("the dirty state reads " + n2.textContent);
d2.click();
if (discarded !== 1) throw new Error("Discard did not reach the page");
bar2.setSaved();
if (n2.textContent !== "✓ Saved" || !hasClass(n2, "ok")) throw new Error("the saved state reads " + n2.textContent);
if (!d2.hidden) throw new Error("Discard stays after a save");

const dirty = C.saveBar(h, { onSave: () => {}, dirty: true });
if (walk(dirty.el).find((c) => hasClass(c, "save-btn")).disabled) {
  throw new Error("a bar that starts dirty offers no Save");
}
console.log("OK");
`

// TestSigninStorage checks the book a session lives in - the part
// app.js owns: the staying book only for a stay session, the tab's book
// for a link or a plain sign-in, and both wiped on logout. app.js
// cannot be imported (it mounts the whole page), so its helpers are
// taken out verbatim and run against two maps.
func TestSigninStorage(t *testing.T) {
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	cut := func(from, to string) string {
		i := strings.Index(src, from)
		j := strings.Index(src[i:], to)
		if i < 0 || j < 0 {
			t.Fatalf("app.js no longer holds %q", from)
		}
		return src[i : i+j]
	}
	// The keys, the state and the four helpers, verbatim from app.js:
	// the same text the page runs.
	// The state sits above the mount now (the shell reads it while it
	// mounts), so the keys and the state are taken in two slices.
	helpers := cut("let session", "const appRoot") + "\n" +
		cut("const SESSION_KEY", "function storeSession") + "\n" +
		cut("function storeSession", "function forgetSession") + "\n" +
		cut("function forgetSession", "function loadSession") + "\n" +
		cut("function loadSession", "function storeLinkSession") + "\n" +
		cut("function storeLinkSession", "\nasync function api")
	// (the books themselves: the stub below replaces both)
	for _, name := range []string{"storeSession", "forgetSession", "loadSession", "storeLinkSession", "STAY_KEY", "DEVICE_KEY"} {
		if !strings.Contains(helpers, name) {
			t.Fatalf("the taken text lost %s - app.js changed shape", name)
		}
	}
	// The books are stubbed before the helpers run: Node 24 (CI) has no
	// Web Storage globals at all, Node 25+ has them only behind a file.
	runViewTest(t, `
const mk = () => { const m = new Map(); return { getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k) }; };
globalThis.sessionStorage = mk();
globalThis.localStorage = mk();
`+helpers+`
session = "";
sessionBook = sessionStorage;
deviceMode = false;

// A stay session lives in the staying book and leaves the tab's.
storeSession("sid-stay", true);
if (localStorage.getItem("hcc-stay-session") !== "sid-stay") throw new Error("the stay book did not take it");
if (sessionStorage.getItem("hcc-session") !== null) throw new Error("the tab's book kept an old one");

// A plain sign-in lives in the tab's book and clears the staying one.
storeSession("sid-plain", false);
if (sessionStorage.getItem("hcc-session") !== "sid-plain") throw new Error("the tab's book did not take it");
if (localStorage.getItem("hcc-stay-session") !== null) throw new Error("the stay book kept an old one");

// A link open is the tab's own, never the staying book.
storeLinkSession("sid-link");
if (sessionStorage.getItem("hcc-session") !== "sid-link") throw new Error("the link session went elsewhere");
if (localStorage.getItem("hcc-stay-session") !== null) throw new Error("a link open renewed the stay");

// loadSession reads the books in order: the tab's, the stay, the device.
session = "";
loadSession();
if (session !== "sid-link") throw new Error("loadSession missed the tab's book");
session = "";
sessionStorage.removeItem("hcc-session");
localStorage.setItem("hcc-stay-session", "sid-stay");
loadSession();
if (session !== "sid-stay" || sessionBook !== localStorage) throw new Error("loadSession missed the stay book");
session = "";
localStorage.removeItem("hcc-stay-session");
localStorage.setItem("hcc-device-token", "dev-token");
deviceMode = false;
loadSession();
if (session !== "dev-token" || !deviceMode) throw new Error("loadSession missed the device token");

// forgetSession ends it in both books.
forgetSession();
if (sessionStorage.getItem("hcc-session") !== null || localStorage.getItem("hcc-stay-session") !== null || session !== "") {
  throw new Error("forgetSession left something behind");
}
console.log("OK");
`, nil)
}

// TestFormSecretPickers checks the Secrets and variables section of the
// harness form: it lists only what the harness has, offers the rest in one
// "Add…" list each, and a set adds all its members at once, through the
// same grants as a single pick (a credential brings its hosts' egress),
// naming the members it could not find.
func TestFormSecretPickers(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
let doc = { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" },
  spec: { runtime: "claude-code", prompt: "hi", permissions: { credentials: ["gh"] } } };
const store = [
  { name: "gh", hosts: ["api.github.com"], port: 443 },
  { name: "mlx", hosts: ["mac.lan"], port: 11234 },
  { name: "db-password", kind: "secret", hosts: [] },
  { name: "vault", kind: "secret", hosts: [] },
];
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local" } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/credentials") return { credentials: store };
  if (path === "/api/variables") return { variables: [{ name: "REGION", value: "eu" }, { name: "DB_HOST", value: "db.lan" }] };
  if (path === "/api/sets") return { sets: [{ name: "homelab", secrets: ["mlx", "db-password", "gone"], variables: ["REGION"] }] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  return {};
};
const said = [];
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; }, say: (m) => said.push(m), runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const picker = (label) => walk(root).find((c) => c.tagName === "select" && c.getAttribute("aria-label") === label);
const options = (sel) => walk(sel).filter((c) => c.tagName === "option").map((o) => o.getAttribute("value")).filter(Boolean);
const rows = () => walk(root).filter((c) => c.tagName === "button" && (c.getAttribute("aria-label") || "").startsWith("Remove ")).map((c) => c.getAttribute("aria-label").slice(7));

// Only the granted credential is a row; the others wait in the Add list.
if (rows().length !== 1 || !rows()[0].startsWith("gh — sent to api.github.com")) throw new Error("rows: " + JSON.stringify(rows()));
if (JSON.stringify(options(picker("Add a credential…"))) !== JSON.stringify(["mlx"])) throw new Error("credential list: " + options(picker("Add a credential…")));
if (JSON.stringify(options(picker("Add a secret…"))) !== JSON.stringify(["db-password", "vault"])) throw new Error("secret list");
if (JSON.stringify(options(picker("Add a variable…"))) !== JSON.stringify(["DB_HOST", "REGION"])) throw new Error("variable list");
if (walk(root).some((c) => c.tagName === "input" && c.getAttribute("type") === "checkbox" && /vault|db-password|mlx|REGION/.test(c.parentNode?.textContent || ""))) {
  throw new Error("a stored secret is still a checkbox");
}

// Picking a secret gives it under its default variable name.
let sel = picker("Add a secret…");
sel.value = "vault";
sel.fire("change");
if (JSON.stringify(doc.spec.permissions.secrets) !== JSON.stringify([{ name: "vault", env: "VAULT" }])) throw new Error("secret pick: " + JSON.stringify(doc.spec.permissions.secrets));

// The set adds every member it finds and names the one it does not.
sel = picker("Add a set");
sel.value = "homelab";
sel.fire("change");
const p = doc.spec.permissions;
if (JSON.stringify(p.credentials) !== JSON.stringify(["gh", "mlx"])) throw new Error("credentials after the set: " + JSON.stringify(p.credentials));
if (!p.network.egress.some((r) => r.host === "mac.lan" && JSON.stringify(r.ports) === "[11234]")) throw new Error("the set's credential brought no egress: " + JSON.stringify(p.network));
if (JSON.stringify(p.secrets.map((s) => s.name).sort()) !== JSON.stringify(["db-password", "vault"])) throw new Error("secrets after the set: " + JSON.stringify(p.secrets));
if (JSON.stringify(doc.spec.env) !== JSON.stringify({ REGION: "eu" })) throw new Error("env after the set: " + JSON.stringify(doc.spec.env));
if (!said.some((m) => m.includes("not added: gone"))) throw new Error("the missing member is not named: " + JSON.stringify(said));
// Adding the set again changes nothing.
const before = JSON.stringify(doc);
picker("Add a set").value = "homelab";
picker("Add a set").fire("change");
if (JSON.stringify(doc) !== before) throw new Error("the set added twice");

// Remove takes a credential back with its egress.
const rm = walk(root).find((c) => c.tagName === "button" && c.getAttribute("aria-label") === "Remove mlx — sent to mac.lan");
if (!rm) throw new Error("no Remove for mlx");
rm.fire("click");
if (p.credentials === undefined || doc.spec.permissions.credentials.includes("mlx")) throw new Error("mlx not removed");
if ((doc.spec.permissions.network.egress || []).some((r) => r.host === "mac.lan")) throw new Error("mlx's egress stayed");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestSetSummary says a set's members in one line.
func TestSetSummary(t *testing.T) {
	runViewTest(t, `
const { setSummary } = await import(new URL("__CREDENTIALS_JS__"));
const s = setSummary({ secrets: ["a", "b"], variables: ["REGION"] });
if (s !== "Secrets: a, b · Variable: REGION") throw new Error(s);
if (setSummary({ secrets: ["a"], variables: [] }) !== "Secret: a") throw new Error("one secret");
console.log("OK");
`, map[string]string{"CREDENTIALS_JS": "credentials.js"})
}

// TestRunConfirmBody checks the structured run confirmation (hcc-lbk1):
// heading and subtitle, the engine's lines grouped into labelled sections,
// warnings lifted into one callout, the risk badge by the title, and the
// two buttons - Start only when the harness is valid.
func TestRunConfirmBody(t *testing.T) {
	runViewTest(t, `
const { runConfirmBody, classifyRun } = await import(new URL("__RUNCONFIRM_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
const EXPLAIN = [
  "Runs the claude-code agent on build-box.",
  "Stops after 30m per run, or once its model has used 100000 tokens (or cost $2.50).",
  "Uses the model Ornith at https://llm.example:4000.",
  "UNENCRYPTED: prompts, code and the credential cross the network in clear text.",
  "Can connect only to: api.github.com.",
  "Can reach machines on your private network.",
  "Can act as you using: github. The agent never sees these secrets.",
  "Starts only when you start it.",
  "Cannot start other agents.",
  "A line a future engine adds that nothing knows yet.",
];
// classify: the first line is the subtitle, warnings leave, the rest group.
const parts = classifyRun(EXPLAIN);
eq(parts.subtitle, EXPLAIN[0], "the subtitle");
if (parts.warnings.length !== 2) throw new Error("warnings: " + JSON.stringify(parts.warnings));
eq(parts.sections["Limits"].length, 1, "Limits");
eq(parts.sections["Model"].length, 1, "Model");
eq(parts.sections["Network"].length, 1, "Network keeps the connects-to line");
eq(parts.sections["Credentials"].length, 1, "Credentials");
if (parts.sections["Network"].includes(EXPLAIN[5])) throw new Error("the private-network line stayed in Network");
for (const i of [7, 8, 9]) {
  if (!parts.other.includes(EXPLAIN[i])) throw new Error("Other lost a line: " + JSON.stringify(parts.other));
}
// A model line carrying UNENCRYPTED leaves for the callout too.
const parts2 = classifyRun(["Runs the agent on r.", "Uses the model M at http://x UNENCRYPTED: clear."]);
eq(parts2.sections["Model"].length, 1, "the model line stays under Model");
eq(parts2.warnings.length, 1, "the callout carries the short unencrypted sentence");
if (!parts2.warnings[0].includes("Talks to its model unencrypted (http)")) throw new Error("the short sentence is wrong: " + parts2.warnings[0]);
// The body: heading, badge, subtitle, callout, sections, buttons.
let yes = 0, no = 0;
const badge = (t, k) => h("span", { class: "badge " + (k || "") }, t);
const body = runConfirmBody({ h, badge }, {
  name: "my agent", runner: "build-box",
  check: { name: "my agent", risk: "high", valid: true, explain: EXPLAIN, reasons: ["reach out"] },
  onYes: () => { yes++; }, onNo: () => { no++; },
});
const all = text(body);
if (!all.includes("Start my agent on build-box?")) throw new Error("no heading: " + all.slice(0, 120));
if (!all.includes(EXPLAIN[0])) throw new Error("no subtitle");
const warn = walk(body).find((c) => (c.className || "").includes("run-warnings"));
if (!warn) throw new Error("no warnings callout");
for (const want of ["UNENCRYPTED", "private network", "Why this is high risk:"]) {
  if (!text(warn).includes(want)) throw new Error("the callout misses " + want);
}
const heads = byTag(body, "h2").map((c) => c.textContent);
eq(heads.join(","), "Limits,Model,Network,Credentials,Other", "the sections in order");
const buttons = byTag(body, "button");
eq(buttons.length, 2, "the buttons");
eq(buttons[0].textContent, "Start", "the yes button");
eq(buttons[1].textContent, "Cancel", "the no button");
buttons[0].click();
buttons[1].click();
eq(yes, 1, "Start did not reach the caller");
eq(no, 1, "Cancel did not reach the caller");
// An invalid harness: Start stays off.
const bad = runConfirmBody({ h, badge }, {
  name: "x", runner: "r",
  check: { name: "x", risk: "low", valid: false, explain: ["Runs the claude-code agent on r."], errors: ["bad"] },
  onYes: () => {}, onNo: () => {},
});
if (byTag(bad, "button")[0].getAttribute("disabled") === null) throw new Error("an invalid harness offered an enabled Start");
// The reasons sit in the callout, not as a second list over the lines.
const withReasons = runConfirmBody({ h, badge }, {
  name: "x", runner: "r",
  check: { name: "x", risk: "medium", valid: true, explain: ["Runs the agent on r."], reasons: ["can reach the internet"] },
  onYes: () => {}, onNo: () => {},
});
const warn2 = walk(withReasons).find((c) => (c.className || "").includes("run-warnings"));
if (!warn2 || !text(warn2).includes("Because it can reach the internet")) throw new Error("the reasons are not in the callout");
if (text(warn2).includes("Rated")) throw new Error("the callout repeats the badge");
// A missing runner is a sentence with a way back to the form, not a
// picker, and Start stays off while it stands.
const noRunner = runConfirmBody({ h, badge }, {
  name: "x", runner: "server:gone",
  check: { name: "x", risk: "low", valid: true, explain: ["Runs the agent on r."] },
  noRunner: { text: "No reachable runner is the one this harness names.", linkText: "Fix it in the form", href: "#/harness/x" },
  note: "Runs the version in this form, saved or not.",
  onYes: () => {}, onNo: () => {},
});
const all2 = text(noRunner);
if (!all2.includes("No reachable runner") || !all2.includes("Fix it in the form") || !all2.includes("Runs the version in this form")) {
  throw new Error("the missing-runner sentence, link or note is missing: " + all2.slice(0, 200));
}
const links = byTag(noRunner, "a");
if (links.length !== 1 || links[0].getAttribute("href") !== "#/harness/x") throw new Error("the fix link is wrong");
if (byTag(noRunner, "select").length !== 0) throw new Error("the dialog still offers a picker");
if (byTag(noRunner, "button")[0].getAttribute("disabled") === null) throw new Error("Start was offered with no runner");
console.log("OK");
`, map[string]string{"RUNCONFIRM_JS": "runconfirm.js"})
}

// TestRunConfirmCSS pins the two layout rules the phone shots caught: the
// callout carries no fixed width (it fills the dialog), and the body wraps
// its long URLs instead of scrolling sideways.
func TestRunConfirmCSS(t *testing.T) {
	css, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	src := string(css)
	i := strings.Index(src, ".run-confirm .run-warnings {")
	if i < 0 {
		t.Fatal("style.css has no .run-warnings rule")
	}
	rule := src[i : i+strings.Index(src[i:], "}")]
	if strings.Contains(rule, "width:") {
		t.Errorf(".run-warnings carries a fixed width: %s", rule)
	}
	j := strings.Index(src, ".run-confirm {")
	if j < 0 {
		t.Fatal("style.css has no .run-confirm rule")
	}
	body := src[j : j+strings.Index(src[j:], "}")]
	if !strings.Contains(body, "overflow-wrap: anywhere") || !strings.Contains(body, "overflow-y: auto") {
		t.Errorf(".run-confirm does not wrap and scroll vertically only: %s", body)
	}
	if strings.Contains(body, "overflow-x: auto") || strings.Contains(body, "overflow: auto") {
		t.Errorf(".run-confirm scrolls sideways: %s", body)
	}
}

// TestSetPickers checks the sets dialog scales: chosen members are rows
// with a Remove, one picker per kind offers only what is not chosen yet,
// a list of dozens carries a filter box, and the Name input tells password
// managers to leave it alone.
func TestSetPickers(t *testing.T) {
	runViewTest(t, `
const { editSet } = await import(new URL("__CREDENTIALS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
const names = Array.from({ length: 25 }, (_, i) => "secret-" + String(i).padStart(2, "0"));
const put = [];
const ui = { h, set: (el, ...kids) => el.replaceChildren(...kids), api: async (method, path, body) => { put.push([method, path, body]); return {}; }, say: () => {} };
const page = { ui, secrets: names.map((n) => ({ name: n, kind: "secret" })), variables: [{ name: "REGION" }], reload: () => {} };
// The form fills the page's shared #dialog element.
const holder = document.createElement("dialog");
holder.showModal = () => {};
globalThis.document.getElementById = (id) => (id === "dialog" ? holder : null);
editSet(page, null);
const picker = byTag(holder, "select").find((c) => c.getAttribute("aria-label") === "Add a secret…");
if (!picker) throw new Error("no Add a secret picker");
eq(byTag(picker, "option").length, 26, "the picker offers the label plus every secret");
const filter = byTag(holder, "input").find((c) => c.getAttribute("type") === "search");
if (!filter) throw new Error("a list of 25 has no filter box");
// Picking adds a row; Remove takes it back.
picker.value = "secret-07";
for (const fn of picker.listeners.change || []) fn({});
const rows = () => byTag(holder, "button").filter((b) => (b.textContent || "") === "Remove");
if (rows().length !== 1) throw new Error("picking did not add a row: " + rows().length);
rows()[0].click();
if (rows().length !== 0) throw new Error("Remove did not take the row back");
// The Name input tells password managers to leave it alone.
const name = byTag(holder, "input").find((c) => c.getAttribute("placeholder") === "homelab");
if (!name || name.getAttribute("data-1p-ignore") === null || name.getAttribute("data-lpignore") === null) {
  throw new Error("the Name input does not opt out of password managers");
}
console.log("OK");
`, map[string]string{"CREDENTIALS_JS": "credentials.js"})
}

// TestRiskBadgeLevels pins the risk badge the environment card lost in
// #74: the row carries a coloured badge per level, not plain text.
func TestRiskBadgeLevels(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const JOB = { id: "j1", harness: "my agent", runner: "r", state: "succeeded", created: "2026-12-01T00:00:00Z" };
let CHECK = {};
const deps = {
  h, api: async (method, path) => {
    if (path.startsWith("/api/harnesses/")) return { check: CHECK };
    if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
    if (path.endsWith("/console")) return { text: "" };
    if (path.endsWith("/session")) return { events: [] };
    if (path === "/api/approvals") return { approvals: [], errors: {} };
    if (path === "/api/schedules") return { schedules: [], errors: {} };
    return {};
  },
  fail: () => {}, badge: (t, k) => h("span", { class: "badge " + (k || t) }, t), say: () => {},
  fmtTime: (s) => String(s), fmtBytes: (n) => n + " B",
  fmtDuration: () => "5m",
  plural: (n, w) => n + " " + w, sessionView, remote: false,
  confirmRun: async () => true,
};
// The meta line wears the mockup's risk tag: its words and its level in the
// class, so the colour follows the level, and the engine's reasons in the
// tooltip, so the tag is never a bare coloured word (ADR-0028).
for (const [risk, cls] of [["safe", "risk safe"], ["low", "risk low"], ["medium", "risk medium"], ["high", "risk high"]]) {
  CHECK = { valid: true, name: "my agent", target: "server:r", risk, reasons: ["the rule for " + risk], explain: ["Runs the agent on r."] };
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", runner: "r", id: "j1", root });
  if (view.load) await view.load();
  const chip = walk(root).find((c) => c.className === cls && (c.textContent || "") === risk + " risk");
  if (!chip) throw new Error("no risk tag for " + risk);
  if ((chip.getAttribute("title") || "") !== "the rule for " + risk) throw new Error("the tag does not say why for " + risk);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestSignedInBlock checks the signed-in-now table: one row per session
// with its browser, where, stamps and act; the current one marked and
// buttonless; every other one offering a Sign out that carries its opaque
// id; "Sign out all others" above the list; unknown stamps in words.
func TestSignedInBlock(t *testing.T) {
	runViewTest(t, `
const { signedInBlock, pairedBlock } = await import(new URL("__SESSIONS_JS__"));
const { fmtWhen } = await import(new URL("__FORMAT_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
const gone = [];
let others = 0;
const block = signedInBlock({ h }, {
  current: "opaque-2",
  sessions: [
    { id: "opaque-1", browser: "Chrome on macOS", listener: "local", createdAt: "2026-12-01T10:00:00Z", lastSeen: "2026-12-05T09:00:00Z" },
    { id: "opaque-2", browser: "", listener: "local", createdAt: "0001-01-01T00:00:00Z", lastSeen: "0001-01-01T00:00:00Z" },
  ],
}, (id) => { gone.push(id); }, () => { others++; });
const rows = byTag(block, "tr");
eq(rows.length, 3, "the rows plus the header");
if (!text(block).includes("Chrome on macOS")) throw new Error("no browser named");
if (!text(block).includes("Unknown browser")) throw new Error("an unnamed browser is not said so");
// The stamp wears the same words every other table wears, so the pin is
// the formatter's own answer for that moment, not a frozen string.
if (!text(block).includes(fmtWhen("2026-12-01T10:00:00Z"))) throw new Error("no signed-in stamp");
if (!text(block).includes("before this list existed")) throw new Error("an unknown stamp is not said in words");
const marked = rows.filter((c) => text(c).includes("This browser"));
eq(marked.length, 1, "exactly one marked row");
if (byTag(marked[0], "button").length !== 0) throw new Error("the current browser offers a Sign out");
const buttons = byTag(block, "button").filter((b) => (b.textContent || "") === "Sign out");
eq(buttons.length, 1, "one Sign out button");
buttons[0].click();
eq(gone.join(","), "opaque-1", "the Sign out carries the other row's opaque id");
const all = byTag(block, "button").find((b) => (b.textContent || "") === "Sign out all others");
if (!all) throw new Error("no Sign out all others");
all.click();
eq(others, 1, "Sign out all others did not reach the caller");
const paired = pairedBlock({ h }, ["Mac", "Pixel"]);
if (!text(paired).includes("Mac, Pixel.")) throw new Error("the paired names are missing");
if (!byTag(paired, "a")[0].getAttribute("href").includes("/devices")) throw new Error("no way to the Devices page");
console.log("OK");
`, map[string]string{"SESSIONS_JS": "sessions.js", "FORMAT_JS": "format.js"})
}

func TestNoPlusOnlyButtons(t *testing.T) {
	entries, err := os.ReadDir("web")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".js") {
			continue
		}
		src, err := os.ReadFile(filepath.Join("web", e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if re := regexp.MustCompile(`h\("button"[^)]*\},\s*"\+"\)`); re.Match(src) {
			t.Errorf("%s offers a button whose whole label is "+"", e.Name())
		}
	}
}

// TestConnectSources checks the one "Where it may connect" list: every
// host says where it comes from, only an added row may be removed, a
// private host wears the home-network badge and asks once inline, and the
// empty state only speaks when nothing but the model remains.
func TestConnectSources(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local" } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [{ name: "github", description: "git", hosts: [{ host: "h0.example", ports: [443] }], usedBy: [] }] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" },
    spec: { runtime: "claude-code", prompt: "hi", permissions: { network: { egress: [
      { host: "github.com", ports: [443] }, { host: "nas.lan" }, { host: "h0.example", ports: [443] } ] } } } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const all = text(root);
if (!all.includes("Where it may connect")) throw new Error("no heading");
if (!all.includes("added by you") || !all.includes("from policy github")) throw new Error("sources missing: " + all.slice(0, 400));
if (all.includes("Nothing else: the agent cannot reach anything.") || all.includes("Only the model: nothing else.")) throw new Error("the empty state spoke over a full list");
const removes = walk(root).filter((c) => c.tagName === "button" && c.textContent === "Remove");
if (removes.length !== 2) throw new Error("Remove on " + removes.length + " rows, want the two added ones");
if (!all.includes("home network")) throw new Error("the private host wears no badge");
// Adding a private host asks once, inline; Cancel leaves it alone.
const addHostInput = () => walk(root).find((c) => c.tagName === "input" && c.getAttribute("aria-label") === "Host to add");
if (!addHostInput()) throw new Error("no add-a-host input");
const typeHost = (v) => {
  let input = addHostInput();
  if (!input) {
    walk(root).find((c) => c.tagName === "button" && c.textContent === "Add a host").click();
    input = addHostInput();
  }
  input.value = v;
  for (const fn of input.listeners.change || []) fn({});
};
typeHost("router.lan");
const allow = walk(root).find((c) => c.tagName === "button" && c.textContent === "Allow");
if (!allow) throw new Error("adding a home host did not ask");
walk(root).find((c) => c.tagName === "button" && c.textContent === "Cancel").click();
// Allow sets the permission; removing the last private host clears it,
// which shows because the next private add asks again.
typeHost("nas.lan");
walk(root).find((c) => c.tagName === "button" && c.textContent === "Allow").click();
const nasRow = walk(root).find((c) => c.className && String(c.className).includes("row rule") && text(c).includes("nas.lan"));
if (!nasRow) throw new Error("nas.lan row gone");
walk(nasRow).find((c) => c.tagName === "button" && c.textContent === "Remove").click();
typeHost("printer.lan");
if (!walk(root).find((c) => c.tagName === "button" && c.textContent === "Allow")) {
  throw new Error("removing the last private host did not clear the permission");
}
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestKeepsPrivatePermission pins the review's logic check: the
// permission decision counts EVERY private row left in the egress list -
// the model's own host, a credential's, a policy's, or an added one - so
// removing an added private host never cuts the agent off from its own
// model, and removing the last private row turns the permission off.
func TestKeepsPrivatePermission(t *testing.T) {
	runViewTest(t, `
const { keepsPrivatePermission, isPrivateHost } = await import(new URL("__HARNESS_FORM_JS__"));
const model = "my-macbook-pro.fritz.box";
if (!isPrivateHost(model) || !isPrivateHost("nas.lan") || !isPrivateHost("router") || isPrivateHost("github.com")) {
  throw new Error("private classification is wrong");
}
if (!keepsPrivatePermission([{ host: model }, { host: "github.com" }])) throw new Error("a private model row must keep the permission on");
if (keepsPrivatePermission([{ host: "github.com" }])) throw new Error("no private row left must turn it off");
if (!keepsPrivatePermission([{ host: "nas.lan" }, { host: "github.com" }])) throw new Error("an added private row keeps it on");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestImageField checks the sandbox image field: a visible label, only the
// images that carry an agent on offer, the default following the agent, and
// a stored agent that still names the empty base image - shown greyed out
// with a plain line, not rewritten behind the person's back until they touch
// the dropdown.
func TestImageField(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
// spec is the decoded document's spec; the stored-base case re-decodes with
// an image already named, as a harness saved before base was dropped would.
let spec = { runtime: "claude-code", prompt: "hi" };
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code", "base"] } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" },
    spec }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join("");
const imageSelect = () => walk(root).find((c) => c.tagName === "select" && walk(c).some((o) => (o.textContent || "").includes("Claude Code (version not reported)")));
const option = (sel, v) => walk(sel).find((o) => o.tagName === "option" && o.getAttribute("value") === v);
const LINE = "This agent needs the claude-code image.";

// A fresh harness: the agent's image is on offer and selected, and the empty
// base image is not on offer at all.
await harnessEditor(ui, "", "");
if (!text(root).includes("Harness")) throw new Error("the image field has no visible label");
let sel = imageSelect();
if (!sel) throw new Error("no image select with the new labels");
if (option(sel, "base")) throw new Error("the empty base image is offered to a fresh harness");
if (sel.value !== "claude-code") throw new Error("the default does not follow the agent: " + sel.value);

// A stored agent that still names base: the line says where it is headed,
// base shows greyed out and unselectable beside the agent image, and the
// stored file is not rewritten behind the person's back - the line is there
// only while the file still says base.
spec = { runtime: "claude-code", prompt: "hi", sandbox: { image: "base" } };
await harnessEditor(ui, "", "");
sel = imageSelect();
if (!sel) throw new Error("no image select for the stored agent");
if (!text(root).includes(LINE)) throw new Error("the stored base agent shows no line: " + text(root));
const baseOpt = option(sel, "base");
if (!baseOpt) throw new Error("the stored base image is not shown at all");
if (baseOpt.getAttribute("disabled") === null) throw new Error("the stored base image is selectable");
if (!option(sel, "claude-code")) throw new Error("the agent image is not offered beside the stored base");

// Touching the dropdown moves the agent to the image that carries it: the
// line goes, and base is no longer shown.
sel.value = "claude-code";
for (const fn of sel.listeners.change || []) fn({});
if (text(root).includes(LINE)) throw new Error("the line stayed after the agent moved to claude-code");
if (option(imageSelect(), "base")) throw new Error("base is shown again after the move");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestSupervisingSelect checks the supervisor picker: nobody, the saved
// harnesses that could watch this one (never itself, never one that would
// close a cycle, another runner's offered but disabled), a saved name that
// no longer exists marked and warned, and the read-only watches line.
func TestSupervisingSelect(t *testing.T) {
	runViewTest(t, `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));
const LIB = [
  { name: "t", target: "local" },
  { name: "b", target: "local" },
  { name: "c", target: "server:other" },
  { name: "loop", target: "local", supervisor: "t" },
  { name: "w", target: "local", supervisor: "t" },
];
const api = async (method, path) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"] } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harnesses") return LIB;
  if (path === "/api/harness/limits") {
    return { maxCPUs: 4, maxMemoryMiB: 8192, maxDiskMiB: 20480, maxTimeout: "1h", maxCostUSD: 5,
      maxTokens: 1000000, maxSubagents: 4, maxIterations: 20, approvalActions: ["command.run"],
      defaults: { image: "claude-code", cpus: 2, memoryMiB: 2048, diskMiB: 4096, timeout: "30m", maxCostUSD: 1, maxTokens: 1000000 } };
  }
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "t" },
    spec: { runtime: "claude-code", prompt: "hi", target: "local", supervisor: "gone" } }, valid: true };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness", check: { valid: true, name: "t", risk: "low", explain: [], reach: { hosts: [] } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  return {};
};
const root = document.createElement("div");
const appendKids = (el, kids) => { for (const c of kids.flat()) { if (c === undefined || c === null || c === false) continue; el.append(c); } };
const ui = { h, api,
  set: (el, ...kids) => { el.replaceChildren(); appendKids(el, kids); },
  show: (...kids) => { root.replaceChildren(); appendKids(root, kids); },
  fail: (e) => { throw e; },
  say: () => {}, runDialog: () => {}, checkBlock: () => [] };
await harnessEditor(ui, "", "");
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join("");
const sel = walk(root).find((c) => c.tagName === "select" && c.getAttribute("name") === "spec.supervisor");
if (!sel) throw new Error("no supervisor select");
const opts = walk(sel).filter((c) => c.tagName === "option");
const byValue = (v) => opts.find((o) => o.getAttribute("value") === v);
if (!byValue("")) throw new Error("no \"nobody\" option");
if (!byValue("b")) throw new Error("a same-runner harness is missing");
const other = byValue("c");
if (!other || !other.getAttribute("disabled")) throw new Error("another runner's harness is not offered disabled");
if (byValue("t")) throw new Error("the picker offers this harness as its own supervisor");
if (byValue("loop")) throw new Error("the picker offers a harness that would close a cycle");
if (byValue("w")) throw new Error("the picker offers an agent of this one as its supervisor");
if (!byValue("gone") || !byValue("gone").textContent.includes("(not found)")) throw new Error("the deleted supervisor is not marked");
const selectedOpt = opts.find((o) => o.getAttribute("selected") !== null);
if (!selectedOpt || selectedOpt.getAttribute("value") !== "gone") throw new Error("the deleted supervisor is not kept selected");
if (!text(root).includes("is not in the library any more")) throw new Error("no warning for the deleted supervisor");
if (!text(root).includes("Watches: loop, w.")) throw new Error("the watches line is missing");
console.log("OK");
`, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

// TestPhoneSweepRules pins the phone sweep: the shared rules inside the
// 700px media block, the dedicated blocks that must sit after the base
// rules they override (a plain rule later in the file beats an earlier
// media rule of equal specificity, which is how the runner picker and the
// act row each regressed once), and the page markup the CSS depends on.
func TestPhoneSweepRules(t *testing.T) {
	src := readStyleCSS(t)

	for _, want := range []string{
		// Tabs stay on one line and scroll sideways with no visible bar.
		".tabs { flex-wrap: nowrap; overflow-x: auto; scrollbar-width: none; }",
		".tabs::-webkit-scrollbar { display: none; }",
		".tab { white-space: nowrap; flex: none; }",
		// The head's button goes under the lead, the lead full width.
		".head.head-side { flex-direction: column; align-items: flex-start; }",
		// Search takes the line, the chips sit together under it.
		".table-tools { flex-wrap: wrap; }",
		".table-tools .table-search { flex: 1 1 100%; }",
		// The chip is a 40px box: the outline is an inset shadow, not a
		// border, so the 40px control inside it does not make it 42.
		".chip, .chip.table-filter-wrap {",
		"min-height: 40px; padding: 0 10px;",
		"border: 0; box-shadow: inset 0 0 0 1px var(--border);",
		".chip select, .chip button.chip-value { min-height: 40px; padding: 0; }",
		// The stat strip: no stray border at the grid's right edge, an
		// odd last tile spans both columns.
		".stats .stat:nth-child(2n) { border-right: 0; }",
		".stats .stat:last-child:nth-child(odd) { grid-column: 1 / -1; }",
		// The stacked card: the dot column goes, the name cell carries
		// its dot inline, the label never takes more than its share.
		".stack-table td.col-dot { display: none; }",
		".cell-dot-name .dot { display: inline-block; }",
		".stack-table td::before { max-width: 45%; text-align: left; flex: none; }",
		".stack-table td { text-align: right; }",
		".stack-table td > * { min-width: 0; text-align: right; }",
		".stack-table td.detail { text-align: left; }",
		".stack-table td.detail > * { text-align: left; }",
		".stack-table td.detail::before { display: block; }",
		// The act row: right inside the card's padding, no divider
		// above it, no empty strip, no divider under the last row.
		".stack-table td.col-act, .stack-table td.cell-act, .stack-table td:has(.row-menu-wrap) {",
		"width: auto; justify-content: flex-end; align-items: center;",
		".stack-table td.cell-act { border-bottom: 0; justify-content: flex-end; }",
		".stack-table td.cell-act:empty { display: none; }",
		".stack-table tr td:last-child { border-bottom: 0; }",
		// The save bar: the note a line, the buttons full width under it.
		".save-bar { flex-direction: column; align-items: stretch; }",
		".save-bar button { width: 100%; }",
		// A card's subtitle goes under its title.
		".card .card-title { flex-direction: column; align-items: flex-start; gap: 0.15rem; }",
		".card-title .card-why { margin-left: 0; }",
		// The composer: the field beside Send, End session its own line.
		// The actions box dissolves so its two buttons are flex items of
		// the wrapping bar itself.
		".session-bare .session-send { flex-wrap: wrap; }",
		".session-bare .session-send-actions { display: contents; }",
		".session-bare .end-session { flex: 1 1 100%; }",
		// Home: the actions keep the composer's padding, the approval
		// buttons take the line under the question.
		".home-boxwrap .home-actions { padding: 0.6rem 0.75rem; }",
		".home-wait-row { flex-wrap: wrap; }",
		".home-decide { flex: 1 1 100%; justify-content: flex-end; }",
		// The models' group row: name and tag one line, details under.
		".stack-table td:has(.grp-lock) { flex-wrap: wrap; }",
		".stack-table td:has(.grp-lock) > b { order: 1; }",
		".stack-table td:has(.grp-lock) > .grp-lock { order: 2; }",
		".stack-table td:has(.grp-lock) > small { order: 3; flex-basis: 100%; }",
		// The agent meta line: each item owns its separator, so a
		// missing last item leaves no dangling dot; on a phone the
		// gap separates the items and no separator leads a wrapped
		// line as a stray bullet.
		// The bare table inside a card: the rows are lines inside the
		// card's frame, a divider between them and no border of their
		// own; the network's About column is a phone row and the
		// description under the name a desktop one.
		".stack-table.bare tr {",
		".stack-table.bare tr + tr { border-top: 1px solid var(--border); }",
		".about-only { display: none; }",
		".col-about { display: none; }",
		// The palette on a phone is the icon it already is, and the
		// keyboard's mark wears the hover's background.
		".palette-row:hover, .palette-row.sel { background: var(--badge-bg); }",
		".palette span, .palette kbd { display: none; }",
		".palette-dialog { border: 0; padding: 0; background: transparent; max-width: none;",
		// The palette's shape: the group heads, the flex row with its
		// page icon, the 60vh scroll frame, the keyboard footer - and
		// on a phone the anchored dialog, the finger-sized row and no
		// footer.
		".palette-list { display: grid; gap: 2px; margin-top: 0.5rem; max-height: 60vh; overflow-y: auto; }",
		".palette-head { font-size: 11px; font-weight: 600; letter-spacing: 0.06em; text-transform: uppercase;",
		".palette-row { display: flex; align-items: center; gap: 0.5rem;",
		".palette-row .palette-ico { width: 17px; height: 17px; flex: none; color: var(--muted); }",
		".palette-foot { font-size: 12px; color: var(--muted);",
		".palette-dialog { margin: calc(var(--bar-h) + 12px) auto auto; }",
		".palette-row { min-height: 40px; }",
		".palette-foot { display: none; }",
		// The agent's runs table fits its narrow column without a
		// sideways scroll on a desktop.
		".table-wrap table.list-table.runs-compact { width: 100%; }",
		".table-wrap table.list-table.runs-compact td:first-child { min-width: 0; }",
		".agent-meta .meta-item { white-space: nowrap; }",
		`.agent-meta .meta-item::before { content: "·"; margin-right: 14px;`,
		".agent-meta .meta-item::before { content: none; }",
		// The price editor is a card placed over the rows, never in
		// them: absolutely against the page section, and its number
		// boxes carry no spinners.
		".models-root { position: relative; }",
		".price-pop { position: absolute;",
		".price-pop input[type=\"number\"] { width: 76px; -moz-appearance: textfield; appearance: textfield; }",
		".price-pop input[type=\"number\"]::-webkit-inner-spin-button { -webkit-appearance: none; margin: 0; }",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("style.css lost the phone rule %q", want)
		}
	}

	// The three dedicated blocks must sit after the base rules they
	// override: the base comes later in the file, and a plain rule
	// later in the file beats an earlier media rule of equal
	// specificity.
	for _, pair := range []struct{ name, base, override string }{
		{"act row", ".table-wrap table.list-table td.col-act { width: 1%; }", ".table-wrap table.list-table.stack-table td.col-act:not(.grp-cell),"},
		{"field rows", ".field { display: grid; grid-template-columns: 220px 1fr;", ".field { grid-template-columns: 1fr; gap: 6px; }"},
		{"palette phone icon", ".palette { display: flex; align-items: center; gap: 0.5rem; margin: 0 auto; width: 380px;", ".palette { width: 40px; height: 40px;"},
		// The phone palette rules override the base ones, so the base
		// rules must sit before the phone block in the file.
		{"palette dialog anchor", ".palette-dialog { border: 0; padding: 0; background: transparent; max-width: none;", ".palette-dialog { margin: calc(var(--bar-h) + 12px) auto auto; }"},
		{"palette row touch", ".palette-row { display: flex;", ".palette-row { min-height: 40px; }"},
		{"palette foot", ".palette-foot { font-size: 12px;", ".palette-foot { display: none; }"},
	} {
		i := strings.Index(src, pair.base)
		j := strings.Index(src, pair.override)
		if i < 0 || j < 0 {
			t.Errorf("style.css lost the %s rule %q or %q", pair.name, pair.base, pair.override)
			continue
		}
		if j < i {
			t.Errorf("the %s phone block sits before the base rule it overrides; a later plain rule would outrank it again", pair.name)
		}
	}

	// The pages the CSS depends on: the name cell that carries its dot
	// inline, the meta items that own their separator, the composer's own
	// line, the detail cells that stack label over value, the labelled
	// price inputs on the models page.
	for _, pin := range []struct{ file, want string }{
		{"web/runners.js", `class: "cell-dot-name"`},
		{"web/tools.js", `class: "cell-dot-name"`},
		{"web/components.js", `class: "meta-item"`},
		{"web/session.js", "end-session"},
		{"web/network.js", `cls: "detail col-about"`},
		{"web/credentials.js", `cls: "detail"`},
		{"web/models.js", "Input price per million tokens for "},
		{"web/models.js", "Output price per million tokens for "},
		{"web/agent.js", `empty: "No runs yet."`},
		{"web/agent.js", `cls: "runs-compact"`},
		{"web/shell.js", "mount.append(paletteDialog)"},
		{"web/shell.js", `"aria-label": "Search or jump to"`},
		{"web/shell.js", `class: "palette-head"`},
		{"web/shell.js", `class: "palette-foot"`},
		{"web/dashboard.js", `class: "stack-table"`},
	} {
		b, err := os.ReadFile(pin.file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), pin.want) {
			t.Errorf("%s lost %q", pin.file, pin.want)
		}
	}
}

// TestWebMarkdown pins the conversation's markdown renderer against the
// things agent-written text can carry: links of every scheme, images, raw
// HTML, nested and unclosed markers, and a hundred thousand characters.
// The renderer may only make the tags its allowlist names, and only the
// attributes the CSS needs.
func TestWebMarkdown(t *testing.T) {
	runViewTest(t, `
const { renderMarkdown, ALLOWED_TAGS } = await import(new URL("__MARKDOWN_JS__"));

const collect = (el, out) => {
  out = out || [];
  for (const c of el.childNodes || []) {
    if (c.nodeType === 1) { out.push(c); collect(c, out); }
  }
  return out;
};
const BT = String.fromCharCode(96); // the code fence and span, without ending the Go string
const host = document.createElement("div");
const paint = (text) => { host.replaceChildren(...renderMarkdown(h, text)); return host; };
const samples = [];
const shot = (text) => { samples.push(paint(text)); return host; };

// Links: only http and https become anchors, and they carry the whole URL
// in the title and open away from this page. Every other scheme stays text.
shot("see [the docs](https://example.com/a?b=1) and [bad](javascript:alert(1)) and [data](data:text/html,x) and [file](file:///etc/passwd)");
const links = collect(host).filter((e) => e.tagName === "a");
if (links.length !== 1) throw new Error("there are " + links.length + " anchors, want 1");
if (links[0].getAttribute("href") !== "https://example.com/a?b=1") throw new Error("the link is not the http one");
if (links[0].getAttribute("rel") !== "noopener noreferrer" || links[0].getAttribute("target") !== "_blank") {
  throw new Error("the link does not open away from this page");
}
if (links[0].getAttribute("title") !== "https://example.com/a?b=1") throw new Error("the link hides its URL");
for (const s of ["javascript:alert(1)", "data:text/html,x", "file:///etc/passwd"]) {
  if (!hasText(host, s)) throw new Error("a bad scheme vanished: " + s);
}

// Images are never loaded: the source stays text, and no img node exists.
shot("![pixel](https://example.com/x.png)");
if (collect(host).some((e) => e.tagName === "img")) throw new Error("an image was loaded");
if (!hasText(host, "![pixel](https://example.com/x.png)")) throw new Error("the image source is not text");

// Raw HTML stays text: the parser has no markup to parse into.
shot("<script>alert(1)</script> and <img src=x onerror=alert(1)>");
if (collect(host).some((e) => e.tagName === "script" || e.tagName === "img")) throw new Error("HTML became markup");
if (!hasText(host, "<script>alert(1)</script>")) throw new Error("the HTML is not shown as written");

// The markers a person writes render as nodes.
shot("**bold** and *italic* and " + BT + "code" + BT + "\n# Head\n## Sub");
const tags = collect(host).map((e) => e.tagName);
for (const want of ["b", "i", "code"]) {
  if (!tags.includes(want)) throw new Error("the " + want + " marker did not render");
}
if (!collect(host).some((e) => (e.className || "").includes("md-h1"))) throw new Error("the heading did not render");

// Fences: a block with its code, closed or not.
shot(BT + BT + BT + "sh\nmake build\n");
if (!collect(host).some((e) => e.tagName === "pre")) throw new Error("the fence did not render a code block");
if (!hasText(host, "make build")) throw new Error("the code is missing");
shot(BT + BT + BT + "unclosed\nrest of the text");
if (!hasText(host, "rest of the text")) throw new Error("an unclosed fence ate the text");

// Lists nest one level; quotes and rules render.
shot("- a\n  - b\n- c\n\n> quoted\n\n---");
const uls = collect(host).filter((e) => e.tagName === "ul");
if (uls.length !== 2) throw new Error("there are " + uls.length + " lists, want two (one nested)");
if (!collect(host).some((e) => e.tagName === "hr")) throw new Error("the rule did not render");
if (!collect(host).some((e) => (e.className || "").includes("md-quote"))) throw new Error("the quote did not render");

// A pipe table renders as a table.
shot("| a | b |\n| --- | --- |\n| 1 | 2 |");
if (!collect(host).some((e) => e.tagName === "table")) throw new Error("the table did not render");
if (!hasText(host, "1")) throw new Error("the table lost its cells");

// The hostile bulk: twenty thousand lines of nested markers, stray asterisks
// and an unclosed fence. It parses, it does not throw, and it is fast.
const big = Array.from({ length: 20000 }, (_, i) => {
  if (i % 7 === 0) return "**bold " + i + "** and *it* and " + BT + "c" + i + BT;
  if (i % 5 === 0) return "word * " + i + " ";
  return "plain " + i + " ";
}).join("\n") + "\n" + BT + BT + BT + "never closed";
const t0 = Date.now();
shot(big);
const ms = Date.now() - t0;
if (ms > 5000) throw new Error("the parser took " + ms + "ms on 20k lines");

// Every node the parser ever made is on the allowlist, and nothing wears
// an attribute beyond the ones the CSS and the link need.
for (const el of samples.flatMap((s) => collect(s))) {
  if (!ALLOWED_TAGS.includes(el.tagName)) throw new Error("the parser made a " + el.tagName);
  for (const bad of ["onerror", "onload", "onclick", "style", "src"]) {
    if (el.getAttribute(bad) !== null) throw new Error(el.tagName + " wears " + bad);
  }
}
console.log("OK");
`, map[string]string{"MARKDOWN_JS": "markdown.js"})
}

// TestWebAgentMCPPicker checks the agent's MCP section as the catalogue
// writes it: the harness's servers listed with kind, risk and tools, the
// picker that adds a reference by name and grants what a remote server
// needs, and the checklist that narrows one server's tools.
func TestWebAgentMCPPicker(t *testing.T) {
	runViewTest(t, mcpPickerBody, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

const mcpPickerBody = `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

globalThis.location = { hash: "" };

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => el.className || "";
const settle = () => new Promise((r) => setTimeout(r, 0));
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};

const CAT = [
  {
    name: "github", url: "https://api.github.com/mcp", type: "http", risk: "low", riskWhy: ["a remote server"],
    toolsCache: {
      runner: "mac", at: "2026-12-18T09:00:00Z", version: "1.2.0",
      tools: [{ name: "create_issue", description: "Open an issue" }, { name: "search_code", description: "Search the code" }, { name: "list_prs", description: "List pull requests" }],
    },
  },
  { name: "sentry", url: "https://sentry.example/sse", type: "sse", risk: "low", riskWhy: ["SSE cannot be filtered"] },
  { name: "gh-plugin", plugin: "gh-plugin", risk: "safe", riskWhy: [] },
  { name: "orphan-plugin", plugin: "orphan", risk: "safe", riskWhy: [] },
  { name: "docs", url: "https://mcp.example.com/v1/mcp", type: "http", risk: "low", riskWhy: ["a remote server"] },
];
const RUNNERS = [
  { name: "mac", plugins: [{ name: "gh-plugin", type: "mcp-server", version: "1.2.3" }] },
  { name: "server", plugins: [] },
];
const DOC = {
  apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "a" },
  spec: {
    prompt: "p",
    mcp: {
      servers: [
        { name: "github", tools: ["create_issue", "search_code"] },
        { name: "sentry" },
        { name: "scratch", command: "uvx" },
      ],
    },
  },
};
const said = [];
const api = async (method, path, body) => {
  if (path === "/api/runners" && method === "GET") return RUNNERS.map((r) => ({ ...r }));
  if (path === "/api/providers" && method === "GET") return { providers: [] };
  if (path === "/api/policies" && method === "GET") return { policies: [] };
  if (path === "/api/harness/limits" && method === "GET") return {
    maxSubagents: 8, maxCostUSD: 100, maxTokens: 1000000, maxCPUs: 4, maxDiskMiB: 1024, maxIterations: 100,
    approvalActions: [],
    defaults: { timeout: "5m", maxCostUSD: 1, maxTokens: 100000, cpus: 1, diskMiB: 128, image: "claude-code" },
  };
  if (path === "/api/harness/decode" && method === "POST") return { doc: DOC };
  if (path === "/api/credentials" && method === "GET") return { credentials: [] };
  if (path === "/api/variables" && method === "GET") return { variables: [] };
  if (path === "/api/sets" && method === "GET") return { sets: [] };
  if (path === "/api/harnesses" && method === "GET") return [];
  if (path === "/api/mcp-servers" && method === "GET") return { servers: CAT.map((s) => ({ ...s })) };
  if (path === "/api/harness/encode" && method === "POST") return { yaml: "", check: { valid: true, errors: [], risk: "low", reasons: [], explain: [], supervises: [] } };
  throw new Error("unexpected call " + method + " " + path);
};
const ui = {
  h, api,
  set: (el, ...kids) => { el.replaceChildren(); append(el, kids); },
  show: (...kids) => {
    const flat = kids.flat().filter((k) => k && k.nodeType === 1);
    const rootEl = document.createElement("div");
    for (const k of flat) rootEl.append(k);
    globalThis.__page = rootEl;
  },
  say: (m) => said.push(m),
  fail: (err) => { throw err; },
};
const dialog = document.createElement("dialog");
dialog.showModal = () => { dialog.open = true; };
dialog.close = () => { dialog.open = false; };
document.getElementById = (id) => (id === "dialog" ? dialog : null);

await harnessEditor(ui, null, "", {});
await settle();
const root = globalThis.__page;
if (!root) throw new Error("the editor never showed its page");

// The section lists the harness's servers: kind, risk, tools, and the
// buttons each kind may have.
const rows = () => {
  const h3 = byTag(globalThis.__page, "h3").find((x) => (x.textContent || "").startsWith("MCP servers"));
  return byTag(h3.parent, "div").filter((d) => (cls(d) || "").split(" ").includes("granted"));
};
if (rows().length !== 3) throw new Error("the section does not list the three servers: " + rows().length);
const ghRow = rows().find((r) => hasText(r, "github"));
if (!byTag(ghRow, "span").some((s) => cls(s).includes("pill") && s.textContent === "Remote")) throw new Error("github is not marked Remote");
if (!byTag(ghRow, "span").some((s) => cls(s).includes("risk") && cls(s).includes("low"))) throw new Error("github wears no risk chip");
if (!hasText(ghRow, "2 of 3 tools")) throw new Error("github's tools read " + ghRow.textContent);
if (!byTag(ghRow, "button").some((b) => b.textContent === "Choose tools")) throw new Error("github offers no tool narrowing");
const sentryRow = rows().find((r) => hasText(r, "sentry"));
if (!hasText(sentryRow, "all tools") || !hasText(sentryRow, "SSE cannot be filtered")) throw new Error("the SSE row does not say so");
if (byTag(sentryRow, "button").some((b) => b.textContent === "Choose tools")) throw new Error("SSE offers a checklist it cannot honour");
const scratchRow = rows().find((r) => hasText(r, "scratch"));
if (!byTag(scratchRow, "span").some((s) => cls(s).includes("pill") && s.textContent === "inline")) throw new Error("the inline server is not marked inline");
if (byTag(scratchRow, "button").length !== 0) throw new Error("the inline row offers buttons the YAML owns");

// The picker: the catalogue, the marks, the filters, and the add.
const addBtn = byTag(root, "button").find((b) => b.textContent === "+ Add MCP server");
if (!addBtn) throw new Error("the section has no add button");
addBtn.click();
if (!dialog.open) throw new Error("the picker did not open");
const prows = () => byTag(dialog, "label").filter((l) => cls(l).includes("list-row"));
if (prows().length !== 5) throw new Error("the picker lists " + prows().length + " servers");
const ghPick = prows().find((l) => hasText(l, "github"));
if (byTag(ghPick, "input")[0].getAttribute("disabled") === null || !hasText(ghPick, "already added")) throw new Error("a server already added is not marked");
if (byTag(ghPick, "input")[0].checked !== true) throw new Error("an already-added server does not wear its checked box");
const orphanPick = prows().find((l) => hasText(l, "orphan-plugin"));
if (byTag(orphanPick, "input")[0].getAttribute("disabled") === null || !hasText(orphanPick, "not installed on any runner")) throw new Error("a plugin no runner holds is not refused");
const plugPick = prows().find((l) => hasText(l, "gh-plugin"));
if (byTag(plugPick, "input")[0].getAttribute("disabled") !== null || !hasText(plugPick, "on mac")) throw new Error("a plugin a runner holds is refused");
const search = byTag(dialog, "input").find((i) => i.getAttribute("placeholder") === "Search servers…");
search.value = "search_code";
search.fire("input");
if (prows().length !== 1 || !hasText(prows()[0], "github")) throw new Error("the search did not find github by a tool name");
search.value = "";
search.fire("input");
const kindChip = byTag(dialog, "button").find((b) => b.getAttribute("aria-label") === "Kind:");
if (!kindChip) throw new Error("the picker has no kind filter chip");
const popItems = () => byTag(dialog, "button").filter((b) => cls(b).includes("pop-item"));
kindChip.click();
popItems().find((b) => b.textContent === "Plugin").click();
if (prows().length !== 2) throw new Error("the kind filter did not narrow to plugins: " + prows().length);
kindChip.click();
popItems().find((b) => b.textContent === "all").click();
if (prows().length !== 5) throw new Error("the kind filter did not come back: " + prows().length);
const addDlg = byTag(dialog, "button").find((b) => /^Add \d+ servers?$/.test(b.textContent));
if (addDlg.textContent !== "Add 0 servers" || addDlg.disabled !== true) throw new Error("the add button starts empty: " + addDlg.textContent);
const plugBox = byTag(prows().find((l) => hasText(l, "gh-plugin")), "input")[0];
plugBox.checked = true;
plugBox.fire("change");
if (addDlg.textContent !== "Add 1 server") throw new Error("the add button does not count: " + addDlg.textContent);
addDlg.click();
if (dialog.open) throw new Error("the picker stayed open after adding");
const servers = DOC.spec.mcp.servers;
if (servers.length !== 4 || servers[3].name !== "gh-plugin" || servers[3].url !== undefined) throw new Error("the add did not write a reference: " + JSON.stringify(servers[3]));
if (!said.some((s) => s === "Added gh-plugin.")) throw new Error("the add says nothing: " + said.join(" | "));

// Picking a remote server grants its host, the grant the sentence on the
// MCP page promises.
byTag(globalThis.__page, "button").find((b) => b.textContent === "+ Add MCP server").click();
const dBox = byTag(prows().find((l) => hasText(l, "docs")), "input")[0];
dBox.checked = true;
dBox.fire("change");
byTag(dialog, "button").find((b) => b.textContent === "Add 1 server").click();
const egress = (DOC.spec.permissions && DOC.spec.permissions.network && DOC.spec.permissions.network.egress) || [];
if (egress.length !== 1 || egress[0].host !== "mcp.example.com") throw new Error("picking a remote server did not grant its host: " + JSON.stringify(egress));
if (!said.some((s) => s.includes("now allowed under Internet and network: mcp.example.com"))) throw new Error("the add does not say what it granted");

// The checklist narrows one server's tools; all checked drops the key.
byTag(globalThis.__page, "button").find((b) => b.textContent === "+ Add MCP server").click();
byTag(rows().find((r) => hasText(r, "github")), "button").find((b) => b.textContent === "Choose tools").click();
if (!dialog.open || !hasText(dialog, "Tools for github")) throw new Error("the checklist did not open");
const trows = () => byTag(dialog, "label").filter((l) => cls(l).includes("list-row"));
if (trows().length !== 3) throw new Error("the checklist lists " + trows().length + " tools");
const createBox = byTag(trows().find((l) => hasText(l, "create_issue")), "input")[0];
if (createBox.checked !== true) throw new Error("a narrowed tool starts unchecked");
const saveBtn = byTag(dialog, "button").find((b) => /^Save \d+ of \d+$/.test(b.textContent));
if (saveBtn.textContent !== "Save 2 of 3") throw new Error("the save button reads " + saveBtn.textContent);
createBox.checked = false;
createBox.fire("change");
if (saveBtn.textContent !== "Save 1 of 3") throw new Error("the save button does not follow the checks");
saveBtn.click();
if (dialog.open) throw new Error("the checklist stayed open");
if (JSON.stringify(DOC.spec.mcp.servers.find((s) => s.name === "github").tools) !== '["search_code"]') {
  throw new Error("the tools did not narrow: " + JSON.stringify(DOC.spec.mcp.servers.find((s) => s.name === "github")));
}
const ghRow2 = rows().find((r) => hasText(r, "github"));
if (!hasText(ghRow2, "1 of 3 tools")) throw new Error("the row does not say the narrowed count");
byTag(ghRow2, "button").find((b) => b.textContent === "Choose tools").click();
byTag(dialog, "button").find((b) => b.textContent === "All").click();
byTag(dialog, "button").find((b) => b.textContent === "Save 3 of 3").click();
if (DOC.spec.mcp.servers.find((s) => s.name === "github").tools !== undefined) throw new Error("all checked did not drop the tools key");
const ghRow3 = rows().find((r) => hasText(r, "github"));
if (!hasText(ghRow3, "all tools")) throw new Error("the row does not say every tool");

// None cannot be saved: an empty list is a spec error.
byTag(ghRow3, "button").find((b) => b.textContent === "Choose tools").click();
byTag(dialog, "button").find((b) => b.textContent === "None").click();
const saveBtn2 = byTag(dialog, "button").find((b) => /^Save \d+ of \d+$/.test(b.textContent));
if (saveBtn2.textContent !== "Save 0 of 3" || saveBtn2.disabled !== true) throw new Error("an empty list can be saved");

console.log("OK");
`

// The kill switch's way back (fix/kill-switch-ux): Stop all is one press,
// and Resume all is one press - in the top bar, in a banner on every page,
// on a stopped runner's row, and on the agent page whose runner refuses
// jobs. These tests pin each face: the dialog's words and its checkbox,
// the shell's two faces, the list's red pill and visible way back, the
// runner page's pill and menu, the agent page's disabled Run now with its
// spoken reason, and the "Run now" path's sentence when every runner that
// fits is stopped.

// TestResumeAllBody pins Resume all's one question: what comes back
// (runners by name, collapsed when the list is long), the schedules Stop
// all paused behind a single checkbox that is on by default, and the
// runners not answering named as coming back when they answer. The answer
// carries the checkbox's state: Resume all with the box on means "the
// schedules too".
func TestResumeAllBody(t *testing.T) {
	runViewTest(t, `
const { resumeAllBody } = await import(new URL("__ASK_JS__"));
const root = document.createElement("div");
let answer;
let cancels = 0;
const build = (o) => {
  answer = undefined;
  cancels = 0;
  root.replaceChildren(resumeAllBody({ h }, Object.assign({}, o, {
    onYes: (v) => { answer = v; },
    onNo: () => { cancels++; },
  })));
};
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const button = (text) => walk(root).find((c) => c.tagName === "button" && c.textContent === text);
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };

// One runner, nothing paused: the singular words, no checkbox, no note
// about runners that are not answering.
build({ killed: ["gpu"], down: [], marked: [] });
eq(walk(root).find((c) => c.tagName === "h1").textContent, "Resume all?", "the heading is the question");
if (!hasText(root, "1 runner accepts jobs again: gpu.")) throw new Error("the sentence is missing: " + root.textContent);
if (walk(root).some((c) => c.tagName === "input")) throw new Error("a checkbox shows with no schedules paused");
button("Resume all").click();
eq(answer, true, "Resume all with the box on (the default)");
button("Cancel").click();
eq(cancels, 1, "Cancel");

// A long list collapses, and the count stays exact.
build({ killed: Array.from({ length: 10 }, (_, i) => "r" + i), down: [], marked: [] });
eq(walk(root).find((c) => c.tagName === "h1").textContent, "Resume all?", "the heading is the question");
if (!hasText(root, "10 runners accept jobs again:")) throw new Error("the plural sentence is missing: " + root.textContent);
if (!hasText(root, "+2 more")) throw new Error("the collapsed list does not say how many are hidden");
if (hasText(root, "r9")) throw new Error("a name past the eighth shows anyway");

// The runners not answering: the singular and the plural.
build({ killed: ["r"], down: ["late"], marked: [] });
if (!hasText(root, "late does not answer: it accepts jobs again when it answers.")) {
  throw new Error("the singular note is missing: " + root.textContent);
}
build({ killed: ["r"], down: ["a", "b"], marked: [] });
if (!hasText(root, "a, b do not answer: they accept jobs again when they answer.")) {
  throw new Error("the plural note is missing: " + root.textContent);
}

// The paused schedules: a checkbox that is on by default, naming them and
// collapsing when the list is long. Unchecking it changes the answer.
const many = Array.from({ length: 8 }, (_, i) => ({ harness: "s" + i, runner: "r" }));
build({ killed: ["r"], down: [], marked: many });
const box = walk(root).find((c) => c.tagName === "input");
if (!box) throw new Error("the paused schedules have no checkbox");
eq(box.checked, true, "the checkbox starts on");
if (!hasText(root, "Also resume the 8 schedules that Stop all paused")) throw new Error("the checkbox does not count: " + root.textContent);
if (!hasText(root, "+2 more")) throw new Error("the schedule list does not collapse");
const listed = walk(root).find((c) => (c.className || "").split(" ").includes("check-list"));
eq((listed.getAttribute("title") || "").split(", ").length, 8, "the tooltip holds the whole list");
button("Resume all").click();
eq(answer, true, "Resume all with the box on");
box.checked = false;
button("Resume all").click();
eq(answer, false, "Resume all with the box off");

// Two schedules wear the plural and their names.
build({ killed: ["r"], down: [], marked: [{ harness: "poem", runner: "gpu" }, { harness: "tree", runner: "gpu" }] });
if (!hasText(root, "Also resume the 2 schedules")) throw new Error("the count is wrong: " + root.textContent);
if (!hasText(root, "poem (gpu), tree (gpu)")) throw new Error("the schedules are not named: " + root.textContent);

// The rare race: the fleet moved between the press and this read, and no
// runner is killed any more - only the down ones remain. The heading says
// they come back when they answer, and no empty list wears a sentence.
build({ killed: [], down: ["late"], marked: [] });
eq(walk(root).find((c) => c.tagName === "h1").textContent, "Resume all?", "the heading is the question");
if (hasText(root, "jobs again:")) throw new Error("an empty list wears a sentence");
console.log("OK");
`, map[string]string{"ASK_JS": "ask.js"})
	// The glue app.js cannot be loaded here for: it reads the fleet fresh,
	// asks this question, and posts the answer - schedules included, or
	// with ?schedules=false when the box is off.
	app, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	src := string(app)
	for _, want := range []string{"resumeAllBody(", `"/api/resume"`, "?schedules=false", "pausedBy === \"stop-all\""} {
		if !strings.Contains(src, want) {
			t.Errorf("app.js lost the Resume all glue: %s", want)
		}
	}
}

// TestShellKillSwitchFaces pins the shell's two faces of the kill switch:
// while any runner refuses new jobs, the top bar's red "Stop all" becomes
// the primary "Resume all" (the way back is where the way out was, never a
// second button to go looking for) and a banner on every page says so in
// words with the way back one press away. When the fleet accepts jobs
// again both revert; a read that fails leaves what is painted.
func TestShellKillSwitchFaces(t *testing.T) {
	runViewTest(t, `
const { mountShell } = await import(new URL("__SHELL_JS__"));
let runners = [];
let down = false;
let kills = 0;
let resumes = 0;
const api = async (method, path) => {
  if (path === "/api/agents") return { agents: [], errors: {} };
  if (path === "/api/runners") { if (down) throw new Error("unreachable"); return runners; }
  throw new Error("unexpected " + method + " " + path);
};
const eq = (g, w, what) => { if (g !== w) throw new Error(what + ": " + JSON.stringify(g) + ", want " + JSON.stringify(w)); };
const mount = document.createElement("body");
const shell = mountShell({ h, api, fmtTime: (s) => String(s).slice(11, 16),
  onKill: () => { kills++; }, onResumeAll: () => { resumes++; } }, mount);
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byId = (id) => walk(mount).find((c) => c.getAttribute && c.getAttribute("id") === id);
const button = (text) => walk(mount).find((c) => c.tagName === "button" && c.textContent === text);
const hasClass = (el, cls) => String((el.className || "")).split(/\s+/).includes(cls);
const banner = () => byId("kill-banner");
const stop = () => byId("stop-all");
// Pages that show runners of their own (Home's RUNNERS card) subscribe to
// the fleet answer instead of asking again.
const seen = [];
const unsubscribe = shell.subscribeRunners((list) => seen.push(list));

// Before the fleet has spoken: red Stop all, no banner.
if (!stop().textContent.includes("Stop all")) throw new Error("the bar does not start with Stop all: " + stop().textContent);
if (!hasClass(stop(), "danger")) throw new Error("the bar does not start red");
if (!banner().hidden) throw new Error("the banner shows before anything is stopped");

// One runner stopped: the banner says so in words, and the bar becomes the
// way back.
runners = [{ name: "gpu", status: { killed: true } }, { name: "local", status: {} }];
await shell.refreshRunners();
if (seen.length !== 1 || seen[0].length !== 2) {
  throw new Error("the fleet answer did not reach the subscriber: " + JSON.stringify(seen));
}
if (banner().hidden) throw new Error("the banner does not show while a runner refuses jobs");
if (!banner().textContent.includes("Stop all is active: 1 runner refuses new jobs.")) {
  throw new Error("the banner's words: " + banner().textContent);
}
eq((banner().childNodes[0].getAttribute("title") || ""), "gpu", "the banner names the runner");
if (!stop().textContent.includes("Resume all")) throw new Error("the bar did not become Resume all: " + stop().textContent);
if (!hasClass(stop(), "primary") || hasClass(stop(), "danger")) throw new Error("the bar is not primary: " + stop().className);
if (stop().getAttribute("aria-label") !== "Resume all") throw new Error("the accessible name did not follow");

// Both ways back call onResumeAll, and the kill is never called again.
button("Resume all…").click();
eq(resumes, 1, "the banner's button");
stop().click();
eq(resumes, 2, "the flipped bar");
eq(kills, 0, "the kill while stopped");

// Two runners: the count is plural and the names ride in the tooltip.
runners = [{ name: "a", status: { killed: true } }, { name: "b", status: { killed: true } }];
await shell.refreshRunners();
if (!banner().textContent.includes("2 runners refuse new jobs.")) throw new Error("the plural: " + banner().textContent);
eq((banner().childNodes[0].getAttribute("title") || ""), "a, b", "the tooltip names both");

// Back to normal: the banner hides and empties, and the bar flips back.
runners = [{ name: "gpu", status: {} }];
await shell.refreshRunners();
if (!banner().hidden) throw new Error("the banner stays after the fleet accepts jobs again");
if (banner().childNodes.length !== 0) throw new Error("the banner keeps its old words");
if (!stop().textContent.includes("Stop all")) throw new Error("the bar did not flip back");
if (!hasClass(stop(), "danger")) throw new Error("the flipped-back bar is not red");

// A read that fails leaves what is painted, and tells nobody.
runners = [{ name: "gpu", status: { killed: true } }];
await shell.refreshRunners();
down = true;
await shell.refreshRunners();
if (!stop().textContent.includes("Resume all")) throw new Error("a failed read flipped the bar");
if (banner().hidden) throw new Error("a failed read hid the banner");
if (seen.length !== 4) throw new Error("a failed read told the subscriber: " + seen.length);
// Leaving the page stops the subscription.
down = false;
unsubscribe();
await shell.refreshRunners();
if (seen.length !== 4) throw new Error("the subscription outlived the page: " + seen.length);
console.log("OK");
`, map[string]string{"SHELL_JS": "shell.js"})
}

// TestRunnersListStoppedRunner pins the list's face of a stopped runner:
// the red pill that names the decision ("stopped by Stop all"), the red
// dot, and the way back as a button visible on the row itself - the act is
// one press from the row that shows it, never a menu row to discover
// first. The press resumes that runner, says so (its schedules stay paused
// until they are resumed on purpose), and the row reverts. The row menu
// wears the same act with the same words.
func TestRunnersListStoppedRunner(t *testing.T) {
	runViewTest(t, `
const { runnersView, runnerActionItems } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const refs = [{ name: "gpu", ssh: "gpu" }, { name: "local", socket: "/run/hcc/runner.sock" }];
const statuses = {
  gpu: { name: "gpu", ssh: "gpu", status: { target: "server:g", running: 0, queued: 0, maxConcurrent: 4, killed: true, version: "v0.1.6", lastContact: ago(1) } },
  local: { name: "local", status: { target: "local", running: 0, queued: 0, maxConcurrent: 2, version: "v0.1.6", lastContact: ago(0) } },
};
const posted = [];
const said = [];
const api = async (method, path) => {
  if (path === "/api/ssh-hosts") return { hosts: ["gpu"] };
  if (path === "/api/runner-version") return { version: "v0.1.6" };
  if (path === "/api/runners?status=false") return refs;
  if (path === "/api/local") return { ready: true, registered: true, socket: "/run/hcc/runner.sock", setup: { running: 0, steps: [] } };
  if (method === "POST" && path === "/api/runners/gpu/resume") {
    posted.push(method + " " + path);
    statuses.gpu.status.killed = false; // the runner accepts jobs again
    return {};
  }
  if (path.startsWith("/api/runners/")) return statuses[path.split("/")[3]];
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
const updateTo = (r) => (r.ssh && r.status && r.status.version !== "v0.1.6" ? "v0.1.6" : "");
const ui = {
  h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: () => {},
  updateTo, hasUpdateButton: (r) => !r.installing && Boolean(updateTo(r) || r.localUpdate),
  setInstallable: () => {}, deviceName: null,
};
await runnersView(ui);
await new Promise((r) => setTimeout(r, 30));

const rows = () => byTag(root, "tr").filter((tr) => (tr.childNodes[0] || {}).tagName === "td");
if (rows().length !== 2) throw new Error("the table has " + rows().length + " rows");
const gpuRow = rows().find((tr) => text(tr).includes("gpu"));
// The red pill names the decision, and the dot is red.
const pill = walk(gpuRow).find((c) => (c.className || "").split(" ").includes("runner-problem"));
if (!pill || pill.textContent !== "stopped by Stop all") throw new Error("the pill: " + (pill ? pill.textContent : "none"));
if (!String(pill.className).split(" ").includes("bad")) throw new Error("the pill is not red: " + pill.className);
const dots = walk(gpuRow).filter((c) => (c.className || "").split(" ").includes("dot"));
if (!dots.length || dots.some((d) => !String(d.className).split(" ").includes("r"))) {
  throw new Error("the stopped runner's dot is not red: " + dots.map((d) => d.className).join(" | "));
}
// The way back is on the row itself.
const back = walk(gpuRow).find((c) => c.tagName === "button" && c.textContent === "Accept jobs again");
if (!back) throw new Error("the row has no way back");
if (!String(back.className).split(" ").includes("row-resume")) throw new Error("the button is not the row's own: " + back.className);
// A healthy row wears none of it.
const localRow = rows().find((tr) => text(tr).includes("local"));
if (walk(localRow).some((c) => c.tagName === "button" && c.textContent === "Accept jobs again")) {
  throw new Error("a healthy runner is offered a resume");
}
if (walk(localRow).some((c) => (c.className || "").split(" ").includes("runner-problem"))) {
  throw new Error("a healthy runner wears a problem pill");
}
// The press resumes, says so (the schedules stay paused until they are
// resumed on purpose), and the row reverts.
back.click();
await new Promise((r) => setTimeout(r, 30));
if (posted.join() !== "POST /api/runners/gpu/resume") throw new Error("the press: " + posted.join(" | "));
if (!said.some((s) => s.includes("gpu accepts jobs again") && s.includes("schedules stay paused"))) {
  throw new Error("the say: " + said.join(" | "));
}
const gpuRow2 = rows().find((tr) => text(tr).includes("gpu"));
if (!gpuRow2 || text(gpuRow2).includes("stopped by Stop all")) throw new Error("the row did not revert");
if (walk(gpuRow2).some((c) => c.tagName === "button" && c.textContent === "Accept jobs again")) {
  throw new Error("the resumed runner still wears the way back");
}

// The row menu wears the same act with the same words - and a healthy
// runner is offered neither it nor a stop that does not apply.
const menuUi = { api, say: () => {}, fail: (e) => { throw e; }, updateTo, hasUpdateButton: () => false };
const items = runnerActionItems(menuUi, { name: "x", ssh: "x", status: { killed: true, running: 0, queued: 0 } }, false, () => {});
if (!items.some((i) => i.label === "Accept jobs again")) throw new Error("the menu has no way back: " + items.map((i) => i.label).join(" | "));
if (items.some((i) => i.label === "Stop all jobs")) throw new Error("a stopped runner is offered a stop");
const healthy = runnerActionItems(menuUi, { name: "x", ssh: "x", status: { killed: false, running: 0, queued: 0 } }, false, () => {});
if (healthy.some((i) => i.label === "Accept jobs again")) throw new Error("a healthy runner is offered a resume");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}

// TestRunnerDetailStoppedRunner pins the runner page's face of a stopped
// runner: the page says "stopped by Stop all" in the state's words, the
// dots wear the way back (and not the stop that no longer applies), and
// the press resumes the runner and the page reverts.
func TestRunnerDetailStoppedRunner(t *testing.T) {
	runViewTest(t, `
const { runnerView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const byTag = (el, tag) => walk(el).filter((c) => c.tagName === tag);
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();
const facts = { target: "server:g", running: 0, queued: 0, maxConcurrent: 4, killed: true,
  version: "v0.1.6", lastContact: ago(1), images: ["claude-code"] };
const gpu = { name: "gpu", ssh: "gpu", status: facts };
const local = { name: "local", socket: "/run/hcc/runner.sock",
  status: { target: "local", running: 0, queued: 0, maxConcurrent: 2, version: "v0.1.6", lastContact: ago(0) } };
const posted = [];
const said = [];
const api = async (method, path) => {
  if (path === "/api/ssh-hosts") return { hosts: ["gpu"] };
  if (path === "/api/runners") return [gpu, local];
  if (path === "/api/jobs") return { jobs: [] };
  if (method === "POST" && path === "/api/runners/gpu/resume") {
    posted.push(method + " " + path);
    facts.killed = false;
    return {};
  }
  if (path === "/api/runners/gpu") return gpu;
  if (path === "/api/runners/local") return local;
  if (path === "/api/runners/gpu/settings") return {
    settings: { maxConcurrent: 4, maxPluginVMs: 2, maxDiskMiB: 4096, retentionJobs: 100,
      retentionAge: "720h", approvalTimeout: "30m", contactTimeout: "72h",
      minScheduleInterval: "15m", pricing: {}, toolsDeny: [] },
    bounds: { maxConcurrent: 8, maxPluginVMs: 4, maxDiskMiB: 8192 } };
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("div");
const set = (el, ...kids) => {
  el.replaceChildren();
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false) continue;
    el.append(typeof k === "string" ? document.createTextNode(k) : k);
  }
};
const ui = { h, api, say: (m) => said.push(m), fail: (e) => { throw e; },
  show: (...kids) => set(root, ...kids), set, every: () => {},
  fmtTime: (s) => String(s), fmtWhen: (s) => String(s), ask: async () => false,
  plural: (n, w) => n + " " + w, fmtBytes: (n) => String(n), fmtDuration: (n) => String(n) };
await runnerView(ui, "gpu");
await new Promise((r) => setTimeout(r, 30));

// The page says the runner is stopped by Stop all, in the words a person
// would use.
if (!text(root).includes("stopped by Stop all")) {
  throw new Error("the page does not say the runner is stopped: " + text(root).slice(0, 300));
}
// The dots wear the way back, and not the stop that no longer applies.
const dots = byTag(root, "button").find((b) => b.getAttribute("aria-label") === "More for gpu");
if (!dots) throw new Error("the header has no row menu");
dots.click();
const layer = document.body.querySelectorAll(".row-pop-layer")[0];
if (!layer) throw new Error("the row menu did not open");
const items = [...layer.querySelectorAll(".row-menu-item")].map((b) => b.textContent);
if (!items.some((i) => i.includes("Accept jobs again"))) throw new Error("the menu has no way back: " + items.join(" | "));
if (items.some((i) => i.includes("Stop all jobs"))) throw new Error("a stopped runner is offered a stop");
const back = [...layer.querySelectorAll(".row-menu-item")].find((b) => b.textContent.includes("Accept jobs again"));
back.click();
await new Promise((r) => setTimeout(r, 30));
if (posted.join() !== "POST /api/runners/gpu/resume") throw new Error("the press: " + posted.join(" | "));
if (!said.some((s) => s.includes("gpu accepts jobs again"))) throw new Error("the say: " + said.join(" | "));
if (text(root).includes("stopped by Stop all")) throw new Error("the page did not revert after the resume");
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js"})
}

// TestAgentPageStoppedRunner pins the agent page's face of the kill
// switch: while the page's runner refuses new jobs, "Run now" is disabled
// and the reason is said out loud beside it with the way back ("Its runner
// r refuses new jobs after Stop all." and "Accept jobs again on r"),
// because a disabled button's tooltip is shown by no browser and read by
// no phone. The press resumes the runner and the page reverts.
//
// The meta line's fold-in is pinned here too: an agent whose run is in
// progress says "running since ..." (or "starting up" before it has
// started), never "has not run yet" under a pill that says running.
func TestAgentPageStoppedRunner(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: [], trigger: "" };
const job = (state, extra) => Object.assign({ id: "job-1", harness: "my agent", runner: "r", state,
  created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z",
  usage: { inputTokens: 0, outputTokens: 0, costUSD: 0, costKnown: true } }, extra || {});
let killed = true;
let current = job("running");
const posted = [];
const said = [];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [current], errors: {} };
  if (path === "/api/runners") return [{ name: "r", status: { killed, target: "server:r", running: 1, queued: 0, maxConcurrent: 2, version: "v1" } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/agents") return { agents: [], errors: {} };
  if (path.endsWith("/console")) return { text: "" };
  if (method === "POST" && path === "/api/runners/r/resume") { killed = false; return {}; }
  if (path.endsWith("/jobs/job-1")) return current;
  throw new Error("unexpected " + method + " " + path);
};
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t),
  say: (m) => said.push(m),
  fmtTime: (s) => String(s).slice(11, 19), fmtDuration: () => "5m", fmtBytes: (n) => n + " B",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"),
  confirmRun: async () => true,
};
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (el, cls) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const button = (el, text) => walk(el).find((c) => c.tagName === "button" && c.textContent === text) || null;
const render = async () => {
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
  await view.load();
  return root;
};

// The stopped runner: Run now is disabled, and the reason is said out
// loud beside it with the way back.
let root = await render();
const run = button(root, "Run now");
if (!run) throw new Error("there is no Run now");
if (run.getAttribute("disabled") === null) throw new Error("Run now is not disabled on a stopped runner");
const warn = byClass(root, "warn-box").find((w) => (w.textContent || "").includes("refuses new jobs after Stop all"));
if (!warn) throw new Error("the page does not say why the run is off: " + root.textContent.slice(0, 300));
if (!warn.textContent.includes("Its runner r refuses new jobs after Stop all.")) throw new Error("the sentence: " + warn.textContent);
const back = button(root, "Accept jobs again on r");
if (!back) throw new Error("the warn box has no way back");
// The press resumes the runner, says so, and the page comes back.
back.click();
await new Promise((r) => setTimeout(r, 30));
if (!posted.some((p) => p === "POST /api/runners/r/resume")) throw new Error("the press: " + posted.join(" | "));
if (!said.some((s) => s.includes("r accepts jobs again"))) throw new Error("the say: " + said.join(" | "));
const run2 = button(root, "Run now");
if (!run2 || run2.getAttribute("disabled") !== null) throw new Error("Run now did not come back");
if (byClass(root, "warn-box").some((w) => (w.textContent || "").includes("refuses new jobs"))) {
  throw new Error("the warn box stayed");
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentMetaFoldIn pins the agent page's one line under the header: a
// run in progress says so ("running since ..." - or the word the run wears
// while it waits for a slot or its sandbox), and never "has not run yet"
// under a pill that says running. A finished run still says "last run".
func TestAgentMetaFoldIn(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "server:r", risk: "low", reasons: [], explain: [], trigger: "" };
const job = (state, extra) => Object.assign({ id: "job-1", harness: "my agent", runner: "r", state,
  created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z",
  usage: { inputTokens: 0, outputTokens: 0, costUSD: 0, costKnown: true } }, extra || {});
let current = job("running");
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [current], errors: {} };
  if (path === "/api/runners") return [];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/agents") return { agents: [], errors: {} };
  if (path.endsWith("/console")) return { text: "" };
  if (path.endsWith("/jobs/job-1")) return current;
  throw new Error("unexpected " + path);
};
const deps = {
  h, api, fail: (e) => { throw e; }, badge: (t) => h("span", { class: "badge" }, t),
  say: () => {}, fmtTime: (s) => String(s).slice(11, 19), fmtDuration: () => "5m", fmtBytes: (n) => n + " B",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), confirmRun: async () => true,
};
const render = async () => {
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
  await view.load();
  return root.textContent;
};
// A run in progress says so: the line does not claim the agent has never
// run while the pill above it says running.
let line = await render();
if (!line.includes("running since 00:00:01")) throw new Error("a running agent's line: " + line.slice(0, 400));
// Before it has started the line wears the word the run wears - queued -
// and not "starting up", which is the sandbox being built. The pill wears
// the same word, so the check reads the meta line itself.
current = job("queued", { started: null });
{
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", runner: "r", id: "job-1", root });
  await view.load();
  const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
  const meta = walk(root).find((c) => (c.className || "").toString().split(" ").includes("agent-meta"));
  const mt = meta ? meta.textContent : "";
  if (!mt.includes("queued")) throw new Error("a queued agent's line: " + mt);
  if (mt.includes("starting up")) throw new Error("a queued agent still says starting up: " + mt);
}
// A finished run still says "last run", and never "running since".
current = job("succeeded", { finished: "2026-12-02T00:05:00Z" });
line = await render();
if (!line.includes("last run")) throw new Error("a finished agent's line lost its last run");
if (line.includes("running since")) throw new Error("a finished agent still says running");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentRunnerPickStopped pins the "Run now" path's answer when every
// runner that fits is stopped by the kill switch: that is not "no runner
// fits" - the sentence names the stopped runners and shows the way back,
// and nothing is confirmed or started.
func TestAgentRunnerPickStopped(t *testing.T) {
	runViewTest(t, `
const { makeAgentRunner } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const said = [];
const posted = [];
let runners = [{ name: "r1", status: { killed: true, target: "server:h" } }];
const api = async (method, path) => {
  posted.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) {
    return { yaml: "kind: Harness", check: { valid: true, target: "server:h", risk: "low", reasons: [], explain: [] } };
  }
  if (path === "/api/runners") return runners;
  throw new Error("unexpected " + method + " " + path);
};
const { runNow } = makeAgentRunner({
  api, say: (m) => said.push(m), fail: (e) => { throw e; },
  harness: "my agent", remote: false,
  confirmRun: async () => { throw new Error("the run was confirmed although no runner accepts"); },
  getKnown: () => null,
  onStarted: () => { throw new Error("a run was started although no runner accepts"); },
});
await runNow();
if (!said.some((s) => s.includes("Its runner r1 refuses new jobs after Stop all: accept jobs again on the Runners page."))) {
  throw new Error("the single stopped runner is not named: " + said.join(" | "));
}
runners = runners.concat([{ name: "r2", status: { killed: true, target: "server:h" } }]);
said.length = 0;
await runNow();
if (!said.some((s) => s.includes("Runners r1, r2 refuse new jobs after Stop all"))) {
  throw new Error("the stopped runners are not counted: " + said.join(" | "));
}
if (posted.some((p) => p.startsWith("POST"))) throw new Error("something was started: " + posted.join(" | "));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestHarnessYamlTools is the YAML view's three tools: the defaults switch
// shows the server's effective spec verbatim with the default-only lines
// muted, Download saves the stored YAML (not the editor's, not the
// defaults view), and Import refuses what it must - oversized, invalid,
// another agent's - and for a valid file replaces the editor and marks
// the save bar.
func TestHarnessYamlTools(t *testing.T) {
	runViewTest(t, yamlToolsBody, map[string]string{"HARNESS_FORM_JS": "harness-form.js"})
}

const yamlToolsBody = `
const { harnessEditor } = await import(new URL("__HARNESS_FORM_JS__"));

const byTag = (el, tag) => {
  const out = [];
  (function w(n) {
    for (const c of n.childNodes || []) {
      if (c.tagName === tag) out.push(c);
      if (c.childNodes) w(c);
    }
  })(el);
  return out;
};
const cls = (el) => ((el.className || "") + " " + ((el.getAttribute && el.getAttribute("class")) || ""));
const has = (el, text) => (el.textContent || "").includes(text);
const settle = async (n) => { for (let i = 0; i < (n || 3); i++) await new Promise((r) => setTimeout(r, 0)); };

// The stored YAML and the editor's YAML differ by one line: Download must
// save the stored one, and the defaults view must be asked about the
// editor's.
const STORED = ["apiVersion: hcc/v1alpha1", "kind: Harness", "metadata:", "  name: mine",
  "spec:", "  runtime: claude-code", "  prompt: hi", ""].join("\n");
const EDITED = STORED + "# an unsaved edit\n";
const IMPORTED = ["apiVersion: hcc/v1alpha1", "kind: Harness", "metadata:", "  name: mine",
  "spec:", "  runtime: claude-code", "  prompt: imported", ""].join("\n");
// What the server answers for the effective spec: the view must show
// these lines verbatim, muting only the ones it marks.
const EFFECTIVE = [
  { text: "apiVersion: hcc/v1alpha1", def: false },
  { text: "  target: local", def: true },
  { text: "  prompt: hi", def: false },
  { text: "", def: false },
];
let checkResult = { valid: true, name: "mine", risk: "low", reasons: [], explain: [], reach: { hosts: [] } };
const defaultsBodies = [];
const api = async (method, path, body) => {
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", images: ["claude-code"], tools: {} } }];
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harnesses/mine") return { yaml: STORED };
  if (path === "/api/harnesses") return [];
  if (path === "/api/harness/decode") return { doc: { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "mine" }, spec: { runtime: "claude-code", prompt: "hi" } } };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/runners/local/credentials") return { credentials: [] };
  if (path === "/api/mcp-servers") return { servers: [] };
  if (path === "/api/harness/encode") return { yaml: EDITED, check: checkResult };
  if (path === "/api/harness/defaults") { defaultsBodies.push(body); return { lines: EFFECTIVE }; }
  if (path === "/api/check") return checkResult;
  throw new Error("unexpected call " + method + " " + path);
};
const append = (el, kids) => {
  for (const k of kids.flat()) {
    if (k === undefined || k === null || k === false || k === "") continue;
    el.append(k.nodeType === 1 ? k : document.createTextNode(String(k)));
  }
};
const said = [];
const ui = {
  h, api,
  set: (el, ...kids) => { el.childNodes = []; append(el, kids); },
  show: (...kids) => { globalThis.__page = h("div", {}); append(globalThis.__page, kids); },
  fail: (err) => { throw err; },
  say: (m) => { said.push(m); },
  checkBlock: (c) => [h("div", { class: "card" }, String(c.risk))],
  runDialog: () => {},
};
const dirty = [];
await harnessEditor(ui, "mine", "", {
  embed: (el) => { globalThis.__embedded = el; },
  onDirty: (d) => { dirty.push(d); },
});
await settle();
const page = globalThis.__embedded;
if (!page) throw new Error("the editor did not mount");

// The YAML tab brings up the view's tools.
const yamlTab = byTag(page, "button").find((b) => b.textContent === "YAML");
if (!yamlTab) throw new Error("there is no YAML tab");
yamlTab.click();
await settle();
const tools = page.querySelector(".yaml-tools");
if (!tools || tools.hidden) throw new Error("the YAML tools are not shown");
const ta = byTag(page, "textarea").find((t) => cls(t).split(" ").includes("yaml"));
if (!ta || ta.hidden) throw new Error("the YAML view did not open");
if (ta.value !== EDITED) throw new Error("the text area does not hold the editor's YAML");

// --- the defaults switch ---
const sw = byTag(page, "input").find((i) => cls(i).split(" ").includes("switch"));
if (!sw) throw new Error("there is no defaults switch");
sw.checked = true;
sw.fire("change");
await settle();
const pre = page.querySelector(".yaml-defaults");
if (!pre) throw new Error("there is no defaults view");
if (pre.hidden) throw new Error("the defaults view is hidden");
// The legend above it answers "do I see all settings?" while the view is on.
const legend = page.querySelector(".yaml-legend");
if (!legend) throw new Error("there is no legend above the defaults view");
if (legend.hidden) throw new Error("the legend is hidden with the view on");
if (!has(legend, "Grey lines are defaults.")) throw new Error("the legend does not say what grey means: " + legend.textContent);
if (pre.tagName !== "pre") throw new Error("the defaults view is not read-only");
if (!ta.hidden) throw new Error("the text area is still shown beside the defaults view");
// The view is the server's lines, verbatim - the page does not re-implement
// the defaults - and the default-only ones wear the muted class.
const spans = pre.childNodes;
if (spans.length !== EFFECTIVE.length) throw new Error("the view shows " + spans.length + " lines, not " + EFFECTIVE.length);
for (let i = 0; i < EFFECTIVE.length; i++) {
  const want = EFFECTIVE[i].text + (i < EFFECTIVE.length - 1 ? "\n" : "");
  if (spans[i].textContent !== want) throw new Error("line " + i + " is not the server's: " + JSON.stringify(spans[i].textContent));
  const muted = cls(spans[i]).split(" ").includes("yaml-def");
  if (muted !== EFFECTIVE[i].def) throw new Error("line " + i + " is muted=" + muted + ", want " + EFFECTIVE[i].def);
}
// The view was asked about the editor's YAML, not the stored one.
if (!defaultsBodies.length || defaultsBodies[0].yaml !== EDITED) throw new Error("the defaults call did not carry the editor's YAML");
// Off again: the text area comes back exactly as it was.
sw.checked = false;
sw.fire("change");
await settle();
if (!pre.hidden) throw new Error("the defaults view stayed on");
if (!legend.hidden) throw new Error("the legend stayed up with the view off");
if (ta.hidden || ta.value !== EDITED) throw new Error("the text area did not come back");

// --- the download ---
let blob = null; let link = null;
globalThis.Blob = class { constructor(parts, opts) { blob = { text: parts.join(""), type: opts && opts.type }; } };
globalThis.URL = { createObjectURL: () => "blob:fake", revokeObjectURL: () => {} };
const origCreate = document.createElement;
document.createElement = (tag) => { const el = origCreate(tag); if (tag === "a") link = el; return el; };
const dl = byTag(page, "button").find((b) => b.textContent === "Download");
if (!dl) throw new Error("there is no Download button");
dl.click();
await settle();
if (!blob) throw new Error("the download made no blob");
if (blob.text !== STORED) throw new Error("the download is not the stored YAML: " + JSON.stringify(blob.text));
if (blob.type !== "text/yaml") throw new Error("the download is not typed as YAML");
if (!link || link.getAttribute("download") !== "mine.yaml") throw new Error("the download is not named after the agent: " + (link && link.getAttribute("download")));

// --- the import ---
const fileInput = byTag(page, "input").find((i) => i.getAttribute("type") === "file");
if (!fileInput) throw new Error("there is no file input");
const err = page.querySelector(".yaml-import-err");
const pick = async (f) => { fileInput.files = [f]; fileInput.fire("change"); await settle(); };
const note = () => byTag(page, "span").find((s) => cls(s).split(" ").includes("save-note"));

// Too big: refused before it is read, and the editor is untouched.
await pick({ size: 300 * 1024, text: async () => { throw new Error("the big file was read"); } });
if (err.hidden) throw new Error("the oversized file was not refused");
if (!has(err, "too big")) throw new Error("the refusal does not say why: " + err.textContent);
if (ta.value !== EDITED) throw new Error("the oversized file replaced the editor");

// Not a valid agent: the check's words reach the page.
checkResult = { valid: false, errors: ["spec.prompt: must not be empty"], reach: { hosts: [] } };
await pick({ size: 10, text: async () => "junk: [" });
if (err.hidden || !has(err, "not a valid agent")) throw new Error("the invalid file was not refused: " + err.textContent);
if (ta.value !== EDITED) throw new Error("the invalid file replaced the editor");

// Another agent's file: refused by name, both named.
checkResult = { valid: true, name: "other", risk: "low", reasons: [], explain: [], reach: { hosts: [] } };
await pick({ size: 10, text: async () => IMPORTED });
if (err.hidden || !has(err, "other") || !has(err, "mine")) throw new Error("the foreign file was not refused by name: " + err.textContent);
if (ta.value !== EDITED) throw new Error("the foreign file replaced the editor");

// This agent's file: the editor takes it, the save bar says so, and
// nothing is stored until Save.
checkResult = { valid: true, name: "mine", risk: "low", reasons: [], explain: [], reach: { hosts: [] } };
await pick({ size: 10, text: async () => IMPORTED });
if (!err.hidden) throw new Error("the valid import left an error up: " + err.textContent);
if (ta.value !== IMPORTED) throw new Error("the valid import did not replace the editor");
if (!note() || !has(note(), "Unsaved changes")) throw new Error("the save bar does not wear the change");
if (!dirty.includes(true)) throw new Error("the page was not told it changed");
if (!said.some((m) => m.includes("Imported"))) throw new Error("the import said nothing");
console.log("OK");
`

// TestAgentHeaderHarnessVersion checks the one line under the agent header:
// the harness the agent runs and its version. The run's own record wins -
// what it ran with, kept even after an update - and an agent without a run
// wears what its runner's image manifest reports. A runner without a
// manifest says nothing, and never "undefined".
func TestAgentHeaderHarnessVersion(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };

const CHECK = {
  valid: true, name: "my agent", target: "server:hcc-dev", risk: "medium",
  reasons: ["it can connect to 1 named host"], explain: ["It may reach 2 addresses."],
  trigger: "", reach: { hosts: [{ host: "api.example.com", ports: [443] }], private: true },
  maxCostUSD: 2.5, maxTokens: 40000,
};
const mkJob = (extra) => Object.assign({ id: "job-1", harness: "my agent", runner: "r",
  state: "succeeded", model: "opus", created: "2026-12-02T00:00:00Z",
  started: "2026-12-02T00:00:01Z", finished: "2026-12-02T00:00:20Z",
  usage: { inputTokens: 1000, outputTokens: 200, costUSD: 0.5, costKnown: true } }, extra || {});
const status = (harnesses) => ({ target: "server:hcc-dev", running: 0, queued: 0, version: "v0.1.6",
  images: ["base", "claude-code"], lastContact: "2026-12-02T00:00:30Z", harnesses: harnesses });

// render mounts the agent page against a fake API that answers the
// endpoints the page reads with the data the scenario needs.
async function render(opts, data) {
  const api = async (method, path) => {
    if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
    if (path === "/api/jobs") return { jobs: data.jobs || [] };
    if (path === "/api/runners") return data.runners || [];
    if (path === "/api/schedules") return { schedules: [], errors: {} };
    if (path === "/api/agents") return { agents: data.agents || [] };
    if (path === "/api/approvals") return { approvals: [], errors: {} };
    if (path === "/api/approvals/decisions") return { decisions: [], errors: {} };
    if (path.endsWith("/console")) return { text: "" };
    if (path.endsWith("/session")) return { events: [] };
    if (path.endsWith("/jobs/job-1")) return data.job || null;
    throw new Error("unexpected " + path);
  };
  const deps = {
    h, api, fail: (e) => { globalThis.__fail = String((e && e.message) || e); },
    badge: (t) => h("span", { class: "badge" }, t), say: () => {},
    fmtTime: (s) => String(s).slice(11, 19), fmtDuration: () => "5m", fmtBytes: (n) => n + " B",
    plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), sessionView,
    confirmRun: async () => true,
  };
  const root = document.createElement("div");
  const view = agentView(deps, Object.assign({ harness: "my agent", root }, opts));
  await view.load();
  await new Promise((r) => setTimeout(r, 30));
  return root;
}

// The run's own record wins: the job says 2.1.353 even though the runner's
// manifest now says 2.1.310.
const rootA = await render({ runner: "r", id: "job-1" }, {
  job: mkJob({ runtime: { name: "claude-code", version: "2.1.353" } }),
  runners: [{ name: "r", status: status({ "claude-code": [{ name: "claude-code", version: "2.1.310" }] }) }],
  agents: [{ name: "my agent", image: "claude-code", description: "says hello" }],
});
if (!hasText(rootA, "runs on r")) throw new Error("the meta does not say where it runs");
if (!hasText(rootA, "Claude Code 2.1.353")) {
  throw new Error("the header misses the run's harness version: " + rootA.textContent.slice(0, 400));
}
if (hasText(rootA, "2.1.310")) throw new Error("the header wears the runner's current version over the run's own");
// The session card beside it names the harness the run recorded, the way
// the runner's own facts column does.
if (!hasText(rootA, "Harness")) {
  throw new Error("the session card misses the harness row: " + rootA.textContent.slice(0, 400));
}

// An agent without a run wears what its runner's image manifest reports.
const rootB = await render({ runner: "r" }, {
  runners: [{ name: "r", status: status({ "claude-code": [{ name: "claude-code", version: "2.1.353" }] }) }],
  agents: [{ name: "my agent", image: "claude-code", description: "says hello" }],
});
if (!hasText(rootB, "runs on r")) throw new Error("the meta does not say where it runs");
if (!hasText(rootB, "Claude Code 2.1.353")) {
  throw new Error("an agent without a run misses the runner's harness: " + rootB.textContent.slice(0, 400));
}

// A runner without a manifest says nothing, and never "undefined".
const rootC = await render({ runner: "r" }, {
  runners: [{ name: "r", status: status(undefined) }],
  agents: [{ name: "my agent", image: "claude-code", description: "says hello" }],
});
if (hasText(rootC, "Claude Code")) {
  throw new Error("a runner without a manifest wears a harness: " + rootC.textContent.slice(0, 400));
}
if (hasText(rootC, "undefined")) throw new Error("the header says undefined: " + rootC.textContent.slice(0, 400));
if (hasText(rootC, "Harness")) throw new Error("a page without a run wears a harness row: " + rootC.textContent.slice(0, 400));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js", "SESSION_JS": "session.js"})
}

// TestSessionSideHarness checks the live session's facts column: a run that
// recorded the harness version it ran with says it beside the runner, and a
// run without one says nothing extra.
func TestSessionSideHarness(t *testing.T) {
	runViewTest(t, `
const { sessionView } = await import(new URL("__SESSION_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const api = async () => { throw new Error("no polling in this test"); };
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), fmtTime: (s) => String(s), remote: false };
const mk = (extra) => Object.assign({ id: "job-1", harness: "my agent", runner: "r",
  state: "running", model: "opus", created: "2026-12-20T00:00:00Z", started: "2026-12-20T00:00:01Z" }, extra || {});

const withRt = sessionView(deps, "/api/runners/r/jobs/job-1",
  mk({ runtime: { name: "claude-code", version: "2.1.353" } }), {});
if (!hasText(withRt, "Harness") || !hasText(withRt, "Claude Code 2.1.353")) {
  throw new Error("the session side misses the harness: " + withRt.textContent.slice(0, 300));
}
const plain = sessionView(deps, "/api/runners/r/jobs/job-1", mk(), {});
if (hasText(plain, "Harness") || hasText(plain, "undefined")) {
  throw new Error("a run without a runtime wears one: " + plain.textContent.slice(0, 300));
}
console.log("OK");
`, map[string]string{"SESSION_JS": "session.js", "FORMAT_JS": "format.js"})
}

// TestHarnessLabel checks the display name of a harness: the known runtime
// wears its written-out name, any other name travels as given, the version
// rides beside it only when there is one, and no name is no label - never
// "undefined" on a page.
func TestHarnessLabel(t *testing.T) {
	runViewTest(t, `
const { harnessLabel } = await import(new URL("__FORMAT_JS__"));
if (harnessLabel("claude-code", "2.1.353") !== "Claude Code 2.1.353") {
  throw new Error("claude-code is not Claude Code 2.1.353: " + harnessLabel("claude-code", "2.1.353"));
}
if (harnessLabel("x-y", "1") !== "x-y 1") {
  throw new Error("an unknown name does not travel as given: " + harnessLabel("x-y", "1"));
}
// A run on an image built before versions were recorded has no version:
// the label says so rather than leaving a bare name.
if (harnessLabel("claude-code") !== "Claude Code (version unknown)") {
  throw new Error("a harness without a version says so: " + harnessLabel("claude-code"));
}
if (harnessLabel() !== "" || harnessLabel("", "2.1.353") !== "") {
  throw new Error("no name is not an empty label: " + JSON.stringify([harnessLabel(), harnessLabel("", "2.1.353")]));
}
console.log("OK");
`, map[string]string{"FORMAT_JS": "format.js"})
}

// TestRunnerPageImagesCarryHarness checks the runner page's status card:
// each image with the harness its manifest reports, and an image without a
// manifest listed as it is - never "undefined", never a guessed version.
func TestRunnerPageImagesCarryHarness(t *testing.T) {
	runViewTest(t, `
const { runnerView } = await import(new URL("__RUNNERS_JS__"));
const walk = (el, out = []) => { out.push(el); for (const c of el.childNodes || []) walk(c, out); return out; };
const text = (el) => walk(el).map((c) => c.textContent || "").join(" ");
const now = new Date();
const ago = (min) => new Date(now.getTime() - min * 60000).toISOString();

// mount renders the runner page against a fake API whose status wears the
// given harnesses map (or none).
async function mount(harnesses) {
  const facts = { target: "server:local", running: 0, queued: 0, maxConcurrent: 2, schedules: 0,
    version: "v0.1.6", lastContact: ago(0), images: ["base", "claude-code"] };
  if (harnesses) facts.harnesses = harnesses;
  const me = { name: "local", socket: "/run/hcc/runner.sock", status: facts };
  const api = async (method, path) => {
    if (path === "/api/ssh-hosts") return { hosts: [] };
    if (path === "/api/runners/local") return me;
    if (path === "/api/runners") return [me];
    if (path === "/api/jobs") return { jobs: [] };
    if (path === "/api/runners/local/settings") return {
      settings: { maxConcurrent: 2, maxPluginVMs: 2, maxDiskMiB: 4096, retentionJobs: 100,
        retentionAge: "720h", approvalTimeout: "30m", contactTimeout: "72h",
        minScheduleInterval: "15m", pricing: {}, toolsDeny: [] },
      bounds: { maxConcurrent: 8, maxPluginVMs: 4, maxDiskMiB: 8192 } };
    throw new Error("unexpected " + path);
  };
  const root = document.createElement("div");
  const set = (el, ...kids) => {
    el.replaceChildren();
    for (const k of kids.flat()) {
      if (k === undefined || k === null || k === false) continue;
      el.append(typeof k === "string" ? document.createTextNode(k) : k);
    }
  };
  const ui = { h, api, say: () => {}, fail: (e) => { throw e; },
    show: (...kids) => set(root, ...kids), set, every: () => {},
    fmtTime: (s) => String(s), fmtWhen: (s) => String(s), ask: async () => false,
    plural: (n, w) => n + " " + w, fmtBytes: (n) => String(n), fmtDuration: (n) => String(n) };
  await runnerView(ui, "local");
  await new Promise((r) => setTimeout(r, 30));
  return root;
}

const withM = await mount({ "claude-code": [{ name: "claude-code", version: "2.1.353" }] });
const t1 = text(withM);
if (!t1.includes("base, claude-code (Claude Code 2.1.353)")) {
  throw new Error("the images card does not name the harness: " + t1.slice(0, 400));
}
const without = await mount(null);
const t2 = text(without);
if (!t2.includes("base, claude-code")) {
  throw new Error("a runner without a manifest does not list its images: " + t2.slice(0, 400));
}
if (t2.includes("undefined") || t2.includes("Claude Code")) {
  throw new Error("a runner without a manifest wears a harness: " + t2.slice(0, 400));
}
// An image built before manifests existed is reported with no version: the
// runner page lists it bare, and the versions page is where "unknown" is
// explained and updated from.
const old = await mount({ base: [{ name: "base" }], "claude-code": [{ name: "claude-code" }] });
const t3 = text(old);
if (!t3.includes("base, claude-code")) {
  throw new Error("an image with no recorded version is not listed: " + t3.slice(0, 400));
}
if (t3.includes("unknown") || t3.includes("base (")) {
  throw new Error("the runner page guesses or doubles a name: " + t3.slice(0, 400));
}
console.log("OK");
`, map[string]string{"RUNNERS_JS": "runners.js", "FORMAT_JS": "format.js"})
}

// The update log's words and the pills' comparison live in the web source;
// assert them there, so a regression is caught without a browser. The lead
// checks the rendered page in the real app on top of these.
func TestHarnessesWebSourceWords(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("web", "harnesses.js"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, want := range []string{
		`", " + p(d.getHours()) + ":" + p(d.getMinutes())`,
		`if (by === "owner") return "you";`,
		`return by || "runner API";`,
		`const newest = (regRel && regRel.version) || versionNewest(vs);`,
		// A failed update offers its retry in the row's button, and the
		// state wears the cache count.
		`u.state === "failed" ? "Retry update" : newest ? "Update to " + newest : "Update"`,
		`class: "button primary versions-update"`,
		`u.cached.replace(/^cache: /, "")`,
		// An image built before versions were recorded wears "unknown" and
		// says why, instead of an empty cell.
		`return v.version || "unknown";`,
		`"unknown (built before versions were recorded)"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("harnesses.js lacks %q", want)
		}
	}
	// The versions page has no page.reload; refreshing it re-reads the
	// runners and repaints, so the old call must not come back.
	if strings.Contains(s, ".then(() => page.reload())") {
		t.Errorf("harnesses.js refreshes the versions page through page.reload, which it does not have")
	}
}

// TestDeviceHomeWatchesAndSteers checks the paired device's Home: the blue
// box that says where the changes happen, one row per run that holds a slot
// (waiting for a person or running now) with its End, the finished runs
// below in the recent list, and the one muted line when nothing holds a
// slot. End is the run's own end call, the one the agent page makes.
func TestDeviceHomeWatchesAndSteers(t *testing.T) {
	runViewTest(t, deviceHomeBody, map[string]string{"HOME_JS": "home.js"})
}

const deviceHomeBody = `
const { deviceHomeView } = await import(new URL("__HOME_JS__"));
const settle = () => new Promise((r) => setTimeout(r, 0));
const ISO = new Date(Date.now() - 60e3).toISOString();
const END = [];
let JOBS = { jobs: [
  { id: "j1", runner: "r1", harness: "poet", state: "waiting", started: ISO },
  { id: "j2", runner: "r1", harness: "scout", state: "running", started: ISO },
  { id: "j3", runner: "r1", harness: "finished-one", state: "succeeded", started: ISO },
] };
const api = async (method, path) => {
  if (path === "/api/agents") return { agents: [] };
  if (path === "/api/jobs") return JOBS;
  if (method === "POST" && path.endsWith("/end")) { END.push(path); return {}; }
  throw new Error("unexpected " + method + " " + path);
};
const root = document.createElement("div");
const page = deviceHomeView({ h, api, say: () => {}, fail: (e) => { throw e; }, fmtWhen: (s) => String(s).slice(0, 16) }, { root });
await page.load();
await settle();
const boxes = root.querySelectorAll(".info-box");
if (boxes.length !== 1) throw new Error("the blue box is not there: " + root.textContent.slice(0, 200));
if (!boxes[0].textContent.includes("This device watches and steers agents")) throw new Error("the box's words: " + boxes[0].textContent);
const rows = root.querySelectorAll(".home-wait-row");
if (rows.length !== 2) throw new Error("the rows are " + rows.length + ": " + root.textContent.slice(0, 300));
if (!rows[0].textContent.includes("poet") || !rows[1].textContent.includes("scout")) throw new Error("the rows are not the waiting and the running run: " + root.textContent.slice(0, 300));
if (rows.some((r) => r.textContent.includes("finished-one"))) throw new Error("a finished run wears a row");
const ends = root.querySelectorAll(".home-end");
if (ends.length !== 2) throw new Error("the End buttons are " + ends.length);
ends[0].click();
await settle();
if (END.length !== 1 || !END[0].endsWith("/jobs/j1/end")) throw new Error("End did not end the first run: " + END.join(","));
JOBS = { jobs: [{ id: "j9", runner: "r1", harness: "finished-one", state: "succeeded", started: ISO }] };
await page.load();
await settle();
if (!root.textContent.includes("Nothing is running right now.")) throw new Error("the empty line is missing: " + root.textContent.slice(0, 300));
if (!root.textContent.includes("finished-one")) throw new Error("the recent list lost the finished run");
console.log("OK");
`
