package control

import "testing"

// The Activity page follows new events and holds still while somebody reads:
// paused, with a row open, or scrolled down; what waits is counted and shown on
// a click. It says what is wrong with the log file, and starts over with it.
func TestActivityPage(t *testing.T) {
	runViewTest(t, `
const { activityView, foldEvents, mergeEvents, writerNote } = await import(new URL("__ACTIVITY_JS__"));
const walk = (el, f, out = []) => { for (const c of el.childNodes || []) { if (f(c)) out.push(c); walk(c, f, out); } return out; };
const append = (el, kids) => { for (const k of kids.flat()) { if (k === undefined || k === null || k === false || k === "") continue; el.append(k.nodeType === 1 ? k : document.createTextNode(String(k))); } };
const must = (ok, why) => { if (!ok) throw new Error(why); };
const ev = (seq, over) => ({ seq, time: "2026-12-23T03:00:0" + (seq % 10) + "Z", source: "control", kind: "request", level: "info", sentence: "event " + seq + ".", fields: [{ name: "who", value: "owner" }, { name: "ms", value: "7" }], ...over });
let store = [ev(1), ev(2, { source: "runner:mac", kind: "runner-call", runner: "mac", job: "job-0000000000000001", level: "error", sentence: "CC → runner mac failed <b>x</b>." })];
let status = { writing: true, dropped: 0 }, down = "", asked = [], tick, page;
document.scrollingElement = { scrollTop: 0 };
const api = async (method, path) => {
  asked.push(path);
  if (down) throw new Error(down);
  const q = new URLSearchParams(path.split("?")[1]);
  const all = store.filter((e) => q.get("poll") === "1" || !e.poll);
  return { events: all.filter((e) => e.seq > Number(q.get("after"))), status: { ...status, newest: Math.max(0, ...store.map((e) => e.seq)) } };
};
const ui = { h, api, set: (el, ...k) => { el.replaceChildren(); append(el, k); }, show: (...k) => { page = k.flat()[0]; }, every: (ms, fn) => { tick = fn; } };
await activityView(ui);
const rows = () => walk(page, (c) => c.tagName === "tr" && String(c.className).split(" ").includes("row"));
const button = (words) => walk(page, (c) => c.tagName === "button" && c.textContent.includes(words))[0];

must(rows().length === 2 && rows()[0].textContent.includes("failed"), "newest first: " + page.textContent);
must(rows()[0].textContent.includes("<b>x</b>"), "the sentence is not shown as text");
must(rows()[0].textContent.includes("error"), "the level is not said in a word");
must(walk(rows()[0], (c) => c.tagName === "a")[0].getAttribute("href") === "#/job/mac/job-0000000000000001", "the run is not linked");

// It follows.
store.push(ev(3)); await tick();
must(rows()[0].textContent.includes("event 3"), "a new event does not show");
const same = rows()[0]; await tick();
must(rows()[0] === same, "nothing new, and the rows were made anew: a selection in them is lost");

// A row that is open: its fields stand under it and nothing moves.
rows()[0].click();
must(page.textContent.includes("7 ms") && page.textContent.includes("you") && !page.textContent.includes("owner"), "the fields are not shown: " + page.textContent);
store.push(ev(4)); await tick();
must(rows()[0].textContent.includes("event 3") && button("1 new event"), "the list moved under an open row");
button("1 new event").click();
must(rows()[0].textContent.includes("event 4") && !page.textContent.includes("7 ms"), "show does not show");

// The same thing again and again is one row with its count; another thing in
// between ends it, and somebody else doing the same is another row.
{
  const knock = (seq, over) => ev(seq, { sentence: "Refused.", fields: [{ name: "who", value: "x" }, { name: "ms", value: String(seq) }], ...over });
  const got = foldEvents([knock(9), knock(8), ev(7), knock(6), knock(5, { fields: [{ name: "who", value: "y" }] })]);
  must(got.map((e) => e.seq + "x" + e.times).join() === "9x2,7x1,6x1,5x1" && got[0].since === knock(8).time, "folded wrongly: " + JSON.stringify(got));
}

// An agent that is there is linked, a deleted one is not.
store.push(ev(4.1, { agent: "demo", sentence: "Saved an agent: demo." }), ev(4.2, { agent: "demo", sentence: "Deleted an agent: demo.", fields: [{ name: "method", value: "DELETE" }, { name: "route", value: "/api/harnesses/{name}" }] })); await tick();
must(walk(rows()[0], (c) => c.tagName === "a").length === 0 && walk(rows()[1], (c) => c.tagName === "a").length === 1, "the links of agents are wrong: " + rows()[0].textContent);
store = store.filter((e) => Number.isInteger(e.seq)); store.push(ev(4.5)); await tick();

// What a runner reports is by the agent that did it.
store.push(ev(4.6, { source: "runner:mac", kind: "egress", runner: "mac", agent: "scout", job: "job-0000000000000002", sentence: "scout on mac was refused evil.example.org:443.", fields: undefined })); await tick();
must(rows()[0].textContent.endsWith("scout") && walk(rows()[0], (c) => c.tagName === "a")[0].getAttribute("href") === "#/job/mac/job-0000000000000002", "a runner's own event is by nobody: " + rows()[0].textContent);
store = store.filter((e) => e.seq !== 4.6); store.push(ev(4.7)); await tick();

// Pause and scrolling hold it too, and lose nothing.
button("Pause").click();
store.push(ev(5), ev(6)); await tick();
must(rows()[0].textContent.includes("event 4.7") && button("2 new events"), "Pause does not hold");
button("Follow again").click();
must(rows()[0].textContent.includes("event 6"), "after the pause the events are missing");
document.scrollingElement.scrollTop = 900;
store.push(ev(7)); await tick();
must(rows()[0].textContent.includes("event 6"), "the list moved under somebody who had scrolled");
button("1 new event").click();
must(document.scrollingElement.scrollTop === 0 && rows()[0].textContent.includes("event 7"), "show does not lead to the top");

// The Control Center does not answer: said, the rows stay, and it goes away.
down = "connection refused"; await tick();
must(page.textContent.includes("does not answer: connection refused") && rows().length === 12, "an outage is not said, or takes the list away");
down = ""; await tick();
must(!page.textContent.includes("does not answer"), "the outage stays on the page after it ended");

// The file.
status = { writing: false, downSince: "2026-12-23T02:00:00Z", dropped: 3 }; await tick();
must(page.textContent.includes("log file cannot be written since") && page.textContent.includes("3 events are missing"), "a dead log file is not said: " + page.textContent);
status = { writing: true, dropped: 0 }; await tick();
must(writerNote(status, String) === "" && writerNote({ writing: true, dropped: 1 }, String).includes("1 event did not get into it"), "note: " + writerNote({ writing: true, dropped: 1 }, String));

// Routine checks are another question.
store.push(ev(8, { poll: true, sentence: "a poll." })); await tick();
must(!page.textContent.includes("a poll."), "a routine check shows unasked");
const box = walk(page, (c) => c.tagName === "input" && c.getAttribute("type") === "checkbox")[0];
box.checked = true; for (const f of box.listeners.change) f({});
await new Promise((r) => setTimeout(r, 5));
must(asked[asked.length - 1].includes("after=0") && asked[asked.length - 1].includes("poll=1") && page.textContent.includes("a poll."), "the routine checks do not show: " + asked[asked.length - 1]);

// The log was deleted and the Control Center started again: numbers from one.
store = [ev(1, { sentence: "a new life." })]; await tick();
must(rows().length === 1 && page.textContent.includes("a new life."), "the page waits for numbers that never come: " + page.textContent);

const many = mergeEvents([], Array.from({ length: 5000 }, (_, i) => ev(i + 1)));
must(many.length === 2000 && many[0].seq === 5000, "the page keeps " + many.length);
must(mergeEvents([ev(2)], [ev(2), ev(1)]).map((e) => e.seq).join() === "2,1", "an event stands there twice");
console.log("OK");
`, map[string]string{"ACTIVITY_JS": "activity.js"})
}
