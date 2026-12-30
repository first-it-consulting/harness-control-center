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
    const originals = e.apiEvents || [e];
    if (k === was) {
      const top = out[out.length - 1];
      top.times++; top.since = e.time;
      top.apiEvents.push(...originals);
      continue;
    }
    was = k;
    const row = { ...e, times: 1, since: e.time };
    // Keep the API objects for Export without adding them to the display
    // row's enumerable fields. JSON.stringify of a display row therefore
    // still cannot accidentally serialize times, since, or the source list.
    Object.defineProperty(row, "apiEvents", { value: originals.slice(), enumerable: false });
    out.push(row);
  }
  return out;
}

// exportable flattens folded display rows back to the exact events the API
// returned. It is a new array, so sorting for JSONL never changes the list's
// newest-first order.
function exportable(rows) {
  return rows.flatMap((row) => row.apiEvents || [row]).sort((a, b) => a.seq - b.seq);
}

// activityDay uses the person's local calendar day for the download name.
function activityDay(d) {
  const pad = (n) => String(n).padStart(2, "0");
  return d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate());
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

export function activityList(ui, opts = {}) {
  const { h, api, set } = ui;
  const run = Boolean(opts.job && opts.runner);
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
  let active = true;     // an embedded list is asked only while its tab is open
  let lastEmpty = false; // the last completed read brought no new events
  let missingWas = false;
  let noneWas = run ? "Nothing has been reported for this run." : "";
  let runEnded = Boolean(opts.ended);

  // Export belongs to the full Activity page. The run tab has the same list
  // controller, but its owner asked for a narrowed view, not another action.
  const exportBtn = run ? null : h("button", {
    type: "button", class: "activity-export",
    title: "Exports what this list holds (at most 2,000 events), after the current search and filters.",
    onclick: () => downloadExport(),
  }, "Export 0 events");

  const note = h("div", { class: "notice-box", hidden: true });
  const retentionNote = h("p", { class: "muted activity-retention", hidden: true });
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
    lead: run ? pauseBtn : h("div", { class: "activity-actions" }, exportBtn, pauseBtn),
    trail: h("label", { class: "check", title: "Looking at a page reads data, every few seconds. That changes nothing and is left out, unless a read fails." }, box, "Show reads too"),
    onDraw: (rows) => paintExport(rows),
    cls: "activity-table",
    searchPlaceholder: "Search activity…",
    filters: (run ? [] : [
      { id: "source", label: "From:", value: "", options: [{ id: "", label: "all" }], match: (e, v) => v === "" || e.source === v },
    ]).concat([
      { id: "kind", label: "Kind:", value: "", options: KINDS, match: (e, v) => v === "" || e.kind === v || ((KINDS.find((k) => k.id === v) || {}).also || []).includes(e.kind) },
      { id: "level", label: "Level:", value: "", options: LEVELS, match: (e, v) => v === "" || e.level === v || (v === "bad" && e.level !== "info") },
    ]),
    columns: [
      { key: "time", label: "Time", render: (e) => h("span", { class: "nowrap", title: fmtWhenSecs(e.time) }, fmtTimeSecs(e.time)) },
      { key: "what", label: "What", render: (e) => what(e) },
      { key: "who", label: "By", render: (e) => h("span", { class: "nowrap" }, who(e) || by(e)) },
    ],
    rows: [],
    empty: "Nothing here matches.",
    none: run ? "Nothing has been reported for this run." : "Nothing has happened yet. Save or start an agent and it shows here.",
    onRow: (e) => { open = open === e.seq ? 0 : e.seq; if (!open) release(); paint(); },
    subrow: (e) => (open === e.seq ? details(e) : null),
  });

  function paintExport(rows) {
    if (!exportBtn) return;
    const held = exportable(rows);
    exportBtn.textContent = "Export " + plural(held.length, "event");
    exportBtn.disabled = held.length === 0;
  }

  function downloadExport() {
    if (!exportBtn || exportBtn.disabled) return;
    // Use the table's current filtered rows, before pagination, and only the
    // events already released into this list. In particular, waiting events
    // and a fresh, broader API read are not part of this download.
    const held = exportable(table.filteredRows());
    if (!held.length) { paintExport(table.filteredRows()); return; }
    const body = held.map((e) => JSON.stringify(e)).join("\n") + "\n";
    const url = URL.createObjectURL(new Blob([body], { type: "application/x-ndjson" }));
    const a = h("a", { href: url, download: "hcc-activity-" + activityDay(new Date()) + ".jsonl" });
    document.body.append(a);
    try {
      a.click();
    } finally {
      a.remove();
      // The click has started the download; revoke after it, not before the
      // browser has had a chance to consume the object URL.
      setTimeout(() => URL.revokeObjectURL(url), 0);
    }
  }

  // what is the row's sentence, with its level as a word where it is not plain
  // information - a colour alone tells nothing to who cannot see it - and the
  // run or the agent it is about as a link.
  function what(e) {
    const lv = LEVEL_PILL[e.level];
    const gone = field(e, "method") === "DELETE" && field(e, "route") === "/api/harnesses/{name}"; // nothing to open any more
    // The embedded list is already the run's page; a self-link adds nothing.
    const link = run ? null : e.job && e.runner ? h("a", { href: "#/job/" + encodeURIComponent(e.runner) + "/" + encodeURIComponent(e.job) }, "open the run")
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

  function paintRetention() {
    const show = run && missingWas && events.length > 0;
    retentionNote.hidden = !show;
    retentionNote.textContent = show ? "Earlier activity of this run is no longer kept." : "";
  }

  function setEnded(on) {
    on = Boolean(on);
    if (runEnded === on) return;
    runEnded = on;
    paint();
  }

  function paint() {
    barWas = failed;
    pauseBtn.textContent = paused ? "Follow again" : "Pause";
    pauseBtn.title = paused ? "New events show again as they happen" : "Hold the list still; nothing is lost";
    set(bar, failed ? h("span", { class: "error-text" }, "The Control Center does not answer: " + failed + " Trying again.")
      : waiting.length ? h("button", { type: "button", class: "link-button", onclick: () => { open = 0; paused = false; release(); if (scrolled()) document.scrollingElement.scrollTop = 0; paint(); } },
        plural(waiting.length, "new event") + " - show")
        : h("span", { class: "muted small" }, paused ? "Paused. Nothing new since." : runEnded ? "This run has ended." : "Following. New events show at the top."));
    // The choices are built anew only when there is a new one: a list that is
    // open under the pointer must not be taken away every two seconds.
    const sources = [...new Set(events.map((e) => e.source))].sort();
    if (sources.join("\n") !== sourcesWere) {
      sourcesWere = sources.join("\n");
      table.setOptions("source", [{ id: "", label: "all" }].concat(
        sources.map((s) => ({ id: s, label: s === "control" ? "this Control Center" : s.replace(/^runner:/, "") }))));
    }
    table.setRows(foldEvents(events));
    paintRetention();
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

  function setActive(on) {
    on = Boolean(on);
    if (active === on) return;
    active = on;
    // Invalidate an answer from the old tab lifetime. The next active read
    // may start immediately; an old finally block cannot clear its token.
    asked++;
    asking = false;
    lastEmpty = false;
  }

  async function load() {
    if (!active || asking) return false;
    asking = true;
    const mine = asked;
    try {
      const query = ["after=" + last, "limit=" + MAX_HELD];
      if (checks) query.push("poll=1");
      if (run) {
        query.push("job=" + encodeURIComponent(opts.job), "runner=" + encodeURIComponent(opts.runner));
        if (opts.start) query.push("start=" + encodeURIComponent(opts.start));
      }
      const d = await api("GET", "/api/activity?" + query.join("&"));
      if (mine !== asked) return false;
      const got = (d && d.events) || [];
      failed = "";
      const missing = Boolean(run && d && d.missing);
      const hasEvents = events.length > 0 || got.length > 0 || waiting.length > 0;
      // The boundary is current even on an empty poll. hasEvents below keeps
      // the empty-list wording from replacing rows the page already holds.
      missingWas = missing;
      if (run) {
        const noneText = missingWas && !hasEvents
          ? "Its activity is no longer kept."
          : "Nothing has been reported for this run.";
        if (noneText !== noneWas) {
          noneWas = noneText;
          table.setNone(noneText);
        }
      }
      paintRetention();
      const text = writerNote(d && d.status, fmtWhenSecs);
      note.hidden = !text;
      set(note, text);
      // The numbers start over when the log was deleted under a page that
      // stands open: what the page asks for then never comes.
      if (d && d.status && d.status.newest < last) { asking = false; await restart(); return false; }
      const first = last === 0;
      for (const e of got) last = Math.max(last, e.seq);
      lastEmpty = got.length === 0 && waiting.length === 0;
      if (!first && got.length === 0 && !waiting.length) { paintBarOnly(); return false; }
      if (!first && held()) waiting = mergeEvents(waiting, got);
      else { waiting = mergeEvents(waiting, got); release(); }
      paint();
      return !lastEmpty;
    } catch (err) {
      if (mine !== asked) return false;
      failed = String((err && err.message) || err);
      paint();
      return false;
    } finally {
      if (mine === asked) asking = false;
    }
  }

  // Nothing new: the rows stay the very elements they are, so a selection or a
  // focus inside them survives the beat.
  function paintBarOnly() {
    if (barWas !== failed) paint();
  }

  const root = h("section", { class: "activity-root" + (run ? " activity-embedded" : "") },
    ...(run ? [] : [pageHeader(h, "Activity", LEAD)]), note, retentionNote, bar, table.el);
  return {
    el: root,
    load,
    setActive,
    setEnded,
    get quiet() { return lastEmpty; },
  };
}

// activityView is the owner-only full page. The agent page uses activityList
// directly so it can share the list without mounting a second page or timer.
export async function activityView(ui, opts = {}) {
  const list = activityList(ui, opts);
  if (opts.embed) return list;
  ui.show(list.el);
  await list.load();
  ui.every(POLL_MS, list.load);
  return list;
}
