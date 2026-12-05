// sessions.js: the signed-in-now list on Settings > Sign-in (hcc item 3):
// which browsers hold a session, and the way to end any of them but this
// one. Rows are built from text only, like every node of this app; the
// ids here are the opaque ones the list carries, never a token.

// stamp shows a time the way a person reads it, to the minute; a session
// older than the list says so in words, once per cell, never as a dash.
const UNKNOWN = "before this list existed";
const stamp = (s) => (s && !s.startsWith("0001") ? String(s).slice(0, 16).replace("T", " ") : UNKNOWN);

// signedInBlock renders the list as a small table - browser, where,
// signed in, last seen, and the act - that stacks into cards under 600px.
// data: { sessions: [row], current: id }; onSignOut(id) fires for every
// row but the current one; onSignOutOthers ends all of them but this one.
export function signedInBlock(ui, data, onSignOut, onSignOutOthers) {
  const { h } = ui;
  const sessions = data.sessions || [];
  const rows = sessions.map((row) => h("tr", {},
    h("td", { "data-label": "Browser" }, row.browser || "Unknown browser"),
    h("td", { "data-label": "Where" }, row.listener === "remote" ? "the remote listener" : "this computer"),
    h("td", { "data-label": "Signed in" }, stamp(row.createdAt)),
    h("td", { "data-label": "Last seen" }, stamp(row.lastSeen)),
    h("td", { class: "signed-act" }, row.id === data.current
      ? h("span", { class: "badge low" }, "This browser")
      : h("button", { type: "button", class: "button", onclick: () => onSignOut(row.id) }, "Sign out"))));
  return h("div", { class: "signed-in" },
    h("h2", {}, "Signed in now"),
    sessions.length > 1 && h("p", {},
      h("button", { type: "button", class: "button", onclick: onSignOutOthers }, "Sign out all others")),
    sessions.length === 0
      ? h("p", { class: "muted" }, "No browser holds a session.")
      : h("table", { class: "signed-table" },
        h("thead", {}, h("tr", {}, ["Browser", "Where", "Signed in", "Last seen", ""].map((t) => h("th", {}, t)))),
        h("tbody", {}, ...rows)));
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
