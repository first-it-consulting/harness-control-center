package control

import "testing"

// A one-shot run prints its answer as plain text. The record view opens with
// the run's own prompt, and shows the answer under it - it once took the
// prompt for the whole conversation and left the answer out of every run.
func TestOneShotAnswerShowsBesideThePrompt(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [], trigger: "", reach: { hosts: [] } };
const show = async (job, text) => {
  const JOB = { runner: "local", id: "job-1", harness: "a", model: "m", prompt: "What is 17 plus 25?", ...job };
  const api = async (method, path) => {
    if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
    if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
    if (path === "/api/runners") return [{ name: "local", status: { target: "local", maxConcurrent: 2, running: 0 } }];
    if (path === "/api/schedules") return { schedules: [], errors: {} };
    if (path === "/api/approvals") return { approvals: [] };
    if (path === "/api/approvals/decisions") return { decisions: [] };
    if (path === "/api/agents") return { agents: [] };
    if (path.endsWith("/console")) return { text };
    if (/\/jobs\/[^/]+$/.test(path)) return JOB;
    return {};
  };
  const root = document.createElement("div");
  await agentView({ h, api, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {}, fmtTime: String,
    fmtDuration: () => "", fmtBytes: String, plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true },
    { harness: "a", root }).load();
  // The log repeats the console: only what stands before it is the answer.
  const all = root.textContent;
  return all.slice(all.indexOf("Prompt"), all.indexOf("Technical log"));
};
const has = (what, got, ...want) => { for (const w of want) if (!got.includes(w)) throw new Error(what + " lacks " + JSON.stringify(w) + ": " + got); };
const plain = (s, exit) => "HCC-GUEST-UP\nHCC-RESULT-BEGIN\nHCC-STDERR noise\n" + s + "HCC-RESULT-END exit=" + exit + "\n";
const cut = await show({ state: "cancelled" }, "HCC-GUEST-UP\n");
has("a stopped run", cut.slice(cut.indexOf("Answer")), "The run was stopped before it gave an answer.");
if (cut.slice(cut.indexOf("Answer")).includes("17 plus 25")) throw new Error("the question stands under Answer: " + cut);
has("a finished run", await show({ state: "succeeded" }, plain("The sum is **42**.\n", 0)), "What is 17 plus 25?", "The sum is", "42");
has("a failed run", await show({ state: "failed", error: "agent exited with status 1" }, plain("Failed to authenticate. API Error: 401\n", 1)), "Failed to authenticate");
has("an empty run", await show({ state: "succeeded" }, plain("", 0)), "The agent printed nothing.");
has("a working run", await show({ state: "running" }, "HCC-GUEST-UP\n"), "What is 17 plus 25?", "Working");
has("a queued run", await show({ state: "queued" }, ""), "Waiting for a free slot");
const stream = JSON.stringify({ type: "assistant", message: { content: [{ type: "text", text: "Streamed words." }] } });
const s = await show({ state: "succeeded" }, plain(stream + "\n", 0));
has("a session's record", s, "Streamed words.");
if (s.includes('"type"')) throw new Error("the record shows raw JSON: " + s);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
