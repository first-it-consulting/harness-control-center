// One page per agent: what this run is, whether it waits for you, what it
// may touch, what it spent, and what else it has run.
//
// The page is the mockup's: a header with the name, its state in a pill and
// the ways to act; a one-line meta; four tabs - the conversation, the runs,
// what it may do, the definition - over a left column; and a right column of
// four cards: this session, the budget, the reach and the tools. The frame is
// the same whether the run is a live session or a job that came and went: only
// the conversation changes. Approvals that belong to this run are decided
// here, not in a banner somewhere else, because the question is about this
// run.

import { card, chipCap, dot, listTable, pageHead, pageMeta, pill, rowMenu, tabs, watchTabsFade } from "./components.js";
import { renderMarkdown } from "./markdown.js";
import { TERMINAL, jobDot, plainState } from "./states.js";
import { fmtUsage, fmtUsageEngine, fmtWhenSecs as fmtWhenSecsDefault, harnessLabel, moneyEngine, moneyFixed, numEngine, jobsKept, noRuns, usageTitle } from "./format.js";
import { tip } from "./shell.js";
import { ask, askChoice, approvalQuestion, cancelQuestion, endNowLabel, endTurnChoice } from "./ask.js";
import { freeSlots, liveJobs, queuedReasonPlain } from "./slots.js";
import { deleteAgent, harnessEditor } from "./harness-form.js";
import { streamEvents, streamRows } from "./streamrows.js";
import { hostErrorSentences } from "./hosterrors.js";
import { updateTo, hasUpdateButton } from "./runners.js";
import { activityList } from "./activity.js";

const MAX_RUNS = 10;

// The dash: a cell whose value does not exist says so, and never sits
// blank where a value would be.
const UNKNOWN = "—";

// TABS are the ways the mockup lets a person look at one agent; the runs tab
// wears the count of this agent's runs in its label. Activity is appended so
// the existing panel order and deep links keep their meaning.
const TABS = [
  { id: "conversation", label: "Conversation" },
  { id: "runs", label: "Runs" },
  { id: "maydo", label: "What it may do" },
  { id: "settings", label: "Settings" },
  { id: "activity", label: "Activity" },
];

// TAB_IDS are the tabs an address can name: #/agent/<name>/<tab> wears one
// of them, and a runner or a job id that happens to be spelled like a tab
// would read as the tab - the addresses keep their own words for a reason.
export const TAB_IDS = TABS.map((t) => t.id);

// The old address word for the permission tab is accepted without making a
// runner named "may" unaddressable: it is only a tab when the route says so.
// hasJob is true when a job id follows the segment, which makes "may" a runner.
const TAB_ALIASES = { may: "maydo" };
export function normalizeTab(id, hasJob = false) {
  if (hasJob && id === "may") return id;
  return Object.hasOwn(TAB_ALIASES, id) ? TAB_ALIASES[id] : id;
}

// tabForAddress recognizes a tab only in the tab position. When a job id
// follows the segment, the segment is a runner even if its name is a tab word.
export function tabForAddress(id, hasJob = false) {
  if (hasJob) return "";
  const tab = normalizeTab(id);
  return TAB_IDS.includes(tab) ? tab : "";
}

// leaveGuard is the mounted agent page's word on a navigation that would
// lose unsaved work: one slot, replaced by each mount, so a page that is
// gone never answers for a page that is not.
let leaveGuard = null;
// followAddress is the same slot for the other half of the address: a
// session chip is a link, and the browser walks to it without remounting
// the page, so the mounted page re-reads the runner and the job from it.
let followAddress = null;
if (typeof window !== "undefined" && window.addEventListener) {
  window.addEventListener("hashchange", () => {
    if (leaveGuard) leaveGuard();
    if (followAddress) followAddress();
  });
}

// setKids replaces a node's children, skipping the empty ones: the editor
// writes its check panel through the set() every page hands it (the app
// shell has the same helper for its own pages).
function setKids(el, ...children) {
  el.replaceChildren();
  for (const c of children.flat()) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c);
  }
}

// pillKind is the state of a run in the pill's colour: waiting is the one
// that asks something of a person, over is the one that went wrong, and the
// rest are quiet.
function pillKind(state) {
  if (state === "waiting" || state === "needs_you" || state === "awaiting_approval") return "warn";
  // Queued wears the neutral grey: green reads as working, and a run that
  // waits for a slot is not working yet.
  if (state === "queued") return "mute";
  if (state === "succeeded" || state === "running" || state === "provisioning" || state === "starting") return "ok";
  if (state === "failed" || state === "timed_out" || state === "over_budget" || state === "cancelled") return "bad";
  if (state === "scheduled") return "info";
  return "mute";
}

// DOT_KIND is the pill's colour as the dot inside it: the mockup's pill is
// its colour and its words behind a dot of the same colour.
const DOT_KIND = { ok: "g", warn: "y", bad: "r", info: "n", mute: "n" };

// statePill is the state as the mockup writes it: the dot and the words in
// one pill.
function statePill(h, state, limit) {
  const kind = pillKind(state);
  return pill(h, [dot(h, DOT_KIND[kind] || "n"), " " + plainState(state, limit)], kind);
}

// liveStateWord is a live run's state in the words the page wears: a turn
// in flight is "working…" - the page's own word for running, the word the
// working row and the sidebar wear - and the plain state word for the rest,
// so a chip and a pill never disagree about the same run.
function liveStateWord(state) {
  return state === "running" ? "working…" : plainState(state);
}

// The states a run is still in, so the host-error line says the agent keeps
// trying rather than "when the run ended".
const LIVE_STATES = new Set(["queued", "provisioning", "starting", "running", "waiting", "awaiting_approval"]);

// hostErrBox is the line above the answer about a model server that is
// answering badly or rejecting the key, so a run that looks stuck says why. It
// is null when nothing is wrong, and shows on a finished run too (frozen).
function hostErrBox(h, j) {
  const lines = j ? hostErrorSentences(j.hostErrors, LIVE_STATES.has(j.state)) : [];
  if (!lines.length) return null;
  return h("div", { class: "agent-hosterr", "aria-live": "polite" },
    ...lines.map((s) => h("p", {}, s)));
}

// riskChip is the mockup's risk tag: a small tinted rectangle in the meta
// line, not the pill the badges wear. The tooltip carries the engine's
// reasons, so the tag is never a bare coloured word.
function riskChip(h, risk, reasons) {
  return h("span", { class: "risk " + risk, title: (reasons || []).join("; ") }, risk + " risk");
}

// fmtTimeout says a harness's time limit in words: the runner writes it as
// "30m" or "1h", the budget card reads it as minutes or hours.
function fmtTimeout(s) {
  const m = /^(\d+)m$/.exec(s || "");
  const hh = /^(\d+)h$/.exec(s || "");
  const sec = /^(\d+)s$/.exec(s || "");
  if (m) return m[1] + " min";
  if (hh) return hh[1] + " h";
  if (sec) return sec[1] + " s";
  return s || "";
}

// toolsFromConsole reads the tools a run installed out of the console: the
// guest prints one HCC-TOOLS line naming them, and that is the honest list -
// the catalog would only say what could be installed.
function toolsFromConsole(text) {
  const out = [];
  for (const line of String(text || "").split("\n")) {
    const at = line.indexOf("HCC-TOOLS");
    // Inside the agent's stream-json the word is only what a tool read.
    // HCC-TOOLS-ERROR says why none were installed: words, not names.
    if (at < 0 || line.startsWith('{"type":"') || line.startsWith("HCC-TOOLS-ERROR", at)) continue;
    // HCC-TOOLS-KEPT names what the image carried already, with the version.
    if (line.startsWith("HCC-TOOLS-KEPT ", at)) {
      for (const n of line.slice(at + "HCC-TOOLS-KEPT ".length).trim().split(/\s+/)) {
        if (n) out.push(n.replace("@", " ") + " (from the image)");
      }
      continue;
    }
    const rest = line.slice(at + "HCC-TOOLS".length);
    const colon = rest.indexOf(":");
    const names = (colon < 0 ? rest : rest.slice(colon + 1)).split(/[,\s]+/);
    for (const n of names) {
      const t = n.trim();
      if (t) out.push(t);
    }
  }
  return out;
}

// manifestHarness is the harness an image's manifest reports: a phase 1
// manifest carries exactly one, and that one is the answer. Several, or
// none: nothing - no version is ever guessed.
function manifestHarness(st, image) {
  const entries = st && st.harnesses && image ? st.harnesses[image] : null;
  return entries && entries.length === 1 ? entries[0] : null;
}

// agentHash is the link to one run of one agent. Names are encoded because a
// harness is called whatever its author called it.
export function agentHash(job) {
  return "#/agent/" + encodeURIComponent(job.harness) + "/" +
    encodeURIComponent(job.runner) + "/" + encodeURIComponent(job.id);
}

// makeAgentRunner is the "Run now" path, shared by the agent page's button
// and the All agents list's row menu: the same reads, the same checks, the
// same confirmation dialog and the same start, so a run begun from the list
// is the run the page would have begun. getKnown answers the job the caller
// last saw this agent on - the page reads its own, the list reads its row.
export function makeAgentRunner(deps) {
  const { api, say, fail, harness, remote, confirmRun, getKnown, onStarted, fmtWhen, refreshSidebar, beforeRun } = deps;

  // liveLine is one live run as the Run now dialog lists it: the state in
  // the words the page wears, and when it began - except a queued run,
  // which has not begun yet and wears no time.
  function liveLine(j) {
    if (j.state === "queued") return "(queued)";
    const at = j.started || j.created;
    const word = j.state === "running" ? "working…"
      : j.state === "awaiting_approval" ? "waits for your approval"
      : plainState(j.state, j.limit);
    return "(started " + (at ? fmtWhen(at) : "?") + ", " + word + ")";
  }

  // get runs one call and answers fallback instead of throwing: one dead
  // runner must not blank the answer.
  async function get(fn, fallback) {
    try {
      return await fn();
    } catch {
      return fallback;
    }
  }

  // pickRunner says where the run would go: the runner that runs it now, or
  // the only reachable runner this harness fits. Where there is a real choice
  // it says so and starts nothing - where your agent runs is not a guess.
  async function pickRunner(c) {
    const known = getKnown ? getKnown() : null;
    if (known && known.runner) return known.runner;
    const target = (c && c.target) || "";
    const all = (await get(() => api("GET", "/api/runners"), [])) || [];
    // A target that pins a local runner matches that runner by name; the
    // plain "local" matches every local runner, as before.
    const fits = (x) => x.status && (!target || (target.startsWith("local:")
      ? x.status.target === "local" && x.name === target.slice("local:".length)
      : x.status.target === target));
    const fit = all.filter((x) => fits(x) && !x.status.killed);
    if (fit.length === 1) return fit[0].name;
    // Every runner that fits is stopped by the kill switch: that is not
    // "no runner fits", and the sentence says the way back instead of
    // leaving the person to guess why nothing started.
    const stopped = all.filter((x) => fits(x) && x.status.killed);
    if (!fit.length && stopped.length) {
      say((stopped.length === 1 ? "Its runner " + stopped[0].name + " refuses" : "Runners " + stopped.map((x) => x.name).join(", ") + " refuse") +
        " new jobs after Stop all: accept jobs again on the Runners page.", true);
      return null;
    }
    if (fit.length === 0) {
      say("No reachable runner fits this agent (it is meant for " + (target || "an unknown target") +
        "), so nothing was started.", true);
      return null;
    }
    // More than one runner fits: ask which, right here. Telling the person to
    // "start it from its page" sent them to the very page they were on, with
    // no choice offered. Where your agent runs is a decision, so the dialog
    // makes it; Escape starts nothing.
    const note = fit.length === 2
      ? "Both can run this agent; the run goes on the one you pick."
      : "Each of these can run it; the run goes on the one you pick.";
    // A Cancel button, because a phone has no Escape. Runner names are
    // lowercase, so a label of "Cancel" can only be the way out.
    const pick = await askChoice(
      "Which runner should run " + harness + "?",
      [...fit.map((x, i) => ({ label: x.name, primary: i === 0 })), { label: "Cancel" }],
      note);
    return pick && pick !== "Cancel" ? pick : null;
  }

  // runNow starts this harness again. It only starts what it can say the
  // runner will accept, and it shows the same explanation the harness page
  // shows before anything is confirmed.
  async function runNow() {
    // Unsaved edits in the Settings tab: Run now would start the stored
    // agent, silently not the edits on screen. Ask first (before the read
    // below, so "Save and run" persists before what runs is re-read).
    if (beforeRun && !(await beforeRun())) return;
    // Read again, here, now: what is confirmed has to be what is about to
    // run, not what a poll fetched two seconds ago.
    let d;
    try {
      d = await api("GET", "/api/harnesses/" + encodeURIComponent(harness));
    } catch {
      d = null;
    }
    // The phone never receives the stored YAML (it starts by name), so it
    // must not demand it here; the desktop confirms exactly the text it read.
    if (!d || !d.check || !d.check.valid || (!remote && !d.yaml)) {
      say("The stored agent could not be read, or is not valid, so nothing was started.", true);
      return;
    }
    if (d.check.trigger) {
      say("This agent runs on its own; add its schedule from its page, where you confirm that.", true);
      return;
    }
    // Read again means: the connection switch may have moved since the
    // page was drawn. The run would refuse; say it instead of asking.
    if (d.check.offConnection) {
      say(d.check.offWhy, true);
      return;
    }
    const where = await pickRunner(d.check);
    if (!where) return;
    if (remote && d.check.supervising) {
      say("Supervisors are started from your computer, where the whole agent list can be confirmed.", true);
      return;
    }
    // A run already going - working, waiting or queued - is a decision, not
    // a start: opening it is usually what was meant, and a new run takes
    // another slot beside it. The dialog names each live run and its state,
    // and the way through a keyboard takes is the safe one. Who began the
    // run does not matter: a schedule's or a loop's run is live like any.
    const jd = await get(() => api("GET", "/api/jobs"), null);
    const live = liveJobs((jd && jd.jobs) || [], harness);
    if (live.length) {
      const all = await get(() => api("GET", "/api/runners"), []);
      const st = ((Array.isArray(all) ? all : []).find((x) => x.name === where) || {}).status;
      const free = freeSlots(st);
      const lines = live.map(liveLine);
      const pick = await askChoice(
        harness + (live.length === 1 ? " already has a run going. " : " already has " + live.length + " runs going:\n") +
        lines.join("\n"),
        [{ label: "Open it", primary: true }, { label: "Start another anyway" }, { label: "Cancel" }],
        "A new run takes another slot: " + (free === null
          ? "how many are free is not known."
          : free + " of " + st.maxConcurrent + " free on " + where) + ".");
      if (pick === null || pick === "Cancel") return;
      if (pick === "Open it") {
        const j = live[0];
        location.hash = agentHash({ harness, runner: j.runner, id: j.id });
        return;
      }
    }
    // The confirmation is the structured dialog (runconfirm.js), not one
    // plain block of the engine's lines: what the person reads is what
    // the engine said, grouped and with its warnings at the top.
    if (!(await confirmRun(d.check, { runner: where, supervises: (d.check.supervises || []).slice() }))) return;
    try {
      // From a phone the run names the saved harness and the Control
      // Center loads the file itself; from the desktop the confirmed
      // text is sent as read.
      const body = remote
        ? { name: harness, runner: where, confirmed: true }
        : { runner: where, yaml: d.yaml, confirmed: true };
      // What starts must be what the confirmation named: a supervisor's
      // run carries that list, and the Control Center refuses if the
      // library changed since.
      if (d.check.supervising) body.supervises = (d.check.supervises || []).slice();
      // The first start with tools fetches them before the runner answers,
      // which takes seconds. A page that says nothing meanwhile looks dead
      // and is loaded again, away from the run that is just beginning.
      say("Starting " + harness + " on " + where + "…");
      const r = await api("POST", "/api/runs", body);
      if (r.schedule) {
        say("Added schedule " + r.schedule + " on " + r.runner + ".");
        location.hash = "#/schedules";
        return;
      }
      say("Started.");
      location.hash = agentHash({ harness, runner: r.runner, id: r.id });
      // The sidebar follows the start at once, as it follows the turn end:
      // its agent row wears the running word without waiting for the next
      // shell poll (the lead's case showed "idle" for two seconds after
      // Run now while the run was working).
      if (refreshSidebar) refreshSidebar();
      // The start answer is the page's cue to read again at once: the
      // address follows it, and a page that was settled and stopped its
      // poll must not stay frozen on the run that just ended.
      if (onStarted) onStarted(r);
    } catch (err) {
      if (err && err.data && err.data.needPassword) {
        // Its credentials are copied to the runner first, which may need a
        // password this page does not have a field for.
        say("Its credentials are copied to the runner first and that needs your password: " +
          "start it from its page, which asks for it.", true);
        return;
      }
      fail(err);
    }
  }

  return { runNow };
}

// agentAnswer picks the agent's own words out of the console. The guest
// prints HCC-RESULT-BEGIN before the agent runs and HCC-RESULT-END after it,
// so everything outside them is the virtual machine starting and stopping.
// Our own marker lines are dropped from what is shown - including the
// agent's stderr lines, which init streams between the markers prefixed
// HCC-STDERR - and so are the agent's own machine diagnostics (the
// "[claude-code:" notices), which are noise beside the answer; the
// technical log keeps every line, so nothing is lost - and an agent that
// prints a marker of ours can only shorten what this block shows, never
// what the log holds. Exported for the test.
export function agentAnswer(text) {
  const lines = String(text || "").split("\n");
  const begin = lines.findIndex((l) => l.includes("HCC-RESULT-BEGIN"));
  if (begin < 0) return "";
  const rest = lines.slice(begin + 1);
  const end = rest.findIndex((l) => l.includes("HCC-RESULT-END") || l.includes("HCC-RESULT-ERROR"));
  return (end < 0 ? rest : rest.slice(0, end))
    .filter((l) => !isMarkerLine(l) && !isAgentDiagnostic(l))
    .join("\n").trim();
}

// deadAgent is what an address shows for an agent the library does not hold:
// the name that is missing and a way back to the list, instead of a page
// that draws an agent which was never made.
export function deadAgent(deps, opts) {
  const { h } = deps;
  const root = opts.root;
  root.replaceChildren(h("div", { class: "empty" },
    h("h1", {}, "No agent named ", h("code", {}, opts.name)),
    h("p", { class: "muted" }, "There is no agent with that name, so there is nothing to run here."),
    opts.unsure ? h("p", { class: "muted" }, "Not every runner answered yet. If one still has runs of it, they open here.") : null,
    h("a", { class: "button primary", href: "#/agents" }, "All agents")));
  return root;
}

// deadLink is what an old address shows when the run behind it cannot be
// read: the name of what is missing and a way back, instead of an empty page.
export function deadLink(deps, opts) {
  const { h } = deps;
  const root = opts.root;
  root.replaceChildren(h("div", { class: "empty" },
    h("h1", {}, "That run cannot be read"),
    h("p", {}, "Nothing answers for run ", h("code", {}, opts.id), " on ", h("code", {}, opts.runner), "."),
    h("p", { class: "muted" }, "The runner may be switched off, the run may be older than what it keeps, " +
      "or the address may be mistyped."),
    h("a", { class: "button primary", href: "#/runs" }, "All runs"),
    " ", h("a", { class: "button", href: "#/agents" }, "All agents")));
  return root;
}

// isMarkerLine says whether a console line is one of ours. The console shows
// control characters visibly, so a marker can arrive as
// "^[[?25hHCC-RESULTS saved": strip those first, then look at what is left.
function isMarkerLine(line) {
  const bare = line.replace(/\^\[+\[?[^a-zA-Z]*[a-zA-Z]?/g, "").trimStart();
  return /^HCC-[A-Z][A-Z-]*(\s|$)/.test(bare);
}

// isAgentDiagnostic says whether a console line is one of the agent's own
// machine diagnostics: Claude Code's notices carry a "[claude-code:" tag
// with a JSON payload beside them. They are noise next to the answer - the
// technical log keeps every line, the answer keeps the agent's words. The
// model notice Claude Code prints when it does not know the model (a local
// model among them) can arrive on stdout with no tag; it always begins with
// the same words, so the match is anchored to them - an agent writing its
// own sentence about a model keeps its words. The stderr form of the notice
// is prefixed HCC-STDERR, which isMarkerLine already drops.
const MODEL_NOTICE = /^(?:HCC-STDERR\s+)?Claude Code doesn't recognize the model\b/;
function isAgentDiagnostic(line) {
  return line.includes("[claude-code:") || MODEL_NOTICE.test(line);
}

// triggerWords is the button a harness with a trigger wears on its page:
// starting one adds a schedule or a loop, after the explicit "I want it
// unattended" confirmation - so its words say what will happen. A loop that has finished its
// runs offers to run it again; the tooltip carries the loop's own limit.
// Exported for the test.
export function triggerWords(trigger, scheds) {
  if (trigger !== "loop") {
    return {
      label: "Start schedule…",
      title: "This agent runs again and again on its own. You confirm that first.",
    };
  }
  const loop = (scheds || []).find((sc) => sc && sc.maxRuns && !sc.cron);
  const n = loop && loop.maxRuns;
  return {
    label: loop && loop.state === "finished" ? "Run the loop again…" : "Start loop…",
    title: n ? "Runs up to " + n + " times on its own. You confirm that first."
      : "Runs several times on its own. You confirm that first.",
  };
}

// agentView builds the page in opts.root and hands back load(), which app.js
// calls again on its own beat.
export function agentView(deps, opts) {
  const { h, api, fail, badge, say, fmtTime, fmtWhen = fmtTime, fmtWhenSecs = fmtWhenSecsDefault, fmtDuration, fmtBytes, plural, sessionView, remote, confirmRun, runDialog, wake, refreshSidebar } = deps;
  const { harness, root } = opts;
  let { runner, id } = opts;
  const requestedTab = normalizeTab(opts.tab);
  const deletedTabAddress = requestedTab === "settings" || requestedTab === "maydo";
  const activityAllowed = () => !remote && Boolean(runner && id);
  let description = null; // read once: the harness description rarely moves
  let image = "";         // the sandbox image the agent runs, from the library

  const head = h("div", { class: "agent-top" });
  const meta = h("div", { class: "agent-meta" });
  // The switched-off-connection sentence, once, under the header.
  const offWarn = h("div", {});
  // The queued run's reason and the agent's open sessions, each in its own
  // block under the header: both are about the run above them, and both
  // wear nothing when there is nothing to say.
  const qWarn = h("div", {});
  const openSlot = h("div", {});
  const deletedNote = h("div", { class: "agent-deleted-note", "aria-live": "polite" });
  const oldRunnerNote = h("div", {});
  const endedSlot = h("div", {});
  const tabBar = h("div", { class: "agent-tabs" });
  const asks = h("div", { class: "agent-asks" });
  // One panel per tab; the one that shows is the one not hidden.
  const panels = {
    conversation: h("div", { class: "agent-tabpanel", hidden: true }),
    runs: h("div", { class: "agent-tabpanel", hidden: true }),
    maydo: h("div", { class: "agent-tabpanel", hidden: true }),
    settings: h("div", { class: "agent-tabpanel", hidden: true }),
    activity: h("div", { class: "agent-tabpanel activity-panel", hidden: true }),
  };
  const panelOrder = [panels.conversation, panels.runs, panels.maydo, panels.settings, panels.activity];
  // The address names the tab the page opens on: a deep link to the
  // Settings tab wears the form, and the browser's back button walks the
  // tabs the way it walks any address.
  let tab = TAB_IDS.includes(requestedTab) ? requestedTab : "conversation";
  if (tab === "activity" && !activityAllowed()) tab = "conversation";
  for (const p of panelOrder) p.hidden = true;
  panels[tab].hidden = false;
  // The form's own changes: the save bar wears them and a leave asks.
  let dirtySettings = false;
  let settingsMounted = false;
  // The mounted Settings form, so Run now can save its edits (null until the
  // tab is first opened).
  let settingsEd = null;
  let firstDraw = true;
  let chromeMounted = true;
  let lastMine = [];
  // The runners' own limits, read with the rest of the page: the sentence
  // a queued run wears needs the runner it waits for.
  let picked = false;          // the page picked the run, not the address
  let runnerStatuses = {};
  let runnerViews = {};
  let runnerVersion = null;
  let lastGood = location.hash;
  let restoring = false;
  // The right column: on a phone it is the sheet the Details button opens.
  const side = h("div", { class: "agent-side agent-panel" });
  const sheetScrim = h("div", { class: "sheet-scrim", "aria-hidden": "true", hidden: true,
    onclick: () => setSheet(false) });
  let sheetOpen = false;
  if (remote) {
    // On a phone the column is a dialog over the page: readers are told
    // so, and Escape is the way back out.
    side.setAttribute("role", "dialog");
    side.setAttribute("aria-modal", "true");
    side.setAttribute("aria-label", "Session details");
    document.addEventListener("keydown", (e) => {
      if (e.key === "Escape" && sheetOpen) setSheet(false);
    });
  }
  function setSheet(on) {
    sheetOpen = on;
    side.className = "agent-side agent-panel" + (on ? " sheet-open" : "");
    sheetScrim.hidden = !on;
    detailsBtn.textContent = on ? "Close session details" : "Session details";
    detailsBtn.setAttribute("aria-expanded", on ? "true" : "false");
  }
  const detailsBtn = h("button", {
    class: "details-button", type: "button", "aria-expanded": "false",
    onclick: () => setSheet(!sheetOpen),
  }, "Session details");
  // The session column belongs to the conversation: the Settings tab wears
  // the form at the full width, so the column and the button that opens
  // its sheet step aside while it is worn.
  const split = h("div", { class: "agent-split" },
    h("div", { class: "agent-col" }, remote ? [...panelOrder, asks] : [asks, ...panelOrder]),
    side);
  function paintChrome() {
    const onSettings = tab === "settings";
    side.hidden = onSettings;
    detailsBtn.hidden = onSettings;
    // The hidden side still wears its grid track, which would leave the
    // settings editor overflowing a column narrower than its own minimum:
    // the split drops to one column while the tab is worn.
    split.classList.toggle("solo", onSettings);
    if (onSettings && sheetOpen) setSheet(false);
  }
  // On a phone the conversation is the page: the pending approval reads
  // as the last message of the conversation, not as a header over it.
  function paintRoot() {
    root.replaceChildren(head, meta, openSlot, offWarn, endedSlot, oldRunnerNote, qWarn, deletedNote, tabBar, split, sheetScrim);
    chromeMounted = true;
  }
  paintRoot();

  const consoleText = h("pre", { class: "console" }, "Loading...");
  // The sandbox console and its collapsible are built once and reused. The
  // record view of a finished one-shot run is repainted on every poll, and a
  // fresh <details> always starts closed - so a log the person had opened
  // snapped shut a few seconds later. Keeping one node keeps its open state
  // across the repaint; the console text lives inside it and updates in place.
  const logBox = h("details", { class: "agent-log" },
    h("summary", {}, "Technical log (sandbox console)"),
    h("p", { class: "muted" }, "Everything the sandbox printed while it ran, including the virtual machine starting. Control characters are shown visibly."),
    consoleText);
  let sessionMounted = null;   // the conversation is mounted once and keeps itself current
  let known = null;            // the last job we managed to read
  let jobGone = false;         // the job at this address is not on the runner (it answered 404)
  let runnerDown = false;      // the runner answered with another error, not a missing job
  let agentGone = false;       // the library holds no harness under this name (it answered 404)
  let deletedMode = false;     // the address has a run (or a deleted-only tab) to keep readable
  let scheds = [];             // this harness's schedules, fetched with the rest
  let doc = null;              // the stored harness: its YAML and its check

  let busy = false;
  let stopped = false;
  let activityPanel = null;
  let activityKey = "";

  function clearActivity() {
    if (activityPanel) activityPanel.setActive(false);
    activityPanel = null;
    activityKey = "";
    panels.activity.replaceChildren();
  }

  // forgetRun drops everything that belongs to the previous run address.
  // The next load may keep a job only after reading it for the new address.
  function forgetRun() {
    clearActivity();
    known = null;
    consoleText.textContent = "Loading...";
    jobGone = false;
    runnerDown = false;
    sessionMounted = null;
  }

  // wakePage is what a change on this page answers with: read the page
  // again, and wake the poll if it has stopped. A settled page stops its
  // poll (app.js), so a run begun from here - or an address walked to -
  // must wake it again, or the new run is read once and then frozen.
  function wakePage() {
    load().catch(() => {});
    if (wake) wake();
  }

  // The start answer names the run that began: the page follows it at once,
  // so the new job is what is read next - and the address that follows it
  // finds the page already there.
  function onStarted(r) {
    if (r && r.runner) {
      if (r.runner !== runner || r.id !== id) forgetRun();
      runner = r.runner;
      id = r.id;
      sessionMounted = null;
    }
    wakePage();
  }

  // beforeRun guards Run now against unsaved Settings edits: the button
  // would start the stored agent, not the edits on screen. It asks which
  // version to run. When a field blocks the save, "Save and run" is not
  // offered and the dialog says why. Returns whether Run now should go on.
  async function beforeRun() {
    if (deletedMode) return false;
    if (!dirtySettings || !settingsEd) return true;
    const blocked = settingsEd.isBlocked();
    const opts = blocked
      ? [{ label: "Run the saved version", primary: true }, { label: "Cancel" }]
      : [{ label: "Save and run", primary: true }, { label: "Run the saved version" }, { label: "Cancel" }];
    const note = blocked
      ? "You changed Settings, but some fields are invalid (marked in red) and cannot be saved. Run the version already saved, or cancel and fix them."
      : "You changed Settings but have not saved. Run your changes, or the version already saved.";
    const pick = await askChoice("Start which version of this agent?", opts, note);
    if (!pick || pick === "Cancel") return false;
    if (pick === "Run the saved version") return true;
    const saved = await settingsEd.save();
    if (!saved) return false; // save said why; nothing was started
    dirtySettings = false;
    // A new name made a copy, and this page still stands for the old agent:
    // starting that one would run what the person did not mean.
    if (saved !== harness) {
      say("Saved as " + saved + ". Start it from its own page.");
      return false;
    }
    return true;
  }

  // The Run now path, shared with the All agents list's row menu: the page
  // reads its own last job for where the run would go.
  const { runNow } = makeAgentRunner({
    api, say, fail, harness, remote, confirmRun, fmtWhen,
    getKnown: () => known,
    onStarted,
    refreshSidebar,
    beforeRun,
  });

  // load reads the page again. One at a time: a runner that answers slower
  // than the poll must not stack loads up behind it, or their answers arrive
  // out of order and the console flickers back to an older one.
  let lastJobs = [];
  async function load() {
    if (busy || stopped) return;
    busy = true;
    try {
      await loadOnce();
    } finally {
      busy = false;
    }
  }

  function runEnded(shown) {
    const current = shown || known;
    return jobGone || (Boolean(current) && TERMINAL.has(current.state) && !current.session);
  }

  // settled: the run is over and is not a session, so there is nothing left
  // to watch. app.js stops the poll then - a page left open on last month's
  // run should not keep asking every runner twice a second.
  function settled() {
    // A deleted agent with no run address is the old dead page, and stops.
    // A deleted run is different: its state comes from the runner, so a live
    // run keeps polling. If the runner itself fails, keep asking too; another
    // error is not evidence that the run is gone.
    // It asks on until every runner said whether it still has a run of it.
    if (agentGone && !deletedMode) return runsAsked;
    if (deletedMode && runnerDown) return false;
    const ended = runEnded(known);
    // The agent page's one poll also drives Activity. An ended run keeps that
    // poll until the open Activity tab has had a read with no new events;
    // other tabs retain the old settled behavior.
    if (ended && tab === "activity" && activityPanel && !activityPanel.quiet) return false;
    return ended;
  }

  // look is what a settled page asks instead of a whole load: whether this
  // agent has a run the page does not know. Without it a page opened a moment
  // before its run began showed yesterday's failure for good.
  async function look() {
    const jd = await get(() => api("GET", "/api/jobs"), null);
    if (!jd || !root.isConnected) return;
    const said = (jobs) => jobs.filter((j) => j.harness === harness).map((j) => j.id + j.state).join();
    if (said(jobsKept(lastJobs, jd)) !== said(lastJobs)) await load();
  }

  // syncActivity keeps one shared list for the run at this address. The key
  // includes the run start because retention can only be decided when that
  // start is known; a deleted or replaced run gets a fresh controller.
  function syncActivity(shown) {
    // A hidden tab does not need a hidden table (or its empty row) in the
    // page. Mount the shared list only for the open Activity tab; leaving the
    // tab clears it, and reopening makes a fresh read through the same poll.
    if (tab !== "activity" || !activityAllowed() || stopped || !root.isConnected) {
      clearActivity();
      return;
    }
    const start = (shown || known) && ((shown || known).started || (shown || known).created) || "";
    const key = runner && id ? runner + "\n" + id + "\n" + start : "";
    const ended = runEnded(shown);
    if (activityPanel && activityKey !== key) clearActivity();
    if (!activityPanel) {
      activityPanel = activityList({ h, api, set: setKids }, { job: id, runner, start, ended });
      activityKey = key;
      panels.activity.replaceChildren(activityPanel.el);
    }
    activityPanel.setEnded(ended);
    activityPanel.setActive(true);
  }

  async function loadOnce() {
    // A 404 from the library means the agent is gone, but it does not mean
    // its runs are gone. Keep the old dead page only for an address with no
    // run and no deleted-only tab; a run address gets the run-aware view.
    try {
      doc = await api("GET", "/api/harnesses/" + encodeURIComponent(harness));
      agentGone = false;
      deletedMode = false;
    } catch (err) {
      // Only "there is none" empties the page. Any other failure says nothing
      // about the agent, and what was read last still describes it.
      if (err && err.status === 404) {
        doc = null;
        if (!agentGone) {
          // Deletion is the notice for an open, dirty Settings form. Once the
          // agent is gone there is nothing left to save, so do not ask about
          // those changes on a later navigation.
          dirtySettings = false;
          settingsEd = null;
          settingsMounted = false;
          panels.settings.replaceChildren();
          description = null;
          image = "";
        }
        agentGone = true;
      }
      // A non-404 library failure must not turn a previously deleted agent
      // back into a normal one. On a normal page the existing fallback below
      // still applies.
    }
    const deletedAddress = Boolean(runner && id) || deletedTabAddress || tab === "settings" || tab === "maydo";
    if (agentGone && !deletedAddress) {
      // Its runs outlive it: the newest one is what this name still leads to.
      // Asked until every runner answered once, not on every tick.
      const jd = runsAsked ? null : await get(() => api("GET", "/api/jobs"), null);
      runsAsked = runsAsked || Boolean(jd && Object.keys(jd.errors || {}).length === 0);
      const left = ((jd && jd.jobs) || []).filter((j) => j.harness === harness)
        .sort((a, b) => String(b.created || "").localeCompare(String(a.created || "")))[0];
      if (left && root.isConnected) {
        location.replace("#/job/" + encodeURIComponent(left.runner) + "/" + encodeURIComponent(left.id));
        return;
      }
      deletedMode = false;
      chromeMounted = false;
      deadAgent({ h }, { root, name: harness, unsure: !runsAsked });
      return;
    }
    deletedMode = agentGone;
    if (deletedMode && (tab === "settings" || tab === "maydo")) {
      // Settings and the permission tab describe the stored agent. A deleted
      // agent keeps the run's Conversation and Runs instead.
      applyTab("conversation");
    }
    if (!chromeMounted) paintRoot();
    // A read that failed says nothing: what it said last stays on the page.
    const jd = await get(() => api("GET", "/api/jobs"), null);
    if (jd) { lastJobs = jobsKept(lastJobs, jd); jobsAnswer = jd; }
    const jobs = lastJobs;
    const mine = jobs.filter((j) => j.harness === harness);
    const allR = await get(() => api("GET", "/api/runners"), null);
    if (Array.isArray(allR)) {
      runnerStatuses = {};
      runnerViews = {};
    }
    (Array.isArray(allR) ? allR : []).forEach((r) => {
      if (!r || !r.name) return;
      runnerViews[r.name] = r;
      if (r.status) runnerStatuses[r.name] = r.status;
    });
    // A paired device cannot update a runner and the listener refuses this
    // read. On the computer, read the same version the Runners page uses so
    // updateTo can make the decision without a second comparison here.
    if (!remote && runnerVersion === null) runnerVersion = await get(() => api("GET", "/api/runner-version"), null);
    const newest = mine[0];   // /api/jobs is newest first
    if (!runner || !id) picked = true;
    // An address without a run shows the newest one, and goes on to the next
    // when that is over. A run the person chose stays.
    if (newest && picked && newest.id !== id && (!id || runEnded(known))) {
      if (id) forgetRun();
      runner = newest.runner;
      id = newest.id;
    }
    const sd = await get(() => api("GET", "/api/schedules"), null);
    if (sd) scheds = (sd.schedules || []).filter((sc) => sc.harness === harness);
    // The job at this address is read on its own so a job the runner has
    // cleared (a 404) is told apart from a runner merely out of reach: the
    // first is "no longer on the runner", the second keeps the last job read
    // instead of blanking the page. This read happens even when the library
    // 404'd: the run may still be going under a deleted agent's name.
    let job = null;
    jobGone = false;
    runnerDown = false;
    if (runner && id) {
      try {
        job = await api("GET", "/api/runners/" + encodeURIComponent(runner) + "/jobs/" + encodeURIComponent(id));
      } catch (err) {
        if (err && err.status === 404) jobGone = true;
        else runnerDown = true;
      }
    }
    // A failed address must not borrow a different job from the list: the
    // page keeps only a run it actually read for this address.
    if (job) known = job;
    if (description === null && !agentGone) {
      // The description and the image live in the library, not in the
      // check: read them once, and let a failure leave the meta without
      // them.
      const d = await get(() => api("GET", "/api/agents"), null);
      const hit = ((d && d.agents) || []).find((a) => a && a.name === harness);
      description = (hit && hit.description) || "";
      image = (hit && hit.image) || "";
    }
    // A job the runner has cleared is never shown as the last job read: that
    // would keep a stale session on the page and fetch its conversation,
    // which 404s. The conversation says so instead.
    const shown = jobGone ? null : (job || known);
    // The console is read for every job, sessions included: the tools card
    // reads the HCC-TOOLS line out of it, and a live session installs tools
    // while it runs.
    await loadConsole(shown);
    draw(doc && doc.check ? doc.check : null, shown, mine);
    drawEnded(shown);
    drawConversation(shown);
    syncActivity(shown);
    if (tab === "activity" && activityPanel) await activityPanel.load();
    await loadAsks(shown);
  }

  // get runs one call and answers fallback instead of throwing: this page is
  // built from four sources and one dead runner must not blank the others.
  async function get(fn, fallback) {
    try {
      return await fn();
    } catch {
      return fallback;
    }
  }

  function paintTabs(mine) {
    lastMine = mine;
    const visible = TABS.filter((t) => {
      if (t.id === "activity") return activityAllowed();
      if (deletedMode) return t.id === "conversation" || t.id === "runs";
      return true;
    });
    tabBar.replaceChildren(tabs(h, visible.map((t) => (t.id === "runs"
      ? { id: t.id, label: "Runs (" + mine.length + ")" } : t)), tab, (pick) => setTab(pick)));
    watchTabsFade((tabBar.childNodes || [])[0] || tabBar);
  }

  // On a phone the tab strip scrolls sideways: the tab the page is on comes
  // into view when the page switches to it, so a deep link does not open on
  // a strip whose active word sits off-screen.
  function showActiveTab() {
    const go = () => {
      const list = (tabBar.childNodes || [])[0] || tabBar;
      // childNodes is a NodeList in a browser: it has no find.
      const act = Array.from(list.childNodes || []).find((c) => {
        const cls = (c.className || "").split(" ");
        return cls.includes("tab") && cls.includes("active");
      });
      if (act && act.scrollIntoView) {
        act.scrollIntoView({ block: "nearest", inline: "nearest" });
        // Not flush against the edge: the active word keeps a breath of
        // padding, so the strip never reads as cut off mid-word.
        const lr = list.getBoundingClientRect();
        const ar = act.getBoundingClientRect();
        if (ar.right > lr.right - 16) list.scrollLeft += ar.right - (lr.right - 16);
        else if (ar.left < lr.left + 16) list.scrollLeft -= (lr.left + 16) - ar.left;
      }
    };
    go();
    // The page can grow a scrollbar a tick later - the settings form mounts
    // after its reads and makes the page tall - and a taller page narrows
    // the strip, leaving the active word clipped: a second look once the
    // layout settles.
    setTimeout(go, 0);
  }

  // setTab is the one way onto another tab, from a click or from the
  // address: a form with changes of its own asks before it lets go, and
  // the address follows the tab so the back button walks them.
  function setTab(pick) {
    pick = normalizeTab(pick);
    if (deletedMode && (pick === "settings" || pick === "maydo")) pick = "conversation";
    if (pick === "activity" && !activityAllowed()) pick = "conversation";
    if (pick === tab) return;
    if (dirtySettings && tab === "settings" && !deletedMode) {
      ask("You have unsaved changes to this agent. Leave the Settings tab anyway?").then((ok) => {
        if (ok) { dirtySettings = false; applyTab(pick); }
      });
      return;
    }
    applyTab(pick);
  }

  function applyTab(pick) {
    pick = normalizeTab(pick);
    if (deletedMode && (pick === "settings" || pick === "maydo")) pick = "conversation";
    if (pick === "activity" && !activityAllowed()) pick = "conversation";
    tab = pick;
    if (pick !== "activity") clearActivity();
    for (const p of panelOrder) p.hidden = true;
    panels[tab].hidden = false;
    paintChrome();
    if (tab === "settings") drawSettings();
    paintTabs(lastMine);
    // With a conversation mounted the run keeps its address and the tab
    // rides behind it, so a deep link to one old run survives the switch
    // instead of the tab taking the run's place in the address.
    const want = runner && id
      ? "#/agent/" + encodeURIComponent(harness) + "/" + encodeURIComponent(runner) + "/" + encodeURIComponent(id) + "/" + tab
      : "#/agent/" + encodeURIComponent(harness) + "/" + tab;
    if (location.hash !== want) {
      // The route answers the hash with a setTab for the tab the page is
      // already on, so nothing remounts; the flag keeps guardLeave quiet
      // while the address catches up with the page.
      restoring = true;
      location.hash = want;
      setTimeout(() => { restoring = false; }, 0);
    }
    lastGood = location.hash;
    showActiveTab();
    if (activityPanel) activityPanel.setActive(pick === "activity" && !stopped);
    if (pick === "activity" && activityAllowed() && !stopped) wakePage();
  }

  // guardLeave answers the address when the page would lose unsaved work:
  // the navigation already happened by the time a hashchange fires, so the
  // address goes back first and the question follows. A no keeps the page;
  // a yes walks to where the address wanted to go.
  function guardLeave() {
    if (restoring || !dirtySettings || deletedMode) return;
    const to = location.hash;
    if (to === lastGood) return;
    if (to.indexOf("#/agent/" + encodeURIComponent(harness)) === 0) { lastGood = to; return; }
    restoring = true;
    location.hash = lastGood;
    ask("You have unsaved changes to this agent. Leave anyway?").then((ok) => {
      restoring = false;
      if (ok) { dirtySettings = false; location.hash = to; }
    });
  }
  leaveGuard = guardLeave;

  // followAddressNow re-reads the address into the mounted page: a session
  // chip links to #/agent/<name>/<runner>/<id>, and by the time a
  // hashchange fires the browser has already walked there - without this
  // the conversation keeps the job the page mounted with until a reload.
  // The old conversation's own loops stop when the panel replaces them.
  function followAddressNow() {
    if (!root.isConnected) return;
    let parts;
    try {
      parts = (location.hash || "").replace(/^#\/?/, "").split("/").map(decodeURIComponent);
    } catch {
      return; // a malformed address names nothing; the page keeps what it has
    }
    if (parts[0] !== "agent" || parts[1] !== harness) return;
    // A word that names a tab is the tab's own business (the route answers
    // it with a setTab); only a runner and a job name a conversation.
    if (tabForAddress(parts[2], Boolean(parts[3]))) return;
    const r = parts[2] || "";
    const i = parts[3] || "";
    if (r === runner && i === id) return;
    // A different run address has no cached job yet. Do not let the previous
    // address's job, console, or error state follow it to the new page.
    forgetRun();
    runner = r;
    id = i;
    picked = false;
    wakePage();
  }
  followAddress = followAddressNow;

  // drawSettings mounts the edit form once, the first time the Settings
  // tab is worn: the form reads a dozen things and a person who never
  // opens it should not pay for them.
  function drawSettings() {
    if (deletedMode || settingsMounted) return;
    settingsMounted = true;
    // The form makes the page tall once it mounts, and a tall page narrows
    // the phone's tab strip: the active word gets a look once more after.
    Promise.resolve(harnessEditor({
      h, api, set: setKids, fail, say, badge,
      show: (nodes) => panels.settings.replaceChildren(...(Array.isArray(nodes) ? nodes : [nodes])),
    }, harness, null, {
      embed: (body) => panels.settings.replaceChildren(body),
      onDirty: (d) => { dirtySettings = d; },
    })).then((ed) => {
      // Deletion can arrive while the form's reads are still in flight. Do
      // not remount an editor that can no longer be saved.
      if (agentGone || deletedMode) return;
      settingsEd = ed;
      showActiveTab();
    }, () => {});
  }

  // startTrigger asks for the schedule or the loop this agent carries. A
  // second one of the same agent is easy to add by pressing twice and hard to
  // notice later, so the question names the one that is there.
  async function startTrigger() {
    if (!(await beforeRun())) return;
    const d = await get(() => api("GET", "/api/harnesses/" + encodeURIComponent(harness)), null);
    if (!d || !d.yaml) {
      say("The stored agent could not be read, so nothing was started.", true);
      return;
    }
    const on = (scheds || []).filter((s) => s && (s.state === "active" || s.state === "paused"));
    await runDialog(d.yaml, { saved: true, warn: on.length
      ? "It is scheduled already, on " + [...new Set(on.map((s) => s.runner))].join(", ") + " (" + on[0].state + "). This adds another one beside it." : "" });
  }

  // reachableRunners names the runners that are up, not killed by the kill
  // switch, and fit this agent's target - the ones Run now could start it
  // on. Empty is the only case where the page may say no runner is
  // reachable: an agent that has never run on a reachable runner is "not
  // run yet", not "no runner".
  function reachableRunners() {
    const target = doc && doc.check ? doc.check.target : "";
    return Object.keys(runnerStatuses).filter((n) => {
      const st = runnerStatuses[n];
      return Boolean(st) && !st.killed && (!target || st.target === target);
    });
  }

  // drawOldRunner says when the run's runner, or the only runner Run now
  // could choose, is old enough to need an update. The update decision stays
  // in runners.js: this page only reads its answer and the runner's own
  // version for the sentence. A paired device has no update action, and an
  // update already in progress has nothing new to ask for.
  function drawOldRunner(j) {
    oldRunnerNote.replaceChildren();
    if (remote) return;
    const up = reachableRunners();
    const name = (j && j.runner) || runner || (up.length === 1 ? up[0] : "");
    const r = runnerViews[name];
    if (!r) return;
    const update = hasUpdateButton(r, runnerVersion) ? (updateTo(r, runnerVersion) || r.localUpdate) : "";
    if (!update) return;
    // This is the runner's current version, not the runtime recorded on the job.
    const version = r.status && r.status.version;
    if (!version || version === "unknown") return;
    const failed = j && j.state === "failed";
    const message = failed
      ? "This run failed, and " + r.name + " runs an older hcc (" + version + "). It may already be fixed: update the runner and run it again."
      : r.name + " runs an older hcc (" + version + "). Some things may fail there that are already fixed.";
    oldRunnerNote.replaceChildren(h("div", { class: "info-box agent-old-runner" },
      h("p", {}, message),
      h("a", { href: "#/runners" }, "Runners page")));
  }

  // draw is the header, the meta and everything but the conversation.
  function draw(c, j, mine) {
    const state = j ? j.state : "unknown";
    const done = j ? TERMINAL.has(state) : false;
    const up = reachableRunners();
    const hasCheck = Boolean(c) && c.valid;
    // The runner this agent would run on: the current job's, or the one
    // the page has picked. A stopped one refuses the run, and the page
    // says so beside the button instead of letting the press fail.
    const targetRunner = (j && j.runner) || runner;
    const stoppedRun = Boolean(targetRunner && runnerStatuses[targetRunner] && runnerStatuses[targetRunner].killed);
    let runAct = null;
    if (!deletedMode) {
      if (c && c.valid && c.trigger) {
        // Starting a harness with a trigger adds a schedule or a loop: the
        // runner runs it again on its own, without asking. The confirmation
        // that says so opens right here, not behind the editor's Run button.
        const words = triggerWords(c.trigger, scheds);
        runAct = remote ? h("a", {
          // A paired device may not add one; the page behind the link says so.
          class: "button primary", href: "#/harness/" + encodeURIComponent(harness), title: words.title,
        }, words.label)
          : h("button", { class: "primary", type: "button", title: words.title, onclick: () => startTrigger() }, words.label);
      } else if (c && c.valid && c.offConnection) {
        // Its model's connection is switched off: the run would be
        // refused, so the button is off and the sentence is said out
        // loud below, not hidden in a hover.
        runAct = h("button", { class: "primary", type: "button", disabled: true }, "Run now");
      } else if (stoppedRun) {
        // Its runner refuses new jobs after Stop all: the same shape as
        // the switched-off connection - the button is off and the way back
        // is said out loud below, because a disabled button's tooltip is
        // shown by no browser and read by no phone.
        runAct = h("button", { class: "primary", type: "button", disabled: true }, "Run now");
      } else {
        runAct = h("button", { class: "primary", type: "button", onclick: () => runNow() }, "Run now");
      }
    }
    // The mockup's row: the dots and the run at the right. Editing lives on
    // the Settings tab now, not in a button beside the run.
    const acts = [];
    acts.push(detailsBtn);
    // The dots hold what does not fit in the row: stopping a run that is
    // still alive, ending a session from a phone, where the reply row
    // carries no End, and deleting the agent - which never depends on
    // what is running, so the dots are always there, the way the runner's
    // header always wears its own. Both detail headers then read
    // [dots][primary], and the danger item wears the divider rowMenu
    // draws before it.
    const items = [];
    if (!done && j) items.push({ label: "Cancel run", fn: () => stop(j) });
    if (remote && j && j.session && !TERMINAL.has(j.state)) items.push({ label: "End session", fn: () => endFromSheet(j) });
    if (!remote && !deletedMode) items.push({ label: "Delete agent", icon: "trash", danger: true, fn: () => deleteAgent({ api, say, fail, refreshSidebar }, harness) });
    if (items.length) acts.push(rowMenu(h, harness, items, { bordered: true }));
    if (runAct) acts.push(runAct);
    // A never-run agent on a reachable runner wears no state pill: there is
    // no run to describe, and "unknown" would claim no runner answered when
    // one did. With no runner reachable the pill keeps saying unknown.
    pageHead(h, head, harness, j || up.length === 0 ? [statePill(h, state, j && j.limit)] : [], acts);
    // Said out loud under the actions, where a phone reads it too.
    // A disabled button's tooltip is shown by no browser and read by no
    // phone - the sentence lives in this box, next to the button.
    const warns = [];
    if (c && c.valid && c.offConnection) {
      warns.push(h("div", { class: "warn-box" }, c.offWhy, " ",
        h("a", { href: "#/models" }, "Switch it on at the Models page")));
    }
    if (stoppedRun) {
      warns.push(h("div", { class: "warn-box" },
        "Its runner " + targetRunner + " refuses new jobs after Stop all. ",
        h("button", {
          class: "button", type: "button",
          onclick: async () => {
            try {
              await api("POST", "/api/runners/" + encodeURIComponent(targetRunner) + "/resume");
              say(targetRunner + " accepts jobs again.");
              await loadOnce();
            } catch (err) {
              fail(err);
            }
          },
        }, "Accept jobs again on " + targetRunner),
        " ",
        h("a", { href: "#/runners" }, "Runners")));
    }
    offWarn.replaceChildren(...warns);
    // A queued run wears the reason it is queued under the header: which
    // runner is full and who holds its slots, so the wait is a story and
    // not a word. The short form, as the runs table wears it under its row.
    const qReason = j && j.state === "queued" ? queuedReasonPlain(j, mine, runnerStatuses[j.runner]) : "";
    qWarn.replaceChildren(...(qReason ? [h("p", { class: "muted agent-qreason" }, qReason)] : []));
    if (deletedMode) {
      const lastReadEnded = Boolean(known) && TERMINAL.has(known.state);
      const notice = jobGone
        ? "This agent was deleted, and this run is no longer on the runner."
        : runnerDown && lastReadEnded
          ? "This agent was deleted. The runner does not answer; this is what was last read."
          : runnerDown
            ? "This agent was deleted. The runner does not answer; the run may still be going."
            : "This agent was deleted. What it did is still here.";
      deletedNote.replaceChildren(h("p", { class: "agent-deleted-note" }, notice));
    } else {
      deletedNote.replaceChildren();
    }
    drawOldRunner(j);
    drawOpen(mine);

    // The one line under the header: what it does, where it runs, when it
    // last ran and for how long, and how much it may touch. The runner's
    // name is the one word on the line that is not muted. While a run is
    // going the line speaks of this run - "open since" for a session a
    // person can still answer, "running since" for a turn in flight - and
    // "last run …, took …" only once the run has ended: the present must
    // not read as history, and history must not hide the present.
    const parts = [description || null];
    // Where it runs: the current job's runner, the one the page picked, or -
    // for an agent that has never run - the single reachable runner, so the
    // line names a place even before there is a run.
    const where = (j && j.runner) || runner || (up.length === 1 ? up[0] : null);
    parts.push(where ? h("span", {}, "runs on ", h("b", {}, where)) : null);
    // The harness this agent runs and its version: the run's own record
    // when there is one - what it ran with, kept even after an update -
    // else the runner's manifest for the agent's image, what it would run
    // with. No manifest says nothing: no version is ever guessed.
    const rt = (j && j.runtime) || manifestHarness(runnerStatuses[(j && j.runner) || runner], image);
    const rtLabel = rt ? harnessLabel(rt.name, rt.version) : "";
    parts.push(rtLabel ? h("span", {}, rtLabel) : null);
    // The header speaks about the run the page shows. A deep link to one
    // old run must not wear the newest run's time as its own: when the
    // shown run is not the newest, the line says "the run shown finished"
    // and names its own moment; the newest run's time stays off the page
    // until the page shows it.
    const shown = j && j.finished ? j : null;
    const newest = (mine || [])[0];
    const lastRun = shown || (mine || []).find((x) => x && x.finished) || null;
    const live = j && !TERMINAL.has(j.state);
    const openNow = live && (j.state === "waiting" || j.state === "awaiting_approval");
    parts.push(live
      ? h("span", {}, openNow
        ? "open since " + fmtWhen(j.started || j.created)
        : j.started ? "running since " + fmtWhen(j.started)
          : j.state === "queued" ? "queued" : "starting up")
      : lastRun
        ? h("span", {}, (shown && newest && shown.id !== newest.id ? "the run shown finished " : "last run ") +
          fmtWhen(lastRun.finished) +
          (lastRun.started ? ", took " + fmtDuration(lastRun.started, lastRun.finished) : ""))
        : deletedMode ? "run record unavailable" : "has not run yet");
    if (hasCheck && c.risk) parts.push(riskChip(h, c.risk, c.reasons));
    pageMeta(h, meta, parts);

    paintTabs(mine);
    drawRuns(mine);
    if (deletedMode) panels.maydo.replaceChildren();
    else drawMaydo(c, j, mine, scheds, hasCheck);
    // The Settings tab wears the form, mounted the first time it shows. A
    // deleted agent has no stored definition to edit, so its form is removed.
    if (deletedMode) panels.settings.replaceChildren();
    else if (tab === "settings") drawSettings();
    drawSide(c, j, hasCheck);
    paintChrome();
    // The first draw answers the address: a deep link to a tab other than
    // the first brings its word into view on the phone's scrolling strip.
    if (firstDraw) {
      firstDraw = false;
      if (tab !== "conversation") showActiveTab();
    }
  }

  // The runs tab is the Runs page's table in a narrow column: the same
  // columns, the same pills, the same "open" - a bullet list was the one
  // place on the page that never went through the shared table. The link
  // is the Runs page's own hash, not the API path jobPath() serves.
  const runHash = (j) => "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id);

  function drawRuns(mine) {
    const table = listTable(h, {
      columns: [
        { key: "state", label: "State", render: (j) => statePill(h, j.state, j.limit) },
        { key: "started", label: "Started", render: (j) => h("span", { class: "nowrap" }, fmtWhen(j.started || j.created)) },
        { key: "duration", label: "Duration", render: (j) => h("span", { class: "nowrap" }, fmtDuration(j.started, j.finished)) },
        {
          key: "usage", label: "Usage",
          render: (j) => (j.usage
            ? h("span", { class: "nowrap", title: usageTitle(j.usage) }, fmtUsageEngine(j.usage))
            : h("span", {
                class: "muted nowrap",
                title: "No usage recorded: the job used no model, or the runner no longer has its details",
              }, UNKNOWN)),
        },
        {
          key: "results", label: "Artifacts",
          render: (j) => (j.results && j.results.files > 0
            ? h("span", { class: "nowrap" }, plural(j.results.files, "file"))
            : h("span", { class: "muted nowrap", title: "No files handed back" }, UNKNOWN)),
        },
      ],
      rows: mine.slice(0, MAX_RUNS),
      empty: noRuns(jobsAnswer, "No runs yet."),
      chrome: false,
      // The agent column is narrower than the runs page: the compact
      // cells let all five columns fit without a sideways scroll. The
      // table wears the runs page's card frame, and its stacked rows and
      // act row on a phone come with the standard table. No "open" column:
      // the row click opens the run, the way the schedules table does - a
      // bare "open" beside a row that already opens is a word with no work.
      cls: "runs-compact",
      onRow: (j) => { location.hash = runHash(j); },
    });
    panels.runs.replaceChildren(table.el);
  }

  function drawMaydo(c, j, mine, scheds, hasCheck) {
    const unknown = h("p", { class: "muted" }, "Cannot tell: the stored agent could not be read.");
    const reach = (hasCheck && c.reach) || { hosts: [] };
    const hosts = reach.hosts || [];
    panels.maydo.replaceChildren(
      // Said once, at the top: the panel describes the harness as it is
      // stored now, which someone may have edited while this run was going.
      h("p", { class: "agent-note muted" },
        "What the stored agent says now, not what this run was given."),
      section("May reach",
        !hasCheck ? unknown
          : hosts.length === 0 ? h("p", { class: "muted" }, "It has no network.")
          // The port is nearly always 443, so it rides on the explanation
          // rather than in the middle of every line.
          : h("ul", { class: "agent-hosts" }, hosts.map((host) => tip(h("li", {
            class: "agent-host",
          }, host.host), "It may connect to " + host.host + " on port " +
            (host.ports || [443]).join(", ") + ", and to nothing else it does not name."))),
        hasCheck && reach.private ? h("p", { class: "muted" }, "It may also reach machines on your own network.") : null),
      section("Limits",
        // Labelled: an unlabelled pair of numbers under "Limits" reads as
        // what is still allowed, not as what the last run spent. The limits
        // themselves are not repeated here in a second voice: the engine's
        // own budget line in the Risk list says them once, the way the
        // policy says them, and the budget card sets the spent against the
        // limit in the same numbers.
        h("p", {}, j && j.usage
          ? "Last run used " + numEngine(j.usage.inputTokens) + " in / " + numEngine(j.usage.outputTokens) + " out" +
            (j.usage.costKnown ? " (" + moneyEngine(j.usage.costUSD, 4) + ")" : "")
          : "nothing spent yet"),
        j && j.parent ? h("p", { class: "muted" }, "Shared with the agent that started it.") : null),
      section("Risk",
        hasCheck && c.risk ? h("p", {}, badge(c.risk, c.risk, c.risk)) : unknown,
        hasCheck && c.reasons && c.reasons.length
          ? h("ul", {}, c.reasons.map((r) => h("li", {}, r))) : null,
        hasCheck && c.explain && c.explain.length
          ? h("ul", { class: "muted" }, c.explain.map((r) => h("li", {}, r))) : null),
      // A supervisor decides its agents' gates only while a person lets it.
      // The count is its own limit, written on the job when it started.
      ...(j && j.supervise && j.supervise.maxPerDay ? [section("Approving",
        h("p", {}, "Approved in the last day: " + approvedToday(j.supervise) +
          " of " + j.supervise.maxPerDay + "."),
        j.supervise.approveRevoked
          ? h("p", {}, "Approving was taken away: only you can answer its agents' requests now.")
          : settled() ? null : h("p", {},
            h("button", { class: "danger", type: "button", onclick: () => takeAway(j) }, "Take away approving"),
            h("span", { class: "muted" }, " It cannot decide any more; only you can answer its agents.")))] : []),
      section("Schedule", scheds.length === 0 ? h("p", { class: "muted" }, "It runs when you start it.")
        : h("ul", {}, scheds.map((sc) => h("li", {},
          h("a", { href: "#/schedules" }, sc.cron || "on a loop"),
          " " + sc.state + (sc.nextRun ? ", next " + fmtWhen(sc.nextRun) : ""),
          // Same warning as the Schedules page: this one cannot run. A
          // finished schedule can not fire again, so it stays quiet.
          sc.offConnection && sc.state !== "finished"
            ? h("div", { class: "small" }, badge("cannot run: connection off", "failed", "off"))
            : null)))));
  }

  // drawSide is the right column: the four cards the mockup stacks there.
  function drawSide(c, j, hasCheck) {
    const reach = (hasCheck && c.reach) || { hosts: [] };
    const hosts = reach.hosts || [];
    // The bar wears the conservative charge (measured plus the bound a cut
    // stream is charged); the words wear the measured count and say how much
    // of the charge was never measured, so a stopped run is not shown as
    // having used tokens it may never have generated.
    const used = j && j.usage ? (j.usage.inputTokens || 0) + (j.usage.outputTokens || 0) : 0;
    const unmeasured = j && j.usage ? (j.usage.unmeasured || 0) : 0;
    const measured = used - unmeasured;
    const maxTokens = hasCheck ? c.maxTokens : 0;
    const maxCost = hasCheck ? c.maxCostUSD : 0;
    const width = maxTokens ? Math.min(100, Math.round((used / maxTokens) * 1000) / 10) : 0;
    // The bar's width is a CSSOM write, not a style attribute: the served
    // page's CSP takes styles only from its own sheets.
    const fill = h("i");
    fill.style.width = width + "%";
    // A never-run agent is not "unknown": its own spec already says where it
    // would run and with which model, so the card names them instead of
    // claiming nobody can tell. The model wears an ellipsis with the whole
    // name in the title when it is too long for the card.
    const specTarget = hasCheck && c ? c.target : "";
    const specModel = hasCheck && c ? c.model : "";
    const modelName = (j && j.model) || specModel;
    side.replaceChildren(
      card(h, "This session",
        h("div", { class: "agent-kv" },
          h("span", {}, "State"), h("span", {}, j ? statePill(h, j.state, j.limit) : statePill(h, deletedMode ? "unknown" : "not_run")),
          h("span", {}, "Runner"), h("span", {}, (j && j.runner) || reachableRunners().join(" or ") || specTarget || "unknown"),
          // The harness this run recorded, beside the runner: the run keeps
          // what it ran with, even after an update.
          j && j.runtime ? h("span", {}, "Harness") : null,
          j && j.runtime ? h("span", {}, harnessLabel(j.runtime.name, j.runtime.version)) : null,
          h("span", {}, "Model"), modelName
            ? h("span", { class: "mono agent-model", title: modelName }, modelName)
            : h("span", { class: "mono" }, "not known until a run reports it"),
          h("span", {}, "Started"), h("span", {}, j && j.started ? fmtWhen(j.started) : "-"),
          // The mockup's card has no supervised case; when there is one, the
          // page still says who decides for this agent.
          j && j.supervisor ? h("span", {}, "Supervised by") : null,
          j && j.supervisor ? h("span", {}, j.supervisor) : null)),
      card(h, "Budget",
        h("div", { class: "agent-budget-top" },
          h("b", { title: usageTitle(j && j.usage) },
            numEngine(measured) + " tokens" + (unmeasured > 0 ? " + up to " + numEngine(unmeasured) + " not measured" : "")),
          h("span", { class: "muted" }, maxTokens ? "of " + numEngine(maxTokens) : hasCheck ? "no limit written" : "limit not known")),
        h("div", { class: "agent-bar" }, fill),
        h("small", { class: "muted" }, [
          maxCost
            // A model without a known price has a cost nobody knows; "$0.00"
            // would say the run was free.
            ? (measured + unmeasured > 0 && !j.usage.costKnown ? "cost not known, limit " + moneyFixed(maxCost)
              : moneyFixed((j && j.usage && j.usage.costUSD) || 0) + " of " + moneyFixed(maxCost))
            : hasCheck ? "no spend limit written in the agent" : "spend limit not known",
          hasCheck && c.maxTimeout ? "stops after " + fmtTimeout(c.maxTimeout) : null,
        ].filter(Boolean).join(" · "))),
      card(h, "May reach",
        hosts.length === 0 && hasCheck
          ? h("p", { class: "muted" }, "It has no network.")
          : chipCap(h, deps, hosts, (host) => tip(h("span", { class: "agent-tag" }, host.host),
            "It may connect to " + host.host + " on port " +
            (host.ports || [443]).join(", ") + ", and to nothing else it does not name."),
            { title: "Hosts this agent may reach", name: (x) => x.host }),
        !hasCheck ? h("p", { class: "muted" }, deletedMode ? "Not known: the agent was deleted." : "Cannot tell: the stored agent could not be read.")
          : reach.private ? h("p", { class: "muted agent-note" }, "Nothing else on the internet. May also reach your own network.") : null),
      card(h, "Tools in the sandbox",
        toolsFromConsole(consoleText.textContent).length
          ? chipCap(h, deps, toolsFromConsole(consoleText.textContent), (t) => h("span", { class: "agent-tag" }, t),
            { title: "Tools reported in the sandbox", name: (x) => x })
          : h("p", { class: "muted" }, j && TERMINAL.has(j.state) ? "None beyond the image's own." : "Nothing reported yet.")));
  }

  // drawOpen wears the agent's live runs as one slim line under the header
  // meta: each run a chip - its start time and the state word in the state's
  // colour, linked to the conversation, the one the conversation shows
  // outlined with the word "shown" inside - and a small End beside it that
  // asks first, as the End session button does. Working runs belong on this
  // line as much as waiting ones: a run started while another is open must
  // appear here at once (the user's complaint was that the second run did
  // not appear at the top), not wait until it asks something. A card between
  // the header and the tabs pushed the tabs down, and two bare links could
  // not be told apart.
  function drawOpen(mine) {
    const live = liveJobs(mine, harness);
    if (!live.length) { openSlot.replaceChildren(); return; }
    const shown = known && known.id ? known.id : "";
    // Two runs started in the same minute would wear the same word on their
    // chips, and a row of identical chips is a row nobody clicks with
    // intent. When a minute wears two runs, the chips of that minute wear
    // seconds too. The shown chip is plain text inside its ring: it is not
    // a way out, it is where you already are.
    const minutes = live.map((j) => {
      const d = new Date(j.started || j.created || 0);
      return isNaN(d) ? "" : d.toDateString() + " " + d.getHours() + ":" + d.getMinutes();
    });
    const clash = minutes.some((m, i) => m !== "" && minutes.indexOf(m) !== i);
    openSlot.replaceChildren(h("p", { class: "agent-open-line" },
      h("span", {}, live.length + (live.length === 1 ? " run going:" : " runs going:")),
      ...live.map((j) => {
        const at = clash ? fmtWhenSecs(j.started || j.created) : fmtWhen(j.started || j.created);
        const word = liveStateWord(j.state);
        const isShown = j.id === shown;
        return h("span", {
          class: "agent-open-chip" + (isShown ? " shown" : ""),
          // The outline marks the shown run; aria-current carries that to a
          // screen reader, because the words alone cannot say it.
          ...(isShown ? { "aria-current": "true" } : {}),
        },
          isShown
            ? h("span", { class: "agent-open-time", title: "This is the conversation shown." },
              dot(h, jobDot(j.state)), " " + at + " " + word)
            : h("a", {
              class: "agent-open-time",
              href: agentHash({ harness, runner: j.runner, id: j.id }),
              title: "Show the conversation of the run (" + word + " since " + at + ")",
            }, dot(h, jobDot(j.state)), " " + at + " " + word),
          h("button", {
            class: "agent-open-end pill-hit", type: "button",
            "aria-label": "End the run (" + word + " since " + at + ")",
            title: "End the run (" + word + " since " + at + ")",
            onclick: () => endFromSheet(j),
          }, "End"));
      })));
  }

  // drawEnded says why the run ended, above the tabs: every tab shows it, and
  // so does a session's run, whose conversation is a view of its own. It once
  // stood in the record of a one-shot run only, and a session that failed
  // before its first word gave no reason anywhere on the page.
  function drawEnded(j) {
    // "stopped" alone is what the pill beside the name says already.
    const why = !jobGone && j && j.error && j.error !== "stopped" ? j.error : "";
    endedSlot.replaceChildren(...(why ? [h("div", { class: "agent-error error-box" }, "Why it ended: ", why)] : []));
  }

  function drawConversation(j) {
    // The job at this address is not on the runner any more. Say so, and do
    // not mount a session for it: a cleared job's conversation 404s, and the
    // last job read must not keep a stale session on the page.
    if (jobGone) {
      sessionMounted = null;
      panels.conversation.replaceChildren(h("p", { class: "muted" },
        "This run is no longer on the runner - its job was cleared from the list."));
      return;
    }
    if (deletedMode && !j) {
      sessionMounted = null;
      panels.conversation.replaceChildren(h("p", { class: "muted" }, runnerDown
        ? "The run cannot be read while the runner does not answer."
        : "No run is available to show."));
      return;
    }
    if (j && j.session) {
      const path = jobPath(j);
      if (sessionMounted !== path) {
        sessionMounted = path;
        // The mockup's left column is one card: the chat and the composer
        // inside it, no heading and no facts of its own - the right column
        // carries the facts.
        panels.conversation.replaceChildren(h("div", { class: "card agent-chat" },
          sessionView({ h, api, fail, badge, fmtTime, remote }, path, j,
            // The turn ending is the page's cue to read again at once: the
            // runner moves the job the moment the turn ends, so the header
            // pill, the State card and the sidebar's row follow the words
            // in the same tick instead of a poll later.
            { bare: true,
              onTurnEnd: () => { wakePage(); if (refreshSidebar) refreshSidebar(); },
              // Ending the session is the sidebar's cue too: its row drops
              // the running word at once instead of on the next poll.
              onEnded: () => { wakePage(); if (refreshSidebar) refreshSidebar(); } })));
      }
      return;
    }
    sessionMounted = null;
    const kids = [];
    // A run stopped at the turn limit never gave an answer; Claude Code's
    // "Error: Reached max turns" line is the stop, not a reply, so it is not
    // shown as the answer. (A session run still shows its trail below.)
    const stoppedEarly = Boolean(j) && (j.limit === "turns" || ["cancelled", "timed_out", "over_budget"].includes(j.state));
    // Where the answer is waited for, not in the side column: on a phone that
    // column is a sheet nobody has open.
    const trouble = hostErrBox(h, j);
    if (trouble) kids.push(trouble);
    const answer = j && TERMINAL.has(j.state) ? agentAnswer(consoleText.textContent) : null;
    // A session run's console is Claude Code's stream-json. Read it the way
    // the live conversation reads it - the agent's words and its tool rows -
    // instead of showing a wall of JSON; the raw lines stay in the technical
    // log below.
    const stream = streamEvents(consoleText.textContent);
    // The console never carries the prompt, and the harness may have been
    // edited since the run: the run's own prompt, stored on the job at
    // submit, is the first message the record view shows, the way the live
    // conversation opens with the person's words. A job stored before the
    // runner kept the prompt has none, and shows none - the record never
    // invents words that were not sent. An agent that never ran has no run
    // to open with: the record view stays shut for it.
    const prompt = j ? (j.prompt || "") : "";
    // Whether the agent's own words came as stream-json is asked before the
    // prompt joins them: a one-shot run of an older image prints plain text,
    // and the prompt alone once passed for its conversation - the page showed
    // the question and never the answer.
    const streamed = stream.length > 0;
    if (prompt) {
      // Under its own heading: a run without an answer once showed the
      // question under "Answer".
      kids.push(h("h2", {}, "Prompt"),
        h("div", { class: "agent-asked" }, ...streamRows(h, [{ kind: "text", author: "user", text: prompt }])));
    }
    if (prompt || streamed || answer !== null) {
      // What the agent said, then what it made, then the machine noise - in
      // that order, because that is the order a person wants it in.
      kids.push(h("h2", {}, "Answer"));
      if (streamed) kids.push(h("div", { class: "agent-answer" }, ...streamRows(h, stream)));
      if (!streamed) {
        kids.push(stoppedEarly && (j.limit === "turns" || !answer) ? h("p", { class: "muted agent-noanswer" }, "The run was stopped before it gave an answer.")
          : answer ? h("div", { class: "agent-answer md-body" }, ...renderMarkdown(h, answer))
          : h("p", { class: "muted agent-noanswer" }, answer === "" ? "The agent printed nothing."
            : j && j.state === "queued" ? "Waiting for a free slot. The answer appears here when the run ends."
              : "Working… The answer appears here when the run ends."));
      } else if (!TERMINAL.has(j.state)) {
        kids.push(h("p", { class: "muted agent-noanswer" }, "Working…"));
      } else if (stoppedEarly && stream[stream.length - 1].kind !== "text") {
        // Its steps stand above; what is missing is the end of them.
        kids.push(h("p", { class: "muted agent-noanswer" }, "The run was stopped before it gave an answer."));
      }
      kids.push(
        ...results(j),
        logBox);
    } else if (j) {
      kids.push(...results(j));
      kids.push(h("h2", {}, "Console"),
        h("p", { class: "muted" }, "What the sandbox printed while it ran. Control characters are shown visibly."),
        consoleText);
    }
    // A never-run agent has no console to read: the dark "No run to read."
    // box and the sentence below it said the same thing twice, so the box is
    // left out and only the sentence stands.
    if (!j) {
      // Never run is not the same as nowhere to run: with a reachable runner
      // the page says the run has not happened yet and where it would go,
      // and only a genuinely unreachable world says no runner.
      const up = reachableRunners();
      const c = doc && doc.check && doc.check.valid ? doc.check : null;
      const on = (scheds || []).filter((s) => s && s.state === "active");
      if (up.length > 0 && c && c.trigger) {
        // It starts by itself, so the sentence names what does that.
        kids.push(h("p", { class: "muted" }, on.length
          ? "Not run yet. It starts on its own on " + [...new Set(on.map((s) => s.runner))].join(", ") + "; Schedules says when."
          : "Not run yet. \u201c" + triggerWords(c.trigger, scheds).label.replace("…", "") + "\u201d lets it run on its own."));
      } else if (up.length === 0) {
        kids.push(h("p", { class: "muted" },
          "No runner reachable, so there is nothing to show about this agent yet."));
      } else if (up.length === 1) {
        kids.push(h("p", { class: "muted" }, "Not run yet. Run now starts it on " + up[0] + "."));
      } else {
        kids.push(h("p", { class: "muted" },
          "Not run yet. Run now starts it on one of " + up.join(", ") + "."));
      }
    }
    panels.conversation.replaceChildren(...kids);
  }

  function results(j) {
    const r = j.results;
    if (!r) {
      return TERMINAL.has(j.state)
        ? [h("h2", {}, "Artifacts"), h("p", { class: "muted" }, "This run handed nothing back.")]
        : [];
    }
    const out = [h("h2", {}, "Artifacts")];
    if (r.files > 0) {
      out.push(h("p", {}, plural(r.files, "file") + ", " + fmtBytes(r.bytes) + ". ",
        h("button", { type: "button", onclick: () => download(j) }, "Download (.tar)")),
      h("p", { class: "muted" }, "Written by the agent: review it like any download before running anything in it."));
    } else {
      out.push(h("p", { class: "muted" }, "No files."));
    }
    if (r.error) out.push(h("div", { class: "error-box" }, "Problem: " + r.error));
    if (r.skipped && r.skipped.length) {
      out.push(h("p", { class: "muted" }, "Left out (only plain files and folders with safe names are kept):"),
        h("ul", {}, r.skipped.map((sk) => h("li", {}, h("code", {}, sk)))));
    }
    return out;
  }

  async function endFromSheet(j) {
    // The end flag reaches the guest between turns, so ending a working
    // session does nothing until the turn ends. While the agent works,
    // ending is a three-way decision (the lead's case ran four minutes of
    // thinking on an End that never arrived): end now cancels the job.
    let pick;
    if (j.state === "running") {
      pick = await endTurnChoice();
    } else {
      pick = (await ask("End this session? The agent is closed and the job finishes with its artifacts.")) ? "end" : "Cancel";
    }
    if (pick === null || pick === "Cancel") return;
    try {
      if (pick === endNowLabel) {
        await api("POST", jobPath(j) + "/cancel");
        say("Stopping...");
        // The job is over at once, so the conversation must not keep
        // ticking "working" under a header that says stopped: remount it on
        // the new job. "End after this turn" leaves the job going, and the
        // view keeps ticking until the turn ends on its own.
        sessionMounted = null;
      } else {
        await api("POST", jobPath(j) + "/end");
        say("The session is ending.");
      }
      // The sidebar's row drops the running word at once, as it does on a
      // turn end and on End session.
      if (refreshSidebar) refreshSidebar();
      await load();
    } catch (err) {
      fail(err);
    }
  }

  function section(title, ...kids) {
    return h("section", { class: "agent-sec" }, h("h2", {}, title), ...kids.filter(Boolean));
  }

  function jobPath(j) {
    return "/api/runners/" + encodeURIComponent(j.runner) + "/jobs/" + encodeURIComponent(j.id);
  }

  async function loadConsole(j) {
    if (!j) {
      consoleText.textContent = "No run to read.";
      return;
    }
    try {
      const c = await api("GET", jobPath(j) + "/console");
      const atBottom = consoleText.scrollTop + consoleText.clientHeight >= consoleText.scrollHeight - 8;
      consoleText.textContent = c.text || "(nothing yet)";
      if (atBottom) consoleText.scrollTop = consoleText.scrollHeight;
    } catch (err) {
      consoleText.textContent = "Console unavailable: " + err.message;
    }
  }

  let jobsAnswer = null, runsAsked = false;
  let lastAsks = [], lastDecisions = [], askedKey = "";
  async function loadAsks(j) {
    if (!j) {
      asks.replaceChildren();
      return;
    }
    const [d, dd] = await Promise.all([
      get(() => api("GET", "/api/approvals"), null),
      get(() => api("GET", "/api/approvals/decisions"), null),
    ]);
    // A question that waits must not vanish because one read failed.
    if (d) lastAsks = d.approvals || [];
    if (dd) lastDecisions = dd.decisions || [];
    const mine = lastAsks.filter((a) => a.jobId === j.id && a.runner === j.runner);
    const done = lastDecisions
      .filter((a) => a.jobId === j.id && a.runner === j.runner)
      .slice(-3).reverse();
    const key = mine.map((a) => a.id).join();
    asks.replaceChildren(...mine.map((a) => askCard(a)), ...done.map(decidedRow));
    // The strip over every page leaves out what this page shows itself.
    if (key !== askedKey && deps.asksChanged) deps.asksChanged();
    askedKey = key;
  }

  function askCard(a) {
    const decide = (approve) => async () => {
      if (!(await ask(approvalQuestion(a, approve)))) return;
      try {
        await api("POST", "/api/runners/" + encodeURIComponent(a.runner) + "/approvals/" + encodeURIComponent(a.id),
          { approve: approve });
        say(approve ? "Approved: the agent continues." : "Denied: the agent is told no.");
        await loadAsks(known);
      } catch (err) {
        fail(err);
      }
    };
    return h("div", { class: "approval", "data-ask": a.id },
      h("h2", {}, "It asks to: ", (a.actions || []).join(", ")),
      h("p", {}, h("code", {}, a.method + " " + a.host + a.path)),
      a.details && a.details.length > 0 && h("ul", {}, a.details.map((d) => h("li", {}, h("code", {}, d)))),
      h("p", { class: "muted" }, "It refuses itself at " + fmtWhen(a.expires) + " if nobody decides."),
      h("div", { class: "actions" },
        h("button", { class: "primary", type: "button", onclick: decide(true) }, "Approve"),
        h("button", { class: "danger", type: "button", onclick: decide(false) }, "Deny")));
  }

  // decidedRow names who answered a gate of this run, and why. A supervisor
  // deciding for another agent is exactly the thing a person reads back.
  function decidedRow(a) {
    return h("p", { class: "muted agent-decided" },
      (a.approved ? "Approved" : "Denied") + " by " + a.decidedBy +
      (a.reason ? ": " + a.reason : "") + ".");
  }

  // approvedToday counts the supervisor's approvals still inside its rolling
  // day. The runner counts the same way when it spends the budget; this is
  // the same record, read out.
  function approvedToday(sup) {
    const day = 24 * 3600 * 1000;
    const now = Date.now();
    return (sup.approvalsAt || []).filter((t) => now - new Date(t).getTime() < day).length;
  }

  async function takeAway(j) {
    if (!(await ask("Take approving away from this supervisor?\n\n" +
      "It cannot decide its agents' requests any more — only you can answer them, until this run ends."))) return;
    try {
      await api("POST", jobPath(j) + "/revoke-approve");
      say("Approving taken away: only you can answer its agents now.");
      await loadOnce();
    } catch (err) {
      fail(err);
    }
  }

  async function stop(j) {
    if (!(await ask(cancelQuestion))) return;
    try {
      await api("POST", jobPath(j) + "/cancel");
      say("Stopping...");
      await load();
    } catch (err) {
      fail(err);
    }
  }

  async function download(j) {
    try {
      const r = await api("POST", jobPath(j) + "/download");
      location.assign(r.url);
    } catch (err) {
      fail(err);
    }
  }

  // stopPage is the page lifecycle, not the run's Cancel run action above.
  function stopPage() {
    stopped = true;
    clearActivity();
  }

  // showsAsk says whether this page has the approval on screen itself.
  const showsAsk = (id) => [...asks.children].some((c) => c.getAttribute("data-ask") === id && c.getClientRects().length > 0);

  return { root, load, look, settled, setTab, stop: stopPage, showsAsk };
}
