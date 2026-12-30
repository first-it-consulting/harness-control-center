// notify.js - desktop notices: the browser's own Notification windows,
// worn only when the owner turned desktop notices on, picked the event,
// and the browser granted the permission. Nothing here decides what is
// news: the pages hand over the diff (the approvals that wait, the runs
// whose state changed), and this module says whether that news is news
// this face wears, remembers it so no second tab or reload says it again,
// and shows it the way the moment asks for.
//
// The moment decides the face: the person not looking at this tab - the
// tab hidden, or the window without focus - gets the OS window, which is
// the whole point of a desktop notice; the page in front gets the page's
// own toast, which needs no permission and no window manager.
//
// The events are the three the Preferences page offers: an agent needs
// you, a run fails, a run finishes.

import { getPrefs } from "./prefs.js";

// The seen set lives in localStorage, not in the page: a notice said once
// is not said again after a reload, and the cap keeps a long-lived key
// from growing without end. An event said once is history everywhere.
const SEEN_KEY = "hcc-noticed";
const SEEN_CAP = 200;

let seen = loadSeen();

// Another tab that claimed an event tells its neighbours, and a tab that
// missed the message still learns from the storage event the write fires:
// between the two, one event is said by one tab.
let channel = null;
try {
  if (typeof BroadcastChannel === "function") {
    channel = new BroadcastChannel("hcc-notices");
    channel.onmessage = (ev) => {
      const id = ev.data && ev.data.id;
      if (typeof id === "string" && !seen.has(id)) seen.add(id);
    };
  }
} catch {
  channel = null;
}
// Node's channels hold the event loop open, and a test that has finished
// its assertions would hang on one; unref lets the process end. Browsers
// have no unref and need none: there the channel rides the page.
if (channel && typeof channel.unref === "function") channel.unref();
try {
  if (typeof window !== "undefined" && typeof window.addEventListener === "function") {
    window.addEventListener("storage", (ev) => {
      if (ev && ev.key === SEEN_KEY) seen = loadSeen();
    });
  }
} catch {
  // No window to listen on: the seen set stands alone, and the cap and
  // the claims still hold for this tab.
}

function loadSeen() {
  try {
    const raw = localStorage.getItem(SEEN_KEY);
    const list = raw ? JSON.parse(raw) : [];
    return new Set(Array.isArray(list) ? list.filter((x) => typeof x === "string") : []);
  } catch {
    return new Set();
  }
}

function saveSeen() {
  try {
    localStorage.setItem(SEEN_KEY, JSON.stringify([...seen].slice(-SEEN_CAP)));
  } catch { /* private mode: the set stands for this page only */ }
}

// noticeWanted answers whether this face wears notices for the event: the
// switch on, the event picked, and the browser's permission granted. The
// switch starts off and the permission is asked when it goes on, so a
// fresh install wears nothing until the owner says so.
export function noticeWanted(event) {
  const n = getPrefs().notifications;
  if (!n || n.enabled !== true) return false;
  if (!Array.isArray(n.events) || !n.events.includes(event)) return false;
  return typeof Notification !== "undefined" && Notification.permission === "granted";
}

// claim answers whether this tab may handle the event: not one this tab
// or another already handled, before a reload or beside it. The claim is
// remembered in the shared set and told to the neighbours.
export function claim(id) {
  if (seen.has(id)) return false;
  seen.add(id);
  saveSeen();
  if (channel) {
    try { channel.postMessage({ id }); } catch { /* a closed channel: the storage event covers */ }
  }
  return true;
}

// seedSeen remembers what was already waiting when the page opened:
// history, not news.
export function seedSeen(ids) {
  for (const id of ids || []) {
    if (id && !seen.has(id)) seen.add(id);
  }
  saveSeen();
}

// approvalKey is the seen set's word for an approval: the kind and the
// id, so an approval and a run can never claim each other's place.
export function approvalKey(a) {
  return "approval:" + (a && a.id ? a.id : "");
}

// unseenApprovals answers the approvals the seen set does not hold, and
// leaves the claiming to claim(): the page decides, then claims.
export function unseenApprovals(approvals) {
  return (approvals || []).filter((a) => a && a.id && !seen.has(approvalKey(a)));
}

// jobNews answers the runs whose state changed into news: a run that
// failed, a run that finished. The seen map holds the state each job was
// last known in; a job first seen in its end state is history, not news,
// and a run still going is neither.
export function jobNews(seenStates, jobs) {
  const out = [];
  for (const j of jobs || []) {
    if (!j || !j.id) continue;
    const was = seenStates.get(j.id);
    seenStates.set(j.id, j.state);
    if (was === undefined || was === j.state) continue;
    if (j.state === "failed") out.push({ kind: "run_failed", job: j });
    else if (j.state === "succeeded") out.push({ kind: "run_finished", job: j });
  }
  return out;
}

// faceHidden answers whether the person is not looking at this tab: the
// tab hidden, or the window without focus. The OS window is for exactly
// that moment.
export function faceHidden() {
  if (typeof document === "undefined") return false;
  if (document.visibilityState === "hidden") return true;
  return typeof document.hasFocus === "function" && document.hasFocus() === false;
}

// showNotice puts the OS window up and answers whether it did. Clicking
// it brings the tab back and opens what the news is about. A browser
// without the API, or without the permission, gets nothing and no crash.
export function showNotice(title, body, href) {
  if (typeof Notification === "undefined" || Notification.permission !== "granted") return false;
  try {
    const n = new Notification(title, { body: body });
    n.onclick = () => {
      try { window.focus(); } catch { /* the window may refuse; the hash still rides */ }
      if (href) location.hash = href;
    };
    return true;
  } catch {
    return false;
  }
}

// deliverNotice shows the news the way the moment asks for: the OS window
// when the person is not looking at this tab, the page's toast when they
// are. It answers what it did - "notice", "toast", or "" when the browser
// would show nothing at all.
export function deliverNotice(title, body, href, say) {
  if (faceHidden()) {
    return showNotice(title, body, href) ? "notice" : "";
  }
  if (typeof say === "function") {
    say(title + " — " + body);
    return "toast";
  }
  return "";
}