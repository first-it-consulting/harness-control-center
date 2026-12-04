// Harness Control Center UI.

import { dashboardView } from "./dashboard.js";
import { agentsView } from "./agents.js";
import { homeView, confirmBody } from "./home.js";
import { arrangeRunners, localPanel, localParts } from "./local.js";
import { credentialsView } from "./credentials.js";
import { settingsPanel } from "./settings.js";
import { devicesView } from "./devices.js";
import { modelsView } from "./models.js";
import { networkView } from "./network.js";
import { sessionView } from "./session.js";
import { harnessEditor } from "./harness-form.js";
import { mountShell, tip } from "./shell.js";
import { signinPage, choosePassword, signinState } from "./signin.js";
import { agentView, agentHash, deadLink } from "./agent.js";
import { TERMINAL, hashParts, problemItems, why } from "./states.js";
import { resolveRoute } from "./router.js";
//
// Everything shown here may come from an agent (job errors, console
// output, file names), so the DOM is only ever built with textContent and
// attributes, never by parsing HTML. A test enforces that.

// The shell (sidebar, main area, kill switch) is built first: the pages
// render into what it hands back, and the approvals banner and the notice
// live above them. The app's root holds the shell - and, between signing
// out and signing back in, the bare sign-in page.
const appRoot = document.getElementById("shell");
const shell = mountShell({ h, api, fmtTime, onKill: () => killEverything(),
  onLogout: () => logout(),
  homeTitle: () => (deviceName !== null ? "Agents" : "New agent") },
appRoot);

const view = shell.view;
const dialog = document.getElementById("dialog");
const notice = document.getElementById("notice");
const approvalsBox = document.getElementById("approvals");

const TEMPLATE = `# A new harness. Everything not written here is denied:
# no network, no credentials, no subagents, 30 minutes, $1.
apiVersion: hcc/v1alpha1
kind: Harness
metadata:
  name: NAME
spec:
  runtime: claude-code
  prompt: Write a haiku about sandboxes to haiku.txt.
  sandbox:
    image: claude-code
`;



// --- API ---

// The session comes in the URL fragment of the login redirect (never sent
// to a server). A link session and a plain sign-in live in
// sessionStorage, which only this origin (this port) can read and which
// dies with the tab; "stay signed in for 30 days" lives in localStorage
// and survives a restart. It is sent in a header; there is no cookie.
const SESSION_KEY = "hcc-session"; // sessionStorage: 12 h, and the link
const STAY_KEY = "hcc-stay-session"; // localStorage: 30 days, sliding
// A paired device keeps its token in localStorage (pair.js put it there)
// and sends it in the same header. Same header, different store: the
// server tells the two apart by which book holds the value.
const DEVICE_KEY = "hcc-device-token";
let session = "";
let sessionBook = sessionStorage; // which book the current session lives in
let deviceMode = false;
let deviceName = null;

// storeSession remembers a fresh session in the book it belongs to and
// forgets it from the other one.
function storeSession(id, stay) {
  session = id;
  sessionBook = stay ? localStorage : sessionStorage;
  try {
    if (stay) {
      localStorage.setItem(STAY_KEY, id);
      sessionStorage.removeItem(SESSION_KEY);
    } else {
      sessionStorage.setItem(SESSION_KEY, id);
      localStorage.removeItem(STAY_KEY);
    }
  } catch {
    // Private mode: the session lasts as long as this page.
    sessionBook = { getItem: () => id, setItem: () => {}, removeItem: () => {} };
  }
}

// forgetSession ends this browser's session in both books.
function forgetSession() {
  session = "";
  try {
    sessionStorage.removeItem(SESSION_KEY);
    localStorage.removeItem(STAY_KEY);
  } catch {
    // Private mode: nothing was kept anyway.
  }
}

function loadSession() {
  // (The link's session arrives in the URL fragment; the page that
  // reads it calls storeLinkSession itself, before starting.)
  try {
    session = sessionStorage.getItem(SESSION_KEY) || "";
    if (session) {
      sessionBook = sessionStorage;
      return;
    }
    session = localStorage.getItem(STAY_KEY) || "";
    if (session) {
      sessionBook = localStorage;
      return;
    }
    session = localStorage.getItem(DEVICE_KEY) || "";
    deviceMode = session !== "";
    if (deviceMode) sessionBook = localStorage;
  } catch {
    session = "";
  }
}

// storeLinkSession keeps a link session in the tab's book under its own
// key: the staying book is a deliberate choice, and re-opening the link
// must not silently renew a 30-day session.
function storeLinkSession(id) {
  session = id;
  sessionBook = sessionStorage;
  try {
    sessionStorage.setItem(SESSION_KEY, id);
  } catch {
    sessionBook = { getItem: () => id, setItem: () => {}, removeItem: () => {} };
  }
}

async function api(method, path, body) {
  const opts = { method, headers: { "X-HCC-Session": session }, credentials: "omit" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetch(path, opts);
  let data = null;
  try {
    data = await resp.json();
  } catch {
    data = null;
  }
  if (!resp.ok) {
    const err = new Error((data && data.error) || resp.statusText);
    err.status = resp.status;
    err.data = data;
    throw err;
  }
  return data;
}

// --- DOM helpers (no HTML parsing anywhere) ---

function h(tag, attrs, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "onclick" || k === "onsubmit" || k === "oninput" || k === "onchange") {
      el.addEventListener(k.slice(2), v);
    } else if (k === "class") {
      el.className = v;
    } else if (v === true) {
      el.setAttribute(k, "");
    } else {
      el.setAttribute(k, String(v));
    }
  }
  // Form fields need a name or id (autofill, tools); give one if missing.
  if ((tag === "input" || tag === "select" || tag === "textarea") && !el.name && !el.id) el.name = "f" + ++fieldSeq;
  append(el, children);
  return el;
}
let fieldSeq = 0;

function append(el, children) {
  for (const c of children.flat()) {
    if (c === undefined || c === null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
}

// set replaces el's children; false, null and undefined are skipped (for
// optional parts written as "cond && node").
function set(el, ...children) {
  el.replaceChildren();
  append(el, children);
}

let pageLeave = [];

function show(...children) {
  // Whatever the page being replaced was waiting for, it stops waiting.
  for (const off of pageLeave) off();
  pageLeave = [];
  set(bare ? bareView : view, ...children);
}

// onPageLeave takes the work that has to stop when this page is replaced -
// a subscription to the shared poll, or a timer of its own. Register it
// before the first await: show() has run by then, so a hook added after an
// await would be handed to the page that replaces this one instead.
function onPageLeave(fn) {
  if (fn) pageLeave.push(fn);
}

// A badge is a coloured word, which is the least self-explanatory thing on
// the page, so every one of them carries a sentence about what it means.
// The colour class says how urgent a badge looks, not what it means: the
// same class paints a finished run and a ready runner. So the meaning is
// either the word shown, or said by the caller - never guessed from colour.
function badge(text, kind, key) {
  const el = h("span", { class: "badge " + (kind || text) }, text.replace("_", " "));
  return tip(el, why(key !== undefined ? key : (kind ? "" : text)));
}

function say(message, isError) {
  notice.textContent = message;
  notice.className = isError ? "error" : "";
  notice.hidden = !message;
  if (message && !isError) {
    setTimeout(() => {
      if (notice.textContent === message) notice.hidden = true;
    }, 5000);
  }
}

let signedOut = false;

function fail(err) {
  if (err && err.status === 401) {
    // The session is gone: every later poll would answer the same, so stop
    // asking (all three of them) and point at the one thing that helps.
    signedOut = true;
    if (refresh) {
      clearInterval(refresh);
      refresh = null;
    }
    forgetSession();
    if (deviceMode) {
      // The phone keeps its own page: it has no password to sign in with.
      if (!bare) setBare(true);
      show(h("div", { class: "empty" },
        h("h1", {}, "This device is not paired any more"),
        h("p", {}, "Someone removed it from the paired list, or its thirty days have passed."),
        h("a", { class: "button primary", href: "/pair" }, "Open the pairing page")));
      return;
    }
    // Back to the sign-in page: the password is the door now; the link
    // stays the escape hatch.
    showSignin();
    return;
  }
  say(err && err.message ? err.message : String(err), true);
}

// The sign-in page and the "open the link" page are BARE: no sidebar,
// no top bar, no Stop all, no Log out - signed out, none of that works,
// and every call behind the card would answer 401. The shell's parts
// wait in the fragment; bareView is the centered card's own home.
let bare = false;
let bareView = null;

function setBare(on) {
  bare = on;
  shell.setBare(on);
  if (on) {
    // The class is on the page itself: the app's root still lays its
    // children out as a grid (sidebar track + page track), and a bare
    // page must span both tracks instead of sitting squished in the
    // sidebar's column.
    bareView = h("main", { class: "signin", tabindex: "-1" });
    // The app's root holds the bare page while the shell's parts wait:
    // one root, no body surgery.
    appRoot.append(bareView);
    return;
  }
  // The card's page is gone; the real page gets the focus back.
  if (bareView) {
    if (bareView.remove) bareView.remove();
    else if (bareView.parentNode) bareView.parentNode.removeChild(bareView);
  }
  bareView = null;
  view.focus();
}

// showSignin puts the bare sign-in page up: the gate in route() renders
// the card (or the "open the link" page) into bareView, and the shell's
// parts wait in their fragment until a session comes back.
function showSignin() {
  // The hash may still name a page ("#/agents" behind the card): the
  // gate in route() answers the bare card instead of that page.
  if (bare) { route(); return; }
  setBare(true);
  route();
}

// afterSignin takes a fresh session (from the sign-in card) and starts
// the app with it.
function afterSignin(id, stay) {
  storeSession(id, stay);
  signedOut = false;
  startApp();
}

// logout ends this browser's session on the server and in storage, and
// puts the sign-in page back - no reload: the page is built from the
// same modules that are already loaded.
async function logout() {
  try {
    await api("POST", "/api/signout");
  } catch {
    // Even when the server does not hear, this browser lets go.
  }
  forgetSession();
  signedOut = false;
  showSignin();
}

// signinSettingsView is Settings > Sign-in: change the password (the
// current one asked for, unless this session came through the link),
// and sign every browser out - the paired devices stay.
async function signinSettingsView() {
  const body = h("div", { class: "muted" }, "Asking the Control Center…");
  show(h("div", {}, h("h1", {}, "Sign-in"), body));
  let st, me;
  try {
    [st, me] = await Promise.all([
      signinState(api),
      api("GET", "/api/session"),
    ]);
  } catch (err) {
    fail(err);
    return;
  }
  const mode = !st.passwordSet ? "choose" : me.viaLink ? "link-change" : "change";
  set(body,
    h("p", { class: "muted" }, st.passwordSet
      ? "The password that signs you in, and a way to end every browser session at once."
      : "No password is set yet: choose one, and this is how you sign in from now on."),
    choosePassword({ h, api, mode, onDone: () => {} }),
    h("h2", {}, "Sign out everywhere"),
    h("p", { class: "muted" }, "Ends every browser session on this Control Center - your paired devices stay."),
    h("div", { class: "actions" }, h("button", {
      class: "button", type: "button",
      onclick: async () => {
        if (!confirm("Sign every browser out of the Control Center? Your paired devices stay.")) return;
        try {
          await api("POST", "/api/signout-all");
        } catch (err) {
          fail(err);
          return;
        }
        // This browser was one of them: the sign-in page follows.
        forgetSession();
        signedOut = false;
        showSignin();
      },
    }, "Sign out everywhere")));
}

function fmtTime(s) {
  if (!s) return "–";
  const d = new Date(s);
  return isNaN(d) ? "–" : d.toLocaleString();
}

function fmtDuration(from, to) {
  if (!from) return "–";
  const ms = (to ? new Date(to) : new Date()) - new Date(from);
  if (!(ms >= 0)) return "–";
  const s = Math.round(ms / 1000);
  if (s < 60) return s + " s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + " min " + (s % 60) + " s";
  return Math.floor(m / 60) + " h " + (m % 60) + " min";
}

function fmtUsage(u) {
  if (!u) return "–";
  let out = (u.inputTokens + u.outputTokens).toLocaleString() + " tokens";
  if (u.costKnown) out += " ($" + u.costUSD.toFixed(4) + ")";
  return out;
}

function plural(n, word) {
  return n.toLocaleString() + " " + word + (n === 1 ? "" : "s");
}

function fmtBytes(n) {
  if (n < 1024) return n + " B";
  if (n < 1024 * 1024) return (n / 1024).toFixed(1) + " KiB";
  return (n / 1024 / 1024).toFixed(1) + " MiB";
}

// --- routing ---

let refresh = null; // the current view's timer

function route() {
  if (refresh) {
    clearInterval(refresh);
    refresh = null;
  }
  // Signed out (bare): no notice bar, no sidebar to light, and every
  // address is the sign-in page - the card's own state (password set
  // or not) decides which page it is.
  if (bare) {
    signinState(api).then((st) => {
      if (!bare) return; // signed in while the answer was in flight
      show(signinPage({ h, api, state: st, onReady: afterSignin }));
      bareView.focus();
    });
    return;
  }
  say("");
  const parts = hashParts(location.hash);
  shell.setActiveNav(parts[0]);
  shell.setOpen(false);
  resolveRoute(location.hash, {
    redirect: (hash) => location.replace(hash),
    home: () => homePage(),
    agents: () => agentsPage(),
    runs: (f) => jobsView(f),
    usage: () => dashboardView({ h, api, set, show, every, fail, say, badge, fmtTime, fmtDuration, localPanel }),
    agent: (r, j, s) => agentPage(r, j, s),
    job: (r, j) => redirectToAgent(r, j),
    harnesses: () => harnessesView(),
    harness: (n) => harnessView(n),
    runners: () => runnersView(),
    runner: (n) => runnerView(n),
    credentials: (n) => credentialsView({ h, api, set, show, fail, say, badge }, n),
    models: () => modelsView({ h, api, set, show, fail, say, badge }),
    network: () => networkView({ h, api, set, show, fail, say, badge }),
    schedules: () => schedulesView(),
    sessions: (r, j) => redirectToAgent(r, j),
    devices: () => devicesView({ h, api, set, show, fail, say, deviceName }),
    settings: () => settingsView(),
    signinSettings: () => signinSettingsView(),
    notFound: notFoundView,
  });
  (bare ? bareView : view).focus();
}

function every(ms, fn) {
  refresh = setInterval(() => {
    if (!document.hidden) fn();
  }, ms);
}

// --- jobs ---

function notFoundView() {
  show(h("div", { class: "empty" }, h("h1", {}, "Page not found"),
    h("p", { class: "muted" }, "There is no page at this address."), h("a", { class: "button primary", href: "#/agents" }, "All agents")));
}

// JOB_FILTERS are the runs table's views (#/runs/<filter>).
const JOB_FILTERS = [
  ["", "All jobs", () => true],
  ["failed", "Failed", (j) => j.state === "failed"],
  ["stopped", "Stopped (time, budget, cancelled)", (j) => ["timed_out", "over_budget", "cancelled"].includes(j.state)],
  ["active", "Running or waiting", (j) => !TERMINAL.has(j.state)],
  ["succeeded", "Succeeded", (j) => j.state === "succeeded"],
];

// homeConfirm puts the gate in the shared dialog. The content is built in
// home.js, where it can be tested: risk and reasons first, the facts a
// person needs next, and the engine's remaining lines folded away.
function homeConfirm(c, extra) {
  set(dialog, confirmBody({ h, badge }, {
    check: c,
    facts: extra.facts,
    onStart: extra.onStart,
    onEdit: extra.onEdit,
    onBack: () => dialog.close(),
  }));
  dialog.showModal();
}

// homePage is the front page: one question, one box. A phone does not
// get the question: creating and editing agents is a computer act.
async function homePage() {
  if (deviceName) {
    show(h("div", { class: "empty" },
      h("h1", {}, "Agents"),
      h("p", {}, "Creating and editing agents is done on your computer. From here you watch and steer them."),
      h("a", { class: "button primary", href: "#/agents" }, "All agents")));
    return;
  }
  const root = h("div", {});
  show(root);
  const page = homeView({
    h, api, say, fail, plural, badge,
    openConfirm: homeConfirm,
    go: (hash) => { location.hash = hash; },
    agentsNow: shell.agentsNow,
  }, { root });
  // The two cards live on the same beat as the sidebar, so they do not go
  // stale while someone is reading them or deciding what to type.
  onPageLeave(shell.subscribeAgents((d) => page.set(d)));
  try {
    await page.load();
  } catch (err) {
    fail(err);
  }
}

// agentsPage is the list of every agent. It refreshes on the same beat as
// the sidebar and stops when you navigate away.
async function agentsPage() {
  const root = h("div", {});
  show(root);
  const page = agentsView({ h, api, fmtTime }, { root });
  // One fetch serves the sidebar and this page: the shell polls and hands
  // the same answer here. Two 5s polls of the same document would only
  // double the fan-out to every runner over ssh.
  onPageLeave(shell.subscribeAgents((d) => page.set((d && d.agents) || [], (d && d.errors) || {})));
  const now = shell.agentsNow();
  if (now) {
    page.set((now.agents) || [], (now.errors) || {});
    return;
  }
  try {
    await shell.refreshAgents();
  } catch (err) {
    fail(err);
  }
}

async function jobsView(filter) {
  const chosen = JOB_FILTERS.find(([id]) => id === filter) || JOB_FILTERS[0];
  const show_ = h("select", { name: "jobs-filter", "aria-label": "Show", onchange: (e) => { location.hash = "#/runs" + (e.target.value ? "/" + e.target.value : ""); } },
    JOB_FILTERS.map(([id, label]) => h("option", { value: id, selected: id === chosen[0] }, label)));
  const body = h("tbody");
  const errors = h("div");
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Runs"), h("p", { class: "muted" }, "Every run on every runner, newest first.")),
      h("div", { class: "actions" }, h("label", { class: "inline" }, "Show ", show_), h("a", { class: "button primary", href: "#/harnesses" }, "Start a harness"))),
    errors,
    h("div", { class: "table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, ["State", "Harness", "Runner", "Started", "Duration", "Usage", "Results", "Detail"].map((t) => h("th", {}, t)))),
      body)));
  const load = async () => {
    try {
      const data = await api("GET", "/api/jobs");
      set(errors, ...Object.entries(data.errors).map(([r, e]) =>
        h("div", { class: "error-box" }, "Runner " + r + " is unreachable: " + e)));
      const jobs = data.jobs.filter(chosen[2]);
      if (jobs.length === 0) {
        set(body, h("tr", {}, h("td", { colspan: 8, class: "muted" }, data.jobs.length === 0 ? "No jobs yet." : "No jobs to show here.")));
        return;
      }
      set(body, ...jobs.map((j) => {
        const href = "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id);
        return h("tr", { class: "link", onclick: () => { location.hash = href; } },
          h("td", {}, badge(j.state)),
          h("td", {}, h("a", { href }, j.harness), j.parent && h("div", { class: "muted" }, "helper of " + j.parent)),
          h("td", {}, j.runner),
          h("td", {}, fmtTime(j.started || j.created)),
          h("td", {}, fmtDuration(j.started, j.finished)),
          h("td", { title: j.usage ? undefined : "No usage recorded: the job used no model, or the runner no longer has its details" }, fmtUsage(j.usage)),
          h("td", { title: j.results && j.results.files > 0 ? undefined : "No files handed back" }, j.results && j.results.files > 0 ? plural(j.results.files, "file") : "–"),
          h("td", { class: "detail" }, j.error || ""));
      }));
    } catch (err) {
      fail(err);
    }
  };
  await load();
  every(3000, load);
}


// agentPage is one agent's page: its newest run, or one run you linked to.
async function agentPage(harness, runner, id) {
  if (!harness) {
    location.replace("#/agents");
    return;
  }
  const root = h("div", {});
  show(root);
  const page = agentView({ h, api, fail, say, badge, fmtTime, fmtBytes, plural, sessionView, remote: deviceName !== null },
    { harness, runner: runner || "", id: id || "", root });
  const tick = async () => {
    await page.load();
    // A run that is over has nothing left to watch: stop asking every runner
    // twice a second about a job that finished last month.
    if (page.settled() && refresh) {
      clearInterval(refresh);
      refresh = null;
    }
  };
  // Claim the poll's handle before the first load finishes: navigating away
  // during a slow first load must not leave this page's poller running behind
  // the next one.
  every(2000, tick);
  await tick();
}

// redirectToAgent: a run has one home now, which is its agent's page. The
// old addresses stay working, and a bookmark keeps its run.
async function redirectToAgent(runner, id) {
  if (!runner || !id) {
    location.replace("#/runs");
    return;
  }
  try {
    const j = await api("GET", "/api/runners/" + encodeURIComponent(runner) + "/jobs/" + encodeURIComponent(id));
    location.replace(agentHash(j));
  } catch (err) {
    // An empty main area is not an explanation: say which run nobody can
    // answer about, and give a way back.
    show(deadLink({ h }, { runner, id, root: h("div", {}) }));
    fail(err);
  }
}

// download fetches a single-use ticket (a link cannot carry the session
// header) and lets the browser download from it.
async function download(jobPath) {
  try {
    const r = await api("POST", jobPath + "/download");
    location.assign(r.url);
  } catch (err) {
    fail(err);
  }
}


// --- harnesses ---

async function harnessesView() {
  const list = h("div", { class: "grid" });
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Harnesses"),
        h("p", { class: "muted" }, "A harness is a task plus exactly what the agent may do. Saved on this computer.")),
      h("div", { class: "actions" }, h("a", { class: "button primary", href: "#/new" }, "New harness"))),
    list);
  try {
    const entries = await api("GET", "/api/harnesses");
    if (entries.length === 0) {
      list.replaceWith(h("div", { class: "empty" }, "No harnesses yet. ", h("a", { href: "#/new" }, "Create your first one.")));
      return;
    }
    set(list, ...entries.map((e) =>
      h("a", { class: "card", href: "#/harness/" + encodeURIComponent(e.name) },
        h("h3", {}, e.name, " ", e.risk ? badge(e.risk + " risk", e.risk, e.risk) : badge("invalid", "failed", "invalid")),
        h("p", { class: "muted" }, e.error || e.description || ""),
        h("p", { class: "muted" }, [e.runtime, e.target].filter(Boolean).join(" · ")))));
  } catch (err) {
    fail(err);
  }
}

async function harnessView(name) {
  let template = "";
  if (!name) {
    // A name no harness has yet, so saving the template never replaces one.
    const taken = new Set(await api("GET", "/api/harnesses").then((l) => l.map((e) => e.name)).catch(() => []));
    let n = "new-harness";
    for (let i = 2; taken.has(n); i++) n = "new-harness-" + i;
    template = TEMPLATE.replace("name: NAME", "name: " + n);
  }
  return harnessEditor({ h, api, set, show, fail, say, runDialog, checkBlock }, name, template);
}

function checkBlock(c) {
  if (!c.valid) {
    return [h("h2", {}, "Not valid yet"), h("ul", { class: "explain errors" }, problemItems(h, c.errors))];
  }
  return [
    h("h2", {}, "What it may do"),
    h("p", {}, "Risk: ", badge(c.risk, c.risk)),
    (c.reasons || []).length > 0 && h("ul", { class: "explain" }, c.reasons.map((r) => h("li", {}, "Because it " + r))),
    h("ul", { class: "explain" }, c.explain.map((l) => h("li", {}, l))),
    (c.supervises || []).length > 0 && h("p", {}, "It will supervise: ", h("strong", {}, c.supervises.join(", "))),
  ];
}

// runDialog shows exactly what will start and needs an explicit
// confirmation; the server checks the same document again.
async function runDialog(doc) {
  let c;
  let runners;
  try {
    [c, runners] = await Promise.all([api("POST", "/api/check", { yaml: doc }), api("GET", "/api/runners")]);
  } catch (err) {
    fail(err);
    return;
  }
  if (!c.valid) {
    say("Fix the harness first.", true);
    return;
  }
  const usable = runners.filter((r) => r.status);
  const select = h("select", { "aria-label": "Runner" }, usable.map((r) =>
    h("option", { value: r.name, selected: r.status.target === c.target },
      r.name + " (" + r.status.target + (r.status.killed ? ", stopped" : "") + ")")));
  const ok = h("input", { type: "checkbox" });
  // A model at a switched-off connection cannot answer: the button
  // stays off, and the sentence is on screen in a box below - a
  // tooltip is lost on a phone.
  const start = h("button", { class: "primary", disabled: true || Boolean(c.offConnection) }, c.trigger ? "Add schedule" : "Start");
  const mismatch = h("div");
  // Copying the harness's credentials to a server may need sudo there.
  const pw = h("input", { type: "password", autocomplete: "off" });
  const pwBox = h("div", { class: "notice-box", hidden: true }, h("p", {}, ""), h("label", {}, "Your password on the runner's server", pw));
  const updateMismatch = () => {
    const r = usable.find((x) => x.name === select.value);
    set(mismatch, r && r.status.target !== c.target
      ? h("div", { class: "warn-box" }, "This harness is meant for \"" + c.target + "\", but this runner is \"" + r.status.target + "\". It will refuse it.")
      : "");
  };
  select.addEventListener("change", updateMismatch);
  // The off-connection reason outlives every checkbox change.
  ok.addEventListener("change", () => { start.disabled = !ok.checked || usable.length === 0 || Boolean(c.offConnection); });
  start.addEventListener("click", async () => {
    start.disabled = true;
    try {
      const body = { runner: select.value, yaml: doc, confirmed: true };
      // A supervisor's run carries the agent list the person read: the run
      // refuses when the library no longer holds exactly those.
      if (c.supervising) body.supervises = (c.supervises || []).slice();
      if (!pwBox.hidden && pw.value !== "") body.sudoPassword = pw.value;
      pw.value = "";
      const r = await api("POST", "/api/runs", body);
      dialog.close();
      if (r.schedule) {
        say("Added schedule " + r.schedule + " on " + r.runner + ".");
        location.hash = "#/schedules";
      } else {
        location.hash = "#/job/" + encodeURIComponent(r.runner) + "/" + encodeURIComponent(r.id);
      }
    } catch (err) {
      start.disabled = false;
      if (err.data && err.data.needPassword) {
        pwBox.hidden = false;
        pwBox.querySelector("p").textContent = "Its credentials are copied to the runner first: " + err.message + ". It is used for this copy only and is not stored.";
        pw.focus();
        return;
      }
      set(mismatch, h("div", { class: "error-box" }, err.message));
    }
  });
  set(dialog,
    h("h1", {}, (c.trigger ? "Schedule " : "Start ") + c.name + "?"),
    c.trigger && h("div", { class: "warn-box" }, c.trigger === "schedule"
      ? "This adds a schedule: the runner starts it again and again on its own, without asking you, until you pause or delete it."
      : "This adds a loop: the runner starts it several times in a row on its own, without asking you."),
    ...checkBlock(c),
    // The sentence says it; the tooltip repeats it word for word, so
    // only the box is built.
    c.offConnection && h("div", { class: "warn-box" }, c.offWhy),
    usable.length === 0
      ? h("div", { class: "error-box" }, "No runner is reachable. ", h("a", { href: "#/runners", onclick: () => dialog.close() }, "Check your runners."))
      : h("label", {}, "Runner", select),
    mismatch,
    pwBox,
    h("label", { class: "check" }, ok, c.trigger
      ? "I have read what this harness may do, and I want it to run unattended."
      : "I have read what this harness may do, and I want to start it."),
    h("div", { class: "actions" }, start, h("button", { onclick: () => dialog.close() }, "Cancel")));
  updateMismatch();
  dialog.showModal();
}

// --- schedules ---

async function schedulesView() {
  const body = h("tbody");
  const errors = h("div");
  show(
    h("div", { class: "head" },
      h("div", {}, h("h1", {}, "Schedules"),
        h("p", { class: "muted" }, "Harnesses with a trigger run on their own. Times are UTC on the runner; shown here in your time.")),
      h("div", { class: "actions" }, h("a", { class: "button primary", href: "#/harnesses", title: "Open a harness and set \"When it runs\" to a schedule" }, "Choose a harness to schedule"))),
    errors,
    h("div", { class: "table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, ["State", "Harness", "Runner", "When", "Runs", "Next run", "Last run", "Detail", ""].map((t) => h("th", {}, t)))),
      body)));
  const load = async () => {
    try {
      const data = await api("GET", "/api/schedules");
      set(errors, ...Object.entries(data.errors).map(([r, e]) => h("div", { class: "error-box" }, "Runner " + r + " is unreachable: " + e)));
      if (data.schedules.length === 0) {
        set(body, h("tr", {}, h("td", { colspan: 9, class: "muted" }, "No schedules. A harness with spec.trigger becomes one when you start it.")));
        return;
      }
      set(body, ...data.schedules.map(scheduleRow));
    } catch (err) {
      fail(err);
    }
  };
  await load();
  every(5000, load);
}

function scheduleRow(s) {
  const path = "/api/runners/" + encodeURIComponent(s.runner) + "/schedules/" + encodeURIComponent(s.id);
  const act = (method, what, question) => async () => {
    if (question && !confirm(question)) return;
    try {
      await api(method, what ? path + "/" + what : path);
      schedulesView();
    } catch (err) {
      fail(err);
    }
  };
  const when = s.cron
    ? h("span", {}, h("code", {}, s.cron), " UTC")
    : "loop, at most " + s.maxRuns + " runs" + (s.interval ? ", " + Math.round(s.interval / 6e10) + " min apart" : "");
  const kind = { active: "running", paused: "cancelled", finished: "queued" }[s.state] || s.state;
  return h("tr", {},
    h("td", {}, badge(s.state, kind, s.state),
      // A schedule whose model sits at a switched-off connection fires
      // into a failure; the row says it before the next run does.
      // (the badge text itself says it; no tooltip - the column is small
      // and a tooltip that needs a mouse is lost on a phone)
      s.offConnection && badge("will fail: connection switched off", "failed", "off")),
    h("td", {}, s.harness),
    h("td", {}, s.runner),
    h("td", {}, when),
    h("td", {}, String(s.runs)),
    h("td", {}, s.nextRun ? fmtTime(s.nextRun) : "–"),
    h("td", {}, s.lastJob ? h("a", { href: "#/job/" + encodeURIComponent(s.runner) + "/" + encodeURIComponent(s.lastJob) }, "open") : "–"),
    h("td", { class: "detail" }, s.message || ""),
    h("td", {}, h("div", { class: "actions" },
      s.state === "active" && h("button", { onclick: act("POST", "pause") }, "Pause"),
      s.state === "paused" && h("button", { onclick: act("POST", "resume") }, "Resume"),
      h("button", { onclick: act("DELETE", "", "Delete this schedule? Its past jobs are kept; a running one goes on.") }, "Delete"))));
}

// --- runners ---

// runnerFields returns the inputs for a runner entry, filled from ref, and
// a function that reads them back.
function runnerFields(ref) {
  const name = h("input", { required: true, placeholder: "build-box", pattern: "[a-z0-9]([a-z0-9\\-]{0,61}[a-z0-9])?" });
  const kind = h("select", {}, h("option", { value: "ssh" }, "over ssh"), h("option", { value: "socket" }, "on this computer"));
  // Over ssh, a host from your ssh configuration, or any other you type.
  const other = ""; // no ssh alias is empty
  const host = h("select", {}, ...sshHosts.map((v) => h("option", { value: v }, v)), h("option", { value: other }, "Other host…"));
  const where = h("input", { autocomplete: "off" });
  const sync = () => {
    const ssh = kind.value === "ssh";
    host.hidden = !ssh || sshHosts.length === 0;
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
    host.value = sshHosts.includes(ref.ssh) ? ref.ssh : other;
  } else if (sshHosts.length > 0) {
    host.value = sshHosts[0];
  }
  sync();
  const read = () => {
    const out = { name: name.value };
    out[kind.value] = kind.value === "ssh" && !host.hidden && host.value !== other ? host.value : where.value;
    // Kept as it was: the UI does not show it.
    if (kind.value === "ssh" && ref && ref.remoteSocket) out.remoteSocket = ref.remoteSocket;
    return out;
  };
  return { labels: [h("label", {}, "Name", name), h("label", {}, "Reached", kind), h("label", {}, "Where", host, where)], read };
}

// Host aliases from ~/.ssh/config, loaded with the runners page.
let sshHosts = [];

async function runnersView() {
  try {
    sshHosts = (await api("GET", "/api/ssh-hosts")).hosts;
  } catch {
    sshHosts = []; // only suggestions
  }
  const list = h("div", { class: "grid" });
  const fields = runnerFields();
  const form = h("form", { class: "inline", onsubmit: async (ev) => {
    ev.preventDefault();
    const ref = fields.read();
    try {
      await api("POST", "/api/runners", ref);
      say("Added runner " + ref.name + ".");
      runnersView();
    } catch (err) {
      fail(err);
    }
  } }, ...fields.labels, h("button", { class: "primary" }, "Add runner"));
  show(
    h("div", { class: "head" }, h("div", {}, h("h1", {}, "Runners"),
      h("p", { class: "muted" }, "Machines that run harnesses. Runners enforce every limit themselves; this list only says how to reach them."))),
    list,
    h("h2", {}, "Add a runner"),
    h("p", { class: "muted" }, "Over ssh, your own ssh configuration and keys are used. If a server is unreachable, its card can install the runner for you, and when a newer version is available, update it."),
    form);
  // Every card shows at once and fills in when its runner answers, so a
  // slow or unreachable runner holds up only its own card.
  const cards = new Map(); // runner name → its card, while shown
  const busy = new Set(); // runners being asked
  // This Mac's runner (ADR-0016) is one card, always first: while it is
  // not set up or not running, a setup card stands in its place; once it
  // runs, its runner card carries the setup's own buttons.
  let local = null; // GET /api/local, when this computer can run agents
  let isLocal = () => false;
  const extraFor = (r) => {
    if (!isLocal(r)) return null;
    const p = localParts({ h, api, fail, say }, local, load);
    return p.ready ? p : null;
  };
  const refresh = (ref) => {
    if (busy.has(ref.name)) return;
    busy.add(ref.name);
    const key = JSON.stringify(ref);
    api("GET", "/api/runners/" + encodeURIComponent(ref.name))
      .then((v) => {
        const old = cards.get(ref.name);
        if (!old || old.dataset.ref !== key) return; // removed or changed meanwhile
        const card = runnerCard(v, false, extraFor(v));
        card.dataset.ref = old.dataset.ref;
        old.replaceWith(card);
        cards.set(ref.name, card);
      })
      .catch(() => {}) // the next round tries again
      .finally(() => busy.delete(ref.name));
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
    const parts = local && localParts({ h, api, fail, say }, local, load);
    const arranged = arrangeRunners(runners, local, parts && parts.ready);
    runners = arranged.runners;
    isLocal = arranged.isLocal;
    const setupCard = arranged.setup && h("div", { class: "card local" }, h("h3", {}, "This Mac"), ...parts.body);
    // Follow a running setup step by step; stop when the page is gone.
    if (parts && parts.running) setTimeout(() => list.isConnected && load(), 1000);
    if (runners.length === 0) {
      cards.clear();
      set(list, setupCard || h("div", { class: "empty" }, "No runners yet. Add one below."));
      return;
    }
    // Keep shown cards; add new runners as pending, drop removed ones.
    const next = runners.map((ref) => {
      const key = JSON.stringify(ref);
      const card = cards.get(ref.name);
      return card && card.dataset.ref === key ? card : runnerCard(ref, true, extraFor(ref));
    });
    cards.clear();
    runners.forEach((ref, i) => {
      next[i].dataset.ref = JSON.stringify(ref);
      cards.set(ref.name, next[i]);
    });
    set(list, setupCard, ...next);
    runners.forEach(refresh);
  };
  await load();
  every(5000, load);
}

// installable is the version an install or update would put on a server
// ({version} or {error}), as the runners page last asked.
let installable = null;

// updateTo is the version r's runner can be updated to, if it runs another.
function updateTo(r) {
  const v = installable && installable.version;
  return r.ssh && r.status && v && v !== "unknown" && r.status.version !== v ? v : "";
}

// elapsed says how long ago an ISO time was, in minutes and seconds.
function elapsed(since) {
  const secs = Math.max(0, Math.round((Date.now() - new Date(since).getTime()) / 1000));
  return secs < 60 ? secs + " s" : Math.floor(secs / 60) + " min " + (secs % 60) + " s";
}

// runnerCard shows a runner; pending while it has not answered yet.
function runnerBadge(r, pending) {
  const st = r.status;
  if (r.installing) return badge(st ? "updating…" : "installing…", "queued", "installing");
  if (pending) return badge("checking…", "queued", "checking");
  if (!st) return badge("unreachable", "failed", "unreachable");
  return st.killed ? badge("stopped", "killed", "killed") : badge("ready", "succeeded", "ready");
}

function installingNotice(r) {
  const st = r.status;
  return r.installing && h("div", { class: "notice-box" },
    h("p", {}, (st ? "Updating" : "Installing") + " for " + elapsed(r.installing.started) +
      (st ? ". The runner restarts at the end." : ". Building the VM images can take several minutes.")),
    r.installing.step && h("p", { class: "muted" }, "Now: " + r.installing.step));
}

// runnerActions are the buttons a runner offers wherever it is shown;
// after is called once one of them changed something.
function runnerActions(r, pending, after) {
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
    r.installing && r.ssh && h("button", { class: "primary", onclick: () => installRunner(r, update || (st && st.version), after) }, "Show progress"),
    !r.installing && r.ssh && !pending && !st && h("button", { class: "primary", onclick: () => installRunner(r, undefined, after) }, "Install Runner"),
    !r.installing && update && h("button", { class: "primary", onclick: () => r.localUpdate ? updateLocal(r, after) : installRunner(r, update, after) }, "Update runner"),
  ];
}

// runnerCard is a runner on the overview: the essentials, the actions,
// and a click away from its page.
// local: this Mac's setup parts (localParts) when r is this Mac's runner.
function runnerCard(r, pending, local) {
  const st = r.status;
  const update = updateTo(r) || r.localUpdate || "";
  const href = "#/runner/" + encodeURIComponent(r.name);
  const card = h("div", { class: "card clickable" },
    h("h3", {}, h("a", { href }, r.name), " ", runnerBadge(r, pending)),
    h("p", { class: "muted" }, r.ssh ? "ssh " + r.ssh : local || (st && st.target === "local") ? "This Mac" : "On this computer",
      local && " · runs agents in VMs of Apple's Virtualization framework, starts at login"),
    installingNotice(r),
    ...(local ? local.body : []),
    st && h("dl", { class: "facts" },
      h("dt", {}, "Target"), h("dd", {}, st.target),
      h("dt", {}, "Jobs"), h("dd", {}, st.running + " of " + st.maxConcurrent + " running" + (st.queued ? ", " + st.queued + " waiting" : "")),
      h("dt", {}, "Schedules"), h("dd", {}, String(st.schedules)),
      h("dt", {}, "Version"), h("dd", {}, st.version || "–", update && " ", update && badge("update available", "queued", "update-available"))),
    r.error && h("div", { class: "error-box" }, r.error),
    h("div", { class: "actions" }, ...runnerActions(r, pending, runnersView), ...(local ? local.actions : []), h("a", { class: "button", href }, "Open")));
  // The whole card opens the runner's page, except its buttons and links.
  card.addEventListener("click", (ev) => {
    if (!ev.target.closest("button, a, input, select, textarea, summary")) location.hash = href;
  });
  return card;
}

// runnerView is one runner's page: status, settings, connection, tools
// and plugins. The status parts follow the runner; the forms stay as the
// person left them.
async function runnerView(name) {
  try {
    sshHosts = (await api("GET", "/api/ssh-hosts")).hosts;
  } catch {
    sshHosts = [];
  }
  const path = "/api/runners/" + encodeURIComponent(name);
  let r;
  try {
    r = await api("GET", path);
  } catch (err) {
    fail(err);
    return;
  }
  const head = h("div", { class: "head" });
  const status = h("div", { class: "card" });
  const tools = h("div", { class: "card" });
  const plugins = h("div", { class: "card" });
  const jobs = h("div", { class: "card" }, h("h2", {}, "Recent jobs"), h("p", { class: "muted" }, "Loading…"));
  const reload = async () => {
    try {
      r = await api("GET", path);
    } catch (err) {
      if (err.status === 404) location.hash = "#/runners";
      return;
    }
    paint();
    loadJobs();
  };
  // The runner's last jobs, newest first.
  const loadJobs = async () => {
    let data;
    try {
      data = await api("GET", "/api/jobs");
    } catch {
      return;
    }
    const mine = data.jobs.filter((j) => j.runner === name).slice(0, 8);
    set(jobs, h("h2", {}, "Recent jobs"),
      mine.length === 0 ? h("p", { class: "muted" }, "No jobs on " + name + " yet.") : h("div", { class: "table-wrap" }, h("table", {},
        h("tbody", {}, mine.map((j) => {
          const href = "#/job/" + encodeURIComponent(j.runner) + "/" + encodeURIComponent(j.id);
          return h("tr", { class: "link", onclick: () => { location.hash = href; } },
            h("td", {}, badge(j.state)), h("td", {}, h("a", { href }, j.harness)), h("td", {}, fmtTime(j.started || j.created)),
            h("td", {}, fmtDuration(j.started, j.finished)));
        })))),
      mine.length > 0 && h("p", {}, h("a", { href: "#/runs" }, "All runs")));
  };
  const paint = () => {
    const st = r.status;
    const update = updateTo(r) || r.localUpdate || "";
    set(head,
      h("div", {}, h("h1", {}, r.name, " ", runnerBadge(r, false)), h("p", { class: "muted" }, r.ssh ? "Reached over ssh: " + r.ssh : "On this computer: " + r.socket)),
      h("div", { class: "actions" }, ...runnerActions(r, false, reload),
        h("button", { onclick: async () => {
          if (!confirm("Remove " + r.name + " from this list? The runner itself keeps running.")) return;
          try {
            await api("DELETE", path);
            location.hash = "#/runners";
          } catch (err) {
            fail(err);
          }
        } }, "Remove"),
        h("a", { class: "button", href: "#/runners" }, "Back")));
    set(status, h("h2", {}, "Status"), installingNotice(r),
      r.error && h("div", { class: "error-box" }, r.error),
      st ? h("dl", { class: "facts" },
        h("dt", {}, "Runs harnesses for"), h("dd", {}, st.target, h("span", { class: "muted note" }, "Harnesses choose this runner with this target.")),
        h("dt", {}, "Jobs"), h("dd", {}, st.running + " running, " + st.queued + " waiting (at most " + st.maxConcurrent + " at once)"),
        h("dt", {}, "Schedules"), h("dd", {}, String(st.schedules), st.contactTimeout && h("span", { class: "muted note" },
          "Paused if nobody contacts this runner for " + st.contactTimeout + "; this Control Center does every 5 minutes while it runs.")),
        h("dt", {}, "Last contact"), h("dd", {}, fmtTime(st.lastContact)),
        h("dt", {}, "Sandbox images"), h("dd", {}, st.images.join(", ")),
        h("dt", {}, "Version"), h("dd", {}, st.version || "–", update && h("span", { class: "muted note" },
          r.localUpdate ? "This Control Center is " + update + "; the runner still runs the older one until it is updated." : "Version " + update + " is available.")))
        : h("p", { class: "muted" }, "The runner does not answer."));
    set(tools, h("h2", {}, "Tools"),
      h("p", { class: "muted" }, "Packages a harness may install into its sandbox, per image. They come from the runner's checked package list."),
      r.ssh && st && !r.installing && h("div", { class: "actions" }, h("button", { onclick: () => changeTools(r, reload) }, "Change the tools")),
      !r.ssh && h("p", { class: "muted" }, "On this Mac the tools come with the downloaded images; choosing others is not possible here yet."),
      !st || Object.keys(st.tools || {}).length === 0 ? h("p", { class: "muted" }, "none") : Object.entries(st.tools).map(([img, list]) =>
        h("div", {}, h("h3", {}, img), h("ul", { class: "chips" }, list.map((t) => h("li", {}, t))))));
    set(plugins, h("h2", {}, "Plugins"),
      (r.plugins || []).length === 0 ? h("p", { class: "muted" }, "No plugins installed.") : h("ul", { class: "explain" },
        r.plugins.map((p) => h("li", {}, p.name + " " + p.version + " (" + p.type + ", risk " + p.risk + ")",
          p.status && p.status.lastResult ? " – last run " + fmtTime(p.status.lastRun) + ": " + p.status.lastResult : ""))));
  };
  paint();
  loadJobs();

  // The forms are made once: a refresh must not undo what is being typed.
  const settings = h("div", { class: "card" }, h("h2", {}, "Settings"),
    r.status ? settingsPanel({ h, api, set, say }, r, reload) : h("p", { class: "muted" }, "Settings can be changed while the runner answers."));
  const fields = runnerFields(r);
  const problem = h("div", {});
  const connection = h("form", { class: "card", onsubmit: async (ev) => {
    ev.preventDefault();
    set(problem);
    const ref = fields.read();
    try {
      await api("PUT", path, ref);
      say("Saved runner " + ref.name + ".");
      if (ref.name !== name) location.hash = "#/runner/" + encodeURIComponent(ref.name);
      else reload();
    } catch (err) {
      set(problem, h("div", { class: "error-box" }, err.message));
    }
  } },
  h("h2", {}, "Connection"),
  h("p", { class: "muted" }, "How this Control Center reaches the runner. Harnesses address a runner by its target (" +
    (r.status ? r.status.target : "set when it was installed") + "), which stays the same."),
  h("div", { class: "form-stack" }, ...fields.labels),
  problem,
  h("div", { class: "actions" }, h("button", { class: "primary" }, "Save")));

  show(head, h("div", { class: "detail-grid" }, h("div", { class: "stack" }, status, jobs, settings), h("div", { class: "stack" }, connection, tools, plugins)));
  every(5000, reload);
}

// updateLocal restarts the Mac's own runner with this Control Center's
// hcc (it runs the same program file), after the usual setup checks.
async function updateLocal(r, after = runnersView) {
  const st = r.status;
  if (st && st.running + st.queued > 0) {
    fail(new Error("Jobs are running or queued on " + r.name + ". Updating restarts it and would end them: wait until they finish, or stop them first."));
    return;
  }
  if (!confirm("Update the runner on this Mac to " + r.localUpdate + "? It restarts; its jobs history, schedules and settings stay.")) return;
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
function installRunner(r, version, after = runnersView, tools) {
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
    if (tools) body.tools = tools;
    if (password.value !== "") body.sudoPassword = password.value;
    password.value = "";
    try {
      await api("POST", pathForInstall(r), body);
      log.hidden = false;
      log.textContent = "Starting…";
      poll();
    } catch (err) {
      start.disabled = false;
      set(problem, h("div", { class: "error-box" }, err.message));
    }
  } },
  h("h1", {}, verb + " runner on " + r.name),
  tools && h("div", { class: "notice-box" }, h("p", {}, "Tools for the claude-code image: " + (tools.length > 0 ? tools.join(", ") : "none") +
    ". The runner downloads them with their signatures, checks that each installs without network, and builds a new image (a few minutes).")),
  st && tools
    ? h("p", {}, "This rebuilds the runner on ", h("code", {}, r.ssh), " with these tools, using this Control Center's runner (" +
      ((installable && installable.version) || "its version") + "), and restarts its service. Its credentials and settings stay.")
    : st
    ? h("p", {}, "This updates the runner on ", h("code", {}, r.ssh), " from " + (st.version || "an unknown version") + " to " + version +
      ": it replaces its programs, rebuilds the VM images if they changed, and restarts its service. Its credentials and settings stay.")
    : h("p", {}, "This installs the Linux x86_64 runner on ", h("code", {}, r.ssh), ": it creates the unprivileged hcc-runner user, grants it one sudo rule for hcc-helper, builds the VM images, and starts its systemd service."),
  st && st.running + st.queued > 0 && h("div", { class: "warn-box" },
    "Jobs are running or queued there. Restarting would end them, so the update waits until they are done (or stopped)."),
  h("p", { class: "muted" }, "Your ssh keys are used. The sudo password, if needed, is sent once over that ssh connection and is not stored. This first installer needs the Control Center to be the bin/hcc of an hcc source checkout (or HCC_SOURCE_DIR set to one)."),
  h("div", { class: "form-stack" },
    h("label", {}, "Target name used by harnesses", target),
    h("label", {}, "Sudo password on " + r.ssh, password),
    h("label", { class: "check" }, confirmBox, "I want to " + verb.toLowerCase() + " the runner and make these system changes on " + r.ssh + ".")),
  problem,
  log,
  h("div", { class: "actions" }, start, h("button", { type: "button", onclick: () => dialog.close() }, "Close")));
  set(dialog, form);
  dialog.showModal();
  // Already running (started earlier, or in another tab): follow it.
  if (r.installing) {
    confirmBox.checked = true;
    confirmBox.disabled = true;
    log.hidden = false;
    log.textContent = "Following the " + verb.toLowerCase() + " in progress…";
    poll();
  }
}

// changeTools edits the tool list of a server's claude-code image, then
// rebuilds it with the runner's update (installRunner).
function changeTools(r, after) {
  const st = r.status;
  const current = ((st.tools || {})["claude-code"] || []).map((t) => t.split("@")[0]);
  const list = h("textarea", { rows: "8", spellcheck: "false" });
  list.value = current.join("\n");
  const problem = h("div", {});
  const form = h("form", { method: "dialog", onsubmit: (ev) => {
    ev.preventDefault();
    const tools = [...new Set(list.value.split(/[\s,]+/).map((t) => t.trim().toLowerCase()).filter(Boolean))];
    const bad = tools.filter((t) => !/^[a-z0-9][a-z0-9._+-]{0,127}$/.test(t));
    if (bad.length > 0) {
      set(problem, h("div", { class: "error-box" }, "Not a package name: " + bad.join(", ")));
      return;
    }
    dialog.close();
    installRunner(r, st.version || "its version", after, tools);
  } },
  h("h1", {}, "Tools on " + r.name),
  h("p", {}, "Alpine Linux packages a harness may install into its sandbox, one per line (e.g. git, jq, postgresql-client, openssh-client). Find names at pkgs.alpinelinux.org."),
  h("p", { class: "muted" }, "Saving updates the runner: it builds a new claude-code image with them and restarts, so it waits until no job runs there. A harness still installs only the tools it lists."),
  h("label", {}, "Packages", list),
  problem,
  h("div", { class: "actions" }, h("button", { class: "primary" }, "Next"), h("button", { type: "button", onclick: () => dialog.close() }, "Cancel")));
  set(dialog, form);
  dialog.showModal();
}

function pathForInstall(r) {
  return "/api/runners/" + encodeURIComponent(r.name) + "/install";
}

// --- approvals (shown on every page) ---

async function loadApprovals() {
  if (document.hidden) return;
  let data;
  try {
    data = await api("GET", "/api/approvals");
  } catch {
    return; // the views report connection problems
  }
  const dec = await api("GET", "/api/approvals/decisions").catch(() => ({ decisions: [] }));
  // The three most recent decisions ride along, so "who answered that,
  // and why" reads here too and not only on the agent's own page.
  const done = (dec.decisions || []).slice(-3).reverse();
  if (deviceMode) {
    set(approvalsBox, ...phoneApprovals(data.approvals, done));
    return;
  }
  set(approvalsBox, ...data.approvals.map(approvalCard), ...done.map(decidedLine));
  approvalsBox.hidden = data.approvals.length === 0;
}

// On a phone the full approval cards would eat half of every page and
// repeat what the agent's own page shows. So the banner is one line that
// opens the agent behind the oldest request, and a decision is what it
// is: a notice. It shows for a few seconds and leaves; the agent's own
// page keeps the record.
function currentJob() {
  const parts = (location.hash || "").replace(/^#\//, "").split("/");
  if (parts[0] === "job" && parts.length >= 3) {
    return { runner: decodeURIComponent(parts[1]), id: decodeURIComponent(parts[2]) };
  }
  if (parts[0] === "agent" && parts.length >= 4) {
    return { runner: decodeURIComponent(parts[2]), id: decodeURIComponent(parts[3]) };
  }
  return null;
}

const seenDecisions = new Set();
let decisionsSeeded = false;

function phoneApprovals(asks, done) {
  const out = [];
  // The agent page of the waiting job shows its own card already; the
  // strip is for what waits elsewhere, and it says whose it is.
  const here = currentJob();
  const away = asks.filter((a) => !(here && a.runner === here.runner && a.jobId === here.id));
  if (away.length > 0) {
    const first = away[0];
    out.push(h("a", {
      class: "approval-strip",
      href: "#/job/" + encodeURIComponent(first.runner) + "/" + encodeURIComponent(first.jobId),
    }, first.harness + ": " + (away.length === 1 ? "1 approval waits" : away.length + " approvals wait") + " - Open"));
  }
  if (!decisionsSeeded) {
    // Decisions made before this page opened are history, not news.
    for (const d of done) seenDecisions.add(d.id);
    decisionsSeeded = true;
  }
  for (const d of done) {
    if (seenDecisions.has(d.id)) continue;
    seenDecisions.add(d.id);
    const n = decidedLine(d);
    n.classList.add("notice");
    out.push(n);
    setTimeout(() => n.remove(), 5000);
  }
  approvalsBox.hidden = out.length === 0;
  return out;
}

function decidedLine(d) {
  return h("p", { class: "approval-decided muted" },
    (d.approved ? "Approved" : "Denied") + " by " + d.decidedBy + " on " + d.runner + ": " + d.harness +
    (d.reason ? " - " + d.reason : ""));
}

function approvalCard(a) {
  const path = "/api/runners/" + encodeURIComponent(a.runner) + "/approvals/" + encodeURIComponent(a.id);
  const decide = (approve) => async () => {
    if (approve && !confirm("Let the agent do this?\n\n" + a.method + " " + a.host + a.path)) return;
    try {
      await api("POST", path, { approve });
      say(approve ? "Approved." : "Denied: the agent gets a refusal.");
    } catch (err) {
      fail(err);
    }
    loadApprovals();
  };
  const jobHref = "#/job/" + encodeURIComponent(a.runner) + "/" + encodeURIComponent(a.jobId);
  return h("div", { class: "approval" },
    h("h2", {}, "The agent asks to: ", a.actions.join(", ")),
    h("p", {}, h("code", {}, a.method + " " + a.host + a.path)),
    a.details && a.details.length > 0 && h("ul", {}, a.details.map((d) => h("li", {}, h("code", {}, d)))),
    h("p", { class: "muted" }, "Job ", h("a", { href: jobHref }, a.harness), " on " + a.runner +
      ". Refused automatically at " + fmtTime(a.expires) + " unless you decide."),
    h("div", { class: "actions" },
      h("button", { class: "primary", onclick: decide(true) }, "Approve"),
      h("button", { class: "danger", onclick: decide(false) }, "Deny")));
}

// --- kill switch ---

// killEverything is the kill switch: the sidebar's button and the narrow
// screen's button both come here.
async function killEverything() {
  if (!confirm("Stop every job on every runner, pause every schedule, and refuse new jobs until you resume each runner?")) return;
  try {
    const res = await api("POST", "/api/kill");
    const failed = res.filter((r) => r.error);
    if (failed.length) {
      say("Could NOT reach: " + failed.map((r) => r.name + " (" + r.error + ")").join(", ") + ". Jobs there may still run.", true);
    } else {
      say("Every runner is stopping its jobs and refusing new ones. Schedules are paused; resume them one by one when you are ready.");
    }
  } catch (err) {
    fail(err);
  }
}

// --- settings ---

// SETTINGS_PAGE is what the advanced pages are for, said in one sentence
// each: these are the pages a newcomer is most likely to open by accident
// and most likely to misread.
const SETTINGS_PAGE = [
  ["runners", "Runners", "The machines that run your agents, and what they are allowed to use."],
  ["models", "Connections", "The model services your agents may talk to, and the keys they use."],
  ["network", "Network", "Which addresses a sandbox may reach, and what needs your approval first."],
  ["credentials", "Secrets & variables", "Names and secrets that only the runner holds; a sandbox asks for them by name."],
  ["harnesses", "Harness files", "The saved definitions of your agents: prompt, model, permissions, budget."],
  ["runs", "All runs", "Every run on every runner, newest first - the plain table, for when something is odd."],
  ["usage", "Spending", "What the runs cost over time, and this Mac's own runner."],
  ["devices", "Devices", "Let your phone or another machine reach this Control Center over your own network."],
];

function settingsView() {
  if (deviceName) {
    const pages = SETTINGS_PAGE.filter(([route]) => ["devices", "runs", "usage"].includes(route));
    show(h("div", {},
      h("h1", {}, "Settings"),
      h("p", { class: "muted" }, "Runners, connections, network, secrets and harness files are managed on your computer."),
      h("div", { class: "cards" }, ...pages.map(([route, title, why]) =>
        h("a", { class: "card setting", href: "#/" + route }, h("b", {}, title), h("span", { class: "muted" }, why))))));
    return;
  }
  show(h("div", {},
    h("h1", {}, "Settings"),
    h("p", { class: "muted" }, "Everything advanced lives here. The pages above the sidebar are the everyday ones."),
    h("div", { class: "cards" },
      h("a", { class: "card setting", href: "#/signin-settings" },
        h("b", {}, "Sign-in"),
        h("span", { class: "muted" }, "Your password, and signing out every browser.")),
      ...SETTINGS_PAGE.map(([route, title, why]) =>
        h("a", { class: "card setting", href: "#/" + route }, h("b", {}, title), h("span", { class: "muted" }, why))))));
}

// --- start ---

let started = false;
let startedApp = false;

async function start() {
  if (!started) {
    started = true;
    if (location.hash.startsWith("#session=")) {
      // The link's session: the tab's own, never the staying book.
      storeLinkSession(location.hash.slice("#session=".length));
      history.replaceState(null, "", "/#/");
    } else {
      loadSession();
    }
  }
  if (!session && !deviceMode) {
    // No session in any book: the sign-in page is the front door.
    await showSignin();
    return;
  }
  let me = {};
  try {
    me = await api("GET", "/api/session");
  } catch (err) {
    fail(err);
    return;
  }
  // A link session with no password yet: the first thing it can do is
  // choose one - that is why the link was followed. The shell stays
  // detached until the choice is made.
  if (!deviceMode && me && me.viaLink) {
    const st = await signinState(api);
    if (!st.passwordSet) {
      if (!bare) setBare(true);
      show(h("div", { class: "card signin-card" },
        h("h1", {}, "Choose a password"),
        h("p", { class: "muted" }, "You came through the link, so no current password is asked. From now on, this is how you sign in."),
        choosePassword({ h, api, mode: "choose", onDone: () => startApp() })));
      return;
    }
  }
  await startApp();
}

// startApp mounts the real UI: the hash listener, the shared polls. The
// "choose a password" step and the sign-in card come back here when
// they are done - a signed-in browser that was waiting behind the card
// starts then, once.
async function startApp() {
  if (startedApp) return;
  // A sign-in can land while the first /api/session is still in
  // flight; when that older answer returns, it must not mount twice.
  if (!session) return;
  startedApp = true;
  // The shell comes back (it was detached for the bare sign-in page);
  // route() then paints the page the address names.
  if (bare) setBare(false);
  if (deviceMode) {
    // Only a paired device gets an answer here; the name also tells every
    // page which side of the allowlist it is on.
    const me = await api("GET", "/api/me").catch(() => null);
    deviceName = (me && me.name) || "(this device)";
  }
  // Signed out while a page listened (a 401, a logout): the listener
  // goes with the shell, and comes back here.
  if (bare) {
    window.removeEventListener("hashchange", route);
    setBare(false);
  }
  window.addEventListener("hashchange", route);
  route();
  loadApprovals();
  setInterval(() => {
    if (signedOut || document.hidden) return;
    loadApprovals();
  }, 3000);
  // The sidebar's agents area is the shell's own business: it fills now and
  // refreshes on its own beat, apart from whatever timer the page runs.
  shell.refreshAgents();
  setInterval(() => {
    if (signedOut || document.hidden) return;
    shell.refreshAgents();
  }, 5000);
}

start();
