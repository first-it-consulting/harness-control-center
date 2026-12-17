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
import { dot, listTable, statRow } from "./components.js";
import { fmtTime, relTime } from "./format.js";
import { arrangeRunners, localParts } from "./local.js";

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
// once it has answered, and whether it is still being asked.
const stateOf = (statuses, ref) => ({ ref, st: (statuses.get(ref.name) || {}).status || null, v: statuses.get(ref.name) || null, pending: !statuses.has(ref.name) });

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

// runnerActions are the buttons a runner offers wherever it is shown;
// after is called once one of them changed something.
export function runnerActions(ui, r, pending, after) {
  const { h, api, say, fail, updateTo, hasUpdateButton } = ui;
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
  return [
    st && !st.killed && h("button", { class: "danger", onclick: act("kill", "Stopping every job on " + r.name + ".") }, "Stop all jobs"),
    st && st.killed && h("button", { onclick: act("resume", r.name + " accepts jobs again. Its schedules stay paused until you resume them.") }, "Accept jobs again"),
    r.installing && r.ssh && h("button", { class: "primary", onclick: () => installRunner(ui, r, update || (st && st.version), after) }, "Show progress"),
    !r.installing && r.ssh && !pending && !st && h("button", { class: "primary", onclick: () => installRunner(ui, r, undefined, after) }, "Install Runner"),
    hasUpdateButton(r) && h("button", { class: "primary", onclick: () => r.localUpdate ? updateLocal(ui, r, after) : installRunner(ui, r, update, after) }, "Update runner"),
  ].filter(Boolean);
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
//   setInstallable, deviceName }.
export async function runnersView(ui) {
  const { h, api, say, fail, show, set, every, updateTo, hasUpdateButton, setInstallable, deviceName } = ui;
  runnerFields.h = h;
  try {
    sshHosts = (await api("GET", "/api/ssh-hosts")).hosts;
  } catch {
    sshHosts = []; // only suggestions
  }
  const statuses = new Map(); // runner name → what /api/runners/<name> last said
  const known = new Map(); // runner name → the last contact it answered with
  const setupSlot = h("div", { hidden: true });
  const stats = h("div", {});
  const openAdd = () => {
    const fields = runnerFields(h, null, sshHosts);
    const form = h("form", { class: "form-stack", onsubmit: async (ev) => {
      ev.preventDefault();
      const ref = fields.read();
      try {
        await api("POST", "/api/runners", ref);
        say("Added runner " + ref.name + ".");
        dialog.close();
        runnersView(ui);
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
  };

  const menu = (s) => {
    const pop = h("div", { class: "row-pop", hidden: true });
    pop.append(h("button", {
      type: "button",
      onclick: (ev) => { ev.stopPropagation(); pop.hidden = true; location.hash = "#/runner/" + encodeURIComponent(s.ref.name); },
    }, "Open runner page"));
    for (const b of runnerActions(ui, s.v || s.ref, s.pending, load)) {
      pop.append(b);
    }
    const btn = h("button", {
      class: "row-menu", type: "button", "aria-haspopup": "true",
      "aria-label": "More for " + s.ref.name,
      onclick: (ev) => { ev.stopPropagation(); pop.hidden = !pop.hidden; },
    }, "⋯");
    return h("span", { class: "row-menu-wrap" }, btn, pop);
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
          return h("span", { class: "nowrap" }, h("b", {}, s.ref.name),
            p && h("span", { class: "runner-problem " + p[1] }, p[0]));
        },
      },
      { key: "kind", label: "Kind", sortable: true, render: (s) => s.ref.ssh ? "Server (ssh)" : "This Mac" },
      { key: "jobs", label: "Jobs", sortable: true, render: (s) => s.st ? s.st.running + " of " + s.st.maxConcurrent : "—" },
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
      // not answer still shows the last contact this page saw it answer
      // with; the dash is only for one that never answered in sight.
      { key: "contact", label: "Last contact", sortable: true, render: (s) => {
          const at = (s.st && s.st.lastContact) || known.get(s.ref.name);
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
        if (v.status && v.status.lastContact) known.set(ref.name, v.status.lastContact);
        const held = allRefs.find((r) => r.name === ref.name);
        if (held && JSON.stringify(held) !== key) return; // removed or changed meanwhile
        paint();
      })
      .catch(() => {}) // the next round tries again
  };

  const load = async () => {
    let runners;
    try {
      const installable = await api("GET", "/api/runner-version").catch(() => null);
      setInstallable(installable);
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