// Tools page (ADR-0026), rebuilt around the agents: agents choose tools and
// runners only carry them out. Three tabs: the named tool sets the harness
// form's picker offers and the agents that use them; the agents and the
// tools each asks for, with the problems - a tool its runner blocks, a
// runner that is not answering; and the runners as the fleet overview, the
// mirror they fetch from, the packages they hold, the tools their admin
// has blocked.
//
// Read-only, like the card on the runner page: it says what is held and
// where the packages come from, and offers no way to free disk - freeing
// it is a decision, and a page that refreshes every few seconds is no place
// to make one.
//
// The runners list is one call on its own beat: GET /api/runners carries
// every runner's status, and the Control Center fans out to the runners
// itself. The agents and the deny lists are asked once per visit, not on
// every refresh: they change rarely, and a hundred runner calls every five
// seconds is waste.

import { chipCap, dot, emptyState, listTable, pageHeader, pill, rowMenu, statRow, tabs } from "./components.js";
import { MIRROR_PLAIN, mirrorText } from "./toolcache.js";
import { TOOL_SETS } from "./harness-form.js";
import { fmtBytes } from "./format.js";

const LEAD = "Each agent installs only the tools it asks for. Pick them in the agent's Settings; runners fetch them from their mirror and may block some.";

// The tabs' ids, in their order, and the deep link's shape: "#/tools/" plus
// the id, as the Secrets page's tabs are. Tool sets is the first: the page
// is about what agents ask for, and the sets are the names they ask in.
const TABS = [
  { id: "sets", label: "Tool sets" },
  { id: "agents", label: "Agents" },
  { id: "runners", label: "Runners" },
];

// mirrorProblem says a runner's mirror needs attention: it is not
// answering, or only part of it is. A runner that has not answered at all
// counts as a problem too - there is no mirror state to trust.
function mirrorProblem(v) {
  if (!v.status) return true;
  const m = v.status.toolCache && v.status.toolCache.mirror;
  return m === "unreachable" || m === "partial";
}

// dotOf is the row's dot, the same the fleet's picker wears: red when the
// runner does not answer, yellow while this Control Center is installing
// it, grey when its admin stopped it, green when it answers.
function dotOf(v) {
  if (!v.status && !v.installing) return "r";
  if (v.installing) return "y";
  return v.status.killed ? "n" : "g";
}

// The dash and the word: a dash means the runner did not answer, so the
// cell is unknown; a runner that answered and holds nothing says "none".
// The two must not be confused - a dash where a value is empty reads as a
// broken page, and "none" where the truth is unknown reads as a lie.
const UNKNOWN = "—";
const EMPTY = "none";
const quiet = (h, text) => h("span", { class: "muted" }, text);

// errWords is a failure in the plain words a table cell can hold: the
// message the server gave, or the error's own words when there is none.
const errWords = (err) => String((err && err.message) || err || "unknown error");

// mirrorCell is the Mirror column: the mirror's state, with the Alpine
// release in front when the runner names one. A mirror that is not
// answering wears red; one that is not configured or not asked yet wears
// the muted grey. A runner that has not answered has no mirror to describe
// (a dash); one that answers but keeps no cache has no mirror at all
// ("none").
function mirrorCell(h, v) {
  const st = v.status;
  if (!st) return quiet(h, UNKNOWN);
  if (!st.toolCache) return quiet(h, EMPTY);
  const m = st.toolCache.mirror;
  // The state for a mirror that is not configured says so in full, in the
  // plain words: a bare "none" in this column means the empty cell above,
  // and the two must not wear the same word.
  const text = m === "none" ? MIRROR_PLAIN.none : mirrorText(st);
  if (m === "unreachable" || m === "partial") return h("span", { class: "mirror-bad" }, text);
  if (m === "none" || m === "untried") return quiet(h, text);
  return text;
}

// blockedCell is the Blocked tools column: the names as tags. A runner that
// blocks forty tools still wears three and a "+N more" that opens the whole
// list - a blocked tool that is hidden is a brake nobody can see, so the
// list is never cut, only folded behind one click. A runner that did not
// answer says nothing (a dash); a runner whose settings could not be asked
// says nothing too, because a brake that was not read is not a brake that
// is absent; a runner with an empty list says "none".
function blockedCell(ui, row) {
  const { h } = ui;
  if (!row.v.status || row.deny === undefined) return quiet(h, UNKNOWN);
  if (row.deny.length === 0) return quiet(h, EMPTY);
  return chipCap(h, ui, row.deny, (n) => h("span", { class: "tool-tag" }, n),
    { title: "Tools blocked on " + row.v.name, name: (x) => x });
}

// nameOf is a package name without its version: the install list may carry
// "curl@8.5.0-r0" or bare "curl", and the deny list speaks in bare names.
const nameOf = (t) => String(t).split("@")[0];

// toolChips folds an agent's install list the way the picker wrote it: a
// set the agent installed whole wears its set name, and the tools that are
// not part of a whole set wear their own names. A set half installed is not
// the set, so its half shows as tools.
function toolChips(tools) {
  const names = tools.map(nameOf);
  const chips = [];
  const covered = new Set();
  for (const s of TOOL_SETS) {
    if (s.tools.every((t) => names.includes(t))) {
      chips.push({ kind: "set", text: s.name });
      for (const t of s.tools) covered.add(t);
    }
  }
  for (const n of names) {
    if (!covered.has(n)) chips.push({ kind: "pkg", text: n });
  }
  return chips;
}

// chipOf is one tool chip: a set name wears the body font on a subtle
// accent tint, so it does not read as a package name in the mono tag; a
// package keeps the mono tag.
function chipOf(ui, c) {
  const { h } = ui;
  return h("span", { class: "tool-tag" + (c.kind === "set" ? " chip-set" : "") }, c.text);
}

// agentProblem says what is wrong with an agent's tools, or nothing when
// there is nothing to say: a tool its runner blocks, or a runner that did
// not answer so nothing about its blocks can be claimed. An agent that asks
// for no tools has no tool problem whatever its runner says - there is
// nothing to install, so nothing to block and nothing to fail to read; the
// unknown and the blocked are about what an agent asks for. The runner's
// package index is not checked here: a runner reports what it holds and
// whether its mirror answers, not the catalogue it could fetch from, so
// "the mirror does not have this package" is not knowable from here.
function agentProblem(a, byName, denies) {
  if ((a.tools || []).length === 0) return { kind: "", text: "" };
  if (!a.runner) return { kind: "y", text: "the agent names no runner yet" };
  const v = byName.get(a.runner);
  if (!v || !v.status) {
    return { kind: "y", text: "its runner " + a.runner + " is not answering" };
  }
  const deny = denies.get(a.runner);
  if (deny === undefined) {
    return { kind: "y", text: "its runner's blocked tools could not be read" };
  }
  const blocked = a.tools.map(nameOf).filter((n) => deny.includes(n));
  if (blocked.length > 0) {
    return { kind: "r", text: blocked.join(", ") + (blocked.length === 1 ? " is" : " are") + " blocked on " + a.runner };
  }
  return { kind: "", text: "" };
}

export async function toolsView(ui, tab) {
  const { h, api, set, show, fail, every, plural } = ui;
  const page = { tab: TABS.some((t) => t.id === tab) ? tab : TABS[0].id };
  const stats = h("div", {});
  const tabBar = h("div", {});
  const emptySlot = h("div", { hidden: true });

  let views = [];           // the runners as the list endpoint last said
  let agents = [];          // the agents as the library last said
  let agentsAsked = false;  // the first agent answer has arrived, good or bad
  let agentsErr = null;     // the last agent answer's failure, if it failed
  let loading = false;      // a list call is in flight; a cycle skips itself
  const denies = new Map(); // runner name -> its blocked tool names, once asked

  const setsTable = listTable(h, {
    searchPlaceholder: "Search sets…",
    columns: [
      { key: "name", label: "Set", render: (s) => h("b", {}, s.name) },
      {
        key: "tools", label: "Packages",
        render: (s) => chipCap(h, ui, s.tools, (t) => h("span", { class: "tool-tag" }, t),
          { title: "Packages in " + s.name, name: (x) => x }),
      },
      { key: "used", label: "Used by", render: (s) => usedCell(s) },
    ],
    rows: TOOL_SETS,
    empty: "No set matches this list.",
  });

  const agentsTable = listTable(h, {
    searchPlaceholder: "Search agents…",
    sortSigns: true,
    trail: h("span", { class: "table-trail" }, "Problems first"),
    filters: [
      {
        id: "runner", label: "Runner:", value: "",
        options: [{ id: "", label: "all" }],
        match: (a, v) => !v || a.runner === v,
      },
      {
        id: "status", label: "Status:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "problems", label: "all problems" },
          { id: "blocked", label: "blocked" },
          { id: "unknown", label: "unknown" },
        ],
        match: (a, v) => v === "all"
          || (v === "problems" ? a.problem.kind !== ""
            : v === "blocked" ? a.problem.kind === "r" : a.problem.kind === "y"),
      },
    ],
    columns: [
      {
        key: "name", label: "Agent", sortable: true,
        render: (a) => h("a", {
          class: "tools-name" + (a.name.length > 24 ? " wrap-long" : ""),
          href: "#/agent/" + encodeURIComponent(a.name) + "/settings",
        }, a.name),
      },
      {
        key: "runner", label: "Runner", sortable: true,
        render: (a) => (a.runner
          ? h("a", { class: "tools-name sub", href: "#/runner/" + encodeURIComponent(a.runner) }, a.runner)
          : quiet(h, UNKNOWN)),
      },
      {
        key: "tools", label: "Tools",
        render: (a) => (a.chips.length
          ? chipCap(h, ui, a.chips, (c) => chipOf(ui, c), { title: "Tools " + a.name + " asks for", name: (x) => x.text })
          : quiet(h, EMPTY)),
      },
      { key: "status", label: "Status", render: (a) => statusCell(a) },
    ],
    rows: [],
    empty: "No agent matches this list.",
    onRow: (a) => { location.hash = "#/agent/" + encodeURIComponent(a.name) + "/settings"; },
  });
  // Until the first list has arrived the table says nothing: its empty
  // message reads as "no agent matches", which is not yet known to be true.
  agentsTable.el.hidden = true;

  const runnersTable = listTable(h, {
    searchPlaceholder: "Search runners…",
    sortSigns: true,
    trail: h("span", { class: "table-trail" }, "Problems first"),
    filters: [
      {
        id: "mirror", label: "Mirror:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "ok", label: "ok" },
          { id: "problem", label: "problem" },
        ],
        match: (row, v) => v === "all"
          || (v === "ok"
            ? Boolean(row.v.status && row.v.status.toolCache && row.v.status.toolCache.mirror === "ok")
            : mirrorProblem(row.v)),
      },
    ],
    columns: [
      { key: "dot", label: "", cls: "col-dot", render: (row) => dot(h, dotOf(row.v)) },
      {
        key: "name", label: "Runner", sortable: true,
        // The name cell carries its own dot for the phone, as the runners
        // list does: stacked, a dot column would be a row of its own.
        render: (row) => h("span", { class: "cell-dot-name" }, dot(h, dotOf(row.v)),
          h("a", {
            class: "tools-name" + (row.v.name.length > 24 ? " wrap-long" : ""),
            href: "#/runner/" + encodeURIComponent(row.v.name),
          }, row.v.name)),
      },
      { key: "mirror", label: "Mirror", render: (row) => mirrorCell(h, row.v) },
      {
        key: "held", label: "Packages held", sortable: true,
        // The sort key is the count, not the cell's words: "3 packages"
        // must come before "12 packages", which the words would not.
        sortValue: (row) => (row.v.status && row.v.status.toolCache ? row.v.status.toolCache.packages : -1),
        render: (row) => (row.v.status && row.v.status.toolCache
          ? plural(row.v.status.toolCache.packages, "package")
          : quiet(h, row.v.status ? EMPTY : UNKNOWN)),
      },
      {
        key: "disk", label: "Disk", sortable: true,
        sortValue: (row) => (row.v.status && row.v.status.toolCache ? row.v.status.toolCache.bytes : -1),
        render: (row) => (row.v.status && row.v.status.toolCache
          ? fmtBytes(row.v.status.toolCache.bytes)
          : quiet(h, row.v.status ? EMPTY : UNKNOWN)),
      },
      { key: "blocked", label: "Blocked tools", render: (row) => blockedCell(ui, row) },
      {
        key: "act", label: "", cls: "col-act",
        render: (row) => rowMenu(h, row.v.name, [
          { label: "Open runner page", icon: "external", fn: () => { location.hash = "#/runner/" + encodeURIComponent(row.v.name); } },
          { label: "Manage tools", icon: "external", fn: () => { location.hash = "#/runner/" + encodeURIComponent(row.v.name) + "/images"; } },
        ]),
      },
    ],
    rows: [],
    empty: "No runner matches this list.",
    // The row's own business is the brake: clicking a runner lands on the
    // tools its admin has blocked, not on the page's overview.
    onRow: (row) => { location.hash = "#/runner/" + encodeURIComponent(row.v.name) + "/blocked"; },
  });
  // Until the first list has arrived the table says nothing: its empty
  // message reads as "no runners match", which is not yet known to be true.
  runnersTable.el.hidden = true;

  const setsPanel = h("div", { hidden: true }, setsTable.el);
  const agentsPanel = h("div", { hidden: true }, agentsTable.el);
  const runnersPanel = h("div", {}, emptySlot, runnersTable.el);

  // The tab follows the hash, as the Secrets page's does.
  const pick = (id) => {
    page.tab = id;
    set(tabBar, tabs(h, TABS, page.tab, pick));
    setsPanel.hidden = id !== "sets";
    agentsPanel.hidden = id !== "agents";
    runnersPanel.hidden = id !== "runners";
    history.replaceState(null, "", "#/tools/" + id);
  };

  show(h("section", { class: "tools-root" },
    pageHeader(h, "Tools", LEAD),
    stats,
    tabBar,
    setsPanel,
    agentsPanel,
    runnersPanel));
  pick(page.tab);

  // --- the data ---

  // usedCell is the Tool sets tab's Used by: the agents whose install list
  // carries the set whole (or names the set itself, which the picker never
  // writes but a hand-written harness may), linked to their Settings where
  // the tools are chosen.
  function usedCell(s) {
    const users = agents.filter((a) => {
      const names = (a.tools || []).map(nameOf);
      return names.includes(s.name) || s.tools.every((t) => names.includes(t));
    });
    if (users.length === 0) return quiet(h, "—");
    return chipCap(h, ui, users, (a) => h("a", {
      class: "tools-name", href: "#/agent/" + encodeURIComponent(a.name) + "/settings",
    }, a.name), { title: "Agents using " + s.name, name: (a) => a.name });
  }

  // statusCell is the Agents tab's Status: a muted "nothing to install" for
  // an agent that asks for no tools - not a green pill, because "ok" would
  // say its tools were checked and there were none to check - the word "ok"
  // in green when nothing is known to be wrong, and otherwise the kind of
  // problem in its colour with the reason beside it: a blocked tool in red,
  // a runner that is not answering in yellow, because a brake that was not
  // read is not a brake that is absent.
  function statusCell(a) {
    if (!a.tools.length) return quiet(h, "nothing to install");
    if (!a.problem.kind) return pill(h, "ok", "ok");
    return h("span", { class: "agent-status" },
      pill(h, a.problem.kind === "r" ? "blocked" : "unknown", a.problem.kind === "r" ? "bad" : "warn"),
      h("span", { class: "muted small" }, a.problem.text));
  }

  // paintStats is the strip above the tabs: the page's four figures - the
  // sets on offer, how many agents ask for tools, how many of those ask for
  // something their runner will not give, and how many mirrors answer. The
  // problem count wears red when there is one, because that is the number
  // that means work; the mirror count says what is not yet known instead of
  // calling an unasked mirror answering.
  const paintStats = (agentRows) => {
    let known = 0;
    let ok = 0;
    let bad = 0;
    for (const v of views) {
      const tc = v.status && v.status.toolCache;
      if (!tc) continue;
      known++;
      if (tc.mirror === "ok") ok++;
      if (tc.mirror === "unreachable" || tc.mirror === "partial") bad++;
    }
    const using = agents.filter((a) => (a.tools || []).length > 0).length;
    const rows = agentRows || [];
    const problems = rows.filter((a) => a.problem.kind !== "").length;
    const blocked = rows.filter((a) => a.problem.kind === "r").length;
    const unknown = rows.filter((a) => a.problem.kind === "y").length;
    set(stats, statRow(h, [
      { label: "Tool sets", value: String(TOOL_SETS.length), sub: "named bundles the picker offers" },
      // The sub says what the zero means: a library with no agents, agents
      // that ask for nothing, or a list that never arrived - three different
      // things, and a bare "no agents yet" would lie about two of them.
      { label: "Agents using tools", value: String(using),
        sub: agentsErr ? "the list did not arrive"
          : agents.length === 0 ? "no agents yet"
            : using === 0 ? "none ask for tools"
              : "ask their runner to install" },
      {
        label: "Tool problems", value: String(problems), cls: problems > 0 ? "bad" : undefined,
        sub: problems === 0 ? "none" : blocked + " blocked · " + unknown + " unknown",
      },
      {
        label: "Mirrors", value: ok + " of " + known,
        sub: known === 0 ? "none yet"
          : bad > 0 ? h("span", { class: "bad" }, bad + " unreachable")
            : ok === known ? "all answering"
              : known - ok - bad + " not tried yet",
      },
    ]));
  };

  const paint = () => {
    const byName = new Map(views.map((v) => [v.name, v]));
    const runnerRows = views.map((v) => ({ v, deny: denies.get(v.name) }));
    // Problems first, then the name: the trail says so, and the order keeps
    // it so without the reader having to sort.
    runnerRows.sort((a, b) => (mirrorProblem(a.v) ? 0 : 1) - (mirrorProblem(b.v) ? 0 : 1)
      || a.v.name.localeCompare(b.v.name));
    const none = views.length === 0;
    runnersTable.el.hidden = none;
    emptySlot.hidden = !none;
    if (none) set(emptySlot, emptyState(h, "No runners yet. Add one on the Runners page."));
    runnersTable.setRows(runnerRows);

    const agentRows = agents.map((a) => ({
      name: a.name,
      runner: a.runner || "",
      tools: a.tools || [],
      chips: toolChips(a.tools || []),
      problem: agentProblem(a, byName, denies),
    }));
    agentRows.sort((a, b) => (a.problem.kind === "" ? 1 : 0) - (b.problem.kind === "" ? 1 : 0)
      || a.name.localeCompare(b.name));
    // The table says nothing until the first answer arrives; after that it
    // always shows - the rows, the empty state, or the error the fetch left.
    // Hiding the table with the empty state inside it (the old shape) turned
    // a failed or empty answer into a blank tab with no words at all.
    agentsTable.el.hidden = !agentsAsked;
    if (agentsErr && agentRows.length === 0) {
      agentsTable.setEmpty("The agent list did not arrive: " + errWords(agentsErr));
    } else if (agentRows.length === 0) {
      agentsTable.setEmpty("No agents yet. Add one on the Agents page.");
    } else {
      agentsTable.setEmpty("No agent matches this list.");
    }
    agentsTable.setRows(agentRows);
    agentsTable.setOptions("runner", [
      { id: "", label: "all" },
      ...[...new Set(agents.map((a) => a.runner).filter(Boolean))].sort().map((r) => ({ id: r, label: r })),
    ]);
    setsTable.setRows(TOOL_SETS);
    paintStats(agentRows);
  };

  // load asks the runners list - the one call on the cycle, the server
  // fanning out to the runners - and never stacks a second call on the
  // first: a slow runner must not turn the 5s cycle into a queue.
  const load = async () => {
    if (loading) return;
    loading = true;
    let list;
    try {
      list = await api("GET", "/api/runners");
    } catch (err) {
      loading = false;
      fail(err);
      return;
    }
    loading = false;
    views = Array.isArray(list) ? list : [];
    paint();
    // A failed agent list asks again on the next cycle: an error that only
    // a reopening of the page clears would keep the tab blank for nothing.
    if (agentsErr) {
      await loadAgents();
      paint();
    }
  };

  // loadAgents asks the library for the agents. A failure is not swallowed:
  // it is shown (the notice and the table's own line) and remembered, so the
  // cycle above asks again and the page never sits on a silent blank tab.
  const loadAgents = async () => {
    agentsAsked = true;
    try {
      const d = await api("GET", "/api/agents");
      agents = (d && d.agents) || [];
      agentsErr = null;
    } catch (err) {
      agentsErr = err;
      fail(err);
    }
  };

  // loadOnce asks the two lists that change with a save, not with a run:
  // the agents (their install lists live in the library) and each runner's
  // deny list. A runner that was down when the page opened says nothing is
  // known about its blocks until the next visit.
  const loadOnce = async () => {
    await loadAgents();
    await Promise.all(views.map(async (v) => {
      try {
        const s = await api("GET", "/api/runners/" + encodeURIComponent(v.name) + "/settings");
        denies.set(v.name, (s.settings && s.settings.toolsDeny) || []);
      } catch { /* the row says nothing is known about this runner's blocks */ }
    }));
    paint();
  };

  await load();
  await loadOnce();
  every(5000, load);
}