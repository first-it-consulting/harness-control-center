package control

import "testing"

// Deleting an agent takes its schedules with it: a runner keeps its own copy
// of what it starts, and one left behind went on starting an agent the
// library no longer had. A schedule that cannot be deleted keeps the agent.
func TestDeleteAgentTakesItsSchedules(t *testing.T) {
	runViewTest(t, `
const { deleteAgent } = await import(new URL("__FORM_JS__"));
globalThis.location = { hash: "" };
let calls, said, failed, asked, sched, refuse;
globalThis.onShowModal = (d) => { asked = d; };
const all = (el, tag) => { const out = []; (function w(n) { for (const c of n.childNodes || []) { if (String(c.tagName).toLowerCase() === tag) out.push(c); w(c); } })(el); return out; };
const api = async (method, path) => {
  if (path === "/api/schedules") return sched;
  calls.push(method + " " + path);
  if (refuse && path.includes(refuse)) throw new Error("no route to host");
  return {};
};
const run = async (o) => {
  calls = []; said = []; failed = []; asked = null; refuse = o.refuse; sched = o.sched;
  let fresh = 0;
  const done = deleteAgent({ api, say: (m) => said.push(m), fail: (e) => failed.push(e.message), refreshSidebar: () => fresh++ }, "poem");
  for (let i = 0; i < 20 && !asked; i++) await new Promise((r) => setTimeout(r, 0));
  const text = asked.textContent;
  all(asked, "button").find((b) => b.textContent === o.press).click();
  await done;
  return { text, fresh };
};
const two = { schedules: [{ harness: "poem", runner: "r1", id: "s1" }, { harness: "other", runner: "r1", id: "s2" }, { harness: "poem", runner: "r2", id: "s3" }], errors: {} };
let r = await run({ sched: two, press: "Delete" });
if (!r.text.includes("2 schedules are deleted with it")) throw new Error("the question hides the schedules: " + r.text);
if (calls.join() !== "DELETE /api/runners/r1/schedules/s1,DELETE /api/runners/r2/schedules/s3,DELETE /api/harnesses/poem") throw new Error("calls: " + calls.join());
if (failed.length || !said[0].includes("2 schedules") || r.fresh !== 1) throw new Error("end: " + JSON.stringify({ failed, said, r }));
await run({ sched: two, press: "Cancel" });
if (calls.length) throw new Error("a no deleted something: " + calls.join());
await run({ sched: two, press: "Delete", refuse: "/schedules/s3" });
if (calls.some((c) => c.includes("/api/harnesses/")) || !failed.length) throw new Error("the agent went though its schedule stayed: " + calls.join());
r = await run({ sched: { schedules: [], errors: { far: "down" } }, press: "Delete" });
if (!r.text.includes("far does not answer")) throw new Error("a runner that cannot be asked is not named: " + r.text);
r = await run({ sched: { schedules: [], errors: {} }, press: "Delete" });
if (/schedule/i.test(r.text) || calls.join() !== "DELETE /api/harnesses/poem") throw new Error("the plain delete changed: " + r.text);
console.log("OK");
`, map[string]string{"FORM_JS": "harness-form.js"})
}

func TestFitsRunner(t *testing.T) {
	runViewTest(t, `
const { fitsRunner } = await import(new URL("__STATES_JS__"));
const r = (name, target) => ({ name, status: { target } });
for (const [target, x, want] of [["local", r("p1", "local"), true], ["local:p2", r("p1", "local"), false], ["local:p2", r("p2", "local"), true],
  ["server:a", r("a", "server:a"), true], ["server:a", r("p1", "local"), false], ["local", { name: "p1" }, false], ["", r("p1", "local"), false]]) {
  if (fitsRunner(target, x) !== want) throw new Error(target + " on " + JSON.stringify(x));
}
console.log("OK");
`, map[string]string{"STATES_JS": "states.js"})
}
