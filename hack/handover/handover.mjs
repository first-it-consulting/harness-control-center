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
// The exact labels a run-now confirm dialog may wear: the runner's own name
// (the chooser lists it), then the words the confirm card uses. None of
// these is a setup button; a "Start the runner" is not "Start".
const RUN_LABELS = [RUNNER, "Run here", "Start", "Confirm", "Continue", "Run", "Yes"];
// The one safe opener the forms sweep may click to reach a dialog's fields:
// the Runners page's toolbar "+ Add runner" (a read; opening a dialog writes
// nothing). Set per page; null means open no dialog there.
let ADD_OPENER = null;
const pageText = () => evalJS("document.body.innerText");

// putAgent saves one throwaway harness from the base QA shape. The model
// block mirrors what the person's working agents use.
const putAgent = async (name, { spec = [], perms = [], modelLines = [], egress = [], prompt } = {}) => {
  // Only throwaway agents: the run must never create or overwrite one the
  // person actually uses.
  if (!name.startsWith("handover-")) throw new Error("refusing to save a non-throwaway agent: " + name);
  const lines = [
    "apiVersion: hcc/v1alpha1", "kind: Harness", "metadata:", "  name: " + name,
    "spec:", "  runtime: claude-code", "  prompt: " + JSON.stringify(prompt || "Write a haiku about a quiet machine."),
    "  target: local", "  model:", "    name: " + cfg.model, "    endpoint: " + cfg.modelEndpoint,
    "    local: true", ...modelLines, "  sandbox:", "    image: claude-code", "  permissions:", "    network:",
    "      egress:", "        - host: " + cfg.modelHost, "          ports: [" + cfg.modelPort + "]",
    "      allowPrivateNetworks: true", "    credentials:", "      - " + cfg.modelCredential,
  ];
  for (const e of egress) { lines.push("        - host: " + e.host); lines.push("          ports: [" + e.port + "]"); }
  // extras join the section they belong to; a second "permissions:" key
  // would make the strict parser refuse the whole file.
  for (const l of perms) lines.push("    " + l);
  for (const l of spec) lines.push("  " + l);
  lines.push("");
  const r = await api("PUT", "/api/harnesses", { yaml: lines.join("\n"), replaces: "" });
  if (r.status !== 200) throw new Error("saving " + name + ": " + r.status + " " + r.body.slice(0, 200));
};

const TERMINAL = new Set(["succeeded", "failed", "cancelled", "timed-out", "over-budget", "stopped"]);
const getJob = async (id) => {
  const r = await api("GET", "/api/runners/" + encodeURIComponent(RUNNER) + "/jobs/" + encodeURIComponent(id));
  return r.status === 200 ? JSON.parse(r.body) : null;
};
const getConsole = async (id) => {
  const r = await api("GET", "/api/runners/" + encodeURIComponent(RUNNER) + "/jobs/" + encodeURIComponent(id) + "/console");
  return r.status === 200 ? r.body : "";
};
// answer is what the agent printed between the result markers - the text
// the run page shows as the answer.
const answerOf = (text) => {
  const m = text.split("HCC-RESULT-BEGIN\n").pop().split("HCC-RESULT")[0];
  return (m || "").split("\n").filter((l) => !l.startsWith("HCC-")).join("\n").trim();
};

// startAndFinish clicks "Run now" on the agent page, walks the dialogs by
// their words, and waits for the run to end. It returns what the runner
// says and what the run page shows.
async function startAndFinish(agent, { timeoutMs = 420000 } = {}) {
  await goto("#/agent/" + encodeURIComponent(agent));
  const t0 = Date.now();
  const before = new Set(((await api("GET", "/api/jobs")).body.match(/"id":"[^"]+"/g) || []));
  if (!(await clickAny("Run now"))) throw new Error("no Run now button on the agent page");
  let job = null;
  for (let i = 0; i < 40 && !job; i++) {
    await sleep(500);
    await clickAny(RUN_LABELS);
    const jd = await api("GET", "/api/jobs");
    const ids = [...(jd.body.match(/"id":"[^"]+"/g) || [])].filter((x) => !before.has(x));
    for (const raw of ids) {
      const j = await getJob(JSON.parse(raw.slice(6, -1)));
      if (j && j.harness === agent) { job = j; break; }
    }
  }
  if (!job) {
    const s = await shot(b, dir, agent + "-stuck");
    throw new Error("Run now never produced a job (" + s + ")");
  }
  while (!TERMINAL.has(job.state) && Date.now() - t0 < timeoutMs) {
    await sleep(2500);
    const j = await getJob(job.id);
    if (j) job = j;
  }
  if (!TERMINAL.has(job.state)) throw new Error("job " + job.id + " still " + job.state + " after " + Math.round((Date.now() - t0) / 1000) + "s");
  const con = await getConsole(job.id);
  const s1 = await shot(b, dir, agent + "-end");
  return { id: job.id, state: job.state, limit: job.limit || "", error: job.error || "", console: con, answer: answerOf(con), secs: Math.round((Date.now() - t0) / 1000), shot: s1 };
}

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
  const r = await api("GET", "/api/runner-version");
  let v = "";
  try { v = JSON.parse(r.body).version || ""; } catch { /* none */ }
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

step("pages", async () => {
  const routes = ["#/", "#/agents", "#/runs", "#/schedules", "#/runners",
    "#/runner/" + encodeURIComponent(RUNNER), "#/models", "#/mcp-servers", "#/network",
    "#/credentials", "#/tools", "#/tools/sets", "#/tools/agents", "#/tools/runners",
    "#/dashboard", "#/devices", "#/signin-settings", "#/account-preferences",
    "#/account-security", "#/harness", "#/harnesses", "#/usage"];
  const seen = [];
  for (const r of routes) { await goto(r, 700); seen.push(r); }
  const bad = watch.problems.filter((p) => seen.includes(p.phase));
  if (bad.length) return { verdict: "FAIL", detail: bad.length + " console/network problems:\n" + bad.slice(0, 8).map((p) => p.phase + ": " + p.text).join("\n") };
  return { verdict: "PASS", detail: seen.length + " routes, no console errors" };
});

step("list-lines", async () => {
  await goto("#/harnesses", 1200);
  const tall = await evalJS(`(() => {
    const rows = [...document.querySelectorAll("table tr, .list-row, .card")].filter((r) => r.offsetHeight > 0 && r.querySelector("td, .row-main"));
    if (!rows.length) return "no rows found";
    const hs = rows.map((r) => r.offsetHeight);
    const one = Math.min(...hs);
    return hs.filter((h) => h > one * 1.4).length + " of " + hs.length + " rows wrap to more than one line (heights " + [...new Set(hs)].join(",") + ")";
  })()`);
  const s = await shot(b, dir, "harness-list");
  if (tall !== "0 rows wrap to more than one line (heights " && /of \d+ rows wrap/.test(tall) && !tall.startsWith("0 ")) {
    return { verdict: "FAIL", detail: tall, files: [s] };
  }
  if (tall.startsWith("no rows")) return { verdict: "FAIL", detail: tall, files: [s] };
  return { verdict: "PASS", detail: tall, files: [s] };
});

step("forms", async () => {
  // Every number-like field and every select on the pages a person edits,
  // dialogs included: type letters into a number the way the user typed
  // "e" into Max turns, and require the page to say so before Save. A
  // field that maps the bad entry to "" or a default is the bug this
  // step exists for. Selects are counted: the effort select lost its
  // levels once and nothing but a count would have said so.
  const pages = [
    "#/agent/handover-probe/settings", "#/harness/handover-probe", "#/models",
    "#/mcp-servers", "#/network", "#/credentials", "#/schedules",
    "#/account-preferences", "#/runners",
  ];
  const findings = [];
  await putAgent("handover-probe");
  const openBits = async () => {
    await evalJS(`for (const d of document.querySelectorAll("details")) d.open = true; true`);
    // Forms that hide behind an Add-style button: open the dialog too.
    if (ADD_OPENER) await clickAny(ADD_OPENER);
    await sleep(600);
  };
  const numericFields = () => evalJS(`(() => {
    const label = (el) => {
      const f = el.closest("label, .field, .form-row");
      const t = f && (f.querySelector("label, .field-label") || {}).textContent;
      return (t || el.name || el.placeholder || "field").trim().slice(0, 40);
    };
    const out = [];
    for (const el of document.querySelectorAll("input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([type=password])")) {
      if (el.disabled || el.offsetParent === null) continue;
      if (el.type !== "number" && el.inputMode !== "numeric") continue;
      out.push({ label: label(el), type: el.type });
    }
    return out;
  })()`);
  const focusField = (label) => evalJS(`(() => {
    const label = (el) => { const f = el.closest("label, .field, .form-row"); const t = f && (f.querySelector("label, .field-label") || {}).textContent; return (t || el.name || el.placeholder || "field").trim().slice(0, 40); };
    const el = [...document.querySelectorAll("input")].find((e) => e.offsetParent !== null && label(e) === ${JSON.stringify(label)});
    if (el) el.focus();
    return !!el;
  })()`);
  for (const pg of pages) {
    await goto(pg, 1000);
    // Only the Runners page has an opener this sweep is allowed to click
    // ("+ Add runner", a read). Other pages' add buttons are not swept from
    // a dialog until each is named and proven safe; the inline fields still
    // are. A setup button is never an opener.
    ADD_OPENER = pg === "#/runners" ? "+ Add runner" : null;
    await openBits();
    for (const f of await numericFields()) {
      if (!(await focusField(f.label))) continue;
      const was = await evalJS(`document.activeElement && document.activeElement.value || ""`);
      await b.call("Input.insertText", { text: "e" });
      await evalJS(`for (const el of document.querySelectorAll("input:focus")) { el.dispatchEvent(new Event("input", { bubbles: true })); el.dispatchEvent(new Event("change", { bubbles: true })); } true`);
      await sleep(300);
      const state = await evalJS(`(() => {
        const el = document.activeElement;
        const errs = [...document.querySelectorAll(".field-error, .error-text")].filter((e) => !e.hidden && e.offsetParent !== null && e.textContent.trim());
        const save = [...document.querySelectorAll("button")].find((x) => /^(Save|Add|Install|Apply)/.test((x.textContent || "").trim()));
        return { badInput: el && el.validity && el.validity.badInput, shown: el && el.value, errors: errs.map((e) => e.textContent.trim().slice(0, 60)), saveDisabled: !!(save && save.disabled) };
      })()`);
      const ok = (state.errors && state.errors.length) || state.saveDisabled;
      if (!ok) {
        findings.push(pg + " / " + f.label + ": typing \"e\" gave value \"" + state.shown + "\"" +
          (state.badInput ? " with the field still showing \"e\" (badInput)" : "") + ", no inline error, Save not blocked");
      }
      await evalJS(`(async () => { const el = document.activeElement; if (el) { el.value = ${JSON.stringify(was)}; el.dispatchEvent(new Event("input", { bubbles: true })); el.blur(); } })()`, true);
    }
  }
  // The selects a person opens, counted. Effort must offer inherit plus
  // the five levels; any other select that came up empty is a bug too.
  await goto("#/agent/handover-probe/settings", 1000);
  await openBits();
  const sels = await evalJS(`(() => [...document.querySelectorAll("select")].filter((x) => x.offsetParent !== null)
    .map((x) => ({ label: ((x.closest("label, .field, .form-row") || {}).querySelector?.("label") || {}).textContent?.trim().slice(0, 30) || x.name || "select", n: x.options.length })))()`);
  const effort = sels.find((x) => /effort/i.test(x.label));
  if (!effort) findings.push("no Effort select on the agent settings page");
  else if (effort.n !== 6) findings.push("the Effort select has " + effort.n + " options, want 6 (inherit + 5 levels)");
  for (const x of sels) if (x.n === 0) findings.push("the " + x.label + " select has no options");
  const s = await shot(b, dir, "forms");
  if (findings.length) return { verdict: "FAIL", detail: findings.join("\n"), files: [s] };
  return { verdict: "PASS", detail: "every numeric field refused letters; selects counted", files: [s] };
});

// The agent kinds, one model run at a time.
step("run-plain", async () => {
  await putAgent("handover-plain", []);
  const r = await startAndFinish("handover-plain");
  if (r.state !== "succeeded") return { verdict: "FAIL", detail: "state " + r.state + " (job " + r.id + "): " + r.error, files: [r.shot] };
  if (!r.answer) return { verdict: "FAIL", detail: "succeeded with an empty answer (job " + r.id + ")", files: [r.shot] };
  return { verdict: "PASS", detail: "job " + r.id + " in " + r.secs + "s, answer " + r.answer.split("\n")[0].slice(0, 60) };
});

step("run-tools", async () => {
  // A prompt that needs both tools, so a silent install failure cannot pass.
  await putAgent("handover-tools", { perms: ["tools:", "  install: [curl, jq]"],
    prompt: "Use the Bash tool to run: curl --version | head -1 && jq --version. Tell me both lines exactly." });
  const r = await startAndFinish("handover-tools");
  if (/HCC-TOOLS-ERROR/.test(r.console)) {
    const line = r.console.split("\n").find((l) => l.startsWith("HCC-TOOLS-ERROR"));
    const saysTools = /tools could not be installed/i.test(r.error);
    return { verdict: "FAIL", detail: "the tools did not install: " + line.slice(0, 160) + " (job " + r.id + "; run page says: " + (r.error || "nothing") + (saysTools ? " [worded right]" : " [worded wrong]") + ")", files: [r.shot] };
  }
  if (r.state !== "succeeded" || !r.answer) {
    return { verdict: "FAIL", detail: "state " + r.state + (r.error ? ": " + r.error : ", empty answer") + " (job " + r.id + ")", files: [r.shot] };
  }
  return { verdict: "PASS", detail: "curl+jq installed and used, job " + r.id + " in " + r.secs + "s" };
});

step("run-effort", async () => {
  await putAgent("handover-effort", { modelLines: ["    effort: low"] });
  const r = await startAndFinish("handover-effort");
  if (r.state !== "succeeded" || !r.answer) return { verdict: "FAIL", detail: "state " + r.state + (r.error ? ": " + r.error : ", empty answer") + " (job " + r.id + ")", files: [r.shot] };
  return { verdict: "PASS", detail: "effort low ran, job " + r.id };
});

step("run-maxturns", async () => {
  await putAgent("handover-turns", { spec: ["budget:", "  maxTurns: 2"],
    prompt: "Use the Bash tool to run: echo one. Then run: echo two. Then tell me both words." });
  const r = await startAndFinish("handover-turns");
  if (r.limit !== "turns") {
    return { verdict: "FAIL", detail: "expected a stop at the turn limit, got state " + r.state + " limit \"" + r.limit + "\" (job " + r.id + ")", files: [r.shot] };
  }
  if (!r.answer && !/stopped after/i.test(r.error)) {
    return { verdict: "FAIL", detail: "stopped at the limit but shows nothing it did before the stop (job " + r.id + ")", files: [r.shot] };
  }
  return { verdict: "PASS", detail: "stopped at turns, shows its work (job " + r.id + ")", files: [r.shot] };
});

step("run-session", async () => {
  await putAgent("handover-session", { spec: ["session:", "  idleTimeout: 10m"] });
  await goto("#/agent/handover-session");
  if (!(await clickAny("Run now"))) throw new Error("no Run now button");
  let job = null;
  for (let i = 0; i < 40 && !job; i++) {
    await sleep(500);
    await clickAny(RUN_LABELS);
    const jd = await api("GET", "/api/jobs");
    for (const m of jd.body.match(/\{"id":"[^"]+","harness":"handover-session"[^}]*\}/g) || []) {
      const j = JSON.parse(m);
      if (j.harness === "handover-session") job = j;
    }
  }
  if (!job) throw new Error("session run never started");
  let j = job;
  for (let i = 0; i < 60 && !(j.state === "waiting" || j.state === "running"); i++) { await sleep(2000); const x = await getJob(job.id); if (x) j = x; }
  const send = async (text) => {
    await api("POST", "/api/runners/" + encodeURIComponent(RUNNER) + "/jobs/" + encodeURIComponent(job.id) + "/messages", { text });
    for (let i = 0; i < 90; i++) {
      await sleep(2000);
      const x = await getJob(job.id);
      if (x && x.lastEvent) { const c = await getConsole(job.id); if (answerOf(c)) return c; }
    }
    return await getConsole(job.id);
  };
  await send("Say the word apple and nothing else.");
  const c2 = await send("Say the word pear and nothing else.");
  await api("POST", "/api/runners/" + encodeURIComponent(RUNNER) + "/jobs/" + encodeURIComponent(job.id) + "/end");
  for (let i = 0; i < 30; i++) { const x = await getJob(job.id); if (x && TERMINAL.has(x.state)) { j = x; break; } await sleep(2000); }
  const s = await shot(b, dir, "run-session");
  if (!/pear/i.test(c2)) return { verdict: "FAIL", detail: "the second session message got no answer back (job " + job.id + ")", files: [s] };
  if (!TERMINAL.has(j.state)) return { verdict: "FAIL", detail: "End did not close the session (job " + job.id + ")", files: [s] };
  return { verdict: "PASS", detail: "two messages answered, End closed it (job " + job.id + ")", files: [s] };
});

step("run-schedule", async () => {
  await putAgent("handover-schedule");
  await goto("#/agent/handover-schedule");
  if (!(await clickAny("\u2026"))) await clickAny("...");
  await sleep(400);
  if (!(await clickAny("Start schedule\u2026"))) {
    const s0 = await shot(b, dir, "run-schedule-menu");
    return { verdict: "FAIL", detail: "no \"Start schedule...\" in the agent page's menu", files: [s0] };
  }
  await sleep(600);
  await clickAny(["Start schedule", "Start", "Confirm", "Yes"]);
  await goto("#/schedules", 1500);
  const txt = await pageText();
  const s = await shot(b, dir, "run-schedule");
  if (!/handover-schedule/.test(txt)) return { verdict: "FAIL", detail: "the schedule for handover-schedule is not on the Schedules page", files: [s] };
  return { verdict: "PASS", detail: "schedule started from the agent page and listed", files: [s] };
});

step("run-mcp", async () => {
  if (!cfg.mcpServer) return { verdict: "SKIPPED", detail: "no mcpServer in " + cfgPath };
  // The server travels with the harness: a plugin the runner has, or a
  // URL with its host in the egress allowlist.
  const spec = ["mcp:", "  servers:", "    - name: " + cfg.mcpServer];
  const egress = [];
  if (cfg.mcpPlugin) spec.push("      plugin: " + cfg.mcpPlugin);
  if (cfg.mcpUrl) {
    spec.push("      url: " + cfg.mcpUrl);
    const u = new URL(cfg.mcpUrl);
    egress.push({ host: u.hostname, port: u.port || 443 });
  }
  await putAgent("handover-mcp", { spec, egress });
  const r = await startAndFinish("handover-mcp");
  if (r.state !== "succeeded" || !r.answer) return { verdict: "FAIL", detail: "state " + r.state + (r.error ? ": " + r.error : ", empty answer") + " (job " + r.id + ")", files: [r.shot] };
  return { verdict: "PASS", detail: "MCP round trip, job " + r.id };
});

step("versions-rebuild", async () => {
  if (!flags.has("slow")) return { verdict: "SKIPPED", detail: "no --slow (the rebuild takes minutes)" };
  await goto("#/harnesses", 1200);
  if (!(await clickAny("Versions"))) return { verdict: "FAIL", detail: "no Versions tab on the harnesses page" };
  await sleep(800);
  if (!(await clickStartsWith("Rebuild"))) return { verdict: "FAIL", detail: "no Rebuild button on the Versions tab" };
  await clickAny(["Rebuild", "Yes", "Start", "Confirm"]); await clickStartsWith("Rebuild");
  let sawBuilding = false;
  let s = "";
  for (let i = 0; i < 400; i++) {
    await sleep(2000);
    s = await pageText();
    if (/building/i.test(s)) sawBuilding = true;
    if (sawBuilding && !/building/i.test(s)) break;
    if (!sawBuilding && i > 150) break;
  }
  const sh = await shot(b, dir, "versions-rebuild");
  if (!sawBuilding) return { verdict: "FAIL", detail: "the row never showed building without a reload", files: [sh] };
  return { verdict: "PASS", detail: "building shown live; waited for it to finish", files: [sh] };
});

step("versions-ssh", async () => {
  if (!flags.has("ssh-update")) return { verdict: "SKIPPED", detail: "no --ssh-update" };
  if (!cfg.sshRunner) return { verdict: "SKIPPED", detail: "no sshRunner in " + cfgPath };
  return { verdict: "FAIL", detail: "the ssh-update check is not wired yet" };
});

// The run. An abort (a CC that reaches the user's runner, or a step that
// changed it) is a hard stop, not a silent one: it is recorded as a FAIL and
// the run exits non-zero, so it can never be mistaken for a clean pass.
const created = [];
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
  const allQA = (rr || []).every((x) => /^\/tmp\//.test(x.socket || ""));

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
    for (const n of ["handover-probe", "handover-plain", "handover-tools", "handover-effort", "handover-turns", "handover-session", "handover-schedule", "handover-mcp"]) {
      await api("DELETE", "/api/harnesses/" + encodeURIComponent(n)).catch(() => {});
      created.push(n);
    }
  } catch { /* the run aborted before the page was usable; nothing to clean */ }
  const file = await rep.write();
  await b.close();
  console.log("\nreport: " + file);
  process.exit(rep.failed().length ? 1 : 0);
}
