package control

import "testing"

func TestActivityRunListEmbedded(t *testing.T) {
	runViewTest(t, `
const { activityList } = await import(new URL("__ACTIVITY_JS__"));
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const must = (ok, why) => { if (!ok) throw new Error(why); };
const ev = (seq, over) => ({ seq, time: "2026-12-23T03:00:0" + seq + "Z", source: "runner:mac", kind: "job-state", level: "info", runner: "mac", job: "job-0123456789abcdef", sentence: "event " + seq + ".", ...over });
let store = [ev(1)], missing = false, asked = [];
document.scrollingElement = { scrollTop: 0 };
const api = async (method, path) => {
  asked.push(path);
  const q = new URLSearchParams(path.split("?")[1]);
  return { events: store.filter((e) => e.seq > Number(q.get("after")) && (!q.get("job") || (e.job === q.get("job") && e.runner === q.get("runner")))), status: { writing: true, dropped: 0, newest: 1 }, missing };
};
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: () => { throw new Error("embedded list mounted a second page"); }, every: () => { throw new Error("embedded list started a second timer"); } };
const list = activityList(ui, { job: "job-0123456789abcdef", runner: "mac", start: "2026-12-22T00:00:00Z" });
must(list.el.className.includes("activity-embedded"), "the shared list has no embedded mode");
await list.load();
must(asked.length === 1 && asked[0].includes("job=job-0123456789abcdef") && asked[0].includes("runner=mac") && asked[0].includes("start="), "the run identity did not reach the feed: " + asked.join(","));
must(walk(list.el, (c) => c.tagName === "tr" && String(c.className).split(" ").includes("row")).length === 1, "the run event is not shown");
must(!list.el.textContent.includes("From:"), "the run view keeps the meaningless source filter");
list.setActive(false);
const before = asked.length;
await list.load();
must(asked.length === before, "an inactive embedded list kept asking");

missing = true; store = [];
const old = activityList(ui, { job: "job-0123456789abcdef", runner: "mac", start: "2026-12-22T00:00:00Z" });
await old.load();
must(old.el.textContent.includes("Its activity is no longer kept."), "a known retention gap is not explained: " + old.el.textContent);
missing = false;
const young = activityList(ui, { job: "job-0123456789abcdef", runner: "mac", start: "2026-12-24T00:00:00Z" });
await young.load();
must(young.el.textContent.includes("Nothing has been reported for this run."), "an empty young run is not distinguished: " + young.el.textContent);

store = [ev(1)]; missing = true;
const partial = activityList(ui, { job: "job-0123456789abcdef", runner: "mac", start: "2026-12-22T00:00:00Z" });
await partial.load();
const retention = walk(partial.el, (c) => String(c.className).split(" ").includes("activity-retention"))[0];
must(retention && !retention.hidden && retention.textContent === "Earlier activity of this run is no longer kept.", "a partially retained run has no muted explanation: " + partial.el.textContent);
must(walk(partial.el, (c) => c.tagName === "a" && c.textContent === "open the run").length === 0, "the run tab links to the page it is already on");
console.log("OK");
`, map[string]string{"ACTIVITY_JS": "activity.js"})
}

func TestDeletedAgentActivityTabAndRemoteSuppression(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = false; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
let activityCalls = 0;
const baseApi = api;
deps.api = async (method, path, body) => {
  if (path.startsWith("/api/activity")) activityCalls++;
  return baseApi(method, path, body);
};
const { root, view } = await mount({ tab: "activity" });
check(tabLabels(root).join("|") === "Conversation|Runs (1)|Activity", "the deleted run does not have exactly its owner tabs: " + tabLabels(root).join("|"));
check(activeTab(root) === "Activity", "the Activity deep link did not open: " + activeTab(root));
check(activityCalls > 0, "the open Activity tab did not read the feed");
check(say(root).includes("Nothing has been reported for this run."), "the empty run list has no run-specific wording: " + say(root));
view.setTab("conversation");
check(activeTab(root) === "Conversation", "leaving Activity did not restore Conversation");
view.setTab("activity");
check(activeTab(root) === "Activity", "Activity cannot be reopened");

REMOTE = true;
const remote = await mount({ tab: "activity" });
check(!tabLabels(remote.root).includes("Activity"), "a paired device sees the Activity tab");
check(activeTab(remote.root) === "Conversation", "a paired device deep link opened Activity: " + activeTab(remote.root));
check(!say(remote.root).includes("Nothing has been reported for this run."), "a paired device mounted the activity list");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestActivityTabUsesTheAgentPollAndStopsWhenQuiet(t *testing.T) {
	runViewTest(t, deletedAgentPrelude+`
HARNESS = true; JOB_MODE = "ok"; JOB = makeJob("succeeded"); REMOTE = false;
let activityCalls = 0;
const activityEvent = { seq: 1, time: "2026-12-02T00:05:00Z", source: "runner:r", kind: "job-state", level: "info", runner: "r", job: "job-1", sentence: "run event." };
const baseApi = api;
deps.api = async (method, path, body) => {
  if (path.startsWith("/api/activity")) {
    activityCalls++;
    const q = new URLSearchParams(path.split("?")[1]);
    const after = Number(q.get("after") || 0);
    return { events: activityEvent.seq > after ? [activityEvent] : [], status: { writing: true, dropped: 0, newest: 1 }, missing: false };
  }
  return baseApi(method, path, body);
};
const { root, view } = await mount({ tab: "activity" });
check(activityCalls === 1, "the first Activity read did not happen exactly once: " + activityCalls);
check(!view.settled(), "an ended run stopped before its Activity list had a read with events");
await view.load();
check(activityCalls === 2, "the open tab did not use the next agent-page read: " + activityCalls);
check(view.settled(), "an ended run kept polling after an empty Activity read");
check(say(root).includes("This run has ended."), "the ended run still says it is following: " + say(root));
view.setTab("conversation");
const before = activityCalls;
await view.load();
check(activityCalls === before, "a closed Activity tab kept asking");
view.setTab("activity");
for (let i = 0; i < 10; i++) await tick();
check(activityCalls > before, "reopening Activity did not wake the stopped page");
const stoppedAt = activityCalls;
view.stop();
await view.load();
check(activityCalls === stoppedAt, "leaving the page did not stop Activity reads");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestActivityTabAddressHelper(t *testing.T) {
	runViewTest(t, `
const { tabForAddress } = await import(new URL("__AGENT_JS__"));
const must = (ok, why) => { if (!ok) throw new Error(why); };
must(tabForAddress("activity", false) === "activity", "the Activity tab address is not recognized");
must(tabForAddress("activity", true) === "", "a runner named activity with a job id became a tab");
must(tabForAddress("may", false) === "maydo", "the old permission alias was lost");
must(tabForAddress("may", true) === "", "a runner named may with a job id became a tab");
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}

func TestActivityExport(t *testing.T) {
	runViewTest(t, `
const { activityView } = await import(new URL("__ACTIVITY_JS__"));
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const must = (ok, why) => { if (!ok) throw new Error(why); };
const ev = (seq, over) => ({ seq, time: "2026-12-23T03:00:00Z", source: "control", kind: "request", level: "info", sentence: "event " + seq + ".", fields: [{ name: "who", value: "owner" }, { name: "ms", value: String(seq) }], ...over });
let store = Array.from({ length: 30 }, (_, i) => ev(i + 1));
store[0].level = "error";
store.push(ev(31, { sentence: "same.", level: "error", fields: [{ name: "who", value: "owner" }, { name: "ms", value: "1" }] }));
store.push(ev(32, { sentence: "same.", level: "error", fields: [{ name: "who", value: "owner" }, { name: "ms", value: "2" }] }));
store.push(ev(33, { poll: true, sentence: "a poll." }));
let asked = [], tick, page;
document.scrollingElement = { scrollTop: 0 };
const api = async (method, path) => {
  asked.push(path);
  const q = new URLSearchParams(path.split("?")[1]);
  const all = store.filter((e) => q.get("poll") === "1" || !e.poll);
  return { events: all.filter((e) => e.seq > Number(q.get("after"))).sort((a, b) => b.seq - a.seq), status: { writing: true, dropped: 0, newest: Math.max(...store.map((e) => e.seq)) } };
};
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: (...k) => { page = k.flat()[0]; }, every: (ms, fn) => { tick = fn; } };
await activityView(ui);
const buttons = () => walk(page, (c) => c.tagName === "button");
const rows = () => walk(page, (c) => c.tagName === "tr" && String(c.className).split(" ").includes("row"));
const exportButton = () => buttons().find((b) => b.textContent.startsWith("Export"));
must(exportButton(), "the full Activity page has no Export button");
must(exportButton().textContent === "Export 32 events", "the count is not the held events: " + exportButton().textContent);
must(!exportButton().disabled, "Export is disabled with events");
must(rows().length === 25, "the test did not exercise an unpaginated export: " + rows().length);

// Waiting events are not released into the list, and therefore are not exported.
const pause = buttons().find((b) => b.textContent === "Pause");
pause.click();
store.push(ev(34, { sentence: "waiting." }));
await tick();
must(exportButton().textContent === "Export 32 events", "an unreleased event changed the export count");
buttons().find((b) => b.textContent.includes("1 new event")).click();
must(exportButton().textContent === "Export 33 events", "a released event did not reach the export count");

// Routine checks are another list; leaving them off removes their events again.
const box = walk(page, (c) => c.tagName === "input" && c.getAttribute("type") === "checkbox")[0];
box.checked = true; for (const f of box.listeners.change) f({});
await new Promise((r) => setTimeout(r, 10));
must(exportButton().textContent === "Export 34 events", "Show reads too did not include poll events: " + exportButton().textContent);
must(asked[asked.length - 1].includes("poll=1"), "the poll events were not requested");
box.checked = false; for (const f of box.listeners.change) f({});
await new Promise((r) => setTimeout(r, 10));
must(exportButton().textContent === "Export 33 events", "turning Show reads too off left poll events in the export");

// The filter and search narrow the export, not just the visible page.
const level = walk(page, (c) => c.tagName === "button" && c.getAttribute("aria-label") === "Level:")[0];
level.click();
walk(page, (c) => c.tagName === "button" && c.textContent === "errors")[0].click();
must(exportButton().textContent === "Export 3 events", "the Level filter did not narrow the export: " + exportButton().textContent);
const search = walk(page, (c) => c.tagName === "input" && c.className === "table-search")[0];
search.value = "same"; search.fire("input");
must(exportButton().textContent === "Export 2 events", "search did not narrow the folded export: " + exportButton().textContent);
search.value = "no such event"; search.fire("input");
must(exportButton().textContent === "Export 0 events" && exportButton().disabled, "Export is not disabled at zero");
search.value = "same"; search.fire("input");

let blob = null, link = null, revoked = [];
globalThis.Blob = class { constructor(parts, opts) { blob = { text: parts.join(""), type: opts && opts.type }; } };
globalThis.URL = { createObjectURL: () => "blob:activity", revokeObjectURL: (u) => revoked.push(u) };
const origCreate = document.createElement;
document.createElement = (tag) => { const el = origCreate(tag); if (tag === "a") link = el; return el; };
const before = asked.length;
exportButton().click();
await new Promise((r) => setTimeout(r, 10));
must(blob, "Export made no download");
const lines = blob.text.trim().split("\n").map((line) => JSON.parse(line));
must(lines.length === 2 && lines[0].seq === 31 && lines[1].seq === 32, "the JSONL is not the original events in ascending order: " + blob.text);
must(!("times" in lines[0]) && !("since" in lines[0]), "display-only fields leaked into JSONL");
must(lines[0].fields[1].value === "1" && lines[1].fields[1].value === "2", "folded events were not preserved exactly");
must(link && /^hcc-activity-\d{4}-\d{2}-\d{2}\.jsonl$/.test(link.getAttribute("download")), "the download has no dated JSONL name: " + (link && link.getAttribute("download")));
must(link.getAttribute("href") === "blob:activity" && link.parent === null, "the temporary download link was not used and removed");
must(revoked.includes("blob:activity"), "the object URL was not revoked");
must(asked.length === before, "Export fetched a broader feed instead of using the held list");
console.log("OK");
`, map[string]string{"ACTIVITY_JS": "activity.js"})
}
