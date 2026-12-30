// prefs.js - the display preferences: how every page writes times, dates,
// numbers and lists. The Control Center stores them per owner (the
// Preferences page edits them); this module is where the pages read them.
//
// A module of its own so format.js can import it without the app, and a
// test can load both: the formatters are the only readers, and the rules
// here are the rules the server enforces, kept in step with it.
//
// The last document a browser saw is kept in localStorage so the first
// paint after a reload wears the settings, not the defaults; the server's
// answer replaces it at start, and every face signed in to this Control
// Center wears the same document. The cache is only a cache: nothing here
// trusts it. A corrupted entry is sanitized field by field, and anything
// unreadable falls back to the defaults.

const KEY = "hcc-prefs";

// DEFAULTS is what every page wears until the owner chooses otherwise -
// the same defaults the Control Center fills a fresh document with.
export const DEFAULTS = {
  timeFormat: "auto",
  dateFormat: "auto",
  timeZone: "browser",
  numberFormat: "auto",
  timesInLists: "relative",
  theme: "system",
  rowsPerPage: 25,
  startPage: "home",
  notifications: { enabled: false, events: [] },
};

// The lists the server allows, repeated here so a corrupted cache cannot
// put a value on the page that no formatter knows how to read.
const TIME_FORMATS = ["auto", "24h", "12h"];
const DATE_FORMATS = ["auto", "dmy", "iso", "mdy"];
const NUMBER_FORMATS = ["auto", "en", "de"];
const TIMES_IN_LISTS = ["relative", "exact"];
const THEMES = ["system", "light", "dark"];
const START_PAGES = ["home", "agents", "runs", "dashboard"];
const ROWS = [10, 25, 50, 100];
const EVENTS = ["needs_you", "run_failed", "run_finished"];

let current = defaults();
let rev = 0;
const subs = [];

function defaults() {
  return { ...DEFAULTS, notifications: { ...DEFAULTS.notifications, events: [] } };
}

// zoneOk answers whether a time zone can be handed to Intl: "browser"
// needs no zone, and a name has to be one Intl accepts - a corrupted cache
// must not be able to make every clock throw.
function zoneOk(z) {
  if (z === "browser" || z === "UTC") return true;
  if (typeof z !== "string" || z === "" || z.length > 64) return false;
  try {
    new Intl.DateTimeFormat(undefined, { timeZone: z });
    return true;
  } catch {
    return false;
  }
}

// sanitize answers the document as this module can wear it: every field
// inside its list, the zone one Intl accepts, the rows one of the choices.
// Anything else falls back to its default, field by field.
function sanitize(doc) {
  const out = defaults();
  if (!doc || typeof doc !== "object") return out;
  if (TIME_FORMATS.includes(doc.timeFormat)) out.timeFormat = doc.timeFormat;
  if (DATE_FORMATS.includes(doc.dateFormat)) out.dateFormat = doc.dateFormat;
  if (zoneOk(doc.timeZone)) out.timeZone = doc.timeZone;
  if (NUMBER_FORMATS.includes(doc.numberFormat)) out.numberFormat = doc.numberFormat;
  if (TIMES_IN_LISTS.includes(doc.timesInLists)) out.timesInLists = doc.timesInLists;
  if (THEMES.includes(doc.theme)) out.theme = doc.theme;
  if (ROWS.includes(doc.rowsPerPage)) out.rowsPerPage = doc.rowsPerPage;
  if (START_PAGES.includes(doc.startPage)) out.startPage = doc.startPage;
  const n = doc.notifications;
  if (n && typeof n === "object") {
    out.notifications.enabled = n.enabled === true;
    if (Array.isArray(n.events)) {
      out.notifications.events = n.events.filter((e) => EVENTS.includes(e));
    }
  }
  return out;
}

function loadCache() {
  try {
    const raw = localStorage.getItem(KEY);
    if (!raw) return null;
    return JSON.parse(raw);
  } catch {
    return null;
  }
}

function saveCache(p) {
  try {
    localStorage.setItem(KEY, JSON.stringify(p));
  } catch { /* private mode, or no storage: the cache is only a cache */ }
}

// readCache wears the last document this browser saw, so the first paint
// after a reload is already in the owner's format, and tells the
// subscribers (the theme) so they paint it too. app.js calls it at start,
// before the server's answer arrives; a test that never calls it wears the
// defaults and never touches storage.
export function readCache() {
  let doc = loadCache();
  if (!doc) {
    // The theme used to live under its own key. A browser that chose one
    // before preferences existed keeps that choice until the server's
    // answer replaces it.
    try {
      const old = localStorage.getItem("hcc-theme");
      if (old === "light") doc = { theme: "light" };
      else if (old === "graphite") doc = { theme: "dark" };
    } catch { /* private mode */ }
  }
  if (doc) current = sanitize(doc);
  for (const fn of subs.slice()) fn(current);
  return current;
}

// applyPrefs wears the document the server answered (or a page's own),
// caches it, and tells the subscribers: the theme re-applies itself, and
// a page that wears a time can repaint. The revision rides along: it is
// what the next write has to carry.
export function applyPrefs(doc) {
  current = sanitize(doc);
  if (doc && typeof doc.rev === "number") rev = doc.rev;
  saveCache(current);
  for (const fn of subs.slice()) fn(current);
  return current;
}

// getPrefs answers the document the pages read now.
export function getPrefs() {
  return current;
}

// withPrefs runs fn against a document without wearing it: the example
// line on the Preferences page shows a format the owner has not saved
// yet, and nothing else may see it - no cache, no subscribers, no rev.
export function withPrefs(doc, fn) {
  const prev = current;
  current = sanitize(doc);
  try {
    return fn();
  } finally {
    current = prev;
  }
}

// getRev answers the revision the last read or write carried: the number
// the next write has to send, or the server refuses it with 409.
export function getRev() {
  return rev;
}

// subscribePrefs runs fn whenever the document changes; it answers the
// way off.
export function subscribePrefs(fn) {
  subs.push(fn);
  return () => {
    const i = subs.indexOf(fn);
    if (i >= 0) subs.splice(i, 1);
  };
}

// loadPrefs reads the document from the Control Center and wears it. A
// face that cannot reach the server keeps the cache (or the defaults):
// the preferences are a comfort, never a gate.
export async function loadPrefs(api) {
  try {
    const doc = await api("GET", "/api/preferences");
    rev = typeof doc.rev === "number" ? doc.rev : 0;
    applyPrefs(doc);
  } catch {
    // the cache or the defaults stand until the next load
  }
}

// savePrefs stores a change: change(current) answers the whole document
// to store, because a write replaces the document whole. The write carries
// the rev the last read answered; when another face wrote first - the
// server refuses the stale write with 409 - the change is re-applied to
// the fresh document and the write is repeated once. A second refusal is
// an error: the page shows it, and the next read wears what the server
// holds.
export async function savePrefs(change, api) {
  const attempt = async () => {
    const next = change(getPrefs());
    const rec = await api("PUT", "/api/preferences", { rev: getRev(), ...next });
    rev = typeof rec.rev === "number" ? rec.rev : rev + 1;
    applyPrefs(rec);
    return rec;
  };
  try {
    return await attempt();
  } catch (err) {
    if (!err || err.status !== 409) throw err;
    const fresh = await api("GET", "/api/preferences");
    rev = typeof fresh.rev === "number" ? fresh.rev : rev;
    applyPrefs(fresh);
    return await attempt();
  }
}