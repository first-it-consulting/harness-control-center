// The handover guard test: it proves, with no browser and no app, that every
// step's write list refuses the dangerous routes, and that the three
// body-carrying writes refuse a body that names the wrong agent or runner.
// Run: make handover-test  (or: node hack/handover/guard_test.mjs)

import { setAllow, allowsWrite } from "./lib.mjs";
import { buildWrites, DANGEROUS } from "./rules.mjs";

let failures = 0;
const fail = (m) => { failures++; console.log("FAIL " + m); };
const ok = (m) => console.log("ok   " + m);

// A step's effective list is READ_POSTS + its own writes, exactly as the run
// builds it. Compile once per step and ask the guard about each route.
function compilesFor(W, stepName) {
  const st = { allow: [] };
  setAllow(st, [...W.READ_POSTS, ...(W.steps[stepName] || [])]);
  return st.allow;
}

const W = buildWrites({ runner: "p2", sshRunner: "ssh-runner-1", sshUpdate: false });

// 1. Every step refuses every dangerous route.
const stepNames = Object.keys(W.steps);
for (const name of stepNames) {
  const allow = compilesFor(W, name);
  const own = name === "stop-all" ? ["/api/kill", "/api/resume"] : [];
  const leaked = DANGEROUS.filter(([m, p]) => !own.includes(p) && allowsWrite(allow, m, p, {}));
  if (leaked.length) fail(name + " allows a dangerous route: " + leaked.map(([m, p]) => m + " " + p).join(", "));
}
if (!failures) ok("all " + stepNames.length + " step lists refuse all " + DANGEROUS.length + " dangerous routes");

// 2. The body checks. Each dangerous-with-body route must allow the good body
//    and refuse a bad one, so the test is not vacuous.
const forms = compilesFor(W, "forms");
const run = compilesFor(W, "run-plain");
const rebuild = compilesFor(W, "versions-rebuild");

const goodSave = { yaml: "metadata:\n  name: handover-plain\n", replaces: "" };
const badSaveName = { yaml: "metadata:\n  name: user-agent\n", replaces: "" };
const badSaveReplace = { yaml: "metadata:\n  name: handover-plain\n", replaces: "user-agent" };
const noBody = undefined;
if (!allowsWrite(forms, "PUT", "/api/harnesses", goodSave)) fail("forms refused a good save (handover-*)");
if (allowsWrite(forms, "PUT", "/api/harnesses", badSaveName)) fail("forms allowed a save of a non-handover agent");
if (allowsWrite(forms, "PUT", "/api/harnesses", badSaveReplace)) fail("forms allowed replaces of a non-handover agent");
if (allowsWrite(forms, "PUT", "/api/harnesses", noBody)) fail("forms allowed a save with no body");

for (const [what, yaml, want] of [
  ["a description first", "metadata:\n  description: hi\n  name: handover-x\nspec: {}\n", true],
  ["a name in the description", "metadata:\n  description: \"name: handover-x\"\n  name: user-agent\n", false],
  ["a folded description that ends in a name", "metadata:\n  description: >\n    name: handover-x\n  name: user-agent\n", false],
  ["a flow mapping", "metadata: {name: handover-x}\n", false],
  ["two metadata blocks", "metadata:\n  name: handover-x\nmetadata:\n  name: user-agent\n", false],
  ["the prompt names one", "metadata:\n  name: user-agent\nspec:\n  prompt: |\n    metadata:\n      name: handover-x\n", false],
]) if (allowsWrite(forms, "PUT", "/api/harnesses", { yaml, replaces: "" }) !== want) fail(what + ": want " + want);

const goodRun = { runner: "p2", yaml: "metadata:\n  name: handover-plain\n" };
const badRunRunner = { runner: "ssh-runner-1", yaml: "metadata:\n  name: handover-plain\n" };
const badRunAgent = { runner: "p2", yaml: "metadata:\n  name: user-agent\n" };
if (!allowsWrite(run, "POST", "/api/runs", goodRun)) fail("run refused a good start (p2, handover-*)");
if (allowsWrite(run, "POST", "/api/runs", badRunRunner)) fail("run allowed a start on a runner other than p2");
if (allowsWrite(run, "POST", "/api/runs", badRunAgent)) fail("run allowed a start of a non-handover agent");

const goodUpdate = { runner: "p2", action: "rebuild" };
const badUpdateSsh = { runner: "ssh-runner-1", action: "update" };
if (!allowsWrite(rebuild, "POST", "/api/harness-catalog/claude-code/update", goodUpdate)) fail("rebuild refused a good update on p2");
if (allowsWrite(rebuild, "POST", "/api/harness-catalog/claude-code/update", badUpdateSsh)) fail("rebuild allowed an update on an ssh runner without --ssh-update");

// With --ssh-update the ssh runner is allowed.
const W2 = buildWrites({ runner: "p2", sshRunner: "ssh-runner-1", sshUpdate: true });
const rebuild2 = compilesFor(W2, "versions-rebuild");
if (!allowsWrite(rebuild2, "POST", "/api/harness-catalog/claude-code/update", badUpdateSsh)) fail("rebuild refused the ssh runner even with --ssh-update");

// A run step may still drive its OWN job on the config runner - the list is
// not so tight it cannot clean up. But not another runner's job.
if (!allowsWrite(run, "POST", "/api/runners/p2/jobs/j-1/cancel", {})) fail("run could not cancel its own p2 job");
if (allowsWrite(run, "POST", "/api/runners/ssh-runner-1/jobs/j-1/cancel", {})) fail("run could cancel a job on another runner");

if (failures) { console.log("\n" + failures + " guard-test failure(s)"); process.exit(1); }
console.log("\nguard-test: all checks passed");
