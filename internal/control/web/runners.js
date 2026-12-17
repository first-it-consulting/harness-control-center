// runners.js - the Runners list: a strip of figures over the fleet, then
// the runners themselves in the shared table, the ones with a problem
// first. A runner that does not answer reads as "not answering", never as
// "empty" or "idle": it is a machine this Control Center cannot ask, and
// the row says so in words.
//
// The list holds only what the runners page itself needs: the refs from
// /api/runners, each runner's status as it answers, and the figures over
// them. Everything a runner can be asked to do (install, update, stop)
// lives in the row's menu and on the runner's own page.

import { ask } from "./ask.js";
import { card, dot, listTable, pill, rowMenu, statRow, tabs } from "./components.js";
import { fmtTime, relTime } from "./format.js";
import { arrangeRunners, localParts } from "./local.js";
import { settingsCards } from "./settings.js";
import { mirrorText, toolCacheCard } from "./toolcache.js";

const dialog = document.getElementById("dialog");

// runnerFields returns the inputs for a runner entry, filled from ref, and
// a function that reads them back. The page passes its h() and the ssh
// aliases it knows: the fields are built outside a view, so they cannot
// close over one, and the runner's own page loads the aliases itself.
export function runnerFields(h, ref, hosts) {
  const name = h("input", { required: true, placeholder: "build-box", pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?" });
  const kind = h("select", {}, h("option", { value: "ssh" }, "over ssh"), h("option", { value: "socket" }, "on this computer"));
  // Over ssh, a host from your ssh configuration, or any other you type.
  const other = ""; // no ssh alias is empty
  const host = h("select", {}, ...(hosts || []).map((v) => h("option", { value: v }, v)), h("option", { value: other }, "Other host…"));
  const where = h("input", { autocomplete: "off" });
  const sync = () => {
    const ssh = kind.value === "ssh";
    host.hidden = !ssh || (hosts || []).length === 0;
    where.hidden = ssh && !host.hidden && host.value !== other;
    where.required = !where.hidden;
    where.placeholder = ssh ? "ssh host, e.g. user@10.0.0.5" : "/run/hcc/runner.sock";
  };
  kind.addEventListener("change", () => {
    where.value = kind.value === "socket" ? "/run/hcc/runner.sock" : "";
    sync();
  });
  host.addEventListener("change", () => {
    sync();
    if (!where.hidden) where.focus();
  });
  if (ref) {
    name.value = ref.name;
    kind.value = ref.socket ? "socket" : "ssh";
    where.value = ref.socket || ref.ssh;
    host.value = (hosts || []).includes(ref.ssh) ? ref.ssh : other;
  } else if ((hosts || []).length > 0) {
    host.value = hosts[0];
  }
  sync();
  const read = () => {
    const out = { name: name.value };
    out[kind.value] = kind.value === "ssh" && !host.hidden && host.value !== other ? host.value : where.value;
    // Kept as it was: the UI does not show it.
    if (kind.value === "ssh" && ref && ref.remoteSocket) out.remoteSocket = ref.remoteSocket;
    return out;
  };
  return { labels: [h("label", {}, "Name", name), h("label", {}, "Reached", kind), h("label", {}, "Address", host, where)], read };
}

// Host aliases from ~/.ssh/config, loaded with the runners page.
let sshHosts = [];

// stateOf is what the list knows about one runner: its ref, its status
// once it has answered, the last contact the Control Center remembers it
// answering with, and whether it is still being asked.
const stateOf = (statuses, ref) => ({ ref, st: (statuses.get(ref.name) || {}).status || null, lc: (statuses.get(ref.name) || {}).lastContact || null, v: statuses.get(ref.name) || null, pending: !statuses.has(ref.name) });

// problemOf says what a row wears beside its name, in the mockup's words:
// a runner that does not answer, one that is full or has waiting jobs, one
// that was stopped, or the two quiet words while the page is still asking.
function problemOf(s) {
  if (!s.v) return ["checking…", "mute"];
  if (s.ref.installing) return ["installing…", "mute"];
  if (!s.st) return ["not answering", "bad"];
  if (s.st.killed) return ["stopped", "mute"];
  if (s.st.queued > 0) return ["full, " + s.st.queued + " waiting", "warn"];
  if (s.st.maxConcurrent && s.st.running >= s.st.maxConcurrent) return ["full", "warn"];
  return null;
}

const dotOf = (s) => {
  const p = problemOf(s);
  if (!s.v || s.ref.installing) return "n";
  if (!s.st) return "r";
  if (s.st.killed) return "n";
  if (p) return "y";
  return "g";
};

// isProblem is what puts a row at the top: a runner that does not answer,
// and a runner with no slot left or jobs waiting. A stopped runner was
// stopped by a person and is not a problem.
const isProblem = (s) => {
  if (!s.v) return false;
  if (s.ref.installing) return false;
  if (!s.st) return true;
  return s.st.queued > 0 || (Boolean(s.st.maxConcurrent) && s.st.running >= s.st.maxConcurrent);
};

// sev is the order the mockup writes the table in: the runners that do
// not answer first, then the ones with no slot or jobs waiting, then the
// stopped, the installing and the quiet. The sort is stable, so the order
// arrangeRunners gives (this Mac first, the rest by name) holds inside a
// rank.
const sev = (s) => {
  if (!s.v) return 9; // still being asked: nowhere near the top
  if (s.ref.installing) return 3;
  if (!s.st) return 0;
  if (s.st.killed) return 2;
  if (s.st.queued > 0 || (Boolean(s.st.maxConcurrent) && s.st.running >= s.st.maxConcurrent)) return 1;
  return 4;
};

// runnerActionItems are the actions a runner offers, as the row menu wears
// them: the words, the glyph, whether the action is destructive or primary,
// and what running it does. after is called once one of them changed
// something. runnerActions draws the same list as buttons for the places
// that are not a menu (the runner page's own row).
export function runnerActionItems(ui, r, pending, after) {
  const { api, say, fail, updateTo, hasUpdateButton } = ui;
  const st = r.status;
  const update = updateTo(r) || r.localUpdate || "";
  const path = "/api/runners/" + encodeURIComponent(r.name);
  const act = (what, msg) => async () => {
    try {
      await api("POST", path + "/" + what);
      say(msg);
      after();
    } catch (err) {
      fail(err);
    }
  };
  // The calm actions first and the destructive one last: the row menu puts
  // its divider before the destructive rows, and an update or an install
  // belongs above that line, not under it with the things that end jobs.
  const items = [];
  if (st && st.killed) items.push({ label: "Accept jobs again", icon: "play", fn: act("resume", r.name + " accepts jobs again. Its schedules stay paused until you resume them.") });
  if (r.installing && r.ssh) items.push({ label: "Show progress", icon: "external", primary: true, fn: () => installRunner(ui, r, update || (st && st.version), after) });
  if (!r.installing && r.ssh && !pending && !st) items.push({ label: "Install Runner", icon: "plus", primary: true, fn: () => installRunner(ui, r, undefined, after) });
  if (hasUpdateButton(r)) items.push({ label: "Update runner", icon: "up", primary: true, fn: () => r.localUpdate ? updateLocal(ui, r, after) : installRunner(ui, r, update, after) });
  if (st && !st.killed) items.push({ label: "Stop all jobs", icon: "stop", danger: true, fn: act("kill", "Stopping every job on " + r.name + ".") });
  return items;
}

// runnerActions are the buttons a runner offers wherever it is shown; the
// runner page's row wears them as buttons, the list's menu wears the same
// actions as menu rows.
export function runnerActions(ui, r, pending, after) {
  const { h } = ui;
  return runnerActionItems(ui, r, pending, after).map((it) => h("button", {
    class: it.danger ? "danger" : it.primary ? "primary" : undefined,
    onclick: it.fn,
  }, it.label));
}

// updateLocal restarts the Mac's own runner with this Control Center's
// version. It asks first: a restart ends every job on the runner.
async function updateLocal(ui, r, after) {
  const { h: _h, api, say, fail } = ui;
  const st = r.status;
  if (st && st.running + st.queued > 0) {
    fail(new Error("Jobs are running or queued on " + r.name + ". Updating restarts it and would end them: wait until they finish, or stop them first."));
    return;
  }
  if (!(await ask("Update the runner on this Mac to " + r.localUpdate + "? It restarts; its jobs history, schedules and settings stay."))) return;
  try {
    await api("POST", "/api/local/setup");
    say("Updating the runner on this Mac…");
  } catch (err) {
    fail(err);
  }
  after();
}

// installRunner asks before making system changes on an ssh host, then
// follows the installer's progress without blocking the page. With
// version, it updates the runner that answers there, keeping its target.
function installRunner(ui, r, version, after) {
  const { h, api, say, fail, set } = ui;
  const st = version ? r.status : null;
  const target = h("input", { required: true, pattern: "server:[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?", value: st ? st.target : "server:" + r.name, autocomplete: "off", readonly: !!st });
  const password = h("input", { type: "password", autocomplete: "off", placeholder: "only if sudo asks for one" });
  const confirmBox = h("input", { type: "checkbox" });
  const verb = st ? "Update" : "Install";
  const start = h("button", { class: "primary", disabled: true }, st ? "Update runner" : "Install Runner");
  const problem = h("div");
  const log = h("pre", { class: "console", hidden: true });
  let timer = null;
  let succeeded = false;

  const clearTimer = () => {
    if (timer) clearTimeout(timer);
    timer = null;
  };
  dialog.addEventListener("close", () => {
    clearTimer();
    if (succeeded) after();
  }, { once: true });
  confirmBox.addEventListener("change", () => { start.disabled = !confirmBox.checked; });

  const poll = async () => {
    clearTimer();
    let st;
    try {
      st = await api("GET", pathForInstall(r));
    } catch (err) {
      set(problem, h("div", { class: "error-box" }, err.message));
      return;
    }
    if ((st.log || []).length > 0) {
      log.hidden = false;
      log.textContent = st.log.join("\n");
      log.scrollTop = log.scrollHeight;
    }
    if (st.running) {
      timer = setTimeout(poll, 2000);
      return;
    }
    if (st.error) {
      set(problem, h("div", { class: "error-box" }, st.error));
      start.disabled = false;
      return;
    }
    succeeded = true;
    say(verb + "d the runner on " + r.ssh + ".");
    set(problem, h("div", { class: "warn-box" }, verb + "d. Close this window to refresh the runner card."));
  };

  const form = h("form", { method: "dialog", onsubmit: async (ev) => {
    ev.preventDefault();
    start.disabled = true;
    set(problem);
    const body = { target: target.value.trim(), confirmed: true };
    if (password.value !== "") body.sudoPassword = password.value;
    password.value = "";
    try {
      await api("POST", pathForInstall(r), body);
      log.hidden = false;
      log.textContent = "Starting…";
      poll();
    } catch (err) {
      fail(err);
      start.disabled = false;
    }
  } },
    h("h2", {}, verb + " the runner on " + r.ssh),
    h("p", { class: "muted" }, verb + "s the hcc runner on this host. It runs as your ssh user and asks sudo only for what it must."),
    h("label", {}, "Target", target),
    h("label", {}, "sudo password", password),
    h("label", { class: "check" }, confirmBox, " I know this changes the host."),
    problem, log,
    h("div", { class: "actions" }, start, h("button", { type: "button", onclick: () => dialog.close() }, "Close")));
  set(dialog, form);
  dialog.showModal();
}

function pathForInstall(r) {
  return "/api/runners/" + encodeURIComponent(r.name) + "/install";
}

// runnersView renders the Runners list. deps come in as ui:
// { h, api, say, fail, show, set, badge, every, updateTo, hasUpdateButton,
//   deviceName }.
export async function runnersView(ui) {
  const { h, api, say, fail, show, set, every, updateTo, hasUpdateButton, deviceName } = ui;
  runnerFields.h = h;
  try {
    sshHosts = (await api("GET", "/api/ssh-hosts")).hosts;
  } catch {
    sshHosts = []; // only suggestions
  }
  const statuses = new Map(); // runner name → what /api/runners/<name> last said
  const setupSlot = h("div", { hidden: true });
  const stats = h("div", {});
  const openAdd = () => openAddDialog(ui, () => runnersView(ui));

  // The menu at the end of a row: whatever the runner itself offers
  // (stopping it, accepting jobs again, installing or updating it), as menu
  // rows. Opening the runner's page is the row itself, so the menu does not
  // repeat it - and a runner with nothing to offer wears no dots at all.
  const menu = (s) => {
    const items = runnerActionItems(ui, s.v || s.ref, s.pending, load);
    if (!items.length) return null;
    return rowMenu(h, s.ref.name, items);
  };

  // updOf is the version a runner can be updated to: the ref from the list
  // carries no status, so the answer the runner gave is what knows.
  const updOf = (s) => {
    const v = s.v || s.ref;
    return updateTo(v) || v.localUpdate;
  };

  const table = listTable(h, {
    search: "",
    searchPlaceholder: "Search runners…",
    sortSigns: true,
    trail: h("span", { class: "table-trail" }, "Problems first"),
    filters: [
      {
        id: "status", label: "Status:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "answering", label: "answering" },
          { id: "down", label: "not answering" },
          { id: "full", label: "full or waiting" },
        ],
        match: (s, v) => v === "all"
          || (v === "answering" && Boolean(s.st))
          || (v === "down" && Boolean(s.v) && !s.ref.installing && !s.st)
          || (v === "full" && isProblem(s) && Boolean(s.st)),
      },
      {
        id: "kind", label: "Kind:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "ssh", label: "Server (ssh)" },
          { id: "local", label: "This Mac" },
        ],
        match: (s, v) => v === "all" || (v === "ssh" ? Boolean(s.ref.ssh) : !s.ref.ssh),
      },
      {
        id: "version", label: "Version:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "update", label: "needs an update" },
          { id: "current", label: "current" },
        ],
        match: (s, v) => v === "all" || (v === "update" ? Boolean(updOf(s)) : !updOf(s)),
      },
    ],
    columns: [
      { key: "dot", label: "", cls: "col-dot", render: (s) => dot(h, dotOf(s)) },
      {
        key: "name", label: "Name", sortable: true,
        render: (s) => {
          const p = problemOf(s);
          // The name cell carries its own dot for the phone: stacked, the
          // row is one card and a dot column of its own would be a row of
          // its own above the name. The column stays for the wide screen,
          // where the dot keeps its own 45px and the names line up.
          return h("span", { class: "cell-dot-name" }, dot(h, dotOf(s)),
            h("span", { class: "nowrap" }, h("b", { class: "row-name" }, s.ref.name),
              p && h("span", { class: "runner-problem " + p[1] }, p[0])));
        },
      },
      { key: "kind", label: "Kind", sortable: true, render: (s) => s.ref.ssh ? "Server (ssh)" : "This Mac" },
      // The sort key is the count, not the words: "10 of 12" must not land
      // before "2 of 4" under the cell's text.
      { key: "jobs", label: "Jobs", sortable: true, sortValue: (s) => (s.st ? s.st.running : -1),
        render: (s) => s.st ? s.st.running + " of " + s.st.maxConcurrent : "—" },
      {
        key: "version", label: "Version", sortable: true,
        render: (s) => {
          const up = updOf(s);
          const v = s.st && s.st.version;
          // An empty cell wears the em dash in the cell's own font, as
          // every other empty cell does; the mono face is for a version.
          return h("span", { class: "nowrap" }, v ? h("span", { class: "mono" }, v) : "—",
            up && " ", up && h("span", { class: "risk medium" }, "update"));
        },
      },
      // The last contact the runner itself reported, in the runners
      // table's word for the newest one ("just now"). A runner that does
      // not answer now still shows the last contact the Control Center
      // remembers it answering with; the dash is only for one it has
      // never heard from.
      { key: "contact", label: "Last contact", sortable: true, render: (s) => {
          const at = (s.st && s.st.lastContact) || s.lc;
          return at ? relTime(at, fmtTime, true) : "—";
        } },
      { key: "menu", label: "", render: menu },
    ],
    rows: [],
    onRow: (s) => { location.hash = "#/runner/" + encodeURIComponent(s.ref.name); },
    empty: "No runner matches this list.",
  });

  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Runners"),
        h("p", { class: "muted" }, "A runner is a machine that starts the sandboxes. Each one has its own limits, images and blocked tools.")),
      h("div", { class: "actions" }, h("button", { class: "primary", onclick: openAdd }, "+ Add runner"))),
    setupSlot,
    stats,
    table.el);

  let allRefs = [];
  function paint() {
    const states = allRefs.map((ref) => stateOf(statuses, ref));
    const answered = states.filter((s) => s.st).length;
    const down = states.filter((s) => Boolean(s.v) && !s.ref.installing && !s.st).length;
    const running = states.reduce((n, s) => n + (s.st ? s.st.running : 0), 0);
    const slots = states.reduce((n, s) => n + (s.st ? s.st.maxConcurrent : 0), 0);
    const updates = states.filter((s) => updOf(s)).length;
    set(stats, statRow(h, [
      { label: "Runners", value: String(allRefs.length), sub: answered + " answering" },
      { label: "Not answering", value: String(down), cls: down ? "bad" : undefined, sub: down ? "see the rows below" : "none" },
      { label: "Jobs running", value: String(running), sub: "of " + slots + " slots" },
      { label: "Need an update", value: String(updates), cls: updates ? "warn" : undefined, sub: "older than this Control Center" },
    ]));
    table.el.hidden = allRefs.length === 0;
    table.setRows(states.slice().sort((a, b) => sev(a) - sev(b)));
  }

  const refresh = (ref) => {
    const key = JSON.stringify(ref);
    api("GET", "/api/runners/" + encodeURIComponent(ref.name))
      .then((v) => {
        statuses.set(ref.name, v);
        const held = allRefs.find((r) => r.name === ref.name);
        if (held && JSON.stringify(held) !== key) return; // removed or changed meanwhile
        paint();
      })
      .catch(() => {}) // the next round tries again
  };

  const load = async () => {
    let runners;
    try {
      installable = await api("GET", "/api/runner-version").catch(() => null);
      runners = await api("GET", "/api/runners?status=false");
      const l = await api("GET", "/api/local").catch(() => null);
      local = l && !l.supported ? l : null;
    } catch (err) {
      fail(err);
      return;
    }
    const parts = local && localParts({ h, api, fail, say, remote: deviceName !== null }, local, load);
    const arranged = arrangeRunners(runners, local, parts && parts.ready);
    allRefs = arranged.runners;
    // Follow a running setup step by step; stop when the page is gone.
    if (parts && parts.running) setTimeout(() => load(), 1000);
    set(setupSlot, arranged.setup && h("div", { class: "card local" }, h("h3", {}, "This Mac"), ...parts.body));
    // An empty slot would still take its share of the stack's gap; an
    // empty card takes no room at all.
    setupSlot.hidden = !arranged.setup;
    paint();
    allRefs.forEach(refresh);
  };

  let local = null;
  await load();
  every(5000, load);
}
// openAddDialog is the "Add a runner" dialog: the fields, the promise, and
// what happens after, so the page that added the runner can refresh.
function openAddDialog(ui, after) {
  const { h, api, say, fail, set } = ui;
  const fields = runnerFields(h, null, sshHosts);
  const form = h("form", { class: "form-stack", onsubmit: async (ev) => {
    ev.preventDefault();
    const ref = fields.read();
    try {
      await api("POST", "/api/runners", ref);
      say("Added runner " + ref.name + ".");
      dialog.close();
      after();
    } catch (err) {
      fail(err);
    }
  } },
    h("h2", {}, "Add a runner"),
    h("p", { class: "muted" }, "Over ssh, your own ssh configuration and keys are used. If a server is unreachable, its row can install the runner for you, and when a newer version is available, update it."),
    ...fields.labels,
    h("div", { class: "actions" }, h("button", { class: "primary" }, "Add runner"),
      h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  set(dialog, form);
  dialog.showModal();
}

// --- one runner's page ---

// installable is the version an install or update would put on a server
// ({version} or {error}), as the runners page last asked.
let installable = null;

// updateTo is the version r's runner can be updated to, if it runs another.
export function updateTo(r) {
  const v = installable && installable.version;
  return r.ssh && r.status && v && v !== "unknown" && r.status.version !== v ? v : "";
}

// hasUpdateButton says whether the page offers r an "Update runner" button.
// runnerActions draws it and settings.js points at it, so the two have to
// agree on when it exists: a sentence that names a button the page does not
// show sends its reader looking for something that is not there. It is a
// function and not a value because installable and the runner's own version
// both arrive after the page is built.
export function hasUpdateButton(r) {
  return !r.installing && !!(updateTo(r) || r.localUpdate);
}

// DOWN is what the runner page says when the runner does not answer. It is a
// constant because the runner's own error is compared against it: an error
// that reads the same as the summary would otherwise earn a Details
// disclosure that opens onto the sentence already on the screen.
const DOWN = "The runner does not answer.";

// elapsed says how long ago an ISO time was, in minutes and seconds.
function elapsed(since) {
  const secs = Math.max(0, Math.round((Date.now() - new Date(since).getTime()) / 1000));
  return secs < 60 ? secs + " s" : Math.floor(secs / 60) + " min " + (secs % 60) + " s";
}

// installingNotice is the notice an installing or updating runner wears.
function installingNotice(h, r) {
  const st = r.status;
  return r.installing && h("div", { class: "notice-box" },
    h("p", {}, (st ? "Updating" : "Installing") + " for " + elapsed(r.installing.started) +
      (st ? ". The runner restarts at the end." : ". Building the VM images can take several minutes.")),
    r.installing.step && h("p", { class: "muted" }, "Now: " + r.installing.step));
}

// statePill is the state the side column wears: the words the list wears,
// in the pill's shape, with the dot the mockup puts beside them.
function statePill(h, r) {
  const st = r.status;
  let d = "g", text = "answering", kind = "ok";
  if (r.installing) { d = "y"; text = st ? "updating…" : "installing…"; kind = "warn"; }
  else if (!st) { d = "r"; text = "not answering"; kind = "bad"; }
  else if (st.killed) { d = "n"; text = "stopped"; kind = "mute"; }
  return h("span", { class: "pill " + kind }, dot(h, d), text);
}

// RUN_DOT is the dot a run wears in the recent-runs list and the Runs tab.
const RUN_DOT = {
  succeeded: "g", failed: "r", timed_out: "r", over_budget: "r",
  running: "y", queued: "y", waiting: "y", provisioning: "y", scheduled: "y",
};
const runDot = (j) => RUN_DOT[j.state] || "n";
const stateKind = (s) => (s === "succeeded" ? "ok"
  : s === "failed" || s === "timed_out" || s === "over_budget" ? "bad"
    : s === "cancelled" ? "mute" : "info");

// runnerView is one runner's page: the fleet's picker, five tabs, the
// settings in cards with the save bar under them, and the status and the
// recent runs in the column at the right. The status parts follow the
// runner; the forms stay as the person left them. tab0 is the tab a deep
// link named ("#/runner/<name>/images"); an unknown one falls back to the
// first tab, as the router's parts are untrusted.
export async function runnerView(ui, name, tab0) {
  const { h, api, say, fail, show, set, every, fmtTime, fmtWhen, ask, plural, fmtBytes, fmtDuration } = ui;
  let hosts = [];
  try {
    hosts = (await api("GET", "/api/ssh-hosts")).hosts;
  } catch {
    hosts = []; // only suggestions
  }
  const path = "/api/runners/" + encodeURIComponent(name);
  let r;
  try {
    r = await api("GET", path);
  } catch (err) {
    fail(err);
    return;
  }

  const TABS = [
    { id: "overview", label: "Overview" },
    { id: "settings", label: "Settings" },
    { id: "blocked", label: "Blocked tools" },
    { id: "images", label: "Images & tools" },
    { id: "runs", label: "Runs" },
  ];
  // The tab a deep link named, when it names one of the page's tabs; an
  // unknown tab falls back to the first.
  let tab = TABS.some((t) => t.id === tab0) ? tab0 : TABS[0].id;
  let jobs = [];
  let sc = null; // the settings cards, once the runner has answered them
  let settingsAsked = false;

  const pickSlot = h("div", { class: "runner-pick" });
  // The slot grows: the tab row's line runs to the "+ Add runner" at its
  // end, as the mockup's row has it.
  const tabBar = h("div", { class: "runner-tabs-slot" });
  const panels = {
    overview: h("div", { class: "stack runner-panel runner-panel-overview" }),
    settings: h("div", { class: "stack runner-panel runner-panel-settings" }),
    blocked: h("div", { class: "stack runner-panel runner-panel-blocked" }),
    images: h("div", { class: "stack runner-panel runner-panel-images" }),
    runs: h("div", { class: "stack runner-panel runner-panel-runs" }),
  };
  // The settings and the blocked tools each wear one block wrap: the save
  // bar is sticky, and a sticky element can only move inside a parent
  // taller than itself, which a grid row or an empty slot never gives it.
  const settingsWrap = h("div", { class: "runner-wrap" });
  const blockedWrap = h("div", { class: "runner-wrap" });
  const left = h("div", { class: "stack" }, panels.overview, panels.settings,
    panels.blocked, panels.images, panels.runs);
  const statusEl = h("div", { class: "card" });
  const runsEl = h("div", { class: "card" });
  const side = h("div", { class: "stack runner-side" }, statusEl, runsEl);

  const paintTabs = () => {
    set(tabBar, tabs(h, TABS.map((t) => (t.id === "runs" ? { id: t.id, label: "Runs (" + jobs.length + ")" } : t)), tab, pick));
  };
  const pick = (id) => {
    tab = id;
    for (const k of Object.keys(panels)) panels[k].hidden = k !== id;
    // The deny card and the save bar wear the Settings tab and the Blocked
    // tools tab; one node cannot sit in two panels, so they move between
    // them, into the wrap that is tall enough for the bar to stick in.
    if (sc) {
      set(settingsWrap, sc.form, id === "settings" ? sc.deny() : null,
        id === "settings" ? sc.bar.el : null);
      set(blockedWrap, id === "blocked" ? sc.deny() : null,
        id === "blocked" ? sc.bar.el : null);
      set(panels.settings, settingsWrap);
      set(panels.blocked, blockedWrap);
    }
    paintTabs();
  };

  // The connection form is made once: a refresh must not undo what is being
  // typed. The actions and the plugins follow the runner.
  const fields = runnerFields(h, r, hosts);
  const connProblem = h("div", {});
  const connection = card(h, "Connection",
    h("form", { onsubmit: async (ev) => {
      ev.preventDefault();
      set(connProblem);
      const ref = fields.read();
      try {
        await api("PUT", path, ref);
        say("Saved runner " + ref.name + ".");
        if (ref.name !== name) location.hash = "#/runner/" + encodeURIComponent(ref.name);
        else reload();
      } catch (err) {
        set(connProblem, h("div", { class: "error-box" }, err.message));
      }
    } },
      h("p", { class: "muted" }, "How this Control Center reaches the runner. Agents address a runner by its target (" +
        (r.status ? r.status.target : "set when it was installed") + "), which stays the same."),
      h("div", { class: "form-stack" }, ...fields.labels),
      connProblem,
      h("div", { class: "actions" }, h("button", { class: "primary" }, "Save"))));
  const actionsSlot = h("div", {});
  const pluginsSlot = h("div", {});
  panels.overview.replaceChildren(connection, actionsSlot, pluginsSlot);
  panels.images.replaceChildren(h("div", {}));

  const loadSettings = () => {
    if (settingsAsked) return;
    if (!r.status) {
      const quiet = h("p", { class: "muted" }, "Settings can be changed while the runner answers.");
      set(panels.settings, quiet);
      set(panels.blocked, h("p", { class: "muted" }, "Settings can be changed while the runner answers."));
      return;
    }
    settingsAsked = true;
    api("GET", path + "/settings").then((v) => {
      sc = settingsCards(ui, r, v, reload);
      pick(tab);
    }, (err) => {
      const notice = err.data && err.data.needUpdate
        ? h("div", { class: "notice-box" }, r.name + " runs an older version that cannot change its settings from here yet. " +
          (hasUpdateButton(r) ? "Update it first (“Update runner” on the Overview tab)."
            : "Update it on the machine that runs it first."))
        : h("div", { class: "error-box" }, "Could not ask " + r.name + ": " + err.message);
      set(panels.settings, notice);
      set(panels.blocked, notice);
    });
  };

  const paintSide = () => {
    const st = r.status;
    set(statusEl,
      h("h3", { class: "card-title" }, "Status"),
      installingNotice(h, r),
      !st && h("p", { class: "muted" }, "not answering" +
        (r.lastContact ? " since " + relTime(r.lastContact, fmtTime, true) : "") + "."),
      !st && r.error && r.error !== DOWN && h("details", {}, h("summary", {}, "Details"),
        h("div", { class: "error-box" }, r.error)),
      st && h("dl", { class: "facts" },
        h("dt", {}, "State"), h("dd", {}, statePill(h, r)),
        h("dt", {}, "Jobs"), h("dd", {}, st.running + " running, " + st.queued + " waiting"),
        h("dt", {}, "Images"), h("dd", {}, (st.images || []).join(", ")),
        h("dt", {}, "Tool mirror"), h("dd", {}, mirrorText(st)),
        h("dt", {}, "Version"), h("dd", {}, h("span", { class: "mono" }, st.version || "—")),
        h("dt", {}, "Last contact"), h("dd", {}, st.lastContact ? relTime(st.lastContact, fmtTime, true) : "—")));
  };

  const runLink = (j) => h("a", { href: "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id) }, j.harness);
  const paintRuns = () => {
    set(runsEl, h("h3", { class: "card-title" }, "Recent runs"),
      jobs.length === 0 ? h("p", { class: "muted" }, "No runs on " + r.name + " yet.") : h("div", {},
        jobs.slice(0, 5).map((j) => h("div", { class: "run-line" },
          dot(h, runDot(j)),
          h("span", {}, runLink(j), h("small", {},
            j.state + (j.error ? ": " + j.error : "") + " · " + fmtWhen(j.started || j.created))))),
        h("p", {}, h("a", { href: "#/runs/" + encodeURIComponent(r.name) }, "All runs on this runner"))));
    set(panels.runs, h("div", { class: "card" },
      h("h3", { class: "card-title" }, "Runs on " + r.name),
      jobs.length === 0 ? h("p", { class: "muted" }, "No runs on " + r.name + " yet.") : h("div", { class: "table-wrap" }, h("table", {},
        h("thead", {}, h("tr", {}, h("th", {}, "Run"), h("th", {}, "State"), h("th", {}, "Started"))),
        h("tbody", {}, jobs.map((j) => h("tr", {},
          h("td", {}, runLink(j)),
          h("td", {}, pill(h, j.state, stateKind(j.state))),
          h("td", {}, fmtWhen(j.started || j.created)))))))));
  };

  const loadJobs = async () => {
    let data;
    try {
      data = await api("GET", "/api/jobs");
    } catch {
      return;
    }
    jobs = data.jobs.filter((j) => j.runner === name);
    paintRuns();
    paintTabs();
  };

  // The picker is the fleet in miniature: one card a runner, the one this
  // page is about lit, and the ones that do not answer saying so.
  // On a phone the cards above the detail push it a full screen down, so
  // the chip wears the chosen runner and opens the same list over itself.
  const pickPop = h("div", { class: "model-pop", role: "listbox", hidden: true });
  const pickValue = h("button", {
    type: "button", class: "chip-value",
    "aria-haspopup": "listbox", "aria-expanded": "false", "aria-label": "Which runner",
  });
  const pickChip = h("span", { class: "chip table-filter-wrap runner-pick-chip" },
    h("span", { class: "chip-label" }, "Runner:"), pickValue,
    h("span", { class: "chip-caret", "aria-hidden": "true" }, "▾"), pickPop);
  pickValue.addEventListener("click", () => {
    pickPop.hidden = !pickPop.hidden;
    pickValue.setAttribute("aria-expanded", pickPop.hidden ? "false" : "true");
  });
  const loadPick = async () => {
    let views;
    try {
      views = await api("GET", "/api/runners");
    } catch {
      return;
    }
    set(pickSlot, views.map((v) => h("button", {
      class: "rc" + (v.name === name ? " sel" : ""), type: "button",
      onclick: () => { location.hash = "#/runner/" + encodeURIComponent(v.name); },
    },
      h("span", { class: "n" }, dot(h, pickDot(v)), h("b", {}, v.name)),
      h("small", {}, pickSub(v)))));
    pickValue.textContent = name;
    pickPop.replaceChildren(...views.map((v) => h("button", {
      class: "pop-item" + (v.name === name ? " on" : ""), type: "button",
      role: "option", "aria-selected": v.name === name ? "true" : "false",
      onclick: () => { pickPop.hidden = true; location.hash = "#/runner/" + encodeURIComponent(v.name); },
    }, v.name)));
  };
  const pickDot = (v) => (!v.status && !v.installing ? "r" : v.installing ? "y" : v.status.killed ? "n" : "g");
  const pickSub = (v) => {
    const st = v.status;
    if (!st && !v.installing) {
      return "not answering" + (v.lastContact ? " since " + relTime(v.lastContact, fmtTime, true) : "");
    }
    if (v.installing) return "installing…";
    if (st.killed) return "stopped";
    return (v.ssh ? "Server over ssh" : "This Mac") + " · " +
      (st.running + st.queued > 0 ? st.running + " of " + st.maxConcurrent + " busy" : "idle");
  };

  const paint = () => {
    paintTabs();
    paintSide();
    paintRuns();
    set(actionsSlot, card(h, "This runner",
      h("div", { class: "row" }, ...runnerActions({ h, api, say, fail, updateTo, hasUpdateButton }, r, false, reload)),
      h("div", { class: "row" }, h("button", { onclick: async () => {
        if (!(await ask("Remove " + r.name + " from this list? The runner itself keeps running."))) return;
        try {
          await api("DELETE", path);
          say("Removed " + r.name + " from this Control Center's list; the runner itself keeps running.");
          location.hash = "#/runners";
        } catch (err) {
          fail(err);
        }
      } }, "Remove"))));
    set(pluginsSlot, card(h, "Plugins",
      (r.plugins || []).length === 0 ? h("p", { class: "muted" }, "No plugins installed.") : h("ul", { class: "explain" },
        r.plugins.map((p) => h("li", {}, p.name + " " + p.version + " (" + p.type + ", risk " + p.risk + ")",
          p.status && p.status.lastResult ? " — last run " + fmtWhen(p.status.lastRun) + ": " + p.status.lastResult : "")))));
    set(panels.images.firstChild, toolCacheCard({ h, fmtBytes, fmtDuration, plural }, r));
  };

  const reload = async () => {
    try {
      r = await api("GET", path);
    } catch (err) {
      if (err.status === 404) location.hash = "#/runners";
      return;
    }
    paint();
    loadJobs();
    loadPick();
    loadSettings();
  };

  panels.overview.replaceChildren(connection, actionsSlot, pluginsSlot);
  pick(tab);
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Runners"),
        h("p", { class: "muted" }, "A runner is a machine that starts the sandboxes. Each one has its own limits, images and blocked tools."))),
    // The picker chip and the tab row wear one wrapper: on a phone the
    // chip and the "+ Add runner" at the end of the tab row share a line,
    // and the wrapper is what lays that line out. On a desktop it wears
    // display: contents, so the children sit where they always did.
    h("div", { class: "runner-pickwrap" },
      pickChip,
      pickSlot,
      h("div", { class: "runner-tabs-row" }, tabBar,
        h("button", { type: "button", onclick: () => openAddDialog(ui, loadPick) }, "+ Add runner"))),
    h("div", { class: "agent-split" }, left, side));
  paint();
  loadJobs();
  loadPick();
  loadSettings();
  every(5000, reload);
}
