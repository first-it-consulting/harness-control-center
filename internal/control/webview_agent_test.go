package control

import "testing"

// TestTechnicalLogStaysOpenAcrossRefresh pins the record view's Technical log:
// a person who opens the sandbox console to read it must not have it snap shut
// a few seconds later. A finished one-shot run has no live session, so its
// whole record is repainted on every poll; the log box is the one element whose
// open state has to survive that repaint.
func TestTechnicalLogStaysOpenAcrossRefresh(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const JOB = { runner: "local", id: "job-1", harness: "my agent", state: "succeeded", session: false, model: "m" };
const ev = (o) => JSON.stringify(o);
const CONSOLE = [
  ev({ type: "assistant", message: { role: "assistant", content: [{ type: "text", text: "All done." }] } }),
  ev({ type: "result", subtype: "success", result: "All done.", session_id: "s1" }),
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
const box = root.querySelector(".agent-log");
if (!box) throw new Error("the record view shows no Technical log");
if (box.open) throw new Error("the Technical log should start closed");
box.open = true;                 // a person opens the console to read it
await view.load();               // the page repaints (a poll, or a wake)
const box2 = root.querySelector(".agent-log");
if (!box2) throw new Error("the Technical log vanished on refresh");
if (!box2.open) throw new Error("the Technical log closed itself on refresh");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestAgentPageShowsFlakyModelServer pins that a run whose model server is
// answering 503 says so on the agent page - while it runs (the agent keeps
// trying) and on the finished run (frozen) - instead of looking silently stuck.
func TestAgentPageShowsFlakyModelServer(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const HE = [{ host: "api.model", code: 503, count: 9, since: "2026-12-22T19:07:00Z", model: true }];
const mk = (state) => ({ runner: "local", id: "job-1", harness: "my agent", state, session: false, model: "m", hostErrors: HE });
const apiFor = (JOB) => async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals" || path === "/api/approvals/decisions" || path === "/api/agents") return [];
  if (path.endsWith("/console")) return { text: "" };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) return JOB;
  return {};
};
const deps = { h, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };

async function card(state) {
  deps.api = apiFor(mk(state));
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", root });
  await view.load();
  return root.querySelector(".agent-hosterr");
}

const live = await card("running");
if (!live) throw new Error("a flaky model server is not shown while the run works");
if (!live.textContent.includes("model server") || !live.textContent.includes("503") ||
  !live.textContent.includes("9 times") || !live.textContent.includes("keeps trying")) {
  throw new Error("the running line is wrong: " + live.textContent);
}

const done = await card("succeeded");
if (!done) throw new Error("the finished run does not still show the streak it ended on");
if (!done.textContent.includes("until the run ended")) {
  throw new Error("a finished run must not say keeps trying: " + done.textContent);
}

// Nothing in trouble shows nothing.
deps.api = apiFor({ runner: "local", id: "job-1", harness: "my agent", state: "running", session: false, model: "m" });
const clean = document.createElement("div");
await agentView(deps, { harness: "my agent", root: clean }).load();
if (clean.querySelector(".agent-hosterr")) throw new Error("a healthy run wears a host-error line");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestTurnLimitRunDoesNotAnswerWithItsError pins that a run stopped at the turn
// limit does not show Claude Code's "Error: Reached max turns (2)" as its
// answer; it says the run was stopped before it answered. A run that stopped
// some other way still shows whatever it printed.
func TestTurnLimitRunDoesNotAnswerWithItsError(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const byClass = (r, c) => { const o = []; (function w(n){ if (String(n.className||"").split(" ").includes(c)) o.push(n); for (const x of n.childNodes||[]) w(x); })(r); return o; };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
let CONSOLE = "HCC-RESULT-BEGIN\nError: Reached max turns (2)\nHCC-RESULT-END\n";
const mkJob = (limit) => ({ runner: "local", id: "job-1", harness: "my agent", state: "over_budget",
  session: false, model: "m", limit, error: "stopped after 2 agent turns", prompt: "do a thing" });
const apiFor = (JOB) => async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false } }];
  if (path === "/api/schedules" || path === "/api/approvals" || path === "/api/approvals/decisions" || path === "/api/agents") return [];
  if (path.endsWith("/console")) return { text: CONSOLE };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) return JOB;
  return {};
};
const deps = { h, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };

async function convText(job) {
  deps.api = apiFor(job);
  const root = document.createElement("div");
  const view = agentView(deps, { harness: "my agent", root, tab: "conversation" });
  await view.load();
  const panel = byClass(root, "agent-tabpanel")[0];
  return panel ? panel.textContent : "";
}

// A turn-limit stop: the sentence, not the raw Error, is the answer.
const stopped = await convText(mkJob("turns"));
if (!stopped.includes("stopped before it gave an answer") || stopped.slice(0, stopped.indexOf("Technical log")).includes("Reached max turns")) {
  throw new Error("a turn-limit run does not say it was stopped before answering: " + stopped);
}

// A run that stopped for another reason still shows what it printed.
CONSOLE = "HCC-RESULT-BEGIN\nHalf a poem.\nHCC-RESULT-END\n";
const other = await convText(mkJob("budget"));
if (other.includes("stopped before it gave an answer") || !other.slice(0, other.indexOf("Technical log")).includes("Half a poem.")) {
  throw new Error("a stopped run does not show what it had printed: " + other);
}

// Stopped by a person before a word: that is said, not "printed nothing",
// and "Why it ended: stopped" would only repeat the pill.
CONSOLE = "HCC-RESULT-BEGIN\nHCC-RESULT-END\n";
const byHand = await convText({ ...mkJob(""), state: "cancelled", error: "stopped" });
if (!byHand.includes("stopped before it gave an answer") || byHand.includes("Why it ended")) throw new Error("a run stopped by hand: " + byHand);
// The reason stands above the tabs, so the whole page is read for it.
deps.api = apiFor({ ...mkJob(""), state: "cancelled", error: "Stop all stopped every job on this runner" });
const page = document.createElement("div");
await agentView(deps, { harness: "my agent", root: page, tab: "conversation" }).load();
const byAll = page.textContent;
if (!byAll.includes("Why it ended: Stop all")) throw new Error("a run Stop all took down does not say so: " + byAll);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRunNowAsksBeforeReading pins the Run-now guard hook: makeAgentRunner
// calls beforeRun before it reads the stored agent, and starts nothing when the
// guard declines (so an unsaved-Settings prompt can persist or cancel before
// what runs is decided).
func TestRunNowAsksBeforeReading(t *testing.T) {
	runViewTest(t, `
const { makeAgentRunner } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [],
  trigger: "", reach: { hosts: [] }, maxCostUSD: 1, maxTokens: 10 };
let proceed = false; let asked = 0; const calls = [];
const api = async (method, path) => {
  calls.push(method + " " + path);
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [] };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false } }];
  if (path === "/api/approvals") return { approvals: [] };
  return {};
};
const mk = () => makeAgentRunner({
  api, say: () => {}, fail: (e) => { throw e; }, harness: "a", remote: false,
  confirmRun: async () => true, getKnown: () => null, onStarted: () => {},
  fmtWhen: (s) => String(s), refreshSidebar: () => {},
  beforeRun: async () => { asked += 1; return proceed; },
}).runNow;

// Declined: the guard is asked, and the stored agent is never read.
proceed = false; calls.length = 0;
await mk()();
if (asked !== 1) throw new Error("beforeRun was not consulted");
if (calls.some((c) => c.startsWith("GET /api/harnesses/"))) throw new Error("Run now read the agent after the guard declined");

// Accepted: it reads on and starts.
proceed = true; calls.length = 0;
await mk()();
if (!calls.some((c) => c.startsWith("GET /api/harnesses/"))) throw new Error("Run now did not read after the guard accepted");
if (!calls.some((c) => c.startsWith("POST /api/runs"))) throw new Error("Run now did not start after the guard accepted");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRecordViewHeadsItsFilesArtifacts pins the wording: what a run hands back
// is its Artifacts, not "Results" - the same word the rest of the app and the
// docs use for the files an agent produced.
func TestRecordViewHeadsItsFilesArtifacts(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "my agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const JOB = { runner: "local", id: "job-1", harness: "my agent", state: "succeeded", session: false, model: "m",
  results: { files: 2, bytes: 100 } };
const api = async (method, path) => {
  if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
  if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false, maxConcurrent: 2, running: 0 } }];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: [] };
  if (path.endsWith("/console")) return { text: "" };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) return JOB;
  return {};
};
const deps = { h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {},
  fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n + "B",
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };
const root = document.createElement("div");
const view = agentView(deps, { harness: "my agent", root });
await view.load();
const heads = [];
(function w(n) { for (const c of n.childNodes || []) { if (c.tagName === "h2") heads.push((c.textContent || "").trim()); if (c.childNodes) w(c); } })(root);
if (!heads.includes("Artifacts")) throw new Error("the files section is not headed Artifacts: " + JSON.stringify(heads));
if (heads.includes("Results")) throw new Error("a section is still headed Results: " + JSON.stringify(heads));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

// TestRunNowChoosesBetweenTwoRunners pins the Run now chooser: when two runners
// fit, the page asks which one and starts the run on the one picked - it no
// longer says "start it from its page" and starts nothing on the page you are
// already on. Escape (no button pressed) starts nothing.
func TestRunNowChoosesBetweenTwoRunners(t *testing.T) {
	runViewTest(t, `
const { makeAgentRunner } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [], trigger: "", reach: { hosts: [] } };
const RUNNERS = [{ name: "nm", status: { target: "local", killed: false } }, { name: "p2", status: { target: "local", killed: false } }];
let started = null;
const api = async (method, path, body) => {
  if (method === "GET" && path === "/api/runners") return RUNNERS;
  if (method === "GET" && path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
  if (method === "GET" && path === "/api/jobs") return { jobs: [] };
  if (method === "POST" && path === "/api/runs") { started = body; return { runner: body.runner, id: "job-1" }; }
  return {};
};
// The chooser opens as a dialog; press the second runner's button, the way a
// hand would after reading which runners fit.
globalThis.onShowModal = (dlg) => {
  const btn = (function w(n){ for (const c of n.childNodes||[]){ if (c.tagName==="button" && (c.textContent||"")==="p2") return c; if (c.childNodes){ const r=w(c); if (r) return r; } } return null; })(dlg);
  if (!btn) throw new Error("the chooser offered no p2 button");
  btn.click();
};
const { runNow } = makeAgentRunner({
  api, say: () => {}, fail: (e) => { throw e; }, harness: "a", remote: false,
  confirmRun: async () => true, getKnown: () => null, onStarted: () => {}, fmtWhen: (s) => String(s), refreshSidebar: () => {},
});
await runNow();
if (!started) throw new Error("Run now started nothing when two runners fit");
if (started.runner !== "p2") throw new Error("the run went on the wrong runner: " + JSON.stringify(started.runner));

// A phone has no Escape, so the chooser carries a Cancel that starts nothing.
started = null;
globalThis.onShowModal = (dlg) => {
  const btn = (function w(n){ for (const c of n.childNodes||[]){ if (c.tagName==="button" && (c.textContent||"")==="Cancel") return c; if (c.childNodes){ const r=w(c); if (r) return r; } } return null; })(dlg);
  if (!btn) throw new Error("the chooser offered no Cancel button");
  btn.click();
};
await runNow();
if (started) throw new Error("Cancel started a run anyway");

// Three or more runners: the note says "each of these", not "both".
const three = [{ name: "a1", status: { target: "local", killed: false } }, { name: "b2", status: { target: "local", killed: false } }, { name: "c3", status: { target: "local", killed: false } }];
let note = "";
globalThis.onShowModal = (dlg) => { note = dlg.textContent || ""; dlg.fire("cancel"); };
const { runNow: run3 } = makeAgentRunner({
  api: async (m, p) => (p === "/api/runners" ? three : (m === "GET" && p.startsWith("/api/harnesses/")) ? { yaml: "y", check: CHECK } : (p === "/api/jobs" ? { jobs: [] } : {})),
  say: () => {}, fail: (e) => { throw e; }, harness: "a", remote: false,
  confirmRun: async () => true, getKnown: () => null, onStarted: () => {}, fmtWhen: (s) => String(s), refreshSidebar: () => {},
});
await run3();
if (!note.includes("Each of these")) throw new Error("three runners did not get the each-of-these note: " + note);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
