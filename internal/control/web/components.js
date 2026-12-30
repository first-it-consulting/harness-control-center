// components.js - the shared pieces every page is built from: the page
// header, a row of stats, tabs, cards, pills, dots and the empty state.
//
// Every piece takes the page's h() first and returns an element built with
// it, so a name or an error that comes from an agent lands as text and
// never as markup. Nothing here fetches, stores or touches the document
// outside its own subtree: a page owns the wiring. The one exception is the
// row menu, which lifts its list onto the body: a menu trapped inside a
// card that clips its overflow is a menu a person cannot finish.
import { icon } from "./icons.js";
import { getPrefs } from "./prefs.js";

// pageHeader names the page and, when there is one, says what it is for.
export function pageHeader(h, title, blurb) {
  return h("div", { class: "page-head" },
    h("h1", {}, title),
    blurb ? h("p", { class: "page-blurb" }, blurb) : null);
}

// statRow is one bordered strip of numbers: a label, the value, and an
// optional second line under it.
// A stat may carry an onclick: the figure then becomes a way into the
// list (the MCP page's "Need attention" picks the failed-test filter),
// and wears the pointer and the hover underline a link wears.
export function statRow(h, stats) {
  return h("div", { class: "stats" }, (stats || []).map((s) => {
    const face = [
      h("small", {}, s.label),
      h("b", { class: s.cls || undefined }, s.value),
      s.sub ? h("small", { class: "stat-sub" }, s.sub) : null,
    ];
    // A card that leads somewhere is a link: the hand, the keyboard and
    // the focus ring come with the element, and nothing else has to
    // remember them. A card whose act is not a place is a button in all
    // but the name. A card that is only information stays a div.
    if (s.href) return h("a", { class: "stat stat-click", href: s.href }, ...face);
    if (s.onclick) {
      const el = h("div", { class: "stat stat-click", role: "button", tabindex: "0", onclick: s.onclick }, ...face);
      el.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); s.onclick(); }
      });
      return el;
    }
    return h("div", { class: "stat" }, ...face);
  }));
}

// The edge fade: on a phone the strip overflows sideways, and a clipped
// word reads as a broken line. The faded edge says there is more strip
// that way. The classes follow scrollLeft against scrollWidth, repainted
// on scroll and on any change of the strip's width. One observer for the
// page, watching whichever strip is worn now: a repaint swaps the strip,
// and stacked observers would pile up behind it.
let fadeRO = null;
export function watchTabsFade(list) {
  if (!list || !list.classList || !list.addEventListener) return;
  const paint = () => {
    const left = list.scrollLeft || 0;
    const over = (list.scrollWidth || 0) - (list.clientWidth || 0);
    list.classList.toggle("fade-start", left > 1);
    list.classList.toggle("fade-end", over - left > 1);
  };
  list.addEventListener("scroll", paint);
  if (typeof ResizeObserver !== "undefined") {
    if (!fadeRO) fadeRO = new ResizeObserver(paint);
    else fadeRO.disconnect();
    fadeRO.observe(list);
  }
  paint();
}

// pageHead fills a detail page's header: the name with its pills at the
// left, the ways to act at the right. The agent's and the runner's page
// wear it through this one builder, so the title, the meta and the tabs
// sit at the same heights on both.
export function pageHead(h, headEl, name, pills, actions) {
  headEl.replaceChildren(
    h("div", { class: "agent-head-main" },
      h("h1", {}, name),
      ...(pills || []).map((p) => h("span", { class: "agent-head-pill" }, p))),
    h("div", { class: "actions" }, ...(actions || [])));
}

// pageMeta fills the one-line meta under the header. Each part is one
// nowrap unit with the separator drawn before it inside its own box: a
// line breaks before the whole item, never after a stray "·".
export function pageMeta(h, metaEl, parts) {
  metaEl.replaceChildren(...parts.filter(Boolean).map((p, i) => (i
    ? h("span", { class: "meta-item" }, p) : p)));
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
// The title is one node or a list of them: the header row spreads them, so
// a link as the last item sits at the right of the row, as in the mockup.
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

// fromControl says whether a click landed on one of a row's own controls -
// the dots, a button, a link, a field, an open menu. Those carry their own
// choices, so the row's navigation leaves them alone; the row handler asks
// this before it navigates. A click with no target (a synthetic one) is not
// on a control.
function fromControl(ev) {
  const t = ev && ev.target;
  return !!(t && typeof t.closest === "function"
    && t.closest("button, a, input, select, textarea, [role=menu], .row-menu"));
}

let openRowMenu = null;

// rowMenu is the row's dots: the quiet glyph at the end of the row and the
// row's own actions over it. opts.bordered wears the header's bordered
// trigger instead of the row's quiet one, so a page header's dots look
// like the rest of its actions. Each item is {label, fn, icon?, danger?};
// picking one closes the menu and runs it. The list lives in a fixed layer
// on the body, never inside the row: the rows sit in cards that clip their
// overflow, and a menu clipped by its own card is a menu a person cannot
// finish. It opens below the button with its right edge on the button's,
// flips above when there is no room below, and shifts left to stay inside
// the viewport. It closes on scroll, resize, an outside press and Esc; the
// arrows walk the items, and the focus goes back to the dots. Opening
// marks nothing: the panel takes the focus and the first arrow key marks
// and moves - a menu opened by mouse shows no selection, as the reference
// menus do, and the keyboard's own ring stays a keyboard thing.
export function rowMenu(h, name, items, opts) {
  const bordered = Boolean(opts && opts.bordered);
  let pop = null;
  let sel = -1;
  const btn = h("button", {
    class: bordered ? "button" : "row-menu", type: "button", "aria-haspopup": "true", "aria-expanded": "false",
    "aria-label": "More for " + name,
    onclick: (ev) => {
      ev.stopPropagation();
      if (pop) close();
      else open();
    },
  }, bordered ? "⋯" : icon("dots", "row-menu-ico"));
  const itemEls = () => (pop ? [...pop.querySelectorAll(".row-menu-item")] : []);
  function paintSel() {
    itemEls().forEach((el, i) => {
      if (i === sel) { el.classList.add("sel"); el.focus({ preventScroll: true }); } else el.classList.remove("sel");
    });
  }
  function open() {
    if (openRowMenu) openRowMenu();
    const kids = [];
    let divided = false;
    for (const it of items) {
      // A divider before the destructive items: they are a different kind
      // of choice from the ones above, and the line says so.
      if (it.danger && kids.length && !divided) {
        kids.push(h("div", { class: "row-pop-div", "aria-hidden": "true" }));
        divided = true;
      }
      // A disabled item wears the disabled attribute and runs nothing: the
      // menu keeps the shape of the future action while the action itself
      // arrives in a later release.
      kids.push(h("button", {
        class: "row-menu-item" + (it.danger ? " danger" : ""), type: "button", role: "menuitem",
        ...(it.disabled ? { disabled: "" } : {}),
        // A disabled item wears the reason on its face: the shape of the
        // future action without the reason is a dead end.
        ...(it.title ? { title: it.title } : {}),
        onclick: () => { if (it.disabled) return; close(); it.fn(); },
      }, it.icon ? icon(it.icon, "row-menu-ico") : null, h("span", {}, it.label)));
    }
    pop = h("div", { class: "row-pop-layer", role: "menu", tabindex: "-1" }, ...kids);
    document.body.append(pop);
    btn.classList.add("open");
    btn.setAttribute("aria-expanded", "true");
    place();
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("scroll", close, true);
    document.addEventListener("keydown", onKey, true);
    if (globalThis.addEventListener) globalThis.addEventListener("resize", close);
    openRowMenu = close;
    // The panel takes the focus and nothing is marked: a menu opened by
    // mouse shows no selection at all, and the first arrow key marks and
    // moves from there. The focus never drags the page: the list sits where
    // the button is, and the button is where the eye is.
    pop.focus({ preventScroll: true });
  }
  function place() {
    if (typeof btn.getBoundingClientRect !== "function" || typeof pop.getBoundingClientRect !== "function") return;
    const r = btn.getBoundingClientRect();
    const m = pop.getBoundingClientRect();
    const vw = globalThis.innerWidth || 0;
    const vh = globalThis.innerHeight || 0;
    let left = r.right - m.width;
    if (vw) left = Math.max(8, Math.min(left, vw - m.width - 8));
    let top = r.bottom + 4;
    if (vh && top + m.height > vh - 8) top = r.top - 4 - m.height;
    if (top < 8) top = 8;
    pop.style.left = left + "px";
    pop.style.top = top + "px";
  }
  function onDown(ev) {
    // The press may land on the trigger's own glyph, so the trigger counts
    // as itself: contains, not equality.
    if (pop && !pop.contains(ev.target) && !btn.contains(ev.target)) close();
  }
  function onKey(ev) {
    if (!pop) return;
    const els = itemEls();
    if (ev.key === "Escape") {
      ev.preventDefault();
      close();
    } else if (ev.key === "ArrowDown" || ev.key === "ArrowUp") {
      ev.preventDefault();
      if (!els.length) return;
      // From an unmarked list the first arrow marks an end: down takes the
      // first item, up the last, and from there the arrows walk.
      if (sel < 0) sel = ev.key === "ArrowDown" ? 0 : els.length - 1;
      else sel = (sel + (ev.key === "ArrowDown" ? 1 : els.length - 1)) % els.length;
      paintSel();
    } else if (ev.key === "Enter" && sel >= 0 && els[sel]) {
      ev.preventDefault();
      els[sel].click();
    }
  }
  function close() {
    if (!pop) return;
    pop.remove();
    pop = null;
    sel = -1;
    btn.classList.remove("open");
    btn.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", onDown, true);
    document.removeEventListener("scroll", close, true);
    document.removeEventListener("keydown", onKey, true);
    if (globalThis.removeEventListener) globalThis.removeEventListener("resize", close);
    if (openRowMenu === close) openRowMenu = null;
    // The focus goes back to the dots without the page moving under it.
    btn.focus({ preventScroll: true });
  }
  return h("span", { class: "row-menu-wrap" }, btn);
}

// saveBar is the bar at the foot of a long form: a primary Save that is
// dead until something changed, and a quiet word that says why. It sticks
// to the bottom of the window while the form is longer than the screen,
// so Save is never a scroll away. The page flips dirty through setDirty.
export function saveBar(h, opts) {
  const note = h("span", { class: "save-note" });
  const discard = h("button", {
    class: "save-discard", type: "button",
    onclick: () => { if (opts.onDiscard) opts.onDiscard(); },
  }, "Discard");
  const save = h("button", {
    class: "primary save-btn", type: "button",
    onclick: () => { if (!save.disabled && opts.onSave) opts.onSave(); },
  }, opts.saveLabel || "Save");
  // On a phone the note takes a line of its own and the buttons the one
  // under it, full width: beside the note they squeezed it to a column of
  // five lines.
  const el = h("div", { class: "save-bar" }, note, discard, save);
  // The three states a form can be in, and the words and colours each wears.
  let state = "clean";
  // A form can also be blocked: a field the server would refuse (a name it
  // cannot hold) keeps Save dead however dirty the form is.
  let blocked = false;
  function paint() {
    save.disabled = state !== "dirty" || blocked;
    discard.hidden = state !== "dirty";
    note.textContent = state === "dirty" ? (blocked ? "Fix the marked fields to save" : "Unsaved changes")
      : state === "saved" ? "✓ Saved"
        : (opts.cleanNote || "Nothing to save yet.");
    note.className = "save-note" + (state === "dirty" ? " warn" : state === "saved" ? " ok" : "");
  }
  function setDirty(on) {
    state = on ? "dirty" : "clean";
    paint();
  }
  function setSaved() {
    state = "saved";
    paint();
  }
  function setBlocked(on) {
    blocked = Boolean(on);
    paint();
  }
  setDirty(Boolean(opts.dirty));
  return { el, setDirty, setSaved, setBlocked };
}

// byProblem puts the rows that need a person first and keeps the order of
// everything else: a list of runs or agents reads top-down as "what is
// wrong, then what is not". The page says what a problem is, because only
// the page knows the shape of its rows.
export function byProblem(rows, isProblem) {
  const bad = [];
  const good = [];
  for (const r of rows || []) (isProblem(r) ? bad : good).push(r);
  return bad.concat(good);
}

// listTable is the table every list page wears: a lead node (the page's own
// filterChip is the list's filter button: the chosen words on a chip, the
// small triangle after them, and the open list of choices - the one control
// every list's filters wear, so a picker feels like the page it picks from.
//
// The whole chip is the toggle's reach: a hand aims at the triangle or at
// the label as often as at the words, so the click rides the wrap and only
// the open list's own choices answer inside it. The list closes on a press
// outside the chip and on Escape, the way every other popover does, and the
// listeners ride the open and leave with it: a chip torn down with its page
// leaves nothing behind that still listens.
//
// options are {id, label} pairs, value is the chosen id and onPick is told
// what was picked. set() moves the choice without asking, and setOptions()
// refills the list when the world it lists has changed, falling back to the
// first choice when the chosen one is gone from it.
export function filterChip(h, opts) {
  let options = (opts.options || []).slice();
  let value = opts.value;
  const btn = h("button", {
    type: "button", class: "chip-value",
    "aria-haspopup": "listbox", "aria-expanded": "false", "aria-label": opts.label,
  });
  // The list wears its own class over the shared one: the table's wrapper
  // scrolls sideways for a wide table, and an overflow box clips an
  // absolutely positioned child - the list wore a scrollbar of its own
  // and the last choice was cut in half. Fixed to the viewport, placed
  // from the chip's rectangle, no overflow box can reach it; the chip's
  // width rides in as its minimum so the list is never narrower than
  // the chip that opened it.
  const pop = h("div", { class: "model-pop filter-pop", role: "listbox", hidden: true });
  const wrap = h("span", { class: "chip table-filter-wrap" },
    h("span", { class: "chip-label" }, opts.label), btn,
    h("span", { class: "chip-caret", "aria-hidden": "true" }, "▾"), pop);
  function place() {
    if (typeof wrap.getBoundingClientRect !== "function") return; // no geometry to place by
    const r = wrap.getBoundingClientRect();
    pop.style.minWidth = Math.round(r.width) + "px";
    const m = pop.getBoundingClientRect();
    const vw = globalThis.innerWidth || 0;
    const vh = globalThis.innerHeight || 0;
    // Below the chip when it fits, above it when the list would fall off
    // the bottom and there is room overhead; clamped into the window
    // either way, so a long list stays reachable by its own scroll.
    let top = r.bottom + 5;
    if (top + m.height > vh - 8 && r.top - m.height - 5 > 8) top = r.top - m.height - 5;
    top = Math.max(8, Math.min(top, vh - m.height - 8));
    let left = r.left;
    if (left + m.width > vw - 8) left = Math.max(8, vw - m.width - 8);
    pop.style.top = Math.round(top) + "px";
    pop.style.left = Math.round(left) + "px";
  }
  function onDown(ev) { if (!wrap.contains(ev.target)) close(); }
  function onKey(ev) { if (ev.key === "Escape") close(); }
  // The list is pinned to the window, so it follows the chip on any
  // scroll - the page's own or a wrapper's - and on a resize.
  function onMove() { place(); }
  function close() {
    pop.hidden = true;
    btn.setAttribute("aria-expanded", "false");
    document.removeEventListener("pointerdown", onDown, true);
    document.removeEventListener("keydown", onKey, true);
    document.removeEventListener("scroll", onMove, true);
    if (globalThis.removeEventListener) globalThis.removeEventListener("resize", onMove);
  }
  function open() {
    pop.hidden = false;
    btn.setAttribute("aria-expanded", "true");
    place();
    document.addEventListener("pointerdown", onDown, true);
    document.addEventListener("keydown", onKey, true);
    document.addEventListener("scroll", onMove, true);
    if (globalThis.addEventListener) globalThis.addEventListener("resize", onMove);
  }
  wrap.addEventListener("click", (ev) => {
    // The open list's own choices answer for themselves; everywhere else on
    // the chip - the label, the words, the triangle - is the toggle.
    if (pop.contains(ev.target)) return;
    if (pop.hidden) open(); else close();
  });
  function drawList() {
    const cur = options.find((o) => o.id === value);
    btn.textContent = cur ? cur.label : value;
    pop.replaceChildren(...options.map((o) => h("button", {
      type: "button", class: "pop-item" + (o.id === value ? " on" : ""),
      role: "option", "aria-selected": o.id === value ? "true" : "false",
      // The press answers for itself and stops here: drawing the list
      // again detaches this very button, and a click that went on to the
      // wrap would read the detached target as "not one of mine" and
      // open the list over the run that was just picked.
      onclick: (ev) => {
        ev.stopPropagation();
        close();
        value = o.id;
        drawList();
        if (opts.onPick) opts.onPick(value);
      },
    }, o.label)));
  }
  drawList();
  return {
    el: wrap,
    set(v) { value = v; drawList(); },
    setOptions(list) {
      options = (list || []).slice();
      if (!options.some((o) => o.id === value)) value = options.length ? options[0].id : "";
      drawList();
    },
    get value() { return value; },
    close,
  };
}

// button, usually), a search box, the page's filters, sortable headers,
// the owner's rows per page (a list may name its own) and a footer that
// says how many there are and pages through them. Search, sorting and
// paging happen here, on the rows the page hands
// over; a filter narrows through the match(row, value) the page supplies,
// and tells the page what was picked, with the select it was picked in.
// A long name wraps in its cell: a cut name is a name you cannot read.
//
// The page owns the rows: setRows hands over a new list (a poll, or a
// filter of the page's own) and setOptions refills one filter's menu when
// the world it lists has changed. Both redraw.
export function listTable(h, opts) {
  const cols = opts.columns || [];
  const state = {
    q: String(opts.search || "").trim().toLowerCase(),
    page: opts.page || 1,
    size: opts.pageSize || getPrefs().rowsPerPage,
    sort: opts.sort ? { key: opts.sort.key, dir: opts.sort.dir } : null,
    filters: (opts.filters || []).map((f) => ({ id: f.id, label: f.label, options: f.options, value: f.value, onPick: f.onPick, match: f.match })),
  };

  const search = h("input", {
    class: "table-search", type: "search",
    placeholder: opts.searchPlaceholder || "Search", value: opts.search || "",
    "aria-label": opts.searchPlaceholder || "Search",
    oninput: () => { state.q = search.value.trim().toLowerCase(); state.page = 1; draw(); },
  });
  // A filter is the Home chip, not a native select: a select is as wide as
  // its longest choice, so the caret would sit far from the value it
  // follows. The chip wears the chosen words, sized to them, with the
  // mockup's small triangle 4px after, and the open list holds the choices.
  const sels = {};
  const filters = state.filters.map((f) => {
    const chip = filterChip(h, {
      label: f.label, options: f.options, value: f.value,
      onPick: (v) => {
        f.value = v;
        if (f.onPick) f.onPick(v);
        state.page = 1;
        draw();
      },
    });
    sels[f.id] = chip;
    return chip.el;
  });
  // The trail is whatever the page puts at the right end of the tools row.
  const tools = h("div", { class: "table-tools" }, opts.lead || null, search, ...filters, opts.trail || null);

  // The sign each sortable header wears, updated by draw(): a faint
  // two-way arrow while the column is not the sort, the direction on the
  // one that is. Without it a header gives no sign that it sorts.
  const signs = cols.map((c) => (c.sortable ? h("span", { class: "th-sign", "aria-hidden": "true" }, "⇅") : null));
  const head = h("thead", {}, h("tr", {}, cols.map((c, i) => h("th", { class: c.cls || undefined },
    c.sortable
      ? h("button", {
          class: "th-sort", type: "button",
          title: "Sort by " + c.label,
          onclick: () => {
            const cur = state.sort;
            state.sort = cur && cur.key === c.key
              ? { key: c.key, dir: cur.dir === "asc" ? "desc" : "asc" }
              : { key: c.key, dir: "asc" };
            if (opts.onSort) opts.onSort(state.sort.key, state.sort.dir);
            draw();
          },
        }, c.label, signs[i])
      : c.label))));
  const tbody = h("tbody");
  // A table that lives inside a card wears no frame of its own (bare): the
  // card is the frame, and a border inside it is a frame within a frame.
  const table = h("table", { class: "list-table stack-table" + (opts.bare ? " bare" : "") + (opts.cls ? " " + opts.cls : "") }, head, tbody);
  // The mockups disagree about the sort signs: the agents list shows none
  // until a header is hovered, the runners list wears a faint one on every
  // sortable header. The page says which it wears.
  if (opts.sortSigns) table.classList.add("sorted-heads");

  const count = h("span", { class: "page-count" });
  // The rows-per-page menu is the same chip as the filters: the chosen
  // number on its face, the choices in the list behind it.
  const sizeChip = filterChip(h, {
    label: "Rows per page:",
    options: [10, 25, 50, 100].map((n) => ({ id: String(n), label: String(n) })),
    value: String(state.size),
    onPick: (v) => {
      state.size = Number(v);
      state.page = 1;
      draw();
    },
  });
  // The pager as the mockup writes it: the count, then the glyphs - a back
  // arrow, the page numbers with the chosen one lit, a forward arrow - in
  // one tight run, single spaces between.
  const pageBar = h("span", { class: "page-pages" });
  const foot = h("div", { class: "table-foot" },
    sizeChip.el,
    count, h("span", { class: "page-gap" }, "·"), pageBar);

  function pageBtn(label, n, on, dis) {
    return h("button", {
      class: "page-btn" + (on ? " on" : ""), type: "button",
      disabled: dis || undefined,
      onclick: () => { if (!dis) { state.page = n; draw(); } },
    }, label);
  }
  function drawPages(total) {
    const out = [pageBtn("‹", state.page - 1, false, state.page <= 1)];
    const want = new Set([1, total, state.page - 1, state.page, state.page + 1]);
    const list = [...want].filter((n) => n >= 1 && n <= total).sort((a, b) => a - b);
    let prev = 0;
    for (const n of list) {
      if (prev && n - prev > 1) out.push(h("span", { class: "page-gap" }, "…"));
      out.push(pageBtn(String(n), n, n === state.page, false));
      prev = n;
    }
    out.push(pageBtn("›", state.page + 1, false, state.page >= total));
    pageBar.replaceChildren(...out);
  }

  // A summary table (the dashboard's four) is not a list to search or to
  // page through: chrome: false takes the search row and the footer off
  // it, and every list keeps them by default.
  const chrome = opts.chrome !== false;
  const wrap = h("div", { class: "table-wrap list-table" }, chrome ? tools : null, table, chrome ? foot : null);

  // The cells of one row, built once and reused for the search text, the
  // sort order and the page: a render is pure, so building it twice would
  // only waste work. A row that navigates ignores the clicks that land on
  // its own controls: the dots, the buttons, the links and the fields are
  // choices of their own, and a click on one of them is not a click on the
  // row - the user's report was a row navigating from under its menu.
  const rowEls = (list) => list.map((r) => {
    const attrs = { class: "row" + (r && r.dim ? " dim" : "") };
    // A row that opens nothing (a planned harness) wears no nav style and
    // takes no click: the pointer on a row that does nothing is a lie.
    if (opts.onRow && !(r && r.noNav)) {
      attrs.onclick = (ev) => { if (!fromControl(ev)) opts.onRow(r); };
      // The row is the thing you open, and it says so: the pointer and the
      // hover wear the style, and the keyboard gets the row as a stop that
      // Enter opens.
      attrs.class += " navrow";
      attrs.tabindex = "0";
    }
    const tr = h("tr", attrs, cols.map((c) => h("td", { class: "cell" + (c.cls ? " " + c.cls : ""), "data-label": c.label },
      c.render ? c.render(r) : (r[c.key] === undefined || r[c.key] === null ? "" : r[c.key]))));
    // A row may wear a full-width line under itself: the runs table uses it
    // for the story a queued run tells, which the State column's pill width
    // would cut into eight wrapped lines. The line is part of the row for
    // the search, and stacks as the card's own foot on a phone.
    const subEl = opts.subrow ? opts.subrow(r) : null;
    const subTr = subEl
      ? h("tr", { class: "row-sub" }, h("td", { colspan: String(cols.length) }, subEl))
      : null;
    if (opts.onRow && !(r && r.noNav)) {
      // Enter opens the row, and a key that lands on the row's own controls
      // is not a key on the row. The listener rides on the element itself:
      // h() wires only the four events a field or a button wears.
      tr.addEventListener("keydown", (ev) => {
        if (ev.key === "Enter" && !fromControl(ev)) opts.onRow(r);
      });
    }
    return { r, tr, subTr };
  });

  // A group row is the header of the rows below it: the group's name, a
  // small line of what it is, an optional chip (the page says what and in
  // which tone), and - when the page has actions for the whole group - the
  // group's own dots at its right end.
  // The rows below are members of the group; a menu on one of them would
  // read as acting on that member alone. It wears the width of the table
  // and is never filtered, searched or sorted like a row of its own; the
  // page opens one with a row that carries .group.
  // A page may hand listTable a fold: the group then wears a chevron and
  // its name is a button - Enter and Space fold it, and aria-expanded says
  // which way it is - and clicking anywhere else on the row folds it too,
  // while a folded group wears the count of the rows it holds. The page
  // owns the state (opts.fold.open and .toggle); a search on the table
  // opens the groups the search left something in, for the search's
  // duration, whatever the fold says.
  function groupRowEl(g) {
    const foldable = Boolean(opts.fold && g.group);
    const open = foldable ? Boolean(g.open) : true;
    const head = h("span", { class: "grp-head" },
      foldable ? icon(open ? "chevron" : "chevronRight", "grp-chev") : null,
      h("b", {}, g.group),
      g.groupSmall ? h("small", {}, g.groupSmall) : null,
      // The address is its own piece so it can ellipsize (style.css
      // .grp-url) with the whole address in its title; the separators ride
      // in the text so the row reads as one muted line.
      g.groupUrl ? h("small", { class: "grp-url", title: g.groupUrl }, (g.groupSmall ? " · " : "") + g.groupUrl) : null,
      g.groupTail ? h("small", {}, " · " + g.groupTail) : null,
      g.groupChip ? h("span", { class: "grp-lock " + g.groupChip.cls }, g.groupChip.text) : null,
      foldable && !open
        ? h("small", { class: "grp-count" }, "· " + (g.count || 0) + (g.count === 1 ? " model" : " models"))
        : null);
    const toggle = () => { opts.fold.toggle(g.group); draw(); };
    return h("tr", {
      class: "grp-row" + (foldable && !open ? " folded" : ""),
      onclick: foldable ? (ev) => { if (!fromControl(ev)) toggle(); } : undefined,
    }, h("td", { colspan: String(cols.length), class: "grp-cell" },
      foldable
        ? h("button", { class: "grp-toggle", type: "button", "aria-expanded": open ? "true" : "false", onclick: toggle }, head)
        : head,
      g.groupAct ? h("span", { class: "grp-act" }, g.groupAct) : null));
  }

  // opts.none is what a list says that holds nothing at all: "No policy
  // matches." over an empty library blames a search nobody made.
  let loaded = (opts.rows || []).length > 0;
  let selectedRows = [];
  function emptyLine() {
    if (opts.none && !(opts.rows || []).length) return loaded ? opts.none : "Loading…";
    return opts.empty || "Nothing here.";
  }

  function draw() {
    cols.forEach((c, i) => {
      if (!c.sortable) return;
      const on = Boolean(state.sort) && state.sort.key === c.key;
      signs[i].textContent = on ? (state.sort.dir === "asc" ? "▲" : "▼") : "⇅";
      signs[i].className = "th-sign" + (on ? " on" : "");
    });
    // A grouped table keeps its rows under their group: a row with .group
    // opens one and the rows after it belong to it until the next opener.
    // Filters and search narrow the members; a group left without members
    // is not drawn at all. Sorting stays off on a grouped table, because
    // sorting would pull a group's rows apart.
    const list = (opts.rows || []).slice();
    const grouped = list.some((r) => r && r.group);
    let members = list;
    let heads = [];
    let groups = null;
    if (grouped) {
      groups = [];
      let cur = null;
      for (const r of list) {
        if (r && r.group) { cur = { head: r, rows: [] }; groups.push(cur); }
        else {
          if (!cur) { cur = { head: null, rows: [] }; groups.push(cur); }
          cur.rows.push(r);
        }
      }
      members = [];
      for (const g of groups) {
        let rows = g.rows;
        for (const f of state.filters) if (f.match) rows = rows.filter((r) => f.match(r, f.value));
        // A folded group keeps its head and holds its rows back: they are
        // not searched, sorted or paged while it is folded. A search on
        // the table opens the groups the search left something in.
        const open = opts.fold && g.head
          ? (state.q ? rows.length > 0 : Boolean(opts.fold.open(g.head.group)))
          : true;
        g.open = open;
        // The folded row counts what the page says it should: the Models
        // tab counts its offered models, not the leftovers it keeps for
        // cleanup, so the page may hand listTable a counting rule.
        g.count = opts.fold && opts.fold.count ? opts.fold.count(rows) : rows.length;
        // The head row wears the fold state: groupRowEl reads it from there.
        if (g.head) { g.head.open = open; g.head.count = g.count; }
        if (!open) continue;
        for (const r of rows) { members.push(r); heads.push(g.head); }
      }
    } else {
      for (const f of state.filters) {
        if (f.match) members = members.filter((r) => f.match(r, f.value));
      }
    }
    const built = rowEls(members);
    let order = built.map((_, i) => i);
    if (state.q) {
      order = order.filter((i) => (built[i].tr.textContent + " " + (built[i].subTr ? built[i].subTr.textContent : ""))
        .toLowerCase().includes(state.q));
    }
    if (!grouped && state.sort) {
      const dir = state.sort.dir === "desc" ? -1 : 1;
      // A column may bring its own sort key: a count must sort as a number,
      // or "12 packages" lands before "3 packages" under the words.
      const col = cols.find((c) => c.key === state.sort.key);
      order.sort((a, b) => {
        if (col && col.sortValue) {
          const va = col.sortValue(built[a].r);
          const vb = col.sortValue(built[b].r);
          return va < vb ? -dir : va > vb ? dir : a - b;
        }
        const ta = built[a].tr.textContent;
        const tb = built[b].tr.textContent;
        return ta < tb ? -dir : ta > tb ? dir : a - b;
      });
    }
    // The page owns the rows; the table owns the current narrowing. Keep the
    // filtered, sorted rows before pagination so an action such as Export can
    // use everything the person sees across all pages, not just this page's
    // DOM. The row objects are the page's own, never rendered copies.
    selectedRows = order.map((i) => built[i].r);
    const total = order.length;
    const pagesCount = Math.max(1, Math.ceil(total / state.size));
    if (state.page > pagesCount) state.page = pagesCount;
    if (state.page < 1) state.page = 1;
    const start = (state.page - 1) * state.size;
    const shown = order.slice(start, start + state.size);
    const kids = [];
    if (grouped) {
      // The heads wear their fold state, so a folded group still wears its
      // row - with the count of what it holds - at its place in the order.
      for (const g of groups) {
        if (g.head) kids.push(groupRowEl(g.head));
        if (!g.open) continue;
        for (const i of shown) {
          if (heads[i] !== g.head) continue;
          kids.push(built[i].tr);
          if (built[i].subTr) kids.push(built[i].subTr);
        }
      }
    } else {
      for (const i of shown) {
        kids.push(built[i].tr);
        if (built[i].subTr) kids.push(built[i].subTr);
      }
    }
    tbody.replaceChildren(...(kids.length
      ? kids
      : [h("tr", {}, h("td", { class: "table-empty", colspan: String(cols.length) }, emptyLine()))]));
    count.textContent = total === 0
      ? "No rows"
      : "Showing " + (start + 1) + "–" + (start + shown.length) + " of " + total;
    drawPages(pagesCount);
    if (opts.onDraw) opts.onDraw(selectedRows);
  }
  draw();
  return {
    el: wrap,
    setRows(rows) { opts.rows = rows; loaded = true; draw(); },
    setValue(id, value) {
      const f = state.filters.find((x) => x.id === id);
      if (!f) return;
      if (sels[id]) { sels[id].set(value); f.value = value; }
      state.page = 1;
      draw();
    },
    setOptions(id, options) {
      const f = state.filters.find((x) => x.id === id);
      if (!f || !sels[id]) return;
      f.options = options;
      // The chip picks the fallback itself when the chosen one is gone
      // from the new list, and says what it chose.
      sels[id].setOptions(options);
      f.value = sels[id].value;
      state.page = 1;
      draw();
    },
    // setEmpty changes the line the table wears when its list narrows to
    // nothing: the runs page says "No runs on <runner> yet." for a runner
    // that is here but has never run, and the generic line for the rest.
    setEmpty(text) { opts.empty = text; draw(); },
    setNone(text) { opts.none = text; draw(); },
    filteredRows() { return selectedRows.slice(); },
  };
}
// chipCap lays a list of chips out the way a fleet reads: at most three,
// then a "+N more" that opens the whole list - searchable once the list is
// long enough to be worth searching. A cell that lists one chip per runner,
// agent or host must not grow with the fleet; the list behind the button
// is the same list, whole, so nothing is hidden, only folded.
export function chipCap(h, ui, items, render, opts) {
  const o = opts || {};
  const shown = items.slice(0, 3);
  const rest = items.length - shown.length;
  return h("div", { class: "chip-cap" },
    ...shown.map((x) => render(x)),
    rest > 0 ? h("button", {
      class: "link-button chip-more", type: "button",
      title: "Show all " + items.length,
      onclick: () => chipList(ui, o.title || "All", items, render, o.name),
    }, "+" + rest + " more") : null);
}

// chipList is the whole list behind "+N more": every chip in one dialog,
// and a search over the names once the list is long enough to be worth
// searching. Exported for the pages that build their own list button.
export function chipList(ui, title, items, render, nameOf) {
  const { h } = ui;
  const dialog = document.getElementById("dialog");
  const name = nameOf || ((x) => String(x));
  const search = items.length > 10
    ? h("input", { type: "search", placeholder: "Filter…", "aria-label": "Filter", autocomplete: "off" })
    : null;
  const list = h("div", { class: "chip-cap-list" });
  const paint = () => {
    const q = search ? search.value.trim().toLowerCase() : "";
    const keep = q ? items.filter((x) => name(x).toLowerCase().includes(q)) : items;
    list.replaceChildren(...keep.map((x) => render(x)));
  };
  if (search) search.addEventListener("input", paint);
  paint();
  dialog.replaceChildren(h("div", { class: "form-stack" },
    h("h1", {}, title), search, list,
    h("div", { class: "actions" }, h("button", { type: "button", onclick: () => dialog.close() }, "Close"))));
  dialog.showModal();
}
