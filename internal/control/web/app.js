// Harness Control Center UI.

import { activityView } from "./activity.js";
import { dashboardView } from "./dashboard.js";
import { agentsView, paintThenLoad } from "./agents.js";
import { homeView, confirmBody, confirmActions, computerActCard, deviceHomeView } from "./home.js";
import { runConfirmBody } from "./runconfirm.js";
import { arrangeRunners, localPanel, localParts } from "./local.js";
import { runnersView, runnerView, runnerFields, updateTo, hasUpdateButton } from "./runners.js";
import { credentialsView } from "./credentials.js";
import { fmtBytes, fmtDuration, fmtTime, fmtUsage, fmtWhen, fmtWhenSecs, listTime, listTimeTip, plural } from "./format.js";
import { devicesView, removeOwnDevice } from "./devices.js";
import { preferencesView } from "./preferences.js";
import { getPrefs, loadPrefs, readCache } from "./prefs.js";
import { schedulesView } from "./schedules.js";
import { jobsView } from "./runs.js";
import { modelsView } from "./models.js";
import { mcpServersView, mcpServerPage } from "./mcp-servers.js";
import { harnessesView, harnessPage } from "./harnesses.js";
import { networkView } from "./network.js";
import { toolsView } from "./tools.js";
import { sessionView } from "./session.js";
import { harnessEditor } from "./harness-form.js";
import { mountShell, tip } from "./shell.js";
import { signinPage, choosePassword, signinState, signinSettingsView } from "./signin.js";
import { agentView, agentHash, deadLink, TAB_IDS, normalizeTab, tabForAddress } from "./agent.js";
import { TERMINAL, fitsRunner, hashParts, why } from "./states.js";
import { resolveRoute, crumbFor } from "./router.js";
import { ask, askChoice, approvalQuestion, resumeAllBody } from "./ask.js";
import { createNotifier } from "./notice.js";
import { approvalKey, claim, deliverNotice, jobNews, noticeWanted, seedSeen, unseenApprovals } from "./notify.js";
//
// Everything shown here may come from an agent (job errors, console
// output, file names), so the DOM is only ever built with textContent and
// attributes, never by parsing HTML. A test enforces that.

// The shell (sidebar, main area, kill switch) is built first: the pages
// render into what it hands back, and the approvals banner and the notice
// live above them. The app's root holds the shell - and, between signing
// out and signing back in, the bare sign-in page.
// The shell is built while this module is still being evaluated: the
// account foot reads deps.deviceName and the shell asks the API twice
// before mountShell returns, so every binding those getters and callbacks
// can reach must be initialized before the call. A `let` below it is a TDZ
// crash in a real browser, and the stub tests - which build the shell with
// deps of their own - never see it. The smoke check in hack/smoke-web.mjs
// is what catches this class of bug now.
let session = "";
let sessionBook = sessionStorage; // which book the current session lives in
let deviceMode = false;
let deviceName = null;
let fieldSeq = 0;

const appRoot = document.getElementById("shell");
const shell = mountShell({ h, api, fmtTime, onKill: () => killEverything(), onResumeAll: () => resumeAll(),
  onLogout: () => (deviceName !== null ? removeDevice() : logout()),
  homeTitle: () => (deviceName !== null ? "Agents" : "New agent"),
  get deviceName() { return deviceName; } },
appRoot);

const view = shell.view;
const dialog = document.getElementById("dialog");
const notice = document.getElementById("notice");
const approvalsBox = document.getElementById("approvals");
const silentBox = document.getElementById("silent");

const TEMPLATE = `# A new agent. Everything not written here is denied:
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

// ANSWERS_401 are the calls where a 401 is the answer to what was typed (a
// wrong password) or to letting go, not the end of the sign-in.
const ANSWERS_401 = /^\/api\/(signin|signout|password|pair|logout)\b/;

// READ_TIMEOUT ends a read nobody answers. A page that polls waits for its
// last read before it asks again, so one that never ends would stop the page
// for good. Writes are left alone: an upload may take its time.
const READ_TIMEOUT = 60000;

// heard notes whether the Control Center answered at all. The pages keep what
// they showed last, so one line has to say that it is no longer fresh. A
// single missed answer is not worth a line.
let silentSince = 0;
function heard(answered) {
  if (answered) {
    silentSince = 0;
    silentBox.hidden = true;
    return;
  }
  if (!silentSince) silentSince = Date.now();
  if (Date.now() - silentSince < 3000 || !silentBox.hidden) return;
  set(silentBox, "The Control Center does not answer. This page shows what it said until " + fmtWhenSecs(new Date(silentSince).toISOString()) + " and goes on by itself when it is back.");
  silentBox.hidden = false;
}

async function api(method, path, body, callOpts) {
  const opts = { method, headers: { "X-HCC-Session": session }, credentials: "omit" };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  // The live session's polls abort a fetch that stops answering; the signal
  // rides through so the request is really cancelled, not just abandoned.
  if (callOpts && callOpts.signal) opts.signal = callOpts.signal;
  else if (method === "GET") opts.signal = AbortSignal.timeout(READ_TIMEOUT);
  const tooLong = (err) => (err && err.name === "TimeoutError" ? new Error("The Control Center did not answer in time.") : err);
  let resp;
  try {
    resp = await fetch(path, opts);
  } catch (err) {
    if (!(err && err.name === "AbortError")) heard(false);
    throw tooLong(err);
  }
  let data = null;
  try {
    data = await resp.json();
  } catch (err) {
    // Headers alone are no answer: a body that never comes, or breaks off, is
    // silence too. A body that is there and is no JSON is an answer.
    if (!(err instanceof SyntaxError)) {
      if (!(err && err.name === "AbortError")) heard(false);
      throw tooLong(err);
    }
    data = null;
  }
  heard(true);
  if (!resp.ok) {
    const err = new Error((data && data.error) || resp.statusText);
    err.status = resp.status;
    err.data = data;
    // The sign-in ended. It is said here, for every page and every timer: a
    // page that handles its own errors would stand there and go on asking.
    if (resp.status === 401 && startedApp && !ANSWERS_401.test(path)) fail(err);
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

// The notice is a toast fixed to the viewport (style.css #notice), so a save
// made at the bottom of a long page still says so (hcc-nb9k). A success leaves
// on its own; an error stays until it is dismissed.
const say = createNotifier(notice, h, 5000);

let signedOut = false;

function fail(err) {
  if (err && err.status === 401) {
    // Several calls can hear it at once: the first one puts the card up, and
    // the rest must not draw it again under what is being typed.
    if (signedOut) return;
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
  signedOut = true; // the timers wait until somebody signs in
  showSignin();
}

// removeDevice is the phone face's "Log out": a paired device does not
// end a session, it unpairs itself - the act the Devices page offers -
// and lands on the pairing card, which is the door back in.
async function removeDevice() {
  await removeOwnDevice({ h, api, say, fail }, deviceName, () => {
    session = "";
    deviceMode = false;
    deviceName = null;
    signedOut = true;
    setBare(true);
    show(signinPage({ h, api, state: { remote: true }, onReady: () => {} }));
  });
}

// --- routing ---

let refresh = null; // the current view's timer

// visit counts the addresses walked to; lastPage is the page (not the tab) of
// the last one.
let visit = 0, lastPage = "";

function route() {
  // A page reads before it draws. When the person has gone on meanwhile, it
  // neither draws over the next page nor starts its poll there.
  const mine = ++visit, here = () => mine === visit && !signedOut;
  const pageShow = (...c) => { if (here()) show(...c); };
  const pageEvery = (ms, fn) => { if (here()) every(ms, fn); };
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
  // A dialog belongs to the page that opened it: walking back with one open
  // left it standing over the next page.
  if (dialog.open) dialog.close();
  const parts = hashParts(location.hash);
  shell.setActiveNav(parts[0]);
  shell.setOpen(false);
  shell.setBreadcrumb(crumbFor(parts));
  // A new page starts at its top, not where the last one was scrolled to.
  const page = parts.slice(0, 2).join("/");
  if (page !== lastPage) window.scrollTo(0, 0);
  lastPage = page;
  resolveRoute(location.hash, {
    redirect: (hash) => location.replace(hash),
    home: () => homePage(),
    agents: () => agentsPage(),
    runs: (f, r) => jobsView({ h, api, set, show: pageShow, fail, every: pageEvery, fmtWhen, fmtDuration, fmtUsage, listTime, listTimeTip, plural, say }, f, r),
    usage: () => dashboardView({ h, api, set, show: pageShow, every: pageEvery, fail, fmtTime, fmtWhen, fmtDuration, say, remote: deviceName !== null, localPanel: deviceName ? null : localPanel }),
    // The log names every agent, host and device: it is read on the computer
    // only, and the listener refuses it to a paired device as well.
    activity: () => (deviceName ? notFoundView() : activityView({ h, api, set, show: pageShow, every: pageEvery })),
    agent: (r, j, s, t) => agentPage(r, j, s, t),
    job: (r, j) => redirectToAgent(r, j),
    harness: (n) => harnessView(n),
    runners: () => runnersView({ h, api, say, fail, show: pageShow, set, every: pageEvery, updateTo, hasUpdateButton, deviceName }),
    runner: (n, t) => runnerView({ h, api, say, fail, show: pageShow, set, every: pageEvery, fmtTime, fmtWhen, ask, plural, fmtBytes, fmtDuration, deviceName }, n, t),
    credentials: (n) => (deviceName ? deviceSetupPage("Secrets & variables", "/api/credentials", (x) => x.scheme ? x.scheme + (x.hosts && x.hosts.length ? " · " + x.hosts.join(", ") : "") : "held on the runners")
      : credentialsView({ h, api, set, show: pageShow, fail, say, badge }, n)),
    models: () => (deviceName ? deviceSetupPage("Models", "/api/providers", (x) => x.url || "")
      : modelsView({ h, api, set, show: pageShow, fail, say, badge })),
    mcpServers: () => (deviceName ? deviceSetupPage("MCP servers", "/api/mcp-servers", (x) => x.url || x.command || x.plugin || "")
      : mcpServersView({ h, api, set, show: pageShow, fail, say })),
    mcpServer: (n, t) => (deviceName ? deviceSetupPage("MCP servers", "/api/mcp-servers", (x) => x.url || x.command || x.plugin || "")
      : mcpServerPage({ h, api, set, show: pageShow, fail, say, fmtWhen }, n, t)),
    harnesses: (n, t) => (n
      ? harnessPage({ h, api, set, show: pageShow, fail, say, deviceName, crumb: (label) => shell.setBreadcrumb([{ label: "Setup" }, { label: "Harnesses", href: "#/harnesses" }, { label }]) }, n, t)
      : harnessesView({ h, api, set, show: pageShow, fail, say, deviceName })),
    network: () => (deviceName ? deviceSetupPage("Network", "/api/policies", (x) => ((x.hosts || x.egress || []).map((r) => r.host || String(r)).join(", ")))
      : networkView({ h, api, set, show: pageShow, fail, say, badge })),
    tools: (t) => toolsView({ h, api, set, show: pageShow, fail, every: pageEvery, plural, deviceName }, t),
    schedules: () => schedulesView({ h, api, set, show: pageShow, fail, say, every: pageEvery, fmtWhen, fmtWhenSecs, listTime, listTimeTip, plural }),
    sessions: (r, j) => redirectToAgent(r, j),
    devices: (t) => devicesView({ h, api, set, show: pageShow, fail, say, deviceName }, t),
    preferences: () => preferencesView({ h, api, set, show: pageShow, fail, say, deviceName }),
    settings: () => settingsView(),
    signinSettings: () => signinSettingsView({
      h, api, set, show: pageShow, fail, say,
      onSignedOut: () => { forgetSession(); signedOut = true; showSignin(); },
    }),
    notFound: notFoundView,
  });
  (bare ? bareView : view).focus();
}

// every starts the page's one poll. A page that was still loading when the
// sign-in ended, or when the person went on, must not start one afterwards.
function every(ms, fn) {
  if (signedOut) return;
  if (refresh) clearInterval(refresh);
  refresh = setInterval(() => {
    if (!document.hidden && !signedOut) fn();
  }, ms);
}

// --- jobs ---

function notFoundView() {
  show(h("div", { class: "empty" }, h("h1", {}, "Page not found"),
    h("p", { class: "muted" }, "There is no page at this address."), h("a", { class: "button primary", href: "#/agents" }, "All agents")));
}

// homeConfirm puts the gate in the shared dialog. The content is built in
// home.js, where it can be tested: risk and reasons first, the facts a
// person needs next, and the engine's remaining lines folded away. Start
// and Edit navigate away, so the dialog closes with them (hcc-bihk) -
// confirmActions owns that wiring.
function homeConfirm(c, extra) {
  set(dialog, confirmBody({ h, badge }, {
    check: c,
    name: extra.name,
    facts: extra.facts,
    ...confirmActions(() => dialog.close(), extra),
  }));
  dialog.showModal();
}

// confirmRun is the run gate the agent page asks through: the shared
// dialog holds the structured confirmation (runconfirm.js), and the
// promise answers with what the person pressed - true only for Start.
function confirmRun(check, o) {
  return new Promise((resolve) => {
    set(dialog, runConfirmBody({ h, badge }, {
      name: check.name,
      runner: o.runner,
      check,
      onYes: () => { dialog.close(); resolve(true); },
      onNo: () => { dialog.close(); resolve(false); },
    }));
    dialog.showModal();
  });
}

// homePage is the front page: one question, one box. A paired device does
// not get the question: creating and editing agents is a computer act, so
// its front page is what the device can do - watch and steer - under the
// blue box that says where the changes happen.
async function homePage() {
  const root = h("div", {});
  show(root);
  if (deviceName) {
    const page = deviceHomeView({ h, api, say, fail, fmtWhen }, { root });
    onPageLeave(shell.subscribeAgents((d) => page.set(d)));
    try {
      await page.load();
    } catch (err) {
      fail(err);
    }
    return;
  }
  const page = homeView({
    h, api, say, fail, plural, badge, fmtTime, fmtWhen,
    openConfirm: homeConfirm,
    go: (hash) => { location.hash = hash; },
    agentsNow: shell.agentsNow,
  }, { root });
  // The two cards live on the same beat as the sidebar, so they do not go
  // stale while someone is reading them or deciding what to type. The
  // RUNNERS card rides the fleet's own beat: a runner stopped after Home
  // was opened wears "stopped" without a reload.
  onPageLeave(shell.subscribeAgents((d) => page.set(d)));
  onPageLeave(shell.subscribeRunners((list) => page.setRunners(list)));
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
  const page = agentsView({
    h, api, fmtTime, fmtWhen, say, fail,
    remote: deviceName !== null, confirmRun,
    crumb: (label) => shell.setBreadcrumb([{ label: "Agents" }, { label }]),
    // A run begun from the list's row menu is the sidebar's cue too, as it
    // is from the agent page: the row wears the running word at once. The
    // poke is guaranteed: a fetch in flight gets one more pass after it.
    refreshSidebar: () => shell.refreshAgents(true),
  }, { root });
  // One fetch serves the sidebar and this page: the shell polls and hands
  // the same answer here. Two 5s polls of the same document would only
  // double the fan-out to every runner over ssh.
  onPageLeave(shell.subscribeAgents((d) => page.set((d && d.agents) || [], (d && d.errors) || {})));
  try {
    await paintThenLoad(page, shell.agentsNow());
  } catch (err) {
    fail(err);
  }
}

// agentPage is one agent's page: its newest run, or one run you linked to.
// liveAgent is the agent page on screen: a tab in the address switches its
// tab instead of mounting a second page over the first.
let liveAgent = null;

async function agentPage(harness, runner, id, tabHint) {
  if (!harness) {
    location.replace("#/agents");
    return;
  }
  // The address can name a tab: #/agent/<name>/<tab>. When a job id follows
  // the next segment, that segment is a runner even if its name is a tab word;
  // the tab itself rides after the run (TAB_IDS in agent.js says why).
  const tabId = tabForAddress(runner, Boolean(id));
  const hintTab = normalizeTab(tabHint);
  const r = tabId ? "" : (runner || "");
  const j = tabId ? "" : (id || "");
  // With a conversation mounted the tab rides in the fourth segment, so the
  // run keeps its address across a tab switch instead of the tab taking the
  // run's place (the deep link to one old run must survive).
  const tab = tabId || (TAB_IDS.includes(hintTab) ? hintTab : "conversation");
  if (liveAgent && liveAgent.harness === harness && liveAgent.root.isConnected) {
    // The dispatch above lit the parent row and dropped the agent's own: a
    // tab deep link on the page already mounted puts the light back.
    shell.setActiveNav("agents", harness);
    liveAgent.setTab(tab);
    // The address moved, and route() stopped the shared poller for every
    // hashchange before resolving it; this branch answers before the mount
    // path below starts a poll of its own. Without resuming here the page
    // on screen freezes on what it read before the address moved - a run
    // started from the page, an open-session chip clicked, back or forward
    // would leave the header, the sessions line and the budget stale until
    // a reload, while only the conversation kept streaming.
    liveAgent.resume();
    return;
  }
  const root = h("div", {});
  show(root);
  // The sidebar lights this agent's own sub-row, as the mockup has it.
  shell.setActiveNav("agents", harness);
  const page = agentView({ h, api, fail, say, badge, fmtTime, fmtWhen, fmtDuration, fmtBytes, plural, sessionView, remote: deviceName !== null, confirmRun, runDialog,
    // The turn ending is the sidebar's cue too: its agent row wears the
    // waiting word without waiting for the five-second agent poll. The poke
    // is guaranteed: a fetch in flight gets one more pass after it.
    refreshSidebar: () => shell.refreshAgents(true),
    asksChanged: () => loadApprovals(),
    // A settled page slows its poll so a finished run is not asked about
    // twice a second; a run begun from the page, or an address walked to,
    // wakes it again through this hook, or the new run is followed at the
    // slow pace.
    wake: () => { if (page.root.isConnected) follow(); } },
    { harness, runner: r, id: j, tab, root });
  onPageLeave(() => page.stop());
  liveAgent = { harness, root, setTab: page.setTab, showsAsk: page.showsAsk,
    // resume restarts the poll the way the wake hook above does, for the
    // liveAgent branch: the address moved, route() stopped the shared
    // poller, and that branch answers before the mount path starts a new
    // one. follow is defined just below and only ever runs after this
    // closure is called, the same as the wake hook's.
    resume: () => { if (root.isConnected) follow(); } };
  const tick = async () => {
    await page.load();
    pace();
  };
  // A run that is over has nothing left to watch: the page stops reading it
  // twice a second and only looks, slowly, whether the agent runs again - by
  // its schedule, from another window, or from a start this page never saw
  // answered.
  let slow = false;
  const pace = () => {
    if (!root.isConnected || !refresh || page.settled() === slow) return;
    slow = !slow;
    if (slow) every(5000, async () => { await page.look(); pace(); });
    else every(2000, tick);
  };
  const follow = () => {
    if (refresh && !slow) return;
    slow = false;
    every(2000, tick);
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
  // Who has gone on while the run was looked up is not called back to it.
  const mine = visit;
  try {
    const j = await api("GET", "/api/runners/" + encodeURIComponent(runner) + "/jobs/" + encodeURIComponent(id));
    if (mine === visit) location.replace(agentHash(j));
  } catch (err) {
    if (mine !== visit) return;
    // An empty main area is not an explanation: say which run nobody can
    // answer about, and give a way back. The page is the one message - a
    // toast on top of it would say the same thing twice.
    show(deadLink({ h }, { runner, id, root: h("div", {}) }));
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


async function harnessView(name) {
  if (deviceName) {
    // The editor is a computer act: on the phone this address - typed or
    // reached from a harness card - says so instead of offering a form
    // whose every write the remote listener refuses.
    show(computerActCard({ h }));
    return;
  }
  let template = "";
  if (!name) {
    // A name no harness has yet, so saving the template never replaces one.
    const taken = new Set(await api("GET", "/api/harnesses").then((l) => l.map((e) => e.name)).catch(() => []));
    let n = "new-agent";
    for (let i = 2; taken.has(n); i++) n = "new-agent-" + i;
    template = TEMPLATE.replace("name: NAME", "name: " + n);
  }
  return harnessEditor({ h, api, set, show, fail, say, runDialog, badge }, name, template);
}

// runDialog shows exactly what will start and needs an explicit
// confirmation; the server checks the same document again.
// saved says which page asks: the editor runs what stands in its form, an
// agent's own page what is saved; warn is a sentence that page wants read first.
async function runDialog(doc, { saved = false, warn = "" } = {}) {
  let c;
  let runners;
  try {
    [c, runners] = await Promise.all([api("POST", "/api/check", { yaml: doc }), api("GET", "/api/runners")]);
  } catch (err) {
    fail(err);
    return;
  }
  if (!c.valid) {
    say("Fix the agent first.", true);
    return;
  }
  // The form's "Runs on" already says where this goes: the dialog names
  // that runner instead of asking again, and when no reachable runner is
  // the one the form names, it says so and points back at the form instead
  // of offering a picker. Where two fit, which one is the person's to say:
  // taking the first would be a guess nobody sees.
  const fits = runners.filter((r) => fitsRunner(c.target, r) && !r.status.killed);
  let matched = fits[0];
  if (fits.length > 1) {
    const pick = await askChoice("Which runner should run " + c.name + "?",
      [...fits.map((r, i) => ({ label: r.name, primary: i === 0 })), { label: "Cancel" }],
      "Each of these can run it; it goes on the one you pick.");
    matched = fits.find((r) => r.name === pick);
    if (!matched) return;
  }
  // Copying the harness's credentials to a server may need sudo there.
  const pw = h("input", { type: "password", autocomplete: "off" });
  const pwBox = h("div", { class: "notice-box", hidden: true }, h("p", {}, ""), h("label", {}, "Your password on the runner's server", pw));
  const onYes = async () => {
    const btn = dialog.querySelector(".run-actions button.primary");
    if (btn) btn.disabled = true;
    try {
      const body = { runner: matched.name, yaml: doc, confirmed: true };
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
      if (btn) btn.disabled = false;
      if (err.data && err.data.needPassword) {
        pwBox.hidden = false;
        pwBox.querySelector("p").textContent = "Its credentials are copied to the runner first: " + err.message + ". It is used for this copy only and is not stored.";
        pw.focus();
        return;
      }
      say(err.message, true);
      dialog.close();
    }
  };
  set(dialog, runConfirmBody({ h, badge }, {
    name: c.name,
    runner: matched ? matched.name : c.target,
    check: c,
    yesLabel: c.trigger === "loop" ? "Start loop" : c.trigger ? "Add schedule" : "Start",
    // What the code does today, stated plainly: the form's version is what
    // is checked and started, saved or not.
    note: saved ? "" : "Runs the version in this form, saved or not.",
    noRunner: matched ? null : {
      text: runners.some((r) => fitsRunner(c.target, r))
        ? "The runner this agent names (\"" + c.target + "\") refuses new jobs after Stop all."
        : "No reachable runner is the one this agent names (\"" + c.target + "\").",
      linkText: "Fix it in the form",
      href: "#/harness/" + encodeURIComponent(c.name),
    },
    extra: h("div", {},
      warn && h("div", { class: "warn-box" }, warn),
      c.trigger && h("div", { class: "warn-box" }, c.trigger === "schedule"
        ? "This adds a schedule: the runner starts it again and again on its own, without asking you, until you pause or delete it."
        : "This adds a loop: the runner starts it several times in a row on its own, without asking you."),
      pwBox),
    onYes,
    onNo: () => dialog.close(),
  }));
  dialog.showModal();
}

// --- approvals (shown on every page) ---

async function loadApprovals() {
  let data;
  try {
    data = await api("GET", "/api/approvals");
  } catch {
    return; // the views report connection problems
  }
  // An approval that waits is news while the page is open, in front or
  // behind: the diff runs before the hidden gate below, so a notice is
  // not lost while the tab is in the background. What was already waiting
  // when the page opened is history, not news.
  if (!approvalsSeeded) {
    approvalsSeeded = true;
    seedSeen((data.approvals || []).map(approvalKey));
  }
  for (const a of unseenApprovals(data.approvals)) {
    if (!noticeWanted("needs_you")) continue;
    if (!claim(approvalKey(a))) continue;
    deliverNotice("An agent needs you",
      a.harness + " asks to: " + (a.actions || []).join(", "),
      "#/job/" + encodeURIComponent(a.runner) + "/" + encodeURIComponent(a.jobId),
      say);
  }
  if (document.hidden) return;
  const dec = await api("GET", "/api/approvals/decisions").catch(() => ({ decisions: [] }));
  // The three most recent decisions ride along, so "who answered that,
  // and why" reads here too and not only on the agent's own page.
  const done = (dec.decisions || []).slice(-3).reverse();
  if (deviceMode) {
    set(approvalsBox, ...phoneApprovals(data.approvals, done));
    return;
  }
  // An agent's page asks its own question; the same one twice on a page
  // reads like two.
  const away = data.approvals.filter((a) => !(liveAgent && liveAgent.root.isConnected && liveAgent.showsAsk(a.id)));
  set(approvalsBox, ...away.map(approvalCard), ...done.map(decidedLine));
  approvalsBox.hidden = away.length === 0;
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
// The approvals that were already waiting when the page opened are
// history; the first look seeds them and says nothing.
let approvalsSeeded = false;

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
    }, first.harness + ": " + (away.length === 1 ? "1 approval waits" : away.length + " approvals wait") + " — Open"));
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
    (d.reason ? " — " + d.reason : ""));
}

function approvalCard(a) {
  const path = "/api/runners/" + encodeURIComponent(a.runner) + "/approvals/" + encodeURIComponent(a.id);
  const decide = (approve) => async () => {
    if (!(await ask(approvalQuestion(a, approve)))) return;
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
      ". Refused automatically at " + fmtWhen(a.expires) + " unless you decide."),
    h("div", { class: "actions" },
      h("button", { class: "primary", onclick: decide(true) }, "Approve"),
      h("button", { class: "danger", onclick: decide(false) }, "Deny")));
}

// --- kill switch ---

// fleetMoved tells what is on screen that the runners refuse or accept jobs
// now. An agent's page whose run is over has stopped asking: without this its
// Run now stayed dead after Resume all, and alive after Stop all.
function fleetMoved() {
  shell.refreshRunners();
  if (liveAgent && liveAgent.root.isConnected) liveAgent.resume();
}

// killEverything is the kill switch: the top bar's button and the narrow
// screen's button both come here.
async function killEverything() {
  if (!(await ask("Stop every job on every runner, pause every schedule, and refuse new jobs? Resume all brings everything back in one step."))) return;
  try {
    const res = await api("POST", "/api/kill");
    const failed = res.filter((r) => r.error);
    if (failed.length) {
      say("Could NOT reach: " + failed.map((r) => r.name + " (" + r.error + ")").join(", ") + ". Jobs there may still run.", true);
    } else {
      say("Every runner is stopping its jobs and refusing new ones. Resume all brings everything back in one step.");
    }
  } catch (err) {
    fail(err);
  }
  fleetMoved();
}

// resumeAll is the way back: the top bar's Resume all and the banner's
// Accept jobs again both come here. It reads the fleet fresh, names in one
// dialog what comes back (runners, and the schedules Stop all paused,
// behind one checkbox that is on by default), and then resumes everything
// in parallel. A runner the Control Center could not reach is remembered
// there and accepts jobs the next time it answers - the dialog says so
// before the press, not after.
async function resumeAll() {
  let runners = [];
  try {
    runners = (await api("GET", "/api/runners")) || [];
  } catch (err) {
    fail(err);
    return;
  }
  let scheds = [];
  try {
    const d = await api("GET", "/api/schedules");
    scheds = (d && d.schedules) || [];
  } catch {
    // The schedules read failed: the checkbox then offers nothing, and
    // the runners still resume. The next read fills the list in again.
  }
  const killed = runners.filter((r) => r && r.status && r.status.killed);
  const down = runners.filter((r) => r && r.error && !r.status);
  const marked = scheds.filter((s) => s && s.pausedBy === "stop-all" && s.state === "paused");
  if (!killed.length && !down.length) {
    say("No runner is stopped.");
    shell.refreshRunners();
    return;
  }
  const withSchedules = await resumeDialog(killed, down, marked);
  if (withSchedules === null) return; // Cancel
  try {
    const res = await api("POST", "/api/resume" + (withSchedules ? "" : "?schedules=false"));
    const list = Array.isArray(res) ? res : [];
    const okN = list.filter((r) => !r.error).length;
    const schedN = list.reduce((a, r) => a + (r.schedules || 0), 0);
    const failed = list.filter((r) => r.error);
    const parts = [];
    if (okN) {
      parts.push(okN + (okN === 1 ? " runner accepts" : " runners accept") + " jobs again" +
        (schedN ? " · " + schedN + (schedN === 1 ? " schedule resumed" : " schedules resumed") : ""));
    }
    if (failed.length) {
      parts.push("Could NOT reach: " + failed.map((r) => r.runner + " (" + r.error + ")").join(", ") +
        " — they accept jobs again when they answer");
    }
    say(parts.join(". ") + ".", failed.length > 0);
  } catch (err) {
    fail(err);
  }
  fleetMoved();
}

// resumeDialog is Resume all's one question: what comes back, the
// schedules behind a checkbox that is on by default, and the way through
// a keyboard takes being the way back. The body is ask.js's resumeAllBody
// (shared look, testable); this only mounts it and resolves. It resolves
// to true (resume the schedules too), false (runners only) or null for
// Cancel.
function resumeDialog(killed, down, marked) {
  return new Promise((resolve) => {
    set(dialog, resumeAllBody({ h }, {
      killed: killed.map((r) => r.name),
      down: down.map((r) => r.name),
      marked,
      onYes: (withSchedules) => { dialog.close(); resolve(withSchedules); },
      onNo: () => { dialog.close(); resolve(null); },
    }));
    dialog.showModal();
  });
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
  ["agents", "Agent files", "The saved definitions of your agents: prompt, model, permissions, budget."],
  ["runs", "All runs", "Every run on every runner, newest first — the plain table, for when something is odd."],
  ["devices", "Devices", "Let your phone or another machine reach this Control Center over your own network."],
];

// deviceSetupPage is a Setup page on a paired device: the list it holds,
// read-only (names and addresses, never a secret), under the one blue box
// that says where the change happens. The remote listener answers these
// reads and refuses every write, so the page wears no button that would
// fail and no dashed refusal of its own.
async function deviceSetupPage(title, path, extra) {
  const root = h("div", {});
  show(root);
  let rows = [];
  let failed = false;
  try {
    const d = await api("GET", path);
    const list = Array.isArray(d) ? d : (d && (d.providers || d.policies || d.credentials || d.servers)) || [];
    rows = list.map((x) => (typeof x === "string" ? { name: x } : x));
  } catch {
    failed = true;
  }
  set(root,
    h("h1", {}, title),
    h("div", { class: "info-box" },
      h("span", {}, "Changes are made on the computer the Control Center runs on.")),
    failed
      ? h("p", { class: "muted" }, "The list could not be read.")
      : rows.length === 0
        ? h("p", { class: "muted" }, "Nothing is set up yet.")
        : h("div", { class: "card" }, ...rows.map((x) => h("div", { class: "home-runner-row" },
          h("span", { class: "home-runner-name" }, x.name || String(x)),
          h("span", { class: "muted" }, extra(x))))));
}

function settingsView() {
  if (deviceName) {
    const pages = SETTINGS_PAGE.filter(([route]) => ["devices", "runs"].includes(route));
    show(h("div", {},
      h("h1", {}, "Settings"),
      h("p", { class: "muted" }, "Runners, connections, network, secrets and agent files are managed on your computer."),
      h("div", { class: "cards" }, ...pages.map(([route, title, why]) =>
        h("a", { class: "card setting", href: "#/" + route }, h("b", {}, title), h("span", { class: "muted" }, why))))));
    return;
  }
  show(h("div", {},
    h("h1", {}, "Settings"),
    h("p", { class: "muted" }, "Everything advanced lives here. The pages above the sidebar are the everyday ones."),
    h("div", { class: "cards" },
      h("a", { class: "card setting", href: "#/signin-settings" },
        h("b", {}, "Password & sessions"),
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

// resumeApp brings the page back after a sign-in that ended while the app ran:
// its timers and its shell are still there and only waited.
async function resumeApp() {
  if (!session || !bare) return;
  setBare(false);
  await loadPrefs(api);
  route();
  loadApprovals();
  shell.refreshAgents();
  shell.refreshRunners();
}

// startApp mounts the real UI: the hash listener, the shared polls. The
// "choose a password" step and the sign-in card come back here when
// they are done - a signed-in browser that was waiting behind the card
// starts then, once.
async function startApp() {
  if (startedApp) return resumeApp();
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
    // The shell's account button becomes the device's own word now that
    // we know which face this is.
    shell.setAccountLabel(true);
  }
  // Signed out while a page listened (a 401, a logout): the listener
  // goes with the shell, and comes back here.
  if (bare) {
    window.removeEventListener("hashchange", route);
    setBare(false);
  }
  // The preferences arrive now, once the session is read: every face
  // wears the owner's document, the phone included. A bare address then
  // opens where the owner said; an address that names a page is respected.
  await loadPrefs(api);
  const startPage = getPrefs().startPage;
  if (startPage !== "home" && (!location.hash || location.hash === "#" || location.hash === "#/")) {
    location.replace("#/" + startPage);
  }
  // The foot's name and version arrive now, once the session is read: at
  // mount the shell does not know whether this face is signed in.
  shell.startFoot();
  window.addEventListener("hashchange", route);
  route();
  loadApprovals();
  // The approvals beat runs whether the tab is in front or behind: the
  // page renders only while it is visible, but a notice that waits for a
  // visible tab is a notice the person never hears.
  setInterval(() => {
    if (signedOut) return;
    loadApprovals();
  }, 3000);
  // The runs the owner wants to hear about. /api/jobs fans out to every
  // runner, so this look is slow, and only while the owner picked the
  // events; a tab in the background is exactly when the OS notice speaks.
  const seenJobs = new Map();
  let jobsSeeded = false;
  setInterval(async () => {
    if (signedOut) return;
    const n = getPrefs().notifications;
    if (!n || n.enabled !== true) return;
    if (!(n.events || []).some((e) => e === "run_failed" || e === "run_finished")) return;
    let data;
    try {
      data = await api("GET", "/api/jobs");
    } catch {
      return;
    }
    if (!jobsSeeded) {
      // The first look is the world as it stands: history, not news.
      jobsSeeded = true;
      for (const j of data.jobs || []) seenJobs.set(j.id, j.state);
      return;
    }
    for (const news of jobNews(seenJobs, data.jobs)) {
      if (!noticeWanted(news.kind)) continue;
      if (!claim("run:" + news.job.id)) continue;
      deliverNotice(news.kind === "run_failed" ? "A run failed" : "A run finished",
        news.job.harness + (news.job.runner ? " on " + news.job.runner : "") + ".",
        news.job.runner
          ? "#/job/" + encodeURIComponent(news.job.runner) + "/" + encodeURIComponent(news.job.id)
          : "",
        say);
    }
  }, 20000);
  // The sidebar's agents area is the shell's own business: it fills now and
  // refreshes on its own beat, apart from whatever timer the page runs.
  // The kill switch's two faces ride the same beat: the banner and the top
  // bar's button follow the fleet without any page having to ask.
  shell.refreshAgents();
  shell.refreshRunners();
  setInterval(() => {
    if (signedOut || document.hidden) return;
    shell.refreshAgents();
    shell.refreshRunners();
  }, 5000);
}

// The last document this browser saw is worn at once, so the first paint
// is already in the owner's format; startApp's load replaces it with the
// server's answer when the session is read.
readCache();

start();
