// components.js - the shared pieces every page is built from: the page
// header, a row of stats, tabs, cards, pills, dots and the empty state.
//
// Every piece takes the page's h() first and returns an element built with
// it, so a name or an error that comes from an agent lands as text and
// never as markup. Nothing here fetches, stores or touches the document
// outside its own subtree: a page owns the wiring.

// pageHeader names the page and, when there is one, says what it is for.
export function pageHeader(h, title, blurb) {
  return h("div", { class: "page-head" },
    h("h1", {}, title),
    blurb ? h("p", { class: "page-blurb" }, blurb) : null);
}

// statRow is one bordered strip of numbers: a label, the value, and an
// optional second line under it.
export function statRow(h, stats) {
  return h("div", { class: "stats" }, (stats || []).map((s) => h("div", { class: "stat" },
    h("small", {}, s.label),
    h("b", {}, s.value),
    s.sub ? h("small", { class: "stat-sub" }, s.sub) : null)));
}

// tabs is a row of buttons under a line; the active one is picked, and
// picking another reaches onPick with its id.
export function tabs(h, items, active, onPick) {
  return h("div", { class: "tabs", role: "tablist" }, (items || []).map((it) => h("button", {
    class: "tab" + (it.id === active ? " active" : ""), type: "button", role: "tab",
    "aria-selected": it.id === active ? "true" : "false",
    onclick: () => onPick(it.id),
  }, it.label)));
}

// card is a bordered panel with an optional small-caps title and any body.
export function card(h, title, ...body) {
  return h("div", { class: "card" },
    title ? h("h3", { class: "card-title" }, title) : null,
    ...body);
}

// cardGrid lays cards out in columns that fill the width.
export function cardGrid(h, ...cards) {
  return h("div", { class: "card-grid" }, ...cards);
}

// pill is a small rounded label: kind is ok, warn, bad, info or mute.
export function pill(h, text, kind) {
  return h("span", { class: "pill " + (kind || "mute") }, text);
}

// dot is the state colour: g good, r bad, y waiting, n never ran or unknown.
export function dot(h, kind) {
  return h("span", { class: "dot " + (kind || "n"), "aria-hidden": "true" });
}

// emptyState says there is nothing here, in one quiet line.
export function emptyState(h, text) {
  return h("div", { class: "empty" }, text);
}