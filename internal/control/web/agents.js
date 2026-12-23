// The All agents page: the library as one table, as the mockup draws it -
// four figures on top, the tabs and the search and the filters over the
// table, problems first, a row that opens the agent it names, and a footer
// that counts the list and pages through it.
//
// One call fills it: the Control Center asks the runners, not the browser.
// The jobs call reads "what ran today", which the agents call does not say.

import { byProblem, dot, listTable, pageHeader, rowMenu, statRow, tabs } from "./components.js";
import { agentState, why } from "./states.js";
import { fmtCompact, listTime, listTimeTip, money } from "./format.js";
import { makeAgentRunner } from "./agent.js";
import { deleteAgent } from "./harness-form.js";
import { runsURL } from "./runs.js";
import { openSessions } from "./slots.js";

// TABS are the four ways the mockup lets a person narrow the list at a
// glance; the status filter below the tabs says the same thing in one
// menu, and the two stay in step.
const TABS = [
  { id: "all", label: "All agents" },
  { id: "running", label: "Running" },
  { id: "needs", label: "Needs you" },
  { id: "scheduled", label: "Scheduled" },
];
const TAB_STATUS = { running: "running", needs: "needs_you", scheduled: "scheduled" };

// STATUS_WORDS are the states the status menu offers, in plain words.
const STATUS_WORDS = [
  ["", "all"], ["needs_you", "needs you"], ["running", "running"],
  ["scheduled", "scheduled"], ["failed", "failed"], ["idle", "idle"],
];

// lastRun is the pill in the "Last run" column: the state of the newest
// run in the words a person uses, with its dot. The dot is the agent's
// state from agentState - the one function the sidebar's dot asks too -
// so the two surfaces cannot disagree about an agent: green is running
// and nothing else, and a run that finished is grey, as the sidebar's
// "idle" word says. An agent that never ran says so; a runner that did
// not answer says it cannot tell.
export function lastRun(a) {
  const s = a.jobState || a.status;
  const st = agentState(a);
  const dotKind = st === "needs_you" ? "y" : st === "running" ? "g" : st === "failed" ? "r" : "n";
  let kind, word;
  if (st === "needs_you") { kind = "warn"; word = "needs you"; }
  else if (st === "running") { kind = "ok"; word = "running"; }
  else if (st === "failed") {
    kind = "bad";
    word = s === "timed_out" ? "ran out of time" : s === "over_budget" ? "out of budget" : "failed";
  } else if (s === "succeeded") { kind = "mute"; word = "succeeded"; }
  else if (st === "idle") { kind = "mute"; word = "never ran"; }
  else if (st === "scheduled") { kind = "info"; word = "scheduled"; }
  else { kind = "mute"; word = "cannot tell"; }
  return [kind, word, dotKind];
}

function tokensWord(n) {
  if (!n) return "0";
  return fmtCompact(n);
}

// needsYouSubline says what the "Needs you" figure counts, in words: the
// figure is the number of agents that wait for you, and the subline the
// open sessions that wait across them - "5 sessions across 2 agents" - so
// the two never disagree the way "2" beside "2 sessions wait for you"
// did while five sessions waited. One session waiting keeps the plain
// words; a need without a session (an approval, say) says the agents.
// Approvals are named beside the sentence when there are any.
function needsYouSubline(needs, approvals) {
  if (!needs.length) return "nobody is waiting";
  const sessions = needs.reduce((n, a) => n + (a.waiting || 0), 0);
  const tail = approvals
    ? " · " + approvals + (approvals === 1 ? " approval waiting" : " approvals waiting")
    : "";
  if (!sessions) return needs.length + (needs.length === 1 ? " agent waits for you" : " agents wait for you") + tail;
  if (sessions === 1 && needs.length === 1) return "1 session waits for you" + tail;
  if (sessions === 1) return "1 session across " + needs.length + " agents" + tail;
  if (needs.length === 1) return sessions + " sessions wait for you" + tail;
  return sessions + " sessions across " + needs.length + " agents" + tail;
}

export function agentsView(deps, opts) {
  const { h, api, fmtTime, fmtWhen, say, fail, crumb, remote, confirmRun, refreshSidebar } = deps;
  const root = opts.root;
  // The blocks stack with air between them, as Home's do: the page owns
  // that stack inside its wrapper.
  root.className = (root.className ? root.className + " " : "") + "agents-root";

  let agents = [];
  let jobs = [];
  let today = null;
  let status = "all";

  const head = pageHeader(h, "Agents",
    "Each agent runs in its own sandbox on a runner, with only what you allow.");
  // The open sessions over the whole list, as one line above the figures:
  // a person looking for a session that waits for them starts here, and
  // the link is the runs list narrowed to exactly those runs.
  const openSlot = h("div", { hidden: true });
  const stats = h("div", {});
  const tabBar = h("div", {});
  const newBtn = h("button", {
    class: "primary", type: "button",
    onclick: () => { location.hash = "#/new"; },
  }, "+ New agent");

  // The menu at the end of a row: the three things a person does with an
  // agent from the list - start it again, change it, remove it. Opening
  // the agent is the row itself, so the menu does not repeat it. Run now
  // goes through the agent page's own path, confirmation and all.
  function menu(a) {
    return rowMenu(h, a.name, [
      {
        label: "Run now", icon: "play",
        fn: () => makeAgentRunner({
          api, say, fail, harness: a.name, remote, confirmRun, fmtWhen, refreshSidebar,
          // The runner the list last saw this agent on, if any: the same
          // "where it runs now" the agent page reads from its own job.
          getKnown: () => (a.job && a.runner ? { runner: a.runner } : null),
        }).runNow(),
      },
      // A paired device watches and steers: the listener refuses the rest, so
      // its menu does not offer it.
      ...(remote ? [] : [{ label: "Edit", icon: "pencil", fn: () => { location.hash = "#/agent/" + encodeURIComponent(a.name) + "/settings"; } },
      { label: "Delete", icon: "trash", danger: true, fn: () => deleteAgent({ api, say, fail, refreshSidebar }, a.name) }]),
    ]);
  }

  const table = listTable(h, {
    lead: remote ? null : newBtn,
    search: "",
    searchPlaceholder: "Search agents…",
    filters: [
      {
        id: "runner", label: "Runner:", value: "",
        options: [{ id: "", label: "all" }],
        match: (r, v) => !v || r.runner === v,
      },
      {
        id: "status", label: "Status:", value: "all",
        options: STATUS_WORDS.map(([id, label]) => ({ id: id || "all", label })),
        match: (r, v) => v === "all" || r.status === v,
        onPick: (v) => { status = v; paintTabs(); },
      },
    ],
    columns: [
      {
        key: "name", label: "Name", sortable: true,
        render: (a) => h("a", {
          class: "agents-name row-name" + (a.name.length > 24 ? " wrap-long" : ""),
          href: "#/agent/" + encodeURIComponent(a.name),
        }, a.name),
      },
      {
        key: "last", label: "Last run",
        render: (a) => {
          const [kind, word, dotKind] = lastRun(a);
          // Several sessions waiting for you is more than the pill's word:
          // the count rides beside it in muted words, as in the sidebar's
          // row, and one - or none - wears nothing.
          return h("span", { class: "nowrap" },
            h("span", { class: "pill " + kind }, dot(h, dotKind), word),
            a.waiting > 1
              ? h("span", { class: "muted", title: a.waiting + " open sessions" }, " · " + a.waiting + " open")
              : null);
        },
      },
      {
        key: "runner", label: "Runner", sortable: true,
        render: (a) => a.runner
          ? h("span", { class: "nowrap" }, a.runner,
              a.runnerOffline ? h("span", { class: "muted" }, " · offline") : null)
          : h("span", { class: "muted" }, "—"),
      },
      {
        key: "model", label: "Model",
        render: (a) => h("span", { class: "mono" }, a.model || "—"),
      },
      {
        key: "risk", label: "Risk",
        // The word carries the level; the tooltip carries the engine's
        // reasons, so the rating is never a bare coloured word.
        render: (a) => a.risk
          ? h("span", { class: "risk " + a.risk, title: (a.riskWhy || []).join("; ") || why(a.risk) }, a.risk)
          : h("span", { class: "muted" }, "—"),
      },
      {
        key: "used", label: "Last used",
        render: (a) => h("span", { class: "nowrap", title: listTimeTip(a.lastEvent || a.finished) || undefined },
          listTime(a.lastEvent || a.finished)),
      },
      { key: "menu", label: "", cls: "cell-act", render: menu },
    ],
    rows: [],
    onRow: (a) => { location.hash = "#/agent/" + encodeURIComponent(a.name); },
    empty: "No agent matches this list.",
    none: "No agents yet.",
  });

  root.replaceChildren(head, openSlot, stats, tabBar, table.el);

  // isProblem is what puts a row at the top: an agent that waits for a
  // person, and an agent whose newest run went wrong.
  const isProblem = (a) => a.status === "needs_you" || a.status === "failed";
  const ordered = () => byProblem(agents, isProblem);

  function activeTab() {
    if (status === "all") return "all";
    const hit = Object.keys(TAB_STATUS).find((id) => TAB_STATUS[id] === status);
    return hit || "all";
  }

  // paintTabs rebuilds the tab row: the chosen one lit, and picking one
  // moves the status menu with it, so the two can never disagree.
  function paintTabs() {
    const lit = activeTab();
    // The top bar's breadcrumb follows the tab, as the mockup's "Agents ›
    // All agents" reads: the page, then the way the list is narrowed.
    if (crumb) {
      const word = TABS.find((t) => t.id === lit);
      if (word) crumb(word.label);
    }
    tabBar.replaceChildren(tabs(h, TABS, lit, (id) => {
      status = TAB_STATUS[id] || "all";
      // The table's own status filter moves with the tab, so the two can
      // never disagree about what the list shows.
      table.setValue("status", status);
      paintTabs();
    }));
  }

  function paintStats() {
    const running = agents.filter((a) => a.status === "running");
    const needs = agents.filter((a) => a.status === "needs_you");
    const approvals = agents.reduce((n, a) => n + (a.approvals || 0), 0);
    const start = new Date();
    start.setHours(0, 0, 0, 0);
    const ranToday = jobs.filter((j) => {
      const t = new Date(j.started || j.created || 0);
      return !Number.isNaN(t.getTime()) && t >= start;
    });
    const ok = ranToday.filter((j) => j.state === "succeeded").length;
    const bad = ranToday.filter((j) => ["failed", "timed_out", "over_budget", "cancelled"].includes(j.state)).length;
    const runners = new Set(running.map((a) => a.runner).filter(Boolean)).size;
    stats.replaceChildren(statRow(h, [
      {
        label: "Running now", value: String(running.length),
        sub: running.length ? "on " + runners + (runners === 1 ? " runner" : " runners") : "nothing is running",
      },
      {
        label: "Needs you", value: String(needs.length), cls: needs.length ? "warn" : "",
        sub: needsYouSubline(needs, approvals),
      },
      {
        label: "Runs today", value: String(ranToday.length),
        sub: h("span", {},
          h("span", { class: "good" }, ok + " ok"),
          bad ? h("span", {}, " · ", h("span", { class: "bad" }, bad + " failed")) : null),
      },
      {
        label: "Tokens today", value: tokensWord(today && today.tokens),
        sub: today && today.known
          ? money(today.costUSD) + " spent"
          : "a model has no price",
      },
    ]));
  }

  function paint() {
    paintOpen();
    paintStats();
    paintTabs();
    table.setRows(ordered());
  }

  // paintOpen wears the one line over the figures: how many sessions wait
  // for a person across every agent, and the way to see exactly them.
  function paintOpen() {
    const open = openSessions(jobs);
    openSlot.hidden = open.length === 0;
    if (open.length === 0) {
      openSlot.replaceChildren();
      return;
    }
    openSlot.replaceChildren(h("p", { class: "open-sessions" },
      h("a", { href: runsURL("needs_you") },
        open.length + (open.length === 1 ? " open session" : " open sessions") + " →")));
  }

  async function load() {
    const d = await api("GET", "/api/agents");
    let j = { jobs: [] };
    try {
      j = await api("GET", "/api/jobs");
    } catch (err) {
      j = { jobs: [] };
    }
    set((d && d.agents) || [], (d && d.errors) || {}, (j && j.jobs) || [], (d && d.today) || null);
  }

  // set takes a payload - from the load above or from the sidebar's shared
  // poll - and shows it. The poll carries the agents; the jobs and the
  // spend are the load's, and stay until the next load.
  function set(list, errs, jobList, todayPayload) {
    agents = list;
    jobs = jobList || jobs;
    today = todayPayload || today;
    table.setOptions("runner", [
      { id: "", label: "all" },
      ...[...new Set(agents.map((a) => a.runner).filter(Boolean))].sort().map((r) => ({ id: r, label: r })),
    ]);
    paint();
  }

  return { root, load, set };
}

// paintThenLoad is how the agents page starts: it paints the sidebar's
// last answer first, if there is one, and then runs the page's own reads.
// The poll carries the agents, but the jobs and the spend of today are the
// page's, and only load() fetches them - painting from the cache and
// returning there left the figures counting an empty list while the rows,
// fed by the poll, showed runs of today.
export async function paintThenLoad(page, cached) {
  if (cached) page.set((cached.agents) || [], (cached.errors) || {});
  await page.load();
}
