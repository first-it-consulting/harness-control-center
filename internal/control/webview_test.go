package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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

// TestShellSidebar checks the shell: the four places, the agents area, the
// kill switch in the sidebar and - because a control hidden behind a menu
// is not an emergency control - another one outside the menu on a narrow
// screen.
func TestShellSidebar(t *testing.T) {
	runViewTest(t, shellBody, map[string]string{"SHELL_JS": "shell.js"})
}

// TestSessionViewRendersRows checks the conversation view.
func TestSessionViewRendersRows(t *testing.T) {
	runViewTest(t, sessionBody, map[string]string{"SESSION_JS": "session.js"})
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
    this.scrollTop = 0;
    this.clientHeight = 100;
    this.scrollHeight = 100;
  }
  get textContent() {
    if (this.childNodes.length === 0) return this._text;
    return this.childNodes.map((c) => c.textContent).join("");
  }
  set textContent(v) {
    this.childNodes = [];
    this._text = String(v);
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return k in this.attrs ? this.attrs[k] : null; }
  addEventListener(k, fn) { (this.listeners[k] = this.listeners[k] || []).push(fn); }
  click() { for (const fn of this.listeners.click || []) fn({ preventDefault() {} }); }
  focus() { document.activeElement = this; }
  append(...kids) {
    for (const k of kids) {
      if (!k || !k.nodeType) throw new TypeError("append takes a Node, got " + JSON.stringify(k));
      k.parent = this;
      this.childNodes.push(k);
    }
  }
  replaceChildren(...kids) {
    for (const k of kids) {
      if (!k || !k.nodeType) {
        throw new TypeError("replaceChildren takes Node or DOMString, got " +
          (Array.isArray(k) ? "an Array" : JSON.stringify(k)));
      }
    }
    for (const k of kids) k.parent = this;
    this.childNodes = kids;
  }
  get isConnected() { return true; }
}
globalThis.document = {
  activeElement: null,
  createElement: (tag) => new El(tag),
  createTextNode: (t) => ({ nodeType: 3, textContent: String(t) }),
};
const timers = [];
globalThis.setInterval = (fn) => { timers.push(fn); return timers.length; };
globalThis.clearInterval = () => {};
globalThis.confirm = () => true;

// h mirrors the page's own helper: elements, attributes and text only.
function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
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

const shellBody = `
const { mountShell } = await import(new URL("__SHELL_JS__"));

let killed = 0;
// Twenty runs of ten agents: the count next to "All agents" is agents, not
// runs, and the list stays at eight rows.
const jobs = [];
for (let i = 0; i < 20; i++) {
  jobs.push({ harness: "agent " + (i % 10), runner: "hcc-dev", id: "job-" + i, state: "succeeded",
    started: "2026-12-02T00:00:" + String(i).padStart(2, "0") + "Z",
    finished: "2026-12-02T00:00:" + String(i).padStart(2, "0") + "Z" });
}
const api = async (method, path) => {
  if (path !== "/api/jobs") throw new Error("unexpected call " + method + " " + path);
  return { jobs };
};
const deps = { h, api, fmtTime: (s) => s, onKill: () => { killed++; } };

const mount = document.createElement("body");
const shell = mountShell(deps, mount);

const sidebar = find(mount, ".sidebar");
if (!sidebar) throw new Error("there is no sidebar");
for (const label of ["New agent", "Search", "Schedules", "Settings"]) {
  if (!hasText(sidebar, label)) throw new Error("the sidebar has no " + label);
}
if (!find(sidebar, "#stop-all")) throw new Error("the kill switch is not in the sidebar");

// Narrow screens: the sidebar folds behind a menu button, but the kill
// switch must still be reachable without opening it.
const bar = find(mount, ".bar");
if (!bar) throw new Error("there is no header for narrow screens");
const menu = find(bar, ".nav-menu");
if (!menu) throw new Error("the header has no menu button");
if (menu.getAttribute("aria-expanded") !== "false") throw new Error("the menu starts open");
if (!find(bar, "#stop-all-compact")) throw new Error("the kill switch is hidden behind the menu");
menu.click();
if (menu.getAttribute("aria-expanded") !== "true") throw new Error("the menu button does not open");
if (!(sidebar.className || "").includes("open")) throw new Error("opening the menu did not show the sidebar");
// A menu that covers the screen has to bring the keyboard with it: focus
// belongs inside the drawer while it is open, and back on the button when
// it closes - a hidden drawer must never hold the keyboard.
const inside = (el) => { for (let n = el; n; n = n.parent) if (n === sidebar) return true; return false; };
if (!inside(document.activeElement)) throw new Error("opening the menu left the keyboard outside it");
menu.click();
if (menu.getAttribute("aria-expanded") !== "false") throw new Error("the menu button does not close");
if (document.activeElement !== menu) throw new Error("closing the menu left the keyboard in a hidden drawer");

// Both kill switches reach the same action.
find(bar, "#stop-all-compact").click();
find(sidebar, "#stop-all").click();
if (killed !== 2) throw new Error("the kill switches did not reach the kill action: " + killed);

// Pages render into the shell's main area, and the approvals banner and the
// notice stay above it.
if (!shell.view || shell.view.getAttribute("id") !== "view") throw new Error("pages have nowhere to render");
const bodyCol = find(mount, ".body");
if (bodyCol.childNodes.indexOf(shell.view) < bodyCol.childNodes.indexOf(find(mount, "#approvals"))) {
  throw new Error("the approvals banner is not above the page");
}

// The agents area: the newest run of each agent, at most eight, and the
// total count.
await shell.refreshAgents();
const agents = find(sidebar, ".nav-agents");
const rows = agents.childNodes.filter((c) => (c.className || "").includes("nav-agent"));
if (rows.length !== 8) throw new Error("the sidebar shows " + rows.length + " recent agents, want 8");
if (!rows[0].textContent.includes("agent ")) throw new Error("an agent row has no name");
if (rows[0].tagName !== "a") throw new Error("an agent row is not a link");
if (find(sidebar, ".nav-count").textContent !== "10") {
  throw new Error("All agents counts " + find(sidebar, ".nav-count").textContent + ", want 10 agents not 20 runs");
}

// A name is text, never markup.
const nasty = { harness: "<img src=x onerror=alert(1)>", runner: "r", id: "j", state: "running" };
const mount2 = document.createElement("body");
const shell2 = mountShell({ ...deps, api: async () => ({ jobs: [nasty] }) }, mount2);
await shell2.refreshAgents();
const name = find(mount2, ".nav-name");
if (!name || name.tagName !== "span") throw new Error("an agent name is not plain text");
if (find(mount2, ".nav-name").childNodes.some((c) => c.tagName === "img")) {
  throw new Error("an agent name became an element");
}

// An unreachable runner is a sentence, not an error wall.
const mount3 = document.createElement("body");
const shell3 = mountShell({ ...deps, api: async () => { throw new Error("unreachable"); } }, mount3);
await shell3.refreshAgents();
if (!hasText(find(mount3, ".nav-agents"), "No runner is reachable")) {
  throw new Error("an unreachable runner is not explained");
}
// A count from before an outage must not stay on screen as if it were now.
let reachable = true;
const mount4 = document.createElement("body");
const shell4 = mountShell({ ...deps, api: async () => {
  if (!reachable) throw new Error("unreachable");
  return { jobs };
} }, mount4);
await shell4.refreshAgents();
if (find(mount4, ".nav-count").textContent !== "10") throw new Error("setup: the count should be 10");
reachable = false;
await shell4.refreshAgents();
if (find(mount4, ".nav-count").textContent !== "") {
  throw new Error("a count from before the outage is still shown: " + find(mount4, ".nav-count").textContent);
}

// The lit item follows the route: a job page belongs to Search.
shell.setActiveNav("job"); // a run's page belongs to Search
const items = find(sidebar, ".nav").childNodes;
const lit = items.filter((c) => (c.className || "").includes("active"));
if (lit.length !== 1 || lit[0].textContent !== "Search") {
  throw new Error("the lit item on a job page is " + lit.map((c) => c.textContent).join("/"));
}
shell.setActiveNav("runner"); // runners live under Settings now
const lit2 = find(sidebar, ".nav").childNodes.filter((c) => (c.className || "").includes("active"));
if (lit2.length !== 1 || lit2[0].textContent !== "Settings") {
  throw new Error("a runner page lit " + lit2.map((c) => c.textContent).join("/"));
}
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
if (!rows[2].textContent.includes("you")) throw new Error("a message is not labelled: " + rows[2].textContent);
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
