package control

import "testing"

// A deleted agent's runs are records, not a dead page. These tests keep the
// run address alive while the library no longer holds the harness: the run can
// still be watched and answered, and a runner failure is not a missing run.
const deletedAgentPrelude = `
const { agentView, normalizeTab } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {}, replace: () => {} };
const CHECK = { valid: true, name: "gone-agent", target: "local", risk: "medium", reasons: [], explain: [],
  trigger: "", reach: { hosts: [], private: false }, maxCostUSD: 1, maxTokens: 1000 };
const DOC = { apiVersion: "hcc/v1alpha1", kind: "Harness", metadata: { name: "gone-agent" },
  spec: { runtime: "claude-code", prompt: "Print the answer.", sandbox: { image: "claude-code" },
    model: { provider: "anthropic", name: "claude-opus-5-5", endpoint: "https://api.anthropic.com" } } };
const makeJob = (state, extra) => Object.assign({ id: "job-1", harness: "gone-agent", runner: "r", state,
  session: false, model: "m", created: "2026-12-02T00:00:00Z", started: "2026-12-02T00:00:01Z",
  finished: state === "succeeded" ? "2026-12-02T00:10:00Z" : null,
  results: { files: 1, bytes: 10 }, usage: { inputTokens: 20, outputTokens: 5, costUSD: 0, costKnown: true } }, extra || {});
let HARNESS = false;
let JOB_MODE = "ok";
let JOB = makeJob("succeeded");
let JOB_PATHS = [];
let REMOTE = false;
let sessionMounts = 0;
let asks = 0;
const failures = [];
const api = async (method, path, body) => {
  if (path.startsWith("/api/harnesses/")) {
    if (!HARNESS) { const e = new Error("not found"); e.status = 404; throw e; }
    return { yaml: "kind: Harness\n", check: CHECK };
  }
  if (path === "/api/jobs") return { jobs: JOB ? [JOB] : [], errors: {} };
  if (path === "/api/runners") return [];
  if (path === "/api/schedules") return { schedules: [], errors: {} };
  if (path === "/api/approvals") return { approvals: [] };
  if (path === "/api/approvals/decisions") return { decisions: [] };
  if (path === "/api/agents") return { agents: HARNESS ? [{ name: "gone-agent", description: "A deleted agent", image: "claude-code" }] : [], errors: {} };
  if (path.endsWith("/console")) return { text: "HCC-TOOLS installed: ripgrep\nHCC-RESULT-BEGIN\nstill here\nHCC-RESULT-END exit=0" };
  if (/^\/api\/runners\/[^/]+\/jobs\/[^/]+$/.test(path)) {
    JOB_PATHS.push(path);
    if (JOB_MODE === "gone") { const e = new Error("job not found"); e.status = 404; throw e; }
    if (JOB_MODE === "down") { const e = new Error("runner unavailable"); e.status = 500; throw e; }
    return JOB;
  }
  // The Settings form's reads, for the delete-while-open case.
  if (path === "/api/providers") return { providers: [] };
  if (path === "/api/policies") return { policies: [] };
  if (path === "/api/harness/limits") return { defaults: { image: "claude-code", timeout: "30m", cpus: 2, memoryMiB: 2048, diskMiB: 1024, maxTokens: 1000000, maxCostUSD: 5 }, maxCPUs: 8, maxMemoryMiB: 8192, maxDiskMiB: 4096, maxTokens: 8000000, maxCostUSD: 100, maxIterations: 50, maxSubagents: 4, approvalActions: ["git.push"] };
  if (path === "/api/harness/decode") return { doc: DOC };
  if (path === "/api/harness/encode") return { yaml: "kind: Harness\n", check: CHECK };
  if (path === "/api/credentials") return { credentials: [] };
  if (path === "/api/variables") return { variables: [] };
  if (path === "/api/sets") return { sets: [] };
  if (path === "/api/mcp-servers") return { servers: [] };
  if (path === "/api/harness-catalog") return { harnesses: [] };
  if (path === "/api/harnesses") return [];
  if (method === "PUT" && path === "/api/harnesses") return { name: "gone-agent" };
  return {};
};
const deps = { h, api, fail: (e) => failures.push(e.message), badge: (t) => h("span", { class: "badge" }, t), say: () => {},
  fmtTime: (s) => String(s), fmtWhen: (s) => String(s), fmtDuration: () => "9 m", fmtBytes: (n) => n + " B",
  plural: (n, w) => n + " " + w + (n === 1 ? "" : "s"), confirmRun: async () => true,
  sessionView: () => { sessionMounts++; return h("div", { class: "stub-session" }, "session-answer"); } };
const walk = (el, out = []) => { for (const c of el.childNodes || []) { out.push(c); walk(c, out); } return out; };
const byClass = (el, cls) => walk(el).filter((c) => (c.className || "").toString().split(" ").includes(cls));
const button = (el, text) => walk(el).find((c) => c.tagName === "button" && c.textContent === text) || null;
const say = (el) => (el.textContent || "").replace(/\s+/g, " ").trim();
const check = (ok, message) => { if (!ok) throw new Error(message); };
const tick = () => new Promise((r) => setTimeout(r, 0));
const tabLabels = (root) => byClass(root, "tab").map((t) => t.textContent);
const activeTab = (root) => byClass(root, "tab").filter((t) => t.classList.contains("active")).map((t) => t.textContent).join(",");
const mount = async (opts = {}) => {
  document.body.replaceChildren();
  const root = document.createElement("div");
  const view = agentView({ ...deps, remote: REMOTE }, { harness: "gone-agent", root, runner: "r", id: "job-1", ...opts });
  await view.load();
  return { root, view };
};
const openMenu = (root) => {
  const trigger = walk(root).find((c) => c.tagName === "button" && String(c.getAttribute("aria-label") || "").startsWith("More for "));
  check(trigger, "the run actions have no menu: " + say(root));
  trigger.click();
  const labels = walk(document.body).filter((c) => c.tagName === "button" && (c.className || "").split(" ").includes("row-menu-item")).map((c) => c.textContent);
  trigger.click();
  return labels;
};
`

func TestDeletedAgentRunKeepsConversationAndRunActions(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
const finished = await mount();
const text = say(finished.root);
check(text.includes("This agent was deleted. What it did is still here."), "the deleted-agent notice is missing: " + text);
for (const wanted of ["still here", "Artifacts", "Technical log", "This session", "Tools in the sandbox"]) {
  check(text.includes(wanted), "the run record lost " + wanted + ": " + text);
}
check(tabLabels(finished.root).join("|") === "Conversation|Runs (1)|Activity", "deleted-agent tabs are wrong: " + tabLabels(finished.root).join("|"));
check(finished.view.settled(), "a finished deleted-agent run keeps polling");
check(!button(finished.root, "Run now"), "a deleted agent still offers Run now");
const finishedMenu = walk(finished.root).find((c) => c.tagName === "button" && String(c.getAttribute("aria-label") || "").startsWith("More for "));
check(!finishedMenu, "a finished deleted-agent run still has an actions menu");

JOB = makeJob("waiting", { session: true, finished: null }); REMOTE = true;
const live = await mount();
check(!live.view.settled(), "a waiting deleted-agent run stops polling");
check(sessionMounts > 0 && say(live.root).includes("session-answer"), "a waiting session cannot be answered: " + say(live.root));
check(!button(live.root, "Run now"), "a deleted agent still offers Run now on a live run");
const liveActions = openMenu(live.root);
check(liveActions.includes("Cancel run"), "Cancel run disappeared: " + liveActions.join(","));
check(liveActions.includes("End session"), "End session disappeared: " + liveActions.join(","));
check(!liveActions.includes("Delete agent"), "a deleted agent still offers Delete agent: " + liveActions.join(","));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentRunOutcomes(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; REMOTE = false;
JOB_MODE = "gone"; JOB = makeJob("succeeded");
const gone = await mount();
check(say(gone.root).includes("This agent was deleted, and this run is no longer on the runner."),
  "a missing run does not get the combined sentence: " + say(gone.root));
check(gone.view.settled(), "a missing run keeps polling");
check(!say(gone.root).includes("runner does not answer"), "a 404 is reported as a runner failure");

JOB_MODE = "down"; JOB = null;
const down = await mount();
check(say(down.root).includes("This agent was deleted. The runner does not answer; the run may still be going."),
  "a runner error does not get the not-answering sentence: " + say(down.root));
check(!down.view.settled(), "a runner error stops the poll");
check(!say(down.root).includes("no longer on the runner"), "a runner error claims the run is gone: " + say(down.root));
check(!say(down.root).includes("No runner reachable") && !say(down.root).includes("Not run yet"),
  "a runner error falls into the never-run text: " + say(down.root));
check(!say(byClass(down.root, "agent-side")[0]).includes("not run yet"),
  "a runner error is shown as a run that never happened: " + say(down.root));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentTabsFallBackToConversation(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
for (const requested of ["settings", "maydo", "may"]) {
  const { root, view } = await mount({ tab: requested });
  check(activeTab(root) === "Conversation", requested + " did not open Conversation: " + activeTab(root));
  check(tabLabels(root).join("|") === "Conversation|Runs (1)|Activity", requested + " exposed agent-only tabs: " + tabLabels(root).join("|"));
  check(!byClass(root, "save-bar").length, requested + " mounted an unsaveable Settings form");
  view.setTab("runs");
  check(activeTab(root) === "Runs (1)", "Runs is not available for a deleted agent: " + activeTab(root));
  view.setTab("settings");
  check(activeTab(root) === "Conversation", "a deleted-agent Settings address did not fall back: " + activeTab(root));
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentDeletionNoticeAndRecreation(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
const { root, view } = await mount({ tab: "settings" });
for (let i = 0; i < 20; i++) await tick();
const input = walk(root).find((c) => c.tagName === "input" && (c.listeners.input || []).length);
check(input, "the Settings form did not mount: " + say(root));
input.value = "changed";
for (const fn of input.listeners.input || []) fn({});
await tick();
check(byClass(root, "save-btn").some((b) => b.disabled === false), "the test did not make Settings dirty");
globalThis.onShowModal = () => { asks++; };
HARNESS = false;
await view.load();
check(say(root).includes("This agent was deleted. What it did is still here."), "deletion while open gives no notice: " + say(root));
check(!byClass(root, "save-bar").length, "the unsaveable Settings form stayed after deletion");
location.hash = "#/agents";
for (const fn of (globalThis.window._l.hashchange || [])) fn({});
await tick();
check(asks === 0, "leaving after deletion asks about changes that can no longer be saved");
HARNESS = true;
await view.load();
check(button(root, "Run now"), "recreating the name did not restore the normal agent page: " + say(root));
check(tabLabels(root).length === 5, "recreating the name did not restore all tabs: " + tabLabels(root).join("|"));
check(!say(root).includes("This agent was deleted"), "the deletion notice stayed after recreation");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentMayAliasOnlyWithoutJobID(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
check(normalizeTab("may", true) === "may", "a runner named may became a tab: " + normalizeTab("may", true));
check(normalizeTab("may", false) === "maydo", "the tab alias was lost");
check(normalizeTab("maydo", true) === "maydo", "a canonical tab changed");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentMayRunnerFollowsAddress(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; JOB_MODE = "ok"; JOB = makeJob("succeeded", { id: "job-2", runner: "may" }); REMOTE = false;
const { root, view } = await mount({ runner: "r", id: "job-1" });
JOB_PATHS.length = 0;
location.hash = "#/agent/gone-agent/may/job-2";
for (const fn of (globalThis.window._l.hashchange || [])) fn({});
for (let i = 0; i < 20; i++) await tick();
check(JOB_PATHS.includes("/api/runners/may/jobs/job-2"), "the runner named may was treated as a tab: " + JOB_PATHS.join(","));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentRunnerErrorDoesNotUseAnotherJob(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; JOB_MODE = "down"; JOB = makeJob("succeeded", { id: "job-2", runner: "other" }); REMOTE = false;
const { root, view } = await mount({ runner: "r", id: "job-1" });
const text = say(root);
check(text.includes("The run cannot be read while the runner does not answer."), "the runner error did not explain the missing run: " + text);
check(!text.includes("still here"), "the runner error rendered another job's answer: " + text);
check(!say(byClass(root, "agent-side")[0]).includes("succeeded"), "the side card shows another job: " + say(byClass(root, "agent-side")[0]));
check(!view.settled(), "the runner error stopped the poll");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestAgentAddressChangeForgetsPreviousRun(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
for (const exists of [false, true]) {
  HARNESS = exists; JOB_MODE = "ok"; JOB = makeJob("succeeded", { id: "old", runner: "st" }); REMOTE = false;
  location.hash = "#/agent/gone-agent/st/old";
  const { root } = await mount({ runner: "st", id: "old" });
  check(say(root).includes("still here"), "the fixture did not load the old answer");
  JOB_PATHS.length = 0;
  JOB_MODE = "down";
  location.hash = "#/agent/gone-agent/down/new";
  for (const fn of (globalThis.window._l.hashchange || [])) fn({});
  for (let i = 0; i < 20; i++) await tick();
  const all = say(root);
  const chat = say(byClass(root, "agent-tabpanel")[0]);
  const meta = say(byClass(root, "agent-meta")[0]);
  const side = say(byClass(root, "agent-side")[0]);
  check(JOB_PATHS.includes("/api/runners/down/jobs/new"), "the new address was not read: " + JOB_PATHS.join(","));
  check(!all.includes("still here"), "the old console survived the address change: " + all);
  check(!chat.includes("Artifacts"), "the old artifacts survived the address change: " + chat);
  check(!meta.includes("runs on st") && meta.includes("runs on down"), "the header kept the old runner: " + meta);
  check(!side.includes("finished"), "the side card kept the old run: " + side);
  if (!exists) check(all.includes("This agent was deleted. The runner does not answer; the run may still be going."),
    "the new address has no cached job, so its error wording is wrong: " + all);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestDeletedAgentRunnerErrorLastReadWording(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
for (const state of ["running", "succeeded"]) {
  HARNESS = false; JOB_MODE = "ok"; JOB = makeJob(state); REMOTE = false;
  const { root, view } = await mount();
  JOB_MODE = "down";
  await view.load();
  const text = say(root);
  const expected = state === "succeeded"
    ? "This agent was deleted. The runner does not answer; this is what was last read."
    : "This agent was deleted. The runner does not answer; the run may still be going.";
  check(text.includes(expected), state + " got the wrong same-address runner-error wording: " + text);
  if (state === "succeeded") check(text.includes("still here"), "the same address discarded its last read: " + text);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestAgentStartRunForgetsPreviousRun(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("succeeded", { id: "old", runner: "st" }); REMOTE = false;
const baseApi = api;
deps.api = async (method, path, body) => {
  if (method === "POST" && path === "/api/runs") return { runner: "down", id: "new" };
  return baseApi(method, path, body);
};
location.hash = "#/agent/gone-agent/st/old";
const { root } = await mount({ runner: "st", id: "old" });
check(say(root).includes("still here"), "the fixture did not load the old answer");
JOB_MODE = "down";
JOB_PATHS.length = 0;
button(root, "Run now").click();
for (let i = 0; i < 30; i++) await tick();
check(JOB_PATHS.includes("/api/runners/down/jobs/new"), "the started run was not read: " + JOB_PATHS.join(","));
check(!say(root).includes("still here"), "the started run kept the old answer: " + say(root));
check(!say(byClass(root, "agent-meta")[0]).includes("runs on st"), "the started run kept the old runner: " + say(byClass(root, "agent-meta")[0]));
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
