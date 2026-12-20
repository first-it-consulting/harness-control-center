// preferences.js - the Preferences page: how every page writes times,
// dates, numbers and lists, in the owner's own words and formats.
//
// The page is a draft over the stored document: the controls wear the
// draft, the example line under the head shows it live (through
// withPrefs, so nothing else sees an unsaved choice), and the save bar
// stores the whole document through the rev guard - a write another face
// made first is read over and the change repeated once. The safety
// confirmations (Stop all, unattended loops, secrets) are deliberately
// not here: they are not preferences, they are the guardrails.

import { card, pageHeader, saveBar } from "./components.js";
import { applyPrefs, getPrefs, getRev, savePrefs, withPrefs } from "./prefs.js";
import { fmtDate, fmtNumber, fmtTime } from "./format.js";

// The choices, in the order and the words the page wears them. The three
// date formats are the renderings they promise: 19.12.2026, 2026-12-19
// and Dec 19, 2026.
const TIME_FORMATS = [["auto", "Automatic"], ["24h", "24-hour"], ["12h", "12-hour"]];
const DATE_FORMATS = [["auto", "Automatic"], ["dmy", "19.12.2026"], ["iso", "2026-12-19"], ["mdy", "Dec 19, 2026"]];
const NUMBER_FORMATS = [["auto", "Automatic"], ["en", "1,234.5"], ["de", "1.234,5"]];
const TIMES_IN_LISTS = [["relative", "Relative (\"2 h ago\")"], ["exact", "Exact"]];
const THEMES = [["system", "Follow system"], ["light", "Light"], ["dark", "Dark"]];
const ROWS = [10, 25, 50, 100];
const START_PAGES = [["home", "Home"], ["agents", "Agents"], ["runs", "Runs"], ["dashboard", "Dashboard"]];
const EVENTS = [["needs_you", "An agent needs you"], ["run_failed", "A run fails"], ["run_finished", "A run finishes"]];

export async function preferencesView(ui) {
  const { h, api, set, show, fail } = ui;
  const head = pageHeader(h, "Preferences",
    "How every page writes times, dates, numbers and lists. The choice is kept on this Control Center, so every device signed in to it uses the same settings.");
  const root = h("section", { class: "prefs-root" });
  show(root);
  set(root, head, h("p", { class: "muted" }, "Loading…"));
  let saved;
  try {
    saved = await api("GET", "/api/preferences");
  } catch (err) {
    fail(err);
    return;
  }
  // The document the page read is worn by the store too: its rev is what
  // the first save has to carry, and the pages behind this one should not
  // keep wearing an older document than the server holds.
  applyPrefs(saved);
  render(ui, root, head, saved);
}

// fields is the document as the page wears it: the stored fields, nothing
// else (the rev rides separately, and a save carries it).
function fields(doc) {
  const n = (doc && doc.notifications) || {};
  return {
    timeFormat: doc.timeFormat,
    dateFormat: doc.dateFormat,
    timeZone: doc.timeZone,
    numberFormat: doc.numberFormat,
    timesInLists: doc.timesInLists,
    theme: doc.theme,
    rowsPerPage: doc.rowsPerPage,
    startPage: doc.startPage,
    notifications: {
      enabled: n.enabled === true,
      events: Array.isArray(n.events) ? n.events.slice() : [],
    },
  };
}

// row is one setting: the label with its explanation under it at the
// left, the control at the right - the settings rows the runner's own
// settings wear. The control normally wears the .field-val box the way
// an input does; a control that is no single box (the zone column, the
// notices switch) goes in bare with bare.
function row(h, label, why, control, bare) {
  return h("div", { class: "field" },
    h("label", {}, label, why ? h("small", {}, why) : null),
    bare ? control : h("div", { class: "field-val" }, control));
}

function select(h, label, value, choices, onPick) {
  const sel = h("select", { "aria-label": label },
    choices.map(([v, text]) => h("option", { value: String(v) }, text)));
  sel.value = String(value);
  sel.addEventListener("change", () => onPick(sel.value));
  return sel;
}

// zonePicker is the time zone choice: the browser's own, UTC, and every
// zone the browser knows, with a filter box over the list - a scroll of
// hundreds is not a list.
function zonePicker(h, value, onPick) {
  const known = typeof Intl !== "undefined" && typeof Intl.supportedValuesOf === "function"
    ? Intl.supportedValuesOf("timeZone") : [];
  const all = ["browser", "UTC", ...known.filter((z) => z !== "UTC" && z !== "browser")];
  const label = (z) => (z === "browser" ? "Browser (this device)" : z);
  const sel = h("select", { "aria-label": "Time zone" },
    all.map((z) => h("option", { value: z }, label(z))));
  sel.value = all.includes(value) ? value : "browser";
  const filter = h("input", { type: "search", placeholder: "Filter time zones", "aria-label": "Filter time zones" });
  filter.addEventListener("input", () => {
    const q = filter.value.trim().toLowerCase();
    const shown = q === "" ? all : all.filter((z) => z.toLowerCase().includes(q));
    const keep = sel.value;
    sel.replaceChildren(...shown.map((z) => h("option", { value: z }, label(z))));
    if (shown.includes(keep)) sel.value = keep;
  });
  sel.addEventListener("change", () => onPick(sel.value));
  return h("div", { class: "zone-pick" }, filter, sel);
}

function render(ui, root, head, saved) {
  const { h, api, set, say } = ui;
  // The draft is what the controls wear; savedDoc is what Discard puts
  // back and what a save has just stored.
  let draft = fields(saved);
  let savedDoc = saved;

  const example = h("p", { class: "muted prefs-example" });
  const paintExample = () => {
    const now = new Date().toISOString();
    set(example, "Now: ", withPrefs(draft, () =>
      fmtTime(now) + "  ·  " + fmtDate(now) + "  ·  " + fmtNumber(1234.5)));
  };

  const pick = (field, conv) => (v) => {
    draft = { ...draft, [field]: conv ? conv(v) : v };
    dirty();
  };
  const dirty = () => {
    paintExample();
    bar.setDirty(true);
  };

  const times = card(h, "Times and dates",
    row(h, "Time format", "The clock on every page.",
      select(h, "Time format", draft.timeFormat, TIME_FORMATS, pick("timeFormat"))),
    row(h, "Date format", "How a day is written.",
      select(h, "Date format", draft.dateFormat, DATE_FORMATS, pick("dateFormat"))),
    row(h, "Time zone", "The zone the clock and the calendar wear.",
      zonePicker(h, draft.timeZone, pick("timeZone")), true),
    row(h, "Number format", "How numbers are grouped.",
      select(h, "Number format", draft.numberFormat, NUMBER_FORMATS, pick("numberFormat"))),
    row(h, "Times in lists", "Relative (\"2 h ago\") or the exact moment.",
      select(h, "Times in lists", draft.timesInLists, TIMES_IN_LISTS, pick("timesInLists"))));

  const page = card(h, "The page",
    row(h, "Theme", "The menu's Dark mode switch stays a shortcut to it.",
      select(h, "Theme", draft.theme, THEMES, pick("theme"))),
    row(h, "Rows per page", "The default for every list; a list's own picker overrides it.",
      select(h, "Rows per page", draft.rowsPerPage, ROWS.map((n) => [n, String(n)]), pick("rowsPerPage", Number))),
    row(h, "Start page", "Where a bare address opens after you sign in.",
      select(h, "Start page", draft.startPage, START_PAGES, pick("startPage"))));

  // Desktop notices: off until turned on, and the browser asks its own
  // permission question when the switch goes on. The events are what the
  // notices are for - and while the switch is off they are not being
  // watched, so their boxes sleep and their words dim, keeping the state
  // the person chose for when the switch wakes them again.
  const eventBoxes = {};
  const eventLabels = {};
  const syncEvents = () => {
    draft = {
      ...draft,
      notifications: {
        ...draft.notifications,
        events: EVENTS.filter(([id]) => eventBoxes[id].checked).map(([id]) => id),
      },
    };
    dirty();
  };
  const syncNoticeState = () => {
    const on = draft.notifications.enabled;
    for (const [id] of EVENTS) {
      eventBoxes[id].disabled = !on;
      eventLabels[id].className = "pref-check" + (on ? "" : " muted");
    }
  };
  const notifSwitch = h("input", { type: "checkbox", class: "switch", "aria-label": "Desktop notices" });
  notifSwitch.checked = draft.notifications.enabled;
  notifSwitch.addEventListener("change", async () => {
    if (notifSwitch.checked && !(typeof Notification !== "undefined" && Notification.permission === "granted")) {
      let granted = "denied";
      try {
        granted = typeof Notification !== "undefined" && Notification.requestPermission
          ? await Notification.requestPermission() : "denied";
      } catch {
        granted = "denied";
      }
      if (granted !== "granted") {
        notifSwitch.checked = false;
        // The browser said no: the setting stays off, whatever the switch
        // had been showing, and the boxes sleep with it.
        if (draft.notifications.enabled) {
          draft = { ...draft, notifications: { ...draft.notifications, enabled: false } };
          dirty();
        }
        say("This browser did not allow desktop notices.");
        syncNoticeState();
        return;
      }
    }
    draft = { ...draft, notifications: { ...draft.notifications, enabled: notifSwitch.checked } };
    dirty();
    syncNoticeState();
  });
  const notices = card(h, "Desktop notices",
    row(h, "Desktop notices", "The browser asks its own question when you turn this on.", notifSwitch, true),
    h("div", { class: "pref-notices" }, EVENTS.map(([id, text]) => {
      const box = h("input", { type: "checkbox", "aria-label": text });
      box.checked = draft.notifications.events.includes(id);
      box.addEventListener("change", syncEvents);
      eventBoxes[id] = box;
      const label = h("label", { class: "pref-check" }, box, h("span", {}, text));
      eventLabels[id] = label;
      return label;
    })));
  syncNoticeState();

  const bar = saveBar(h, {
    cleanNote: ui.deviceName
      ? "From a phone you watch and steer: the preferences are changed on your computer."
      : "Nothing to save yet.",
    onSave: async () => {
      try {
        const rec = await savePrefs(() => ({ ...draft }), api);
        savedDoc = rec;
        draft = fields(rec);
        bar.setSaved();
        say("Preferences saved.");
      } catch (err) {
        // The server moved on twice: the page wears what the server holds
        // now, and the person's change is theirs to repeat.
        say("The preferences could not be saved: " + err.message);
        render(ui, root, head, { rev: getRev(), ...getPrefs() });
      }
    },
    onDiscard: () => render(ui, root, head, savedDoc),
  });
  if (ui.deviceName) bar.setBlocked(true);

  // The "start with this Mac" switch lives here now, as its own card: it is
  // a live control (it POSTs on change), not a saved preference, and a
  // computer act, so a phone is not offered it.
  const form = h("form", { class: "stack" }, times, page, notices,
    ...(ui.deviceName ? [] : [keepUpCard(ui)]), bar.el);
  set(root, head, example, form);
  paintExample();
}

// keepUpCard is the "start with this Mac" switch: the Control Center as a
// login service, so a phone finds it after a reboot. It POSTs on change and
// is not part of the saved document, so it sits outside the save bar's flow.
// It wears the page's own row: the label and its description on the left,
// the same toggle switch the Desktop notices use on the right. On a system
// without a service manager the card says how that system does it instead of
// pretending, and a read that fails says so in the card, not only in a toast
// that leaves.
function keepUpCard(ui) {
  const { h, api, set, say } = ui;
  const body = h("div", {});
  const load = async () => {
    let st;
    try {
      st = await api("GET", "/api/service");
    } catch (err) {
      set(body, h("p", { class: "bad" },
        "The service could not be read: " + ((err && err.message) || err)));
      return;
    }
    if (!st.supported) {
      set(body, h("p", { class: "muted" }, "This system keeps services differently. Run \"hcc control install\" to see how."));
      return;
    }
    const box = h("input", { type: "checkbox", class: "switch", "aria-label": "Start with this Mac" });
    box.checked = st.installed;
    box.addEventListener("change", async () => {
      try {
        const next = await api("POST", "/api/service", { on: box.checked });
        say(next.installed
          ? "The Control Center now starts with this Mac."
          : "It will no longer start by itself.");
      } catch (err) {
        box.checked = !box.checked;
        say((err && err.message) || String(err), true);
      }
    });
    set(body, row(h, "Start with this Mac",
      "Starts it at login and brings it back when it crashes, so your phone finds it after a reboot. Keep the Mac awake too.",
      box, true));
  };
  set(body, h("p", { class: "muted" }, "Loading…"));
  load();
  return card(h, "This Mac", body);
}