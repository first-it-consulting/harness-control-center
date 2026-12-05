// sessions.js: the signed-in-now list on Settings > Sign-in (hcc item 3):
// which browsers hold a session, and the way to end any of them but this
// one. Rows are built from text only, like every node of this app; the
// ids here are the opaque ones the list carries, never a token.

// stamp shows a time the way a person reads it, to the minute.
const stamp = (s) => (s && !s.startsWith("0001") ? String(s).slice(0, 16).replace("T", " ") : "–");

// signedInBlock renders the list. data: { sessions: [row], current: id };
// onSignOut(id) fires for the Sign out button of every row but the
// current one, which is marked instead.
export function signedInBlock(ui, data, onSignOut) {
  const { h } = ui;
  const rows = (data.sessions || []).map((row) => h("div", { class: "signed-in-row" },
    h("b", {}, row.browser || "Unknown browser"),
    h("span", { class: "muted" },
      " — " + (row.listener === "remote" ? "the remote listener" : "this computer") +
      ", signed in " + stamp(row.createdAt) + ", last seen " + stamp(row.lastSeen)),
    row.id === data.current && h("span", { class: "badge low" }, "This browser"),
    row.id !== data.current && h("button", {
      type: "button", onclick: () => onSignOut(row.id),
    }, "Sign out")));
  return h("div", { class: "signed-in" },
    h("h2", {}, "Signed in now"),
    rows.length === 0 && h("p", { class: "muted" }, "No browser holds a session."),
    ...rows);
}

// pairedBlock points at the paired devices and the page that removes
// them, rather than growing a second removal flow here.
export function pairedBlock(ui, names) {
  const { h } = ui;
  return h("div", { class: "paired" },
    h("h2", {}, "Paired devices"),
    h("p", { class: "muted" }, (names || []).length === 0
      ? "None: this computer is the only device."
      : (names || []).join(", ") + "."),
    h("a", { href: "#/devices" }, "Manage them on the Devices page"));
}
