// The handover check: one run that drives the real Control Center the way
// the user does - real runners, the real model, clicks through the pages -
// and writes a report the lead attaches to every build before it goes out.
// It exists because webview tests and screenshots of mocks missed bugs a
// single click found; every step here asserts through the browser first,
// then cross-checks the saved file or the runner API.
//
//   node hack/handover/handover.mjs [--config tmp/handover.yaml]
//       [--users-cc] [--ssh-update] [--slow] [--only name,name]
//
// The config (see config.example.yaml; the real one lives outside git in
// tmp/handover.yaml) names the CC URL and dir, the runner to run on, the
// model, and optionally an ssh runner and an MCP server. Safety: the CC on
// 127.0.0.1:7878 is refused unless --users-cc says so; the ssh update runs
// only with --ssh-update; the image rebuild only with --slow; model runs
// happen one at a time because the script is sequential and the model
// server answers one at a time. Throwaway agents are named handover-* and
// deleted at the end. The login link and every secret are never printed.
//
// Report: tmp/handover-<time>/report.md with PASS/FAIL/SKIPPED per step,
// job ids, durations and screenshots. Any FAIL means a non-zero exit.

import fs from "node:fs/promises";
import http from "node:http";
import path from "node:path";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import {
  openChrome, watchPage, makeEval, shot, readConfig, Report, sleep,
  armWriteGuard, setAllow, fingerprintUserRunner, fingerprintDiff, userRunnerBusy,
} from "./lib.mjs";
import { buildWrites } from "./rules.mjs";

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
const args = {};
const flags = new Set();
for (let i = 2; i < process.argv.length; i++) {
  const a = process.argv[i];
  if (!a.startsWith("--")) continue;
  if (process.argv[i + 1] && !process.argv[i + 1].startsWith("--")) { args[a.slice(2)] = process.argv[++i]; }
  else flags.add(a.slice(2));
}

const cfgPath = args.config || "tmp/handover.yaml";
const cfg = await readConfig(cfgPath);
for (const k of ["url", "ccDir", "bin", "runner", "model"]) {
  if (!cfg[k]) throw new Error(cfgPath + " must set " + k);
}
const base = cfg.url.replace(/\/$/, "");
// The user's own Control Center is off limits unless the person said, on
// the command line, that this run is against it.
const hostport = base.replace(/^http:\/\//, "");
if (hostport.endsWith(":7878") && !flags.has("users-cc")) {
  console.error("refusing to run against 127.0.0.1:7878 (the user's own Control Center) without --users-cc");
  process.exit(2);
}
const only = args.only ? args.only.split(",") : null;
const RUNNER = cfg.runner;

const stamp = new Date().toISOString().replace(/[-:]/g, "").replace("T", "-").slice(0, 15);
const dir = path.join(ROOT, "tmp", "handover-" + stamp);
await fs.mkdir(dir, { recursive: true });

// The login link opens the session. It comes from the CC's own state and
// is kept in a variable; its token is registered so nothing it touches
// can reach the report.
let loginURL;
try {
  loginURL = execFileSync(cfg.bin, ["control", "open", "-dir", cfg.ccDir, "-print"], { encoding: "utf8" }).trim();
} catch { loginURL = ""; }
if (!loginURL && cfg.loginLinkFile) loginURL = (await fs.readFile(cfg.loginLinkFile, "utf8")).trim();
if (!loginURL) throw new Error("no login link: set ccDir (with " + cfg.bin + " control open -print) or loginLinkFile in " + cfgPath);
const loginToken = new URL(loginURL).searchParams.get("token") || "";
const rep = new Report(dir, [loginToken]);

const b = await openChrome(dir);
const watch = await watchPage(b);
const evalJS = makeEval(b);
// The write guard: every browser write is refused unless the current step
// listed it. The page's fetches AND this script's api() calls both go
// through it. /api/local/* and runner install/update are on no list, so no
// click and no api call can reinstall or restart a runner.
const guard = await armWriteGuard(b);
const { state: guardState, allows } = guard;

// api runs a fetch inside the page, so it carries the page's own session
// and nothing about the session leaves the browser. A write not on the
// step's list is refused here before it is even attempted.
const api = (method, p, body) => {
  if (!allows(method, p.split("?")[0], body)) throw new Error("write refused by the guard: " + method + " " + p);
  return evalJS(`(async () => {
  const s = sessionStorage.getItem("hcc-session") || localStorage.getItem("hcc-stay-session") || "";
  const r = await fetch(${JSON.stringify(p)}, { method: ${JSON.stringify(method)},
    headers: { "X-HCC-Session": s, "Content-Type": "application/json" },
    body: ${body === undefined ? "null" : JSON.stringify(JSON.stringify(body))} });
  return { status: r.status, body: await r.text().catch(() => "") };
})()`, true);
};

const goto = async (hash, settleMs = 900) => {
  await evalJS(`location.hash = ${JSON.stringify(hash)}; true`);
  await sleep(settleMs);
  for (let i = 0; i < 4; i++) {
    const left = await evalJS(`(() => {
      if (!/unsaved changes.*Leave anyway|Leave anyway/s.test(document.body.innerText)) return false;
      const b = [...document.querySelectorAll("button")].find((x) => x.offsetParent !== null && /^Yes$/.test((x.textContent || "").trim()));
      if (b) b.click();
      return true;
    })()`);
    if (!left) break;
    await sleep(600);
  }
};
// clickAny clicks the first visible button or link whose text is EXACTLY
// one of the named labels. Only whole, named buttons - never a prefix or a
// regex - so a page that later wears a "Set up this Mac" or "Install
// Runner" button cannot be clicked by a broad match. The write guard behind
// it refuses any write the step did not list, so even an allowed label that
// turned out to write (a "Add it here" that turned into a setup) is stopped
// at the request.
const clickAny = (labels) => {
  const list = Array.isArray(labels) ? labels : [labels];
  return evalJS(`(() => {
  const want = ${JSON.stringify(list)};
  for (const el of document.querySelectorAll("button, a.button, a")) {
    if (el.disabled || el.offsetParent === null) continue;
    const t = (el.textContent || "").trim();
    if (want.includes(t)) { el.click(); return t.slice(0, 40); }
  }
  return null;
})()`);
};
// clickStartsWith clicks the first visible button whose text starts with a
// prefix. It exists only for the one dynamic label the gated versions step
// must reach ("Rebuild 2.1.353"); it is never used for a plain page sweep.
const clickStartsWith = (prefix) => evalJS(`(() => {
  for (const el of document.querySelectorAll("button, a.button, a")) {
    if (el.disabled || el.offsetParent === null) continue;
    const t = (el.textContent || "").trim();
    if (t.startsWith(${JSON.stringify(prefix)})) { el.click(); return t.slice(0, 40); }
  }
  return null;
})()`);
const pageText = () => evalJS("document.body.innerText");

// putAgent saves one throwaway harness from the base QA shape. The model
// block mirrors what the person's working agents use.
const putAgent = async (name, { port = cfg.modelPort, credential = cfg.modelCredential, spec = [], perms = [], modelLines = [], egress = [], sandbox = [], prompt } = {}) => {
  // Only throwaway agents: the run must never create or overwrite one the
  // person actually uses.
  if (!name.startsWith("handover-")) throw new Error("refusing to save a non-throwaway agent: " + name);
  const lines = [
    "apiVersion: hcc/v1alpha1", "kind: Harness", "metadata:", "  name: " + name,
    "spec:", "  runtime: claude-code", "  prompt: " + JSON.stringify(prompt || "Write a haiku about a quiet machine."),
    "  target: local", "  model:", "    name: " + cfg.model, "    endpoint: " + cfg.modelEndpoint.replace(/:\d+$/, ":" + port),
    "    local: true", ...modelLines, "  sandbox:", "    image: claude-code", ...sandbox, "  permissions:", "    network:",
    "      egress:", "        - host: " + cfg.modelHost, "          ports: [" + port + "]",
    ...egress.flatMap((e) => ["        - host: " + e.host, "          ports: [" + e.port + "]"]),
    "      allowPrivateNetworks: true", "    credentials:", "      - " + credential,
  ];
  // extras join the section they belong to; a second "permissions:" key
  // would make the strict parser refuse the whole file.
  for (const l of perms) lines.push("    " + l);
  for (const l of spec) lines.push("  " + l);
  lines.push("");
  // An earlier step or an aborted check may have left it.
  const there = (await api("GET", "/api/harnesses/" + name)).status === 200;
  const r = await api("PUT", "/api/harnesses", { yaml: lines.join("\n"), replaces: there ? name : "" });
  if (r.status !== 200) throw new Error("saving " + name + ": " + r.status + " " + r.body.slice(0, 200));
};

const TERMINAL = new Set(["succeeded", "failed", "timed_out", "cancelled", "over_budget"]);
const jobPath = (id) => "/api/runners/" + encodeURIComponent(RUNNER) + "/jobs/" + encodeURIComponent(id);
const getJob = async (id) => {
  const r = await api("GET", jobPath(id));
  return r.status === 200 ? JSON.parse(r.body) : null;
};
const jobsOf = async (agent) => {
  const r = await api("GET", "/api/jobs");
  return r.status === 200 ? (JSON.parse(r.body).jobs || []).filter((j) => j.harness === agent && j.runner === RUNNER) : [];
};
const getConsole = async (id) => {
  const r = await api("GET", jobPath(id) + "/console");
  if (r.status !== 200) return "";
  try { return JSON.parse(r.body).text || ""; } catch { return r.body; }
};
// until polls fn until it answers something true, or gives up with null.
const until = async (fn, ms, every = 500) => {
  for (const end = Date.now() + ms; ;) {
    const v = await fn();
    if (v) return v;
    if (Date.now() > end) return null;
    await sleep(every);
  }
};
// getClientRects, not offsetParent: a dialog and a toast are fixed, and a
// fixed element has no offsetParent however visible it is.
const visibleText = (sel) => evalJS(`[...document.querySelectorAll(${JSON.stringify(sel)})].filter((e) => e.getClientRects().length > 0).map((e) => e.innerText).join("\\n").trim()`);
const toast = () => visibleText("[role=status], [role=alert]");
const dialogText = () => visibleText("dialog[open]");
// clickIn clicks an exactly named button inside one part of the page.
const clickIn = (sel, label) => evalJS(`(() => {
  for (const root of document.querySelectorAll(${JSON.stringify(sel)})) for (const el of root.querySelectorAll("button, a.button")) {
    if (el.disabled || el.offsetParent === null) continue;
    if ((el.textContent || "").trim() === ${JSON.stringify(label)}) { el.click(); return true; }
  }
  return false;
})()`);

// What the page shows as the agent's words: the answer blocks without the
// person's own message. The console is not asked - an answer that is only
// there is an answer the person never sees.
const shownAnswer = () => evalJS(`[...document.querySelectorAll(".agent-answer, .session-log")].filter((e) => e.getClientRects().length > 0).map((e) => {
  const own = [...e.querySelectorAll(".user")].map((x) => x.innerText);
  let t = e.innerText; // innerText keeps the lines apart, textContent glues them
  for (const o of own) t = t.replace(o, "");
  return t;
}).join("\\n").trim()`);

// pickRunner answers the question which runner, where the page asks it.
const pickRunner = async () => {
  if (/^Which runner/.test((await until(dialogText, 8000)) || "")) { await clickIn("dialog[open]", RUNNER); await sleep(700); }
};

// fakeModel is a model server of the check's own on this machine. It lists two
// models - one for speech first, as a server at home does - refuses as often
// as it is told, and then answers every question with 42.
async function fakeModel(port) {
  const f = { refuse: 0, code: 503, hits: 0 };
  const srv = http.createServer((q, w) => {
    q.resume();
    if (q.method === "GET" && /\/v1\/models(\?|$)/.test(q.url)) {
      w.writeHead(200, { "content-type": "application/json" });
      w.end(JSON.stringify({ object: "list", data: [{ id: "fake/Audio-2B" }, { id: "fake/talker-1" }] }));
      return;
    }
    if (q.method !== "POST" || !/\/v1\/messages(\?|$)/.test(q.url)) { w.writeHead(404); w.end("{}"); return; }
    f.hits++;
    if (f.refuse > 0) { f.refuse--; w.writeHead(f.code, { "content-type": "application/json" }); w.end(JSON.stringify({ type: "error", error: { type: "overloaded_error", message: "busy" } })); return; }
    w.writeHead(200, { "content-type": "text/event-stream" });
    const ev = (o) => w.write("event: " + o.type + "\ndata: " + JSON.stringify(o) + "\n\n");
    ev({ type: "message_start", message: { id: "msg_1", type: "message", role: "assistant", model: "fake", content: [], stop_reason: null, stop_sequence: null, usage: { input_tokens: 10, output_tokens: 1 } } });
    ev({ type: "content_block_start", index: 0, content_block: { type: "text", text: "" } });
    ev({ type: "content_block_delta", index: 0, delta: { type: "text_delta", text: "The fake model says 42." } });
    ev({ type: "content_block_stop", index: 0 });
    ev({ type: "message_delta", delta: { stop_reason: "end_turn", stop_sequence: null }, usage: { output_tokens: 8 } });
    ev({ type: "message_stop" });
    w.end();
  });
  await new Promise((ok, no) => { srv.once("error", no); srv.listen(port, ok); });
  f.stop = () => { srv.close(); srv.closeAllConnections?.(); };
  return f;
}

// startRun presses Run now the way a person does and confirms the one dialog
// it opens. It answers the job, or throws with what the page said instead.
async function startRun(agent) {
  await goto("#/agent/" + encodeURIComponent(agent));
  const before = new Set((await jobsOf(agent)).map((j) => j.id));
  if (!(await until(() => clickIn("main", "Run now"), 15000))) throw new Error("no Run now button to press: " + (await visibleText("main")).slice(0, 160));
  let said = await until(async () => (await dialogText()) || (await toast()), 10000);
  // Where two runners fit an agent that never ran, the page asks first.
  if (/^Which runner/.test(said || "")) {
    await clickIn("dialog[open]", RUNNER);
    said = await until(async () => { const t = await dialogText(); return t && !/^Which runner/.test(t) ? t : ""; }, 8000);
  }
  if (!said || !(await clickIn("dialog[open]", "Start"))) {
    const s = await shot(b, dir, agent + "-stuck");
    throw new Error("Run now opened no dialog to start from; the page says: " + (said || "nothing").slice(0, 200) + " (" + s + ")");
  }
  const job = await until(async () => (await jobsOf(agent)).find((j) => !before.has(j.id)), 20000);
  if (!job) throw new Error("the run was confirmed but no job came; the page says: " + ((await toast()) || (await dialogText()) || "nothing").slice(0, 200));
  return job;
}

// runToEnd starts an agent and stays on its page until the run is over and
// the page has caught up, then reports the job and what the person sees.
async function runToEnd(agent, { timeoutMs = 420000 } = {}) {
  const t0 = Date.now();
  const id = (await startRun(agent)).id;
  await sleep(3000);
  const during = await visibleText("main");
  const job = await until(async () => { const j = await getJob(id); return j && TERMINAL.has(j.state) ? j : null; }, timeoutMs, 2500);
  if (!job) { await api("POST", jobPath(id) + "/cancel"); throw new Error("job " + id + " did not end in " + timeoutMs / 1000 + "s; cancelled"); }
  await until(async () => !/working…|Working…/.test(await visibleText("main")), 15000);
  await sleep(1500);
  const file = await shot(b, dir, agent + "-end");
  return { id, job, during, page: await visibleText("main"), answer: await shownAnswer(), console: await getConsole(id), secs: Math.round((Date.now() - t0) / 1000), files: [file] };
}
// verdictOf is the shared end of a run step: the state, then the words the
// page must show.
const verdictOf = (r, { state = "succeeded", want = [], extra = [] } = {}) => {
  const bad = [...extra];
  if (r.job.state !== state) bad.push("state " + r.job.state + ", want " + state + (r.job.error ? " (" + r.job.error + ")" : ""));
  for (const w of want) if (!w.test(r.answer)) bad.push("the page does not show " + w + "; it shows: " + (r.answer || "nothing").slice(0, 200));
  return bad.length
    ? { verdict: "FAIL", detail: bad.join("\n") + "\njob " + r.id + " in " + r.secs + "s; console: " + r.console.split("\n").filter((l) => l && !/^HCC-(GUEST|RESULT|STDERR \[)/.test(l)).slice(-2).join(" / ").slice(0, 240), files: r.files }
    : { verdict: "PASS", detail: "job " + r.id + " in " + r.secs + "s; the page shows: " + r.answer.replace(/\s+/g, " ").slice(-80), files: r.files };
};

const steps = [];
// step(name, writes, fn): writes is the list of "METHOD /path-regex/" the
// step may make; every other write the browser or the script attempts is
// refused by the guard and reported. An empty list means a read-only step.
// The lists live in rules.mjs (importable by guard_test.mjs) so a test can
// prove every step refuses the dangerous routes; step(name, fn) pulls its
// list from the map. No step lists /api/local/* or a runner install/update.
const W = buildWrites({ runner: RUNNER, sshRunner: cfg.sshRunner, sshUpdate: flags.has("ssh-update") });
const READ_ONLY = W.READ_ONLY;
const READ_POSTS = W.READ_POSTS;
const step = (name, fn) => steps.push({ name, writes: W.steps[name] || [], fn });

// version records the CC under test's own version and refuses a build that
// is not the one this run is checking: a dirty tree or a version that is not
// git HEAD means the app being clicked is not the code being shipped, so the
// whole run is not the proof it claims to be.
step("version", async () => {
  // The header names the build that is running; /api/runner-version would
  // name the checkout beside it.
  const v = ((await evalJS("document.body.innerText")).match(/\bv\d+\.\d+\.\d+[0-9A-Za-z.+-]*/) || [""])[0];
  let head = "";
  try { head = execFileSync("git", ["-C", ROOT, "describe", "--tags", "--always"], { encoding: "utf8" }).trim(); } catch { /* none */ }
  rep.ccVersion = v;
  const problems = [];
  if (!v) problems.push("the CC reported no version");
  else if (/dirty/.test(v)) problems.push("the CC is built from a dirty tree (" + v + ")");
  else if (head && v !== head) problems.push("the CC version " + v + " is not this checkout's HEAD " + head);
  if (problems.length) return { verdict: "FAIL", detail: problems.join("; ") };
  return { verdict: "PASS", detail: "CC version " + v + " = HEAD" };
});

// guard-selftest proves the write guard with two forbidden writes, both
// harmless: (1) api("POST","/api/local/setup") - the exact call that
// reinstalled the user's runner - refused by the script's own allows() check
// before it is even attempted; (2) a page-side fetch to a nonexistent
// /api/ path, which the browser Fetch guard must block (it reaches no
// server either way, so nothing can be damaged). If either write gets
// through, this step FAILs and the run is untrustworthy.
step("guard-selftest", async () => {
  const findings = [];
  let refused = false;
  try {
    await api("POST", "/api/local/setup");
  } catch (e) {
    refused = /write refused by the guard/.test(String(e.message || e));
  }
  if (!refused) findings.push("api(POST /api/local/setup) was NOT refused by the guard");
  const before = guardState.blocked.length;
  await evalJS(`fetch("/api/handover-selftest-probe", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" }).then(() => "sent").catch(() => "blocked")`, true);
  await sleep(400);
  const sawBlocked = guardState.blocked.length > before;
  // This step's own blocked write is the proof, not a finding: consume it so
  // the per-step check does not also report it as a failure.
  guardState.blocked.length = before;
  if (!sawBlocked) findings.push("a page-side POST to an unlisted /api/ path was NOT blocked by the Fetch guard");
  if (findings.length) return { verdict: "FAIL", detail: findings.join("\n") };
  return { verdict: "PASS", detail: "the guard refused POST /api/local/setup and blocked an unlisted write" };
});

// WHERE is an address for every route the app has. A route that is not here
// fails the step: a new page must not slip past the check.
const WHERE = () => ({
  home: ["#/"], jobs: ["#/jobs"], agents: ["#/agents"], runs: ["#/runs"], dashboard: ["#/dashboard"], activity: ["#/activity"], usage: ["#/usage"],
  agent: ["#/agent/handover-probe", "#/agent/handover-nobody"], run: ["#/run/handover-probe"],
  job: ["#/job/" + RUNNER + "/job-0000000000000000"], sessions: ["#/sessions"], harnesses: ["#/harnesses", "#/harnesses/claude-code"],
  harness: ["#/harness/handover-probe"], new: ["#/new"], runners: ["#/runners"], runner: ["#/runner/" + RUNNER, "#/runner/handover-nobody"],
  credentials: ["#/credentials"], models: ["#/models"], network: ["#/network"], "mcp-servers": ["#/mcp-servers"],
  "mcp-server": ["#/mcp-server/handover-nobody"], tools: ["#/tools"], schedules: ["#/schedules"], devices: ["#/devices"],
  "account-preferences": ["#/account-preferences"], settings: ["#/settings"], "signin-settings": ["#/signin-settings"],
  "account-security": ["#/account-security"],
});
// An address with nothing behind it answers 404 for a reason; everywhere
// else a failed request is a finding.
const EXPECT404 = /handover-nobody|job-0000000000000000/;

// look reads what is wrong with the page as it stands, the way an eye would:
// words that are a program's and not a person's, an empty page, a page wider
// than the window, an empty choice, a button without a name.
const look = () => evalJS(`(() => {
  const main = document.querySelector("main") || document.body;
  const text = main.innerText.trim();
  const out = [];
  if (text.length < 15) out.push("the page is empty");
  for (const w of [/\\bundefined\\b/, /\\bNaN\\b/, /\\[object [A-Z]/, /\\bnull\\b/, /Invalid Date/, /is not a function/, /Cannot read prop/]) { const m = text.match(w); if (m) out.push("it says \\"" + text.slice(Math.max(0, m.index - 30), m.index + 30).replace(/\\s+/g, " ") + "\\""); }
  if (document.documentElement.scrollWidth > innerWidth + 2) out.push("it is " + (document.documentElement.scrollWidth - innerWidth) + "px wider than the window");
  const seen = (e) => e.getClientRects().length > 0;
  for (const x of main.querySelectorAll("select")) if (seen(x) && !x.options.length) out.push("an empty choice: " + (x.name || x.getAttribute("aria-label") || "?"));
  for (const x of document.querySelectorAll("button")) if (seen(x) && !x.textContent.trim() && !x.getAttribute("aria-label") && !x.title) out.push("a button without a name");
  return out;
})()`);

// usesFake says whether this Control Center's first model connection is the
// check's own model server, which then has to run while pages ask for models.
const usesFake = async () => {
  const url = JSON.parse((await api("GET", "/api/providers")).body || "{}").providers?.[0]?.url || "";
  return Boolean(cfg.fakePort) && url.endsWith(":" + cfg.fakePort);
};

// withFake runs fn with the check's own model server up and its key stored,
// as a person sets one: in the Control Center, which copies it to the runner
// when an agent starts.
const withFake = async (fn) => {
  const srv = await fakeModel(Number(cfg.fakePort));
  try {
    const key = await api("PUT", "/api/credentials/handover-fake", { hosts: [cfg.modelHost], scheme: "http", port: Number(cfg.fakePort), header: "x-api-key", prefix: "", secret: "not-a-secret-fake-model" });
    if (key.status !== 200) return { verdict: "FAIL", detail: "no key for the fake model: " + key.body.slice(0, 200) };
    return await fn();
  } finally {
    srv.stop();
    await api("DELETE", "/api/credentials/handover-fake", {});
    await api("DELETE", "/api/runners/" + encodeURIComponent(RUNNER) + "/credentials/handover-fake", {});
  }
};

step("pages", async () => ((await usesFake()) ? withFake(walkPages) : walkPages()));

async function walkPages() {
  await putAgent("handover-probe");
  const src = await fs.readFile(path.join(ROOT, "internal/control/web/router.js"), "utf8");
  const table = src.slice(src.indexOf("const routes = {"), src.indexOf("Object.hasOwn, so a hash"));
  const routes = [...table.matchAll(/^    "?([a-z][a-z-]*)"?: \(\) =>/gm)].map((m) => m[1]);
  const where = WHERE();
  const bad = [];
  if (routes.length < 20) bad.push("only " + routes.length + " routes read from router.js; the reader is broken");
  for (const r of routes) if (!where[r]) bad.push("route \"" + r + "\" is not covered: give it an address in WHERE");
  let visited = 0, tabsSeen = 0, menus = 0;
  const seen = async (at) => {
    visited++;
    for (const w of await look()) bad.push(at + ": " + w);
    const mine = watch.problems.splice(0).filter((p) => !(EXPECT404.test(at) && /404/.test(p.text)));
    for (const p of mine.slice(0, 3)) bad.push(at + ": " + p.text.replace(/\s+/g, " ").slice(0, 200));
  };
  watch.problems.splice(0);
  for (const at of routes.flatMap((r) => where[r] || [])) {
    await goto(at, 1800);
    await seen(at);
    // Every tab of the page, by its place in the bar.
    const n = await evalJS(`document.querySelectorAll('main [role="tab"]').length`);
    for (let i = 0; i < n; i++) {
      const name = await evalJS(`(() => { const t = document.querySelectorAll('main [role="tab"]')[${i}]; if (!t || t.disabled) return ""; t.click(); return t.textContent.trim(); })()`);
      if (!name) continue;
      tabsSeen++;
      await sleep(900);
      await evalJS(`for (const d of document.querySelectorAll("main details")) d.open = true; true`);
      await seen(at + " > " + name);
    }
    // Every row menu opens, lists something and closes again.
    const m = Math.min(3, await evalJS(`[...document.querySelectorAll('main button[aria-label^="More for"]')].filter((e) => e.getClientRects().length).length`));
    for (let i = 0; i < m; i++) {
      await evalJS(`[...document.querySelectorAll('main button[aria-label^="More for"]')].filter((e) => e.getClientRects().length)[${i}]?.click()`);
      await sleep(200);
      const items = await evalJS(`[...document.querySelectorAll(".row-menu-item")].filter((e) => e.getClientRects().length).map((e) => e.textContent.trim())`);
      if (!items.length || items.includes("")) bad.push(at + ": the row menu " + (i + 1) + " " + (items.length ? "has an item without words" : "opens nothing"));
      menus++;
      await b.call("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
      await b.call("Input.dispatchKeyEvent", { type: "keyUp", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
      await sleep(100);
      if (await evalJS(`[...document.querySelectorAll(".row-menu-item")].some((e) => e.getClientRects().length)`)) bad.push(at + ": the row menu does not close on Escape");
    }
  }
  // An address nothing answers says so and offers a way back.
  await goto("#/handover-no-such-page", 800);
  if (!/not found/i.test(await visibleText("main"))) bad.push("an unknown address does not say it was not found");
  watch.problems.splice(0);
  // On a phone's width no page may run off the side.
  await b.call("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  for (const at of ["#/", "#/agents", "#/agent/handover-probe", "#/runs", "#/schedules", "#/runners", "#/runner/" + RUNNER, "#/harnesses", "#/harnesses/claude-code/versions", "#/models"]) {
    await goto(at, 1300);
    await until(async () => (await visibleText("main")).length >= 15, 4000);
    for (const w of await look()) bad.push("phone width, " + at + ": " + w);
  }
  await b.call("Emulation.clearDeviceMetricsOverride");
  watch.problems.splice(0);
  return { verdict: bad.length ? "FAIL" : "PASS", detail: (bad.length ? bad.length + " findings:\n" + [...new Set(bad)].join("\n") : "nothing wrong on " + routes.length + " routes") + "\n" + visited + " views, " + tabsSeen + " tabs, " + menus + " row menus" };
}

step("agent-crud", async () => {
  // An agent's life by hand: made in the form, read back, changed, copied
  // under a new name, and deleted from the list.
  const bad = [];
  const saved = async (n) => { const r = await api("GET", "/api/harnesses/" + n); return r.status === 200 ? JSON.parse(r.body).yaml || "" : null; };
  const type = async (sel, text) => {
    if (!(await evalJS(`(() => { const e = [...document.querySelectorAll(${JSON.stringify(sel)})].find((x) => x.getClientRects().length); if (!e) return false; e.scrollIntoView({ block: "center" }); e.focus(); e.select(); return true; })()`))) { bad.push("no field " + sel); return; }
    await b.call("Input.insertText", { text });
    await sleep(250);
  };
  const saveIt = async (what) => {
    for (const l of ["Save", "Create agent", "Save agent", "Create"]) if (await clickIn("main, .save-bar", l)) { await sleep(1500); return true; }
    bad.push(what + ": no Save to press: " + (await visibleText(".save-bar, main .actions")).slice(0, 160) + " " + (await visibleText(".field-error, .error-box")).slice(0, 160));
    return false;
  };
  await goto("#/new", 2500);
  await type('input[name="metadata.name"]', "handover-crud");
  await type('textarea[name="spec.prompt"], main textarea', "Say hello.");
  const s1 = await shot(b, dir, "crud-new");
  await saveIt("the new agent");
  let y = await saved("handover-crud");
  if (y === null) bad.push("the new agent was not saved: " + ((await toast()) || (await visibleText(".error-box"))).slice(0, 200));
  else {
    if (!/Say hello\./.test(y)) bad.push("the saved agent lost its prompt");
    await goto("#/agent/handover-crud/settings", 2500);
    await type('input[name="metadata.description"]', "Changed by hand");
    await saveIt("the change");
    y = await saved("handover-crud");
    if (!/Changed by hand/.test(y || "")) bad.push("the change was not saved");
    if (!/Say hello\./.test(y || "")) bad.push("saving a change lost the prompt");
    await goto("#/agent/handover-crud/settings", 2500);
    if ((await evalJS(`(document.querySelector('input[name="metadata.description"]') || {}).value`)) !== "Changed by hand") bad.push("after a reload the form does not show the saved description");
    // Leaving with a change asks first.
    await type('input[name="metadata.description"]', "Never saved");
    await evalJS(`location.hash = "#/runs"; true`);
    await sleep(900);
    if (!(await dialogText())) bad.push("leaving the form with a change does not ask");
    else await clickIn("dialog[open]", "Yes");
    await sleep(500);
    if (/Never saved/.test((await saved("handover-crud")) || "")) bad.push("an unsaved change reached the file");
    await goto("#/agent/handover-crud/settings", 2500);
    await type('input[name="metadata.name"]', "handover-crud-two");
    await saveIt("the copy");
    if ((await saved("handover-crud-two")) === null || (await saved("handover-crud")) === null) bad.push("saving under a new name did not make a copy");
  }
  // "What it may do" says what hcc explain says.
  await goto("#/agent/handover-probe", 1500);
  for (const n of ["handover-crud-two", "handover-crud"]) {
    if ((await saved(n)) === null) continue;
    await goto("#/agents", 2000);
    if (!(await evalJS(`(() => { const m = [...document.querySelectorAll("button")].find((x) => x.getAttribute("aria-label") === "More for " + ${JSON.stringify(n)}); if (!m) return false; m.click(); return true; })()`))) { bad.push(n + " has no menu in the list"); continue; }
    await sleep(300);
    await evalJS(`[...document.querySelectorAll(".row-menu-item")].find((x) => x.textContent.trim() === "Delete")?.click()`);
    await until(dialogText, 4000);
    await clickIn("dialog[open]", "Delete");
    if (!(await until(async () => (await saved(n)) === null, 6000))) bad.push(n + " was not deleted");
    if (!(await until(async () => !(await visibleText("main")).split("\n").includes(n), 6000))) bad.push(n + " stays in the list after its delete");
    const t = await toast();
    if (/not a function|error|failed/i.test(t)) bad.push("the delete says: " + t);
  }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "made, changed, copied and deleted by hand; an unsaved change stayed unsaved", files: [s1] };
});

step("cli", async () => {
  const bad = [];
  const run = (...a) => { try { return { code: 0, out: execFileSync(cfg.bin, a, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }) }; } catch (e) { return { code: e.status, out: String(e.stdout || "") + String(e.stderr || "") }; } };
  await putAgent("handover-probe");
  const good = path.join(dir, "good.yaml"), broken = path.join(dir, "broken.yaml");
  await fs.writeFile(good, JSON.parse((await api("GET", "/api/harnesses/handover-probe")).body).yaml);
  await fs.writeFile(broken, (await fs.readFile(good, "utf8")).replace("spec:", "spec:\n  nonsense: 1"));
  for (const [args, code, want] of [[["validate", good], 0, /valid/i], [["validate", broken], 1, /nonsense/], [["explain", good], 0, /Risk|risk/],
    [["explain", path.join(dir, "missing.yaml")], 1, /cannot read/], [["run", path.join(dir, "missing.yaml")], 1, /cannot read/], [["no-such-command"], 2, /Usage/], [["version"], 0, /hcc v/]]) {
    const r = run(...args);
    if (r.code !== code || !want.test(r.out)) bad.push("hcc " + args.map((x) => path.basename(x)).join(" ") + ": exit " + r.code + ", want " + code + "; says: " + r.out.trim().split("\n")[0].slice(0, 140));
  }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "validate, explain, run and version answer with the right words and exit codes" };
});

step("list-lines", async () => {
  // One line per harness however many runners there are: the column counts
  // them and names none.
  await goto("#/harnesses", 2500);
  const names = JSON.parse((await api("GET", "/api/runners?status=false")).body || "[]").map((r) => r.name);
  const rows = await evalJS(`[...document.querySelectorAll("main table tr")].filter((r) => r.offsetParent && r.children[1] && r.querySelector("td")).map((r) => r.children[1].innerText.trim())`);
  const s = await shot(b, dir, "harness-list");
  const bad = [];
  if (!rows || !rows.length) bad.push("the list has no rows");
  for (const cell of rows || []) {
    for (const n of names) if (new RegExp("(^|[^\\w-])" + n.replace(/[.*+?^${}()|[\]\\]/g, "\\$&") + "([^\\w-]|$)").test(cell)) bad.push("the version cell names the runner " + n + ": " + cell);
    if (cell.split("\n").length > 2) bad.push("the version cell has " + cell.split("\n").length + " lines: " + cell);
  }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || rows[0].replace(/\n/g, " "), files: [s] };
});

// BAD is what a person mistypes into a number: none of it may be taken, by
// silence or by another meaning.
const BAD = ["e", "1e3", "1.5.2", "-1", "abc", "0x10", "99999999999"];

// fieldList names every visible, enabled number field of the page, by the
// words over it. The index finds it again; the words are for the report.
const FIELDS = `[...document.querySelectorAll("main input, dialog[open] input")].filter((e) => e.getClientRects().length > 0 && !e.disabled && !e.readOnly && (e.type === "number" || e.inputMode === "numeric" || e.inputMode === "decimal"))`;
const nameOf = `((e) => { const l = e.closest("label"); return ((l && l.childNodes[0] && l.childNodes[0].textContent) || e.getAttribute("aria-label") || e.name || e.placeholder || "a field without a name").trim().slice(0, 50); })`;

step("forms", async () => {
  const bad = [];
  let count = 0;
  await putAgent("handover-probe");
  // Each place with number fields: how to get there and what opens the form.
  const places = [
    { at: "#/agent/handover-probe/settings", settle: 3000 },
    { at: "#/harness/handover-probe", settle: 2500 },
    { at: "#/harnesses/claude-code/settings", settle: 2500 },
    { at: "#/runner/" + RUNNER + "/settings", settle: 2500 },
    { at: "#/models", settle: 2000 }, { at: "#/network", settle: 1500 },
    { at: "#/credentials", settle: 1500 }, { at: "#/devices", settle: 1500 },
    { at: "#/account-preferences", settle: 1500 },
  ];
  const files = [];
  for (const pl of places) {
    await goto(pl.at, pl.settle);
    await evalJS(`for (const d of document.querySelectorAll("main details")) d.open = true; true`);
    await sleep(300);
    const names = await evalJS(`${FIELDS}.map(${nameOf})`);
    for (let i = 0; i < names.length; i++) {
      count++;
      const was = await evalJS(`${FIELDS}[${i}] ? ${FIELDS}[${i}].value : null`);
      if (was === null) { bad.push(pl.at + " / " + names[i] + ": the field went away while the page was tested"); continue; }
      for (const v of BAD) {
        // Real key input, so the box does with it what it does for a person.
        await evalJS(`(() => { const e = ${FIELDS}[${i}]; e.focus(); e.select && e.select(); return true; })()`);
        await b.call("Input.dispatchKeyEvent", { type: "keyDown", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 });
        await b.call("Input.dispatchKeyEvent", { type: "keyUp", key: "Backspace", code: "Backspace", windowsVirtualKeyCode: 8 });
        await b.call("Input.insertText", { text: v });
        await sleep(60);
        const st = await evalJS(`(() => {
          const e = ${FIELDS}[${i}]; if (!e) return null;
          const box = e.closest("label, .field, .form-row") || e.parentElement;
          const said = [...box.querySelectorAll(".field-error, .error-text"), ...(box.parentElement ? box.parentElement.querySelectorAll(":scope > .field-error, :scope > .error-box") : [])].filter((x) => x.getClientRects().length && x.textContent.trim()).map((x) => x.textContent.trim())[0] || "";
          const save = [...document.querySelectorAll("main button, dialog[open] button, .save-bar button")].filter((x) => x.getClientRects().length && /^(Save|Add|Create|Set)/.test(x.textContent.trim()));
          return { value: e.value, said, canSave: save.length > 0 && save.some((x) => !x.disabled && /^Save/.test(x.textContent.trim())), type: e.type };
        })()`);
        if (!st) break;
        if (st.said && !st.canSave) continue;
        bad.push(pl.at.replace(/handover-probe/, "<agent>") + " / " + names[i] + ": \"" + v + "\" - " +
          (st.said ? "" : "no message") + (st.said || !st.canSave ? "" : ", ") + (st.canSave ? "Save stays open" : "") + (st.value === v ? "" : " (the field reads \"" + st.value + "\")"));
        break; // one sample is enough to name the field
      }
      await evalJS(`(() => { const e = ${FIELDS}[${i}]; if (!e) return; e.value = ${JSON.stringify(was)}; e.dispatchEvent(new Event("input", { bubbles: true })); e.dispatchEvent(new Event("change", { bubbles: true })); e.blur(); })()`);
    }
    files.push(await shot(b, dir, "forms-" + files.length));
  }
  // An empty choice is a bug whatever it chooses; Effort once had lost its
  // levels.
  await goto("#/agent/handover-probe/settings", 2500);
  await evalJS(`for (const d of document.querySelectorAll("main details")) d.open = true; true`);
  const sels = await evalJS(`[...document.querySelectorAll("main select")].filter((x) => x.getClientRects().length).map((x) => ({ label: (${nameOf})(x), n: x.options.length }))`);
  const effort = sels.find((x) => /^effort/i.test(x.label));
  if (!effort || effort.n !== 6) bad.push("Effort offers " + (effort ? effort.n : "no") + " choices, want 6");
  for (const x of sels) if (!x.n) bad.push("the choice " + x.label + " is empty");
  // Nothing of all that may have reached the file.
  const saved = JSON.parse((await api("GET", "/api/harnesses/handover-probe")).body).yaml || "";
  if (/1e3|0x10|99999999999/.test(saved)) bad.push("a refused value is in the saved agent");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: (bad.length ? bad.length + " of " + count + " number fields:\n" + bad.join("\n") : count + " number fields refuse " + BAD.join(", ")), files };
});

step("forms-text", async () => {
  // The text fields: what a person mistypes into an address, a host, a name
  // or a time is refused under the field, and nothing reaches the server.
  const bad = [];
  let count = 0;
  const fieldSel = (words) => `(() => { const seen = (e) => e.getClientRects().length > 0; const w = ${JSON.stringify(words)};
    return [...document.querySelectorAll("dialog[open] input, dialog[open] textarea, main input, main textarea")].filter(seen).find((e) => { const l = e.closest("label, .field"); return e.getAttribute("aria-label") === w || (l && l.textContent.trim().startsWith(w)); }); })()`;
  const tryField = async (where, words, samples, save) => {
    for (const v of samples) {
      count++;
      const found = await evalJS(`(() => { const e = ${fieldSel(words)}; if (!e) return false; e.scrollIntoView({ block: "center" }); e.focus(); e.select(); return true; })()`);
      if (!found) { bad.push(where + ": no field \"" + words + "\""); return; }
      await b.call("Input.insertText", { text: v });
      await sleep(150);
      const said = await evalJS(`(() => { const e = ${fieldSel(words)}; const b = e.closest("label, .field") || e.parentElement; return [...b.querySelectorAll(".field-error")].filter((x) => x.getClientRects().length).map((x) => x.textContent.trim()).join(" "); })()`);
      if (!said) { bad.push(where + " / " + words + ": \"" + v + "\" - no message"); continue; }
      const blocked = guardState.blocked.length;
      await clickIn(save[0], save[1]);
      await sleep(250);
      // The guard would stop the write; that it was tried at all is the bug.
      if (guardState.blocked.length > blocked) { guardState.blocked.length = blocked; bad.push(where + " / " + words + ": \"" + v + "\" is sent although it is refused on the page"); }
    }
  };
  const closeIt = async () => {
    // Walking away is what a person does with a dialog they give up on.
    await goto("#/agents", 700);
    if (await dialogText()) { bad.push("a dialog stays open over the next page"); await evalJS(`document.querySelector("dialog[open]").close(); true`); }
  };
  await goto("#/runner/" + RUNNER + "/settings", 3000);
  for (const w of ["Keep for", "An approval waits for", "Schedules pause after", "Schedules run at most every"]) {
    const was = await evalJS(`(${fieldSel(w)} || {}).value || ""`);
    await tryField("runner settings", w, ["30", "abc", "1s", "999999h"], ["main", "Save and restart"]);
    await evalJS(`(() => { const e = ${fieldSel(w)}; if (!e) return; e.value = ${JSON.stringify(was)}; e.dispatchEvent(new Event("input", { bubbles: true })); })()`);
  }
  await goto("#/network", 2000);
  if (!(await clickIn("main", "+ Add policy")) && !(await clickIn("main", "+ New policy")) && !(await clickIn("main", "+ Add a policy"))) bad.push("network: no button to add a policy: " + (await evalJS(`[...document.querySelectorAll("main button")].map((x) => x.textContent.trim()).slice(0, 6).join(" | ")`)));
  else {
    await sleep(500);
    await tryField("network policy", "Name", ["Git Hub", "-a"], ["dialog[open]", "Save"]);
    await tryField("network policy", "Hosts", ["https://github.com", "10.0.0.1", "github", "nas.lan:abc"], ["dialog[open]", "Save"]);
    await closeIt();
  }
  await goto("#/models", 2500);
  const conn = await evalJS(`(() => { const x = [...document.querySelectorAll("main button")].find((e) => e.getClientRects().length && /^\\+ .*(onnection|rovider)/.test(e.textContent.trim())); if (!x) return ""; x.click(); return x.textContent.trim(); })()`);
  if (!conn) bad.push("models: no button to add a connection");
  else {
    await sleep(500);
    await tryField("model connection", "URL", ["api.example.com", "https://me:pw@a.example.com", "https://a.example.com?key=1", "https://10.0.0.1"], ["dialog[open]", "Save"]);
    await closeIt();
  }
  await goto("#/devices", 2500);
  await tryField("devices", "Other names", ["mac:7443", "a_b"], ["main", "Save and restart"]);
  await goto("#/runners", 2000);
  if (!(await clickIn("main", "+ Add runner"))) bad.push("runners: no button to add one");
  else {
    await sleep(400);
    if (await visibleText("dialog[open] .field-error")) bad.push("Add a runner opens with an error nobody made");
    await tryField("add a runner", "Name", ["Build Box", "-a"], ["dialog[open]", "Add runner"]);
    // With aliases in ~/.ssh/config the address box waits behind "Other host".
    await evalJS(`(() => { for (const x of document.querySelectorAll("dialog[open] select")) { const o = [...x.options].find((e) => /^Other host/.test(e.textContent)); if (o && x.getClientRects().length) { x.value = o.value; x.dispatchEvent(new Event("change", { bubbles: true })); } } return true; })()`);
    await tryField("add a runner", "Address", ["box:22", "a b", "-oProxyCommand=x"], ["dialog[open]", "Add runner"]);
    await closeIt();
  }
  // The agent's form, on an agent of the check's own with one of everything.
  await putAgent("handover-text", {
    spec: ["a2a:", "  agents:", "    - name: reviewer", "      url: https://agent.example.com/a2a"],
    egress: [{ host: "agent.example.com", port: 443 }],
    perms: ["secrets:", "  - name: handover-none", "    env: HANDOVER_NONE"],
  });
  const kept = (await api("GET", "/api/harnesses/handover-text")).body;
  const pick = (value) => evalJS(`(() => { const r = [...document.querySelectorAll('main input[name="trigger"]')].find((x) => x.value === ${JSON.stringify(value)}); if (!r) return false; r.click(); return true; })()`);
  const saveShut = async (where) => { if (!(await evalJS(`[...document.querySelectorAll("main button, .save-bar button")].filter((x) => x.getClientRects().length && /^Save/.test(x.textContent.trim())).every((x) => x.disabled)`))) bad.push(where + ": Save stays open"); };
  const openForm = async () => { await goto("#/agents", 500); await goto("#/harness/handover-text", 3000); await evalJS(`for (const d of document.querySelectorAll("main details")) d.open = true; true`); await sleep(300); };
  await openForm();
  await tryField("agent form", "Variable", ["1A", "PATH", "A B"], ["main", "Save"]);
  await saveShut("agent form / Variable");
  await openForm();
  await tryField("agent form", "Address (https", ["http://agent.example.com", "agent.example.com", "https://me:pw@agent.example.com"], ["main", "Save"]);
  await saveShut("agent form / Address");
  await openForm();
  if (!(await pick("schedule"))) bad.push("agent form: no schedule to choose");
  await sleep(400);
  await evalJS(`(() => { const x = [...document.querySelectorAll("main select")].find((e) => (e.closest("label")?.textContent || "").trim().startsWith("How often")); if (!x) return false; x.value = "custom"; x.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`);
  await tryField("agent form", "How often", ["every day", "61 * * * *", "* * *"], ["main", "Save"]);
  await saveShut("agent form / How often");
  const cronShot = await shot(b, dir, "forms-text-cron");
  // The field goes away: so must what it held against Save.
  await pick("manual");
  await sleep(1200);
  if (!(await evalJS(`(() => { const e = document.querySelector('main input[name="metadata.description"]'); if (!e) return false; e.focus(); return true; })()`))) bad.push("agent form: gone after the schedule was given up: " + (await evalJS("location.hash")) + " " + (await visibleText("main")).slice(0, 200));
  await b.call("Input.insertText", { text: "x" });
  await sleep(1200);
  if (await evalJS(`[...document.querySelectorAll("main button, .save-bar button")].filter((x) => x.getClientRects().length && /^Save/.test(x.textContent.trim())).every((x) => x.disabled)`)) bad.push("agent form: a bad schedule that was given up still holds Save");
  await openForm();
  await pick("loop");
  await sleep(400);
  await tryField("agent form", "Pause between runs", ["30", "1d", "abc"], ["main", "Save"]);
  await saveShut("agent form / Pause between runs");
  await openForm();
  for (const v of ["https://github.com", "10.0.0.1", "github"]) {
    count++;
    await evalJS(`(() => { const e = document.querySelector('main [aria-label="Host to add"]'); if (!e) return false; e.scrollIntoView({ block: "center" }); e.focus(); e.select(); return true; })()`);
    await b.call("Input.insertText", { text: v });
    await clickIn("main", "Add a host");
    await sleep(250);
    if (!(await visibleText("main .field-error"))) bad.push("agent form / Host to add: \"" + v + "\" - no message");
  }
  if ((await api("GET", "/api/harnesses/handover-text")).body !== kept) bad.push("agent form: the saved agent changed while only refused values were typed");
  const last = await shot(b, dir, "forms-text");
  await api("DELETE", "/api/harnesses/handover-text");
  await goto("#/agents", 800);
  return { verdict: bad.length ? "FAIL" : "PASS", detail: (bad.join("\n") || "refused under the field and never sent") + "\n" + count + " tries", files: [last, cronShot] };
});

// The agent kinds, one model run at a time. Every question has an answer the
// prompt does not contain, so a page that only repeats the question fails.
step("run-plain", async () => {
  await putAgent("handover-plain", { prompt: "What is 17 plus 25? Reply with the number only." });
  const r = await runToEnd("handover-plain");
  const extra = /Working|working|starting|queued/i.test(r.during) ? [] : ["while it ran the page said nothing about it"];
  return verdictOf(r, { want: [/\b42\b/], extra });
});

step("home-start", async () => {
  // The front page's own way: a sentence, Start, a look at what it may do,
  // Start. The first word names the agent, so the guard knows it.
  if (!(await usesFake())) return { verdict: "SKIPPED", detail: "the first model connection of this Control Center is not modelHost:fakePort" };
  return withFake(fromHome);
});

async function fromHome() {
  const bad = [];
  await goto("#/agents", 500);
  await goto("#/", 3000);
  const chips = (await until(async () => { const t = await visibleText(".home-chips"); return /fake\//.test(t) ? t : ""; }, 15000)) || "";
  if (!/fake\/talker-1/.test(chips)) bad.push("the front page does not offer the model that can talk: " + chips.replace(/\n/g, " ").slice(0, 200));
  await evalJS(`document.querySelector(".home-box").focus(); true`);
  await b.call("Input.insertText", { text: "Handover sum: what is 17 plus 25? Reply with the number only." });
  await sleep(400);
  await clickIn(".home-actions", "Start");
  const ask = (await until(dialogText, 10000)) || "";
  const s1 = await shot(b, dir, "home-start");
  if (!/Start "handover/.test(ask)) return { verdict: "FAIL", detail: "Start does not show what will start: " + (ask || (await toast())).slice(0, 200), files: [s1] };
  await clickIn("dialog[open]", "Start");
  // The agent's own page follows its newest run, with or without the job in
  // the address; which run that is, the runner says.
  const at = await until(async () => { const h = await evalJS("location.hash"); return /^#\/agent\/handover-/.test(h) ? h : ""; }, 20000);
  if (!at) return { verdict: "FAIL", detail: "after Start the page stays where it was: " + (await evalJS("location.hash")) + " " + (await toast()), files: [s1, await shot(b, dir, "home-stuck")] };
  const name = decodeURIComponent(at.split("/")[2].split("?")[0]);
  const id = await until(async () => {
    const all = JSON.parse((await api("GET", "/api/jobs")).body || "{}").jobs || [];
    return all.filter((x) => x.harness === name).sort((x, y) => String(y.created).localeCompare(String(x.created)))[0]?.id;
  }, 20000);
  if (!id) return { verdict: "FAIL", detail: "after Start there is no run of " + name + ": " + (await toast()), files: [s1, await shot(b, dir, "home-stuck")] };
  const j = await until(async () => { const x = await getJob(id); return x && (x.state === "waiting" || TERMINAL.has(x.state)) ? x : null; }, 300000, 2000);
  if (!(await until(async () => /\b42\b/.test(await shownAnswer()), 10000))) bad.push("the answer is not on the page: " + (await shownAnswer()).slice(-200) + " (" + (j ? j.state + " " + (j.error || "") : "still busy") + ")");
  const s2 = await shot(b, dir, "home-answer");
  await api("POST", jobPath(id) + (j && j.state === "waiting" ? "/end" : "/cancel"));
  await api("DELETE", "/api/harnesses/" + encodeURIComponent(name));
  return { verdict: bad.length ? "FAIL" : "PASS", detail: (bad.join("\n") || "from a sentence to its answer") + "\njob " + id, files: [s1, s2] };
}

step("run-tools", async () => {
  // Both kinds of tool: curl is in the image, jq is fetched on demand.
  await putAgent("handover-tools", { perms: ["tools:", "  install: [curl, jq]"],
    prompt: "Use the Bash tool to run exactly:\n\necho '{\"n\":[20,22]}' | jq '.n|add' && curl --version | head -1 | cut -d' ' -f1,2\n\nReport both output lines exactly." });
  const r = await runToEnd("handover-tools");
  const line = r.console.split("\n").find((l) => l.startsWith("HCC-TOOLS-ERROR"));
  const extra = line ? ["the tools did not install: " + line.slice(0, 200)] : [];
  if (line && !/tools could not be installed/i.test(r.page)) extra.push("and the page does not say so: " + (r.job.error || "no reason"));
  return verdictOf(r, { want: [/\b42\b/, /curl \d+\.\d+/], extra });
});

step("base-add", async () => {
  // The second base (ADR-0035), added the way a person does it: from the
  // runner's row, through the question, to a second row that is ready.
  if (!flags.has("slow")) return { verdict: "SKIPPED", detail: "no --slow (a build takes minutes)" };
  const bad = [], WOLFI = "claude-code-wolfi";
  const info = async () => JSON.parse((await api("GET", "/api/runners/" + encodeURIComponent(RUNNER))).body).status || {};
  const before = await info();
  if ((before.images || []).includes(WOLFI)) return { verdict: "SKIPPED", detail: RUNNER + " has it already" };
  await goto("#/harnesses/claude-code/versions", 4000);
  const rowOf = (base) => `[...document.querySelectorAll("main table tr")].find((x) => x.getClientRects().length && x.innerText.trim().startsWith(${JSON.stringify(RUNNER)}) && x.innerText.includes("Wolfi (glibc)") === ${base})`;
  await evalJS(`(() => { const r = ${rowOf(false)}; const m = r && [...r.querySelectorAll("button")].find((x) => (x.getAttribute("aria-label") || "").startsWith("More for")); if (m) m.click(); return true; })()`);
  await sleep(300);
  if (!(await evalJS(`(() => { const x = [...document.querySelectorAll(".row-menu-item")].find((e) => e.textContent.trim().startsWith("Add Wolfi (glibc)")); if (!x || x.disabled) return false; x.click(); return true; })()`))) return { verdict: "FAIL", detail: "the row's menu does not offer the base" };
  const q = (await until(dialogText, 5000)) || "";
  if (!/no agent changes until you choose it/.test(q)) bad.push("the question does not say what adding does: " + q.slice(0, 200));
  const s0 = await shot(b, dir, "base-question");
  await clickIn("dialog[open]", "Add it");
  const row = () => evalJS(`(() => { const r = ${rowOf(true)}; return r ? r.innerText.replace(/\\s+/g, " ").trim() : ""; })()`);
  if (!(await until(async () => /building/.test(await row()), 10000))) bad.push("the build is not to be seen: " + (await row()) + " " + (await toast()));
  const s1 = await shot(b, dir, "base-building");
  if (!(await until(async () => { const t = await row(); return t && !/building|waiting/.test(t); }, 45 * 60000, 3000))) bad.push("it did not end in 45 minutes");
  await sleep(2500);
  const t = await row(), after = await info();
  if (!/ready/.test(t)) bad.push("the row reads: " + t);
  if (!(after.images || []).includes(WOLFI)) bad.push("the runner does not report the image");
  const v = (x) => (((x.harnesses || {})["claude-code"] || [{}])[0]).version;
  if (v(before) !== v(after)) bad.push("the default image moved from " + v(before) + " to " + v(after));
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "a second image beside the first, without a restart", files: [s0, s1, await shot(b, dir, "base-added")] };
});

step("run-wolfi", async () => {
  // An agent on glibc, with a tool of that base: Python says which C library
  // it runs on, and no other image can say this one.
  const st = JSON.parse((await api("GET", "/api/runners/" + encodeURIComponent(RUNNER))).body).status || {};
  if (!(st.images || []).includes("claude-code-wolfi")) return { verdict: "SKIPPED", detail: RUNNER + " has no Wolfi image (base-add makes one)" };
  await putAgent("handover-wolfi", { sandbox: ["    base: wolfi"], perms: ["tools:", "  install: [python3]"],
    prompt: "Use the Bash tool to run exactly:\n\npython3 -c \"import platform; print(platform.libc_ver()[0].upper(), 6*7)\"\n\nReport exactly what it printed." });
  const extra = [];
  await goto("#/agent/handover-wolfi/settings", 3500);
  const chosen = await evalJS(`(() => { const x = document.querySelector('main select[name="spec.sandbox.base"]'); return x && x.getClientRects().length ? x.options[x.selectedIndex].textContent : ""; })()`);
  if (chosen !== "Wolfi (glibc)") extra.push("the form shows the base as \"" + chosen + "\"");
  const r = await runToEnd("handover-wolfi");
  const line = r.console.split("\n").find((l) => l.startsWith("HCC-TOOLS-ERROR"));
  if (line) extra.push("the tools did not install: " + line.slice(0, 200));
  return verdictOf(r, { want: [/GLIBC 42/], extra });
});

step("base-default", async () => {
  // The harness gives the base to an agent that names none, set on its page;
  // whatever stood there before comes back.
  const st = JSON.parse((await api("GET", "/api/runners/" + encodeURIComponent(RUNNER))).body).status || {};
  if (!(st.images || []).includes("claude-code-wolfi")) return { verdict: "SKIPPED", detail: RUNNER + " has no Wolfi image" };
  const mine = async () => JSON.parse((await api("GET", "/api/harness-catalog")).body).harnesses.find((x) => x.name === "claude-code");
  const was = await mine();
  const back = { thinkingTokens: was.thinkingTokens, maxOutputTokens: was.maxOutputTokens, maxTurns: was.maxTurns, effort: was.effort, base: was.base || "" };
  const extra = [];
  try {
    await goto("#/harnesses/claude-code/settings", 3500);
    const set = await evalJS(`(() => { const x = [...document.querySelectorAll("main select")].find((e) => e.getClientRects().length && [...e.options].some((o) => o.textContent === "Wolfi (glibc)")); if (!x) return false; x.value = "wolfi"; x.dispatchEvent(new Event("change", { bubbles: true })); return true; })()`);
    if (!set) return { verdict: "FAIL", detail: "the harness page offers no base" };
    await clickIn("main, .save-bar", "Save");
    if (!(await until(async () => (await mine()).base === "wolfi", 6000))) return { verdict: "FAIL", detail: "Save did not keep the base: " + (await toast()) };
    await putAgent("handover-given", { perms: ["tools:", "  install: [python3]"],
      prompt: "Use the Bash tool to run exactly:\n\npython3 -c \"import platform; print(platform.libc_ver()[0].upper(), 6*7)\"\n\nReport exactly what it printed." });
    await goto("#/agent/handover-given/settings", 3500);
    if (!/use harness \(Wolfi \(glibc\)\)/.test(await evalJS(`[...document.querySelectorAll('main select[name="spec.sandbox.base"] option')].map((o) => o.textContent).join("|")`))) extra.push("the agent's form does not say what the harness gives");
    return verdictOf(await runToEnd("handover-given"), { want: [/GLIBC 42/], extra });
  } finally {
    await api("PUT", "/api/harness-catalog/claude-code", back);
  }
});

step("base-remove", async () => {
  // And away again, from its own row: the default image and its agents stay.
  if (!flags.has("slow")) return { verdict: "SKIPPED", detail: "no --slow (base-add builds what this removes)" };
  const bad = [], WOLFI = "claude-code-wolfi";
  const st = async () => JSON.parse((await api("GET", "/api/runners/" + encodeURIComponent(RUNNER))).body).status || {};
  if (!(((await st()).removableImages) || []).includes(WOLFI)) return { verdict: "SKIPPED", detail: RUNNER + " has no base to remove" };
  await goto("#/harnesses/claude-code/versions", 4000);
  const row = `[...document.querySelectorAll("main table tr")].find((x) => x.getClientRects().length && x.innerText.trim().startsWith(${JSON.stringify(RUNNER)}) && x.innerText.includes("Wolfi (glibc)"))`;
  await evalJS(`(() => { const r = ${row}; const m = r && [...r.querySelectorAll("button")].find((x) => (x.getAttribute("aria-label") || "").startsWith("More for")); if (m) m.click(); return true; })()`);
  await sleep(300);
  if (!(await evalJS(`(() => { const x = [...document.querySelectorAll(".row-menu-item")].find((e) => e.textContent.trim().startsWith("Remove Wolfi (glibc)")); if (!x || x.disabled) return false; x.click(); return true; })()`))) return { verdict: "FAIL", detail: "the row's menu does not offer to remove it" };
  const q = (await until(dialogText, 5000)) || "";
  if (!/No agent uses it|handover-wolfi/.test(q)) bad.push("the question does not say who uses it: " + q.slice(0, 200));
  const s1 = await shot(b, dir, "base-remove");
  await clickIn("dialog[open]", "Remove it");
  if (!(await until(async () => !(await evalJS(`!!${row}`)), 20000))) bad.push("the row stays: " + (await toast()));
  const after = await st();
  if ((after.images || []).includes(WOLFI)) bad.push("the runner still has the image");
  if (!(after.images || []).includes("claude-code")) bad.push("the default image is gone");
  if (!(after.addableImages || []).includes(WOLFI)) bad.push("it cannot be added again");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "asked, removed, and can be added again", files: [s1, await shot(b, dir, "base-removed")] };
});

step("run-effort", async () => {
  await putAgent("handover-effort", { modelLines: ["    effort: high"],
    prompt: "Use the Bash tool to run:\n\nprintenv CLAUDE_CODE_EFFORT_LEVEL | tr a-z A-Z\n\nReport exactly what it printed." });
  return verdictOf(await runToEnd("handover-effort"), { want: [/HIGH/] });
});

step("run-maxturns", async () => {
  await putAgent("handover-turns", { spec: ["budget:", "  maxTurns: 2"],
    prompt: "Do these as three separate Bash tool calls, one after the other, never combined: echo $((40+1)); echo $((40+2)); echo $((40+3)). Then report the three numbers." });
  const r = await runToEnd("handover-turns");
  const extra = [];
  if (r.job.limit !== "turns") extra.push("the limit is " + JSON.stringify(r.job.limit || "") + ", want turns");
  if (!/2 agent turns/.test(r.page)) extra.push("the page does not name the limit it hit");
  // What it did before the stop is not in a one-shot run's console; the page
  // must at least say that there is no answer, and what a turn is.
  if (!/stopped before it gave an answer/.test(r.page)) extra.push("the page does not say that the run was stopped before an answer");
  if (/Error: Reached max turns/.test(r.answer)) extra.push("the program's own error stands there as the answer");
  if (!/each tool call is a turn/i.test(r.page)) extra.push("the page does not say what a turn is");
  return verdictOf(r, { state: "over_budget", extra });
});

step("run-session", async () => {
  await putAgent("handover-session", { spec: ["session:", "  idleTimeout: 10m"], prompt: "Answer every message as briefly as you can, then wait for the next one. First: what is 30 plus 3?" });
  const id = (await startRun("handover-session")).id;
  const waits = () => until(async () => { const j = await getJob(id); return j && (j.state === "waiting" || TERMINAL.has(j.state)) ? j : null; }, 600000, 2000);
  const bad = [];
  const expectOnPage = async (re, what) => {
    const j = await waits();
    if (!j || j.state !== "waiting") { bad.push(what + ": the session is " + (j ? j.state + " " + (j.error || "") : "still busy")); return false; }
    if (!(await until(async () => re.test(await shownAnswer()), 10000))) bad.push(what + ": the page shows no " + re + ": " + (await shownAnswer()).slice(-160));
    return true;
  };
  const send = async (text) => {
    await evalJS(`(() => { const t = [...document.querySelectorAll("form.session-send textarea")].find((e) => e.offsetParent !== null); if (!t) return false; t.focus(); return true; })()`);
    await b.call("Input.insertText", { text });
    if (!(await clickIn("form.session-send", "Send"))) { bad.push("no Send button for: " + text); return false; }
    await sleep(3000);
    return true;
  };
  if (await expectOnPage(/\b33\b/, "the first answer") && await send("What is 17 plus 25?") && await expectOnPage(/\b42\b/, "the second answer") &&
      await send("And 50 plus 5?")) await expectOnPage(/\b55\b/, "the third answer");
  const s1 = await shot(b, dir, "run-session");
  if (!(await clickIn("main", "End session"))) bad.push("no End session button");
  else { await until(dialogText, 4000); (await clickIn("dialog[open]", "Yes")) || (await clickIn("dialog[open]", "End now (stops it at once, keeps what it has)")); }
  const end = await until(async () => { const j = await getJob(id); return j && TERMINAL.has(j.state) ? j : null; }, 60000, 1000);
  if (!end) { bad.push("End session did not end it"); await api("POST", jobPath(id) + "/cancel"); }
  // A finished session is a record: its words stay, and Run now is back.
  await goto("#/agent/handover-session/" + RUNNER + "/" + id + "/conversation", 3000);
  const record = await shownAnswer();
  for (const re of [/\b33\b/, /\b42\b/]) if (!re.test(record)) bad.push("after End the record lost " + re);
  if (!(await until(() => evalJS(`[...document.querySelectorAll("main button")].some((x) => x.offsetParent && !x.disabled && x.textContent.trim() === "Run now")`), 10000))) bad.push("after End there is no Run now");
  const s2 = await shot(b, dir, "run-session-ended");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: (bad.length ? bad.join("\n") : "three answers on the page, End works, the record keeps them") + "\njob " + id, files: [s1, s2] };
});

step("run-schedule", async () => {
  // Far enough away that it never fires during a check; it is deleted again.
  const list = async () => ((JSON.parse((await api("GET", "/api/schedules")).body || "{}").schedules) || []).filter((x) => x.harness === "handover-schedule");
  const clear = async () => { for (const x of await list()) await api("DELETE", "/api/runners/" + encodeURIComponent(x.runner) + "/schedules/" + encodeURIComponent(x.id)); };
  await clear(); // what an aborted check left behind
  await putAgent("handover-schedule", { spec: ["trigger:", "  schedule: \"0 3 1 1 *\""], prompt: "Say hello." });
  await goto("#/agent/handover-schedule");
  const bad = [];
  if (!(await until(() => clickIn("main", "Start schedule…"), 10000))) return { verdict: "FAIL", detail: "no \"Start schedule…\" on the agent page", files: [await shot(b, dir, "schedule-start")] };
  await pickRunner();
  if (!(await until(() => clickIn("dialog[open]", "Add schedule"), 8000))) bad.push("\"Start schedule\u2026\" does not lead to the confirmation: " + ((await dialogText()) || (await toast()) || (await visibleText("main"))).slice(0, 200));
  const s = await shot(b, dir, "schedule-start");
  if (!bad.length) {
    if (!(await until(async () => (await list()).length, 10000))) bad.push("no schedule was added");
    else if ((await list()).length !== 1) bad.push((await list()).length + " schedules were added, want 1");
    await goto("#/schedules", 2000);
    if (!/handover-schedule/.test(await visibleText("main"))) bad.push("the Schedules page does not list it");
    // Pressing it again says that there is one already.
    await goto("#/agent/handover-schedule", 2500);
    await clickIn("main", "Start schedule\u2026");
    await pickRunner();
    if (!/scheduled already/.test((await until(dialogText, 8000)) || "")) bad.push("a second schedule is added without a word about the first");
    await clickIn("dialog[open]", "Cancel");
  }
  const s2 = await shot(b, dir, "schedules");
  await clear();
  if ((await list()).length) bad.push("the schedule could not be deleted");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "started from the agent page, listed, deleted", files: [s, s2] };
});

step("run-mcp", async () => {
  if (!cfg.mcpServer) return { verdict: "SKIPPED", detail: "no mcpServer in " + cfgPath };
  const spec = ["mcp:", "  servers:", "    - name: " + cfg.mcpServer];
  const egress = [];
  if (cfg.mcpPlugin) spec.push("      plugin: " + cfg.mcpPlugin);
  if (cfg.mcpUrl) {
    spec.push("      url: " + cfg.mcpUrl);
    if (cfg.mcpCredential) spec.push("      credential: " + cfg.mcpCredential);
    const u = new URL(cfg.mcpUrl);
    egress.push({ host: u.hostname, port: u.port || 443 });
  }
  await putAgent("handover-mcp", { spec, egress, perms: cfg.mcpCredential ? ["  - " + cfg.mcpCredential] : [], prompt: cfg.mcpPrompt || "List the names of the tools the MCP server " + cfg.mcpServer + " offers you." });
  return verdictOf(await runToEnd("handover-mcp"), { want: [new RegExp(cfg.mcpExpect || "\\S")] });
});

step("two-runners", async () => {
  if (!cfg.secondRunner) return { verdict: "SKIPPED", detail: "no secondRunner in " + cfgPath };
  const bad = [], agent = "handover-two";
  await putAgent(agent, { prompt: "Say hello." });
  const open = async () => { await goto("#/agent/" + agent, 2500); await clickIn("main", "Run now"); return (await until(dialogText, 8000)) || ""; };
  const q = await open();
  for (const w of [RUNNER, cfg.secondRunner, "Cancel"]) if (!q.split("\n").includes(w)) bad.push("the question does not offer " + w + ": " + q.replace(/\s+/g, " ").slice(0, 160));
  const s = await shot(b, dir, "which-runner");
  await clickIn("dialog[open]", "Cancel");
  await sleep(1200);
  if (await dialogText()) bad.push("Cancel leads on to another dialog");
  await open();
  await clickIn("dialog[open]", cfg.secondRunner);
  await sleep(1500);
  const next = await dialogText();
  if (!new RegExp("on " + cfg.secondRunner + "\\?").test(next)) bad.push("the picked runner is not the one asked about: " + next.slice(0, 120));
  await clickIn("dialog[open]", "Cancel");
  const r = await api("GET", "/api/jobs");
  if ((JSON.parse(r.body).jobs || []).some((j) => j.harness === agent)) bad.push("something started without a yes");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "Run now asks which of the two, Cancel starts nothing", files: [s] };
});

step("unsaved-run", async () => {
  // Run now with a changed Settings tab: the page asks which version, and
  // each answer does what it says.
  const bad = [], agent = "handover-unsaved", files = [];
  const text = async () => JSON.parse((await api("GET", "/api/harnesses/" + agent)).body).yaml || "";
  const change = async (field, v) => {
    await goto("#/agent/" + agent + "/settings", 2500);
    await evalJS(`for (const d of document.querySelectorAll("main details")) d.open = true; true`);
    await evalJS(`(() => { const e = document.querySelector('input[name="${field}"]'); e.scrollIntoView({ block: "center" }); e.focus(); e.select(); return true; })()`);
    await b.call("Input.insertText", { text: v });
    await sleep(400);
    await clickIn("main", "Run now");
    return (await until(dialogText, 8000)) || "";
  };
  await putAgent(agent, { prompt: "Say hello." });
  const q = await change("metadata.description", "not kept");
  files.push(await shot(b, dir, "unsaved-run"));
  for (const w of ["Save and run", "Run the saved version", "Cancel"]) if (!q.split("\n").includes(w)) bad.push("the question does not offer \"" + w + "\": " + q.replace(/\s+/g, " ").slice(0, 200));
  await clickIn("dialog[open]", "Cancel");
  await sleep(800);
  if ((await evalJS(`(document.querySelector('input[name="metadata.description"]') || {}).value`)) !== "not kept") bad.push("Cancel throws the typed change away");
  if (/not kept/.test(await text())) bad.push("Cancel saved the change");
  await clickIn("main", "Run now");
  await until(dialogText, 8000);
  await clickIn("dialog[open]", "Save and run");
  const next = await until(async () => { const t = await dialogText(); return t && !/Save and run/.test(t) ? t : ""; }, 10000);
  if (!/not kept/.test(await text())) bad.push("Save and run did not save");
  if (!next) bad.push("Save and run does not go on to the start: " + (await toast()));
  await clickIn("dialog[open]", "Cancel");
  await sleep(500);
  // A field that cannot be saved leaves only the saved version.
  const q2 = await change("spec.budget.maxTurns", "e");
  if (q2.split("\n").includes("Save and run")) bad.push("saving is offered though a field is wrong");
  if (!q2) bad.push("with a wrong field Run now asks nothing");
  await clickIn("dialog[open]", "Cancel");
  await sleep(400);
  if ((await jobsOf(agent)).length) bad.push("something started without a yes");
  // Leave without the question about unsaved changes.
  await evalJS("window.onbeforeunload = null; true");
  await goto("#/agents", 1200);
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "it asks; Cancel keeps the text, Save and run saves, a wrong field cannot be saved", files };
});

step("activity", async () => {
  // What was just done stands on the Activity page in words, without a reload,
  // and nothing typed into a prompt does.
  const bad = [], mark = "PROMPT-" + Date.now();
  // Come from the foot of a long page: the next one starts at its top.
  await goto("#/account-preferences", 2000);
  await evalJS("document.scrollingElement.scrollTop = 99999; true");
  await goto("#/activity", 2500);
  if (await evalJS("document.scrollingElement.scrollTop > 0")) bad.push("the page opens scrolled down");
  await evalJS("window.__handoverMark = 1; true");
  await putAgent("handover-activity", { prompt: "Say " + mark });
  const main = () => visibleText("main");
  if (!(await until(async () => /Saved an agent: handover-activity\./.test(await main()), 8000))) bad.push("saving an agent does not show: " + (await main()).slice(0, 300));
  await api("DELETE", "/api/harnesses/handover-activity");
  if (!(await until(async () => /Deleted an agent: handover-activity\./.test(await main()), 8000))) bad.push("deleting it does not show");
  const s1 = await shot(b, dir, "activity");
  if (!(await evalJS("window.__handoverMark === 1"))) bad.push("the page was reloaded on the way");
  const rows = await evalJS(`[...document.querySelectorAll("main tr.row")].map((r) => r.innerText).join("\\n")`);
  if (/\b(GET|POST|PUT|DELETE) \//.test(rows)) bad.push("a row speaks in addresses: " + rows.match(/.*\b(GET|POST|PUT|DELETE) \/.*/)[0].slice(0, 160));
  const all = (await api("GET", "/api/activity?after=0&limit=10000&poll=1")).body;
  if (all.includes(mark)) bad.push("a prompt is in the log");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "saved and deleted, both told in words and without a reload", files: [s1] };
});

step("activity-runner", async () => {
  // What the runner and its agent did stands there while it happens: the run
  // starts once, the refused host is named and counted, and the end comes last.
  const bad = [], name = "handover-refused", host = "evil.example.org";
  await putAgent(name, { perms: ["tools:", "  install: [curl]"],
    prompt: "Run exactly this with the Bash tool, then say done: for i in 1 2 3 4; do curl -sS -m 5 https://" + host + " ; done ; sleep 6 ; true" });
  await goto("#/activity", 1500);
  await evalJS("window.__handoverMark = 1; true");
  const id = (await startRun(name)).id;
  await goto("#/activity", 1500);
  const rows = async () => JSON.parse(await evalJS(`JSON.stringify([...document.querySelectorAll("main tr.row")].map((r) => r.innerText.replace(/\\s+/g, " ")))`)).filter((r) => r.includes(name));
  const during = await until(async () => { const r = await rows(); return r.some((x) => x.includes("was refused " + host)) && !r.some((x) => /finished on|failed on/.test(x)) ? r : null; }, 240000, 1000);
  if (!during) bad.push("the refusal does not show while the agent works");
  const job = await until(async () => { const j = await getJob(id); return j && TERMINAL.has(j.state) ? j : null; }, 240000, 1000);
  await until(async () => (await rows()).some((x) => x.includes(name + " finished on")), 10000);
  const all = await rows(), s1 = await shot(b, dir, "activity-runner");
  if (!job || job.state !== "succeeded") bad.push("the run ended as " + (job && job.state));
  if (all.filter((x) => /Started a run|started on/.test(x)).length !== 1) bad.push("the start is told " + all.filter((x) => /Started a run|started on/.test(x)).length + " times");
  if (!all.some((x) => x.includes(host + ":443: not on the agent's list. 3 times"))) bad.push("three more tries are not counted: " + all.filter((x) => x.includes(host)).join(" / "));
  if (!all.length || !all[0].includes(name + " finished on")) bad.push("the end is not the last word: " + all[0]);
  if (all.some((x) => /job-[0-9a-f]{16}/.test(x))) bad.push("a row speaks in job numbers");
  // Export hands over exactly what the search left on the list. The file is
  // caught on its way out: nothing is saved to the person's downloads.
  await evalJS(`(() => { window.__blob = null; const make = URL.createObjectURL; URL.createObjectURL = (x) => { window.__blob = x; return make.call(URL, x); };
    const click = HTMLAnchorElement.prototype.click; HTMLAnchorElement.prototype.click = function () { if (this.download) window.__file = this.download; else click.call(this); };
    const i = document.querySelector("main input[type=search], main input[placeholder^=Search]"); i.value = ${JSON.stringify(host)}; i.dispatchEvent(new Event("input", { bubbles: true })); return true; })()`);
  await sleep(800);
  await evalJS(`document.querySelector(".activity-export").click(); true`);
  await sleep(500);
  const file = String(await evalJS(`window.__blob ? window.__blob.text() : ""`, true)).trim().split("\n").filter(Boolean).map((l) => { try { return JSON.parse(l); } catch { return {}; } });
  if (!file.length || !file.every((e) => String(e.sentence).includes(host))) bad.push("the export is not what the search left: " + file.length + " lines");
  if (!/^hcc-activity-\d{4}-\d\d-\d\d\.jsonl$/.test(String(await evalJS("window.__file")))) bad.push("the export's name is " + (await evalJS("window.__file")));
  if (!(await evalJS("window.__handoverMark === 1"))) bad.push("the page was reloaded on the way");
  // The agent page's own tab tells the same run, and only that one.
  await goto("#/agent/" + name + "/" + RUNNER + "/" + id + "/activity", 2500);
  const tab = await until(async () => { const t = await evalJS(`document.querySelector("main").innerText`); return /This run has ended\./.test(t) && t.includes(name + " finished on") ? t : null; }, 10000);
  if (!tab || !tab.includes("was refused " + host)) bad.push("the Activity tab does not tell the run");
  const s2 = await shot(b, dir, "activity-tab");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "started once, refused while it ran, counted, finished last; exported " + file.length + "; told in its tab\njob " + id, files: [s1, s2] };
});

step("missed-reads", async () => {
  // A Control Center or a runner that is silent for a moment: what a page
  // showed stays, and it goes on by itself afterwards.
  const bad = [], agent = (await jobsOf("handover-plain")).length ? "handover-plain" : "";
  if (!agent) return { verdict: "SKIPPED", detail: "needs a run of handover-plain (run-plain)" };
  // Home and the activity list show the newest only: their own first entry it is.
  const first = { "#/": ".home-recent-list a", "#/activity": ".activity-what span" };
  const pages = [["#/", ""], ["#/agents", agent], ["#/runs", agent], ["#/agent/" + agent, "finished"], ["#/agent/" + agent + "/runs", "finished"],
    ["#/runners", RUNNER], ["#/runner/" + RUNNER, RUNNER], ["#/dashboard", RUNNER], ["#/activity", ""], ["#/harnesses/claude-code/versions", RUNNER]];
  const files = [];
  for (const [at, given] of pages) {
    await goto(at, 3500);
    const want = given || (await until(() => evalJS(`(document.querySelector(${JSON.stringify(first[at])}) || {}).textContent || ""`), 8000));
    if (!want) { bad.push(at + ": shows no entry to begin with"); continue; }
    const has = async () => (await visibleText("main")).includes(want);
    if (!(await until(has, 8000))) { bad.push(at + ": does not show " + want + " to begin with"); continue; }
    const rows = () => evalJS(`[...document.querySelectorAll("main tbody tr")].filter((e) => e.getClientRects().length).length`);
    const before = await rows();
    await b.call("Network.setBlockedURLs", { urls: ["*/api/*"] });
    try {
      for (let i = 0; i < 9; i++) {
        await sleep(1000);
        if (!(await has())) { bad.push(at + ": " + want + " is gone after " + (i + 1) + " s without answers"); files.push(await shot(b, dir, "missed-" + files.length)); break; }
      }
      if (before > 0 && (await rows()) === 0) bad.push(at + ": the table went empty without answers");
    } finally {
      await b.call("Network.setBlockedURLs", { urls: [] });
    }
    await sleep(6500);
    if (!(await has())) bad.push(at + ": did not come back");
    if (/no runs yet|no agents yet|is not a runner here/i.test(await visibleText("main"))) bad.push(at + ": calls the list empty afterwards");
  }
  watch.problems.splice(0);
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || pages.length + " pages keep what they show through 9 s of silence and go on", files };
});

step("signin-end", async () => {
  // A sign-in that ends while a page is open: every page puts the sign-in card
  // up by itself, and nothing goes on asking behind it.
  const bad = [], shots = [];
  // Counted in the page itself: another forgotten tab may knock here too.
  const asked = (since) => evalJS(`performance.getEntriesByType("resource").filter((e) => e.startTime > ${since} && e.name.includes("/api/")).length`);
  for (const at of ["#/agents", "#/runs", "#/runners", "#/dashboard", "#/activity", "#/schedules"]) {
    await goto(at, 1500);
    await evalJS("performance.setResourceTimingBufferSize(5000); true");
    await api("POST", "/api/signout");
    if (!(await until(async () => evalJS('!!document.querySelector("main.signin")'), 9000))) {
      bad.push(at + ": the sign-in card does not come: " + (await visibleText("body")).slice(0, 120));
    }
    if (at === "#/activity") shots.push(await shot(b, dir, "signin-end"));
    await sleep(1000);
    const from = await evalJS("performance.now()");
    await sleep(9000);
    const n = await asked(from);
    if (n > 0) bad.push(at + ": " + n + " requests in 9 s behind the sign-in card");
    await b.call("Page.navigate", { url: loginURL });
    await sleep(1500);
    if (!(await until(async () => /Runners/.test(await visibleText("body")), 15000))) throw new Error("the page does not come back with the login link");
  }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "six pages ask for the sign-in and go quiet", files: shots };
});

step("device", async () => {
  // A paired phone: it pairs with the code, reads every page, steers, and is
  // offered nothing the remote listener would refuse.
  if (!cfg.remoteUrl) return { verdict: "SKIPPED", detail: "no remoteUrl in " + cfgPath };
  // The listener's certificate comes from the CC's own CA, which this browser
  // does not know. Not checking it is fine on this machine's loopback and
  // nowhere else: anything between would read the pairing code.
  if (!/^https:\/\/(127\.0\.0\.1|\[::1\]|localhost):\d+$/.test(cfg.remoteUrl)) return { verdict: "FAIL", detail: "remoteUrl must be an https address on this machine's loopback" };
  const bad = [], name = "handover-phone", files = [];
  await putAgent("handover-probe");
  const drop = async () => { for (const d of JSON.parse((await api("GET", "/api/devices")).body || "[]").devices || JSON.parse((await api("GET", "/api/devices")).body || "[]")) if (d.name === name) await api("DELETE", "/api/devices/" + name); };
  await drop();
  const pc = await api("POST", "/api/remote/paircode", {});
  if (pc.status !== 200) return { verdict: "FAIL", detail: "no pairing code: " + pc.status + " " + pc.body.slice(0, 160) };
  const code = JSON.parse(pc.body).code;
  rep.secrets.push(code);
  await b.call("Security.enable");
  await b.call("Security.setIgnoreCertificateErrors", { ignore: true });
  await b.call("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
  try {
    await b.call("Page.navigate", { url: cfg.remoteUrl + "/pair" });
    await until(() => evalJS(`document.readyState === "complete" && !!document.getElementById("pair-code")`), 10000);
    const fill = async (id, text) => { await evalJS(`document.getElementById(${JSON.stringify(id)}).focus(); true`); await b.call("Input.insertText", { text }); };
    await fill("pair-code", "WRONGCDE");
    await fill("pair-name", name);
    await evalJS(`document.getElementById("pair-go").click(); true`);
    await sleep(1500);
    if (!(await evalJS(`document.getElementById("pair-msg").textContent.length > 5 && !document.getElementById("pair-go").disabled`))) bad.push("a wrong code is refused without a word");
    await evalJS(`document.getElementById("pair-code").value = ""; true`);
    await fill("pair-code", code);
    await evalJS(`document.getElementById("pair-go").click(); true`);
    if (!(await until(() => evalJS(`location.pathname === "/" && !!document.querySelector("main") && document.querySelector("main").innerText.trim().length > 20`), 12000))) return { verdict: "FAIL", detail: "the device did not get in: " + (await visibleText("body")).slice(0, 200), files: [await shot(b, dir, "device-pair")] };
    watch.problems.splice(0);
    for (const at of ["#/", "#/agents", "#/agent/handover-probe", "#/runs", "#/schedules", "#/runners", "#/runner/" + RUNNER, "#/harnesses", "#/harnesses/claude-code", "#/harnesses/claude-code/versions", "#/models", "#/mcp-servers", "#/network", "#/credentials", "#/tools", "#/dashboard", "#/account-preferences", "#/new"]) {
      await goto(at, 1800);
      for (const w of await look()) bad.push("device, " + at + ": " + w);
      const offers = await evalJS(`[...document.querySelectorAll("main button, main a.button")].filter((e) => e.getClientRects().length && !e.disabled).map((e) => e.textContent.trim()).filter((t) => /^(Save|Delete|\\+ |Add |New agent|Update|Rebuild|Roll back|Install|Remove|Set up|retry|update$)/.test(t))`);
      // Preferences are the device owner's own.
      if (offers.length && at !== "#/account-preferences") bad.push("device, " + at + ": offers " + [...new Set(offers)].join(", ") + ", which the listener refuses");
      for (const p of watch.problems.splice(0).slice(0, 2)) bad.push("device, " + at + ": " + p.text.replace(/\s+/g, " ").slice(0, 180));
    }
    await goto("#/agent/handover-probe", 2500);
    files.push(await shot(b, dir, "device-agent"));
    if (!(await evalJS(`[...document.querySelectorAll("main button")].some((x) => x.getClientRects().length && x.textContent.trim() === "Run now")`))) bad.push("a device cannot start an agent");
  } finally {
    await b.call("Security.setIgnoreCertificateErrors", { ignore: false });
    await b.call("Emulation.clearDeviceMetricsOverride");
    await b.call("Page.navigate", { url: base + "/#/agents" });
    await until(() => evalJS(`!!document.querySelector("h1")`), 10000);
    await sleep(1000);
    await drop();
  }
  watch.problems.splice(0);
  return { verdict: bad.length ? "FAIL" : "PASS", detail: [...new Set(bad)].join("\n") || "paired with the code, every page reads on a phone, nothing offered that would be refused", files };
});

step("versions-rebuild", async () => (flags.has("slow") ? updateOf(RUNNER, true)
  : { verdict: "SKIPPED", detail: "no --slow (a rebuild takes minutes)" }));
step("versions-ssh", async () => (!flags.has("ssh-update") ? { verdict: "SKIPPED", detail: "no --ssh-update" }
  : !cfg.sshRunner ? { verdict: "SKIPPED", detail: "no sshRunner in " + cfgPath } : updateOf(cfg.sshRunner, false)));

// updateOf updates the harness on one runner from its row (or builds the same
// version again) and follows it to its end without a reload.
async function updateOf(R, rebuild) {
  const bad = [];
  const info = async () => JSON.parse((await api("GET", "/api/runners/" + encodeURIComponent(R))).body);
  const has = async () => ((((await info()).status || {}).harnesses || {})["claude-code"] || [{}])[0].version || "";
  const logged = async () => ((await info()).status.harnessUpdateEvents || []).length;
  const was = await has(), lines = await logged();
  await goto("#/harnesses/claude-code/versions", 4000);
  // A mark a reload would wipe: everything below has to happen without one.
  await evalJS("window.__handoverMark = 1; true");
  const row = () => evalJS(`(() => { const r = [...document.querySelectorAll("main table tr")].find((x) => x.getClientRects().length && x.innerText.trim().startsWith(${JSON.stringify(R)})); return r ? r.innerText.replace(/\\s+/g, " ") : ""; })()`);
  const press = (sel, words) => evalJS(`(() => { const r = [...document.querySelectorAll("main table tr")].find((x) => x.getClientRects().length && x.innerText.trim().startsWith(${JSON.stringify(R)})); const e = r && [...r.querySelectorAll(${JSON.stringify(sel)})].find((x) => new RegExp(${JSON.stringify(words)}).test(x.textContent + (x.getAttribute("aria-label") || ""))); if (!e || e.disabled) return false; e.click(); return true; })()`);
  const newest = ((await visibleText("main")).match(/Newest release: (\S+)/) || [])[1] || "";
  let want = newest;
  if (rebuild || !(await press("button.update-pill", "update|retry"))) {
    // Already on the newest: build the same version again.
    want = was;
    await press("button", "More for");
    await sleep(300);
    if (!(await evalJS(`(() => { const x = [...document.querySelectorAll(".row-menu-item")].find((e) => e.textContent.trim().startsWith("Rebuild")); if (!x || x.disabled) return false; x.click(); return true; })()`))) return { verdict: "FAIL", detail: "the row offers neither an update nor a rebuild: " + (await row()) };
  }
  if (!(await until(async () => /building|waiting/.test(await row()), 8000))) bad.push("the row does not show the update it started: " + (await row()) + " " + (await toast()));
  if (await evalJS(`(() => { const r = [...document.querySelectorAll("main table tr")].find((x) => x.getClientRects().length && x.innerText.trim().startsWith(${JSON.stringify(R)})); return !!(r && r.querySelector("button.update-pill")); })()`)) bad.push("the row offers a second update while one runs");
  const s1 = await shot(b, dir, "update-building-" + R);
  if (!(await until(async () => { const t = await row(); return t && !/building|waiting/.test(t); }, 45 * 60000, 3000))) bad.push("the update did not end in 45 minutes");
  await sleep(2500);
  const t = await row();
  if (!t.includes(want)) bad.push("Installed does not show " + want + ": " + t);
  if (/failed/.test(t)) bad.push("the update failed: " + t);
  if ((await has()) !== want) bad.push("the runner reports " + (await has()) + ", want " + want);
  if ((await logged()) <= lines) bad.push("the update log got no line");
  // The log names the runner only where there is more than one.
  const several = JSON.parse((await api("GET", "/api/runners?status=false")).body).length > 1;
  if (several && !new RegExp(R + " · ").test(await visibleText("main"))) bad.push("the update log does not name the runner");
  if (!(await evalJS("window.__handoverMark === 1"))) bad.push("the page was reloaded on the way");
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || R + ": " + was + " -> " + want + ", shown from the click to the end without a reload", files: [s1, await shot(b, dir, "update-after-" + R)] };
}

step("model-trouble", async () => {
  // A model server of the check's own, on this machine: it refuses for a
  // while and then answers. The page has to say so while it happens, forget it
  // when it is over, and keep it on a run that never got an answer.
  if (!cfg.fakePort) return { verdict: "SKIPPED", detail: "no fakePort in " + cfgPath };
  const port = Number(cfg.fakePort), bad = [], files = [];
  const fakeSrv = await fakeModel(port);
  fakeSrv.refuse = 4;
  const cred = "/api/runners/" + encodeURIComponent(RUNNER) + "/credentials/handover-fake";
  try {
    const c = await api("PUT", cred, { hosts: [cfg.modelHost], scheme: "http", port, header: "x-api-key", prefix: "", secret: "not-a-secret-fake-model" });
    if (c.status !== 200) return { verdict: "FAIL", detail: "no credential for the fake model: " + c.status + " " + c.body.slice(0, 200) };
    await sleep(1500);
    const fake = { port, credential: "handover-fake", prompt: "What is 17 plus 25?" };
    await putAgent("handover-trouble", fake);
    const id = (await startRun("handover-trouble")).id;
    const seen = await until(async () => ((await visibleText("main")).match(/The model server answered 503[^\n]*/) || [])[0], 60000, 300);
    if (!seen) bad.push("while the model answers 503 the page says nothing (it was asked " + fakeSrv.hits + " times)");
    else if (!/\d+ times?/.test(seen) || !/since \d{1,2}:\d\d/.test(seen) || !/keeps trying/.test(seen)) bad.push("the line lacks how often, since when or what happens next: " + seen);
    files.push(await shot(b, dir, "model-trouble"));
    // The same line on a phone, where the side column is hidden.
    await b.call("Emulation.setDeviceMetricsOverride", { width: 390, height: 844, deviceScaleFactor: 1, mobile: true });
    await sleep(400);
    if (seen && fakeSrv.refuse > 0 && !/model server answered/.test(await visibleText("main"))) bad.push("on a phone's width the line is hidden");
    await b.call("Emulation.clearDeviceMetricsOverride");
    const job = await until(async () => { const j = await getJob(id); return j && TERMINAL.has(j.state) ? j : null; }, 180000, 1000);
    await sleep(2500);
    if (!job || job.state !== "succeeded") bad.push("the run did not recover: " + (job ? job.state + " " + (job.error || "") : "still going"));
    if (!/42/.test(await shownAnswer())) bad.push("the answer after the trouble is not shown");
    if (/model server/.test(await visibleText("main"))) bad.push("the line stays after the model answered");
    // A key the server refuses, to the end.
    fakeSrv.refuse = 1e9; fakeSrv.code = 401;
    await putAgent("handover-trouble", fake);
    const r = await runToEnd("handover-trouble", { timeoutMs: 400000 });
    files.push(...r.files);
    if (r.job.state === "succeeded") bad.push("a run that never got an answer succeeded");
    if (!/The model server rejected the key|The model server answered 401 \(rejected the key\)/.test(r.page)) bad.push("the finished run does not say that the key was refused: " + r.page.replace(/\s+/g, " ").slice(0, 300));
    if (/keeps trying/.test(r.page)) bad.push("the finished run still claims the agent keeps trying");
  } finally {
    fakeSrv.stop();
    await b.call("Emulation.clearDeviceMetricsOverride");
    await api("DELETE", cred, {});
  }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "said while it happens, gone when it is over, kept on a run it ended", files };
});

step("artifacts", async () => {
  await putAgent("handover-files", { prompt: "Use the Bash tool to run exactly:\n\nseq 40 42 | tail -1 > answer.txt\n\nThen reply with the word done." });
  const r = await runToEnd("handover-files");
  const extra = [];
  if (!/Artifacts/.test(r.page) || !/1 file\b/.test(r.page)) extra.push("the page does not list the file the run handed back");
  const t = JSON.parse((await api("POST", jobPath(r.id) + "/download")).body || "{}");
  const tar = t.url ? await evalJS(`fetch(${JSON.stringify(t.url)}).then(async (x) => x.status + " " + new TextDecoder("latin1").decode(await x.arrayBuffer()))`, true) : "no link";
  if (!/^200 /.test(tar) || !/answer\.txt/.test(tar) || !/\b42\n/.test(tar)) extra.push("the download does not hold the file: " + tar.slice(0, 60));
  return verdictOf(r, { want: [/done/i], extra });
});

let allQA = false;
step("stop-all", async () => {
  if (!allQA) return { verdict: "SKIPPED", detail: "the Control Center lists a runner that is not a QA socket; Stop all would stop it too" };
  const bad = [];
  await putAgent("handover-plain", { prompt: "Count slowly from 1 to 200, one number per line, with a short remark on each." });
  const id = (await startRun("handover-plain")).id;
  await until(async () => ((await getJob(id)) || {}).state === "running", 30000);
  const top = (name) => evalJS(`(() => { const x = [...document.querySelectorAll("button")].find((e) => e.getAttribute("aria-label") === ${JSON.stringify(name)} && e.getClientRects().length); if (!x) return false; x.click(); return true; })()`);
  if (!(await top("Stop all"))) return { verdict: "FAIL", detail: "no Stop all in the top bar" };
  const ask1 = (await until(dialogText, 4000)) || "";
  if (!/every job/i.test(ask1)) bad.push("Stop all does not ask first: " + ask1.slice(0, 100));
  await clickIn("dialog[open]", "Yes");
  const end = await until(async () => { const j = await getJob(id); return j && TERMINAL.has(j.state) ? j : null; }, 30000, 1000);
  if (!end || end.state !== "cancelled") bad.push("the running job was not stopped: " + (end ? end.state : "still going"));
  await sleep(2500);
  if (!/refuses? new jobs/i.test(await visibleText("body"))) bad.push("the page does not say that new jobs are refused");
  await goto("#/agent/handover-plain", 2500);
  if (await clickIn("main", "Run now")) bad.push("Run now can still be pressed after Stop all");
  const s1 = await shot(b, dir, "stopped");
  if (!(await top("Resume all"))) bad.push("no Resume all in the top bar");
  await until(dialogText, 4000);
  if (!(await clickIn("dialog[open]", "Resume all"))) bad.push("Resume all opens no question");
  if (!(await until(() => evalJS(`[...document.querySelectorAll("main button")].some((x) => x.getClientRects().length && !x.disabled && x.textContent.trim() === "Run now")`), 15000))) bad.push("after Resume all the agent cannot be started");
  const left = JSON.parse((await api("GET", "/api/runners")).body).filter((r) => r.status && r.status.killed).map((r) => r.name);
  if (left.length) { bad.push("still refusing jobs: " + left.join(", ")); await api("POST", "/api/resume", {}); }
  return { verdict: bad.length ? "FAIL" : "PASS", detail: bad.join("\n") || "it asks, stops the run, says so, and Resume all brings everything back", files: [s1] };
});

// The run. An abort (a CC that reaches the user's runner, or a step that
// changed it) is a hard stop, not a silent one: it is recorded as a FAIL and
// the run exits non-zero, so it can never be mistaken for a clean pass.
let aborted = null;
try {
  watch.setPhase("login");
  await b.call("Page.navigate", { url: loginURL });
  let mounted = false;
  for (let i = 0; i < 40 && !mounted; i++) { await sleep(500); mounted = !!(await evalJS("!!document.querySelector(\"h1\")")); }
  if (!mounted) throw new Error("the shell never mounted after the login link");
  await evalJS("location.hash = \"#/agents\"; true");
  await sleep(900);

  // Positive check, not a blocklist: every runner the CC under test lists
  // must be a /tmp/ QA socket or the ssh runner named in the config. Any
  // other runner - a home socket, an unlisted ssh host, anything - aborts,
  // so an unexpected runner in the CC cannot be touched.
  const runnerList = await api("GET", "/api/runners");
  const rr = JSON.parse(runnerList.body || "[]");
  const okRunner = (x) => /^\/tmp\//.test(x.socket || "") || (cfg.sshRunner && x.name === cfg.sshRunner && x.ssh);
  const foreign = (rr || []).filter((x) => !okRunner(x));
  if (foreign.length) {
    throw new Error("the CC under test lists a runner this run may not touch: " +
      foreign.map((x) => x.name + " (" + (x.socket || x.ssh || "?") + ")").join(", ") +
      "; every runner must be a /tmp/ QA socket or sshRunner=" + (cfg.sshRunner || "unset") + "; refusing to run");
  }
  // Stop-all and other broad writes only when every runner is a QA socket.
  allQA = (rr || []).every((x) => /^\/tmp\//.test(x.socket || ""));

  // Read-only evidence of who the user's runner is; a step that changes it
  // reinstalled or restarted it, and the run aborts.
  let fp = fingerprintUserRunner();
  if (fp.socketExists && !fp.pid) {
    throw new Error("the user's runner socket is present but no process owns it; the fingerprint cannot be trusted; refusing to run");
  }
  for (const s of steps) {
    if (only && !only.includes(s.name)) { continue; }
    watch.setPhase(s.name);
    // A model run must not overlap one of the user's jobs (one model server).
    if (/^run-/.test(s.name)) {
      for (let i = 0; i < 240; i++) {
        const busy = userRunnerBusy();
        if (!busy || !busy.length) break;
        if (i === 0) console.log("waiting: the user's runner has " + busy.length + " live job(s)");
        await sleep(5000);
        if (i === 239) throw new Error("the user's runner stayed busy for 20 minutes; refusing to start a model run");
      }
    }
    setAllow(guardState, [...READ_POSTS, ...(s.name === "stop-all" && !allQA ? [] : s.writes)]);
    const blockedFrom = guardState.blocked.length;
    const t0 = Date.now();
    let out;
    try {
      out = await s.fn();
    } catch (e) {
      out = { verdict: "FAIL", detail: "step threw: " + String(e.message || e).slice(0, 200) };
    }
    // A write the step was not allowed to make is a finding naming the path.
    const blocked = guardState.blocked.slice(blockedFrom);
    if (blocked.length) {
      out.verdict = "FAIL";
      out.detail = (out.detail ? out.detail + "\n" : "") + "blocked write: " + blocked.join(", ");
    }
    // Did this step touch the user's runner?
    const now = fingerprintUserRunner();
    const diff = fingerprintDiff(fp, now);
    if (diff) throw new Error("step \"" + s.name + "\" changed the user's runner: " + diff + " - aborting");
    fp = now;
    // A wrong build or a broken guard invalidates the whole run: abort now
    // rather than click for 20 minutes against the wrong thing.
    if (out.verdict === "FAIL" && (s.name === "version" || s.name === "guard-selftest")) {
      rep.step(s.name, "FAIL", out.detail);
      throw new Error("the " + s.name + " check failed, so the run cannot prove anything: " + out.detail);
    }
    out.detail = (out.detail || "") + " [" + Math.round((Date.now() - t0) / 1000) + "s]";
    rep.step(s.name, out.verdict, out.detail, out.files);
  }
} catch (e) {
  aborted = String(e && e.message || e);
  rep.step("ABORT", "FAIL", aborted);
} finally {
  watch.setPhase("cleanup");
  setAllow(guardState, [...READ_POSTS, "DELETE ^/api/harnesses/handover-[a-z0-9-]+$"]);
  try {
    // Everything of the check's own, also what an earlier one left behind.
    const all = JSON.parse((await api("GET", "/api/harnesses")).body || "[]");
    for (const n of all.map((x) => x.name).filter((x) => x.startsWith("handover-"))) await api("DELETE", "/api/harnesses/" + encodeURIComponent(n)).catch(() => {});
  } catch { /* the run aborted before the page was usable; nothing to clean */ }
  const file = await rep.write();
  await b.close();
  console.log("\nreport: " + file);
  process.exit(rep.failed().length ? 1 : 0);
}
