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

import { ask, askChoice } from "./ask.js";
import { card, dot, listTable, pageHead, pageMeta, pill, rowMenu, statRow, tabs, watchTabsFade } from "./components.js";
import { fmtTime, harnessLabel, listTime, listTimeTip, relTime } from "./format.js";
import { arrangeRunners, localParts, setupLocal } from "./local.js";
import { settingsCards } from "./settings.js";
import { plainState } from "./states.js";
import { socketPathProblem, sshAddressProblem } from "./textrules.js";
import { mirrorText, toolCacheCard } from "./toolcache.js";

const dialog = document.getElementById("dialog");

// imageList names each image the runner carries, with the harness its
// manifest reports beside it ("claude-code (Claude Code 2.1.353)"). An
// image with no recorded version - one built before manifests existed, or
// one whose manifest reports more than one harness - is listed as it is:
// no version is ever guessed, and the versions page is where an unknown
// one is explained and updated from.
function imageList(st) {
  return (st.images || []).map((img) => {
    const entries = st.harnesses && st.harnesses[img];
    const label = entries && entries.length === 1 && entries[0].version
      ? harnessLabel(entries[0].name, entries[0].version) : "";
    return label ? img + " (" + label + ")" : img;
  }).join(", ");
}


// runnerFields returns the inputs for a runner entry, filled from ref, and
// a function that reads them back. The page passes its h() and the ssh
// aliases it knows: the fields are built outside a view, so they cannot
// close over one, and the runner's own page loads the aliases itself.
// RUNNER_NAME_RE mirrors the runner-name rule the server accepts: lowercase
// letters, digits and inner hyphens, like a host label.
const RUNNER_NAME_RE = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

export function runnerFields(h, ref, hosts) {
  const name = h("input", { required: true, placeholder: "build-box", autocomplete: "off" });
  const nameErr = h("p", { class: "field-error", hidden: true });
  const kind = h("select", {}, h("option", { value: "ssh" }, "over ssh"), h("option", { value: "socket" }, "on this computer"));
  // Over ssh, a host from your ssh configuration, or any other you type.
  const other = ""; // no ssh alias is empty
  const host = h("select", {}, ...(hosts || []).map((v) => h("option", { value: v }, v)), h("option", { value: other }, "Other host…"));
  const where = h("input", { autocomplete: "off" });
  const whereErr = h("p", { class: "field-error", hidden: true });
  const sync = () => {
    const ssh = kind.value === "ssh";
    host.hidden = !ssh || (hosts || []).length === 0;
    where.hidden = ssh && !host.hidden && host.value !== other;
    where.placeholder = ssh ? "ssh host, e.g. user@10.0.0.5" : "/run/hcc/runner.sock";
  };
  // A hidden field must not hold the form hostage: the address only counts
  // while it is shown (a chosen ssh alias fills it in invisibly).
  const nameMsg = () => (name.value.trim() === "" ? "Enter a name."
    : RUNNER_NAME_RE.test(name.value) ? null : "Use lowercase letters, digits and hyphens (not at the ends).");
  const whereMsg = () => (where.hidden ? null : where.value.trim() === "" ? "Say where to reach it."
    : (kind.value === "ssh" ? sshAddressProblem : socketPathProblem)(where.value) || null);
  const show = (el, err, msg) => {
    if (msg) { err.hidden = false; err.textContent = msg; el.classList.add("invalid"); }
    else { err.hidden = true; el.classList.remove("invalid"); }
  };
  // A field speaks up once it was typed in, or when the form is sent: a
  // dialog that opens in red scolds for what nobody did yet.
  const touched = new Set();
  const checkAll = (all) => {
    if (all === true) { touched.add(name); touched.add(where); }
    show(name, nameErr, touched.has(name) ? nameMsg() : null);
    show(where, whereErr, touched.has(where) ? whereMsg() : null);
    return !nameMsg() && !whereMsg();
  };
  for (const el of [name, where]) el.addEventListener("input", () => { touched.add(el); checkAll(); });
  kind.addEventListener("change", () => {
    where.value = kind.value === "socket" ? "/run/hcc/runner.sock" : "";
    sync(); checkAll();
  });
  host.addEventListener("change", () => {
    sync(); checkAll();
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
    out[kind.value] = kind.value === "ssh" && !host.hidden && host.value !== other ? host.value : where.value.trim();
    // Kept as it was: the UI does not show it.
    if (kind.value === "ssh" && ref && ref.remoteSocket) out.remoteSocket = ref.remoteSocket;
    return out;
  };
  return {
    labels: [h("label", {}, "Name", name, nameErr), h("label", {}, "Reached", kind),
      h("label", {}, "Address", host, where, whereErr)],
    read,
    ok: () => checkAll(true),
    // clean: nothing on the form is marked. The button waits for that; what
    // is still empty is said when it is pressed.
    clean: () => nameErr.hidden && whereErr.hidden,
  };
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
  // An update leaves the old runner at work until its last step, so only one
  // that does not answer is described by the install alone.
  if (!s.st) return s.ref.installing ? ["installing…", "mute"] : ["not answering", "bad"];
  // A stopped runner wears the red, not the mute grey: it was stopped by
  // a decision, and the decision is still in force until someone undoes
  // it. The words name the decision ("stopped by Stop all"), so the pill
  // says what happened and not just that something did.
  if (s.st.killed) return ["stopped by Stop all", "bad"];
  // Queued says its own word now: "waiting" belongs to the sessions that
  // wait for a person, and a pill must not wear two meanings. Full says
  // only what is true: every slot taken. A queue behind free slots is a
  // queue, not a full runner, and the row must not claim otherwise.
  const full = Boolean(s.st.maxConcurrent) && s.st.running >= s.st.maxConcurrent;
  if (full && s.st.queued > 0) return ["full, " + s.st.queued + " queued", "warn"];
  if (full) return ["full", "warn"];
  if (s.st.queued > 0) return [s.st.queued + " queued", "warn"];
  return null;
}

const dotOf = (s) => {
  const p = problemOf(s);
  if (!s.v) return "n";
  if (!s.st) return s.ref.installing ? "n" : "r";
  if (s.st.killed) return "r";
  if (p) return "y";
  return "g";
};

// isProblem is what puts a row at the top: a runner that does not answer,
// and a runner with no slot left or jobs waiting. A stopped runner was
// stopped by a person and is not a problem.
const isProblem = (s) => {
  if (!s.v) return false;
  if (!s.st) return !s.ref.installing;
  return s.st.queued > 0 || (Boolean(s.st.maxConcurrent) && s.st.running >= s.st.maxConcurrent);
};

// sev is the order the mockup writes the table in: the runners that do
// not answer first, then the ones with no slot or jobs waiting, then the
// stopped, the installing and the quiet. The sort is stable, so the order
// arrangeRunners gives (this Mac first, the rest by name) holds inside a
// rank.
const sev = (s) => {
  if (!s.v) return 9; // still being asked: nowhere near the top
  if (!s.st) return s.ref.installing ? 3 : 0;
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
  // Installing and updating write to the machine: the remote listener
  // refuses them, so a paired device's menu wears neither.
  if (!ui.deviceName && r.installing && r.ssh) items.push({ label: "Show progress", icon: "external", primary: true, fn: () => installRunner(ui, r, update || (st && st.version), after) });
  if (!ui.deviceName && !r.installing && r.ssh && !pending && !st) items.push({ label: "Install Runner", icon: "plus", primary: true, fn: () => installRunner(ui, r, undefined, after) });
  if (!ui.deviceName && hasUpdateButton(r)) items.push({ label: "Update runner", icon: "up", primary: true, fn: () => r.localUpdate ? updateLocal(ui, r, after) : installRunner(ui, r, update, after) });
  // Stopping is only an offer while there is something to stop: an idle
  // runner's menu wears the other rows and not this one.
  if (st && !st.killed && st.running + st.queued > 0) items.push({ label: "Stop all jobs", icon: "stop", danger: true, fn: act("kill", "Stopping every job on " + r.name + ".") });
  return items;
}

// runnerActions are the buttons a runner offers where they are worn as
// buttons rather than as menu rows: the header wears the update as its own
// button and the dots wear the rest, and the tests pin what they answer to.
export function runnerActions(ui, r, pending, after) {
  const { h } = ui;
  return runnerActionItems(ui, r, pending, after).map((it) => h("button", {
    class: it.danger ? "danger" : it.primary ? "primary" : undefined,
    onclick: it.fn,
  }, it.label));
}

// jobCounts is what a restart would end on a runner: the jobs running and
// the jobs queued behind them, as the runner itself counts them. The waiting
// count rides along: the runner puts a session that waits for a person
// inside its running count, and the words here must tell the two apart.
function jobCounts(st) {
  return st && !st.killed
    ? { running: st.running || 0, queued: st.queued || 0, waiting: st.waiting || 0 }
    : { running: 0, queued: 0, waiting: 0 };
}

// jobCountsText is that count in words, the numbers apart: "2 running, 1
// queued", or "1 running and 1 session waiting for you". A session that
// waits waits on the person, not on the work, so it wears its own word and
// the pill and the question never call it running.
function jobCountsText(c) {
  const working = Math.max(0, c.running - c.waiting);
  const parts = [];
  if (working) parts.push(working + " running");
  if (c.queued) parts.push(c.queued + " queued");
  if (!c.waiting) return parts.length ? parts.join(", ") : "0 running";
  const wait = c.waiting + (c.waiting === 1 ? " session waiting for you" : " sessions waiting for you");
  return parts.length ? parts.join(", ") + " and " + wait : wait;
}

// jobsLine is the status card's Jobs row: only the counts that are not
// zero, joined with "+", so a card never wears a "0 running" beside a
// waiting session.
export function jobsLine(st) {
  const c = jobCounts(st);
  const working = Math.max(0, c.running - c.waiting);
  const parts = [];
  if (working) parts.push(working + " running");
  if (c.waiting) parts.push(c.waiting + " waiting for you");
  if (c.queued) parts.push(c.queued + " queued");
  return parts.join(" + ") || "0 running";
}

// waitingPill is the pill's own words: the total a restart would end, with
// the breakdown in parentheses - "3 jobs (2 running, 1 queued)". The pill
// owns its count, so a reader cannot take it for the runner's load beside
// it, and the total is the number the restart actually ends. A session that
// waits for a person wears its own word in the breakdown too.
export function waitingPill(c) {
  const total = c.running + c.queued;
  const working = Math.max(0, c.running - c.waiting);
  // When every job waits for a person, one phrase says it; a breakdown of a
  // single number would read clumsily.
  if (working === 0 && !c.queued && c.waiting) {
    return c.waiting + (c.waiting === 1 ? " session waits for you" : " sessions wait for you");
  }
  const parts = [];
  if (working) parts.push(working + " running");
  if (c.waiting) parts.push(c.waiting + " waiting");
  if (c.queued) parts.push(c.queued + " queued");
  if (!c.waiting && !c.queued) return total + (total === 1 ? " job" : " jobs") + " running";
  return total + (total === 1 ? " job" : " jobs") + (parts.length ? " (" + parts.join(", ") + ")" : "");
}

// updateWaitingQuestion is the sentence the update waits behind: what a
// restart would end, and the ways out of waiting. The list and the runner's
// own page wear the same words, and the words say both numbers - a pill that
// said "3 jobs running" hid the one that was queued. A session that waits
// for a person does not finish on its own until its idle timeout, so the
// question names the person's own action first: answer or end it on its
// page, or stop the jobs on purpose.
export function updateWaitingQuestion(c) {
  const one = (c.running + c.queued) === 1;
  const tail = c.waiting
    ? " Answer or end a waiting session on its page, or stop " + (one ? "it" : "them") + " and update."
    : " Wait until they finish, or stop them first.";
  return "This runner has " + jobCountsText(c) +
    ". Updating restarts it and would end " + (one ? "it" : "them") + "." + tail;
}

// updateWaitingStop is the confirmation before jobs are stopped on
// purpose: they end where they are, and the update takes the runner.
export function updateWaitingStop(name, up, waiting) {
  return "Stop " + waiting + (waiting === 1 ? " job" : " jobs") + " on " + name +
    " and update it to " + up + "? The jobs end where they are.";
}

// updateStopLabel is the danger button's word, matching the question's own
// pronoun: one job is "it", several are "them".
export function updateStopLabel(c) {
  return (c.running + c.queued) === 1 ? "Stop it and update" : "Stop them and update";
}

// needsSudoPassword says whether an install error is the host's sudo
// asking for a password: the install script's own words, or its exit
// code. The list has no field for a password, so such an attempt hands
// itself to the runner page's dialog, which does.
const needsSudoPassword = (msg) => /sudo needs your password|exit status 96/.test(String(msg || ""));

// updateLocal restarts the Mac's own runner with this Control Center's
// version. It asks first: a restart ends every job on the runner. With jobs
// on it the question is the pill's own - the same words, the same two ways
// out - so the local path and the ssh paths offer one rule in one shape;
// a cancel keeps the jobs and tries nothing.
async function updateLocal(ui, r, after) {
  const { h: _h, api, say, fail } = ui;
  const st = r.status;
  const c = jobCounts(st);
  const waiting = c.running + c.queued;
  if (waiting > 0) {
    const label = updateStopLabel(c);
    const pick = await askChoice(updateWaitingQuestion(c),
      [{ label, danger: true }, { label: "Cancel" }]);
    if (pick !== label) return;
    if (!(await ask(updateWaitingStop(r.name, r.localUpdate, waiting)))) return;
    try {
      await api("POST", "/api/runners/" + encodeURIComponent(r.name) + "/kill");
      say("Stopping every job on " + r.name + ".");
    } catch (err) {
      fail(err);
      return;
    }
  }
  if (!(await ask("Update the runner on this Mac to " + r.localUpdate + "? It restarts; its jobs history, schedules and settings stay."))) return;
  try {
    if (await setupLocal(api, true)) say("Updating the runner on this Mac…");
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

// followAttempt asks how an update is doing until it has ended, however long
// that takes: a new image is minutes of work, and giving up on it called an
// update failed that was going well. Only silence ends the wait - five minutes
// in which the Control Center itself did not answer. Returns null or the error.
export async function followAttempt(ask, { onStep, wait = 2000, silence = 150 } = {}) {
  let quiet = 0;
  for (;;) {
    await new Promise((res) => setTimeout(res, wait));
    let st;
    try {
      st = await ask();
      quiet = 0;
    } catch (err) {
      if (err && err.status === 404) {
        return new Error("the Control Center was started again and no longer knows how the update went; look at the version");
      }
      if (++quiet >= silence) return new Error("the Control Center has not answered for five minutes; the update may still be going on");
      continue;
    }
    if (!st) continue;
    if (st.error) return new Error(st.error);
    if (!st.running) return null;
    const log = st.log || [];
    if (onStep && log.length) onStep(log[log.length - 1]);
  }
}

// shortStep is the installer's line, short enough to stand beside a version.
export function shortStep(line) {
  const s = String(line || "").replace(/^[=\s]+/, "").trim();
  return s.length > 44 ? s.slice(0, 43).trimEnd() + "…" : s;
}

// upd is this tab's memory of the updates it follows: name → { phase:
// "updating" | "done" | "failed", reason }. The Control Center knows an update
// is running - the ref wears installing while one does - but the list does not
// carry how one ended. It outlives the page, so an update that is followed
// already is not followed twice when the person comes back to the list.
const upd = new Map();

// runnersView renders the Runners list. deps come in as ui:
// { h, api, say, fail, show, set, badge, every, updateTo, hasUpdateButton,
//   deviceName }.
export async function runnersView(ui) {
  const { h, api, say, fail, show, set, every, updateTo, hasUpdateButton, deviceName } = ui;
  runnerFields.h = h;
  // The ssh suggestions are only ever typed into the Add dialog, which a
  // paired device does not have; the listener refuses the read, so it does
  // not ask.
  if (!deviceName) {
    try {
      sshHosts = (await api("GET", "/api/ssh-hosts")).hosts;
    } catch {
      sshHosts = []; // only suggestions
    }
  }
  const statuses = new Map(); // runner name → what /api/runners/<name> last said
  const setupSlot = h("div", { hidden: true });
  const stats = h("div", {});
  const openAdd = () => openAddDialog(ui, () => runnersView(ui));

  // resumeButton is the visible way back for one stopped runner: the row
  // wears it beside the red pill, and the row menu wears the same act with
  // the same words. Its schedules stay paused until they are resumed on
  // purpose - Resume all is the one click that brings them back.
  const resumeButton = (name) => h("button", {
    class: "button row-resume", type: "button",
    title: "Accept jobs again on " + name + ". Its schedules stay paused until you resume them.",
    onclick: async (ev) => {
      ev.stopPropagation();
      try {
        await api("POST", "/api/runners/" + encodeURIComponent(name) + "/resume");
        say(name + " accepts jobs again. Its schedules stay paused until you resume them.");
        load();
      } catch (err) {
        fail(err);
      }
    },
  }, "Accept jobs again");

  // The menu at the end of a row, like the agents' one: Edit first, then
  // whatever the runner itself offers (stopping it, accepting jobs again,
  // installing or updating it), and Remove under the divider. Opening the
  // runner's page is the row itself, so the menu does not repeat it - and
  // every runner has an Edit, so every row wears the dots.
  const menu = (s) => {
    const r = s.v || s.ref;
    // Edit and Remove are writes the remote listener refuses, so a paired
    // device's menu wears only what a device may do: stop, accept again.
    const items = deviceName ? [] : [{
      label: "Edit", icon: "pencil",
      fn: () => { location.hash = "#/runner/" + encodeURIComponent(r.name) + "/settings"; },
    }];
    for (const it of runnerActionItems(ui, r, s.pending, load)) {
      // The update wears the pill in the version cell; the menu offers the
      // same path once more, under its own word. Stopping is a calm row
      // here: the divider belongs before Remove alone, as the list's menu
      // draws it.
      if (it.label === "Update runner") items.push({ ...it, fn: () => startUpdate(s) });
      else if (it.label === "Stop all jobs") items.push({ ...it, danger: false });
      else items.push(it);
    }
    if (deviceName && items.length === 0) return null;
    if (!deviceName) items.push({
      label: "Remove", icon: "trash", danger: true,
      fn: async () => {
        if (!(await ask("Remove " + r.name + " from this list? The runner itself keeps running."))) return;
        try {
          await api("DELETE", "/api/runners/" + encodeURIComponent(r.name));
          say("Removed " + r.name + " from this Control Center's list; the runner itself keeps running.");
          location.hash = "#/runners";
        } catch (err) {
          fail(err);
        }
      },
    });
    return rowMenu(h, r.name, items);
  };

  // updOf is the version a runner can be updated to: the ref from the list
  // carries no status, so the answer the runner gave is what knows.
  const updOf = (s) => {
    const v = s.v || s.ref;
    return updateTo(v) || v.localUpdate;
  };

  const phaseOf = (s) => {
    if (s.ref.installing) return "updating";
    const m = upd.get(s.ref.name);
    return m ? m.phase : null;
  };

  // Follows one attempt to its answer: the ssh install keeps its own state
  // (whether it runs, its log and the error it ends with), the Mac's own
  // runner its setup.
  const followUpdate = (name, local) => followAttempt(async () => {
    if (local) {
      const l = await api("GET", "/api/local");
      return l && l.setup ? l.setup : null;
    }
    return api("GET", "/api/runners/" + encodeURIComponent(name) + "/install");
  }, {
    onStep: (step) => {
      const m = upd.get(name);
      if (!m || m.phase !== "updating" || m.step === step) return;
      m.step = step;
      paint();
    },
  });

  // stillOld is the error of an update after which the runner answers with
  // another version than the one it was to get; null when it is right or when
  // the runner cannot be asked yet.
  const stillOld = async (name, up) => {
    let now = "";
    for (let i = 0; i < 5; i++) {
      try {
        const hit = await api("GET", "/api/runners/" + encodeURIComponent(name));
        now = (hit && hit.status && hit.status.version) || "";
      } catch { now = ""; }
      if (now === up) return null;
      await new Promise((res) => setTimeout(res, 2000)); // it has just been restarted
    }
    return now ? new Error("the update ended, but " + name + " still runs " + now) : null;
  };

  // runsAlready says whether the runner itself is being installed or updated
  // now. The update of one image is another thing: it brings no new runner.
  const runsAlready = async (name) => {
    const st = await api("GET", "/api/runners/" + encodeURIComponent(name) + "/install").catch(() => null);
    return Boolean(st && st.running && !st.image);
  };

  // adopt follows an update this tab did not start: one from before the page
  // was opened again, or from another window. Without it nobody hears how it
  // ended.
  const adopt = async (ref) => {
    const name = ref.name;
    upd.set(name, { phase: "updating", reason: "" });
    const to = installable && installable.version;
    const up = to && to !== "unknown" ? to : "";
    let err = await followUpdate(name, false);
    if (!err && up) err = await stillOld(name, up);
    ended(name, up, err);
  };

  // The pill's click: the same two endpoints the runner page's update takes,
  // with the guard in front - a runner with jobs running asks before it is
  // restarted - and the pill wearing what happens while it runs.
  const startUpdate = async (s, stopping) => {
    const name = s.ref.name;
    const r = s.v || s.ref;
    const st = s.st;
    const up = updOf(s);
    if (!up || phaseOf(s) === "updating") return;
    // The guard stands for the clicks that arrive with jobs running from
    // elsewhere (a retry after a failure); the waiting pill asks its own
    // question, and stopping the jobs on purpose answers it.
    if (!stopping && st && st.running + st.queued > 0) {
      // The same words as the pill's: a session that waits for a person is
      // not a queued job, and the guard must not call it one.
      const ok = await ask("Jobs are running or queued on " + name + " (" + jobCountsText(jobCounts(st))
        + "). Updating restarts the runner and would end them. Update anyway?");
      if (!ok) return;
    }
    const local = Boolean(r.localUpdate) || !r.ssh;
    upd.set(name, { phase: "updating", reason: "" });
    paint();
    let err = null;
    try {
      if (local) {
        if (!(await setupLocal(api, true))) { upd.delete(name); paint(); return; }
      }
      else await api("POST", pathForInstall(r), { target: st ? st.target : "server:" + name, confirmed: true });
    } catch (e) {
      // Refused because one is running already is not a failed update: it is
      // the update the person wants, so it is followed.
      err = !local && (await runsAlready(name)) ? null : e;
    }
    if (!err) err = await followUpdate(name, local);
    // It ended without an error; what the runner says it is now is the proof.
    if (!err && !local) err = await stillOld(name, up);
    if (err && needsSudoPassword(err.message)) {
      // The host's sudo wants a password this list cannot ask for. The
      // attempt hands itself to the runner page's dialog, which has the
      // field; a cancel leaves the pill idle, as if nothing ran.
      upd.delete(name);
      paint();
      installRunner(ui, r, up, load);
      return;
    }
    ended(name, up, err);
  };

  // ended says how an attempt went, on the pill and in a notice.
  const ended = (name, up, err) => {
    if (err) {
      upd.set(name, { phase: "failed", reason: err.message || String(err) });
      say("Update of " + name + " failed: " + (err.message || err));
    } else {
      upd.set(name, { phase: "done", reason: "" });
      say("Updated " + name + (up ? " to " + up : "") + ".");
    }
    paint();
    load();
  };

  // The counts are the runner's own state, so the pill wears the waiting
  // back to plain when the jobs end, and says both numbers while they run.
  // updateWaiting is the pill's click while jobs run: the explanation and
  // the two ways out. Stopping them first is the way through that keeps
  // the update and ends the jobs on purpose; Cancel keeps the jobs, and
  // the pill keeps waiting, as the runner's own state says. A cancel is
  // not a failed update: nothing was tried, so nothing failed.
  const updateWaiting = async (s) => {
    const name = s.ref.name;
    const up = updOf(s);
    const c = jobCounts(s.st);
    const waiting = c.running + c.queued;
    if (!up || !waiting) return;
    const label = updateStopLabel(c);
    const pick = await askChoice(updateWaitingQuestion(c),
      [{ label, danger: true }, { label: "Cancel" }]);
    if (pick !== label) return;
    if (!(await ask(updateWaitingStop(name, up, waiting)))) return;
    try {
      await api("POST", "/api/runners/" + encodeURIComponent(name) + "/kill");
      say("Stopping every job on " + name + ".");
    } catch (err) {
      fail(err);
      return;
    }
    await startUpdate(s, true);
  };

  // The update pill: the mockup's yellow tag, as a button. It wears what the
  // attempt is doing - nothing when none runs, "updating…" with a spinner
  // while one does, the red and the reason when one failed - and the row's
  // click leaves it alone, as it leaves every button in a row alone.
  const updatePill = (s, up) => {
    // Updating writes to the machine, so a paired device wears no pill:
    // the version cell stays a plain version.
    if (deviceName) return null;
    const phase = phaseOf(s);
    const name = s.ref.name;
    if (phase === "updating") {
      const step = (upd.get(name) || {}).step || (s.ref.installing && s.ref.installing.step) || "";
      return h("button", {
        class: "risk medium update-pill pill-hit", type: "button", disabled: true,
        title: "Updating " + name + ": " + (step || "starting") + ". An image that is built anew takes ten minutes or more.",
      }, h("span", { class: "spin", "aria-hidden": "true" }), " updating…" + (step ? " " + shortStep(step) : ""));
    }
    if (phase === "done") return null;
    if (phase === "failed") {
      const reason = (upd.get(name) || {}).reason || "the update did not answer";
      return h("button", {
        class: "risk update-pill pill-hit", type: "button",
        title: "Update failed: " + reason + ". Click to try again",
        onclick: () => startUpdate(s),
      }, " update failed");
    }
    // Nothing to update to wears no pill, waiting or not: the waiting
    // state is the update's own, and an update that cannot happen wears
    // nothing at all.
    if (!up) return null;
    // Jobs running: the update waits, and says so before the click. The
    // amber is the update's own, and the count is the runner's own state -
    // both numbers, so the pill never hides the queued behind the running.
    const c = jobCounts(s.st);
    const waiting = c.running + c.queued;
    if (waiting > 0) {
      return h("button", {
        class: "risk medium update-pill pill-hit", type: "button",
        title: jobCountsText(c) + " on " + name +
          ". Updating restarts the runner and would end them.",
        onclick: () => updateWaiting(s),
      }, " update waits: " + waitingPill(c));
    }
    return h("button", {
      class: "risk medium update-pill pill-hit", type: "button",
      title: "Update to " + up,
      onclick: () => startUpdate(s),
    }, " update");
  };

  const table = listTable(h, {
    search: "",
    searchPlaceholder: "Search runners…",
    sortSigns: true,
    filters: [
      {
        id: "status", label: "Status:", value: "all",
        options: [
          { id: "all", label: "all" },
          { id: "answering", label: "answering" },
          { id: "down", label: "not answering" },
          { id: "full", label: "full or queued" },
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
          // A stopped runner wears the way back beside the red pill: the
          // act is one press from the row that shows it, never a menu
          // row to discover first.
          return h("span", { class: "cell-dot-name" }, dot(h, dotOf(s)),
            h("span", { class: "nowrap" }, h("b", { class: "row-name" }, s.ref.name),
              p && h("span", { class: "runner-problem " + p[1] }, p[0])),
            s.st && s.st.killed && resumeButton(s.ref.name));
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
          // A finished update wears nothing from the moment it finishes; the
          // memory goes once the runner answers with the new version and
          // there is no update left to wear. A failure goes with it: there
          // is nothing left to try again.
          const m = upd.get(s.ref.name);
          if (m && m.phase !== "updating" && s.st && !updOf(s)) upd.delete(s.ref.name);
          const up = updOf(s);
          const v = s.st && s.st.version;
          // An empty cell wears the em dash in the cell's own font, as
          // every other empty cell does; the mono face is for a version.
          return h("span", { class: "nowrap" }, v ? h("span", { class: "mono" }, v) : "—", updatePill(s, up));
        },
      },
      // The last contact the runner itself reported, in the runners
      // table's word for the newest one ("just now"). A runner that does
      // not answer now still shows the last contact the Control Center
      // remembers it answering with; the dash is only for one it has
      // never heard from.
      { key: "contact", label: "Last contact", sortable: true, render: (s) => {
          const at = (s.st && s.st.lastContact) || s.lc;
          // The list's word for the moment, with the exact one in the
          // tooltip when the words are the relative ones.
          return at
            ? h("span", { class: "nowrap", title: listTimeTip(at) || undefined }, listTime(at))
            : "—";
        } },
      { key: "menu", label: "", render: menu },
    ],
    rows: [],
    onRow: (s) => { location.hash = "#/runner/" + encodeURIComponent(s.ref.name); },
    empty: "No runner matches this list.",
    none: "No runners yet.",
  });

  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Runners"),
        h("p", { class: "muted" }, "A runner is a machine that starts the sandboxes. Each one has its own limits, images and blocked tools.")),
      // Adding a runner is a computer act: a paired device wears no button
      // that the remote listener would refuse.
      h("div", { class: "actions" },
        deviceName ? null : h("button", { class: "primary", onclick: openAdd }, "+ Add runner"))),
    // A paired device reads the fleet and steers it; the box says once that
    // the changes happen on the computer.
    deviceName ? h("div", { class: "info-box" },
      h("span", {}, "Changes are made on the computer the Control Center runs on.")) : null,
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
    const queued = states.reduce((n, s) => n + (s.st ? s.st.queued : 0), 0);
    const updates = states.filter((s) => updOf(s)).length;
    set(stats, statRow(h, [
      { label: "Runners", value: String(allRefs.length), sub: answered + " answering" },
      { label: "Not answering", value: String(down), cls: down ? "bad" : undefined, sub: down ? "see the rows below" : "none" },
      // The subline counts what the figure counts - the runner's own jobs -
      // so it wears the slots and the queue, and never a session waiting
      // for a person: that is the Needs-you figure's business, not the
      // runner's slots.
      {
        label: "Jobs running", value: String(running),
        sub: "of " + slots + " slots" + (queued ? " · " + queued + " queued" : ""),
      },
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
      // The version an update would put on a runner is read only where an
      // update can be offered; a paired device has no update button.
      if (!deviceName) installable = await api("GET", "/api/runner-version").catch(() => null);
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
    if (!deviceName) {
      for (const ref of allRefs) {
        if (ref.installing && ref.ssh && (upd.get(ref.name) || {}).phase !== "updating") adopt(ref);
      }
    }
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
  const submit = h("button", { class: "primary" }, "Add runner");
  const form = h("form", { class: "form-stack", onsubmit: async (ev) => {
    ev.preventDefault();
    if (!fields.ok()) return; // a bad name or address never reaches the server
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
    h("div", { class: "actions" }, submit,
      h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  // Save is dead while a field is bad, and wakes the moment it is fixed.
  form.addEventListener("input", () => { submit.disabled = !fields.clean(); });
  set(dialog, form);
  dialog.showModal();
}

// --- one runner's page ---

// installable is the version an install or update would put on a server
// ({version} or {error}), as the runners page last asked.
let installable = null;

// updateTo is the version r's runner can be updated to, if it runs another.
// available is the version read for this page; the runners page keeps its
// own in installable, while the agent page passes the answer it just read.
export function updateTo(r, available = installable) {
  const v = available && available.version;
  return r.ssh && r.status && v && v !== "unknown" && r.status.version !== v ? v : "";
}

// hasUpdateButton says whether the page offers r an "Update runner" button.
// runnerActions draws it and settings.js points at it, so the two have to
// agree on when it exists: a sentence that names a button the page does not
// show sends its reader looking for something that is not there. It is a
// function and not a value because installable and the runner's own version
// both arrive after the page is built.
export function hasUpdateButton(r, available = installable) {
  return !r.installing && !!(updateTo(r, available) || r.localUpdate);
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
  else if (st.killed) { d = "r"; text = "stopped by Stop all"; kind = "bad"; }
  return h("span", { class: "pill " + kind }, dot(h, d), text);
}

// RUN_DOT is the dot a run wears in the recent-runs list and the Runs tab.
const RUN_DOT = {
  succeeded: "g", failed: "r", timed_out: "r", over_budget: "r",
  running: "y", queued: "y", waiting: "y", awaiting_approval: "y",
  provisioning: "y", scheduled: "y",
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
  const { h, api, say, fail, show, set, every, fmtTime, fmtWhen, ask, plural, fmtBytes, fmtDuration, deviceName } = ui;
  let hosts = [];
  // The ssh suggestions and the version an update would put are reads the
  // remote listener refuses; a paired device asks for neither.
  if (!deviceName) {
    try {
      hosts = (await api("GET", "/api/ssh-hosts")).hosts;
    } catch {
      hosts = []; // only suggestions
    }
    // The version an update would put on a runner: the header's update pill
    // and its button read it, as the list's menu does. A deep link must not
    // need a visit to the list first to know an update waits.
    installable = await api("GET", "/api/runner-version").catch(() => null);
  }
  const path = "/api/runners/" + encodeURIComponent(name);
  let r;
  try {
    r = await api("GET", path);
  } catch (err) {
    if (err && err.status === 401) return; // the page already says so
    const none = err && err.status === 404;
    show(h("div", { class: "empty" },
      h("h1", {}, none ? "No runner named " : "This runner cannot be read: ", h("code", {}, name)),
      h("p", { class: "muted" }, none ? "There is no runner with that name here." : String((err && err.message) || err)),
      h("a", { class: "button primary", href: "#/runners" }, "All runners")));
    return;
  }

  // The Settings tab is a write (its save bar PUTs the runner's config), so
  // a paired device wears the four tabs that only read; its runs and its
  // blocked tools stay, and the blue box on the page says where changes
  // happen.
  const TABS = [
    { id: "overview", label: "Overview" },
    ...(deviceName ? [] : [{ id: "settings", label: "Settings" }]),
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

  const head = h("div", { class: "agent-top runner-top" });
  const meta = h("div", { class: "agent-meta" });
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
    watchTabsFade((tabBar.childNodes || [])[0] || tabBar);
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
  const saveBtn = h("button", { class: "primary" }, "Save");
  const connection = card(h, "Connection",
    h("form", { onsubmit: async (ev) => {
      ev.preventDefault();
      if (!fields.ok()) return; // a bad name or address never reaches the server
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
    }, oninput: () => { saveBtn.disabled = !fields.clean(); } },
      h("p", { class: "muted" }, "How this Control Center reaches the runner. Agents address a runner by its target (" +
        (r.status ? r.status.target : "set when it was installed") + "), which stays the same."),
      h("div", { class: "form-stack" }, ...fields.labels),
      connProblem,
      h("div", { class: "actions" }, saveBtn)));
  const pluginsSlot = h("div", {});
  // How the Control Center reaches a runner is changed on the computer: the
  // listener refuses the write, so a paired device gets no form for it.
  panels.overview.replaceChildren(...(deviceName ? [] : [connection]), pluginsSlot);
  panels.images.replaceChildren(h("div", {}));

  const loadSettings = () => {
    if (settingsAsked) return;
    // A paired device has no Settings tab and the listener refuses the
    // read, so it never asks for it.
    if (deviceName) return;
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
        // Every count, labeled: "2 running + 1 queued" cannot be misread
        // as one number the way "2 running, 1 queued" can, and a session
        // that waits for a person wears its own word here as it wears it on
        // the pill, so the card and the pill never disagree.
        h("dt", {}, "Jobs"), h("dd", {}, jobsLine(st)),
        h("dt", {}, "Images"), h("dd", {}, imageList(st)),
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
            // The Runs page's words: the state as the table says it, the
            // error when there is one, and how long the run took.
            plainState(j.state, j.limit) + (j.error && j.error !== "stopped" ? ": " + j.error : "") + " · " +
            fmtDuration(j.started, j.finished))))),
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

  // The header wears the agent page's shape: the name, its state and the
  // update when one waits, with the ways to act at the right. The meta
  // line under it says where the runner lives and how it was last heard.
  const doUpdate = () => (r.localUpdate
    ? updateLocal(ui, r, reload)
    : installRunner(ui, r, updateTo(r), reload));
  // The waiting state as on the list: jobs running, the update wears both
  // counts and the click asks the same question, so a restart is never a
  // surprise on either page.
  const counts = () => jobCounts(r.status);
  const updateWaiting = async () => {
    const c = counts();
    const waiting = c.running + c.queued;
    const up = hasUpdateButton(r) ? (updateTo(r) || r.localUpdate) : "";
    if (!waiting || !up) return;
    // The Mac's own runner wears the same question inside updateLocal, so
    // the local path hands itself to it whole: asking here first and then
    // letting updateLocal ask again would ask the person twice.
    if (r.localUpdate) { await doUpdate(); return; }
    const label = updateStopLabel(c);
    const pick = await askChoice(updateWaitingQuestion(c),
      [{ label, danger: true }, { label: "Cancel" }]);
    if (pick !== label) return;
    if (!(await ask(updateWaitingStop(r.name, up, waiting)))) return;
    try {
      await api("POST", path + "/kill");
      say("Stopping every job on " + r.name + ".");
    } catch (err) {
      fail(err);
      return;
    }
    doUpdate();
  };
  const paintHead = () => {
    const st = r.status;
    const update = hasUpdateButton(r) ? (updateTo(r) || r.localUpdate) : "";
    const c = counts();
    const waiting = c.running + c.queued;
    // The dots come first and the update after, as the agent page wears
    // its dots beside the run: the bordered trigger, the same menu.
    pageHead(h, head, r.name,
      [statePill(h, r),
        update && waiting > 0
          ? h("button", {
            class: "pill warn pill-hit", type: "button",
            title: jobCountsText(c) + " on " + r.name +
              ". Updating restarts the runner and would end them.",
            onclick: updateWaiting,
          }, dot(h, "y"), " update waits: " + waitingPill(c))
          : update && h("button", {
            class: "pill warn pill-hit", type: "button",
            title: "Update " + r.name + " to " + update,
            onclick: doUpdate,
          }, dot(h, "y"), " update " + update)],
      [rowMenu(h, r.name, menuItems(st), { bordered: true }),
        // While jobs run the update is not the easy yes: the header's blue
        // primary stays the calm button, and the update wears the secondary
        // face with its reason in the tooltip, as the pill's click asks.
        // Once nothing runs, it is the primary again.
        update && h("button", {
          class: waiting > 0 ? undefined : "primary", type: "button",
          title: waiting > 0
            ? jobCountsText(c) + " on " + r.name +
              ". Updating restarts the runner and would end them; the button asks first."
            : "Update " + r.name + " to " + update,
          onclick: waiting > 0 ? updateWaiting : doUpdate,
        }, "Update runner")]);
    const parts = [
      r.ssh ? "Server over ssh" : "This Mac (local)",
      st ? st.target : "target: set when it was installed",
      // Plain, not the mono face: the meta is prose, and a mono span's
      // own line box sits a tenth of a pixel tall, which moved the tabs
      // under it by a pixel on a phone.
      st && st.version ? String(st.version) : null,
      st && st.lastContact
        ? "last contact " + relTime(st.lastContact, fmtTime, true)
        : !st && r.lastContact ? "silent since " + relTime(r.lastContact, fmtTime, true) : null,
    ];
    pageMeta(h, meta, parts);
  };

  // The row's dots: the calm action while jobs run, the way back for a
  // stopped runner, and the destructive one under the divider, as the
  // lists wear them.
  const menuItems = (st) => {
    const items = [];
    // An ssh host without a runner, or with an install under way: the same
    // rows as on the list, so this page is no dead end for it.
    items.push(...runnerActionItems({ ...ui, updateTo, hasUpdateButton }, r, false, reload).filter((it) => it.label === "Install Runner" || it.label === "Show progress"));
    if (st && !st.killed && st.running + st.queued > 0) {
      items.push({
        label: "Stop all jobs", icon: "stop",
        fn: async () => {
          try {
            await api("POST", path + "/kill");
            say("Stopping every job on " + r.name + ".");
            reload();
          } catch (err) {
            fail(err);
          }
        },
      });
    }
    if (st && st.killed) {
      items.push({
        label: "Accept jobs again", icon: "play",
        fn: async () => {
          try {
            await api("POST", path + "/resume");
            say(r.name + " accepts jobs again. Its schedules stay paused until you resume them.");
            reload();
          } catch (err) {
            fail(err);
          }
        },
      });
    }
    items.push({
      label: "Remove", icon: "trash", danger: true,
      fn: async () => {
        if (!(await ask("Remove " + r.name + " from this list? The runner itself keeps running."))) return;
        try {
          await api("DELETE", path);
          say("Removed " + r.name + " from this Control Center's list; the runner itself keeps running.");
          location.hash = "#/runners";
        } catch (err) {
          fail(err);
        }
      },
    });
    return items;
  };

  const paint = () => {
    paintTabs();
    paintHead();
    paintSide();
    paintRuns();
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
    loadSettings();
  };

  pick(tab);
  // One root div, as the agent page wears: #view zeroes the margins of its
  // own children, so a header placed straight into it loses the rhythm
  // the header block draws (title, meta, tabs). Inside a root the two
  // pages' blocks lay out alike, to the pixel.
  const root = h("div", {});
  show(root);
  root.replaceChildren(
    head,
    meta,
    h("div", { class: "runner-tabs-row" }, tabBar),
    h("div", { class: "agent-split" }, left, side));
  paint();
  loadJobs();
  loadSettings();
  every(5000, reload);
}
