package control

import "testing"

// A session's run that fails before its first word (a tool that cannot be
// installed, say) must give its reason on the page: once only one-shot runs
// did, and the person was left with the word "failed".
func TestFailedRunSaysWhyAboveTheTabs(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [], trigger: "", reach: { hosts: [] } };
const show = async (job) => {
  const JOB = { runner: "local", id: "job-1", harness: "a", model: "m", prompt: "Hello", ...job };
  const api = async (method, path) => {
    if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
    if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
    if (path === "/api/runners") return [{ name: "local", status: { target: "local", maxConcurrent: 2, running: 0 } }];
    if (path === "/api/schedules") return { schedules: [], errors: {} };
    if (path === "/api/approvals") return { approvals: [] };
    if (path === "/api/approvals/decisions") return { decisions: [] };
    if (path === "/api/agents") return { agents: [] };
    if (path.endsWith("/console")) return { text: "HCC-GUEST-UP\n" };
    if (/\/jobs\/[^/]+$/.test(path)) return JOB;
    return {};
  };
  const root = document.createElement("div");
  await agentView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {}, fmtTime: String,
    fmtDuration: () => "", fmtBytes: String, plural: (n, w) => n + " " + w, sessionView: () => h("div", {}, "SESSION VIEW"), confirmRun: async () => true },
    { harness: "a", root }).load();
  return root.textContent;
};
const WHY = "Why it ended: the tools could not be installed: apk failed";
const count = (all) => all.split("Why it ended").length - 1;
for (const session of [true, false]) {
  const all = await show({ session, state: "failed", error: "the tools could not be installed: apk failed" });
  if (!all.includes(WHY) || count(all) !== 1) throw new Error("session " + session + ": the reason stands " + count(all) + " times: " + all);
  // Before the tab bar, so that the Activity tab shows it too.
  if (all.indexOf(WHY) > all.indexOf("Activity")) throw new Error("session " + session + ": the reason stands inside a tab: " + all);
}
for (const job of [{ state: "waiting" }, { state: "cancelled", error: "stopped" }]) {
  const all = await show({ session: true, ...job });
  if (count(all) !== 0) throw new Error(job.state + " gives a reason: " + all);
}
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
