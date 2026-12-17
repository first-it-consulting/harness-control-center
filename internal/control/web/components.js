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
    h("b", { class: s.cls || undefined }, s.value),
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
  const el = h("div", { class: "save-bar" }, note, discard, save);
  // The three states a form can be in, and the words and colours each wears.
  let state = "clean";
  function paint() {
    save.disabled = state !== "dirty";
    discard.hidden = state !== "dirty";
    note.textContent = state === "dirty" ? "Unsaved changes"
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
  setDirty(Boolean(opts.dirty));
  return { el, setDirty, setSaved };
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
// button, usually), a search box, the page's filters, sortable headers,
// rows of 25 and a footer that says how many there are and pages through
// them. Search, sorting and paging happen here, on the rows the page hands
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
    size: opts.pageSize || 25,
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
    const btn = h("button", {
      type: "button", class: "chip-value",
      "aria-haspopup": "listbox", "aria-expanded": "false", "aria-label": f.label,
    });
    const pop = h("div", { class: "model-pop", role: "listbox", hidden: true });
    const wrap = h("span", { class: "chip table-filter-wrap" },
      h("span", { class: "chip-label" }, f.label), btn,
      h("span", { class: "chip-caret", "aria-hidden": "true" }, "▾"), pop);
    btn.addEventListener("click", () => {
      pop.hidden = !pop.hidden;
      btn.setAttribute("aria-expanded", pop.hidden ? "false" : "true");
    });
    function drawList() {
      const cur = (f.options || []).find((o) => o.id === f.value);
      btn.textContent = cur ? cur.label : f.value;
      pop.replaceChildren(...(f.options || []).map((o) => h("button", {
        type: "button", class: "pop-item" + (o.id === f.value ? " on" : ""),
        role: "option", "aria-selected": o.id === f.value ? "true" : "false",
        onclick: () => {
          pop.hidden = true;
          btn.setAttribute("aria-expanded", "false");
          f.value = o.id;
          drawList();
          if (f.onPick) f.onPick(f.value);
          state.page = 1;
          draw();
        },
      }, o.label)));
    }
    drawList();
    sels[f.id] = { set(value) { f.value = value; drawList(); } };
    return wrap;
  });
  // The trail is whatever the page puts at the right end of the tools row:
  // the runners list says "Problems first" there, as its mockup does.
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
  const table = h("table", { class: "list-table stack-table" }, head, tbody);
  // The mockups disagree about the sort signs: the agents list shows none
  // until a header is hovered, the runners list wears a faint one on every
  // sortable header. The page says which it wears.
  if (opts.sortSigns) table.classList.add("sorted-heads");

  const count = h("span", { class: "page-count" });
  // The rows-per-page menu is the same chip as the filters: the chosen
  // number on its face, the choices in the list behind it.
  const sizeBtn = h("button", {
    type: "button", class: "chip-value",
    "aria-haspopup": "listbox", "aria-expanded": "false", "aria-label": "Rows per page",
  });
  const sizePop = h("div", { class: "model-pop", role: "listbox", hidden: true });
  sizeBtn.addEventListener("click", () => {
    sizePop.hidden = !sizePop.hidden;
    sizeBtn.setAttribute("aria-expanded", sizePop.hidden ? "false" : "true");
  });
  function drawSize() {
    sizeBtn.textContent = String(state.size);
    sizePop.replaceChildren(...[25, 50, 100].map((n) => h("button", {
      type: "button", class: "pop-item" + (n === state.size ? " on" : ""),
      role: "option", "aria-selected": n === state.size ? "true" : "false",
      onclick: () => {
        state.size = n;
        sizePop.hidden = true;
        sizeBtn.setAttribute("aria-expanded", "false");
        drawSize();
        state.page = 1;
        draw();
      },
    }, String(n))));
  }
  drawSize();
  // The pager as the mockup writes it: the count, then the glyphs - a back
  // arrow, the page numbers with the chosen one lit, a forward arrow - in
  // one tight run, single spaces between.
  const pageBar = h("span", { class: "page-pages" });
  const foot = h("div", { class: "table-foot" },
    h("span", { class: "chip table-filter-wrap" },
      h("span", { class: "chip-label" }, "Rows per page:"), sizeBtn,
      h("span", { class: "chip-caret", "aria-hidden": "true" }, "▾"), sizePop),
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

  const wrap = h("div", { class: "table-wrap list-table" }, tools, table, foot);

  // The cells of one row, built once and reused for the search text, the
  // sort order and the page: a render is pure, so building it twice would
  // only waste work.
  const rowEls = (list) => list.map((r) => {
    const attrs = { class: "row" };
    if (opts.onRow) attrs.onclick = () => opts.onRow(r);
    return { r, tr: h("tr", attrs, cols.map((c) => h("td", { class: "cell" + (c.cls ? " " + c.cls : ""), "data-label": c.label },
      c.render ? c.render(r) : (r[c.key] === undefined || r[c.key] === null ? "" : r[c.key])))) };
  });

  function draw() {
    cols.forEach((c, i) => {
      if (!c.sortable) return;
      const on = Boolean(state.sort) && state.sort.key === c.key;
      signs[i].textContent = on ? (state.sort.dir === "asc" ? "▲" : "▼") : "⇅";
      signs[i].className = "th-sign" + (on ? " on" : "");
    });
    let list = (opts.rows || []).slice();
    for (const f of state.filters) {
      if (f.match) list = list.filter((r) => f.match(r, f.value));
    }
    let built = rowEls(list);
    if (state.q) built = built.filter((x) => x.tr.textContent.toLowerCase().includes(state.q));
    if (state.sort) {
      const dir = state.sort.dir === "desc" ? -1 : 1;
      built = built
        .map((x, i) => ({ x, i, t: x.tr.textContent }))
        .sort((a, b) => (a.t < b.t ? -dir : a.t > b.t ? dir : a.i - b.i))
        .map((o) => o.x);
    }
    const total = built.length;
    const pagesCount = Math.max(1, Math.ceil(total / state.size));
    if (state.page > pagesCount) state.page = pagesCount;
    if (state.page < 1) state.page = 1;
    const start = (state.page - 1) * state.size;
    const shown = built.slice(start, start + state.size);
    tbody.replaceChildren(...(shown.length
      ? shown.map((x) => x.tr)
      : [h("tr", {}, h("td", { class: "table-empty", colspan: String(cols.length) }, opts.empty || "Nothing here."))]));
    count.textContent = total === 0
      ? "No rows"
      : "Showing " + (start + 1) + "–" + (start + shown.length) + " of " + total;
    drawPages(pagesCount);
  }
  draw();
  return {
    el: wrap,
    setRows(rows) { opts.rows = rows; draw(); },
    setValue(id, value) {
      const f = state.filters.find((x) => x.id === id);
      if (!f) return;
      if (sels[id]) sels[id].set(value);
      else f.value = value;
      state.page = 1;
      draw();
    },
    setOptions(id, options) {
      const f = state.filters.find((x) => x.id === id);
      if (!f || !sels[id]) return;
      f.options = options;
      if (!options.some((o) => o.id === f.value)) f.value = options.length ? options[0].id : "";
      sels[id].set(f.value);
      state.page = 1;
      draw();
    },
  };
}