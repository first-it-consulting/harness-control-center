// pickers.js: the add-picker and granted-row pattern - the ones the harness
// form uses for credentials, tools and network - shared with the
// credentials page's sets, so every page that grants or picks offers the
// same control (hcc item 4). A picker with more than a handful of options
// carries a filter box, because a scroll of dozens is not a list.

// addPicker offers the names that are not chosen yet as a select; picking
// one calls onPick. With more than 15 options a filter box narrows them.
export function addPicker(ui, label, names, onPick, filterLabel) {
  const { h } = ui;
  if (names.length === 0) return null;
  const el = h("select", { "aria-label": label },
    h("option", { value: "" }, label),
    names.map((n) => h("option", { value: n }, n)));
  el.addEventListener("change", () => {
    if (el.value !== "") onPick(el.value);
  });
  const row = h("div", { class: "row add-pick" }, el);
  if (names.length > 15) {
    const text = filterLabel || "Filter " + label.toLowerCase();
    const filter = h("input", { type: "search", placeholder: text, "aria-label": text });
    const all = names.slice();
    filter.addEventListener("input", () => {
      const q = filter.value.trim().toLowerCase();
      const shown = q === "" ? all : all.filter((n) => n.toLowerCase().includes(q));
      el.replaceChildren(h("option", { value: "" }, label), shown.map((n) => h("option", { value: n }, n)));
      el.value = "";
    });
    // The filter sits above the picker, full width: beside it on a wide
    // screen it reads as part of the picker, not as a search for it.
    return h("div", { class: "add-pick-filter" }, filter, row);
  }
  return row;
}

// grantedRow is one row of a thing a set or harness has, with its Remove
// button and whatever detail the caller adds.
export function grantedRow(ui, label, onRemove, ...extra) {
  const { h } = ui;
  return h("div", { class: "granted" },
    h("div", { class: "granted-head" }, h("span", {}, label),
      h("button", { type: "button", class: "link-button", "aria-label": "Remove " + label, onclick: onRemove }, "Remove")),
    ...extra);
}
