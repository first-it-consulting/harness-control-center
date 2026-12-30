// The Schedules page: the agents with a trigger, when the next run is due
// and when the last one ran. The runner keeps its times in UTC; the page
// says them in the reader's time, and the raw cron line rides in a
// tooltip for whoever needs the machine's own words.
//
// A schedule whose model sits at a switched-off connection cannot run when
// it fires, so its row says so - but a finished schedule can not fire
// again, and stays quiet. Those rows come first, as everywhere else.

import { ask } from "./ask.js";
import { dot, emptyState, listTable, pageHeader, rowMenu, statRow } from "./components.js";
import { cronWords, shortDay } from "./format.js";
import { jobDot, plainState, why } from "./states.js";

const LEAD = "Agents that start on their own: on a schedule or as a loop. Times are shown in your time.";

// DELETE_QUESTION asks before a schedule goes: the past jobs are kept, and
// a running one is not stopped by it - both worth saying before the tap.
const DELETE_QUESTION = "Delete this schedule? Its past jobs are kept; a running one goes on.";

// The dash: a cell whose value does not exist says so, and never sits
// blank where a value would be.
const UNKNOWN = "—";
const quiet = (h, text) => h("span", { class: "muted" }, text);

// The state's pill kind and dot: active runs green, paused waits, finished
// is over. An unknown state stays quiet rather than guessing a colour.
const STATE = { active: ["ok", "g"], paused: ["mute", "y"], finished: ["mute", "n"] };

// willFail is what puts a row at the top: a schedule that can still fire
// and whose model sits at a switched-off connection.
const willFail = (s) => Boolean(s.offConnection) && s.state !== "finished";

// nextAt is the sort key for the Next run column: the due time as a number,
// and Infinity for a schedule that has no next run, so it sorts last.
function nextAt(s) {
  if (!s.nextRun) return Infinity;
  const t = Date.parse(s.nextRun);
  return Number.isNaN(t) ? Infinity : t;
}

// shortMsg is the runner's message in the fewest words that still say what
// happened: the finished schedule's "stopped: run 9 ended succeeded"
// becomes "after run 9". The full sentence lives in the pill's tooltip,
// and the short line never wears more than two of them.
function shortMsg(s) {
  const m = /^stopped: run (\d+) ended/.exec(s.message);
  if (m) return "after run " + m[1];
  return s.message;
}

// stateCell is the State column: the state's pill with its sentence (the
// word alone says nothing to a newcomer) and, when the runner said more,
// that sentence behind it in the tooltip; the warning with the reason the
// server gave for a schedule that will fail; and the runner's message under
// the pill in its short form - why it paused or finished, or what happened
// at the last due time. The message lives here rather than in a column of
// its own so the row's actions stay on the screen at a laptop width, and it
// says itself only when it adds something: a message that repeats the
// pill's word is the pill said twice.
function stateCell(h, s) {
  const [kind, dotKind] = STATE[s.state] || ["mute", "n"];
  const said = Boolean(s.message) && s.message !== s.state;
  const cell = h("div", { class: "sched-state" },
    h("span", {
      class: "pill " + kind,
      title: why(s.state) + (said ? " " + s.message : ""),
    }, dot(h, dotKind), s.state));
  if (willFail(s)) {
    cell.append(h("span", {
      class: "pill bad",
      title: s.offWhy || "Its model sits at a switched-off connection.",
    }, "cannot run: connection off"));
  }
  if (said) {
    cell.append(h("div", { class: "sched-msg" },
      h("span", { class: "sched-msg-text" }, shortMsg(s))));
  }
  return cell;
}

// repeatsCell is the Repeats column: how often the agent starts on its
// own. A cron line is said in the reader's words and the reader's clock,
// with the raw line - the machine's own - in the tooltip; a line too fine
// for plain words stays raw, in the table's shared muted mono. Under
// either, the muted day the schedule has been running since. A loop says
// its runs and its pace: "up to 5 runs, one after another", or with an
// interval "up to 3 runs, every 1 min".
function repeatsCell(h, s) {
  const lines = [];
  if (s.cron) {
    const words = cronWords(s.cron);
    lines.push(words
      ? h("span", { title: s.cron + " (UTC)" }, words)
      : h("span", { class: "mono nowrap", title: s.cron + " (UTC)" }, s.cron));
  } else {
    const runs = s.maxRuns === 1 ? "1 run" : s.maxRuns + " runs";
    lines.push(h("span", {}, "up to " + runs +
      (s.interval ? ", every " + Math.round(s.interval / 6e10) + " min" : ", one after another")));
  }
  if (s.created) lines.push(quiet(h, "since " + shortDay(s.created)));
  return h("div", { class: "sched-loop" }, ...lines);
}

// lastRunCell is the Last run column: the run itself, not a link to it -
// the state's dot and word beside how long ago it was, the exact moment
// in the tooltip, and the whole thing linked while the runner still keeps
// the job. Once the runner has pruned it there is nothing to link to, and
// the cell says so in muted words; a schedule that never ran wears a dash.
// Exported for the test.
export function lastRunCell(h, ui, s) {
  if (!s.lastJob) return quiet(h, UNKNOWN);
  if (s.lastJobGone) return quiet(h, "no longer kept");
  const face = [];
  if (s.lastJobState) face.push(dot(h, jobDot(s.lastJobState)), " " + plainState(s.lastJobState));
  if (s.lastRunAt) {
    if (face.length) face.push(" · ");
    face.push(h("span", { title: ui.listTimeTip(s.lastRunAt) || undefined }, ui.listTime(s.lastRunAt)));
  }
  const attrs = {
    class: "link-button nowrap",
    href: "#/job/" + encodeURIComponent(s.runner) + "/" + encodeURIComponent(s.lastJob),
  };
  // A run the runner cannot describe (a schedule saved before the state
  // was kept, on a runner that does not send it) still links to it, but in
  // plain words rather than a bare "open" - a word with no referent reads
  // as a glitch beside a column of states and times.
  const said = [s.lastJobState ? why(s.lastJobState) : "", s.lastRunAt ? ui.fmtWhenSecs(s.lastRunAt) : ""]
    .filter(Boolean).join(" ");
  if (said) attrs.title = said;
  return h("a", attrs, ...(face.length ? face : ["view the run"]));
}

// schedulesView renders the page (ui.show) and keeps it fresh (ui.every).
// deps come in as ui: { h, api, set, show, fail, say, every, fmtWhen, plural }.
export async function schedulesView(ui) {
  const { h, api, set, show, fail, say, every, fmtWhen, fmtWhenSecs, plural } = ui;
  const stats = h("div", {});
  const notice = h("div", { class: "notice-box", hidden: true });
  const emptySlot = h("div", { hidden: true });

  const path = (s) => "/api/runners/" + encodeURIComponent(s.runner)
    + "/schedules/" + encodeURIComponent(s.id);

  // act runs a schedule action, says so, and reads the list again after it,
  // so the row wears its new state without a reload of the whole page.
  const act = (s, what, word) => async () => {
    try {
      await api("POST", path(s) + "/" + what);
      say(word + " " + s.harness + ".");
      await load();
    } catch (err) {
      fail(err);
    }
  };
  // remove asks first: deleting is the one act here that is not reversible
  // from the page.
  const remove = (s) => async () => {
    if (!(await ask(DELETE_QUESTION))) return;
    try {
      await api("DELETE", path(s));
      say("Deleted " + s.harness + ".");
      await load();
    } catch (err) {
      fail(err);
    }
  };

  const table = listTable(h, {
    lead: h("button", {
      class: "primary", type: "button",
      title: "Open an agent and set \"When it runs\" to a schedule",
      onclick: () => { location.hash = "#/agents"; },
    }, "Choose an agent to schedule"),
    searchPlaceholder: "Search schedules…",
    sortSigns: true,
    filters: [
      {
        id: "state", label: "State:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "active", label: "active" },
          { id: "paused", label: "paused" },
          { id: "finished", label: "finished" },
        ],
        match: (row, v) => v === "all" || row.state === v,
      },
    ],
    columns: [
      { key: "state", label: "State", render: (s) => stateCell(h, s) },
      {
        key: "harness", label: "Agent", sortable: true,
        render: (s) => h("a", {
          class: "sched-name" + (s.harness.length > 24 ? " wrap-long" : ""),
          href: "#/agent/" + encodeURIComponent(s.harness),
        }, s.harness),
      },
      // The runner's name is an identifier, not a sentence: it never wraps.
      { key: "runner", label: "Runner", sortable: true, render: (s) => h("span", { class: "nowrap" }, s.runner) },
      { key: "when", label: "Repeats", render: (s) => repeatsCell(h, s) },
      {
        key: "runs", label: "Runs", sortable: true,
        // The sort key is the count, not the cell's words: "3 runs" must
        // come before "12 runs", which the words would not. A loop wears
        // its share of its runs: "1 of 5". The words stay on one line: a
        // count broken over two lines reads as two counts.
        sortValue: (s) => s.runs || 0,
        render: (s) => h("span", { class: "nowrap" },
          s.maxRuns ? (s.runs || 0) + " of " + s.maxRuns : plural(s.runs || 0, "run")),
      },
      {
        key: "next", label: "Next run", sortable: true,
        // The due time as a number: the formatted words would not sort.
        sortValue: (s) => nextAt(s),
        render: (s) => (s.nextRun
          ? h("span", { class: "nowrap" }, fmtWhen(s.nextRun))
          : quiet(h, UNKNOWN)),
      },
      { key: "last", label: "Last run", render: (s) => lastRunCell(h, ui, s) },
      {
        key: "act", label: "", cls: "col-act",
        render: (s) => {
          const items = [];
          if (s.state === "active") items.push({ label: "Pause", icon: "pause", fn: act(s, "pause", "Paused") });
          if (s.state === "paused") items.push({ label: "Resume", icon: "play", fn: act(s, "resume", "Resumed") });
          // The last run, while the runner still keeps it: the row itself
          // opens the agent, so the run needs a way of its own.
          if (s.lastJob && !s.lastJobGone) {
            items.push({
              label: "Open last run",
              fn: () => { location.hash = "#/job/" + encodeURIComponent(s.runner) + "/" + encodeURIComponent(s.lastJob); },
            });
          }
          items.push({ label: "Delete", icon: "trash", danger: true, fn: remove(s) });
          return rowMenu(h, s.harness, items);
        },
      },
    ],
    rows: [],
    empty: "No schedule matches this list.",
    none: "Nothing scheduled yet.",
    // A row is the agent: a click anywhere on it (not on its own links or
    // buttons) opens the agent's Runs tab, where the runs live.
    onRow: (s) => { location.hash = "#/agent/" + encodeURIComponent(s.harness) + "/runs"; },
  });
  // Until the first list has arrived the table says nothing: its empty
  // message reads as "no schedules", which is not yet known to be true.
  table.el.hidden = true;

  // The notice, the empty state and the table are blocks of the page's own
  // column, so the section's 20px gap is the air between them: the notice
  // does not sit on the tools row below it.
  show(h("section", { class: "schedules-root" },
    pageHeader(h, "Schedules", LEAD),
    stats,
    notice,
    emptySlot,
    table.el));

  // --- the data ---

  let list = [];          // the schedules as the list endpoint last said
  let loading = false;    // a list call is in flight; a cycle skips itself

  // paintStats is the strip above the list: how many schedules there are,
  // how many of them cannot run (the number that means work, in its
  // warning colour), and when the next run is due.
  const paintStats = () => {
    const active = list.filter((s) => s.state === "active").length;
    const doomed = list.filter(willFail).length;
    let soonest = null;
    for (const s of list) {
      const t = nextAt(s);
      if (t === Infinity) continue;
      if (!soonest || t < soonest.t) soonest = { t, s };
    }
    set(stats, statRow(h, [
      { label: "Schedules", value: String(list.length), sub: active + " active" },
      {
        label: "Cannot run", value: String(doomed), cls: doomed ? "warn" : "",
        sub: doomed ? "model connection switched off" : "every schedule can run",
      },
      {
        label: "Next run", value: soonest ? fmtWhen(soonest.s.nextRun) : UNKNOWN,
        sub: soonest ? "on " + soonest.s.harness : "nothing is scheduled",
      },
    ]));
  };

  // paintNotice says the runners the Control Center could not reach: their
  // schedules are not in the list below, and the reader deserves to know
  // why the list is short.
  const paintNotice = (errs) => {
    const entries = Object.entries(errs || {});
    notice.hidden = entries.length === 0;
    if (entries.length) {
      set(notice, ...entries.map(([r, e]) =>
        h("div", {}, "Runner " + r + " is unreachable: " + e)));
    }
  };

  const paint = () => {
    // The rows that will fail come first, then the soonest due, then the
    // name, so the worst is on top without the reader having to sort.
    const rows = list.slice();
    rows.sort((a, b) => {
      const p = (willFail(a) ? 0 : 1) - (willFail(b) ? 0 : 1);
      if (p) return p;
      const na = nextAt(a);
      const nb = nextAt(b);
      if (na < nb) return -1;
      if (na > nb) return 1;
      return a.harness.localeCompare(b.harness);
    });
    const none = list.length === 0;
    table.el.hidden = none;
    emptySlot.hidden = !none;
    if (none) {
      set(emptySlot, emptyState(h,
        "No schedules yet. An agent with a trigger becomes one when you start it."));
    }
    table.setRows(rows);
    paintStats();
  };

  // load asks the list - the one call, the server fanning out to the
  // runners - and never stacks a second call on the first: a slow runner
  // must not turn the 5s cycle into a queue.
  const load = async () => {
    if (loading) return;
    loading = true;
    let data;
    try {
      data = await api("GET", "/api/schedules");
    } catch (err) {
      loading = false;
      fail(err);
      return;
    }
    loading = false;
    list = (data && data.schedules) || [];
    paintNotice(data && data.errors);
    paint();
  };

  await load();
  every(5000, load);
}