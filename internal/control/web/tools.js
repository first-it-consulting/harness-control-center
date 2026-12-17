// Tools page (ADR-0026): what each runner keeps between runs - the package
// mirror it fetches from, the packages it holds, the tools its admin has
// blocked - and the named tool sets the harness form's picker offers.
//
// Read-only, like the card on the runner page: it says what is held and
// where the packages come from, and offers no way to free disk - freeing it
// is a decision, and a page that refreshes every few seconds is no place to
// make one.
//
// The list is one call: GET /api/runners carries every runner's status, and
// the Control Center fans out to the runners itself. The deny lists are
// asked once per visit, not on every refresh: they change rarely, and a
// hundred runner calls every five seconds is waste.

import { chipCap, dot, emptyState, listTable, pageHeader, rowMenu, statRow, tabs } from "./components.js";
import { MIRROR_PLAIN, mirrorText } from "./toolcache.js";
import { TOOL_SETS } from "./harness-form.js";

const LEAD = "An agent installs only the tools it asks for; the runner fetches them from its package mirror and keeps them between runs.";

// The tabs' ids, in their order, and the deep link's shape: "#/tools/" plus
// the id, as the Secrets page's tabs are.
const TABS = [{ id: "runners", label: "Runners" }, { id: "sets", label: "Tool sets" }];

// SETS_NOTE is the one sentence the Tool sets tab needs beside its rows.
const SETS_NOTE = "The runner fetches these from its mirror when an agent asks for them.";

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

export async function toolsView(ui, tab) {
  const { h, api, set, show, fail, every, plural } = ui;
  const page = { tab: TABS.some((t) => t.id === tab) ? tab : TABS[0].id };
  const stats = h("div", {});
  const tabBar = h("div", {});
  const emptySlot = h("div", { hidden: true });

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
  });
  // Until the first list has arrived the table says nothing: its empty
  // message reads as "no runners match", which is not yet known to be true.
  runnersTable.el.hidden = true;

  const setsTable = listTable(h, {
    searchPlaceholder: "Search sets…",
    columns: [
      { key: "name", label: "Set", render: (s) => h("b", {}, s.name) },
      {
        key: "tools", label: "Tools",
        render: (s) => chipCap(h, ui, s.tools, (t) => h("span", { class: "tool-tag" }, t),
          { title: "Tools in " + s.name, name: (x) => x }),
      },
    ],
    rows: TOOL_SETS,
    empty: "No set matches this list.",
  });

  const runnersPanel = h("div", {}, emptySlot, runnersTable.el);
  // The note sits above the search, as the Secrets page's sets note does:
  // both pages explain their table in the same place, before the chrome.
  const setsPanel = h("div", { hidden: true }, h("p", { class: "muted" }, SETS_NOTE), setsTable.el);

  // The tab follows the hash, as the Secrets page's does.
  const pick = (id) => {
    page.tab = id;
    set(tabBar, tabs(h, TABS, page.tab, pick));
    runnersPanel.hidden = id !== "runners";
    setsPanel.hidden = id !== "sets";
    history.replaceState(null, "", "#/tools/" + id);
  };

  show(h("section", { class: "tools-root" },
    pageHeader(h, "Tools", LEAD),
    stats,
    tabBar,
    runnersPanel,
    setsPanel));
  pick(page.tab);

  // --- the data ---

  let views = [];           // the runners as the list endpoint last said
  let loading = false;      // a list call is in flight; a cycle skips itself
  const denies = new Map(); // runner name -> its blocked tool names, once asked

  // paintStats is the strip above the tabs: the fleet at a glance - how
  // many runners answer, how many packages the fleet holds between runs,
  // and how many of its mirrors answer. The unreachable count wears red
  // when there is one, because that is the number that means work.
  const paintStats = () => {
    let answering = 0;
    let held = 0;
    let known = 0;
    let ok = 0;
    let bad = 0;
    for (const v of views) {
      const st = v.status;
      if (!st) continue;
      answering++;
      const tc = st.toolCache;
      if (!tc) continue;
      held += tc.packages || 0;
      known++;
      if (tc.mirror === "ok") ok++;
      if (tc.mirror === "unreachable") bad++;
    }
    set(stats, statRow(h, [
      { label: "Runners", value: String(views.length), sub: answering + " answering" },
      { label: "Packages held", value: held.toLocaleString(), sub: "held across all runners" },
      {
        label: "Mirrors", value: ok + " of " + known,
        sub: known === 0 ? "none yet"
          : bad > 0 ? h("span", { class: "bad" }, bad + " unreachable")
            : "all answering",
      },
    ]));
  };

  const paint = () => {
    const rows = views.map((v) => ({ v, deny: denies.get(v.name) }));
    // Problems first, then the name: the trail says so, and the order keeps
    // it so without the reader having to sort.
    rows.sort((a, b) => (mirrorProblem(a.v) ? 0 : 1) - (mirrorProblem(b.v) ? 0 : 1)
      || a.v.name.localeCompare(b.v.name));
    const none = views.length === 0;
    runnersTable.el.hidden = none;
    emptySlot.hidden = !none;
    if (none) set(emptySlot, emptyState(h, "No runners yet. Add one on the Runners page."));
    runnersTable.setRows(rows);
    paintStats();
  };

  // load asks the list - the one call, the server fanning out to the
  // runners - and never stacks a second call on the first: a slow runner
  // must not turn the 5s cycle into a queue.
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
  };

  // loadDenies asks each runner's settings once, for the blocked tools. A
  // runner that was down when the page opened says "—" until the next
  // visit; the deny lists change with a save on the runner's page, and a
  // visit follows such a save.
  const loadDenies = async () => {
    await Promise.all(views.map(async (v) => {
      try {
        const s = await api("GET", "/api/runners/" + encodeURIComponent(v.name) + "/settings");
        denies.set(v.name, (s.settings && s.settings.toolsDeny) || []);
      } catch { /* the row says nothing is known about this runner's blocks */ }
    }));
    paint();
  };

  await load();
  await loadDenies();
  every(5000, load);
}