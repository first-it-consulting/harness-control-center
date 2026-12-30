package control

import "testing"

// A one-shot run prints stream-json now: its page shows the steps, also of a
// run that was stopped before it answered, and an error only the result line
// names. An older image's plain text is TestTurnLimitRunDoesNotAnswerWithItsError.
func TestOneShotRunShowsItsSteps(t *testing.T) {
	runViewTest(t, `
const { agentView } = await import(new URL("__AGENT_JS__"));
globalThis.location = { hash: "", assign: () => {} };
const byClass = (r, c) => { const o = []; (function w(n){ if (String(n.className||"").split(" ").includes(c)) o.push(n); for (const x of n.childNodes||[]) w(x); })(r); return o; };
const CHECK = { valid: true, name: "a", target: "local", risk: "low", reasons: [], explain: [], trigger: "", reach: { hosts: [] }, maxCostUSD: 1, maxTokens: 1000 };
let CONSOLE = "";
const deps = { h, fail: () => {}, badge: (t) => h("span", {}, t), say: () => {}, fmtTime: (s) => String(s), fmtDuration: () => "", fmtBytes: (n) => n,
  plural: (n, w) => n + " " + w, sessionView: () => h("div", {}), confirmRun: async () => true };
async function conv(job, lines) {
  CONSOLE = "HCC-RESULT-BEGIN\n" + lines.map((l) => JSON.stringify(l)).join("\n") + "\nHCC-RESULT-END exit=0\n";
  const JOB = { runner: "local", id: "job-1", harness: "a", session: false, model: "m", prompt: "count", ...job };
  deps.api = async (method, path) => {
    if (path.startsWith("/api/harnesses/")) return { yaml: "kind: Harness", check: CHECK };
    if (path === "/api/jobs") return { jobs: [JOB], errors: {} };
    if (path === "/api/runners") return [{ name: "local", status: { target: "local", killed: false } }];
    if (path === "/api/schedules" || path.startsWith("/api/approvals") || path === "/api/agents") return [];
    if (path.endsWith("/console")) return { text: CONSOLE };
    return JOB;
  };
  const root = document.createElement("div");
  await agentView(deps, { harness: "a", root, tab: "conversation" }).load();
  const text = byClass(root, "agent-tabpanel")[0].textContent;
  return text.slice(0, text.indexOf("Technical log"));
}
const tool = { type: "assistant", message: { content: [{ type: "tool_use", name: "Bash", input: { command: "echo 41" } }] } };
const answer = { type: "user", message: { content: [{ type: "tool_result", content: "41" }] } };
const says = (t) => ({ type: "assistant", message: { content: [{ type: "text", text: t }] } });
const must = (t, yes, no) => { for (const y of yes) if (!t.includes(y)) throw new Error("lacks " + y + ": " + t); for (const n of no) if (t.includes(n)) throw new Error("says " + n + ": " + t); };

must(await conv({ state: "over_budget", limit: "turns", error: "stopped after 2 agent turns" }, [tool, answer, { type: "result", subtype: "error_max_turns" }]),
  ["echo 41", "41", "The run was stopped before it gave an answer."], ["Working", '{"type"']);
const done = await conv({ state: "succeeded" }, [tool, answer, says("It is 41."), { type: "result", subtype: "success", result: "It is 41." }]);
must(done, ["echo 41", "It is 41."], ["Working", "stopped before", "printed nothing"]);
if (done.split("It is 41.").length !== 2) throw new Error("the answer stands there twice: " + done);
must(await conv({ state: "running" }, [tool]), ["echo 41", "Working…"], ["stopped before"]);
must(await conv({ state: "failed", error: "agent exited with status 1" }, [{ type: "result", subtype: "success", is_error: true, result: "API Error: 401" }]),
  ["API Error: 401"], ["Working", "printed nothing"]);
console.log("OK");
`, map[string]string{"AGENT_JS": "agent.js"})
}
