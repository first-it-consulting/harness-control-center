// sessions.js: the signed-in-now list on Settings > Password & sessions
// (hcc item 3):
// which browsers hold a session, and the way to end any of them but this
// one. Rows are built from text only, like every node of this app; the
// ids here are the opaque ones the list carries, never a token.

import { listTable } from "./components.js";
import { fmtWhen } from "./format.js";

// stamp shows a time the way a person reads it, in the same words every
// other table wears; a session older than the list says so in words,
// once per cell, never as a dash.
const UNKNOWN = "before this list existed";
const stamp = (s) => (s && !s.startsWith("0001") ? fmtWhen(s) : UNKNOWN);

// signedInBlock is the list as the system's own tables are: browser,
// where, signed in, last seen, and the act - that stacks into cards under
// the phone width. data: { sessions: [row], current: id }; onSignOut(id)
// fires for every row but the current one; onSignOutOthers ends all of
// them but this one. The caller wears it in a card titled "Signed in now".
export function signedInBlock(ui, data, onSignOut, onSignOutOthers) {
  const { h } = ui;
  // This browser first, then the ones seen last: that is the order a person
  // looks for a stranger in. The ones without a time end the list.
  const at = (x) => (x.id === data.current ? Infinity : Date.parse(x.lastSeen) || 0);
  const sessions = (data.sessions || []).slice().sort((a, b) => (at(a) === at(b) ? 0 : at(b) > at(a) ? 1 : -1));
  const table = listTable(h, {
    columns: [
      { key: "browser", label: "Browser", render: (row) => h("b", {}, row.browser || "Unknown browser") },
      { key: "where", label: "Where", render: (row) => (row.listener === "remote" ? "the remote listener" : "this computer") },
      { key: "signed", label: "Signed in", cls: "num", render: (row) => stamp(row.createdAt) },
      { key: "seen", label: "Last seen", cls: "num", render: (row) => stamp(row.lastSeen) },
      { key: "act", label: "", cls: "cell-act", render: (row) => (row.id === data.current
        ? h("span", { class: "badge low" }, "This browser")
        : h("button", { type: "button", class: "button", onclick: () => onSignOut(row.id) }, "Sign out")) },
    ],
    rows: sessions,
    empty: "No browser holds a session.",
    chrome: false,
    bare: true,
  }).el;
  return h("div", {},
    sessions.length > 1
      ? h("p", {}, h("button", { type: "button", class: "button", onclick: onSignOutOthers }, "Sign out all others"))
      : null,
    table);
}

// pairedBlock points at the paired devices and the page that removes
// them, rather than growing a second removal flow here. The caller wears
// it in a card titled "Paired devices".
export function pairedBlock(ui, names) {
  const { h } = ui;
  return h("div", { class: "paired" },
    h("p", { class: "muted" }, (names || []).length === 0
      ? "None: this computer is the only device."
      : (names || []).join(", ") + "."),
    h("a", { href: "#/devices" }, "Manage them on the Devices page"));
}