// activity.js is the Activity page (ADR-0034): what this Control Center does
// right now and what it just did, one sentence a row, newest first. The rows
// come from GET /api/activity, which only the computer's own page may read;
// they are built from a fixed set of fields, and this page writes them as text.
//
// The list follows new events until the person reads: scrolled down, on a later
// page or with a row open it holds still, and says how much is waiting.

import { listTable, pageHeader, pill } from "./components.js";
import { fmtWhenSecs, fmtTimeSecs, plural } from "./format.js";

const LEAD = "What happened here, as it happens: what you and your devices did, what the Control Center asked its runners to do, and what the runners and their agents did. " +
  "Only you see it. Prompts, answers, passwords and keys are never in it.";

// MAX_HELD bounds what the page keeps: the Control Center keeps ten thousand
// events, and a browser tab left open for a week must not grow with them.
const MAX_HELD = 2000;
const POLL_MS = 2000;

// One choice can stand for several kinds the server knows.
const KINDS = [
  { id: "", label: "all" },
  { id: "request", label: "what was done here" },
  { id: "runner-call", label: "asked of runners" },
  { id: "job-state", label: "runs starting and ending" },
  { id: "egress", label: "network of the agents" },
  { id: "gate", label: "approvals" },
  { id: "budget", label: "budgets" },
  { id: "update", label: "builds and updates" },
  { id: "tool", label: "tools fetched" },
  { id: "runner-reach", label: "state of the runners", also: ["runner-gap", "runner-wire"] },
  { id: "signin", label: "sign-ins" },
  { id: "pairing", label: "devices" },
  { id: "settings", label: "settings" },
  { id: "mcp", label: "MCP" },
];
const LEVELS = [{ id: "", label: "all" }, { id: "bad", label: "problems" }, { id: "error", label: "errors" }];

// FIELD_WORDS are the names of an opened row's fields, for a person.
const FIELD_WORDS = { ms: "took", who: "by", route: "address", kind: "reason", ip: "from address" };

const LEVEL_PILL = { error: ["error", "bad"], warn: ["warning", "warn"] };

// merge adds what the feed answered to what the page has: by number, newest
// first, each once, at most MAX_HELD. Exported for the test.
export function mergeEvents(held, got) {
  const seen = new Set(held.map((e) => e.seq));
  return held.concat(got.filter((e) => !seen.has(e.seq)))
    .sort((a, b) => b.seq - a.seq).slice(0, MAX_HELD);
}

const field = (e, name) => ((e.fields || []).find((f) => f.name === name) || {}).value || "";

// foldEvents makes one row of the same thing happening again and again with
// nothing else in between: a forgotten tab that keeps knocking must not push
// everything else off the page. The newest stands for them; times counts them.
export function foldEvents(events) {
  const key = (e) => JSON.stringify([e.source, e.kind, e.level, e.sentence, e.runner, e.job, e.agent, (e.fields || []).filter((f) => f.name !== "ms")]);
  const out = [];
  let was = "";
  for (const e of events) {
    const k = key(e);
    if (k === was) { const top = out[out.length - 1]; top.times++; top.since = e.time; continue; }
    was = k;
    out.push({ ...e, times: 1, since: e.time });
  }
  return out;
}

// writerNote is the sentence about the log file, or "" while all is well: the
// list goes on without the file, so nothing else on the page would tell.
export function writerNote(status, when) {
  if (!status) return "";
  const lost = status.dropped > 0 ? " " + plural(status.dropped, "event") + (status.dropped === 1 ? " is" : " are") + " missing in it." : "";
  if (status.writing === false) {
    return "The log file cannot be written since " + when(status.downSince) + " (is the disk full?). The list below goes on; after a restart these events are gone." + lost;
  }
  return lost ? "The log file is written, but" + lost.replace(" are missing in it.", " did not get into it in time.").replace(" is missing in it.", " did not get into it in time.") : "";
}

export async function activityView(ui) {
  const { h, api, set, show, every } = ui;
  let events = [];       // newest first
  let waiting = [];      // arrived while the list holds still
  let last = 0;          // the newest number the feed has given
  let paused = false;    // the person's own Pause
  let checks = false;    // routine checks too
  let open = 0;          // the number of the opened row
  let asking = false;
  let failed = "";
  let asked = 0;         // which question an answer belongs to
  let barWas = "";       // what the line above the list was painted for
  let sourcesWere = "";  // the choices of "From:" as they stand

  const note = h("div", { class: "notice-box", hidden: true });
  const bar = h("div", { class: "activity-bar" });
  const pauseBtn = h("button", { type: "button", onclick: () => { paused = !paused; if (!paused) release(); paint(); } });
  const box = h("input", { type: "checkbox", onchange: () => { checks = box.checked; restart(); } });

  // The log names the owner; the owner is who reads it.
  const actor = (v) => (v === "owner" ? "you" : v.replace(/^device:/, "device "));
  const who = (e) => actor(field(e, "who"));
  // What a runner reports about itself was done by nobody at a keyboard: the
  // agent did it, or the runner.
  const by = (e) => (e.kind === "runner-call" || e.kind === "runner-reach" ? "" : e.agent || e.runner || "");
  const table = listTable(h, {
    lead: pauseBtn,
    trail: h("label", { class: "check", title: "Looking at a page reads data, every few seconds. That changes nothing and is left out, unless a read fails." }, box, "Show reads too"),
    cls: "activity-table",
    searchPlaceholder: "Search activity…",
    filters: [
      { id: "source", label: "From:", value: "", options: [{ id: "", label: "all" }], match: (e, v) => v === "" || e.source === v },
      { id: "kind", label: "Kind:", value: "", options: KINDS, match: (e, v) => v === "" || e.kind === v || ((KINDS.find((k) => k.id === v) || {}).also || []).includes(e.kind) },
      { id: "level", label: "Level:", value: "", options: LEVELS, match: (e, v) => v === "" || e.level === v || (v === "bad" && e.level !== "info") },
    ],
    columns: [
      { key: "time", label: "Time", render: (e) => h("span", { class: "nowrap", title: fmtWhenSecs(e.time) }, fmtTimeSecs(e.time)) },
      { key: "what", label: "What", render: (e) => what(e) },
      { key: "who", label: "By", render: (e) => h("span", { class: "nowrap" }, who(e) || by(e)) },
    ],
    rows: [],
    empty: "Nothing here matches.",
    none: "Nothing has happened yet. Save or start an agent and it shows here.",
    onRow: (e) => { open = open === e.seq ? 0 : e.seq; if (!open) release(); paint(); },
    subrow: (e) => (open === e.seq ? details(e) : null),
  });

  // what is the row's sentence, with its level as a word where it is not plain
  // information - a colour alone tells nothing to who cannot see it - and the
  // run or the agent it is about as a link.
  function what(e) {
    const lv = LEVEL_PILL[e.level];
    const gone = field(e, "method") === "DELETE" && field(e, "route") === "/api/harnesses/{name}"; // nothing to open any more
    const link = e.job && e.runner ? h("a", { href: "#/job/" + encodeURIComponent(e.runner) + "/" + encodeURIComponent(e.job) }, "open the run")
      : e.agent && !gone ? h("a", { href: "#/agent/" + encodeURIComponent(e.agent) }, "open the agent") : null;
    return h("div", { class: "activity-what" }, lv ? pill(h, lv[0], lv[1]) : null, h("span", {}, e.sentence), e.times > 1 ? h("span", { class: "muted nowrap" }, e.times + " times") : null, link);
  }

  function details(e) {
    const rows = [["when", fmtWhenSecs(e.time)], ["number", String(e.seq)]].concat(e.times > 1 ? [["how often", e.times + " times since " + fmtWhenSecs(e.since)]] : [])
      .concat((e.fields || []).filter((f) => f.value !== "").map((f) => [FIELD_WORDS[f.name] || f.name, f.name === "ms" ? f.value + " ms" : f.name === "who" ? actor(f.value) : f.value]));
    return h("dl", { class: "activity-fields" }, rows.flatMap(([k, v]) => [h("dt", {}, k), h("dd", {}, v)]));
  }

  // held says whether the list has to stand still: the person paused it, has a
  // row open, or has scrolled down to read.
  const scrolled = () => ((typeof document !== "undefined" && document.scrollingElement) || {}).scrollTop > 160;
  const held = () => paused || open !== 0 || scrolled();

  function release() {
    events = mergeEvents(events, waiting);
    waiting = [];
  }

  function paint() {
    barWas = failed;
    pauseBtn.textContent = paused ? "Follow again" : "Pause";
    pauseBtn.title = paused ? "New events show again as they happen" : "Hold the list still; nothing is lost";
    set(bar, failed ? h("span", { class: "error-text" }, "The Control Center does not answer: " + failed + " Trying again.")
      : waiting.length ? h("button", { type: "button", class: "link-button", onclick: () => { open = 0; paused = false; release(); if (scrolled()) document.scrollingElement.scrollTop = 0; paint(); } },
        plural(waiting.length, "new event") + " - show")
        : h("span", { class: "muted small" }, paused ? "Paused. Nothing new since." : "Following. New events show at the top."));
    // The choices are built anew only when there is a new one: a list that is
    // open under the pointer must not be taken away every two seconds.
    const sources = [...new Set(events.map((e) => e.source))].sort();
    if (sources.join("\n") !== sourcesWere) {
      sourcesWere = sources.join("\n");
      table.setOptions("source", [{ id: "", label: "all" }].concat(
        sources.map((s) => ({ id: s, label: s === "control" ? "this Control Center" : s.replace(/^runner:/, "") }))));
    }
    table.setRows(foldEvents(events));
  }

  // restart asks for everything again: the routine checks are another list.
  function restart() {
    asked++;
    events = [];
    waiting = [];
    last = 0;
    open = 0;
    asking = false;
    return load();
  }

  async function load() {
    if (asking) return;
    asking = true;
    const mine = asked;
    try {
      const d = await api("GET", "/api/activity?after=" + last + "&limit=" + MAX_HELD + (checks ? "&poll=1" : ""));
      if (mine !== asked) return;
      const got = (d && d.events) || [];
      failed = "";
      const text = writerNote(d && d.status, fmtWhenSecs);
      note.hidden = !text;
      set(note, text);
      // The numbers start over when the log was deleted under a page that
      // stands open: what the page asks for then never comes.
      if (d && d.status && d.status.newest < last) { asking = false; await restart(); return; }
      const first = last === 0;
      for (const e of got) last = Math.max(last, e.seq);
      if (!first && got.length === 0 && !waiting.length) { paintBarOnly(); return; }
      if (!first && held()) waiting = mergeEvents(waiting, got);
      else { waiting = mergeEvents(waiting, got); release(); }
      paint();
    } catch (err) {
      if (mine !== asked) return;
      failed = String((err && err.message) || err);
      paint();
    } finally {
      if (mine === asked) asking = false;
    }
  }

  // Nothing new: the rows stay the very elements they are, so a selection or a
  // focus inside them survives the beat.
  function paintBarOnly() {
    if (barWas !== failed) paint();
  }

  show(h("section", { class: "activity-root" }, pageHeader(h, "Activity", LEAD), note, bar, table.el));
  await load();
  every(POLL_MS, load);
}
