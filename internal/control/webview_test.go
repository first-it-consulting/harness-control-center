package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSessionViewRendersRows runs the session view in node against a small
// DOM, because the Go tests cannot see a browser error. It is strict where
// the browser is strict: replaceChildren takes nodes, one per argument, and
// throws on anything else - which is how a whole array of rows silently
// killed the conversation. It needs node; without it the test skips and the
// browser check remains the only proof.
func TestSessionViewRendersRows(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed; the session view is only checked in the browser")
	}
	src, err := filepath.Abs("web/session.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	harness := filepath.Join(dir, "harness.mjs")
	// node's module loader takes a URL, and on Windows it reads a bare
	// "d:\..." as a protocol, so hand it the file URL it asks for.
	importURL := "file:///" + strings.TrimPrefix(filepath.ToSlash(src), "/")
	if err := os.WriteFile(harness, []byte(strings.Replace(viewHarness, "__SESSION_JS__", importURL, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, harness).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if got := string(out); strings.TrimSpace(got) != "OK" {
		t.Fatalf("the session view did not render as expected: %s", got)
	}
}

// viewHarness is a DOM small enough to hold the session view and strict
// enough to catch the mistakes that matter: nodes only, and text only.
const viewHarness = `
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
  addEventListener(k, fn) { (this.listeners[k] = this.listeners[k] || []).push(fn); }
  append(...kids) {
    for (const k of kids) {
      if (!k || !k.nodeType) throw new TypeError("append takes a Node, got " + JSON.stringify(k));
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
    this.childNodes = kids;
  }
  get isConnected() { return true; }
}
globalThis.document = {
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

// find walks the tree for the first element with a class.
function find(el, cls) {
  for (const c of el.childNodes || []) {
    if (c.className && c.className.split(" ").includes(cls)) return c;
    const deeper = c.childNodes && find(c, cls);
    if (deeper) return deeper;
  }
  return null;
}
const findByText = (el, text) =>
  (el.childNodes || []).find((c) => c.textContent === text);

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
const actions = find(root, "session-send-actions");
const endBtn = findByText(actions, "End session");
if (!endBtn) throw new Error("the End session button is missing altogether");
if (endBtn.hidden !== true) throw new Error("End session is still offered after the session ended");
if (findByText(actions, "Send").disabled !== true) throw new Error("Send is still enabled after the session ended");
if (find(root, "session-send").childNodes[0].disabled !== true) {
  throw new Error("the input is still enabled after the session ended");
}
console.log("OK");
`
