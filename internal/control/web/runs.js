// The runs page: every run on every runner, newest first, filterable by
// state and by runner. The state and the runner ride in the address
// (#/runs/<state>, #/runs/<runner> or #/runs/<state>/<runner>) so a link
// that says "on this runner" lands on this runner's runs; the chips also
// work by hand.
//
// A run's error lives under its state, in the row's own cell, so the row
// stays a line of pills and words at a laptop width; the full sentence is
// in the state pill's tooltip. The row opens its job - by a click anywhere
// on it for a mouse, and by the quiet "open" link for a keyboard.

import { dot, emptyState, listTable, pageHeader, rowMenu, statRow } from "./components.js";
import { TERMINAL, plainState, why } from "./states.js";
import { OPEN, isOpenSession, queuedReason, queuedWhy, startedAt } from "./slots.js";
import { ask } from "./ask.js";
import { jobsKept, noRuns, usageTitle } from "./format.js";

const LEAD = "Every run on every runner, newest first; times are UTC on the runner and shown here in your time.";

// The dash: a cell whose value does not exist says so, and never sits
// blank where a value would be.
const UNKNOWN = "—";

// pillKind is the state of a run in the pill's colour, as the agent page
// wears it: waiting is the one that asks something of a person, over is
// the one that went wrong, and the rest are quiet. The same state looks
// the same everywhere.
function pillKind(state) {
  if (state === "waiting" || state === "needs_you" || state === "awaiting_approval") return "warn";
  // Queued wears the neutral grey: green reads as working, and a run that
  // waits for a slot is not working yet.
  if (state === "queued") return "mute";
  if (state === "succeeded" || state === "running" || state === "provisioning" || state === "starting") return "ok";
  // The runs that ended badly wear red. A run a person stopped is not one
  // of them: its pill stays quiet, as the ended-badly count keeps it out.
  if (state === "failed" || state === "timed_out" || state === "over_budget") return "bad";
  if (state === "scheduled") return "info";
  return "mute";
}

// DOT_KIND is the pill's colour as the dot inside it.
const DOT_KIND = { ok: "g", warn: "y", bad: "r", info: "n", mute: "n" };

// STATE_OPTIONS are the state views the chip offers, in the words a person
// uses; STATE_MATCH says which runs each one keeps. "stopped" gathers the
// three ways a run can be stopped by its own limits, and "needs_you" the
// open sessions: the runs waiting for a person.
const STATE_OPTIONS = [
  { id: "", label: "all" },
  { id: "failed", label: "failed" },
  { id: "bad", label: "ended badly" },
  { id: "stopped", label: "stopped" },
  { id: "active", label: "running or waiting" },
  { id: "needs_you", label: "waiting for you" },
  { id: "succeeded", label: "finished" },
];
const STATE_MATCH = {
  "": () => true,
  failed: (j) => j.state === "failed",
  // The states the pills paint red, gathered: the "Ended badly" card above
  // the list leads here, and a card whose number is the list's length must
  // land on a view whose length is the same number.
  bad: (j) => ["failed", "timed_out", "over_budget"].includes(j.state),
  stopped: (j) => ["timed_out", "over_budget", "cancelled"].includes(j.state),
  active: (j) => !TERMINAL.has(j.state),
  needs_you: (j) => OPEN.has(j.state),
  succeeded: (j) => j.state === "succeeded",
};

const isState = (x) => x === "" || Object.prototype.hasOwnProperty.call(STATE_MATCH, x);

// runsSplit reads the address. A first part that is a state view is the
// state and the second part the runner; a first part that is not a state is
// the runner (state: all). So #/runs/failed is the failed view,
// #/runs/build-box is build-box's runs, and #/runs/failed/build-box is both.
export function runsSplit(a, b) {
  if (isState(a)) return { state: a, runner: b || "" };
  return { state: "", runner: a || "" };
}

// runsURL builds the address from a state and a runner.
export function runsURL(state, runner) {
  if (!runner) return "#/runs" + (state ? "/" + state : "");
  if (!state) return "#/runs/" + encodeURIComponent(runner);
  return "#/runs/" + state + "/" + encodeURIComponent(runner);
}

// stateCell is the State column: the state's pill with its sentence (the
// word alone says nothing to a newcomer) and, when the run has an error,
// that error under the pill - why it ended, in the row's own words, with
// the full sentence in the pill's tooltip. A queued run's slot story is
// not here: the column is a pill's width and the story needs a line of
// its own, so the table wears it under the row (subrow) and the pill's
// title carries the plain sentence.
function stateCell(h, j, reason) {
  const kind = pillKind(j.state);
  const word = plainState(j.state, j.limit);
  // The line under the pill says why the run ended. A stop by a person
  // stores the transition's own word as the job's error, so the line
  // would repeat the pill ("stopped" under "stopped") and say nothing:
  // the row wears the pill alone. A stop with a reason keeps its line.
  const said = j.error && j.error.trim().toLowerCase() !== word.toLowerCase() ? j.error : "";
  const cell = h("div", { class: "runs-state" },
    h("span", { class: "pill " + kind, title: why(j.state, j.limit) + (said ? " " + said : "") + (reason ? " " + reason : "") },
      dot(h, DOT_KIND[kind] || "n"), " " + word));
  if (said) cell.append(h("div", { class: "runs-msg" }, h("span", { class: "runs-msg-text" }, said)));
  return cell;
}

// agentCell is the Agent column: the agent's name, linking to its page,
// and under it - for a helper - whose run it helps.
function agentCell(h, j) {
  const link = h("a", {
    class: "runs-name row-name" + (j.harness.length > 24 ? " wrap-long" : ""),
    href: "#/agent/" + encodeURIComponent(j.harness),
  }, j.harness);
  return j.parent ? [link, h("div", { class: "muted" }, "helper of " + j.parent)] : link;
}

// durationMs is the sort key for the Duration column: the milliseconds
// the run took, and 0 for one with no finished time yet, so the unfinished
// runs sort together at one end.
function durationMs(j) {
  if (!j.started || !j.finished) return 0;
  return Date.parse(j.finished) - Date.parse(j.started);
}

// jobsView renders the runs page. deps come in as ui:
// { h, api, set, show, fail, every, fmtWhen, fmtDuration, fmtUsage, plural }.
export async function jobsView(ui, filter, runnerParam) {
  const { h, api, set, show, fail, every, fmtWhen, fmtDuration, fmtUsage, listTime, listTimeTip, plural, say } = ui;
  const { state, runner } = runsSplit(filter, runnerParam);
  const stats = h("div", {});
  const notice = h("div", { class: "notice-box", hidden: true });
  const emptySlot = h("div", { hidden: true });

  // jobPath is where a run lives: its job, which the router carries to the
  // agent's page with that run kept.
  const jobPath = (j) => "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id);

  // apiPath is where a run's own API lives: the session's end and its
  // conversation both hang off it.
  const apiPath = (j) => "/api/runners/" + encodeURIComponent(j.runner) +
    "/jobs/" + encodeURIComponent(j.id);

  // queuedSub is the slot story as a full-width line under its row: the
  // State column is a pill's width, and a story cut into eight wrapped
  // lines is a story nobody reads. The names link to the agents, the
  // repeats are grouped, and the open sessions are said once at the end.
  const queuedSub = (j) => {
    const w = queuedWhy(j, list, statuses[j.runner]);
    if (!w) return null;
    return h("span", { class: "runs-why-line" },
      "waiting for a free slot on ", h("b", {}, w.runner), " · ", String(w.busy), " of ", String(w.max),
      " in use by ",
      ...w.holders.flatMap(([name, e], i) => [
        i > 0 ? ", " : null,
        h("a", { href: "#/agent/" + encodeURIComponent(name) }, name),
        e.n > 1 ? " ×" + e.n : null,
      ]),
      w.open ? " (" + w.open + (w.open === 1 ? " session" : " sessions") + " waiting for you)" : null);
  };

  // endSession ends an open session from the list: the same question and
  // the same call the agent page asks, so the act means the same from here
  // as from there, and the list repaints from the runner's answer.
  async function endSession(j) {
    if (!(await ask("End this session? The agent is closed and the job finishes with its artifacts."))) return;
    try {
      await api("POST", apiPath(j) + "/end");
      say("The session is ending.");
      await load();
    } catch (err) {
      fail(err);
    }
  }

  const table = listTable(h, {
    lead: h("button", {
      class: "primary", type: "button",
      title: "Open an agent and start it",
      onclick: () => { location.hash = "#/agents"; },
    }, "Choose an agent to run"),
    searchPlaceholder: "Search runs…",
    sortSigns: true,
    // The page says newest first, so the table wears that sort from the
    // start: the newest run at the top by its start, and by its created
    // time for a run that has not started yet.
    sort: { key: "started", dir: "desc" },
    filters: [
      {
        id: "state", label: "State:", value: state,
        options: STATE_OPTIONS,
        onPick: (v) => { location.hash = runsURL(v, runner); },
        match: (row, v) => (STATE_MATCH[v] || (() => true))(row),
      },
      {
        id: "runner", label: "Runner:", value: runner,
        options: [{ id: "", label: "all" }],
        onPick: (v) => { location.hash = runsURL(state, v); },
        match: (row, v) => v === "" || row.runner === v,
      },
    ],
    columns: [
      { key: "state", label: "State", render: (j) => stateCell(h, j, queuedReason(j, list, statuses[j.runner])) },
      { key: "harness", label: "Agent", sortable: true, render: (j) => agentCell(h, j) },
      // The runner's name is an identifier, not a sentence: it holds its
      // line, and breaks at its hyphens only when the column has no room
      // - a hostname cut in half is not a thing, a hostname wrapped at a
      // hyphen is.
      { key: "runner", label: "Runner", sortable: true, render: (j) => h("span", { class: "runner-id" }, j.runner) },
      {
        key: "started", label: "Started", sortable: true, sortValue: startedAt,
        // The date wraps at its spaces when the column is narrow: the
        // table fitting its card beats one line per cell at a laptop
        // width, and at a wide one the column has the room to not wrap.
        render: (j) => h("span", { title: listTimeTip(j.started || j.created) || undefined },
          listTime(j.started || j.created)),
      },
      {
        key: "duration", label: "Duration", sortable: true, sortValue: durationMs,
        render: (j) => h("span", { class: "nowrap" }, fmtDuration(j.started, j.finished)),
      },
      {
        key: "usage", label: "Usage", sortable: true,
        // The sort key is the token count, not the cell's words. The
        // words wrap at their spaces for the same reason the date does.
        sortValue: (j) => (j.usage ? j.usage.inputTokens + j.usage.outputTokens : -1),
        render: (j) => (j.usage
          ? h("span", { title: usageTitle(j.usage) }, fmtUsage(j.usage))
          : h("span", {
              title: "No usage recorded: the job used no model, or the runner no longer has its details",
            }, fmtUsage(j.usage))),
      },
      {
        key: "results", label: "Artifacts", sortable: true,
        sortValue: (j) => (j.results ? j.results.files : 0),
        render: (j) => (j.results && j.results.files > 0
          ? h("span", { class: "nowrap" }, plural(j.results.files, "file"))
          : h("span", { class: "muted nowrap", title: "No files handed back" }, UNKNOWN)),
      },
      // The act a row of an open session carries: ending the session is a
      // decision a person can make from the list, without opening the run
      // first. The menu's click stops at the menu, so the row still opens
      // the run for every other click. The row itself is the way into the
      // run - it wears the navrow's Tab and Enter of its own - so no
      // column of its own: a ninth column is what pushed the table past
      // its card at 1280.
      {
        key: "act", label: "", cls: "cell-act",
        render: (j) => (isOpenSession(j)
          ? rowMenu(h, j.harness, [{ label: "End session", icon: "stop", danger: true, fn: () => endSession(j) }])
          : null),
      },
    ],
    rows: [],
    empty: "No runs match this list.",
    subrow: queuedSub,
    onRow: (j) => { location.hash = jobPath(j); },
  });
  // Until the first list has arrived the table says nothing: its empty
  // message reads as "no runs", which is not yet known to be true.
  table.el.hidden = true;

  // The notice, the empty state and the table are blocks of the page's own
  // column, so the section's 20px gap is the air between them.
  show(h("section", { class: "runs-root" },
    pageHeader(h, "Runs", LEAD),
    stats,
    notice,
    emptySlot,
    table.el));

  // --- the data ---

  let list = [];          // the runs as the jobs endpoint last said
  let loading = false;    // a list call is in flight; a cycle skips itself
  let knownNames = null;  // the runners as the last answer named them
  let namesKey = null;    // the runner list's last shape, so its chip is
                          // only rebuilt when the runners change
  let statuses = {};      // each runner's own limits, read once on mount
  let statusOnce = false; // the limits do not change on the 3s cycle

  // paintStats is the strip above the list: how many runs there are, how
  // many still go, how many ended badly, and when the last one ran.
  const paintStats = () => {
    const active = list.filter((j) => !TERMINAL.has(j.state)).length;
    // Every run that ended badly - the states the pills paint red. A run
    // a person stopped is not among them, and its pill is not red either,
    // so the number and the rows agree.
    const bad = list.filter((j) => ["failed", "timed_out", "over_budget"].includes(j.state)).length;
    let last = null;
    for (const j of list) {
      const t = Date.parse(j.started || j.created);
      if (Number.isNaN(t)) continue;
      if (!last || t > last.t) last = { t, j };
    }
    set(stats, statRow(h, [
      // The count is the runs that have not reached an end: running,
      // waiting, queued and starting up all count, and the words say so.
      // The card leads to that view, on this runner when one is set: a
      // number on a card is a question, and the list is the answer.
      { label: "Runs", value: String(list.length), sub: active + " not finished",
        href: list.length ? runsURL("active", runner) : "" },
      {
        label: "Ended badly", value: String(bad), cls: bad ? "warn" : "",
        sub: bad ? "look at them" : "none",
        href: bad ? runsURL("bad", runner) : "",
      },
      {
        label: "Last run", value: last ? fmtWhen(last.j.started || last.j.created) : UNKNOWN,
        sub: last ? "on " + last.j.harness : "nothing has run",
        href: last ? jobPath(last.j) : "",
      },
    ]));
  };

  // paintNotice says the runners the Control Center could not reach - their
  // runs are not in the list below - and, when the address names one that
  // is not here, that the list is every run instead of that runner's.
  let silent = {};
  const paintNotice = (errs, names) => {
    silent = errs;
    const lines = Object.entries(errs || {}).map(([r, e]) => "Runner " + r + " is unreachable: " + e);
    if (runner && !names.includes(runner)) lines.push(runner + " is not a runner here; showing every run.");
    notice.hidden = lines.length === 0;
    if (lines.length) set(notice, ...lines.map((l) => h("div", {}, l)));
  };

  const paint = (names) => {
    const none = list.length === 0;
    table.el.hidden = none;
    emptySlot.hidden = !none;
    if (none) {
      set(emptySlot, emptyState(h, noRuns({ errors: silent }, "No runs yet. Start an agent and its run appears here.")));
    }
    // The empty line the table wears when the list narrows to nothing: a
    // runner that is here but has never run says so in its own words.
    const known = runner && names.includes(runner);
    table.setEmpty(known && state === "" && !list.some((j) => j.runner === runner)
      ? "No runs on " + runner + " yet."
      : "No runs match this list.");
    table.setRows(list);
    paintStats();
  };

  // load asks the jobs and the runner names - the two calls, the server
  // fanning out to the runners - and never stacks a second call on the
  // first: a slow runner must not turn the 3s cycle into a queue.
  const load = async () => {
    if (loading) return;
    loading = true;
    let data;
    let refs;
    try {
      [data, refs] = await Promise.all([
        api("GET", "/api/jobs"),
        api("GET", "/api/runners?status=false").catch(() => null),
      ]);
    } catch (err) {
      loading = false;
      fail(err);
      return;
    }
    // The slot story needs the runners' own limits, and the 3s cycle must
    // not fan out to every runner twice: the limits are read once here,
    // and the runs that hold a slot are counted from the jobs list, which
    // carries the same count the runner's own running number does.
    if (!statusOnce) {
      const full = await api("GET", "/api/runners").catch(() => null);
      statusOnce = Array.isArray(full);
      const byName = {};
      (Array.isArray(full) ? full : []).forEach((r) => { if (r && r.status) byName[r.name] = r.status; });
      statuses = byName;
    }
    loading = false;
    // A runner that did not answer keeps the runs it named last.
    list = jobsKept(list, data);
    // Without an answer the runners known last still stand, and one the
    // address names is not called unknown.
    if (Array.isArray(refs)) knownNames = refs.map((r) => r.name);
    const names = knownNames || (runner ? [runner] : []);
    // The runner chip lists every runner; an address naming one that is not
    // here falls back to "all runners", and the notice explains. The chip
    // is rebuilt only when the runners change, so the 3s cycle never
    // resets the reader's page.
    const key = names.join("\u0000");
    if (key !== namesKey) {
      namesKey = key;
      table.setOptions("runner", [{ id: "", label: "all" }, ...names.map((n) => ({ id: n, label: n }))]);
    }
    paintNotice((data && data.errors) || {}, names);
    paint(names);
  };

  await load();
  every(3000, load);
}